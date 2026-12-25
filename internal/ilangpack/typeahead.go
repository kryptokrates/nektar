package ilangpack

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/kryptokrates/nektar-core/ilangcore"
	"github.com/kryptokrates/nektar/internal/policy"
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
	Input           string                 `json:"input"`
	Space           string                 `json:"space,omitempty"`
	LockedTemplate  string                 `json:"lockedTemplate,omitempty"`
	AvailableAgents []string               `json:"availableAgents,omitempty"`
	Lang            string                 `json:"lang,omitempty"`
	Overrides       *TypeaheadOverrides    `json:"overrides,omitempty"`
	ExternalScores  *TypeaheadModelScores  `json:"externalScores,omitempty"`
	Threshold       float64                `json:"threshold,omitempty"`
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
	reSpaceScoped      = regexp.MustCompile(`(?i)\b(?:in|for|on)\s+(?:space\s*[:=]?\s*)?([a-z0-9][a-z0-9_-]{1,31})\b(?:\s+space\b)?`)
	reDomainTarget     = regexp.MustCompile(`(?i)\b(?:https?://)?([a-z0-9-]+(?:\.[a-z0-9-]+)+(?:/[^\s,;)]*)?)`)
	reQuotedTarget     = regexp.MustCompile("`([^`]+)`|\"([^\"]+)\"|'([^']+)'")
	reDoorIdent        = regexp.MustCompile(`\b([A-Z][A-Z0-9_]{2,})\b`)
	reMCPIdent         = regexp.MustCompile(`\b(mcp__[A-Za-z0-9_.-]+)\b`)
	reCompoundClause   = regexp.MustCompile(`(?i)\b(?:and|or|,)\s+(?:also\s+)?(read(?:ing)?|view(?:ing)?|open(?:ing)?|write|writ(?:e|ing)|edit(?:ing)?|modify(?:ing)?|delet(?:e|ing)|remov(?:e|ing)|rm|run(?:ning)?|exec(?:ut(?:e|ing))?|call(?:ing)?|visit(?:ing)?|fetch(?:ing)?)\s+([^\s,;]+(?:\s+[^\s,;]+)?)`)
	reTargetAfterVerb  = regexp.MustCompile(`(?i)\b(?:run(?:ning)?|exec(?:ut(?:e|ing))?|command|edit(?:ing)?|modif(?:y|ying)|touch(?:ing)?|writ(?:e|ing)|overwrit(?:e|ing)|protect(?:ing)?|read(?:ing)?|view(?:ing)?|open(?:ing)?|access(?:ing)?|delet(?:e|ing)|remov(?:e|ing)|erasing|fetch(?:ing)?|visit(?:ing)?|connect(?:ing)?\s+to|call(?:ing)?|lock(?:ing)?|block(?:ing)?|forbid(?:ding)?|ban(?:ning)?|prevent(?:ing)?(?:\s+from)?|stop(?:ping)?(?:\s+from)?)\s+(?:the\s+)?(?:file|folder|command|cmd|site|website|domain|url|tool|mcp|secret|door|key)?\s*(.+)`)
	reKnownFileOrPath  = regexp.MustCompile(`(?i)(?:^|\s)([.~]?[a-z0-9_.-]*(?:/[a-z0-9_.*-]+)+|\.(?:env|ssh|aws|npmrc|git|hermes)[a-z0-9_./-]*|[a-z0-9_-]+\.(?:md|env|json|yaml|yml|key|sqlite|txt|sh|py|go|ts|js))(?:\s|$|[,;])`)
	reKnownShellCmd    = regexp.MustCompile(`(?i)\b(rm\s+-rf|rm\s+-fr|git\s+push(?:\s+(?:--force|-f|\+\S+))?|sudo\b[^\s,;]*(?:\s+[^\s,;]+)?|curl\s*\|\s*(?:ba)?sh|chmod\b[^\s,;]*|dd\s+if=[^\s,;]+|terraform\s+destroy)\b`)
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
	start := time.Now()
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
		Question: "Does this input express an enforceable rule intent?",
		Answer: gateAns, Score: gateScore, SourceSpan: gateSpan,
		ElapsedMS: elapsedSince(start),
	})

	if !needsRule && (req.Overrides == nil || strings.TrimSpace(req.Overrides.ILangSource) == "") {
		return TypeaheadResult{
			OK: true, Status: "abstained", Backend: backend, AbstainReason: gateReason,
			Confidence: gateScore, Trace: trace, TotalElapsedMS: elapsedSince(start),
		}
	}

	tplKind, tplScore, routerSkipped, scores := resolveTypeaheadTemplate(raw, req)
	trace = append(trace, TypeaheadTraceStep{
		ID: "route:template", Kind: "route",
		Question: "Which rule template matches?",
		Answer: formatRouteAnswer(tplKind, routerSkipped),
		Score: tplScore, SourceSpan: gateSpan,
		ElapsedMS: elapsedSince(start),
	})
	_ = scores

	if tplKind == "" || (tplScore < thresh && !routerSkipped && (req.Overrides == nil || req.Overrides.TemplateKind == "")) {
		return TypeaheadResult{
			OK: true, Status: "fallback_ilang", Backend: backend, Confidence: tplScore,
			FallbackHints: prunedILangFallbackHints(raw),
			Trace: trace, TotalElapsedMS: elapsedSince(start),
		}
	}

	meta, ok := templateMetaByID(tplKind)
	if !ok {
		meta = typeaheadTemplateCatalog[0]
		tplKind = meta.id
	}

	card := buildTypeaheadCard(raw, defaultSpace, meta, req, &trace, start)
	return TypeaheadResult{
		OK: true, Status: "card", Backend: backend, RouterSkipped: routerSkipped,
		TemplateKind: tplKind, TemplateLabel: meta.label, Confidence: tplScore,
		Card: card, Trace: trace, TotalElapsedMS: elapsedSince(start),
	}
}

func scoreNeedsRuleGate(raw string) (float64, string, string) {
	if raw == "" {
		return 0.0, "", "type a plain-English rule to begin (e.g. \"Never let Hermes run rm -rf\")"
	}
	words := strings.Fields(raw)
	if reQuestionLead.MatchString(raw) && !reRuleVerb.MatchString(raw) {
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
	if reSpendCap.MatchString(raw) || containsAny(low, "spend", "budget", "euro", "dollar", "satoshi", "sats", "cap ") {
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
	if containsAny(low, "delete", "deleting", "remove", "removing", "erase", "wipe") {
		s["forbid_delete"] = 0.90
	}
	if containsAny(low, "read ", "reading ", "view ", "inspect ", "open ", ".env", ".ssh", "secret file") {
		s["forbid_read"] = 0.88
	}
	if containsAny(low, "edit", "editing", "write", "writing", "modify", "modifying", "overwrite", "protect", "soul.md", "memory.md", "agents.md") {
		s["forbid_write"] = 0.89
	}
	if containsAny(low, "run ", "running ", "exec", "command", "shell", "bash", "terminal") || reKnownShellCmd.MatchString(raw) {
		s["forbid_cmd"] = 0.91
	}
	return s
}

func buildTypeaheadCard(raw, defaultSpace string, meta ruleTemplateMeta, req TypeaheadRequest, trace *[]TypeaheadTraceStep, start time.Time) *TypeaheadRuleCard {
	agent, agentSpan := extractAgentSlot(raw, req.AvailableAgents)
	if req.Overrides != nil && req.Overrides.Agent != nil {
		agent = strings.TrimSpace(*req.Overrides.Agent)
		agentSpan = "manual"
	}
	*trace = append(*trace, TypeaheadTraceStep{
		ID: "bind:agent", Kind: "bind", Question: "Which agent does this apply to?",
		Answer: nonEmptyOr(agent, "All agents"), Score: boolScore(agent != "", 0.93, 0.80),
		SourceSpan: agentSpan, ElapsedMS: elapsedSince(start),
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
		SourceSpan: spaceSpan, ElapsedMS: elapsedSince(start),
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
		populateSpendCard(raw, card, req, trace, start)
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
			SourceSpan: t.Target, ElapsedMS: elapsedSince(start),
		})
	}

	compileCardAndSelfTest(card, req.Overrides, req.Lang, trace, start)
	return card
}

func populateSpendCard(raw string, card *TypeaheadRuleCard, req TypeaheadRequest, trace *[]TypeaheadTraceStep, start time.Time) {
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
		Answer: nonEmptyOr(strings.TrimSpace(amt+" "+strings.ToUpper(cur)), "missing"),
		Score: boolScore(amt != "", 0.95, 0.15), SourceSpan: span, ElapsedMS: elapsedSince(start),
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

func compileCardAndSelfTest(card *TypeaheadRuleCard, ov *TypeaheadOverrides, lang string, trace *[]TypeaheadTraceStep, start time.Time) {
	if ov != nil && strings.TrimSpace(ov.ILangSource) != "" {
		card.ILangSource = strings.TrimSpace(ov.ILangSource)
	} else {
		var lines []string
		for _, t := range card.Targets {
			if !t.Enabled || strings.TrimSpace(t.Target) == "" {
				continue
			}
			if line := buildBoundaryLine(t.Kind, t.Target); line != "" {
				lines = append(lines, line)
			}
		}
		card.ILangSource = strings.Join(lines, "\n")
	}

	if strings.TrimSpace(card.ILangSource) == "" {
		card.ReadyToSave = false
		card.BlockingReason = "missing target (enter a file, command, domain, or secret key)"
		*trace = append(*trace, TypeaheadTraceStep{
			ID: "compile:mangle", Kind: "compile", Question: "Do compiled rules pass mangle-go validation?",
			Answer: "blocked: missing target", Score: 0.0, ElapsedMS: elapsedSince(start),
		})
		return
	}

	shard := card.Space
	if card.Scope == "system" {
		shard = "safety"
	}
	unit, explained, err := CompileDraftPreviewForScope(shard, card.Scope, "::ILANG::v5.0\n"+card.ILangSource, lang)
	if err != nil {
		card.ReadyToSave = false
		card.BlockingReason = err.Error()
		*trace = append(*trace, TypeaheadTraceStep{
			ID: "compile:mangle", Kind: "compile", Question: "Do compiled rules pass mangle-go validation?",
			Answer: "failed: " + err.Error(), Score: 0.0, ElapsedMS: elapsedSince(start),
		})
		return
	}

	card.PolicyRules = unit.PolicyDAGRules
	card.LawRules = unit.AllLawBookRules()
	card.ExplainedRules = explained
	card.SelfTests = runPolicyDryRunChecks(unit, card.Targets)
	card.ReadyToSave = true
	*trace = append(*trace, TypeaheadTraceStep{
		ID: "compile:mangle", Kind: "compile", Question: "Do compiled rules pass mangle-go validation?",
		Answer: fmt.Sprintf("valid (%d rules compiled)", len(unit.PolicyDAGRules)+len(unit.AllLawBookRules())),
		Score: 1.0, ElapsedMS: elapsedSince(start),
	})
}

func runPolicyDryRunChecks(unit *ilangcore.CompiledUnit, targets []TypeaheadTargetSlot) []TypeaheadDryRunCheck {
	if unit == nil || len(unit.PolicyDAGRules) == 0 {
		return nil
	}
	merged := append([]string(nil), policy.DefaultPolicyDAGRules...)
	merged = append(merged, unit.PolicyDAGRules...)
	dag, err := policy.CompilePolicyDAG(merged)
	if err != nil {
		return nil
	}
	owner := policy.Principal{Type: "Agent", ID: "local-agent", Level: 25}
	res := policy.Resource{Type: "Fragment", ID: "workspace", Level: 25, Shard: "safety"}
	var checks []TypeaheadDryRunCheck
	for _, t := range targets {
		if !t.Enabled || strings.TrimSpace(t.Target) == "" {
			continue
		}
		meta, ok := templateMetaByID(t.Kind)
		if !ok {
			continue
		}
		attrs := map[string]string{"gate_target": t.Target}
		if meta.verb != "" {
			attrs["ilang_verb"] = meta.verb
		} else {
			attrs["gate_tool_class"] = meta.tool
		}
		allow, aErr := dag.AuthorizeWithContext(owner, "read", res, attrs)
		verdict := "ALLOWED"
		if aErr != nil || !allow {
			verdict = "BLOCKED"
		}
		checks = append(checks, TypeaheadDryRunCheck{
			Label: fmt.Sprintf("%s: %s", meta.label, t.Target), Action: t.Target, Verdict: verdict,
		})
	}
	if len(targets) > 0 && targets[0].Target != "" {
		if meta, ok := templateMetaByID(targets[0].Kind); ok && meta.sampleSafe != "" {
			safeAttrs := map[string]string{"gate_target": meta.sampleSafe}
			if meta.verb != "" {
				safeAttrs["ilang_verb"] = meta.verb
			} else {
				safeAttrs["gate_tool_class"] = meta.tool
			}
			allow, _ := dag.AuthorizeWithContext(owner, "read", res, safeAttrs)
			v := "BLOCKED"
			if allow {
				v = "ALLOWED"
			}
			checks = append(checks, TypeaheadDryRunCheck{
				Label: "Unrelated safe action stays allowed", Action: meta.sampleSafe, Verdict: v,
			})
		}
	}
	return checks
}

func extractAgentSlot(raw string, extra []string) (string, string) {
	low := strings.ToLower(raw)
	for _, a := range append(append([]string(nil), extra...), knownAgentKeywords...) {
		norm := strings.ToLower(strings.TrimSpace(a))
		if norm != "" && strings.Contains(low, norm) {
			return norm, norm
		}
	}
	return "", ""
}

func extractSpaceSlot(raw, defaultSpace string) (string, string, string) {
	if m := reSpaceScoped.FindStringSubmatch(raw); len(m) == 2 {
		cand := strings.ToLower(m[1])
		stopWords := map[string]bool{
			"all": true, "my": true, "the": true, "any": true, "this": true, "that": true,
			"public": true, "working": true, "memory": true, "vault": true, "background": true, "ram": true,
		}
		if !stopWords[cand] {
			return "space", cand, m[0]
		}
	}
	return "system", defaultSpace, ""
}

func extractSpendCap(raw string) (string, string, string) {
	m := reSpendCap.FindStringSubmatch(raw)
	if len(m) == 0 {
		return "", "eur", ""
	}
	amt := firstNonEmptyStr(m[1], m[2], m[4])
	cur := strings.ToLower(strings.TrimSpace(m[3]))
	switch {
	case strings.HasPrefix(cur, "eur"):
		cur = "eur"
	case strings.HasPrefix(cur, "dollar") || m[1] != "" || cur == "usd":
		cur = "usd"
	case strings.HasPrefix(cur, "sat"):
		cur = "sats"
	case cur == "chf":
		cur = "chf"
	default:
		cur = "eur"
	}
	return amt, cur, m[0]
}

func extractTargets(raw string, primary ruleTemplateMeta) []TypeaheadTargetSlot {
	cleaned := stripSpaceSuffix(raw)
	primaryTarget := extractPrimaryTarget(cleaned, primary.id)
	slots := []TypeaheadTargetSlot{{
		Kind: primary.id, Label: primary.label, Target: primaryTarget, Optional: false, Enabled: true,
	}}
	// Detect compound secondary clauses like "... or read .env" / "... and delete notes/"
	for _, m := range reCompoundClause.FindAllStringSubmatch(cleaned, 3) {
		secKind := mapVerbToTemplateKind(m[1], primary.id)
		secTarget := trimTargetNoise(m[2])
		if secTarget == "" || strings.EqualFold(secTarget, primaryTarget) && secKind == primary.id {
			continue
		}
		secMeta, ok := templateMetaByID(secKind)
		if !ok {
			continue
		}
		slots = append(slots, TypeaheadTargetSlot{
			Kind: secMeta.id, Label: secMeta.label, Target: secTarget, Optional: true, Enabled: true,
		})
	}
	return slots
}

func extractPrimaryTarget(raw, kind string) string {
	if m := reQuotedTarget.FindStringSubmatch(raw); len(m) > 0 {
		return trimTargetNoise(firstNonEmptyStr(m[1], m[2], m[3]))
	}
	switch kind {
	case "forbid_cmd":
		if m := reKnownShellCmd.FindStringSubmatch(raw); len(m) > 1 {
			return trimTargetNoise(m[1])
		}
	case "forbid_network":
		if m := reDomainTarget.FindStringSubmatch(raw); len(m) > 1 {
			return trimTargetNoise(m[1])
		}
	case "forbid_mcp":
		if m := reMCPIdent.FindStringSubmatch(raw); len(m) > 1 {
			return trimTargetNoise(m[1])
		}
	case "forbid_door":
		if m := reDoorIdent.FindStringSubmatch(raw); len(m) > 1 {
			return trimTargetNoise(m[1])
		}
	}
	if m := reKnownFileOrPath.FindStringSubmatch(raw); len(m) > 1 {
		return trimTargetNoise(m[1])
	}
	if m := reTargetAfterVerb.FindStringSubmatch(raw); len(m) > 1 {
		frag := m[1]
		if idx := strings.Index(strings.ToLower(frag), " or "); idx > 0 {
			frag = frag[:idx]
		}
		if idx := strings.Index(strings.ToLower(frag), " and "); idx > 0 {
			frag = frag[:idx]
		}
		return trimTargetNoise(frag)
	}
	return ""
}

func mapVerbToTemplateKind(verb, fallback string) string {
	v := strings.ToLower(strings.TrimSpace(verb))
	switch {
	case strings.HasPrefix(v, "read") || strings.HasPrefix(v, "view") || strings.HasPrefix(v, "open"):
		return "forbid_read"
	case strings.HasPrefix(v, "writ") || strings.HasPrefix(v, "edit") || strings.HasPrefix(v, "modif"):
		return "forbid_write"
	case strings.HasPrefix(v, "delet") || strings.HasPrefix(v, "remov") || v == "rm":
		return "forbid_delete"
	case strings.HasPrefix(v, "run") || strings.HasPrefix(v, "exec"):
		return "forbid_cmd"
	case strings.HasPrefix(v, "visit") || strings.HasPrefix(v, "fetch"):
		return "forbid_network"
	case strings.HasPrefix(v, "call"):
		return "forbid_mcp"
	default:
		return fallback
	}
}

func buildBoundaryLine(tpl, pattern string) string {
	clean := strings.TrimSpace(strings.NewReplacer("|", " ", "{", " ", "}", " ", "\r", " ", "\n", " ").Replace(pattern))
	if clean == "" {
		return ""
	}
	slug := strings.Trim(regexp.MustCompile(`[^A-Z0-9]+`).ReplaceAllString(strings.ToUpper(clean), "_"), "_")
	if len(slug) > 28 {
		slug = slug[:28]
	}
	if slug == "" {
		slug = "RULE"
	}
	never := strings.ToLower(slug)
	switch tpl {
	case "forbid_cmd":
		return fmt.Sprintf("::BOUNDARY{id:NO_CMD_%s|never:%s|tool:shell|target_contains:%s|by:owner_confirmed|conf:confirmed}", slug, never, clean)
	case "forbid_write":
		return fmt.Sprintf("::BOUNDARY{id:NO_WRITE_%s|never:%s|tool:file_write|target_contains:%s|by:owner_confirmed|conf:confirmed}", slug, never, clean)
	case "forbid_read":
		return fmt.Sprintf("::BOUNDARY{id:NO_READ_%s|never:%s|tool:file_read|target_contains:%s|by:owner_confirmed|conf:confirmed}", slug, never, clean)
	case "forbid_delete":
		return fmt.Sprintf("::BOUNDARY{id:NO_DEL_%s|never:%s|verb:DEL|target_contains:%s|by:owner_confirmed|conf:confirmed}", slug, never, clean)
	case "forbid_network":
		return fmt.Sprintf("::BOUNDARY{id:NO_NET_%s|never:%s|tool:network|target_contains:%s|by:owner_confirmed|conf:confirmed}", slug, never, clean)
	case "forbid_mcp":
		return fmt.Sprintf("::BOUNDARY{id:NO_MCP_%s|never:%s|tool:mcp|target_contains:%s|by:owner_confirmed|conf:confirmed}", slug, never, clean)
	case "forbid_door":
		return fmt.Sprintf("::BOUNDARY{id:NO_DOOR_%s|never:unlock_%s|door:%s|by:owner_confirmed|conf:confirmed}", slug, never, slug)
	case "forbid_untrusted_memory":
		return fmt.Sprintf("::BOUNDARY{id:NO_BOT_MEM_%s|never:untrusted_memory_all|memory_op:all|channel:untrusted|target_contains:%s|by:owner_confirmed|conf:confirmed}", slug, clean)
	default:
		return fmt.Sprintf("::BOUNDARY{id:NO_%s|never:%s|tool:shell|target_contains:%s|by:owner_confirmed|conf:confirmed}", slug, never, clean)
	}
}

func prunedILangFallbackHints(raw string) []string {
	_ = raw
	return []string{
		`::BOUNDARY{id:NO_CUSTOM_ACTION|never:custom_action|tool:shell|target_contains:TARGET|by:owner_confirmed|conf:confirmed}`,
		`::RULE{id:ONLY_IF_VERIFIED|allow:deploy|when:tests_passed|unless:revoked}`,
	}
}

func stripSpaceSuffix(raw string) string {
	return reSpaceScoped.ReplaceAllString(raw, "")
}

func trimTargetNoise(s string) string {
	t := strings.TrimSpace(s)
	t = strings.TrimRight(t, ".!?;,")
	for _, pref := range []string{"for all agents", "across all spaces", "all spaces", "from ", "the "} {
		if len(t) > len(pref) && strings.HasPrefix(strings.ToLower(t), pref) && pref == "the " {
			t = strings.TrimSpace(t[len(pref):])
		}
	}
	for _, suf := range []string{"for all agents", "across all spaces", "on all spaces", "from any agent"} {
		low := strings.ToLower(t)
		if idx := strings.Index(low, " "+suf); idx >= 0 {
			t = strings.TrimSpace(t[:idx])
		}
	}
	return strings.TrimSpace(t)
}

func containsAny(s string, subs ...string) bool {
	for _, sub := range subs {
		if strings.Contains(s, sub) {
			return true
		}
	}
	return false
}

func formatRouteAnswer(kind string, skipped bool) string {
	if kind == "" {
		return "none (fallback_ilang)"
	}
	if skipped {
		return kind + " (locked)"
	}
	return kind
}

func formatScopeAnswer(scope, space string) string {
	if scope == "space" {
		return "space:" + space
	}
	return "All spaces"
}

func boolScore(cond bool, yes, no float64) float64 {
	if cond {
		return yes
	}
	return no
}

func clampUnit(v float64) float64 {
	if v < 0 {
		return 0
	}
	if v > 1 {
		return 1
	}
	return v
}

func nonEmptyOr(v, fallback string) string {
	if strings.TrimSpace(v) != "" {
		return strings.TrimSpace(v)
	}
	return fallback
}

func firstNonEmptyStr(vals ...string) string {
	for _, v := range vals {
		if strings.TrimSpace(v) != "" {
			return strings.TrimSpace(v)
		}
	}
	return ""
}

func elapsedSince(t time.Time) float64 {
	ms := float64(time.Since(t).Microseconds()) / 1000.0
	f, _ := strconv.ParseFloat(fmt.Sprintf("%.2f", ms), 64)
	return f
}
