package server

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"github.com/kryptokrates/nektar-core/bstack"
	"github.com/kryptokrates/nektar-core/chain"
	"github.com/kryptokrates/nektar-core/store"
	"github.com/kryptokrates/nektar/internal/memory"
)

func TestCompanionVerifyToolAndLoopBreaker(t *testing.T) {
	ctx := context.Background()
	const validMemTok = "nektarr1.companionValidTok1234567890"
	const unknownTok = "nektarr1.unknownReceiptToken000000"

	var hits atomic.Int32
	mockCompanion := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/verify" {
			http.NotFound(w, r)
			return
		}
		hits.Add(1)
		if r.Header.Get(headerNoCompanionForward) != "1" {
			t.Errorf("expected %s=1 on companion verify hop", headerNoCompanionForward)
		}
		var body struct {
			Token string `json:"token"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		w.Header().Set("Content-Type", "application/json")
		if body.Token == validMemTok {
			_, _ = w.Write([]byte(`{"ok":true,"verdict":"amber","reason":"verified in nektar-memory","receiptVerify":{"ok":true,"verdict":"amber","reason":"verified in nektar-memory"}}`))
			return
		}
		_, _ = w.Write([]byte(`{"ok":false,"verdict":"red","reason":"receipt not found"}`))
	}))
	defer mockCompanion.Close()

	t.Setenv("NEKTAR_MEMORY_URL", mockCompanion.URL)
	t.Setenv("NEKTAR_MEMORY_TOKEN", "test-companion-tok")

	db, err := store.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	port, err := chain.Open(ctx, chain.Config{Network: "memory", DataDir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	mem, err := memory.New(db, port, bstack.NewGroupRegistry(), bstack.NewMemoryObjectStore(), memory.Config{})
	if err != nil {
		t.Fatal(err)
	}
	app, err := NewApp(mem, Config{ToolProfile: "judge"})
	if err != nil {
		t.Fatal(err)
	}
	ts := httptest.NewServer(app.Handler())
	t.Cleanup(ts.Close)

	// 1. POST /v1/tools/verify (used by nektar_verify & Hermes Outbound Receipt Guard) verifies companion receipts!
	reqBody, _ := json.Marshal(map[string]any{"action": "token", "token": validMemTok})
	resp, err := http.Post(ts.URL+"/v1/tools/verify", "application/json", bytes.NewReader(reqBody))
	if err != nil {
		t.Fatalf("POST /v1/tools/verify failed: %v", err)
	}
	var verOut map[string]any
	_ = json.NewDecoder(resp.Body).Decode(&verOut)
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK || verOut["ok"] != true || verOut["verdict"] != "amber" {
		t.Fatalf("expected companion receipt ok=true verdict=amber via /v1/tools/verify, got HTTP %d %+v", resp.StatusCode, verOut)
	}
	if hits.Load() != 1 {
		t.Fatalf("expected 1 companion hit, got %d", hits.Load())
	}

	// 2. Batch tokens[] in ExecVerifyJudge also verifies companion receipts!
	batchOutAny, err := app.Toolbox().ExecVerifyJudge(ctx, MCPVerifyJudgeInput{
		Action: "token",
		Tokens: []string{validMemTok},
	})
	if err != nil {
		t.Fatalf("ExecVerifyJudge batch failed: %v", err)
	}
	batchOut := batchOutAny.(map[string]any)
	if batchOut["ok"] != true || batchOut["count"] != 1 {
		t.Fatalf("expected batch companion verify ok=true, got %+v", batchOut)
	}

	// 3. Loop breaker: GET /v1/verify/{tok} with X-Nektar-No-Companion-Forward: 1 MUST NOT hop to companion!
	beforeHits := hits.Load()
	loopReq, _ := http.NewRequestWithContext(ctx, http.MethodGet, ts.URL+"/v1/verify/"+unknownTok, nil)
	loopReq.Header.Set(headerNoCompanionForward, "1")
	loopResp, err := http.DefaultClient.Do(loopReq)
	if err != nil {
		t.Fatalf("GET /v1/verify loop-breaker failed: %v", err)
	}
	_ = loopResp.Body.Close()
	if hits.Load() != beforeHits {
		t.Fatalf("loop breaker violated: expected 0 new companion hits, got %d", hits.Load()-beforeHits)
	}
}
