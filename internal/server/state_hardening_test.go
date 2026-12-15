package server

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/kryptokrates/nektar-core/bstack"
	"github.com/kryptokrates/nektar-core/chain"
	"github.com/kryptokrates/nektar-core/discovery"
	"github.com/kryptokrates/nektar-core/hub"
	"github.com/kryptokrates/nektar/internal/memory"
	"github.com/kryptokrates/nektar-core/store"
)

func newServerHardeningFixture(t *testing.T) (*App, *store.DB) {
	t.Helper()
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
	mem, err := memory.New(db, port, bstack.NewGroupRegistry(), bstack.NewMemoryObjectStore(), memory.Config{})
	if err != nil {
		t.Fatal(err)
	}
	disc := discovery.New(mem.Base(), nil, nil)
	hubNode, err := hub.NewNode(hub.Config{Network: "memory", DBPath: ":memory:"})
	if err != nil && !errors.Is(err, hub.ErrHubRequiresUnix) {
		t.Fatal(err)
	}
	if hubNode != nil {
		t.Cleanup(func() { _ = hubNode.Close() })
	}

	app, err := NewApp(mem, Config{
		ToolPrices: map[string]uint64{"adjudicate": 100, "recall": 100},
		Hub:        hubNode,
		Discovery:  disc,
	})
	if err != nil {
		t.Fatal(err)
	}
	return app, db
}

// TestAutomationKillSwitchEndpoint verifies POST /v1/automation/kill toggles SpendGuard and reflects in GET /state.
func TestAutomationKillSwitchEndpoint(t *testing.T) {
	app, _ := newServerHardeningFixture(t)
	defer app.Close()
	ts := httptest.NewServer(app.Handler())
	defer ts.Close()

	// Engage kill switch via POST /v1/automation/kill.
	resp, err := http.Post(ts.URL+"/v1/automation/kill", "application/json", bytes.NewReader([]byte(`{"enabled":true}`)))
	if err != nil || resp.StatusCode != http.StatusOK {
		t.Fatalf("POST /v1/automation/kill failed: err=%v resp=%+v", err, resp)
	}
	resp.Body.Close()

	stResp, err := http.Get(ts.URL + "/state")
	if err != nil || stResp.StatusCode != http.StatusOK {
		t.Fatalf("GET /state failed: err=%v resp=%+v", err, stResp)
	}
	var st map[string]any
	_ = json.NewDecoder(stResp.Body).Decode(&st)
	stResp.Body.Close()
	aut, _ := st["autonomy"].(map[string]any)
	if aut["killSwitch"] != true {
		t.Fatalf("expected autonomy.killSwitch=true after kill toggle, got %+v", aut)
	}
}

// TestCrossInterfacePaymentReplayRejected covers F4:
// A payment txid / UTXO outpoint claimed via HTTP 402 paywall is atomically rejected on replay or conflicting outpoint!
func TestCrossInterfacePaymentReplayRejected(t *testing.T) {
	app, db := newServerHardeningFixture(t)
	ts := httptest.NewServer(app.Handler())
	defer ts.Close()

	// Pre-claim txid via shared SQLite ClaimPaymentAtomic (simulating /v1/market/purchase).
	if err := db.ClaimPaymentAtomic("tx-shared-1", []string{"utxo-a:0"}); err != nil {
		t.Fatal(err)
	}

	// Replaying the same txid OR a different txid spending utxo-a:0 on 402-gated /v1/recall MUST return 409 Conflict!
	for _, hdr := range []string{
		`{"txid":"tx-shared-1","amountSats":100,"inputs":["utxo-a:0"]}`,
		`{"txid":"tx-double-spend","amountSats":100,"inputs":["utxo-a:0"]}`,
	} {
		req, _ := http.NewRequest(http.MethodPost, ts.URL+"/v1/tools/adjudicate", bytes.NewReader([]byte(`{"shard":"ops","queryAtom":"ok(\"a\")"}`)))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-BSV-Payment", hdr)
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode != http.StatusConflict {
			t.Fatalf("expected HTTP 409 on cross-interface replay/double-spend (%s), got %d", hdr, resp.StatusCode)
		}
	}
}

// TestFaucetIgnoresSpoofedXForwardedForByDefault covers F15.
func TestFaucetIgnoresSpoofedXForwardedForByDefault(t *testing.T) {
	app, _ := newServerHardeningFixture(t)
	t.Setenv("NEKTAR_TRUST_PROXY", "")

	// 5 requests from same RemoteAddr with DIFFERENT spoofed X-Forwarded-For headers must hit the 5/hr rate limit on the 6th!
	for i := range 5 {
		req := httptest.NewRequest(http.MethodPost, "/v1/faucet", nil)
		req.RemoteAddr = "198.51.100.10:5555"
		req.Header.Set("X-Forwarded-For", "203.0.113."+string(rune('1'+i)))
		if !app.allowFaucetIP(req) {
			t.Fatalf("expected request %d allowed", i+1)
		}
	}
	req6 := httptest.NewRequest(http.MethodPost, "/v1/faucet", nil)
	req6.RemoteAddr = "198.51.100.10:5555"
	req6.Header.Set("X-Forwarded-For", "203.0.113.99")
	if app.allowFaucetIP(req6) {
		t.Fatal("expected 6th faucet request from same RemoteAddr to be rate-limited despite spoofed X-Forwarded-For")
	}
}

// TestKillSwitchPersistsAcrossRestart covers F16: SpendGuard kill switch + SQLite KV "kill_switch" survives restart.
func TestKillSwitchPersistsAcrossRestart(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	dbPath := dir + "/ks.sqlite"

	db1, err := store.Open(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	port1, err := chain.Open(ctx, chain.Config{Network: "memory", DataDir: dir})
	if err != nil {
		t.Fatal(err)
	}
	mem1, err := memory.New(db1, port1, bstack.NewGroupRegistry(), bstack.NewMemoryObjectStore(), memory.Config{})
	if err != nil {
		t.Fatal(err)
	}
	app1, err := NewApp(mem1, Config{})
	if err != nil {
		t.Fatal(err)
	}
	setKillSwitchState(mem1, true)
	if !killSwitchActive(mem1) || !port1.SpendGuard().KillSwitchActive() {
		t.Fatal("expected kill switch to be engaged on SpendGuard")
	}
	app1.Close()
	_ = port1.Close()
	_ = db1.Close()

	db2, err := store.Open(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer db2.Close()
	port2, err := chain.Open(ctx, chain.Config{Network: "memory", DataDir: dir})
	if err != nil {
		t.Fatal(err)
	}
	defer port2.Close()
	mem2, err := memory.New(db2, port2, bstack.NewGroupRegistry(), bstack.NewMemoryObjectStore(), memory.Config{})
	if err != nil {
		t.Fatal(err)
	}
	app2, err := NewApp(mem2, Config{})
	if err != nil {
		t.Fatal(err)
	}
	defer app2.Close()
	if !killSwitchActive(mem2) || !port2.SpendGuard().KillSwitchActive() {
		t.Fatal("expected persisted kill_switch KV to re-engage SpendGuard after restart")
	}
}
