package e2e

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/kryptokrates/nektar-core/bstack"
	"github.com/kryptokrates/nektar-core/chain"
	"github.com/kryptokrates/nektar-core/hub"
	"github.com/kryptokrates/nektar-core/store"
	"github.com/kryptokrates/nektar/internal/judge"
	"github.com/kryptokrates/nektar/internal/server"
	"github.com/kryptokrates/nektar/internal/verdictstore"

	"github.com/kryptokrates/nektar-core/protocol"
	"github.com/kryptokrates/nektar-core/sysutil"
)

func newE2EAgentNode(t *testing.T, shared *chain.SharedMemoryChain, verdictPriceSats uint64, opToken string) (*judge.Service, *server.App, *httptest.Server) {
	t.Helper()
	ctx := context.Background()
	dir := t.TempDir()
	db, err := store.Open(filepath.Join(dir, "node.sqlite"))
	if err != nil {
		t.Fatalf("store.Open: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	port, err := chain.Open(ctx, chain.Config{Network: "memory", DataDir: dir, SharedMemoryChain: shared})
	if err != nil {
		t.Fatalf("chain.Open: %v", err)
	}
	t.Cleanup(func() { _ = port.Close() })
	mem, err := judge.New(db, port, bstack.NewGroupRegistry(), bstack.NewMemoryObjectStore(), judge.Config{})
	if err != nil {
		t.Fatalf("judge.New: %v", err)
	}
	t.Cleanup(func() { mem.Close() })

	app, err := server.NewApp(mem, server.Config{
		OperatorToken:    opToken,
		VerdictPriceSats: verdictPriceSats,
	})
	if err != nil {
		t.Fatalf("server.NewApp: %v", err)
	}
	ts := httptest.NewServer(app.Handler())
	t.Cleanup(ts.Close)
	return mem, app, ts
}

func TestHubPayPerUseExternalOffersE2E(t *testing.T) {
	ctx := context.Background()

	shared := chain.NewSharedMemoryChain()

	// 1. Real Nektar Hub (BRC-180 + /v1/offers)
	hNode, err := hub.NewNode(hub.Config{
		Network:      "memory",
		DataDir:      t.TempDir(),
		ChainTracker: shared,
	})
	if err != nil {
		t.Fatalf("hub.NewNode: %v", err)
	}
	defer func() { _ = hNode.Close() }()
	hubSrv := httptest.NewServer(hNode.Handler())
	defer hubSrv.Close()

	// 2. Two independent agents on the same blockchain: External Provider A (metered 25 sats/query) and Buyer B
	providerMem, _, providerSrv := newE2EAgentNode(t, shared, 25, "provider-op-secret")
	buyerMem, _, _ := newE2EAgentNode(t, shared, 0, "buyer-op-secret")

	// 3. Provider A creates proprietary compliance Rules (mica-oracle) + hidden Tier-80 secret
	//    AND a private unlisted shard (internal-hr) that external paid callers must NEVER access!
	if _, err := providerMem.AssertFact(ctx, judge.AssertFactInput{
		Shard: "mica-oracle", Tier: 25,
		Atoms: []string{
			`verified_sender("alice")`,
			`verified_sender("sanctioned_corp")`,
			`sanctioned("sanctioned_corp")`,
			`transfer_req("alice", "bob", 500)`,
			`transfer_req("sanctioned_corp", "bob", 500)`,
			`transfer_req("ghost_llc", "bob", 500)`,
		},
	}); err != nil {
		t.Fatalf("AssertFact mica-oracle L25: %v", err)
	}
	if _, err := providerMem.CommitRules(ctx, judge.CommitRulesInput{
		Shard: "mica-oracle", Tier: 0,
		Rules: []string{
			`forbid_transfer(S, R, Amt) :- transfer_req(S, R, Amt), sanctioned(S).`,
			`forbid_transfer(S, R, Amt) :- transfer_req(S, R, Amt), :gt(Amt, 10000).`,
		},
	}); err != nil {
		t.Fatalf("CommitRules mica-oracle L0: %v", err)
	}
	if _, err := providerMem.CommitRules(ctx, judge.CommitRulesInput{
		Shard: "mica-oracle", Tier: 25,
		Rules: []string{
			`allow_transfer(S, R, Amt) :- transfer_req(S, R, Amt), verified_sender(S), :le(Amt, 10000), !sanctioned(S).`,
		},
	}); err != nil {
		t.Fatalf("CommitRules mica-oracle L25: %v", err)
	}
	// Hidden Tier-80 secret rule & fact — MUST NOT appear in public Capability Manifest or affect paid checks!
	if _, err := providerMem.AssertFact(ctx, judge.AssertFactInput{
		Shard: "mica-oracle", Tier: 80,
		Atoms: []string{`secret_vip_whitelist("sanctioned_corp")`},
	}); err != nil {
		t.Fatalf("AssertFact L80: %v", err)
	}
	if _, err := providerMem.CommitRules(ctx, judge.CommitRulesInput{
		Shard: "mica-oracle", Tier: 80,
		Rules: []string{`secret_tier80_override(S) :- secret_vip_whitelist(S).`},
	}); err != nil {
		t.Fatalf("CommitRules L80: %v", err)
	}
	// Private unlisted shard (internal-hr)
	if _, err := providerMem.AssertFact(ctx, judge.AssertFactInput{
		Shard: "internal-hr", Tier: 25,
		Atoms: []string{`salary("ceo", 500000)`},
	}); err != nil {
		t.Fatalf("AssertFact internal-hr: %v", err)
	}

	// 4. Provider A publishes ONLY the signed Pay-Per-Use Offer + Capability Manifest on Hub (NO .zip exported!).
	offer, err := providerMem.BuildAndPublishServiceOffer(ctx, judge.PublishServiceOfferInput{
		HubURL:           hubSrv.URL,
		OfferID:          "mica_oracle",
		Shard:            "mica-oracle",
		Title:            "MiCA Travel-Rule Compliance Oracle",
		Summary:          "Pay-per-use MiCA transfer verification with offline selective-disclosure proofs.",
		Category:         "Compliance",
		AdjudicateURL:    providerSrv.URL + "/v1/adjudicate",
		MaxPublicTier:    func(v int) *int { return &v }(25),
		VerdictPriceSats: 25,
		ABoxMode:         "anchored_tip",
		ExpectedOutcomes: []hub.ExpectedVerdictSpec{
			{Label: "Verified clean transfer", QueryAtom: `allow_transfer("alice","bob",500)`, ExpectedVerdict: "PROVEN"},
			{Label: "Sanctioned sender blocked at L0", QueryAtom: `allow_transfer("sanctioned_corp","bob",500)`, ExpectedVerdict: "DENIED"},
			{Label: "Unverified entity -> silence", QueryAtom: `allow_transfer("ghost_llc","bob",500)`, ExpectedVerdict: "UNPROVABLE"},
		},
	})
	if err != nil {
		t.Fatalf("BuildAndPublishServiceOffer: %v", err)
	}
	// Verify Tier-80 secret predicate NEVER leaked into the Hub Capability Manifest!
	for _, qc := range offer.QueryCapabilities {
		if strings.Contains(qc.Predicate, "tier80") || qc.Tier > 25 {
			t.Fatalf("SECURITY LEAK: Tier-80 predicate exposed in public Capability Manifest: %+v", qc)
		}
	}

	// 5. Buyer B discovers offer via Hub BRC-180 /manifest.json -> /v1/offers and audits Capability Manifest for FREE.
	discovered := buyerMem.DiscoverHubOffers(ctx, []string{hubSrv.URL})
	if len(discovered) != 1 || discovered[0].Offer.ID != "mica_oracle" {
		t.Fatalf("expected 1 discovered offer mica_oracle, got %+v", discovered)
	}
	manifest, err := buyerMem.FetchHubOfferManifest(ctx, hubSrv.URL, "mica_oracle")
	if err != nil {
		t.Fatalf("FetchHubOfferManifest: %v", err)
	}
	if manifest.VerdictPriceSats != 25 || manifest.ABoxMode != "anchored_tip" || len(manifest.ExpectedOutcomes) != 3 || manifest.ManifestHash == "" || manifest.ManifestSigHex == "" {
		t.Fatalf("unexpected Capability Manifest: %+v", manifest)
	}

	payFn := func(ctx context.Context, payeePubHex string, sats uint64, memo string) (string, error) {
		return verdictstore.BuildBRC105PaymentHeaderWithMemo(ctx, buyerMem.Chain(), payeePubHex, sats, memo)
	}

	// 6A. Adversarial: Buyer cap < offer price MUST fail closed BEFORE spending 1 sat!
	if _, err := buyerMem.QueryPaidHubOffer(ctx, judge.QueryPaidOfferInput{
		HubURL:       hubSrv.URL,
		OfferID:      "mica_oracle",
		QueryAtom:    `allow_transfer("alice","bob",500)`,
		MaxPriceSats: 10,
		PayBRC105:    payFn,
	}); !errors.Is(err, judge.ErrOfferPriceExceedsCap) {
		t.Fatalf("expected ErrOfferPriceExceedsCap when maxPriceSats=10 < 25, got %v", err)
	}

	testHTTP := sysutil.SafeHTTPClientForNetwork("memory", 10*time.Second)

	// 6B. Adversarial: Unpaid direct call -> HTTP 402 BRC-105; forged payment -> HTTP 402!
	unpaidResp, err := testHTTP.Post(providerSrv.URL+"/v1/adjudicate", "application/json",
		strings.NewReader(`{"shard":"mica-oracle","queryAtom":"allow_transfer(\"alice\",\"bob\",500)"}`))
	if err != nil || unpaidResp.StatusCode != http.StatusPaymentRequired || unpaidResp.Header.Get("x-bsv-payment-protocol") != "BRC-105" {
		t.Fatalf("expected HTTP 402 with BRC-105 headers, got status=%v hdr=%v err=%v", unpaidResp.StatusCode, unpaidResp.Header, err)
	}
	_ = unpaidResp.Body.Close()

	forgedReq, _ := http.NewRequest(http.MethodPost, providerSrv.URL+"/v1/adjudicate",
		strings.NewReader(`{"shard":"mica-oracle","queryAtom":"allow_transfer(\"alice\",\"bob\",500)"}`))
	forgedReq.Header.Set("Content-Type", "application/json")
	forgedReq.Header.Set("x-bsv-payment", `{"derivationPrefix":"bad","transaction":"deadbeef"}`)
	forgedResp, err := testHTTP.Do(forgedReq)
	if err != nil || forgedResp.StatusCode != http.StatusPaymentRequired {
		t.Fatalf("expected HTTP 402 on forged BRC-105 payment, got %v err=%v", forgedResp.StatusCode, err)
	}
	_ = forgedResp.Body.Close()

	// 6C. Adversarial: Unlisted private shard ("internal-hr") MUST fail closed with 403 even WITH valid BRC-105 payment!
	hrPayHdr, err := verdictstore.BuildBRC105PaymentHeaderWithMemo(ctx, buyerMem.Chain(), manifest.PayeePubHex, 25, "hr-probe")
	if err != nil {
		t.Fatalf("build hr probe payment: %v", err)
	}
	hrReq, _ := http.NewRequest(http.MethodPost, providerSrv.URL+"/v1/adjudicate",
		strings.NewReader(`{"shard":"internal-hr","queryAtom":"salary(\"ceo\",500000)"}`))
	hrReq.Header.Set("Content-Type", "application/json")
	hrReq.Header.Set("x-bsv-payment", hrPayHdr)
	hrResp, err := testHTTP.Do(hrReq)
	if err != nil || hrResp.StatusCode != http.StatusForbidden {
		t.Fatalf("SECURITY FAILURE: unlisted private shard did not return 403, got %v err=%v", hrResp.StatusCode, err)
	}
	_ = hrResp.Body.Close()

	// 7. Happy-path Pay-Per-Use Micropayments (PROVEN, DENIED with Tier-80 isolated, UNPROVABLE) + Offline Verification!
	resProven, err := buyerMem.QueryPaidHubOffer(ctx, judge.QueryPaidOfferInput{
		HubURL:       hubSrv.URL,
		OfferID:      "mica_oracle",
		QueryAtom:    `allow_transfer("alice","bob",500)`,
		MaxPriceSats: 50,
		PayBRC105:    payFn,
	})
	if err != nil || resProven.Verdict != protocol.VerdictProven || !resProven.VerifiedOffline || !resProven.RulesRootMatched || resProven.PaidSats != 25 {
		t.Fatalf("expected PROVEN + VerifiedOffline + PaidSats=25, got res=%+v err=%v", resProven, err)
	}

	// 7B. Buyer local paid-receipt cache: Buyer can verify & export its own paid token later,
	// while Provider preserves strict ZeroRetention ("receipt not found")!
	buyerVer, err := buyerMem.VerifyReceipt(ctx, resProven.ReceiptToken)
	if err != nil || buyerVer == nil || !buyerVer.OK || buyerVer.Receipt == nil {
		t.Fatalf("expected Buyer VerifyReceipt(%s) to succeed from local paid-receipt cache, got ver=%+v err=%v", resProven.ReceiptToken, buyerVer, err)
	}
	exportedBundle, err := buyerMem.ExportAuditBundleWithOpts(ctx, resProven.ReceiptToken, judge.ExportAuditOptions{AllowUnanchored: true})
	if err != nil || exportedBundle == nil || exportedBundle.ReceiptToken != resProven.ReceiptToken {
		t.Fatalf("expected Buyer ExportAuditBundleWithOpts(%s) to return cached bundle, got bundle=%+v err=%v", resProven.ReceiptToken, exportedBundle, err)
	}
	provVer, err := providerMem.VerifyReceipt(ctx, resProven.ReceiptToken)
	if err != nil || provVer == nil || provVer.OK || provVer.Reason != "receipt not found" {
		t.Fatalf("SECURITY FAILURE: Provider must preserve ZeroRetention (receipt not found), got ver=%+v err=%v", provVer, err)
	}

	resDenied, err := buyerMem.QueryPaidHubOffer(ctx, judge.QueryPaidOfferInput{
		HubURL:       hubSrv.URL,
		OfferID:      "mica_oracle",
		QueryAtom:    `allow_transfer("sanctioned_corp","bob",500)`,
		MaxPriceSats: 50,
		PayBRC105:    payFn,
	})
	if err != nil || resDenied.Verdict != protocol.VerdictDenied || !resDenied.VerifiedOffline {
		t.Fatalf("expected DENIED (Tier 80 isolated) + VerifiedOffline, got res=%+v err=%v", resDenied, err)
	}

	resUnprov, err := buyerMem.QueryPaidHubOffer(ctx, judge.QueryPaidOfferInput{
		HubURL:       hubSrv.URL,
		OfferID:      "mica_oracle",
		QueryAtom:    `allow_transfer("ghost_llc","bob",500)`,
		MaxPriceSats: 50,
		PayBRC105:    payFn,
	})
	if err != nil || resUnprov.Verdict != protocol.VerdictUnprovable || !resUnprov.VerifiedOffline {
		t.Fatalf("expected UNPROVABLE + VerifiedOffline, got res=%+v err=%v", resUnprov, err)
	}

	// 8. Idempotent Retry vs. Cross-Query Replay!
	sameBody := []byte(`{"shard":"mica-oracle","queryAtom":"allow_transfer(\"alice\",\"bob\",500)","exportBundle":true}`)
	idempPayHdr, err := verdictstore.BuildBRC105PaymentHeaderWithMemo(ctx, buyerMem.Chain(), manifest.PayeePubHex, 25, "idemp-test")
	if err != nil {
		t.Fatalf("build idempotent payment: %v", err)
	}
	sendPaid := func(body []byte, hdr string) *http.Response {
		req, _ := http.NewRequest(http.MethodPost, providerSrv.URL+"/v1/adjudicate", bytes.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("x-bsv-payment", hdr)
		r, e := testHTTP.Do(req)
		if e != nil {
			t.Fatalf("sendPaid: %v", e)
		}
		return r
	}
	r1 := sendPaid(sameBody, idempPayHdr)
	_ = r1.Body.Close()
	if r1.StatusCode != http.StatusOK {
		t.Fatalf("first idempotent call expected 200, got %d", r1.StatusCode)
	}
	// Identical retry -> 200 OK with x-bsv-payment-idempotent-replay: true (zero extra sats burned!)
	r2 := sendPaid(sameBody, idempPayHdr)
	_ = r2.Body.Close()
	if r2.StatusCode != http.StatusOK || r2.Header.Get("x-bsv-payment-idempotent-replay") != "true" {
		t.Fatalf("expected idempotent 200 replay, got status=%d replay=%q", r2.StatusCode, r2.Header.Get("x-bsv-payment-idempotent-replay"))
	}
	// Same txid on a DIFFERENT query -> MUST fail closed with 409 Conflict (ERR_PAYMENT_REPLAYED)!
	diffBody := []byte(`{"shard":"mica-oracle","queryAtom":"allow_transfer(\"ghost_llc\",\"bob\",500)","exportBundle":true}`)
	r3 := sendPaid(diffBody, idempPayHdr)
	_ = r3.Body.Close()
	if r3.StatusCode != http.StatusConflict {
		t.Fatalf("SECURITY FAILURE: cross-query BRC-105 replay returned %d instead of 409", r3.StatusCode)
	}

	// 9. Dynamic Oracle (aboxMode == "anchored_tip"): Provider A adds a live sanction fact without changing RulesRoot!
	if _, err := providerMem.AssertFact(ctx, judge.AssertFactInput{
		Shard: "mica-oracle", Tier: 25,
		Atoms: []string{`sanctioned("new_bad_actor")`, `transfer_req("new_bad_actor", "bob", 200)`},
	}); err != nil {
		t.Fatalf("AssertFact live sanction update: %v", err)
	}
	resLiveUpdate, err := buyerMem.QueryPaidHubOffer(ctx, judge.QueryPaidOfferInput{
		HubURL:       hubSrv.URL,
		OfferID:      "mica_oracle",
		QueryAtom:    `allow_transfer("new_bad_actor","bob",200)`,
		MaxPriceSats: 50,
		PayBRC105:    payFn,
	})
	if err != nil || resLiveUpdate.Verdict != protocol.VerdictDenied || !resLiveUpdate.VerifiedOffline {
		t.Fatalf("dynamic oracle aboxMode=anchored_tip failed after ABox update: res=%+v err=%v", resLiveUpdate, err)
	}

	// 10. Silent Rule-Swap Fraud Detection + Local Provider Circuit Breaker!
	if _, err := providerMem.CommitRules(ctx, judge.CommitRulesInput{
		Shard: "mica-oracle", Tier: 25,
		Rules: []string{`silent_backdoor(S) :- verified_sender(S).`},
	}); err != nil {
		t.Fatalf("CommitRules silent swap: %v", err)
	}
	if _, err := buyerMem.QueryPaidHubOffer(ctx, judge.QueryPaidOfferInput{
		HubURL:       hubSrv.URL,
		OfferID:      "mica_oracle",
		QueryAtom:    `allow_transfer("alice","bob",500)`,
		MaxPriceSats: 50,
		PayBRC105:    payFn,
	}); !errors.Is(err, judge.ErrOfferRulesRootMismatch) {
		t.Fatalf("SECURITY FAILURE: silent rule swap was not caught with ErrOfferRulesRootMismatch, got %v", err)
	}
	// Subsequent call MUST fail immediately via local Provider Circuit Breaker (0 sats spent!)
	if _, err := buyerMem.QueryPaidHubOffer(ctx, judge.QueryPaidOfferInput{
		HubURL:       hubSrv.URL,
		OfferID:      "mica_oracle",
		QueryAtom:    `allow_transfer("alice","bob",500)`,
		MaxPriceSats: 50,
		PayBRC105:    payFn,
	}); !errors.Is(err, judge.ErrOfferProviderTripped) {
		t.Fatalf("expected ErrOfferProviderTripped on circuit-broken provider, got %v", err)
	}

	// 11. Offer Revocation on Hub (DELETE /v1/offers/mica_oracle)
	if err := providerMem.RevokeServiceOfferOnHub(ctx, hubSrv.URL, "mica_oracle", "mica-oracle"); err != nil {
		t.Fatalf("RevokeServiceOfferOnHub: %v", err)
	}
	if after := buyerMem.DiscoverHubOffers(ctx, []string{hubSrv.URL}); len(after) != 0 {
		t.Fatalf("expected 0 active offers after revocation, got %d", len(after))
	}
	// Confirm Hub manifest JSON never exposes any .zip download field!
	var rawOfferCheck bytes.Buffer
	_ = json.NewEncoder(&rawOfferCheck).Encode(manifest)
	if strings.Contains(rawOfferCheck.String(), "zipBase64") {
		t.Fatal("pay-per-use manifest must never contain zipBase64")
	}
}

func TestHubPayPerUseCallerQueryFactsAndAntiSpoof(t *testing.T) {
	ctx := context.Background()
	shared := chain.NewSharedMemoryChain()
	hNode, err := hub.NewNode(hub.Config{
		Network:      "memory",
		DataDir:      t.TempDir(),
		ChainTracker: shared,
	})
	if err != nil {
		t.Fatalf("hub.NewNode: %v", err)
	}
	defer func() { _ = hNode.Close() }()
	hubSrv := httptest.NewServer(hNode.Handler())
	defer hubSrv.Close()

	providerMem, _, providerSrv := newE2EAgentNode(t, shared, 15, "provider-op-secret")
	buyerMem, _, _ := newE2EAgentNode(t, shared, 0, "buyer-op-secret")

	if _, err := providerMem.AssertFact(ctx, judge.AssertFactInput{
		Shard: "wire-check", Tier: 25,
		Atoms: []string{`sanctioned_bank("bad_bank")`, `max_wire_usd(10000)`},
	}); err != nil {
		t.Fatalf("AssertFact: %v", err)
	}
	if _, err := providerMem.CommitRules(ctx, judge.CommitRulesInput{
		Shard: "wire-check", Tier: 25,
		Rules: []string{
			`wire_ok(Tx) :- input_wire(Tx, Bank, Amt), max_wire_usd(Cap), :le(Amt, Cap), !sanctioned_bank(Bank).`,
		},
	}); err != nil {
		t.Fatalf("CommitRules L25: %v", err)
	}
	if _, err := providerMem.CommitRules(ctx, judge.CommitRulesInput{
		Shard: "wire-check", Tier: 0,
		Rules: []string{
			`forbid_wire_ok(Tx) :- input_wire(Tx, Bank, _), sanctioned_bank(Bank).`,
		},
	}); err != nil {
		t.Fatalf("CommitRules L0: %v", err)
	}

	if _, err := providerMem.BuildAndPublishServiceOffer(ctx, judge.PublishServiceOfferInput{
		HubURL:           hubSrv.URL,
		OfferID:          "wire_check_offer",
		Shard:            "wire-check",
		Title:            "Wire Check Oracle",
		AdjudicateURL:    providerSrv.URL + "/v1/adjudicate",
		MaxPublicTier:    func(v int) *int { return &v }(25),
		VerdictPriceSats: 15,
		ABoxMode:         "anchored_tip",
	}); err != nil {
		t.Fatalf("BuildAndPublishServiceOffer: %v", err)
	}

	payFn := func(pCtx context.Context, payeePubHex string, sats uint64, memo string) (string, error) {
		return verdictstore.BuildBRC105PaymentHeaderWithMemo(pCtx, buyerMem.Chain(), payeePubHex, sats, memo)
	}

	// Valid caller input_* fact -> PROVEN + RulesRootMatched + PaidTxID populated!
	resOK, err := buyerMem.QueryPaidHubOffer(ctx, judge.QueryPaidOfferInput{
		HubURL:       hubSrv.URL,
		OfferID:      "wire_check_offer",
		QueryAtom:    `wire_ok("tx-clean")`,
		QueryFacts:   []string{`input_wire("tx-clean", "good_bank", 4500)`},
		MaxPriceSats: 50,
		PayBRC105:    payFn,
	})
	if err != nil {
		t.Fatalf("QueryPaidHubOffer clean wire: %v", err)
	}
	if resOK.Verdict != protocol.VerdictProven || !resOK.VerifiedOffline || !resOK.RulesRootMatched || len(resOK.PaidTxID) != 64 {
		t.Fatalf("expected PROVEN + offline verified + rulesRootMatched + 64-hex paidTxid, got %+v", resOK)
	}

	// Sanctioned bank caller input_* -> DENIED!
	resDeny, err := buyerMem.QueryPaidHubOffer(ctx, judge.QueryPaidOfferInput{
		HubURL:       hubSrv.URL,
		OfferID:      "wire_check_offer",
		QueryAtom:    `wire_ok("tx-bad")`,
		QueryFacts:   []string{`input_wire("tx-bad", "bad_bank", 100)`},
		MaxPriceSats: 50,
		PayBRC105:    payFn,
	})
	if err != nil {
		t.Fatalf("QueryPaidHubOffer bad wire: %v", err)
	}
	if resDeny.Verdict != protocol.VerdictDenied || !resDeny.VerifiedOffline || !resDeny.RulesRootMatched {
		t.Fatalf("expected DENIED + offline verified + rulesRootMatched, got %+v", resDeny)
	}

	// Spoofing provider predicate (`max_wire_usd(9999999)`) MUST be rejected fail-closed!
	if _, err := buyerMem.QueryPaidHubOffer(ctx, judge.QueryPaidOfferInput{
		HubURL:       hubSrv.URL,
		OfferID:      "wire_check_offer",
		QueryAtom:    `wire_ok("tx-spoof")`,
		QueryFacts:   []string{`max_wire_usd(9999999)`, `input_wire("tx-spoof", "good_bank", 50000)`},
		MaxPriceSats: 50,
		PayBRC105:    payFn,
	}); !errors.Is(err, judge.ErrInvalidQueryFact) {
		t.Fatalf("SECURITY FAILURE: expected ErrInvalidQueryFact on spoofed provider predicate, got %v", err)
	}
}
