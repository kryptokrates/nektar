package reasoning

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"strings"
	"sync"

	"codeberg.org/TauCeti/mangle-go/ast"
	"codeberg.org/TauCeti/mangle-go/engine"
	"codeberg.org/TauCeti/mangle-go/factstore"
	"codeberg.org/TauCeti/mangle-go/parse"
)

var (
	compiledNegRulesMu    sync.RWMutex
	compiledNegRulesCache = make(map[[32]byte]*CompiledProgram, 64)
)

func getOrCompileNegCheckProgram(cleanRules []string) (*CompiledProgram, error) {
	var h = sha256.New()
	for _, r := range cleanRules {
		_, _ = h.Write([]byte(r))
		_, _ = h.Write([]byte{0})
	}
	var key [32]byte
	copy(key[:], h.Sum(nil))

	compiledNegRulesMu.RLock()
	cached := compiledNegRulesCache[key]
	compiledNegRulesMu.RUnlock()
	if cached != nil {
		return cached, nil
	}

	crules := make([]CommittedRule, len(cleanRules))
	for i, r := range cleanRules {
		crules[i] = CommittedRule{RuleText: r, RuleHash: ComputeRuleHash(r)}
	}
	prog, err := CompileCommittedRules(crules)
	if err != nil {
		return nil, err
	}
	compiledNegRulesMu.Lock()
	if len(compiledNegRulesCache) >= 128 {
		clear(compiledNegRulesCache)
	}
	compiledNegRulesCache[key] = prog
	compiledNegRulesMu.Unlock()
	return prog, nil
}

// CheckNotEntailed evaluates facts + rules under Mangle stratified Datalog and returns an error if positiveAtom holds.
func CheckNotEntailed(facts []string, rules []string, positiveAtom string) error {
	wantAtom, err := parse.Atom(strings.TrimSuffix(strings.TrimSpace(positiveAtom), "."))
	if err != nil {
		return fmt.Errorf("proof: invalid negated atom %q: %w", positiveAtom, err)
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
	prog, err := getOrCompileNegCheckProgram(cleanRules)
	if err != nil {
		return fmt.Errorf("proof: stratified negation evaluation failed: %w", err)
	}
	if prog != nil && prog.hasExplicitBound {
		var cleanFacts []string
		for _, f := range facts {
			if a, ok := ParseGroundFact(f); ok {
				cleanFacts = append(cleanFacts, a.String())
			}
		}
		derived, eErr := evalFactsAndRules(cleanFacts, cleanRules)
		if eErr != nil {
			return fmt.Errorf("proof: stratified negation evaluation failed: %w", eErr)
		}
		if derived[wantAtom.String()] {
			return fmt.Errorf("proof: negated premise !%s falsified (positive atom is entailed)", wantAtom.String())
		}
		return nil
	}

	slice, err := prog.sliceForGoals([]ast.Atom{wantAtom})
	if err != nil {
		return fmt.Errorf("proof: stratified negation evaluation failed: %w", err)
	}
	wantStr := wantAtom.String()
	wantPredPfx := wantAtom.Predicate.Symbol + "("

	// Fast path: pure EDB negated atom (zero rules derive wantAtom.Predicate).
	if slice == nil || slice.info == nil || len(slice.info.Rules) == 0 {
		if slice != nil {
			for _, inf := range slice.inlineRuleFacts {
				if inf.String() == wantStr {
					return fmt.Errorf("proof: negated premise !%s falsified (positive atom is entailed)", wantStr)
				}
			}
		}
		for _, f := range facts {
			trimmed := strings.TrimSpace(f)
			if !strings.HasPrefix(trimmed, wantPredPfx) && (wantAtom.Predicate.Arity != 0 || !strings.HasPrefix(trimmed, wantAtom.Predicate.Symbol)) {
				continue
			}
			if a, ok := ParseGroundFact(trimmed); ok && a.String() == wantStr {
				return fmt.Errorf("proof: negated premise !%s falsified (positive atom is entailed)", wantStr)
			}
		}
		return nil
	}

	reachableNames := make(map[string]bool, len(slice.reachablePreds))
	for sym := range slice.reachablePreds {
		reachableNames[sym.Symbol] = true
	}
	fs := factstore.NewMultiIndexedInMemoryStore()
	for _, inf := range slice.inlineRuleFacts {
		fs.Add(inf)
	}
	for _, f := range facts {
		trimmed := strings.TrimSpace(f)
		if trimmed == "" {
			continue
		}
		var predHead string
		if idx := strings.IndexByte(trimmed, '('); idx > 0 {
			predHead = trimmed[:idx]
		} else {
			predHead = strings.TrimSuffix(trimmed, ".")
		}
		if !reachableNames[predHead] {
			continue
		}
		if a, ok := ParseGroundFact(trimmed); ok && slice.reachablePreds[a.Predicate] {
			fs.Add(a)
		}
	}
	if err := engine.EvalProgram(slice.info, fs, engine.WithCreatedFactLimit(MaxMangleDerivedFacts)); err != nil {
		return fmt.Errorf("proof: stratified negation evaluation failed: %w", err)
	}
	if fs.Contains(wantAtom) {
		return fmt.Errorf("proof: negated premise !%s falsified (positive atom is entailed)", wantStr)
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

type derivVerifyCtx struct {
	factVer  FactVerifier
	ruleVer  RuleVerifier
	negVer   NegationVerifier
	visiting map[string]bool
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
	vctx := &derivVerifyCtx{
		factVer:  factVer,
		ruleVer:  ruleVer,
		negVer:   combinedNeg,
		visiting: make(map[string]bool),
	}
	return verifyDerivationStep(step, vctx, 0)
}

func verifyDerivationStep(step *DerivationStep, vctx *derivVerifyCtx, depth int) error {
	if step == nil {
		return errors.New("proof: nil derivation step")
	}
	if depth > MaxDerivationDepth {
		return errors.New("proof: derivation depth exceeds limit")
	}
	// §18.3 Cycle Prohibition: no active derivation trace T_i may revisit an atom.
	if vctx.visiting[step.DerivedAtom] {
		return fmt.Errorf("proof: cycle detected in derivation trace revisiting %q (§18.3)", step.DerivedAtom)
	}
	if step.RuleHash == "abox:direct" {
		return verifyDirectABoxWitness(step, vctx.factVer)
	}
	vctx.visiting[step.DerivedAtom] = true
	defer delete(vctx.visiting, step.DerivedAtom)

	cl, err := verifyAndParseStepRule(step, vctx.ruleVer)
	if err != nil {
		return err
	}
	if cl.Transform != nil {
		if isDoAggregationTransform(cl.Transform) {
			return verifyDoAggregationStep(step, cl, vctx, depth)
		}
		env, bErr := parseGroundBindings(step.Bindings)
		if bErr != nil {
			return bErr
		}
		return verifyLetTransformStep(step, cl, env, vctx, depth)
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
		if err := verifyRulePremise(pr, env, premByAtom, vctx, depth); err != nil {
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
	vctx *derivVerifyCtx,
	depth int,
) error {
	switch p := pr.(type) {
	case ast.Atom:
		return verifyAtomPremise(p, env, premByAtom, vctx, depth)
	case ast.NegAtom:
		instN, ok := substituteAtom(p.Atom, env)
		if !ok {
			return fmt.Errorf("proof: unbound variable in negated premise %s", p.Atom.String())
		}
		node, exists := premByAtom[instN.String()]
		if !exists || !node.Negated {
			return fmt.Errorf("proof: missing negated premise witness for %q", instN.String())
		}
		if vctx.negVer != nil {
			if err := vctx.negVer(instN.String()); err != nil {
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
	vctx *derivVerifyCtx,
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
	if vctx.visiting[instP.String()] {
		return fmt.Errorf("proof: cycle detected in derivation trace revisiting %q (§18.3)", instP.String())
	}
	switch {
	case node.Step != nil:
		if node.Step.DerivedAtom != instP.String() {
			return fmt.Errorf("proof: child step derived %q != expected %q", node.Step.DerivedAtom, instP.String())
		}
		return verifyDerivationStep(node.Step, vctx, depth+1)
	case node.FactRef != nil:
		if vctx.factVer != nil {
			if err := vctx.factVer(*node.FactRef, node.FactHDP, node.Atom); err != nil {
				return fmt.Errorf("proof: base fact %s#%d invalid: %w", node.FactRef.Shard, node.FactRef.Seq, err)
			}
		}
		return nil
	default:
		return fmt.Errorf("proof: premise %q has neither factRef nor child step", instP.String())
	}
}
