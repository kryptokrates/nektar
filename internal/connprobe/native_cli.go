package connprobe

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// runNativeClientDiagnostic invokes the AI client's own native MCP diagnostic CLI (where
// available on the host machine) from the user's home directory so we verify that the AI's own
// config parser and health check accept Nektar without conflicts or relative-PATH security blocks.
func runNativeClientDiagnostic(ctx context.Context, home, clientID string, rec *ConnectionRecord) {
	switch clientID {
	case "claude":
		probeNativeClaudeCLI(ctx, home, rec)
	case "codex":
		probeNativeCodexCLI(ctx, home, rec)
	case "devin":
		probeNativeDevinCLI(ctx, home, rec)
	}
}

func runBoundedHomeCLI(ctx context.Context, home, bin string, args ...string) (string, error) {
	pCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	cmd := exec.CommandContext(pCtx, bin, args...) //nolint:gosec // verified local host AI CLI binary
	cmd.Dir = home
	outBytes, err := cmd.CombinedOutput()
	return strings.TrimSpace(string(outBytes)), err
}

type nativeCLIOutcome struct {
	label      string
	ok         bool
	okSummary  string
	okDetail   string
	failPrefix string
	failDetail string
}

func recordNativeCLIResult(rec *ConnectionRecord, out nativeCLIOutcome) {
	rec.NativeCheckTested = true
	rec.NativeCheckOk = out.ok
	if out.ok {
		rec.NativeCheckDetail = out.okSummary
		rec.Checks = append(rec.Checks, VerificationCheck{ID: "client_cli", Label: out.label, Ok: true, Detail: out.okDetail})
		return
	}
	rec.NativeCheckDetail = out.failDetail
	rec.Issues = appendIssue(rec.Issues, out.failPrefix+out.failDetail)
	rec.Checks = append(rec.Checks, VerificationCheck{ID: "client_cli", Label: out.label, Ok: false, Detail: out.failDetail})
}

func probeNativeClaudeCLI(ctx context.Context, home string, rec *ConnectionRecord) {
	bin := ResolveHostAppPath(home, "claude")
	if bin == "" {
		return
	}
	out, err := runBoundedHomeCLI(ctx, home, bin, "mcp", "get", "nektar")
	low := strings.ToLower(out)
	failed := err != nil || strings.Contains(low, "failed to connect") || strings.Contains(low, "no mcp server found")
	recordNativeCLIResult(rec, nativeCLIOutcome{
		label:      "Claude native MCP check",
		ok:         !failed,
		okSummary:  "claude mcp get nektar: Connected",
		okDetail:   "claude mcp get nektar confirmed live connection",
		failPrefix: "Claude CLI rejected MCP config: ",
		failDetail: firstLineOrFallback(out, "claude mcp get nektar failed"),
	})
}

func probeNativeCodexCLI(ctx context.Context, home string, rec *ConnectionRecord) {
	cliBin := firstHostMatch([]string{"codex"}, []string{
		filepath.Join(resolveAppData(home), "npm", "codex"+cmdSuffix()),
		filepath.Join(home, ".local", "bin", "codex"+exeSuffix()),
	}, nil)
	if cliBin == "" {
		return
	}
	out, err := runBoundedHomeCLI(ctx, home, cliBin, "mcp", "get", "nektar")
	low := strings.ToLower(out)
	failed := err != nil || strings.Contains(low, "disabled") || strings.Contains(low, "no mcp server")
	recordNativeCLIResult(rec, nativeCLIOutcome{
		label:      "Codex native MCP check",
		ok:         !failed,
		okSummary:  "codex mcp get nektar: enabled",
		okDetail:   "codex mcp get nektar confirmed enabled & valid TOML",
		failPrefix: "Codex CLI check failed: ",
		failDetail: firstLineOrFallback(out, "codex mcp get nektar failed"),
	})
}

func probeNativeDevinCLI(ctx context.Context, home string, rec *ConnectionRecord) {
	cliBin := firstHostMatch([]string{"devin"}, []string{
		filepath.Join(resolveLocalAppData(home), "Programs", "Devin", "resources", "app", "extensions", "windsurf", "devin", "bin", "devin"+exeSuffix()),
		filepath.Join(home, ".local", "bin", "devin"+exeSuffix()),
	}, nil)
	if cliBin == "" {
		return
	}
	out, err := runBoundedHomeCLI(ctx, home, cliBin, "mcp", "list")
	failed := err != nil || !strings.Contains(strings.ToLower(out), "nektar")
	recordNativeCLIResult(rec, nativeCLIOutcome{
		label:      "Devin native MCP check",
		ok:         !failed,
		okSummary:  "devin mcp list: nektar registered globally",
		okDetail:   "devin mcp list confirmed global user MCP registration",
		failPrefix: "Devin CLI check failed: ",
		failDetail: firstLineOrFallback(out, "devin mcp list did not show nektar in user config"),
	})
}

func firstLineOrFallback(raw, fallback string) string {
	for _, ln := range strings.Split(strings.ReplaceAll(raw, "\r\n", "\n"), "\n") {
		if t := strings.TrimSpace(ln); t != "" {
			if len(t) > 140 {
				return t[:140] + "..."
			}
			return t
		}
	}
	return fallback
}

func runHTTPMCPProbe(ctx context.Context, mcpURL string, hdrs map[string]string) (int, bool, int64, error) {
	if !strings.HasPrefix(mcpURL, "http://127.0.0.1:") && !strings.HasPrefix(mcpURL, "http://localhost:") {
		return 0, false, 0, fmt.Errorf("non-loopback MCP URL %q", mcpURL)
	}
	pCtx, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()
	hc := &http.Client{Timeout: 3 * time.Second}
	start := time.Now()

	initFrame, sessionID, err := postHTTPMCPRPC(pCtx, hc, mcpURL, hdrs, "",
		`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2024-11-05","capabilities":{},"clientInfo":{"name":"nektar-connprobe","version":"1.0"}}}`)
	if err != nil {
		return 0, false, time.Since(start).Milliseconds(), err
	}
	if initFrame.Error != nil {
		return 0, false, time.Since(start).Milliseconds(), errors.New(initFrame.Error.Message)
	}
	if initFrame.Result.ProtocolVersion == "" {
		return 0, false, time.Since(start).Milliseconds(), errors.New("empty protocolVersion in HTTP MCP initialize")
	}

	listFrame, _, err := postHTTPMCPRPC(pCtx, hc, mcpURL, hdrs, sessionID,
		`{"jsonrpc":"2.0","id":2,"method":"tools/list","params":{}}`)
	if err != nil {
		return 0, false, time.Since(start).Milliseconds(), err
	}
	if listFrame.Error != nil {
		return 0, false, time.Since(start).Milliseconds(), errors.New(listFrame.Error.Message)
	}
	hasCore := false
	callName, callArgs := "", ""
	for _, tl := range listFrame.Result.Tools {
		switch tl.Name {
		case "nektar":
			hasCore, callName, callArgs = true, "nektar", `{"do":"rules","text":"status"}`
		case "spaces":
			hasCore, callName, callArgs = true, "spaces", `{"action":"list"}`
		case "rules":
			hasCore = true
			if callName == "" {
				callName, callArgs = "rules", `{"action":"status"}`
			}
		case "remember", "recall", "adjudicate", "verify", "hygiene":
			hasCore = true
		}
	}
	if !hasCore {
		return 0, false, time.Since(start).Milliseconds(), errors.New("HTTP MCP server returned 0 Nektar tools")
	}
	toolCount := len(listFrame.Result.Tools)
	if callName == "" {
		return toolCount, false, time.Since(start).Milliseconds(), nil
	}
	callBody := fmt.Sprintf(`{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":%q,"arguments":%s}}`, callName, callArgs)
	callFrame, _, err := postHTTPMCPRPC(pCtx, hc, mcpURL, hdrs, sessionID, callBody)
	lat := time.Since(start).Milliseconds()
	if err != nil {
		return toolCount, false, lat, err
	}
	if callFrame.Error != nil {
		return toolCount, false, lat, fmt.Errorf("MCP tool call %s failed: %s", callName, callFrame.Error.Message)
	}
	if callFrame.Result.IsError {
		return toolCount, false, lat, fmt.Errorf("MCP tool call %s returned error from backend", callName)
	}
	return toolCount, true, lat, nil
}

func postHTTPMCPRPC(ctx context.Context, hc *http.Client, mcpURL string, hdrs map[string]string, sessionID, payload string) (mcpProbeRPCMsg, string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, mcpURL, strings.NewReader(payload)) //nolint:gosec // strictly loopback URL checked in caller
	if err != nil {
		return mcpProbeRPCMsg{}, "", err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	for k, v := range hdrs {
		req.Header.Set(k, v)
	}
	if sessionID != "" {
		req.Header.Set("Mcp-Session-Id", sessionID)
	}
	resp, err := hc.Do(req) //nolint:gosec // strictly loopback URL checked in caller
	if err != nil {
		return mcpProbeRPCMsg{}, "", err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return mcpProbeRPCMsg{}, "", fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	nextSid := firstNonEmpty(strings.TrimSpace(resp.Header.Get("Mcp-Session-Id")), sessionID)
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return mcpProbeRPCMsg{}, nextSid, err
	}
	msg, err := decodeHTTPMCPRPCBody(resp.Header.Get("Content-Type"), raw)
	return msg, nextSid, err
}

func decodeHTTPMCPRPCBody(contentType string, raw []byte) (mcpProbeRPCMsg, error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		return mcpProbeRPCMsg{}, errors.New("empty HTTP MCP response body")
	}
	if strings.Contains(strings.ToLower(contentType), "text/event-stream") ||
		bytes.HasPrefix(trimmed, []byte("event:")) || bytes.HasPrefix(trimmed, []byte("data:")) {
		for ln := range strings.SplitSeq(string(trimmed), "\n") {
			if after, ok := strings.CutPrefix(strings.TrimSpace(ln), "data:"); ok {
				cand := strings.TrimSpace(after)
				var m mcpProbeRPCMsg
				if cand != "" && json.Unmarshal([]byte(cand), &m) == nil && (m.ID != 0 || m.Error != nil) {
					return m, nil
				}
			}
		}
		return mcpProbeRPCMsg{}, errors.New("no JSON-RPC frame in HTTP MCP event-stream")
	}
	var m mcpProbeRPCMsg
	if err := json.Unmarshal(trimmed, &m); err != nil {
		return mcpProbeRPCMsg{}, fmt.Errorf("invalid JSON-RPC response: %w", err)
	}
	return m, nil
}

func unquoteTomlString(raw string) string {
	s := strings.TrimSpace(raw)
	if strings.HasPrefix(s, "'") && strings.HasSuffix(s, "'") && len(s) >= 2 {
		return s[1 : len(s)-1]
	}
	if u, err := strconv.Unquote(s); err == nil {
		return u
	}
	return strings.Trim(s, `"'`)
}

func unquoteYAMLVal(raw string) string {
	s := strings.TrimSpace(raw)
	if u, err := strconv.Unquote(s); err == nil {
		return u
	}
	return strings.Trim(s, `"'`)
}

func parseYAMLInlineList(raw string) []string {
	s := strings.TrimSpace(raw)
	if !strings.HasPrefix(s, "[") || !strings.HasSuffix(s, "]") {
		return nil
	}
	inner := strings.TrimSpace(s[1 : len(s)-1])
	if inner == "" {
		return nil
	}
	var out []string
	for _, p := range strings.Split(inner, ",") {
		if v := unquoteYAMLVal(p); v != "" {
			out = append(out, v)
		}
	}
	return out
}

func extractStringSlice(v any) []string {
	arr, ok := v.([]any)
	if !ok {
		return nil
	}
	var out []string
	for _, item := range arr {
		if s, okS := item.(string); okS {
			out = append(out, s)
		}
	}
	return out
}

func extractHeadersMap(entry map[string]any) map[string]string {
	out := map[string]string{}
	if hm, ok := entry["headers"].(map[string]any); ok {
		for k, v := range hm {
			if s, okS := v.(string); okS {
				out[k] = s
			}
		}
	}
	return out
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if strings.TrimSpace(v) != "" {
			return strings.TrimSpace(v)
		}
	}
	return ""
}

func appendIssue(issues []string, msg string) []string {
	msg = strings.TrimSpace(msg)
	if msg == "" {
		return issues
	}
	for _, ex := range issues {
		if ex == msg {
			return issues
		}
	}
	return append(issues, msg)
}

func isBareNektarBin(val, base string) bool {
	s := strings.ToLower(strings.TrimSpace(val))
	return s == base || s == base+".exe"
}
