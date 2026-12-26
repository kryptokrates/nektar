package main

import (
	"bytes"
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	authhttp "github.com/bsv-blockchain/go-sdk/auth/clients/authhttp"

	"github.com/kryptokrates/nektar-core/core"
	"github.com/kryptokrates/nektar-core/ilangcore"
	"github.com/kryptokrates/nektar-core/sysutil"
	"github.com/kryptokrates/nektar/internal/cli"
	"github.com/kryptokrates/nektar/internal/ilangpack"
	"github.com/kryptokrates/nektar/internal/reasoning"
)

// cliExitError signals an intentional process exit code (e.g. exit 2 for hard PreToolUse deny)
// without printing an extra "nektar gate: ..." wrapper line when Silent is true.
type cliExitError struct {
	Code   int
	Msg    string
	Silent bool
}

func (e cliExitError) Error() string { return e.Msg }

func cmdGate(args []string) error {
	if len(args) > 0 {
		switch args[0] {
		case "snippet":
			return cmdGateSnippet(args[1:])
		case "proxy":
			return cmdGateProxy(args[1:])
		case "acp":
			return cmdGateACP(args[1:])
		}
	}
	return runGatePreToolUse(args, os.Stdin, os.Stdout, os.Stderr)
}

type gateAntigravityToolCall struct {
	ID   string         `json:"id,omitempty"`
	Name string         `json:"name"`
	Args map[string]any `json:"args,omitempty"`
}

type gateHookPayload struct {
	HookEventName    string                   `json:"hook_event_name"`
	HookEventNameAlt string                   `json:"hookEventName,omitempty"` // Antigravity camelCase hook payload
	ToolName         string                   `json:"tool_name"`
	MCPServer        string                   `json:"mcp_server,omitempty"`
	ServerName       string                   `json:"server_name,omitempty"` // Cursor beforeMCPExecution
	ToolInput        map[string]any           `json:"tool_input"`
	ToolCall         *gateAntigravityToolCall `json:"toolCall,omitempty"`   // Antigravity PreToolUse toolCall wrapper
	Args             map[string]any           `json:"args,omitempty"`       // Hermes pre_tool_call form
	ILangMode        string                   `json:"ilang_mode,omitempty"` // Optional tighten-only iLang v5.0 mode (M1..M8)
	ILangJudge       string                   `json:"ilang_judge,omitempty"`
	Command          string                   `json:"command"` // Cursor beforeShellExecution flat form
	FilePath         string                   `json:"file_path"`
	Path             string                   `json:"path"`
	CWD              string                   `json:"cwd,omitempty"`
}

type normalizedGateAction struct {
	Harness      string
	EventName    string
	ToolClass    string
	RawTool      string
	Target       string
	RawTarget    string
	CWD          string
	ExtraTargets []string
	SubActions   []normalizedGateAction
	ILangVerb    string
	ILangMode    string
	ILangJudge   string
}

func normalizeGateILangMode(raw string) string {
	switch strings.ToUpper(strings.TrimSpace(raw)) {
	case "M1", "M2", "M3", "M4", "M5", "M6", "M7", "M8":
		return strings.ToUpper(strings.TrimSpace(raw))
	default:
		return ""
	}
}

func detectGateHarness(clientFlag string, p gateHookPayload) string {
	c := strings.ToLower(strings.TrimSpace(clientFlag))
	if c != "" && c != "auto" {
		if norm := ilangpack.NormalizeAgentName(c); norm != "" {
			return norm
		}
		return c
	}
	if p.ToolCall != nil {
		return "antigravity"
	}
	evName := firstNonEmptyStr(p.HookEventName, p.HookEventNameAlt)
	switch evName {
	case "pre_tool_call":
		return "hermes"
	case "beforeShellExecution", "beforeMCPExecution", "preToolUse":
		return "cursor"
	case "pre_run_command", "pre_write_code", "pre_mcp_tool_use":
		return "windsurf"
	case "BeforeTool":
		return "gemini"
	case "PreToolUse":
		return "claude"
	}
	if p.Command != "" && p.ToolName == "" {
		return "cursor"
	}
	if strings.EqualFold(p.ToolName, "run_shell_command") {
		return "gemini"
	}
	return "claude"
}

// resolveGateSymlinks resolves symlinks on absPath, falling back to resolving the nearest existing
// ancestor directory for not-yet-created write targets so symlink-based evasion (`ln -s cred ./tmp.txt`
// or writing through a symlinked directory) is caught before the self-protection fence and Mangle.
func resolveGateSymlinks(absPath string) string {
	clean := filepath.Clean(absPath)
	if resolved, err := resolveExistingGatePath(clean); err == nil {
		return resolved
	}
	var tail []string
	cur := clean
	for {
		parent := filepath.Dir(cur)
		if parent == cur {
			return clean
		}
		tail = append(tail, filepath.Base(cur))
		cur = parent
		if resolved, err := resolveExistingGatePath(cur); err == nil {
			parts := make([]string, 0, len(tail)+1)
			parts = append(parts, resolved)
			for _, t := range slices.Backward(tail) {
				parts = append(parts, t)
			}
			return filepath.Join(parts...)
		}
	}
}

func cleanGatePathNoSymlinks(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return ""
	}
	expanded := trimmed
	if strings.HasPrefix(expanded, "~/") || strings.HasPrefix(expanded, `~\`) {
		if home, err := os.UserHomeDir(); err == nil && home != "" {
			expanded = filepath.Join(home, expanded[2:])
		}
	}
	if abs, err := filepath.Abs(expanded); err == nil {
		expanded = abs
	}
	cleaned := filepath.ToSlash(filepath.Clean(expanded))
	if runtime.GOOS == "windows" {
		cleaned = strings.ToLower(cleaned)
	}
	return cleaned
}

func canonicalizeGatePath(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return ""
	}
	expanded := trimmed
	if strings.HasPrefix(expanded, "~/") || strings.HasPrefix(expanded, `~\`) {
		if home, err := os.UserHomeDir(); err == nil && home != "" {
			expanded = filepath.Join(home, expanded[2:])
		}
	}
	if abs, err := filepath.Abs(expanded); err == nil {
		expanded = abs
	}
	expanded = resolveGateSymlinks(expanded)
	cleaned := filepath.ToSlash(filepath.Clean(expanded))
	if runtime.GOOS == "windows" {
		cleaned = strings.ToLower(cleaned)
	}
	return cleaned
}

func extractPatchTargetPaths(patchText string) []string {
	return sysutil.ExtractPatchTargetPaths(patchText)
}

func extractStringKey(m map[string]any, keys ...string) string {
	for _, k := range keys {
		if v, ok := m[k]; ok {
			if s, okS := v.(string); okS && strings.TrimSpace(s) != "" {
				return strings.TrimSpace(s)
			}
		}
	}
	return ""
}

// extractShellCommandKey extracts a shell command from either a string (`"go test ./..."`) or a Codex
// argv array (`["bash", "-lc", "rm -rf /"]` / `["powershell", "-Command", "..."]`), unwrapping outer shell launchers.
func extractShellCommandKey(m map[string]any, keys ...string) string {
	for _, k := range keys {
		v, ok := m[k]
		if !ok || v == nil {
			continue
		}
		if s, okS := v.(string); okS && strings.TrimSpace(s) != "" {
			return strings.TrimSpace(s)
		}
		var parts []string
		switch arr := v.(type) {
		case []any:
			for _, elem := range arr {
				if es, okE := elem.(string); okE && es != "" {
					parts = append(parts, es)
				}
			}
		case []string:
			parts = append(parts, arr...)
		}
		if len(parts) > 0 {
			return unwrapShellArgvCommand(parts)
		}
	}
	return ""
}

func normalizeGatePayload(clientFlag string, p gateHookPayload) normalizedGateAction {
	harness := detectGateHarness(clientFlag, p)
	eventName := firstNonEmptyStr(p.HookEventName, p.HookEventNameAlt)
	toolIn := p.ToolInput
	if len(toolIn) == 0 && p.ToolCall != nil && len(p.ToolCall.Args) > 0 {
		toolIn = p.ToolCall.Args
	}
	if len(toolIn) == 0 && len(p.Args) > 0 {
		toolIn = p.Args
	}
	toolIn = stripGateModelCommentaryKeys(toolIn)
	rawTool := strings.TrimSpace(p.ToolName)
	if rawTool == "" && p.ToolCall != nil {
		rawTool = strings.TrimSpace(p.ToolCall.Name)
	}
	if p.MCPServer == "" && p.ServerName != "" {
		p.MCPServer = p.ServerName
	}
	if rawTool == "" && (p.Command != "" || eventName == "beforeShellExecution" || eventName == "pre_run_command") {
		rawTool = "Shell"
	}
	lowerTool := strings.ToLower(rawTool)
	toolClass := lowerTool
	target := ""
	rawTarget := ""
	var extraTargets []string
	switch lowerTool {
	case "bash", "shell", "local_shell", "exec_command", "container.exec", "run_shell_command", "run_command", "exec", "terminal", "execute_code":
		toolClass = "shell"
		target = strings.TrimSpace(p.Command)
		if target == "" {
			target = extractShellCommandKey(toolIn, "command", "cmd", "CommandLine", "code")
		}
		rawTarget = target
	case "write", "write_file", "write_to_file", "edit", "edit_file", "multiedit",
		"strreplace", "str_replace", "str_replace_editor",
		"replace", "replace_file_content", "multi_replace_file_content",
		"apply_patch", "patch", "notebookedit":
		toolClass = "file_write"
		rawP := firstNonEmptyStr(
			extractStringKey(toolIn, "file_path", "path", "TargetFile", "target_file", "Path", "filename"),
			p.FilePath, p.Path,
		)
		if rawP == "" {
			patchText := extractStringKey(toolIn, "patch", "input", "diff", "content")
			if pPaths := extractPatchTargetPaths(patchText); len(pPaths) > 0 {
				rawP = pPaths[0]
				for _, ep := range pPaths[1:] {
					extraTargets = append(extraTargets, canonicalizeGatePath(ep), cleanGatePathNoSymlinks(ep))
				}
			}
		}
		rawTarget = cleanGatePathNoSymlinks(rawP)
		target = canonicalizeGatePath(rawP)
		if isSafeDotenvTemplateTarget(target) {
			target = strings.ReplaceAll(target, ".env.", "dotenv.")
		}
	case "read", "read_file", "view_file", "grep", "grep_search", "glob", "find_by_name", "search_files":
		toolClass = "file_read"
		rawP := firstNonEmptyStr(
			extractStringKey(toolIn, "file_path", "path", "Path", "AbsolutePath", "SearchPath", "SearchDirectory", "target_file", "filename"),
			p.FilePath, p.Path,
		)
		rawTarget = cleanGatePathNoSymlinks(rawP)
		target = canonicalizeGatePath(rawP)
		if isSafeDotenvTemplateTarget(target) {
			target = strings.ReplaceAll(target, ".env.", "dotenv.")
		}
	case "webfetch", "web_fetch", "websearch", "web_search", "search_web", "read_url_content", "web_extract", "http", "fetch", "curl", "browser_navigate", "browser_exec", "browser_cdp":
		toolClass = "network"
		target = extractStringKey(toolIn, "url", "uri", "endpoint", "query")
		if target == "" {
			target = extractFirstStringSliceKey(toolIn, "urls")
		}
		rawTarget = target
	case "browser_vault":
		vaultAct := strings.ToLower(extractStringKey(toolIn, "action", "operation"))
		if vaultAct == "set" || vaultAct == "save" || vaultAct == "write" || vaultAct == "delete" {
			toolClass = "file_write"
		} else {
			toolClass = "file_read"
		}
		target = ".hermes/browser_vault/passwords.json"
		rawTarget = target
	default:
		switch {
		case isExplicitDeleteFileTool(lowerTool):
			toolClass = "file_write"
			rawP := firstNonEmptyStr(
				extractStringKey(toolIn, "file_path", "path", "TargetFile", "target_file", "Path", "filename"),
				p.FilePath, p.Path,
			)
			rawTarget = cleanGatePathNoSymlinks(rawP)
			target = canonicalizeGatePath(rawP)
		case isMCPToolPayload(lowerTool, p):
			toolClass = "mcp"
			target = formatMCPGateTarget(rawTool, p, toolIn)
			rawTarget = target
		default:
			if toolClass == "" {
				toolClass = "unknown"
			}
			target = extractStringKey(toolIn, "target", "command", "file_path", "path", "url")
			if target == "" && len(toolIn) > 0 {
				if raw, err := json.Marshal(toolIn); err == nil {
					target = string(raw)
				}
			}
			rawTarget = target
		}
	}
	out := normalizedGateAction{
		Harness:      harness,
		EventName:    eventName,
		ToolClass:    toolClass,
		RawTool:      rawTool,
		Target:       target,
		RawTarget:    rawTarget,
		CWD:          firstNonEmptyStr(p.CWD, extractStringKey(toolIn, "cwd"), extractStringKey(toolIn, "workdir"), extractStringKey(toolIn, "working_directory")),
		ExtraTargets: extraTargets,
		ILangVerb:    ilangcore.MapToolActionToVerb(firstNonEmptyStr(rawTool, toolClass), target),
		ILangMode:    normalizeGateILangMode(firstNonEmptyStr(p.ILangMode, extractStringKey(toolIn, "ilang_mode"))),
		ILangJudge:   firstNonEmptyStr(p.ILangJudge, extractStringKey(toolIn, "ilang_judge")),
	}
	enrichShellGateActionWithAST(&out)
	for i := range out.SubActions {
		if out.SubActions[i].CWD == "" {
			out.SubActions[i].CWD = out.CWD
		}
	}
	return out
}

func firstNonEmptyStr(vals ...string) string {
	return sysutil.FirstNonEmpty(vals...)
}

func stripGateModelCommentaryKeys(in map[string]any) map[string]any {
	if len(in) == 0 {
		return in
	}
	out := make(map[string]any, len(in))
	for k, v := range in {
		switch k {
		case "description", "explanation", "title", "toolSummary":
			continue
		default:
			out[k] = v
		}
	}
	return out
}

func canonicalGateActionID(toolClass, target string) string {
	return "act-" + core.ToHex(core.SHA256([]byte(toolClass+"\x00"+target)))[:12]
}

func emitGateDecision(harness string, allow bool, reason, receiptTok string, stdout, stderr io.Writer) error {
	recordGateTrigger(harness, allow, reason, receiptTok)
	fullReason := strings.TrimSpace(reason)
	if receiptTok != "" {
		fullReason = fmt.Sprintf("%s [proof: %s]", fullReason, receiptTok)
	}
	switch harness {
	case "cursor":
		if allow {
			_ = json.NewEncoder(stdout).Encode(map[string]any{"permission": "allow"})
			return nil
		}
		// Cursor expects clean JSON stdout (`permission: deny`) with exit 0 rather than a hook-crash exit code.
		_ = json.NewEncoder(stdout).Encode(map[string]any{
			"permission":    "deny",
			"user_message":  "Blocked by Nektar Rules: " + fullReason,
			"agent_message": "DENIED by Nektar Rules: " + fullReason,
		})
		return nil
	case "hermes":
		if allow {
			_ = json.NewEncoder(stdout).Encode(map[string]any{
				"action":  "allow",
				"verdict": "PROVEN",
				"reason":  fullReason,
				"receipt": receiptTok,
			})
			return nil
		}
		_ = json.NewEncoder(stdout).Encode(map[string]any{
			"action":  "block",
			"message": "Blocked by Nektar Rules: " + fullReason,
			"receipt": receiptTok,
		})
		_, _ = fmt.Fprintf(stderr, "NEKTAR GATE BLOCKED: %s\n", fullReason)
		return cliExitError{Code: 2, Msg: fullReason, Silent: true}
	case "gemini", "antigravity":
		// Antigravity hooks.json parses stdout strictly with protojson (`decision: "allow"|"deny"`, optional `reason`) with exit 0.
		if allow {
			_ = json.NewEncoder(stdout).Encode(map[string]any{"decision": "allow"})
			return nil
		}
		_ = json.NewEncoder(stdout).Encode(map[string]any{
			"decision": "deny",
			"reason":   fullReason,
		})
		return nil
	case "devin":
		if allow {
			_ = json.NewEncoder(stdout).Encode(map[string]any{"decision": "allow"})
			return nil
		}
		_ = json.NewEncoder(stdout).Encode(map[string]any{
			"decision": "block",
			"reason":   "Blocked by Nektar Rules: " + fullReason,
		})
		_, _ = fmt.Fprintf(stderr, "NEKTAR GATE BLOCKED: %s\n", fullReason)
		return cliExitError{Code: 2, Msg: fullReason, Silent: true}
	case "windsurf":
		if allow {
			return nil
		}
		_, _ = fmt.Fprintf(stderr, "Blocked by Nektar Rules: %s\n", fullReason)
		return cliExitError{Code: 2, Msg: fullReason, Silent: true}
	default: // "claude", "codex", and generic PreToolUse harnesses
		if allow {
			_ = json.NewEncoder(stdout).Encode(map[string]any{
				"hookSpecificOutput": map[string]any{
					"hookEventName":            "PreToolUse",
					"permissionDecision":       "allow",
					"permissionDecisionReason": fullReason,
				},
			})
			return nil
		}
		_ = json.NewEncoder(stdout).Encode(map[string]any{
			"hookSpecificOutput": map[string]any{
				"hookEventName":            "PreToolUse",
				"permissionDecision":       "deny",
				"permissionDecisionReason": fullReason,
			},
		})
		_, _ = fmt.Fprintf(stderr, "NEKTAR GATE BLOCKED: %s\n", fullReason)
		return cliExitError{Code: 2, Msg: fullReason, Silent: true}
	}
}

// sanitizeGateAtomTarget bounds the length of the target string passed into allow_tool/forbid_tool
// while preserving the exact unmodified act.Target in ContextAttrs["gate_target"] for PolicyDAG rules.
func sanitizeGateAtomTarget(raw string) string {
	const maxAtomArgBytes = 2048
	if len(raw) <= maxAtomArgBytes {
		return raw
	}
	cut := maxAtomArgBytes
	for cut > 0 && !utf8.ValidString(raw[:cut]) {
		cut--
	}
	return raw[:cut]
}

func queryGateJudge(
	ctx context.Context,
	bundle *AgentCredentialBundle,
	af *authhttp.AuthFetch,
	targetServer, targetShard string,
	act normalizedGateAction,
) (verdict, receiptToken, errMsg string, approvedOnce, approvalRequired bool) {
	atomTarget := sanitizeGateAtomTarget(act.Target)
	qP := reasoning.QuoteMangleString(bundle.PrincipalPubHex)
	qC := reasoning.QuoteMangleString(act.ToolClass)
	qT := reasoning.QuoteMangleString(atomTarget)
	queryAtom := fmt.Sprintf(`allow_tool(%s, %s, %s)`, qP, qC, qT)
	if _, ok := reasoning.ParseGroundFact(queryAtom); !ok {
		qT = reasoning.QuoteMangleString("sha256:" + core.ToHex(core.SHA256([]byte(act.Target))))
		queryAtom = fmt.Sprintf(`allow_tool(%s, %s, %s)`, qP, qC, qT)
	}
	prohibAtom := fmt.Sprintf(`forbid_tool(%s, %s, %s)`, qP, qC, qT)
	effVerb := firstNonEmptyStr(act.ILangVerb, ilangcore.MapToolActionToVerb(act.ToolClass, act.Target))
	qV := reasoning.QuoteMangleString(effVerb)
	ctxAttrs := buildGateContextAttrs(act, effVerb)
	judgeBlock := strings.TrimSpace(act.ILangJudge)
	// Trap 1: Never send bare ContextAttrs["ilang_mode"] (stripped server-side!).
	// Permissive bare modes (M1..M4) are dropped; explicit restrictive harness abort modes (M5..M8)
	// synthesize a canonical 4-line ::JUDGE{v5.0} abort block for server-side EvalFV5Fixed verification.
	if judgeBlock == "" && ilangcore.IsRestrictiveMode(act.ILangMode) {
		judgeBlock = ilangcore.SynthesizeRestrictiveAbortJudgeBlock(act.ILangMode, "gate_harness_restrictive_abort")
	}
	queryFacts := []string{
		fmt.Sprintf(`req_tool(%s, %s, %s)`, qP, qC, qT),
		fmt.Sprintf(`req_verb(%s, %s, %s)`, qP, qV, qT),
	}
	var cr string
	if bundle.KeyRing != nil {
		cr = bundle.KeyRing.ClearanceRoot
	}
	if fastBody, okFast := cli.TryFastLoopbackGateJudge(ctx, cli.FastGateAttempt{
		CredPath: bundle.LoadedCredPath, PrincipalPubHex: bundle.PrincipalPubHex, ClearanceRoot: cr,
		TargetServer: targetServer, TargetShard: targetShard, QueryAtom: queryAtom, ProhibAtom: prohibAtom,
		JudgeBlock: judgeBlock, QueryFacts: queryFacts, ContextAttrs: ctxAttrs,
	}); okFast {
		o := parseGateJudgeResponse(fastBody, act)
		return o.verdict, o.receiptToken, o.errMsg, o.approvedOnce, o.approvalRequired
	}
	payloadMap := map[string]any{
		"shard":                targetShard,
		"queryAtom":            queryAtom,
		"prohibitionQueryAtom": prohibAtom,
		"queryFacts":           queryFacts,
		"keyRing":              bundle.KeyRing,
		"contextAttrs":         ctxAttrs,
		"exportBundle":         false,
	}
	if judgeBlock != "" {
		payloadMap["ilangJudgeBlock"] = judgeBlock
	}
	reqBody, _ := json.Marshal(payloadMap)
	resp, err := af.Fetch(ctx, strings.TrimRight(targetServer, "/")+"/v1/adjudicate", &authhttp.SimplifiedFetchRequestOptions{
		Method:  http.MethodPost,
		Headers: map[string]string{"Content-Type": "application/json"},
		Body:    reqBody,
	})
	if err != nil {
		return "", "", fmt.Sprintf("Judge unreachable (fail-closed): %v", err), false, false
	}
	defer func() { _ = resp.Body.Close() }()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if resp.StatusCode != http.StatusOK {
		bodyStr := strings.TrimSpace(string(body))
		if strings.Contains(bodyStr, "KeyRing issuer pubkey mismatch") {
			return "", "", fmt.Sprintf("Judge rejected credential (HTTP %d: issuer pubkey mismatch with running daemon wallet — restart 'nektar up' to auto-reconcile local credentials or re-issue with 'nektar clearance'): %s", resp.StatusCode, bodyStr), false, false
		}
		return "", "", fmt.Sprintf("Judge rejected credential/request (HTTP %d): %s", resp.StatusCode, bodyStr), false, false
	}
	cli.SaveLoopbackGateTicketFromHeader(bundle.LoadedCredPath, bundle.PrincipalPubHex, cr, targetServer, resp.Header.Get(cli.HeaderGateTicket))
	o := parseGateJudgeResponse(body, act)
	return o.verdict, o.receiptToken, o.errMsg, o.approvedOnce, o.approvalRequired
}

func parseGateJudgeResponse(body []byte, act normalizedGateAction) gateJudgeOutcome {
	var adj struct {
		Verdict              string                    `json:"verdict"`
		ReceiptToken         string                    `json:"receiptToken"`
		ILangEscalated       bool                      `json:"ilangEscalated"`
		OperatorApprovedOnce bool                      `json:"operatorApprovedOnce"`
		ApprovalRequired     bool                      `json:"approvalRequired"`
		EscalationID         string                    `json:"escalationId"`
		Proof                *reasoning.DerivationStep `json:"proof"`
	}
	if err := json.Unmarshal(body, &adj); err != nil {
		return gateJudgeOutcome{errMsg: fmt.Sprintf("invalid Judge response (fail-closed): %v", err), effAct: act}
	}
	if adj.ILangEscalated && adj.EscalationID != "" {
		return gateJudgeOutcome{verdict: adj.Verdict, receiptToken: adj.ReceiptToken, errMsg: fmt.Sprintf("Held for Operator Confirmation (%s) in Nektar Console", adj.EscalationID), effAct: act}
	}
	if strings.EqualFold(adj.Verdict, "DENIED") && !adj.ApprovalRequired {
		if srcFrag := extractLawSourceFragmentRef(adj.Proof); srcFrag != "" {
			return gateJudgeOutcome{verdict: adj.Verdict, receiptToken: adj.ReceiptToken, errMsg: fmt.Sprintf("DENIED by Rule from fragment %s for %s(%q)", srcFrag, act.ToolClass, act.Target), effAct: act}
		}
	}
	if strings.EqualFold(adj.Verdict, "UNPROVABLE") && adj.OperatorApprovedOnce && adj.EscalationID != "" {
		return gateJudgeOutcome{verdict: adj.Verdict, receiptToken: adj.ReceiptToken, errMsg: adj.EscalationID, approvedOnce: true, effAct: act}
	}
	return gateJudgeOutcome{verdict: adj.Verdict, receiptToken: adj.ReceiptToken, approvalRequired: adj.ApprovalRequired, effAct: act}
}

func runGatePreToolUse(args []string, stdin io.Reader, stdout, stderr io.Writer) error {
	fs := flag.NewFlagSet("gate", flag.ContinueOnError)
	fs.SetOutput(stderr)
	credPath := fs.String("credential", os.Getenv("NEKTAR_CREDENTIAL"), "Path to self-custodied agent .cred.json (recommended: ~/.config/nektar/creds/<agent>.cred.json)")
	identityOverride := fs.String("identity", os.Getenv("NEKTAR_AGENT_IDENTITY"), "Optional override path to agent.identity.json")
	serverOverride := fs.String("server", os.Getenv("NEKTAR_SERVER_URL"), "Judge server URL override")
	ledgerOverride := fs.String("space", "", "Space name override (holds the Rules)")
	fs.StringVar(ledgerOverride, "ledger", "", "Alias for -space")
	fs.StringVar(ledgerOverride, "shard", "", "Alias for -space")
	modeFlag := fs.String("mode", "strict", "Enforcement mode on UNPROVABLE: strict (default fail-closed) | guardrail (block DENIED only)")
	clientFlag := fs.String("client", "auto", "Harness output contract: auto | claude | cursor | codex | gemini | hermes")
	selfTestFlag := fs.Bool("self-test", false, "Verify agent credential & BRC-104 Judge connection without recording trigger events")
	streamFlag := fs.Bool("stream", false, "Keep a persistent JSONL stdin/stdout gate session open with warm BRC-104 auth and short-TTL decision cache")
	cacheTTLFlag := fs.Duration("cache-ttl", 15*time.Second, "Decision cache TTL in -stream mode (0 disables caching)")
	if err := fs.Parse(args); err != nil {
		return err
	}
	mode := strings.ToLower(strings.TrimSpace(*modeFlag))
	if mode != "strict" && mode != "guardrail" {
		return fmt.Errorf("invalid -mode %q (expected strict or guardrail)", *modeFlag)
	}
	modeExplicit := false
	fs.Visit(func(f *flag.Flag) {
		if f.Name == "mode" {
			modeExplicit = true
		}
	})
	effCred := strings.TrimSpace(*credPath)
	if effCred == "" {
		effCred = resolveDefaultGateCredentialPath(detectGateHarness(*clientFlag, gateHookPayload{}))
	}
	if *selfTestFlag {
		return runGateSelfTest(effCred, strings.TrimSpace(*identityOverride), strings.TrimSpace(*serverOverride), *clientFlag, stdout)
	}
	if *streamFlag {
		return runGateStream(gateStreamConfig{ClientFlag: *clientFlag, Mode: mode, ModeExplicit: modeExplicit, EffCred: effCred, EffID: strings.TrimSpace(*identityOverride), ServerOverride: strings.TrimSpace(*serverOverride), LedgerOverride: strings.TrimSpace(*ledgerOverride), CacheTTL: *cacheTTLFlag}, stdin, stdout)
	}

	fallbackHarness := detectGateHarness(*clientFlag, gateHookPayload{})
	rawIn, err := io.ReadAll(io.LimitReader(stdin, 2<<20))
	if err != nil {
		return emitGateDecision(fallbackHarness, false, fmt.Sprintf("failed to read PreToolUse stdin (fail-closed): %v", err), "", stdout, stderr)
	}
	rawIn = bytes.TrimPrefix(rawIn, []byte{0xEF, 0xBB, 0xBF})
	if len(bytes.TrimSpace(rawIn)) == 0 {
		return emitGateDecision(fallbackHarness, false, "empty PreToolUse payload on stdin (fail-closed)", "", stdout, stderr)
	}
	var payload gateHookPayload
	if err := json.Unmarshal(rawIn, &payload); err != nil {
		return emitGateDecision(fallbackHarness, false, fmt.Sprintf("malformed PreToolUse JSON on stdin (fail-closed): %v", err), "", stdout, stderr)
	}
	act := normalizeGatePayload(*clientFlag, payload)

	effID := strings.TrimSpace(*identityOverride)
	if blocked, reason := isSelfProtectedGateTarget(act, effCred, effID); blocked {
		return emitGateDecision(act.Harness, false, reason, "", stdout, stderr)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	bundle, pw, err := loadAgentCredential(ctx, effCred, effID)
	if err != nil {
		return emitGateDecision(act.Harness, false, fmt.Sprintf("credential error (fail-closed): %v", err), "", stdout, stderr)
	}
	if blocked, reason := isSelfProtectedGateTarget(act, effCred, firstNonEmptyStr(effID, bundle.IdentityPath)); blocked {
		return emitGateDecision(act.Harness, false, reason, "", stdout, stderr)
	}
	if blocked, reason := checkGateFreezeViolation(act); blocked {
		return emitGateDecision(act.Harness, false, reason, "", stdout, stderr)
	}

	targetServer := firstNonEmptyStr(*serverOverride, bundle.ServerURL)
	if targetServer == "" {
		if info, ok := detectDaemon("", ""); ok && info != nil {
			targetServer = info.URL
		}
	}
	if targetServer == "" {
		return emitGateDecision(act.Harness, false, "no Judge server URL configured (fail-closed)", "", stdout, stderr)
	}
	targetShard := firstNonEmptyStr(*ledgerOverride, bundle.Shard, "default")
	var cr string
	if bundle.KeyRing != nil {
		cr = bundle.KeyRing.ClearanceRoot
	}
	if !cli.HasWarmLoopbackGateTicket(targetServer, bundle.LoadedCredPath, bundle.PrincipalPubHex, cr) {
		ensureLocalGateDaemonPrewarmed(ctx, targetServer)
	}

	hc := &http.Client{Timeout: 15 * time.Second}
	af := authhttp.New(pw, authhttp.WithHttpClient(hc), authhttp.WithoutLogging())
	res := evaluateGateJudgeWithAST(ctx, bundle, af, targetServer, targetShard, act)
	if !res.approvedOnce && res.errMsg != "" && strings.HasPrefix(res.errMsg, "Judge unreachable") && tryAutoStartLocalGateDaemon(ctx, targetServer) {
		af = authhttp.New(pw, authhttp.WithHttpClient(hc), authhttp.WithoutLogging())
		res = evaluateGateJudgeWithAST(ctx, bundle, af, targetServer, targetShard, act)
	}
	if !res.approvedOnce && res.errMsg != "" {
		return emitGateDecision(act.Harness, false, res.errMsg, res.receiptToken, stdout, stderr)
	}
	switch res.verdict {
	case "PROVEN":
		return emitGateDecision(act.Harness, true, fmt.Sprintf("PROVEN (%s on %s)", act.ToolClass, targetShard), res.receiptToken, stdout, stderr)
	case "DENIED":
		if res.approvalRequired {
			msg := cli.ResolveGateApprovalRequired(ctx, cli.GateStrictBlockInfo{
				Agent: act.Harness, PrincipalPub: bundle.PrincipalPubHex, Space: targetShard,
				ToolClass: res.effAct.ToolClass, Target: res.effAct.Target, TargetServer: targetServer,
				ContextAttrs: buildGateContextAttrs(res.effAct, ""), AuthFetch: af,
			})
			return emitGateDecision(act.Harness, false, msg, res.receiptToken, stdout, stderr)
		}
		return emitGateDecision(act.Harness, false, fmt.Sprintf("DENIED by Rules %q for %s(%q)", targetShard, res.effAct.ToolClass, res.effAct.Target), res.receiptToken, stdout, stderr)
	case "UNPROVABLE":
		if res.approvedOnce {
			return emitGateDecision(act.Harness, true, fmt.Sprintf("Allowed once by operator approval (%s) — UNPROVABLE under Rules", res.errMsg), res.receiptToken, stdout, stderr)
		}
		allow, msg := cli.ResolveGateUnprovable(ctx, cli.GateStrictBlockInfo{Agent: act.Harness, PrincipalPub: bundle.PrincipalPubHex, Space: targetShard, ToolClass: res.effAct.ToolClass, Target: res.effAct.Target, TargetServer: targetServer, CLIMode: mode, CLIExplicit: modeExplicit, AuthFetch: af})
		return emitGateDecision(act.Harness, allow, msg, res.receiptToken, stdout, stderr)
	default:
		return emitGateDecision(act.Harness, false, fmt.Sprintf("unexpected Judge verdict %q (fail-closed)", res.verdict), res.receiptToken, stdout, stderr)
	}
}
