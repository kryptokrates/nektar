package verifycore

import (
	"errors"
	"fmt"
	"strings"

	"github.com/kryptokrates/nektar-core/protocol"
	"github.com/kryptokrates/nektar/internal/reasoning"
)

// StateReachabilityAttestationHonestyNote discloses when a stateful transition (Seq > 1)
// is verified without its genesis-to-tip AdjudicationChain (Paper §16).
const StateReachabilityAttestationHonestyNote = "Signed single-transition attestation (AdjudicationChain omitted for seq > 1; supply full shard transition chain for genesis-to-tip state reachability replay)."

// verifyAuditCausalityAndStateReachability enforces Paper §16 cryptographic bindings on an
// AdjudicationTransition: genesis-to-tip state reachability, DelegationsDigest (Delta_i),
// CausalLinksDigest (C(d_k)) with temporal/semantic cross-checks, and CausalityTrail integrity.
func verifyAuditCausalityAndStateReachability(
	bundle *AuditBundle,
	adj *protocol.AdjudicationTransition,
	opts AuditVerifyOptions,
	out *AuditBundleVerification,
) error {
	if err := verifyAuditStateReachability(bundle, adj, opts, out); err != nil {
		return err
	}
	if err := verifyAuditDelegationsDigestBinding(bundle, adj); err != nil {
		return err
	}
	if err := verifyAuditCausalLinksBinding(bundle, adj, out); err != nil {
		return err
	}
	return verifyAuditCausalityTrailIntegrity(bundle)
}

func verifyAuditStateReachability(
	bundle *AuditBundle,
	adj *protocol.AdjudicationTransition,
	opts AuditVerifyOptions,
	out *AuditBundleVerification,
) error {
	if adj.Detached {
		if len(bundle.AdjudicationChain) > 0 {
			return errors.New("AuditBundle detached zero-retention transition must not carry a stateful AdjudicationChain")
		}
		out.StateReachabilityVerified = true
		return nil
	}
	if len(bundle.AdjudicationChain) > 0 {
		headQ, err := protocol.VerifyAdjudicationChain(bundle.AdjudicationChain, bundle.Receipt.IssuerPub)
		if err != nil {
			return fmt.Errorf("AuditBundle AdjudicationChain invalid: %w", err)
		}
		if !strings.EqualFold(headQ, adj.PostStateRoot) {
			return errors.New("AuditBundle AdjudicationChain tip mismatches AdjudicationTransition.PostStateRoot")
		}
		out.StateReachabilityVerified = true
		return nil
	}
	if adj.Seq == 1 {
		// VerifyAdjudicationTransition already proved PreStateRoot == 64 zeros for Seq == 1.
		out.StateReachabilityVerified = true
		return nil
	}
	if opts.RequireStateReachability {
		return fmt.Errorf("AuditBundle missing AdjudicationChain for stateful transition seq=%d (state reachability unverified)", adj.Seq)
	}
	out.StateReachabilityVerified = false
	out.AttestationOnly = true
	if strings.TrimSpace(out.HonestyNote) == "" {
		out.HonestyNote = StateReachabilityAttestationHonestyNote
	}
	return nil
}

func verifyAuditDelegationsDigestBinding(bundle *AuditBundle, adj *protocol.AdjudicationTransition) error {
	wantDelDig, err := reasoning.ComputeDelegationsDigest(bundle.Receipt.Delegations)
	if err != nil {
		return fmt.Errorf("AuditBundle compute delegationsDigest: %w", err)
	}
	gotDelDig := strings.TrimSpace(adj.DelegationsDigest)
	if gotDelDig != "" {
		if len(bundle.Receipt.Delegations) == 0 {
			return errors.New("AuditBundle missing Receipt.Delegations required by signed AdjudicationTransition.DelegationsDigest")
		}
		if !strings.EqualFold(gotDelDig, wantDelDig) {
			return fmt.Errorf("AuditBundle Receipt.Delegations mismatch signed AdjudicationTransition.DelegationsDigest (%s != %s)", gotDelDig, wantDelDig)
		}
		return nil
	}
	if len(bundle.Receipt.Delegations) > 0 && strings.TrimSpace(adj.CausalLinksDigest) != "" {
		return errors.New("AuditBundle carries Receipt.Delegations without signed AdjudicationTransition.DelegationsDigest")
	}
	return nil
}

func verifyAuditCausalLinksBinding(
	bundle *AuditBundle,
	adj *protocol.AdjudicationTransition,
	out *AuditBundleVerification,
) error {
	wantCausalDig, err := protocol.ComputeCausalLinksDigest(bundle.CausalLinks)
	if err != nil {
		return fmt.Errorf("AuditBundle compute causalLinksDigest: %w", err)
	}
	gotCausalDig := strings.TrimSpace(adj.CausalLinksDigest)
	if gotCausalDig != "" {
		if len(bundle.CausalLinks) == 0 {
			return errors.New("AuditBundle missing CausalLinks required by signed AdjudicationTransition.CausalLinksDigest")
		}
		if !strings.EqualFold(gotCausalDig, wantCausalDig) {
			return fmt.Errorf("AuditBundle CausalLinks mismatch signed AdjudicationTransition.CausalLinksDigest (%s != %s)", gotCausalDig, wantCausalDig)
		}
	} else if len(bundle.CausalLinks) > 0 {
		return errors.New("AuditBundle carries unsigned CausalLinks without AdjudicationTransition.CausalLinksDigest")
	}
	if len(bundle.CausalLinks) == 0 {
		return nil
	}
	if err := verifyAuditCausalLinksSemantics(bundle, adj); err != nil {
		return err
	}
	out.CausalLinksVerified = true
	return nil
}

func verifyAuditCausalLinksSemantics(bundle *AuditBundle, adj *protocol.AdjudicationTransition) error {
	delsByPub := make(map[string][]reasoning.Delegation, len(bundle.Receipt.Delegations))
	for _, d := range bundle.Receipt.Delegations {
		k := strings.ToLower(strings.TrimSpace(d.Delegator))
		delsByPub[k] = append(delsByPub[k], d)
	}
	chainByID := make(map[string]protocol.AdjudicationTransition, len(bundle.AdjudicationChain))
	chainByRoot := make(map[string]protocol.AdjudicationTransition, len(bundle.AdjudicationChain))
	for _, ct := range bundle.AdjudicationChain {
		if ct.ID != "" {
			chainByID[ct.ID] = ct
		}
		if ct.PostStateRoot != "" {
			chainByRoot[strings.ToLower(ct.PostStateRoot)] = ct
		}
	}
	decTauSec := bundle.ConsensusTimeMS / 1000
	for i, cl := range bundle.CausalLinks {
		if strings.TrimSpace(string(cl.Role)) == "" {
			return fmt.Errorf("AuditBundle causalLinks[%d] missing role", i)
		}
		if decTauSec > 0 && cl.ConsensusTime > 0 && cl.ConsensusTime > decTauSec {
			return fmt.Errorf("AuditBundle causalLinks[%d] violates temporal closure (%d > %d)", i, cl.ConsensusTime, decTauSec)
		}
		switch cl.Role {
		case protocol.CausalRoleDelegation:
			if err := verifyCausalDelegationLink(i, cl, delsByPub); err != nil {
				return err
			}
		case protocol.CausalRolePriorDecision:
			if err := verifyCausalPriorDecisionLink(i, cl, adj, chainByID, chainByRoot); err != nil {
				return err
			}
		}
	}
	return nil
}

func verifyCausalDelegationLink(idx int, cl protocol.CausalLink, delsByPub map[string][]reasoning.Delegation) error {
	pub := strings.ToLower(strings.TrimSpace(cl.Delegator))
	dels, ok := delsByPub[pub]
	if pub == "" || !ok || len(dels) == 0 {
		return fmt.Errorf("AuditBundle causalLinks[%d] references unverified delegator %q", idx, cl.Delegator)
	}
	if cl.DecisionHash == "" {
		return nil
	}
	for _, d := range dels {
		if strings.EqualFold(d.SubTransitionHash, cl.DecisionHash) || strings.EqualFold(d.SubReceiptHash, cl.DecisionHash) {
			return nil
		}
	}
	return fmt.Errorf("AuditBundle causalLinks[%d] delegation decisionHash %s not bound by verified Receipt.Delegations", idx, cl.DecisionHash)
}

func verifyCausalPriorDecisionLink(
	idx int,
	cl protocol.CausalLink,
	adj *protocol.AdjudicationTransition,
	chainByID map[string]protocol.AdjudicationTransition,
	chainByRoot map[string]protocol.AdjudicationTransition,
) error {
	if tr, ok := chainByID[cl.TransitionID]; cl.TransitionID != "" && ok {
		if tr.Seq >= adj.Seq {
			return fmt.Errorf("AuditBundle causalLinks[%d] prior_decision seq=%d not strictly before transition seq=%d", idx, tr.Seq, adj.Seq)
		}
		if cl.DecisionHash != "" && !strings.EqualFold(tr.PostStateRoot, cl.DecisionHash) {
			return fmt.Errorf("AuditBundle causalLinks[%d] prior_decision hash %s mismatches chain transition %s", idx, cl.DecisionHash, tr.ID)
		}
	}
	if tr, ok := chainByRoot[strings.ToLower(strings.TrimSpace(cl.DecisionHash))]; cl.DecisionHash != "" && ok && tr.Seq >= adj.Seq {
		return fmt.Errorf("AuditBundle causalLinks[%d] prior_decision root %s seq=%d not strictly before transition seq=%d", idx, cl.DecisionHash, tr.Seq, adj.Seq)
	}
	return nil
}

func verifyAuditCausalityTrailIntegrity(bundle *AuditBundle) error {
	if len(bundle.CausalityTrail) == 0 {
		return nil
	}
	verifiedDelegators := make(map[string]bool, len(bundle.Receipt.Delegations))
	for _, d := range bundle.Receipt.Delegations {
		verifiedDelegators[strings.ToLower(strings.TrimSpace(d.Delegator))] = true
	}
	for _, entry := range bundle.CausalityTrail {
		if !strings.HasPrefix(entry, "delegation:") {
			continue
		}
		rest := strings.TrimPrefix(entry, "delegation:")
		delegator, _, _ := strings.Cut(rest, ":")
		if !verifiedDelegators[strings.ToLower(strings.TrimSpace(delegator))] {
			return fmt.Errorf("AuditBundle CausalityTrail contains unverified delegation entry for %q", delegator)
		}
	}
	return nil
}
