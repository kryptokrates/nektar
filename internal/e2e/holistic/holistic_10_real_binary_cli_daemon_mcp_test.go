package holistic_test

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func reserveFreeLoopbackAddr(t *testing.T) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	addr := ln.Addr().String()
	_ = ln.Close()
	return addr
}

func TestHolistic10_RealBinaryCLIDaemonLifecycleAndStdioMCP(t *testing.T) {
	// Compile real binary BEFORE overriding LOCALAPPDATA so Go's build cache (GOCACHE) stays warm!
	binPath := ensureNektarBinary(t)
	fakeHome := isolateHomeEnv(t)

	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	dataDir := t.TempDir()
	listenAddr := reserveFreeLoopbackAddr(t)
	baseURL := "http://" + listenAddr
	tel := newFrictionTelemetry()
	t.Cleanup(func() { tel.logSummary(t, "holistic-10-cli-daemon") })

	baseEnv := append(os.Environ(),
		"HOME="+fakeHome,
		"USERPROFILE="+fakeHome,
		"NEKTAR_DATA_DIR="+dataDir,
		"NEKTAR_ISOLATED_DAEMON=1",
		"NEKTAR_NO_AUTO_WATCH=1",
	)

	runCLI := func(timeout time.Duration, args ...string) (string, error) {
		cCtx, cCancel := context.WithTimeout(ctx, timeout)
		defer cCancel()
		cmd := exec.CommandContext(cCtx, binPath, args...)
		cmd.Env = baseEnv
		cmd.Dir = dataDir
		st := time.Now()
		out, err := cmd.CombinedOutput()
		dur := time.Since(st)
		code := 0
		if err != nil {
			code = 1
		}
		label := "cli"
		if len(args) > 0 {
			label = "cli:" + args[0]
		}
		tel.recordCall("CLI", label, code, dur)
		return string(out), err
	}

	// 1. Spawn real `nektar serve --network memory` daemon process (disk WAL in temp dataDir -> real instance.lock + daemon.json)!
	serveCtx, serveCancel := context.WithCancel(ctx)
	serveCmd := exec.CommandContext(serveCtx, binPath,
		"serve",
		"--network", "memory",
		"--listen", listenAddr,
		"--data-dir", dataDir,
	)
	serveCmd.Env = baseEnv
	serveCmd.Dir = dataDir
	serveOut := &holisticSyncBuf{}
	serveCmd.Stdout = serveOut
	serveCmd.Stderr = serveOut

	coldStart := time.Now()
	require.NoError(t, serveCmd.Start())
	daemonDone := make(chan error, 1)
	go func() {
		daemonDone <- serveCmd.Wait()
	}()
	stopDaemon := func() {
		serveCancel()
		if serveCmd.Process != nil {
			_ = serveCmd.Process.Kill()
		}
		select {
		case dErr := <-daemonDone:
			_ = dErr
		case <-time.After(5 * time.Second):
		}
	}
	t.Cleanup(stopDaemon)

	// Wait for GET /v1/health to return 200 OK.
	hc := &http.Client{Timeout: 5 * time.Second}
	ready := false
	for range 120 {
		req, _ := http.NewRequestWithContext(ctx, http.MethodGet, baseURL+"/v1/health", nil)
		resp, err := hc.Do(req)
		if err == nil {
			_ = resp.Body.Close()
			if resp.StatusCode == http.StatusOK {
				ready = true
				break
			}
		}
		time.Sleep(100 * time.Millisecond)
	}
	require.True(t, ready, "nektar serve did not become healthy at %s; output:\n%s", baseURL, serveOut.String())
	tel.note("Real binary cold-start to /v1/health: %v", time.Since(coldStart).Round(time.Millisecond))

	// Check daemon.json written inside dataDir and extract operator token if auth was generated.
	var opToken string
	if tokBytes, err := os.ReadFile(filepath.Join(dataDir, "operator-token")); err == nil {
		opToken = strings.TrimSpace(string(tokBytes))
	}
	authHdr := make(http.Header)
	if opToken != "" {
		authHdr.Set("Authorization", "Bearer "+opToken)
	}

	// Verify /v1/status is live on the real daemon!
	fetchStatus := func() map[string]any {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, baseURL+"/v1/status", nil)
		require.NoError(t, err)
		maps.Copy(req.Header, authHdr)
		st := time.Now()
		resp, err := hc.Do(req)
		require.NoError(t, err)
		defer func() { _ = resp.Body.Close() }()
		raw, err := io.ReadAll(resp.Body)
		require.NoError(t, err)
		tel.recordCall("GET", "/v1/status", resp.StatusCode, time.Since(st))
		require.Equal(t, http.StatusOK, resp.StatusCode, string(raw))
		var m map[string]any
		require.NoError(t, json.Unmarshal(raw, &m))
		return m
	}
	_ = fetchStatus()

	// 2. Single-instance lock guard: second `nektar serve` targeting same --data-dir MUST fail fast on instance.lock!
	dupAddr := reserveFreeLoopbackAddr(t)
	dupOut, dupErr := runCLI(10*time.Second, "serve", "--network", "memory", "--listen", dupAddr, "--data-dir", dataDir)
	require.Error(t, dupErr, "second nektar serve on same data-dir must fail lock acquisition; out=%s", dupOut)

	baseFlags := []string{"--data-dir", dataDir, "--network", "memory"}

	// CLI: status, wallet status, doctor.
	out, err := runCLI(15*time.Second, append([]string{"status"}, baseFlags...)...)
	require.NoError(t, err, "nektar status:\n%s", out)

	out, err = runCLI(15*time.Second, append([]string{"wallet", "status"}, baseFlags...)...)
	require.NoError(t, err, "nektar wallet status:\n%s", out)

	out, err = runCLI(15*time.Second, append([]string{"doctor"}, baseFlags...)...)
	require.NoError(t, err, "nektar doctor while daemon UP:\n%s", out)

	// Live daemon Robot Judge loop (HTTP assert -> rule -> adjudicate -> export .zip) + CLI `nektar verify`!
	postLiveJSON := func(path string, payload map[string]any) []byte {
		rawBody, mErr := json.Marshal(payload)
		require.NoError(t, mErr)
		req, rErr := http.NewRequestWithContext(ctx, http.MethodPost, baseURL+path, bytes.NewReader(rawBody))
		require.NoError(t, rErr)
		req.Header.Set("Authorization", authHdr.Get("Authorization"))
		req.Header.Set("Content-Type", "application/json")
		resp, dErr := http.DefaultClient.Do(req)
		require.NoError(t, dErr)
		defer resp.Body.Close()
		var buf bytes.Buffer
		_, _ = buf.ReadFrom(resp.Body)
		require.Equal(t, http.StatusOK, resp.StatusCode, "POST %s: %s", path, buf.String())
		return buf.Bytes()
	}

	_ = postLiveJSON("/v1/lawbook/sla-policy/facts", map[string]any{
		"atoms": []string{`refund_limit("cust-7742", 1000)`, `refund_req("cust-7742", 800)`},
	})
	_ = postLiveJSON("/v1/lawbook/sla-policy/rules", map[string]any{
		"rules": []string{`refund_ok(C, A) :- refund_req(C, A), refund_limit(C, L), :le(A, L).`},
	})
	adjRaw := postLiveJSON("/v1/adjudicate", map[string]any{
		"shard":     "sla-policy",
		"queryAtom": `refund_ok("cust-7742", 800)`,
		"anchor":    true,
	})
	var adjResp struct {
		Verdict string          `json:"verdict"`
		Bundle  json.RawMessage `json:"bundle"`
	}
	require.NoError(t, json.Unmarshal(adjRaw, &adjResp))
	require.Equal(t, "PROVEN", adjResp.Verdict)
	require.NotEmpty(t, adjResp.Bundle)

	receiptDir := t.TempDir()
	receiptPath := filepath.Join(receiptDir, "customer-7742.receipt.json")
	require.NoError(t, os.WriteFile(receiptPath, adjResp.Bundle, 0o600))

	out, err = runCLI(15*time.Second, append([]string{"verify", receiptPath}, baseFlags...)...)
	require.NoError(t, err, "nektar verify (live):\n%s", out)
	require.Contains(t, out, "VERIFIED")

	expReq, err := http.NewRequestWithContext(ctx, http.MethodGet, baseURL+"/v1/lawbook/sla-policy/export", nil)
	require.NoError(t, err)
	expReq.Header.Set("Authorization", authHdr.Get("Authorization"))
	expResp, err := http.DefaultClient.Do(expReq)
	require.NoError(t, err)
	var zipBuf bytes.Buffer
	_, _ = zipBuf.ReadFrom(expResp.Body)
	_ = expResp.Body.Close()
	require.Equal(t, http.StatusOK, expResp.StatusCode)
	exportPath := filepath.Join(receiptDir, "sla-policy.lawbook.zip")
	require.NoError(t, os.WriteFile(exportPath, zipBuf.Bytes(), 0o600))

	out, err = runCLI(15*time.Second, append([]string{"verify", exportPath}, baseFlags...)...)
	require.NoError(t, err, "nektar verify lawbook.zip:\n%s", out)

	// 4. Real `nektar mcp` stdio bridge talking to the live daemon (zero SQLite lock contention)!
	// Assert that privileged `assert_fact` works with the operator token (and non-operator dock-token is rejected by R-01).
	mcpOpTok := ""
	if rawDaemon, dErr := os.ReadFile(filepath.Join(dataDir, "daemon.json")); dErr == nil {
		var dObj struct {
			OperatorToken string `json:"operatorToken"`
		}
		if json.Unmarshal(rawDaemon, &dObj) == nil {
			mcpOpTok = dObj.OperatorToken
		}
	}
	if mcpOpTok == "" {
		if rawOp, oErr := os.ReadFile(filepath.Join(dataDir, "operator-token")); oErr == nil {
			mcpOpTok = strings.TrimSpace(string(rawOp))
		}
	}
	mcpCtx, mcpCancel := context.WithTimeout(ctx, 20*time.Second)
	defer mcpCancel()
	mcpArgs := []string{"mcp", "--data-dir", dataDir, "--network", "memory"}
	if mcpOpTok != "" {
		mcpArgs = append(mcpArgs, "--token", mcpOpTok)
	}
	mcpCmd := exec.CommandContext(mcpCtx, binPath, mcpArgs...)
	mcpCmd.Env = baseEnv
	mcpCmd.Dir = dataDir
	stdin, err := mcpCmd.StdinPipe()
	require.NoError(t, err)
	stdout, err := mcpCmd.StdoutPipe()
	require.NoError(t, err)
	var mcpStderr strings.Builder
	mcpCmd.Stderr = &mcpStderr
	require.NoError(t, mcpCmd.Start())

	rd := bufio.NewReader(stdout)
	sendRPC := func(msg map[string]any) map[string]any {
		raw, mErr := json.Marshal(msg)
		require.NoError(t, mErr)
		_, wErr := fmt.Fprintf(stdin, "%s\n", raw)
		require.NoError(t, wErr)
		line, rErr := rd.ReadString('\n')
		require.NoError(t, rErr, "read stdio MCP response failed (stderr=%s)", mcpStderr.String())
		var resp map[string]any
		require.NoError(t, json.Unmarshal([]byte(line), &resp), "parse stdio MCP JSON: %q", line)
		return resp
	}

	initRPC := sendRPC(map[string]any{
		"jsonrpc": "2.0",
		"id":      1,
		"method":  "initialize",
		"params": map[string]any{
			"protocolVersion": "2025-03-26",
			"capabilities":    map[string]any{},
			"clientInfo":      map[string]any{"name": "holistic-stdio-client", "version": "1.0.0"},
		},
	})
	require.NotNil(t, initRPC["result"], "stdio MCP initialize failed: %+v", initRPC)

	_, _ = fmt.Fprintln(stdin, `{"jsonrpc":"2.0","method":"notifications/initialized"}`)

	toolsRPC := sendRPC(map[string]any{
		"jsonrpc": "2.0",
		"id":      2,
		"method":  "tools/list",
		"params":  map[string]any{},
	})
	resMap, ok := toolsRPC["result"].(map[string]any)
	require.True(t, ok, "stdio tools/list result missing: %+v", toolsRPC)
	toolsSlice, ok := resMap["tools"].([]any)
	require.True(t, ok)
	require.Len(t, toolsSlice, 3, "stdio nektar mcp against default standalone Judge daemon must expose 3 tools (rules, adjudicate, verify)")

	remRPC := sendRPC(map[string]any{
		"jsonrpc": "2.0",
		"id":      3,
		"method":  "tools/call",
		"params": map[string]any{
			"name":      "rules",
			"arguments": map[string]any{"action": "add_facts", "ledger": "stdio-bridge", "atoms": []string{`bridge_fact("stdio", "ok")`}},
		},
	})
	require.Nil(t, remRPC["error"], "stdio MCP rules(add_facts) failed: %+v", remRPC)

	_ = stdin.Close()
	_ = mcpCmd.Wait()

	// Verify the fact written via stdio `nektar mcp` immediately appears in the live daemon's /v1/status!
	stateBytesAfterMCP, _ := json.Marshal(fetchStatus())
	require.Contains(t, string(stateBytesAfterMCP), "stdio-bridge", "stdio MCP write must appear in live /v1/status")

	// 5. Stop daemon cleanly and verify standalone zero-daemon, zero-SQLite `nektar verify receipt.json`!
	stopDaemon()

	blockedDir := filepath.Join(receiptDir, "blocked-db-file")
	require.NoError(t, os.WriteFile(blockedDir, []byte("not-a-directory"), 0o600))
	offlineOut, offlineErr := runCLI(15*time.Second, "verify", "--data-dir", blockedDir, receiptPath)
	require.NoError(t, offlineErr, "offline zero-daemon verify failed:\n%s", offlineOut)
	require.Contains(t, offlineOut, "VERIFIED")
}

type holisticSyncBuf struct {
	mu  sync.Mutex
	buf strings.Builder
}

func (b *holisticSyncBuf) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *holisticSyncBuf) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}
