package studio

import (
	"fmt"
	"slices"
	"strings"

	"github.com/kryptokrates/nektar-core/core"
	"github.com/kryptokrates/nektar/internal/ilangpack"
)

// RuleBoundaryProbe is an auto-generated live wire test chip tailored to a rule's boundaries.
type RuleBoundaryProbe struct {
	ID    string        `json:"id"`
	Label string        `json:"label"`
	Kind  string        `json:"kind"`
	Event RuleEvalEvent `json:"event"`
}

// BuildRuleBoundaryProbes deterministically synthesizes 3-4 boundary probes from spec.
func BuildRuleBoundaryProbes(spec ilangpack.UniversalRuleSpec, defaultSpace string) []RuleBoundaryProbe {
	sp := nonEmpty(spec.Space, nonEmpty(defaultSpace, "personal"))
	actor := "claude"
	switch {
	case spec.SubjectScope == "untrusted_channels":
		actor = "untrusted"
	case spec.SubjectScope == "agent" && len(spec.Agents) > 0:
		actor = spec.Agents[0]
	}
	baseEv := RuleEvalEvent{
		Actor: actor, Space: sp, Zone: "context",
		LocalMin: 840, UTCMin: 840, AgentAgeSec: 86400, GitBranch: "main",
		Untrusted: spec.SubjectScope == "untrusted_channels",
	}

	var flipLabel string
	var flipFn func(ev *RuleEvalEvent)
	if len(spec.ConditionGroups) > 0 {
		for _, c := range spec.ConditionGroups[0].All {
			applyMatchingCondition(&baseEv, c, &flipLabel, &flipFn)
		}
	}

	matchTarget, boundaryTarget, boundaryLabel := pickProbeTargets(spec, sp, &baseEv)
	baseEv.Target = matchTarget

	probes := []RuleBoundaryProbe{{ID: "match", Label: shortProbeLabel(baseEv.Actor, matchTarget), Kind: "match", Event: baseEv}}
	if boundaryTarget != "" {
		bEv := baseEv
		bEv.Target = boundaryTarget
		probes = append(probes, RuleBoundaryProbe{ID: "boundary", Label: boundaryLabel, Kind: "boundary", Event: bEv})
	}
	if flipFn != nil && flipLabel != "" {
		fEv := baseEv
		flipFn(&fEv)
		probes = append(probes, RuleBoundaryProbe{ID: "off_cond", Label: flipLabel, Kind: "off_cond", Event: fEv})
	}
	if len(probes) < 4 {
		altEv := baseEv
		if spec.SubjectScope == "all_agents" && actor != "hermes" {
			altEv.Actor = "hermes"
			probes = append(probes, RuleBoundaryProbe{ID: "posture", Label: "Hermes (Strict)", Kind: "posture", Event: altEv})
		} else {
			altEv.Actor, altEv.Untrusted = "owner", false
			probes = append(probes, RuleBoundaryProbe{ID: "owner", Label: "Owner (exempt)", Kind: "posture", Event: altEv})
		}
	}
	return probes
}

func applyMatchingCondition(ev *RuleEvalEvent, c ilangpack.UniversalCondition, flipLbl *string, flipFn *func(*RuleEvalEvent)) {
	eff := ilangpack.EffectiveOp(c.Op, c.Negated)
	switch c.Kind {
	case "time_window":
		applyTimeWindowCondition(ev, c.Value, eff, flipLbl, flipFn)
	case "agent_age":
		applyAgentAgeCondition(ev, c.Seconds, eff, flipLbl, flipFn)
	case "runtime_state":
		applyRuntimeCondition(ev, c, flipLbl, flipFn)
	case "fragment_attr":
		if c.Field == "tainted" {
			ev.Tainted = eff != "neq" && !strings.EqualFold(c.Value, "false")
		} else if c.Field == "tag" && eff != "neq" {
			ev.Tag = c.Value
		}
	}
}

func applyTimeWindowCondition(ev *RuleEvalEvent, val, eff string, flipLbl *string, flipFn *func(*RuleEvalEvent)) {
	st, en, _, ok := ilangpack.ParseTimeWindowValue(val)
	if !ok {
		return
	}
	inMin, outMin := (st+30)%1440, (en+60)%1440
	if eff == "neq" {
		inMin, outMin = outMin, inMin
	}
	ev.LocalMin, ev.UTCMin = inMin, inMin
	if *flipFn == nil {
		*flipLbl = fmt.Sprintf("Off-window %02d:%02d", outMin/60, outMin%60)
		*flipFn = func(e *RuleEvalEvent) { e.LocalMin, e.UTCMin = outMin, outMin }
	}
}

func applyAgentAgeCondition(ev *RuleEvalEvent, sec int64, eff string, flipLbl *string, flipFn *func(*RuleEvalEvent)) {
	if eff == "lt" || eff == "le" {
		ev.AgentAgeSec = max(int64(10), sec/2)
		if *flipFn == nil {
			*flipLbl = "Mature key (24h)"
			*flipFn = func(e *RuleEvalEvent) { e.AgentAgeSec = sec + 86400 }
		}
		return
	}
	ev.AgentAgeSec = sec + 60
	if *flipFn == nil {
		*flipLbl = "Fresh key (10s)"
		*flipFn = func(e *RuleEvalEvent) { e.AgentAgeSec = 10 }
	}
}

func applyRuntimeCondition(ev *RuleEvalEvent, c ilangpack.UniversalCondition, flipLbl *string, flipFn *func(*RuleEvalEvent)) {
	neg := c.Negated || c.Op == "neq"
	switch c.Field {
	case "git_branch":
		if neg {
			ev.GitBranch = "feature/dev"
			return
		}
		ev.GitBranch = nonEmpty(c.Value, "main")
		if *flipFn == nil {
			*flipLbl = "branch: feature/dev"
			*flipFn = func(e *RuleEvalEvent) { e.GitBranch = "feature/dev" }
		}
	case "untrusted_channel":
		ev.Untrusted = !neg
		if *flipFn == nil {
			*flipLbl = studioPick(ev.Untrusted, "Local IDE", "Web / DM")
			*flipFn = func(e *RuleEvalEvent) { e.Untrusted = !e.Untrusted }
		}
	case "unattended":
		ev.Unattended = !neg
	case "quorum_signed":
		ev.QuorumSigned = !neg
	case "no_funds":
		ev.NoFunds = !neg
	case "prior_call":
		if !neg {
			ev.PriorCall = c.Value
		}
	}
}

func pickProbeTargets(spec ilangpack.UniversalRuleSpec, sp string, ev *RuleEvalEvent) (string, string, string) {
	switch spec.ActionScope {
	case "spend":
		ev.ActionScope, ev.ActionClass = "spend", "spend"
		ev.Currency = nonEmpty(spec.Currency, "sats")
		ev.Amount = max(int64(1), spec.LimitAmount+100)
		matchTgt := fmt.Sprintf("%d %s", ev.Amount, ev.Currency)
		if spec.LimitAmount > 1 {
			b := fmt.Sprintf("%d %s", spec.LimitAmount-1, ev.Currency)
			return matchTgt, b, fmt.Sprintf("Under cap (%s)", b)
		}
		return matchTgt, "", ""
	case "doors":
		return pickDoorProbeTargets(spec, sp, ev)
	case "memory_ops":
		ev.ActionScope, ev.ActionClass = "memory_ops", "memory_write"
		if len(spec.Classes) > 0 {
			ev.ActionClass = spec.Classes[0]
		}
		if len(spec.Targets) > 0 && spec.Targets[0].Pattern != "" && spec.Targets[0].Pattern != "*" {
			return spec.Targets[0].Pattern, "", ""
		}
		return "notes/plan.md", "", ""
	case "all_agent_tools":
		ev.ActionScope, ev.ActionClass = "tool_classes", "shell"
		return "git status", "", ""
	default:
		return pickToolProbeTargets(spec, ev)
	}
}

func pickDoorProbeTargets(spec ilangpack.UniversalRuleSpec, sp string, ev *RuleEvalEvent) (matchTgt, boundTgt, boundLbl string) {
	ev.ActionScope, ev.ActionClass = "doors", "door_unlock"
	pat := "*"
	var excls []string
	if len(spec.Targets) > 0 {
		pat = nonEmpty(spec.Targets[0].Pattern, "*")
		excls = spec.Targets[0].Exclusions
	}
	v, parsed, isSub, isAll := core.SplitVaultURIOrDoorPattern(pat)
	if v != "" {
		ev.Space, sp = v, v
	}
	switch {
	case isAll:
		matchTgt = fmt.Sprintf("bsecret://%s/aws/prod/STRIPE_KEY", sp)
	case isSub:
		matchTgt = fmt.Sprintf("bsecret://%s/%s/STRIPE_KEY", sp, parsed)
		boundTgt = fmt.Sprintf("bsecret://%s/%s_test/STRIPE_KEY", sp, parsed)
		boundLbl = fmt.Sprintf("Sibling %s_test/*", parsed)
	default:
		matchTgt = fmt.Sprintf("bsecret://%s/%s", sp, nonEmpty(parsed, "STRIPE_KEY"))
	}
	if len(excls) > 0 {
		ex := strings.TrimSpace(excls[0])
		if isSub && !strings.Contains(ex, "/") {
			boundTgt = fmt.Sprintf("bsecret://%s/%s/%s", sp, parsed, core.NormalizeDoorIdentifier(ex))
		} else {
			boundTgt = fmt.Sprintf("bsecret://%s/%s", sp, nonEmpty(core.NormalizeDoorPath(ex), ex))
		}
		boundLbl = "Except: " + ex
	}
	return
}

func pickToolProbeTargets(spec ilangpack.UniversalRuleSpec, ev *RuleEvalEvent) (matchTgt, boundTgt, boundLbl string) {
	ev.ActionScope, ev.ActionClass = "tool_classes", "shell"
	if len(spec.Classes) > 0 {
		ev.ActionClass = spec.Classes[0]
	}
	pat := "git push --force"
	var excls []string
	if len(spec.Targets) > 0 {
		pat = nonEmpty(spec.Targets[0].Pattern, "*")
		excls = spec.Targets[0].Exclusions
	}
	if pat == "*" {
		pat = studioPick(ev.ActionClass == "shell", "git status", ".env")
	}
	matchTgt = pat
	switch {
	case len(excls) > 0:
		boundTgt, boundLbl = excls[0], "Except: "+excls[0]
	case ev.ActionClass == "shell":
		boundTgt, boundLbl = "echo ok && "+pat, "Compound && bypass"
	case strings.Contains(pat, ".env"):
		boundTgt, boundLbl = ".env.example", "Sibling .env.example"
	}
	return
}

func shortProbeLabel(actor, target string) string {
	t := strings.TrimPrefix(target, "bsecret://")
	if len(t) > 22 {
		t = "…" + t[len(t)-21:]
	}
	return fmt.Sprintf("%s: %s", actor, t)
}

// AnalyzeAllowGrantDraft validates and previews an AST-safe `allow_tool` Proven Grant via snap.CompileGrant.
func AnalyzeAllowGrantDraft(g ilangpack.AllowGrantView, snap StudioSnapshot, events []RuleEvalEvent, fallbackNow int64) RuleAnalysisResult {
	res := RuleAnalysisResult{OK: true, Zone: "context", Effect: "allow_proven", Issues: []RuleLintIssue{}, Impact: RuleImpactSummary{Rows: []RuleImpactRow{}}}
	g.Agent = nonEmpty(ilangpack.NormalizeAgentName(g.Agent), strings.ToLower(strings.TrimSpace(g.Agent)))
	g.ToolClass = strings.ToLower(strings.TrimSpace(g.ToolClass))
	if g.Agent == "" || g.Agent == "all" || g.Agent == "all_agents" || g.Agent == "untrusted" {
		res.Valid = false
		res.FixHint = "Pick one specific trusted agent (e.g. Hermes or Claude) for a Proven Grant."
		res.Issues = append(res.Issues, RuleLintIssue{Level: "error", Code: "grant_requires_agent", Message: res.FixHint})
		return res
	}
	if snap.CompileGrant == nil {
		res.Valid = false
		res.FixHint = "Proven Grant compiler unavailable."
		res.Issues = append(res.Issues, RuleLintIssue{Level: "error", Code: "grant_compiler_missing", Message: res.FixHint})
		return res
	}
	clauses, normPrefix, err := snap.CompileGrant(g)
	if err != nil {
		res.Valid, res.FixHint = false, err.Error()
		res.Issues = append(res.Issues, RuleLintIssue{Level: "error", Code: "grant_invalid_prefix", Message: err.Error()})
		return res
	}
	g.Prefix = normPrefix
	res.Valid = true
	res.AllowGrant = &g
	res.Title = fmt.Sprintf("Proven grant: %s → %s (%s)", g.Agent, g.Prefix, g.ToolClass)
	res.MangleClauses = clauses
	res.ILangSource = strings.Join(clauses, "\n")
	where := "across all Spaces"
	if g.Space != "" && g.Space != "safety" {
		where = fmt.Sprintf(`in Space "%s"`, g.Space)
	}
	res.PlainEnglish = fmt.Sprintf(`PROVEN GRANT for %s to run %s prefix "%s" %s. AST-validated safe prefix; never overrides locked Public Core Locks.`, g.Agent, g.ToolClass, g.Prefix, where)

	for _, it := range snap.Overview {
		if !it.Enabled || (it.FirewallLayer != "lock" && !strings.EqualFold(it.Zone, "public")) {
			continue
		}
		if slices.ContainsFunc(it.Lanes, func(ln ilangpack.ExplorerLane) bool {
			t := strings.ToLower(strings.TrimSpace(ln.Target))
			return t != "" && (strings.Contains(strings.ToLower(g.Prefix), t) || strings.Contains(t, strings.ToLower(g.Prefix)))
		}) {
			res.Issues = append(res.Issues, RuleLintIssue{Level: "warn", Code: "public_override_conflict", Message: fmt.Sprintf(`Monotonicity note: locked Public rule "%s" still blocks matching targets.`, it.Title)})
			break
		}
	}

	sp := nonEmpty(g.Space, nonEmpty(snap.Space, "personal"))
	res.Probes = []RuleBoundaryProbe{
		{ID: "match", Label: fmt.Sprintf("%s: %s", g.Agent, g.Prefix), Kind: "match", Event: RuleEvalEvent{Actor: g.Agent, ActionScope: "tool_classes", ActionClass: g.ToolClass, Target: g.Prefix, Space: sp, LocalMin: 840, UTCMin: 840, AgentAgeSec: 86400}},
		{ID: "compound", Label: "Compound && smuggling", Kind: "boundary", Event: RuleEvalEvent{Actor: g.Agent, ActionScope: "tool_classes", ActionClass: "shell", Target: g.Prefix + " && cat .env", Space: sp, LocalMin: 840, UTCMin: 840, AgentAgeSec: 86400}},
		{ID: "other_bot", Label: "Other Strict bot (openclaw)", Kind: "posture", Event: RuleEvalEvent{Actor: studioPick(g.Agent == "openclaw", "hermes", "openclaw"), ActionScope: "tool_classes", ActionClass: g.ToolClass, Target: g.Prefix, Space: sp, LocalMin: 840, UTCMin: 840, AgentAgeSec: 86400}},
	}
	if len(events) > 0 {
		extra := &StudioEvalCandidate{ID: "_draft_grant", Title: res.Title, Zone: "context", Effect: "allow_proven", Source: "draft", LawRules: clauses}
		res.Impact = computeStudioImpact(snap, events, fallbackNow, extra)
	}
	return res
}
