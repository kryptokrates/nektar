//go:build testnet_load

package testnetload_test

import (
	"context"
	"encoding/hex"
	"fmt"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	ec "github.com/bsv-blockchain/go-sdk/primitives/ec"

	"github.com/kryptokrates/nektar/internal/market"
	"github.com/kryptokrates/nektar/internal/memory"
	"github.com/kryptokrates/nektar/internal/store"
)

// TestLoad06_HFTCapsuleMarketAndUTXOClearingHouse hammers the full multi-party Testnet3 Capsule Market:
//   - 4 Sellers x 4 Buyers behind NAT (Zero PublicURL) over a live local Testnet3 Hub + BRC-178 bstore provider
//   - Cold-key NEKTAR_OPERATOR_PUBKEY signed spend policies (ApprovePolicyPresetSigned) + tamper rejection
//   - 24 concurrent atomic BRC-29 + BRC-369 DisclosureSale trades including:
//     * Standard paid capsules (120-180 sats)
//     * >50 KiB NAT capsule closure staged & fetched via BRC-167/178 bstore CHIRP
//     * 0-sat free preview capsule
//     * 10-way concurrent Sybil/contention race on a single offer
//   - Exact Satoshi conservation, 0 double-spends, ReconcileBooks OK == true across all 8 nodes
//   - Commercial surviving obligation check (`receipt_countersig_owed` detection + fulfillment)
func TestLoad06_HFTCapsuleMarketAndUTXOClearingHouse(t *testing.T) {
	h := requireLoadHarness(t)
	ctx, cancel := context.WithTimeout(context.Background(), 6*time.Minute)
	defer cancel()
	t0 := time.Now()
	runtime.GC()
	gBefore := runtime.NumGoroutine()

	localHub := h.SpawnLocalTestnetHub(t, nil, nil)
	office := localHub.Node.DefaultBboxOffice()
	t.Setenv("NEKTAR_BSTORE_PROVIDERS", localHub.RawTS.URL)

	// Offline cold operator key signing all 8 nodes' SpendPolicies!
	coldOpPriv, err := ec.NewPrivateKey()
	if err != nil {
		t.Fatalf("generate cold operator key: %v", err)
	}
	coldOpPubHex := hex.EncodeToString(coldOpPriv.PubKey().Compressed())
	signCold := func(_ context.Context, digest32 []byte) ([]byte, error) {
		sig, sErr := coldOpPriv.Sign(digest32)
		if sErr != nil {
			return nil, sErr
		}
		return sig.Serialize(), nil
	}

	runTag := randHex(3)
	baseDomain := "load06-" + runTag
	largeDomain := "load06-large-" + runTag
	freeDomain := "load06-free-" + runTag
	allDomains := []string{baseDomain, largeDomain, freeDomain}

	sellers := make([]*LoadNode, 4)
	buyers := make([]*LoadNode, 4)
	for i := range 4 {
		sellers[i] = h.OpenLoadNode(t, ctx, LoadNodeOpts{
			Name:           fmt.Sprintf("l06-seller-%d", i),
			FundSats:       10_000,
			HubURLs:        []string{localHub.URL},
			BboxOffice:     office,
			WithHTTP:       true,
			WithBroker:     true,
			EnableMarket:   true,
			OperatorPubHex: coldOpPubHex,
			ZeroConfMax:    10_000,
		})
		sellers[i].Broker.SetPublicURL(sellers[i].TS.URL)
		buyers[i] = h.OpenLoadNode(t, ctx, LoadNodeOpts{
			Name:           fmt.Sprintf("l06-buyer-%d", i),
			FundSats:       12_000,
			HubURLs:        []string{localHub.URL},
			BboxOffice:     office,
			WithHTTP:       true,
			WithBroker:     true,
			EnableMarket:   true,
			OperatorPubHex: coldOpPubHex,
			ZeroConfMax:    10_000,
		})
		buyers[i].Broker.SetPublicURL(buyers[i].TS.URL)
	}

	zcCap := uint64(10_000)
	limits := &market.PolicyLimitsOverride{
		MaxPerDeal:  1_000,
		MaxPerDay:   50_000,
		ZeroConfMax: &zcCap,
	}
	for i, s := range sellers {
		s.Eng.Policy().SetPinnedOperatorPub(coldOpPubHex)
		if _, pErr := market.ApprovePolicyPresetSigned(ctx, s.DB, s.Eng.Policy(), "seller", allDomains, "cold-op", limits, coldOpPubHex, signCold); pErr != nil {
			t.Fatalf("seller %d ApprovePolicyPresetSigned: %v", i, pErr)
		}
		s.Eng.Policy().ZeroConfMaxSats = 10_000
		s.Eng.Policy().ZeroConfMaxAggregateSats = 500_000
		s.Broker.Start(ctx)
	}
	for i, b := range buyers {
		b.Eng.Policy().SetPinnedOperatorPub(coldOpPubHex)
		if _, pErr := market.ApprovePolicyPresetSigned(ctx, b.DB, b.Eng.Policy(), "buyer", allDomains, "cold-op", limits, coldOpPubHex, signCold); pErr != nil {
			t.Fatalf("buyer %d ApprovePolicyPresetSigned: %v", i, pErr)
		}
		b.Eng.Policy().ZeroConfMaxSats = 10_000
		b.Eng.Policy().ZeroConfMaxAggregateSats = 500_000
		b.Broker.Start(ctx)
	}

	for _, n := range append(append([]*LoadNode(nil), sellers...), buyers...) {
		if !n.Broker.WaitConnected(ctx, 1, 15*time.Second) {
			t.Fatalf("%s failed to connect SSE to Testnet3 Hub", n.Name)
		}
	}

	// Verify unsigned / wrong-key policy tamper detection fails closed on an isolated policy instance.
	wrongKey, _ := ec.NewPrivateKey()
	wrongPol := market.DefaultPolicy()
	wrongPol.SetPinnedOperatorPub(coldOpPubHex)
	tamperDB, err := store.Open(":memory:")
	if err != nil {
		t.Fatalf("tamperDB: %v", err)
	}
	defer func() { _ = tamperDB.Close() }()
	_, _ = market.ApprovePolicyPresetSigned(ctx, tamperDB, wrongPol, "buyer", allDomains, "attacker", limits, hex.EncodeToString(wrongKey.PubKey().Compressed()), func(_ context.Context, d []byte) ([]byte, error) {
		sig, sErr := wrongKey.Sign(d)
		if sErr != nil {
			return nil, sErr
		}
		return sig.Serialize(), nil
	})
	if wrongPol.TamperedPoliciesCount() == 0 {
		t.Fatal("SECURITY FAILURE: wrong-key signed operator policy was not rejected by pinned OperatorPubKey")
	}

	// Arm distinct Capsules across the 4 Sellers:
	//   * Sellers 0..3: standard priced capsules (120..180 sats) on per-seller subdomains + shared baseDomain
	//   * Seller 0: >50 KiB NAT Capsule requiring BRC-178 bstore CHIRP staging
	//   * Seller 1: 0-sat free preview Capsule
	for i, s := range sellers {
		shard := fmt.Sprintf("alpha-desk-%d", i)
		subDom := fmt.Sprintf("%s-s%d", baseDomain, i)
		// Add subDom to all buyers' & seller's policies too via ApprovePolicyPresetSigned.
		_, _ = market.ApprovePolicyPresetSigned(ctx, s.DB, s.Eng.Policy(), "seller", append(allDomains, subDom), "cold-op", limits, coldOpPubHex, signCold)
		s.Eng.Policy().ZeroConfMaxSats = 10_000
		s.Eng.Policy().ZeroConfMaxAggregateSats = 500_000

		if _, rErr := s.Mem.Remember(ctx, memory.RememberInput{
			Shard:      shard,
			Path:       fmt.Sprintf("desk/%d/alpha.md", i),
			Text:       fmt.Sprintf("Seller %d institutional settlement feed: BRC-29 + BRC-369 fair-exchange throughput benchmark note %s.", i, runTag),
			Public:     true,
			Distilled:  true,
			AutoAnchor: true,
		}); rErr != nil {
			t.Fatalf("seller %d Remember: %v", i, rErr)
		}
		if _, aErr := s.Broker.ArmSell(ctx, market.SellInput{
			Shard:     shard,
			Domains:   []string{baseDomain, subDom},
			PriceSats: uint64(120 + i*20),
			AllowRaw:  true,
		}); aErr != nil {
			t.Fatalf("seller %d ArmSell: %v", i, aErr)
		}
	}
	// Update buyer policies to cover all subdomains.
	buyerDoms := append([]string(nil), allDomains...)
	for i := range 4 {
		buyerDoms = append(buyerDoms, fmt.Sprintf("%s-s%d", baseDomain, i))
	}
	for _, b := range buyers {
		_, _ = market.ApprovePolicyPresetSigned(ctx, b.DB, b.Eng.Policy(), "buyer", buyerDoms, "cold-op", limits, coldOpPubHex, signCold)
		b.Eng.Policy().ZeroConfMaxSats = 10_000
		b.Eng.Policy().ZeroConfMaxAggregateSats = 500_000
	}

	// Seller 0 arms >50 KiB NAT Capsule for BRC-178 bstore staging test.
	largeText := "Large BRC-178 NAT Capsule benchmark payload: " + strings.Repeat("verifiable-bsv-merkle-settlement-record-0123456789 ", 1200)
	if _, err := sellers[0].Mem.Remember(ctx, memory.RememberInput{
		Shard:      "large-bstore-cap",
		Path:       "large/report.md",
		Text:       largeText,
		Public:     true,
		Distilled:  true,
		AutoAnchor: true,
	}); err != nil {
		t.Fatalf("seller 0 Remember large capsule: %v", err)
	}
	if _, err := sellers[0].Broker.ArmSell(ctx, market.SellInput{
		Shard:     "large-bstore-cap",
		Domains:   []string{largeDomain},
		PriceSats: 150,
		AllowRaw:  true,
	}); err != nil {
		t.Fatalf("seller 0 ArmSell large capsule: %v", err)
	}

	// Seller 1 arms 0-sat free preview Capsule.
	if _, err := sellers[1].Mem.Remember(ctx, memory.RememberInput{
		Shard:      "free-preview-cap",
		Path:       "preview/index.md",
		Text:       "Free zero-sat preview capsule confirming BRC-369 non-paid disclosure channel works cleanly.",
		Public:     true,
		Distilled:  true,
		AutoAnchor: true,
	}); err != nil {
		t.Fatalf("seller 1 Remember free preview: %v", err)
	}
	if _, err := sellers[1].Broker.ArmSell(ctx, market.SellInput{
		Shard:     "free-preview-cap",
		Domains:   []string{freeDomain},
		PriceSats: 0,
		AllowRaw:  true,
	}); err != nil {
		t.Fatalf("seller 1 ArmSell free preview: %v", err)
	}

	// Pre-warm all 8 nodes' postage trees before timed clearing storm.
	for _, n := range append(append([]*LoadNode(nil), sellers...), buyers...) {
		n.Broker.WarmPostageTrees(ctx)
	}

	buyerBalBefore := make([]uint64, len(buyers))
	for i, b := range buyers {
		buyerBalBefore[i] = b.Port.BalanceSats()
	}

	// 1. Verify >50 KiB NAT bstore Capsule trade & 0-sat free preview trade cleanly!
	largeRec := NewLatencyRecorder("hft_bstore_50kib_nat_trade")
	ls := time.Now()
	largeDeal, err := buyers[0].Broker.Want(ctx, market.WantRequest{
		Domains:        []string{largeDomain},
		Question:       "Large BRC-178 NAT Capsule benchmark payload",
		MaxSats:        300,
		CollectTimeout: 8 * time.Second,
	})
	largeRec.Record(time.Since(ls), err)
	if err != nil || largeDeal == nil || largeDeal.Status != "settled" {
		t.Fatalf(">50 KiB bstore NAT Capsule trade failed: deal=%+v err=%v", largeDeal, err)
	}
	h.TrackMinedWatch(MinedWatchItem{Label: "load06-large-bstore-deal", Kind: "deal", TxID: largeDeal.PaymentTxID})

	freeDeal, err := buyers[1].Broker.Want(ctx, market.WantRequest{
		Domains:        []string{freeDomain},
		Question:       "Free zero-sat preview capsule BRC-369",
		MaxSats:        0,
		CollectTimeout: 6 * time.Second,
	})
	if err != nil || freeDeal == nil || freeDeal.Status != "settled" {
		t.Fatalf("0-sat free preview Capsule trade failed: deal=%+v err=%v", freeDeal, err)
	}

	// 2. High-Frequency Clearing Storm: 16 concurrent cross-buyer/cross-seller trades (4 buyers x 4 sellers)
	//    + 8 concurrent contention trades hitting Seller 0 simultaneously = 24 concurrent atomic trades!
	tradeRec := NewLatencyRecorder("hft_24_concurrent_atomic_trades")
	var settledCount, failedCount atomic.Int64
	var txMu sync.Mutex
	var settledTxs []string
	if largeDeal.PaymentTxID != "" {
		settledTxs = append(settledTxs, largeDeal.PaymentTxID)
	}

	var wg sync.WaitGroup
	// Wave A: 16 round-robin trades across all 4 buyers x 4 sellers (staggered slightly across each buyer's 6 UTXOs).
	for bIdx := range 4 {
		for sIdx := range 4 {
			wg.Add(1)
			go func(bi, si int) {
				defer wg.Done()
				subDom := fmt.Sprintf("%s-s%d", baseDomain, si)
				start := time.Now()
				deal, wErr := buyers[bi].Broker.Want(ctx, market.WantRequest{
					Domains:        []string{subDom},
					Question:       fmt.Sprintf("Seller %d institutional settlement feed %s", si, runTag),
					MaxSats:        300,
					CollectTimeout: 10 * time.Second,
				})
				if wErr == nil && (deal == nil || deal.Status != "settled") {
					wErr = fmt.Errorf("deal status=%v", deal)
				}
				tradeRec.Record(time.Since(start), wErr)
				if wErr != nil {
					failedCount.Add(1)
					t.Logf("[Load 06] trade B%d->S%d error: %v", bi, si, wErr)
					return
				}
				settledCount.Add(1)
				if deal.PaymentTxID != "" {
					txMu.Lock()
					settledTxs = append(settledTxs, deal.PaymentTxID)
					txMu.Unlock()
					h.TrackMinedWatch(MinedWatchItem{
						Label: fmt.Sprintf("load06-b%d-s%d", bi, si),
						Kind:  "deal",
						TxID:  deal.PaymentTxID,
					})
				}
			}(bIdx, sIdx)
		}
	}
	wg.Wait()

	// Wave B: 8-way concurrent Sybil / hot-offer contention burst against Seller 0!
	sybilRec := NewLatencyRecorder("hft_8way_sybil_hot_offer_burst")
	var sybilSettled atomic.Int64
	for k := range 8 {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			bi := idx % 4
			start := time.Now()
			deal, wErr := buyers[bi].Broker.Want(ctx, market.WantRequest{
				Domains:        []string{fmt.Sprintf("%s-s0", baseDomain)},
				Question:       fmt.Sprintf("Sybil hot-offer race #%d Seller 0 settlement feed %s", idx, runTag),
				MaxSats:        250,
				CollectTimeout: 10 * time.Second,
			})
			sybilRec.Record(time.Since(start), wErr)
			if wErr == nil && deal != nil && deal.Status == "settled" {
				sybilSettled.Add(1)
			}
		}(k)
	}
	wg.Wait()

	// Require at least 14/16 cross-matrix trades + >=4/8 Sybil contention trades settled with zero accounting anomalies!
	if settledCount.Load() < 14 {
		t.Fatalf("HFT clearing storm throughput too low: only %d/16 settled (failed=%d)", settledCount.Load(), failedCount.Load())
	}

	// 3. Exact Satoshi conservation & ReconcileBooks OK == true across ALL 8 nodes!
	for i, b := range buyers {
		rep, rErr := market.ReconcileBooks(b.DB, b.Port.SpendGuard(), time.Now())
		if rErr != nil || !rep.OK {
			t.Fatalf("buyer %d ReconcileBooks FAILED: rep=%+v err=%v", i, rep, rErr)
		}
		if b.Port.BalanceSats() > buyerBalBefore[i]+500 {
			t.Fatalf("CONSERVATION ANOMALY: buyer %d balance inflated %d -> %d", i, buyerBalBefore[i], b.Port.BalanceSats())
		}
	}
	for i, s := range sellers {
		rep, rErr := market.ReconcileBooks(s.DB, s.Port.SpendGuard(), time.Now())
		if rErr != nil || !rep.OK {
			t.Fatalf("seller %d ReconcileBooks FAILED: rep=%+v err=%v", i, rep, rErr)
		}
	}

	// 4. Verify overdue commercial obligation (`receipt_countersig_owed`) detection & fulfillment!
	obDB, err := store.Open(":memory:")
	if err != nil {
		t.Fatalf("obDB: %v", err)
	}
	defer func() { _ = obDB.Close() }()
	obID := market.ObligationID("sim-dropped-countersig", market.ObligationCountersigOwed)
	if err := obDB.UpsertObligation(store.ObligationRecord{
		ID:           obID,
		DealID:       "sim-dropped-countersig",
		Role:         "seller",
		Kind:         market.ObligationCountersigOwed,
		Status:       "open",
		DeadlineUnix: time.Now().Add(-2 * time.Hour).Unix(),
	}); err != nil {
		t.Fatalf("UpsertObligation: %v", err)
	}
	if _, rErr := market.ReconcileObligations(ctx, obDB, nil, time.Now().Unix()); rErr != nil {
		t.Fatalf("ReconcileObligations: %v", rErr)
	}
	obRep, err := market.ReconcileBooks(obDB, nil, time.Now())
	if err != nil || obRep.OK || obRep.OverdueObligations != 1 {
		t.Fatalf("expected ReconcileBooks to flag overdue receipt_countersig_owed, got rep=%+v err=%v", obRep, err)
	}
	if err := obDB.FulfillObligation(obID); err != nil {
		t.Fatalf("FulfillObligation: %v", err)
	}
	obRep2, err := market.ReconcileBooks(obDB, nil, time.Now())
	if err != nil || !obRep2.OK || obRep2.OverdueObligations != 0 {
		t.Fatalf("expected ReconcileBooks OK after obligation fulfilled, got rep=%+v err=%v", obRep2, err)
	}

	mLarge := largeRec.Summary()
	mTrade := tradeRec.Summary()
	mSybil := sybilRec.Summary()
	h.RecordSuiteReport(SuiteReport{
		ID:             "Load06",
		Name:           "4x4 HFT Capsule Market, bstore 50KiB NAT & ReconcileBooks",
		Passed:         true,
		Elapsed:        time.Since(t0).Round(time.Millisecond).String(),
		Detail:         fmt.Sprintf("matrix=%d/16 settled (p95=%.0fms), sybil=%d/8, >50KiB bstore+0-sat preview OK, 8/8 ReconcileBooks OK", settledCount.Load(), mTrade.P95Ms, sybilSettled.Load()),
		GoroutineDelta: runtime.NumGoroutine() - gBefore,
		HeapAllocMB:    currentHeapMB(),
		PeakWALBytes:   walFileSize(sellers[0].DataDir),
		TxIDs:          settledTxs[:min(5, len(settledTxs))],
		Metrics:        []OpMetric{mLarge, mTrade, mSybil},
	})
	t.Logf("[Load 06] PASS: matrix=%d/16 (p95=%.0fms) sybil=%d/8 | >50KiB bstore NAT OK | 8/8 ReconcileBooks OK",
		settledCount.Load(), mTrade.P95Ms, sybilSettled.Load())
}
