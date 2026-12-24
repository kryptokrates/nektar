package reasoning

import (
	"encoding/hex"
	"fmt"
	"slices"
	"sort"
	"strings"

	"github.com/kryptokrates/nektar-core/core"
	"github.com/kryptokrates/nektar-core/protocol"
)

// CollectCitedFactRefs returns sorted unique FragmentRefs (Seq > 0) cited anywhere in step.
func CollectCitedFactRefs(step *DerivationStep) []FragmentRef {
	seen := make(map[string]bool)
	var out []FragmentRef
	collectStepFactRefs(step, seen, &out)
	slices.SortFunc(out, func(a, b FragmentRef) int {
		if a.Shard != b.Shard {
			return strings.Compare(a.Shard, b.Shard)
		}
		return int(a.Seq - b.Seq)
	})
	return out
}

func collectStepFactRefs(st *DerivationStep, seen map[string]bool, out *[]FragmentRef) {
	if st == nil {
		return
	}
	if st.Aggregation != nil {
		for _, row := range st.Aggregation.SortedBodyRows {
			collectNodeFactRefs(row.Premises, seen, out)
		}
	}
	collectNodeFactRefs(st.Premises, seen, out)
}

func collectNodeFactRefs(nodes []DerivationNode, seen map[string]bool, out *[]FragmentRef) {
	for i := range nodes {
		n := &nodes[i]
		if n.FactRef != nil && n.FactRef.Seq > 0 {
			k := fmt.Sprintf("%s#%d", n.FactRef.Shard, n.FactRef.Seq)
			if !seen[k] {
				seen[k] = true
				*out = append(*out, *n.FactRef)
			}
		}
		if n.Step != nil {
			collectStepFactRefs(n.Step, seen, out)
		}
	}
}

// CollectInferenceRuleHashes returns sorted unique rule hashes fired anywhere in step.
func CollectInferenceRuleHashes(step *DerivationStep) []string {
	seen := make(map[string]bool)
	collectStepRuleHashes(step, seen)
	out := make([]string, 0, len(seen))
	for rh := range seen {
		out = append(out, rh)
	}
	sort.Strings(out)
	return out
}

func collectStepRuleHashes(st *DerivationStep, seen map[string]bool) {
	if st == nil {
		return
	}
	if rh := strings.ToLower(strings.TrimSpace(st.RuleHash)); rh != "" {
		seen[rh] = true
	}
	if st.Aggregation != nil {
		for _, row := range st.Aggregation.SortedBodyRows {
			for i := range row.Premises {
				collectStepRuleHashes(row.Premises[i].Step, seen)
			}
		}
	}
	for i := range st.Premises {
		collectStepRuleHashes(st.Premises[i].Step, seen)
	}
}

// BuildAdjudicationCausalCommitments validates multi-agent delegations and parent decision hashes
// and builds the canonical §16 CausalLinks slice and DelegationsDigest before persisting a transition.
func BuildAdjudicationCausalCommitments(
	verdict protocol.AdjudicationVerdict,
	normQuery string,
	parentDecisions []string,
	delegations []Delegation,
	step *DerivationStep,
	refinesLookup func(ref FragmentRef) []core.RefinementEdge,
) ([]protocol.CausalLink, string, error) {
	if len(delegations) > 0 {
		expectedAnswer := fmt.Sprintf("%s: %s", verdict, normQuery)
		if err := VerifyDelegations(Receipt{Answer: expectedAnswer, Delegations: delegations}); err != nil {
			return nil, "", err
		}
	}
	delDigest, err := ComputeDelegationsDigest(delegations)
	if err != nil {
		return nil, "", err
	}
	links, err := appendParentDecisionLinks(nil, parentDecisions)
	if err != nil {
		return nil, "", err
	}
	links = appendDelegationCausalLinks(links, delegations)
	links = appendStepCausalLinks(links, step, refinesLookup)
	return links, delDigest, nil
}

func appendParentDecisionLinks(links []protocol.CausalLink, parentDecisions []string) ([]protocol.CausalLink, error) {
	seen := make(map[string]bool, len(parentDecisions))
	for _, rawP := range parentDecisions {
		p := strings.ToLower(strings.TrimSpace(rawP))
		if p == "" {
			continue
		}
		if b, hErr := hex.DecodeString(p); hErr != nil || len(b) != 32 {
			return nil, fmt.Errorf("judge: causalParentDecisions entry %q must be 64-char hex (32 bytes)", rawP)
		}
		if !seen[p] {
			seen[p] = true
			links = append(links, protocol.CausalLink{DecisionHash: p, Role: protocol.CausalRolePriorDecision})
		}
	}
	return links, nil
}

func appendDelegationCausalLinks(links []protocol.CausalLink, delegations []Delegation) []protocol.CausalLink {
	for _, d := range delegations {
		subHash := strings.ToLower(strings.TrimSpace(d.SubTransitionHash))
		if subHash == "" {
			subHash = strings.ToLower(strings.TrimSpace(d.SubReceiptHash))
		}
		links = append(links, protocol.CausalLink{
			Delegator:    strings.ToLower(strings.TrimSpace(d.Delegator)),
			DecisionHash: subHash,
			Ref:          strings.TrimSpace(d.Decision),
			Role:         protocol.CausalRoleDelegation,
		})
	}
	return links
}

func appendStepCausalLinks(
	links []protocol.CausalLink,
	step *DerivationStep,
	refinesLookup func(ref FragmentRef) []core.RefinementEdge,
) []protocol.CausalLink {
	if step == nil {
		return links
	}
	for _, ref := range CollectCitedFactRefs(step) {
		if ref.Seq <= 0 {
			continue
		}
		if refinesLookup != nil {
			links = appendRefinesCausalLinks(links, ref, refinesLookup(ref))
		}
		links = append(links, protocol.CausalLink{
			Ref:  fmt.Sprintf("%s#%d", ref.Shard, ref.Seq),
			Role: protocol.CausalRolePremise,
		})
	}
	for _, rh := range CollectInferenceRuleHashes(step) {
		links = append(links, protocol.CausalLink{
			Ref:  "rule:" + rh,
			Role: protocol.CausalRoleInferenceStep,
		})
	}
	return links
}

func appendRefinesCausalLinks(links []protocol.CausalLink, ref FragmentRef, edges []core.RefinementEdge) []protocol.CausalLink {
	for _, e := range edges {
		tSh := e.TargetShard
		if tSh == "" {
			tSh = ref.Shard
		}
		links = append(links, protocol.CausalLink{
			Ref:  fmt.Sprintf("%s#%d->%s#%d(%s)", ref.Shard, ref.Seq, tSh, e.TargetSeq, e.Kind),
			Role: protocol.CausalRoleRefines,
		})
	}
	return links
}

// FormatCausalityTrail renders human-readable §16 causality entries directly from structured CausalLinks.
func FormatCausalityTrail(shard string, tr protocol.AdjudicationTransition, links []protocol.CausalLink) []string {
	var trail []string
	for _, cl := range links {
		switch cl.Role {
		case protocol.CausalRoleDelegation:
			trail = append(trail, fmt.Sprintf("delegation:%s:%s", cl.Delegator, cl.Ref))
		case protocol.CausalRoleRefines:
			trail = append(trail, "refines:"+cl.Ref)
		case protocol.CausalRolePremise:
			trail = append(trail, "premise:"+cl.Ref)
		}
	}
	trail = append(trail, fmt.Sprintf("transition:%s#%d:%s", shard, tr.Seq, tr.PostStateRoot))
	return trail
}
