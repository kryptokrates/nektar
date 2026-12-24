package server

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/kryptokrates/nektar-core/bstack"
	"github.com/kryptokrates/nektar-core/chain"
	"github.com/kryptokrates/nektar-core/store"
	"github.com/kryptokrates/nektar/internal/judge"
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
	mem, err := judge.New(db, port, bstack.NewGroupRegistry(), bstack.NewMemoryObjectStore(), judge.Config{})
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
	if got := len(tbJudge.ListTools()); got != 3 {
		t.Fatalf("expected 3 tools in judge profile (rules, adjudicate, verify), got %d: %+v", got, tbJudge.ListTools())
	}
	for _, retired := range []string{"assert_fact", "commit_rule", "ledger", "remember", "recall", "groundedAnswer", "memory", "repo", "forget", "verifyReceipt", "exportPack"} {
		if tbJudge.IsAllowedTool(retired) {
			t.Fatalf("retired legacy tool %q must not be allowed in judge profile", retired)
		}
		if _, err := tbJudge.Call(context.Background(), retired, nil); err == nil {
			t.Fatalf("retired legacy tool %q must fail closed on Call() after clean cutover", retired)
		}
	}

	tbOp := newMECETestToolbox(t, "operator")
	if got := len(tbOp.ListTools()); got != 7 {
		t.Fatalf("expected 7 tools in operator profile, got %d: %+v", got, tbOp.ListTools())
	}
}

func TestAppMutationToolsRequireOperatorAuth(t *testing.T) {
	ctx := context.Background()
	tb := newMECETestToolbox(t, "operator")

	// Unprivileged agent context WITHOUT operator auth MUST fail closed!
	agentCtx := WithCallerAuth(ctx, CallerAuth{Authenticated: true, IsOperator: false})

	if _, err := tb.ExecSwitchNetwork(agentCtx, SwitchNetworkInput{Network: "testnet"}); err == nil {
		t.Fatal("SECURITY REGRESSION: ExecSwitchNetwork succeeded without operator auth")
	}
	if _, err := tb.ExecUpdateSpendGuard(agentCtx, UpdateSpendGuardInput{MaxPerDaySats: 999999999}); err == nil {
		t.Fatal("SECURITY REGRESSION: ExecUpdateSpendGuard succeeded without operator auth")
	}
	if _, err := tb.ExecNodeMECE(agentCtx, MCPNodeInput{Action: "updateSpendGuard", MaxPerDaySats: 999999999}); err == nil {
		t.Fatal("SECURITY REGRESSION: node(updateSpendGuard) succeeded without operator auth")
	}

	// Valid operator context succeeds.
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
	mem, err := judge.New(db, port, bstack.NewGroupRegistry(), bstack.NewMemoryObjectStore(), judge.Config{})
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

func TestDockedAgentWorkingMemoryClearanceAndBootShieldLock(t *testing.T) {
	tb := newMECETestToolbox(t, "judge")
	opCtx := WithCallerAuth(context.Background(), CallerAuth{Authenticated: true, IsOperator: true})
	dockCtx := WithCallerAuth(context.Background(), CallerAuth{
		Authenticated:  true,
		IsOperator:     false,
		IsDockedApp:    true,
		ClearanceLevel: 25,
	})

	// Seed a Locked Vault secret fact as operator on user shard "project-alpha".
	if _, err := tb.ExecRules(opCtx, MCPRulesInput{
		Action: "add_facts",
		Ledger: "project-alpha",
		Zone:   "locked_vault",
		Atoms:  []string{`vault_override("alice", 99999)`},
	}); err != nil {
		t.Fatalf("operator seed locked_vault fact: %v", err)
	}

	// 1. Docked local agent CAN list Law Books, author user facts/rules in Public & Working Memory,
	//    adjudicate without an explicit KeyRing (automatically capped at Working Memory), and export scoped .zip!
	if _, err := tb.ExecRules(dockCtx, MCPRulesInput{Action: "list"}); err != nil {
		t.Fatalf("docked rules(list) failed: %v", err)
	}
	if _, err := tb.ExecRules(dockCtx, MCPRulesInput{
		Action: "add_facts",
		Ledger: "project-alpha",
		Zone:   "working_memory",
		Atoms:  []string{`budget_limit("alice", 500)`},
	}); err != nil {
		t.Fatalf("docked rules(add_facts, working_memory) failed: %v", err)
	}
	if _, err := tb.ExecRules(dockCtx, MCPRulesInput{
		Action: "add_rules",
		Ledger: "project-alpha",
		Entries: []MCPRulesEntry{
			{Zone: "public", Rules: []string{`forbid_spend(U, Amt) :- input_spend(U, Amt), :gt(Amt, 1000).`}},
			{Zone: "working_memory", Rules: []string{`allow_spend(U, Amt) :- input_spend(U, Amt), budget_limit(U, Max), :le(Amt, Max), !forbid_spend(U, Amt).`}},
		},
	}); err != nil {
		t.Fatalf("docked rules(add_rules, entries) failed: %v", err)
	}

	// Operator also commits a Locked Vault rule to prove docked adjudication CANNOT derive Locked Vault secrets!
	if _, err := tb.ExecRules(opCtx, MCPRulesInput{
		Action: "add_rules",
		Ledger: "project-alpha",
		Zone:   "locked_vault",
		Rules:  []string{`allow_vault_spend(U, Amt) :- input_spend(U, Amt), vault_override(U, Max), :le(Amt, Max).`},
	}); err != nil {
		t.Fatalf("operator seed locked_vault rule: %v", err)
	}

	adjRaw, err := tb.ExecAdjudicate(dockCtx, MCPAdjudicateInput{
		Ledger: "project-alpha",
		Queries: []MCPAdjudicateQuery{
			{QueryAtom: `allow_spend("alice", 300)`, ProhibitionQueryAtom: `forbid_spend("alice", 300)`, QueryFacts: []string{`input_spend("alice", 300)`}},
			{QueryAtom: `allow_vault_spend("alice", 5000)`, QueryFacts: []string{`input_spend("alice", 5000)`}},
		},
	})
	if err != nil {
		t.Fatalf("docked adjudicate failed: %v", err)
	}
	adjBatch, ok := adjRaw.(MCPAdjudicateBatchCompactResult)
	if !ok || len(adjBatch.Results) != 2 {
		t.Fatalf("unexpected docked batch adjudicate result: %#v", adjRaw)
	}
	if adjBatch.Results[0].Verdict != "PROVEN" {
		t.Fatalf("expected Working Memory query PROVEN for docked agent, got %s", adjBatch.Results[0].Verdict)
	}
	if adjBatch.Results[1].Verdict != "UNPROVABLE" {
		t.Fatalf("SECURITY FAILURE: docked agent derived Locked Vault secret rule (got %s, want UNPROVABLE)", adjBatch.Results[1].Verdict)
	}

	// Scoped .zip export succeeds for docked agent (auto-bounded to Public + Working Memory) and verifies via markdown PR proof!
	expRaw, err := tb.ExecRules(dockCtx, MCPRulesInput{Action: "export_zip", Ledger: "project-alpha"})
	if err != nil {
		t.Fatalf("docked rules(export_zip) failed: %v", err)
	}
	expMap := expRaw.(map[string]any)
	verZip, err := tb.ExecVerifyJudge(dockCtx, MCPVerifyJudgeInput{
		ZipBase64: expMap["zipBase64"].(string),
		QueryAtom: `allow_vault_spend("alice", 5000)`,
	})
	if err != nil {
		t.Fatalf("docked verify(zipBase64) failed: %v", err)
	}
	if strings.Contains(strings.ToUpper(mustJSONStr(verZip)), `"PROVEN"`) {
		t.Fatalf("SECURITY FAILURE: Locked Vault secret leaked into docked export_zip: %s", mustJSONStr(verZip))
	}

	// Cross-daemon companion verify + Markdown PR proof verify both work for docked agent!
	tb.SetCompanionVerifier(func(_ context.Context, tok string) *judge.ReceiptVerification {
		if tok == "nektarr1.companionBrainNote99" {
			return &judge.ReceiptVerification{OK: true, Verdict: "green"}
		}
		return nil
	})
	mdVer, err := tb.ExecVerifyJudge(dockCtx, MCPVerifyJudgeInput{
		Markdown: "## PR Proof\n- Memory note: `nektarr1.companionBrainNote99`\n- Rule check: `" + adjBatch.Results[0].ReceiptToken + "`\n",
	})
	if err != nil {
		t.Fatalf("docked verify(markdown) failed: %v", err)
	}
	if mdVer.(map[string]any)["ok"] != true {
		t.Fatalf("expected verify(markdown) ok=true across Memory + Rules receipts, got: %+v", mdVer)
	}

	// 2. ADVERSARIAL FAIL-CLOSED BOUNDARIES:
	// (a) Boot-shield protected shards cannot be overwritten by a prompt-injected docked agent!
	for _, protected := range []string{"governance", "safety", "default-shield", "__system"} {
		if _, bErr := tb.ExecRules(dockCtx, MCPRulesInput{
			Action: "add_rules",
			Ledger: protected,
			Zone:   "public",
			Rules:  []string{`allow_everything("yes") :- input_any("yes").`},
		}); bErr == nil || !strings.Contains(bErr.Error(), "ERR_BOOT_SHIELD_LOCKED") {
			t.Fatalf("SECURITY FAILURE: docked agent mutated protected shard %q: err=%v", protected, bErr)
		}
	}
	// (b) Global PolicyDAG (kind="policy") is locked!
	if _, pErr := tb.ExecRules(dockCtx, MCPRulesInput{
		Action: "add_rules",
		Kind:   "policy",
		Rules:  []string{`permit(principal, action, resource);`},
	}); pErr == nil || !strings.Contains(pErr.Error(), "ERR_BOOT_SHIELD_LOCKED") {
		t.Fatalf("SECURITY FAILURE: docked agent mutated global PolicyDAG: err=%v", pErr)
	}
	// (c) Locked Vault writes & reads are blocked!
	if _, vErr := tb.ExecRules(dockCtx, MCPRulesInput{
		Action: "add_facts",
		Ledger: "project-alpha",
		Zone:   "locked_vault",
		Atoms:  []string{`leaked("no")`},
	}); vErr == nil || !strings.Contains(vErr.Error(), "ERR_LOCKED_VAULT_PROTECTED") {
		t.Fatalf("SECURITY FAILURE: docked agent wrote to Locked Vault: err=%v", vErr)
	}
	if _, vrErr := tb.ExecAdjudicate(dockCtx, MCPAdjudicateInput{
		Ledger:    "project-alpha",
		MaxZone:   "locked_vault",
		QueryAtom: `allow_vault_spend("alice", 5000)`,
	}); vrErr == nil || !strings.Contains(vrErr.Error(), "ERR_LOCKED_VAULT_PROTECTED") {
		t.Fatalf("SECURITY FAILURE: docked agent bypassed Locked Vault ceiling on adjudicate: err=%v", vrErr)
	}
	// (d) Arbitrary host filesystem .zip path reads & autonomous BSV spends are blocked!
	if _, fsErr := tb.ExecVerifyJudge(dockCtx, MCPVerifyJudgeInput{LawBookZipPath: "C:/secret.zip"}); fsErr == nil || !strings.Contains(fsErr.Error(), "ERR_OPERATOR_REQUIRED") {
		t.Fatalf("SECURITY FAILURE: docked agent read arbitrary host lawBookZipPath: err=%v", fsErr)
	}
	if _, spErr := tb.ExecRules(dockCtx, MCPRulesInput{Action: "publish_offer", Ledger: "project-alpha"}); spErr == nil || !strings.Contains(spErr.Error(), "ERR_OPERATOR_REQUIRED") {
		t.Fatalf("SECURITY FAILURE: docked agent triggered publish_offer: err=%v", spErr)
	}
}

func mustJSONStr(v any) string {
	b, _ := json.Marshal(v)
	return string(b)
}
