package e2e_test

import (
	"bytes"
	"context"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	ec "github.com/bsv-blockchain/go-sdk/primitives/ec"

	"github.com/kryptokrates/nektar/internal/core"
	"github.com/kryptokrates/nektar/internal/memory"
	"github.com/kryptokrates/nektar/internal/reasoning"
	"github.com/kryptokrates/nektar/internal/render"
	"github.com/kryptokrates/nektar/internal/server"
	"github.com/kryptokrates/nektar/internal/verdictstore"
	"github.com/kryptokrates/nektar/internal/verifycore"
)

// Flagship Suite 4 — Typed CanonicalAssertions, Output-as-a-Compiler Tamper Rejection,
// and Lean Formal Law Book & Paid Verdict Store (DisclosureSale + BRC-369 + BRC-105).
func TestSuite4TypedAssertionsOutputCompilerAndVerdictStore(t *testing.T) {
	ctx := context.Background()
	svc, pubHex := newRobotJudgeNode(t)

	// 1. Register strict predicate schemas at L0: favourite_phone(person, smartphone) & favourite_car(person, vehicle).
	if _, err := svc.AssertFact(ctx, memory.AssertFactInput{
		Shard: "catalog", Tier: 0,
		Atoms: []string{
			reasoning.FormatPredicateSchemaAtom("favourite_phone", "person", "smartphone"),
			reasoning.FormatPredicateSchemaAtom("favourite_car", "person", "vehicle"),
		},
	}); err != nil {
		t.Fatalf("AssertFact(schemas): %v", err)
	}

	// Valid typed CanonicalAssertion commits cleanly.
	if _, err := svc.AssertFact(ctx, memory.AssertFactInput{
		Shard: "catalog", Tier: 25,
		Assertions: []core.CanonicalAssertion{{
			ID:          "A042",
			Subject:     "Alice",
			SubjectType: "person",
			Predicate:   "favourite_phone",
			Object:      "iPhone 17",
			ObjectType:  "smartphone",
			Polarity:    "affirmative",
			EvidenceRef: "E042",
		}},
	}); err != nil {
		t.Fatalf("AssertFact(valid CanonicalAssertion): %v", err)
	}

	// Deterministic schema mismatch: favourite_car(Alice, iPhone 17) where smartphone != vehicle MUST fail closed!
	if _, err := svc.AssertFact(ctx, memory.AssertFactInput{
		Shard: "catalog", Tier: 25,
		Assertions: []core.CanonicalAssertion{{
			ID:          "A043",
			Subject:     "Alice",
			SubjectType: "person",
			Predicate:   "favourite_car",
			Object:      "iPhone 17",
			ObjectType:  "smartphone",
			Polarity:    "affirmative",
			EvidenceRef: "E042",
		}},
	}); err == nil || !strings.Contains(err.Error(), "schema_violation") {
		t.Fatalf("expected deterministic schema_violation for smartphone != vehicle, got err=%v", err)
	}

	// Anchor catalog on BSV testchain so offline SPV proofs bind every assertion.
	if _, err := svc.AnchorShard(ctx, "catalog"); err != nil {
		t.Fatalf("AnchorShard(catalog): %v", err)
	}

	// 2. Output-as-a-Compiler happy path inside Service.Adjudicate -> verified offline in AuditBundle!
	goodPlan := &render.PresentationPlan{
		Sections: []render.PlanSection{{
			Heading: "Device Preference",
			Blocks: []render.PlanBlock{
				{Kind: "transition", Text: "Based on the verified record:"},
				{Kind: "assertion", AssertionID: "A042", TemplateID: "en.possessive_pref.v1"},
			},
		}},
	}
	resGood, err := svc.Adjudicate(ctx, memory.AdjudicateInput{
		Shard:            "catalog",
		QueryAtom:        `favourite_phone("Alice", "iPhone 17")`,
		PresentationPlan: goodPlan,
	})
	if err != nil || resGood.Verdict != core.VerdictProven || resGood.CompiledOutput == nil {
		t.Fatalf("Adjudicate(goodPlan) failed: res=%+v err=%v", resGood, err)
	}
	if resGood.CompiledOutput.Mode != render.ModeSlotCompiled ||
		!strings.Contains(resGood.CompiledOutput.RenderedText, "Alice's favourite phone is the iPhone 17. [E042]") {
		t.Fatalf("unexpected compiled output: %+v", resGood.CompiledOutput)
	}
	verGood, err := verifycore.VerifyAuditBundle(ctx, resGood.Bundle, verifycore.AuditVerifyOptions{OfflineStructural: true})
	if err != nil || !verGood.OK || !verGood.CompiledOutputVerified {
		t.Fatalf("VerifyAuditBundle(CompiledOutput) failed: ver=%+v err=%v", verGood, err)
	}

	// Optionally emit sample receipt when NEKTAR_WRITE_SAMPLE_RECEIPT is set.
	if outPath := strings.TrimSpace(os.Getenv("NEKTAR_WRITE_SAMPLE_RECEIPT")); outPath != "" {
		raw, _ := json.MarshalIndent(resGood.Bundle, "", "  ")
		_ = os.WriteFile(filepath.Clean(outPath), raw, 0o600)
	}

	// 3. Adversarial LLM PresentationPlan injecting negation ("However, Alice actually hates this:") -> DETERMINISTIC FALLBACK!
	resEvil, err := svc.Adjudicate(ctx, memory.AdjudicateInput{
		Shard:     "catalog",
		QueryAtom: `favourite_phone("Alice", "iPhone 17")`,
		PresentationPlan: &render.PresentationPlan{
			Sections: []render.PlanSection{{
				Blocks: []render.PlanBlock{
					{Kind: "transition", Text: "However, Alice actually hates this:"},
					{Kind: "assertion", AssertionID: "A042", TemplateID: "en.possessive_pref.v1"},
				},
			}},
		},
	})
	if err != nil || resEvil.CompiledOutput == nil || resEvil.CompiledOutput.Mode != render.ModeDeterministicFallback {
		t.Fatalf("SECURITY FAILURE: adversarial LLM plan did not trigger deterministic fallback! out=%+v err=%v", resEvil, err)
	}
	if strings.Contains(resEvil.CompiledOutput.RenderedText, "hates") {
		t.Fatalf("SECURITY FAILURE: adversarial text leaked: %q", resEvil.CompiledOutput.RenderedText)
	}

	// 4. Tampering a verified_fact span inside .receipt.json -> VerifyAuditBundle FAILS CLOSED!
	tampered := *resGood.Bundle
	cpComp := *resGood.Bundle.CompiledOutput
	cpComp.Spans = append([]render.CompiledSpan(nil), resGood.Bundle.CompiledOutput.Spans...)
	cpComp.Spans[2].Text = "Alice's favourite car is the iPhone 17. [E042]"
	cpComp.RenderedText = strings.Replace(cpComp.RenderedText, "phone", "car", 1)
	cpComp.OutputDigest = render.ComputeCompiledOutputDigest(cpComp)
	tampered.CompiledOutput = &cpComp
	tampered.BundleHash, _ = verifycore.ComputeAuditBundleHash(tampered)
	if badVer, _ := verifycore.VerifyAuditBundle(ctx, &tampered, verifycore.AuditVerifyOptions{OfflineStructural: true}); badVer != nil && badVer.OK {
		t.Fatal("SECURITY FAILURE: VerifyAuditBundle accepted tampered CompiledOutput span!")
	}

	// 5. Lean Formal Store (DisclosureSale + BRC-369 fair exchange + BRC-105 HTTP 402 pay-per-verdict)!
	app, err := server.NewApp(svc, server.Config{
		VerdictPriceSats:   50,
		CheckoutHMACSecret: "suite4-enterprise-hmac",
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { app.Close() })
	ts := httptest.NewServer(app.Handler())
	defer ts.Close()

	// Publish Law Book via REST -> Create DisclosureSale Order -> Complete & Unlock -> Verify offline!
	pubBody, _ := json.Marshal(verdictstore.PublishLawBookInput{
		Shard:     "catalog",
		Title:     "Verified Preferences Law Book",
		PriceSats: 500,
	})
	respPub, err := ts.Client().Post(ts.URL+"/v1/store/publish", "application/json", bytes.NewReader(pubBody))
	if err != nil || respPub.StatusCode != http.StatusOK {
		t.Fatalf("POST /v1/store/publish: resp=%v err=%v", respPub, err)
	}
	var listing verdictstore.LawBookListing
	if err := json.NewDecoder(respPub.Body).Decode(&listing); err != nil {
		t.Fatal(err)
	}
	_ = respPub.Body.Close()

	buyerPriv, _ := ec.NewPrivateKey()
	ordBody, _ := json.Marshal(verdictstore.CreateOrderInput{
		ListingID:   listing.ID,
		BuyerPubHex: hex.EncodeToString(buyerPriv.PubKey().Compressed()),
	})
	respOrd, err := ts.Client().Post(ts.URL+"/v1/store/orders", "application/json", bytes.NewReader(ordBody))
	if err != nil || respOrd.StatusCode != http.StatusOK {
		t.Fatalf("POST /v1/store/orders: resp=%v err=%v", respOrd, err)
	}
	var order verdictstore.LawBookOrder
	if err := json.NewDecoder(respOrd.Body).Decode(&order); err != nil {
		t.Fatal(err)
	}
	_ = respOrd.Body.Close()
	if order.EscrowScriptHex == "" {
		t.Fatal("expected L1 DisclosureSale escrowScriptHex")
	}

	compBody, _ := json.Marshal(verdictstore.CompleteOrderInput{
		OrderID:       order.OrderID,
		CheckoutToken: verdictstore.ComputeCheckoutToken("suite4-enterprise-hmac", order.OrderID),
	})
	respComp, err := ts.Client().Post(ts.URL+"/v1/store/orders/"+order.OrderID+"/complete", "application/json", bytes.NewReader(compBody))
	if err != nil || respComp.StatusCode != http.StatusOK {
		t.Fatalf("POST /v1/store/orders/{id}/complete: resp=%v err=%v", respComp, err)
	}
	var compOut struct {
		Verified *verifycore.LawBookZipVerifyResult `json:"verified"`
	}
	if err := json.NewDecoder(respComp.Body).Decode(&compOut); err != nil {
		t.Fatal(err)
	}
	_ = respComp.Body.Close()
	if compOut.Verified == nil || !compOut.Verified.OK || !compOut.Verified.SignatureVerified || compOut.Verified.Manifest.IssuerPub != pubHex {
		t.Fatalf("expected verified purchased Law Book matching seller pubkey, got %+v", compOut.Verified)
	}

	// Metered BRC-105 POST /v1/adjudicate: HTTP 402 unpaid -> HTTP 402 fake stub -> HTTP 200 real SPV AtomicBEEF!
	adjBody, _ := json.Marshal(map[string]any{"shard": "catalog", "queryAtom": `favourite_phone("Alice", "iPhone 17")`})
	resp402, err := ts.Client().Post(ts.URL+"/v1/adjudicate", "application/json", bytes.NewReader(adjBody))
	if err != nil {
		t.Fatal(err)
	}
	_ = resp402.Body.Close()
	if resp402.StatusCode != http.StatusPaymentRequired {
		t.Fatalf("expected HTTP 402 on unpaid /v1/adjudicate, got %d", resp402.StatusCode)
	}
	reqFake, _ := http.NewRequestWithContext(ctx, http.MethodPost, ts.URL+"/v1/adjudicate", bytes.NewReader(adjBody))
	reqFake.Header.Set("Content-Type", "application/json")
	reqFake.Header.Set("x-bsv-payment", `{"derivationPrefix":"nektar-verdict-v1","transaction":"feedface"}`)
	respFake, err := ts.Client().Do(reqFake)
	if err != nil {
		t.Fatal(err)
	}
	_ = respFake.Body.Close()
	if respFake.StatusCode != http.StatusPaymentRequired {
		t.Fatalf("SECURITY FAILURE: fake BRC-105 transaction stub accepted with %d", respFake.StatusCode)
	}

	payHdr, err := verdictstore.BuildBRC105PaymentHeader(ctx, svc.Chain(), pubHex, 50)
	if err != nil {
		t.Fatalf("BuildBRC105PaymentHeader: %v", err)
	}
	req200, _ := http.NewRequestWithContext(ctx, http.MethodPost, ts.URL+"/v1/adjudicate", bytes.NewReader(adjBody))
	req200.Header.Set("Content-Type", "application/json")
	req200.Header.Set("x-bsv-payment", payHdr)
	resp200, err := ts.Client().Do(req200)
	if err != nil {
		t.Fatal(err)
	}
	_ = resp200.Body.Close()
	if resp200.StatusCode != http.StatusOK {
		t.Fatalf("expected HTTP 200 on real SPV BRC-105 paid /v1/adjudicate, got %d", resp200.StatusCode)
	}
}
