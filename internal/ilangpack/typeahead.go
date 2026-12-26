package ilangpack

import (
	"strings"

	"github.com/kryptokrates/nektar/internal/render"
)

// TypeaheadRuleCard holds the live-forming rule preview card, compiled Mangle, and readiness gate.
type TypeaheadRuleCard struct {
	Title          string                   `json:"title"`
	TemplateKind   string                   `json:"templateKind"`
	PackID         string                   `json:"packId,omitempty"`
	Agent          string                   `json:"agent,omitempty"`
	Scope          string                   `json:"scope"` // "system" | "space"
	Space          string                   `json:"space"`
	Zone           string                   `json:"zone"` // "public" | "context"
	Spec           *UniversalRuleSpec       `json:"spec,omitempty"`
	UsesRuleIDs    []string                 `json:"usesRuleIds,omitempty"`
	Conditions     []TypeaheadConditionHop  `json:"conditions,omitempty"`
	Targets        []TypeaheadTargetSlot    `json:"targets,omitempty"`
	LimitAmount    string                   `json:"limitAmount,omitempty"`
	Currency       string                   `json:"currency,omitempty"`
	ILangSource    string                   `json:"ilangSource"`
	PolicyRules    []string                 `json:"policyRules,omitempty"`
	LawRules       []string                 `json:"lawRules,omitempty"`
	ExplainedRules []render.RuleExplanation `json:"explainedRules,omitempty"`
	SelfTests      []TypeaheadDryRunCheck   `json:"selfTests,omitempty"`
	ReadyToSave    bool                     `json:"readyToSave"`
	BlockingReason string                   `json:"blockingReason,omitempty"`
}

// TypeaheadResult is the authoring response (`abstained` | `card` | `fallback_ilang`).
type TypeaheadResult struct {
	OK                bool                      `json:"ok"`
	Status            string                    `json:"status"` // "abstained" | "card" | "fallback_ilang"
	Backend           string                    `json:"backend"`
	RouterSkipped     bool                      `json:"routerSkipped,omitempty"`
	AbstainReason     string                    `json:"abstainReason,omitempty"`
	FixHint           string                    `json:"fixHint,omitempty"`
	TemplateKind      string                    `json:"templateKind,omitempty"`
	TemplateLabel     string                    `json:"templateLabel,omitempty"`
	Confidence        float64                   `json:"confidence,omitempty"`
	Card              *TypeaheadRuleCard        `json:"card,omitempty"`
	PendingConditions []TypeaheadConditionHop   `json:"pendingConditions,omitempty"`
	FallbackHints     []string                  `json:"fallbackHints,omitempty"`
	Highlights        []TypeaheadHighlightSpan  `json:"highlights,omitempty"`
	Suggestions       []TypeaheadSuggestionChip `json:"suggestions,omitempty"`
	NeedsUpgrade      bool                      `json:"needsUpgrade,omitempty"`
	Trace             []TypeaheadTraceStep      `json:"trace"`
	TotalElapsedMS    float64                   `json:"totalElapsedMs"`
}

// EvaluateRuleTypeahead compiles either:
//  1. An explicit UniversalRuleSpec from the guided When/And/Then UI pill builder (zero AI),
//  2. An unambiguous exact one-liner via TryFastPathRuleSpec (<1 ms local), or
//  3. Abstains cleanly with NeedsUpgrade=true so authornlp (strict JSON-Schema extraction) runs.
func EvaluateRuleTypeahead(req TypeaheadRequest) TypeaheadResult {
	defaultSpace := strings.TrimSpace(req.Space)
	if defaultSpace == "" {
		defaultSpace = "personal"
	}
	lang := strings.TrimSpace(req.Lang)
	if lang == "" {
		lang = "en"
	}

	// 1. Direct structured spec from guided UI pill builder or override.
	spec := req.Spec
	if req.Overrides != nil && req.Overrides.Spec != nil {
		spec = req.Overrides.Spec
	}
	if spec != nil {
		if req.Overrides != nil && strings.TrimSpace(req.Overrides.Zone) != "" {
			cp := *spec
			cp.Zone = UniversalRuleZoneName(req.Overrides.Zone)
			spec = &cp
		}
		return compileSpecToResult(req.Input, *spec, "UniversalSchema (guided)", defaultSpace, lang)
	}

	raw := strings.TrimSpace(req.Input)
	if raw == "" {
		return TypeaheadResult{
			OK: true, Status: "abstained", Backend: "UniversalSchema (local)",
			AbstainReason: "empty input",
			Trace:         []TypeaheadTraceStep{{ID: "gate:empty", Kind: "gate", Question: "Input present?", Answer: "no", Score: 0}},
		}
	}
	if strings.HasSuffix(raw, "?") {
		return TypeaheadResult{
			OK: true, Status: "abstained", Backend: "UniversalSchema (local)",
			AbstainReason: "questions are not rules",
			Trace:         []TypeaheadTraceStep{{ID: "gate:question", Kind: "gate", Question: "Is this a rule?", Answer: "no (question)", Score: 0}},
		}
	}

	// 2. Slim exact fast-path for trivial single-clause blocks (no guessing on conditions/time).
	if fp, ok := TryFastPathRuleSpec(raw, defaultSpace); ok {
		return compileSpecToResult(raw, fp, "UniversalSchema (fast-path)", defaultSpace, lang)
	}

	// 3. Expressive prose goes to a connected AI session (Claude/Codex/Gemini/Hermes via MCP) or guided builder.
	return TypeaheadResult{
		OK: true, Status: "abstained", Backend: "UniversalSchema (local)",
		AbstainReason: "draft via your connected AI session (Claude, Codex, Gemini, or Hermes MCP) or use the guided When/And/Then builder",
		NeedsUpgrade:  true,
		FallbackHints: []string{
			"Add conditions using the When / And / Then pills (e.g. agent age >= 600s -> deny all agent tools)",
			"Or click Draft with your connected session (Claude, Codex, Gemini) or call MCP rules(action=\"draft_rule\", spec=...)",
		},
		Trace: []TypeaheadTraceStep{{
			ID: "gate:needs_schema_ai", Kind: "gate",
			Question: "Matched unambiguous fast-path?", Answer: "no — route to connected AI session or guided builder", Score: 0.4,
		}},
	}
}

// CompileUniversalSpecToResult exposes deterministic compilation of a validated AI/UI spec into TypeaheadResult.
func CompileUniversalSpecToResult(raw string, spec UniversalRuleSpec, backend, defaultSpace, lang string) TypeaheadResult {
	return compileSpecToResult(raw, spec, backend, defaultSpace, lang)
}

func compileSpecToResult(raw string, spec UniversalRuleSpec, backend, defaultSpace, lang string) TypeaheadResult {
	norm, fixHint, err := ValidateUniversalRuleSpec(spec)
	if err != nil {
		return TypeaheadResult{
			OK: true, Status: "abstained", Backend: backend,
			AbstainReason: err.Error(), FixHint: fixHint,
			Trace: []TypeaheadTraceStep{{ID: "validate:schema", Kind: "compile", Question: "Schema valid?", Answer: "no: " + err.Error(), Score: 0}},
		}
	}
	if !norm.IsRule {
		return TypeaheadResult{
			OK: true, Status: "abstained", Backend: backend,
			AbstainReason: "input does not express an enforceable rule",
			Trace:         []TypeaheadTraceStep{{ID: "gate:is_rule", Kind: "gate", Question: "Is this a rule?", Answer: "no", Score: 0}},
		}
	}
	card, cHint, cErr := CompileUniversalRule(norm, CompileSpecOptions{
		DefaultSpace: defaultSpace, Lang: lang, Backend: backend, Prose: raw,
	})
	if cErr != nil || card == nil {
		msg := "failed to compile rule"
		if cErr != nil {
			msg = cErr.Error()
		}
		return TypeaheadResult{
			OK: true, Status: "abstained", Backend: backend,
			AbstainReason: msg, FixHint: cHint,
			Trace: []TypeaheadTraceStep{{ID: "compile:mangle", Kind: "compile", Question: "Compiles in mangle-go?", Answer: "no: " + msg, Score: 0}},
		}
	}
	card.Spec = &norm
	return TypeaheadResult{
		OK: true, Status: "card", Backend: backend,
		TemplateKind: norm.ActionScope, TemplateLabel: card.Title,
		Confidence: 1.0, Card: card,
		Trace: []TypeaheadTraceStep{
			{ID: "validate:schema", Kind: "route", Question: "Matches UniversalRuleSpec?", Answer: "yes (" + norm.ActionScope + ")", Score: 1.0},
			{ID: "compile:mangle", Kind: "compile", Question: "Compiles in mangle-go?", Answer: "valid", Score: 1.0},
		},
	}
}
