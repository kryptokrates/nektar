package ilangpack

import (
	"fmt"
	"regexp"
	"strings"

	"github.com/kryptokrates/nektar/internal/render"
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
	Lang            string                `json:"lang,omitempty"`
	Overrides       *TypeaheadOverrides   `json:"overrides,omitempty"`
	ExternalScores  *TypeaheadModelScores `json:"externalScores,omitempty"`
	Threshold       float64               `json:"threshold,omitempty"`
}

// TypeaheadOverrides lets the live card UI toggle gated optional slots without re-typing prose.
type TypeaheadOverrides struct {
	TemplateKind string                `json:"templateKind,omitempty"`
	Agent        *string               `json:"agent,omitempty"`
	Scope        string                `json:"scope,omitempty"` // "system" | "space"
	Space        string                `json:"space,omitempty"`
	Targets      []TypeaheadTargetSlot `json:"targets,omitempty"`
	LimitAmount  string                `json:"limitAmount,omitempty"`
	Currency     string                `json:"currency,omitempty"`
	ILangSource  string                `json:"ilangSource,omitempty"`
}

// TypeaheadModelScores carries optional calibrated scores supplied by an external Decision Model.
type TypeaheadModelScores struct {
	Backend        string             `json:"backend"`
	NeedsRule      *float64           `json:"needsRule,omitempty"`
	TemplateScores map[string]float64 `json:"templateScores,omitempty"`
}

// TypeaheadTargetSlot represents one bound target (primary or gated optional compound rule).
type TypeaheadTargetSlot struct {
	Kind     string `json:"kind"`
	Label    string `json:"label"`
	Target   string `json:"target"`
	Optional bool   `json:"optional,omitempty"`
	Enabled  bool   `json:"enabled"`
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
	Zone           string                   `json:"zone"` // "public" | "working_memory"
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

// TypeaheadTraceStep is one auditable step shown in the right-hand Decision Trace drawer.
type TypeaheadTraceStep struct {
	ID         string  `json:"id"`
	Kind       string  `json:"kind"` // "gate" | "route" | "bind" | "gated_part" | "compile"
	Question   string  `json:"question"`
	Answer     string  `json:"answer"`
	Score      float64 `json:"score"`
	SourceSpan string  `json:"sourceSpan,omitempty"`
	ElapsedMS  float64 `json:"elapsedMs"`
}

// TypeaheadResult is the complete live Typeahead response (`abstained` | `card` | `fallback_ilang`).
type TypeaheadResult struct {
	OK             bool                 `json:"ok"`
	Status         string               `json:"status"` // "abstained" | "card" | "fallback_ilang"
	Backend        string               `json:"backend"`
	RouterSkipped  bool                 `json:"routerSkipped,omitempty"`
	AbstainReason  string               `json:"abstainReason,omitempty"`
	TemplateKind   string               `json:"templateKind,omitempty"`
	TemplateLabel  string               `json:"templateLabel,omitempty"`
	Confidence     float64              `json:"confidence,omitempty"`
	Card           *TypeaheadRuleCard   `json:"card,omitempty"`
	FallbackHints  []string             `json:"fallbackHints,omitempty"`
	Trace          []TypeaheadTraceStep `json:"trace"`
	TotalElapsedMS float64              `json:"totalElapsedMs"`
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

var (
	reQuestionLead     = regexp.MustCompile(`(?i)^\s*(?:what|how|why|when|where|who|which|does|is|are|can\s+you\s+explain|explain|tell\s+me)\b`)
	reRuleVerb         = regexp.MustCompile(`(?i)\b(?:block|forbid|never|ban|prevent|stop|disallow|deny|restrict|protect|lock|cap|limit|require|only\s+allow|don't\s+let|do\s+not\s+let|must\s+not)\b`)
	reSpendCap         = regexp.MustCompile(`(?i)(?:\$\s*(\d+)|(\d+)\s*(eur|euro|euros|usd|dollars?|chf|sats?|satoshis?)\b|(?:cap|limit|budget|max(?:\s+spend)?)\D{0,18}(\d+))`)
	reVerbCmd          = regexp.MustCompile(`(?i)\b(?:run|running|exec|execute|executing|command|shell|bash|terminal)\b`)
	reVerbWrite        = regexp.MustCompile(`(?i)\b(?:edit|editing|write|writing|modify|modifying|overwrite|overwriting|protect|protecting)\b`)
	reVerbRead         = regexp.MustCompile(`(?i)\b(?:read|reading|view|viewing|inspect|inspecting|open|opening|access|accessing)\b`)
	reVerbDelete       = regexp.MustCompile(`(?i)\b(?:delete|deleting|remove|removing|erase|erasing|wipe|wiping)\b`)
	reVerbCap          = regexp.MustCompile(`(?i)\b(?:cap|limit|budget|spend|spending|euro|euros|dollar|dollars|satoshi|sats)\b`)
	reSpaceScoped      = regexp.MustCompile(`(?i)\b(?:in|for|on)\s+(?:space\s*[:=]?\s*)?([a-z0-9][a-z0-9_-]{1,31})\b(?:\s+space\b)?`)
	reDomainTarget     = regexp.MustCompile(`(?i)\b(?:https?://)?([a-z0-9-]+(?:\.[a-z0-9-]+)+(?:/[^\s,;)]*)?)`)
	reQuotedTarget     = regexp.MustCompile("`([^`]+)`|\"([^\"]+)\"|'([^']+)'")
	reDoorIdent        = regexp.MustCompile(`\b([A-Z][A-Z0-9_]{2,})\b`)
	reMCPIdent         = regexp.MustCompile(`\b(mcp__[A-Za-z0-9_.-]+)\b`)
	reCompoundClause   = regexp.MustCompile(`(?i)\b(?:and|or|,)\s+(?:also\s+)?(read(?:ing)?|view(?:ing)?|open(?:ing)?|write|writ(?:e|ing)|edit(?:ing)?|modify(?:ing)?|delet(?:e|ing)|remov(?:e|ing)|rm|run(?:ning)?|exec(?:ut(?:e|ing))?|call(?:ing)?|visit(?:ing)?|fetch(?:ing)?)\s+([^\s,;]+(?:\s+[^\s,;]+)?)`)
	reTargetAfterVerb  = regexp.MustCompile(`(?i)\b(?:run(?:ning)?|exec(?:ut(?:e|ing))?|command|edit(?:ing)?|modif(?:y|ying)|touch(?:ing)?|writ(?:e|ing)|overwrit(?:e|ing)|protect(?:ing)?|read(?:ing)?|view(?:ing)?|open(?:ing)?|access(?:ing)?|delet(?:e|ing)|remov(?:e|ing)|erasing|fetch(?:ing)?|visit(?:ing)?|connect(?:ing)?\s+to|call(?:ing)?|lock(?:ing)?|block(?:ing)?|forbid(?:ding)?|ban(?:ning)?|prevent(?:ing)?(?:\s+from)?|stop(?:ping)?(?:\s+from)?)\s+(?:the\s+)?(?:file|folder|command|cmd|site|website|domain|url|tool|mcp|secret|door|key)?\s*(.+)`)
	reKnownFileOrPath  = regexp.MustCompile(`(?i)(?:^|\s)([.~]?[a-z0-9_.-]*(?:/[a-z0-9_.*-]+)+|\.(?:env|ssh|aws|npmrc|git|hermes)[a-z0-9_./-]*|[a-z0-9_-]+\.(?:md|env|json|yaml|yml|key|sqlite|txt|sh|py|go|ts|js))(?:\s|$|[,;])`)
	reKnownShellCmd    = regexp.MustCompile(`(?i)\b(rm\s+-rf|rm\s+-fr|git\s+push(?:\s+(?:--force|-f|\+\S+))?|sudo\b[^\s,;]*(?:\s+[^\s,;]+)?|curl\s*\|\s*(?:ba)?sh|chmod\b[^\s,;]*|dd\s+if=[^\s,;]+|terraform\s+destroy)\b`)
	reNonSlug          = regexp.MustCompile(`[^A-Z0-9]+`)
	knownAgentKeywords = []string{"hermes", "openclaw", "claude", "cursor", "codex", "gemini", "cron-worker", "chat-agent"}
)

func templateMetaByID(id string) (ruleTemplateMeta, bool) {
	for _, m := range typeaheadTemplateCatalog {
		if m.id == id {
			return m, true
		}
	}
	return ruleTemplateMeta{}, false
}

// EvaluateRuleTypeahead runs the zero-key two-phase Typeahead pipeline over natural English
// (`gate:needs_rule` -> `route:template` -> compound slot binding -> deterministic mangle-go compile + self-test).
func EvaluateRuleTypeahead(req TypeaheadRequest) TypeaheadResult {
	thresh := req.Threshold
	if thresh <= 0 || thresh >= 1 {
		thresh = DefaultTypeaheadTemplateThreshold
	}
	backend := "RuleStandIn (local)"
	if req.ExternalScores != nil && strings.TrimSpace(req.ExternalScores.Backend) != "" {
		backend = strings.TrimSpace(req.ExternalScores.Backend)
	}
	raw := strings.TrimSpace(req.Input)
	defaultSpace := strings.TrimSpace(req.Space)
	if defaultSpace == "" {
		defaultSpace = "personal"
	}

	trace := make([]TypeaheadTraceStep, 0, 8)
	gateScore, gateSpan, gateReason := scoreNeedsRuleGate(raw)
	if req.ExternalScores != nil && req.ExternalScores.NeedsRule != nil {
		gateScore = clampUnit(*req.ExternalScores.NeedsRule)
	}
	needsRule := gateScore >= DefaultTypeaheadGateThreshold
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
		return TypeaheadResult{
			OK: true, Status: "abstained", Backend: backend, AbstainReason: gateReason,
			Confidence: gateScore, Trace: trace,
		}
	}

	tplKind, tplScore, routerSkipped, _ := resolveTypeaheadTemplate(raw, req)
	trace = append(trace, TypeaheadTraceStep{
		ID: "route:template", Kind: "route",
		Question:   "Which rule template matches?",
		Answer:     formatRouteAnswer(tplKind, routerSkipped),
		Score:      tplScore,
		SourceSpan: gateSpan,
	})

	if tplKind == "" || (tplScore < thresh && !routerSkipped && (req.Overrides == nil || req.Overrides.TemplateKind == "")) {
		return TypeaheadResult{
			OK: true, Status: "fallback_ilang", Backend: backend, Confidence: tplScore,
			FallbackHints: prunedILangFallbackHints(raw),
			Trace:         trace,
		}
	}

	meta, ok := templateMetaByID(tplKind)
	if !ok {
		meta = typeaheadTemplateCatalog[0]
		tplKind = meta.id
	}

	card := buildTypeaheadCard(raw, defaultSpace, meta, req, &trace)
	return TypeaheadResult{
		OK: true, Status: "card", Backend: backend, RouterSkipped: routerSkipped,
		TemplateKind: tplKind, TemplateLabel: meta.label, Confidence: tplScore,
		Card: card, Trace: trace,
	}
}

func scoreNeedsRuleGate(raw string) (float64, string, string) {
	if raw == "" {
		return 0.0, "", "type a plain-English rule to begin (e.g. \"Never let Hermes run rm -rf\")"
	}
	words := strings.Fields(raw)
	if reQuestionLead.MatchString(raw) {
		return 0.08, words[0], "question detected — plain answer, no rule needed"
	}
	if strings.HasSuffix(raw, "?") && !reRuleVerb.MatchString(raw) {
		return 0.12, "?", "question detected — plain answer, no rule needed"
	}
	if len(words) < 2 {
		return 0.18, raw, "incomplete phrase — keep typing the rule target"
	}
	if m := reRuleVerb.FindString(raw); m != "" {
		if len(words) == 2 && !reKnownShellCmd.MatchString(raw) && !reKnownFileOrPath.MatchString(raw) && !reDomainTarget.MatchString(raw) {
			return 0.42, m, "rule verb spotted — keep typing what to protect or block"
		}
		return 0.94, m, ""
	}
	if reKnownShellCmd.MatchString(raw) || reKnownFileOrPath.MatchString(raw) || reSpendCap.MatchString(raw) {
		return 0.78, words[0], ""
	}
	return 0.28, words[0], "describe what to block, protect, or cap (e.g. \"Block reading .env\")"
}

func resolveTypeaheadTemplate(raw string, req TypeaheadRequest) (string, float64, bool, map[string]float64) {
	if req.Overrides != nil && strings.TrimSpace(req.Overrides.TemplateKind) != "" {
		ov := strings.TrimSpace(req.Overrides.TemplateKind)
		if _, ok := templateMetaByID(ov); ok {
			return ov, 0.99, true, nil
		}
	}
	if locked := strings.TrimSpace(req.LockedTemplate); locked != "" {
		if _, ok := templateMetaByID(locked); ok && !reQuestionLead.MatchString(raw) {
			return locked, 0.96, true, nil
		}
	}

	scores := scoreAllTemplates(raw)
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
	// Complex conditional allow rules without a simple cap route to pruned iLang fallback.
	low := strings.ToLower(raw)
	if (strings.Contains(low, "only allow") || strings.Contains(low, "require approval") || strings.Contains(low, " if ")) &&
		!reSpendCap.MatchString(raw) && bestScore < 0.85 {
		return "", 0.41, false, scores
	}
	return bestID, bestScore, false, scores
}

func scoreAllTemplates(raw string) map[string]float64 {
	low := strings.ToLower(raw)
	s := make(map[string]float64, len(typeaheadTemplateCatalog))
	for _, m := range typeaheadTemplateCatalog {
		s[m.id] = 0.05
	}
	if reSpendCap.MatchString(raw) || reVerbCap.MatchString(raw) {
		s["spend_limit"] = 0.95
	}
	if containsAny(low, "secret door", "bsecret", "door key") || (containsAny(low, "lock") && reDoorIdent.MatchString(raw)) {
		s["forbid_door"] = 0.92
	}
	if containsAny(low, "untrusted", "telegram", "discord", "prompt injection", "cron bot", "export above", "locked vault export") {
		s["forbid_untrusted_memory"] = 0.90
	}
	if containsAny(low, "mcp", "external tool", "mcp__") || reMCPIdent.MatchString(raw) {
		s["forbid_mcp"] = 0.91
	}
	if containsAny(low, "website", "domain", "url", "webhook", "http://", "https://", "fetch from", "outbound") ||
		(reDomainTarget.MatchString(raw) && !reKnownFileOrPath.MatchString(raw)) {
		s["forbid_network"] = 0.89
	}
	if reVerbDelete.MatchString(raw) {
		s["forbid_delete"] = 0.90
	}
	if reVerbRead.MatchString(raw) || containsAny(low, ".env", ".ssh", "secret file") {
		s["forbid_read"] = 0.88
	}
	if reVerbWrite.MatchString(raw) || containsAny(low, "soul.md", "memory.md", "agents.md") {
		s["forbid_write"] = 0.89
	}
	if reVerbCmd.MatchString(raw) || reKnownShellCmd.MatchString(raw) {
		s["forbid_cmd"] = 0.91
	}
	return s
}

func buildTypeaheadCard(raw, defaultSpace string, meta ruleTemplateMeta, req TypeaheadRequest, trace *[]TypeaheadTraceStep) *TypeaheadRuleCard {
	agent, agentSpan := extractAgentSlot(raw, req.AvailableAgents)
	if req.Overrides != nil && req.Overrides.Agent != nil {
		agent = strings.TrimSpace(*req.Overrides.Agent)
		agentSpan = "manual"
	}
	*trace = append(*trace, TypeaheadTraceStep{
		ID: "bind:agent", Kind: "bind", Question: "Which agent does this apply to?",
		Answer: nonEmptyOr(agent, "All agents"), Score: boolScore(agent != "", 0.93, 0.80),
		SourceSpan: agentSpan,
	})

	scope, space, spaceSpan := extractSpaceSlot(raw, defaultSpace)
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
		Answer: formatScopeAnswer(scope, space), Score: boolScore(spaceSpan != "", 0.91, 0.84),
		SourceSpan: spaceSpan,
	})

	card := &TypeaheadRuleCard{
		Title:        meta.label,
		TemplateKind: meta.id,
		Agent:        agent,
		Scope:        scope,
		Space:        space,
		Zone:         "public",
	}

	if meta.id == "spend_limit" {
		populateSpendCard(raw, card, req, trace)
		return card
	}

	targets := extractTargets(raw, meta)
	if req.Overrides != nil && len(req.Overrides.Targets) > 0 {
		targets = req.Overrides.Targets
	}
	card.Targets = targets
	for idx, t := range targets {
		stepID := "bind:target"
		stepKind := "bind"
		if t.Optional {
			stepID = fmt.Sprintf("gate:compound_%d", idx)
			stepKind = "gated_part"
		}
		*trace = append(*trace, TypeaheadTraceStep{
			ID: stepID, Kind: stepKind, Question: fmt.Sprintf("Target for %s?", t.Label),
			Answer: nonEmptyOr(t.Target, "missing"), Score: boolScore(t.Target != "", 0.92, 0.20),
			SourceSpan: t.Target,
		})
	}

	compileCardAndSelfTest(card, req.Overrides, req.Lang, trace)
	return card
}

func populateSpendCard(raw string, card *TypeaheadRuleCard, req TypeaheadRequest, trace *[]TypeaheadTraceStep) {
	amt, cur, span := extractSpendCap(raw)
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
