package market

import (
	"context"
	"encoding/hex"
	"testing"
	"time"

	ec "github.com/bsv-blockchain/go-sdk/primitives/ec"
	"github.com/bsv-blockchain/go-sdk/transaction"

	"github.com/kryptokrates/nektar/internal/bstack"
	"github.com/kryptokrates/nektar/internal/chain"
	"github.com/kryptokrates/nektar/internal/contracts"
	"github.com/kryptokrates/nektar/internal/core"
	"github.com/kryptokrates/nektar/internal/store"
)

func TestBuildTopKCandidatesForMultiSellerFailover(t *testing.T) {
	o1 := bstack.OfferAd{OfferID: "off-1", Pub: "pub1", PriceSats: 100}
	o2 := bstack.OfferAd{OfferID: "off-2", Pub: "pub2", PriceSats: 120}
	o3 := bstack.OfferAd{OfferID: "off-3", Pub: "pub3", PriceSats: 150}
	o4 := bstack.OfferAd{OfferID: "off-4", Pub: "pub4", PriceSats: 200}

	ranked := []ScoredOffer{
		{Offer: o1, ScoreBP: 9000},
		{Offer: o2, ScoreBP: 8500},
		{Offer: o3, ScoreBP: 8000},
		{Offer: o4, ScoreBP: 7000},
	}

	cands := buildTopKCandidates(o2, ranked, 3)
	if len(cands) != 3 {
		t.Fatalf("expected 3 failover candidates, got %d", len(cands))
	}
	if cands[0].OfferID != "off-2" || cands[1].OfferID != "off-1" || cands[2].OfferID != "off-3" {
		t.Fatalf("unexpected candidate failover order: %+v", []string{cands[0].OfferID, cands[1].OfferID, cands[2].OfferID})
	}
}

// TestLiveEscrowGuardianIsolationAndRefundE2E verifies per-escrow guardian isolation and real
// Chronicle-VM DisclosureSale.Refund() broadcast against embedded go-workflows.
func TestLiveEscrowGuardianIsolationAndRefundE2E(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()

	buyerMem := newTestMemory(t)
	buyerEng := NewEngine(buyerMem, DefaultPolicy())

	buyerBroker := NewBroker(buyerMem, buyerEng, nil, BrokerConfig{})
	buyerEng.SetBroker(buyerBroker)

	if _, err := ApprovePolicyCustom(buyerMem.DB(), buyerEng.Policy(), "buyer", []string{"ops", "bsv"}, &PolicyLimitsOverride{
		MaxPerDeal: 500,
		MaxPerDay:  500,
	}, "audit-e2e"); err != nil {
		t.Fatal(err)
	}

	rc, cleanup := startLiveWorkflowsForTest(t, ctx, buyerEng)
	defer cleanup()

	lockRealEscrow := func(dealID string, refundAfter uint64) string {
		t.Helper()
		depPKH, err := buyerMem.Chain().FundPKH(ctx)
		if err != nil {
			t.Fatalf("FundPKH: %v", err)
		}
		sellerKey, _ := ec.NewPrivateKey()
		sellerPKH := core.Hash160(sellerKey.PubKey().Compressed())
		hWrapped := core.DSHA256([]byte("secret-key-" + dealID))
		params := contracts.DisclosureSaleParams{
			SellerPKH:    sellerPKH,
			Price:        1200,
			HWrapped:     hWrapped,
			RefundAfter:  refundAfter,
			MaxFee:       500,
			DepositorPKH: depPKH,
		}
		lockScript, err := contracts.EncodeDisclosureSaleLockingScript(params)
		if err != nil {
			t.Fatalf("EncodeDisclosureSaleLockingScript: %v", err)
		}
		escSats := params.RequiredEscrowSatoshis() + 100
		tx, beef, fee, spend, err := buyerMem.Chain().BuildFundedTxWithBasket(ctx, []*transaction.TransactionOutput{{
			Satoshis:      escSats,
			LockingScript: lockScript,
		}}, "test escrow "+dealID, []string{"escrow"}, nil)
		if err != nil {
			t.Fatalf("BuildFundedTx: %v", err)
		}
		if _, err := buyerMem.Chain().Broadcast(ctx, tx, fee, spend); err != nil {
			t.Fatalf("Broadcast escrow: %v", err)
		}
		if len(beef) == 0 {
			beef, _ = chain.SafeAtomicBEEF(tx)
		}
		txid := tx.TxID().String()
		payload := EscrowObligationPayload{
			OfferID:      "off-" + dealID,
			EscrowTxID:   txid,
			EscrowVout:   0,
			EscrowBEEF:   hex.EncodeToString(beef),
			SellerPKH:    hex.EncodeToString(sellerPKH),
			DepositorPKH: hex.EncodeToString(depPKH),
			Price:        1200,
			HWrapped:     hex.EncodeToString(hWrapped),
			RefundAfter:  refundAfter,
			MaxFee:       500,
		}
		_ = buyerMem.DB().SaveDeal(store.DealRecord{DealID: dealID, Role: "buyer", Status: "paid_awaiting_reveal", PaymentTxID: txid})
		if err := RecordRevealOwedWithEscrow(buyerMem.DB(), dealID, hex.EncodeToString(sellerKey.PubKey().Compressed()), txid, 1200, int64(refundAfter), &payload); err != nil {
			t.Fatalf("RecordRevealOwedWithEscrow: %v", err)
		}
		return txid
	}

	now := time.Now().Unix()
	escrowATxID := lockRealEscrow("deal-esc-A", uint64(now+15))
	escrowBTxID := lockRealEscrow("deal-esc-B", uint64(now-60))

	if _, err := rc.StartEscrowGuardianAsync(ctx, escrowATxID, EscrowGuardianInput{
		DealID:       "deal-esc-A",
		EscrowTxID:   escrowATxID,
		RefundAfter:  uint64(now + 15),
		CheckEveryMs: 300,
	}); err != nil {
		t.Fatalf("StartEscrowGuardianAsync A: %v", err)
	}
	var stA1 *EscrowGuardianState
	for range 50 {
		if st, gErr := rc.EscrowGuardianStatus(ctx, escrowATxID); gErr == nil && st.Status != "" {
			stA1 = st
			break
		}
		time.Sleep(100 * time.Millisecond)
	}
	if stA1 == nil || stA1.Status != "watching" {
		t.Fatalf("CROSS-ESCROW CONTAMINATION: Guardian A exited early: %+v", stA1)
	}
	time.Sleep(700 * time.Millisecond)
	stA2, err := rc.EscrowGuardianStatus(ctx, escrowATxID)
	if err != nil {
		t.Fatalf("EscrowGuardianStatus A (after check ticks): %v", err)
	}
	if stA2.Status != "watching" {
		t.Fatalf("CROSS-ESCROW CONTAMINATION: Guardian A exited early as %q", stA2.Status)
	}
	repB, err := ReconcileSingleEscrowObligation(ctx, buyerMem.DB(), buyerMem.Chain(), "deal-esc-B", escrowBTxID, time.Now().Unix())
	if err != nil || repB.RefundsBroadcast != 1 || len(repB.RefundTxIDs) != 1 {
		t.Fatalf("expected Escrow B to refund cleanly, got rep=%+v err=%v", repB, err)
	}
	refundBTxID := repB.RefundTxIDs[0]

	var stAFinal *EscrowGuardianState
	for range 100 {
		if st, gErr := rc.EscrowGuardianStatus(ctx, escrowATxID); gErr == nil && st.Status == "refunded" {
			stAFinal = st
			break
		}
		time.Sleep(250 * time.Millisecond)
	}
	if stAFinal == nil || stAFinal.Status != "refunded" || stAFinal.RefundTxID == "" {
		st, _ := rc.EscrowGuardianStatus(ctx, escrowATxID)
		t.Fatalf("expected Guardian A to broadcast real DisclosureSale.Refund(), got %+v", st)
	}
	if stAFinal.RefundTxID == refundBTxID {
		t.Fatalf("Guardian A reported Escrow B's refundTxID %s instead of its own!", refundBTxID)
	}
}
