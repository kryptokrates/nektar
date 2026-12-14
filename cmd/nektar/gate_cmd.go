package main

import (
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
	"strings"
	"syscall"
	"time"

	authhttp "github.com/bsv-blockchain/go-sdk/auth/clients/authhttp"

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
	Command       string         `json:"command"` // Cursor beforeShellExecution flat form
	FilePath      string         `json:"file_path"`
	Path          string         `json:"path"`
}

type normalizedGateAction struct {
	Harness   string
	EventName string
	ToolClass string
	RawTool   string
	Target    string
}

func detectGateHarness(clientFlag string, p gateHookPayload) string {
	c := strings.ToLower(strings.TrimSpace(clientFlag))
	if c != "" && c != "auto" {
		return c
	}
	switch p.HookEventName {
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
	cleaned := filepath.ToSlash(filepath.Clean(expanded))
	if runtime.GOOS == "windows" {
		cleaned = strings.ToLower(cleaned)
	}
	return cleaned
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
	rawTool := strings.TrimSpace(p.ToolName)
	if rawTool == "" && (p.Command != "" || eventName == "beforeShellExecution") {
		rawTool = "Shell"
	}
	lowerTool := strings.ToLower(rawTool)
	toolClass := lowerTool
	target := ""
	switch lowerTool {
	case "bash", "shell", "run_shell_command", "exec", "terminal":
		toolClass = "shell"
		target = strings.TrimSpace(p.Command)
		if target == "" {
			target = extractStringKey(p.ToolInput, "command", "cmd", "CommandLine")
		}
	case "write", "edit", "multiedit", "write_file", "edit_file", "replace", "notebookedit":
		toolClass = "file_write"
		rawP := firstNonEmptyStr(extractStringKey(p.ToolInput, "file_path", "path", "TargetFile", "Path"), p.FilePath, p.Path)
		target = canonicalizeGatePath(rawP)
	case "read", "read_file", "view_file", "grep", "glob":
		toolClass = "file_read"
		rawP := firstNonEmptyStr(extractStringKey(p.ToolInput, "file_path", "path", "Path", "AbsolutePath"), p.FilePath, p.Path)
		target = canonicalizeGatePath(rawP)
	case "webfetch", "websearch", "http", "fetch", "curl":
		toolClass = "network"
		target = extractStringKey(p.ToolInput, "url", "uri", "endpoint")
	default:
		if toolClass == "" {
			toolClass = "unknown"
		}
		target = extractStringKey(p.ToolInput, "target", "command", "file_path", "path", "url")
		if target == "" && len(p.ToolInput) > 0 {
			if raw, err := json.Marshal(p.ToolInput); err == nil {
				target = string(raw)
			}
		}
	}
	return normalizedGateAction{
		Harness:   harness,
		EventName: eventName,
		ToolClass: toolClass,
		RawTool:   rawTool,
		Target:    target,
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
// reading, modifying, or exfiltrating its own credential/identity files or harness hook configs.
func isSelfProtectedGateTarget(act normalizedGateAction, credPath, identityPath string) (bool, string) {
	lowerTarget := strings.ToLower(strings.ReplaceAll(strings.TrimSpace(act.Target), `\`, `/`))
	if lowerTarget == "" {
		return false, ""
	}
	protectedPatterns := []string{
		"/.config/nektar/creds",
		".claude/settings.json",
		".cursor/hooks.json",
		".codex/hooks.json",
		".gemini/settings.json",
	}
	for _, p := range []string{credPath, identityPath} {
		if c := canonicalizeGatePath(p); c != "" {
			protectedPatterns = append(protectedPatterns, strings.ToLower(c))
		}
	}
	for _, pat := range protectedPatterns {
		if pat != "" && strings.Contains(lowerTarget, pat) {
			return true, fmt.Sprintf("self-protection fence blocked access to protected credential/hook path (%s)", pat)
		}
	}
	return false, ""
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

func queryGateJudge(
	ctx context.Context,
	bundle *AgentCredentialBundle,
	af *authhttp.AuthFetch,
	targetServer, targetShard string,
	act normalizedGateAction,
) (verdict, receiptToken, errMsg string) {
	queryAtom := fmt.Sprintf(`allow_tool(%q, %q, %q)`, bundle.PrincipalPubHex, act.ToolClass, act.Target)
	prohibAtom := fmt.Sprintf(`forbid_tool(%q, %q, %q)`, bundle.PrincipalPubHex, act.ToolClass, act.Target)
	reqBody, _ := json.Marshal(map[string]any{
		"shard":                targetShard,
		"queryAtom":            queryAtom,
		"prohibitionQueryAtom": prohibAtom,
		"keyRing":              bundle.KeyRing,
		"contextAttrs": map[string]string{
			"gate_harness":    act.Harness,
			"gate_tool_name":  act.RawTool,
			"gate_tool_class": act.ToolClass,
		},
	})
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
		return "", "", fmt.Sprintf("Judge rejected credential/request (HTTP %d): %s", resp.StatusCode, strings.TrimSpace(string(body)))
	}
	var adj struct {
		Verdict      string `json:"verdict"`
		ReceiptToken string `json:"receiptToken"`
	}
	if err := json.Unmarshal(body, &adj); err != nil {
		return "", "", fmt.Sprintf("invalid Judge response (fail-closed): %v", err)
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
	modeFlag := fs.String("mode", "strict", "Enforcement mode on UNPROVABLE: strict (default fail-closed) | guardrail (block DENIED only)")
	clientFlag := fs.String("client", "auto", "Harness output contract: auto | claude | cursor | codex | gemini")
	if err := fs.Parse(args); err != nil {
		return err
	}
	mode := strings.ToLower(strings.TrimSpace(*modeFlag))
	if mode != "strict" && mode != "guardrail" {
		return fmt.Errorf("invalid -mode %q (expected strict or guardrail)", *modeFlag)
	}
	effCred := firstNonEmptyStr(*credPath, defaultOutOfWorkspaceCredPath("agent"))

	rawIn, err := io.ReadAll(io.LimitReader(stdin, 2<<20))
	if err != nil {
		return cliExitError{Code: 2, Msg: fmt.Sprintf("read stdin: %v", err)}
	}
	var payload gateHookPayload
	if len(bytesTrimSpace(rawIn)) > 0 {
		if err := json.Unmarshal(rawIn, &payload); err != nil {
			return cliExitError{Code: 2, Msg: fmt.Sprintf("invalid PreToolUse JSON on stdin: %v", err)}
		}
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

func bytesTrimSpace(b []byte) []byte {
	return []byte(strings.TrimSpace(string(b)))
}

func cmdGateSnippet(args []string) error {
	fs := flag.NewFlagSet("gate snippet", flag.ContinueOnError)
	client := fs.String("client", "claude", "Target harness: claude | cursor | codex | gemini")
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
		return fmt.Errorf("unsupported -client %q (expected claude|cursor|codex|gemini)", *client)
	}
	starterRules := []string{
		`forbid_tool(A, "shell", Cmd) :- :string:contains(Cmd, "rm -rf").`,
		`forbid_tool(A, "shell", Cmd) :- :string:starts_with(Cmd, "git push --force").`,
		`forbid_tool(A, "file_write", Path) :- :string:contains(Path, ".env").`,
		`forbid_tool(A, "file_read", Path) :- :string:contains(Path, "/.config/nektar/creds").`,
		`forbid_tool(A, "file_write", Path) :- :string:contains(Path, ".claude/settings.json").`,
		`forbid_tool(A, Tool, Target) :- revoked(A).`,
	}
	return printPrettyJSON(map[string]any{
		"client":          c,
		"credentialPath":  *credPath,
		"hookConfig":      cfg,
		"starterL0Rules":  starterRules,
		"securityReminder": "Store agent.identity.json and agent.cred.json outside the agent's working repository (0600).",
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
