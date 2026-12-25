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

	// Well-known Nektar Rules & PolicyDAG predicates for ultra-clear everyday prose.
	switch pred {
	case "active_fact", "asserted_fact":
		if len(args) >= 2 {
			key := strings.Trim(args[0], `"`)
			if after, ok := strings.CutPrefix(key, "tx_limit:"); ok {
				cur := strings.ToUpper(after)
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
	case "requested_action":
		if len(args) == 3 {
			if lang == "de" {
				return fmt.Sprintf("ein Agent (%s) führt eine Aktion auf %s aus", args[0], args[2])
			}
			return fmt.Sprintf("an agent (%s) attempts an action on %s", args[0], args[2])
		}
	case "forbid", "permit":
		if len(args) == 3 {
			if lang == "de" {
				return fmt.Sprintf("Akteur %s, Aktion %s auf Ressource %s", args[0], args[1], args[2])
			}
			return fmt.Sprintf("principal %s performing %s on %s", args[0], args[1], args[2])
		}
	case "req_ctx", "context_attr":
		if len(args) == 2 {
			if plain, ok := formatContextAttrPlain(args[0], args[1], lang); ok {
				return plain
			}
			if lang == "de" {
				return fmt.Sprintf("Kontext %s = %s", args[0], args[1])
			}
			return fmt.Sprintf("request context %s = %s", args[0], args[1])
		}
	case "forbid_tool", "allow_tool", "req_tool", "tool_request":
		if len(args) == 3 {
			return formatToolAtomPlain(pred, args[0], args[1], args[2], lang)
		}
	case "forbid_verb", "allow_verb", "req_verb", "verb_request":
		if len(args) == 3 {
			return formatVerbAtomPlain(pred, args[0], args[1], args[2], lang)
		}
	case "forbid_door", "can_unlock_door", "door_request_verified", "req_door_unlock":
		if len(args) == 3 {
			return formatDoorAtomPlain(pred, args[0], args[1], args[2], lang)
		}
	case "forbid_memory_op", "req_memory_op":
		if len(args) == 4 {
			return formatMemoryOpPlain(pred, args[0], args[1], args[2], args[3], lang)
		}
	case "forbid_zone_export", "req_zone_export":
		if len(args) == 3 {
			return formatZoneExportPlain(pred, args[0], args[1], args[2], lang)
		}
	case "untrusted_channel":
		if len(args) == 1 {
			if lang == "de" {
				return fmt.Sprintf("%s ist ein nicht vertrauenswürdiger Web-/Chat-/Cron-Kanal", args[0])
			}
			return fmt.Sprintf("%s is an untrusted web/chat/cron channel", args[0])
		}
	case "resource_level":
		if len(args) == 2 {
			z := plainAccessZoneLabel(args[1])
			if lang == "de" {
				return fmt.Sprintf("Zugriffszone von %s ist %s", args[0], z)
			}
			return fmt.Sprintf("Access Zone of %s is %s", args[0], z)
		}
	case "revoked_custom_rule":
		if len(args) == 1 {
			if lang == "de" {
				return fmt.Sprintf("Regel %s wurde widerrufen", args[0])
			}
			return fmt.Sprintf("rule %s has been revoked", args[0])
		}
	}

	label := humanizePredicateSymbol(pred)
	if len(args) == 0 {
		return label
	}
	return fmt.Sprintf("%s(%s)", label, strings.Join(args, ", "))
}

func plainAccessZoneLabel(raw string) string {
	switch strings.Trim(raw, `"`) {
	case "0":
		return "Public"
	case "25":
		return "Working Memory"
	case "80", "100":
		return "Locked Vault"
	default:
		return raw
	}
}

func formatContextAttrPlain(kRaw, vRaw, lang string) (string, bool) {
	k := strings.Trim(kRaw, `"`)
	switch k {
	case "gate_tool_class":
		if lang == "de" {
			return fmt.Sprintf("Werkzeugklasse ist %s", vRaw), true
		}
		return fmt.Sprintf("tool class is %s", vRaw), true
	case "gate_target":
		if lang == "de" {
			return fmt.Sprintf("Ziel ist %s", vRaw), true
		}
		return fmt.Sprintf("target is %s", vRaw), true
	case "ilang_verb":
		if lang == "de" {
			return fmt.Sprintf("Aktionsverb ist %s", vRaw), true
		}
		return fmt.Sprintf("action verb is %s", vRaw), true
	case "door_name":
		if lang == "de" {
			return fmt.Sprintf("Secret Door ist %s", vRaw), true
		}
		return fmt.Sprintf("Secret Door is %s", vRaw), true
	case "memory_op":
		if lang == "de" {
			return fmt.Sprintf("Memory-Aktion ist %s", vRaw), true
		}
		return fmt.Sprintf("Memory operation is %s", vRaw), true
	case "untrusted_channel":
		if strings.Trim(vRaw, `"`) == "true" {
			if lang == "de" {
				return "Aufrufer kommt aus einem nicht vertrauenswürdigen Web-/Chat-/Cron-Kanal", true
			}
			return "caller comes from an untrusted web/chat/cron channel", true
		}
	}
	return "", false
}

func formatToolAtomPlain(pred, actor, toolClass, target, lang string) string {
	isReq := strings.HasPrefix(pred, "req_") || strings.HasSuffix(pred, "_request")
	if lang == "de" {
		if isReq {
			return fmt.Sprintf("%s ruft Werkzeugklasse %s auf Ziel %s auf", actor, toolClass, target)
		}
		return fmt.Sprintf("Werkzeugklasse %s für %s auf Ziel %s", toolClass, actor, target)
	}
	if isReq {
		return fmt.Sprintf("%s invokes tool class %s on target %s", actor, toolClass, target)
	}
	return fmt.Sprintf("tool class %s for %s on target %s", toolClass, actor, target)
}

func formatVerbAtomPlain(pred, actor, verb, target, lang string) string {
	isReq := strings.HasPrefix(pred, "req_") || strings.HasSuffix(pred, "_request")
	if lang == "de" {
		if isReq {
			return fmt.Sprintf("%s führt Aktion %s auf Ziel %s aus", actor, verb, target)
		}
		return fmt.Sprintf("Aktion %s für %s auf Ziel %s", verb, actor, target)
	}
	if isReq {
		return fmt.Sprintf("%s executes %s action on target %s", actor, verb, target)
	}
	return fmt.Sprintf("%s action for %s on target %s", verb, actor, target)
}

func formatDoorAtomPlain(pred, actor, vault, door, lang string) string {
	if pred == "door_request_verified" || pred == "req_door_unlock" {
		if lang == "de" {
			return fmt.Sprintf("%s beantragt Entsperrung von Secret Door %s (Space %s)", actor, door, vault)
		}
		return fmt.Sprintf("%s requests unlocking Secret Door %s (Space %s)", actor, door, vault)
	}
	if lang == "de" {
		return fmt.Sprintf("Entsperrung von Secret Door %s (Space %s) für %s", door, vault, actor)
	}
	return fmt.Sprintf("unlocking Secret Door %s (Space %s) for %s", door, vault, actor)
}

func formatMemoryOpPlain(pred, op, actor, space, target, lang string) string {
	if pred == "req_memory_op" {
		if lang == "de" {
			return fmt.Sprintf("%s beantragt Memory-Aktion %s in Space %s auf %s", actor, op, space, target)
		}
		return fmt.Sprintf("%s requests Memory %s in Space %s on %s", actor, op, space, target)
	}
	if lang == "de" {
		return fmt.Sprintf("Memory-Aktion %s durch %s in Space %s auf %s", op, actor, space, target)
	}
	return fmt.Sprintf("Memory %s by %s in Space %s on %s", op, actor, space, target)
}

func formatZoneExportPlain(pred, actor, space, tier, lang string) string {
	z := plainAccessZoneLabel(tier)
	if pred == "req_zone_export" {
		if lang == "de" {
			return fmt.Sprintf("%s beantragt Export aus Space %s mit Zugriffszone %s", actor, space, z)
		}
		return fmt.Sprintf("%s requests export from Space %s at Access Zone %s", actor, space, z)
	}
	if lang == "de" {
		return fmt.Sprintf("Export aus Space %s durch %s mit Zugriffszone %s", space, actor, z)
	}
	return fmt.Sprintf("export from Space %s by %s at Access Zone %s", space, actor, z)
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
