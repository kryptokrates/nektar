package gatectx

import (
	"fmt"
	"sort"
	"strings"

	"codeberg.org/TauCeti/mangle-go/ast"
	"github.com/kryptokrates/nektar-core/lattice"
	"github.com/kryptokrates/nektar-core/protocol"
	"github.com/kryptokrates/nektar/internal/reasoning"
)

// UnprovableHintInput carries snapshot and query state for constructing operator-friendly UNPROVABLE diagnostics.
type UnprovableHintInput struct {
	Verdict              protocol.AdjudicationVerdict
	Shard                string
	NormQuery            string
	HasExplicitKeyRing   bool
	HasEvalRes           bool
	UnlockedFactCount    int
	TotalFactRecords     int
	UserRuleRecords      int
	ProhibitionQueryAtom string
	HasL0ForbidHeads     bool
	PreparsedFacts       []reasoning.PreparsedFact
	PrecompiledRules     *reasoning.CompiledProgram
	QueryAtom            ast.Atom
	ExtraFacts           []string
}

// BuildUnprovableDiagnosticHint diagnoses why an adjudication returned UNPROVABLE without leaking unopened ciphertext.
func BuildUnprovableDiagnosticHint(in UnprovableHintInput) string {
	if in.Verdict != protocol.VerdictUnprovable {
		return ""
	}
	if in.HasExplicitKeyRing && in.HasEvalRes && in.UnlockedFactCount == 0 && in.TotalFactRecords > 0 {
		return fmt.Sprintf(
			"explicit Clearance KeyRing unlocked 0 of %d facts in space %q; verify space, epoch range, allowed Access Levels, and allowed Domains (default domain is %q)",
			in.TotalFactRecords, in.Shard, lattice.DefaultDomain,
		)
	}
	if in.TotalFactRecords == 0 && in.UserRuleRecords == 0 && len(in.ExtraFacts) == 0 {
		return fmt.Sprintf(
			"space %q Rules are empty (0 committed facts, 0 user rules); add facts via rules(action=\"add_facts\") / 'nektar assert' and rules via rules(action=\"add_rules\") / 'nektar rule'",
			in.Shard,
		)
	}
	target := in.QueryAtom.Predicate
	if target.Symbol == "" {
		return ""
	}
	if !definesPredicate(in.PreparsedFacts, in.PrecompiledRules, target, in.ExtraFacts) {
		known := collectKnownPredicates(in.PreparsedFacts, in.PrecompiledRules, in.ExtraFacts)
		if sug := SuggestPredicateMismatch(target, known); sug != "" {
			return fmt.Sprintf("query predicate %s/%d has no matching facts or rule heads in unlocked space %q (%s)", target.Symbol, target.Arity, in.Shard, sug)
		}
		return fmt.Sprintf("query predicate %s/%d has no matching facts or rule heads in unlocked space %q", target.Symbol, target.Arity, in.Shard)
	}
	if strings.TrimSpace(in.ProhibitionQueryAtom) == "" && in.HasL0ForbidHeads {
		return fmt.Sprintf(
			"query %s was not entailed; space %q defines Public-level prohibition rules — pass prohibitionQueryAtom to emit an explicit DENIED proof when a ban applies",
			in.NormQuery, in.Shard,
		)
	}
	return ""
}

func definesPredicate(facts []reasoning.PreparsedFact, rules *reasoning.CompiledProgram, target ast.PredicateSym, extraFacts []string) bool {
	if rules != nil && rules.HasHead(target) {
		return true
	}
	for i := range facts {
		if facts[i].Atom.Predicate == target {
			return true
		}
	}
	for _, raw := range extraFacts {
		if a, ok := reasoning.ParseGroundFact(raw); ok && a.Predicate == target {
			return true
		}
	}
	return false
}

func collectKnownPredicates(facts []reasoning.PreparsedFact, rules *reasoning.CompiledProgram, extraFacts []string) []ast.PredicateSym {
	seen := make(map[ast.PredicateSym]struct{})
	add := func(p ast.PredicateSym) {
		if p.Symbol == "" || reasoning.IsReservedSystemPredicate(p.Symbol) {
			return
		}
		seen[p] = struct{}{}
	}
	for i := range facts {
		add(facts[i].Atom.Predicate)
	}
	if rules != nil {
		for _, p := range rules.HeadPredicates() {
			add(p)
		}
	}
	for _, raw := range extraFacts {
		if a, ok := reasoning.ParseGroundFact(raw); ok {
			add(a.Predicate)
		}
	}
	out := make([]ast.PredicateSym, 0, len(seen))
	for p := range seen {
		out = append(out, p)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Symbol != out[j].Symbol {
			return out[i].Symbol < out[j].Symbol
		}
		return out[i].Arity < out[j].Arity
	})
	return out
}
