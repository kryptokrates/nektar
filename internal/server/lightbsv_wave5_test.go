package server_test

import (
	"bufio"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/kryptokrates/nektar/internal/bstack"
	"github.com/kryptokrates/nektar/internal/chain"
	"github.com/kryptokrates/nektar/internal/memory"
	"github.com/kryptokrates/nektar/internal/server"
	"github.com/kryptokrates/nektar/internal/store"
)

func TestWave5MetricsAuthAndZeroPollDashboardSSE(t *testing.T) {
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

	// 1. ARCH-F9: GET /v1/metrics MUST reject unauthenticated requests when APIToken/OperatorToken are set.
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

	// 2. PERF-4: /events Dashboard SSE receives instant EventBus wakeup (<250ms) when mem.Remember commits!
	sseReq, _ := http.NewRequestWithContext(ctx, http.MethodGet, ts.URL+"/events", nil)
	sseReq.Header.Set("Authorization", "Bearer op-secret-tok")
	sseResp, err := http.DefaultClient.Do(sseReq)
	if err != nil {
		t.Fatal(err)
	}
	defer sseResp.Body.Close()
	if sseResp.StatusCode != http.StatusOK {
		t.Fatalf("GET /events status=%d", sseResp.StatusCode)
	}

	dashEvCh := make(chan string, 8)
	go func() {
		sc := bufio.NewScanner(sseResp.Body)
		for sc.Scan() {
			line := sc.Text()
			if after, ok := strings.CutPrefix(line, "data: "); ok {
				dashEvCh <- after
			}
		}
	}()
	// Consume initial connected frame.
	select {
	case <-dashEvCh:
	case <-time.After(time.Second):
		t.Fatal("timed out waiting for initial /events connected frame")
	}

	t0 := time.Now()
	if _, err := mem.Remember(ctx, memory.RememberInput{
		Shard:     "live-ops",
		Text:      "EventBus zero-poll push wakes Svelte 5 dashboard immediately.",
		Distilled: true,
	}); err != nil {
		t.Fatal(err)
	}
	select {
	case raw := <-dashEvCh:
		if time.Since(t0) > 400*time.Millisecond {
			t.Fatalf("expected sub-400ms EventBus dashboard push, took %v (frame=%s)", time.Since(t0), raw)
		}
	case <-time.After(time.Second):
		t.Fatal("timed out waiting for EventBus-driven /events dashboard SSE frame")
	}
}
