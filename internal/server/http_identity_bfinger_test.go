package server

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/kryptokrates/nektar/internal/bstack"
	"github.com/kryptokrates/nektar/internal/chain"
	"github.com/kryptokrates/nektar/internal/discovery"
	"github.com/kryptokrates/nektar/internal/market"
	"github.com/kryptokrates/nektar/internal/memory"
	"github.com/kryptokrates/nektar/internal/reasoning"
	"github.com/kryptokrates/nektar/internal/store"
)

func TestIdentityBfingerAndFreePreviewRoutes(t *testing.T) {
	ctx := context.Background()
	db, err := store.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	port, err := chain.Open(ctx, chain.Config{Network: "memory", DataDir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	mem, err := memory.New(db, port, bstack.NewGroupRegistry(), bstack.NewMemoryObjectStore(), memory.Config{})
	if err != nil {
		t.Fatal(err)
	}
	disc := discovery.New(mem, nil, nil)
	mkt := market.NewEngine(mem, nil)
	app, err := NewApp(mem, mkt, Config{
		APIToken:      "agent-tok",
		OperatorToken: "op-tok",
		ToolProfile:   "agent",
		Discovery:     disc,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer app.Close()

	mux := app.Handler()

	// 1. GET /v1/identity/bfinger returns identity payload with node pubkey.
	req := httptest.NewRequest(http.MethodGet, "/v1/identity/bfinger", nil)
	req.Header.Set("Authorization", "Bearer agent-tok")
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /v1/identity/bfinger status=%d body=%s", rec.Code, rec.Body.String())
	}
	var idResp struct {
		OK       bool           `json:"ok"`
		Identity map[string]any `json:"identity"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &idResp); err != nil {
		t.Fatalf("decode bfinger response: %v", err)
	}
	if !idResp.OK || idResp.Identity == nil || idResp.Identity["identityPubKey"] == "" {
		t.Fatalf("unexpected identity response: %+v", idResp)
	}
	wantLP, wantAcct := discovery.DeriveKeyIdentityHandle(port.IdentityPubHex(), "nektar.run")
	if idResp.Identity["handle"] != wantAcct || idResp.Identity["localPart"] != wantLP || idResp.Identity["source"] != "identity_key" || idResp.Identity["derivedFromKey"] != true {
		t.Fatalf("expected predefined key-derived identity %q, got %+v", wantAcct, idResp.Identity)
	}

	// 2. GET /state exposes identity field for HeaderBar, WalletSheet, and Storefront.
	req = httptest.NewRequest(http.MethodGet, "/state", nil)
	req.Header.Set("Authorization", "Bearer agent-tok")
	rec = httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /state status=%d", rec.Code)
	}
	var stateResp map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &stateResp); err != nil {
		t.Fatalf("decode /state: %v", err)
	}
	if _, hasIdentity := stateResp["identity"]; !hasIdentity {
		t.Fatalf("GET /state missing identity field")
	}

	// 3. POST /v1/identity/bfinger rejects empty handle.
	req = httptest.NewRequest(http.MethodPost, "/v1/identity/bfinger", strings.NewReader(`{}`))
	req.Header.Set("Authorization", "Bearer op-tok")
	req.Header.Set("Content-Type", "application/json")
	rec = httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("POST /v1/identity/bfinger empty status=%d want=400", rec.Code)
	}

	// 4. POST /v1/market/free-preview validates offerId & returns 404 for unknown offer.
	req = httptest.NewRequest(http.MethodPost, "/v1/market/free-preview", strings.NewReader(`{"offerId":"missing-offer","question":"hi"}`))
	req.Header.Set("Authorization", "Bearer agent-tok")
	req.Header.Set("Content-Type", "application/json")
	rec = httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("POST /v1/market/free-preview unknown offer status=%d want=404 body=%s", rec.Code, rec.Body.String())
	}

	// 5. GET /v1/identity/bfinger/resolve enforces expectedPub fail-closed (409 Conflict on mismatch).
	selfPub := port.IdentityPubHex()
	wrongPub := "02" + strings.Repeat("55", 32)
	disc.UpsertPeer(discovery.PeerInfo{
		Pub:        selfPub,
		Handle:     "alice@nektar.run",
		BboxOffice: "nektar",
		Exp:        time.Now().Add(time.Hour).UnixMilli(),
	})

	req = httptest.NewRequest(http.MethodGet, "/v1/identity/bfinger/resolve?handle=alice@nektar.run&expectedPub="+selfPub, nil)
	req.Header.Set("Authorization", "Bearer agent-tok")
	rec = httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("resolve matching expectedPub status=%d body=%s", rec.Code, rec.Body.String())
	}
	var resMatch map[string]any
	_ = json.Unmarshal(rec.Body.Bytes(), &resMatch)
	if matched, _ := resMatch["matched"].(bool); !matched {
		t.Fatalf("expected matched=true, got %+v", resMatch)
	}

	req = httptest.NewRequest(http.MethodGet, "/v1/identity/bfinger/resolve?handle=alice@nektar.run&expectedPub="+wrongPub, nil)
	req.Header.Set("Authorization", "Bearer agent-tok")
	rec = httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusConflict {
		t.Fatalf("resolve mismatched expectedPub status=%d want=409 body=%s", rec.Code, rec.Body.String())
	}
	var resMismatch map[string]any
	_ = json.Unmarshal(rec.Body.Bytes(), &resMismatch)
	if code, _ := resMismatch["code"].(string); code != "BFINGER_KEY_MISMATCH" {
		t.Fatalf("expected BFINGER_KEY_MISMATCH, got %+v", resMismatch)
	}

	// 6. POST /v1/verify/bundle enforces SignerHandle against local TOFU known_keys pins.
	frag, err := mem.Remember(ctx, memory.RememberInput{
		Shard:      "notes",
		Text:       "Policy v4 requires hardware keys.",
		Public:     true,
		AutoAnchor: true,
	})
	if err != nil {
		t.Fatalf("Remember: %v", err)
	}
	ga, err := mem.GroundedAnswer(ctx, memory.GroundedAnswerInput{
		Claims: []reasoning.Claim{{
			Text:  "Policy v4 requires hardware keys.",
			Cites: []reasoning.FragmentRef{{Shard: "notes", Seq: frag.Seq, Claim: reasoning.ClaimAt(0)}},
		}},
		AutoAnchor: true,
	})
	if err != nil || ga.Ungrounded {
		t.Fatalf("GroundedAnswer: err=%v res=%+v", err, ga)
	}

	// 6a. Matching TOFU-pinned handle -> green + handleVerified=true.
	goodBundle, err := mem.ExportAuditBundleWithOpts(ctx, ga.ReceiptToken, memory.ExportAuditOptions{
		SignerHandle:  "alice@nektar.run",
		AutoAnchorLaw: true,
	})
	if err != nil {
		t.Fatalf("ExportAuditBundleWithOpts(good): %v", err)
	}
	rawGood, _ := json.Marshal(goodBundle)
	req = httptest.NewRequest(http.MethodPost, "/v1/verify/bundle", bytes.NewReader(rawGood))
	req.Header.Set("Content-Type", "application/json")
	rec = httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("verify good bundle status=%d body=%s", rec.Code, rec.Body.String())
	}
	var verGood map[string]any
	_ = json.Unmarshal(rec.Body.Bytes(), &verGood)
	if verGood["verdict"] != "green" || verGood["handleVerified"] != true {
		t.Fatalf("expected green + handleVerified=true, got %+v", verGood)
	}

	// 6b. Spoofed SignerHandle pinned to another identity key -> fail closed RED!
	otherKey := "02" + strings.Repeat("77", 32)
	if err := disc.VerifyOrPinHandle("bob@nektar.run", otherKey, "nektar"); err != nil {
		t.Fatalf("VerifyOrPinHandle(bob): %v", err)
	}
	spoofBundle, err := mem.ExportAuditBundleWithOpts(ctx, ga.ReceiptToken, memory.ExportAuditOptions{
		SignerHandle:  "bob@nektar.run",
		AutoAnchorLaw: false,
	})
	if err != nil {
		t.Fatalf("ExportAuditBundleWithOpts(spoof): %v", err)
	}
	rawSpoof, _ := json.Marshal(spoofBundle)
	req = httptest.NewRequest(http.MethodPost, "/v1/verify/bundle", bytes.NewReader(rawSpoof))
	req.Header.Set("Content-Type", "application/json")
	rec = httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("verify spoof bundle status=%d body=%s", rec.Code, rec.Body.String())
	}
	var verSpoof map[string]any
	_ = json.Unmarshal(rec.Body.Bytes(), &verSpoof)
	if verSpoof["verdict"] != "red" || verSpoof["ok"] != false {
		t.Fatalf("expected fail-closed red for spoofed SignerHandle, got %+v", verSpoof)
	}
}
