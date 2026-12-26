package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/kryptokrates/nektar-core/memengine"
	"github.com/kryptokrates/nektar-core/sysutil"
)

// NormalizeProviderToHarness maps agenthooks provider IDs and aliases to canonical Nektar harness IDs.
func NormalizeProviderToHarness(raw string) string {
	s := strings.ToLower(strings.TrimSpace(raw))
	switch s {
	case "claude-code", "claudecode", "claude":
		return "claude"
	case "cursor":
		return "cursor"
	case "codex", "codex-cli", "codexcli":
		return "codex"
	case "gemini", "gemini-cli", "geminicli":
		return "gemini"
	case "antigravity", "agy":
		return "antigravity"
	case "hermes", "hermes-agent":
		return "hermes"
	case "openclaw", "open-claw", "openbot", "open-bot":
		return "openclaw"
	case "copilot-cli", "copilot":
		return "copilot"
	case "vscode-copilot", "vscode":
		return "vscode"
	case "windsurf":
		return "windsurf"
	case "devin":
		return "devin"
	default:
		return s
	}
}

// NormalizeHarnessToProvider maps canonical Nektar harness IDs to agenthooks provider IDs.
func NormalizeHarnessToProvider(client string) string {
	switch NormalizeProviderToHarness(client) {
	case "", "auto", "claude":
		return "claude-code"
	case "copilot":
		return "copilot-cli"
	case "vscode":
		return "vscode-copilot"
	default:
		return NormalizeProviderToHarness(client)
	}
}

// ResolveWorkspaceSpaceForCWD resolves the active repository's project/<slug> Space (or personal).
func ResolveWorkspaceSpaceForCWD(cwd string) string {
	dir := strings.TrimSpace(cwd)
	if dir == "" {
		dir, _ = os.Getwd()
	}
	if root := memengine.FindProjectRoot(dir); root != "" {
		if slug := memengine.ProjectSlug(root); slug != "" {
			return memengine.ProjectSpacePrefix + slug
		}
	}
	return memengine.PersonalSpace
}

// ClassifyHookEvent distinguishes pre-tool Rules events from lifecycle Memory events.
func ClassifyHookEvent(explicitEvent string, cleanJSON []byte) (eventName string, isPreTool bool) {
	var env struct {
		HookEventName    string          `json:"hook_event_name"`
		HookEventNameAlt string          `json:"hookEventName"`
		Event            string          `json:"event"`
		ToolName         string          `json:"tool_name"`
		ToolCall         json.RawMessage `json:"toolCall"`
		Command          string          `json:"command"`
		ToolResponse     json.RawMessage `json:"tool_response"`
		ToolResult       json.RawMessage `json:"tool_result"`
		FinalMessage     string          `json:"final_message"`
		Prompt           string          `json:"prompt"`
	}
	_ = json.Unmarshal(cleanJSON, &env)
	ev := sysutil.FirstNonEmpty(strings.TrimSpace(explicitEvent), strings.TrimSpace(env.HookEventName), strings.TrimSpace(env.HookEventNameAlt), strings.TrimSpace(env.Event))
	switch strings.ToLower(ev) {
	case "pretooluse", "pre_tool_use", "beforetool", "beforeshellexecution", "beforemcpexecution",
		"pre_tool_call", "pre_run_command", "pre_write_code", "pre_mcp_tool_use":
		return ev, true
	case "sessionstart", "session_start", "on_session_start", "on_session_open",
		"userpromptsubmit", "user_prompt_submit", "beforesubmitprompt", "beforeagent", "pre_llm_call",
		"posttooluse", "post_tool_use", "post_tool_call", "posttoolusefailure", "aftertool",
		"precompact", "pre_compact", "precompress", "post_compaction",
		"stop", "afteragent", "on_session_end", "on_session_finalize", "subagentstop", "subagent_stop":
		return ev, false
	}
	if ev == "" {
		hasToolCall := len(bytes.TrimSpace(env.ToolCall)) > 0 && string(bytes.TrimSpace(env.ToolCall)) != "null"
		hasToolResp := (len(bytes.TrimSpace(env.ToolResponse)) > 0 && string(bytes.TrimSpace(env.ToolResponse)) != "null") ||
			(len(bytes.TrimSpace(env.ToolResult)) > 0 && string(bytes.TrimSpace(env.ToolResult)) != "null")
		if !hasToolResp && (strings.TrimSpace(env.ToolName) != "" || hasToolCall || (strings.TrimSpace(env.Command) != "" && env.Prompt == "" && env.FinalMessage == "")) {
			return "PreToolUse", true
		}
	}
	return ev, false
}

func isLatencyCriticalPreTurnEvent(ev string) bool {
	switch strings.ToLower(strings.TrimSpace(ev)) {
	case "sessionstart", "session_start", "on_session_start", "on_session_open",
		"userpromptsubmit", "user_prompt_submit", "beforesubmitprompt", "beforeagent", "pre_llm_call":
		return true
	default:
		return false
	}
}

// ForwardLifecycleHookHTTP forwards a lifecycle hook event to warm loopback `POST /v1/hooks/event` fail-open.
func ForwardLifecycleHookHTTP(compURL, compTok, harness, eventName string, cleanJSON []byte, stdout io.Writer) error {
	compURL = strings.TrimRight(strings.TrimSpace(compURL), "/")
	emitFallback := func() error {
		if harness != "codex" && harness != "windsurf" {
			_, _ = fmt.Fprintln(stdout, "{}")
		}
		return nil
	}
	if compURL == "" || !sysutil.IsLoopbackEndpointURL(compURL) {
		return emitFallback()
	}
	budget := 1400 * time.Millisecond
	if isLatencyCriticalPreTurnEvent(eventName) {
		budget = 480 * time.Millisecond
	}
	ctx, cancel := context.WithTimeout(context.Background(), budget)
	defer cancel()

	q := url.Values{}
	q.Set("provider", NormalizeHarnessToProvider(harness))
	if strings.TrimSpace(eventName) != "" {
		q.Set("event", strings.TrimSpace(eventName))
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, compURL+"/v1/hooks/event?"+q.Encode(), bytes.NewReader(cleanJSON))
	if err != nil {
		return emitFallback()
	}
	req.Header.Set("Content-Type", "application/json")
	if strings.TrimSpace(compTok) != "" {
		req.Header.Set("Authorization", "Bearer "+strings.TrimSpace(compTok))
	}
	if harness != "" {
		req.Header.Set("X-Nektar-Client", harness)
	}
	resp, err := (&http.Client{Timeout: budget}).Do(req) //nolint:gosec // verified loopback companion URL
	if err != nil {
		return emitFallback()
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return emitFallback()
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, 2<<20))
	if err != nil {
		return emitFallback()
	}
	if trimmed := bytes.TrimSpace(body); len(trimmed) > 0 {
		_, _ = fmt.Fprintln(stdout, string(trimmed))
	}
	return nil
}

// PrefetchACPContextHTTP recalls up to 1,800 B of relevant project Context notes over loopback HTTP.
func PrefetchACPContextHTTP(compURL, compTok, clientID, cwd, promptText string) string {
	compURL = strings.TrimRight(strings.TrimSpace(compURL), "/")
	if compURL == "" || !sysutil.IsLoopbackEndpointURL(compURL) {
		return ""
	}
	space := ResolveWorkspaceSpaceForCWD(cwd)
	bodyBytes, err := json.Marshal(map[string]any{
		"query": promptText, "space": space, "cwd": cwd, "limit": 4,
	})
	if err != nil {
		return ""
	}
	ctx, cancel := context.WithTimeout(context.Background(), 220*time.Millisecond)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, compURL+"/v1/recall", bytes.NewReader(bodyBytes))
	if err != nil {
		return ""
	}
	req.Header.Set("Content-Type", "application/json")
	if strings.TrimSpace(compTok) != "" {
		req.Header.Set("Authorization", "Bearer "+strings.TrimSpace(compTok))
	}
	if clientID != "" {
		req.Header.Set("X-Nektar-Client", clientID)
	}
	resp, err := (&http.Client{Timeout: 220 * time.Millisecond}).Do(req) //nolint:gosec // verified loopback companion URL
	if err != nil {
		return ""
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return ""
	}
	var res struct {
		Fragments []struct {
			Shard string `json:"shard"`
			Seq   int64  `json:"seq"`
			Text  string `json:"text"`
		} `json:"fragments"`
	}
	if json.NewDecoder(io.LimitReader(resp.Body, 64<<10)).Decode(&res) != nil || len(res.Fragments) == 0 {
		return ""
	}
	var b strings.Builder
	b.WriteString("[Nektar Project Memory]\n")
	for _, f := range res.Fragments {
		txt := strings.TrimSpace(f.Text)
		if txt == "" {
			continue
		}
		line := fmt.Sprintf("- (%s#%d) %s\n", f.Shard, f.Seq, txt)
		if b.Len()+len(line) > 1800 {
			break
		}
		b.WriteString(line)
	}
	if b.Len() <= len("[Nektar Project Memory]\n") {
		return ""
	}
	return strings.TrimSpace(b.String())
}

// PublicSafetyItem represents one normalized tool action (or AST sub-action) for base Public guardrail checks.
type PublicSafetyItem struct {
	RawTool   string
	ToolClass string
	Target    string
}

// DiscoverLoopbackJudgeTokens collects local loopback bearer tokens for base Public safety checks,
// prioritizing operator-token so contextAttrs evaluation succeeds on the first RTT.
func DiscoverLoopbackJudgeTokens(targetServer, explicitToken string) []string {
	var out []string
	add := func(s string) {
		v := strings.TrimSpace(s)
		if v == "" {
			return
		}
		for _, ex := range out {
			if ex == v {
				return
			}
		}
		out = append(out, v)
	}
	netDir := "main"
	if strings.Contains(targetServer, ":18430") || strings.EqualFold(strings.TrimSpace(os.Getenv("NEKTAR_NETWORK")), "test") || strings.EqualFold(strings.TrimSpace(os.Getenv("NEKTAR_NETWORK")), "testnet") {
		netDir = "test"
	}
	var bases []string
	if envDir := strings.TrimSpace(os.Getenv("NEKTAR_DATA_DIR")); envDir != "" {
		bases = append(bases, envDir)
	}
	if home, _ := os.UserHomeDir(); home != "" {
		bases = append(bases, filepath.Join(home, ".nektar", netDir))
	}
	for _, base := range bases {
		if b, err := os.ReadFile(filepath.Join(base, "operator-token")); err == nil { //nolint:gosec // local loopback operator token
			add(string(b))
		}
	}
	add(os.Getenv("NEKTAR_HTTP_TOKEN"))
	for _, base := range bases {
		for _, fn := range []string{"dock-token", "http-token"} {
			if b, err := os.ReadFile(filepath.Join(base, fn)); err == nil { //nolint:gosec // local loopback token file
				add(string(b))
			}
		}
		if b, err := os.ReadFile(filepath.Join(base, "daemon.json")); err == nil { //nolint:gosec // local daemon discovery file
			var info map[string]any
			if json.Unmarshal(b, &info) == nil {
				for _, k := range []string{"dockToken", "authToken", "token"} {
					if v, _ := info[k].(string); v != "" {
						add(v)
					}
				}
			}
		}
	}
	add(explicitToken)
	return out
}

// EvaluateLoopbackPublicSafetyHTTP checks base Public (maxTier=0) prohibitions on a live loopback Judge
// daemon when an agent has not yet enrolled a holder-bound BRC-104 .cred.json. Fails open ONLY when the
// daemon is offline or unauthenticated in default Guardrail posture; blocks immediately on DENIED.
func EvaluateLoopbackPublicSafetyHTTP(targetServer string, tokens, shards []string, harness string, items []PublicSafetyItem) (blocked bool, reason, receipt string) {
	baseURL := strings.TrimRight(strings.TrimSpace(targetServer), "/")
	if baseURL == "" || !sysutil.IsLoopbackEndpointURL(baseURL) || len(items) == 0 {
		return false, "", ""
	}
	authList := tokens
	if len(authList) == 0 {
		authList = []string{""}
	}
	hc := &http.Client{Timeout: 2 * time.Second}
	seenShard := map[string]bool{}
	for _, rawShard := range shards {
		shard := strings.TrimSpace(rawShard)
		if shard == "" || seenShard[strings.ToLower(shard)] {
			continue
		}
		seenShard[strings.ToLower(shard)] = true
		for _, it := range items {
			atomTarget := it.Target
			if len(atomTarget) > 2048 {
				atomTarget = atomTarget[:2048]
			}
			qP, _ := json.Marshal("public")
			qC, _ := json.Marshal(it.ToolClass)
			qT, _ := json.Marshal(atomTarget)
			bodyBytes, err := json.Marshal(map[string]any{
				"ledger":               shard,
				"shard":                shard,
				"maxTier":              0,
				"queryAtom":            fmt.Sprintf("allow_tool(%s, %s, %s)", qP, qC, qT),
				"prohibitionQueryAtom": fmt.Sprintf("forbid_tool(%s, %s, %s)", qP, qC, qT),
				"contextAttrs": map[string]string{
					"gate_harness":    harness,
					"gate_tool_name":  it.RawTool,
					"gate_tool_class": it.ToolClass,
					"gate_target":     it.Target,
				},
				"includeBundle": false,
			})
			if err != nil {
				continue
			}
			for _, tok := range authList {
				ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
				req, rErr := http.NewRequestWithContext(ctx, http.MethodPost, baseURL+"/v1/tools/adjudicate", bytes.NewReader(bodyBytes))
				if rErr != nil {
					cancel()
					break
				}
				req.Header.Set("Content-Type", "application/json")
				req.Header.Set("Accept", "application/json")
				if tok != "" {
					req.Header.Set("Authorization", "Bearer "+tok)
				}
				resp, dErr := hc.Do(req) //nolint:gosec // strictly validated loopback Judge URL
				if dErr != nil {
					cancel()
					return false, "", ""
				}
				rawResp, _ := io.ReadAll(io.LimitReader(resp.Body, 256<<10))
				_ = resp.Body.Close()
				cancel()
				lowErr := strings.ToLower(string(rawResp))
				if resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden ||
					strings.Contains(lowErr, "err_operator_required") || strings.Contains(lowErr, "credential") {
					continue
				}
				if resp.StatusCode != http.StatusOK {
					break
				}
				var adj struct {
					Verdict        string `json:"verdict"`
					ReceiptToken   string `json:"receiptToken"`
					Receipt        string `json:"receipt"`
					ILangEscalated bool   `json:"ilangEscalated"`
					EscalationID   string `json:"escalationId"`
				}
				if json.Unmarshal(rawResp, &adj) != nil {
					break
				}
				recTok := sysutil.FirstNonEmpty(strings.TrimSpace(adj.ReceiptToken), strings.TrimSpace(adj.Receipt))
				if adj.ILangEscalated {
					return true, fmt.Sprintf("Held for Operator Confirmation (%s)", strings.TrimSpace(adj.EscalationID)), recTok
				}
				if strings.EqualFold(strings.TrimSpace(adj.Verdict), "DENIED") {
					return true, fmt.Sprintf("DENIED by Rules %q for %s(%q)", shard, it.ToolClass, it.Target), recTok
				}
				break
			}
		}
	}
	return false, "", ""
}

// ReadAgentOptOuts loads user-disconnected agent IDs from <dataDir>/AGENT_OPTOUTS.
func ReadAgentOptOuts(dataDir string) map[string]bool {
	out := make(map[string]bool)
	dir := strings.TrimSpace(dataDir)
	if dir == "" {
		return out
	}
	raw, err := os.ReadFile(filepath.Join(dir, "AGENT_OPTOUTS")) //nolint:gosec // local data-dir opt-out file
	if err != nil {
		return out
	}
	for ln := range strings.SplitSeq(string(raw), "\n") {
		if id := strings.ToLower(strings.TrimSpace(ln)); id != "" && !strings.HasPrefix(id, "#") {
			out[id] = true
		}
	}
	return out
}

// SetAgentOptOut updates <dataDir>/AGENT_OPTOUTS when a user disconnects or reconnects an AI app.
func SetAgentOptOut(dataDir, agentID string, optedOut bool) {
	id := strings.ToLower(strings.TrimSpace(agentID))
	dir := strings.TrimSpace(dataDir)
	if id == "" || dir == "" {
		return
	}
	p := filepath.Join(dir, "AGENT_OPTOUTS")
	cur := ReadAgentOptOuts(dir)
	if optedOut {
		cur[id] = true
	} else {
		delete(cur, id)
	}
	if len(cur) == 0 {
		_ = os.Remove(p)
		return
	}
	var lines []string
	for k := range cur {
		lines = append(lines, k)
	}
	_ = os.MkdirAll(dir, 0o700)
	_ = os.WriteFile(p, []byte(strings.Join(lines, "\n")+"\n"), 0o600)
}
