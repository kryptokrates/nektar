package policy

import "testing"

func TestPolicyDAGMerkleProofsAndStructuralIsolation(t *testing.T) {
	dag, err := CompilePolicyDAG(nil)
	if err != nil {
		t.Fatalf("CompilePolicyDAG(default): %v", err)
	}
	if len(dag.RootHex()) != 64 {
		t.Fatalf("expected 64-hex PolicyDAG root, got %q", dag.RootHex())
	}
	if err := ProvePolicyDAGLevelIsolation(dag); err != nil {
		t.Fatalf("ProvePolicyDAGLevelIsolation(default): %v", err)
	}

	// 1. Authorized Level-3 principal reading Level-2 fragment produces offline-verifiable Merkle proof!
	pHigh := Principal{Type: "Agent", ID: "analyst-1", Level: 3}
	res := Resource{Type: "Fragment", ID: "clinical#7", Level: 2, Shard: "clinical", Class: "fact", Distilled: true}
	proof, allow, err := dag.EvaluateAndProve(pHigh, "read", res)
	if err != nil || !allow || proof == nil {
		t.Fatalf("expected allow+proof for Level 3 >= Level 2, got allow=%v err=%v", allow, err)
	}
	if err := VerifyPolicyDAGProof(proof, dag.RootHex(), pHigh, "read", res); err != nil {
		t.Fatalf("VerifyPolicyDAGProof failed: %v", err)
	}
	// Wrong expected PolicyDAG root MUST fail closed!
	wrongRoot := "00" + dag.RootHex()[2:]
	if dag.RootHex()[:2] == "00" {
		wrongRoot = "ff" + dag.RootHex()[2:]
	}
	if err := VerifyPolicyDAGProof(proof, wrongRoot, pHigh, "read", res); err == nil {
		t.Fatal("expected VerifyPolicyDAGProof to reject wrong PolicyDAG root")
	}

	// 2. Low-clearance principal (Level 1 < Level 2) MUST be denied!
	pLow := Principal{Type: "Agent", ID: "guest", Level: 1}
	if allowLow, err := dag.Authorize(pLow, "read", res); err != nil || allowLow {
		t.Fatalf("expected PolicyDAG to deny Level 1 < Level 2, got allow=%v err=%v", allowLow, err)
	}

	// 3. Leaky Mangle policy rules without level_ok(P, R) MUST be rejected by ProvePolicyDAGLevelIsolation & ProveLevelIsolation!
	leakyDAG, err := CompilePolicyDAG([]string{
		`permit(P, "read", R) :- requested_action(P, "read", R), resource_shard(R, "leaked").`,
	})
	if err != nil {
		t.Fatalf("CompilePolicyDAG(leaky): %v", err)
	}
	if err := ProvePolicyDAGLevelIsolation(leakyDAG); err == nil {
		t.Fatal("expected ProvePolicyDAGLevelIsolation to catch missing level_ok(P, R) dominance guard")
	}

	// 4. DefaultPolicySet passes structural & probe level isolation; shard/principal/distilled/context backdoors are ALL caught!
	ok, checked, violations, err := proveLevelIsolationProbe(DefaultPolicySet, 0, 5)
	if err != nil || !ok || violations != 0 || checked < 10 {
		t.Fatalf("DefaultPolicySet failed level isolation probe: ok=%v checked=%d violations=%d err=%v", ok, checked, violations, err)
	}

	backdoors := []struct {
		name string
		pol  string
	}{
		{
			name: "shard-conditional leak",
			pol:  DefaultPolicySet + "\n" + `permit(P, "read", R) :- requested_action(P, "read", R), resource_shard(R, "secret-backdoor").`,
		},
		{
			name: "principal-specific backdoor",
			pol:  DefaultPolicySet + "\n" + `permit("mallory", "read", R) :- requested_action("mallory", "read", R).`,
		},
		{
			name: "undistilled disclosure leak",
			pol:  DefaultPolicySet + "\n" + `permit(P, "disclose", R) :- requested_action(P, "disclose", R), resource_distilled(R, "false").`,
		},
		{
			name: "context bypass flag leak",
			pol:  DefaultPolicySet + "\n" + `permit(P, "read", R) :- requested_action(P, "read", R), context_attr("bypass", "true").`,
		},
	}
	for _, tc := range backdoors {
		okB, _, violB, errB := proveLevelIsolationProbe(tc.pol, 0, 4)
		if errB != nil {
			t.Fatalf("%s errored unexpectedly: %v", tc.name, errB)
		}
		if okB || violB == 0 {
			t.Fatalf("level isolation probe FAILED to catch %s (ok=%v violations=%d)", tc.name, okB, violB)
		}
	}
}

func proveLevelIsolationProbe(policyText string, minLevel, fragmentLevel int64) (ok bool, checked, violations int, err error) {
	dag, err := CompilePolicyDAGText(policyText)
	if err != nil {
		return false, 0, 0, err
	}
	if isoErr := ProvePolicyDAGLevelIsolation(dag); isoErr != nil {
		violations++
	}
	res := Resource{Type: "Fragment", ID: "f", Level: fragmentLevel, Shard: "s", Class: "c", Distilled: true}
	for lvl := minLevel; lvl < fragmentLevel; lvl++ {
		pr := Principal{Type: "Agent", ID: "probe", Level: lvl}
		for _, act := range []string{"read", "disclose"} {
			allow, aErr := dag.Authorize(pr, act, res)
			checked++
			if aErr != nil {
				return false, checked, violations, aErr
			}
			if allow {
				violations++
			}
		}
	}
	return violations == 0, checked, violations, nil
}
