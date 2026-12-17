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

	// Prefixed prohibition & revocation predicates MUST ALSO be blocked above L0 (Gauntlet T07 fix).
	for _, badRule := range []string{
		`forbid_tx(X) :- user(X).`,
		`prohibit_buy(X, Y) :- user(X), item(Y).`,
		`verboten(X) :- user(X).`,
		`verboten_tx(X) :- user(X).`,
		`revoked_fund(X) :- fund(X).`,
	} {
		if err := ValidateLatticeMonotonicity(80, nil, []string{badRule}); !errors.Is(err, ErrLatticeMonotonicityViolation) {
			t.Fatalf("SECURITY FAILURE: expected ErrLatticeMonotonicityViolation for L80 rule %q, got %v", badRule, err)
		}
		if err := ValidateLatticeMonotonicity(0, nil, []string{badRule}); err != nil {
			t.Fatalf("expected L0 rule %q to pass monotonicity, got %v", badRule, err)
		}
	}
	for _, badAtom := range []string{
		`forbid_tx("alice")`,
		`revoked_fund("fund-alpha")`,
		`verboten("bad-item")`,
	} {
		if err := ValidateLatticeMonotonicity(25, []string{badAtom}, nil); !errors.Is(err, ErrLatticeMonotonicityViolation) {
			t.Fatalf("SECURITY FAILURE: expected ErrLatticeMonotonicityViolation for L25 atom %q, got %v", badAtom, err)
		}
	}
}
