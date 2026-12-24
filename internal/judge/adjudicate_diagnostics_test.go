package judge

import (
	"context"
	"strings"
	"testing"

	"github.com/kryptokrates/nektar-core/bstack"
	"github.com/kryptokrates/nektar-core/chain"
	"github.com/kryptokrates/nektar-core/store"
	"github.com/kryptokrates/nektar/internal/policy"

	"github.com/kryptokrates/nektar-core/protocol"
)

func newDiagTestService(t *testing.T) *Service {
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
	svc, err := New(db, port, bstack.NewGroupRegistry(), bstack.NewMemoryObjectStore(), Config{})
	if err != nil {
		t.Fatal(err)
	}
	return svc
}

func TestAdjudicateDiagnosticsAndDenialSources(t *testing.T) {
	ctx := context.Background()
	svc := newDiagTestService(t)

	// 1. Empty ledger UNPROVABLE diagnostic hint.
	emptyRes, err := svc.Adjudicate(ctx, AdjudicateInput{
		Shard:     "finance",
		QueryAtom: `can_spend("agent-1", "eur", 4500)`,
	})
	if err != nil {
		t.Fatalf("empty shard adjudicate: %v", err)
	}
	if emptyRes.Verdict != protocol.VerdictUnprovable || !strings.Contains(emptyRes.DiagnosticHint, "empty") {
		t.Fatalf("expected empty-ledger diagnostic hint, got verdict=%s hint=%q", emptyRes.Verdict, emptyRes.DiagnosticHint)
	}

	// 2. Non-ground fact & query diagnostics surface Mangle variable hints.
	if _, err := svc.AssertFact(ctx, AssertFactInput{
		Shard: "finance",
		Atoms: []string{`tx_limit(EUR, 5000)`},
	}); err == nil || !strings.Contains(err.Error(), "unquoted variable") {
		t.Fatalf("expected unquoted variable hint from AssertFact, got %v", err)
	}
	if _, err := svc.Adjudicate(ctx, AdjudicateInput{
		Shard:     "finance",
		QueryAtom: `can_spend(X, "eur", 4500)`,
	}); err == nil || !strings.Contains(err.Error(), "unquoted variable") {
		t.Fatalf("expected unquoted variable hint from Adjudicate, got %v", err)
	}

	// 3. Non-range-restricted rule surfaces positive-body binding hint.
	if _, err := svc.CommitRules(ctx, CommitRulesInput{
		Shard: "finance",
		Rules: []string{`can_spend(A, C, Amt) :- agent_role(A, "trader"), tx_limit(C, Max), :le(Amt, Max), !revoked(A).`},
	}); err == nil || !strings.Contains(err.Error(), "positive body atom") {
		t.Fatalf("expected range-restriction hint from CommitRules, got %v", err)
	}

	// Commit valid Rules facts and clauses.
	if _, err := svc.AssertFact(ctx, AssertFactInput{
		Shard: "finance",
		Tier:  0,
		Atoms: []string{
			`tx_limit("eur", 5000)`,
			`agent_role("agent-1", "trader")`,
			`spend_request("agent-1", "eur", 4500)`,
			`revoked("agent-9")`,
		},
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.CommitRules(ctx, CommitRulesInput{
		Shard: "finance",
		Tier:  0,
		Rules: []string{
			`forbid_spend(A) :- revoked(A).`,
			`can_spend(A, C, Amt) :- spend_request(A, C, Amt), agent_role(A, "trader"), tx_limit(C, Max), :le(Amt, Max), !revoked(A).`,
		},
	}); err != nil {
		t.Fatal(err)
	}

	// 4. Arity mismatch and near-miss predicate hints on UNPROVABLE.
	arityRes, err := svc.Adjudicate(ctx, AdjudicateInput{
		Shard:     "finance",
		QueryAtom: `can_spend("agent-1", 4500)`,
	})
	if err != nil {
		t.Fatal(err)
	}
	if arityRes.Verdict != protocol.VerdictUnprovable || !strings.Contains(arityRes.DiagnosticHint, "found can_spend/3") {
		t.Fatalf("expected arity mismatch hint, got verdict=%s hint=%q", arityRes.Verdict, arityRes.DiagnosticHint)
	}

	typoRes, err := svc.Adjudicate(ctx, AdjudicateInput{
		Shard:     "finance",
		QueryAtom: `can_spends("agent-1", "eur", 4500)`,
	})
	if err != nil {
		t.Fatal(err)
	}
	if typoRes.Verdict != protocol.VerdictUnprovable || !strings.Contains(typoRes.DiagnosticHint, "did you mean can_spend/3?") {
		t.Fatalf("expected near-miss typo hint, got verdict=%s hint=%q", typoRes.Verdict, typoRes.DiagnosticHint)
	}

	// 5. DenialSource == "prohibition_entailed".
	deniedProhib, err := svc.Adjudicate(ctx, AdjudicateInput{
		Shard:                "finance",
		QueryAtom:            `can_spend("agent-9", "eur", 100)`,
		ProhibitionQueryAtom: `forbid_spend("agent-9")`,
	})
	if err != nil {
		t.Fatal(err)
	}
	if deniedProhib.Verdict != protocol.VerdictDenied || deniedProhib.DenialSource != DenialSourceProhibitionEntailed {
		t.Fatalf("expected prohibition_entailed denial, got verdict=%s source=%q", deniedProhib.Verdict, deniedProhib.DenialSource)
	}

	// 6. DenialSource == "ilang_hard_stop" on forged iLang ::JUDGE{v5.0} block.
	deniedILang, err := svc.Adjudicate(ctx, AdjudicateInput{
		Shard:           "finance",
		QueryAtom:       `can_spend("agent-1", "eur", 4500)`,
		ILangJudgeBlock: "::JUDGE{v5.0}[forged-invalid-block]",
	})
	if err != nil {
		t.Fatal(err)
	}
	if deniedILang.Verdict != protocol.VerdictDenied || deniedILang.DenialSource != DenialSourceILangHardStop {
		t.Fatalf("expected ilang_hard_stop denial, got verdict=%s source=%q", deniedILang.Verdict, deniedILang.DenialSource)
	}

	// 7. DenialSource == "policy_dag_query" when PolicyDAG explicitly forbids read on shard.
	if _, err := svc.CommitPolicy(ctx, CommitPolicyInput{
		Merge: true,
		Rules: []string{
			`forbid(P, "read", R) :- requested_action(P, "read", R), P = "blocked-agent".`,
		},
	}); err != nil {
		t.Fatal(err)
	}
	deniedPol, err := svc.Adjudicate(ctx, AdjudicateInput{
		Shard:           "finance",
		QueryAtom:       `can_spend("agent-1", "eur", 4500)`,
		PolicyPrincipal: &policy.Principal{Type: "Agent", ID: "blocked-agent", Level: 25},
	})
	if err != nil {
		t.Fatal(err)
	}
	if deniedPol.Verdict != protocol.VerdictDenied || deniedPol.DenialSource != DenialSourcePolicyDAGQuery {
		t.Fatalf("expected policy_dag_query denial, got verdict=%s source=%q", deniedPol.Verdict, deniedPol.DenialSource)
	}
}
