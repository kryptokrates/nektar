package ilangpack

import (
	"fmt"
	"strings"

	"github.com/kryptokrates/nektar-core/ilangcore"
	"github.com/kryptokrates/nektar/internal/policy"
)

func compileCardAndSelfTest(card *TypeaheadRuleCard, ov *TypeaheadOverrides, lang string, trace *[]TypeaheadTraceStep) {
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
			Answer: "blocked: missing target", Score: 0.0,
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
			Answer: "failed: " + err.Error(), Score: 0.0,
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
		Score:  1.0,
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
	slug := strings.Trim(reNonSlug.ReplaceAllString(strings.ToUpper(clean), "_"), "_")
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
