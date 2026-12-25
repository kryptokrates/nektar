package ilangpack

import (
	"fmt"
	"slices"
	"strings"

	"github.com/kryptokrates/nektar/internal/render"
	"github.com/kryptokrates/nektar/internal/shellcanon"
)

const (
	// DefaultTypeaheadGateThreshold is the minimum confidence needed to mount a rule card.
	DefaultTypeaheadGateThreshold = 0.50
	// DefaultTypeaheadTemplateThreshold is the minimum confidence to lock a built-in template.
	DefaultTypeaheadTemplateThreshold = 0.65
)

// TypeaheadRequest describes one live typing snapshot for plain-English rule composition.
type TypeaheadRequest struct {
	Input           string                `json:"input"`
	Space           string                `json:"space,omitempty"`
	LockedTemplate  string                `json:"lockedTemplate,omitempty"`
	AvailableAgents []string              `json:"availableAgents,omitempty"`
	AvailableRules  []SubRuleCandidate    `json:"availableRules,omitempty"`
	Lang            string                `json:"lang,omitempty"`
	Overrides       *TypeaheadOverrides   `json:"overrides,omitempty"`
	ExternalScores  *TypeaheadModelScores `json:"externalScores,omitempty"`
	ExternalIR      *RuleIntentIR         `json:"externalIr,omitempty"`
	PreferLocalAI   bool                  `json:"preferLocalAi,omitempty"`
	InvokeAgent     string                `json:"invokeAgent,omitempty"`
	Threshold       float64               `json:"threshold,omitempty"`
}

// TypeaheadOverrides lets the live card UI toggle gated optional slots without re-typing prose.
type TypeaheadOverrides struct {
	TemplateKind string                  `json:"templateKind,omitempty"`
	Agent        *string                 `json:"agent,omitempty"`
	Scope        string                  `json:"scope,omitempty"` // "system" | "space"
	Space        string                  `json:"space,omitempty"`
	Conditions   []TypeaheadConditionHop `json:"conditions,omitempty"`
	Targets      []TypeaheadTargetSlot   `json:"targets,omitempty"`
	LimitAmount  string                  `json:"limitAmount,omitempty"`
	Currency     string                  `json:"currency,omitempty"`
	ILangSource  string                  `json:"ilangSource,omitempty"`
}

// TypeaheadModelScores carries calibrated DecisionBatch predictions from Jev, OpenJev, or Gemini Decisions.
type TypeaheadModelScores struct {
	Backend        string                  `json:"backend"`
	NeedsRule      *float64                `json:"needsRule,omitempty"`
	TemplateScores map[string]float64      `json:"templateScores,omitempty"`
	Agent          string                  `json:"agent,omitempty"`
	Space          string                  `json:"space,omitempty"`
	Conditions     []TypeaheadConditionHop `json:"conditions,omitempty"`
	Targets        []TypeaheadTargetSlot   `json:"targets,omitempty"`
}

// TypeaheadTargetSlot represents one bound target capability (primary or gated optional compound rule).
type TypeaheadTargetSlot struct {
	Kind         string   `json:"kind"`
	Label        string   `json:"label"`
	Target       string   `json:"target"`
	Exclusions   []string `json:"exclusions,omitempty"`
	Optional     bool     `json:"optional,omitempty"`
	Enabled      bool     `json:"enabled"`
	SubRuleID    string   `json:"subRuleId,omitempty"`
	SubRuleTitle string   `json:"subRuleTitle,omitempty"`
	AntiBypass   []string `json:"antiBypass,omitempty"`
}

// TypeaheadDryRunCheck records a deterministic PolicyDAG / pack self-test preview before Save.
type TypeaheadDryRunCheck struct {
	Label   string `json:"label"`
	Action  string `json:"action"`
	Verdict string `json:"verdict"` // "BLOCKED" | "ALLOWED" | "UNPROVABLE"
	Reason  string `json:"reason,omitempty"`
}

// TypeaheadRuleCard holds the live-forming rule card state, compiled Mangle, and readiness gate.
type TypeaheadRuleCard struct {
	Title          string                   `json:"title"`
	TemplateKind   string                   `json:"templateKind"`
	PackID         string                   `json:"packId,omitempty"`
	Agent          string                   `json:"agent,omitempty"`
	Scope          string                   `json:"scope"` // "system" | "space"
	Space          string                   `json:"space"`
	Zone           string                   `json:"zone"` // "public" | "context"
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

// TypeaheadTraceStep is one auditable step in the deterministic Typeahead pipeline.
type TypeaheadTraceStep struct {
	ID         string  `json:"id"`
	Kind       string  `json:"kind"` // "gate" | "route" | "bind" | "gated_part" | "compile"
	Question   string  `json:"question"`
	Answer     string  `json:"answer"`
	Score      float64 `json:"score"`
	SourceSpan string  `json:"sourceSpan,omitempty"`
	ElapsedMS  float64 `json:"elapsedMs"`
}

// TypeaheadHighlightSpan marks a rune offset range [Start, End) in raw Input
// triggered by semantic role ("who" | "cond" | "what" | "where") for inline color underlining.
type TypeaheadHighlightSpan struct {
	Start int    `json:"start"`
	End   int    `json:"end"`
	Role  string `json:"role"` // "who" | "cond" | "what" | "where"
	Text  string `json:"text"`
}

// TypeaheadResult is the complete live Typeahead response (`abstained` | `card` | `fallback_ilang`).
type TypeaheadResult struct {
	OK                bool                     `json:"ok"`
	Status            string                   `json:"status"` // "abstained" | "card" | "fallback_ilang"
	Backend           string                   `json:"backend"`
	RouterSkipped     bool                     `json:"routerSkipped,omitempty"`
	AbstainReason     string                   `json:"abstainReason,omitempty"`
	TemplateKind      string                   `json:"templateKind,omitempty"`
	TemplateLabel     string                   `json:"templateLabel,omitempty"`
	Confidence        float64                  `json:"confidence,omitempty"`
	Card              *TypeaheadRuleCard       `json:"card,omitempty"`
	PendingConditions []TypeaheadConditionHop  `json:"pendingConditions,omitempty"`
	FallbackHints     []string                  `json:"fallbackHints,omitempty"`
	Highlights        []TypeaheadHighlightSpan  `json:"highlights,omitempty"`
	Suggestions       []TypeaheadSuggestionChip `json:"suggestions,omitempty"`
	NeedsUpgrade      bool                      `json:"needsUpgrade,omitempty"`
	Trace             []TypeaheadTraceStep      `json:"trace"`
	TotalElapsedMS    float64                   `json:"totalElapsedMs"`
}

type ruleTemplateMeta struct {
	id         string
	label      string
	tool       string
	verb       string
	sampleSafe string
}

var typeaheadTemplateCatalog = []ruleTemplateMeta{
	{id: "forbid_cmd", label: "Block shell command", tool: "shell", sampleSafe: "git status"},
	{id: "forbid_write", label: "Protect file or folder from edits", tool: "file_write", sampleSafe: "notes/scratch.md"},
	{id: "forbid_read", label: "Block reading sensitive files", tool: "file_read", sampleSafe: "README.md"},
	{id: "forbid_delete", label: "Block deleting files or folders", verb: "DEL", tool: "delete", sampleSafe: "notes/tmp.md"},
	{id: "forbid_network", label: "Block website or domain", tool: "network", sampleSafe: "https://docs.example.org"},
	{id: "forbid_mcp", label: "Block external AI tool (MCP)", tool: "mcp", sampleSafe: "nektar.recall"},
	{id: "forbid_door", label: "Lock a Secret Door key", tool: "door", sampleSafe: "PUBLIC_EXAMPLE"},
	{id: "forbid_untrusted_memory", label: "Restrict untrusted bots & exports", tool: "memory_export", sampleSafe: "local_note"},
	{id: "spend_limit", label: "Cap autonomous spending", tool: "spend", sampleSafe: "1"},
}

func templateMetaByID(id string) (ruleTemplateMeta, bool) {
	for _, m := range typeaheadTemplateCatalog {
		if m.id == id {
			return m, true
		}
	}
	return ruleTemplateMeta{}, false
}

// EvaluateRuleTypeahead runs the zero-regex Typeahead AST + optional Jev/Gemini DecisionBatch pipeline
// (`gate:needs_rule` -> `route:template` -> nested/chained capability binding -> deterministic mangle-go compile + self-test).
func EvaluateRuleTypeahead(req TypeaheadRequest) TypeaheadResult {
	thresh := req.Threshold
	if thresh <= 0 || thresh >= 1 {
		thresh = DefaultTypeaheadTemplateThreshold
	}
	backend := "CapabilityAST (local)"
	if req.ExternalScores != nil && strings.TrimSpace(req.ExternalScores.Backend) != "" {
		backend = strings.TrimSpace(req.ExternalScores.Backend)
	}
	raw := strings.TrimSpace(req.Input)
	defaultSpace := strings.TrimSpace(req.Space)
	if defaultSpace == "" {
		defaultSpace = "personal"
	}
	if req.ExternalIR != nil {
		extBackend := "Local AI"
		if req.ExternalScores != nil && strings.TrimSpace(req.ExternalScores.Backend) != "" {
			extBackend = strings.TrimSpace(req.ExternalScores.Backend)
		}
		if out, cErr := CompileRuleIntentIR(raw, *req.ExternalIR, extBackend, req); cErr == nil {
			return out
		}
	}

	trace := make([]TypeaheadTraceStep, 0, 10)
	chainSplit := splitChainedRule(raw, req.AvailableAgents, req.AvailableRules)
	gateScore, gateSpan, gateReason := scoreNeedsRuleGate(raw, chainSplit)
	if req.ExternalScores != nil && req.ExternalScores.NeedsRule != nil {
		gateScore = clampUnit(*req.ExternalScores.NeedsRule)
	}
	needsRule := gateScore >= DefaultTypeaheadGateThreshold && !chainSplit.AwaitingFinalStep
	gateAns := "no"
	if needsRule {
		gateAns = "yes"
	}
	trace = append(trace, TypeaheadTraceStep{
		ID: "gate:needs_rule", Kind: "gate",
		Question:   "Does this input express an enforceable rule intent?",
		Answer:     gateAns,
		Score:      gateScore,
		SourceSpan: gateSpan,
	})

	if !needsRule && (req.Overrides == nil || strings.TrimSpace(req.Overrides.ILangSource) == "") {
		var hl []TypeaheadHighlightSpan
		if (gateScore >= 0.25 || chainSplit.IsChained) && raw != "" && !isQuestionInputLex(raw) {
			appendDetectedContextTrace(&trace, raw, defaultSpace, req.AvailableAgents)
			hl = computeTypeaheadHighlightsWithChain(req.Input, nil, chainSplit.Conditions, chainSplit.IsChained, req.AvailableAgents)
		}
		res := TypeaheadResult{
			OK: true, Status: "abstained", Backend: backend, AbstainReason: gateReason,
			Confidence: gateScore, PendingConditions: chainSplit.Conditions, Highlights: hl, Trace: trace,
			NeedsUpgrade: raw != "" && !isQuestionInputLex(raw),
		}
		res.Suggestions = ComputeGuidedSuggestionChips(req.Input, res, defaultSpace)
		return res
	}

	routeInput := raw
	routeReq := req
	if chainSplit.IsChained && strings.TrimSpace(chainSplit.ActionClause) != "" {
		routeInput = chainSplit.ActionClause
		routeReq.LockedTemplate = ""
	}
	tplKind, tplScore, routerSkipped, _ := resolveTypeaheadTemplate(routeInput, routeReq)
	if tplScore <= 0.10 && !routerSkipped && (req.Overrides == nil || req.Overrides.TemplateKind == "") {
		appendDetectedContextTrace(&trace, raw, defaultSpace, req.AvailableAgents)
		res := TypeaheadResult{
			OK: true, Status: "abstained", Backend: backend,
			AbstainReason:     "Keep typing what action, file, command, or limit to enforce",
			Confidence:        gateScore,
			PendingConditions: chainSplit.Conditions,
			Highlights:        computeTypeaheadHighlightsWithChain(req.Input, nil, chainSplit.Conditions, chainSplit.IsChained, req.AvailableAgents),
			NeedsUpgrade:      raw != "" && !isQuestionInputLex(raw),
			Trace:             trace,
		}
		res.Suggestions = ComputeGuidedSuggestionChips(req.Input, res, defaultSpace)
		return res
	}
	trace = append(trace, TypeaheadTraceStep{
		ID: "route:template", Kind: "route",
		Question:   "Which rule template matches?",
		Answer:     formatRouteAnswer(tplKind, routerSkipped),
		Score:      tplScore,
		SourceSpan: gateSpan,
	})

	if tplKind == "" || (tplScore < thresh && !routerSkipped && (req.Overrides == nil || req.Overrides.TemplateKind == "")) {
		res := TypeaheadResult{
			OK: true, Status: "fallback_ilang", Backend: backend, Confidence: tplScore,
			FallbackHints: prunedILangFallbackHints(raw), NeedsUpgrade: true, Trace: trace,
		}
		res.Suggestions = ComputeGuidedSuggestionChips(req.Input, res, defaultSpace)
		return res
	}

	meta, ok := templateMetaByID(tplKind)
	if !ok {
		meta = typeaheadTemplateCatalog[0]
		tplKind = meta.id
	}

	card := buildTypeaheadCard(raw, defaultSpace, meta, req, chainSplit, &trace)
	out := TypeaheadResult{
		OK: true, Status: "card", Backend: backend, RouterSkipped: routerSkipped,
		TemplateKind: tplKind, TemplateLabel: meta.label, Confidence: tplScore,
		Card:       card,
		Highlights: computeTypeaheadHighlightsWithChain(req.Input, card, card.Conditions, chainSplit.IsChained || len(card.Conditions) > 0, req.AvailableAgents),
		NeedsUpgrade: !card.ReadyToSave || tplScore < 0.85,
		Trace:      trace,
	}
	out.Suggestions = ComputeGuidedSuggestionChips(req.Input, out, defaultSpace)
	return out
}

func scoreNeedsRuleGate(raw string, chainSplit parsedChainSplit) (float64, string, string) {
	if raw == "" {
		return 0.0, "", "type a plain-English rule to begin (e.g. \"Never let Hermes run rm -rf\")"
	}
	toks := lexTypeaheadTokens(raw)
	if len(toks) == 0 {
		return 0.0, "", "type a plain-English rule to begin"
	}
	if isQuestionInputLex(raw) {
		return 0.08, toks[0].Text, "question detected — plain answer, no rule needed"
	}
	if chainSplit.IsChained && chainSplit.AwaitingFinalStep {
		return 0.46, toks[0].Text, "condition step spotted — keep typing the next hop or what to block"
	}
	if len(toks) < 2 {
		if toks[0].Lower == "offline" || toks[0].Lower == "read-only" || toks[0].Lower == "readonly" || toks[0].Lower == "airgap" {
			return 0.90, toks[0].Text, ""
		}
		return 0.18, raw, "incomplete phrase — keep typing the rule target"
	}
	if chainSplit.IsChained && len(chainSplit.Conditions) > 0 && strings.TrimSpace(chainSplit.ActionClause) != "" {
		return 0.92, toks[0].Text, ""
	}
	_, hasConcept := resolveSemanticConcept(stripSpaceSpanLex(raw))
	hasEntity := hasConcreteEntityLiteral(toks) || hasConcept
	if m := findRuleVerbSpanLex(raw); m != "" || hasDeonticModalityTokens(toks) || (hasObligationModalLex(toks) && isApprovalGateClauseLex(raw)) {
		if m == "" {
			m = toks[0].Text
		}
		if len(toks) == 2 && !hasEntity {
			return 0.42, m, "rule verb spotted — keep typing what to protect or block"
		}
		return 0.94, m, ""
	}
	amt, _, _, _ := extractSpendCapLex(raw)
	if hasEntity || amt != "" {
		return 0.78, toks[0].Text, ""
	}
	return 0.28, toks[0].Text, "describe what to block, protect, or cap (e.g. \"Block reading .env\")"
}

func resolveTypeaheadTemplate(raw string, req TypeaheadRequest) (string, float64, bool, map[string]float64) {
	if req.Overrides != nil && strings.TrimSpace(req.Overrides.TemplateKind) != "" {
		ov := strings.TrimSpace(req.Overrides.TemplateKind)
		if _, ok := templateMetaByID(ov); ok {
			return ov, 0.99, true, nil
		}
	}
	if locked := strings.TrimSpace(req.LockedTemplate); locked != "" {
		if _, ok := templateMetaByID(locked); ok && !isQuestionInputLex(raw) {
			return locked, 0.96, true, nil
		}
	}

	evalClause := stripSpaceSpanLex(raw)
	scores := scoreAllTemplatesLex(evalClause)
	if req.ExternalScores != nil && len(req.ExternalScores.TemplateScores) > 0 {
		for k, v := range req.ExternalScores.TemplateScores {
			if _, ok := templateMetaByID(k); ok {
				scores[k] = clampUnit(v)
			}
		}
	}
	bestID := ""
	bestScore := 0.0
	for _, m := range typeaheadTemplateCatalog {
		if s := scores[m.id]; s > bestScore {
			bestScore = s
			bestID = m.id
		}
	}
	low := strings.ToLower(evalClause)
	amt, _, _, _ := extractSpendCapLex(evalClause)
	if (strings.Contains(low, "only allow") || strings.Contains(low, "allow ") && strings.Contains(low, " only")) && amt == "" && bestScore < 0.85 {
		return "", 0.41, false, scores
	}
	return bestID, bestScore, false, scores
}

type clauseSignals struct {
	hasCapWord, hasCmdWord, hasWriteWord, hasReadWord, hasDelWord, hasNetWord, hasDoorVerb, hasBroadAccess bool
	hasDomain, hasFile, hasMCP, hasDoor, hasQuotedShell                                                    bool
}

func scanClauseSignals(toks []LexToken) clauseSignals {
	var sig clauseSignals
	for _, t := range toks {
		if t.Kind == "quote" && strings.TrimSpace(t.Text) != "" {
			qToks := lexTypeaheadTokens(t.Text)
			switch {
			case hasShellBinaryToken(qToks):
				sig.hasQuotedShell = true
			case looksLikeDomainToken(t.Text):
				sig.hasDomain = true
			case looksLikeFileOrPathToken(t.Text):
				sig.hasFile = true
			}
		}
		if t.Stem == stemWord("cap") || t.Stem == stemWord("limit") || spendVerbStems[t.Stem] {
			sig.hasCapWord = true
		}
		switch inferVerbTemplateKind(t) {
		case "forbid_cmd":
			sig.hasCmdWord = true
		case "forbid_write":
			sig.hasWriteWord = true
		case "forbid_read":
			sig.hasReadWord = true
		case "forbid_delete":
			sig.hasDelWord = true
		case "forbid_network":
			sig.hasNetWord = true
		case "forbid_door":
			sig.hasDoorVerb = true
		}
		if isBroadCapabilityVerbLex(t) {
			sig.hasBroadAccess = true
		}
		sig.hasDomain = sig.hasDomain || looksLikeDomainToken(t.Text)
		sig.hasFile = sig.hasFile || looksLikeFileOrPathToken(t.Text)
		sig.hasMCP = sig.hasMCP || looksLikeDottedMCPToolTokenInContext(t.Text, toks)
		sig.hasDoor = sig.hasDoor || isUpperDoorIdentLex(t.Text) || strings.HasPrefix(t.Lower, "bsecret://")
	}
	return sig
}

func scoreAllTemplatesLex(fullClause string) map[string]float64 {
	// Score ONLY the first primary action clause so compound secondary targets ("... or running shutdown")
	// never override the primary clause's capability template!
	clause := fullClause
	if subClauses := splitCompoundActionClausesLex(fullClause); len(subClauses) > 1 {
		clause = subClauses[0]
	}
	low := strings.ToLower(clause)
	toks := lexTypeaheadTokens(clause)
	s := make(map[string]float64, len(typeaheadTemplateCatalog))
	for _, m := range typeaheadTemplateCatalog {
		s[m.id] = 0.05
	}
	amt, _, _, _ := extractSpendCapLex(clause)
	sig := scanClauseSignals(toks)

	if amt != "" || (sig.hasCapWord && !sig.hasDoor && !sig.hasFile && !sig.hasDomain) {
		s["spend_limit"] = 0.96
	}
	if sig.hasDoorVerb || containsAny(low, "secret door", "bsecret", "door key") || (sig.hasDoor && !sig.hasFile) {
		s["forbid_door"] = 0.94
	}
	if containsAny(low, "untrusted", "prompt injection", "cron bot", "export above", "vault export", "memory export") && !sig.hasFile && !sig.hasDomain {
		s["forbid_untrusted_memory"] = 0.92
	}
	if containsAny(low, "mcp", "external tool", "third-party tool", "mcp__") || sig.hasMCP {
		s["forbid_mcp"] = 0.93
	}
	if containsAny(low, "website", "domain", "url", "webhook", "http://", "https://", "outbound", "offline", "airgap") || sig.hasNetWord || (sig.hasDomain && !sig.hasFile) {
		s["forbid_network"] = boolScore(sig.hasNetWord || (sig.hasDomain && !sig.hasFile), 0.94, 0.90)
	}
	applyFileAndCmdScores(s, low, toks, sig)
	if concept, ok := resolveSemanticConcept(clause); ok && concept.Confidence+0.03 > s[concept.Kind] {
		s[concept.Kind] = min(0.97, concept.Confidence+0.03)
	}
	return s
}

func applyFileAndCmdScores(s map[string]float64, low string, toks []LexToken, sig clauseSignals) {
	hasBin := hasShellBinaryToken(toks)
	hasOtherCap := s["spend_limit"] > 0.5 || s["forbid_door"] > 0.5 || s["forbid_mcp"] > 0.5 || s["forbid_network"] > 0.5 || s["forbid_untrusted_memory"] > 0.5
	if sig.hasDelWord && !hasBin && !sig.hasQuotedShell {
		s["forbid_delete"] = 0.92
	}
	if sig.hasReadWord || (sig.hasBroadAccess && !hasOtherCap && !hasBin && !sig.hasQuotedShell && !sig.hasCmdWord) || (!sig.hasWriteWord && !sig.hasDelWord && containsAny(low, ".env", "dotenv", ".ssh", "secret file", "credentials", "id_rsa", "id_ed25519", "/etc/passwd", "/etc/shadow")) {
		s["forbid_read"] = boolScore((sig.hasReadWord || sig.hasBroadAccess) && sig.hasFile, 0.93, 0.91)
	}
	if sig.hasWriteWord || (!sig.hasReadWord && !sig.hasBroadAccess && !sig.hasDelWord && (sig.hasFile || containsAny(low, "soul.md", "memory.md", "agents.md", "claude.md", "read-only", "readonly"))) {
		s["forbid_write"] = boolScore(sig.hasWriteWord && sig.hasFile, 0.93, 0.90)
	}
	switch {
	case hasBin || sig.hasQuotedShell:
		s["forbid_cmd"] = 0.95
	case sig.hasCmdWord && !sig.hasFile && !sig.hasDomain && !sig.hasMCP && !sig.hasDoor:
		s["forbid_cmd"] = 0.91
	}
}

func bindCardAgentAndSpace(raw, defaultSpace string, req TypeaheadRequest, trace *[]TypeaheadTraceStep) (string, string, string) {
	agent, agentSpan := extractAgentSlot(raw, req.AvailableAgents)
	if req.ExternalScores != nil && agent == "" && strings.TrimSpace(req.ExternalScores.Agent) != "" {
		agent = strings.TrimSpace(req.ExternalScores.Agent)
		agentSpan = agent
	}
	if req.Overrides != nil && req.Overrides.Agent != nil {
		agent = strings.TrimSpace(*req.Overrides.Agent)
		agentSpan = "manual"
	}
	agent = NormalizeAgentName(agent)
	*trace = append(*trace, TypeaheadTraceStep{
		ID: "bind:agent", Kind: "bind", Question: "Which agent does this apply to?",
		Answer: nonEmptyOr(agent, "All agents"), Score: boolScore(agent != "", 0.93, 0.80), SourceSpan: agentSpan,
	})

	scope, space, spaceSpan, _ := extractSpaceSlotLex(raw, defaultSpace)
	if req.ExternalScores != nil && spaceSpan == "" && strings.TrimSpace(req.ExternalScores.Space) != "" {
		scope, space, spaceSpan = "space", strings.TrimSpace(req.ExternalScores.Space), "in "+strings.TrimSpace(req.ExternalScores.Space)
	}
	if req.Overrides != nil {
		if req.Overrides.Scope == "system" || req.Overrides.Scope == "space" {
			scope = req.Overrides.Scope
		}
		if strings.TrimSpace(req.Overrides.Space) != "" {
			space = strings.TrimSpace(req.Overrides.Space)
		}
	}
	*trace = append(*trace, TypeaheadTraceStep{
		ID: "bind:space", Kind: "bind", Question: "Applies to all Spaces or one Space?",
		Answer: formatScopeAnswer(scope, space), Score: boolScore(spaceSpan != "", 0.91, 0.84), SourceSpan: spaceSpan,
	})
	return agent, scope, space
}

func buildTypeaheadCard(raw, defaultSpace string, meta ruleTemplateMeta, req TypeaheadRequest, chainSplit parsedChainSplit, trace *[]TypeaheadTraceStep) *TypeaheadRuleCard {
	agent, scope, space := bindCardAgentAndSpace(raw, defaultSpace, req, trace)

	conds := chainSplit.Conditions
	if len(conds) == 0 && req.ExternalScores != nil && len(req.ExternalScores.Conditions) > 0 {
		conds = req.ExternalScores.Conditions
	}
	if req.Overrides != nil && len(req.Overrides.Conditions) > 0 {
		conds = req.Overrides.Conditions
	}
	for idx, c := range conds {
		*trace = append(*trace, TypeaheadTraceStep{
			ID: fmt.Sprintf("bind:cond_%d", idx+1), Kind: "gated_part",
			Question: fmt.Sprintf("Condition hop %d?", idx+1), Answer: strings.TrimSpace(c.Verb + " " + c.Target),
			Score: 0.91, SourceSpan: c.RawSpan,
		})
	}

	card := &TypeaheadRuleCard{
		Title: meta.label, TemplateKind: meta.id, Agent: agent, Scope: scope, Space: space, Zone: "public", Conditions: conds,
	}
	if meta.id == "spend_limit" {
		populateSpendCard(raw, card, req, trace)
		return card
	}

	targetSource := raw
	if chainSplit.IsChained && strings.TrimSpace(chainSplit.ActionClause) != "" {
		targetSource = chainSplit.ActionClause
	}
	targets := extractTargetsLex(targetSource, meta, req.AvailableRules)
	if len(targets) == 1 && targets[0].Target == "" && req.ExternalScores != nil && len(req.ExternalScores.Targets) > 0 {
		targets = req.ExternalScores.Targets
	}
	if req.Overrides != nil && len(req.Overrides.Targets) > 0 {
		targets = req.Overrides.Targets
	}
	for i := range targets {
		if len(targets[i].AntiBypass) == 0 && targets[i].Target != "" {
			targets[i].AntiBypass = shellcanon.AntiBypassProofs(targets[i].Kind, targets[i].Target)
		}
	}
	card.Targets = targets
	card.UsesRuleIDs = collectUsedSubRuleIDs(card.Conditions, card.Targets)

	for idx, t := range targets {
		stepID, stepKind := "bind:target", "bind"
		if t.Optional {
			stepID, stepKind = fmt.Sprintf("gate:compound_%d", idx), "gated_part"
		}
		*trace = append(*trace, TypeaheadTraceStep{
			ID: stepID, Kind: stepKind, Question: fmt.Sprintf("Target for %s?", t.Label),
			Answer: nonEmptyOr(t.Target, "missing"), Score: boolScore(t.Target != "", 0.92, 0.20), SourceSpan: t.Target,
		})
	}

	compileCardAndSelfTest(card, req.Overrides, req.Lang, trace)
	return card
}

func collectUsedSubRuleIDs(conds []TypeaheadConditionHop, targets []TypeaheadTargetSlot) []string {
	var ids []string
	add := func(id string) {
		if id != "" && !slices.Contains(ids, id) {
			ids = append(ids, id)
		}
	}
	for _, c := range conds {
		if !c.Enabled {
			continue
		}
		add(c.SubRuleID)
		for _, br := range c.Branches {
			add(br.SubRuleID)
		}
	}
	for _, t := range targets {
		if t.Enabled {
			add(t.SubRuleID)
		}
	}
	return ids
}

func populateSpendCard(raw string, card *TypeaheadRuleCard, req TypeaheadRequest, trace *[]TypeaheadTraceStep) {
	amt, cur, span, _ := extractSpendCapLex(raw)
	if amt == "" {
		evalPart := stripSpaceSpanLex(raw)
		if concept, ok := resolveSemanticConcept(evalPart); ok && concept.Kind == "spend_limit" && concept.Target != "" {
			amt, cur, span = concept.Target, "usd", "zero spending"
		}
	}
	if req.Overrides != nil {
		if strings.TrimSpace(req.Overrides.LimitAmount) != "" {
			amt = strings.TrimSpace(req.Overrides.LimitAmount)
		}
		if strings.TrimSpace(req.Overrides.Currency) != "" {
			cur = strings.ToLower(strings.TrimSpace(req.Overrides.Currency))
		}
	}
	card.PackID = "wallet_spend_guard"
	card.LimitAmount = amt
	card.Currency = cur
	*trace = append(*trace, TypeaheadTraceStep{
		ID: "bind:spend_cap", Kind: "bind", Question: "Spending limit and currency?",
		Answer:     nonEmptyOr(strings.TrimSpace(amt+" "+strings.ToUpper(cur)), "missing"),
		Score:      boolScore(amt != "", 0.95, 0.15),
		SourceSpan: span,
	})
	if amt == "" {
		card.ReadyToSave = false
		card.BlockingReason = "missing spending amount (e.g. 50 eur or 5000 sats)"
		return
	}
	packAgent := nonEmptyOr(card.Agent, "hermes-agent")
	plan, err := RenderParameterizedPack("wallet_spend_guard", map[string]string{
		"agent_id": packAgent, "currency": cur, "max_amount": amt,
	}, req.Lang)
	if err != nil {
		card.ReadyToSave = false
		card.BlockingReason = err.Error()
		return
	}
	card.ILangSource = plan.Pack.ILangSource
	card.PolicyRules = plan.Pack.PolicyDAGRules
	card.LawRules = append(append([]string(nil), plan.StarterRulesL0...), plan.StarterRulesL25...)
	card.ExplainedRules = append(append([]render.RuleExplanation(nil), plan.ExplainedL0...), plan.ExplainedL25...)
	for _, st := range plan.SelfTests {
		verdict := "ALLOWED"
		if st.ExpectedVerdict == "DENIED" {
			verdict = "BLOCKED"
		} else if st.ExpectedVerdict == "UNPROVABLE" {
			verdict = "UNPROVABLE"
		}
		card.SelfTests = append(card.SelfTests, TypeaheadDryRunCheck{
			Label: st.Label, Action: st.QueryAtom, Verdict: verdict,
		})
	}
	card.ReadyToSave = true
}
