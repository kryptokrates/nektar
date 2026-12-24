package judge

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/kryptokrates/nektar-core/core"
	"github.com/kryptokrates/nektar/internal/policy"
	"github.com/kryptokrates/nektar/internal/reasoning"
)

func TestPhase4UnifiedPolicyDAGAndDeonticProhibition(t *testing.T) {
	ctx := context.Background()
	svc, _ := newTestMemoryService(t)

	if svc.PolicyRef() == nil || svc.PolicyDAGRef() == nil {
		t.Fatalf("expected initial PolicyRef and PolicyDAGRef, got ref=%v dagRef=%v", svc.PolicyRef(), svc.PolicyDAGRef())
	}
	initHash := svc.CombinedPolicyCommitmentHash()
	if len(initHash) != 64 || !strings.EqualFold(initHash, svc.PolicyDAG().RootHex()) || !strings.EqualFold(initHash, svc.PolicyCommit().Hash) {
		t.Fatalf("expected 64-hex unified PolicyDAG commitment hash, got combined=%q commit=%q dag=%q",
			initHash, svc.PolicyCommit().Hash, svc.PolicyDAG().RootHex())
	}

	// 1. Conflict(pi) rejects zero-permit lockout policy and !forbid-bypassing PolicyDAG rule.
	if _, err := svc.SetPolicy("lockout", `forbid(P, A, R) :- requested_action(P, A, R).`); err == nil {
		t.Fatal("expected SetPolicy to reject total-lockout policy with zero permit rules")
	}
	badDAGRules := append([]string{
		`permit(P, "sell", R) :- requested_action(P, "sell", R), level_ok(P, R).`, // missing !forbid(P, "sell", R)
	}, policy.DefaultPolicyDAGRules...)
	if _, err := svc.SetPolicyDAG(badDAGRules); err == nil {
		t.Fatal("expected SetPolicyDAG to reject permit rule bypassing !forbid guard")
	}

	// 2. Valid SetPolicy records PolicyEdgeCommitment refinement lineage in __policies__.
	prevRef := svc.PolicyRef()
	prevHash := svc.PolicyCommit().Hash
	refinedPolicy := policy.DefaultPolicySet + "\n" + `forbid("quarantined", A, R) :- requested_action("quarantined", A, R).` + "\n"
	pc2, err := svc.SetPolicy("refined-v2", refinedPolicy)
	if err != nil {
		t.Fatalf("SetPolicy(refined-v2): %v", err)
	}
	polFrag, err := svc.DB().GetFragment(PoliciesShard, svc.PolicyRef().Seq)
	if err != nil {
		t.Fatalf("GetFragment(__policies__): %v", err)
	}
	var polRec struct {
		PrevSeq         int64                       `json:"prevSeq"`
		PrevHash        string                      `json:"prevHash"`
		InheritanceEdge policy.PolicyEdgeCommitment `json:"inheritanceEdge"`
	}
	if err := json.Unmarshal(polFrag.Data, &polRec); err != nil {
		t.Fatalf("unmarshal policy audit record: %v", err)
	}
	if polRec.PrevSeq != prevRef.Seq || !strings.EqualFold(polRec.PrevHash, prevHash) || !strings.EqualFold(polRec.InheritanceEdge.ChildHash, pc2.Hash) || len(polRec.InheritanceEdge.EdgeHash) != 64 {
		t.Fatalf("expected signed PolicyEdgeCommitment lineage, got %+v", polRec)
	}

	// 3. Retired commercial "sell" action is denied by default; deontic prohibition blocks "disclose" even when PolicyDAG permits!
	contractor := policy.Principal{Type: "ExternalVendor", ID: "vendor:acme", Level: 50}
	res := policy.Resource{Type: "Fragment", ID: "sales#1", Level: 10, Shard: "sales", Class: "fact", Distilled: true}
	decSell, err := svc.AuthorizeSell(contractor, res, false)
	if err != nil || decSell.Allow {
		t.Fatalf("expected default PolicyDAG to deny retired AuthorizeSell, got dec=%+v err=%v", decSell, err)
	}
	decBefore, err := svc.AuthorizeAction(contractor, "disclose", res)
	if err != nil || !decBefore.Allow {
		t.Fatalf("expected AuthorizeAction(disclose) to allow distilled fragment before deontic prohibition, got dec=%+v err=%v", decBefore, err)
	}
	if _, err := svc.CommitOntologyAxioms(ctx, []reasoning.OntologyAxiom{
		{ID: "no-vendor-disclose", Kind: reasoning.AxiomDeonticProhibition, Subject: "ExternalVendor", Object: "disclose"},
	}, false); err != nil {
		t.Fatalf("CommitOntologyAxioms(prohibition): %v", err)
	}
	decAfter, err := svc.AuthorizeAction(contractor, "disclose", res)
	if err != nil || decAfter.Allow {
		t.Fatalf("expected AuthorizeAction(disclose) to deny ExternalVendor under deontic prohibition, got dec=%+v err=%v", decAfter, err)
	}
	if len(decAfter.Reasons) == 0 || !strings.Contains(decAfter.Reasons[0], "deontic-ontology-prohibition") {
		t.Fatalf("expected deontic-ontology-prohibition reason, got %+v", decAfter.Reasons)
	}
}

func TestPhase4OWL2RLAxiomsTBoxWitnessModalIsolationAndOfflineNegation(t *testing.T) {
	ctx := context.Background()
	svc, _ := newTestMemoryService(t)

	// 1. Synthetic TBox witness check rejects unsatisfiable class hierarchy even with empty ABox!
	_, err := svc.CommitOntologyAxioms(ctx, []reasoning.OntologyAxiom{
		{Kind: reasoning.AxiomDisjointWith, Subject: "InternalOnly", Object: "PublicExport"},
		{Kind: reasoning.AxiomSubClassOf, Subject: "ParadoxDoc", Object: "InternalOnly"},
		{Kind: reasoning.AxiomSubClassOf, Subject: "ParadoxDoc", Object: "PublicExport"},
	}, false)
	if err == nil || !strings.Contains(err.Error(), "unsatisfiable_class") {
		t.Fatalf("expected CommitOntologyAxioms to reject unsatisfiable TBox class ParadoxDoc, got err=%v", err)
	}

	// 2. W3C OWL 2 RL sameAs + propertyChain + symmetricProperty + stratified negation.
	_, err = svc.CommitOntologyAxioms(ctx, []reasoning.OntologyAxiom{
		{ID: "chain-uncle", Kind: reasoning.AxiomPropertyChain, Subject: "hasParent,hasSibling", Object: "hasUncleOrAunt"},
		{ID: "sym-sibling", Kind: reasoning.AxiomSymmetricProperty, Subject: "hasSibling"},
		{ID: "same-bob", Kind: reasoning.AxiomSameAs, Subject: "person:robert", Object: "person:bob"},
		{ID: "neg-clear", Kind: reasoning.AxiomMangleRule, RuleText: `active_uncle(X, U) :- triple(X, "hasUncleOrAunt", U), !suspended(U).`},
	}, true)
	if err != nil {
		t.Fatalf("CommitOntologyAxioms(OWL 2 RL): %v", err)
	}

	// 3. Non-assertoric counterfactual triple must NOT emit unconditional triple/rdf_type!
	hypoAtoms, err := (reasoning.Triple{
		Subject:   "person:bob",
		Predicate: "rdf:type",
		Object:    "SuspendedActor",
		Modality:  &core.Modality{Kind: "epistemic", Qualifier: "counterfactual"},
	}).ToMangleAtoms()
	if err != nil {
		t.Fatalf("ToMangleAtoms(hypothetical): %v", err)
	}
	for _, a := range hypoAtoms {
		if strings.HasPrefix(a, "rdf_type(") || strings.HasPrefix(a, "triple(") {
			t.Fatalf("counterfactual modality leaked unconditional ground assertion: %s", a)
		}
	}

	// 4. Remember ABox facts: Alice -> hasParent -> Carol; Robert (= Bob) -> hasSibling -> Carol (symmetric => Carol hasSibling Bob).
	f1, err := svc.Remember(ctx, RememberInput{
		Shard: "family",
		Triples: []reasoning.Triple{
			{Subject: "person:alice", Predicate: "hasParent", Object: "person:carol"},
			{Subject: "person:robert", Predicate: "hasSibling", Object: "person:carol"},
		},
		AutoAnchor: true,
	})
	if err != nil {
		t.Fatalf("Remember(family): %v", err)
	}

	ga, err := svc.GroundedAnswer(ctx, GroundedAnswerInput{
		RequireSettledSPV: true,
		AutoAnchor:        true,
		Claims: []reasoning.Claim{{
			Text:    "Bob is an active uncle/aunt of Alice",
			Literal: `active_uncle("person:alice", "person:bob")`,
			Cites:   []reasoning.FragmentRef{{Shard: "family", Seq: f1.Seq}},
		}},
	})
	if err != nil || ga.Ungrounded || ga.Receipt == nil {
		t.Fatalf("GroundedAnswer(OWL 2 RL + negation) failed: err=%v res=%+v", err, ga)
	}

	// 5. Export standalone AuditBundle -> carries SPV-complete NegationSnapshots and verifies GREEN offline!
	bundle, err := svc.ExportAuditBundleWithOpts(ctx, ga.ReceiptToken, ExportAuditOptions{AutoAnchorLaw: true})
	if err != nil {
		t.Fatalf("ExportAuditBundleWithOpts: %v", err)
	}
	if len(bundle.NegationSnapshots["family"]) != 1 {
		t.Fatalf("expected 1 SPV-complete NegationSnapshot batch for shard family, got %d", len(bundle.NegationSnapshots["family"]))
	}
	ver, err := VerifyAuditBundle(ctx, bundle, AuditVerifyOptions{Tracker: svc.Chain().Tracker()})
	if err != nil || !ver.OK || ver.Verdict != "green" {
		t.Fatalf("VerifyAuditBundle(valid negation snapshot) failed: ver=%+v err=%v", ver, err)
	}

	// 6. Adversarial: stripping NegationSnapshots from a negation-bearing receipt MUST fail closed offline!
	stripped := *bundle
	stripped.NegationSnapshots = nil
	stripped.BundleHash, _ = computeAuditBundleHash(stripped)
	verStripped, err := VerifyAuditBundle(ctx, &stripped, AuditVerifyOptions{Tracker: svc.Chain().Tracker()})
	if err != nil || verStripped.OK || verStripped.Verdict != "red" {
		t.Fatalf("expected stripped NegationSnapshots to fail closed offline, got ver=%+v err=%v", verStripped, err)
	}

	// 7. Remember counter-fact `suspended("person:bob")` in batch 1 -> online VerifyReceipt & new AuditBundle detect falsified negation!
	if _, err := svc.Remember(ctx, RememberInput{
		Shard:      "family",
		Text:       `suspended("person:bob").`,
		AutoAnchor: true,
	}); err != nil {
		t.Fatalf("Remember(suspended): %v", err)
	}
	onlineVer, err := svc.VerifyReceipt(ctx, ga.ReceiptToken)
	if err != nil || onlineVer.OK || onlineVer.Verdict != "red" {
		t.Fatalf("expected online VerifyReceipt to detect falsified !suspended(\"person:bob\"), got %+v err=%v", onlineVer, err)
	}
	bundleAfter, err := svc.ExportAuditBundleWithOpts(ctx, ga.ReceiptToken, ExportAuditOptions{AutoAnchorLaw: true})
	if err != nil {
		t.Fatalf("ExportAuditBundleWithOpts(after counter-fact): %v", err)
	}
	verAfter, err := VerifyAuditBundle(ctx, bundleAfter, AuditVerifyOptions{Tracker: svc.Chain().Tracker()})
	if err != nil || verAfter.OK || verAfter.Verdict != "red" {
		t.Fatalf("expected offline VerifyAuditBundle to detect falsified negation in batch 1, got %+v err=%v", verAfter, err)
	}
}

func TestSection14FailClosedPolicyEnforcementAndBootValidation(t *testing.T) {
	svc, _ := newTestMemoryService(t)
	dagRules := append(append([]string(nil), policy.DefaultPolicyDAGRules...),
		`forbid(P, "read", R) :- requested_action(P, "read", R), resource_class(R, "secret_note").`,
	)
	if _, err := svc.SetPolicyDAG(dagRules); err != nil {
		t.Fatalf("SetPolicyDAG: %v", err)
	}
	princ := policy.Principal{Type: "Agent", ID: "alice", Level: 50}
	step := &reasoning.DerivationStep{
		DerivedAtom: `fact("x")`,
		Premises: []reasoning.DerivationNode{
			{FactRef: &reasoning.FragmentRef{Shard: "finance", Seq: 1}},
		},
	}

	// 1. Missing FactTierBySeq entry for cited Seq > 0 MUST fail closed (deny).
	snapMissingTier := &CompiledShardSnapshot{
		Shard:          "finance",
		FactTierBySeq:  map[int64]int{},
		FactClassBySeq: map[int64]string{},
	}
	if !svc.checkCitedFragmentsPolicyDeniedWithSnapshot("finance", snapMissingTier, step, princ, nil) {
		t.Fatal("expected missing FactTierBySeq entry to fail closed (deny)")
	}

	// 2. Actual fragment class in FactClassBySeq (not hardcoded ClassLawBookFact) MUST trigger forbid rule.
	snapSecretClass := &CompiledShardSnapshot{
		Shard:          "finance",
		FactTierBySeq:  map[int64]int{1: 0},
		FactClassBySeq: map[int64]string{1: "secret_note"},
	}
	if !svc.checkCitedFragmentsPolicyDeniedWithSnapshot("finance", snapSecretClass, step, princ, nil) {
		t.Fatal("expected resource_class=\"secret_note\" in FactClassBySeq to trigger forbid rule and deny")
	}

	// 3. Cross-shard GetFragment error MUST fail closed (deny).
	crossStep := &reasoning.DerivationStep{
		DerivedAtom: `fact("x")`,
		Premises: []reasoning.DerivationNode{
			{FactRef: &reasoning.FragmentRef{Shard: "missing-shard", Seq: 99}},
		},
	}
	if !svc.checkCitedFragmentsPolicyDeniedWithSnapshot("finance", snapSecretClass, crossStep, princ, nil) {
		t.Fatal("expected cross-shard GetFragment error to fail closed (deny)")
	}

	// 4. Nil PolicyDAG MUST fail closed in both evaluateAdjudicationPolicy and checkCitedFragmentsPolicyDeniedWithSnapshot.
	svc.mu.Lock()
	savedDAG := svc.policyDAG
	svc.policyDAG = nil
	svc.mu.Unlock()
	defer func() {
		svc.mu.Lock()
		svc.policyDAG = savedDAG
		svc.mu.Unlock()
	}()
	_, _, _, denied, _, _, err := svc.evaluateAdjudicationPolicy(AdjudicateInput{}, "finance", nil)
	if !denied || err == nil {
		t.Fatalf("expected nil PolicyDAG in evaluateAdjudicationPolicy to fail closed, got denied=%v err=%v", denied, err)
	}
	if !svc.checkCitedFragmentsPolicyDeniedWithSnapshot("finance", snapSecretClass, step, princ, nil) {
		t.Fatal("expected nil PolicyDAG in checkCitedFragmentsPolicyDeniedWithSnapshot to fail closed")
	}

	// 5. Boot-time resolveInitialPolicyDAG MUST enforce ProvePolicyDAGLevelIsolation and DetectPolicyConflicts.
	if _, err := resolveInitialPolicyDAG(svc.DB(), "", []string{
		`permit(P, "read", R) :- requested_action(P, "read", R), !forbid(P, "read", R).`,
	}); err == nil {
		t.Fatal("expected resolveInitialPolicyDAG to reject permit rule missing level_ok(P, R)")
	}
	if _, err := resolveInitialPolicyDAG(svc.DB(), "", append([]string{
		`permit(P, "sell", R) :- requested_action(P, "sell", R), level_ok(P, R).`,
	}, policy.DefaultPolicyDAGRules...)); err == nil {
		t.Fatal("expected resolveInitialPolicyDAG to reject conflicting permit rule bypassing !forbid")
	}
}

func TestSection14CommittedRuleRefsAndConsensusPolicyEdge(t *testing.T) {
	ctx := context.Background()
	svc, _ := newTestMemoryService(t)
	rules := append(append([]string(nil), policy.DefaultPolicyDAGRules...),
		`forbid(P, "disclose", R) :- requested_action(P, "disclose", R), resource_shard(R, "pii"), active_jurisdiction("EU").`,
	)
	dag, err := svc.CommitPolicy(ctx, CommitPolicyInput{
		Name:              "eu-policy",
		Rules:             rules,
		Jurisdiction:      "EU",
		DomainInheritance: map[string]string{"EU": "EU-GDPR"},
	})
	if err != nil {
		t.Fatalf("CommitPolicy: %v", err)
	}
	edge := dag.InheritanceEdge()
	if edge == nil || edge.Jurisdiction != "EU" || edge.DomainInheritance["EU"] != "EU-GDPR" {
		t.Fatalf("expected populated InheritanceEdge metadata, got %+v", edge)
	}
	if edge.Timestamp != 0 || edge.BlockHeight != 0 {
		t.Fatalf("expected zero consensus time/height when unanchored (no wall-clock leak), got ts=%d h=%d", edge.Timestamp, edge.BlockHeight)
	}
	if len(dag.Jurisdictions()) != 1 || dag.Jurisdictions()[0] != "EU" {
		t.Fatalf("expected EU jurisdiction subgraph, got %v", dag.Jurisdictions())
	}

	// Real __policies__ fragment refs must be persisted and bound inside PolicyDAGProof.
	polFrags, err := svc.DB().ListFragments(PoliciesShard)
	if err != nil {
		t.Fatalf("ListFragments(__policies__): %v", err)
	}
	ruleFragSeqs := make(map[string]int64)
	for _, f := range polFrags {
		var rec struct {
			Kind     string `json:"kind"`
			RuleHash string `json:"ruleHash"`
		}
		if json.Unmarshal(f.Data, &rec) == nil && rec.Kind == "mangle-policy-rule" && rec.RuleHash != "" {
			ruleFragSeqs[rec.RuleHash] = f.Seq
		}
	}
	if len(ruleFragSeqs) < len(rules) {
		t.Fatalf("expected >= %d mangle-policy-rule fragments in __policies__, got %d", len(rules), len(ruleFragSeqs))
	}

	princ := policy.Principal{Type: "Agent", ID: "alice", Level: 50}
	res := policy.Resource{Type: "Fragment", ID: "pii#1", Shard: "pii", Level: 25, Class: "fact"}
	proof, ok, err := dag.EvaluateAndProveWithContext(princ, "read", res, map[string]string{"jurisdiction": "EU"})
	if err != nil || !ok || proof == nil {
		t.Fatalf("expected EU read allowed, got ok=%v err=%v", ok, err)
	}
	for rh, inc := range proof.Rules {
		if inc.FragmentRef == nil || inc.FragmentRef.Shard != PoliciesShard || inc.FragmentRef.Seq != ruleFragSeqs[rh] {
			t.Fatalf("expected proof rule %s FragmentRef=%s#%d, got %+v", rh, PoliciesShard, ruleFragSeqs[rh], inc.FragmentRef)
		}
	}
	if err := policy.VerifyPolicyDAGProof(proof, dag.RootHex(), princ, "read", res); err != nil {
		t.Fatalf("VerifyPolicyDAGProof: %v", err)
	}

	// Reloading from __policies__ MUST restore exact RootHex, RuleRefs, and InheritanceEdge.
	reloaded, err := resolveInitialPolicyDAG(svc.DB(), "", nil)
	if err != nil {
		t.Fatalf("resolveInitialPolicyDAG(reload): %v", err)
	}
	if reloaded.RootHex() != dag.RootHex() || reloaded.InheritanceEdge() == nil || reloaded.InheritanceEdge().EdgeHash != edge.EdgeHash {
		t.Fatalf("expected reloaded PolicyDAG to match RootHex & InheritanceEdge, got root=%s edge=%+v", reloaded.RootHex(), reloaded.InheritanceEdge())
	}
}
