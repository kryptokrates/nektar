package main

import (
	"testing"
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
