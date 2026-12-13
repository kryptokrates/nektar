//go:build nektar_lite

package reasoning

import "testing"

func TestLiteMangleHornVerificationAndFullFallbackCounter(t *testing.T) {
	if _, ok := ParseGroundFact(`score(fn:plus(1, X))`); ok {
		t.Fatal("expected ParseGroundFact to reject nested variable inside ApplyFn")
	}
	at, ok := ParseGroundFact(`permit("owner", "read", "default#1").`)
	if !ok || at.String() != `permit("owner","read","default#1")` {
		t.Fatalf("unexpected canonical ground atom: ok=%v got=%q", ok, at.String())
	}

	ruleText := `permit(P, "read", R) :- requested_action(P, "read", R), level_ok(P, R), !forbid(P, "read", R).`
	step := &DerivationStep{
		DerivedAtom: `permit("owner","read","default#1")`,
		RuleRef:     &FragmentRef{Shard: "__policies__", Seq: 2},
		RuleHash:    ComputeRuleHash(ruleText),
		RuleText:    ruleText,
		Bindings:    map[string]string{"P": `"owner"`, "R": `"default#1"`},
		Premises: []DerivationNode{
			{Atom: `requested_action("owner","read","default#1")`, FactRef: &FragmentRef{Shard: "__request__", Seq: 1}},
			{Atom: `level_ok("owner","default#1")`, FactRef: &FragmentRef{Shard: "__request__", Seq: 9}},
			{Atom: `forbid("owner","read","default#1")`, Negated: true},
		},
	}

	before := MangleFullCalls()
	err := VerifyDerivationProofWithNegation(
		step,
		func(_ FragmentRef, _, _ string) error { return nil },
		func(_ *FragmentRef, _, _ string) error { return nil },
		func(pos string) error {
			return CheckNotEntailed([]string{
				`requested_action("owner", "read", "default#1")`,
				`level_ok("owner", "default#1")`,
			}, []string{ruleText}, pos)
		},
	)
	if err != nil {
		t.Fatalf("VerifyDerivationProofWithNegation failed on DefaultPolicyDAGRule: %v", err)
	}
	if MangleFullCalls() != before {
		t.Fatalf("expected 0 MangleFullCalls for flat PolicyDAG rule, got delta %d", MangleFullCalls()-before)
	}

	// If a rule CAN derive the negated predicate, lite must fail closed AND increment MangleFullCalls
	// so cmd/verifywasm delegates to verifycore-full.wasm.
	before2 := MangleFullCalls()
	if err := CheckNotEntailed(
		[]string{`banned("owner")`},
		[]string{`forbid(P, "read", R) :- banned(P).`},
		`forbid("owner", "read", "default#1")`,
	); err == nil {
		t.Fatal("expected CheckNotEntailed to require full verifier when negated predicate has IDB rule head")
	}
	if MangleFullCalls() == before2 {
		t.Fatal("expected MangleFullCalls to increment when IDB negation rule requires full Mangle")
	}
}
