package ilangpack

import (
	"fmt"
	"strings"

	"github.com/kryptokrates/nektar-core/ilangcore"
	"github.com/kryptokrates/nektar/internal/policy"
)

func runPolicyDryRunChecks(unit *ilangcore.CompiledUnit, agent string, conds []TypeaheadConditionHop, targets []TypeaheadTargetSlot) []TypeaheadDryRunCheck {
	if unit == nil || len(unit.PolicyDAGRules) == 0 {
		return nil
	}
	merged := append([]string(nil), policy.DefaultPolicyDAGRules...)
	merged = append(merged, unit.PolicyDAGRules...)
	dag, err := policy.CompilePolicyDAG(merged)
	if err != nil {
		return nil
	}
	normAgent := NormalizeAgentName(agent)
	owner := policy.Principal{Type: "Agent", ID: "local-agent", Level: 25}
	res := policy.Resource{Type: "Fragment", ID: "workspace", Level: 25, Shard: "safety"}
	var activeConds []TypeaheadConditionHop
	for _, c := range conds {
		if c.Enabled && strings.TrimSpace(c.Target) != "" {
			activeConds = append(activeConds, c)
		}
	}
	var checks []TypeaheadDryRunCheck
	for _, t := range targets {
		checks = append(checks, evaluateSlotDryRunChecks(dag, owner, res, normAgent, activeConds, t)...)
	}
	if len(targets) > 0 && targets[0].Target != "" {
		if normAgent != "" && len(activeConds) == 0 {
			if meta, ok := templateMetaByID(targets[0].Kind); ok {
				otherAttrs := buildTargetDryRunAttrs(meta, targets[0].Target)
				otherAttrs["gate_harness"] = "other-agent"
				allowOther, _ := dag.AuthorizeWithContext(owner, "read", res, otherAttrs)
				checks = append(checks, TypeaheadDryRunCheck{
					Label: "Other agents stay allowed", Action: targets[0].Target + " (other agent)", Verdict: verdictLabel(allowOther),
				})
			}
		}
		if cf, ok := buildCounterfactualDryRunCheck(dag, normAgent, activeConds, targets[0]); ok {
			checks = append(checks, cf)
		}
	}
	return checks
}

func evaluateSlotDryRunChecks(
	dag *policy.PolicyDAG,
	owner policy.Principal,
	res policy.Resource,
	normAgent string,
	activeConds []TypeaheadConditionHop,
	t TypeaheadTargetSlot,
) []TypeaheadDryRunCheck {
	if !t.Enabled || strings.TrimSpace(t.Target) == "" {
		return nil
	}
	meta, ok := templateMetaByID(t.Kind)
	if !ok {
		return nil
	}
	probeTarget := t.Target
	if isWildcardCapabilityTarget(probeTarget) && len(t.Exclusions) > 0 {
		probeTarget = sampleBlockedProbeForWildcard(meta.id)
	}
	attrs := attachDryRunScopeAndConds(buildTargetDryRunAttrs(meta, probeTarget), normAgent, activeConds)
	allow, aErr := dag.AuthorizeWithContext(owner, "read", res, attrs)
	verdict := "ALLOWED"
	if aErr != nil || !allow {
		verdict = "BLOCKED"
	}
	out := []TypeaheadDryRunCheck{{
		Label: fmt.Sprintf("%s: %s", meta.label, t.Target), Action: probeTarget, Verdict: verdict,
	}}
	for _, excl := range t.Exclusions {
		exclAttrs := attachDryRunScopeAndConds(buildTargetDryRunAttrs(meta, excl), normAgent, activeConds)
		exclAttrs["except_"+sanitizeHopVal(excl)] = "true"
		allowExcl, _ := dag.AuthorizeWithContext(owner, "read", res, exclAttrs)
		out = append(out, TypeaheadDryRunCheck{
			Label: fmt.Sprintf("Excepted target stays allowed: %s", excl), Action: excl, Verdict: verdictLabel(allowExcl),
		})
	}
	return out
}

func attachDryRunScopeAndConds(attrs map[string]string, normAgent string, activeConds []TypeaheadConditionHop) map[string]string {
	if normAgent != "" {
		attrs["gate_harness"] = normAgent
	}
	for idx, c := range activeConds {
		k, v := effectiveHopAttr(c, idx+1)
		attrs[k] = v
	}
	return attrs
}

func buildCounterfactualDryRunCheck(dag *policy.PolicyDAG, normAgent string, activeConds []TypeaheadConditionHop, firstTarget TypeaheadTargetSlot) (TypeaheadDryRunCheck, bool) {
	meta, ok := templateMetaByID(firstTarget.Kind)
	if !ok {
		return TypeaheadDryRunCheck{}, false
	}
	owner := policy.Principal{Type: "Agent", ID: "local-agent", Level: 25}
	res := policy.Resource{Type: "Fragment", ID: "workspace", Level: 25, Shard: "safety"}
	if len(activeConds) > 0 {
		partialAttrs := buildTargetDryRunAttrs(meta, firstTarget.Target)
		if normAgent != "" {
			partialAttrs["gate_harness"] = normAgent
		}
		if activeConds[0].AttrKey == "quorum_signed" {
			partialAttrs["quorum_signed"] = "true"
		}
		for idx := 1; idx < len(activeConds); idx++ {
			k, v := effectiveHopAttr(activeConds[idx], idx+1)
			partialAttrs[k] = v
		}
		allow, _ := dag.AuthorizeWithContext(owner, "read", res, partialAttrs)
		label := "Without prerequisite chain hop stays allowed"
		action := fmt.Sprintf("%s (without %s)", firstTarget.Target, activeConds[0].Target)
		if activeConds[0].AttrKey == "quorum_signed" {
			label = "Once approved stays allowed"
			action = fmt.Sprintf("%s (when approved)", firstTarget.Target)
		}
		return TypeaheadDryRunCheck{
			Label:   label,
			Action:  action,
			Verdict: verdictLabel(allow),
		}, true
	}
	if meta.sampleSafe == "" {
		return TypeaheadDryRunCheck{}, false
	}
	safeAttrs, safeAction := buildSafeDryRunAttrs(meta, firstTarget.Target)
	if normAgent != "" {
		safeAttrs["gate_harness"] = normAgent
	}
	allow, _ := dag.AuthorizeWithContext(owner, "read", res, safeAttrs)
	return TypeaheadDryRunCheck{
		Label: "Unrelated safe action stays allowed", Action: safeAction, Verdict: verdictLabel(allow),
	}, true
}

func buildSafeDryRunAttrs(meta ruleTemplateMeta, blockedTarget string) (map[string]string, string) {
	if isWildcardCapabilityTarget(blockedTarget) {
		orthClass, orthAction := "file_read", "README.md"
		if meta.id == "forbid_read" {
			orthClass, orthAction = "mcp", "nektar.recall"
		}
		return map[string]string{"gate_tool_class": orthClass, "gate_target": orthAction}, orthAction
	}
	safeAttrs := buildTargetDryRunAttrs(meta, meta.sampleSafe)
	if meta.id == "forbid_untrusted_memory" {
		safeAttrs["untrusted_channel"] = "false"
	}
	return safeAttrs, meta.sampleSafe
}

func verdictLabel(allow bool) string {
	if allow {
		return "ALLOWED"
	}
	return "BLOCKED"
}

func effectiveHopAttr(c TypeaheadConditionHop, stepNo int) (string, string) {
	if len(c.Branches) > 0 {
		b := c.Branches[0]
		return nonEmptyOr(b.AttrKey, fmt.Sprintf("chain_hop_%d", stepNo)), nonEmptyOr(b.AttrVal, sanitizeHopVal(b.Target))
	}
	return nonEmptyOr(c.AttrKey, fmt.Sprintf("chain_hop_%d", stepNo)), nonEmptyOr(c.AttrVal, sanitizeHopVal(c.Target))
}

func buildTargetDryRunAttrs(meta ruleTemplateMeta, target string) map[string]string {
	if meta.id == "forbid_door" {
		slug := slugifyAlphaNumUpper(target)
		if slug == "" || isWildcardCapabilityTarget(target) {
			slug = "STRIPE_LIVE"
		}
		return map[string]string{"door_name": slug}
	}
	if meta.id == "forbid_untrusted_memory" {
		return map[string]string{"memory_op": "export", "untrusted_channel": "true", "gate_target": target}
	}
	attrs := map[string]string{"gate_target": target}
	if meta.verb != "" {
		attrs["ilang_verb"] = meta.verb
	} else {
		attrs["gate_tool_class"] = meta.tool
	}
	return attrs
}

func sampleBlockedProbeForWildcard(kind string) string {
	switch kind {
	case "forbid_network":
		return "https://untrusted.example.org"
	case "forbid_cmd":
		return "rm -rf /tmp/probe"
	case "forbid_door":
		return "STRIPE_LIVE"
	case "forbid_mcp":
		return "external.blocked_tool"
	default:
		return "secrets/blocked_probe.yaml"
	}
}
