package server

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/kryptokrates/nektar-core/bstack"
	"github.com/kryptokrates/nektar-core/chain"
	"github.com/kryptokrates/nektar-core/hub"
	"github.com/kryptokrates/nektar-core/store"
	"github.com/kryptokrates/nektar/internal/judge"
	"github.com/kryptokrates/nektar/internal/verdictstore"
)

func TestPerOfferBRC105MeteringWhenGlobalVerdictPriceIsZero(t *testing.T) {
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
	t.Cleanup(func() { _ = hNode.Close() })
	mockHub := httptest.NewServer(hNode.Handler())
	t.Cleanup(mockHub.Close)

	db, err := store.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	port, err := chain.Open(ctx, chain.Config{Network: "memory", DataDir: t.TempDir(), SharedMemoryChain: shared})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = port.Close() })
	mem, err := judge.New(db, port, bstack.NewGroupRegistry(), bstack.NewMemoryObjectStore(), judge.Config{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { mem.Close() })

	// Create a shard with a Tier 25 public rule and Tier 80 private secret.
	if _, err := mem.AssertFact(ctx, judge.AssertFactInput{
		Shard: "semir-trail",
		Atoms: []string{`allow_item("gps-karte")`},
		Tier:  25,
	}); err != nil {
		t.Fatalf("AssertFact tier 25: %v", err)
	}
	if _, err := mem.AssertFact(ctx, judge.AssertFactInput{
		Shard: "semir-trail",
		Atoms: []string{`private_note("semir", "knie_getapt")`},
		Tier:  80,
	}); err != nil {
		t.Fatalf("AssertFact tier 80: %v", err)
	}
	if _, err := mem.CommitRules(ctx, judge.CommitRulesInput{
		Shard: "semir-trail",
		Rules: []string{`can_buy(I) :- allow_item(I).`},
		Tier:  25,
	}); err != nil {
		t.Fatalf("CommitRules: %v", err)
	}

	offer, err := mem.BuildAndPublishServiceOffer(ctx, judge.PublishServiceOfferInput{
		Shard:            "semir-trail",
		HubURL:           mockHub.URL,
		Tunnel:           true,
		VerdictPriceSats: 25,
		MaxPublicTier:    func(v int) *int { return &v }(25),
	})
	if err != nil {
		t.Fatalf("BuildAndPublishServiceOffer: %v", err)
	}

	// Default daemon config: VerdictPriceSats == 0 globally, AuthToken configured.
	app, err := NewApp(mem, Config{
		VerdictPriceSats: 0,
		OperatorToken:    "op-secret-token",
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { app.Close() })

	pubQueryBody := []byte(`{"shard":"semir-trail","queryAtom":"can_buy(\"gps-karte\")"}`)

	// 1. Tunneled unauthenticated request -> HTTP 402 with 25 sats required (NOT 401!).
	status, hdrs, body := app.dispatchTunneledOfferRequest(ctx, "overlay.nektar.run", hub.OfferTunnelRequest{
		ReqID:      "req-402",
		Method:     http.MethodPost,
		Path:       "/v1/adjudicate",
		Headers:    map[string]string{"Content-Type": "application/json"},
		BodyBase64: base64.StdEncoding.EncodeToString(pubQueryBody),
	})
	if status != http.StatusPaymentRequired {
		t.Fatalf("expected tunneled HTTP 402, got %d: %s", status, string(body))
	}
	if got := hdrs["X-Bsv-Payment-Satoshis-Required"]; got != "25" {
		t.Fatalf("expected X-Bsv-Payment-Satoshis-Required=25, got %q (hdrs=%v)", got, hdrs)
	}
	if got := hdrs["X-Bsv-Payment-Payee"]; got != offer.PayeePubHex {
		t.Fatalf("expected X-Bsv-Payment-Payee=%s, got %q", offer.PayeePubHex, got)
	}

	// 2. Direct HTTP unauthenticated request to published shard -> HTTP 402.
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/v1/adjudicate", bytes.NewReader(pubQueryBody))
	req.Header.Set("Content-Type", "application/json")
	app.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusPaymentRequired {
		t.Fatalf("expected direct HTTP 402, got %d: %s", rec.Code, rec.Body.String())
	}

	// 3. Direct HTTP unauthenticated request to UNPUBLISHED shard -> HTTP 401 (fail-closed).
	rec = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodPost, "/v1/adjudicate", bytes.NewReader([]byte(`{"shard":"private-shard","queryAtom":"can_buy(\"gps-karte\")"}`)))
	req.Header.Set("Content-Type", "application/json")
	app.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("expected HTTP 401 for unpublished shard, got %d: %s", rec.Code, rec.Body.String())
	}

	// 4. Direct HTTP unauthenticated malformed JSON -> HTTP 401 (never 400 leak).
	rec = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodPost, "/v1/adjudicate", bytes.NewReader([]byte(`{not-json`)))
	req.Header.Set("Content-Type", "application/json")
	app.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("expected HTTP 401 for unauthenticated malformed body, got %d: %s", rec.Code, rec.Body.String())
	}

	// 5. Authenticated operator request to published shard -> HTTP 200 without paying.
	rec = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodPost, "/v1/adjudicate", bytes.NewReader(pubQueryBody))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer op-secret-token")
	app.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected HTTP 200 for authenticated operator, got %d: %s", rec.Code, rec.Body.String())
	}

	// 6. Tunneled PAID BRC-105 request from a separate buyer -> HTTP 200 PROVEN, while Tier 80 stays UNPROVABLE.
	buyerPort, err := chain.Open(ctx, chain.Config{Network: "memory", DataDir: t.TempDir(), SharedMemoryChain: shared})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = buyerPort.Close() })

	payHdr, err := verdictstore.BuildBRC105PaymentHeaderWithMemo(ctx, buyerPort, offer.PayeePubHex, 25, "semir-trail|test")
	if err != nil {
		t.Fatalf("BuildBRC105PaymentHeaderWithMemo: %v", err)
	}
	status, hdrs, body = app.dispatchTunneledOfferRequest(ctx, "overlay.nektar.run", hub.OfferTunnelRequest{
		ReqID:  "req-paid-proven",
		Method: http.MethodPost,
		Path:   "/v1/adjudicate",
		Headers: map[string]string{
			"Content-Type":  "application/json",
			"X-Bsv-Payment": payHdr,
		},
		BodyBase64: base64.StdEncoding.EncodeToString(pubQueryBody),
	})
	if status != http.StatusOK {
		t.Fatalf("expected tunneled paid HTTP 200, got %d: %s", status, string(body))
	}
	if hdrs["X-Bsv-Payment-Satoshis-Paid"] != "25" || hdrs["X-Bsv-Payment-Txid"] == "" {
		t.Fatalf("expected paid headers, got %v", hdrs)
	}
	var res judge.AdjudicateResult
	if err := json.Unmarshal(body, &res); err != nil {
		t.Fatalf("unmarshal result: %v", err)
	}
	if res.Verdict != "PROVEN" {
		t.Fatalf("expected PROVEN, got %q", res.Verdict)
	}

	// Tier-80 secret probe over paid tunnel -> MUST return UNPROVABLE (never leaks Tier 80).
	secretPayHdr, err := verdictstore.BuildBRC105PaymentHeaderWithMemo(ctx, buyerPort, offer.PayeePubHex, 25, "semir-trail|secret")
	if err != nil {
		t.Fatalf("BuildBRC105PaymentHeaderWithMemo secret: %v", err)
	}
	secretBody := []byte(`{"shard":"semir-trail","queryAtom":"private_note(\"semir\", \"knie_getapt\")"}`)
	status, _, body = app.dispatchTunneledOfferRequest(ctx, "overlay.nektar.run", hub.OfferTunnelRequest{
		ReqID:  "req-paid-secret",
		Method: http.MethodPost,
		Path:   "/v1/adjudicate",
		Headers: map[string]string{
			"Content-Type":  "application/json",
			"X-Bsv-Payment": secretPayHdr,
		},
		BodyBase64: base64.StdEncoding.EncodeToString(secretBody),
	})
	if status != http.StatusOK {
		t.Fatalf("expected tunneled paid secret HTTP 200, got %d: %s", status, string(body))
	}
	var secretRes judge.AdjudicateResult
	if err := json.Unmarshal(body, &secretRes); err != nil {
		t.Fatalf("unmarshal secret result: %v", err)
	}
	if secretRes.Verdict != "UNPROVABLE" {
		t.Fatalf("expected Tier 80 secret to be UNPROVABLE over public offer, got %q", secretRes.Verdict)
	}
}
