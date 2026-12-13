package verdictstore

import (
	"context"
	"encoding/hex"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	ec "github.com/bsv-blockchain/go-sdk/primitives/ec"

	"github.com/kryptokrates/nektar/internal/bstack"
	"github.com/kryptokrates/nektar/internal/chain"
	"github.com/kryptokrates/nektar/internal/memory"
	"github.com/kryptokrates/nektar/internal/reasoning"
	"github.com/kryptokrates/nektar/internal/store"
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

	// Unpaid completion MUST fail closed!
	if _, err := vs.CompleteOrderAndUnlock(ctx, CompleteOrderInput{OrderID: order.OrderID}); err == nil {
		t.Fatal("SECURITY FAILURE: unpaid order unlocked Law Book!")
	}

	// 3. Complete with verified settlement / checkout token -> ClaimKeyedSale + VerifyLawBookZip + offline replay!
	tok := ComputeCheckoutToken("super-secret-stripe-webhook-key", order.OrderID)
	unlock, err := vs.CompleteOrderAndUnlock(ctx, CompleteOrderInput{
		OrderID:       order.OrderID,
		CheckoutToken: tok,
	})
	if err != nil || !unlock.Verified.OK || !unlock.Verified.SignatureVerified {
		t.Fatalf("CompleteOrderAndUnlock failed: unlock=%+v err=%v", unlock, err)
	}
	rep, err := verifycore.ReplayQueryAgainstLawBookZip(unlock.ZipBytes, `compliant_actor("bot-7")`, listing.SellerPub)
	if err != nil || rep.Verdict != "PROVEN" {
		t.Fatalf("expected purchased Law Book .zip to prove compliant_actor(bot-7), got %+v err=%v", rep, err)
	}

	// 4. BRC-105 pay-per-verdict middleware: 402 unpaid, 200 with x-bsv-payment OR enterprise HMAC checkout token!
	handler := vs.MeteredAdjudicateMiddleware(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"verdict":"PROVEN"}`))
	}))

	recUnpaid := httptest.NewRecorder()
	handler.ServeHTTP(recUnpaid, httptest.NewRequest(http.MethodPost, "/v1/adjudicate", nil))
	if recUnpaid.Code != http.StatusPaymentRequired || recUnpaid.Header().Get("x-bsv-payment-satoshis-required") != "25" {
		t.Fatalf("expected HTTP 402 with 25 sats required, got code=%d hdr=%v", recUnpaid.Code, recUnpaid.Header())
	}

	reqPaidBSV := httptest.NewRequest(http.MethodPost, "/v1/adjudicate", nil)
	reqPaidBSV.Header.Set("x-bsv-payment", `{"derivationPrefix":"nektar-verdict-v1","transaction":"deadbeef"}`)
	recPaidBSV := httptest.NewRecorder()
	handler.ServeHTTP(recPaidBSV, reqPaidBSV)
	if recPaidBSV.Code != http.StatusOK || recPaidBSV.Header().Get("x-bsv-payment-satoshis-paid") != "25" {
		t.Fatalf("expected HTTP 200 for BRC-105 paid verdict, got code=%d", recPaidBSV.Code)
	}

	reqPaidFiat := httptest.NewRequest(http.MethodPost, "/v1/adjudicate", nil)
	reqPaidFiat.Header.Set("X-Nektar-Checkout-Token", ComputeCheckoutToken("super-secret-stripe-webhook-key", "adjudicate"))
	recPaidFiat := httptest.NewRecorder()
	handler.ServeHTTP(recPaidFiat, reqPaidFiat)
	if recPaidFiat.Code != http.StatusOK || !strings.Contains(recPaidFiat.Body.String(), "PROVEN") {
		t.Fatalf("expected HTTP 200 for enterprise checkout token, got code=%d", recPaidFiat.Code)
	}
}
