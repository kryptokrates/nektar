package judge_test

import (
	"context"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/kryptokrates/nektar-core/bstack"
	"github.com/kryptokrates/nektar-core/chain"
	"github.com/kryptokrates/nektar-core/store"
	"github.com/kryptokrates/nektar/internal/judge"
	"github.com/kryptokrates/nektar/internal/policy"
)

// TestPureFragmentReplayMatchesState verifies AC1: wiping derived KV caches
// (mangle_policy_dag_v1, mangle_rules_v1, judge:issuer_transparency_head:v1)
// and reopening judge.Service reproduces byte-identical PolicyRoot, Rules, and
// IssuerTransparencyHead purely from immutable fragment & transition chains.
func TestPureFragmentReplayMatchesState(t *testing.T) {
	ctx := context.Background()
	dbPath := filepath.Join(t.TempDir(), "judge.sqlite")
	chainDir := t.TempDir()

	db, err := store.Open(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	port, err := chain.Open(ctx, chain.Config{Network: "memory", DataDir: chainDir})
	if err != nil {
		_ = db.Close()
		t.Fatal(err)
	}
	svc, err := judge.New(db, port, bstack.NewGroupRegistry(), bstack.NewMemoryObjectStore(), judge.Config{})
	if err != nil {
		_ = port.Close()
		_ = db.Close()
		t.Fatal(err)
	}
	closedFirst := false
	defer func() {
		if !closedFirst {
			svc.Close()
			_ = port.Close()
			_ = db.Close()
		}
	}()

	dagRules := append([]string{
		`forbid("quarantined", A, R) :- requested_action("quarantined", A, R).`,
	}, policy.DefaultPolicyDAGRules...)
	if _, err := svc.SetPolicyDAG(dagRules); err != nil {
		t.Fatalf("SetPolicyDAG: %v", err)
	}
	if err := svc.AddRules(
		`reachable(X, Y) :- edge(X, Y).`,
	); err != nil {
		t.Fatalf("AddRules: %v", err)
	}
	if _, err := svc.AssertFact(ctx, judge.AssertFactInput{
		Shard: "replay-space",
		Tier:  0,
		Atoms: []string{`edge("a", "b")`},
	}); err != nil {
		t.Fatalf("AssertFact: %v", err)
	}
	if _, err := svc.Adjudicate(ctx, judge.AdjudicateInput{
		Shard:     "replay-space",
		QueryAtom: `reachable("a", "b")`,
	}); err != nil {
		t.Fatalf("Adjudicate: %v", err)
	}

	wantPolicyRoot := svc.PolicyDAG().RootHex()
	wantRules := svc.CommittedRules()
	wantHead := svc.GetIssuerTransparencyHead()
	if wantPolicyRoot == "" || len(wantRules) == 0 || wantHead.Seq == 0 {
		t.Fatalf("expected non-empty state before wipe: root=%q rules=%d head=%+v", wantPolicyRoot, len(wantRules), wantHead)
	}

	// Wipe disposable KV caches while leaving fragment + transition chains untouched.
	for _, k := range []string{"mangle_policy_dag_v1", "mangle_rules_v1", "judge:issuer_transparency_head:v1"} {
		if err := db.DeleteKV(k); err != nil {
			t.Fatalf("DeleteKV(%s): %v", k, err)
		}
	}
	closedFirst = true
	svc.Close()
	_ = port.Close()
	_ = db.Close()

	// Reopen and verify deterministic chain replay restores identical state.
	db2, err := store.Open(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db2.Close() }()
	port2, err := chain.Open(ctx, chain.Config{Network: "memory", DataDir: chainDir})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = port2.Close() }()
	svc2, err := judge.New(db2, port2, bstack.NewGroupRegistry(), bstack.NewMemoryObjectStore(), judge.Config{})
	if err != nil {
		t.Fatal(err)
	}
	defer svc2.Close()

	if got := svc2.PolicyDAG().RootHex(); got != wantPolicyRoot {
		t.Fatalf("PolicyRoot mismatch after KV wipe: got %q, want %q", got, wantPolicyRoot)
	}
	if got := svc2.CommittedRules(); !reflect.DeepEqual(got, wantRules) {
		t.Fatalf("CommittedRules mismatch after KV wipe: got %+v, want %+v", got, wantRules)
	}
	if got := svc2.GetIssuerTransparencyHead(); got.Seq != wantHead.Seq || got.LogRoot != wantHead.LogRoot {
		t.Fatalf("IssuerTransparencyHead mismatch after KV wipe: got %+v, want %+v", got, wantHead)
	}
}
