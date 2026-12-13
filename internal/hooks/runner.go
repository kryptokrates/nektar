package hooks

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/speakeasy-api/agenthooks"
	"github.com/speakeasy-api/agenthooks/transcript"

	"github.com/kryptokrates/nektar/internal/core"
	"github.com/kryptokrates/nektar/internal/dock"
	"github.com/kryptokrates/nektar/internal/extract"
	"github.com/kryptokrates/nektar/internal/memory"
	"github.com/kryptokrates/nektar/internal/policy"
)

const (
	// DefaultPreHookTimeout guarantees pre-hooks fail open within < 150 ms so IDE/CLI latency stays invisible.
	DefaultPreHookTimeout = 140 * time.Millisecond
	// DefaultPostHookTimeout bounds post-tool trace capture and stop directive extraction.
	DefaultPostHookTimeout = 1500 * time.Millisecond
	// MaxInjectedContextBytes caps pre-hook context injection so agent prompts stay lean.
	MaxInjectedContextBytes = 1800
)

// PrefetchRequest asks the Nektar backend for relevant Space notes + standing personal preferences.
type PrefetchRequest struct {
	ClientID string
	Space    string
	Query    string
	Limit    int
}

// PrefetchNote is one recalled Note formatted for pre-hook context injection.
type PrefetchNote struct {
	Space string `json:"shard"`
	Seq   int64  `json:"seq"`
	Text  string `json:"text"`
}

// PrefetchResponse carries authorized recalled Notes or Paused=true when the user paused this app.
type PrefetchResponse struct {
	Paused bool
	Notes  []PrefetchNote
}

// Backend abstracts Nektar memory operations for the Tier-1 agenthooks runner (implemented by both
// InProcessBackend for direct store/tests and DaemonHTTPBackend for <150ms loopback calls).
type Backend interface {
	ResolveSpaceForCWD(cwd string) string
	ClientPolicy(ctx context.Context, clientID string) (paused bool, guardSecrets bool, allowSpace func(string) bool)
	Prefetch(ctx context.Context, req PrefetchRequest) (*PrefetchResponse, error)
	AppendTrace(ctx context.Context, in memory.AppendTraceInput) (*memory.AppendTraceResult, error)
	SaveDirectives(ctx context.Context, clientID, sessionID string, dirs []extract.ExtractedDirective, derivedFromTraceID string) (int, error)
}

// InProcessBackend executes hook operations directly against an in-memory/local *memory.Service.
type InProcessBackend struct {
	Mem          *memory.Service
	Grace        *extract.GraceQueue
	PolicyLookup func(clientID string) (paused bool, guardSecrets bool, allowSpace func(string) bool)
}

// NewInProcessBackend wraps mem and an optional 5-minute Undo GraceQueue.
func NewInProcessBackend(mem *memory.Service, grace *extract.GraceQueue) *InProcessBackend {
	if grace == nil {
		grace = extract.NewGraceQueue(extract.AutoCaptureUndoGraceWindow)
	}
	if mem != nil {
		mem.SetAnchorHoldCheck(grace.IsNoteHeldFromAnchor)
	}
	return &InProcessBackend{Mem: mem, Grace: grace}
}

func (b *InProcessBackend) ResolveSpaceForCWD(cwd string) string {
	if b != nil && b.Mem != nil {
		sp := b.Mem.ResolveWorkspaceMemoryForCWD(cwd)
		if sp != "" && sp != "default" {
			return sp
		}
	}
	if root := memory.FindProjectRoot(cwd); root != "" {
		if slug := memory.ProjectSlug(root); slug != "" {
			return memory.ProjectSpacePrefix + slug
		}
	}
	return memory.PersonalSpace
}

func (b *InProcessBackend) ClientPolicy(_ context.Context, clientID string) (bool, bool, func(string) bool) {
	if b != nil && b.PolicyLookup != nil {
		return b.PolicyLookup(clientID)
	}
	return false, false, nil
}

func (b *InProcessBackend) Prefetch(ctx context.Context, req PrefetchRequest) (*PrefetchResponse, error) {
	if b == nil || b.Mem == nil {
		return &PrefetchResponse{}, nil
	}
	paused, _, allowFn := b.ClientPolicy(ctx, req.ClientID)
	if paused {
		return &PrefetchResponse{Paused: true}, nil
	}
	limit := req.Limit
	if limit <= 0 {
		limit = 5
	}
	p := policy.Principal{Type: "Agent", ID: "dock:" + req.ClientID, Level: memory.DefaultPrivateNoteLevel}
	var notes []PrefetchNote
	seen := make(map[string]bool)
	addItems := func(items []memory.RecalledFragment) {
		for _, it := range items {
			if allowFn != nil && !allowFn(it.Shard) {
				continue
			}
			key := fmt.Sprintf("%s#%d", it.Shard, it.Seq)
			if seen[key] {
				continue
			}
			seen[key] = true
			notes = append(notes, PrefetchNote{Space: it.Shard, Seq: it.Seq, Text: it.Text})
		}
	}
	if req.Space != "" && req.Space != memory.PersonalSpace {
		projItems, _ := b.Mem.Recall(ctx, memory.RecallInput{
			Memory:                   req.Space,
			Query:                    req.Query,
			Principal:                p,
			AllowUnanchoredDraft:     true,
			DeterministicLexicalOnly: true,
			HidePaused:               true,
			Limit:                    limit,
		})
		addItems(projItems)
	}
	persItems, _ := b.Mem.Recall(ctx, memory.RecallInput{
		Memory:                   memory.PersonalSpace,
		Query:                    req.Query,
		Principal:                p,
		AllowUnanchoredDraft:     true,
		DeterministicLexicalOnly: true,
		HidePaused:               true,
		Limit:                    3,
	})
	addItems(persItems)
	return &PrefetchResponse{Notes: notes}, nil
}

func (b *InProcessBackend) AppendTrace(ctx context.Context, in memory.AppendTraceInput) (*memory.AppendTraceResult, error) {
	if b == nil || b.Mem == nil {
		return nil, errors.New("hooks: memory service unavailable")
	}
	paused, _, allowFn := b.ClientPolicy(ctx, strings.TrimPrefix(in.Client, "dock:"))
	if paused {
		return nil, nil
	}
	if allowFn != nil && !allowFn(in.Space) {
		return nil, nil
	}
	return b.Mem.AppendTrace(ctx, in)
}

func (b *InProcessBackend) SaveDirectives(ctx context.Context, clientID, sessionID string, dirs []extract.ExtractedDirective, derivedFromTraceID string) (int, error) {
	if b == nil || b.Mem == nil || len(dirs) == 0 {
		return 0, nil
	}
	paused, _, allowFn := b.ClientPolicy(ctx, clientID)
	if paused {
		return 0, nil
	}
	saved := 0
	var derived []string
	if derivedFromTraceID != "" {
		derived = []string{derivedFromTraceID}
	}
	for _, d := range dirs {
		if allowFn != nil && !allowFn(d.Space) {
			continue
		}
		var captureID string
		if b.Grace != nil {
			ent, ok := b.Grace.RegisterDirective(sessionID, d)
			if !ok {
				continue
			}
			captureID = ent.ID
		}
		res, err := b.Mem.Remember(ctx, memory.RememberInput{
			Shard:          d.Space,
			Text:           d.Text,
			Class:          d.Class,
			Level:          memory.ResolveUserNoteLevel(d.Level, false, "", d.Locked),
			Source:         "hook:" + clientID,
			SessionID:      sessionID,
			DerivedFromIDs: derived,
		})
		if err == nil && res != nil {
			if b.Grace != nil && captureID != "" {
				b.Grace.BindNoteSeq(captureID, res.Seq)
			}
			saved++
		}
	}
	return saved, nil
}

// DaemonHTTPBackend talks to a live loopback Nektar daemon (`127.0.0.1:18420`) using a client-scoped dock token.
type DaemonHTTPBackend struct {
	BaseURL    string
	OperatorTk string
	DockToken  string
	HTTP       *http.Client
}

// NewDaemonHTTPBackend creates a fast loopback HTTP hook client.
func NewDaemonHTTPBackend(baseURL, operatorToken, dockToken string) *DaemonHTTPBackend {
	return &DaemonHTTPBackend{
		BaseURL:    strings.TrimRight(strings.TrimSpace(baseURL), "/"),
		OperatorTk: strings.TrimSpace(operatorToken),
		DockToken:  strings.TrimSpace(dockToken),
		HTTP:       &http.Client{Timeout: 2 * time.Second},
	}
}

func (d *DaemonHTTPBackend) ResolveSpaceForCWD(cwd string) string {
	if root := memory.FindProjectRoot(cwd); root != "" {
		if slug := memory.ProjectSlug(root); slug != "" {
			return memory.ProjectSpacePrefix + slug
		}
	}
	return memory.PersonalSpace
}

func (d *DaemonHTTPBackend) tokenForClient(clientID string) string {
	if d.DockToken != "" && clientID != "" {
		return core.DeriveClientDockToken(d.DockToken, clientID)
	}
	if d.DockToken != "" {
		return d.DockToken
	}
	return d.OperatorTk
}

func (d *DaemonHTTPBackend) doJSON(ctx context.Context, clientID, method, path string, useOperator bool, body any) ([]byte, int, error) {
	var rdr io.Reader
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			return nil, 0, err
		}
		rdr = bytes.NewReader(raw)
	}
	req, err := http.NewRequestWithContext(ctx, method, d.BaseURL+path, rdr)
	if err != nil {
		return nil, 0, err
	}
	req.Header.Set("Content-Type", "application/json")
	if clientID != "" {
		req.Header.Set("X-Nektar-Client", clientID)
	}
	tok := d.tokenForClient(clientID)
	if useOperator && d.OperatorTk != "" {
		tok = d.OperatorTk
	}
	if tok != "" {
		req.Header.Set("Authorization", "Bearer "+tok)
	}
	resp, err := d.HTTP.Do(req)
	if err != nil {
		return nil, 0, err
	}
	out, _ := io.ReadAll(io.LimitReader(resp.Body, 2<<20))
	_ = resp.Body.Close()
	return out, resp.StatusCode, nil
}

func (d *DaemonHTTPBackend) ClientPolicy(ctx context.Context, clientID string) (bool, bool, func(string) bool) {
	if d == nil || d.BaseURL == "" || d.OperatorTk == "" {
		return false, false, nil
	}
	raw, code, err := d.doJSON(ctx, clientID, http.MethodGet, "/v1/dock/grants", true, nil)
	if err != nil || code != http.StatusOK {
		return false, false, nil
	}
	var parsed struct {
		Grants map[string]struct {
			Paused       bool `json:"paused"`
			GuardSecrets bool `json:"guardSecrets"`
		} `json:"grants"`
	}
	if json.Unmarshal(raw, &parsed) != nil {
		return false, false, nil
	}
	g, ok := parsed.Grants[core.NormalizeDockClientID(clientID)]
	if !ok {
		return false, false, nil
	}
	return g.Paused, g.GuardSecrets, nil
}

func (d *DaemonHTTPBackend) Prefetch(ctx context.Context, req PrefetchRequest) (*PrefetchResponse, error) {
	if d == nil || d.BaseURL == "" {
		return &PrefetchResponse{}, nil
	}
	var notes []PrefetchNote
	seen := make(map[string]bool)
	fetchSpace := func(space string, limit int) (paused bool) {
		raw, code, err := d.doJSON(ctx, req.ClientID, http.MethodPost, "/v1/tools/recall", false, map[string]any{
			"memory": space,
			"query":  req.Query,
			"limit":  limit,
		})
		if err != nil || code != http.StatusOK {
			return false
		}
		var resp struct {
			Paused bool           `json:"paused"`
			Items  []PrefetchNote `json:"items"`
		}
		if json.Unmarshal(raw, &resp) != nil {
			return false
		}
		if resp.Paused {
			return true
		}
		for _, it := range resp.Items {
			key := fmt.Sprintf("%s#%d", it.Space, it.Seq)
			if !seen[key] && strings.TrimSpace(it.Text) != "" {
				seen[key] = true
				notes = append(notes, it)
			}
		}
		return false
	}
	if req.Space != "" && req.Space != memory.PersonalSpace {
		if fetchSpace(req.Space, max(req.Limit, 4)) {
			return &PrefetchResponse{Paused: true}, nil
		}
	}
	if fetchSpace(memory.PersonalSpace, 3) {
		return &PrefetchResponse{Paused: true}, nil
	}
	return &PrefetchResponse{Notes: notes}, nil
}

func (d *DaemonHTTPBackend) AppendTrace(ctx context.Context, in memory.AppendTraceInput) (*memory.AppendTraceResult, error) {
	if d == nil || d.BaseURL == "" {
		return nil, nil
	}
	cid := strings.TrimPrefix(in.Client, "dock:")
	raw, code, err := d.doJSON(ctx, cid, http.MethodPost, "/v1/traces", false, in)
	if err != nil || code != http.StatusOK {
		return nil, err
	}
	var res memory.AppendTraceResult
	_ = json.Unmarshal(raw, &res)
	return &res, nil
}

func (d *DaemonHTTPBackend) SaveDirectives(ctx context.Context, clientID, sessionID string, dirs []extract.ExtractedDirective, derivedFromTraceID string) (int, error) {
	if d == nil || d.BaseURL == "" || len(dirs) == 0 {
		return 0, nil
	}
	raw, code, err := d.doJSON(ctx, clientID, http.MethodPost, "/v1/notes/autocapture", false, map[string]any{
		"clientId":           clientID,
		"sessionId":          sessionID,
		"directives":         dirs,
		"derivedFromTraceId": derivedFromTraceID,
	})
	if err == nil && code == http.StatusOK {
		var resp struct {
			Saved int `json:"saved"`
		}
		_ = json.Unmarshal(raw, &resp)
		return resp.Saved, nil
	}
	saved := 0
	var derived []string
	if derivedFromTraceID != "" {
		derived = []string{derivedFromTraceID}
	}
	for _, dir := range dirs {
		_, rCode, rErr := d.doJSON(ctx, clientID, http.MethodPost, "/v1/tools/remember", false, map[string]any{
			"memory":         dir.Space,
			"text":           dir.Text,
			"class":          dir.Class,
			"locked":         dir.Locked,
			"sessionId":      sessionID,
			"derivedFromIds": derived,
		})
		if rErr == nil && rCode == http.StatusOK {
			saved++
		}
	}
	return saved, nil
}

// FormatInjectedContext renders prefetched Notes into a compact, bounded `<nektar-memory>` block.
func FormatInjectedContext(notes []PrefetchNote) string {
	if len(notes) == 0 {
		return ""
	}
	var sb strings.Builder
	sb.WriteString("[Nektar Memory — verified local notes; recorded != objective truth]\n")
	added := 0
	for _, n := range notes {
		txt := strings.Join(strings.Fields(strings.TrimSpace(n.Text)), " ")
		if txt == "" {
			continue
		}
		if len(txt) > 220 {
			txt = txt[:217] + "..."
		}
		line := fmt.Sprintf("- [%s#%d] %s\n", n.Space, n.Seq, txt)
		if sb.Len()+len(line) > MaxInjectedContextBytes {
			break
		}
		sb.WriteString(line)
		added++
	}
	if added == 0 {
		return ""
	}
	return strings.TrimSpace(sb.String())
}

func resolveEventClientAndSession(ev *agenthooks.Event) (clientID, sessionID, cwd string) {
	clientID = dock.DockClientForProvider(ev.Provider)
	if clientID == "" {
		clientID = "claude"
	}
	cwd = strings.TrimSpace(ev.Session.CWD)
	if cwd == "" && len(ev.Session.WorkspaceRoots) > 0 {
		cwd = strings.TrimSpace(ev.Session.WorkspaceRoots[0])
	}
	if cwd == "" {
		cwd, _ = os.Getwd()
	}
	sessionID = strings.TrimSpace(ev.Session.ID)
	if sessionID == "" {
		sum := sha256.Sum256([]byte(clientID + "\x00" + cwd))
		sessionID = "sess-" + hex.EncodeToString(sum[:8])
	}
	return clientID, sessionID, cwd
}

func makeSessionStartHandler(b Backend) func(context.Context, *agenthooks.SessionStartEvent) (agenthooks.SessionStartDecision, error) {
	return func(ctx context.Context, e *agenthooks.SessionStartEvent) (agenthooks.SessionStartDecision, error) {
		if b == nil || e.Backfilled {
			return agenthooks.ContinueSession(), nil
		}
		pCtx, cancel := context.WithTimeout(ctx, DefaultPreHookTimeout)
		defer cancel()

		clientID, sessionID, cwd := resolveEventClientAndSession(&e.Event)
		space := b.ResolveSpaceForCWD(cwd)
		resp, err := b.Prefetch(pCtx, PrefetchRequest{ClientID: clientID, Space: space, Limit: 5})
		if err != nil || resp == nil || resp.Paused {
			return agenthooks.ContinueSession(), nil
		}
		injected := FormatInjectedContext(resp.Notes)
		_, _ = b.AppendTrace(pCtx, memory.AppendTraceInput{
			Space:       space,
			SessionID:   sessionID,
			Client:      "dock:" + clientID,
			EventKind:   core.TraceEventSessionStart,
			InputBytes:  []byte(e.Source),
			OutputBytes: []byte(injected),
			Summary:     fmt.Sprintf("SessionStart (%s, %d notes)", space, len(resp.Notes)),
		})
		if injected != "" {
			return agenthooks.ContinueSession().WithContext(injected), nil
		}
		return agenthooks.ContinueSession(), nil
	}
}

func makePromptSubmittedHandler(b Backend) func(context.Context, *agenthooks.PromptEvent) (agenthooks.PromptDecision, error) {
	return func(ctx context.Context, e *agenthooks.PromptEvent) (agenthooks.PromptDecision, error) {
		if b == nil || e.Backfilled {
			return agenthooks.AcceptPrompt(), nil
		}
		pCtx, cancel := context.WithTimeout(ctx, DefaultPreHookTimeout)
		defer cancel()

		clientID, sessionID, cwd := resolveEventClientAndSession(&e.Event)
		space := b.ResolveSpaceForCWD(cwd)
		cleanPrompt, hadSecret, _ := RedactAndClassifyBytes(pCtx, []byte(e.Prompt))
		resp, err := b.Prefetch(pCtx, PrefetchRequest{
			ClientID: clientID,
			Space:    space,
			Query:    string(cleanPrompt),
			Limit:    5,
		})
		if err != nil || resp == nil || resp.Paused {
			return agenthooks.AcceptPrompt(), nil
		}
		injected := FormatInjectedContext(resp.Notes)
		citedRefs := make([]string, 0, len(resp.Notes))
		for _, n := range resp.Notes {
			citedRefs = append(citedRefs, fmt.Sprintf("%s#%d", n.Space, n.Seq))
		}
		_, _ = b.AppendTrace(pCtx, memory.AppendTraceInput{
			Space:          space,
			SessionID:      sessionID,
			Client:         "dock:" + clientID,
			EventKind:      core.TraceEventPromptPrefetch,
			InputBytes:     cleanPrompt,
			OutputBytes:    []byte(injected),
			DerivedFromIDs: citedRefs,
			HasSecret:      hadSecret,
			Summary:        fmt.Sprintf("PromptPrefetch (%d notes recalled)", len(resp.Notes)),
		})
		if injected != "" {
			return agenthooks.AcceptPrompt().WithContext(injected), nil
		}
		return agenthooks.AcceptPrompt(), nil
	}
}

func makeToolPreHandler(b Backend) func(context.Context, *agenthooks.ToolPreEvent) (agenthooks.ToolPreDecision, error) {
	return func(ctx context.Context, e *agenthooks.ToolPreEvent) (agenthooks.ToolPreDecision, error) {
		if b == nil || e.Backfilled {
			return agenthooks.NoDecision(), nil
		}
		if e.Tool.Canonical != agenthooks.ToolShell && e.Tool.Canonical != agenthooks.ToolFetch {
			return agenthooks.NoDecision(), nil
		}
		pCtx, cancel := context.WithTimeout(ctx, DefaultPreHookTimeout)
		defer cancel()

		clientID, _, _ := resolveEventClientAndSession(&e.Event)
		_, guardSecrets, _ := b.ClientPolicy(pCtx, clientID)
		if !guardSecrets {
			return agenthooks.NoDecision(), nil
		}
		if blocked, reason := ContainsOutboundSecretExfil(pCtx, e.Tool.Input); blocked {
			return agenthooks.Deny(reason), nil
		}
		return agenthooks.NoDecision(), nil
	}
}

func makeToolDoneHandler(b Backend) func(context.Context, *agenthooks.ToolPostEvent) (agenthooks.ToolPostDecision, error) {
	return func(ctx context.Context, e *agenthooks.ToolPostEvent) (agenthooks.ToolPostDecision, error) {
		if b == nil || e.Backfilled {
			return agenthooks.Observed(), nil
		}
		if e.Tool.MCP != nil && strings.EqualFold(e.Tool.MCP.Server, "nektar") && e.Tool.MCP.Tool == "recall" {
			return agenthooks.Observed(), nil
		}
		tCtx, cancel := context.WithTimeout(ctx, DefaultPostHookTimeout)
		defer cancel()

		clientID, sessionID, cwd := resolveEventClientAndSession(&e.Event)
		space := b.ResolveSpaceForCWD(cwd)
		summary, rawPayload := SummarizeAndDiffToolPost(e.Tool.Name, e.Tool.Input, e.Output, cwd)
		cleanIn, inSecret, _ := RedactAndClassifyBytes(tCtx, e.Tool.Input)
		cleanPayload, outSecret, _ := RedactAndClassifyBytes(tCtx, rawPayload)
		cleanSumBytes, sumSecret, _ := RedactAndClassifyBytes(tCtx, []byte(summary))

		_, _ = b.AppendTrace(tCtx, memory.AppendTraceInput{
			Space:        space,
			SessionID:    sessionID,
			Client:       "dock:" + clientID,
			EventKind:    core.TraceEventPostTool,
			ToolName:     e.Tool.Name,
			InputBytes:   cleanIn,
			OutputBytes:  cleanPayload,
			PayloadBytes: cleanPayload,
			Summary:      string(cleanSumBytes),
			HasSecret:    inSecret || outSecret || sumSecret,
		})
		return agenthooks.Observed(), nil
	}
}

func makeCompactPreHandler(b Backend) func(context.Context, *agenthooks.CompactEvent) error {
	return func(ctx context.Context, e *agenthooks.CompactEvent) error {
		if b == nil || e.Backfilled {
			return nil
		}
		tCtx, cancel := context.WithTimeout(ctx, DefaultPostHookTimeout)
		defer cancel()

		clientID, sessionID, cwd := resolveEventClientAndSession(&e.Event)
		space := b.ResolveSpaceForCWD(cwd)
		cleanInst, hadSecret, _ := RedactAndClassifyBytes(tCtx, []byte(e.Instructions))
		_, _ = b.AppendTrace(tCtx, memory.AppendTraceInput{
			Space:       space,
			SessionID:   sessionID,
			Client:      "dock:" + clientID,
			EventKind:   core.TraceEventPreCompact,
			InputBytes:  []byte(e.Trigger),
			OutputBytes: cleanInst,
			HasSecret:   hadSecret,
			Summary:     "PreCompact checkpoint (" + firstNonEmptyStr(e.Trigger, "auto") + ")",
		})
		return nil
	}
}

func makeStopHandler(b Backend) func(context.Context, *agenthooks.StopEvent) (agenthooks.StopDecision, error) {
	return func(ctx context.Context, e *agenthooks.StopEvent) (agenthooks.StopDecision, error) {
		if b == nil || e.Backfilled {
			return agenthooks.Finish(), nil
		}
		tCtx, cancel := context.WithTimeout(ctx, DefaultPostHookTimeout)
		defer cancel()

		clientID, sessionID, cwd := resolveEventClientAndSession(&e.Event)
		space := b.ResolveSpaceForCWD(cwd)
		userCorpus := collectUserPromptsFromTranscript(e.Provider, e.Session.TranscriptPath)
		if userCorpus != "" {
			dirs := extract.ExtractDirectives(userCorpus, space)
			if len(dirs) > 0 {
				_, _ = b.SaveDirectives(tCtx, clientID, sessionID, dirs, "")
			}
		}
		return agenthooks.Finish(), nil
	}
}

// NewRunner constructs Nektar's Tier-1 universal agenthooks.Runner across all 10 coding-agent providers.
func NewRunner(b Backend) *agenthooks.Runner {
	r := agenthooks.New(
		agenthooks.WithoutMCPResolution(),
		agenthooks.WithoutMCPListFallback(),
		agenthooks.WithPolicy(agenthooks.Policy{
			Fail:        agenthooks.FailOpen,
			Unsupported: agenthooks.Degrade,
			AskFallback: agenthooks.FallbackNoDecision,
		}),
	)
	r.OnSessionStart(makeSessionStartHandler(b))
	r.OnPromptSubmitted(makePromptSubmittedHandler(b))
	r.OnToolPre(makeToolPreHandler(b))
	toolDone := makeToolDoneHandler(b)
	r.OnToolPost(toolDone)
	r.OnToolError(toolDone)
	r.OnCompactPre(makeCompactPreHandler(b))
	r.OnStop(makeStopHandler(b))
	return r
}

func collectUserPromptsFromTranscript(p agenthooks.Provider, transcriptPath string) string {
	tp := strings.TrimSpace(transcriptPath)
	if tp == "" {
		return ""
	}
	entries, err := transcript.ReadFile(p, tp)
	if err != nil || len(entries) == 0 {
		return ""
	}
	var sb strings.Builder
	// Inspect the most recent 20 user entries so long transcripts stay O(1) fast.
	start := 0
	if len(entries) > 60 {
		start = len(entries) - 60
	}
	userCount := 0
	for i := len(entries) - 1; i >= start && userCount < 20; i-- {
		ent := entries[i]
		role := strings.ToLower(strings.TrimSpace(ent.Role))
		typ := strings.ToLower(strings.TrimSpace(ent.Type))
		if role == "user" || role == "human" || typ == "user" || typ == "human" {
			if txt := strings.TrimSpace(ent.Text); txt != "" {
				sb.WriteString(txt)
				sb.WriteByte('\n')
				userCount++
			}
		}
	}
	return sb.String()
}
