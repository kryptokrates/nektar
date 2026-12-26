package judge

import (
	"fmt"
	"sort"
	"strings"

	"codeberg.org/TauCeti/mangle-go/ast"
	"github.com/kryptokrates/nektar-core/lattice"
	"github.com/kryptokrates/nektar/internal/judge/gatectx"
	"github.com/kryptokrates/nektar/internal/reasoning"

	"github.com/kryptokrates/nektar-core/protocol"
)

// DenialSource tags which enforcement layer produced a DENIED verdict so callers and auditors
// never have to guess whether PolicyDAG, an L0 Mangle prohibition, a cited-fragment policy guard,
// or an iLang v5.0 survival/escalation gate blocked execution.
const (
	DenialSourcePolicyDAGQuery      = "policy_dag_query"
	DenialSourceProhibitionEntailed = "prohibition_entailed"
	DenialSourcePolicyDAGCitation   = "policy_dag_citation"
	DenialSourceILangHardStop       = "ilang_hard_stop"
	DenialSourceILangEscalated      = "ilang_escalated"
)

func buildUnprovableDiagnosticHint(f adjFinalizeInput, qAtom ast.Atom, extraFacts []string) string {
	if f.verdict != protocol.VerdictUnprovable {
		return ""
	}
	if f.in.KeyRing != nil && f.evalRes != nil && f.evalRes.UnlockedFactCount == 0 && len(f.factRecs) > 0 {
		return fmt.Sprintf(
			"explicit Clearance KeyRing unlocked 0 of %d facts in space %q; verify space, epoch range, allowed Access Levels, and allowed Domains (default domain is %q)",
			len(f.factRecs), f.shard, lattice.DefaultDomain,
		)
	}
	userRuleRecords := 0
	if f.snap != nil && len(f.snap.EvalRuleRecords) > 1 {
		userRuleRecords = len(f.snap.EvalRuleRecords) - 1
	}
	if len(f.factRecs) == 0 && userRuleRecords == 0 && len(extraFacts) == 0 {
		return fmt.Sprintf(
			"space %q Rules are empty (0 committed facts, 0 user rules); add facts via rules(action=\"add_facts\") / 'nektar assert' and rules via rules(action=\"add_rules\") / 'nektar rule'",
			f.shard,
		)
	}
	target := qAtom.Predicate
	if target.Symbol == "" {
		return ""
	}
	if !snapshotDefinesPredicate(f.snap, target, extraFacts) {
		known := collectKnownUnlockedPredicates(f.snap, extraFacts)
		if sug := gatectx.SuggestPredicateMismatch(target, known); sug != "" {
			return fmt.Sprintf("query predicate %s/%d has no matching facts or rule heads in unlocked space %q (%s)", target.Symbol, target.Arity, f.shard, sug)
		}
		return fmt.Sprintf("query predicate %s/%d has no matching facts or rule heads in unlocked space %q", target.Symbol, target.Arity, f.shard)
	}
	if strings.TrimSpace(f.in.ProhibitionQueryAtom) == "" && f.snap != nil && len(f.snap.L0ForbidHeads) > 0 {
		return fmt.Sprintf(
			"query %s was not entailed; space %q defines Public-level prohibition rules — pass prohibitionQueryAtom to emit an explicit DENIED proof when a ban applies",
			f.normQuery, f.shard,
		)
	}
	return ""
}

func snapshotDefinesPredicate(snap *CompiledShardSnapshot, target ast.PredicateSym, extraFacts []string) bool {
	if snap != nil {
		if snap.PrecompiledRules != nil && snap.PrecompiledRules.HasHead(target) {
			return true
		}
		for i := range snap.PreparsedFacts {
			if snap.PreparsedFacts[i].Atom.Predicate == target {
				return true
			}
		}
	}
	for _, raw := range extraFacts {
		if a, ok := reasoning.ParseGroundFact(raw); ok && a.Predicate == target {
			return true
		}
	}
	return false
}

func collectKnownUnlockedPredicates(snap *CompiledShardSnapshot, extraFacts []string) []ast.PredicateSym {
	seen := make(map[ast.PredicateSym]struct{})
	add := func(p ast.PredicateSym) {
		if p.Symbol == "" || reasoning.IsReservedSystemPredicate(p.Symbol) {
			return
		}
		seen[p] = struct{}{}
	}
	if snap != nil {
		for i := range snap.PreparsedFacts {
			add(snap.PreparsedFacts[i].Atom.Predicate)
		}
		if snap.PrecompiledRules != nil {
			for _, p := range snap.PrecompiledRules.HeadPredicates() {
				add(p)
			}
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
