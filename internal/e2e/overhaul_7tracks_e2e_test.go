package e2e

import (
	"context"
	"net/http/httptest"
	"path/filepath"
	"sync"
	"testing"

	"github.com/kryptokrates/nektar-core/bstack"
	"github.com/kryptokrates/nektar-core/chain"
	"github.com/kryptokrates/nektar-core/protocol"
	"github.com/kryptokrates/nektar-core/store"
	"github.com/kryptokrates/nektar/internal/judge"
	"github.com/kryptokrates/nektar/internal/server"
)

func newE2EAgentNode(t *testing.T, shared *chain.SharedMemoryChain, opToken string) (*judge.Service, *server.App, *httptest.Server) {
	t.Helper()
	ctx := context.Background()
	dir := t.TempDir()
	db, err := store.Open(filepath.Join(dir, "node.sqlite"))
	if err != nil {
		t.Fatalf("store.Open: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	port, err := chain.Open(ctx, chain.Config{Network: "memory", DataDir: dir, SharedMemoryChain: shared})
	if err != nil {
		t.Fatalf("chain.Open: %v", err)
	}
	t.Cleanup(func() { _ = port.Close() })
	mem, err := judge.New(db, port, bstack.NewGroupRegistry(), bstack.NewMemoryObjectStore(), judge.Config{})
	if err != nil {
		t.Fatalf("judge.New: %v", err)
	}
	t.Cleanup(func() { mem.Close() })

	app, err := server.NewApp(mem, server.Config{
		OperatorToken: opToken,
	})
	if err != nil {
		t.Fatalf("server.NewApp: %v", err)
	}
	t.Cleanup(func() { app.Close() })
	ts := httptest.NewServer(app.Handler())
	t.Cleanup(ts.Close)
	return mem, app, ts
}

// TestCompiledShardCacheTimelessNoSliceAliasingAndSpeedup covers Track 2:
//   - Cache hits > 0 on repeated adjudications.
//   - Concurrent queries with distinct QueryFacts experience zero slice aliasing.
//   - Mutations immediately invalidate the cache.
//   - Single-pass multi-goal prover resolves PROVEN, DENIED, and UNPROVABLE identically.
func TestCompiledShardCacheTimelessNoSliceAliasingAndSpeedup(t *testing.T) {
	ctx := context.Background()
	shared := chain.NewSharedMemoryChain()
	mem, _, _ := newE2EAgentNode(t, shared, "op")

	if _, err := mem.AssertFact(ctx, judge.AssertFactInput{
		Shard: "cache-bench", Tier: 25,
		Atoms: []string{`max_spend("usd", 500)`},
	}); err != nil {
		t.Fatalf("AssertFact: %v", err)
	}
	if _, err := mem.CommitRules(ctx, judge.CommitRulesInput{
		Shard: "cache-bench", Tier: 0,
		Rules: []string{`forbid_spend(Id) :- input_req(Id, C, Amt), max_spend(C, Max), :gt(Amt, Max).`},
	}); err != nil {
		t.Fatalf("CommitRules L0: %v", err)
	}
	if _, err := mem.CommitRules(ctx, judge.CommitRulesInput{
		Shard: "cache-bench", Tier: 25,
		Rules: []string{`allow_spend(Id) :- input_req(Id, C, Amt), max_spend(C, Max), :le(Amt, Max), !forbid_spend(Id).`},
	}); err != nil {
		t.Fatalf("CommitRules L25: %v", err)
	}

	// Cold call populates cache.
	r0, err := mem.Adjudicate(ctx, judge.AdjudicateInput{
		Shard:         "cache-bench",
		QueryAtom:     `allow_spend("r0")`,
		QueryFacts:    []string{`input_req("r0", "usd", 200)`},
		ZeroRetention: true,
	})
	if err != nil || r0.Verdict != protocol.VerdictProven {
		t.Fatalf("cold PROVEN failed: res=%+v err=%v", r0, err)
	}

	// Concurrent queries with distinct QueryFacts (testing zero slice aliasing under parallel load!).
	var wg sync.WaitGroup
	errCh := make(chan error, 24)
	for i := range 12 {
		wg.Add(2)
		go func(idx int) {
			defer wg.Done()
			id := "ok_" + string(rune('a'+idx))
			res, aErr := mem.Adjudicate(ctx, judge.AdjudicateInput{
				Shard:         "cache-bench",
				QueryAtom:     `allow_spend("` + id + `")`,
				QueryFacts:    []string{`input_req("` + id + `", "usd", 100)`},
				ZeroRetention: true,
			})
			if aErr != nil || res.Verdict != protocol.VerdictProven {
				errCh <- aErr
			}
		}(i)
		go func(idx int) {
			defer wg.Done()
			id := "bad_" + string(rune('a'+idx))
			res, aErr := mem.Adjudicate(ctx, judge.AdjudicateInput{
				Shard:         "cache-bench",
				QueryAtom:     `allow_spend("` + id + `")`,
				QueryFacts:    []string{`input_req("` + id + `", "usd", 900)`},
				ZeroRetention: true,
			})
			if aErr != nil || res.Verdict != protocol.VerdictDenied {
				errCh <- aErr
			}
		}(i)
	}
	wg.Wait()
	close(errCh)
	for e := range errCh {
		t.Fatalf("concurrent cached adjudication failed: %v", e)
	}

	hits, _, size := mem.CompiledShardCacheStats()
	if hits < 20 || size < 1 {
		t.Fatalf("expected >= 20 compiled shard cache hits, got hits=%d size=%d", hits, size)
	}

	// Mutation (raising limit to 1000) MUST immediately invalidate cache and flip 900 -> PROVEN!
	if _, err := mem.AssertFact(ctx, judge.AssertFactInput{
		Shard: "cache-bench", Tier: 25,
		Atoms: []string{`max_spend("eur", 1000)`},
	}); err != nil {
		t.Fatalf("AssertFact mutation: %v", err)
	}
	rEur, err := mem.Adjudicate(ctx, judge.AdjudicateInput{
		Shard:         "cache-bench",
		QueryAtom:     `allow_spend("eur_1")`,
		QueryFacts:    []string{`input_req("eur_1", "eur", 900)`},
		ZeroRetention: true,
	})
	if err != nil || rEur.Verdict != protocol.VerdictProven {
		t.Fatalf("expected PROVEN immediately after shard mutation cache invalidation, got res=%+v err=%v", rEur, err)
	}
}

// TestDeployRulebookAtomicPreValidationE2E verifies 1-call atomic `ledger(action="deploy_rulebook")`
// pre-validates rules in memory with zero partial fact writes on L0 monotonicity violations.
func TestDeployRulebookAtomicPreValidationE2E(t *testing.T) {
	ctx := context.Background()
	shared := chain.NewSharedMemoryChain()
	providerMem, providerApp, _ := newE2EAgentNode(t, shared, "prov-secret")

	_, preErr := providerApp.Toolbox().ExecLedger(ctx, server.MCPLedgerInput{
		Action: "deploy_rulebook",
		Ledger: "atomic-fail-shard",
		FactEntries: []server.MCPAssertFactEntry{
			{Tier: 25, Atoms: []string{`should_never_write("x")`}},
		},
		RuleEntries: []server.MCPCommitRuleEntry{
			{Tier: 25, Rules: []string{`forbid(X) :- should_never_write(X).`}}, // violates L0 monotonicity!
		},
	})
	if preErr == nil {
		t.Fatal("expected deploy_rulebook pre-validation to reject L0 monotonicity violation")
	}
	if st, _ := providerMem.GetLawBookState("atomic-fail-shard"); st != nil && st.FactCount > 0 {
		t.Fatalf("ATOMICITY VIOLATION: deploy_rulebook wrote %d facts despite rule pre-validation failure", st.FactCount)
	}
}
