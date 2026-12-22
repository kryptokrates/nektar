package automaton

import (
	"context"
	"strings"
	"testing"

	"github.com/kryptokrates/nektar-core/bstack"
	"github.com/kryptokrates/nektar-core/chain"
	"github.com/kryptokrates/nektar-core/core"
	"github.com/kryptokrates/nektar-core/memengine"
	"github.com/kryptokrates/nektar-core/store"
)

func newTestAutomatonMgr(t *testing.T) (*Manager, *chain.Port) {
	t.Helper()
	ctx := context.Background()
	db, err := store.Open(":memory:")
	if err != nil {
		t.Fatalf("store.Open: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	port, err := chain.Open(ctx, chain.Config{Network: "memory"})
	if err != nil {
		t.Fatalf("chain.Open: %v", err)
	}
	t.Cleanup(func() { _ = port.Close() })
	eng, err := memengine.New(db, port, bstack.NewGroupRegistry(), bstack.NewMemoryObjectStore(), memengine.Config{})
	if err != nil {
		t.Fatalf("memengine.New: %v", err)
	}
	t.Cleanup(func() { _ = eng.Close() })
	return New(eng), port
}

func TestAutomatonDeployDuplicateAndStepGuards(t *testing.T) {
	ctx := context.Background()
	mgr, _ := newTestAutomatonMgr(t)

	in := DeployInput{
		ID:           "dfa-1",
		Shard:        "finance",
		InitialState: "INIT",
		FinalStates:  []string{"DONE"},
		Rules:        []RuleSpec{{FromState: "INIT", Symbol: "PROVEN:can_pay", ToState: "DONE"}},
		LocalOnly:    true,
	}
	rec, err := mgr.Deploy(ctx, in)
	if err != nil {
		t.Fatalf("Deploy: %v", err)
	}
	if rec.CurrentLabel != "INIT" || rec.StepCount != 0 {
		t.Fatalf("unexpected initial state: %+v", rec)
	}
	// Duplicate ID must be rejected (R-05).
	if _, err := mgr.Deploy(ctx, in); err == nil || !strings.Contains(err.Error(), "already exists") {
		t.Fatalf("expected duplicate ID error, got: %v", err)
	}
	// Cross-shard transition must be rejected.
	_, err = mgr.StepWithVerdict(ctx, StepInput{
		ID:     "dfa-1",
		Symbol: "PROVEN:can_pay",
		Transition: core.AdjudicationTransition{
			ID:        "tr-cross",
			Shard:     "other-shard",
			QueryAtom: `can_pay("a")`,
			Verdict:   core.VerdictProven,
		},
	})
	if err == nil || !strings.Contains(err.Error(), "shard") {
		t.Fatalf("expected cross-shard rejection, got: %v", err)
	}
	// Non-matching verdict prefix must be rejected.
	_, err = mgr.StepWithVerdict(ctx, StepInput{
		ID:     "dfa-1",
		Symbol: "DENIED:can_pay",
		Transition: core.AdjudicationTransition{
			ID:        "tr-bad-verdict",
			Shard:     "finance",
			QueryAtom: `can_pay("a")`,
			Verdict:   core.VerdictProven,
		},
	})
	if err == nil {
		t.Fatalf("expected verdict prefix/signature rejection")
	}
}
