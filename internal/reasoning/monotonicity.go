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

	// 1. Compute minDeriveTier[pred]: the lowest lattice tier at which `pred` can possibly be derived
	// from `factsByTier` + `rulesByTier` (ignoring negations so minDeriveTier is a conservative lower bound).
	const infTier = 1 << 30
	minDeriveTier := make(map[string]int)
	getMinTier := func(sym string) int {
		if t, ok := minDeriveTier[sym]; ok {
			return t
		}
		return infTier
	}
	for tier, atoms := range factsByTier {
		effTier := max(0, tier)
		for _, raw := range atoms {
			a, ok := ParseGroundFact(raw)
			if !ok {
				continue
			}
			ps := strings.ToLower(strings.TrimSpace(a.Predicate.Symbol))
			if ps != "" && effTier < getMinTier(ps) {
				minDeriveTier[ps] = effTier
			}
		}
	}
	// Seed open / ephemeral caller-input predicates (referenced positively in rule bodies with zero
	// defining rules and zero committed facts — e.g. req_*, input_*, case_* passed as QueryFacts at Tier 0)
	// at tier 0 so rules joining caller inputs cannot bypass cross-tier prohibition monotonicity.
	ruleHeads := make(map[string]bool, len(allRules))
	for _, pr := range allRules {
		if hs := strings.ToLower(strings.TrimSpace(pr.clause.Head.Predicate.Symbol)); hs != "" {
			ruleHeads[hs] = true
		}
	}
	for _, pr := range allRules {
		for _, prem := range pr.clause.Premises {
			if pt, ok := prem.(ast.Atom); ok {
				ps := strings.ToLower(strings.TrimSpace(pt.Predicate.Symbol))
				if ps == "" || strings.HasPrefix(ps, ":") || ruleHeads[ps] {
					continue
				}
				if _, hasCommittedFact := minDeriveTier[ps]; !hasCommittedFact {
					minDeriveTier[ps] = 0
				}
			}
		}
	}
	ruleFireTier := func(pr parsedRule) int {
		ft := max(0, pr.tier)
		for _, prem := range pr.clause.Premises {
			if pt, ok := prem.(ast.Atom); ok {
				ps := strings.ToLower(strings.TrimSpace(pt.Predicate.Symbol))
				if ps != "" && !strings.HasPrefix(ps, ":") {
					if ptTier := getMinTier(ps); ptTier > ft {
						ft = ptTier
					}
				}
			}
		}
		return ft
	}
	for changed := true; changed; {
		changed = false
		for _, pr := range allRules {
			hs := strings.ToLower(strings.TrimSpace(pr.clause.Head.Predicate.Symbol))
			if hs == "" {
				continue
			}
			if ft := ruleFireTier(pr); ft < getMinTier(hs) {
				minDeriveTier[hs] = ft
				changed = true
			}
		}
	}

	// 2. Seed safetyCone (for rule-tier placement at L0) and polarity-aware maxPosTier/maxNegTier bounds for facts.
	// Prohibition rule heads cannot rely on facts sitting above minAllowRuleTier (the lowest tier at which any
	// non-prohibition rule's positive body can fire; unbounded when no non-prohibition rule exists yet so
	// L0 bans can be committed before L25 allow rules — adding an allow rule at tier T immediately tightens
	// the bound to <= T), and negated premises `!N` of any non-prohibition rule `R` cannot rely on facts above ruleFireTier(R).
	safetyCone := make(map[string]bool)
	extraSet := make(map[string]bool, len(extraSafetyPreds))
	maxPosTier := make(map[string]int)
	maxNegTier := make(map[string]int)
	getPosBound := func(sym string) int {
		if t, ok := maxPosTier[sym]; ok {
			return t
		}
		return infTier
	}
	getNegBound := func(sym string) int {
		if t, ok := maxNegTier[sym]; ok {
			return t
		}
		return infTier
	}
	for _, p := range extraSafetyPreds {
		if s := strings.ToLower(strings.TrimSpace(p)); s != "" {
			safetyCone[s] = true
			extraSet[s] = true
		}
	}
	minAllowRuleTier := infTier
	for _, pr := range allRules {
		headSym := strings.ToLower(strings.TrimSpace(pr.clause.Head.Predicate.Symbol))
		isBanHead := IsProhibitionOrSafetyPredicate(headSym) || extraSet[headSym]
		ft := ruleFireTier(pr)
		if !isBanHead && ft < minAllowRuleTier {
			minAllowRuleTier = ft
		}
		if isBanHead {
			safetyCone[headSym] = true
		}
		for _, prem := range pr.clause.Premises {
			if pt, ok := prem.(ast.NegAtom); ok {
				ns := strings.ToLower(strings.TrimSpace(pt.Atom.Predicate.Symbol))
				if ns == "" || strings.HasPrefix(ns, ":") {
					continue
				}
				if pr.tier == 0 {
					safetyCone[ns] = true
				}
				if !isBanHead && ft < getPosBound(ns) {
					maxPosTier[ns] = ft
				}
			}
		}
	}
	for _, p := range extraSafetyPreds {
		if s := strings.ToLower(strings.TrimSpace(p)); s != "" && minAllowRuleTier < getPosBound(s) {
			maxPosTier[s] = minAllowRuleTier
		}
	}
	for _, pr := range allRules {
		headSym := strings.ToLower(strings.TrimSpace(pr.clause.Head.Predicate.Symbol))
		if (IsProhibitionOrSafetyPredicate(headSym) || extraSet[headSym]) && minAllowRuleTier < getPosBound(headSym) {
			maxPosTier[headSym] = minAllowRuleTier
		}
	}

	// 3. Backward transitive closure over rule premises for safetyCone and polarity-tracked tier bounds.
	for changed := true; changed; {
		changed = false
		for _, pr := range allRules {
			headSym := strings.ToLower(strings.TrimSpace(pr.clause.Head.Predicate.Symbol))
			inSafety := safetyCone[headSym]
			headPos := getPosBound(headSym)
			headNeg := getNegBound(headSym)
			if !inSafety && headPos >= infTier && headNeg >= infTier {
				continue
			}
			for _, prem := range pr.clause.Premises {
				switch pt := prem.(type) {
				case ast.Atom:
					sym := strings.ToLower(strings.TrimSpace(pt.Predicate.Symbol))
					if sym == "" || strings.HasPrefix(sym, ":") {
						continue
					}
					if inSafety && !safetyCone[sym] {
						safetyCone[sym] = true
						changed = true
					}
					if headPos < getPosBound(sym) {
						maxPosTier[sym] = headPos
						changed = true
					}
					if headNeg < getNegBound(sym) {
						maxNegTier[sym] = headNeg
						changed = true
					}
				case ast.NegAtom:
					sym := strings.ToLower(strings.TrimSpace(pt.Atom.Predicate.Symbol))
					if sym == "" || strings.HasPrefix(sym, ":") {
						continue
					}
					if inSafety && !safetyCone[sym] {
						safetyCone[sym] = true
						changed = true
					}
					if headPos < getNegBound(sym) {
						maxNegTier[sym] = headPos
						changed = true
					}
					if headNeg < getPosBound(sym) {
						maxPosTier[sym] = headNeg
						changed = true
					}
				}
			}
		}
	}

	// 4. Reject any fact above its allowed maxPosTier bound, and any rule head in safetyCone above L0.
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
			bound := getPosBound(predLow)
			if IsProhibitionOrSafetyPredicate(predLow) || extraSet[predLow] {
				bound = 0
			}
			if tier > bound {
				return fmt.Errorf("%w: safety/prohibition fact %q feeds ban/negated premise active at tier %d and cannot reside at tier %d",
					ErrLatticeMonotonicityViolation, a.String(), bound, tier)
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
