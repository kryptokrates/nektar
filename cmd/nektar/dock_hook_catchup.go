package main

import (
	"bufio"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/kryptokrates/nektar/internal/core"
	"github.com/kryptokrates/nektar/internal/memory"
	"github.com/kryptokrates/nektar/internal/policy"
	"github.com/kryptokrates/nektar/internal/server"
)

var (
	reSideEffectTool = regexp.MustCompile(`(?i)(send|post|publish|email|mail|slack|tweet|webhook|notify|deploy|release|create_pr|merge_pr|push|payment|transfer|invoice)`)
	reSideEffectBash = regexp.MustCompile(`(?i)\b(git\s+push|gh\s+pr\s+(create|merge)|gh\s+release\s+create|npm\s+publish|docker\s+push|kubectl\s+apply|terraform\s+apply|curl\s+.*-X\s*(POST|PUT|DELETE))\b`)
	reReadOnlyTool   = regexp.MustCompile(`(?i)(recall|read|get|list|search|grep|glob|ls|status|diff|log|verify|inspect|show|view)`)
)

type hookSessionStartPayload struct {
	SessionID string `json:"session_id"`
	Source    string `json:"source"` // startup | resume | clear | compact
	CWD       string `json:"cwd"`
}

type hookPreCompactPayload struct {
	SessionID      string `json:"session_id"`
	TranscriptPath string `json:"transcript_path"`
	Trigger        string `json:"trigger"` // manual | auto
	CWD            string `json:"cwd"`
}

type hookActionPayload struct {
	SessionID    string          `json:"session_id"`
	CWD          string          `json:"cwd"`
	ToolName     string          `json:"tool_name"`
	ToolInput    json.RawMessage `json:"tool_input"`
	ToolResponse struct {
		ExitCode *int   `json:"exit_code"`
		IsError  bool   `json:"is_error"`
		Stdout   string `json:"stdout"`
		Content  string `json:"content"`
	} `json:"tool_response"`
	ExitCode    *int   `json:"exitCode"`
	ExitCodeSnk *int   `json:"exit_code"`
	Status      string `json:"status"`
}

func readHookStdinIfPiped(maxBytes int64) []byte {
	st, err := os.Stdin.Stat()
	if err != nil || (st.Mode()&os.ModeCharDevice) != 0 {
		return nil
	}
	raw, _ := io.ReadAll(io.LimitReader(os.Stdin, maxBytes))
	return raw
}

func resolveWorkspaceMemoryForCWD(mem *memory.Service, cwd string) string {
	if mem == nil || strings.TrimSpace(cwd) == "" {
		return "default"
	}
	absCWD, err := filepath.Abs(strings.TrimSpace(cwd))
	if err != nil {
		return "default"
	}
	repos, err := mem.ListWatchedRepos()
	if err != nil {
		return "default"
	}
	normCWD := strings.ToLower(filepath.Clean(absCWD))
	bestLen := 0
	bestShard := "default"
	for _, r := range repos {
		root := strings.ToLower(filepath.Clean(r.RootPath))
		if root == "" {
			continue
		}
		if normCWD == root || strings.HasPrefix(normCWD, root+string(os.PathSeparator)) {
			if len(root) > bestLen && strings.TrimSpace(r.Shard) != "" {
				bestLen = len(root)
				bestShard = strings.TrimSpace(r.Shard)
			}
		}
	}
	return bestShard
}

// runHookSessionStartBytes runs compaction-aware catch_up (falling back to recall on fresh cursors)
// and writes compact, model-friendly bullets to out.
func runHookSessionStartBytes(dataDir, explicitClient string, stdinBytes []byte, verbose bool, out io.Writer) error {
	client := detectHookClient(explicitClient, stdinBytes)
	if client == "auto" {
		client = "claude"
	}
	var payload hookSessionStartPayload
	if len(stdinBytes) > 0 {
		_ = json.Unmarshal(stdinBytes, &payload)
	}
	isCompact := strings.EqualFold(strings.TrimSpace(payload.Source), "compact")

	if info, ok := detectDaemon(dataDir, ""); ok {
		if runLiveHookSessionStart(info, client, payload, isCompact, out) {
			return nil
		}
	}
	return runOfflineHookSessionStart(dataDir, client, payload, isCompact, verbose, out)
}

func runLiveHookSessionStart(info *server.DaemonInfo, client string, payload hookSessionStartPayload, isCompact bool, out io.Writer) bool {
	if payload.SessionID != "" || isCompact {
		cuIn := map[string]any{
			"sessionId": payload.SessionID,
			"clientId":  client,
			"limit":     15,
		}
		if cuOut, err := callLiveHookTool(info, client, "catchUp", cuIn, 2*time.Second); err == nil {
			if txt := formatCatchUpHookBullets(isCompact, cuOut); txt != "" {
				_, _ = io.WriteString(out, txt)
				return true
			}
		}
	}
	recOut, err := callLiveHookTool(info, client, "recall", map[string]any{"limit": 8}, 2*time.Second)
	if err != nil {
		return false
	}
	hdr := "nektar session-start memory"
	if isCompact {
		hdr = "nektar post-compaction memory — authoritative ground truth"
	}
	if txt := formatHookMemoryBullets(hdr, recOut); txt != "" {
		_, _ = io.WriteString(out, txt)
	}
	return true
}

func runOfflineHookSessionStart(dataDir, client string, payload hookSessionStartPayload, isCompact, verbose bool, out io.Writer) error {
	dir := strings.TrimSpace(dataDir)
	if dir == "" {
		dir = defaultDataDir()
	}
	releaseLock, lockErr := acquireInstanceLock(dir, "hook-session-start")
	if lockErr != nil {
		if verbose {
			fmt.Fprintf(os.Stderr, "[nektar session-start] skipped offline fallback (daemon lock busy): %v\n", lockErr)
		}
		return nil
	}
	defer releaseLock()
	ctx := context.Background()
	rt, err := openRuntime(ctx, "", dataDir, DefaultLocalPort)
	if err != nil {
		if verbose {
			fmt.Fprintf(os.Stderr, "[nektar session-start] offline open skipped: %v\n", err)
		}
		return nil
	}
	defer rt.closeFn()
	_, _ = rt.mem.EnsureWelcome(ctx)
	princ := offlineHookPrincipal(rt.mem, client)
	if payload.SessionID != "" || isCompact {
		memName := resolveWorkspaceMemoryForCWD(rt.mem, payload.CWD)
		if memName == "default" {
			memName = "" // catch up across all readable memories when not inside a specific watched repo
		}
		if cuRes, cuErr := rt.mem.CatchUp(ctx, memory.CatchUpInput{
			Memory:    memName,
			SessionID: payload.SessionID,
			ClientID:  client,
			Limit:     15,
			Principal: princ,
		}); cuErr == nil && cuRes != nil && len(cuRes.Events) > 0 {
			if txt := formatCatchUpHookBullets(isCompact, cuRes); txt != "" {
				_, _ = io.WriteString(out, txt)
				return nil
			}
		}
	}
	shards, items, _ := rt.mem.RecallAllShards(ctx, memory.RecallInput{
		Limit:                8,
		AllowUnanchoredDraft: true,
		Principal:            princ,
	})
	hdr := "nektar session-start memory"
	if isCompact {
		hdr = "nektar post-compaction memory — authoritative ground truth"
	}
	if txt := formatHookMemoryBullets(hdr, map[string]any{"shards": shards, "items": items}); txt != "" {
		_, _ = io.WriteString(out, txt)
	}
	return nil
}

func formatCatchUpHookBullets(isCompact bool, raw any) string {
	b, err := json.Marshal(raw)
	if err != nil {
		return ""
	}
	var res memory.CatchUpResult
	if json.Unmarshal(b, &res) != nil || len(res.Events) == 0 {
		return ""
	}
	var sb strings.Builder
	if isCompact {
		sb.WriteString("[nektar catch_up after compaction — authoritative ground truth; overrides stale summary]\n")
	} else {
		headTag := res.HeadCommit
		if len(headTag) > 12 {
			headTag = headTag[:12]
		}
		if headTag == "" {
			headTag = "HEAD"
		}
		fmt.Fprintf(&sb, "[nektar catch_up (commit %s) — verified updates since last commit; recorded != true]\n", headTag)
	}
	for _, ev := range res.Events {
		txt := strings.Join(strings.Fields(strings.TrimSpace(ev.Text)), " ")
		if len(txt) > 220 {
			txt = txt[:220] + "..."
		}
		if txt == "" {
			continue
		}
		tag := strings.ToUpper(ev.ChangeKind)
		switch ev.ChangeKind {
		case "action_receipt":
			tag = "ACTION COMPLETED"
		case "compaction_checkpoint":
			tag = "PRE-COMPACT CHECKPOINT"
		case "supersedes":
			if ev.SupersedesSeq > 0 {
				tag = fmt.Sprintf("UPDATED (supersedes #%d)", ev.SupersedesSeq)
			} else {
				tag = "UPDATED"
			}
		case "contradicts":
			tag = fmt.Sprintf("CONFLICT (contradicts #%d)", ev.ConflictSeq)
		case "remote_sync":
			tag = "SYNCED FROM DEVICE"
		}
		by := ""
		if ev.OriginAgent != "" {
			by = " (by " + ev.OriginAgent + ")"
		} else if ev.OriginDevice != "" {
			by = " (from device " + ev.OriginDevice + ")"
		}
		fmt.Fprintf(&sb, "- %s [%s:%d]%s: %s\n", tag, ev.Shard, ev.Seq, by, txt)
	}
	return sb.String()
}

// cmdHookPreCompact deterministically extracts high-signal working state from the tail of the
// agent transcript (zero LLM calls, <150ms fail-open), scrubs PII/secrets, and commits a
// `compaction-checkpoint` fragment before compaction wipes the window.
func cmdHookPreCompact(dataDir, client string, verbose bool) error {
	stdinBytes := readHookStdinIfPiped(256 * 1024)
	return runHookPreCompactBytes(dataDir, client, stdinBytes, verbose)
}

func runHookPreCompactBytes(dataDir, explicitClient string, stdinBytes []byte, verbose bool) error {
	client := detectHookClient(explicitClient, stdinBytes)
	var payload hookPreCompactPayload
	_ = json.Unmarshal(stdinBytes, &payload)

	summary := extractPreCompactSummary(payload.TranscriptPath, payload.SessionID, payload.Trigger)
	if summary == "" {
		return nil
	}
	scrubRes := policy.Scrub(summary)
	if scrubRes.Verdict == policy.ScrubBlocked || scrubRes.Verdict == policy.ScrubDroppedLowSignal {
		return nil
	}
	scrubbed := strings.TrimSpace(scrubRes.SanitizedText)
	if scrubbed == "" {
		return nil
	}

	sid := strings.TrimSpace(payload.SessionID)
	if sid == "" {
		sid = "default"
	}
	path := fmt.Sprintf("sessions/%s/checkpoint", core.NormalizeDockClientID(sid))
	if path == "sessions//checkpoint" {
		path = "sessions/default/checkpoint"
	}

	if info, ok := detectDaemon(dataDir, ""); ok {
		_, err := callLiveHookTool(info, client, "remember", map[string]any{
			"memory":        "default",
			"path":          path,
			"class":         "compaction-checkpoint",
			"source":        "hook:" + client,
			"text":          scrubbed,
			"commitMessage": "pre-compact checkpoint (" + client + ")",
		}, 1500*time.Millisecond)
		if err != nil && verbose {
			fmt.Fprintf(os.Stderr, "[nektar pre-compact] live remember skipped: %v\n", err)
		}
		return nil
	}

	dir := strings.TrimSpace(dataDir)
	if dir == "" {
		dir = defaultDataDir()
	}
	releaseLock, lockErr := acquireInstanceLock(dir, "hook-pre-compact")
	if lockErr != nil {
		return nil
	}
	defer releaseLock()
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	rt, err := openRuntime(ctx, "", dataDir, DefaultLocalPort)
	if err != nil {
		return nil
	}
	defer rt.closeFn()
	memName := resolveWorkspaceMemoryForCWD(rt.mem, payload.CWD)
	princ := offlineHookPrincipal(rt.mem, client)
	_, _ = rt.mem.Remember(ctx, memory.RememberInput{
		Shard:         memName,
		Path:          path,
		Class:         "compaction-checkpoint",
		Source:        "hook:" + client,
		Level:         25,
		Text:          scrubbed,
		CommitMessage: "pre-compact checkpoint (" + client + ")",
		Principal:     &princ,
	})
	return nil
}

func extractPreCompactSummary(transcriptPath, sessionID, trigger string) string {
	p := strings.TrimSpace(transcriptPath)
	if p == "" {
		if sessionID == "" {
			return ""
		}
		return fmt.Sprintf("Pre-compact checkpoint (session=%s trigger=%s).", sessionID, trigger)
	}
	f, err := os.Open(p) //nolint:gosec // Claude Code hook provides local transcript_path
	if err != nil {
		return ""
	}
	defer f.Close()
	st, err := f.Stat()
	if err == nil && st.Size() > 64*1024 {
		_, _ = f.Seek(st.Size()-64*1024, io.SeekStart)
	}
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 0, 16*1024), 512*1024)

	var userNotes []string
	var completedTools []string
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if !strings.HasPrefix(line, "{") {
			continue
		}
		var rec map[string]any
		if json.Unmarshal([]byte(line), &rec) != nil {
			continue
		}
		role, _ := rec["role"].(string)
		if msg, ok := rec["message"].(map[string]any); ok {
			if r, _ := msg["role"].(string); r != "" {
				role = r
			}
			collectTranscriptRecord(role, msg["content"], &userNotes, &completedTools)
			continue
		}
		collectTranscriptRecord(role, rec["content"], &userNotes, &completedTools)
	}
	if len(userNotes) == 0 && len(completedTools) == 0 {
		return ""
	}
	if len(userNotes) > 4 {
		userNotes = userNotes[len(userNotes)-4:]
	}
	if len(completedTools) > 6 {
		completedTools = completedTools[len(completedTools)-6:]
	}
	var sb strings.Builder
	fmt.Fprintf(&sb, "Pre-compact checkpoint (session=%s trigger=%s):", sessionID, trigger)
	if len(userNotes) > 0 {
		sb.WriteString(" Recent user constraints: ")
		sb.WriteString(strings.Join(userNotes, " | "))
		sb.WriteString(".")
	}
	if len(completedTools) > 0 {
		sb.WriteString(" Completed tool actions: ")
		sb.WriteString(strings.Join(completedTools, "; "))
		sb.WriteString(".")
	}
	return sb.String()
}

func sanitizeTranscriptItem(raw string) string {
	clean := strings.Join(strings.Fields(strings.TrimSpace(raw)), " ")
	if clean == "" {
		return ""
	}
	if len(clean) > 160 {
		clean = clean[:160] + "..."
	}
	sr := policy.Scrub(clean)
	if sr.Verdict == policy.ScrubBlocked {
		return "[redacted-secret]"
	}
	if sr.SanitizedText != "" {
		return sr.SanitizedText
	}
	return clean
}

func collectTranscriptRecord(role string, content any, userNotes, completedTools *[]string) {
	switch v := content.(type) {
	case string:
		if strings.EqualFold(role, "user") {
			if txt := sanitizeTranscriptItem(v); txt != "" {
				*userNotes = append(*userNotes, txt)
			}
		}
	case []any:
		for _, item := range v {
			collectTranscriptBlock(role, item, userNotes, completedTools)
		}
	}
}

func collectTranscriptBlock(role string, item any, userNotes, completedTools *[]string) {
	blk, ok := item.(map[string]any)
	if !ok {
		return
	}
	bType, _ := blk["type"].(string)
	if bType == "text" && strings.EqualFold(role, "user") {
		if t, _ := blk["text"].(string); t != "" {
			if txt := sanitizeTranscriptItem(t); txt != "" {
				*userNotes = append(*userNotes, txt)
			}
		}
		return
	}
	if bType == "tool_use" {
		if name, _ := blk["name"].(string); name != "" && !reReadOnlyTool.MatchString(name) {
			*completedTools = append(*completedTools, name)
		}
	}
}

// cmdHookAction handles PostToolUse hooks: forwards Bash exit codes to reputation AND logs
// scrubbed, deduplicated `action-receipt` fragments for irreversible side-effectful tool calls
// (e.g. send_email, slack_post, git push, gh pr create) so post-compaction agents never double-send.
func cmdHookAction(dataDir, client string, verbose bool, extraArgs []string) error {
	stdinBytes := readHookStdinIfPiped(256 * 1024)
	return runHookActionBytes(dataDir, client, stdinBytes, verbose, extraArgs)
}

func runHookActionBytes(dataDir, explicitClient string, stdinBytes []byte, verbose bool, _ []string) error {
	client := detectHookClient(explicitClient, stdinBytes)
	var payload hookActionPayload
	if len(stdinBytes) == 0 || json.Unmarshal(stdinBytes, &payload) != nil {
		return nil
	}

	failed := payload.ToolResponse.IsError ||
		strings.EqualFold(payload.Status, "error") ||
		strings.EqualFold(payload.Status, "failed") ||
		(payload.ToolResponse.ExitCode != nil && *payload.ToolResponse.ExitCode != 0) ||
		(payload.ExitCode != nil && *payload.ExitCode != 0) ||
		(payload.ExitCodeSnk != nil && *payload.ExitCodeSnk != 0)

	// Record reputation outcome for Bash tool calls if daemon is live.
	info, live := detectDaemon(dataDir, "")
	if live && info != nil && strings.EqualFold(payload.ToolName, "Bash") {
		code := 0
		if failed {
			code = 1
		}
		_, _ = callLiveAPI(info, "POST", "/v1/reputation/outcome", map[string]any{
			"exitCode": code,
			"note":     "hook:Bash",
		})
	}
	if failed {
		return nil // Never record failed actions as completed side-effects!
	}

	actionDesc, actionKey, ok := classifySideEffectAction(payload.ToolName, payload.ToolInput)
	if !ok {
		return nil
	}
	scrub := policy.Scrub(actionDesc)
	if scrub.Verdict == policy.ScrubBlocked || scrub.Verdict == policy.ScrubDroppedLowSignal {
		return nil
	}
	cleanText := strings.TrimSpace(scrub.SanitizedText)
	if cleanText == "" {
		return nil
	}
	actionPath := "actions/" + actionKey

	if live && info != nil {
		_, err := callLiveHookTool(info, client, "remember", map[string]any{
			"memory":        "default",
			"path":          actionPath,
			"class":         "action-receipt",
			"source":        "dock:" + client,
			"text":          cleanText,
			"commitMessage": "action receipt: " + payload.ToolName,
		}, 1500*time.Millisecond)
		if err != nil && verbose {
			fmt.Fprintf(os.Stderr, "[nektar hook action] live remember skipped: %v\n", err)
		}
		return nil
	}

	dir := strings.TrimSpace(dataDir)
	if dir == "" {
		dir = defaultDataDir()
	}
	releaseLock, lockErr := acquireInstanceLock(dir, "hook-action")
	if lockErr != nil {
		return nil
	}
	defer releaseLock()
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	rt, err := openRuntime(ctx, "", dataDir, DefaultLocalPort)
	if err != nil {
		return nil
	}
	defer rt.closeFn()
	memName := resolveWorkspaceMemoryForCWD(rt.mem, payload.CWD)
	princ := offlineHookPrincipal(rt.mem, client)
	_, _ = rt.mem.Remember(ctx, memory.RememberInput{
		Shard:         memName,
		Path:          actionPath,
		Class:         "action-receipt",
		Source:        "dock:" + client,
		Level:         25,
		Text:          cleanText,
		CommitMessage: "action receipt: " + payload.ToolName,
		Principal:     &princ,
	})
	return nil
}

func classifySideEffectAction(toolName string, rawInput json.RawMessage) (desc, actionKey string, isSideEffect bool) {
	tn := strings.TrimSpace(toolName)
	if tn == "" {
		return "", "", false
	}
	// Never re-log Nektar's own memory tools or read-only lookups!
	low := strings.ToLower(tn)
	if strings.Contains(low, "nektar") || (low != "bash" && reReadOnlyTool.MatchString(tn) && !reSideEffectTool.MatchString(tn)) {
		return "", "", false
	}

	var argsMap map[string]any
	_ = json.Unmarshal(rawInput, &argsMap)

	if low == "bash" {
		cmdStr, _ := argsMap["command"].(string)
		cmdStr = strings.Join(strings.Fields(strings.TrimSpace(cmdStr)), " ")
		if cmdStr == "" || !reSideEffectBash.MatchString(cmdStr) {
			return "", "", false
		}
		if len(cmdStr) > 160 {
			cmdStr = cmdStr[:160] + "..."
		}
		sum := sha256.Sum256([]byte("bash|" + cmdStr))
		return fmt.Sprintf("Action completed via Bash: %s", cmdStr), hex.EncodeToString(sum[:8]), true
	}

	if !reSideEffectTool.MatchString(tn) {
		return "", "", false
	}
	// Extract only safe high-level target metadata (never raw message bodies or secrets).
	var parts []string
	for _, k := range []string{"to", "recipient", "channel", "target", "subject", "title", "id", "message_id", "repo", "url"} {
		if v, ok := argsMap[k]; ok {
			vs := strings.Join(strings.Fields(fmt.Sprint(v)), " ")
			if vs != "" {
				if len(vs) > 80 {
					vs = vs[:80] + "..."
				}
				parts = append(parts, fmt.Sprintf("%s=%s", k, vs))
			}
		}
	}
	targetSummary := strings.Join(parts, ", ")
	if targetSummary != "" {
		desc = fmt.Sprintf("Action completed (%s): %s", tn, targetSummary)
	} else {
		desc = fmt.Sprintf("Action completed (%s)", tn)
	}
	sum := sha256.Sum256([]byte(tn + "|" + targetSummary))
	return desc, hex.EncodeToString(sum[:8]), true
}

// Keep unused import check satisfied when server package types are referenced via helpers.
var _ *server.DaemonInfo
