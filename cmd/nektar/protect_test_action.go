package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"strings"
	"time"

	authhttp "github.com/bsv-blockchain/go-sdk/auth/clients/authhttp"

	"github.com/kryptokrates/nektar-core/core"
	"github.com/kryptokrates/nektar/internal/reasoning"
)

type protectLiveTestOpts struct {
	Input   string
	Tool    string
	Shard   string
	Strict  bool
	DataDir string
	Network string
	AsJSON  bool
}

type protectTestOutcome struct {
	Input     string
	Tool      string
	Allowed   bool
	Verdict   string
	Message   string
	Receipt   string
	ElapsedMs int64
	GateErr   error
	AsJSON    bool
}

func resolveProtectTestToolAndTarget(toolFlag, rawInput string) (string, string) {
	t := strings.ToLower(strings.TrimSpace(toolFlag))
	in := strings.TrimSpace(rawInput)
	if t != "" && t != "auto" {
		return t, in
	}
	low := strings.ToLower(in)
	switch {
	case strings.HasPrefix(low, "mcp__") || strings.HasPrefix(low, "mcp:") || strings.HasPrefix(low, "mcp."):
		return "mcp", in
	case strings.HasPrefix(low, "http://") || strings.HasPrefix(low, "https://"):
		return "network", in
	case strings.HasPrefix(low, "read "):
		return "file_read", strings.TrimSpace(in[5:])
	case strings.HasPrefix(low, "write ") || strings.HasPrefix(low, "edit "):
		_, rest, _ := strings.Cut(in, " ")
		return "file_write", strings.TrimSpace(rest)
	case strings.HasPrefix(low, "delete "):
		return "delete", strings.TrimSpace(in[7:])
	case strings.HasPrefix(low, "door ") || strings.HasPrefix(low, "door:"):
		return "door", strings.TrimSpace(in[5:])
	default:
		return "shell", in
	}
}

func buildProtectTestHookPayload(toolKind, target string) ([]byte, bool) {
	switch toolKind {
	case "file_write", "write", "edit":
		b, _ := json.Marshal(map[string]any{"hook_event_name": "PreToolUse", "tool_name": "Write", "tool_input": map[string]any{"file_path": target}})
		return b, true
	case "file_read", "read":
		b, _ := json.Marshal(map[string]any{"hook_event_name": "PreToolUse", "tool_name": "Read", "tool_input": map[string]any{"file_path": target}})
		return b, true
	case "delete", "del":
		b, _ := json.Marshal(map[string]any{"hook_event_name": "PreToolUse", "tool_name": "delete_file", "tool_input": map[string]any{"file_path": target}})
		return b, true
	case "network", "url", "domain":
		b, _ := json.Marshal(map[string]any{"hook_event_name": "PreToolUse", "tool_name": "WebFetch", "tool_input": map[string]any{"url": target}})
		return b, true
	case "mcp":
		toolName := target
		toolIn := map[string]any{}
		if head, rest, ok := strings.Cut(target, " "); ok && strings.TrimSpace(rest) != "" {
			toolName = strings.TrimSpace(head)
			toolIn["target"] = strings.TrimSpace(rest)
		} else if !strings.HasPrefix(strings.ToLower(toolName), "mcp") {
			toolName = "mcp__" + toolName
		}
		b, _ := json.Marshal(map[string]any{"hook_event_name": "PreToolUse", "tool_name": toolName, "tool_input": toolIn})
		return b, true
	case "door", "memory_export", "memory_write":
		return nil, false
	default:
		b, _ := json.Marshal(map[string]any{"hook_event_name": "PreToolUse", "tool_name": "Bash", "tool_input": map[string]any{"command": target}})
		return b, true
	}
}

func runProtectLiveTest(opts protectLiveTestOpts) error {
	_, credPath := resolveLocalGateIdentityAndCredPaths()
	if _, err := os.Stat(credPath); err != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 25*time.Second)
		defer cancel()
		if _, pErr := executeProtect(ctx, protectOptions{
			PackID:  "soul_baseline",
			Shard:   opts.Shard,
			Network: opts.Network,
			DataDir: opts.DataDir,
			NoHooks: true,
		}); pErr != nil {
			return fmt.Errorf("auto-initialize Rules for --test: %w", pErr)
		}
	}

	effTool, effTarget := resolveProtectTestToolAndTarget(opts.Tool, opts.Input)
	payloadBytes, isGateHook := buildProtectTestHookPayload(effTool, effTarget)
	if !isGateHook {
		return runProtectSpecialAdjudicateTest(opts, effTool, effTarget, credPath)
	}

	mode := "guardrail"
	if opts.Strict {
		mode = "strict"
	}
	// Make sure default-deny Safe Drafts / Notes Only protection also applies strictly to test actions when armed.
	gateArgs := []string{"-client", "hermes", "-mode", mode, "-space", opts.Shard, "-credential", credPath}
	if info, ok := detectDaemon(opts.DataDir, opts.Network); ok && info != nil {
		gateArgs = append(gateArgs, "-server", info.URL)
	}
	t0 := time.Now()
	var outBuf, errBuf bytes.Buffer
	gErr := runGatePreToolUse(gateArgs, bytes.NewReader(payloadBytes), &outBuf, &errBuf)
	elapsedMs := time.Since(t0).Milliseconds()

	var resp struct {
		Action  string `json:"action"`
		Verdict string `json:"verdict"`
		Reason  string `json:"reason"`
		Receipt string `json:"receipt"`
		Message string `json:"message"`
	}
	_ = json.Unmarshal(outBuf.Bytes(), &resp)
	allowed := gErr == nil && resp.Action == "allow"
	verdict := resp.Verdict
	if verdict == "" {
		if allowed {
			verdict = "ALLOWED"
		} else {
			verdict = "DENIED"
		}
	}
	msg := firstNonEmptyCLI(resp.Message, resp.Reason, strings.TrimSpace(errBuf.String()))
	if strings.Contains(strings.ToLower(msg), "clearanceroot mismatch") {
		msg = "Local access pass needs a quick refresh — restart Nektar or turn on a protection pack below."
	}
	return emitProtectTestResult(protectTestOutcome{
		Input:     opts.Input,
		Tool:      effTool,
		Allowed:   allowed,
		Verdict:   verdict,
		Message:   msg,
		Receipt:   resp.Receipt,
		ElapsedMs: elapsedMs,
		GateErr:   gErr,
		AsJSON:    opts.AsJSON,
	})
}

func runProtectSpecialAdjudicateTest(opts protectLiveTestOpts, effTool, effTarget, credPath string) error {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	bundle, pw, err := loadAgentCredential(ctx, credPath, "")
	if err != nil {
		return err
	}
	srv := strings.TrimSpace(bundle.ServerURL)
	if info, ok := detectDaemon(opts.DataDir, opts.Network); ok && info != nil {
		srv = info.URL
	}
	if srv == "" {
		return errors.New("live Rules daemon not running — start with `nektar up`")
	}

	qP := reasoning.QuoteMangleString(bundle.PrincipalPubHex)
	qSp := reasoning.QuoteMangleString(opts.Shard)
	var queryAtom, prohibAtom string
	var queryFacts []string
	ctxAttrs := map[string]string{}

	switch effTool {
	case "door":
		doorID := core.NormalizeDoorIdentifier(effTarget)
		if doorID == "" {
			doorID = "TEST_DOOR"
		}
		qDoor := reasoning.QuoteMangleString(doorID)
		queryAtom = fmt.Sprintf(`can_unlock_door(%s, %s, %s)`, qP, qSp, qDoor)
		prohibAtom = fmt.Sprintf(`forbid_door(%s, %s, %s)`, qP, qSp, qDoor)
		queryFacts = []string{fmt.Sprintf(`req_door_unlock(%s, %s, %s)`, qP, qSp, qDoor)}
		ctxAttrs["door_name"] = doorID
		ctxAttrs["door_space"] = opts.Shard
	default:
		op := "export"
		if effTool == "memory_write" {
			op = "write"
		}
		qOp := reasoning.QuoteMangleString(op)
		qT := reasoning.QuoteMangleString(firstNonEmptyStr(effTarget, "MEMORY.md"))
		queryAtom = fmt.Sprintf(`allow_%s("web", %s, %s)`, op, qSp, qT)
		prohibAtom = fmt.Sprintf(`forbid_memory_op(%s, "web", %s, %s)`, qOp, qSp, qT)
		queryFacts = []string{
			fmt.Sprintf(`req_memory_op(%s, "web", %s, %s)`, qOp, qSp, qT),
			fmt.Sprintf(`req_zone_export("web", %s, 25)`, qSp),
		}
		ctxAttrs["memory_op"] = op
		ctxAttrs["untrusted_channel"] = "true"
		ctxAttrs["gate_target"] = firstNonEmptyStr(effTarget, "MEMORY.md")
	}

	reqBody, _ := json.Marshal(map[string]any{
		"shard": opts.Shard, "queryAtom": queryAtom, "prohibitionQueryAtom": prohibAtom,
		"queryFacts": queryFacts, "keyRing": bundle.KeyRing, "contextAttrs": ctxAttrs,
	})
	af := authhttp.New(pw, authhttp.WithoutLogging())
	t0 := time.Now()
	resp, err := af.Fetch(ctx, strings.TrimRight(srv, "/")+"/v1/adjudicate", &authhttp.SimplifiedFetchRequestOptions{
		Method: http.MethodPost, Headers: map[string]string{"Content-Type": "application/json"}, Body: reqBody,
	})
	elapsedMs := time.Since(t0).Milliseconds()
	if err != nil {
		return err
	}
	defer func() { _ = resp.Body.Close() }()
	var adj struct {
		Verdict      string `json:"verdict"`
		ReceiptToken string `json:"receiptToken"`
		Reason       string `json:"reason"`
	}
	_ = json.NewDecoder(resp.Body).Decode(&adj)
	allowed := adj.Verdict != "DENIED"
	verdict := firstNonEmptyStr(adj.Verdict, "ALLOWED")
	return emitProtectTestResult(protectTestOutcome{
		Input: opts.Input, Tool: effTool, Allowed: allowed, Verdict: verdict,
		Message: firstNonEmptyStr(adj.Reason, fmt.Sprintf("%s (%s on %s)", verdict, effTool, opts.Shard)),
		Receipt: adj.ReceiptToken, ElapsedMs: elapsedMs, AsJSON: opts.AsJSON,
	})
}

func emitProtectTestResult(out protectTestOutcome) error {
	if out.AsJSON {
		return printJSON(map[string]any{
			"ok": true, "command": out.Input, "tool": out.Tool, "allowed": out.Allowed,
			"verdict": out.Verdict, "elapsedMs": out.ElapsedMs, "receipt": out.Receipt, "message": out.Message,
		})
	}
	if out.Allowed {
		fmt.Printf("✓ %s · [%s] %q allowed (%dms)\n", out.Verdict, out.Tool, out.Input, out.ElapsedMs)
	} else {
		var exitErr cliExitError
		if !errors.As(out.GateErr, &exitErr) && out.GateErr != nil {
			return out.GateErr
		}
		fmt.Printf("✗ DENIED outside AI · [%s] %q blocked (%dms)\n", out.Tool, out.Input, out.ElapsedMs)
	}
	if out.Receipt != "" {
		shortTok := out.Receipt
		if len(shortTok) > 44 {
			shortTok = shortTok[:44] + "..."
		}
		fmt.Printf("  Signed proof   : %s\n", shortTok)
	}
	return nil
}
