package reasoning

import (
	"errors"
	"testing"
)

func TestR2LatticeMonotonicityBlocksHighTierProhibitions(t *testing.T) {
	// Prohibitions and revocations at L0 are valid.
	if err := ValidateLatticeMonotonicity(0,
		[]string{`revoked("agent-1")`, `retracted_key("tx_limit:eur", 2)`},
		[]string{`forbid(P, "spend", R) :- revoked(P), requested_action(P, "spend", R).`},
	); err != nil {
		t.Fatalf("expected L0 prohibitions to pass monotonicity: %v", err)
	}

	// Non-prohibition facts/rules at L25 or L80 are valid.
	if err := ValidateLatticeMonotonicity(80,
		[]string{`entity_role("alice", "compliance_officer")`},
		[]string{`can_escalate(P) :- entity_role(P, "compliance_officer").`},
	); err != nil {
		t.Fatalf("expected non-prohibition L80 commit to pass monotonicity: %v", err)
	}

	// Attempting to seal revoked("agent-1") at L80 MUST BE REJECTED!
	if err := ValidateLatticeMonotonicity(80, []string{`revoked("agent-1")`}, nil); !errors.Is(err, ErrLatticeMonotonicityViolation) {
		t.Fatalf("SECURITY FAILURE: expected ErrLatticeMonotonicityViolation for L80 revoked atom, got %v", err)
	}

	// Attempting to seal a forbid(...) rule at L25 MUST BE REJECTED!
	if err := ValidateLatticeMonotonicity(25, nil, []string{
		`forbid(P, "spend", R) :- requested_action(P, "spend", R).`,
	}); !errors.Is(err, ErrLatticeMonotonicityViolation) {
		t.Fatalf("SECURITY FAILURE: expected ErrLatticeMonotonicityViolation for L25 forbid rule, got %v", err)
	}
}
