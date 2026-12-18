package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"syscall"
	"time"
	"unicode/utf8"

	authhttp "github.com/bsv-blockchain/go-sdk/auth/clients/authhttp"

	"github.com/kryptokrates/nektar-core/core"
	"github.com/kryptokrates/nektar-core/ilangcore"
	"github.com/kryptokrates/nektar/internal/ilangpack"
	"github.com/kryptokrates/nektar/internal/reasoning"
	"github.com/kryptokrates/nektar/pkg/proofgate"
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
	ToolInput     map[string]any `json:"tool_input"`
	Args          map[string]any `json:"args,omitempty"`        // Hermes pre_tool_call form
	ILangMode     string         `json:"ilang_mode,omitempty"`  // Optional tighten-only iLang v5.0 mode (M1..M8)
	ILangJudge    string         `json:"ilang_judge,omitempty"` // Optional raw 4-line ::JUDGE{v5.0} block recomputed server-side
	Command       string         `json:"command"`               // Cursor beforeShellExecution flat form
	FilePath      string         `json:"file_path"`
	Path          string         `json:"path"`
}

type normalizedGateAction struct {
	Harness      string
	EventName    string
	ToolClass    string
	RawTool      string
	Target       string
	RawTarget    string
	ExtraTargets []string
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
	case "bash", "shell", "run_shell_command", "exec", "terminal", "execute_code":
		toolClass = "shell"
		target = strings.TrimSpace(p.Command)
		if target == "" {
			target = extractStringKey(toolIn, "command", "cmd", "CommandLine", "code")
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
	case "read", "read_file", "view_file", "grep", "glob", "search_files":
		toolClass = "file_read"
		rawP := firstNonEmptyStr(
			extractStringKey(toolIn, "file_path", "path", "Path", "AbsolutePath", "target_file", "filename"),
			p.FilePath, p.Path,
		)
		rawTarget = cleanGatePathNoSymlinks(rawP)
		target = canonicalizeGatePath(rawP)
	case "webfetch", "web_fetch", "websearch", "web_search", "http", "fetch", "curl", "browser_navigate":
		toolClass = "network"
		target = extractStringKey(toolIn, "url", "uri", "endpoint")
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
	return normalizedGateAction{
		Harness:      harness,
		EventName:    eventName,
		ToolClass:    toolClass,
		RawTool:      rawTool,
		Target:       target,
		RawTarget:    rawTarget,
		ExtraTargets: extraTargets,
		ILangVerb:    ilangcore.MapToolActionToVerb(firstNonEmptyStr(rawTool, toolClass), target),
		ILangMode:    normalizeGateILangMode(firstNonEmptyStr(p.ILangMode, extractStringKey(toolIn, "ilang_mode"))),
		ILangJudge:   firstNonEmptyStr(p.ILangJudge, extractStringKey(toolIn, "ilang_judge")),
	}
}

func firstNonEmptyStr(vals ...string) string {
	for _, v := range vals {
		if s := strings.TrimSpace(v); s != "" {
			return s
		}
	}
	return ""
}

// isSelfProtectedGateTarget enforces an intrinsic pre-network fence preventing any agent from
// reading, modifying, or exfiltrating its own credential/identity files or harness hook configs
// (checked against both symlink-resolved targets and raw/patch targets).
func isSelfProtectedGateTarget(act normalizedGateAction, credPath, identityPath string) (bool, string) {
	candidates := make([]string, 0, 2+len(act.ExtraTargets))
	for _, raw := range append([]string{act.Target, act.RawTarget}, act.ExtraTargets...) {
		if norm := strings.ToLower(strings.ReplaceAll(strings.TrimSpace(raw), `\`, `/`)); norm != "" {
			candidates = append(candidates, norm)
		}
	}
	if len(candidates) == 0 {
		return false, ""
	}
	protectedPatterns := []string{
		"/.config/nektar/creds",
		"/.nektar/main/daemon.json",
		"/.nektar/test/daemon.json",
		"/.nektar/active-daemon.json",
		".claude/settings.json",
		".cursor/hooks.json",
		".codex/hooks.json",
		".gemini/settings.json",
		".hermes/config.yaml",
		"/hermes/config.yaml",
		"/hermes/plugins/nektar",
	}
	for _, p := range []string{credPath, identityPath} {
		for _, c := range []string{canonicalizeGatePath(p), cleanGatePathNoSymlinks(p)} {
			if c != "" {
				protectedPatterns = append(protectedPatterns, strings.ToLower(c))
			}
		}
	}
	for _, cand := range candidates {
		for _, pat := range protectedPatterns {
			if pat != "" && strings.Contains(cand, pat) {
				return true, fmt.Sprintf("self-protection fence blocked access to protected credential/hook path (%s)", pat)
			}
		}
		if act.ToolClass == "shell" {
			if reason := selfProtectedDaemonShellCommand(cand); reason != "" {
				return true, reason
			}
		}
	}
	return false, ""
}

// selfProtectedDaemonShellCommand prevents any agent from shutting down or terminating its own
// Nektar Robot Judge daemon via shell commands (e.g. `nektar down`, `taskkill /IM nektar.exe`).
func selfProtectedDaemonShellCommand(cmdLower string) string {
	// Normalize multiple whitespace to single space for reliable verb matching.
	fields := strings.Fields(cmdLower)
	joined := strings.Join(fields, " ")
	for _, pat := range []string{
		"nektar down",
		"nektar.exe down",
		"nektar-memory down",
		"nektar-memory.exe down",
	} {
		if strings.Contains(joined, pat) {
			return fmt.Sprintf("self-protection fence blocked Robot Judge daemon shutdown command (%s)", pat)
		}
	}
	if strings.Contains(joined, "nektar") {
		for _, killer := range []string{"taskkill", "stop-process", "pkill", "killall", "kill -9", "kill -15", "wmic process"} {
			if strings.Contains(joined, killer) {
				return fmt.Sprintf("self-protection fence blocked Robot Judge process termination (%s)", killer)
			}
		}
	}
	return ""
}

func emitGateDecision(harness string, allow bool, reason, receiptTok string, stdout, stderr io.Writer) error {
	fullReason := strings.TrimSpace(reason)
	if receiptTok != "" {
		fullReason = fmt.Sprintf("%s [receipt: %s]", fullReason, receiptTok)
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
			"user_message":  "Blocked by Nektar Robot Judge: " + fullReason,
			"agent_message": "DENIED by Nektar Robot Judge: " + fullReason,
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
			"message": "Blocked by Nektar Robot Judge: " + fullReason,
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
) (verdict, receiptToken, errMsg string) {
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
	ctxAttrs := map[string]string{
		"gate_harness":    act.Harness,
		"gate_tool_name":  act.RawTool,
		"gate_tool_class": act.ToolClass,
		"gate_target":     act.Target,
		"ilang_verb":      firstNonEmptyStr(act.ILangVerb, ilangcore.MapToolActionToVerb(act.ToolClass, act.Target)),
	}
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
		return "", "", fmt.Sprintf("Judge unreachable (fail-closed): %v", err)
	}
	defer func() { _ = resp.Body.Close() }()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if resp.StatusCode != http.StatusOK {
		bodyStr := strings.TrimSpace(string(body))
		if strings.Contains(bodyStr, "KeyRing issuer pubkey mismatch") {
			return "", "", fmt.Sprintf("Judge rejected credential (HTTP %d: issuer pubkey mismatch with running daemon wallet — restart 'nektar up' to auto-reconcile local credentials or re-issue with 'nektar clearance'): %s", resp.StatusCode, bodyStr)
		}
		return "", "", fmt.Sprintf("Judge rejected credential/request (HTTP %d): %s", resp.StatusCode, bodyStr)
	}
	var adj struct {
		Verdict        string `json:"verdict"`
		ReceiptToken   string `json:"receiptToken"`
		ILangEscalated bool   `json:"ilangEscalated"`
		EscalationID   string `json:"escalationId"`
	}
	if err := json.Unmarshal(body, &adj); err != nil {
		return "", "", fmt.Sprintf("invalid Judge response (fail-closed): %v", err)
	}
	if adj.ILangEscalated && adj.EscalationID != "" {
		return adj.Verdict, adj.ReceiptToken, fmt.Sprintf("Held for Operator Confirmation (%s) in Nektar Console", adj.EscalationID)
	}
	return adj.Verdict, adj.ReceiptToken, ""
}

func runGatePreToolUse(args []string, stdin io.Reader, stdout, stderr io.Writer) error {
	fs := flag.NewFlagSet("gate", flag.ContinueOnError)
	fs.SetOutput(stderr)
	credPath := fs.String("credential", os.Getenv("NEKTAR_CREDENTIAL"), "Path to self-custodied agent .cred.json (recommended: ~/.config/nektar/creds/<agent>.cred.json)")
	identityOverride := fs.String("identity", os.Getenv("NEKTAR_AGENT_IDENTITY"), "Optional override path to agent.identity.json")
	serverOverride := fs.String("server", os.Getenv("NEKTAR_SERVER_URL"), "Judge server URL override")
	ledgerOverride := fs.String("ledger", "", "Law Book shard/ledger override")
	fs.StringVar(ledgerOverride, "shard", "", "Alias for -ledger")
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
	effCred := firstNonEmptyStr(*credPath, defaultOutOfWorkspaceCredPath("agent"))
	if *streamFlag {
		return runGateStream(gateStreamConfig{
			ClientFlag:     *clientFlag,
			Mode:           mode,
			EffCred:        effCred,
			EffID:          strings.TrimSpace(*identityOverride),
			ServerOverride: strings.TrimSpace(*serverOverride),
			LedgerOverride: strings.TrimSpace(*ledgerOverride),
			CacheTTL:       *cacheTTLFlag,
		}, stdin, stdout)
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

	hc := &http.Client{Timeout: 15 * time.Second}
	af := authhttp.New(pw, authhttp.WithHttpClient(hc), authhttp.WithoutLogging())
	verdict, rcptTok, errMsg := queryGateJudge(ctx, bundle, af, targetServer, targetShard, act)
	if errMsg != "" {
		return emitGateDecision(act.Harness, false, errMsg, "", stdout, stderr)
	}
	switch verdict {
	case "PROVEN":
		return emitGateDecision(act.Harness, true, fmt.Sprintf("PROVEN (%s on %s)", act.ToolClass, targetShard), rcptTok, stdout, stderr)
	case "DENIED":
		return emitGateDecision(act.Harness, false, fmt.Sprintf("DENIED by Law Book %q for %s(%q)", targetShard, act.ToolClass, act.Target), rcptTok, stdout, stderr)
	case "UNPROVABLE":
		if mode == "guardrail" {
			return emitGateDecision(act.Harness, true, fmt.Sprintf("UNPROVABLE allowed in guardrail mode (%s)", targetShard), rcptTok, stdout, stderr)
		}
		return emitGateDecision(act.Harness, false, fmt.Sprintf("UNPROVABLE blocked in strict fail-closed mode (%s)", targetShard), rcptTok, stdout, stderr)
	default:
		return emitGateDecision(act.Harness, false, fmt.Sprintf("unexpected Judge verdict %q (fail-closed)", verdict), rcptTok, stdout, stderr)
	}
}

func cmdGateSnippet(args []string) error {
	fs := flag.NewFlagSet("gate snippet", flag.ContinueOnError)
	client := fs.String("client", "claude", "Target harness: claude | cursor | codex | gemini | hermes")
	credPath := fs.String("credential", defaultOutOfWorkspaceCredPath("coding-agent"), "Path to out-of-workspace agent .cred.json (0600)")
	mode := fs.String("mode", "strict", "Gate mode: strict (default fail-closed) | guardrail")
	if err := fs.Parse(args); err != nil {
		return err
	}
	c := strings.ToLower(strings.TrimSpace(*client))
	cmdStr := fmt.Sprintf("nektar gate -client %s -mode %s -credential %q", c, strings.ToLower(strings.TrimSpace(*mode)), *credPath)
	var cfg any
	switch c {
	case "cursor":
		cfg = map[string]any{
			"version": 1,
			"hooks": map[string]any{
				"preToolUse":           []map[string]any{{"command": cmdStr}},
				"beforeShellExecution": []map[string]any{{"command": cmdStr}},
			},
		}
	case "gemini":
		cfg = map[string]any{
			"hooks": map[string]any{
				"BeforeTool": []map[string]any{{
					"matcher": ".*",
					"hooks":   []map[string]any{{"type": "command", "command": cmdStr}},
				}},
			},
		}
	case "hermes":
		cfg = map[string]any{
			"shell_hooks": []map[string]any{{
				"events":      []string{"pre_tool_call"},
				"command":     cmdStr,
				"fail_closed": true,
				"timeout":     10,
			}},
			"plugin": "hermes plugins install ./nektar-hermes && hermes plugins enable nektar",
		}
	case "claude", "codex":
		cfg = map[string]any{
			"hooks": map[string]any{
				"PreToolUse": []map[string]any{{
					"matcher": ".*",
					"hooks":   []map[string]any{{"type": "command", "command": cmdStr}},
				}},
			},
		}
	default:
		return fmt.Errorf("unsupported -client %q (expected claude|cursor|codex|gemini|hermes)", *client)
	}
	starterPolicyRules := []string{
		`permit(P, A, R) :- requested_action(P, A, R), level_ok(P, R), !forbid(P, A, R).`,
	}
	soulILang := ""
	if soulPack, pErr := ilangpack.GetPack("soul_baseline"); pErr == nil && soulPack != nil {
		starterPolicyRules = append(starterPolicyRules, soulPack.PolicyDAGRules...)
		soulILang = soulPack.ILangSource
	}
	return printPrettyJSON(map[string]any{
		"client":            c,
		"credentialPath":    *credPath,
		"hookConfig":        cfg,
		"starterL0Rules":    starterPolicyRules,
		"soulBaselineILang": soulILang,
		"securityReminder":  "Store agent.identity.json and agent.cred.json outside the agent's working repository (0600).",
	})
}

func cmdGateProxy(args []string) error {
	fs := flag.NewFlagSet("gate proxy", flag.ContinueOnError)
	listen := fs.String("listen", "127.0.0.1:18480", "Listen address for proof-gated reverse proxy")
	upstream := fs.String("upstream", "", "Upstream HTTP API URL to protect (e.g. http://127.0.0.1:9000)")
	issuer := fs.String("issuer", "", "Pinned 66-hex compressed secp256k1 Judge public key (required)")
	shard := fs.String("shard", "", "Optional pinned Law Book shard")
	predicate := fs.String("predicate", "allow_http_request", "Required head predicate of PROVEN queryAtom (blocks arbitrary-predicate substitution)")
	maxAge := fs.Duration("max-age", proofgate.DefaultMaxAge, "Maximum signed Transition.TimestampMS age")
	requireAnchored := fs.Bool("require-anchored", false, "Require BSV SPV anchor inside proof bundle")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if strings.TrimSpace(*upstream) == "" || strings.TrimSpace(*issuer) == "" {
		return errors.New("usage: nektar gate proxy -upstream <url> -issuer <66hexJudgePub> [-listen 127.0.0.1:18480] [-shard <shard>] [-predicate allow_http_request]")
	}
	if strings.TrimSpace(*predicate) == "" {
		return errors.New("nektar gate proxy requires non-empty -predicate to prevent arbitrary-proof substitution")
	}
	u, err := url.Parse(strings.TrimSpace(*upstream))
	if err != nil || u.Scheme == "" || u.Host == "" {
		return fmt.Errorf("invalid -upstream URL %q", *upstream)
	}
	handler := proofgate.NewReverseProxy(u, proofgate.Config{
		ExpectedIssuerPubHex:  *issuer,
		ExpectedShard:         *shard,
		ExpectedPredicate:     *predicate,
		MaxAge:                *maxAge,
		RequireAnchored:       *requireAnchored,
		DisableRequestBinding: false, // locked mandatory on standalone proxy!
	})
	srv := &http.Server{
		Addr:              *listen,
		Handler:           handler,
		ReadHeaderTimeout: 10 * time.Second,
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	go func() {
		<-ctx.Done()
		shutCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer cancel()
		_ = srv.Shutdown(shutCtx)
	}()
	fmt.Fprintf(os.Stderr, "nektar gate proxy listening on %s -> %s (issuer=%s predicate=%s requestBinding=mandatory)\n",
		*listen, u.String(), *issuer, *predicate)
	if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	return nil
}
