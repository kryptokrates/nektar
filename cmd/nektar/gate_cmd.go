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

func defaultOutOfWorkspaceCredPath(agentName string) string {
	home, err := os.UserHomeDir()
	name := strings.TrimSpace(agentName)
	if name == "" {
		name = "agent"
	}
	if err != nil || home == "" {
		return filepath.Join(".config", "nektar", "creds", name+".cred.json")
	}
	return filepath.Join(home, ".config", "nektar", "creds", name+".cred.json")
}

func cmdGate(args []string) error {
	if len(args) > 0 {
		switch args[0] {
		case "snippet":
			return cmdGateSnippet(args[1:])
		case "proxy":
			return cmdGateProxy(args[1:])
		}
	}
	return runGatePreToolUse(args, os.Stdin, os.Stdout, os.Stderr)
}

type gateHookPayload struct {
	HookEventName string         `json:"hook_event_name"`
	ToolName      string         `json:"tool_name"`
	MCPServer     string         `json:"mcp_server,omitempty"`
	ToolInput     map[string]any `json:"tool_input"`
	Args          map[string]any `json:"args,omitempty"`        // Hermes pre_tool_call form
	ILangMode     string         `json:"ilang_mode,omitempty"`  // Optional tighten-only iLang v5.0 mode (M1..M8)
	ILangJudge    string         `json:"ilang_judge,omitempty"` // Optional raw 4-line ::JUDGE{v5.0} block recomputed server-side
	Command       string         `json:"command"`               // Cursor beforeShellExecution flat form
	FilePath      string         `json:"file_path"`
	Path          string         `json:"path"`
	CWD           string         `json:"cwd,omitempty"`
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
	switch p.HookEventName {
	case "pre_tool_call":
		return "hermes"
	case "beforeShellExecution", "preToolUse":
		return "cursor"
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
	var paths []string
	seen := make(map[string]bool)
	for line := range strings.SplitSeq(patchText, "\n") {
		l := strings.TrimSpace(line)
		var candidate string
		for _, prefix := range []string{
			"*** Update File:",
			"*** Add File:",
			"*** Delete File:",
			"*** Move to:",
			"+++ b/",
			"+++ ",
		} {
			if after, ok := strings.CutPrefix(l, prefix); ok {
				candidate = strings.TrimSpace(after)
				break
			}
		}
		if candidate == "" || candidate == "/dev/null" {
			continue
		}
		if !seen[candidate] {
			seen[candidate] = true
			paths = append(paths, candidate)
		}
	}
	return paths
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

func unwrapShellArgvCommand(parts []string) string {
	if len(parts) >= 3 {
		bin := strings.ToLower(filepath.Base(strings.ReplaceAll(parts[0], `\`, "/")))
		bin = strings.TrimSuffix(bin, ".exe")
		flag1 := strings.ToLower(strings.TrimSpace(parts[1]))
		switch bin {
		case "bash", "sh", "zsh", "dash", "ksh":
			if flag1 == "-c" || flag1 == "-lc" || flag1 == "-ic" {
				return strings.TrimSpace(strings.Join(parts[2:], " "))
			}
		case "cmd":
			if flag1 == "/c" || flag1 == "/k" {
				return strings.TrimSpace(strings.Join(parts[2:], " "))
			}
		case "powershell", "pwsh":
			if flag1 == "-command" || flag1 == "-c" {
				return strings.TrimSpace(strings.Join(parts[2:], " "))
			}
		}
	}
	return strings.TrimSpace(strings.Join(parts, " "))
}

func isSafeDotenvTemplateTarget(resolvedTarget string) bool {
	base := strings.ToLower(filepath.Base(strings.ReplaceAll(strings.TrimSpace(resolvedTarget), `\`, "/")))
	switch base {
	case ".env.example", ".env.sample", ".env.template", ".env.dist", ".env.defaults":
		return true
	default:
		return false
	}
}

func normalizeGatePayload(clientFlag string, p gateHookPayload) normalizedGateAction {
	harness := detectGateHarness(clientFlag, p)
	eventName := strings.TrimSpace(p.HookEventName)
	toolIn := p.ToolInput
	if len(toolIn) == 0 && len(p.Args) > 0 {
		toolIn = p.Args
	}
	rawTool := strings.TrimSpace(p.ToolName)
	if rawTool == "" && (p.Command != "" || eventName == "beforeShellExecution") {
		rawTool = "Shell"
	}
	lowerTool := strings.ToLower(rawTool)
	toolClass := lowerTool
	target := ""
	rawTarget := ""
	var extraTargets []string
	switch lowerTool {
	case "bash", "shell", "local_shell", "exec_command", "container.exec", "run_shell_command", "exec", "terminal", "execute_code":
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
	case "read", "read_file", "view_file", "grep", "glob", "search_files":
		toolClass = "file_read"
		rawP := firstNonEmptyStr(
			extractStringKey(toolIn, "file_path", "path", "Path", "AbsolutePath", "target_file", "filename"),
			p.FilePath, p.Path,
		)
		rawTarget = cleanGatePathNoSymlinks(rawP)
		target = canonicalizeGatePath(rawP)
		if isSafeDotenvTemplateTarget(target) {
			target = strings.ReplaceAll(target, ".env.", "dotenv.")
		}
	case "webfetch", "web_fetch", "websearch", "web_search", "web_extract", "http", "fetch", "curl", "browser_navigate", "browser_exec", "browser_cdp":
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
	for _, v := range vals {
		if s := strings.TrimSpace(v); s != "" {
			return s
		}
	}
	return ""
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
	case "gemini":
		if allow {
			_ = json.NewEncoder(stdout).Encode(map[string]any{"decision": "allow"})
			return nil
		}
		_ = json.NewEncoder(stdout).Encode(map[string]any{
			"decision": "deny",
			"reason":   fullReason,
		})
		return nil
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
	payloadMap := map[string]any{
		"shard":                targetShard,
		"queryAtom":            queryAtom,
		"prohibitionQueryAtom": prohibAtom,
		"queryFacts": []string{
			fmt.Sprintf(`req_tool(%s, %s, %s)`, qP, qC, qT),
			fmt.Sprintf(`req_verb(%s, %s, %s)`, qP, qV, qT),
		},
		"keyRing":      bundle.KeyRing,
		"contextAttrs": ctxAttrs,
		"exportBundle": false,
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
		return "", "", fmt.Sprintf("invalid Judge response (fail-closed): %v", err), false, false
	}
	if adj.ILangEscalated && adj.EscalationID != "" {
		return adj.Verdict, adj.ReceiptToken, fmt.Sprintf("Held for Operator Confirmation (%s) in Nektar Console", adj.EscalationID), false, false
	}
	if strings.EqualFold(adj.Verdict, "DENIED") && !adj.ApprovalRequired {
		if srcFrag := extractLawSourceFragmentRef(adj.Proof); srcFrag != "" {
			return adj.Verdict, adj.ReceiptToken, fmt.Sprintf("DENIED by Rule from fragment %s for %s(%q)", srcFrag, act.ToolClass, act.Target), false, false
		}
	}
	if strings.EqualFold(adj.Verdict, "UNPROVABLE") && adj.OperatorApprovedOnce && adj.EscalationID != "" {
		return adj.Verdict, adj.ReceiptToken, adj.EscalationID, true, false
	}
	return adj.Verdict, adj.ReceiptToken, "", false, adj.ApprovalRequired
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
	ensureLocalGateDaemonPrewarmed(ctx, targetServer)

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
