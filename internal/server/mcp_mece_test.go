package server

import (
	"bytes"
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/kryptokrates/nektar-core/bstack"
	"github.com/kryptokrates/nektar-core/chain"
	"github.com/kryptokrates/nektar-core/store"
	"github.com/kryptokrates/nektar/internal/memory"
)

func newMECETestToolbox(t *testing.T, profile string) *Toolbox {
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
	return NewToolbox(mem, nil, nil, profile)
}

func TestMCPProfilesSurfaceParity(t *testing.T) {
	tbRO := newMECETestToolbox(t, "strict-readonly")
	if got := len(tbRO.ListTools()); got != 3 {
		t.Fatalf("expected 3 tools in strict-readonly profile, got %d: %+v", got, tbRO.ListTools())
	}

	tbJudge := newMECETestToolbox(t, "judge")
	if got := len(tbJudge.ListTools()); got != 5 {
		t.Fatalf("expected 5 tools in judge profile, got %d: %+v", got, tbJudge.ListTools())
	}
	for _, retired := range []string{"remember", "recall", "groundedAnswer", "memory", "repo", "forget", "verifyReceipt", "exportPack"} {
		if tbJudge.IsAllowedTool(retired) {
			t.Fatalf("retired legacy tool %q must not be allowed in judge profile", retired)
		}
	}

	tbOp := newMECETestToolbox(t, "operator")
	if got := len(tbOp.ListTools()); got != 9 {
		t.Fatalf("expected 9 tools in operator profile, got %d: %+v", got, tbOp.ListTools())
	}
}

func TestAppMutationToolsRequireOperatorOrUICapToken(t *testing.T) {
	ctx := context.Background()
	tb := newMECETestToolbox(t, "operator")

	// Unprivileged agent context WITHOUT operator auth or UICapToken MUST fail closed!
	agentCtx := WithCallerAuth(ctx, CallerAuth{Authenticated: true, IsOperator: false})

	if _, err := tb.ExecSwitchNetwork(agentCtx, SwitchNetworkInput{Network: "testnet"}); err == nil {
		t.Fatal("SECURITY REGRESSION: ExecSwitchNetwork succeeded without operator auth or UICapToken")
	}
	if _, err := tb.ExecUpdateSpendGuard(agentCtx, UpdateSpendGuardInput{MaxPerDaySats: 999999999}); err == nil {
		t.Fatal("SECURITY REGRESSION: ExecUpdateSpendGuard succeeded without operator auth or UICapToken")
	}
	if _, err := tb.ExecNodeMECE(agentCtx, MCPNodeInput{Action: "updateSpendGuard", MaxPerDaySats: 999999999}); err == nil {
		t.Fatal("SECURITY REGRESSION: node(updateSpendGuard) succeeded without operator auth or UICapToken")
	}

	// Valid UI capability token succeeds.
	capTok := tb.MintUIApprovalCapabilityToken()
	if _, err := tb.ExecUpdateSpendGuard(agentCtx, UpdateSpendGuardInput{
		MaxPerDaySats:   5000,
		MaxFeePerTxSats: 500,
		UICapToken:      capTok,
	}); err != nil {
		t.Fatalf("expected ExecUpdateSpendGuard with valid UICapToken to succeed, got: %v", err)
	}

	// Valid operator context succeeds without UICapToken.
	opCtx := WithCallerAuth(ctx, CallerAuth{Authenticated: true, IsOperator: true})
	if _, err := tb.ExecUpdateSpendGuard(opCtx, UpdateSpendGuardInput{
		MaxPerDaySats:   6000,
		MaxFeePerTxSats: 600,
	}); err != nil {
		t.Fatalf("expected ExecUpdateSpendGuard with operator auth to succeed, got: %v", err)
	}
}

func TestSecurityCSRFAndLargeLawBookGuards(t *testing.T) {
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
	mem, err := memory.New(db, port, bstack.NewGroupRegistry(), bstack.NewMemoryObjectStore(), memory.Config{})
	if err != nil {
		t.Fatal(err)
	}
	app, err := NewApp(mem, Config{})
	if err != nil {
		t.Fatal(err)
	}
	defer app.Close()
	h := app.Handler()

	// 1. Default-on JSON CSRF check rejects text/plain across /v1/* mutation endpoints.
	for _, p := range []string{"/v1/lawbook/demo/facts", "/v1/network/switch", "/v1/adjudicate"} {
		req := httptest.NewRequest(http.MethodPost, p, strings.NewReader(`{}`))
		req.Header.Set("Content-Type", "text/plain")
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusUnsupportedMediaType {
			t.Fatalf("expected 415 on text/plain POST %s, got %d", p, rec.Code)
		}
	}

	// 2. Large >8 MiB binary Law Book upload MUST NOT be rejected with 413/415 on /v1/verify/lawbook.
	bigPayload := bytes.Repeat([]byte("a"), 9<<20)
	reqBig := httptest.NewRequest(http.MethodPost, "/v1/verify/lawbook", bytes.NewReader(bigPayload))
	reqBig.Header.Set("Content-Type", "application/zip")
	recBig := httptest.NewRecorder()
	h.ServeHTTP(recBig, reqBig)
	if recBig.Code == http.StatusRequestEntityTooLarge || recBig.Code == http.StatusUnsupportedMediaType {
		t.Fatalf("expected >8MiB zip verify to pass body/CSRF guards (not 413/415), got %d: %s", recBig.Code, recBig.Body.String())
	}
}

func TestLedgerListFiltersInternalShardsAndDefaultHubTargets(t *testing.T) {
	tb := newMECETestToolbox(t, "judge")
	opCtx := WithCallerAuth(context.Background(), CallerAuth{Authenticated: true, IsOperator: true})
	if _, err := tb.ExecAssertFact(opCtx, MCPAssertFactInput{
		Ledger: "urlaub",
		Tier:   25,
		Atoms:  []string{`max_budget("urlaub", 150)`},
	}); err != nil {
		t.Fatalf("assert_fact urlaub: %v", err)
	}

	raw, err := tb.ExecLedger(opCtx, MCPLedgerInput{Action: "list"})
	if err != nil {
		t.Fatalf("ledger action=list: %v", err)
	}
	res, ok := raw.(map[string]any)
	if !ok {
		t.Fatalf("unexpected ledger list result type %T", raw)
	}
	rulebooks, _ := res["rulebooks"].([]string)
	foundUrlaub := false
	for _, rb := range rulebooks {
		if strings.HasPrefix(rb, "__") {
			t.Fatalf("internal shard %q leaked into ledger(action=list): %v", rb, rulebooks)
		}
		if rb == "urlaub" {
			foundUrlaub = true
		}
	}
	if !foundUrlaub {
		t.Fatalf("expected 'urlaub' in ledger(action=list), got %v", rulebooks)
	}

	targets := tb.defaultHubTargets()
	if len(targets) == 0 {
		t.Fatalf("expected non-empty defaultHubTargets, got %v", targets)
	}
}
