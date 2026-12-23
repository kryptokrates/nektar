package server

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/kryptokrates/nektar-core/bstack"
	"github.com/kryptokrates/nektar-core/chain"
	"github.com/kryptokrates/nektar-core/store"
	"github.com/kryptokrates/nektar/internal/judge"
	"github.com/kryptokrates/nektar/internal/verdictstore"
)

func TestLawBookRoutesAndPoolEvaluateEnforceOperatorAuthAndCheckoutToken(t *testing.T) {
	ctx := context.Background()
	db, err := store.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	port, err := chain.Open(ctx, chain.Config{Network: "memory", DataDir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = port.Close() })
	mem, err := judge.New(db, port, bstack.NewGroupRegistry(), bstack.NewMemoryObjectStore(), judge.Config{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { mem.Close() })

	if _, err := mem.AssertFact(ctx, judge.AssertFactInput{
		Shard: "sec",
		Tier:  80,
		Atoms: []string{`secret_budget("ops", 999999)`},
	}); err != nil {
		t.Fatalf("AssertFact L80: %v", err)
	}
	if _, err := mem.AssertFact(ctx, judge.AssertFactInput{
		Shard: "sec",
		Tier:  25,
		Atoms: []string{`public_budget("ops", 100)`},
	}); err != nil {
		t.Fatalf("AssertFact L25: %v", err)
	}

	const opTok = "op-secret-token-12345"
	const dockTok = "dock-token-67890"
	const checkoutSecret = "checkout-hmac-secret-abc"

	app, err := NewApp(mem, Config{
		OperatorToken:      opTok,
		DockToken:          dockTok,
		VerdictPriceSats:   10,
		CheckoutHMACSecret: checkoutSecret,
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { app.Close() })
	ts := httptest.NewServer(app.Handler())
	defer ts.Close()

	// 1. Non-operator dock token MUST receive 403 on /export, /contents, /v1/pool/evaluate, and /v1/store/status.
	for _, tc := range []struct{ method, path string }{
		{http.MethodGet, "/v1/lawbook/sec/export"},
		{http.MethodGet, "/v1/lawbook/sec/contents"},
		{http.MethodPost, "/v1/pool/evaluate"},
		{http.MethodGet, "/v1/clearances"},
		{http.MethodGet, "/v1/store/status"},
	} {
		req, _ := http.NewRequestWithContext(ctx, tc.method, ts.URL+tc.path, bytes.NewReader([]byte(`{}`)))
		req.Header.Set("Authorization", "Bearer "+dockTok)
		resp, err := ts.Client().Do(req)
		if err != nil {
			t.Fatal(err)
		}
		_ = resp.Body.Close()
		if resp.StatusCode != http.StatusForbidden {
			t.Fatalf("%s %s with dock token: want 403, got %d", tc.method, tc.path, resp.StatusCode)
		}
	}

	// 2. Non-operator /schema request asking for maxTier=100 MUST be clamped to <= 25 (no Locked Vault leak).
	reqSc, _ := http.NewRequestWithContext(ctx, http.MethodGet, ts.URL+"/v1/lawbook/sec/schema?maxTier=100", nil)
	reqSc.Header.Set("Authorization", "Bearer "+dockTok)
	respSc, err := ts.Client().Do(reqSc)
	if err != nil {
		t.Fatal(err)
	}
	var sc struct {
		MaxTier int `json:"maxTier"`
	}
	_ = json.NewDecoder(respSc.Body).Decode(&sc)
	_ = respSc.Body.Close()
	if respSc.StatusCode != http.StatusOK || sc.MaxTier > 25 {
		t.Fatalf("expected non-op schema clamped <= 25, got status=%d maxTier=%d", respSc.StatusCode, sc.MaxTier)
	}

	// 3. Operator token succeeds on /export.
	reqExp, _ := http.NewRequestWithContext(ctx, http.MethodGet, ts.URL+"/v1/lawbook/sec/export", nil)
	reqExp.Header.Set("Authorization", "Bearer "+opTok)
	respExp, err := ts.Client().Do(reqExp)
	if err != nil {
		t.Fatal(err)
	}
	_ = respExp.Body.Close()
	if respExp.StatusCode != http.StatusOK {
		t.Fatalf("operator /export want 200, got %d", respExp.StatusCode)
	}

	// 4. Valid X-Nektar-Checkout-Token on an auth-configured node must reach adjudication (not 401).
	body, _ := json.Marshal(map[string]any{"shard": "sec", "queryAtom": `public_budget("ops", 100)`})
	reqChk, _ := http.NewRequestWithContext(ctx, http.MethodPost, ts.URL+"/v1/adjudicate", bytes.NewReader(body))
	reqChk.Header.Set("Content-Type", "application/json")
	reqChk.Header.Set("X-Nektar-Checkout-Token", verdictstore.ComputeCheckoutTokenForRequest(checkoutSecret, "adjudicate", body))
	respChk, err := ts.Client().Do(reqChk)
	if err != nil {
		t.Fatal(err)
	}
	_ = respChk.Body.Close()
	if respChk.StatusCode == http.StatusUnauthorized {
		t.Fatalf("valid X-Nektar-Checkout-Token must not return 401 on auth-configured node")
	}
}
