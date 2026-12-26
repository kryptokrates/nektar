package studio

import (
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/kryptokrates/nektar-core/core"
	"github.com/kryptokrates/nektar/internal/ilangpack"
	"github.com/kryptokrates/nektar/internal/reasoning"
	"github.com/kryptokrates/nektar/internal/render"
)

// RuleEvalEvent describes one normalized tool, memory, secret-door, or spend event.
type RuleEvalEvent struct {
	ID           string `json:"id,omitempty"`
	AtUnix       int64  `json:"atUnix,omitempty"`
	LocalMin     int    `json:"localMin"`
	UTCMin       int    `json:"utcMin"`
	Actor        string `json:"actor"`
	ActionScope  string `json:"actionScope,omitempty"`
	ActionClass  string `json:"actionClass"`
	Target       string `json:"target"`
	Space        string `json:"space,omitempty"`
	Zone         string `json:"zone,omitempty"`
	AgentAgeSec  int64  `json:"agentAgeSec"`
	Untrusted    bool   `json:"untrusted,omitempty"`
	Unattended   bool   `json:"unattended,omitempty"`
	GitBranch    string `json:"gitBranch,omitempty"`
	Tainted      bool   `json:"tainted,omitempty"`
	Tag          string `json:"tag,omitempty"`
	QuorumSigned bool   `json:"quorumSigned,omitempty"`
	NoFunds      bool   `json:"noFunds,omitempty"`
	Amount       int64  `json:"amount,omitempty"`
	Currency     string `json:"currency,omitempty"`
	PriorCall    string `json:"priorCall,omitempty"`
}

// RuleLintIssue is a pre-Save static or cross-rule diagnostic surfaced by AnalyzeRuleDraft.
type RuleLintIssue struct {
	Level   string `json:"level"`
	Code    string `json:"code"`
	Message string `json:"message"`
}

// RuleImpactRow captures one logged event's verdict before and after applying a candidate rule.
type RuleImpactRow struct {
	Event       RuleEvalEvent `json:"event"`
	Before      string        `json:"before"`
	After       string        `json:"after"`
	Changed     bool          `json:"changed"`
	AfterReason string        `json:"afterReason,omitempty"`
}

// RuleImpactSummary aggregates observe-first replay counts for a candidate rule.
type RuleImpactSummary struct {
	Total         int             `json:"total"`
	Changed       int             `json:"changed"`
	NewlyDenied   int             `json:"newlyDenied"`
	NewlyApproval int             `json:"newlyApproval"`
	NewlyAllowed  int             `json:"newlyAllowed"`
	Rows          []RuleImpactRow `json:"rows"`
}

// RuleAnalysisResult bundles schema validation, lint diagnostics, previews, boundary probes, and impact replay.
type RuleAnalysisResult struct {
	OK            bool                         `json:"ok"`
	Valid         bool                         `json:"valid"`
	Title         string                       `json:"title,omitempty"`
	Zone          string                       `json:"zone,omitempty"`
	Effect        string                       `json:"effect,omitempty"`
	FixHint       string                       `json:"fixHint,omitempty"`
	Issues        []RuleLintIssue              `json:"issues"`
	PlainEnglish  string                       `json:"plainEnglish,omitempty"`
	Explained     []render.RuleExplanation     `json:"explained,omitempty"`
	MangleClauses []string                     `json:"mangleClauses,omitempty"`
	ILangSource   string                       `json:"ilangSource,omitempty"`
	Spec          *ilangpack.UniversalRuleSpec `json:"spec,omitempty"`
	AllowGrant    *ilangpack.AllowGrantView    `json:"allowGrant,omitempty"`
	Probes        []RuleBoundaryProbe          `json:"probes,omitempty"`
	Impact        RuleImpactSummary            `json:"impact"`
}

// StudioEventAtoms carries Mangle ground facts and goal predicates compiled from one RuleEvalEvent.
type StudioEventAtoms struct {
	Actor          string
	Space          string
	ActionScope    string
	ActionClass    string
	QueryAtom      string
	ProhibAtom     string
	ApprovalAtom   string
	AllowAtom      string
	ProvenToolAtom string
	ReqFacts       []string
	EnvFacts       []string
	IsOwner        bool
	NowUnix        int64
	PolicyAction   string
	ContextAttrs   map[string]string
}

func nonEmpty(v, fallback string) string {
	if s := strings.TrimSpace(v); s != "" {
		return s
	}
	return fallback
}

func slugAlphaNum(s string) string {
	var b strings.Builder
	lastDash := false
	for _, r := range strings.ToLower(strings.TrimSpace(s)) {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') {
			b.WriteRune(r)
			lastDash = false
		} else if !lastDash && b.Len() > 0 && (r == '-' || r == '_' || r == ' ' || r == '/') {
			b.WriteByte('-')
			lastDash = true
		}
	}
	return strings.Trim(b.String(), "-")
}

func defaultStrictAgent(raw string) bool {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "claude", "claude-code", "cursor", "codex", "codex-cli", "gemini", "gemini-cli", "antigravity", "agy", "owner":
		return false
	default:
		return true
	}
}

// NormalizeStudioEvent normalizes missing scope, clock, and actor fields deterministically.
func NormalizeStudioEvent(ev RuleEvalEvent, fallbackNow int64) RuleEvalEvent {
	out := ev
	out.Actor = nonEmpty(strings.ToLower(strings.TrimSpace(out.Actor)), "claude")
	out.Space = nonEmpty(out.Space, "personal")
	out.Zone = ilangpack.UniversalRuleZoneName(out.Zone)
	out.ActionClass = nonEmpty(strings.ToLower(strings.TrimSpace(out.ActionClass)), "shell")
	if out.ActionScope == "" {
		out.ActionScope = inferActionScope(out.ActionClass)
	}
	if out.ActionScope == "spend" {
		out.ActionClass = "spend"
		out.Currency = nonEmpty(strings.ToLower(strings.TrimSpace(out.Currency)), "sats")
	}
	if out.AtUnix <= 0 {
		out.AtUnix = max(int64(1), fallbackNow)
	}
	if out.LocalMin < 0 || out.LocalMin >= 1440 {
		out.LocalMin = 0
	}
	if out.UTCMin < 0 || out.UTCMin >= 1440 {
		out.UTCMin = out.LocalMin
	}
	if out.AgentAgeSec < 0 {
		out.AgentAgeSec = 0
	}
	if out.Target == "" && out.ActionScope == "spend" {
		out.Target = fmt.Sprintf("%d %s", out.Amount, out.Currency)
	}
	return out
}

func inferActionScope(cls string) string {
	switch {
	case cls == "spend":
		return "spend"
	case cls == "door_unlock":
		return "doors"
	case strings.HasPrefix(cls, "memory_"):
		return "memory_ops"
	default:
		return "tool_classes"
	}
}

// BuildStudioEventAtoms converts a RuleEvalEvent into canonical Mangle facts and goal atoms.
func BuildStudioEventAtoms(raw RuleEvalEvent, fallbackNow int64) StudioEventAtoms {
	ev := NormalizeStudioEvent(raw, fallbackNow)
	out := StudioEventAtoms{
		Actor: ev.Actor, Space: ev.Space, ActionScope: ev.ActionScope, ActionClass: ev.ActionClass,
		IsOwner: ev.Actor == "owner", NowUnix: ev.AtUnix,
		ContextAttrs: map[string]string{"gate_harness": ev.Actor, "gate_tool_class": ev.ActionClass, "gate_target": ev.Target},
	}
	populateStudioGoalAtoms(&out, ev)
	out.ReqFacts = []string{out.QueryAtom}
	appendStudioEnvFacts(&out, ev)
	return out
}

func populateStudioGoalAtoms(out *StudioEventAtoms, ev RuleEvalEvent) {
	qActor, qTarget, qSpace := strconv.Quote(ev.Actor), strconv.Quote(ev.Target), strconv.Quote(ev.Space)
	switch ev.ActionScope {
	case "doors":
		explicitVault, parsedDoor, _, isAll := core.SplitVaultURIOrDoorPattern(ev.Target)
		vName := nonEmpty(explicitVault, nonEmpty(strings.ToLower(strings.TrimSpace(ev.Space)), "personal"))
		doorIdent := parsedDoor
		if isAll || doorIdent == "" || doorIdent == "*" {
			doorIdent = nonEmpty(core.NormalizeDoorPath(ev.Target), "STRIPE_KEY")
		}
		qVault, qDoor := strconv.Quote(vName), strconv.Quote(doorIdent)
		out.QueryAtom = fmt.Sprintf(`req_door_unlock(%s, %s, %s)`, qActor, qVault, qDoor)
		out.ProhibAtom = fmt.Sprintf(`forbid_door(%s, %s, %s)`, qActor, qVault, qDoor)
		out.ApprovalAtom = fmt.Sprintf(`require_door_approval(%s, %s, %s)`, qActor, qVault, qDoor)
		out.AllowAtom = fmt.Sprintf(`context_allow_door(%s, %s, %s)`, qActor, qVault, qDoor)
		out.PolicyAction = "door_unlock"
	case "spend":
		qCur := strconv.Quote(ev.Currency)
		out.QueryAtom = fmt.Sprintf(`req_spend(%s, %s, %d)`, qActor, qCur, ev.Amount)
		out.ProhibAtom = fmt.Sprintf(`forbid_spend(%s, %s, %d)`, qActor, qCur, ev.Amount)
		out.AllowAtom = fmt.Sprintf(`context_allow_spend(%s, %s, %d)`, qActor, qCur, ev.Amount)
		out.PolicyAction = "spend"
	case "memory_ops":
		qOp := strconv.Quote(strings.TrimPrefix(ev.ActionClass, "memory_"))
		out.QueryAtom = fmt.Sprintf(`req_memory_op(%s, %s, %s, %s)`, qOp, qActor, qSpace, qTarget)
		out.ProhibAtom = fmt.Sprintf(`forbid_memory_op(%s, %s, %s, %s)`, qOp, qActor, qSpace, qTarget)
		out.AllowAtom = fmt.Sprintf(`context_allow_memory_op(%s, %s, %s, %s)`, qOp, qActor, qSpace, qTarget)
		out.PolicyAction = ev.ActionClass
	default:
		qCls := strconv.Quote(ev.ActionClass)
		out.QueryAtom = fmt.Sprintf(`req_tool(%s, %s, %s)`, qActor, qCls, qTarget)
		out.ProhibAtom = fmt.Sprintf(`forbid_tool(%s, %s, %s)`, qActor, qCls, qTarget)
		out.AllowAtom = fmt.Sprintf(`context_allow_tool(%s, %s, %s)`, qActor, qCls, qTarget)
		out.ProvenToolAtom = fmt.Sprintf(`allow_tool(%s, %s, %s)`, qActor, qCls, qTarget)
		out.PolicyAction = ev.ActionClass
	}
}

func appendStudioEnvFacts(out *StudioEventAtoms, ev RuleEvalEvent) {
	qActor, qSpace := strconv.Quote(ev.Actor), strconv.Quote(ev.Space)
	regUnix := max(int64(1), ev.AtUnix-ev.AgentAgeSec)
	if out.IsOwner {
		out.EnvFacts = append(out.EnvFacts, `agent("owner", "owner", 0, 100)`, `agent_principal_type("owner", "Owner")`)
	} else {
		out.EnvFacts = append(out.EnvFacts, fmt.Sprintf(`agent(%s, %s, %d, 25)`, qActor, qActor, regUnix), fmt.Sprintf(`agent_principal_type(%s, "Agent")`, qActor))
	}
	out.EnvFacts = append(out.EnvFacts, fmt.Sprintf("request_unix(%d)", ev.AtUnix), fmt.Sprintf("request_local_minute(%d)", ev.LocalMin), fmt.Sprintf("request_utc_minute(%d)", ev.UTCMin))
	if ev.Untrusted {
		out.EnvFacts = append(out.EnvFacts, fmt.Sprintf(`untrusted_channel(%s)`, qActor))
	}
	if ev.Unattended {
		out.EnvFacts = append(out.EnvFacts, `runtime_ctx("unattended", "true")`)
		out.ContextAttrs["unattended"] = "true"
	}
	if ev.QuorumSigned {
		out.EnvFacts = append(out.EnvFacts, `runtime_ctx("quorum_signed", "true")`)
		out.ContextAttrs["quorum_signed"] = "true"
	}
	if ev.NoFunds {
		out.EnvFacts = append(out.EnvFacts, `runtime_ctx("no_funds", "true")`)
		out.ContextAttrs["no_funds"] = "true"
	}
	if br := strings.TrimSpace(ev.GitBranch); br != "" {
		out.EnvFacts = append(out.EnvFacts, fmt.Sprintf(`runtime_ctx("gate_git_branch", %s)`, strconv.Quote(br)))
		out.ContextAttrs["gate_git_branch"] = br
	}
	if pc := strings.TrimSpace(ev.PriorCall); pc != "" {
		out.EnvFacts = append(out.EnvFacts, fmt.Sprintf(`prior_call(%s)`, strconv.Quote(pc)))
	}
	if ev.Tainted {
		out.EnvFacts = append(out.EnvFacts, fmt.Sprintf(`fragment(%s, 1, %s, "general", "agent", "true", %d)`, qSpace, strconv.Quote(ev.Zone), max(int64(1), ev.AtUnix-60)))
	}
	if tg := strings.TrimSpace(ev.Tag); tg != "" {
		out.EnvFacts = append(out.EnvFacts, fmt.Sprintf(`fragment_tag(%s, 1, %s)`, qSpace, strconv.Quote(tg)))
	}
}

// AnalyzeRuleDraft validates a UniversalRuleSpec, compiles Mangle clauses and plain-English preview,
// generates boundary probes, and flags Public monotonicity override conflicts and shadowed rules.
func AnalyzeRuleDraft(raw ilangpack.UniversalRuleSpec, existing []ilangpack.UnifiedRuleItem, events []RuleEvalEvent) RuleAnalysisResult {
	res := RuleAnalysisResult{OK: true, Issues: []RuleLintIssue{}, Impact: RuleImpactSummary{Rows: []RuleImpactRow{}}}
	specIn := raw
	specIn.IsRule = true

	norm, fixHint, vErr := ilangpack.ValidateUniversalRuleSpec(specIn)
	if vErr != nil {
		res.Valid, res.FixHint = false, fixHint
		res.Issues = append(res.Issues, RuleLintIssue{Level: "error", Code: "schema_invalid", Message: vErr.Error()})
		return res
	}
	if norm.Zone == "public" && norm.Effect == "allow" {
		res.Valid = false
		res.FixHint = "Switch Strength to Context (reversible) for Allow exceptions."
		res.Issues = append(res.Issues, RuleLintIssue{Level: "error", Code: "allow_in_public", Message: "Allow exceptions belong in Context (reversible) — Public holds immutable base bans only."})
		return res
	}

	card, cHint, cErr := ilangpack.CompileUniversalRule(norm, ilangpack.CompileSpecOptions{DefaultSpace: norm.Space, Lang: "en", Backend: "UniversalSchema (guided)"})
	if cErr != nil || card == nil {
		msg := "rule failed to compile"
		if cErr != nil {
			msg = cErr.Error()
		}
		res.Valid, res.FixHint = false, cHint
		res.Issues = append(res.Issues, RuleLintIssue{Level: "error", Code: "compile_error", Message: msg})
		return res
	}

	res.Valid = true
	res.Title, res.Zone, res.Effect, res.Spec = card.Title, card.Zone, norm.Effect, &norm
	res.Explained, res.MangleClauses, res.ILangSource = card.ExplainedRules, card.LawRules, card.ILangSource
	res.PlainEnglish = buildPlainEnglishSummary(norm)
	res.Probes = BuildRuleBoundaryProbes(norm, norm.Space)
	res.Issues = append(res.Issues, lintCrossRuleConflicts(norm, card, existing, events)...)
	return res
}

func buildPlainEnglishSummary(s ilangpack.UniversalRuleSpec) string {
	verb := "BLOCK"
	switch s.Effect {
	case "allow":
		verb = "ALLOW exception for"
	case "require_approval":
		verb = "HOLD for your approval/OTP when"
	}
	who := "any AI agent"
	switch s.SubjectScope {
	case "untrusted_channels":
		who = "any call from an untrusted web or chat channel"
	case "agent":
		if len(s.Agents) > 0 {
			who = strings.Join(s.Agents, ", ")
		}
	}
	where := "across all Spaces"
	if s.Space != "" {
		where = fmt.Sprintf(`in Space "%s"`, s.Space)
	}
	condParts := make([]string, 0, len(s.ConditionGroups))
	for _, g := range s.ConditionGroups {
		atoms := make([]string, 0, len(g.All))
		for _, c := range g.All {
			pfx := ""
			if c.Negated {
				pfx = "NOT "
			}
			atoms = append(atoms, pfx+ilangpack.FriendlyConditionVerb(c)+" "+ilangpack.DescribeConditionShort(c))
		}
		if len(atoms) > 0 {
			condParts = append(condParts, "("+strings.Join(atoms, " AND ")+")")
		}
	}
	condTxt := " Applies unconditionally."
	if len(condParts) > 0 {
		condTxt = " Only when " + strings.Join(condParts, " OR ") + "."
	}
	zoneNote := "Stored in Context — reversible and exemptible by Context allow rules."
	switch {
	case s.Zone == "public":
		zoneNote = "Locked in Public — higher Context allow rules can never bypass this ban."
	case s.Effect == "allow":
		zoneNote = "Stored in Context — carves out reversible Context guards only; never bypasses locked Public bans."
	}
	return fmt.Sprintf("%s %s doing %s %s.%s Owner stays exempt. %s", verb, who, describeActionPlain(s), where, condTxt, zoneNote)
}

func describeActionPlain(s ilangpack.UniversalRuleSpec) string {
	switch s.ActionScope {
	case "all_agent_tools":
		return "all shell, file, network, MCP, Memory, and Vault actions"
	case "spend":
		return fmt.Sprintf("spend over %d %s", s.LimitAmount, s.Currency)
	default:
		lbl := strings.Join(s.Classes, ", ")
		if s.ActionScope == "doors" {
			lbl = "Vault secret unlock"
		}
		var tgts []string
		for _, t := range s.Targets {
			ex := ""
			if len(t.Exclusions) > 0 {
				ex = fmt.Sprintf(" (excluding %s)", strings.Join(t.Exclusions, ", "))
			}
			if t.Match == "wildcard" && t.Pattern == "*" {
				tgts = append(tgts, "anything")
			} else {
				tgts = append(tgts, fmt.Sprintf(`%s "%s"%s`, t.Match, t.Pattern, ex))
			}
		}
		return fmt.Sprintf("%s targeting %s", lbl, strings.Join(tgts, " or "))
	}
}

func lintCrossRuleConflicts(norm ilangpack.UniversalRuleSpec, card *ilangpack.TypeaheadRuleCard, existing []ilangpack.UnifiedRuleItem, events []RuleEvalEvent) []RuleLintIssue {
	var issues []RuleLintIssue
	if norm.Zone == "public" && norm.Effect != "allow" && norm.ActionScope == "all_agent_tools" {
		issues = append(issues, RuleLintIssue{Level: "warn", Code: "broad_public_ban", Message: "Broad locked Public ban: Context allow rules can never bypass it."})
	}
	if norm.Zone == "public" && norm.Effect == "require_approval" {
		issues = append(issues, RuleLintIssue{Level: "warn", Code: "approval_in_public", Message: "Approval gates are normally stored in Context so you can add scoped exceptions later."})
	}
	if norm.Effect == "allow" && norm.ActionScope == "tool_classes" &&
		(norm.SubjectScope == "untrusted_channels" || (norm.SubjectScope == "agent" && slices.ContainsFunc(norm.Agents, defaultStrictAgent))) {
		issues = append(issues, RuleLintIssue{
			Level: "info", Code: "strict_bot_needs_proven_grant",
			Message: "Context Exception clears reversible Guards; use Proven Grant (allow_tool) to give a Strict bot a PROVEN capability.",
		})
	}
	issues = append(issues, lintSubRuleReferences(norm, existing)...)
	issues = append(issues, lintExistingRuleOverlaps(norm, existing)...)
	issues = append(issues, lintAllowRecentEventMatches(norm, card, events)...)
	return issues
}

func lintSubRuleReferences(norm ilangpack.UniversalRuleSpec, existing []ilangpack.UnifiedRuleItem) []RuleLintIssue {
	var issues []RuleLintIssue
	for _, g := range norm.ConditionGroups {
		for _, c := range g.All {
			if c.Kind != "sub_rule" {
				continue
			}
			found := slices.ContainsFunc(existing, func(it ilangpack.UnifiedRuleItem) bool {
				if !it.Enabled {
					return false
				}
				slug := strings.ReplaceAll(slugAlphaNum(it.Title), "-", "_")
				return strings.EqualFold(it.ID, c.Value) || strings.EqualFold(it.CustomRuleID, c.Value) || strings.EqualFold(slug, c.Value)
			})
			if !found {
				issues = append(issues, RuleLintIssue{Level: "warn", Code: "missing_sub_rule", Message: fmt.Sprintf(`Referenced sub_rule "%s" does not match any active rule in this Space.`, c.Value)})
			}
		}
	}
	return issues
}

func lintExistingRuleOverlaps(norm ilangpack.UniversalRuleSpec, existing []ilangpack.UnifiedRuleItem) []RuleLintIssue {
	for _, it := range existing {
		if !it.Enabled || !whoCoversItem(it, norm) || !whereCoversItem(it, norm) || !targetsOverlapItem(it, norm) {
			continue
		}
		isLock := it.FirewallLayer == "lock" || strings.EqualFold(it.Zone, "public") || it.Source == "pack"
		if norm.Effect == "allow" && isLock {
			return []RuleLintIssue{{Level: "warn", Code: "public_override_conflict", Message: fmt.Sprintf(`Monotonicity conflict: locked Public rule "%s" still wins over this Context exception.`, it.Title)}}
		}
		if norm.Zone == "context" && norm.Effect == "deny" && isLock && it.HopCount <= 1 {
			return []RuleLintIssue{{Level: "info", Code: "shadowed_context_rule", Message: fmt.Sprintf(`Potentially shadowed: "%s" already blocks this unconditionally in Public.`, it.Title)}}
		}
	}
	return nil
}

func lintAllowRecentEventMatches(norm ilangpack.UniversalRuleSpec, card *ilangpack.TypeaheadRuleCard, events []RuleEvalEvent) []RuleLintIssue {
	if norm.Effect != "allow" || len(events) == 0 || len(card.LawRules) == 0 || norm.ActionScope == "spend" {
		return nil
	}
	for _, ev := range events {
		atoms := BuildStudioEventAtoms(ev, ev.AtUnix)
		if evalDryRunAtoms(card.LawRules, slices.Concat(atoms.ReqFacts, atoms.EnvFacts), atoms.AllowAtom) {
			return nil
		}
	}
	return []RuleLintIssue{{Level: "info", Code: "allow_no_recent_match", Message: "This exception did not match any recent recorded gate events."}}
}

func whoCoversItem(it ilangpack.UnifiedRuleItem, s ilangpack.UniversalRuleSpec) bool {
	itemWho := strings.ToLower(strings.TrimSpace(it.Who))
	if itemWho == "" || itemWho == "all agents" {
		return true
	}
	if s.SubjectScope == "all_agents" {
		return false
	}
	if s.SubjectScope == "untrusted_channels" {
		return strings.Contains(itemWho, "untrusted")
	}
	return slices.ContainsFunc(s.Agents, func(a string) bool {
		return strings.EqualFold(itemWho, a) || strings.Contains(itemWho, strings.ToLower(a))
	})
}

func whereCoversItem(it ilangpack.UnifiedRuleItem, s ilangpack.UniversalRuleSpec) bool {
	if it.Scope != "space" || strings.EqualFold(it.Where, "all spaces") || strings.TrimSpace(it.Where) == "" {
		return true
	}
	return s.Space != "" && strings.EqualFold(it.Where, s.Space)
}

func targetsOverlapItem(it ilangpack.UnifiedRuleItem, s ilangpack.UniversalRuleSpec) bool {
	var itemTargets []string
	for _, ln := range it.Lanes {
		if ln.State == "blocked" && strings.TrimSpace(ln.Target) != "" {
			itemTargets = append(itemTargets, strings.ToLower(strings.TrimSpace(ln.Target)))
		}
	}
	if len(itemTargets) == 0 {
		return false
	}
	if s.ActionScope == "all_agent_tools" {
		return true
	}
	for _, itT := range itemTargets {
		if itT == "*" || itT == "all_agent_tools" {
			return true
		}
		for _, t := range s.Targets {
			p := strings.ToLower(strings.TrimSpace(t.Pattern))
			if p == "*" || p == "" || strings.Contains(p, itT) || strings.Contains(itT, p) {
				return true
			}
		}
	}
	return false
}

func evalDryRunAtoms(rules, rawFacts []string, goal string) bool {
	_, ok, err := reasoning.EntailsWithProof(studioCommittedFacts(rawFacts, "__dryrun__"), studioCommittedRules(rules, "__dryrun__"), goal)
	return err == nil && ok
}

// EvaluateDraftRuleOnEvent tests whether a compiled UniversalRuleSpec's Mangle clauses match ev.
func EvaluateDraftRuleOnEvent(spec ilangpack.UniversalRuleSpec, lawRules []string, ev RuleEvalEvent) bool {
	if len(lawRules) == 0 {
		return false
	}
	atoms := BuildStudioEventAtoms(ev, ev.AtUnix)
	facts := slices.Concat(atoms.ReqFacts, atoms.EnvFacts)
	if spec.Effect == "allow" {
		return evalDryRunAtoms(lawRules, facts, atoms.AllowAtom)
	}
	if spec.Effect == "require_approval" && atoms.ApprovalAtom != "" && evalDryRunAtoms(lawRules, facts, atoms.ApprovalAtom) {
		return true
	}
	return evalDryRunAtoms(lawRules, facts, atoms.ProhibAtom)
}
