package reasoning

import (
	"fmt"
	"sort"
	"strings"
	"sync"

	"codeberg.org/TauCeti/mangle-go/analysis"
	"codeberg.org/TauCeti/mangle-go/ast"
	"codeberg.org/TauCeti/mangle-go/engine"
	"codeberg.org/TauCeti/mangle-go/factstore"
	"codeberg.org/TauCeti/mangle-go/parse"
)

// PreparsedFact holds a pre-validated, pre-parsed ground Mangle atom together with its canonical
// string representation and committed storage metadata so hotpath evaluations pay zero ANTLR cost.
type PreparsedFact struct {
	Atom      ast.Atom
	Canonical string
	Meta      CommittedFact
}

// PreparseCommittedFacts parses and deduplicates ground CommittedFacts once into PreparsedFacts.
func PreparseCommittedFacts(facts []CommittedFact) []PreparsedFact {
	if len(facts) == 0 {
		return nil
	}
	seen := make(map[string]struct{}, len(facts))
	out := make([]PreparsedFact, 0, len(facts))
	for _, cf := range facts {
		atom, ok := ParseGroundFact(cf.Atom)
		if !ok {
			continue
		}
		key := atom.String()
		if _, dup := seen[key]; dup {
			continue
		}
		seen[key] = struct{}{}
		cp := cf
		cp.Atom = key
		out = append(out, PreparsedFact{
			Atom:      atom,
			Canonical: key,
			Meta:      cp,
		})
	}
	return out
}

type goalSliceProgram struct {
	reachablePreds  map[ast.PredicateSym]bool
	inlineRuleFacts []ast.Atom
	info            *analysis.ProgramInfo
}

// CompiledProgram is an immutable, pre-parsed, pre-analyzed, and pre-stratified Mangle rule program.
// Safe for concurrent evaluation across goroutines when paired with a fresh FactStore per query.
type CompiledProgram struct {
	parsedRules      []parsedCommittedRule
	rulesByHead      map[ast.PredicateSym][]parsedCommittedRule
	rawClausesByHead map[ast.PredicateSym][]ast.Clause
	decls            []ast.Decl
	inlineRuleFacts  []ast.Atom
	ruleStrings      []string
	info             *analysis.ProgramInfo
	hasExplicitBound bool

	sliceMu    sync.RWMutex
	sliceCache map[string]*goalSliceProgram
}

// CompileCommittedRules parses, determinism-checks, analyzes, and stratifies rules once into an
// immutable CompiledProgram ready for zero-parse fixed-point evaluation and proof reconstruction.
func CompileCommittedRules(rules []CommittedRule) (*CompiledProgram, error) {
	if len(rules) > MaxMangleRules {
		return nil, fmt.Errorf("mangle: rule count %d exceeds max %d", len(rules), MaxMangleRules)
	}
	var unit parse.SourceUnit
	var parsedRules []parsedCommittedRule
	rawClausesByHead := make(map[ast.PredicateSym][]ast.Clause, len(rules))
	var inlineFacts []ast.Atom
	ruleStrings := make([]string, 0, len(rules))
	hasExplicitBound := false
	totalBytes := 0

	for _, cr := range rules {
		rt := strings.TrimSpace(cr.RuleText)
		if rt == "" {
			continue
		}
		if !strings.HasSuffix(rt, ".") {
			rt += "."
		}
		totalBytes += len(rt) + 1
		if totalBytes > MaxMangleProgramBytes {
			return nil, fmt.Errorf("mangle: program size exceeds max %d bytes", MaxMangleProgramBytes)
		}
		u, pErr := parse.Unit(strings.NewReader(rt + "\n"))
		if pErr != nil {
			return nil, fmt.Errorf("mangle: parse rule %q: %w", rt, pErr)
		}
		if dErr := ValidateDeterministicMangleUnit(u); dErr != nil {
			return nil, dErr
		}
		for _, d := range u.Decls {
			if len(d.Bounds) > 0 {
				hasExplicitBound = true
			}
		}
		rh := cr.RuleHash
		if rh == "" {
			rh = ComputeRuleHash(rt)
		}
		for _, cl := range u.Clauses {
			if len(cl.Premises) == 0 && cl.Transform == nil {
				if isGroundAtomHead(cl.Head) {
					inlineFacts = append(inlineFacts, cl.Head)
				} else {
					continue
				}
			} else {
				rawClausesByHead[cl.Head.Predicate] = append(rawClausesByHead[cl.Head.Predicate], cl)
			}
			meta := cr
			meta.RuleText = rt
			meta.RuleHash = rh
			normCl := normalizeClauseWildcards(cl)
			normCl.Premises = orderPremisesForProofSearch(normCl.Premises)
			parsedRules = append(parsedRules, parsedCommittedRule{
				meta:   meta,
				clause: normCl,
			})
		}
		unit.Decls = append(unit.Decls, u.Decls...)
		unit.Clauses = append(unit.Clauses, u.Clauses...)
		ruleStrings = append(ruleStrings, rt)
	}

	rulesByHead := make(map[ast.PredicateSym][]parsedCommittedRule, len(parsedRules))
	for _, pr := range parsedRules {
		rulesByHead[pr.clause.Head.Predicate] = append(rulesByHead[pr.clause.Head.Predicate], pr)
	}
	for headSym, list := range rulesByHead {
		if len(list) > 1 {
			sort.SliceStable(list, func(i, j int) bool {
				return !clauseIsSelfRecursive(list[i].clause) && clauseIsSelfRecursive(list[j].clause)
			})
			rulesByHead[headSym] = list
		}
	}

	var info *analysis.ProgramInfo
	if len(unit.Clauses) > 0 || len(unit.Decls) > 0 {
		ensurePremisePredDecls(&unit)
		analyzed, err := analysis.AnalyzeOneUnit(unit, nil)
		if err != nil {
			return nil, fmt.Errorf("mangle: analyze: %w", err)
		}
		edbPreds := make(map[ast.PredicateSym]struct{}, len(analyzed.Decls))
		for k := range analyzed.Decls {
			if _, isIDB := analyzed.IdbPredicates[k]; !isIDB {
				edbPreds[k] = struct{}{}
			}
		}
		if _, _, sErr := analysis.Stratify(analysis.Program{
			EdbPredicates: edbPreds,
			IdbPredicates: analyzed.IdbPredicates,
			Rules:         analyzed.Rules,
		}); sErr != nil {
			return nil, fmt.Errorf("mangle: unstratified program: %w", sErr)
		}
		info = analyzed
	}

	return &CompiledProgram{
		parsedRules:      parsedRules,
		rulesByHead:      rulesByHead,
		rawClausesByHead: rawClausesByHead,
		decls:            unit.Decls,
		inlineRuleFacts:  inlineFacts,
		ruleStrings:      ruleStrings,
		info:             info,
		hasExplicitBound: hasExplicitBound,
		sliceCache:       make(map[string]*goalSliceProgram, 8),
	}, nil
}

// sliceForGoals computes (and memoizes) the exact backward cone-of-influence subprogram for goalAtoms.
// In stratified Datalog, rules outside the transitive positive+negative dependency closure of the
// goal predicates cannot affect entailment or proof trees of those goals.
func (p *CompiledProgram) sliceForGoals(goals []ast.Atom) (*goalSliceProgram, error) {
	if p == nil || p.info == nil {
		return nil, nil
	}
	keys := make([]string, 0, len(goals))
	seedPreds := make([]ast.PredicateSym, 0, len(goals))
	seenSeed := make(map[ast.PredicateSym]bool, len(goals))
	for _, g := range goals {
		if !seenSeed[g.Predicate] {
			seenSeed[g.Predicate] = true
			seedPreds = append(seedPreds, g.Predicate)
			keys = append(keys, predKey(g.Predicate))
		}
	}
	sort.Strings(keys)
	cacheKey := strings.Join(keys, "|")

	p.sliceMu.RLock()
	if cached, ok := p.sliceCache[cacheKey]; ok {
		p.sliceMu.RUnlock()
		return cached, nil
	}
	p.sliceMu.RUnlock()

	reachable := make(map[ast.PredicateSym]bool, len(seedPreds)*4)
	queue := make([]ast.PredicateSym, 0, len(seedPreds)*4)
	for _, sp := range seedPreds {
		reachable[sp] = true
		queue = append(queue, sp)
	}
	var slicedClauses []ast.Clause
	for len(queue) > 0 {
		cur := queue[0]
		queue = queue[1:]
		clauses := p.rawClausesByHead[cur]
		for _, cl := range clauses {
			cloned := cl
			if len(cl.Head.Args) > 0 {
				cloned.Head.Args = append([]ast.BaseTerm(nil), cl.Head.Args...)
			}
			if len(cl.Premises) > 0 {
				cloned.Premises = append([]ast.Term(nil), cl.Premises...)
			}
			slicedClauses = append(slicedClauses, cloned)
			for _, pr := range cl.Premises {
				switch term := pr.(type) {
				case ast.Atom:
					if !strings.HasPrefix(term.Predicate.Symbol, ":") && !reachable[term.Predicate] {
						reachable[term.Predicate] = true
						queue = append(queue, term.Predicate)
					}
				case ast.NegAtom:
					if !strings.HasPrefix(term.Atom.Predicate.Symbol, ":") && !reachable[term.Atom.Predicate] {
						reachable[term.Atom.Predicate] = true
						queue = append(queue, term.Atom.Predicate)
					}
				}
			}
		}
	}

	var inlineFacts []ast.Atom
	for _, f := range p.inlineRuleFacts {
		if reachable[f.Predicate] {
			inlineFacts = append(inlineFacts, f)
		}
	}

	var slicedInfo *analysis.ProgramInfo
	if len(slicedClauses) > 0 {
		slicedUnit := parse.SourceUnit{Clauses: slicedClauses}
		for _, d := range p.decls {
			if reachable[d.DeclaredAtom.Predicate] {
				slicedUnit.Decls = append(slicedUnit.Decls, d)
			}
		}
		ensurePremisePredDecls(&slicedUnit)
		analyzed, err := analysis.AnalyzeOneUnit(slicedUnit, nil)
		if err != nil {
			return nil, fmt.Errorf("mangle: analyze goal slice: %w", err)
		}
		slicedInfo = analyzed
	}

	res := &goalSliceProgram{
		reachablePreds:  reachable,
		inlineRuleFacts: inlineFacts,
		info:            slicedInfo,
	}

	p.sliceMu.Lock()
	if len(p.sliceCache) >= 64 {
		clear(p.sliceCache)
	}
	p.sliceCache[cacheKey] = res
	p.sliceMu.Unlock()
	return res, nil
}

var consistencyHeadSymbolSet = map[string]bool{
	"ontology_conflict": true,
	"schema_violation":  true,
	"policy_conflict":   true,
	"deontic_violation": true,
}

func (p *CompiledProgram) checkConsistencyPrecompiled(facts []PreparsedFact) (*ConsistencyReport, error) {
	if len(facts) > MaxMangleFacts {
		return nil, fmt.Errorf("mangle: fact count %d exceeds max %d", len(facts), MaxMangleFacts)
	}
	if p != nil && p.hasExplicitBound {
		derived, err := p.evalAllPrecompiled(facts)
		if err != nil {
			return nil, err
		}
		return buildConsistencyReportFromMap(derived), nil
	}
	rep := &ConsistencyReport{Consistent: true}
	seenOut := make(map[string]bool)
	recordConflictAtom := func(sym string, atomStr string) {
		if seenOut[atomStr] {
			return
		}
		seenOut[atomStr] = true
		if sym == "deontic_violation" {
			rep.DeonticViolations = append(rep.DeonticViolations, atomStr)
		} else {
			rep.Conflicts = append(rep.Conflicts, atomStr)
		}
		rep.Consistent = false
	}

	var seedGoals []ast.Atom
	var targetSyms []ast.PredicateSym
	if p != nil {
		for sym := range p.rawClausesByHead {
			if consistencyHeadSymbolSet[sym.Symbol] {
				targetSyms = append(targetSyms, sym)
				seedGoals = append(seedGoals, ast.Atom{Predicate: sym})
			}
		}
		for _, inf := range p.inlineRuleFacts {
			if consistencyHeadSymbolSet[inf.Predicate.Symbol] {
				recordConflictAtom(inf.Predicate.Symbol, inf.String())
			}
		}
	}
	for i := range facts {
		sym := facts[i].Atom.Predicate.Symbol
		if consistencyHeadSymbolSet[sym] {
			recordConflictAtom(sym, facts[i].Canonical)
		}
	}
	if len(seedGoals) > 0 {
		slice, err := p.sliceForGoals(seedGoals)
		if err != nil {
			return nil, err
		}
		if slice != nil && slice.info != nil && len(slice.info.Rules) > 0 {
			fs := factstore.NewMultiIndexedInMemoryStore()
			for i := range facts {
				if slice.reachablePreds[facts[i].Atom.Predicate] {
					fs.Add(facts[i].Atom)
				}
			}
			for _, inf := range slice.inlineRuleFacts {
				fs.Add(inf)
			}
			if err := engine.EvalProgram(slice.info, fs, engine.WithCreatedFactLimit(MaxMangleDerivedFacts)); err != nil {
				return nil, fmt.Errorf("mangle: eval: %w", err)
			}
			for _, tsym := range targetSyms {
				wild := make([]ast.BaseTerm, tsym.Arity)
				for j := range wild {
					wild[j] = ast.Variable{Symbol: "_"}
				}
				_ = fs.GetFacts(ast.Atom{Predicate: tsym, Args: wild}, func(a ast.Atom) error {
					recordConflictAtom(tsym.Symbol, a.String())
					return nil
				})
			}
		}
	}
	sort.Strings(rep.Conflicts)
	sort.Strings(rep.DeonticViolations)
	return rep, nil
}

func buildConsistencyReportFromMap(derived map[string]bool) *ConsistencyReport {
	rep := &ConsistencyReport{Consistent: true}
	for atomStr := range derived {
		switch {
		case strings.HasPrefix(atomStr, "ontology_conflict("),
			strings.HasPrefix(atomStr, "schema_violation("),
			strings.HasPrefix(atomStr, "policy_conflict("):
			rep.Conflicts = append(rep.Conflicts, atomStr)
			rep.Consistent = false
		case strings.HasPrefix(atomStr, "deontic_violation("):
			rep.DeonticViolations = append(rep.DeonticViolations, atomStr)
			rep.Consistent = false
		}
	}
	sort.Strings(rep.Conflicts)
	sort.Strings(rep.DeonticViolations)
	return rep
}

// evalAllPrecompiled evaluates the entire CompiledProgram (all rules, e.g. for consistency checking).
func (p *CompiledProgram) evalAllPrecompiled(facts []PreparsedFact) (map[string]bool, error) {
	if len(facts) > MaxMangleFacts {
		return nil, fmt.Errorf("mangle: fact count %d exceeds max %d", len(facts), MaxMangleFacts)
	}
	if p != nil && p.hasExplicitBound {
		factStrings := make([]string, len(facts))
		for i := range facts {
			factStrings[i] = facts[i].Canonical
		}
		return evalFactsAndRules(factStrings, p.ruleStrings)
	}
	fs := factstore.NewMultiIndexedInMemoryStore()
	for i := range facts {
		fs.Add(facts[i].Atom)
	}
	if p != nil {
		for _, a := range p.inlineRuleFacts {
			fs.Add(a)
		}
		if p.info != nil && len(p.info.Rules) > 0 {
			if err := engine.EvalProgram(p.info, fs, engine.WithCreatedFactLimit(MaxMangleDerivedFacts)); err != nil {
				return nil, fmt.Errorf("mangle: eval: %w", err)
			}
		}
	}
	derivedMap := make(map[string]bool, max(fs.EstimateFactCount(), 16))
	_ = factstore.GetAllFacts(fs, func(a ast.Atom) error {
		derivedMap[a.String()] = true
		return nil
	})
	return derivedMap, nil
}

// EntailsPrecompiledManyWithProof evaluates goalLiterals against pre-parsed facts and a pre-compiled
// Mangle rule program using cone-of-influence predicate slicing and MultiIndexedInMemoryStore lookups.
func EntailsPrecompiledManyWithProof(
	facts []PreparsedFact,
	prog *CompiledProgram,
	goalLiterals []string,
) (map[string]*DerivationStep, error) {
	if len(facts) > MaxMangleFacts {
		return nil, fmt.Errorf("mangle: fact count %d exceeds max %d", len(facts), MaxMangleFacts)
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

	if prog != nil && prog.hasExplicitBound {
		derivedMap, err := prog.evalAllPrecompiled(facts)
		if err != nil {
			return nil, err
		}
		return proveFromDerivedMap(facts, prog, parsedGoals, derivedMap), nil
	}

	slice, err := prog.sliceForGoals(parsedGoals)
	if err != nil {
		return nil, err
	}

	fs := factstore.NewMultiIndexedInMemoryStore()
	if slice == nil {
		for i := range facts {
			fs.Add(facts[i].Atom)
		}
	} else {
		for i := range facts {
			if slice.reachablePreds[facts[i].Atom.Predicate] {
				fs.Add(facts[i].Atom)
			}
		}
		for _, a := range slice.inlineRuleFacts {
			fs.Add(a)
		}
		if slice.info != nil && len(slice.info.Rules) > 0 {
			if err := engine.EvalProgram(slice.info, fs, engine.WithCreatedFactLimit(MaxMangleDerivedFacts)); err != nil {
				return nil, fmt.Errorf("mangle: eval: %w", err)
			}
		}
	}

	out := make(map[string]*DerivationStep, len(parsedGoals))
	var baseByAtom map[string]CommittedFact
	ensureBaseMap := func() {
		if baseByAtom != nil {
			return
		}
		baseByAtom = make(map[string]CommittedFact, len(facts))
		for i := range facts {
			if slice == nil || slice.reachablePreds[facts[i].Atom.Predicate] {
				baseByAtom[facts[i].Canonical] = facts[i].Meta
			}
		}
	}

	var prover *proofSearcher
	for _, goalAtom := range parsedGoals {
		if !fs.Contains(goalAtom) {
			continue
		}
		goalStr := goalAtom.String()
		ensureBaseMap()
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
			var parsedRules []parsedCommittedRule
			var rulesByHead map[ast.PredicateSym][]parsedCommittedRule
			if prog != nil {
				parsedRules = prog.parsedRules
				rulesByHead = prog.rulesByHead
			}
			prover = &proofSearcher{
				baseByAtom:  baseByAtom,
				parsedRules: parsedRules,
				rulesByHead: rulesByHead,
				fs:          fs,
				hasFS:       true,
				candCache:   make(map[string][]ast.Atom, 8),
				memo:        make(map[string]*DerivationNode),
			}
		}
		rootNode, ok := prover.prove(goalAtom, make(map[string]bool), 0)
		if ok && rootNode != nil && rootNode.Step != nil {
			out[goalStr] = rootNode.Step
		}
	}
	return out, nil
}

func proveFromDerivedMap(
	facts []PreparsedFact,
	prog *CompiledProgram,
	parsedGoals []ast.Atom,
	derivedMap map[string]bool,
) map[string]*DerivationStep {
	baseByAtom := make(map[string]CommittedFact, len(facts))
	for i := range facts {
		baseByAtom[facts[i].Canonical] = facts[i].Meta
	}
	out := make(map[string]*DerivationStep, len(parsedGoals))
	var prover *proofSearcher
	for _, goalAtom := range parsedGoals {
		goalStr := goalAtom.String()
		if !derivedMap[goalStr] {
			continue
		}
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
				parsedRules:   prog.parsedRules,
				rulesByHead:   prog.rulesByHead,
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
	return out
}

// HasHead reports whether the compiled program defines at least one rule or inline ground clause for sym.
func (cp *CompiledProgram) HasHead(sym ast.PredicateSym) bool {
	if cp == nil {
		return false
	}
	if len(cp.rulesByHead[sym]) > 0 {
		return true
	}
	for _, f := range cp.inlineRuleFacts {
		if f.Predicate == sym {
			return true
		}
	}
	return false
}

// HeadPredicates returns the sorted set of rule-head predicate symbols defined in cp.
func (cp *CompiledProgram) HeadPredicates() []ast.PredicateSym {
	if cp == nil {
		return nil
	}
	seen := make(map[ast.PredicateSym]struct{}, len(cp.rulesByHead))
	for sym, list := range cp.rulesByHead {
		if len(list) > 0 {
			seen[sym] = struct{}{}
		}
	}
	for _, f := range cp.inlineRuleFacts {
		seen[f.Predicate] = struct{}{}
	}
	out := make([]ast.PredicateSym, 0, len(seen))
	for sym := range seen {
		out = append(out, sym)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Symbol != out[j].Symbol {
			return out[i].Symbol < out[j].Symbol
		}
		return out[i].Arity < out[j].Arity
	})
	return out
}
