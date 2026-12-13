//go:build nektar_lite

package reasoning

import (
	"errors"
	"fmt"
	"strconv"
	"strings"
	"unicode"
)

// LiteMangleBuild is true when compiled with -tags nektar_lite (omitting full mangle-go).
const LiteMangleBuild = true

// LitePredicateSym mirrors mangle-go's ast.PredicateSym without linking ANTLR4/Zstd into verifycore.wasm.
type LitePredicateSym struct {
	Symbol string
	Arity  int
}

// LiteTerm represents a parsed Mangle term (ground constant/apply or variable).
type LiteTerm struct {
	IsVar    bool
	VarName  string
	Rendered string
	FnSym    string
	FnArgs   []LiteTerm
}

func (t LiteTerm) isGround() bool {
	if t.IsVar {
		return false
	}
	for _, a := range t.FnArgs {
		if !a.isGround() {
			return false
		}
	}
	return true
}

func (t LiteTerm) substitute(env map[string]LiteTerm) (LiteTerm, bool) {
	if t.IsVar {
		b, ok := env[t.VarName]
		return b, ok
	}
	if len(t.FnArgs) == 0 {
		return t, true
	}
	args := make([]LiteTerm, len(t.FnArgs))
	parts := make([]string, len(t.FnArgs))
	for i, a := range t.FnArgs {
		sub, ok := a.substitute(env)
		if !ok {
			return LiteTerm{}, false
		}
		args[i] = sub
		parts[i] = sub.Rendered
	}
	return LiteTerm{
		FnSym:    t.FnSym,
		FnArgs:   args,
		Rendered: t.FnSym + "(" + strings.Join(parts, ", ") + ")",
	}, true
}

// LiteAtom mirrors mangle-go's ast.Atom formatting (`pred(arg1,arg2,...)`).
type LiteAtom struct {
	Predicate LitePredicateSym
	Args      []LiteTerm
}

// String renders the canonical Mangle atom string (`pred(a,b,c)` with no spaces after commas).
func (a LiteAtom) String() string {
	parts := make([]string, len(a.Args))
	for i, arg := range a.Args {
		parts[i] = arg.Rendered
	}
	return a.Predicate.Symbol + "(" + strings.Join(parts, ",") + ")"
}

func (a LiteAtom) isGround() bool {
	for _, arg := range a.Args {
		if !arg.isGround() {
			return false
		}
	}
	return true
}

func (a LiteAtom) substitute(env map[string]LiteTerm) (LiteAtom, bool) {
	args := make([]LiteTerm, len(a.Args))
	for i, arg := range a.Args {
		sub, ok := arg.substitute(env)
		if !ok {
			return LiteAtom{}, false
		}
		args[i] = sub
	}
	return LiteAtom{Predicate: a.Predicate, Args: args}, true
}

func isIdentStartLower(r rune) bool {
	return r >= 'a' && r <= 'z'
}

func isVarStart(r rune) bool {
	return (r >= 'A' && r <= 'Z') || r == '_'
}

func isIdentCont(r rune) bool {
	return (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '_' || r == ':'
}

// splitTopLevelComma splits s on top-level commas respecting quotes and balanced parentheses.
func splitTopLevelComma(s string) ([]string, bool) {
	s = strings.TrimSpace(s)
	if s == "" {
		return nil, true
	}
	var out []string
	depth := 0
	inStr := false
	escaped := false
	start := 0
	for i := 0; i < len(s); i++ {
		ch := s[i]
		if inStr {
			if escaped {
				escaped = false
				continue
			}
			if ch == '\\' {
				escaped = true
				continue
			}
			if ch == '"' {
				inStr = false
			}
			continue
		}
		switch ch {
		case '"':
			inStr = true
		case '(', '[', '{':
			depth++
		case ')', ']', '}':
			depth--
			if depth < 0 {
				return nil, false
			}
		case ',':
			if depth == 0 {
				part := strings.TrimSpace(s[start:i])
				if part == "" {
					return nil, false
				}
				out = append(out, part)
				start = i + 1
			}
		}
	}
	if inStr || depth != 0 {
		return nil, false
	}
	last := strings.TrimSpace(s[start:])
	if last == "" {
		return nil, false
	}
	out = append(out, last)
	return out, true
}

func parseLiteTerm(raw string) (LiteTerm, bool) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return LiteTerm{}, false
	}
	// Double-quoted string constant.
	if len(s) >= 2 && s[0] == '"' && s[len(s)-1] == '"' {
		unq, err := strconv.Unquote(s)
		if err != nil {
			return LiteTerm{}, false
		}
		return LiteTerm{Rendered: strconv.Quote(unq)}, true
	}
	// /name constant (e.g. /foo/bar).
	if s[0] == '/' && len(s) > 1 {
		for _, r := range s[1:] {
			if unicode.IsSpace(r) || strings.ContainsRune("(),.\"!", r) {
				return LiteTerm{}, false
			}
		}
		return LiteTerm{Rendered: s}, true
	}
	// Signed integer constant.
	if n, err := strconv.ParseInt(s, 10, 64); err == nil {
		return LiteTerm{Rendered: strconv.FormatInt(n, 10)}, true
	}
	// Function application term `fn:name(a1, a2, ...)`.
	if strings.HasPrefix(s, "fn:") {
		openIdx := strings.IndexByte(s, '(')
		if openIdx <= 3 || s[len(s)-1] != ')' {
			return LiteTerm{}, false
		}
		fnName := s[:openIdx]
		for _, r := range fnName[3:] {
			if !isIdentCont(r) {
				return LiteTerm{}, false
			}
		}
		rawArgs, ok := splitTopLevelComma(s[openIdx+1 : len(s)-1])
		if !ok {
			return LiteTerm{}, false
		}
		args := make([]LiteTerm, len(rawArgs))
		parts := make([]string, len(rawArgs))
		for i, ra := range rawArgs {
			at, okA := parseLiteTerm(ra)
			if !okA {
				return LiteTerm{}, false
			}
			args[i] = at
			parts[i] = at.Rendered
		}
		return LiteTerm{
			FnSym:    fnName,
			FnArgs:   args,
			Rendered: fnName + "(" + strings.Join(parts, ", ") + ")",
		}, true
	}
	// Variable `[A-Z_][A-Za-z0-9_]*`.
	runes := []rune(s)
	if isVarStart(runes[0]) {
		for _, r := range runes[1:] {
			if (r < 'a' || r > 'z') && (r < 'A' || r > 'Z') && (r < '0' || r > '9') && r != '_' {
				return LiteTerm{}, false
			}
		}
		return LiteTerm{IsVar: true, VarName: s, Rendered: s}, true
	}
	return LiteTerm{}, false
}

func parseLiteAtom(raw string) (LiteAtom, bool) {
	s := strings.TrimSpace(raw)
	if s == "" || strings.Contains(s, ":-") || strings.Contains(s, "|>") || strings.ContainsAny(s, "\r\n") {
		return LiteAtom{}, false
	}
	openIdx := strings.IndexByte(s, '(')
	if openIdx <= 0 || s[len(s)-1] != ')' {
		return LiteAtom{}, false
	}
	pred := strings.TrimSpace(s[:openIdx])
	pRunes := []rune(pred)
	if len(pRunes) == 0 || !isIdentStartLower(pRunes[0]) {
		return LiteAtom{}, false
	}
	for _, r := range pRunes[1:] {
		if !isIdentCont(r) {
			return LiteAtom{}, false
		}
	}
	rawArgs, ok := splitTopLevelComma(s[openIdx+1 : len(s)-1])
	if !ok {
		return LiteAtom{}, false
	}
	args := make([]LiteTerm, len(rawArgs))
	for i, ra := range rawArgs {
		t, okT := parseLiteTerm(ra)
		if !okT {
			return LiteAtom{}, false
		}
		args[i] = t
	}
	return LiteAtom{
		Predicate: LitePredicateSym{Symbol: pred, Arity: len(args)},
		Args:      args,
	}, true
}

// ParseGroundFact parses a single candidate fact string into a ground Mangle atom without ANTLR4.
func ParseGroundFact(raw string) (LiteAtom, bool) {
	s := strings.TrimSpace(raw)
	if s == "" || strings.Contains(s, ":-") || strings.Contains(s, "|>") || strings.ContainsAny(s, "\r\n") {
		return LiteAtom{}, false
	}
	s = strings.TrimSuffix(s, ".")
	atom, ok := parseLiteAtom(s)
	if !ok || !atom.isGround() {
		return LiteAtom{}, false
	}
	return atom, true
}

type litePremiseKind int

const (
	litePremAtom litePremiseKind = iota
	litePremNegAtom
	litePremEq
	litePremIneq
)

type litePremise struct {
	kind  litePremiseKind
	atom  LiteAtom
	left  LiteTerm
	right LiteTerm
}

type liteClause struct {
	head     LiteAtom
	premises []litePremise
}

func parseLiteRuleClause(ruleText string) (liteClause, bool) {
	rt := strings.TrimSpace(ruleText)
	if rt == "" || strings.Contains(rt, "|>") || strings.Contains(rt, "@[") {
		return liteClause{}, false
	}
	rt = strings.TrimSuffix(rt, ".")
	idx := strings.Index(rt, ":-")
	if idx <= 0 {
		return liteClause{}, false
	}
	headStr := strings.TrimSpace(rt[:idx])
	bodyStr := strings.TrimSpace(rt[idx+2:])
	if bodyStr == "" {
		return liteClause{}, false
	}
	head, okH := parseLiteAtom(headStr)
	if !okH {
		return liteClause{}, false
	}
	parts, okP := splitTopLevelComma(bodyStr)
	if !okP || len(parts) == 0 {
		return liteClause{}, false
	}
	prems := make([]litePremise, 0, len(parts))
	for _, part := range parts {
		p := strings.TrimSpace(part)
		switch {
		case strings.HasPrefix(p, "!"):
			at, okA := parseLiteAtom(strings.TrimSpace(p[1:]))
			if !okA {
				return liteClause{}, false
			}
			prems = append(prems, litePremise{kind: litePremNegAtom, atom: at})
		case strings.Contains(p, "!="):
			eqIdx := strings.Index(p, "!=")
			lt, okL := parseLiteTerm(p[:eqIdx])
			rtm, okR := parseLiteTerm(p[eqIdx+2:])
			if !okL || !okR {
				return liteClause{}, false
			}
			prems = append(prems, litePremise{kind: litePremIneq, left: lt, right: rtm})
		case strings.Contains(p, "="):
			eqIdx := strings.IndexByte(p, '=')
			lt, okL := parseLiteTerm(p[:eqIdx])
			rtm, okR := parseLiteTerm(p[eqIdx+1:])
			if !okL || !okR {
				return liteClause{}, false
			}
			prems = append(prems, litePremise{kind: litePremEq, left: lt, right: rtm})
		default:
			at, okA := parseLiteAtom(p)
			if !okA {
				return liteClause{}, false
			}
			prems = append(prems, litePremise{kind: litePremAtom, atom: at})
		}
	}
	return liteClause{head: head, premises: prems}, true
}

// CheckNotEntailed checks under closed-world stratified evaluation whether positiveAtom is unentailed.
// When no rule in rules has positiveAtom's predicate as its head (true for DefaultPolicyDAGRules !forbid/3
// and EDB-only negations), unentailment is verified directly in O(N). If a rule CAN derive positiveAtom's
// predicate, RecordMangleFullRequired() is called so cmd/verifywasm delegates to verifycore-full.wasm.
func CheckNotEntailed(facts []string, rules []string, positiveAtom string) error {
	wantAtom, ok := ParseGroundFact(positiveAtom)
	if !ok {
		return fmt.Errorf("proof: invalid negated atom %q", positiveAtom)
	}
	wantStr := wantAtom.String()
	for _, f := range facts {
		if a, okF := ParseGroundFact(f); okF && a.String() == wantStr {
			return fmt.Errorf("proof: negated premise !%s falsified (positive atom is entailed)", wantStr)
		}
	}
	for _, r := range rules {
		rt := strings.TrimSpace(r)
		if rt == "" {
			continue
		}
		cl, okC := parseLiteRuleClause(rt)
		if !okC {
			RecordMangleFullRequired()
			return errors.New("lite: full Mangle stratified negation verifier required")
		}
		if cl.head.Predicate == wantAtom.Predicate {
			RecordMangleFullRequired()
			return errors.New("lite: full Mangle stratified negation verifier required")
		}
	}
	return nil
}

func collectPositiveStepAtomsLite(step *DerivationStep, out map[string]bool) {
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
			collectPositiveStepAtomsLite(p.Step, out)
		}
	}
}

// VerifyDerivationProof verifies a DerivationStep proof tree offline without ANTLR4.
func VerifyDerivationProof(step *DerivationStep, factVer FactVerifier, ruleVer RuleVerifier) error {
	return VerifyDerivationProofWithNegation(step, factVer, ruleVer, nil)
}

// VerifyDerivationProofWithNegation verifies a DerivationStep proof tree and checks every negated premise.
func VerifyDerivationProofWithNegation(step *DerivationStep, factVer FactVerifier, ruleVer RuleVerifier, negVer NegationVerifier) error {
	posAtoms := make(map[string]bool)
	collectPositiveStepAtomsLite(step, posAtoms)
	combinedNeg := func(atom string) error {
		if posAtoms[atom] {
			return fmt.Errorf("proof: negated premise !%s contradicted by positive witness in proof tree", atom)
		}
		if negVer != nil {
			return negVer(atom)
		}
		return nil
	}
	return verifyDerivationStepLite(step, factVer, ruleVer, combinedNeg, 0)
}

func verifyDerivationStepLite(step *DerivationStep, factVer FactVerifier, ruleVer RuleVerifier, negVer NegationVerifier, depth int) error {
	if step == nil {
		return errors.New("proof: nil derivation step")
	}
	if depth > MaxDerivationDepth {
		return errors.New("proof: derivation depth exceeds limit")
	}
	if step.RuleHash == "abox:direct" {
		if len(step.Premises) != 1 || step.Premises[0].FactRef == nil || step.Premises[0].Atom != step.DerivedAtom {
			return errors.New("proof: invalid direct ABox witness")
		}
		if factVer != nil {
			return factVer(*step.Premises[0].FactRef, step.Premises[0].FactHDP, step.Premises[0].Atom)
		}
		return nil
	}
	if strings.TrimSpace(step.RuleText) == "" {
		return errors.New("proof: derivation step missing ruleText")
	}
	wantRuleHash := ComputeRuleHash(step.RuleText)
	if step.RuleHash != "" && step.RuleHash != wantRuleHash {
		return fmt.Errorf("proof: ruleHash mismatch (got %s want %s)", step.RuleHash, wantRuleHash)
	}
	if ruleVer != nil {
		if err := ruleVer(step.RuleRef, wantRuleHash, step.RuleText); err != nil {
			return fmt.Errorf("proof: rule verification failed: %w", err)
		}
	}
	cl, okC := parseLiteRuleClause(step.RuleText)
	if !okC {
		RecordMangleFullRequired()
		return errors.New("lite: full Mangle rule verifier required")
	}
	env := make(map[string]LiteTerm, len(step.Bindings))
	for k, v := range step.Bindings {
		bt, okB := parseLiteTerm(v)
		if !okB || !bt.isGround() {
			return fmt.Errorf("proof: invalid ground binding %s=%q", k, v)
		}
		if len(bt.FnArgs) > 0 {
			RecordMangleFullRequired()
			return errors.New("lite: full Mangle function-term verifier required")
		}
		env[k] = bt
	}
	instHead, okH := cl.head.substitute(env)
	if !okH {
		return fmt.Errorf("proof: incomplete variable bindings for rule head %s", cl.head.String())
	}
	if instHead.String() != step.DerivedAtom {
		return fmt.Errorf("proof: head instantiation %q != derivedAtom %q", instHead.String(), step.DerivedAtom)
	}
	premByAtom := make(map[string]DerivationNode, len(step.Premises))
	for _, pn := range step.Premises {
		premByAtom[pn.Atom] = pn
	}
	for _, pr := range cl.premises {
		switch pr.kind {
		case litePremAtom:
			instP, okP := pr.atom.substitute(env)
			if !okP {
				return fmt.Errorf("proof: unbound variable in premise %s", pr.atom.String())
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
				if err := verifyDerivationStepLite(node.Step, factVer, ruleVer, negVer, depth+1); err != nil {
					return err
				}
			case node.FactRef != nil:
				if factVer != nil {
					if err := factVer(*node.FactRef, node.FactHDP, node.Atom); err != nil {
						return fmt.Errorf("proof: base fact %s#%d invalid: %w", node.FactRef.Shard, node.FactRef.Seq, err)
					}
				}
			default:
				return fmt.Errorf("proof: premise %q has neither factRef nor child step", instP.String())
			}
		case litePremNegAtom:
			instN, okN := pr.atom.substitute(env)
			if !okN {
				return fmt.Errorf("proof: unbound variable in negated premise %s", pr.atom.String())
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
		case litePremEq:
			l, lok := pr.left.substitute(env)
			r, rok := pr.right.substitute(env)
			if !lok || !rok || l.Rendered != r.Rendered {
				return errors.New("proof: equality premise failed")
			}
		case litePremIneq:
			l, lok := pr.left.substitute(env)
			r, rok := pr.right.substitute(env)
			if !lok || !rok || l.Rendered == r.Rendered {
				return errors.New("proof: inequality premise failed")
			}
		}
	}
	return nil
}

// EntailsWithProof in nektar_lite handles direct ABox fact entailment and empty-ruleset checks locally,
// and signals RecordMangleFullRequired() only when multi-rule Datalog evaluation is genuinely needed.
func EntailsWithProof(facts []CommittedFact, rules []CommittedRule, goalLiteral string) (*DerivationStep, bool, error) {
	if len(facts) > MaxMangleFacts {
		return nil, false, fmt.Errorf("mangle: fact count %d exceeds max %d", len(facts), MaxMangleFacts)
	}
	if len(rules) > MaxMangleRules {
		return nil, false, fmt.Errorf("mangle: rule count %d exceeds max %d", len(rules), MaxMangleRules)
	}
	goalAtom, ok := ParseGroundFact(strings.TrimSuffix(strings.TrimSpace(goalLiteral), "."))
	if !ok {
		return nil, false, fmt.Errorf("mangle: invalid goal %q", goalLiteral)
	}
	goalStr := goalAtom.String()
	for _, cf := range facts {
		atom, okF := ParseGroundFact(cf.Atom)
		if !okF {
			continue
		}
		if atom.String() == goalStr {
			refCopy := cf.Ref
			return &DerivationStep{
				DerivedAtom: goalStr,
				RuleHash:    "abox:direct",
				Premises: []DerivationNode{{
					Atom:    goalStr,
					FactRef: &refCopy,
					FactHDP: cf.HDP,
				}},
			}, true, nil
		}
	}
	if len(rules) == 0 {
		return nil, false, nil
	}
	RecordMangleFullRequired()
	return nil, false, errors.New("lite: full Mangle Datalog evaluation required")
}

// Entails delegates to EntailsWithProof in nektar_lite.
func Entails(facts []string, rules []string, goalLiteral string) (bool, error) {
	cfacts := make([]CommittedFact, 0, len(facts))
	for i, f := range facts {
		if s := strings.TrimSpace(f); s != "" {
			cfacts = append(cfacts, CommittedFact{Atom: s, Ref: FragmentRef{Shard: "abox", Seq: int64(i + 1)}})
		}
	}
	crules := make([]CommittedRule, 0, len(rules))
	for _, r := range rules {
		if s := strings.TrimSpace(r); s != "" {
			crules = append(crules, CommittedRule{RuleText: s, RuleHash: ComputeRuleHash(s)})
		}
	}
	_, ok, err := EntailsWithProof(cfacts, crules, goalLiteral)
	return ok, err
}

// EvalDatalog is omitted from nektar_lite (delegated to full verifier via RecordMangleFullRequired).
func EvalDatalog(_ string) (map[string]bool, error) {
	RecordMangleFullRequired()
	return nil, errors.New("lite: EvalDatalog requires the full verifier")
}

// CompileAxiom is omitted from nektar_lite.
func CompileAxiom(_ OntologyAxiom) ([]string, error) {
	RecordMangleFullRequired()
	return nil, errors.New("lite: CompileAxiom requires the full verifier")
}

// FinalizeAxiom is omitted from nektar_lite.
func FinalizeAxiom(_ OntologyAxiom) (OntologyAxiom, []string, error) {
	RecordMangleFullRequired()
	return OntologyAxiom{}, nil, errors.New("lite: FinalizeAxiom requires the full verifier")
}

// CheckOntologyConsistency is omitted from nektar_lite.
func CheckOntologyConsistency(_ []string, _ []string) (*ConsistencyReport, error) {
	RecordMangleFullRequired()
	return nil, errors.New("lite: CheckOntologyConsistency requires the full verifier")
}
