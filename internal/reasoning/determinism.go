package reasoning

import (
	"fmt"
	"strings"

	"codeberg.org/TauCeti/mangle-go/ast"
	"codeberg.org/TauCeti/mangle-go/parse"
)

// ValidateDeterministicMangleBaseTerm enforces strict cross-platform (amd64/arm64/wasm32) consensus
// determinism on Mangle BaseTerms: bans IEEE-754 `/float64` constants, `fn:float:*` functions, and
// wall-clock `fn:time:now` calls. Fixed-point int64 (`ast.NumberType`), string, `/name`, bytes,
// epoch-ns time, and duration are 100% associative and bit-exact across native Go and WASM.
func ValidateDeterministicMangleBaseTerm(t ast.BaseTerm) error {
	if t == nil {
		return nil
	}
	switch v := t.(type) {
	case ast.Constant:
		if v.Type == ast.Float64Type {
			return fmt.Errorf("mangle: non-deterministic float64 constant %s is banned in consensus Law Books (use int64 minor units)", v.String())
		}
		if v.Type == ast.NameType && v.Symbol == "/float64" {
			return fmt.Errorf("mangle: /float64 type bound is banned in consensus Law Books (use /number int64 minor units)")
		}
	case ast.ApplyFn:
		sym := v.Function.Symbol
		if sym == "fn:time:now" {
			return fmt.Errorf("mangle: wall-clock function %s is banned in deterministic Law Books (use consensus_time)", sym)
		}
		if strings.HasPrefix(sym, "fn:float:") || sym == "fn:sqrt" {
			return fmt.Errorf("mangle: floating-point function %s is banned in consensus Law Books (use int64 arithmetic)", sym)
		}
		for _, arg := range v.Args {
			if err := ValidateDeterministicMangleBaseTerm(arg); err != nil {
				return err
			}
		}
	}
	return nil
}

// ValidateDeterministicMangleAtom rejects `:float:*` built-ins and floating-point / wall-clock args.
func ValidateDeterministicMangleAtom(a ast.Atom) error {
	if strings.HasPrefix(a.Predicate.Symbol, ":float:") {
		return fmt.Errorf("mangle: floating-point predicate %s is banned in consensus Law Books (use :lt/:le/:gt/:ge on int64)", a.Predicate.Symbol)
	}
	for _, arg := range a.Args {
		if err := ValidateDeterministicMangleBaseTerm(arg); err != nil {
			return err
		}
	}
	return nil
}

// ValidateDeterministicMangleClause checks head, premises, and optional `|>` transform pipeline.
func ValidateDeterministicMangleClause(cl ast.Clause) error {
	if err := ValidateDeterministicMangleAtom(cl.Head); err != nil {
		return err
	}
	for _, pr := range cl.Premises {
		switch p := pr.(type) {
		case ast.Atom:
			if err := ValidateDeterministicMangleAtom(p); err != nil {
				return err
			}
		case ast.NegAtom:
			if err := ValidateDeterministicMangleAtom(p.Atom); err != nil {
				return err
			}
		case ast.Eq:
			if err := ValidateDeterministicMangleBaseTerm(p.Left); err != nil {
				return err
			}
			if err := ValidateDeterministicMangleBaseTerm(p.Right); err != nil {
				return err
			}
		case ast.Ineq:
			if err := ValidateDeterministicMangleBaseTerm(p.Left); err != nil {
				return err
			}
			if err := ValidateDeterministicMangleBaseTerm(p.Right); err != nil {
				return err
			}
		case ast.TemporalAtom:
			return fmt.Errorf("mangle: @[T1, T2] temporal annotations are unsupported in Law Books (use consensus_time / :interval:*)")
		}
	}
	for tr := cl.Transform; tr != nil; tr = tr.Next {
		for _, stmt := range tr.Statements {
			if err := ValidateDeterministicMangleBaseTerm(stmt.Fn); err != nil {
				return err
			}
		}
	}
	return nil
}

// ValidateDeterministicMangleUnit validates all Decls and Clauses in a parsed Mangle SourceUnit.
func ValidateDeterministicMangleUnit(unit parse.SourceUnit) error {
	for _, d := range unit.Decls {
		if err := ValidateDeterministicMangleAtom(d.DeclaredAtom); err != nil {
			return err
		}
		for _, b := range d.Bounds {
			for _, bt := range b.Bounds {
				if err := ValidateDeterministicMangleBaseTerm(bt); err != nil {
					return err
				}
			}
		}
	}
	for _, cl := range unit.Clauses {
		if err := ValidateDeterministicMangleClause(cl); err != nil {
			return err
		}
	}
	return nil
}

// AssembleCanonicalMangleUnit parses factStrings and ruleStrings independently and combines them
// with all `Decl` headers strictly ahead of all `Clause` statements, satisfying Mangle's grammar
// (`decl* clause* EOF`) even when explicit `Decl p(...) bound [...].` headers accompany ground facts.
func AssembleCanonicalMangleUnit(factStrings, ruleStrings []string) (parse.SourceUnit, error) {
	var out parse.SourceUnit
	totalBytes := 0
	for _, r := range ruleStrings {
		rt := strings.TrimSpace(r)
		if rt == "" {
			continue
		}
		if !strings.HasSuffix(rt, ".") {
			rt += "."
		}
		totalBytes += len(rt) + 1
		if totalBytes > MaxMangleProgramBytes {
			return parse.SourceUnit{}, fmt.Errorf("mangle: program size exceeds max %d bytes", MaxMangleProgramBytes)
		}
		u, err := parse.Unit(strings.NewReader(rt + "\n"))
		if err != nil {
			return parse.SourceUnit{}, fmt.Errorf("mangle: parse rule/decl %q: %w", rt, err)
		}
		if err := ValidateDeterministicMangleUnit(u); err != nil {
			return parse.SourceUnit{}, err
		}
		out.Decls = append(out.Decls, u.Decls...)
		out.Clauses = append(out.Clauses, u.Clauses...)
	}
	for _, f := range factStrings {
		ft := strings.TrimSpace(f)
		if ft == "" {
			continue
		}
		ft = strings.TrimSuffix(ft, ".")
		totalBytes += len(ft) + 2
		if totalBytes > MaxMangleProgramBytes {
			return parse.SourceUnit{}, fmt.Errorf("mangle: program size exceeds max %d bytes", MaxMangleProgramBytes)
		}
		atom, ok := ParseGroundFact(ft)
		if !ok {
			return parse.SourceUnit{}, fmt.Errorf("mangle: invalid ground fact %q", f)
		}
		out.Clauses = append(out.Clauses, ast.NewClause(atom, nil))
	}
	return out, nil
}
