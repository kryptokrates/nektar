package policy

import "testing"

func TestR1PolicyDAGBlocksForbidOmissionAndBindsContextAttrs(t *testing.T) {
	rules := append(append([]string(nil), DefaultPolicyDAGRules...),
		`forbid(P, "read", R) :- requested_action(P, "read", R), resource_shard(R, "finance"), active_jurisdiction("SANCTIONED").`,
		`permit(P, "read", R) :- requested_action(P, "read", R), level_ok(P, R), context_attr("auditWindow", "open"), !forbid(P, "read", R).`,
	)
	dag, err := CompilePolicyDAG(rules)
	if err != nil {
		t.Fatalf("CompilePolicyDAG: %v", err)
	}
	p := Principal{Type: "Agent", ID: "alice", Level: 50}
	res := Resource{Type: "Fragment", ID: "finance#1", Shard: "finance", Level: 25, Class: "fact"}

	// 1. Authorized with context_attr ("auditWindow"="open") and jurisdiction="CH": Evaluate + Verify MUST PASS!
	ctxOK := map[string]string{"auditWindow": "open", "jurisdiction": "CH"}
	proof, ok, err := dag.EvaluateAndProveWithContext(p, "read", res, ctxOK)
	if err != nil || !ok || proof == nil {
		t.Fatalf("expected allowed read in CH, got ok=%v err=%v", ok, err)
	}
	if proof.ForbidRulesCount == 0 || len(proof.ForbidRules) != proof.ForbidRulesCount {
		t.Fatalf("expected committed forbid stratum rules in proof, got count=%d len=%d", proof.ForbidRulesCount, len(proof.ForbidRules))
	}
	if err := VerifyPolicyDAGProof(proof, dag.RootHex(), p, "read", res); err != nil {
		t.Fatalf("VerifyPolicyDAGProof failed for valid context_attr proof: %v", err)
	}

	// 2. Prohibited under jurisdiction="SANCTIONED": Evaluate MUST DENY!
	ctxBlocked := map[string]string{"auditWindow": "open", "jurisdiction": "SANCTIONED"}
	if _, okB, errB := dag.EvaluateAndProveWithContext(p, "read", res, ctxBlocked); errB != nil || okB {
		t.Fatalf("expected SANCTIONED jurisdiction to be denied, got ok=%v err=%v", okB, errB)
	}

	// 3. ADVERSARIAL ATTACK 1: Dishonest prover strips ForbidRules from PolicyDAGProof!
	omittedForbid := *proof
	omittedForbid.ForbidRules = nil
	if err := VerifyPolicyDAGProof(&omittedForbid, dag.RootHex(), p, "read", res); err == nil {
		t.Fatal("SECURITY FAILURE: VerifyPolicyDAGProof accepted proof with omitted ForbidRules!")
	}

	// 4. ADVERSARIAL ATTACK 2: Dishonest prover mutates ContextAttrs to SANCTIONED on an existing proof!
	forgedCtx := *proof
	forgedCtx.ContextAttrs = map[string]string{"auditWindow": "open", "jurisdiction": "SANCTIONED"}
	if err := VerifyPolicyDAGProof(&forgedCtx, dag.RootHex(), p, "read", res); err == nil {
		t.Fatal("SECURITY FAILURE: VerifyPolicyDAGProof accepted permit proof when SANCTIONED forbid rule fires!")
	}
}

func TestR1DetectPolicyConflictsSweepsScopedShardsAndJurisdictions(t *testing.T) {
	// A malicious/buggy rule that bypasses !forbid ONLY on shard="finance" + active_jurisdiction("EU")!
	// Previously DetectPolicyConflicts only probed shard="default" with zero jurisdictions and missed this!
	badRules := append(append([]string(nil), DefaultPolicyDAGRules...),
		`permit(P, "read", R) :- requested_action(P, "read", R), level_ok(P, R), resource_shard(R, "finance"), active_jurisdiction("EU").`,
	)
	dag, err := CompilePolicyDAG(badRules)
	if err != nil {
		t.Fatalf("CompilePolicyDAG: %v", err)
	}
	conflicts, err := DetectPolicyConflicts(dag)
	if err != nil {
		t.Fatalf("DetectPolicyConflicts: %v", err)
	}
	if len(conflicts) == 0 {
		t.Fatal("SECURITY FAILURE: DetectPolicyConflicts failed to catch shard=finance + jurisdiction=EU !forbid bypass!")
	}
}
