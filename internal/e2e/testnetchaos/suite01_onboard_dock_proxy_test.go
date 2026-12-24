//go:build testnet_chaos

package testnetchaos_test

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/kryptokrates/nektar/internal/judge"
	"github.com/kryptokrates/nektar/internal/reasoning"
)

// TestTestnetChaos01_OnboardAndMCP holistically hammers onboarding & agent surfaces on live Testnet3:
//   - Real compiled `nektar up --offline` + live child `nektar serve` daemon on Testnet3
//   - Live MCP Streamable HTTP (`POST /mcp` initialize + tools/list + resources/list)
//   - Real Testnet3 anchor, `bsecret://` vault storage, and `nektarr1.*` receipt verification
func TestTestnetChaos01_OnboardAndMCP(t *testing.T) {
	h := requireHarness(t)
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Minute)
	defer cancel()

	// 1. Real compiled `nektar up --offline` on Testnet3 in an isolated temp HOME & data dir (<3s cold start).
	initDir := t.TempDir()
	fakeHome := t.TempDir()
	coldStart := time.Now()
	out, err := h.RunCLI(t, ctx, map[string]string{
		"HOME":           fakeHome,
		"USERPROFILE":    fakeHome,
		"NEKTAR_HOME":    fakeHome,
		"NEKTAR_NETWORK": "testnet",
	}, "up", "--offline", "--testnet", "--data-dir", initDir, "--json")
	var upOut struct {
		OK     bool `json:"ok"`
		Daemon struct {
			PID int `json:"pid"`
		} `json:"daemon"`
	}
	_ = json.Unmarshal([]byte(out), &upOut)
	t.Cleanup(func() {
		stopCtx, stopCancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer stopCancel()
		_, _ = h.RunCLI(t, stopCtx, map[string]string{
			"HOME":           fakeHome,
			"USERPROFILE":    fakeHome,
			"NEKTAR_HOME":    fakeHome,
			"NEKTAR_NETWORK": "testnet",
		}, "down", "--testnet", "--data-dir", initDir)
		if upOut.Daemon.PID > 0 {
			if p, pErr := os.FindProcess(upOut.Daemon.PID); pErr == nil {
				_ = p.Kill()
				_, _ = p.Wait()
			}
		}
		time.Sleep(150 * time.Millisecond)
	})
	if err != nil {
		t.Fatalf("compiled `nektar up --offline --testnet` failed: %v\n%s", err, out)
	}
	if !upOut.OK {
		t.Fatalf("expected `nektar up --offline --json` to report ok=true, got:\n%s", out)
	}
	t.Logf("[Suite 01] Compiled `nektar up --offline --testnet` booted cleanly in %s", time.Since(coldStart).Round(time.Millisecond))

	// 2. Spawn a real child `nektar serve` daemon on Testnet3 + check live MCP Streamable HTTP!
	daemonDir := t.TempDir()
	cd := h.SpawnChildDaemon(t, ctx, daemonDir, map[string]string{
		"NEKTAR_MARKET_HOSTS": h.liveHubURL,
	})
	verifyChildMCP(t, ctx, cd)

	// 3. Vault secret storage + Real Testnet3 Anchor + GroundedAnswer Receipt!
	node := h.OpenTestnetNode(t, ctx, TestnetNodeOpts{
		Name:          "s01-anchor",
		FundSats:      4_000,
		WithHTTP:      true,
		APIToken:      "s01-api",
		OperatorToken: "s01-op",
	})
	remRes, err := node.Mem.Remember(ctx, judge.RememberInput{
		Shard:      "s01-ops",
		Path:       "runbooks/sentinel.md",
		Text:       "Testnet3 chaos-suite01-sentinel policy: verify SPV before releasing paid knowledge.",
		Public:     true,
		Distilled:  true,
		AutoAnchor: true,
	})
	if err != nil {
		t.Fatalf("Remember + real Testnet3 anchor failed: %v", err)
	}
	if remRes.AnchorTxID == "" {
		t.Fatal("expected non-empty real Testnet3 AnchorTxID")
	}
	h.TrackMinedWatch(MinedWatchItem{
		Label:   "suite01-anchor",
		Kind:    "anchor",
		TxID:    remRes.AnchorTxID,
		Shard:   "s01-ops",
		Seq:     remRes.Seq,
		NodeDir: node.DataDir,
	})
	t.Logf("[Suite 01] Broadcast real Testnet3 anchor txid=%s (queued for Suite 10 mined SPV gate)", remRes.AnchorTxID)

	// Store real secret in Vault KV (`bsecret://llm/openai`).
	putReq, _ := http.NewRequestWithContext(ctx, http.MethodPut, node.TS.URL+"/v1/secrets/llm/openai",
		strings.NewReader(`{"value":"sk-testnet-chaos-vault-key"}`))
	putReq.Header.Set("Authorization", "Bearer s01-op")
	putReq.Header.Set("Content-Type", "application/json")
	putResp, err := node.TS.Client().Do(putReq)
	if err != nil || putResp.StatusCode >= 300 {
		t.Fatalf("PUT /v1/secrets/llm/openai failed: resp=%v err=%v", putResp, err)
	}
	_ = putResp.Body.Close()

	// GroundedAnswer + VerifyReceipt (`nektarr1.*`) on real Testnet3 anchored fragment.
	ga, err := node.Mem.GroundedAnswer(ctx, judge.GroundedAnswerInput{
		Claims: []reasoning.Claim{{
			Text:   "Testnet3 chaos-suite01-sentinel policy: verify SPV before releasing paid knowledge.",
			Cites:  []reasoning.FragmentRef{{Shard: "s01-ops", Seq: remRes.Seq}},
			Quotes: []reasoning.QuoteCite{{Shard: "s01-ops", Seq: remRes.Seq, Quote: "verify SPV before releasing paid knowledge"}},
		}},
		AllowUnanchoredDraft: true,
	})
	if err != nil || !strings.HasPrefix(ga.ReceiptToken, "nektarr1.") {
		t.Fatalf("GroundedAnswer failed: ga=%+v err=%v", ga, err)
	}
	vr, err := node.Mem.VerifyReceipt(ctx, ga.ReceiptToken)
	if err != nil || vr.Verdict == "red" {
		t.Fatalf("VerifyReceipt failed: vr=%+v err=%v", vr, err)
	}

	h.RecordSuiteResult("Suite 01 (Onboard/Vault/Anchor/MCP)", "PASS anchor="+remRes.AnchorTxID[:12])
}

func verifyChildMCP(t *testing.T, ctx context.Context, cd *ChildDaemon) {
	t.Helper()
	hc := &http.Client{Timeout: 8 * time.Second}

	// MCP Streamable HTTP initialize + resources/list + tools/list
	mcpInit := `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-03-26","capabilities":{},"clientInfo":{"name":"testnet-chaos","version":"0.1"}}}`
	req, _ := http.NewRequestWithContext(ctx, http.MethodPost, cd.BaseURL+"/mcp", strings.NewReader(mcpInit))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	req.Header.Set("Authorization", "Bearer "+cd.APIToken)
	mResp, err := hc.Do(req)
	if err != nil || mResp.StatusCode >= 300 {
		t.Fatalf("POST /mcp initialize failed: resp=%v err=%v", mResp, err)
	}
	sessID := mResp.Header.Get("Mcp-Session-Id")
	_, _ = io.ReadAll(mResp.Body)
	_ = mResp.Body.Close()

	mcpRes := `{"jsonrpc":"2.0","id":2,"method":"resources/list","params":{}}`
	req2, _ := http.NewRequestWithContext(ctx, http.MethodPost, cd.BaseURL+"/mcp", strings.NewReader(mcpRes))
	req2.Header.Set("Content-Type", "application/json")
	req2.Header.Set("Accept", "application/json, text/event-stream")
	req2.Header.Set("Authorization", "Bearer "+cd.APIToken)
	if sessID != "" {
		req2.Header.Set("Mcp-Session-Id", sessID)
	}
	rResp, err := hc.Do(req2)
	if err != nil || rResp.StatusCode >= 300 {
		t.Fatalf("POST /mcp resources/list failed: resp=%v err=%v", rResp, err)
	}
	resBody, _ := io.ReadAll(rResp.Body)
	_ = rResp.Body.Close()
	if !strings.Contains(string(resBody), "nektar://welcome") {
		t.Fatalf("expected MCP resource nektar://welcome in resources/list, got: %s", string(resBody))
	}

	mcpTools := `{"jsonrpc":"2.0","id":3,"method":"tools/list","params":{}}`
	req3, _ := http.NewRequestWithContext(ctx, http.MethodPost, cd.BaseURL+"/mcp", strings.NewReader(mcpTools))
	req3.Header.Set("Content-Type", "application/json")
	req3.Header.Set("Accept", "application/json, text/event-stream")
	req3.Header.Set("Authorization", "Bearer "+cd.APIToken)
	if sessID != "" {
		req3.Header.Set("Mcp-Session-Id", sessID)
	}
	tResp, err := hc.Do(req3)
	if err != nil || tResp.StatusCode >= 300 {
		t.Fatalf("POST /mcp tools/list failed: resp=%v err=%v", tResp, err)
	}
	toolBody, _ := io.ReadAll(tResp.Body)
	_ = tResp.Body.Close()
	if !strings.Contains(string(toolBody), `"adjudicate"`) || !strings.Contains(string(toolBody), `"rules"`) || !strings.Contains(string(toolBody), `"verify"`) {
		t.Fatalf("expected Rules MCP tools (adjudicate/rules/verify) in tools/list, got: %s", string(toolBody))
	}
}
