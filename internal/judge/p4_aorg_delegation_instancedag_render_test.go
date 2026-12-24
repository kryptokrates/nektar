package judge

import (
	"context"
	"strings"
	"testing"

	ec "github.com/bsv-blockchain/go-sdk/primitives/ec"

	"github.com/kryptokrates/nektar-core/core"
	"github.com/kryptokrates/nektar/internal/policy"
	"github.com/kryptokrates/nektar/internal/reasoning"
	"github.com/kryptokrates/nektar/internal/render"
	"github.com/kryptokrates/nektar/internal/verifycore"

	"github.com/kryptokrates/nektar-core/protocol"
)

func TestP4_AORGDeltasDLLiteAxiomsDelegationAndInstanceDAGOfflineVerify(t *testing.T) {
	ctx := context.Background()
	svc, _ := newTestMemoryService(t)

	// 1. AssertFact v1 on logical Git path + CodePin, then update v2 on the SAME logical path -> must emit DeltaPatchHash!
	pin := core.CodePinRef{
		RepoID:    "github.com/kryptokrates/nektar",
		CommitSHA: strings.Repeat("a", 40),
		RelPath:   "contracts/escrow.go",
		SymbolID:  "ReleaseEscrow",
		ASTHash:   strings.Repeat("b", 64),
		Language:  "go",
	}
	c1, err := svc.AssertFact(ctx, AssertFactInput{
		Shard:    "onto",
		Path:     "facts/entity_alice.json",
		Atoms:    []string{`rdf_type("alice", "SeniorApprover")`},
		CodePins: []core.CodePinRef{pin},
	})
	if err != nil {
		t.Fatalf("AssertFact(v1): %v", err)
	}
	c2, err := svc.AssertFact(ctx, AssertFactInput{
		Shard: "onto",
		Path:  "facts/entity_alice.json",
		Atoms: []string{`rdf_type("alice", "SeniorApprover")`, `active_officer("alice")`},
		Refines: []core.RefinementEdge{{
			TargetShard: "onto",
			TargetSeq:   c1.Seq,
			TargetHDP:   c1.HDP,
			TargetLeaf:  c1.Leaf,
			Kind:        core.RefinementDerivedFrom,
			Reason:      "add active_officer status",
		}},
	})
	if err != nil {
		t.Fatalf("AssertFact(v2): %v", err)
	}
	if c2.DeltaPatchHash == "" {
		t.Fatalf("expected memrepo ComputeDelta DeltaPatchHash on path update, got %+v", c2)
	}

	// 2. Commit DL-Lite SubClassOf axiom (`SeniorApprover subClassOf Approver`) + domain rule!
	if _, err := svc.CommitRules(ctx, CommitRulesInput{
		Shard: "onto",
		Axioms: []reasoning.OntologyAxiom{{
			Kind:    reasoning.AxiomSubClassOf,
			Subject: "SeniorApprover",
			Object:  "Approver",
		}},
		Rules: []string{
			`authorized_approver(X) :- rdf_type(X, "Approver"), active_officer(X).`,
		},
		Anchor: true,
	}); err != nil {
		t.Fatalf("CommitRules(Axioms): %v", err)
	}

	// 3. Export §17 InstanceDAG for predicate `active_officer` -> must include v0.4 JSON LawBookFactPayload vertex,
	//    upward AORG premise ancestor c1, scoped Rules, and pass pure offline verifycore.VerifyInstanceDAGSigned!
	idag, err := svc.InstanceDAGWithOptions(ctx, "onto", InstanceDAGOptions{
		Predicates: []string{"active_officer"},
	}, policy.Principal{})
	if err != nil {
		t.Fatalf("InstanceDAGWithOptions: %v", err)
	}
	if len(idag.Vertices) < 2 || len(idag.ScopedRules) == 0 {
		t.Fatalf("expected >=2 vertices (c2 + upward premise c1) and scoped LawBook rules, got %+v", idag)
	}
	if err := verifycore.VerifyInstanceDAGSigned(idag); err != nil {
		t.Fatalf("verifycore.VerifyInstanceDAGSigned failed: %v", err)
	}

	// 4. §16 Multi-agent signed Delegation + CausalityTrail + §18 OutputDAG + Closed Discourse Grammar!
	delKey, _ := ec.NewPrivateKey()
	delPubHex := core.ToHex(delKey.PubKey().Compressed())
	delDecision := `delegate:approve("alice")`
	expectedAnswer := `PROVEN: authorized_approver("alice")`
	delSig, err := delKey.Sign(reasoning.DelegationDigestV2(delPubHex, delDecision, expectedAnswer))
	if err != nil {
		t.Fatalf("sign delegation: %v", err)
	}
	liftedAssert, _ := render.GroundAtomToAssertion(`authorized_approver("alice")`, "onto")
	delegation := reasoning.Delegation{
		Version:   2,
		Delegator: delPubHex,
		Decision:  delDecision,
		Signature: core.ToHex(delSig.Serialize()),
	}

	res, err := svc.Adjudicate(ctx, AdjudicateInput{
		Shard:       "onto",
		QueryAtom:   `authorized_approver("alice")`,
		Delegations: []reasoning.Delegation{delegation},
		PresentationPlan: &render.PresentationPlan{
			Sections: []render.PlanSection{{
				Heading: "Authorization Verdict",
				Blocks: []render.PlanBlock{
					{Kind: "transition", Text: "Based on the verified record:"},
					{Kind: "assertion", AssertionID: liftedAssert.ID},
				},
			}},
		},
	})
	if err != nil || res.Verdict != protocol.VerdictProven {
		t.Fatalf("Adjudicate with Delegation failed: res=%+v err=%v", res, err)
	}
	if len(res.CausalityTrail) < 3 || !strings.HasPrefix(res.CausalityTrail[0], "delegation:") {
		t.Fatalf("expected CausalityTrail with delegation + refines + premise + transition, got %v", res.CausalityTrail)
	}
	if res.CompiledOutput == nil || res.CompiledOutput.OutputDAG == nil || res.CompiledOutput.OutputDAG.SignatureHex == "" {
		t.Fatalf("expected signed §18 OutputDAG on CompiledOutput, got %+v", res.CompiledOutput)
	}
	ver, err := verifycore.VerifyAuditBundle(ctx, res.Bundle, verifycore.AuditVerifyOptions{
		OfflineStructural: true,
		AllowUnanchored:   true,
	})
	if err != nil || !ver.OK || !ver.CompiledOutputVerified {
		t.Fatalf("VerifyAuditBundle(Delegation + OutputDAG) failed: ver=%+v err=%v", ver, err)
	}
}

func TestP4_ClosedDiscourseGrammarPolarityDeonticAndOutputDAGInvariants(t *testing.T) {
	// 1. Digit-free factual smuggling ("Alice transferred ownership to Bob:") MUST be rejected by closed grammar!
	if err := render.ValidateTransitionText("Alice transferred ownership to Bob:"); err == nil {
		t.Fatal("SECURITY FAILURE: closed discourse-connector grammar accepted arbitrary digit-free factual claim!")
	}
	if err := render.ValidateTransitionText("Based on the verified record:"); err != nil {
		t.Fatalf("expected allowlisted discourse connector to pass: %v", err)
	}

	// 2. Polarity & Deontic inversion MUST be rejected by Registry.Execute (never rendering negative/prohibition as affirmative)!
	reg := render.DefaultRegistry()
	negAssert := protocol.NormalizeAssertion(protocol.CanonicalAssertion{
		ID:          "NEG1",
		Subject:     "Alice",
		SubjectType: "person",
		Predicate:   "favourite_phone",
		Object:      "iPhone 17",
		ObjectType:  "smartphone",
		Polarity:    "negative",
		Qualifiers:  []protocol.AssertionQualifier{{Key: "jurisdiction", Value: "ch"}},
	})
	if _, _, err := reg.Execute("en.possessive_pref.v1", negAssert); err == nil {
		t.Fatal("SECURITY FAILURE: affirmative template accepted negative-polarity assertion!")
	}
	outNeg := render.RenderDeterministic([]protocol.CanonicalAssertion{negAssert}, reg, 0, "")
	if !strings.Contains(outNeg.RenderedText, "[NOT]") || !strings.Contains(outNeg.RenderedText, "jurisdiction=ch") {
		t.Fatalf("expected [NOT] prefix and qualifier preservation, got %q", outNeg.RenderedText)
	}

	// 3. §18 OutputDAG cycle prohibition & omitted-premise detection!
	badCycle := &render.OutputDAG{
		Nodes: []render.OutputDAGNode{
			{ID: "N0", Kind: "edb_fact", Atom: `p("a")`, CommitmentHex: strings.Repeat("1", 64), TopoIndex: 0},
			{ID: "N1", Kind: "terminal_verdict", Atom: `q("a")`, CommitmentHex: strings.Repeat("2", 64), TopoIndex: 1},
		},
		Edges: []render.OutputDAGEdge{
			{FromID: "N1", ToID: "N0"}, // backward topological order / cycle violation!
		},
		TerminalNodeID:   "N1",
		DerivationDigest: strings.Repeat("2", 64),
	}
	if err := render.VerifyOutputDAG(badCycle, nil, "out"); err == nil {
		t.Fatal("SECURITY FAILURE: VerifyOutputDAG accepted backward premise-after-conclusion edge!")
	}
}

func TestSection18UniversalOutputDAGEmissionOnPlainProvenAndDeniedVerdicts(t *testing.T) {
	ctx := context.Background()
	svc, _ := newTestMemoryService(t)

	if _, err := svc.AssertFact(ctx, AssertFactInput{
		Shard: "s18",
		Atoms: []string{
			`role("alice", "trader")`,
			`limit("eur", 5000)`,
			`req("alice", "eur", 3000)`,
			`req("alice", "eur", 9000)`,
		},
	}); err != nil {
		t.Fatalf("AssertFact: %v", err)
	}
	if _, err := svc.CommitRules(ctx, CommitRulesInput{
		Shard: "s18",
		Tier:  0,
		Rules: []string{
			`forbid_spend(A, C, Amt) :- req(A, C, Amt), limit(C, Max), :gt(Amt, Max).`,
			`can_spend(A, C, Amt) :- req(A, C, Amt), role(A, "trader"), limit(C, Max), :le(Amt, Max).`,
		},
		Anchor: true,
	}); err != nil {
		t.Fatalf("CommitRules: %v", err)
	}

	// 1. Plain PROVEN adjudication (NO PresentationPlan, NO CanonicalAssertion JSON) MUST still emit signed §18 OutputDAG!
	resOk, err := svc.Adjudicate(ctx, AdjudicateInput{
		Shard:                "s18",
		QueryAtom:            `can_spend("alice", "eur", 3000)`,
		ProhibitionQueryAtom: `forbid_spend("alice", "eur", 3000)`,
	})
	if err != nil || resOk.Verdict != protocol.VerdictProven {
		t.Fatalf("Adjudicate(PROVEN): res=%+v err=%v", resOk, err)
	}
	if resOk.CompiledOutput == nil || resOk.CompiledOutput.OutputDAG == nil ||
		resOk.CompiledOutput.OutputDAG.TimestampMS <= 0 || resOk.CompiledOutput.OutputDAG.SignatureHex == "" {
		t.Fatalf("expected timestamped signed §18 OutputDAG on plain PROVEN verdict, got %+v", resOk.CompiledOutput)
	}
	verOk, err := verifycore.VerifyAuditBundle(ctx, resOk.Bundle, verifycore.AuditVerifyOptions{
		OfflineStructural: true,
		AllowUnanchored:   true,
	})
	if err != nil || !verOk.OK || !verOk.CompiledOutputVerified {
		t.Fatalf("VerifyAuditBundle(plain PROVEN OutputDAG) failed: ver=%+v err=%v", verOk, err)
	}

	// 2. Formal DENIED adjudication (prohibition entailed) MUST also emit signed [PROHIBITION] OutputDAG!
	resDeny, err := svc.Adjudicate(ctx, AdjudicateInput{
		Shard:                "s18",
		QueryAtom:            `can_spend("alice", "eur", 9000)`,
		ProhibitionQueryAtom: `forbid_spend("alice", "eur", 9000)`,
	})
	if err != nil || resDeny.Verdict != protocol.VerdictDenied {
		t.Fatalf("Adjudicate(DENIED): res=%+v err=%v", resDeny, err)
	}
	if resDeny.CompiledOutput == nil || resDeny.CompiledOutput.OutputDAG == nil ||
		!strings.Contains(resDeny.CompiledOutput.RenderedText, "[PROHIBITION]") ||
		resDeny.CompiledOutput.OutputDAG.TimestampMS <= 0 || resDeny.CompiledOutput.OutputDAG.SignatureHex == "" {
		t.Fatalf("expected signed [PROHIBITION] §18 OutputDAG on formal DENIED verdict, got %+v", resDeny.CompiledOutput)
	}
	verDeny, err := verifycore.VerifyAuditBundle(ctx, resDeny.Bundle, verifycore.AuditVerifyOptions{
		OfflineStructural: true,
		AllowUnanchored:   true,
	})
	if err != nil || !verDeny.OK || !verDeny.CompiledOutputVerified {
		t.Fatalf("VerifyAuditBundle(DENIED OutputDAG) failed: ver=%+v err=%v", verDeny, err)
	}
}
