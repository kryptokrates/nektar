package render

import (
	"fmt"
	"strings"

	"codeberg.org/TauCeti/mangle-go/ast"
	"codeberg.org/TauCeti/mangle-go/parse"

	"github.com/kryptokrates/nektar-core/core"
)

// RuleConditionExplanation is one deterministic, zero-LLM human-readable clause premise.
type RuleConditionExplanation struct {
	Kind    string `json:"kind"` // "fact" | "comparison" | "negation" | "recursive" | "aggregation"
	Summary string `json:"summary"`
	Raw     string `json:"raw"`
}

// RuleExplanation is a 1:1 deterministic back-translation of a compiled Mangle Horn clause.
// Zero LLM calls and zero reflection are used; every sentence is derived strictly from the mangle-go AST.
type RuleExplanation struct {
	RawClause           string                     `json:"rawClause"`
	ClauseSHA256        string                     `json:"clauseSha256"`
	Kind                string                     `json:"kind"` // "prohibition" | "permission" | "helper"
	HeadPredicate       string                     `json:"headPredicate"`
	HeadSummary         string                     `json:"headSummary"`
	PlainSentence       string                     `json:"plainSentence"`
	Conditions          []RuleConditionExplanation `json:"conditions"`
	MissingDataBehavior string                     `json:"missingDataBehavior"`
	Recursive           bool                       `json:"recursive,omitempty"`
	UsesNegation        bool                       `json:"usesNegation,omitempty"`
	Language            string                     `json:"language"`
}

// ExplainMangleClause parses a single compiled Mangle Horn clause via mangle-go and returns
// a deterministic 1:1 plain-language explanation in "en" (default) or "de".
func ExplainMangleClause(rawClause string, lang string) (*RuleExplanation, error) {
	clean := strings.TrimSpace(rawClause)
	if clean == "" {
		return nil, fmt.Errorf("render: empty Mangle clause")
	}
	if !strings.HasSuffix(clean, ".") {
		clean += "."
	}
	normLang := normalizeExplainLang(lang)

	u, err := parse.Unit(strings.NewReader(clean + "\n"))
	if err != nil {
		return nil, fmt.Errorf("render: parse Mangle clause: %w", err)
	}
	if len(u.Clauses) == 0 {
		return nil, fmt.Errorf("render: no Horn clause found in %q", clean)
	}
	return explainASTClause(u.Clauses[0], clean, normLang), nil
}

// ExplainMangleClauses explains each compiled Mangle clause deterministically.
// Unparseable entries are skipped only if raw is empty; valid clauses preserve exact input order.
func ExplainMangleClauses(clauses []string, lang string) []RuleExplanation {
	normLang := normalizeExplainLang(lang)
	out := make([]RuleExplanation, 0, len(clauses))
	for _, raw := range clauses {
		trimmed := strings.TrimSpace(raw)
		if trimmed == "" {
			continue
		}
		exp, err := ExplainMangleClause(trimmed, normLang)
		if err != nil {
			out = append(out, RuleExplanation{
				RawClause:           trimmed,
				ClauseSHA256:        core.ToHex(core.SHA256([]byte(trimmed))),
				Kind:                "helper",
				PlainSentence:       trimmed,
				MissingDataBehavior: missingDataNote("helper", normLang),
				Language:            normLang,
			})
			continue
		}
		out = append(out, *exp)
	}
	return out
}

func normalizeExplainLang(lang string) string {
	l := strings.ToLower(strings.TrimSpace(lang))
	if strings.HasPrefix(l, "de") {
		return "de"
	}
	return "en"
}

func explainASTClause(cl ast.Clause, canonicalRaw, lang string) *RuleExplanation {
	headPred := cl.Head.Predicate.Symbol
	kind := classifyRuleHead(headPred)
	headPhrase := formatAtomPlain(cl.Head, lang)
	headPrefix := headActionPrefix(kind, lang)
	headSummary := headPrefix + " " + headPhrase

	conds := make([]RuleConditionExplanation, 0, len(cl.Premises)+1)
	recursive := false
	usesNeg := false

	for _, prem := range cl.Premises {
		c, isRec, isNeg := explainPremise(prem, cl.Head.Predicate, lang)
		if isRec {
			recursive = true
		}
		if isNeg {
			usesNeg = true
		}
		conds = append(conds, c)
	}

	if cl.Transform != nil {
		conds = append(conds, explainTransform(cl.Transform, lang))
	}

	sentence := buildPlainSentence(headSummary, conds, lang)
	return &RuleExplanation{
		RawClause:           canonicalRaw,
		ClauseSHA256:        core.ToHex(core.SHA256([]byte(canonicalRaw))),
		Kind:                kind,
		HeadPredicate:       headPred,
		HeadSummary:         headSummary,
		PlainSentence:       sentence,
		Conditions:          conds,
		MissingDataBehavior: missingDataNote(kind, lang),
		Recursive:           recursive,
		UsesNegation:        usesNeg,
		Language:            lang,
	}
}

func classifyRuleHead(pred string) string {
	p := strings.ToLower(strings.TrimSpace(pred))
	switch {
	case p == "forbid" || strings.HasPrefix(p, "forbid_") ||
		p == "deny" || strings.HasPrefix(p, "deny_") ||
		p == "block" || strings.HasPrefix(p, "block_") ||
		p == "prohibit" || strings.HasPrefix(p, "prohibit_") ||
		p == "reject" || strings.HasPrefix(p, "reject_") ||
		p == "revoked" || p == "deontic_violation":
		return "prohibition"
	case p == "permit" || strings.HasPrefix(p, "permit_") ||
		p == "allow" || strings.HasPrefix(p, "allow_") ||
		strings.HasPrefix(p, "can_") ||
		strings.HasPrefix(p, "grant_") ||
		strings.HasPrefix(p, "approve_") ||
		strings.HasPrefix(p, "release_") ||
		strings.HasPrefix(p, "permits_"):
		return "permission"
	default:
		return "helper"
	}
}

func headActionPrefix(kind, lang string) string {
	if lang == "de" {
		switch kind {
		case "prohibition":
			return "STRIKT VERBIETEN:"
		case "permission":
			return "ERLAUBEN:"
		default:
			return "DEFINIEREN:"
		}
	}
	switch kind {
	case "prohibition":
		return "STRICTLY FORBID:"
	case "permission":
		return "ALLOW:"
	default:
		return "DEFINE:"
	}
}

func missingDataNote(kind, lang string) string {
	if lang == "de" {
		if kind == "prohibition" {
			return "L0-Verbot schlägt immer höhere Erlaubnisregeln. Fehlt ein Fakt, greift die Regel nicht (UNPROVABLE, kein Raten)."
		}
		return "Fehlt ein erforderlicher Fakt, greift diese Regel nicht und Nektar liefert UNPROVABLE (kein Raten)."
	}
	if kind == "prohibition" {
		return "Prohibition rules always override higher-tier allow rules. If required facts are missing, Nektar returns UNPROVABLE (never guesses)."
	}
	return "If any required fact is missing, this rule does not fire and Nektar returns UNPROVABLE (never guesses)."
}

func explainPremise(prem ast.Term, headPred ast.PredicateSym, lang string) (RuleConditionExplanation, bool, bool) {
	switch t := prem.(type) {
	case ast.NegAtom:
		inner := formatAtomPlain(t.Atom, lang)
		if lang == "de" {
			return RuleConditionExplanation{
				Kind:    "negation",
				Summary: "NICHT (" + inner + ")",
				Raw:     t.String(),
			}, false, true
		}
		return RuleConditionExplanation{
			Kind:    "negation",
			Summary: "NOT (" + inner + ")",
			Raw:     t.String(),
		}, false, true

	case ast.Eq:
		l := formatBaseTerm(t.Left, lang)
		r := formatBaseTerm(t.Right, lang)
		if lang == "de" {
			return RuleConditionExplanation{
				Kind:    "comparison",
				Summary: fmt.Sprintf("%s ist gleich %s", l, r),
				Raw:     t.String(),
			}, false, false
		}
		return RuleConditionExplanation{
			Kind:    "comparison",
			Summary: fmt.Sprintf("%s equals %s", l, r),
			Raw:     t.String(),
		}, false, false

	case ast.Ineq:
		l := formatBaseTerm(t.Left, lang)
		r := formatBaseTerm(t.Right, lang)
		if lang == "de" {
			return RuleConditionExplanation{
				Kind:    "comparison",
				Summary: fmt.Sprintf("%s ist verschieden von %s", l, r),
				Raw:     t.String(),
			}, false, false
		}
		return RuleConditionExplanation{
			Kind:    "comparison",
			Summary: fmt.Sprintf("%s is different from %s", l, r),
			Raw:     t.String(),
		}, false, false

	case ast.Atom:
		if cmp, ok := formatBuiltinComparison(t, lang); ok {
			return RuleConditionExplanation{
				Kind:    "comparison",
				Summary: cmp,
				Raw:     t.String(),
			}, false, false
		}
		isRec := t.Predicate.Symbol == headPred.Symbol && t.Predicate.Arity == headPred.Arity
		phrase := formatAtomPlain(t, lang)
		if isRec {
			prefix := "recursively "
			if lang == "de" {
				prefix = "rekursiv: "
			}
			return RuleConditionExplanation{
				Kind:    "recursive",
				Summary: prefix + phrase,
				Raw:     t.String(),
			}, true, false
		}
		return RuleConditionExplanation{
			Kind:    "fact",
			Summary: phrase,
			Raw:     t.String(),
		}, false, false

	default:
		return RuleConditionExplanation{
			Kind:    "fact",
			Summary: prem.String(),
			Raw:     prem.String(),
		}, false, false
	}
}

func explainTransform(tr *ast.Transform, lang string) RuleConditionExplanation {
	raw := tr.String()
	if lang == "de" {
		return RuleConditionExplanation{
			Kind:    "aggregation",
			Summary: "Aggregiere/transformiere mit " + raw,
			Raw:     raw,
		}
	}
	return RuleConditionExplanation{
		Kind:    "aggregation",
		Summary: "aggregate/transform via " + raw,
		Raw:     raw,
	}
}

func formatBuiltinComparison(a ast.Atom, lang string) (string, bool) {
	sym := a.Predicate.Symbol
	if len(a.Args) != 2 {
		return "", false
	}
	l := formatBaseTerm(a.Args[0], lang)
	r := formatBaseTerm(a.Args[1], lang)
	switch sym {
	case ":le":
		if lang == "de" {
			return fmt.Sprintf("%s <= %s (höchstens %s)", l, r, r), true
		}
		return fmt.Sprintf("%s <= %s (at most %s)", l, r, r), true
	case ":lt":
		if lang == "de" {
			return fmt.Sprintf("%s < %s (kleiner als %s)", l, r, r), true
		}
		return fmt.Sprintf("%s < %s (less than %s)", l, r, r), true
	case ":ge":
		if lang == "de" {
			return fmt.Sprintf("%s >= %s (mindestens %s)", l, r, r), true
		}
		return fmt.Sprintf("%s >= %s (at least %s)", l, r, r), true
	case ":gt":
		if lang == "de" {
			return fmt.Sprintf("%s > %s (größer als %s)", l, r, r), true
		}
		return fmt.Sprintf("%s > %s (greater than %s)", l, r, r), true
	case ":match_prefix":
		if lang == "de" {
			return fmt.Sprintf("%s beginnt mit %s", l, r), true
		}
		return fmt.Sprintf("%s starts with %s", l, r), true
	case ":match_cons", ":string:contains":
		if lang == "de" {
			return fmt.Sprintf("%s enthält %s", l, r), true
		}
		return fmt.Sprintf("%s contains %s", l, r), true
	}
	return "", false
}

func formatAtomPlain(a ast.Atom, lang string) string {
	pred := a.Predicate.Symbol
	args := make([]string, len(a.Args))
	for i, arg := range a.Args {
		args[i] = formatBaseTerm(arg, lang)
	}

	// Well-known Nektar Law Book & PolicyDAG predicates for ultra-clear everyday prose.
	switch pred {
	case "active_fact", "asserted_fact":
		if len(args) >= 2 {
			key := strings.Trim(args[0], `"`)
			if strings.HasPrefix(key, "tx_limit:") {
				cur := strings.ToUpper(strings.TrimPrefix(key, "tx_limit:"))
				if lang == "de" {
					return fmt.Sprintf("aktives Ausgabenlimit für %s ist %s", cur, args[1])
				}
				return fmt.Sprintf("active spending limit for %s is %s", cur, args[1])
			}
			if lang == "de" {
				return fmt.Sprintf("aktiver Wert %s = %s", args[0], args[1])
			}
			return fmt.Sprintf("active value %s = %s", args[0], args[1])
		}
	case "authorized_scope":
		if len(args) == 2 {
			if lang == "de" {
				return fmt.Sprintf("%s ist berechtigt für %s", args[0], args[1])
			}
			return fmt.Sprintf("%s is authorized for %s", args[0], args[1])
		}
	case "revoked":
		if len(args) == 1 {
			if lang == "de" {
				return fmt.Sprintf("%s ist gesperrt/widerrufen", args[0])
			}
			return fmt.Sprintf("%s is revoked/blocked", args[0])
		}
	case "request_spend":
		if len(args) == 3 {
			if lang == "de" {
				return fmt.Sprintf("%s beantragt Ausgabe von %s in %s", args[0], args[2], args[1])
			}
			return fmt.Sprintf("%s requests spending %s in %s", args[0], args[2], args[1])
		}
	case "request_action":
		if len(args) == 2 {
			if lang == "de" {
				return fmt.Sprintf("%s beantragt Aktion %s", args[0], args[1])
			}
			return fmt.Sprintf("%s requests action %s", args[0], args[1])
		}
	case "tx_limit":
		if len(args) == 2 {
			if lang == "de" {
				return fmt.Sprintf("Limit für %s ist %s", args[0], args[1])
			}
			return fmt.Sprintf("limit for %s is %s", args[0], args[1])
		}
	case "forbid", "permit":
		if len(args) == 3 {
			if lang == "de" {
				return fmt.Sprintf("Akteur %s, Aktion %s auf Ressource %s", args[0], args[1], args[2])
			}
			return fmt.Sprintf("principal %s performing %s on %s", args[0], args[1], args[2])
		}
	case "req_ctx":
		if len(args) == 2 {
			if lang == "de" {
				return fmt.Sprintf("Kontext %s = %s", args[0], args[1])
			}
			return fmt.Sprintf("request context %s = %s", args[0], args[1])
		}
	}

	label := humanizePredicateSymbol(pred)
	if len(args) == 0 {
		return label
	}
	return fmt.Sprintf("%s(%s)", label, strings.Join(args, ", "))
}

func humanizePredicateSymbol(pred string) string {
	s := strings.TrimSpace(pred)
	s = strings.TrimPrefix(s, "forbid_")
	s = strings.TrimPrefix(s, "allow_")
	s = strings.TrimPrefix(s, "permit_")
	s = strings.TrimPrefix(s, "can_")
	return strings.ReplaceAll(s, "_", " ")
}

func formatBaseTerm(bt ast.BaseTerm, lang string) string {
	switch x := bt.(type) {
	case ast.Variable:
		if x.Symbol == "_" {
			if lang == "de" {
				return "beliebig"
			}
			return "any"
		}
		return x.Symbol
	case ast.Constant:
		if x.Type == ast.StringType {
			return fmt.Sprintf("%q", x.Symbol)
		}
		return x.String()
	default:
		return bt.String()
	}
}

func buildPlainSentence(headSummary string, conds []RuleConditionExplanation, lang string) string {
	if len(conds) == 0 {
		if lang == "de" {
			return headSummary + " (gilt immer bedingungslos)."
		}
		return headSummary + " (always applies unconditionally)."
	}
	parts := make([]string, len(conds))
	for i, c := range conds {
		parts[i] = c.Summary
	}
	if lang == "de" {
		return fmt.Sprintf("%s — WENN %s.", headSummary, strings.Join(parts, " UND "))
	}
	return fmt.Sprintf("%s — ONLY WHEN %s.", headSummary, strings.Join(parts, " AND "))
}
