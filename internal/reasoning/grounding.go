package reasoning

import (
	"strings"

	"github.com/kryptokrates/nektar-core/receipt"
)

// Ground verifies every claim against verified cited fragments via verbatim quote containment
// or Google Mangle Datalog formal entailment with DerivationStep proof trees.
func Ground(claims []Claim, fetch FragmentFetcher, mode string, rules []string) (*GroundingReport, error) {
	crules := make([]CommittedRule, 0, len(rules))
	for _, r := range rules {
		if s := strings.TrimSpace(r); s != "" {
			crules = append(crules, CommittedRule{RuleText: s, RuleHash: ComputeRuleHash(s)})
		}
	}
	return GroundWithProofs(claims, func(ref FragmentRef) (bool, string, string) {
		ok, txt := fetch(ref)
		return ok, txt, ""
	}, mode, crules)
}

// GroundWithProofs verifies every claim and attaches minimal offline-verifiable DerivationStep
// proof trees whenever Mangle/ontology entailment justifies a claim (Paper §§8, 18).
func GroundWithProofs(claims []Claim, fetch DetailedFragmentFetcher, mode string, rules []CommittedRule) (*GroundingReport, error) {
	return receipt.GroundWithProofsAndEntailer(claims, fetch, mode, rules, TryEntailClaim)
}

// TryEntailClaim attempts Google Mangle Datalog + Triple entailment for literal over verifiedFrags and rules.
func TryEntailClaim(literal string, verifiedFrags []FetchedFragment, rules []CommittedRule) (*DerivationStep, bool) {
	if len(verifiedFrags) == 0 || literal == "" {
		return nil, false
	}
	facts := extractCommittedFacts(verifiedFrags)
	if len(facts) == 0 {
		return nil, false
	}
	step, entailed, err := EntailsWithProof(facts, rules, literal)
	if err != nil || !entailed {
		return nil, false
	}
	return step, true
}

// SanitizeFragmentTextForMangle strips reserved system-predicate ground atoms from raw
// fragment plaintext so untrusted or user-authored text cannot spoof consensus_time/height
// or deontic predicates.
func SanitizeFragmentTextForMangle(raw string, quarantineLogicalFacts bool) string {
	if raw == "" {
		return ""
	}
	var kept []string
	changed := false
	for line := range strings.SplitSeq(raw, "\n") {
		if atom, ok := ParseGroundFact(line); ok {
			if IsReservedSystemPredicate(atom.Predicate.Symbol) || quarantineLogicalFacts {
				changed = true
				continue
			}
		} else if quarantineLogicalFacts {
			if _, ok := ParseNTripleLine(line); ok {
				changed = true
				continue
			}
		}
		kept = append(kept, line)
	}
	if !changed {
		return raw
	}
	return strings.Join(kept, "\n")
}

func extractCommittedFacts(frags []FetchedFragment) []CommittedFact {
	var facts []CommittedFact
	for _, vf := range frags {
		for line := range strings.SplitSeq(vf.Text, "\n") {
			if atom, ok := ParseGroundFact(line); ok {
				facts = append(facts, CommittedFact{Atom: atom.String(), Ref: vf.Ref, HDP: vf.HDP})
				continue
			}
			tr, ok := ParseNTripleLine(line)
			if !ok {
				continue
			}
			atoms, aErr := tr.ToMangleAtoms()
			if aErr != nil {
				continue
			}
			for _, a := range atoms {
				facts = append(facts, CommittedFact{Atom: a, Ref: vf.Ref, HDP: vf.HDP})
			}
		}
	}
	return facts
}
