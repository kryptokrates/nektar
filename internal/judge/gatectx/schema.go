package gatectx

import (
	"fmt"
	"sort"
	"strings"

	"github.com/kryptokrates/nektar-core/lattice"
	"github.com/kryptokrates/nektar/internal/reasoning"
)

// SchemaStats holds the computed pure predicate, prohibition, input, rule, and sample-fact summary of a shard snapshot.
type SchemaStats struct {
	FactCount      int
	RuleCount      int
	Predicates     []string
	Prohibitions   []string
	RequiredInputs []string
	RulesByTier    map[int][]string
	SampleFacts    []string
}

// MaxGrantedTierForShard returns the highest GGM clearance tier granted on shard by kr.
func MaxGrantedTierForShard(kr *lattice.KeyRing, shard string) int {
	effMaxTier := 0
	for _, g := range kr.Scope.Grants {
		if g.Shard != shard && g.Shard != "*" {
			continue
		}
		for _, t := range g.AllowedTiers {
			if t > effMaxTier {
				effMaxTier = t
			}
		}
	}
	return effMaxTier
}

// SummarizeShardSchema computes predicates, prohibitions, required inputs, visible rules, and sample facts.
func SummarizeShardSchema(rulesByTierIn map[int][]string, bridgeSet map[string]bool, factsByTier map[int][]string) SchemaStats {
	predSet := make(map[string]bool)
	prohibSet := make(map[string]bool)
	reqInputSet := make(map[string]bool)
	rulesByTier, ruleCount := collectSchemaRules(rulesByTierIn, bridgeSet, predSet, prohibSet, reqInputSet)
	factCount, sampleFacts := collectSchemaFacts(factsByTier, predSet)
	return SchemaStats{
		FactCount:      factCount,
		RuleCount:      ruleCount,
		Predicates:     sortedKeys(predSet),
		Prohibitions:   sortedKeys(prohibSet),
		RequiredInputs: sortedKeys(reqInputSet),
		RulesByTier:    rulesByTier,
		SampleFacts:    sampleFacts,
	}
}

func collectSchemaRules(rulesIn map[int][]string, bridgeSet, predSet, prohibSet, reqInputSet map[string]bool) (map[int][]string, int) {
	builtinSet := make(map[string]bool)
	for _, br := range reasoning.BuiltinLawBookRules() {
		builtinSet[strings.TrimSpace(br)] = true
	}
	rulesByTier := make(map[int][]string)
	ruleCount := 0
	for tier, clauses := range rulesIn {
		for _, cl := range clauses {
			clean := strings.TrimSpace(cl)
			if clean == "" || builtinSet[clean] || bridgeSet[clean] {
				continue
			}
			rulesByTier[tier] = append(rulesByTier[tier], clean)
			ruleCount++
			indexClauseSignature(tier, clean, predSet, prohibSet, reqInputSet)
		}
		if len(rulesByTier[tier]) == 0 {
			delete(rulesByTier, tier)
		}
	}
	return rulesByTier, ruleCount
}

func indexClauseSignature(tier int, clean string, predSet, prohibSet, reqInputSet map[string]bool) {
	head, body, _ := strings.Cut(clean, ":-")
	if p, arity, ok := parsePredicateArityFromAtom(strings.TrimSpace(head)); ok {
		sig := fmt.Sprintf("%s/%d", p, arity)
		predSet[sig] = true
		if tier == 0 && isProhibitionHeadName(p) {
			prohibSet[sig] = true
		}
	}
	for _, tok := range extractInputPredicatesFromBody(body) {
		reqInputSet[tok] = true
	}
}

func collectSchemaFacts(factsByTier map[int][]string, predSet map[string]bool) (int, []string) {
	tiers := make([]int, 0, len(factsByTier))
	for t := range factsByTier {
		tiers = append(tiers, t)
	}
	sort.Ints(tiers)
	factCount := 0
	var sampleFacts []string
	for _, t := range tiers {
		for _, atom := range factsByTier[t] {
			factCount++
			if p, arity, ok := parsePredicateArityFromAtom(atom); ok {
				predSet[fmt.Sprintf("%s/%d", p, arity)] = true
			}
			if len(sampleFacts) < 16 {
				sampleFacts = append(sampleFacts, atom)
			}
		}
	}
	return factCount, sampleFacts
}

func isProhibitionHeadName(pred string) bool {
	p := strings.ToLower(strings.TrimSpace(pred))
	for _, pref := range []string{"forbid", "prohibit", "verboten", "abgelehnt", "deny", "block", "revoked", "deontic_violation"} {
		if strings.HasPrefix(p, pref) {
			return true
		}
	}
	return false
}

func parsePredicateArityFromAtom(atom string) (string, int, bool) {
	s := strings.TrimSpace(strings.TrimSuffix(strings.TrimSpace(atom), "."))
	openIdx := strings.IndexByte(s, '(')
	closeIdx := strings.LastIndexByte(s, ')')
	if openIdx <= 0 || closeIdx <= openIdx {
		return "", 0, false
	}
	pred := strings.TrimSpace(s[:openIdx])
	if pred == "" || strings.HasPrefix(pred, ":") || strings.HasPrefix(pred, "!") {
		return "", 0, false
	}
	inner := strings.TrimSpace(s[openIdx+1 : closeIdx])
	if inner == "" {
		return pred, 0, true
	}
	return pred, countTopLevelCommaArgs(inner), true
}

func countTopLevelCommaArgs(inner string) int {
	arity := 1
	inQuote, escaped, depth := false, false, 0
	for i := 0; i < len(inner); i++ {
		c := inner[i]
		if escaped {
			escaped = false
			continue
		}
		if c == '\\' && inQuote {
			escaped = true
			continue
		}
		if c == '"' {
			inQuote = !inQuote
			continue
		}
		if inQuote {
			continue
		}
		switch c {
		case '(', '[':
			depth++
		case ')', ']':
			if depth > 0 {
				depth--
			}
		case ',':
			if depth == 0 {
				arity++
			}
		}
	}
	return arity
}

func isMangleIdentByte(c byte) bool {
	return (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') || c == '_'
}

func findMatchingParenEnd(s string, openIdx int) (int, bool) {
	depth, inQuote, escaped := 1, false, false
	for j := openIdx + 1; j < len(s); j++ {
		c := s[j]
		if escaped {
			escaped = false
			continue
		}
		if c == '\\' && inQuote {
			escaped = true
			continue
		}
		if c == '"' {
			inQuote = !inQuote
			continue
		}
		if !inQuote {
			switch c {
			case '(':
				depth++
			case ')':
				depth--
				if depth == 0 {
					return j + 1, true
				}
			}
		}
	}
	return 0, false
}

func extractInputPredicatesFromBody(body string) []string {
	var out []string
	seen := make(map[string]bool)
	for i := 0; i < len(body); i++ {
		if body[i] != '(' {
			continue
		}
		start := i
		for start > 0 && isMangleIdentByte(body[start-1]) {
			start--
		}
		lower := strings.ToLower(body[start:i])
		if !strings.HasPrefix(lower, "input_") && !strings.HasPrefix(lower, "req_") && !strings.HasPrefix(lower, "case_") {
			continue
		}
		endIdx, ok := findMatchingParenEnd(body, i)
		if !ok {
			continue
		}
		if p, arity, parsed := parsePredicateArityFromAtom(body[start:endIdx]); parsed {
			sig := fmt.Sprintf("%s/%d", p, arity)
			if !seen[sig] {
				seen[sig] = true
				out = append(out, sig)
			}
		}
	}
	return out
}

func sortedKeys(m map[string]bool) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}
