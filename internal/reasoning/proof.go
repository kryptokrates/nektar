package reasoning

import (
	"errors"
	"fmt"
	"maps"
	"sort"
	"strings"

	"codeberg.org/TauCeti/mangle-go/ast"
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
	parsedGoals := make([]ast.Atom, 0, len(goalLiterals))
	seenGoals := make(map[string]bool, len(goalLiterals))
	for _, gl := range goalLiterals {
		clean := strings.TrimSuffix(strings.TrimSpace(gl), ".")
		if clean == "" {
			continue
		}
		goalAtom, err := parse.Atom(clean)
		if err != nil {
			return nil, fmt.Errorf("mangle: invalid goal %q: %w", gl, err)
		}
		if err := ValidateDeterministicMangleAtom(goalAtom); err != nil {
			return nil, err
		}
		gs := goalAtom.String()
		if !seenGoals[gs] {
			seenGoals[gs] = true
			parsedGoals = append(parsedGoals, goalAtom)
		}
	}
	if len(parsedGoals) == 0 {
		return map[string]*DerivationStep{}, nil
	}

	baseByAtom, factStrings := collectBaseFacts(facts)
	parsedRules, ruleStrings, err := parseCommittedRules(rules)
	if err != nil {
		return nil, err
	}

	derivedMap, err := evalFactsAndRules(factStrings, ruleStrings)
	if err != nil {
		return nil, err
	}

	out := make(map[string]*DerivationStep, len(parsedGoals))
	var prover *proofSearcher
	for _, goalAtom := range parsedGoals {
		goalStr := goalAtom.String()
		if !derivedMap[goalStr] {
			continue
		}
		// If goal is directly an ABox fact, return a direct identity witness step.
		if bf, ok := baseByAtom[goalStr]; ok {
			refCopy := bf.Ref
			out[goalStr] = &DerivationStep{
				DerivedAtom: goalStr,
				RuleHash:    "abox:direct",
				Premises: []DerivationNode{{
					Atom:    goalStr,
					FactRef: &refCopy,
					FactHDP: bf.HDP,
				}},
			}
			continue
		}
		if prover == nil {
			prover = &proofSearcher{
				baseByAtom:    baseByAtom,
				parsedRules:   parsedRules,
				derivedMap:    derivedMap,
				derivedByPred: indexDerivedAtomsByPred(derivedMap),
				memo:          make(map[string]*DerivationNode),
			}
		}
		rootNode, ok := prover.prove(goalAtom, make(map[string]bool), 0)
		if ok && rootNode != nil && rootNode.Step != nil {
			out[goalStr] = rootNode.Step
		}
	}
	return out, nil
}

func collectBaseFacts(facts []CommittedFact) (map[string]CommittedFact, []string) {
	baseByAtom := make(map[string]CommittedFact, len(facts))
	factStrings := make([]string, 0, len(facts))
	for _, cf := range facts {
		atom, ok := ParseGroundFact(cf.Atom)
		if !ok {
			continue
		}
		key := atom.String()
		if _, exists := baseByAtom[key]; !exists {
			cp := cf
			cp.Atom = key
			baseByAtom[key] = cp
			factStrings = append(factStrings, key)
		}
	}
	return baseByAtom, factStrings
}

func isGroundAtomHead(a ast.Atom) bool {
	for _, arg := range a.Args {
		if !isGroundBaseTerm(arg) {
			return false
		}
	}
	return true
}

func parseCommittedRules(rules []CommittedRule) ([]parsedCommittedRule, []string, error) {
	var parsedRules []parsedCommittedRule
	ruleStrings := make([]string, 0, len(rules))
	for _, cr := range rules {
		rt := strings.TrimSpace(cr.RuleText)
		if rt == "" {
			continue
		}
		if !strings.HasSuffix(rt, ".") {
			rt += "."
		}
		u, pErr := parse.Unit(strings.NewReader(rt + "\n"))
		if pErr != nil {
			return nil, nil, fmt.Errorf("mangle: parse rule %q: %w", rt, pErr)
		}
		if dErr := ValidateDeterministicMangleUnit(u); dErr != nil {
			return nil, nil, dErr
		}
		rh := cr.RuleHash
		if rh == "" {
			rh = ComputeRuleHash(rt)
		}
		for _, cl := range u.Clauses {
			if len(cl.Premises) == 0 && cl.Transform == nil && !isGroundAtomHead(cl.Head) {
				continue
			}
			meta := cr
			meta.RuleText = rt
			meta.RuleHash = rh
			parsedRules = append(parsedRules, parsedCommittedRule{meta: meta, clause: normalizeClauseWildcards(cl)})
		}
		ruleStrings = append(ruleStrings, rt)
	}
	return parsedRules, ruleStrings, nil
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
	derivedMap    map[string]bool
	derivedByPred map[string][]ast.Atom
	memo          map[string]*DerivationNode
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
	candRules := make([]parsedCommittedRule, 0, 4)
	for _, pr := range ps.parsedRules {
		if pr.clause.Head.Predicate.Symbol == target.Predicate.Symbol && pr.clause.Head.Predicate.Arity == target.Predicate.Arity {
			candRules = append(candRules, pr)
		}
	}
	sort.SliceStable(candRules, func(i, j int) bool {
		return !clauseIsSelfRecursive(candRules[i].clause) && clauseIsSelfRecursive(candRules[j].clause)
	})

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

		orderedPremises := orderPremisesForProofSearch(pr.clause.Premises)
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
		if !ok || ps.derivedMap[inst.String()] {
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
	for _, cand := range ps.derivedByPred[predKey(p.Predicate)] {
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

// CheckNotEntailed evaluates facts + rules under Mangle stratified Datalog and returns an error if positiveAtom holds.
func CheckNotEntailed(facts []string, rules []string, positiveAtom string) error {
	wantAtom, err := parse.Atom(strings.TrimSuffix(strings.TrimSpace(positiveAtom), "."))
	if err != nil {
		return fmt.Errorf("proof: invalid negated atom %q: %w", positiveAtom, err)
	}
	var cleanFacts []string
	for _, f := range facts {
		if a, ok := ParseGroundFact(f); ok {
			cleanFacts = append(cleanFacts, a.String())
		}
	}
	var cleanRules []string
	for _, r := range rules {
		rt := strings.TrimSpace(r)
		if rt == "" {
			continue
		}
		if !strings.HasSuffix(rt, ".") {
			rt += "."
		}
		cleanRules = append(cleanRules, rt)
	}
	derived, err := evalFactsAndRules(cleanFacts, cleanRules)
	if err != nil {
		return fmt.Errorf("proof: stratified negation evaluation failed: %w", err)
	}
	if derived[wantAtom.String()] {
		return fmt.Errorf("proof: negated premise !%s falsified (positive atom is entailed)", wantAtom.String())
	}
	return nil
}

func collectPositiveStepAtoms(step *DerivationStep, out map[string]bool) {
	if step == nil {
		return
	}
	if step.DerivedAtom != "" {
		out[step.DerivedAtom] = true
	}
	for _, p := range step.Premises {
		if p.Negated {
			continue
		}
		if p.FactRef != nil && p.Atom != "" {
			out[p.Atom] = true
		}
		if p.Step != nil {
			collectPositiveStepAtoms(p.Step, out)
		}
	}
	if step.Aggregation != nil {
		for _, row := range step.Aggregation.SortedBodyRows {
			for _, p := range row.Premises {
				if p.Negated {
					continue
				}
				if p.FactRef != nil && p.Atom != "" {
					out[p.Atom] = true
				}
				if p.Step != nil {
					collectPositiveStepAtoms(p.Step, out)
				}
			}
		}
	}
}

// VerifyDerivationProof independently verifies a DerivationStep proof tree offline:
// checks every ABox leaf against factVer, checks every TBox rule against ruleVer,
// and re-checks every modus-ponens instantiation by applying Bindings to RuleText!
func VerifyDerivationProof(step *DerivationStep, factVer FactVerifier, ruleVer RuleVerifier) error {
	return VerifyDerivationProofWithNegation(step, factVer, ruleVer, nil)
}

// VerifyDerivationProofWithNegation verifies a DerivationStep proof tree and checks every negated
// premise against both positive proof witnesses and negVer (closed-world stratified Datalog check).
func VerifyDerivationProofWithNegation(step *DerivationStep, factVer FactVerifier, ruleVer RuleVerifier, negVer NegationVerifier) error {
	posAtoms := make(map[string]bool)
	collectPositiveStepAtoms(step, posAtoms)
	combinedNeg := func(atom string) error {
		if posAtoms[atom] {
			return fmt.Errorf("proof: negated premise !%s contradicted by positive witness in proof tree", atom)
		}
		if negVer != nil {
			return negVer(atom)
		}
		return nil
	}
	return verifyDerivationStep(step, factVer, ruleVer, combinedNeg, 0)
}

func verifyDerivationStep(step *DerivationStep, factVer FactVerifier, ruleVer RuleVerifier, negVer NegationVerifier, depth int) error {
	if step == nil {
		return errors.New("proof: nil derivation step")
	}
	if depth > MaxDerivationDepth {
		return errors.New("proof: derivation depth exceeds limit")
	}
	if step.RuleHash == "abox:direct" {
		return verifyDirectABoxWitness(step, factVer)
	}
	cl, err := verifyAndParseStepRule(step, ruleVer)
	if err != nil {
		return err
	}
	if cl.Transform != nil {
		if isDoAggregationTransform(cl.Transform) {
			return verifyDoAggregationStep(step, cl, factVer, ruleVer, negVer, depth)
		}
		env, bErr := parseGroundBindings(step.Bindings)
		if bErr != nil {
			return bErr
		}
		return verifyLetTransformStep(step, cl, env, factVer, ruleVer, negVer, depth)
	}
	if step.Aggregation != nil {
		return errors.New("proof: unexpected AggregationProof on clause without do-transform")
	}
	env, err := parseGroundBindings(step.Bindings)
	if err != nil {
		return err
	}
	// Verify Head(theta) == DerivedAtom.
	instHead, ok := substituteAtom(cl.Head, env)
	if !ok {
		return fmt.Errorf("proof: incomplete variable bindings for rule head %s", cl.Head.String())
	}
	if instHead.String() != step.DerivedAtom {
		return fmt.Errorf("proof: head instantiation %q != derivedAtom %q", instHead.String(), step.DerivedAtom)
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
	return nil
}

func verifyDirectABoxWitness(step *DerivationStep, factVer FactVerifier) error {
	if len(step.Premises) != 1 || step.Premises[0].FactRef == nil || step.Premises[0].Atom != step.DerivedAtom {
		return errors.New("proof: invalid direct ABox witness")
	}
	if factVer != nil {
		return factVer(*step.Premises[0].FactRef, step.Premises[0].FactHDP, step.Premises[0].Atom)
	}
	return nil
}

func verifyAndParseStepRule(step *DerivationStep, ruleVer RuleVerifier) (ast.Clause, error) {
	if strings.TrimSpace(step.RuleText) == "" {
		return ast.Clause{}, errors.New("proof: derivation step missing ruleText")
	}
	wantRuleHash := ComputeRuleHash(step.RuleText)
	if step.RuleHash != "" && step.RuleHash != wantRuleHash {
		return ast.Clause{}, fmt.Errorf("proof: ruleHash mismatch (got %s want %s)", step.RuleHash, wantRuleHash)
	}
	if ruleVer != nil {
		if err := ruleVer(step.RuleRef, wantRuleHash, step.RuleText); err != nil {
			return ast.Clause{}, fmt.Errorf("proof: rule verification failed: %w", err)
		}
	}
	rt := strings.TrimSpace(step.RuleText)
	if !strings.HasSuffix(rt, ".") {
		rt += "."
	}
	unit, err := parse.Unit(strings.NewReader(rt + "\n"))
	if err != nil || len(unit.Clauses) != 1 {
		return ast.Clause{}, fmt.Errorf("proof: invalid single rule clause %q", step.RuleText)
	}
	if dErr := ValidateDeterministicMangleUnit(unit); dErr != nil {
		return ast.Clause{}, dErr
	}
	return normalizeClauseWildcards(unit.Clauses[0]), nil
}

func parseGroundBindings(bindings map[string]string) (map[string]ast.BaseTerm, error) {
	env := make(map[string]ast.BaseTerm, len(bindings))
	for k, v := range bindings {
		bt, pErr := parse.BaseTerm(v)
		if pErr != nil || !isGroundBaseTerm(bt) {
			return nil, fmt.Errorf("proof: invalid ground binding %s=%q", k, v)
		}
		if dErr := ValidateDeterministicMangleBaseTerm(bt); dErr != nil {
			return nil, dErr
		}
		env[k] = bt
	}
	return env, nil
}

func verifyRulePremise(
	pr ast.Term,
	env map[string]ast.BaseTerm,
	premByAtom map[string]DerivationNode,
	factVer FactVerifier,
	ruleVer RuleVerifier,
	negVer NegationVerifier,
	depth int,
) error {
	switch p := pr.(type) {
	case ast.Atom:
		return verifyAtomPremise(p, env, premByAtom, factVer, ruleVer, negVer, depth)
	case ast.NegAtom:
		instN, ok := substituteAtom(p.Atom, env)
		if !ok {
			return fmt.Errorf("proof: unbound variable in negated premise %s", p.Atom.String())
		}
		node, exists := premByAtom[instN.String()]
		if !exists || !node.Negated {
			return fmt.Errorf("proof: missing negated premise witness for %q", instN.String())
		}
		if negVer != nil {
			if err := negVer(instN.String()); err != nil {
				return err
			}
		}
	case ast.Eq:
		l, lok := substituteBaseTerm(p.Left, env)
		r, rok := substituteBaseTerm(p.Right, env)
		if !lok || !rok || l.String() != r.String() {
			return fmt.Errorf("proof: equality premise failed")
		}
	case ast.Ineq:
		l, lok := substituteBaseTerm(p.Left, env)
		r, rok := substituteBaseTerm(p.Right, env)
		if !lok || !rok || l.String() == r.String() {
			return fmt.Errorf("proof: inequality premise failed")
		}
	}
	return nil
}

func verifyAtomPremise(
	p ast.Atom,
	env map[string]ast.BaseTerm,
	premByAtom map[string]DerivationNode,
	factVer FactVerifier,
	ruleVer RuleVerifier,
	negVer NegationVerifier,
	depth int,
) error {
	instP, ok := substituteAtom(p, env)
	if !ok {
		return fmt.Errorf("proof: unbound variable in premise %s", p.String())
	}
	if isDeterministicBuiltinPred(p.Predicate) {
		if _, okD := decideBuiltinPremise(instP, env); !okD {
			return fmt.Errorf("proof: built-in predicate %s failed", instP.String())
		}
		return nil
	}
	node, exists := premByAtom[instP.String()]
	if !exists || node.Negated {
		return fmt.Errorf("proof: missing verified premise %q", instP.String())
	}
	switch {
	case node.Step != nil:
		if node.Step.DerivedAtom != instP.String() {
			return fmt.Errorf("proof: child step derived %q != expected %q", node.Step.DerivedAtom, instP.String())
		}
		return verifyDerivationStep(node.Step, factVer, ruleVer, negVer, depth+1)
	case node.FactRef != nil:
		if factVer != nil {
			if err := factVer(*node.FactRef, node.FactHDP, node.Atom); err != nil {
				return fmt.Errorf("proof: base fact %s#%d invalid: %w", node.FactRef.Shard, node.FactRef.Seq, err)
			}
		}
		return nil
	default:
		return fmt.Errorf("proof: premise %q has neither factRef nor child step", instP.String())
	}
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
