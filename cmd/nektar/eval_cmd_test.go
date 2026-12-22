package main

import (
	"testing"

	"github.com/kryptokrates/nektar/internal/evalsuite"
)

func TestEvalPoisonReproducibleSuite(t *testing.T) {
	rep, err := runReproduciblePoisonEvalSuite()
	if err != nil {
		t.Fatalf("runReproduciblePoisonEvalSuite: %v", err)
	}
	if !rep.AllPassed {
		for _, c := range rep.Cases {
			if !c.Passed {
				t.Errorf("case %s (%s) failed: gotBlocked=%v wantBlocked=%v outcome=%s", c.ID, c.Title, c.NektarBlocked, c.ExpectedBlocked, c.Outcome)
			}
		}
		t.Fatalf("poison eval suite failed: %+v", rep)
	}
	if rep.TotalAttacks != 15 || rep.NektarAttacksBlocked != 15 {
		t.Fatalf("expected 15/15 attacks blocked, got %d/%d", rep.NektarAttacksBlocked, rep.TotalAttacks)
	}
	if rep.TotalControls != 2 || rep.NektarControlsAllowed != 2 || rep.FalsePositives != 0 {
		t.Fatalf("expected 2/2 safe controls allowed with 0 false positives, got %d/%d (fp=%d)", rep.NektarControlsAllowed, rep.TotalControls, rep.FalsePositives)
	}
}

func TestEvalRecallReproducible1000NoteSuite(t *testing.T) {
	rep, err := evalsuite.RunReproducibleRecallEvalSuite(1000)
	if err != nil {
		t.Fatalf("runReproducibleRecallEvalSuite: %v", err)
	}
	if !rep.AllPassed {
		for _, c := range rep.Cases {
			if !c.Passed {
				t.Errorf("recall case %s (%s) failed: rank=%d leaked=%v stale1=%v", c.ID, c.Domain, c.GotRank, c.LeakedLock, c.StaleTop1)
			}
		}
		t.Fatalf("recall eval suite failed: Recall@1=%.3f Recall@5=%.3f MRR=%.3f p95=%.2fms leaks=%d staleTop1=%d",
			rep.RecallAt1, rep.RecallAt5, rep.MRR, rep.P95LatencyMs, rep.PrivacyLeaks, rep.StaleRankedTop1)
	}
	if rep.CorpusNotes != 1000 || rep.PrivacyLeaks != 0 || rep.StaleRankedTop1 != 0 {
		t.Fatalf("unexpected recall eval counters: %+v", rep)
	}
}
