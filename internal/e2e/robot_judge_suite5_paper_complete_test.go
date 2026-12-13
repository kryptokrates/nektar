package e2e_test

import (
	"bytes"
	"context"
	"encoding/hex"
	"encoding/json"
	"strings"
	"testing"

	ec "github.com/bsv-blockchain/go-sdk/primitives/ec"

	"github.com/kryptokrates/nektar/internal/core"
	"github.com/kryptokrates/nektar/internal/lattice"
	"github.com/kryptokrates/nektar/internal/memory"
	"github.com/kryptokrates/nektar/internal/policy"
	"github.com/kryptokrates/nektar/internal/reasoning"
	"github.com/kryptokrates/nektar/internal/render"
	"github.com/kryptokrates/nektar/internal/verdictstore"
	"github.com/kryptokrates/nektar/internal/verifycore"
)

// Flagship Suite 5 — 100% Non-ZK arXiv:2506.13246v1 + Google Mangle + LightBSV End-to-End Proof Suite.
func TestSuite5PaperCompleteMangleAndLightBSV(t *testing.T) {
	ctx := context.Background()
	svc, _ := newRobotJudgeNode(t)

	// 1. Mint genuine LightBSV bfinger SPV handle & configure GGM Domain Dominance DAG (finance -> finance/treasury).
	fp, err := svc.PublishBfingerHandle(ctx, "judge-v5@nektar.run")
	if err != nil {
		t.Fatalf("PublishBfingerHandle: %v", err)
	}
	if err := svc.SetDomainHierarchy("treasury", []lattice.DomainEdge{
		{Parent: "finance", Child: "finance/treasury"},
	}); err != nil {
		t.Fatalf("SetDomainHierarchy: %v", err)
	}

	// 2. Commit multi-entity EDB facts at L25 (separate fragments per entity!) + L80 restricted fact in child domain `finance/treasury` + AORG Refines delta!
	if _, err := svc.AssertFact(ctx, memory.AssertFactInput{
		Shard: "treasury", Tier: 25, Domain: "finance",
		Atoms: []string{`spend_event("agent-secret-99", 999999)`},
	}); err != nil {
		t.Fatalf("AssertFact(other entity L25): %v", err)
	}
	f1, err := svc.AssertFact(ctx, memory.AssertFactInput{
		Shard: "treasury", Tier: 25, Domain: "finance",
		Atoms: []string{
			`spend_event("agent-1", 1800)`,
			`spend_event("agent-1", 2400)`,
			`daily_cap("agent-1", 5000)`,
		},
		Assertions: []core.CanonicalAssertion{{
			ID:          "A501",
			Subject:     "agent-1",
			SubjectType: "agent",
			Predicate:   "favourite_phone",
			Object:      "Hardware Signer",
			ObjectType:  "device",
			Polarity:    "affirmative",
			EvidenceRef: "E501",
		}},
	})
	if err != nil {
		t.Fatalf("AssertFact(L25): %v", err)
	}
	if _, err := svc.AssertFact(ctx, memory.AssertFactInput{
		Shard: "treasury", Tier: 80, Domain: "finance/treasury",
		Atoms: []string{`exec_signoff("agent-1", 808080)`},
		Refines: []core.RefinementEdge{{
			Kind:        core.RefinementDerivedFrom,
			TargetShard: "treasury",
			TargetSeq:   f1.Seq,
		}},
	}); err != nil {
		t.Fatalf("AssertFact(L80 Refines): %v", err)
	}

	// 3. Commit Mangle `|>` aggregation + `!IDB` negation rules (verifying floats are statically rejected!).
	if _, err := svc.CommitRules(ctx, memory.CommitRulesInput{
		Shard: "treasury", Tier: 25, Domain: "finance",
		Rules: []string{`bad_float(X) :- :float:plus(1.5, 2.5, X).`},
	}); err == nil {
		t.Fatal("SECURITY FAILURE: non-deterministic IEEE-754 float built-in was not rejected!")
	}
	if _, err := svc.CommitRules(ctx, memory.CommitRulesInput{
		Shard: "treasury", Tier: 25, Domain: "finance",
		Rules: []string{
			`agent_total(A, Sum) :- spend_event(A, Amt) |> do fn:group_by(A), let Sum = fn:sum(Amt).`,
			`over_cap(A) :- agent_total(A, Sum), daily_cap(A, Cap), :gt(Sum, Cap).`,
		},
	}); err != nil {
		t.Fatalf("CommitRules(L25 |> + !IDB): %v", err)
	}
	if _, err := svc.CommitRules(ctx, memory.CommitRulesInput{
		Shard: "treasury", Tier: 80, Domain: "finance/treasury",
		Rules: []string{
			`payout_cleared(A) :- exec_signoff(A, _), !over_cap(A).`,
		},
	}); err != nil {
		t.Fatalf("CommitRules(L80): %v", err)
	}

	// 4. Issue parent-domain ("finance") L80 KeyRing, verify bbox & bsecret vault round-trips, and build BRC-93 Delegation chain!
	krL80, err := svc.IssueKeyRing(ctx, lattice.KeyRingRequest{
		PrincipalPubHex: svc.Chain().IdentityPubHex(),
		Grants: []lattice.KeyRingGrantRequest{{
			Shard:          "treasury",
			MinEpoch:       1,
			MaxEpoch:       2,
			AllowedTiers:   []int{0, 25, 80},
			AllowedDomains: []string{"finance"}, // unlocks child `finance/treasury` via GGM Domain Dominance DAG!
		}},
	})
	if err != nil {
		t.Fatalf("IssueKeyRing: %v", err)
	}
	secBytes, err := svc.VaultKeyRingBsecret(ctx, krL80)
	if err != nil {
		t.Fatalf("VaultKeyRingBsecret: %v", err)
	}
	krRestored, err := svc.RestoreKeyRingBsecret(ctx, secBytes)
	if err != nil || krRestored.ClearanceRoot != krL80.ClearanceRoot {
		t.Fatalf("RestoreKeyRingBsecret failed: %v", err)
	}

	delPriv, _ := ec.NewPrivateKey()
	delPubHex := hex.EncodeToString(delPriv.PubKey().Compressed())
	delDecision := `delegate:payout("agent-1")`
	expectedAnswer := `PROVEN: payout_cleared("agent-1")`
	delSig, err := delPriv.Sign(reasoning.DelegationDigestV2(delPubHex, delDecision, expectedAnswer))
	if err != nil {
		t.Fatal(err)
	}
	del := reasoning.Delegation{
		Version:   2,
		Delegator: delPubHex,
		Decision:  delDecision,
		Signature: hex.EncodeToString(delSig.Serialize()),
	}
	liftedAssert, _ := render.GroundAtomToAssertion(`payout_cleared("agent-1")`, "treasury")

	// 5. Adjudicate with Anchor=true, MaxDisclosedTier=25, BRC-93 Delegation, and §18 closed-grammar PresentationPlan!
	maxTier := 25
	res, err := svc.Adjudicate(ctx, memory.AdjudicateInput{
		Shard:            "treasury",
		QueryAtom:        `payout_cleared("agent-1")`,
		KeyRing:          krRestored,
		MaxDisclosedTier: &maxTier,
		Delegations:      []reasoning.Delegation{del},
		Anchor:           true,
		PresentationPlan: &render.PresentationPlan{
			Sections: []render.PlanSection{{
				Heading: "Summary",
				Blocks: []render.PlanBlock{
					{Kind: "transition", Text: "Based on the verified record:"},
					{Kind: "assertion", AssertionID: liftedAssert.ID},
				},
			}},
		},
	})
	if err != nil || res.Verdict != core.VerdictProven || res.Bundle == nil {
		t.Fatalf("Adjudicate failed: res=%+v err=%v", res, err)
	}
	if !res.PartiallyRedacted || res.DerivedTier != 80 || res.AuthzReceipt == nil {
		t.Fatalf("expected DerivedTier=80, PartiallyRedacted=true, AuthzReceipt!=nil, got %+v", res)
	}
	rawBundleJSON, _ := json.Marshal(res.Bundle)
	// Zero-leakage check 1: sibling entity "agent-secret-99" MUST NOT appear anywhere in .receipt.json!
	if bytes.Contains(rawBundleJSON, []byte("agent-secret-99")) {
		t.Fatal("PRIVACY LEAK: ABoxPrefixSliceProof leaked unrelated entity agent-secret-99 into .receipt.json!")
	}
	// Zero-leakage check 2: L80 secret argument "808080" MUST NOT appear in plaintext inside redacted .receipt.json!
	if bytes.Contains(rawBundleJSON, []byte("808080")) {
		t.Fatal("PRIVACY LEAK: L80 plaintext 808080 leaked into MaxDisclosedTier=25 .receipt.json!")
	}

	// 6A. Public offline verification (without L80 KeyRing) -> honest PARTIALLY_REDACTED_ATTESTATION + verified bfinger + azr\x01 (CompiledOutput withheld so L80 never leaks!).
	verPublic, err := verifycore.VerifyAuditBundle(ctx, res.Bundle, verifycore.AuditVerifyOptions{
		Tracker: svc.Chain().Tracker(),
	})
	if err != nil || !verPublic.OK || !verPublic.PartiallyRedacted || !verPublic.AttestationOnly ||
		!verPublic.HandleVerified || !verPublic.AuthzReceiptVerified || !verPublic.AdjudicationVerified {
		t.Fatalf("public VerifyAuditBundle unexpected: %+v err=%v", verPublic, err)
	}
	if verPublic.SignerHandle != fp.Handle {
		t.Fatalf("expected offline verified bfinger handle %q, got %q", fp.Handle, verPublic.SignerHandle)
	}

	// 6B. Auditor holding L80 KeyRing + GGM manifests replays the full `|>` + `!IDB` derivation 100% trustlessly offline!
	manifests, err := svc.BuildGGMManifests(ctx, "treasury")
	if err != nil {
		t.Fatal(err)
	}
	verFull, err := verifycore.VerifyAuditBundle(ctx, res.Bundle, verifycore.AuditVerifyOptions{
		Tracker:             svc.Chain().Tracker(),
		DisclosureKeyRing:   krRestored,
		DisclosureManifests: manifests,
	})
	if err != nil || !verFull.OK || verFull.PartiallyRedacted || verFull.AttestationOnly || verFull.DerivationsVerified < 1 {
		t.Fatalf("L80 DisclosureKeyRing VerifyAuditBundle failed full replay: %+v err=%v", verFull, err)
	}

	// 6C. Unredacted L25 query with closed-grammar §18 PresentationPlan -> CompiledOutput + topological OutputDAG + terminal ECDSA verified offline!
	resRender, err := svc.Adjudicate(ctx, memory.AdjudicateInput{
		Shard:     "treasury",
		QueryAtom: `favourite_phone("agent-1", "Hardware Signer")`,
		KeyRing:   krRestored,
		PresentationPlan: &render.PresentationPlan{
			Sections: []render.PlanSection{{
				Heading: "Summary",
				Blocks: []render.PlanBlock{
					{Kind: "transition", Text: "Based on the verified record:"},
					{Kind: "assertion", AssertionID: "A501", TemplateID: "en.possessive_pref.v1"},
				},
			}},
		},
	})
	if err != nil || resRender.CompiledOutput == nil || resRender.CompiledOutput.OutputDAG == nil {
		t.Fatalf("expected CompiledOutput + §18 OutputDAG on L25 assertion query, got %+v err=%v", resRender, err)
	}
	verRender, err := verifycore.VerifyAuditBundle(ctx, resRender.Bundle, verifycore.AuditVerifyOptions{
		Tracker:         svc.Chain().Tracker(),
		AllowUnanchored: true,
	})
	if err != nil || !verRender.OK || !verRender.CompiledOutputVerified || !verRender.HandleVerified {
		t.Fatalf("VerifyAuditBundle (§18 OutputDAG) failed: %+v err=%v", verRender, err)
	}

	// 7. Portable InstanceDAG (§17) export + standalone offline verification!
	instBundle, err := svc.InstanceDAGWithOptions(ctx, "treasury", memory.InstanceDAGOptions{
		Predicates: []string{"spend_event"},
	}, policy.Principal{})
	if err != nil {
		t.Fatalf("InstanceDAGWithOptions: %v", err)
	}
	if err := verifycore.VerifyInstanceDAGSigned(instBundle); err != nil || len(instBundle.Vertices) < 1 {
		t.Fatalf("VerifyInstanceDAGSigned failed: vertices=%d err=%v", len(instBundle.Vertices), err)
	}

	// 8. Real L1 NektarAutomaton Rúnar Covenant: Deploy -> Step (fed by signed Verdict) -> Halt on BSV!
	autoRec, err := svc.DeployAutomaton(ctx, memory.DeployAutomatonInput{
		ID:           "suite5-treasury-dfa",
		Shard:        "treasury",
		InitialState: "AWAITING_CLEARANCE",
		FinalStates:  []string{"DISBURSED"},
		Rules: []memory.AutomatonRuleSpec{{
			FromState: "AWAITING_CLEARANCE",
			Symbol:    "PROVEN:payout_cleared",
			ToState:   "DISBURSED",
		}},
	})
	if err != nil || autoRec.TxID == "" {
		t.Fatalf("DeployAutomaton L1 failed: rec=%+v err=%v", autoRec, err)
	}
	autoStepped, err := svc.StepAutomatonWithVerdict(ctx, memory.StepAutomatonInput{
		ID:         "suite5-treasury-dfa",
		Symbol:     "PROVEN:payout_cleared",
		Transition: res.Transition,
	})
	if err != nil || autoStepped.TxID == "" || autoStepped.TxID == autoRec.TxID || autoStepped.CurrentLabel != "DISBURSED" {
		t.Fatalf("StepAutomatonWithVerdict L1 failed: rec=%+v err=%v", autoStepped, err)
	}
	autoHalted, err := svc.HaltAutomaton(ctx, "suite5-treasury-dfa")
	if err != nil || !autoHalted.Halted || autoHalted.TxID == "" || autoHalted.TxID == autoStepped.TxID {
		t.Fatalf("HaltAutomaton L1 failed: rec=%+v err=%v", autoHalted, err)
	}

	// 9. Real L1 DisclosureSale fair exchange + SPV BRC-105 + ls_nektar overlay carrier publication!
	vs, err := verdictstore.New(svc, verdictstore.Config{VerdictPriceSats: 40})
	if err != nil {
		t.Fatal(err)
	}
	listing, err := vs.PublishLawBook(ctx, verdictstore.PublishLawBookInput{
		Shard:     "treasury",
		Title:     "Suite 5 Treasury Law Book",
		PriceSats: 600,
		KeyRing:   krRestored,
	})
	if err != nil || listing.SellerHandle != fp.Handle {
		t.Fatalf("PublishLawBook: listing=%+v err=%v", listing, err)
	}
	buyerPriv, _ := ec.NewPrivateKey()
	order, err := vs.CreateOrder(ctx, verdictstore.CreateOrderInput{
		ListingID:   listing.ID,
		BuyerPubHex: hex.EncodeToString(buyerPriv.PubKey().Compressed()),
	})
	if err != nil {
		t.Fatal(err)
	}
	funded, err := vs.FundOrderEscrow(ctx, order.OrderID)
	if err != nil {
		t.Fatalf("FundOrderEscrow: %v", err)
	}
	unlocked, err := vs.CompleteOrderAndUnlock(ctx, verdictstore.CompleteOrderInput{
		OrderID:       order.OrderID,
		EscrowBeefHex: funded.EscrowBeefHex,
		EscrowVout:    funded.EscrowVout,
	})
	if err != nil || unlocked.BuyTxID == "" || !unlocked.Verified.OK || !unlocked.Verified.HandleVerified {
		t.Fatalf("CompleteOrderAndUnlock L1 DisclosureSale failed: %+v err=%v", unlocked, err)
	}
	replayZip, err := verifycore.ReplayQueryAgainstLawBookZip(unlocked.ZipBytes, `payout_cleared("agent-1")`, listing.SellerPub)
	if err != nil || !strings.EqualFold(replayZip.Verdict, "PROVEN") {
		t.Fatalf("ReplayQueryAgainstLawBookZip failed: %+v err=%v", replayZip, err)
	}
	if _, _, relBeef, err := svc.PublishLawBookReleaseCarrier(ctx, "treasury", 600); err != nil || len(relBeef) == 0 {
		t.Fatalf("PublishLawBookReleaseCarrier: %v", err)
	}
	if _, _, headBeef, err := svc.PublishAdjudicationHeadCarrier(ctx, "treasury"); err != nil || len(headBeef) == 0 {
		t.Fatalf("PublishAdjudicationHeadCarrier: %v", err)
	}
}
