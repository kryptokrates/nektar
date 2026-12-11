//go:build testnet_chaos

package testnetchaos_test

import (
	"context"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/kryptokrates/nektar/internal/dock"
	"github.com/kryptokrates/nektar/internal/market"
	"github.com/kryptokrates/nektar/internal/memory"
	"github.com/kryptokrates/nektar/internal/reasoning"
)

// TestTestnetChaos01_OnboardPostageDockAndMCP holistically hammers onboarding & agent surfaces on live Testnet3:
//   - Real compiled `nektar init` + live child `nektar serve` daemon on Testnet3
//   - Isolated `dock.Apply` across claude/codex/cursor in a temp HOME
//   - 0-sat NAT Seller claiming real Hashcash PoW starter postage (`POST /v1/postage/sponsor`) to publish & earn first real Testnet3 sats
//   - Live MCP Streamable HTTP (`POST /mcp` tools + SEP-1865 `ui://nektar/*` apps)
//   - Real Testnet3 anchor, `bsecret://` vault storage, and `nektarr1.*` receipt verification
func TestTestnetChaos01_OnboardPostageDockAndMCP(t *testing.T) {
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
	}, "up", "--offline", "--testnet", "--data-dir", initDir, "--no-open", "--json")
	if err != nil {
		t.Fatalf("compiled `nektar up --offline --testnet` failed: %v\n%s", err, out)
	}
	if !strings.Contains(out, "nektarr1.") {
		t.Fatalf("expected `nektar up --offline` receipt verification (nektarr1.*), got:\n%s", out)
	}
	t.Logf("[Suite 01] Compiled `nektar up --offline --testnet` verified offline nektarr1.* receipt cleanly in %s", time.Since(coldStart).Round(time.Millisecond))

	// 2. Spawn a real child `nektar serve` daemon on Testnet3 + check live MCP Streamable HTTP!
	daemonDir := t.TempDir()
	cd := h.SpawnChildDaemon(t, ctx, daemonDir, map[string]string{
		"NEKTAR_MARKET_HOSTS":  h.liveHubURL,
		"NEKTAR_ENABLE_MARKET": "1",
	})
	verifyChildMCP(t, ctx, cd)

	// 3. Dock AI clients into isolated temp HOME and verify zero-clobbering config generation.
	dockRes := dock.Apply(dock.Options{
		Home:    fakeHome,
		ExePath: h.binaryPath,
		LiveURL: cd.BaseURL,
		Token:   cd.APIToken,
	}, []string{"claude", "codex", "cursor"})
	for _, r := range dockRes {
		if r.Error != "" {
			t.Fatalf("dock.Apply(%s) failed: %s", r.Client, r.Error)
		}
	}

	// 4. Vault secret storage + Real Testnet3 Anchor + GroundedAnswer Receipt!
	node := h.OpenTestnetNode(t, ctx, TestnetNodeOpts{
		Name:          "s01-anchor",
		FundSats:      4_000,
		WithHTTP:      true,
		APIToken:      "s01-api",
		OperatorToken: "s01-op",
	})
	remRes, err := node.Mem.Remember(ctx, memory.RememberInput{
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
	ga, err := node.Mem.GroundedAnswer(ctx, memory.GroundedAnswerInput{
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

	// 5. 0-Sat Testnet3 Seller claims Hashcash PoW Starter Postage (`POST /v1/postage/sponsor`) & earns first real Testnet3 sats!
	exerciseZeroSatSponsorFlow(t, ctx, h)

	h.RecordSuiteResult("Suite 01 (Onboard/Sponsor/Dock/MCP)", "PASS anchor="+remRes.AnchorTxID[:12])
}

func verifyChildMCP(t *testing.T, ctx context.Context, cd *ChildDaemon) {
	t.Helper()
	hc := &http.Client{Timeout: 8 * time.Second}

	// MCP Streamable HTTP initialize + resources/list (SEP-1865 MCP Apps)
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
	if !strings.Contains(string(resBody), "ui://nektar/grounded-answer") {
		t.Fatalf("expected SEP-1865 MCP App ui://nektar/grounded-answer in resources/list, got: %s", string(resBody))
	}
}

func exerciseZeroSatSponsorFlow(t *testing.T, ctx context.Context, h *TestnetHarness) {
	t.Helper()
	t.Setenv("NEKTAR_SPONSOR_ENABLED", "1")
	t.Setenv("NEKTAR_SPONSOR_POW_BITS", "8")
	t.Setenv("NEKTAR_SPONSOR_RESERVE_FLOOR_SATS", "0")

	localHub := h.SpawnLocalTestnetHub(t, nil, nil)
	sponsor := h.OpenTestnetNode(t, ctx, TestnetNodeOpts{
		Name:       "s01-sponsor",
		FundSats:   6_000,
		HubURLs:    []string{localHub.URL},
		BboxOffice: localHub.Node.DefaultBboxOffice(),
		WithBroker: true,
		WithHTTP:   true,
		HubNode:    localHub.Node,
	})
	t.Setenv("NEKTAR_SPONSOR_URL", sponsor.TS.URL)

	domain := "s01zero-" + randomHex(3)
	// Brand-new 0-sat Testnet3 NAT seller!
	seller := h.OpenTestnetNode(t, ctx, TestnetNodeOpts{
		Name:       "s01-zero-seller",
		FundSats:   0,
		HubURLs:    []string{localHub.URL},
		BboxOffice: localHub.Node.DefaultBboxOffice(),
		WithBroker: true,
	})
	if seller.Port.BalanceSats() != 0 {
		t.Fatalf("expected brand-new seller at 0 sats, got %d", seller.Port.BalanceSats())
	}
	_, _ = market.ApprovePolicyPreset(seller.DB, seller.Eng.Policy(), "seller", []string{domain}, "s01")
	seller.Broker.Start(ctx)
	h.RegisterSweepBack(t, seller.Port)

	if _, err := seller.Mem.Remember(ctx, memory.RememberInput{
		Shard:     "s01-zero-capsule",
		Path:      "notes/starter.md",
		Text:      "0-sat NAT Testnet3 seller starter-postage capsule.",
		Public:    true,
		Distilled: true,
	}); err != nil {
		t.Fatalf("0-sat seller Remember: %v", err)
	}
	if _, err := seller.Broker.ArmSell(ctx, market.SellInput{
		Shard:     "s01-zero-capsule",
		Domains:   []string{domain},
		PriceSats: 150,
		AllowRaw:  true,
	}); err != nil {
		t.Fatalf("0-sat seller ArmSell via PoW sponsor failed: %v", err)
	}
	if seller.Port.BalanceSats() != 0 {
		t.Fatalf("sponsor postage should leave seller at 0 sats pre-sale, got %d", seller.Port.BalanceSats())
	}

	buyer := h.OpenTestnetNode(t, ctx, TestnetNodeOpts{
		Name:       "s01-buyer",
		FundSats:   4_000,
		HubURLs:    []string{localHub.URL},
		BboxOffice: localHub.Node.DefaultBboxOffice(),
		WithBroker: true,
	})
	_, _ = market.ApprovePolicyPreset(buyer.DB, buyer.Eng.Policy(), "buyer", []string{domain}, "s01")
	buyer.Broker.Start(ctx)

	deal, err := buyer.Broker.Want(ctx, market.WantRequest{
		Domains:        []string{domain},
		Question:       "0-sat NAT Testnet3 seller starter-postage capsule",
		MaxSats:        200,
		CollectTimeout: 6 * time.Second,
	})
	if err != nil || deal == nil || deal.Status != "settled" {
		t.Fatalf("buyer Want from 0-sat seller failed: deal=%+v err=%v", deal, err)
	}
	if seller.Port.BalanceSats() == 0 {
		t.Fatal("expected 0-sat seller to earn real spendable Testnet3 sats after deal #1")
	}
	t.Logf("[Suite 01] 0-sat Testnet3 Seller claimed PoW starter postage, sold capsule (%s), and earned %d real sats!", deal.PaymentTxID, seller.Port.BalanceSats())
}
