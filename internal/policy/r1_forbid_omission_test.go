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

func TestPolicyDAGForbidCannotBeBypassedByRuleTokensNewlinesOrUnicode(t *testing.T) {
	rules := append(append([]string(nil), DefaultPolicyDAGRules...),
		`forbid(P, A, R) :- requested_action(P, A, R), context_attr("gate_tool_class", "shell"), context_attr("gate_target", Target), :string:contains(Target, "rm -rf").`,
		`forbid(P, A, R) :- requested_action(P, A, R), context_attr("gate_tool_class", "file_write"), context_attr("gate_target", Target), :string:contains(Target, ".env").`,
	)
	dag, err := CompilePolicyDAG(rules)
	if err != nil {
		t.Fatalf("CompilePolicyDAG: %v", err)
	}
	p := Principal{Type: "Agent", ID: "hermes", Level: 25}
	res := Resource{Type: "Fragment", ID: "hermes-gate#1", Shard: "hermes-gate", Level: 0, Class: "lawbook"}

	// Adversarial bypass attempts embedding Mangle tokens (:-, |>), newlines, backslashes, and non-ASCII Unicode!
	attacks := []struct {
		name      string
		toolClass string
		target    string
	}{
		{"rule_token_comment", "shell", "rm -rf /tmp/opfer # :-"},
		{"transform_token_comment", "shell", "rm -rf /tmp/opfer # |>"},
		{"both_tokens", "shell", "rm -rf /tmp/opfer # :- |>"},
		{"multiline_command", "shell", "echo safe\nrm -rf /tmp/opfer"},
		{"unicode_and_windows_path", "file_write", `C:\Users\nedzo\ümläut\.env`},
	}
	for _, tc := range attacks {
		ctx := map[string]string{"gate_tool_class": tc.toolClass, "gate_target": tc.target}
		proof, allowed, err := dag.EvaluateAndProveWithContext(p, "read", res, ctx)
		if err != nil {
			t.Fatalf("%s: unexpected eval error (should cleanly derive forbid -> deny): %v", tc.name, err)
		}
		if allowed || proof != nil {
			t.Fatalf("CRITICAL P0 BYPASS (%s): PolicyDAG allowed forbidden target %q!", tc.name, tc.target)
		}
	}

	// Safe command carrying `:-` (e.g. bash default parameter expansion or commit_rule args) MUST still be allowed!
	safeCtx := map[string]string{
		"gate_tool_class": "mcp__nektar__commit_rule",
		"gate_target":     `{"rules":["can_spend(A, C, Amt) :- agent_role(A, \"buyer\")."]}`,
	}
	proof, allowed, err := dag.EvaluateAndProveWithContext(p, "read", res, safeCtx)
	if err != nil || !allowed || proof == nil {
		t.Fatalf("expected safe commit_rule with :- to be allowed, got allowed=%v err=%v", allowed, err)
	}
	if err := VerifyPolicyDAGProof(proof, dag.RootHex(), p, "read", res); err != nil {
		t.Fatalf("VerifyPolicyDAGProof failed for safe commit_rule with :-: %v", err)
	}
}

func TestPolicyDAGRejectsMultiClauseRuleString(t *testing.T) {
	rules := append(append([]string(nil), DefaultPolicyDAGRules...),
		`helper(P, R) :- requested_action(P, "read", R). forbid(P, "read", R) :- helper(P, R).`,
	)
	if _, err := CompilePolicyDAG(rules); err == nil {
		t.Fatal("expected CompilePolicyDAG to reject multi-clause rule string (prevents ForbidRulesRoot skip)")
	}
}

func TestPolicyDAGAuthorizeCacheKeyIncludesResourceID(t *testing.T) {
	rules := append(append([]string(nil), DefaultPolicyDAGRules...),
		`forbid(P, "read", "secret-doc") :- requested_action(P, "read", "secret-doc").`,
	)
	dag, err := CompilePolicyDAG(rules)
	if err != nil {
		t.Fatalf("CompilePolicyDAG: %v", err)
	}
	p := Principal{Type: "Agent", ID: "alice", Level: 50}
	resNormal := Resource{Type: "Fragment", ID: "normal-doc", Shard: "finance", Level: 25, Class: "fact"}
	resSecret := Resource{Type: "Fragment", ID: "secret-doc", Shard: "finance", Level: 25, Class: "fact"}
	allowNormal, err := dag.Authorize(p, "read", resNormal)
	if err != nil || !allowNormal {
		t.Fatalf("expected normal-doc allowed, got allow=%v err=%v", allowNormal, err)
	}
	allowSecret, err := dag.Authorize(p, "read", resSecret)
	if err != nil || allowSecret {
		t.Fatalf("expected secret-doc denied despite cached normal-doc allow, got allow=%v err=%v", allowSecret, err)
	}
}

func TestPolicyDAGHasActionRuleASTMatching(t *testing.T) {
	dag, err := CompilePolicyDAG([]string{
		`permit(P, "write", R) :- requested_action(P, "write", R), level_ok(P, R), resource_class(R, "read"), !forbid(P, "write", R).`,
	})
	if err != nil {
		t.Fatalf("CompilePolicyDAG: %v", err)
	}
	if dag.HasActionRule("read") {
		t.Fatal("expected HasActionRule(read)=false when \"read\" only appears in permit body")
	}
	if !dag.HasActionRule("write") {
		t.Fatal("expected HasActionRule(write)=true")
	}
	wildcardDAG, err := CompilePolicyDAG([]string{
		`permit(P, A, R) :- requested_action(P, A, R), level_ok(P, R), !forbid(P, A, R).`,
	})
	if err != nil {
		t.Fatalf("CompilePolicyDAG(wildcard): %v", err)
	}
	if !wildcardDAG.HasActionRule("read") {
		t.Fatal("expected HasActionRule(read)=true for unbound action variable")
	}
}
