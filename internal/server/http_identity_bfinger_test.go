package server

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/kryptokrates/nektar/internal/bstack"
	"github.com/kryptokrates/nektar/internal/chain"
	"github.com/kryptokrates/nektar/internal/market"
	"github.com/kryptokrates/nektar/internal/memory"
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
	mkt := market.NewEngine(mem, nil)
	app, err := NewApp(mem, mkt, Config{
		APIToken:      "agent-tok",
		OperatorToken: "op-tok",
		ToolProfile:   "agent",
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
}
