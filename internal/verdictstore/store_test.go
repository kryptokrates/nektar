package verdictstore

import (
	"context"
	"encoding/hex"
	"errors"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	ec "github.com/bsv-blockchain/go-sdk/primitives/ec"

	"github.com/kryptokrates/nektar-core/bstack"
	"github.com/kryptokrates/nektar-core/chain"
	"github.com/kryptokrates/nektar/internal/memory"
	"github.com/kryptokrates/nektar/internal/reasoning"
	"github.com/kryptokrates/nektar-core/store"
	"github.com/kryptokrates/nektar/internal/verifycore"
)

func TestVerdictStoreDisclosureSaleFairExchangeAndBRC105Metering(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	db, err := store.Open(filepath.Join(dir, "store.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	port, err := chain.Open(ctx, chain.Config{Network: "memory", DataDir: dir})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = port.Close() })
	mem, err := memory.New(db, port, bstack.NewGroupRegistry(), bstack.NewMemoryObjectStore(), memory.Config{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { mem.Close() })

	// Populate a formal Law Book shard before publishing.
	if _, err := mem.AssertFact(ctx, memory.AssertFactInput{
		Shard: "eu-ai-act", Tier: 0,
		Atoms: []string{
			reasoning.FormatAssertedFactAtom("risk_cap:tier1", 5000, 1),
			`entity_role("bot-7", "regulated_agent")`,
		},
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := mem.CommitRules(ctx, memory.CommitRulesInput{
		Shard: "eu-ai-act", Tier: 0,
		Rules: []string{`compliant_actor(A) :- entity_role(A, "regulated_agent"), active_fact("risk_cap:tier1", 5000, _).`},
	}); err != nil {
		t.Fatal(err)
	}

	vs, err := New(mem, Config{
		VerdictPriceSats:   25,
		CheckoutHMACSecret: "super-secret-stripe-webhook-key",
	})
	if err != nil {
		t.Fatal(err)
	}

	// 1. Publish signed .zip Law Book sealed under BRC-369 + signed DisclosureSale v2 offer!
	listing, err := vs.PublishLawBook(ctx, PublishLawBookInput{
		Shard:       "eu-ai-act",
		Title:       "EU AI Act Tier-1 Compliance Rulebook",
		Description: "Signed Mangle Law Book",
		PriceSats:   1000,
	})
	if err != nil {
		t.Fatalf("PublishLawBook: %v", err)
	}
	if listing.Offer.KeyCommitment == "" || listing.Offer.Config.HWrapped != listing.Offer.KeyCommitment {
		t.Fatalf("expected BRC-369 hWrapped == keyCommitment, got %+v", listing.Offer)
	}
	if listing.BstoreHashHex == "" {
		t.Fatal("expected published ciphertext stored in LightBSV bstore")
	}

	// 2. Buyer creates order -> compiles real L1 Rúnar DisclosureSale escrow locking script!
	buyerPriv, _ := ec.NewPrivateKey()
	buyerPubHex := hex.EncodeToString(buyerPriv.PubKey().Compressed())
	order, err := vs.CreateOrder(ctx, CreateOrderInput{
		ListingID:   listing.ID,
		BuyerPubHex: buyerPubHex,
	})
	if err != nil || order.EscrowScriptHex == "" || order.RequiredEscrowSats < 1501 {
		t.Fatalf("CreateOrder: order=%+v err=%v", order, err)
	}

	// Unpaid OR fake 64-hex stub completion MUST fail closed with ERR_ESCROW_UNVERIFIED!
	if _, err := vs.CompleteOrderAndUnlock(ctx, CompleteOrderInput{OrderID: order.OrderID}); !errors.Is(err, ErrEscrowUnverified) {
		t.Fatalf("SECURITY FAILURE: unpaid order did not return ErrEscrowUnverified: %v", err)
	}
	if _, err := vs.CompleteOrderAndUnlock(ctx, CompleteOrderInput{
		OrderID:       order.OrderID,
		SettlementRef: strings.Repeat("ab", 32),
	}); !errors.Is(err, ErrEscrowUnverified) {
		t.Fatalf("SECURITY FAILURE: raw 64-hex stub bypassed DisclosureSale SPV escrow check: %v", err)
	}

	// 3A. Real L1 DisclosureSale escrow funding + atomic Chronicle-VM-verified DisclosureSale.Buy key-reveal spend!
	fundedOrder, err := vs.FundOrderEscrow(ctx, order.OrderID)
	if err != nil || fundedOrder.EscrowTxID == "" || fundedOrder.EscrowBeefHex == "" {
		t.Fatalf("FundOrderEscrow failed: order=%+v err=%v", fundedOrder, err)
	}
	unlockL1, err := vs.CompleteOrderAndUnlock(ctx, CompleteOrderInput{
		OrderID:       order.OrderID,
		EscrowBeefHex: fundedOrder.EscrowBeefHex,
		EscrowVout:    fundedOrder.EscrowVout,
	})
	if err != nil || unlockL1.BuyTxID == "" || !unlockL1.Verified.OK || !unlockL1.Verified.SignatureVerified {
		t.Fatalf("L1 DisclosureSale CompleteOrderAndUnlock failed: unlock=%+v err=%v", unlockL1, err)
	}
	rep, err := verifycore.ReplayQueryAgainstLawBookZip(unlockL1.ZipBytes, `compliant_actor("bot-7")`, listing.SellerPub)
	if err != nil || rep.Verdict != "PROVEN" {
		t.Fatalf("expected purchased Law Book .zip to prove compliant_actor(bot-7), got %+v err=%v", rep, err)
	}

	// 3B. Enterprise constant-time HMAC checkout token rail also remains supported on a separate order.
	orderFiat, err := vs.CreateOrder(ctx, CreateOrderInput{
		ListingID:   listing.ID,
		BuyerPubHex: buyerPubHex,
	})
	if err != nil {
		t.Fatal(err)
	}
	unlockFiat, err := vs.CompleteOrderAndUnlock(ctx, CompleteOrderInput{
		OrderID:       orderFiat.OrderID,
		CheckoutToken: ComputeCheckoutToken("super-secret-stripe-webhook-key", orderFiat.OrderID),
	})
	if err != nil || !unlockFiat.Verified.OK {
		t.Fatalf("enterprise checkoutToken CompleteOrderAndUnlock failed: %v", err)
	}

	// 4. BRC-105 pay-per-verdict middleware: 402 unpaid, 402 on fake stub, 200 with real SPV AtomicBEEF (and 402 on replay)!
	handler := vs.MeteredAdjudicateMiddleware(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"verdict":"PROVEN"}`))
	}))

	recUnpaid := httptest.NewRecorder()
	handler.ServeHTTP(recUnpaid, httptest.NewRequest(http.MethodPost, "/v1/adjudicate", nil))
	if recUnpaid.Code != http.StatusPaymentRequired || recUnpaid.Header().Get("x-bsv-payment-satoshis-required") != "25" {
		t.Fatalf("expected HTTP 402 with 25 sats required, got code=%d hdr=%v", recUnpaid.Code, recUnpaid.Header())
	}

	// Fake "deadbeef" header MUST fail closed with HTTP 402!
	reqFakeBSV := httptest.NewRequest(http.MethodPost, "/v1/adjudicate", nil)
	reqFakeBSV.Header.Set("x-bsv-payment", `{"derivationPrefix":"nektar-verdict-v1","transaction":"deadbeef"}`)
	recFakeBSV := httptest.NewRecorder()
	handler.ServeHTTP(recFakeBSV, reqFakeBSV)
	if recFakeBSV.Code != http.StatusPaymentRequired {
		t.Fatalf("SECURITY FAILURE: fake BRC-105 header returned %d instead of 402", recFakeBSV.Code)
	}

	// Real funded & SPV-verified AtomicBEEF BRC-105 payment -> HTTP 200, then replay -> HTTP 402!
	payHeader, err := BuildBRC105PaymentHeader(ctx, port, listing.SellerPub, 25)
	if err != nil {
		t.Fatalf("BuildBRC105PaymentHeader: %v", err)
	}
	reqPaidBSV := httptest.NewRequest(http.MethodPost, "/v1/adjudicate", nil)
	reqPaidBSV.Header.Set("x-bsv-payment", payHeader)
	recPaidBSV := httptest.NewRecorder()
	handler.ServeHTTP(recPaidBSV, reqPaidBSV)
	if recPaidBSV.Code != http.StatusOK || recPaidBSV.Header().Get("x-bsv-payment-satoshis-paid") != "25" {
		t.Fatalf("expected HTTP 200 for real BRC-105 paid verdict, got code=%d body=%s", recPaidBSV.Code, recPaidBSV.Body.String())
	}

	// Replay of the exact same BRC-105 payment tx MUST fail closed with HTTP 402!
	reqReplayBSV := httptest.NewRequest(http.MethodPost, "/v1/adjudicate", nil)
	reqReplayBSV.Header.Set("x-bsv-payment", payHeader)
	recReplayBSV := httptest.NewRecorder()
	handler.ServeHTTP(recReplayBSV, reqReplayBSV)
	if recReplayBSV.Code != http.StatusPaymentRequired {
		t.Fatalf("SECURITY FAILURE: replayed BRC-105 payment returned %d instead of 402", recReplayBSV.Code)
	}

	reqPaidFiat := httptest.NewRequest(http.MethodPost, "/v1/adjudicate", nil)
	reqPaidFiat.Header.Set("X-Nektar-Checkout-Token", ComputeCheckoutToken("super-secret-stripe-webhook-key", "adjudicate"))
	recPaidFiat := httptest.NewRecorder()
	handler.ServeHTTP(recPaidFiat, reqPaidFiat)
	if recPaidFiat.Code != http.StatusOK || !strings.Contains(recPaidFiat.Body.String(), "PROVEN") {
		t.Fatalf("expected HTTP 200 for enterprise checkout token, got code=%d", recPaidFiat.Code)
	}

	// 5. Simulated restart: reopening Store on the same SQLite DB MUST still reject replayed BRC-105 txids!
	restarted, err := New(mem, Config{VerdictPriceSats: 25})
	if err != nil {
		t.Fatalf("New restarted store: %v", err)
	}
	restartedHandler := restarted.MeteredAdjudicateMiddleware(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"verdict":"PROVEN"}`))
	}))
	reqAfterRestart := httptest.NewRequest(http.MethodPost, "/v1/adjudicate", strings.NewReader(`{"shard":"eu-ai-act","queryAtom":"different_query(1)"}`))
	reqAfterRestart.Header.Set("x-bsv-payment", payHeader)
	recAfterRestart := httptest.NewRecorder()
	restartedHandler.ServeHTTP(recAfterRestart, reqAfterRestart)
	if recAfterRestart.Code != http.StatusPaymentRequired {
		t.Fatalf("SECURITY FAILURE: spent BRC-105 txid accepted after restart (status=%d)", recAfterRestart.Code)
	}

	// 6. Strictly bounded in-memory idempotent body cache (<= 64 entries and <= 8 MiB RAM)!
	for i := 0; i < maxBRC105BodyCount+16; i++ {
		txFake := hex.EncodeToString([]byte{byte(i), byte(i >> 8), 0xaa, 0xbb})
		restarted.storeBRC105IdempotentResponse(txFake, "qhash", 25, http.StatusOK, make([]byte, 4096))
	}
	cnt, totalBytes := restarted.IdempotentCacheStats()
	if cnt > maxBRC105BodyCount || totalBytes > maxBRC105BodyTotalBytes {
		t.Fatalf("idempotent cache exceeded bounds: count=%d (max %d), bytes=%d (max %d)",
			cnt, maxBRC105BodyCount, totalBytes, maxBRC105BodyTotalBytes)
	}
}
