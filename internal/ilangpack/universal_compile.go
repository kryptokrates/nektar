package ilangpack

import (
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/kryptokrates/nektar/internal/reasoning"
	"github.com/kryptokrates/nektar/internal/render"
)

// CompileUniversalRule deterministically validates a DNF UniversalRuleSpec, compiles it into
// Mangle clauses (forbid_tool/3, forbid_memory_op/4, forbid_door/3 matching live door_gate.go),
// enforces owner safety exclusion on deny rules, validates stratification & monotonicity, and runs
// synthetic Mangle dry-run checks.
func CompileUniversalRule(raw UniversalRuleSpec, opts CompileSpecOptions) (*TypeaheadRuleCard, string, error) {
	spec, hint, err := ValidateUniversalRuleSpec(raw)
	if err != nil {
		return nil, hint, err
	}
	if !spec.IsRule {
		return nil, "Input is not an enforceable rule.", nil
	}
	lang := nonEmptyOr(opts.Lang, "en")
	zone := UniversalRuleZoneName(spec.Zone)
	space := spec.Space
	scope := "system"
	if space != "" {
		scope = "space"
	} else {
		space = nonEmptyOr(opts.DefaultSpace, "personal")
	}

	var helperClauses []string
	var mainClauses []string
	exclCounter := 0

	nextExclPred := func(bindAtom, pat string) string {
		exclCounter++
		pred := fmt.Sprintf("rule_excl_%d", exclCounter)
		helperClauses = append(helperClauses, fmt.Sprintf("%s(Target) :- %s, :string:contains(Target, %s).", pred, bindAtom, strconv.Quote(pat)))
		return pred
	}

	condBranches := buildDNFConditionBranches(spec)
	subjClauses := buildSubjectClauses(spec)
	var provClauses []string
	if opts.SourceFragment != nil && opts.SourceFragment.Space != "" && opts.SourceFragment.Seq > 0 && opts.SourceFragment.HDP != "" {
		provClauses = append(provClauses, fmt.Sprintf("law_source_fragment(%s, %d, %s)",
			strconv.Quote(opts.SourceFragment.Space), opts.SourceFragment.Seq, strconv.Quote(strings.ToLower(opts.SourceFragment.HDP))))
	}

	headPred := "forbid"
	if spec.Effect == "allow" {
		headPred = "context_allow"
	}
	isReversibleContext := zone == "context" && spec.Effect != "allow"

	appendClause := func(head, reqAtom string, extra []string) {
		allowGuard := ""
		if isReversibleContext {
			allowGuard = matchAllowGuardVars(head)
		}
		for _, cBody := range condBranches {
			body := make([]string, 0, 2+len(provClauses)+len(subjClauses)+len(extra)+len(cBody))
			body = append(body, reqAtom)
			body = append(body, provClauses...)
			body = append(body, subjClauses...)
			if spec.Effect != "allow" {
				body = append(body, `!agent_principal_type(Actor, "Owner")`)
			}
			if allowGuard != "" {
				body = append(body, allowGuard)
			}
			body = append(body, extra...)
			body = append(body, cBody...)
			mainClauses = append(mainClauses, fmt.Sprintf("%s :- %s.", head, strings.Join(body, ", ")))
		}
	}

	var slots []TypeaheadTargetSlot
	switch spec.ActionScope {
	case "all_agent_tools":
		if spec.Effect == "allow" {
			appendClause(`context_allow_tool(Actor, Class, Target)`, `req_tool(Actor, Class, Target)`, nil)
			appendClause(`context_allow_memory_op(Op, Actor, Space, Target)`, `req_memory_op(Op, Actor, Space, Target)`, nil)
			appendClause(`context_allow_door(Actor, Vault, Door)`, `req_door_unlock(Actor, Vault, Door)`, nil)
		} else {
			appendClause(`forbid_tool(Actor, Class, Target)`, `req_tool(Actor, Class, Target)`, nil)
			appendClause(`forbid_memory_op(Op, Actor, Space, Target)`, `req_memory_op(Op, Actor, Space, Target)`, nil)
			appendClause(`forbid_door(Actor, Vault, Door)`, `req_door_unlock(Actor, Vault, Door)`, nil)
		}
		slots = append(slots, TypeaheadTargetSlot{Kind: "all_agent_tools", Label: "All agent tools", Target: "*", Enabled: true})
	case "tool_classes":
		for _, cls := range spec.Classes {
			if memOp, ok := memoryOpName(cls); ok {
				emitMemoryOpClauses(spec, memOp, headPred, appendClause, nextExclPred, &slots)
				continue
			}
			if cls == "door_unlock" {
				emitDoorClauses(spec, headPred, appendClause, nextExclPred, &slots)
				continue
			}
			emitToolClassClauses(spec, cls, headPred, appendClause, nextExclPred, &slots)
		}
	case "memory_ops":
		for _, cls := range spec.Classes {
			memOp, ok := memoryOpName(cls)
			if !ok {
				memOp = strings.TrimPrefix(cls, "memory_")
			}
			emitMemoryOpClauses(spec, memOp, headPred, appendClause, nextExclPred, &slots)
		}
	case "doors":
		emitDoorClauses(spec, headPred, appendClause, nextExclPred, &slots)
	case "spend":
		emitSpendClauses(spec, headPred, appendClause, &slots)
	}

	allLawRules := append(append([]string(nil), helperClauses...), mainClauses...)
	var condHops []TypeaheadConditionHop
	var usesRuleIDs []string
	step := 0
	for gi, g := range spec.ConditionGroups {
		conn := "When"
		if gi > 0 {
			conn = "Or when"
		}
		for ci, c := range g.All {
			step++
			if ci > 0 {
				conn = "And"
			}
			condHops = append(condHops, TypeaheadConditionHop{
				Step: step, Connector: conn,
				Verb: friendlyConditionVerb(c), Target: describeConditionShort(c),
				AttrKey: c.Kind, AttrVal: c.Value, Enabled: true,
			})
			if c.Kind == "sub_rule" && c.Value != "" && !slices.Contains(usesRuleIDs, c.Value) {
				usesRuleIDs = append(usesRuleIDs, c.Value)
			}
		}
	}

	polRules := maybeBuildUniversalPolicyDAGRules(spec)
	var sourceLines []string
	sourceLines = append(sourceLines, fmt.Sprintf("# @universal_rule:%s|effect:%s|zone:%s", UniversalRuleVersion, spec.Effect, zone))
	if spec.Effect == "require_approval" {
		sourceLines = append(sourceLines, "# @requires_approval:true")
	}
	for _, uid := range usesRuleIDs {
		sourceLines = append(sourceLines, "# @uses_rule:"+uid)
	}
	for _, ch := range condHops {
		sourceLines = append(sourceLines, fmt.Sprintf("# @chain_hop:%d|%s|%s|%s|%s|%s", ch.Step, ch.Connector, ch.Verb, ch.Target, ch.AttrKey, ch.AttrVal))
	}
	for _, pr := range polRules {
		sourceLines = append(sourceLines, "# @policy_dag:"+pr)
	}
	sourceLines = append(sourceLines, allLawRules...)
	ilangSrc := strings.Join(sourceLines, "\n")

	if err := ValidateUniversalMangleClauses(UniversalRuleTier(zone), allLawRules); err != nil {
		return nil, "Adjust the rule conditions or sub_rule references so they stratify cleanly with no cycles.", fmt.Errorf("compile universal rule: %w", err)
	}
	explained := render.ExplainMangleClauses(allLawRules, lang)
	tests := runUniversalDryRunChecks(spec, allLawRules)

	agentSummary := ""
	if spec.SubjectScope == "agent" {
		agentSummary = strings.Join(spec.Agents, ", ")
	} else if spec.SubjectScope == "untrusted_channels" {
		agentSummary = "untrusted_channels"
	}

	card := &TypeaheadRuleCard{
		Title:          spec.Title,
		TemplateKind:   spec.ActionScope,
		Agent:          agentSummary,
		Scope:          scope,
		Space:          space,
		Zone:           zone,
		UsesRuleIDs:    usesRuleIDs,
		Conditions:     condHops,
		Targets:        slots,
		LimitAmount:    formatPositiveInt64(spec.LimitAmount),
		Currency:       spec.Currency,
		ILangSource:    ilangSrc,
		PolicyRules:    polRules,
		LawRules:       allLawRules,
		ExplainedRules: explained,
		SelfTests:      tests,
		ReadyToSave:    true,
	}
	return card, "", nil
}

func memoryOpName(cls string) (string, bool) {
	if op, ok := strings.CutPrefix(cls, "memory_"); ok && op != "" {
		return op, true
	}
	return "", false
}

func emitToolClassClauses(
	spec UniversalRuleSpec,
	cls, headPred string,
	appendClause func(head, reqAtom string, extra []string),
	nextExclPred func(bindAtom, pat string) string,
	slots *[]TypeaheadTargetSlot,
) {
	qCls := strconv.Quote(cls)
	head := fmt.Sprintf("%s_tool(Actor, %s, Target)", headPred, qCls)
	req := fmt.Sprintf("req_tool(Actor, %s, Target)", qCls)
	for _, tgt := range spec.Targets {
		extra := buildTargetMatchClauses(tgt, fmt.Sprintf("req_tool(_, %s, Target)", qCls), nextExclPred)
		appendClause(head, req, extra)
		*slots = append(*slots, TypeaheadTargetSlot{Kind: cls, Label: "Tool: " + cls, Target: tgt.Pattern, Exclusions: tgt.Exclusions, Enabled: true})
	}
}

func emitMemoryOpClauses(
	spec UniversalRuleSpec,
	op, headPred string,
	appendClause func(head, reqAtom string, extra []string),
	nextExclPred func(bindAtom, pat string) string,
	slots *[]TypeaheadTargetSlot,
) {
	qOp := strconv.Quote(op)
	spaceVar := "Space"
	if spec.Space != "" {
		spaceVar = strconv.Quote(spec.Space)
	}
	head := fmt.Sprintf("%s_memory_op(%s, Actor, %s, Target)", headPred, qOp, spaceVar)
	req := fmt.Sprintf("req_memory_op(%s, Actor, %s, Target)", qOp, spaceVar)
	for _, tgt := range spec.Targets {
		extra := buildTargetMatchClauses(tgt, fmt.Sprintf("req_memory_op(%s, _, %s, Target)", qOp, spaceVar), nextExclPred)
		appendClause(head, req, extra)
		*slots = append(*slots, TypeaheadTargetSlot{Kind: "memory_" + op, Label: "Memory: " + op, Target: tgt.Pattern, Exclusions: tgt.Exclusions, Enabled: true})
	}
}

// emitDoorClauses strictly uses arity-3 forbid_door(Actor, Vault, Target) matching live door_gate.go.
func emitDoorClauses(
	spec UniversalRuleSpec,
	headPred string,
	appendClause func(head, reqAtom string, extra []string),
	nextExclPred func(bindAtom, pat string) string,
	slots *[]TypeaheadTargetSlot,
) {
	head := fmt.Sprintf("%s_door(Actor, Vault, Target)", headPred)
	req := "req_door_unlock(Actor, Vault, Target)"
	for _, tgt := range spec.Targets {
		extra := buildTargetMatchClauses(tgt, "req_door_unlock(_, _, Target)", nextExclPred)
		appendClause(head, req, extra)
		*slots = append(*slots, TypeaheadTargetSlot{Kind: "door", Label: "Secret Door", Target: tgt.Pattern, Exclusions: tgt.Exclusions, Enabled: true})
	}
}

func emitSpendClauses(
	spec UniversalRuleSpec,
	headPred string,
	appendClause func(head, reqAtom string, extra []string),
	slots *[]TypeaheadTargetSlot,
) {
	qCur := strconv.Quote(spec.Currency)
	head := fmt.Sprintf("%s_spend(Actor, %s, Amt)", headPred, qCur)
	req := fmt.Sprintf("req_spend(Actor, %s, Amt)", qCur)
	cmp := fmt.Sprintf(":gt(Amt, %d)", spec.LimitAmount)
	if spec.Effect == "allow" {
		cmp = fmt.Sprintf(":le(Amt, %d)", spec.LimitAmount)
	}
	appendClause(head, req, []string{cmp})
	*slots = append(*slots, TypeaheadTargetSlot{
		Kind: "spend", Label: "Spend cap", Target: fmt.Sprintf("%d %s", spec.LimitAmount, spec.Currency), Enabled: true,
	})
}

func buildTargetMatchClauses(tgt UniversalTargetMatch, bindAtom string, nextExclPred func(bindAtom, pat string) string) []string {
	var out []string
	switch tgt.Match {
	case "exact":
		out = append(out, fmt.Sprintf("Target = %s", strconv.Quote(tgt.Pattern)))
	case "prefix":
		out = append(out, fmt.Sprintf(":string:starts_with(Target, %s)", strconv.Quote(tgt.Pattern)))
	case "contains":
		out = append(out, fmt.Sprintf(":string:contains(Target, %s)", strconv.Quote(tgt.Pattern)))
	}
	for _, ex := range tgt.Exclusions {
		out = append(out, fmt.Sprintf("!%s(Target)", nextExclPred(bindAtom, ex)))
	}
	return out
}

func buildSubjectClauses(spec UniversalRuleSpec) []string {
	switch spec.SubjectScope {
	case "agent":
		if len(spec.Agents) == 1 {
			return []string{fmt.Sprintf("agent(Actor, %s, _, _)", strconv.Quote(spec.Agents[0]))}
		}
		return []string{"agent(Actor, _, _, _)"}
	case "untrusted_channels":
		return []string{"untrusted_channel(Actor)"}
	default:
		return nil
	}
}

// buildDNFConditionBranches expands ConditionGroups (OR of ANDs) × multi-agent subject into Horn clause bodies.
func buildDNFConditionBranches(spec UniversalRuleSpec) [][]string {
	var baseBranches [][]string
	if spec.SubjectScope == "agent" && len(spec.Agents) > 1 {
		for _, ag := range spec.Agents {
			baseBranches = append(baseBranches, []string{fmt.Sprintf("agent(Actor, %s, _, _)", strconv.Quote(ag))})
		}
	} else {
		baseBranches = [][]string{nil}
	}
	if len(spec.ConditionGroups) == 0 {
		return baseBranches
	}
	spaceExpr := "Space"
	if spec.Space != "" {
		spaceExpr = strconv.Quote(spec.Space)
	}
	var out [][]string
	for _, b := range baseBranches {
		for _, g := range spec.ConditionGroups {
			gBranches := [][]string{nil}
			for _, c := range g.All {
				cBranches := conditionToAtomBranches(c, spaceExpr)
				if len(cBranches) == 0 {
					continue
				}
				next := make([][]string, 0, len(gBranches)*len(cBranches))
				for _, gb := range gBranches {
					for _, cb := range cBranches {
						comb := make([]string, 0, len(gb)+len(cb))
						comb = append(comb, gb...)
						comb = append(comb, cb...)
						next = append(next, comb)
					}
				}
				gBranches = next
			}
			for _, gb := range gBranches {
				if len(gb) > 0 {
					comb := append(append([]string(nil), b...), gb...)
					out = append(out, comb)
				}
			}
		}
	}
	if len(out) == 0 {
		return baseBranches
	}
	return out
}

func effectiveOp(op string, negated bool) string {
	if !negated {
		return op
	}
	switch op {
	case "ge":
		return "lt"
	case "gt":
		return "le"
	case "le":
		return "gt"
	case "lt":
		return "ge"
	case "eq":
		return "neq"
	case "neq":
		return "eq"
	default:
		return op
	}
}

func conditionToAtomBranches(c UniversalCondition, spaceExpr string) [][]string {
	if c.Kind == "time_window" {
		return timeWindowBranches(c)
	}
	atoms := conditionToAtoms(c, spaceExpr)
	if len(atoms) == 0 {
		return nil
	}
	return [][]string{atoms}
}

func timeWindowBranches(c UniversalCondition) [][]string {
	startMin, endMin, _, ok := ParseTimeWindowValue(c.Value)
	if !ok || startMin == endMin {
		return nil
	}
	pred := "request_local_minute(NowMin)"
	if c.Field == "utc" {
		pred = "request_utc_minute(NowMin)"
	}
	outside := effectiveOp(c.Op, c.Negated) == "neq"
	sameDay := startMin < endMin
	// Same-day inside [start, end): 1 AND branch; overnight [22:00, 06:00): 2 OR branches.
	if (sameDay && !outside) || (!sameDay && outside) {
		lo, hi := startMin, endMin
		if outside {
			lo, hi = endMin, startMin
		}
		return [][]string{{pred, fmt.Sprintf(":ge(NowMin, %d)", lo), fmt.Sprintf(":lt(NowMin, %d)", hi)}}
	}
	lo, hi := endMin, startMin
	if !outside {
		lo, hi = startMin, endMin
	}
	return [][]string{
		{pred, fmt.Sprintf(":ge(NowMin, %d)", lo)},
		{pred, fmt.Sprintf(":lt(NowMin, %d)", hi)},
	}
}

func conditionToAtoms(c UniversalCondition, spaceExpr string) []string {
	effOp := effectiveOp(c.Op, c.Negated)
	switch c.Kind {
	case "agent_age":
		// Includes explicit clock-skew guard :ge(Now, RegUnix) so Now < IssuedAt never triggers bogus matches.
		return []string{
			"agent(Actor, _, RegUnix, _)",
			"request_unix(Now)",
			":gt(RegUnix, 0)",
			":ge(Now, RegUnix)",
			fmt.Sprintf("%s(fn:minus(Now, RegUnix), %d)", mangleComparePred(effOp), c.Seconds),
		}
	case "consensus_window":
		return []string{
			"consensus_clock_ms(NowMS)",
			fmt.Sprintf("%s(NowMS, %d)", mangleComparePred(effOp), c.Seconds*1000),
		}
	case "fragment_attr":
		return fragmentAttrAtoms(c, effOp, spaceExpr)
	case "runtime_state":
		return runtimeStateAtoms(c)
	case "sub_rule":
		atom := fmt.Sprintf("sub_rule_%s(Actor)", c.Value)
		if c.Negated {
			return []string{"!" + atom}
		}
		return []string{atom}
	}
	return nil
}

// fragmentAttrAtoms binds strictly against committed Seq > 0 ABox facts synced by nektar-memory
// (fragment/7 and fragment_tag/3) — never spoofable caller req_fragment* QueryFacts.
func fragmentAttrAtoms(c UniversalCondition, effOp, spaceExpr string) []string {
	qVal := strconv.Quote(c.Value)
	switch c.Field {
	case "space":
		if effOp == "neq" {
			return []string{"fragment(FragSpace, _, _, _, _, _, _)", fmt.Sprintf("FragSpace != %s", qVal)}
		}
		return []string{fmt.Sprintf("fragment(%s, _, _, _, _, _, _)", qVal)}
	case "zone":
		if effOp == "neq" {
			return []string{"fragment(_, _, FragZone, _, _, _, _)", fmt.Sprintf("FragZone != %s", qVal)}
		}
		return []string{fmt.Sprintf("fragment(_, _, %s, _, _, _, _)", qVal)}
	case "domain":
		if effOp == "neq" {
			return []string{"fragment(_, _, _, FragDom, _, _, _)", fmt.Sprintf("FragDom != %s", qVal)}
		}
		return []string{fmt.Sprintf("fragment(_, _, _, %s, _, _, _)", qVal)}
	case "source":
		if effOp == "neq" {
			return []string{"fragment(_, _, _, _, FragSrc, _, _)", fmt.Sprintf("FragSrc != %s", qVal)}
		}
		return []string{fmt.Sprintf("fragment(_, _, _, _, %s, _, _)", qVal)}
	case "tainted":
		val := strings.ToLower(strings.TrimSpace(c.Value))
		if val != "false" {
			val = "true"
		}
		if effOp == "neq" {
			if val == "true" {
				val = "false"
			} else {
				val = "true"
			}
		}
		return []string{fmt.Sprintf("fragment(_, _, _, _, _, %s, _)", strconv.Quote(val))}
	case "tag":
		if effOp == "neq" {
			return []string{fmt.Sprintf("!fragment_tag(%s, _, %s)", spaceExpr, qVal)}
		}
		return []string{fmt.Sprintf("fragment_tag(%s, _, %s)", spaceExpr, qVal)}
	case "created_age_sec":
		return []string{
			fmt.Sprintf("fragment(%s, _, _, _, _, _, FragCreated)", spaceExpr),
			"request_unix(Now)",
			":gt(FragCreated, 0)",
			":ge(Now, FragCreated)",
			fmt.Sprintf("%s(fn:minus(Now, FragCreated), %d)", mangleComparePred(effOp), c.Seconds),
		}
	}
	return nil
}

func runtimeStateAtoms(c UniversalCondition) []string {
	neg := c.Negated || c.Op == "neq"
	switch c.Field {
	case "untrusted_channel":
		if strings.EqualFold(c.Value, "false") {
			neg = !neg
		}
		if neg {
			return []string{"!untrusted_channel(Actor)"}
		}
		return []string{"untrusted_channel(Actor)"}
	case "quorum_signed":
		val := "true"
		if strings.EqualFold(c.Value, "false") {
			val = "false"
		}
		atom := fmt.Sprintf(`runtime_ctx("quorum_signed", %s)`, strconv.Quote(val))
		if neg {
			return []string{"!" + atom}
		}
		return []string{atom}
	case "no_funds":
		atom := `runtime_ctx("no_funds", "true")`
		if neg {
			return []string{"!" + atom}
		}
		return []string{atom}
	case "unattended":
		atom := `runtime_ctx("unattended", "true")`
		if neg {
			return []string{"!" + atom}
		}
		return []string{atom}
	case "git_branch":
		atom := fmt.Sprintf(`runtime_ctx("gate_git_branch", %s)`, strconv.Quote(c.Value))
		if neg {
			return []string{"!" + atom}
		}
		return []string{atom}
	case "prior_call":
		atom := fmt.Sprintf(`prior_call(%s)`, strconv.Quote(c.Value))
		if neg {
			return []string{"!" + atom}
		}
		return []string{atom}
	}
	return nil
}

func mangleComparePred(op string) string {
	switch op {
	case "gt":
		return ":gt"
	case "le":
		return ":le"
	case "lt":
		return ":lt"
	default:
		return ":ge"
	}
}

func formatPositiveInt64(v int64) string {
	if v <= 0 {
		return ""
	}
	return strconv.FormatInt(v, 10)
}

func runUniversalDryRunChecks(spec UniversalRuleSpec, rules []string) []TypeaheadDryRunCheck {
	if len(rules) == 0 || spec.Effect == "allow" || len(spec.ConditionGroups) == 0 {
		return nil
	}
	var checks []TypeaheadDryRunCheck
	for _, g := range spec.ConditionGroups {
		for _, c := range g.All {
			if c.Kind == "agent_age" && !c.Negated && (c.Op == "ge" || c.Op == "gt") && c.Seconds > 0 && spec.ActionScope == "all_agent_tools" && len(spec.ConditionGroups) == 1 && len(g.All) == 1 {
				now := int64(2000000000)
				probeRegAt := now - c.Seconds
				if c.Op == "gt" {
					probeRegAt--
				}
				blocked := evalDryRunAtoms(rules, []string{
					`req_tool("agent-probe", "shell", "ls")`,
					`agent("agent-probe", "claude", ` + strconv.FormatInt(probeRegAt, 10) + `, 25)`,
					`agent_principal_type("agent-probe", "Agent")`,
					`request_unix(` + strconv.FormatInt(now, 10) + `)`,
				}, `forbid_tool("agent-probe", "shell", "ls")`)
				allowedBefore := !evalDryRunAtoms(rules, []string{
					`req_tool("agent-probe", "shell", "ls")`,
					`agent("agent-probe", "claude", ` + strconv.FormatInt(probeRegAt+1, 10) + `, 25)`,
					`agent_principal_type("agent-probe", "Agent")`,
					`request_unix(` + strconv.FormatInt(now, 10) + `)`,
				}, `forbid_tool("agent-probe", "shell", "ls")`)
				ownerSafe := !evalDryRunAtoms(rules, []string{
					`req_tool("owner", "shell", "ls")`,
					`agent("owner", "owner", ` + strconv.FormatInt(probeRegAt, 10) + `, 100)`,
					`agent_principal_type("owner", "Owner")`,
					`request_unix(` + strconv.FormatInt(now, 10) + `)`,
				}, `forbid_tool("owner", "shell", "ls")`)
				checks = append(checks,
					TypeaheadDryRunCheck{Label: fmt.Sprintf("Credential issued >= %ds ago blocks agent (resets on key rotation)", c.Seconds), Action: "shell: ls", Verdict: boolVerdict(blocked)},
					TypeaheadDryRunCheck{Label: fmt.Sprintf("Before threshold (%ds) stays allowed", c.Seconds-1), Action: "shell: ls", Verdict: boolVerdict(!allowedBefore)},
					TypeaheadDryRunCheck{Label: "Human Owner UI/CLI stays unlocked", Action: "owner: ls", Verdict: boolVerdict(!ownerSafe)},
				)
				return checks
			}
			if c.Kind == "time_window" && !c.Negated && c.Op == "eq" && spec.ActionScope == "all_agent_tools" && len(spec.ConditionGroups) == 1 && len(g.All) == 1 {
				startMin, endMin, normVal, ok := ParseTimeWindowValue(c.Value)
				if !ok || startMin == endMin {
					continue
				}
				predName := "request_local_minute"
				if c.Field == "utc" {
					predName = "request_utc_minute"
				}
				probe := func(minOfDay int) bool {
					return evalDryRunAtoms(rules, []string{
						`req_tool("agent-probe", "shell", "ls")`,
						`agent_principal_type("agent-probe", "Agent")`,
						fmt.Sprintf("%s(%d)", predName, minOfDay),
					}, `forbid_tool("agent-probe", "shell", "ls")`)
				}
				blockedStart := probe(startMin)
				allowedEnd := !probe(endMin)
				ownerSafe := !evalDryRunAtoms(rules, []string{
					`req_tool("owner", "shell", "ls")`,
					`agent_principal_type("owner", "Owner")`,
					fmt.Sprintf("%s(%d)", predName, startMin),
				}, `forbid_tool("owner", "shell", "ls")`)
				checks = append(checks,
					TypeaheadDryRunCheck{Label: fmt.Sprintf("At window start (%s) blocks agent", formatMinuteHHMM(startMin)), Action: "shell: ls", Verdict: boolVerdict(blockedStart)},
					TypeaheadDryRunCheck{Label: fmt.Sprintf("At window end (%s) stays allowed (%s)", formatMinuteHHMM(endMin), normVal), Action: "shell: ls", Verdict: boolVerdict(!allowedEnd)},
					TypeaheadDryRunCheck{Label: "Human Owner UI/CLI stays unlocked", Action: "owner: ls", Verdict: boolVerdict(!ownerSafe)},
				)
				return checks
			}
		}
	}
	return checks
}

func evalDryRunAtoms(rules, rawFacts []string, goal string) bool {
	facts := make([]reasoning.CommittedFact, 0, len(rawFacts))
	for i, a := range rawFacts {
		facts = append(facts, reasoning.CommittedFact{
			Atom: a,
			Ref:  reasoning.FragmentRef{Shard: "__dryrun__", Seq: int64(i + 1)},
		})
	}
	committedRules := make([]reasoning.CommittedRule, 0, len(rules))
	for i, r := range rules {
		committedRules = append(committedRules, reasoning.CommittedRule{
			RuleText: r,
			RuleHash: reasoning.ComputeRuleHash(r),
			Ref:      &reasoning.FragmentRef{Shard: "__dryrun__", Seq: int64(i + 1)},
		})
	}
	_, ok, err := reasoning.EntailsWithProof(facts, committedRules, goal)
	return err == nil && ok
}

func matchAllowGuardVars(head string) string {
	switch {
	case strings.HasPrefix(head, "forbid_tool("):
		return "!context_allow_" + strings.TrimPrefix(head, "forbid_")
	case strings.HasPrefix(head, "forbid_memory_op("):
		return "!context_allow_" + strings.TrimPrefix(head, "forbid_")
	case strings.HasPrefix(head, "forbid_door("):
		return "!context_allow_" + strings.TrimPrefix(head, "forbid_")
	default:
		return ""
	}
}

func boolVerdict(blocked bool) string {
	if blocked {
		return "BLOCKED"
	}
	return "ALLOWED"
}
