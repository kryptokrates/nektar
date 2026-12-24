package policy

import (
	"fmt"
	"strings"

	"codeberg.org/TauCeti/mangle-go/ast"
	"codeberg.org/TauCeti/mangle-go/parse"
)

const (
	maxConflictExpandDepth  = 4
	maxConflictExpandStates = 64
)

// functionalPredArityKey lists predicates that are single-valued per key tuple in buildPolicyRequestFactsWithContext.
// Key arg index >= 0 binds pred(args[keyIdx]) -> args[valIdx]; keyIdx == -1 means globally singleton -> args[valIdx].
type functionalPredSpec struct {
	arity  int
	keyIdx int
	valIdx int
}

var functionalPolicyPreds = map[string]functionalPredSpec{
	"principal_type":      {arity: 2, keyIdx: 0, valIdx: 1},
	"principal_level":     {arity: 2, keyIdx: 0, valIdx: 1},
	"resource_type":       {arity: 2, keyIdx: 0, valIdx: 1},
	"resource_level":      {arity: 2, keyIdx: 0, valIdx: 1},
	"resource_shard":      {arity: 2, keyIdx: 0, valIdx: 1},
	"resource_class":      {arity: 2, keyIdx: 0, valIdx: 1},
	"resource_distilled":  {arity: 2, keyIdx: 0, valIdx: 1},
	"context_attr":        {arity: 2, keyIdx: 0, valIdx: 1},
	"active_jurisdiction": {arity: 1, keyIdx: -1, valIdx: 0},
}

// termUF is a lightweight union-find over AST terms detecting distinct-constant contradictions.
type termUF struct {
	parent    map[string]string
	constVal  map[string]string
	anonCount int
}

func newTermUF() *termUF {
	return &termUF{
		parent:   make(map[string]string),
		constVal: make(map[string]string),
	}
}

func (u *termUF) clone() *termUF {
	cp := &termUF{
		parent:    make(map[string]string, len(u.parent)),
		constVal:  make(map[string]string, len(u.constVal)),
		anonCount: u.anonCount,
	}
	for k, v := range u.parent {
		cp.parent[k] = v
	}
	for k, v := range u.constVal {
		cp.constVal[k] = v
	}
	return cp
}

func (u *termUF) key(t ast.BaseTerm) string {
	switch v := t.(type) {
	case ast.Variable:
		if v.Symbol == "_" {
			u.anonCount++
			return fmt.Sprintf("anon:%d", u.anonCount)
		}
		return "var:" + v.Symbol
	case ast.Constant:
		ck := fmt.Sprintf("const:%d:%s", v.Type, v.String())
		u.constVal[ck] = ck
		return ck
	default:
		return "term:" + t.String()
	}
}

func (u *termUF) find(k string) string {
	p, ok := u.parent[k]
	if !ok {
		u.parent[k] = k
		return k
	}
	if p != k {
		u.parent[k] = u.find(p)
	}
	return u.parent[k]
}

func (u *termUF) unionKeys(a, b string) bool {
	ra, rb := u.find(a), u.find(b)
	if ra == rb {
		return true
	}
	ca, okA := u.constVal[ra]
	cb, okB := u.constVal[rb]
	if okA && okB && ca != cb {
		return false
	}
	u.parent[rb] = ra
	if !okA && okB {
		u.constVal[ra] = cb
	}
	return true
}

func (u *termUF) unionTerms(a, b ast.BaseTerm) bool {
	return u.unionKeys(u.key(a), u.key(b))
}

func (u *termUF) sameTerms(a, b ast.BaseTerm) bool {
	ka, kb := u.key(a), u.key(b)
	return u.find(ka) == u.find(kb)
}

type symbolicAtom struct {
	pred string
	args []string
}

type constraintStore struct {
	uf       *termUF
	funcBind map[string]string // "pred|keyRep" -> valRep
	ineqs    [][2]string
	pos      []symbolicAtom
	neg      []symbolicAtom
}

func newConstraintStore() *constraintStore {
	return &constraintStore{
		uf:       newTermUF(),
		funcBind: make(map[string]string),
	}
}

func (cs *constraintStore) clone() *constraintStore {
	cp := &constraintStore{
		uf:       cs.uf.clone(),
		funcBind: make(map[string]string, len(cs.funcBind)),
		ineqs:    append([][2]string(nil), cs.ineqs...),
		pos:      append([]symbolicAtom(nil), cs.pos...),
		neg:      append([]symbolicAtom(nil), cs.neg...),
	}
	for k, v := range cs.funcBind {
		cp.funcBind[k] = v
	}
	return cp
}

func (cs *constraintStore) atomReps(a ast.Atom) symbolicAtom {
	args := make([]string, len(a.Args))
	for i, arg := range a.Args {
		args[i] = cs.uf.key(arg)
	}
	return symbolicAtom{pred: a.Predicate.Symbol, args: args}
}

func (cs *constraintStore) sameAtom(a, b symbolicAtom) bool {
	if a.pred != b.pred || len(a.args) != len(b.args) {
		return false
	}
	for i := range a.args {
		if cs.uf.find(a.args[i]) != cs.uf.find(b.args[i]) {
			return false
		}
	}
	return true
}

func (cs *constraintStore) consistent() bool {
	for _, pair := range cs.ineqs {
		if cs.uf.find(pair[0]) == cs.uf.find(pair[1]) {
			return false
		}
	}
	// Re-check functional bindings after unions (merging two keys must unify their values).
	resolved := make(map[string]string, len(cs.funcBind))
	for k, val := range cs.funcBind {
		pred, keyRep, _ := strings.Cut(k, "|")
		rk := pred + "|"
		if keyRep != "" {
			rk += cs.uf.find(keyRep)
		}
		if prev, exists := resolved[rk]; exists {
			if !cs.uf.unionKeys(prev, val) {
				return false
			}
		} else {
			resolved[rk] = val
		}
	}
	for _, p := range cs.pos {
		for _, n := range cs.neg {
			if cs.sameAtom(p, n) {
				return false
			}
		}
	}
	return true
}

func (cs *constraintStore) bindFunctionalAtom(sa symbolicAtom, spec functionalPredSpec) bool {
	fk := sa.pred + "|"
	if spec.keyIdx >= 0 {
		fk += cs.uf.find(sa.args[spec.keyIdx])
	}
	if prev, exists := cs.funcBind[fk]; exists {
		return cs.uf.unionKeys(prev, sa.args[spec.valIdx])
	}
	cs.funcBind[fk] = sa.args[spec.valIdx]
	return true
}

func (cs *constraintStore) addPremise(term ast.Term) bool {
	switch v := term.(type) {
	case ast.Eq:
		if !cs.uf.unionTerms(v.Left, v.Right) {
			return false
		}
	case ast.Ineq:
		cs.ineqs = append(cs.ineqs, [2]string{cs.uf.key(v.Left), cs.uf.key(v.Right)})
	case ast.Atom:
		if strings.HasPrefix(v.Predicate.Symbol, ":") {
			return true
		}
		sa := cs.atomReps(v)
		cs.pos = append(cs.pos, sa)
		if spec, ok := functionalPolicyPreds[v.Predicate.Symbol]; ok && v.Predicate.Arity == spec.arity {
			if !cs.bindFunctionalAtom(sa, spec) {
				return false
			}
		}
	case ast.NegAtom:
		if strings.HasPrefix(v.Atom.Predicate.Symbol, ":") {
			return true
		}
		cs.neg = append(cs.neg, cs.atomReps(v.Atom))
	}
	return cs.consistent()
}

func (cs *constraintStore) addPremises(premises []ast.Term) bool {
	for _, pr := range premises {
		if !cs.addPremise(pr) {
			return false
		}
	}
	return true
}

func permitHasMatchingForbidGuard(head ast.Atom, premises []ast.Term, uf *termUF) bool {
	if head.Predicate.Symbol != "permit" || head.Predicate.Arity != 3 {
		return true
	}
	// Resolve equality constraints in a fresh UF copy without touching caller state.
	eqUF := uf.clone()
	for _, pr := range premises {
		if eq, ok := pr.(ast.Eq); ok {
			_ = eqUF.unionTerms(eq.Left, eq.Right)
		}
	}
	for _, pr := range premises {
		na, ok := pr.(ast.NegAtom)
		if !ok || na.Atom.Predicate.Symbol != "forbid" || na.Atom.Predicate.Arity != 3 {
			continue
		}
		if eqUF.sameTerms(head.Args[0], na.Atom.Args[0]) &&
			eqUF.sameTerms(head.Args[1], na.Atom.Args[1]) &&
			eqUF.sameTerms(head.Args[2], na.Atom.Args[2]) {
			return true
		}
	}
	return false
}

func renameClauseVars(cl ast.Clause, prefix string) ast.Clause {
	subst := make(ast.SubstMap)
	var visitBase func(bt ast.BaseTerm)
	visitBase = func(bt ast.BaseTerm) {
		switch v := bt.(type) {
		case ast.Variable:
			if v.Symbol != "_" {
				subst[v] = ast.Variable{Symbol: prefix + v.Symbol}
			}
		case ast.ApplyFn:
			for _, a := range v.Args {
				visitBase(a)
			}
		}
	}
	for _, a := range cl.Head.Args {
		visitBase(a)
	}
	for _, pr := range cl.Premises {
		switch v := pr.(type) {
		case ast.Atom:
			for _, a := range v.Args {
				visitBase(a)
			}
		case ast.NegAtom:
			for _, a := range v.Atom.Args {
				visitBase(a)
			}
		case ast.Eq:
			visitBase(v.Left)
			visitBase(v.Right)
		case ast.Ineq:
			visitBase(v.Left)
			visitBase(v.Right)
		}
	}
	newHead := cl.Head.ApplySubst(subst).(ast.Atom)
	newPrems := make([]ast.Term, len(cl.Premises))
	for i, pr := range cl.Premises {
		newPrems[i] = pr.ApplySubst(subst)
	}
	return ast.Clause{Head: newHead, Premises: newPrems}
}

func expandAndCheckFeasible(
	pending []ast.Atom,
	cs *constraintStore,
	byPred map[string][]ast.Clause,
	depth int,
	states *int,
) bool {
	if !cs.consistent() {
		return false
	}
	if len(pending) == 0 || depth >= maxConflictExpandDepth || *states >= maxConflictExpandStates {
		return true
	}
	*states++
	cur := pending[0]
	rest := pending[1:]
	defs := byPred[fmt.Sprintf("%s/%d", cur.Predicate.Symbol, cur.Predicate.Arity)]
	if len(defs) == 0 {
		// EDB atom: keep as open hypothesis and continue checking remaining atoms.
		return expandAndCheckFeasible(rest, cs, byPred, depth, states)
	}
	for i, def := range defs {
		renamed := renameClauseVars(def, fmt.Sprintf("d%d_%d_", depth, i))
		next := cs.clone()
		ok := true
		for j := range cur.Args {
			if !next.uf.unionTerms(cur.Args[j], renamed.Head.Args[j]) {
				ok = false
				break
			}
		}
		if !ok || !next.addPremises(renamed.Premises) {
			continue
		}
		nextPending := append([]ast.Atom(nil), rest...)
		for _, pr := range renamed.Premises {
			if at, isAt := pr.(ast.Atom); isAt && !strings.HasPrefix(at.Predicate.Symbol, ":") {
				nextPending = append(nextPending, at)
			}
		}
		if expandAndCheckFeasible(nextPending, next, byPred, depth+1, states) {
			return true
		}
	}
	return false
}

// detectStaticPolicyConflicts performs static Horn-clause + functional-attribute satisfiability checking (§14):
//  1. Flags any statically satisfiable permit/3 clause missing a unified !forbid(P, A, R) guard
//     (independent of principal_type, resource_level, resource_distilled, or action constant).
//  2. Flags any policy_conflict(...) clause admitting a statically feasible derivation after bounded
//     IDB expansion with equality, inequality, functional single-valued keys, and pos∧neg checks.
//
// Built-in string/math predicates (e.g. :string:contains) are approximated as open; detectDAGPermitForbidOverlap
// complements this analyzer via concrete EvalDatalog probing.
func checkRuleStaticConflicts(text string, cl ast.Clause, byPred map[string][]ast.Clause) []string {
	var out []string
	if cl.Head.Predicate.Symbol == "permit" && cl.Head.Predicate.Arity == 3 {
		cs := newConstraintStore()
		if cs.addPremises(cl.Premises) && !permitHasMatchingForbidGuard(cl.Head, cl.Premises, cs.uf) {
			out = append(out, "policydag: static permit clause lacks unified !forbid(P,A,R) guard: "+text)
		}
	}
	if cl.Head.Predicate.Symbol == "policy_conflict" {
		cs := newConstraintStore()
		if !cs.addPremises(cl.Premises) {
			return out
		}
		var posIDB []ast.Atom
		for _, pr := range cl.Premises {
			if at, ok := pr.(ast.Atom); ok && !strings.HasPrefix(at.Predicate.Symbol, ":") {
				posIDB = append(posIDB, at)
			}
		}
		states := 0
		if expandAndCheckFeasible(posIDB, cs, byPred, 0, &states) {
			out = append(out, "policydag: statically feasible policy_conflict rule: "+text)
		}
	}
	return out
}

func detectStaticPolicyConflicts(rules []string) ([]string, error) {
	type ruleEntry struct {
		text   string
		clause ast.Clause
	}
	entries := make([]ruleEntry, 0, len(rules))
	byPred := make(map[string][]ast.Clause)
	for _, rt := range rules {
		u, err := parse.Unit(strings.NewReader(rt + "\n"))
		if err != nil {
			return nil, fmt.Errorf("policy: parse rule in static conflict check %q: %w", rt, err)
		}
		for _, cl := range u.Clauses {
			entries = append(entries, ruleEntry{text: rt, clause: cl})
			pk := fmt.Sprintf("%s/%d", cl.Head.Predicate.Symbol, cl.Head.Predicate.Arity)
			byPred[pk] = append(byPred[pk], cl)
		}
	}
	var conflicts []string
	for _, e := range entries {
		conflicts = append(conflicts, checkRuleStaticConflicts(e.text, e.clause, byPred)...)
	}
	return conflicts, nil
}
