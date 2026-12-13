package reasoning

import (
	"errors"
	"fmt"
	"sort"
	"strings"

	"codeberg.org/TauCeti/mangle-go/ast"
	"codeberg.org/TauCeti/mangle-go/builtin"
	"codeberg.org/TauCeti/mangle-go/engine"
	"codeberg.org/TauCeti/mangle-go/functional"
	"codeberg.org/TauCeti/mangle-go/unionfind"
)

func isDeterministicBuiltinPred(pred ast.PredicateSym) bool {
	if !strings.HasPrefix(pred.Symbol, ":") || strings.HasPrefix(pred.Symbol, ":float:") {
		return false
	}
	_, ok := builtin.Predicates[pred]
	return ok
}

func envToConstSubst(env map[string]ast.BaseTerm) ast.ConstSubstList {
	if len(env) == 0 {
		return nil
	}
	keys := make([]string, 0, len(env))
	for k := range env {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	var subst ast.ConstSubstList
	for _, k := range keys {
		if c, ok := env[k].(ast.Constant); ok {
			subst = subst.Extend(ast.Variable{Symbol: k}, c)
		}
	}
	return subst
}

func evalGroundApplyFn(fn ast.ApplyFn) (ast.BaseTerm, bool) {
	if err := ValidateDeterministicMangleBaseTerm(fn); err != nil {
		return nil, false
	}
	res, err := functional.EvalExpr(fn, nil)
	if err != nil || res == nil || !isGroundBaseTerm(res) {
		return nil, false
	}
	if err := ValidateDeterministicMangleBaseTerm(res); err != nil {
		return nil, false
	}
	return res, true
}

// substitutePartialAtom substitutes any currently bound variables in `a` and evaluates any ground `fn:*` args,
// leaving unbound output variables intact for output-producing built-ins (e.g. `:list:member`, `:match_pair`).
func substitutePartialAtom(a ast.Atom, env map[string]ast.BaseTerm) (ast.Atom, []ast.Variable, bool) {
	if err := ValidateDeterministicMangleAtom(a); err != nil {
		return ast.Atom{}, nil, false
	}
	args := make([]ast.BaseTerm, len(a.Args))
	var unbound []ast.Variable
	seenUnbound := make(map[string]bool)
	for i, arg := range a.Args {
		sub, freeVars, ok := substitutePartialBaseTerm(arg, env)
		if !ok {
			return ast.Atom{}, nil, false
		}
		args[i] = sub
		for _, fv := range freeVars {
			if !seenUnbound[fv.Symbol] {
				seenUnbound[fv.Symbol] = true
				unbound = append(unbound, fv)
			}
		}
	}
	return ast.Atom{Predicate: a.Predicate, Args: args}, unbound, true
}

func substitutePartialBaseTerm(t ast.BaseTerm, env map[string]ast.BaseTerm) (ast.BaseTerm, []ast.Variable, bool) {
	switch v := t.(type) {
	case ast.Constant:
		return v, nil, ValidateDeterministicMangleBaseTerm(v) == nil
	case ast.Variable:
		if b, ok := env[v.Symbol]; ok {
			return b, nil, true
		}
		return v, []ast.Variable{v}, true
	case ast.ApplyFn:
		args := make([]ast.BaseTerm, len(v.Args))
		allGround := true
		for i, a := range v.Args {
			sub, freeVars, ok := substitutePartialBaseTerm(a, env)
			if !ok {
				return nil, nil, false
			}
			if len(freeVars) > 0 {
				allGround = false
			}
			args[i] = sub
		}
		fn := ast.ApplyFn{Function: v.Function, Args: args}
		if !allGround {
			// Cannot evaluate an ApplyFn until all input variables are bound.
			return nil, nil, false
		}
		res, ok := evalGroundApplyFn(fn)
		return res, nil, ok
	default:
		return nil, nil, false
	}
}

func decideBuiltinPremise(p ast.Atom, env map[string]ast.BaseTerm) ([]map[string]ast.BaseTerm, bool) {
	partAtom, freeVars, ok := substitutePartialAtom(p, env)
	if !ok {
		return nil, false
	}
	uf := unionfind.New()
	okDecide, ufs, err := builtin.Decide(partAtom, &uf)
	if err != nil || !okDecide {
		return nil, false
	}
	if len(freeVars) == 0 {
		return []map[string]ast.BaseTerm{env}, true
	}
	var outEnvs []map[string]ast.BaseTerm
	for _, nextUF := range ufs {
		nextEnv := cloneEnv(env)
		if nextUF != nil {
			allBound := true
			for _, fv := range freeVars {
				val := nextUF.Get(fv)
				if val == nil || !isGroundBaseTerm(val) {
					allBound = false
					break
				}
				if err := ValidateDeterministicMangleBaseTerm(val); err != nil {
					allBound = false
					break
				}
				nextEnv[fv.Symbol] = val
			}
			if !allBound {
				continue
			}
		}
		outEnvs = append(outEnvs, nextEnv)
	}
	return outEnvs, len(outEnvs) > 0
}

func headHasApplyFn(a ast.Atom) bool {
	for _, arg := range a.Args {
		if _, ok := arg.(ast.ApplyFn); ok {
			return true
		}
	}
	return false
}

func unifyAtomNonFnArgs(pattern, ground ast.Atom, env map[string]ast.BaseTerm) bool {
	if pattern.Predicate.Symbol != ground.Predicate.Symbol || len(pattern.Args) != len(ground.Args) {
		return false
	}
	for i := range pattern.Args {
		if _, isFn := pattern.Args[i].(ast.ApplyFn); isFn {
			continue
		}
		if !unifyTerm(pattern.Args[i], ground.Args[i], env) {
			return false
		}
	}
	return true
}

func isDoAggregationTransform(tr *ast.Transform) bool {
	for cur := tr; cur != nil; cur = cur.Next {
		if !cur.IsLetTransform() {
			return true
		}
	}
	return false
}

func extractDoGroupByVars(tr *ast.Transform) []string {
	for cur := tr; cur != nil; cur = cur.Next {
		if cur.IsLetTransform() {
			continue
		}
		if len(cur.Statements) > 0 && cur.Statements[0].Var == nil {
			var vars []string
			for _, arg := range cur.Statements[0].Fn.Args {
				if v, ok := arg.(ast.Variable); ok && v.Symbol != "_" {
					vars = append(vars, v.Symbol)
				}
			}
			return vars
		}
	}
	return nil
}

func canonicalBindingsSortKey(b map[string]string) string {
	if len(b) == 0 {
		return ""
	}
	keys := make([]string, 0, len(b))
	for k := range b {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	var sb strings.Builder
	for _, k := range keys {
		fmt.Fprintf(&sb, "%d:%s=%d:%s|", len(k), k, len(b[k]), b[k])
	}
	return sb.String()
}

func evalClauseTransformSingle(head ast.Atom, tr ast.Transform, rows []ast.ConstSubstList) ([]ast.Atom, error) {
	var emitted []ast.Atom
	err := engine.EvalTransform(head, tr, rows, func(a ast.Atom) bool {
		emitted = append(emitted, a)
		return true
	})
	if err != nil {
		return nil, err
	}
	return emitted, nil
}

type premiseMatchResult struct {
	nodes []DerivationNode
	env   map[string]ast.BaseTerm
}

func (ps *proofSearcher) matchAllPremises(
	premises []ast.Term,
	idx int,
	env map[string]ast.BaseTerm,
	acc []DerivationNode,
	visiting map[string]bool,
	depth int,
	out *[]premiseMatchResult,
) {
	if len(*out) >= MaxMangleFacts {
		return
	}
	if idx == len(premises) {
		nodesCopy := make([]DerivationNode, len(acc))
		copy(nodesCopy, acc)
		*out = append(*out, premiseMatchResult{nodes: nodesCopy, env: cloneEnv(env)})
		return
	}
	switch p := premises[idx].(type) {
	case ast.Atom:
		if isDeterministicBuiltinPred(p.Predicate) {
			nextEnvs, ok := decideBuiltinPremise(p, env)
			if !ok {
				return
			}
			for _, ne := range nextEnvs {
				ps.matchAllPremises(premises, idx+1, ne, acc, visiting, depth, out)
			}
			return
		}
		for _, cand := range ps.derivedByPred[predKey(p.Predicate)] {
			nextEnv := cloneEnv(env)
			if !unifyAtom(p, cand, nextEnv) {
				continue
			}
			subNode, ok := ps.prove(cand, visiting, depth+1)
			if !ok {
				continue
			}
			ps.matchAllPremises(premises, idx+1, nextEnv, append(acc, *subNode), visiting, depth, out)
		}
	case ast.NegAtom:
		inst, ok := substituteAtom(p.Atom, env)
		if !ok || ps.derivedMap[inst.String()] {
			return
		}
		ps.matchAllPremises(premises, idx+1, env, append(acc, DerivationNode{Atom: inst.String(), Negated: true}), visiting, depth, out)
	case ast.Eq:
		nextEnv, ok := applyEqPremise(p, env)
		if !ok {
			return
		}
		ps.matchAllPremises(premises, idx+1, nextEnv, acc, visiting, depth, out)
	case ast.Ineq:
		l, lok := substituteBaseTerm(p.Left, env)
		r, rok := substituteBaseTerm(p.Right, env)
		if !lok || !rok || l.String() == r.String() {
			return
		}
		ps.matchAllPremises(premises, idx+1, env, acc, visiting, depth, out)
	}
}

func applyEqPremise(p ast.Eq, env map[string]ast.BaseTerm) (map[string]ast.BaseTerm, bool) {
	nextEnv := cloneEnv(env)
	l, lok := substituteBaseTerm(p.Left, nextEnv)
	r, rok := substituteBaseTerm(p.Right, nextEnv)
	switch {
	case lok && rok:
		return nextEnv, l.String() == r.String()
	case lok && !rok:
		return nextEnv, unifyTerm(p.Right, l, nextEnv)
	case !lok && rok:
		return nextEnv, unifyTerm(p.Left, r, nextEnv)
	default:
		return nil, false
	}
}

func (ps *proofSearcher) proveLetTransformRule(
	pr parsedCommittedRule,
	target ast.Atom,
	visiting map[string]bool,
	depth int,
) (*DerivationNode, bool) {
	ordered := orderPremisesForProofSearch(pr.clause.Premises)
	var matches []premiseMatchResult
	ps.matchAllPremises(ordered, 0, make(map[string]ast.BaseTerm), nil, visiting, depth, &matches)
	ts := target.String()
	for _, m := range matches {
		emitted, err := evalClauseTransformSingle(pr.clause.Head, *pr.clause.Transform, []ast.ConstSubstList{envToConstSubst(m.env)})
		if err != nil {
			continue
		}
		found := false
		for _, a := range emitted {
			if a.String() == ts {
				found = true
				break
			}
		}
		if !found {
			continue
		}
		strB := make(map[string]string, len(m.env))
		for k, v := range m.env {
			strB[k] = v.String()
		}
		step := &DerivationStep{
			DerivedAtom: ts,
			RuleRef:     pr.meta.Ref,
			RuleHash:    pr.meta.RuleHash,
			RuleText:    pr.meta.RuleText,
			Bindings:    strB,
			Premises:    m.nodes,
		}
		return &DerivationNode{Atom: ts, Step: step}, true
	}
	return nil, false
}

func extractClauseCoveredPreds(cl ast.Clause, groupKeyVals map[string]string) []CoveredPredRef {
	seen := make(map[string]bool)
	var out []CoveredPredRef
	recordAtom := func(a ast.Atom) {
		sym := a.Predicate.Symbol
		if sym == "" || strings.HasPrefix(sym, ":") {
			return
		}
		var bp []string
		if len(a.Args) > 0 {
			switch arg0 := a.Args[0].(type) {
			case ast.Constant:
				bp = []string{arg0.String()}
			case ast.Variable:
				if val, ok := groupKeyVals[arg0.Symbol]; ok && val != "" {
					bp = []string{val}
				}
			}
		}
		key := sym + "\x00" + strings.Join(bp, "\x00")
		if seen[key] {
			return
		}
		seen[key] = true
		out = append(out, CoveredPredRef{Predicate: sym, BoundPrefix: bp})
	}
	for _, pr := range cl.Premises {
		switch pt := pr.(type) {
		case ast.Atom:
			recordAtom(pt)
		case ast.NegAtom:
			recordAtom(pt.Atom)
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Predicate != out[j].Predicate {
			return out[i].Predicate < out[j].Predicate
		}
		return strings.Join(out[i].BoundPrefix, "\x00") < strings.Join(out[j].BoundPrefix, "\x00")
	})
	return out
}

func (ps *proofSearcher) proveDoAggregationRule(
	pr parsedCommittedRule,
	target ast.Atom,
	visiting map[string]bool,
	depth int,
) (*DerivationNode, bool) {
	cl := pr.clause
	groupVars := extractDoGroupByVars(cl.Transform)
	groupVarSet := make(map[string]bool, len(groupVars))
	for _, gv := range groupVars {
		groupVarSet[gv] = true
	}

	initGroupEnv := make(map[string]ast.BaseTerm)
	for i := 0; i < len(cl.Head.Args) && i < len(target.Args); i++ {
		switch ha := cl.Head.Args[i].(type) {
		case ast.Constant:
			if ha.String() != target.Args[i].String() {
				return nil, false
			}
		case ast.Variable:
			if groupVarSet[ha.Symbol] {
				if prev, exists := initGroupEnv[ha.Symbol]; exists && prev.String() != target.Args[i].String() {
					return nil, false
				}
				initGroupEnv[ha.Symbol] = target.Args[i]
			}
		}
	}

	ordered := orderPremisesForProofSearch(cl.Premises)
	var matches []premiseMatchResult
	ps.matchAllPremises(ordered, 0, initGroupEnv, nil, visiting, depth, &matches)
	if len(matches) == 0 && len(groupVars) > 0 {
		return nil, false
	}

	// Partition matches into distinct group-by buckets so even group keys absent from Head work cleanly.
	type groupBucket struct {
		keyVals map[string]string
		rows    []AggregationRow
	}
	buckets := make(map[string]*groupBucket)
	var bucketOrder []string
	if len(matches) == 0 && len(groupVars) == 0 {
		buckets[""] = &groupBucket{keyVals: map[string]string{}}
		bucketOrder = append(bucketOrder, "")
	}
	for _, m := range matches {
		kv := make(map[string]string, len(groupVars))
		var gkBuilder strings.Builder
		valid := true
		for _, gv := range groupVars {
			val, ok := m.env[gv]
			if !ok {
				valid = false
				break
			}
			s := val.String()
			kv[gv] = s
			fmt.Fprintf(&gkBuilder, "%d:%s=%d:%s|", len(gv), gv, len(s), s)
		}
		if !valid {
			continue
		}
		gk := gkBuilder.String()
		b, exists := buckets[gk]
		if !exists {
			b = &groupBucket{keyVals: kv}
			buckets[gk] = b
			bucketOrder = append(bucketOrder, gk)
		}
		strB := make(map[string]string, len(m.env))
		for k, v := range m.env {
			strB[k] = v.String()
		}
		b.rows = append(b.rows, AggregationRow{
			Bindings: strB,
			Premises: m.nodes,
		})
	}
	sort.Strings(bucketOrder)
	ts := target.String()

	for _, gk := range bucketOrder {
		b := buckets[gk]
		// Canonically sort & deduplicate body rows by binding assignment so reducer order is 100% deterministic.
		sort.Slice(b.rows, func(i, j int) bool {
			return canonicalBindingsSortKey(b.rows[i].Bindings) < canonicalBindingsSortKey(b.rows[j].Bindings)
		})
		var dedupRows []AggregationRow
		var substRows []ast.ConstSubstList
		lastKey := "\x00__none__"
		for _, r := range b.rows {
			sk := canonicalBindingsSortKey(r.Bindings)
			if sk == lastKey {
				continue
			}
			lastKey = sk
			rowEnv, err := parseGroundBindings(r.Bindings)
			if err != nil {
				continue
			}
			dedupRows = append(dedupRows, r)
			substRows = append(substRows, envToConstSubst(rowEnv))
		}
		emitted, err := evalClauseTransformSingle(cl.Head, *cl.Transform, substRows)
		if err != nil {
			continue
		}
		matched := false
		for _, a := range emitted {
			if a.String() == ts {
				matched = true
				break
			}
		}
		if !matched {
			continue
		}
		var flatPremises []DerivationNode
		seenPrem := make(map[string]bool)
		for _, r := range dedupRows {
			for _, pn := range r.Premises {
				pk := fmt.Sprintf("%t:%s", pn.Negated, pn.Atom)
				if !seenPrem[pk] {
					seenPrem[pk] = true
					flatPremises = append(flatPremises, pn)
				}
			}
		}
		step := &DerivationStep{
			DerivedAtom: ts,
			RuleRef:     pr.meta.Ref,
			RuleHash:    pr.meta.RuleHash,
			RuleText:    pr.meta.RuleText,
			Bindings:    b.keyVals,
			Premises:    flatPremises,
			Aggregation: &AggregationProof{
				TransformText:  cl.Transform.String(),
				GroupKeyVals:   b.keyVals,
				SortedBodyRows: dedupRows,
				CoveredPreds:   extractClauseCoveredPreds(cl, b.keyVals),
			},
		}
		return &DerivationNode{Atom: ts, Step: step}, true
	}
	return nil, false
}

func verifyLetTransformStep(
	step *DerivationStep,
	cl ast.Clause,
	env map[string]ast.BaseTerm,
	factVer FactVerifier,
	ruleVer RuleVerifier,
	negVer NegationVerifier,
	depth int,
) error {
	if step.Aggregation != nil {
		return errors.New("proof: unexpected AggregationProof on row-level let transform")
	}
	premByAtom := make(map[string]DerivationNode, len(step.Premises))
	for _, pn := range step.Premises {
		premByAtom[pn.Atom] = pn
	}
	for _, pr := range cl.Premises {
		if err := verifyRulePremise(pr, env, premByAtom, factVer, ruleVer, negVer, depth); err != nil {
			return err
		}
	}
	emitted, err := evalClauseTransformSingle(cl.Head, *cl.Transform, []ast.ConstSubstList{envToConstSubst(env)})
	if err != nil {
		return fmt.Errorf("proof: let-transform evaluation failed: %w", err)
	}
	for _, a := range emitted {
		if a.String() == step.DerivedAtom {
			return nil
		}
	}
	return fmt.Errorf("proof: let-transform output %v did not produce derivedAtom %q", emitted, step.DerivedAtom)
}

func verifyDoAggregationStep(
	step *DerivationStep,
	cl ast.Clause,
	factVer FactVerifier,
	ruleVer RuleVerifier,
	negVer NegationVerifier,
	depth int,
) error {
	agg := step.Aggregation
	if agg == nil {
		return errors.New("proof: aggregation rule requires non-nil AggregationProof (forged aggregate output rejected)")
	}
	groupVars := extractDoGroupByVars(cl.Transform)
	if len(agg.SortedBodyRows) == 0 && len(groupVars) > 0 {
		return errors.New("proof: grouped do-transform cannot verify with zero body witness rows")
	}
	for _, gv := range groupVars {
		val, ok := agg.GroupKeyVals[gv]
		if !ok || strings.TrimSpace(val) == "" {
			return fmt.Errorf("proof: missing group_by key binding for %s", gv)
		}
	}

	substRows := make([]ast.ConstSubstList, 0, len(agg.SortedBodyRows))
	prevSortKey := ""
	for i, row := range agg.SortedBodyRows {
		sk := canonicalBindingsSortKey(row.Bindings)
		if i > 0 && sk <= prevSortKey {
			return errors.New("proof: AggregationProof.SortedBodyRows must be strictly canonically sorted without duplicates")
		}
		prevSortKey = sk
		for _, gv := range groupVars {
			if row.Bindings[gv] != agg.GroupKeyVals[gv] {
				return fmt.Errorf("proof: aggregation row %d group key %s=%q != %q", i, gv, row.Bindings[gv], agg.GroupKeyVals[gv])
			}
		}
		rowEnv, err := parseGroundBindings(row.Bindings)
		if err != nil {
			return fmt.Errorf("proof: aggregation row %d bindings: %w", i, err)
		}
		premByAtom := make(map[string]DerivationNode, len(row.Premises))
		for _, pn := range row.Premises {
			premByAtom[pn.Atom] = pn
		}
		for _, pr := range cl.Premises {
			if err := verifyRulePremise(pr, rowEnv, premByAtom, factVer, ruleVer, negVer, depth); err != nil {
				return fmt.Errorf("proof: aggregation row %d premise invalid: %w", i, err)
			}
		}
		substRows = append(substRows, envToConstSubst(rowEnv))
	}

	emitted, err := evalClauseTransformSingle(cl.Head, *cl.Transform, substRows)
	if err != nil {
		return fmt.Errorf("proof: do-aggregation evaluation failed: %w", err)
	}
	for _, a := range emitted {
		if a.String() == step.DerivedAtom {
			return nil
		}
	}
	return fmt.Errorf("proof: forged aggregation output (recomputed %v != derivedAtom %q)", emitted, step.DerivedAtom)
}
