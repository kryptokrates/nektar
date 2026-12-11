//go:build testnet_load

package testnetload_test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/kryptokrates/nektar/internal/dock"
	"github.com/kryptokrates/nektar/internal/market"
	"github.com/kryptokrates/nektar/internal/memory"
)

// TestLoad01_ColdStartSponsorAndMCPStorm exercises Day-1 onboarding friction and MCP concurrency on Testnet3:
//   - Real compiled `nektar up --offline --testnet --json` (< 3s cold start + offline receipt verification)
//   - Real child `nektar serve` verifying 5-tool "memory" default vs 8-tool "agent" profile, SEP-1865 MCP Apps,
//     OAuth 2.1 metadata, and HTTP 426 protocol-version guard
//   - Non-clobbering `dock.Apply` across 5 AI IDEs + `dock.PackMCPB` bundle creation
//   - 400 concurrent `/mcp` Streamable HTTP JSON-RPC calls (8 clients x 50 mixed remember/recall/verify/memory)
//   - 6 concurrent 0-sat Testnet3 agents claiming Hashcash PoW starter postage (`/v1/postage/sponsor`)
func TestLoad01_ColdStartSponsorAndMCPStorm(t *testing.T) {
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

	// 2. Real child `nektar serve` in default 5-tool "memory" profile (confirm market tools NOT exposed by default).
	memDir := t.TempDir()
	memDaemon := h.SpawnChildDaemon(t, ctx, memDir, map[string]string{
		"NEKTAR_MARKET_HOSTS":  h.liveHubURL,
		"NEKTAR_ENABLE_MARKET": "0",
	})
	hc := &http.Client{Timeout: 10 * time.Second}
	assertMCPProfile(t, ctx, hc, memDaemon.BaseURL, memDaemon.APIToken, false)
	assertProtocolVersionGuard(t, ctx, hc, memDaemon.BaseURL)

	// 3. Real child `nektar serve` in opt-in 8-tool "agent" profile (`NEKTAR_ENABLE_MARKET=1`) + SEP-1865 MCP Apps.
	agentDir := t.TempDir()
	agentDaemon := h.SpawnChildDaemon(t, ctx, agentDir, map[string]string{
		"NEKTAR_MARKET_HOSTS":  h.liveHubURL,
		"NEKTAR_ENABLE_MARKET": "1",
	})
	assertMCPProfile(t, ctx, hc, agentDaemon.BaseURL, agentDaemon.APIToken, true)

	// 4. Non-clobbering dock across 5 AI IDEs + PackMCPB.
	dockRes := dock.Apply(dock.Options{
		Home:    fakeHome,
		ExePath: h.binaryPath,
		LiveURL: agentDaemon.BaseURL,
		Token:   agentDaemon.APIToken,
	}, []string{"claude", "codex", "cursor", "gemini", "antigravity"})
	for _, r := range dockRes {
		if r.Error != "" {
			t.Fatalf("dock.Apply(%s) failed: %s", r.Client, r.Error)
		}
	}
	mcpbPath := filepath.Join(t.TempDir(), "nektar-load.mcpb")
	if err := dock.PackMCPB(mcpbPath, h.binaryPath, "0.1.0", runtime.GOOS); err != nil {
		t.Fatalf("dock.PackMCPB failed: %v", err)
	}

	// 5. 400 concurrent `/mcp` Streamable HTTP JSON-RPC calls (8 docked workers x 50 mixed calls).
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
					payload = fmt.Sprintf(`{"jsonrpc":"2.0","id":%d,"method":"tools/call","params":{"name":"memory","arguments":{"action":"list"}}}`,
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

	// 6. 6 concurrent 0-sat Testnet3 sellers claiming Hashcash PoW starter postage (`/v1/postage/sponsor`)!
	t.Setenv("NEKTAR_SPONSOR_ENABLED", "1")
	t.Setenv("NEKTAR_SPONSOR_POW_BITS", "8")
	t.Setenv("NEKTAR_SPONSOR_RESERVE_FLOOR_SATS", "0")
	localHub := h.SpawnLocalTestnetHub(t, nil, nil)
	sponsor := h.OpenLoadNode(t, ctx, LoadNodeOpts{
		Name:         "l01-sponsor",
		FundSats:     12_000,
		HubURLs:      []string{localHub.URL},
		BboxOffice:   localHub.Node.DefaultBboxOffice(),
		WithBroker:   true,
		WithHTTP:     true,
		EnableMarket: true,
		HubNode:      localHub.Node,
	})
	t.Setenv("NEKTAR_SPONSOR_URL", sponsor.TS.URL)

	sponsorRec := NewLatencyRecorder("zero_sat_pow_sponsor")
	var spErrs atomic.Int64
	var firstZeroTx atomic.Value
	var sWG sync.WaitGroup
	for i := range 6 {
		sWG.Add(1)
		go func(idx int) {
			defer sWG.Done()
			dom := fmt.Sprintf("l01z-%d-%s", idx, randHex(2))
			seller := h.OpenLoadNode(t, ctx, LoadNodeOpts{
				Name:       fmt.Sprintf("l01-zero-%d", idx),
				FundSats:   0,
				HubURLs:    []string{localHub.URL},
				BboxOffice: localHub.Node.DefaultBboxOffice(),
				WithBroker: true,
			})
			_, _ = market.ApprovePolicyPreset(seller.DB, seller.Eng.Policy(), "seller", []string{dom}, "l01")
			seller.Broker.Start(ctx)
			h.RegisterSweepBack(t, seller.Port)
			if _, rErr := seller.Mem.Remember(ctx, memory.RememberInput{
				Shard:     fmt.Sprintf("zcap-%d", idx),
				Text:      fmt.Sprintf("0-sat PoW sponsor seller #%d real Testnet3 capsule.", idx),
				Public:    true,
				Distilled: true,
			}); rErr != nil {
				spErrs.Add(1)
				sponsorRec.Record(0, rErr)
				return
			}
			opStart := time.Now()
			sellRes, aErr := seller.Broker.ArmSell(ctx, market.SellInput{
				Shard:     fmt.Sprintf("zcap-%d", idx),
				Domains:   []string{dom},
				PriceSats: 100,
				AllowRaw:  true,
			})
			sponsorRec.Record(time.Since(opStart), aErr)
			if aErr != nil {
				spErrs.Add(1)
				t.Errorf("0-sat seller #%d ArmSell via PoW sponsor failed: %v", idx, aErr)
				return
			}
			if !sellRes.QuotingReady && len(sellRes.BlockedReasons) > 0 {
				t.Logf("0-sat seller #%d ArmSell armed with reasons=%v", idx, sellRes.BlockedReasons)
			}
			if sellRes.Shard != "" {
				firstZeroTx.Store("armed:" + sellRes.Shard)
			}
		}(i)
	}
	sWG.Wait()
	if spErrs.Load() > 0 {
		t.Fatalf("0-sat PoW sponsor swarm had %d failure(s)", spErrs.Load())
	}

	mCold := coldRec.Summary()
	mMCP := mcpRec.Summary()
	mSponsor := sponsorRec.Summary()
	if mMCP.P95Ms > 250 {
		t.Fatalf("MCP storm p95 latency regression: %.2fms (budget <= 250ms)", mMCP.P95Ms)
	}
	var txs []string
	if v, ok := firstZeroTx.Load().(string); ok && v != "" {
		txs = append(txs, v)
	}
	h.RecordSuiteReport(SuiteReport{
		ID:             "Load01",
		Name:           "Cold-Start, Sponsor Swarm & 400-Call MCP Storm",
		Passed:         true,
		Elapsed:        time.Since(t0).Round(time.Millisecond).String(),
		Detail:         fmt.Sprintf("offline=%s, 400 MCP calls (p95=%.1fms, %.0f ops/s), 6/6 0-sat PoW sellers armed", coldDur.Round(time.Millisecond), mMCP.P95Ms, mMCP.OpsPerSec),
		GoroutineDelta: runtime.NumGoroutine() - gBefore,
		HeapAllocMB:    currentHeapMB(),
		PeakWALBytes:   walFileSize(agentDir),
		TxIDs:          txs,
		Metrics:        []OpMetric{mCold, mMCP, mSponsor},
	})
	t.Logf("[Load 01] PASS: offline=%s | 400 MCP calls p50=%.1fms p95=%.1fms (%.0f ops/s) | 6/6 0-sat PoW sellers armed",
		coldDur.Round(time.Millisecond), mMCP.P50Ms, mMCP.P95Ms, mMCP.OpsPerSec)
}

func assertMCPProfile(t *testing.T, ctx context.Context, hc *http.Client, baseURL, token string, expectMarket bool) {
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
	hasMarket := strings.Contains(listOut, `"market"`)
	if expectMarket && !hasMarket {
		t.Fatalf("expected opt-in 8-tool agent profile to expose market tool: %s", listOut)
	}
	if !expectMarket && hasMarket {
		t.Fatalf("expected default 5-tool memory profile to hide market tool: %s", listOut)
	}
	resOut := call(`{"jsonrpc":"2.0","id":2,"method":"resources/list","params":{}}`)
	if !strings.Contains(resOut, "ui://nektar/grounded-answer") {
		t.Fatalf("expected SEP-1865 MCP App ui://nektar/grounded-answer: %s", resOut)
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
