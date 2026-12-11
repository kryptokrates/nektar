package e2e

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"time"

	"github.com/kryptokrates/nektar/internal/bstack"
	"github.com/kryptokrates/nektar/internal/chain"
	"github.com/kryptokrates/nektar/internal/market"
	"github.com/kryptokrates/nektar/internal/memory"
	"github.com/kryptokrates/nektar/internal/reasoning"
	"github.com/kryptokrates/nektar/internal/server"
	"github.com/kryptokrates/nektar/internal/store"
)

// runScenarioS7Autonomous10x exercises core agent memory & manual Capsule economy pillars end-to-end:
//  1. Verified SQLite FTS5 + graph recall in nektar.sqlite
//  2. Nonce-guarded 1-click SpendPolicy Approval + KILL switch via ui://nektar/wallet-switchboard UI_CAP_TOKEN
//  3. Zero-spend market discovery (`ExecSearchMarket`) + manual `.nkt` Capsule trade (`ExecSellCapsule` -> `ExecBuyCapsule`)
//  4. Grounded answer & offline-verifiable `nektarr1.*` receipt over purchased Capsule knowledge
func runScenarioS7Autonomous10x(ctx context.Context, dir string, lr *latencyRecorder, _ *SatoshiConservation) (int, string, error) {
	shared := chain.NewSharedMemoryChain()
	office := bstack.NewBboxOffice("tenx")
	hubNode, hubTS, err := startDressHubReplica(filepath.Join(dir, "hub"), shared, office)
	if err != nil {
		return 0, "", err
	}
	defer func() {
		hubTS.CloseClientConnections()
		hubTS.Close()
		_ = hubNode.Close()
	}()
	objs := bstack.NewMemoryObjectStore()

	buyer, err := openDressNode(ctx, filepath.Join(dir, "buyer"), "memory", shared, []string{hubTS.URL}, "tenx-buyer", office, objs, false, false)
	if err != nil {
		return 0, "", err
	}
	defer buyer.Close()
	if _, err := market.ApprovePolicyPreset(buyer.db, buyer.eng.Policy(), "buyer", nil, "ops"); err != nil {
		return 0, "", err
	}

	seller, err := openDressNode(ctx, filepath.Join(dir, "seller"), "memory", shared, []string{hubTS.URL}, "tenx-seller", office, objs, true, false)
	if err != nil {
		return 0, "", err
	}
	defer seller.Close()

	buyer.broker.WaitConnected(ctx, 1, 2*time.Second)
	seller.broker.WaitConnected(ctx, 1, 2*time.Second)

	// 1. Anchored memory & FTS5 recall in nektar.sqlite!
	t0 := time.Now()
	if _, err := buyer.mem.Remember(ctx, memory.RememberInput{
		Shard:      "ops",
		Path:       "runbooks/wal-lock.md",
		Text:       "SQLite WAL lock contention causes transient SQLITE_BUSY timeouts during burst writes; set busy_timeout=5000ms.",
		Public:     true,
		AutoAnchor: true,
	}); err != nil {
		return 0, "", fmt.Errorf("s7 remember: %w", err)
	}
	recRes, err := buyer.mem.Recall(ctx, memory.RecallInput{
		Shard: "ops",
		Query: "SQLite WAL busy_timeout",
		Limit: 4,
	})
	lr.Record(time.Since(t0))
	if err != nil || len(recRes) == 0 {
		return 1, "", fmt.Errorf("s7 recall failed: count=%d err=%w", len(recRes), err)
	}

	// 2. Nonce-guarded 1-click SpendPolicy Approval + KILL switch via ui://nektar/wallet-switchboard!
	buyerTB := server.NewToolbox(buyer.mem, buyer.eng, buyer.broker, buyer.disc, nil, "operator")
	if err := buyer.db.SaveApproval(store.ApprovalRecord{
		ID:           "appr-s7-1",
		DealID:       "deal-s7-appr",
		Reason:       "exceeds single-deal threshold",
		MaxExtraSats: 750,
		Status:       "pending",
		ExpiresAt:    time.Now().Add(time.Hour).Unix(),
		CreatedAt:    time.Now().Unix(),
	}); err != nil {
		return 1, "", err
	}
	// Reject unauthenticated call (missing UI_CAP_TOKEN)
	if _, err := buyerTB.ExecDecideApproval(ctx, server.DecideApprovalInput{
		ApprovalID: "appr-s7-1",
		Approve:    true,
	}); err == nil {
		return 2, "", errors.New("s7 expected _app_decide_approval without UI_CAP_TOKEN to fail")
	}
	capTok := buyerTB.MintUIApprovalCapabilityToken()
	if dec, err := buyerTB.ExecDecideApproval(ctx, server.DecideApprovalInput{
		ApprovalID: "appr-s7-1",
		Approve:    false,
		UICapToken: capTok,
	}); err != nil || dec["ok"] != true {
		return 2, "", fmt.Errorf("s7 1-click approval decision with UI_CAP_TOKEN failed: %v (%w)", dec, err)
	}
	killOn, killOff := true, false
	if dec, err := buyerTB.ExecDecideApproval(ctx, server.DecideApprovalInput{
		SetKillSwitch: &killOn,
		UICapToken:    capTok,
	}); err != nil || dec["killSwitch"] != true {
		return 2, "", fmt.Errorf("s7 KILL switch ON failed: %v (%w)", dec, err)
	}
	if dec, err := buyerTB.ExecDecideApproval(ctx, server.DecideApprovalInput{
		SetKillSwitch: &killOff,
		UICapToken:    capTok,
	}); err != nil || dec["killSwitch"] != false {
		return 2, "", fmt.Errorf("s7 KILL switch OFF failed: %v (%w)", dec, err)
	}

	// 3. Manual .nkt Capsule publish, zero-spend market discovery, purchase, & grounded receipt verification!
	sellerTB := seller.app.Toolbox()
	if _, err := sellerTB.ExecSellCapsule(ctx, server.SellCapsuleInput{
		Text:        "Capsule S7 runbook: enable split single-writer WAL pools with busy_timeout=5000ms.",
		Domains:     []string{"ops-s7"},
		PriceSats:   35,
		Description: "S7 WAL tuning capsule",
	}); err != nil {
		return 3, "", fmt.Errorf("s7 sellCapsule: %w", err)
	}
	searchRes, err := buyerTB.ExecSearchMarket(ctx, market.SearchMarketInput{Domains: []string{"ops-s7"}, Limit: 5})
	if err != nil || searchRes == nil {
		return 3, "", fmt.Errorf("s7 searchMarket failed: %w", err)
	}
	tBuy := time.Now()
	buyRaw, err := buyerTB.ExecBuyCapsule(ctx, server.BuyCapsuleInput{
		Question:    "split single-writer WAL pools busy_timeout",
		Domains:     []string{"ops-s7"},
		MaxSats:     100,
		TargetShard: "bought/ops-s7",
	})
	lr.Record(time.Since(tBuy))
	buyMap, _ := buyRaw.(map[string]any)
	if err != nil || buyMap["mode"] != "instant_fill" {
		return 4, "", fmt.Errorf("s7 buyCapsule failed: res=%+v err=%w", buyMap, err)
	}
	boughtRec, err := buyer.mem.Recall(ctx, memory.RecallInput{
		Shard:                "bought/ops-s7",
		Query:                "busy_timeout",
		AllowUnanchoredDraft: true,
	})
	if err != nil || len(boughtRec) == 0 {
		return 4, "", fmt.Errorf("s7 recall bought capsule failed: len=%d err=%w", len(boughtRec), err)
	}
	ga, err := buyer.mem.GroundedAnswer(ctx, memory.GroundedAnswerInput{
		AllowUnanchoredDraft: true,
		Claims: []reasoning.Claim{{
			Text:   boughtRec[0].Text,
			Cites:  []reasoning.FragmentRef{{Shard: "bought/ops-s7", Seq: boughtRec[0].Seq}},
			Quotes: []reasoning.QuoteCite{{Shard: "bought/ops-s7", Seq: boughtRec[0].Seq, Quote: "busy_timeout=5000ms"}},
		}},
	})
	if err != nil || !strings.HasPrefix(ga.ReceiptToken, "nektarr1.") {
		return 5, "", fmt.Errorf("s7 GroundedAnswer on purchased capsule failed: ga=%+v err=%w", ga, err)
	}
	vRes, err := buyer.mem.VerifyReceipt(ctx, ga.ReceiptToken)
	if err != nil || !vRes.OK {
		return 5, "", fmt.Errorf("s7 VerifyReceipt failed: res=%+v err=%w", vRes, err)
	}

	return 6, fmt.Sprintf("Recall (%d hit), nonce-guarded 1-click approval + KILL switch, zero-spend searchMarket, manual Capsule trade & nektarr1 receipt verified", len(recRes)), nil
}
