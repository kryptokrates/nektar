package judge

import (
	"context"
	"encoding/hex"
	"strings"
	"testing"

	ec "github.com/bsv-blockchain/go-sdk/primitives/ec"

	"github.com/kryptokrates/nektar-core/core"
	"github.com/kryptokrates/nektar-core/protocol"
	"github.com/kryptokrates/nektar/internal/reasoning"
	"github.com/kryptokrates/nektar/internal/verifycore"
)

func TestS16_QueryFactsCommittedInInputDigestAndTamperRejected(t *testing.T) {
	ctx := context.Background()
	svc, _ := newTestMemoryService(t)

	if _, err := svc.AssertFact(ctx, AssertFactInput{
		Shard: "s16-qf",
		Atoms: []string{`limit("eur", 500)`},
	}); err != nil {
		t.Fatalf("AssertFact: %v", err)
	}
	if _, err := svc.CommitRules(ctx, CommitRulesInput{
		Shard: "s16-qf",
		Rules: []string{`allow_pay(Tx) :- input_amount(Tx, Amt), limit("eur", Max), :le(Amt, Max).`},
	}); err != nil {
		t.Fatalf("CommitRules: %v", err)
	}

	res, err := svc.Adjudicate(ctx, AdjudicateInput{
		Shard:      "s16-qf",
		QueryAtom:  `allow_pay("tx42")`,
		QueryFacts: []string{`input_amount("tx42", 250)`},
	})
	if err != nil || res.Verdict != protocol.VerdictProven {
		t.Fatalf("Adjudicate with QueryFacts failed: res=%+v err=%v", res, err)
	}
	if len(res.Bundle.QueryFacts) != 1 || res.Bundle.QueryFacts[0] != `input_amount("tx42",250)` {
		t.Fatalf("expected Bundle.QueryFacts populated with canonical atom, got %v", res.Bundle.QueryFacts)
	}

	ver, err := verifycore.VerifyAuditBundle(ctx, res.Bundle, verifycore.AuditVerifyOptions{
		OfflineStructural:        true,
		AllowUnanchored:          true,
		RequireStateReachability: true,
	})
	if err != nil || !ver.OK || !ver.CausalLinksVerified || !ver.StateReachabilityVerified {
		t.Fatalf("VerifyAuditBundle(valid QueryFacts) failed: ver=%+v err=%v", ver, err)
	}

	// Adversarial tamper 1: mutate QueryFacts in AuditBundle -> InputDigest MUST fail closed.
	tampered := *res.Bundle
	tampered.QueryFacts = []string{`input_amount("tx42", 251)`}
	tampered.BundleHash, _ = verifycore.ComputeAuditBundleHash(tampered)
	if vBad, _ := verifycore.VerifyAuditBundle(ctx, &tampered, verifycore.AuditVerifyOptions{
		OfflineStructural: true,
		AllowUnanchored:   true,
	}); vBad == nil || vBad.OK {
		t.Fatalf("expected mutated QueryFacts to fail InputDigest verification, got %+v", vBad)
	}

	// Adversarial tamper 2: strip QueryFacts entirely -> InputDigest MUST fail closed.
	stripped := *res.Bundle
	stripped.QueryFacts = nil
	stripped.BundleHash, _ = verifycore.ComputeAuditBundleHash(stripped)
	if vStrip, _ := verifycore.VerifyAuditBundle(ctx, &stripped, verifycore.AuditVerifyOptions{
		OfflineStructural: true,
		AllowUnanchored:   true,
	}); vStrip == nil || vStrip.OK {
		t.Fatalf("expected stripped QueryFacts to fail InputDigest verification, got %+v", vStrip)
	}
}

func TestS16_AsyncV3DelegationCausalChainAndStateReachability(t *testing.T) {
	ctx := context.Background()
	svc, _ := newTestMemoryService(t)

	if _, err := svc.AssertFact(ctx, AssertFactInput{
		Shard: "s16-chain",
		Atoms: []string{`sub_check_ok("deal1")`, `parent_eligible("deal1")`},
	}); err != nil {
		t.Fatalf("AssertFact: %v", err)
	}
	if _, err := svc.CommitRules(ctx, CommitRulesInput{
		Shard: "s16-chain",
		Rules: []string{
			`sub_approved(D) :- sub_check_ok(D).`,
			`final_approved(D) :- parent_eligible(D), sub_check_ok(D).`,
		},
	}); err != nil {
		t.Fatalf("CommitRules: %v", err)
	}

	// Step 1: Sub-agent adjudicates (Seq == 1) and signs async v3 Delegation BEFORE parent runs.
	subRes, err := svc.Adjudicate(ctx, AdjudicateInput{
		Shard:     "s16-chain",
		QueryAtom: `sub_approved("deal1")`,
	})
	if err != nil || subRes.Verdict != protocol.VerdictProven {
		t.Fatalf("sub Adjudicate: res=%+v err=%v", subRes, err)
	}
	subRcptHash, err := reasoning.ReceiptHash(subRes.Receipt)
	if err != nil {
		t.Fatal(err)
	}

	subPriv, err := ec.NewPrivateKey()
	if err != nil {
		t.Fatal(err)
	}
	subPub := hex.EncodeToString(subPriv.PubKey().Compressed())
	subDecision := `sub_approved("deal1"):PROVEN`
	v3Dig := reasoning.DelegationDigestV3(subPub, subDecision, subRes.Transition.PostStateRoot, subRcptHash)
	v3Sig, err := subPriv.Sign(v3Dig)
	if err != nil {
		t.Fatal(err)
	}
	v3Del := reasoning.Delegation{
		Version:           3,
		Delegator:         subPub,
		Decision:          subDecision,
		Signature:         core.ToHex(v3Sig.Serialize()),
		SubTransitionHash: subRes.Transition.PostStateRoot,
		SubReceiptHash:    subRcptHash,
	}

	// Invalid causalParentDecisions or invalid v3 signature MUST fail BEFORE advancing shard Seq!
	if _, err := svc.Adjudicate(ctx, AdjudicateInput{
		Shard:                 "s16-chain",
		QueryAtom:             `final_approved("deal1")`,
		CausalParentDecisions: []string{"not-valid-hex"},
	}); err == nil {
		t.Fatal("expected invalid causalParentDecisions hex to fail closed")
	}
	badDel := v3Del
	badDel.Decision = "tampered"
	if _, err := svc.Adjudicate(ctx, AdjudicateInput{
		Shard:       "s16-chain",
		QueryAtom:   `final_approved("deal1")`,
		Delegations: []reasoning.Delegation{badDel},
	}); err == nil {
		t.Fatal("expected invalid v3 delegation signature to fail closed")
	}
	chainAfterReject, err := svc.ListAdjudicationTransitions("s16-chain")
	if err != nil || len(chainAfterReject) != 1 {
		t.Fatalf("expected failed s16 inputs not to advance transition chain (got len=%d err=%v)", len(chainAfterReject), err)
	}

	// Step 2: Parent adjudicates (Seq == 2) referencing sub-decision via v3 Delegation + CausalParentDecisions.
	parentRes, err := svc.Adjudicate(ctx, AdjudicateInput{
		Shard:                 "s16-chain",
		QueryAtom:             `final_approved("deal1")`,
		Delegations:           []reasoning.Delegation{v3Del},
		CausalParentDecisions: []string{subRes.Transition.PostStateRoot},
	})
	if err != nil || parentRes.Verdict != protocol.VerdictProven {
		t.Fatalf("parent Adjudicate: res=%+v err=%v", parentRes, err)
	}
	if parentRes.Transition.Seq != 2 {
		t.Fatalf("expected parent Seq=2, got %d", parentRes.Transition.Seq)
	}
	if len(parentRes.Transition.DelegationsDigest) != 64 || len(parentRes.Transition.CausalLinksDigest) != 64 {
		t.Fatalf("expected committed DelegationsDigest & CausalLinksDigest on Transition, got del=%q causal=%q",
			parentRes.Transition.DelegationsDigest, parentRes.Transition.CausalLinksDigest)
	}

	roles := make(map[protocol.CausalRole]int)
	for _, cl := range parentRes.CausalLinks {
		roles[cl.Role]++
	}
	for _, wantRole := range []protocol.CausalRole{
		protocol.CausalRolePriorDecision,
		protocol.CausalRoleDelegation,
		protocol.CausalRolePremise,
		protocol.CausalRoleInferenceStep,
	} {
		if roles[wantRole] == 0 {
			t.Fatalf("expected CausalLinks to include role %q, got %+v", wantRole, parentRes.CausalLinks)
		}
	}

	// Full offline verification with RequireStateReachability=true MUST pass.
	ver, err := verifycore.VerifyAuditBundle(ctx, parentRes.Bundle, verifycore.AuditVerifyOptions{
		OfflineStructural:        true,
		AllowUnanchored:          true,
		RequireStateReachability: true,
	})
	if err != nil || !ver.OK || !ver.StateReachabilityVerified || !ver.CausalLinksVerified || ver.DelegationsVerified != 1 {
		t.Fatalf("VerifyAuditBundle(parent s16) failed: ver=%+v err=%v", ver, err)
	}

	// Adversarial tamper A: Strip AdjudicationChain on Seq == 2.
	noChain := *parentRes.Bundle
	noChain.AdjudicationChain = nil
	noChain.BundleHash, _ = verifycore.ComputeAuditBundleHash(noChain)
	if vStrict, _ := verifycore.VerifyAuditBundle(ctx, &noChain, verifycore.AuditVerifyOptions{
		OfflineStructural:        true,
		AllowUnanchored:          true,
		RequireStateReachability: true,
	}); vStrict == nil || vStrict.OK {
		t.Fatalf("expected stripped AdjudicationChain on Seq=2 to fail under RequireStateReachability, got %+v", vStrict)
	}
	vSoft, err := verifycore.VerifyAuditBundle(ctx, &noChain, verifycore.AuditVerifyOptions{
		OfflineStructural: true,
		AllowUnanchored:   true,
	})
	if err != nil || !vSoft.OK || vSoft.StateReachabilityVerified || !vSoft.AttestationOnly || !strings.Contains(vSoft.HonestyNote, "AdjudicationChain omitted") {
		t.Fatalf("expected stripped AdjudicationChain default mode to downgrade honestly to AttestationOnly, got %+v err=%v", vSoft, err)
	}

	// Adversarial tamper B: Tamper CausalLinks -> CausalLinksDigest MUST fail closed.
	tampCausal := *parentRes.Bundle
	tampCausal.CausalLinks = append([]protocol.CausalLink(nil), parentRes.Bundle.CausalLinks...)
	tampCausal.CausalLinks[0].Ref = "forged-ref"
	tampCausal.BundleHash, _ = verifycore.ComputeAuditBundleHash(tampCausal)
	if vBad, _ := verifycore.VerifyAuditBundle(ctx, &tampCausal, verifycore.AuditVerifyOptions{
		OfflineStructural: true,
		AllowUnanchored:   true,
	}); vBad == nil || vBad.OK {
		t.Fatalf("expected tampered CausalLinks to fail closed, got %+v", vBad)
	}

	// Adversarial tamper C: Inject forged delegation entry in CausalityTrail -> MUST fail closed.
	forgedTrail := *parentRes.Bundle
	forgedTrail.CausalityTrail = append(append([]string(nil), parentRes.Bundle.CausalityTrail...), "delegation:02deadbeef00000000000000000000000000000000000000000000000000000000:fake")
	forgedTrail.BundleHash, _ = verifycore.ComputeAuditBundleHash(forgedTrail)
	if vBad, _ := verifycore.VerifyAuditBundle(ctx, &forgedTrail, verifycore.AuditVerifyOptions{
		OfflineStructural: true,
		AllowUnanchored:   true,
	}); vBad == nil || vBad.OK {
		t.Fatalf("expected forged delegation entry in CausalityTrail to fail closed, got %+v", vBad)
	}
}
