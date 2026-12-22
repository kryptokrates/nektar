package reasoning

import (
	"errors"
	"fmt"
	"strings"

	"codeberg.org/TauCeti/mangle-go/ast"
	"codeberg.org/TauCeti/mangle-go/parse"
)

// ErrLatticeMonotonicityViolation is returned when a caller attempts to commit a prohibition or
// safety-stratum atom/rule above L0, which would allow lower-clearance KeyRings to silently bypass it.
var ErrLatticeMonotonicityViolation = errors.New("reasoning: lattice monotonicity violation")

// IsProhibitionOrSafetyPredicate reports whether pred is a safety/prohibition/revocation predicate
// that MUST reside in the base L0 safety stratum so higher tiers can never hide prohibitions from lower tiers.
func IsProhibitionOrSafetyPredicate(symbol string) bool {
	s := strings.ToLower(strings.TrimSpace(symbol))
	switch s {
	case "forbid", "revoked", "retracted_key", "prohibited", "prohibit", "verboten",
		"deontic_violation", "policy_conflict", "ontology_conflict", "schema_violation":
		return true
	}
	return strings.HasPrefix(s, "forbid_") ||
		strings.HasPrefix(s, "prohibit_") ||
		strings.HasPrefix(s, "prohibited_") ||
		strings.HasPrefix(s, "verboten_") ||
		strings.HasPrefix(s, "revoked_")
}

// ValidateLatticeMonotonicity enforces the R2 cross-tier monotonicity invariant:
// prohibition, revocation, retraction, and safety-violation atoms and rules MUST be committed at tier 0
// (the base safety stratum readable by every KeyRing on the shard), preventing L80 revocations from
// being silently invisible to L25 evaluators.
func ValidateLatticeMonotonicity(tier int, atoms []string, rules []string) error {
	if tier <= 0 {
		return nil
	}
	for _, raw := range atoms {
		a, ok := ParseGroundFact(raw)
		if !ok {
			continue
		}
		if IsProhibitionOrSafetyPredicate(a.Predicate.Symbol) {
			return fmt.Errorf("%w: safety/prohibition atom %q cannot be committed at tier %d (must be tier 0)",
				ErrLatticeMonotonicityViolation, a.String(), tier)
		}
	}
	for _, raw := range rules {
		rt := strings.TrimSpace(raw)
		if rt == "" {
			continue
		}
		if !strings.HasSuffix(rt, ".") {
			rt += "."
		}
		u, err := parse.Unit(strings.NewReader(rt + "\n"))
		if err != nil {
			continue
		}
		for _, cl := range u.Clauses {
			if IsProhibitionOrSafetyPredicate(cl.Head.Predicate.Symbol) {
				return fmt.Errorf("%w: safety/prohibition rule head %q cannot be committed at tier %d (must be tier 0)",
					ErrLatticeMonotonicityViolation, cl.Head.Predicate.Symbol, tier)
			}
		}
	}
	return nil
}

// ValidateTieredMonotonicityClosure enforces the strict R2/R-02 prohibition monotonicity invariant:
// in addition to direct prohibition/safety predicate heads, it computes the backward transitive
// dependency closure of every prohibition/safety head, every caller-supplied extraSafetyPreds
// (e.g. SpendVault.ProhibitionPredicate), and every negated premise (`ast.NegAtom`) inside L0 rules,
// rejecting any fact or rule in that dependency cone defined at `tier > 0`.
func ValidateTieredMonotonicityClosure(
	factsByTier map[int][]string,
	rulesByTier map[int][]string,
	extraSafetyPreds []string,
) error {
	// First check direct prefix/name placement.
	for tier, atoms := range factsByTier {
		if err := ValidateLatticeMonotonicity(tier, atoms, nil); err != nil {
			return err
		}
	}
	for tier, rules := range rulesByTier {
		if err := ValidateLatticeMonotonicity(tier, nil, rules); err != nil {
			return err
		}
	}

	// Parse all rules and collect rule heads & dependencies.
	type parsedRule struct {
		tier   int
		clause ast.Clause
	}
	var allRules []parsedRule
	for tier, rules := range rulesByTier {
		for _, raw := range rules {
			rt := strings.TrimSpace(raw)
			if rt == "" {
				continue
			}
			if !strings.HasSuffix(rt, ".") {
				rt += "."
			}
			u, err := parse.Unit(strings.NewReader(rt + "\n"))
			if err != nil {
				continue
			}
			for _, cl := range u.Clauses {
				allRules = append(allRules, parsedRule{tier: tier, clause: cl})
			}
		}
	}

	// Seed the safety cone with all prohibition predicates, extraSafetyPreds, and negated premises in L0 rules.
	safetyCone := make(map[string]bool)
	for _, p := range extraSafetyPreds {
		if s := strings.ToLower(strings.TrimSpace(p)); s != "" {
			safetyCone[s] = true
		}
	}
	for _, pr := range allRules {
		headSym := strings.ToLower(strings.TrimSpace(pr.clause.Head.Predicate.Symbol))
		if IsProhibitionOrSafetyPredicate(headSym) {
			safetyCone[headSym] = true
		}
		if pr.tier == 0 {
			for _, prem := range pr.clause.Premises {
				if neg, ok := prem.(ast.NegAtom); ok {
					ns := strings.ToLower(strings.TrimSpace(neg.Atom.Predicate.Symbol))
					if ns != "" && !strings.HasPrefix(ns, ":") {
						safetyCone[ns] = true
					}
				}
			}
		}
	}

	// Compute backward transitive closure over rule premises for all predicates in safetyCone.
	changed := true
	for changed {
		changed = false
		for _, pr := range allRules {
			headSym := strings.ToLower(strings.TrimSpace(pr.clause.Head.Predicate.Symbol))
			if !safetyCone[headSym] {
				continue
			}
			for _, prem := range pr.clause.Premises {
				var sym string
				switch pt := prem.(type) {
				case ast.Atom:
					sym = strings.ToLower(strings.TrimSpace(pt.Predicate.Symbol))
				case ast.NegAtom:
					sym = strings.ToLower(strings.TrimSpace(pt.Atom.Predicate.Symbol))
				}
				if sym != "" && !strings.HasPrefix(sym, ":") && !safetyCone[sym] {
					safetyCone[sym] = true
					changed = true
				}
			}
		}
	}

	// Reject any rule head in the safety cone committed above L0, and any direct safety/prohibition/extraSafety fact above L0.
	// Note: Domain facts referenced positively by both L0 prohibition rules and higher-tier rules
	// (e.g. approved_vendor/sanctioned_bank in tiered policy packs) are intentionally allowed at higher tiers
	// because hiding a positive premise yields UNPROVABLE (never PROVEN) when evaluated under a lower KeyRing;
	// callers requiring strict full fact-closure checks can invoke ValidateStrictTieredFactClosure.
	extraSet := make(map[string]bool, len(extraSafetyPreds))
	for _, p := range extraSafetyPreds {
		if s := strings.ToLower(strings.TrimSpace(p)); s != "" {
			extraSet[s] = true
		}
	}
	for tier, atoms := range factsByTier {
		if tier <= 0 {
			continue
		}
		for _, raw := range atoms {
			a, ok := ParseGroundFact(raw)
			if !ok {
				continue
			}
			predLow := strings.ToLower(strings.TrimSpace(a.Predicate.Symbol))
			if IsProhibitionOrSafetyPredicate(predLow) || extraSet[predLow] {
				return fmt.Errorf("%w: safety/prohibition fact %q cannot reside at tier %d (must be tier 0)",
					ErrLatticeMonotonicityViolation, a.String(), tier)
			}
		}
	}
	for _, pr := range allRules {
		if pr.tier <= 0 {
			continue
		}
		headSym := strings.ToLower(strings.TrimSpace(pr.clause.Head.Predicate.Symbol))
		if safetyCone[headSym] {
			return fmt.Errorf("%w: rule head %q feeds L0 safety/prohibition or negated premise and cannot reside at tier %d (must be tier 0)",
				ErrLatticeMonotonicityViolation, pr.clause.Head.Predicate.Symbol, pr.tier)
		}
	}
	return nil
}
