package reasoning

import "testing"

func TestR1EvalDatalogRejectsUnstratifiedNegation(t *testing.T) {
	prog := `
		node("a").
		bad(X) :- node(X), !bad(X).
	`
	if _, err := EvalDatalog(prog); err == nil {
		t.Fatal("SECURITY FAILURE: EvalDatalog accepted unstratified cyclic negation")
	}
}

func TestR1ProofSearchBuiltinsWildcardsAndReorderedNegation(t *testing.T) {
	// Tests:
	//  1. Negation placed BEFORE positive binding premises (`!revoked(Agent), ...`).
	//  2. Built-in numeric comparison (`:le(Amt, Lim)`, `:gt(E2, E)`).
	//  3. Anonymous wildcard `_` inside epoch revision rule (`asserted_fact(Key, _, E2)`).
	//  4. Canonical derivation digest determinism and tamper sensitivity.
	facts := []CommittedFact{
		{Atom: `entity_role("agent-1", "trader")`, Ref: FragmentRef{Shard: "law", Seq: 1}, HDP: "hdp1"},
		{Atom: `asserted_fact("tx_limit:eur", 5000, 1)`, Ref: FragmentRef{Shard: "law", Seq: 2}, HDP: "hdp2"},
		{Atom: `request_spend("agent-1", "eur", 4500)`, Ref: FragmentRef{Shard: "law", Seq: 3}, HDP: "hdp3"},
		{Atom: `request_spend("agent-1", "eur", 9000)`, Ref: FragmentRef{Shard: "law", Seq: 4}, HDP: "hdp4"},
	}
	rawRules := []string{
		`has_newer_revision(K, E) :- asserted_fact(K, _, E2), asserted_fact(K, _, E), :gt(E2, E).`,
		`active_limit(Cur, Lim) :- !has_newer_revision("tx_limit:eur", E), asserted_fact("tx_limit:eur", Lim, E), Cur = "eur".`,
		`can_spend(Agent, Cur, Amt) :- !revoked(Agent), request_spend(Agent, Cur, Amt), entity_role(Agent, "trader"), active_limit(Cur, Lim), :le(Amt, Lim).`,
	}
	rules := make([]CommittedRule, len(rawRules))
	for i, r := range rawRules {
		ref := FragmentRef{Shard: "__rules__", Seq: int64(i + 1)}
		rules[i] = CommittedRule{RuleText: r, RuleHash: ComputeRuleHash(r), Ref: &ref}
	}

	step, ok, err := EntailsWithProof(facts, rules, `can_spend("agent-1", "eur", 4500)`)
	if err != nil || !ok || step == nil {
		t.Fatalf("expected valid proof for 4500 <= 5000, got step=%v ok=%v err=%v", step, ok, err)
	}

	// Independent offline proof verification MUST pass!
	factVer := func(_ FragmentRef, _, _ string) error { return nil }
	ruleVer := func(_ *FragmentRef, _, _ string) error { return nil }
	if err := VerifyDerivationProof(step, factVer, ruleVer); err != nil {
		t.Fatalf("VerifyDerivationProof failed on built-in + wildcard + reordered negation proof: %v", err)
	}

	// Over-limit request (9000 > 5000) MUST NOT be entailed!
	if badStep, badOK, badErr := EntailsWithProof(facts, rules, `can_spend("agent-1", "eur", 9000)`); badErr != nil || badOK || badStep != nil {
		t.Fatalf("expected 9000 > 5000 to be UNPROVABLE, got step=%v ok=%v err=%v", badStep, badOK, badErr)
	}

	// Tampering numeric binding (claiming Amt=9000 against Lim=5000) MUST FAIL VerifyDerivationProof!
	tampered := *step
	tampered.Bindings = make(map[string]string, len(step.Bindings))
	for k, v := range step.Bindings {
		tampered.Bindings[k] = v
	}
	tampered.Bindings["Amt"] = "9000"
	tampered.DerivedAtom = `can_spend("agent-1","eur",9000)`
	if err := VerifyDerivationProof(&tampered, factVer, ruleVer); err == nil {
		t.Fatal("SECURITY FAILURE: VerifyDerivationProof accepted falsified :le(9000, 5000) binding!")
	}

	// Canonical derivation digest determinism & sensitivity.
	d1, err := ComputeDerivationDigest(step)
	if err != nil || len(d1) != 64 {
		t.Fatalf("ComputeDerivationDigest: d=%q err=%v", d1, err)
	}
	d2, _ := ComputeDerivationDigest(step)
	if d1 != d2 {
		t.Fatalf("non-deterministic derivation digest: %s vs %s", d1, d2)
	}
	dTampered, _ := ComputeDerivationDigest(&tampered)
	if d1 == dTampered {
		t.Fatal("derivation digest failed to detect tampered step")
	}
}

func TestR1TieredRulesDAGCompletenessAndZeroCrossTierLeakage(t *testing.T) {
	dag, err := CompileTieredRulesDAG(map[int][]string{
		0:  {`forbid_spend(A) :- revoked(A).`},
		25: {`can_spend(A, Amt) :- request_spend(A, Amt), trader(A), :le(Amt, 5000), !forbid_spend(A).`},
		80: {`secret_escalation(A) :- clearance_exec(A), override_token(A).`},
	})
	if err != nil {
		t.Fatalf("CompileTieredRulesDAG: %v", err)
	}
	topRoot := dag.RootHex()

	// L0 and L25 verifiers prove rule completeness independently without ever seeing L80 rules.
	for _, tier := range []int{0, 25} {
		tp, pErr := dag.ProveTierCompleteness(tier)
		if pErr != nil {
			t.Fatalf("ProveTierCompleteness(%d): %v", tier, pErr)
		}
		if vErr := VerifyTierRulesCompleteness(tp, topRoot); vErr != nil {
			t.Fatalf("VerifyTierRulesCompleteness(%d): %v", tier, vErr)
		}
	}

	// Adversarial omission: dropping L0 forbid rule MUST FAIL!
	l0Proof, _ := dag.ProveTierCompleteness(0)
	omitted := *l0Proof
	omitted.Rules = nil
	if err := VerifyTierRulesCompleteness(&omitted, topRoot); err == nil {
		t.Fatal("SECURITY FAILURE: VerifyTierRulesCompleteness accepted omitted L0 forbid rule!")
	}

	// Unstratified ruleset MUST BE REJECTED at compile time!
	if _, err := CompileTieredRulesDAG(map[int][]string{
		0: {`loop(X) :- base(X), !loop(X).`},
	}); err == nil {
		t.Fatal("SECURITY FAILURE: CompileTieredRulesDAG accepted unstratified ruleset!")
	}
}
