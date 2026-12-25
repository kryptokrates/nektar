package ilangpack

import (
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/kryptokrates/nektar/internal/shellcanon"
)

// RuleIntentTargetIR represents one normalized capability target with optional exclusions.
type RuleIntentTargetIR struct {
	Kind       string   `json:"kind,omitempty"`
	Target     string   `json:"target"`
	Exclusions []string `json:"exclusions,omitempty"`
}

// RuleIntentCondIR represents a structured condition hop (approval gate, state, branch/env, prior action, or @subrule).
type RuleIntentCondIR struct {
	Kind      string `json:"kind"` // "quorum_signed" | "no_funds" | "untrusted_channel" | "mode_unattended" | "branch_env" | "prior_action" | "subrule"
	Connector string `json:"connector,omitempty"`
	Verb      string `json:"verb,omitempty"`
	Target    string `json:"target"`
	AttrKey   string `json:"attrKey,omitempty"`
	AttrVal   string `json:"attrVal,omitempty"`
	Span      string `json:"span,omitempty"`
}

// RuleIntentSpansIR stores exact substring hints extracted by a translator for 4-color UI underlining.
type RuleIntentSpansIR struct {
	Who   string   `json:"who,omitempty"`
	Cond  []string `json:"cond,omitempty"`
	What  []string `json:"what,omitempty"`
	Where string   `json:"where,omitempty"`
}

// RuleIntentIR is the canonical schema-validated intermediate representation shared between
// the deterministic Layer-1 Go chart grammar and optional Layer-5 AI translators.
type RuleIntentIR struct {
	IsRule      bool                 `json:"isRule"`
	ActionKind  string               `json:"actionKind"`
	Agent       string               `json:"agent,omitempty"`
	Scope       string               `json:"scope,omitempty"`
	Space       string               `json:"space,omitempty"`
	Targets     []RuleIntentTargetIR `json:"targets,omitempty"`
	Conditions  []RuleIntentCondIR   `json:"conditions,omitempty"`
	LimitAmount string               `json:"limitAmount,omitempty"`
	Currency    string               `json:"currency,omitempty"`
	Confidence  float64              `json:"confidence,omitempty"`
	RoleSpans   RuleIntentSpansIR    `json:"roleSpans,omitempty"`
}

// TypeaheadSuggestionChip provides a lightweight guided click-completion hint when Tier 0 needs refinement.
type TypeaheadSuggestionChip struct {
	Label      string `json:"label"`
	AppendText string `json:"appendText"`
	Role       string `json:"role,omitempty"` // "who" | "cond" | "what" | "where"
}

const ruleIntentIRSchemaJSON = `{
  "type": "object",
  "additionalProperties": false,
  "required": ["isRule", "actionKind", "agent", "scope", "space", "targets", "conditions", "limitAmount", "currency", "roleSpans"],
  "properties": {
    "isRule": { "type": "boolean" },
    "actionKind": {
      "type": "string",
      "enum": ["", "forbid_read", "forbid_write", "forbid_delete", "forbid_cmd", "forbid_network", "forbid_mcp", "forbid_door", "forbid_untrusted_memory", "spend_limit"]
    },
    "agent": { "type": "string" },
    "scope": { "type": "string", "enum": ["", "system", "space"] },
    "space": { "type": "string" },
    "targets": {
      "type": "array",
      "items": {
        "type": "object",
        "additionalProperties": false,
        "required": ["kind", "target", "exclusions"],
        "properties": {
          "kind": { "type": "string", "enum": ["", "forbid_read", "forbid_write", "forbid_delete", "forbid_cmd", "forbid_network", "forbid_mcp", "forbid_door", "forbid_untrusted_memory", "spend_limit"] },
          "target": { "type": "string" },
          "exclusions": { "type": "array", "items": { "type": "string" } }
        }
      }
    },
    "conditions": {
      "type": "array",
      "items": {
        "type": "object",
        "additionalProperties": false,
        "required": ["kind", "connector", "target", "span"],
        "properties": {
          "kind": { "type": "string", "enum": ["quorum_signed", "no_funds", "untrusted_channel", "mode_unattended", "branch_env", "prior_action", "subrule"] },
          "connector": { "type": "string" },
          "target": { "type": "string" },
          "span": { "type": "string" }
        }
      }
    },
    "limitAmount": { "type": "string" },
    "currency": { "type": "string" },
    "roleSpans": {
      "type": "object",
      "additionalProperties": false,
      "required": ["who", "cond", "what", "where"],
      "properties": {
        "who": { "type": "string" },
        "cond": { "type": "array", "items": { "type": "string" } },
        "what": { "type": "array", "items": { "type": "string" } },
        "where": { "type": "string" }
      }
    }
  }
}`

// RuleIntentIRJSONSchemaBytes returns the strict JSON Schema enforced on external/local AI translators.
func RuleIntentIRJSONSchemaBytes() []byte {
	return []byte(ruleIntentIRSchemaJSON)
}

var wildcardAgentPhrases = map[string]bool{
	"all": true, "all agents": true, "all bots": true, "any": true, "any agent": true,
	"any bot": true, "any bots": true, "anyone": true, "anybody": true, "every agent": true,
	"every bot": true, "everyone": true, "everybody": true, "bots": true, "agents": true,
	"ai": true, "ai agent": true, "ai agents": true, "llm": true, "no bot": true, "no agent": true,
}

func stripMangleMetaChars(s string) string {
	return strings.TrimSpace(strings.NewReplacer("|", " ", "{", " ", "}", " ", "\r", " ", "\n", " ", `"`, "").Replace(s))
}

func normalizeAgentFromIR(rawAgent string) string {
	clean := strings.ToLower(stripMangleMetaChars(rawAgent))
	if clean == "" || wildcardAgentPhrases[clean] {
		return ""
	}
	return NormalizeAgentName(clean)
}

func normalizeIRTargetPhrase(rawTarget, defaultKind string) (kind string, target string) {
	t := trimTargetNoise(stripMangleMetaChars(rawTarget))
	low := strings.ToLower(t)
	for _, pfx := range []string{"my ", "our ", "any ", "all ", "the ", "a ", "an "} {
		if after, ok := strings.CutPrefix(low, pfx); ok && len(after) > 1 {
			t = strings.TrimSpace(t[len(pfx):])
			low = strings.ToLower(t)
		}
	}
	for _, container := range []string{" files", " folders", " directory", " directories"} {
		if strings.HasSuffix(low, container) && len(t) > len(container)+1 {
			t = strings.TrimSpace(t[:len(t)-len(container)])
			low = strings.ToLower(t)
		}
	}
	if low == "" {
		return "", ""
	}
	switch low {
	case "secrets", "secret", "passwords", "password", "api keys", "api key", "credentials", "tokens":
		return "forbid_door", "ALL_SECRETS"
	case "ssh keys", "ssh key":
		return "forbid_read", ".ssh/"
	case "env", "dotenv", "environment variables":
		return "forbid_read", ".env"
	}
	k := nonEmptyOr(defaultKind, "forbid_read")
	if k != "forbid_door" && !looksLikeFileOrPathToken(t) && !isUpperDoorIdentLex(t) && !strings.ContainsAny(t, "./\\:") {
		t = strings.ToLower(t)
	}
	return k, canonicalizeExtractedTarget(k, t)
}

// ValidateAndNormalizeRuleIntentIR sanitizes an AI or programmatic RuleIntentIR into safe deterministic bounds.
func ValidateAndNormalizeRuleIntentIR(rawInput string, ir RuleIntentIR) (RuleIntentIR, error) {
	if !ir.IsRule {
		return RuleIntentIR{IsRule: false}, nil
	}
	if _, ok := templateMetaByID(ir.ActionKind); !ok {
		return RuleIntentIR{}, fmt.Errorf("invalid actionKind %q", ir.ActionKind)
	}
	out := RuleIntentIR{
		IsRule:      true,
		ActionKind:  ir.ActionKind,
		Agent:       normalizeAgentFromIR(ir.Agent),
		LimitAmount: stripMangleMetaChars(ir.LimitAmount),
		Currency:    strings.ToLower(stripMangleMetaChars(ir.Currency)),
		Confidence:  ir.Confidence,
		RoleSpans:   ir.RoleSpans,
	}
	lowSp := strings.ToLower(stripMangleMetaChars(ir.Space))
	if lowSp == "" || lowSp == "all" || lowSp == "all spaces" || lowSp == "global" || lowSp == "system" || lowSp == "safety" {
		out.Scope = "system"
		out.Space = "personal"
	} else {
		out.Scope = "space"
		out.Space = slugifyAlphaNumLower(lowSp)
	}

	seenTargets := make(map[string]bool)
	for _, tgt := range ir.Targets {
		effKind := tgt.Kind
		if _, ok := templateMetaByID(effKind); !ok {
			effKind = out.ActionKind
		}
		nk, nt := normalizeIRTargetPhrase(tgt.Target, effKind)
		if nt == "" {
			continue
		}
		dedupeKey := nk + "\x00" + strings.ToLower(nt)
		if seenTargets[dedupeKey] {
			continue
		}
		seenTargets[dedupeKey] = true
		var excls []string
		for _, ex := range tgt.Exclusions {
			_, nex := normalizeIRTargetPhrase(ex, nk)
			if nex != "" && !isWildcardCapabilityTarget(nex) && !slices.Contains(excls, nex) {
				excls = append(excls, nex)
			}
		}
		out.Targets = append(out.Targets, RuleIntentTargetIR{Kind: nk, Target: nt, Exclusions: excls})
	}
	if len(out.Targets) == 0 && out.ActionKind != "spend_limit" {
		if fallback := extractPrimaryTargetLex(rawInput, out.ActionKind); fallback != "" {
			out.Targets = []RuleIntentTargetIR{{Kind: out.ActionKind, Target: fallback}}
		}
	}
	for _, c := range ir.Conditions {
		nc := normalizeConditionFromIR(len(out.Conditions)+1, c)
		if nc.Target != "" {
			out.Conditions = append(out.Conditions, nc)
		}
	}
	if out.ActionKind != "spend_limit" && len(out.Targets) == 0 {
		return RuleIntentIR{}, errors.New("rule intent missing concrete target")
	}
	return out, nil
}

func normalizeConditionFromIR(step int, c RuleIntentCondIR) RuleIntentCondIR {
	cleanTgt := stripMangleMetaChars(c.Target)
	conn := nonEmptyOr(stripMangleMetaChars(c.Connector), "When")
	span := stripMangleMetaChars(c.Span)
	switch strings.ToLower(strings.TrimSpace(c.Kind)) {
	case "quorum_signed", "approval", "require_approval":
		return RuleIntentCondIR{
			Kind: "quorum_signed", Connector: "Without", Verb: "Without",
			Target: "approval", AttrKey: "quorum_signed", AttrVal: "false", Span: span,
		}
	case "no_funds":
		return RuleIntentCondIR{
			Kind: "no_funds", Connector: conn, Verb: conn,
			Target: "no funds", AttrKey: fmt.Sprintf("chain_hop_%d", step), AttrVal: "no_funds", Span: span,
		}
	case "untrusted_channel":
		tgt := "untrusted web"
		if strings.Contains(strings.ToLower(cleanTgt), "chat") {
			tgt = "untrusted chat"
		}
		return RuleIntentCondIR{
			Kind: "untrusted_channel", Connector: conn, Verb: "When on",
			Target: tgt, AttrKey: "untrusted_channel", AttrVal: "true", Span: span,
		}
	case "mode_unattended":
		return RuleIntentCondIR{
			Kind: "mode_unattended", Connector: conn, Verb: conn,
			Target: "unattended run", AttrKey: fmt.Sprintf("chain_hop_%d", step), AttrVal: "mode_unattended", Span: span,
		}
	case "branch_env":
		tgt := nonEmptyOr(cleanTgt, "main branch")
		return RuleIntentCondIR{
			Kind: "branch_env", Connector: "On", Verb: "On",
			Target: tgt, AttrKey: fmt.Sprintf("chain_hop_%d", step), AttrVal: sanitizeHopVal(tgt), Span: span,
		}
	case "subrule":
		if cleanTgt == "" {
			return RuleIntentCondIR{}
		}
		return RuleIntentCondIR{
			Kind: "subrule", Connector: conn, Verb: "If rule",
			Target: cleanTgt, AttrKey: fmt.Sprintf("subrule_%d", step), AttrVal: slugifyAlphaNumLower(cleanTgt), Span: span,
		}
	default:
		if cleanTgt == "" {
			return RuleIntentCondIR{}
		}
		return RuleIntentCondIR{
			Kind: "prior_action", Connector: conn, Verb: connVerbLabel(conn, "action"),
			Target: cleanTgt, AttrKey: fmt.Sprintf("chain_hop_%d", step), AttrVal: sanitizeHopVal(cleanTgt), Span: span,
		}
	}
}

// CompileRuleIntentIR compiles a validated RuleIntentIR deterministically into Mangle rules,
// PolicyDAG dry-run self-tests, and verified token highlights.
func CompileRuleIntentIR(rawInput string, rawIR RuleIntentIR, backend string, req TypeaheadRequest) (TypeaheadResult, error) {
	ir, err := ValidateAndNormalizeRuleIntentIR(rawInput, rawIR)
	if err != nil {
		return TypeaheadResult{}, err
	}
	defaultSpace := nonEmptyOr(req.Space, "personal")
	if !ir.IsRule {
		return TypeaheadResult{
			OK: true, Status: "abstained", Backend: nonEmptyOr(backend, "Local AI"),
			AbstainReason: "No enforceable rule detected", Confidence: 0.15,
			Suggestions: ComputeGuidedSuggestionChips(rawInput, TypeaheadResult{Status: "abstained"}, defaultSpace),
		}, nil
	}
	meta, _ := templateMetaByID(ir.ActionKind)
	space := defaultSpace
	if ir.Scope == "space" && ir.Space != "" {
		space = ir.Space
	}
	conds := make([]TypeaheadConditionHop, 0, len(ir.Conditions))
	for i, c := range ir.Conditions {
		hop := TypeaheadConditionHop{
			Step: i + 1, Connector: c.Connector, Verb: c.Verb, Target: c.Target,
			AttrKey: c.AttrKey, AttrVal: c.AttrVal, RawSpan: c.Span, Enabled: true,
		}
		if c.Kind == "subrule" {
			if sub := resolveSubRuleRef(c.Target, req.AvailableRules); sub != nil {
				hop.SubRuleID, hop.SubRuleTitle = sub.ID, sub.Title
				hop.AttrVal = slugifyAlphaNumLower(sub.ID)
			}
		} else {
			hop = attachMatchingSubRule(hop, req.AvailableRules)
		}
		conds = append(conds, hop)
	}

	var slots []TypeaheadTargetSlot
	for idx, t := range ir.Targets {
		sMeta, ok := templateMetaByID(t.Kind)
		if !ok {
			sMeta = meta
		}
		slots = append(slots, attachTargetSubRule(TypeaheadTargetSlot{
			Kind: sMeta.id, Label: sMeta.label, Target: t.Target, Exclusions: t.Exclusions,
			Optional: idx > 0, Enabled: true, AntiBypass: shellcanon.AntiBypassProofs(sMeta.id, t.Target),
		}, req.AvailableRules))
	}

	card := &TypeaheadRuleCard{
		Title: meta.label, TemplateKind: meta.id, Agent: ir.Agent,
		Scope: ir.Scope, Space: space, Zone: "public",
		Conditions: conds, Targets: slots,
		LimitAmount: ir.LimitAmount, Currency: ir.Currency,
		UsesRuleIDs: collectUsedSubRuleIDs(conds, slots),
	}
	trace := []TypeaheadTraceStep{
		{ID: "gate:needs_rule", Kind: "gate", Question: "Does input express an enforceable rule intent?", Answer: "yes", Score: 0.94},
		{ID: "route:template", Kind: "route", Question: "Which rule template matches?", Answer: meta.id, Score: 0.94},
	}
	if meta.id == "spend_limit" {
		populateSpendCard(rawInput, card, req, &trace)
	} else {
		compileCardAndSelfTest(card, req.Overrides, req.Lang, &trace)
	}
	hl := computeHighlightsFromIntentIR(rawInput, ir, card, req.AvailableAgents)
	out := TypeaheadResult{
		OK: true, Status: "card", Backend: nonEmptyOr(backend, "Local AI"),
		TemplateKind: meta.id, TemplateLabel: meta.label, Confidence: 0.94,
		Card: card, Highlights: hl, Trace: trace,
	}
	out.Suggestions = ComputeGuidedSuggestionChips(rawInput, out, defaultSpace)
	return out, nil
}

func computeHighlightsFromIntentIR(rawInput string, ir RuleIntentIR, card *TypeaheadRuleCard, extraAgents []string) []TypeaheadHighlightSpan {
	base := computeTypeaheadHighlightsWithChain(rawInput, card, card.Conditions, len(card.Conditions) > 0, extraAgents)
	hc := highlightCollector{rawInput: rawInput, lowInput: strings.ToLower(rawInput), cand: base}
	if ir.RoleSpans.Who != "" {
		hc.addLiteralCI(ir.RoleSpans.Who, "who")
	}
	if ir.RoleSpans.Where != "" {
		hc.addLiteralCI(ir.RoleSpans.Where, "where")
	}
	for _, c := range ir.RoleSpans.Cond {
		hc.addLiteralCI(c, "cond")
	}
	for _, w := range ir.RoleSpans.What {
		hc.addLiteralCI(w, "what")
	}
	return selectNonOverlappingHighlights(hc.cand)
}

// ComputeGuidedSuggestionChips offers concise completion pills when Tier 0 abstains or lacks conditions.
func ComputeGuidedSuggestionChips(rawInput string, res TypeaheadResult, defaultSpace string) []TypeaheadSuggestionChip {
	low := strings.ToLower(strings.TrimSpace(rawInput))
	if isQuestionInputLex(rawInput) {
		return nil
	}
	var chips []TypeaheadSuggestionChip
	if res.Status != "card" || res.Card == nil || !res.Card.ReadyToSave {
		if low == "" {
			return nil
		}
		if !hasAnyCapabilityOrConceptLex(rawInput) {
			chips = append(chips,
				TypeaheadSuggestionChip{Label: "+ Block reading .env", AppendText: " block reading .env", Role: "what"},
				TypeaheadSuggestionChip{Label: "+ Block rm -rf", AppendText: " block running rm -rf", Role: "what"},
			)
		}
		if !isApprovalGateClauseLex(rawInput) {
			chips = append(chips, TypeaheadSuggestionChip{Label: "+ I must approve", AppendText: ", i must give the approval", Role: "cond"})
		}
		if len(chips) > 3 {
			return chips[:3]
		}
		return chips
	}
	if len(res.Card.Conditions) == 0 {
		chips = append(chips,
			TypeaheadSuggestionChip{Label: "+ Require my approval", AppendText: " unless i approve", Role: "cond"},
			TypeaheadSuggestionChip{Label: "+ On main branch", AppendText: " on main branch", Role: "cond"},
		)
	}
	if res.Card.Scope == "system" && len(chips) < 3 {
		sp := nonEmptyOr(defaultSpace, "personal")
		chips = append(chips, TypeaheadSuggestionChip{Label: "+ Only in " + sp, AppendText: " in " + sp, Role: "where"})
	}
	return chips
}
