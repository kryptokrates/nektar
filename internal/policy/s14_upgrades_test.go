package policy

import (
	"maps"
	"strings"
	"testing"

	"github.com/kryptokrates/nektar/internal/reasoning"
)

func TestSection14JurisdictionSubgraphsV3ProofAndTamper(t *testing.T) {
	rules := append(append([]string(nil), DefaultPolicyDAGRules...),
		`forbid(P, "disclose", R) :- requested_action(P, "disclose", R), resource_shard(R, "pii"), active_jurisdiction("EU").`,
		`forbid(P, "write", R) :- requested_action(P, "write", R), resource_shard(R, "export"), active_jurisdiction("US").`,
	)
	dag, err := CompilePolicyDAG(rules)
	if err != nil {
		t.Fatalf("CompilePolicyDAG: %v", err)
	}
	js := dag.Jurisdictions()
	if len(js) != 2 || js[0] != "EU" || js[1] != "US" {
		t.Fatalf("expected [EU US] subgraphs, got %v", js)
	}
	jRoots := dag.JurisdictionRoots()
	if jRoots["EU"] == jRoots["US"] || jRoots["EU"] == dag.GlobalRootHex() {
		t.Fatalf("expected distinct Merkle roots for G_EU, G_US, G_global; got %v global=%s", jRoots, dag.GlobalRootHex())
	}

	// Attach real __policies__ fragment refs and a finalized InheritanceEdge (RootHex MUST remain invariant).
	origRoot := dag.RootHex()
	refs := make(map[string]reasoning.FragmentRef, len(dag.Rules()))
	for i, rt := range dag.Rules() {
		refs[reasoning.ComputeRuleHash(rt)] = reasoning.FragmentRef{Shard: "__policies__", Seq: int64(100 + i)}
	}
	edge, err := FinalizePolicyEdge(PolicyEdgeCommitment{
		ParentHash:        strings.Repeat("a", 64),
		ChildHash:         origRoot,
		Timestamp:         1700000000,
		BlockHeight:       875000,
		Jurisdiction:      "EU",
		DomainInheritance: map[string]string{"EU": "EU-GDPR"},
	})
	if err != nil {
		t.Fatalf("FinalizePolicyEdge: %v", err)
	}
	dag = dag.WithRuleFragmentRefs(refs).WithInheritanceEdge(&edge)
	if dag.RootHex() != origRoot {
		t.Fatalf("WithRuleFragmentRefs/WithInheritanceEdge changed deterministic RootHex (%s != %s)", dag.RootHex(), origRoot)
	}

	p := Principal{Type: "Agent", ID: "alice", Level: 50}
	res := Resource{Type: "Fragment", ID: "pii#1", Shard: "pii", Level: 25, Class: "fact"}

	// EU forbids disclose on pii, allows read.
	if _, ok, err := dag.EvaluateAndProveWithContext(p, "disclose", res, map[string]string{"jurisdiction": "EU"}); err != nil || ok {
		t.Fatalf("expected EU subgraph to forbid disclose on pii, got ok=%v err=%v", ok, err)
	}
	proof, ok, err := dag.EvaluateAndProveWithContext(p, "read", res, map[string]string{"jurisdiction": "EU"})
	if err != nil || !ok || proof == nil {
		t.Fatalf("expected EU read allowed, got ok=%v err=%v", ok, err)
	}
	if proof.Jurisdiction != "EU" || proof.JurisdictionRootHex != jRoots["EU"] || proof.JurisdictionProof == nil {
		t.Fatalf("expected EU subgraph proof fields, got j=%q root=%q proof=%v", proof.Jurisdiction, proof.JurisdictionRootHex, proof.JurisdictionProof)
	}
	for _, inc := range proof.Rules {
		if inc.FragmentRef == nil || inc.FragmentRef.Seq < 100 {
			t.Fatalf("expected committed __policies__ FragmentRef >= 100, got %+v", inc.FragmentRef)
		}
	}
	if err := VerifyPolicyDAGProof(proof, origRoot, p, "read", res); err != nil {
		t.Fatalf("VerifyPolicyDAGProof(EU valid): %v", err)
	}

	// Tamper 1: swap JurisdictionRootHex to US root.
	badRoot := clonePolicyDAGProof(proof)
	badRoot.JurisdictionRootHex = jRoots["US"]
	if err := VerifyPolicyDAGProof(badRoot, origRoot, p, "read", res); err == nil {
		t.Fatal("expected VerifyPolicyDAGProof to reject swapped JurisdictionRootHex")
	}

	// Tamper 2: mutate ContextAttrs jurisdiction to US while keeping EU subgraph proof.
	badCtx := clonePolicyDAGProof(proof)
	badCtx.ContextAttrs["jurisdiction"] = "US"
	if err := VerifyPolicyDAGProof(badCtx, origRoot, p, "read", res); err == nil {
		t.Fatal("expected VerifyPolicyDAGProof to reject mismatched context jurisdiction")
	}

	// Tamper 3: strip JurisdictionProof.
	badProof := clonePolicyDAGProof(proof)
	badProof.JurisdictionProof = nil
	if err := VerifyPolicyDAGProof(badProof, origRoot, p, "read", res); err == nil {
		t.Fatal("expected VerifyPolicyDAGProof to reject missing JurisdictionProof")
	}

	// Tamper 4: inject invalid FragmentRef (non-__policies__ shard or seq 0).
	badRef := clonePolicyDAGProof(proof)
	badRef.Rules = maps.Clone(proof.Rules)
	for k, inc := range badRef.Rules {
		inc.FragmentRef = &reasoning.FragmentRef{Shard: "other", Seq: 1}
		badRef.Rules[k] = inc
		break
	}
	if err := VerifyPolicyDAGProof(badRef, origRoot, p, "read", res); err == nil {
		t.Fatal("expected VerifyPolicyDAGProof to reject non-__policies__ FragmentRef")
	}

	// Tamper 5: mutate InheritanceEdge.DomainInheritance without recomputing EdgeHash.
	badEdge := clonePolicyDAGProof(proof)
	badEdge.InheritanceEdge.DomainInheritance["EU"] = "BYPASS"
	if err := VerifyPolicyDAGProof(badEdge, origRoot, p, "read", res); err == nil {
		t.Fatal("expected VerifyPolicyDAGProof to reject tampered InheritanceEdge")
	}
}

func TestSection14StaticConflictProverBeyondFiniteProbe(t *testing.T) {
	// 1. Custom principal_type, resource_level=80, resource_distilled=false, action="export" (missed by finite probe!).
	bypassDAG, err := CompilePolicyDAG(append(append([]string(nil), DefaultPolicyDAGRules...),
		`permit(P, "export", R) :- requested_action(P, "export", R), level_ok(P, R), principal_type(P, "Contractor"), resource_level(R, "80"), resource_distilled(R, "false").`,
	))
	if err != nil {
		t.Fatalf("CompilePolicyDAG(bypass): %v", err)
	}
	conflicts, err := DetectPolicyConflicts(bypassDAG)
	if err != nil || len(conflicts) == 0 {
		t.Fatalf("expected static conflict prover to catch unprotected Contractor/L80/export permit, got conflicts=%v err=%v", conflicts, err)
	}

	// 2. Mismatched !forbid guard (!forbid(P, "read", R) on permit(P, A, R)).
	mismatchDAG, err := CompilePolicyDAG([]string{
		`permit(P, A, R) :- requested_action(P, A, R), level_ok(P, R), !forbid(P, "read", R).`,
	})
	if err != nil {
		t.Fatalf("CompilePolicyDAG(mismatch): %v", err)
	}
	conflicts, err = DetectPolicyConflicts(mismatchDAG)
	if err != nil || len(conflicts) == 0 {
		t.Fatalf("expected static prover to catch mismatched !forbid guard, got conflicts=%v err=%v", conflicts, err)
	}

	// 3. Statically feasible policy_conflict rule over arbitrary EDB predicates.
	pcDAG, err := CompilePolicyDAG(append(append([]string(nil), DefaultPolicyDAGRules...),
		`policy_conflict(R) :- custom_alert(R), resource_shard(R, "finance").`,
	))
	if err != nil {
		t.Fatalf("CompilePolicyDAG(policy_conflict): %v", err)
	}
	conflicts, err = DetectPolicyConflicts(pcDAG)
	if err != nil || len(conflicts) == 0 {
		t.Fatalf("expected static prover to catch feasible policy_conflict rule, got conflicts=%v err=%v", conflicts, err)
	}

	// 4. Unsatisfiable contradictory bodies MUST NOT produce false positives.
	unsatDAG, err := CompilePolicyDAG(append(append([]string(nil), DefaultPolicyDAGRules...),
		`permit(P, "export", R) :- requested_action(P, "export", R), level_ok(P, R), resource_shard(R, "a"), resource_shard(R, "b").`,
		`policy_conflict(P, R) :- permit(P, "read", R), forbid(P, "read", R).`,
		`policy_conflict("sys", "global") :- active_jurisdiction("US"), active_jurisdiction("EU").`,
	))
	if err != nil {
		t.Fatalf("CompilePolicyDAG(unsat): %v", err)
	}
	conflicts, err = DetectPolicyConflicts(unsatDAG)
	if err != nil || len(conflicts) != 0 {
		t.Fatalf("expected zero false positives on unsatisfiable clauses, got conflicts=%v err=%v", conflicts, err)
	}
}
