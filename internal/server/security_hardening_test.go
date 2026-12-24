package server

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/kryptokrates/nektar-core/bstack"
	"github.com/kryptokrates/nektar-core/chain"
	"github.com/kryptokrates/nektar-core/store"
	"github.com/kryptokrates/nektar/internal/judge"
)

// TestHardeningOAuthOperatorBoundaryAndMCPBatchPaywall verifies F-16 and F-17.
func TestHardeningOAuthOperatorBoundaryAndMCPBatchPaywall(t *testing.T) {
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
	defer port.Close()
	mem, err := judge.New(db, port, bstack.NewGroupRegistry(), bstack.NewMemoryObjectStore(), judge.Config{})
	if err != nil {
		t.Fatal(err)
	}
	app, err := NewApp(mem, Config{
		APIToken:      "nkt_admin_secret_123",
		OperatorToken: "nkt_operator_secret_456",
		ToolPrices:    map[string]uint64{"groundedAnswer": 100},
	})
	if err != nil {
		t.Fatal(err)
	}

	ts := httptest.NewServer(app.Handler())
	defer ts.Close()

	// F-16: Agent bearer token (and any forged nkt_at_* token) MUST be rejected on operator-only /v1/wallet/sweep.
	for _, tok := range []string{"nkt_admin_secret_123", "nkt_at_forged_retired_oauth_token"} {
		req, _ := http.NewRequest(http.MethodPost, ts.URL+"/v1/wallet/sweep", strings.NewReader(`{"toAddress":"1A1zP1eP5QGefi2DMPTfTL5SLmv7DivfNa"}`))
		req.Header.Set("Authorization", "Bearer "+tok)
		req.Header.Set("Content-Type", "application/json")
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatalf("POST /v1/wallet/sweep: %v", err)
		}
		resp.Body.Close()
		if resp.StatusCode != http.StatusForbidden && resp.StatusCode != http.StatusUnauthorized {
			t.Fatalf("F-16 REGRESSION: non-operator token %q was not blocked on /v1/wallet/sweep (status=%d)", tok, resp.StatusCode)
		}
	}

	// F-17: JSON-RPC batch containing a priced MCP tool call MUST NOT bypass the 402 paywall!
	batchBody := `[{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"groundedAnswer","arguments":{}}}]`
	mReq, _ := http.NewRequest(http.MethodPost, ts.URL+"/mcp", strings.NewReader(batchBody))
	mReq.Header.Set("Authorization", "Bearer nkt_admin_secret_123")
	mReq.Header.Set("Content-Type", "application/json")
	mReq.Header.Set("Accept", "application/json, text/event-stream")
	mResp, err := http.DefaultClient.Do(mReq)
	if err != nil {
		t.Fatalf("POST /mcp batch: %v", err)
	}
	mResp.Body.Close()
	if mResp.StatusCode != http.StatusPaymentRequired && mResp.StatusCode != http.StatusBadRequest {
		t.Fatalf("F-17 REGRESSION: JSON-RPC batch bypassed /mcp paywall (status=%d)", mResp.StatusCode)
	}
}

func TestSecurityHeadersMiddleware(t *testing.T) {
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
	defer port.Close()
	mem, err := judge.New(db, port, bstack.NewGroupRegistry(), bstack.NewMemoryObjectStore(), judge.Config{})
	if err != nil {
		t.Fatal(err)
	}
	app, err := NewApp(mem, Config{PublicURL: "https://nektar.run"})
	if err != nil {
		t.Fatal(err)
	}

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/v1/health", nil)
	app.Handler().ServeHTTP(rec, req)

	for _, hdr := range []string{
		"X-Content-Type-Options",
		"Referrer-Policy",
		"X-Frame-Options",
		"Content-Security-Policy",
		"Strict-Transport-Security",
	} {
		if rec.Header().Get(hdr) == "" {
			t.Errorf("expected security header %q to be set on /v1/health", hdr)
		}
	}
	app.Close()
}

func TestLoopbackDNSRebindingAndCrossSiteMCPBlocked(t *testing.T) {
	ctx := context.Background()
	db, err := store.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	port, err := chain.Open(ctx, chain.Config{Network: "memory", DataDir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = port.Close() }()
	mem, err := judge.New(db, port, bstack.NewGroupRegistry(), bstack.NewMemoryObjectStore(), judge.Config{})
	if err != nil {
		t.Fatal(err)
	}
	app, err := NewApp(mem, Config{
		ListenAddr:    "127.0.0.1:18420",
		OperatorToken: "op-secret-tok",
	})
	if err != nil {
		t.Fatal(err)
	}
	defer app.Close()

	ts := httptest.NewServer(app.Handler())
	defer ts.Close()
	hc := ts.Client()

	for _, path := range []string{"/mcp", "/v1/adjudicate", "/v1/status", "/v1/doctor"} {
		req, _ := http.NewRequestWithContext(ctx, http.MethodPost, ts.URL+path, nil)
		req.Host = "evil.rebind.test:18420"
		req.Header.Set("Origin", "http://evil.rebind.test:18420")
		req.Header.Set("Authorization", "Bearer op-secret-tok")
		resp, dErr := hc.Do(req)
		if dErr != nil {
			t.Fatalf("DNS rebinding check on %s: %v", path, dErr)
		}
		_ = resp.Body.Close()
		if resp.StatusCode != http.StatusForbidden {
			t.Fatalf("expected 403 on DNS-rebinding Host for %s, got %d", path, resp.StatusCode)
		}
	}
}
