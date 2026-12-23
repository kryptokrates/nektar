package reasoning

import (
	"fmt"
	"strings"

	"codeberg.org/TauCeti/mangle-go/analysis"
	"codeberg.org/TauCeti/mangle-go/ast"
	"codeberg.org/TauCeti/mangle-go/engine"
	"codeberg.org/TauCeti/mangle-go/factstore"
	"codeberg.org/TauCeti/mangle-go/parse"
)

// LiteMangleBuild is false when compiled with the full Google Mangle Datalog engine.
const LiteMangleBuild = false

func isGroundBaseTerm(t ast.BaseTerm) bool {
	switch v := t.(type) {
	case ast.Constant:
		return true
	case ast.Variable:
		return false
	case ast.ApplyFn:
		for _, arg := range v.Args {
			if !isGroundBaseTerm(arg) {
				return false
			}
		}
		return true
	default:
		return false
	}
}

// QuoteMangleString formats s as a canonical Google Mangle string constant using mangle-go's own AST
// serializer so embedded quotes, backslashes, newlines, Unicode, and rule tokens (`:-`, `|>`) round-trip safely.
func QuoteMangleString(s string) string {
	return ast.String(s).String()
}

// containsUnquotedRuleOrTransform returns true if `:-` or `|>` appears outside a quoted Mangle string literal.
func containsUnquotedRuleOrTransform(s string) bool {
	var quote byte
	escaped := false
	for i := 0; i < len(s); i++ {
		c := s[i]
		if quote != 0 {
			if escaped {
				escaped = false
				continue
			}
			if c == '\\' {
				escaped = true
				continue
			}
			if c == quote {
				quote = 0
			}
			continue
		}
		if c == '"' || c == '\'' {
			quote = c
			continue
		}
		if i+1 < len(s) {
			if (c == ':' && s[i+1] == '-') || (c == '|' && s[i+1] == '>') {
				return true
			}
		}
	}
	return false
}

func firstVariableInBaseTerm(t ast.BaseTerm) (string, bool) {
	switch v := t.(type) {
	case ast.Constant:
		return "", false
	case ast.Variable:
		return v.Symbol, true
	case ast.ApplyFn:
		for _, arg := range v.Args {
			if sym, ok := firstVariableInBaseTerm(arg); ok {
				return sym, true
			}
		}
		return "", false
	default:
		return "<non-ground>", true
	}
}

func hasUnquotedAlphaArg(s string) bool {
	lp := strings.IndexByte(s, '(')
	if lp < 0 || !strings.HasSuffix(s, ")") {
		return false
	}
	inner := s[lp+1 : len(s)-1]
	for rawArg := range strings.SplitSeq(inner, ",") {
		a := strings.TrimSpace(rawArg)
		if a == "" || strings.HasPrefix(a, `"`) || strings.HasPrefix(a, "'") || strings.HasPrefix(a, "/") || strings.Contains(a, "(") {
			continue
		}
		if a[0] >= 'a' && a[0] <= 'z' {
			return true
		}
	}
	return false
}

func groundAtomParseHint(s string) string {
	var hints []string
	if strings.Contains(s, "'") {
		hints = append(hints, `use double quotes "str" instead of single quotes 'str'`)
	}
	if strings.Contains(s, "<=") || strings.Contains(s, ">=") || strings.Contains(s, "==") || strings.Contains(s, "!=") {
		hints = append(hints, "ground atoms cannot contain comparison operators; put :le/:ge/:lt/:gt inside rules via rules(action=\"add_rules\") or `nektar rule`")
	}
	if strings.HasPrefix(s, "!") || strings.HasPrefix(s, "not ") || strings.Contains(s, " not ") {
		hints = append(hints, "ground atoms cannot be negated (!pred); put !pred(...) inside rules via rules(action=\"add_rules\") or `nektar rule`")
	}
	if hasUnquotedAlphaArg(s) {
		hints = append(hints, `quote string literals in double quotes, e.g. "eur" (in Windows PowerShell 5.1 escape inner quotes as '\"eur\"')`)
	}
	if len(hints) == 0 {
		return ""
	}
	return " (hint: " + strings.Join(hints, "; ") + ")"
}

func hasTrailingTokensAfterAtom(s string) bool {
	openIdx := strings.IndexByte(s, '(')
	if openIdx < 0 {
		// 0-ary atom: must be a single identifier token with no spaces or operators.
		for i := 0; i < len(s); i++ {
			c := s[i]
			isIdent := (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') || c == '_' || c == ':'
			if !isIdent {
				return true
			}
		}
		return false
	}
	depth := 0
	var quote byte
	escaped := false
	for i := openIdx; i < len(s); i++ {
		c := s[i]
		if quote != 0 {
			if escaped {
				escaped = false
				continue
			}
			if c == '\\' {
				escaped = true
				continue
			}
			if c == quote {
				quote = 0
			}
			continue
		}
		switch c {
		case '"', '\'':
			quote = c
		case '(':
			depth++
		case ')':
			depth--
			if depth == 0 {
				return i != len(s)-1
			}
		}
	}
	return true
}

// ParseGroundFactErr parses a single candidate fact string into a strict ground Mangle atom,
// returning an actionable diagnostic error if raw contains rule/transform tokens, variables,
// non-deterministic float64/wall-clock terms, or syntax errors.
func ParseGroundFactErr(raw string) (ast.Atom, error) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return ast.Atom{}, fmt.Errorf("mangle: empty ground atom")
	}
	if strings.ContainsAny(s, "\r\n") {
		return ast.Atom{}, fmt.Errorf("mangle: ground atom must be a single line (pass multiple atoms separately)")
	}
	if containsUnquotedRuleOrTransform(s) {
		if strings.Contains(s, ":-") {
			return ast.Atom{}, fmt.Errorf("mangle: expected a ground atom, not a Horn rule (`:-`); add rules via `nektar rule` or `rules(action=\"add_rules\")`")
		}
		return ast.Atom{}, fmt.Errorf("mangle: expected a ground atom, not a `|>` transform pipeline; add rules via `nektar rule` or `rules(action=\"add_rules\")`")
	}
	s = strings.TrimSpace(strings.TrimSuffix(s, "."))
	if hasTrailingTokensAfterAtom(s) {
		return ast.Atom{}, fmt.Errorf("mangle: invalid ground atom syntax in %q%s", s, groundAtomParseHint(s))
	}
	atom, err := parse.Atom(s)
	if err != nil {
		return ast.Atom{}, fmt.Errorf("mangle: invalid ground atom syntax: %w%s", err, groundAtomParseHint(s))
	}
	// Ensure every argument is recursively ground and passes deterministic consensus checks (no float64 / fn:time:now).
	for _, arg := range atom.Args {
		if varSym, hasVar := firstVariableInBaseTerm(arg); hasVar {
			return ast.Atom{}, fmt.Errorf(
				"mangle: argument %q is an unquoted variable (uppercase identifiers are variables in Mangle); quote string literals as %q, or inspect all derived facts via `nektar ledger instance-dag` / `rules(action=\"instance_dag\")`",
				varSym, QuoteMangleString(strings.ToLower(varSym)),
			)
		}
		if !isGroundBaseTerm(arg) {
			return ast.Atom{}, fmt.Errorf("mangle: non-ground argument %s in atom", arg.String())
		}
	}
	if err := ValidateDeterministicMangleAtom(atom); err != nil {
		return ast.Atom{}, err
	}
	return atom, nil
}

// ParseGroundFact parses a single candidate fact string into a ground Mangle atom.
// Rejects any unquoted rule syntax (:-), transforms (|>), newlines, or non-ground/malformed statements (including
// variables nested inside ApplyFn terms) so untrusted memory fragments can never inject
// executable Datalog rules or break analysis, while permitting arbitrary quoted string constants.
func ParseGroundFact(raw string) (ast.Atom, bool) {
	atom, err := ParseGroundFactErr(raw)
	return atom, err == nil
}

func evalParsedMangleUnit(unit parse.SourceUnit) (map[string]bool, error) {
	if err := ValidateDeterministicMangleUnit(unit); err != nil {
		return nil, err
	}
	ensurePremisePredDecls(&unit)
	info, err := analysis.AnalyzeOneUnit(unit, nil)
	if err != nil {
		return nil, fmt.Errorf("mangle: analyze: %w", err)
	}
	edbPreds := make(map[ast.PredicateSym]struct{}, len(info.Decls))
	for k := range info.Decls {
		if _, isIDB := info.IdbPredicates[k]; !isIDB {
			edbPreds[k] = struct{}{}
		}
	}
	if _, _, sErr := analysis.Stratify(analysis.Program{
		EdbPredicates: edbPreds,
		IdbPredicates: info.IdbPredicates,
		Rules:         info.Rules,
	}); sErr != nil {
		return nil, fmt.Errorf("mangle: unstratified program: %w", sErr)
	}
	fs := factstore.NewMultiIndexedInMemoryStore()
	for _, cl := range unit.Clauses {
		if len(cl.Premises) == 0 && cl.Transform == nil {
			fs.Add(cl.Head)
		}
	}
	if err := engine.EvalProgram(info, fs, engine.WithCreatedFactLimit(MaxMangleDerivedFacts)); err != nil {
		return nil, fmt.Errorf("mangle: eval: %w", err)
	}
	out := make(map[string]bool)
	_ = factstore.GetAllFacts(fs, func(a ast.Atom) error {
		out[a.String()] = true
		return nil
	})
	return out, nil
}

// EvalDatalog runs Google Mangle (mangle-go) semi-naive stratified evaluation over
// ground facts and rules in deterministic order, returning all derived fact strings.
func EvalDatalog(programSource string) (map[string]bool, error) {
	if len(programSource) > MaxMangleProgramBytes {
		return nil, fmt.Errorf("mangle: program size %d exceeds max %d bytes", len(programSource), MaxMangleProgramBytes)
	}
	unit, err := parse.Unit(strings.NewReader(programSource))
	if err != nil {
		return nil, fmt.Errorf("mangle: parse: %w", err)
	}
	return evalParsedMangleUnit(unit)
}

// Entails checks whether facts + rules entail goalLiteral under Mangle stratified Datalog.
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
