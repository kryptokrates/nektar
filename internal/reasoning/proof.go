package reasoning

import (
	"fmt"
	"maps"
	"sort"
	"strings"

	"codeberg.org/TauCeti/mangle-go/ast"
	"codeberg.org/TauCeti/mangle-go/factstore"
	"codeberg.org/TauCeti/mangle-go/parse"
)

type parsedCommittedRule struct {
	meta   CommittedRule
	clause ast.Clause
}

// EntailsWithProof evaluates facts + rules under Mangle stratified Datalog and, if goalLiteral is
// entailed, reconstructs a minimal, cycle-free, offline-verifiable DerivationStep proof tree.
func EntailsWithProof(facts []CommittedFact, rules []CommittedRule, goalLiteral string) (*DerivationStep, bool, error) {
	goalAtom, err := parse.Atom(strings.TrimSuffix(strings.TrimSpace(goalLiteral), "."))
	if err != nil {
		return nil, false, fmt.Errorf("mangle: invalid goal %q: %w", goalLiteral, err)
	}
	if err := ValidateDeterministicMangleAtom(goalAtom); err != nil {
		return nil, false, err
	}
	proofs, err := EntailsManyWithProof(facts, rules, []string{goalAtom.String()})
	if err != nil {
		return nil, false, err
	}
	step := proofs[goalAtom.String()]
	return step, step != nil, nil
}

// EntailsManyWithProof evaluates facts + rules in ONE single Google Mangle stratified fixed-point
// run and reconstructs offline-verifiable DerivationStep proof trees for every entailed goal in
// goalLiterals using one shared derivedMap and proofSearcher (eliminating duplicate evaluation on
// query + prohibition checks).
func EntailsManyWithProof(facts []CommittedFact, rules []CommittedRule, goalLiterals []string) (map[string]*DerivationStep, error) {
	if len(facts) > MaxMangleFacts {
		return nil, fmt.Errorf("mangle: fact count %d exceeds max %d", len(facts), MaxMangleFacts)
	}
	if len(rules) > MaxMangleRules {
		return nil, fmt.Errorf("mangle: rule count %d exceeds max %d", len(rules), MaxMangleRules)
	}
	if len(goalLiterals) == 0 {
		return map[string]*DerivationStep{}, nil
	}
	prog, err := CompileCommittedRules(rules)
	if err != nil {
		return nil, err
	}
	preparsed := PreparseCommittedFacts(facts)
	return EntailsPrecompiledManyWithProof(preparsed, prog, goalLiterals)
}

func isGroundAtomHead(a ast.Atom) bool {
	for _, arg := range a.Args {
		if !isGroundBaseTerm(arg) {
			return false
		}
	}
	return true
}

func evalFactsAndRules(factStrings, ruleStrings []string) (map[string]bool, error) {
	unit, err := AssembleCanonicalMangleUnit(factStrings, ruleStrings)
	if err != nil {
		return nil, err
	}
	return evalParsedMangleUnit(unit)
}

func indexDerivedAtomsByPred(derivedMap map[string]bool) map[string][]ast.Atom {
	derivedByPred := make(map[string][]ast.Atom)
	derivedKeys := make([]string, 0, len(derivedMap))
	for k := range derivedMap {
		derivedKeys = append(derivedKeys, k)
	}
	sort.Strings(derivedKeys)
	for _, k := range derivedKeys {
		if a, pErr := parse.Atom(k); pErr == nil {
			pk := predKey(a.Predicate)
			derivedByPred[pk] = append(derivedByPred[pk], a)
		}
	}
	return derivedByPred
}

type proofSearcher struct {
	baseByAtom    map[string]CommittedFact
	parsedRules   []parsedCommittedRule
	rulesByHead   map[ast.PredicateSym][]parsedCommittedRule
	derivedMap    map[string]bool
	derivedByPred map[string][]ast.Atom
	fs            factstore.MultiIndexedInMemoryStore
	hasFS         bool
	candCache     map[string][]ast.Atom
	memo          map[string]*DerivationNode
}

func (ps *proofSearcher) hasDerived(inst ast.Atom) bool {
	if ps.hasFS {
		return ps.fs.Contains(inst)
	}
	return ps.derivedMap[inst.String()]
}

func (ps *proofSearcher) candidateRulesForHead(pred ast.PredicateSym) []parsedCommittedRule {
	if ps.rulesByHead != nil {
		return ps.rulesByHead[pred]
	}
	candRules := make([]parsedCommittedRule, 0, 4)
	for _, pr := range ps.parsedRules {
		if pr.clause.Head.Predicate.Symbol == pred.Symbol && pr.clause.Head.Predicate.Arity == pred.Arity {
			candRules = append(candRules, pr)
		}
	}
	sort.SliceStable(candRules, func(i, j int) bool {
		return !clauseIsSelfRecursive(candRules[i].clause) && clauseIsSelfRecursive(candRules[j].clause)
	})
	return candRules
}

func (ps *proofSearcher) candidatesForPremise(p ast.Atom, env map[string]ast.BaseTerm) []ast.Atom {
	if !ps.hasFS {
		return ps.derivedByPred[predKey(p.Predicate)]
	}
	patArgs := make([]ast.BaseTerm, len(p.Args))
	for i, arg := range p.Args {
		switch v := arg.(type) {
		case ast.Constant:
			patArgs[i] = v
		case ast.Variable:
			if v.Symbol != "_" {
				if bound, ok := env[v.Symbol]; ok {
					if c, isConst := bound.(ast.Constant); isConst {
						patArgs[i] = c
						continue
					}
				}
			}
			patArgs[i] = ast.Variable{Symbol: "_"}
		case ast.ApplyFn:
			if sub, ok := substituteBaseTerm(v, env); ok {
				if c, isConst := sub.(ast.Constant); isConst {
					patArgs[i] = c
					continue
				}
			}
			patArgs[i] = ast.Variable{Symbol: "_"}
		default:
			patArgs[i] = ast.Variable{Symbol: "_"}
		}
	}
	queryPat := ast.Atom{Predicate: p.Predicate, Args: patArgs}
	patStr := queryPat.String()
	if ps.candCache != nil {
		if cached, ok := ps.candCache[patStr]; ok {
			return cached
		}
	}
	var cands []ast.Atom
	_ = ps.fs.GetFacts(queryPat, func(a ast.Atom) error {
		cands = append(cands, a)
		return nil
	})
	if len(cands) > 1 {
		strs := make([]string, len(cands))
		for i := range cands {
			strs[i] = cands[i].String()
		}
		idx := make([]int, len(cands))
		for i := range idx {
			idx[i] = i
		}
		sort.Slice(idx, func(i, j int) bool {
			return strs[idx[i]] < strs[idx[j]]
		})
		sorted := make([]ast.Atom, len(cands))
		for i, k := range idx {
			sorted[i] = cands[k]
		}
		cands = sorted
	}
	if ps.candCache != nil {
		ps.candCache[patStr] = cands
	}
	return cands
}

func (ps *proofSearcher) prove(target ast.Atom, visiting map[string]bool, depth int) (*DerivationNode, bool) {
	if depth > MaxDerivationDepth {
		return nil, false
	}
	ts := target.String()
	if cached, ok := ps.memo[ts]; ok {
		return cached, true
	}
	if bf, ok := ps.baseByAtom[ts]; ok {
		refCopy := bf.Ref
		n := &DerivationNode{Atom: ts, FactRef: &refCopy, FactHDP: bf.HDP}
		ps.memo[ts] = n
		return n, true
	}
	if visiting[ts] {
		return nil, false
	}
	visiting[ts] = true
	defer delete(visiting, ts)

	// Prefer non-recursive rules before self-recursive rules so transitive relations (same_as, subClassOf)
	// always find minimal-depth proofs first instead of burning recursion depth.
	candRules := ps.candidateRulesForHead(target.Predicate)

	for _, pr := range candRules {
		if pr.clause.Transform != nil {
			var tNode *DerivationNode
			var tOK bool
			if isDoAggregationTransform(pr.clause.Transform) {
				tNode, tOK = ps.proveDoAggregationRule(pr, target, visiting, depth)
			} else {
				tNode, tOK = ps.proveLetTransformRule(pr, target, visiting, depth)
			}
			if tOK && tNode != nil {
				ps.memo[ts] = tNode
				return tNode, true
			}
			continue
		}

		initBindings := make(map[string]ast.BaseTerm)
		hasFnHead := headHasApplyFn(pr.clause.Head)
		if hasFnHead {
			if !unifyAtomNonFnArgs(pr.clause.Head, target, initBindings) {
				continue
			}
		} else if !unifyAtom(pr.clause.Head, target, initBindings) {
			continue
		}

		orderedPremises := pr.clause.Premises
		if ps.rulesByHead == nil {
			orderedPremises = orderPremisesForProofSearch(pr.clause.Premises)
		}
		var matches []premiseMatchResult
		if hasFnHead {
			ps.matchAllPremises(orderedPremises, 0, initBindings, nil, visiting, depth, &matches)
		} else if prems, fEnv, ok := ps.matchPremises(orderedPremises, 0, initBindings, nil, visiting, depth); ok {
			matches = []premiseMatchResult{{nodes: prems, env: fEnv}}
		}

		for _, m := range matches {
			instHead, okH := substituteAtom(pr.clause.Head, m.env)
			if !okH || instHead.String() != ts {
				continue
			}
			strBindings := make(map[string]string, len(m.env))
			for k, v := range m.env {
				strBindings[k] = v.String()
			}
			step := &DerivationStep{
				DerivedAtom: ts,
				RuleRef:     pr.meta.Ref,
				RuleHash:    pr.meta.RuleHash,
				RuleText:    pr.meta.RuleText,
				Bindings:    strBindings,
				Premises:    m.nodes,
			}
			node := &DerivationNode{Atom: ts, Step: step}
			ps.memo[ts] = node
			return node, true
		}
	}
	return nil, false
}

func clauseIsSelfRecursive(cl ast.Clause) bool {
	hSym := cl.Head.Predicate.Symbol
	for _, pr := range cl.Premises {
		if a, ok := pr.(ast.Atom); ok && a.Predicate.Symbol == hSym {
			return true
		}
	}
	return false
}

func (ps *proofSearcher) matchPremises(
	premises []ast.Term,
	idx int,
	env map[string]ast.BaseTerm,
	acc []DerivationNode,
	visiting map[string]bool,
	depth int,
) ([]DerivationNode, map[string]ast.BaseTerm, bool) {
	if idx == len(premises) {
		return acc, env, true
	}
	switch p := premises[idx].(type) {
	case ast.Atom:
		return ps.matchAtomPremise(premises, idx, env, acc, visiting, depth)
	case ast.NegAtom:
		inst, ok := substituteAtom(p.Atom, env)
		if !ok || ps.hasDerived(inst) {
			return nil, nil, false
		}
		return ps.matchPremises(premises, idx+1, env, append(acc, DerivationNode{Atom: inst.String(), Negated: true}), visiting, depth)
	case ast.Eq:
		nextEnv, ok := applyEqPremise(p, env)
		if !ok {
			return nil, nil, false
		}
		return ps.matchPremises(premises, idx+1, nextEnv, acc, visiting, depth)
	case ast.Ineq:
		l, lok := substituteBaseTerm(p.Left, env)
		r, rok := substituteBaseTerm(p.Right, env)
		if !lok || !rok || l.String() == r.String() {
			return nil, nil, false
		}
		return ps.matchPremises(premises, idx+1, env, acc, visiting, depth)
	default:
		return nil, nil, false
	}
}

func (ps *proofSearcher) matchAtomPremise(
	premises []ast.Term,
	idx int,
	env map[string]ast.BaseTerm,
	acc []DerivationNode,
	visiting map[string]bool,
	depth int,
) ([]DerivationNode, map[string]ast.BaseTerm, bool) {
	p := premises[idx].(ast.Atom)
	if isDeterministicBuiltinPred(p.Predicate) {
		nextEnvs, ok := decideBuiltinPremise(p, env)
		if !ok {
			return nil, nil, false
		}
		for _, ne := range nextEnvs {
			if nodes, finalEnv, okM := ps.matchPremises(premises, idx+1, ne, acc, visiting, depth); okM {
				return nodes, finalEnv, true
			}
		}
		return nil, nil, false
	}
	for _, cand := range ps.candidatesForPremise(p, env) {
		nextEnv := cloneEnv(env)
		if !unifyAtom(p, cand, nextEnv) {
			continue
		}
		subNode, ok := ps.prove(cand, visiting, depth+1)
		if !ok {
			continue
		}
		if nodes, finalEnv, ok := ps.matchPremises(premises, idx+1, nextEnv, append(acc, *subNode), visiting, depth); ok {
			return nodes, finalEnv, true
		}
	}
	return nil, nil, false
}

func predKey(p ast.PredicateSym) string {
	return fmt.Sprintf("%s/%d", p.Symbol, p.Arity)
}

func cloneEnv(src map[string]ast.BaseTerm) map[string]ast.BaseTerm {
	dst := make(map[string]ast.BaseTerm, len(src)+2)
	maps.Copy(dst, src)
	return dst
}

func unifyAtom(pattern, ground ast.Atom, env map[string]ast.BaseTerm) bool {
	if pattern.Predicate.Symbol != ground.Predicate.Symbol || len(pattern.Args) != len(ground.Args) {
		return false
	}
	for i := range pattern.Args {
		if !unifyTerm(pattern.Args[i], ground.Args[i], env) {
			return false
		}
	}
	return true
}

func unifyTerm(pattern, ground ast.BaseTerm, env map[string]ast.BaseTerm) bool {
	switch p := pattern.(type) {
	case ast.Variable:
		if p.Symbol == "_" {
			return true
		}
		if cur, ok := env[p.Symbol]; ok {
			return cur.String() == ground.String()
		}
		env[p.Symbol] = ground
		return true
	case ast.Constant:
		return p.String() == ground.String()
	case ast.ApplyFn:
		g, ok := ground.(ast.ApplyFn)
		if !ok || p.Function.Symbol != g.Function.Symbol || len(p.Args) != len(g.Args) {
			return false
		}
		for i := range p.Args {
			if !unifyTerm(p.Args[i], g.Args[i], env) {
				return false
			}
		}
		return true
	default:
		return false
	}
}

func substituteAtom(a ast.Atom, env map[string]ast.BaseTerm) (ast.Atom, bool) {
	args := make([]ast.BaseTerm, len(a.Args))
	for i, arg := range a.Args {
		sub, ok := substituteBaseTerm(arg, env)
		if !ok {
			return ast.Atom{}, false
		}
		args[i] = sub
	}
	return ast.Atom{Predicate: a.Predicate, Args: args}, true
}

func substituteBaseTerm(t ast.BaseTerm, env map[string]ast.BaseTerm) (ast.BaseTerm, bool) {
	switch v := t.(type) {
	case ast.Constant:
		if err := ValidateDeterministicMangleBaseTerm(v); err != nil {
			return nil, false
		}
		return v, true
	case ast.Variable:
		b, ok := env[v.Symbol]
		return b, ok
	case ast.ApplyFn:
		args := make([]ast.BaseTerm, len(v.Args))
		for i, a := range v.Args {
			sub, ok := substituteBaseTerm(a, env)
			if !ok {
				return nil, false
			}
			args[i] = sub
		}
		return evalGroundApplyFn(ast.ApplyFn{Function: v.Function, Args: args})
	default:
		return nil, false
	}
}

func premiseOrderBucket(t ast.Term) int {
	switch p := t.(type) {
	case ast.Atom:
		if isDeterministicBuiltinPred(p.Predicate) {
			return 2
		}
		return 0
	case ast.Eq:
		return 1
	case ast.Ineq:
		return 3
	case ast.NegAtom:
		return 4
	default:
		return 5
	}
}

func orderPremisesForProofSearch(premises []ast.Term) []ast.Term {
	if len(premises) <= 1 {
		return premises
	}
	out := make([]ast.Term, len(premises))
	copy(out, premises)
	sort.SliceStable(out, func(i, j int) bool {
		return premiseOrderBucket(out[i]) < premiseOrderBucket(out[j])
	})
	return out
}

func normalizeClauseWildcards(cl ast.Clause) ast.Clause {
	nextID := 0
	var rewriteTerm func(t ast.BaseTerm) ast.BaseTerm
	rewriteTerm = func(t ast.BaseTerm) ast.BaseTerm {
		switch v := t.(type) {
		case ast.Variable:
			if v.Symbol == "_" {
				sym := fmt.Sprintf("__w%d", nextID)
				nextID++
				return ast.Variable{Symbol: sym}
			}
			return v
		case ast.ApplyFn:
			args := make([]ast.BaseTerm, len(v.Args))
			for i, a := range v.Args {
				args[i] = rewriteTerm(a)
			}
			return ast.ApplyFn{Function: v.Function, Args: args}
		default:
			return t
		}
	}
	rewriteAtom := func(a ast.Atom) ast.Atom {
		args := make([]ast.BaseTerm, len(a.Args))
		for i, arg := range a.Args {
			args[i] = rewriteTerm(arg)
		}
		return ast.Atom{Predicate: a.Predicate, Args: args}
	}
	out := cl
	out.Head = rewriteAtom(cl.Head)
	if len(cl.Premises) > 0 {
		out.Premises = make([]ast.Term, len(cl.Premises))
		for i, pr := range cl.Premises {
			switch p := pr.(type) {
			case ast.Atom:
				out.Premises[i] = rewriteAtom(p)
			case ast.NegAtom:
				out.Premises[i] = ast.NegAtom{Atom: rewriteAtom(p.Atom)}
			case ast.Eq:
				out.Premises[i] = ast.Eq{Left: rewriteTerm(p.Left), Right: rewriteTerm(p.Right)}
			case ast.Ineq:
				out.Premises[i] = ast.Ineq{Left: rewriteTerm(p.Left), Right: rewriteTerm(p.Right)}
			default:
				out.Premises[i] = pr
			}
		}
	}
	return out
}
