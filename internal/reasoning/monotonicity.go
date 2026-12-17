package reasoning

import (
	"errors"
	"fmt"
	"strings"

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
