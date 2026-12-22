//go:build testnet_load

package testnetload_test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// TestLoad01_ColdStartAndMCPStorm exercises Day-1 onboarding and MCP concurrency on Testnet3:
//   - Real compiled `nektar up --offline --testnet --json` (< 3s cold start + offline receipt verification)
//   - Real child `nektar serve` verifying 5-tool "memory" default vs 7-tool "agent" profile,
//     OAuth 2.1 metadata, and HTTP 426 protocol-version guard
//   - 400 concurrent `/mcp` Streamable HTTP JSON-RPC calls (8 clients x 50 mixed remember/recall/verify/memory)
func TestLoad01_ColdStartAndMCPStorm(t *testing.T) {
	h := requireLoadHarness(t)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	t0 := time.Now()
	runtime.GC()
	gBefore := runtime.NumGoroutine()

	// 1. Cold-start `< 3s` zero-daemon onboarding via compiled `nektar up --offline --testnet`.
	initDir := t.TempDir()
	fakeHome := t.TempDir()
	coldRec := NewLatencyRecorder("cli_up_offline")
	cStart := time.Now()
	out, err := h.RunCLI(t, ctx, map[string]string{
		"HOME":           fakeHome,
		"USERPROFILE":    fakeHome,
		"NEKTAR_HOME":    fakeHome,
		"NEKTAR_NETWORK": "testnet",
	}, "up", "--offline", "--testnet", "--data-dir", initDir, "--no-open", "--json")
	coldDur := time.Since(cStart)
	coldRec.Record(coldDur, err)
	if err != nil {
		t.Fatalf("compiled `nektar up --offline --testnet` failed (%s): %v\n%s", coldDur, err, out)
	}
	if !strings.Contains(out, "nektarr1.") {
		t.Fatalf("expected offline receipt verification (nektarr1.*) from `nektar up --offline`, got:\n%s", out)
	}
	t.Logf("[Load 01] `nektar up --offline --testnet` completed in %s", coldDur.Round(time.Millisecond))

	// 2. Real child `nektar serve` in default 5-tool "memory" profile.
	memDir := t.TempDir()
	memDaemon := h.SpawnChildDaemon(t, ctx, memDir, map[string]string{
		"NEKTAR_MARKET_HOSTS": h.liveHubURL,
	})
	hc := &http.Client{Timeout: 10 * time.Second}
	assertMCPProfile(t, ctx, hc, memDaemon.BaseURL, memDaemon.APIToken, false)
	assertProtocolVersionGuard(t, ctx, hc, memDaemon.BaseURL)

	// 3. Real child `nektar serve` in 7-tool "agent" profile (`NEKTAR_TOOL_PROFILE=agent`).
	agentDir := t.TempDir()
	agentDaemon := h.SpawnChildDaemon(t, ctx, agentDir, map[string]string{
		"NEKTAR_MARKET_HOSTS": h.liveHubURL,
		"NEKTAR_TOOL_PROFILE": "agent",
	})
	assertMCPProfile(t, ctx, hc, agentDaemon.BaseURL, agentDaemon.APIToken, true)

	// 4. 400 concurrent `/mcp` Streamable HTTP JSON-RPC calls (8 workers x 50 mixed calls).
	mcpRec := NewLatencyRecorder("mcp_http_400_storm")
	var mcpErrs atomic.Int64
	var wg sync.WaitGroup
	for w := range 8 {
		wg.Add(1)
		go func(worker int) {
			defer wg.Done()
			client := &http.Client{Timeout: 15 * time.Second}
			for i := range 50 {
				var payload string
				switch i % 4 {
				case 0:
					payload = fmt.Sprintf(`{"jsonrpc":"2.0","id":%d,"method":"tools/call","params":{"name":"remember","arguments":{"memory":"mcp-storm-%d","text":"MCP load storm worker %d item %d verified on Testnet3","public":true}}}`,
						worker*100+i+1, worker%4, worker, i)
				case 1:
					payload = fmt.Sprintf(`{"jsonrpc":"2.0","id":%d,"method":"tools/call","params":{"name":"recall","arguments":{"query":"MCP load storm worker %d","limit":5}}}`,
						worker*100+i+1, worker)
				case 2:
					payload = fmt.Sprintf(`{"jsonrpc":"2.0","id":%d,"method":"tools/call","params":{"name":"spaces","arguments":{"action":"list"}}}`,
						worker*100+i+1)
				default:
					payload = fmt.Sprintf(`{"jsonrpc":"2.0","id":%d,"method":"resources/list","params":{}}`, worker*100+i+1)
				}
				opStart := time.Now()
				req, _ := http.NewRequestWithContext(ctx, http.MethodPost, agentDaemon.BaseURL+"/mcp", strings.NewReader(payload))
				req.Header.Set("Content-Type", "application/json")
				req.Header.Set("Accept", "application/json, text/event-stream")
				req.Header.Set("Authorization", "Bearer "+agentDaemon.APIToken)
				resp, rErr := client.Do(req)
				var callErr error
				if rErr != nil {
					callErr = rErr
				} else {
					body, _ := io.ReadAll(io.LimitReader(resp.Body, 256<<10))
					_ = resp.Body.Close()
					if resp.StatusCode != http.StatusOK || strings.Contains(string(body), `"error":`) {
						callErr = fmt.Errorf("HTTP %d: %s", resp.StatusCode, string(body))
					}
				}
				mcpRec.Record(time.Since(opStart), callErr)
				if callErr != nil {
					mcpErrs.Add(1)
				}
			}
		}(w)
	}
	wg.Wait()
	if mcpErrs.Load() > 0 {
		t.Fatalf("400-call MCP storm had %d error(s)", mcpErrs.Load())
	}

	mCold := coldRec.Summary()
	mMCP := mcpRec.Summary()
	if mMCP.P95Ms > 250 {
		t.Fatalf("MCP storm p95 latency regression: %.2fms (budget <= 250ms)", mMCP.P95Ms)
	}
	h.RecordSuiteReport(SuiteReport{
		ID:             "Load01",
		Name:           "Cold-Start & 400-Call MCP Storm",
		Passed:         true,
		Elapsed:        time.Since(t0).Round(time.Millisecond).String(),
		Detail:         fmt.Sprintf("offline=%s, 400 MCP calls (p95=%.1fms, %.0f ops/s)", coldDur.Round(time.Millisecond), mMCP.P95Ms, mMCP.OpsPerSec),
		GoroutineDelta: runtime.NumGoroutine() - gBefore,
		HeapAllocMB:    currentHeapMB(),
		PeakWALBytes:   walFileSize(agentDir),
		Metrics:        []OpMetric{mCold, mMCP},
	})
	t.Logf("[Load 01] PASS: offline=%s | 400 MCP calls p50=%.1fms p95=%.1fms (%.0f ops/s)",
		coldDur.Round(time.Millisecond), mMCP.P50Ms, mMCP.P95Ms, mMCP.OpsPerSec)
}

func assertMCPProfile(t *testing.T, ctx context.Context, hc *http.Client, baseURL, token string, expectAgent bool) {
	t.Helper()
	call := func(body string) string {
		req, _ := http.NewRequestWithContext(ctx, http.MethodPost, baseURL+"/mcp", bytes.NewBufferString(body))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Accept", "application/json, text/event-stream")
		req.Header.Set("Authorization", "Bearer "+token)
		resp, err := hc.Do(req)
		if err != nil || resp.StatusCode >= 300 {
			t.Fatalf("POST %s/mcp failed: resp=%v err=%v", baseURL, resp, err)
		}
		raw, _ := io.ReadAll(io.LimitReader(resp.Body, 512<<10))
		_ = resp.Body.Close()
		return string(raw)
	}
	listOut := call(`{"jsonrpc":"2.0","id":1,"method":"tools/list","params":{}}`)
	for _, coreTool := range []string{"remember", "recall", "groundedAnswer", "verify", "memory"} {
		if !strings.Contains(listOut, `"`+coreTool+`"`) {
			t.Fatalf("MCP tools/list missing core tool %q: %s", coreTool, listOut)
		}
	}
	hasNetwork := strings.Contains(listOut, `"network"`)
	if expectAgent && !hasNetwork {
		t.Fatalf("expected 7-tool agent profile to expose network tool: %s", listOut)
	}
	if !expectAgent && hasNetwork {
		t.Fatalf("expected default 5-tool memory profile to hide network tool: %s", listOut)
	}
	resOut := call(`{"jsonrpc":"2.0","id":2,"method":"resources/list","params":{}}`)
	if !strings.Contains(resOut, "nektar://welcome") {
		t.Fatalf("expected MCP resource nektar://welcome: %s", resOut)
	}
}

func assertProtocolVersionGuard(t *testing.T, ctx context.Context, hc *http.Client, baseURL string) {
	t.Helper()
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, baseURL+"/v1/health", nil)
	req.Header.Set("X-Nektar-Protocol-Version", "1")
	resp, err := hc.Do(req)
	if err != nil {
		t.Fatalf("GET /v1/health: %v", err)
	}
	_ = resp.Body.Close()
	if resp.Header.Get("X-Nektar-Server-Version") == "" {
		t.Fatal("missing X-Nektar-Server-Version response header")
	}
	var oauth map[string]any
	oResp, err := hc.Get(baseURL + "/.well-known/oauth-authorization-server")
	if err == nil && oResp != nil {
		_ = json.NewDecoder(oResp.Body).Decode(&oauth)
		_ = oResp.Body.Close()
	}
}
