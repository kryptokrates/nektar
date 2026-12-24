package verifycore

import (
	"strings"
	"testing"

	"github.com/kryptokrates/nektar-core/protocol"
	"github.com/kryptokrates/nektar/internal/reasoning"
)

func TestVerifyAuditCausalitySemanticsAndAdversarialRejections(t *testing.T) {
	pubA := "02" + strings.Repeat("a", 64)
	pubB := "03" + strings.Repeat("b", 64)
	subHash := strings.Repeat("1", 64)
	otherHash := strings.Repeat("9", 64)

	baseDel := reasoning.Delegation{
		Version:           3,
		Delegator:         pubA,
		Decision:          "approve",
		Signature:         "3006020101020101",
		SubTransitionHash: subHash,
	}
	delDig, err := reasoning.ComputeDelegationsDigest([]reasoning.Delegation{baseDel})
	if err != nil {
		t.Fatal(err)
	}

	// 1. Temporal closure violation on CausalLink (antecedent consensusTime > decision consensusTime) MUST fail.
	badTimeLinks := []protocol.CausalLink{{
		Ref:           "finance#1",
		Role:          protocol.CausalRolePremise,
		ConsensusTime: 2000,
	}}
	badTimeDig, _ := protocol.ComputeCausalLinksDigest(badTimeLinks)
	adj := &protocol.AdjudicationTransition{
		Seq:               1,
		CausalLinksDigest: badTimeDig,
		DelegationsDigest: delDig,
	}
	bundle := &AuditBundle{
		ConsensusTimeMS: 1500 * 1000,
		Receipt:         reasoning.Receipt{Delegations: []reasoning.Delegation{baseDel}},
		CausalLinks:     badTimeLinks,
	}
	if err := verifyAuditCausalLinksBinding(bundle, adj, &AuditBundleVerification{}); err == nil {
		t.Fatal("expected causal temporal closure violation to fail closed")
	}

	// 2. CausalRoleDelegation referencing an unverified delegator MUST fail closed.
	unverifiedDelLinks := []protocol.CausalLink{{
		Delegator:    pubB,
		DecisionHash: subHash,
		Role:         protocol.CausalRoleDelegation,
	}}
	unverifiedDelDig, _ := protocol.ComputeCausalLinksDigest(unverifiedDelLinks)
	adj2 := &protocol.AdjudicationTransition{Seq: 1, CausalLinksDigest: unverifiedDelDig, DelegationsDigest: delDig}
	bundle2 := &AuditBundle{
		Receipt:     reasoning.Receipt{Delegations: []reasoning.Delegation{baseDel}},
		CausalLinks: unverifiedDelLinks,
	}
	if err := verifyAuditCausalLinksBinding(bundle2, adj2, &AuditBundleVerification{}); err == nil {
		t.Fatal("expected unverified causal delegation delegator to fail closed")
	}

	// 3. CausalRoleDelegation with decisionHash not matching verified Delegation's SubTransitionHash/SubReceiptHash MUST fail.
	mismatchHashLinks := []protocol.CausalLink{{
		Delegator:    pubA,
		DecisionHash: otherHash,
		Role:         protocol.CausalRoleDelegation,
	}}
	mismatchHashDig, _ := protocol.ComputeCausalLinksDigest(mismatchHashLinks)
	adj3 := &protocol.AdjudicationTransition{Seq: 1, CausalLinksDigest: mismatchHashDig, DelegationsDigest: delDig}
	bundle3 := &AuditBundle{
		Receipt:     reasoning.Receipt{Delegations: []reasoning.Delegation{baseDel}},
		CausalLinks: mismatchHashLinks,
	}
	if err := verifyAuditCausalLinksBinding(bundle3, adj3, &AuditBundleVerification{}); err == nil {
		t.Fatal("expected mismatched delegation decisionHash to fail closed")
	}

	// 4. CausalRolePriorDecision referencing a transition with Seq >= adj.Seq MUST fail closed.
	selfRoot := strings.Repeat("c", 64)
	futureLinks := []protocol.CausalLink{{
		DecisionHash: selfRoot,
		Role:         protocol.CausalRolePriorDecision,
	}}
	futureDig, _ := protocol.ComputeCausalLinksDigest(futureLinks)
	adj4 := &protocol.AdjudicationTransition{Seq: 2, PostStateRoot: selfRoot, CausalLinksDigest: futureDig}
	bundle4 := &AuditBundle{
		CausalLinks:       futureLinks,
		AdjudicationChain: []protocol.AdjudicationTransition{{Seq: 2, PostStateRoot: selfRoot}},
	}
	if err := verifyAuditCausalLinksBinding(bundle4, adj4, &AuditBundleVerification{}); err == nil {
		t.Fatal("expected self/future prior_decision link to fail closed")
	}

	// 5. Unsigned CausalLinks (CausalLinks present while AdjudicationTransition.CausalLinksDigest is empty) MUST fail closed.
	bundle5 := &AuditBundle{
		CausalLinks: []protocol.CausalLink{{Ref: "finance#1", Role: protocol.CausalRolePremise}},
	}
	if err := verifyAuditCausalLinksBinding(bundle5, &protocol.AdjudicationTransition{Seq: 1}, &AuditBundleVerification{}); err == nil {
		t.Fatal("expected unsigned CausalLinks without CausalLinksDigest to fail closed")
	}

	// 6. Missing Receipt.Delegations when DelegationsDigest is set MUST fail closed.
	if err := verifyAuditDelegationsDigestBinding(&AuditBundle{}, &protocol.AdjudicationTransition{DelegationsDigest: delDig}); err == nil {
		t.Fatal("expected missing Receipt.Delegations under non-empty DelegationsDigest to fail closed")
	}

	// 7. Missing DelegationsDigest when CausalLinksDigest AND Receipt.Delegations are both present MUST fail closed.
	if err := verifyAuditDelegationsDigestBinding(
		&AuditBundle{Receipt: reasoning.Receipt{Delegations: []reasoning.Delegation{baseDel}}},
		&protocol.AdjudicationTransition{CausalLinksDigest: futureDig},
	); err == nil {
		t.Fatal("expected missing DelegationsDigest on s16 transition with delegations to fail closed")
	}
}
