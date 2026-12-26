package judge

import (
	"codeberg.org/TauCeti/mangle-go/ast"
	"github.com/kryptokrates/nektar/internal/judge/gatectx"
	"github.com/kryptokrates/nektar/internal/reasoning"
)

const (
	DenialSourcePolicyDAGQuery      = "policy_dag_query"
	DenialSourceProhibitionEntailed = "prohibition_entailed"
	DenialSourcePolicyDAGCitation   = "policy_dag_citation"
	DenialSourceILangHardStop       = "ilang_hard_stop"
	DenialSourceILangEscalated      = "ilang_escalated"
)

func buildUnprovableDiagnosticHint(f adjFinalizeInput, qAtom ast.Atom, extraFacts []string) string {
	var facts []reasoning.PreparsedFact
	var rules *reasoning.CompiledProgram
	userRules, hasL0Forbid := 0, false
	if f.snap != nil {
		facts, rules = f.snap.PreparsedFacts, f.snap.PrecompiledRules
		if len(f.snap.EvalRuleRecords) > 1 {
			userRules = len(f.snap.EvalRuleRecords) - 1
		}
		hasL0Forbid = len(f.snap.L0ForbidHeads) > 0
	}
	unlocked := 0
	if f.evalRes != nil {
		unlocked = f.evalRes.UnlockedFactCount
	}
	return gatectx.BuildUnprovableDiagnosticHint(gatectx.UnprovableHintInput{
		Verdict: f.verdict, Shard: f.shard, NormQuery: f.normQuery,
		HasExplicitKeyRing: f.in.KeyRing != nil, HasEvalRes: f.evalRes != nil,
		UnlockedFactCount: unlocked, TotalFactRecords: len(f.factRecs), UserRuleRecords: userRules,
		ProhibitionQueryAtom: f.in.ProhibitionQueryAtom, HasL0ForbidHeads: hasL0Forbid,
		PreparsedFacts: facts, PrecompiledRules: rules, QueryAtom: qAtom, ExtraFacts: extraFacts,
	})
}
