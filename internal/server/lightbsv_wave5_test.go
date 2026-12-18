package server_test

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/kryptokrates/nektar-core/bstack"
	"github.com/kryptokrates/nektar-core/chain"
	"github.com/kryptokrates/nektar/internal/memory"
	"github.com/kryptokrates/nektar/internal/server"
	"github.com/kryptokrates/nektar-core/store"
)

func TestWave5MetricsAuth(t *testing.T) {
	ctx := t.Context()

	dir := t.TempDir()
	db, err := store.Open(dir + "/nektar.sqlite")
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

	app, err := server.NewApp(mem, server.Config{
		APIToken:      "agent-secret-tok",
		OperatorToken: "op-secret-tok",
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(app.Close)

	ts := httptest.NewServer(app.Handler())
	t.Cleanup(func() {
		app.Close()
		ts.CloseClientConnections()
		ts.Close()
	})

	// ARCH-F9: GET /v1/metrics MUST reject unauthenticated requests when APIToken/OperatorToken are set.
	unauthResp, err := http.Get(ts.URL + "/v1/metrics")
	if err != nil {
		t.Fatal(err)
	}
	_ = unauthResp.Body.Close()
	if unauthResp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("ARCH-F9: expected 401 on unauthenticated GET /v1/metrics, got %d", unauthResp.StatusCode)
	}
	authReq, _ := http.NewRequest(http.MethodGet, ts.URL+"/v1/metrics", nil)
	authReq.Header.Set("Authorization", "Bearer agent-secret-tok")
	authResp, err := http.DefaultClient.Do(authReq)
	if err != nil {
		t.Fatal(err)
	}
	_ = authResp.Body.Close()
	if authResp.StatusCode != http.StatusOK {
		t.Fatalf("ARCH-F9: expected 200 on Bearer-authenticated GET /v1/metrics, got %d", authResp.StatusCode)
	}
}
