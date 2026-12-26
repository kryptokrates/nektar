package ilangpack

import (
	"cmp"
	"fmt"
	"slices"
	"strings"
)

// FriendlyConditionVerb returns a short human verb for a UniversalCondition.
func FriendlyConditionVerb(c UniversalCondition) string { return friendlyConditionVerb(c) }

// DescribeConditionShort formats a UniversalCondition into a compact human label.
func DescribeConditionShort(c UniversalCondition) string { return describeConditionShort(c) }

func friendlyConditionVerb(c UniversalCondition) string {
	switch c.Kind {
	case "time_window":
		if effectiveOp(c.Op, c.Negated) == "neq" {
			return "Outside"
		}
		return "Hours"
	case "agent_age":
		return "Bot age"
	case "consensus_window":
		return "Window"
	case "fragment_attr":
		return "Note"
	case "sub_rule":
		if c.Negated {
			return "Unless"
		}
		return "Builds on"
	case "runtime_state":
		if (c.Negated || c.Op == "neq") && c.Field == "quorum_signed" {
			return "Without"
		}
		return "When"
	default:
		return "When"
	}
}

func describeConditionShort(c UniversalCondition) string {
	pfx := ""
	if c.Negated {
		pfx = "not "
	}
	switch c.Kind {
	case "agent_age":
		sym := ">="
		switch c.Op {
		case "gt":
			sym = ">"
		case "le":
			sym = "<="
		case "lt":
			sym = "<"
		}
		return fmt.Sprintf("%s%s %s", pfx, sym, formatHumanSeconds(c.Seconds))
	case "time_window":
		if c.Field == "utc" {
			return fmt.Sprintf("%s (UTC)", strings.ReplaceAll(c.Value, "-", "–"))
		}
		return strings.ReplaceAll(c.Value, "-", "–")
	case "consensus_window":
		return fmt.Sprintf("%sclock >= %s", pfx, formatHumanSeconds(c.Seconds))
	case "fragment_attr":
		if c.Field == "created_age_sec" {
			return fmt.Sprintf("%sage >= %s", pfx, formatHumanSeconds(c.Seconds))
		}
		return fmt.Sprintf("%s%s: %s", pfx, c.Field, c.Value)
	case "runtime_state":
		switch c.Field {
		case "untrusted_channel":
			return "untrusted web/chat"
		case "quorum_signed":
			if c.Negated || c.Op == "neq" || strings.EqualFold(c.Value, "false") {
				return "approval"
			}
			return "owner approved"
		case "no_funds":
			return "balance empty"
		case "unattended":
			return "unattended run"
		case "git_branch":
			return "branch " + c.Value
		case "prior_call":
			return "after " + c.Value
		}
	case "sub_rule":
		return c.Value
	}
	if c.Value != "" {
		return fmt.Sprintf("%s%s: %s", pfx, c.Field, c.Value)
	}
	return pfx + c.Field
}

func formatHumanSeconds(sec int64) string {
	if sec%3600 == 0 && sec >= 3600 {
		return fmt.Sprintf("%dh", sec/3600)
	}
	if sec%60 == 0 && sec >= 60 {
		return fmt.Sprintf("%d min", sec/60)
	}
	return fmt.Sprintf("%ds", sec)
}

func humanizeActionLabel(verb, target string) string {
	v := strings.TrimSpace(verb)
	t := strings.TrimSpace(target)
	if t == "*" || strings.EqualFold(t, "all_agent_tools") {
		switch strings.ToLower(v) {
		case "run":
			return "Run any command"
		case "read":
			return "Read any file"
		case "edit":
			return "Edit any file"
		case "delete":
			return "Delete any file"
		case "visit":
			return "Visit any website"
		case "tool":
			return "Use any tool"
		case "secret":
			return "Unlock any secret"
		default:
			return "All AI actions"
		}
	}
	return strings.TrimSpace(v + " " + t)
}

func formatConditionHopTitleLabel(ch TypeaheadConditionHop) string {
	if len(ch.Branches) > 0 {
		var parts []string
		for _, br := range ch.Branches {
			txt := strings.TrimSpace(stripLeadingIfWhenWord(br.Target))
			if br.Verb != "" && !strings.EqualFold(br.Verb, "Trigger") && !strings.HasPrefix(strings.ToLower(txt), strings.ToLower(br.Verb)+" ") {
				txt = strings.TrimSpace(br.Verb + " " + txt)
			}
			if txt != "" {
				parts = append(parts, txt)
			}
		}
		if len(parts) > 0 {
			return strings.Join(parts, " or ")
		}
	}
	verb := strings.TrimSpace(ch.Verb)
	tgt := strings.TrimSpace(ch.Target)
	if strings.EqualFold(tgt, "no funds") {
		return "When balance empty"
	}
	if strings.EqualFold(verb, tgt) || verb == "" {
		return nonEmptyOr(tgt, verb)
	}
	cleanTgt := stripLeadingIfWhenWord(tgt)
	if strings.HasPrefix(strings.ToLower(cleanTgt), strings.ToLower(verb)+" ") || strings.EqualFold(cleanTgt, verb) {
		return cleanTgt
	}
	return strings.TrimSpace(verb + " " + tgt)
}

func classifyFirewallLayer(it UnifiedRuleItem) string {
	if !it.Enabled {
		return "off"
	}
	if strings.EqualFold(it.Effect, "allow") || strings.EqualFold(it.Effect, "allow_proven") {
		return "allow"
	}
	if strings.EqualFold(it.Zone, "public") || it.Source == "pack" || (it.Scope == "system" && len(it.UsesRuleIDs) == 0 && it.HopCount <= 1) {
		return "lock"
	}
	return "guard"
}

func firewallLayerRank(layer string) int {
	switch layer {
	case "lock":
		return 0
	case "guard":
		return 1
	case "allow":
		return 2
	default:
		return 3
	}
}

// SortRulesFirewallOrder orders Active Rules like a layered firewall with topological
// ("aufbauend") grouping so base foundation rules immediately precede rules built on top of them,
// and disabled packs sit quietly at the bottom.
func SortRulesFirewallOrder(items []UnifiedRuleItem) []UnifiedRuleItem {
	for i := range items {
		if items[i].FirewallLayer == "" {
			items[i].FirewallLayer = classifyFirewallLayer(items[i])
		}
	}
	byID := make(map[string]int, len(items)*2)
	for i := range items {
		byID[items[i].ID] = i
		if items[i].CustomRuleID != "" {
			byID[items[i].CustomRuleID] = i
		}
	}

	depthMemo := make(map[int]int, len(items))
	var calcDepth func(idx int, visiting map[int]bool) int
	calcDepth = func(idx int, visiting map[int]bool) int {
		if d, ok := depthMemo[idx]; ok {
			return d
		}
		if visiting[idx] {
			return 0
		}
		visiting[idx] = true
		maxParent := 0
		for _, uid := range items[idx].UsesRuleIDs {
			if pIdx, ok := byID[uid]; ok && pIdx != idx {
				d := calcDepth(pIdx, visiting) + 1
				if d > maxParent {
					maxParent = d
				}
			}
		}
		delete(visiting, idx)
		depthMemo[idx] = maxParent
		return maxParent
	}
	for i := range items {
		depthMemo[i] = calcDepth(i, make(map[int]bool))
	}

	// Build initial layer + dependency-depth priority order.
	order := make([]int, len(items))
	for i := range items {
		order[i] = i
	}
	slices.SortStableFunc(order, func(a, b int) int {
		if c := cmp.Compare(firewallLayerRank(items[a].FirewallLayer), firewallLayerRank(items[b].FirewallLayer)); c != 0 {
			return c
		}
		// Base/foundation rules before composite rules within each tier.
		if c := cmp.Compare(depthMemo[a], depthMemo[b]); c != 0 {
			return c
		}
		// Built-in core shields and system-wide rules lead Tier 1; space/specific guards follow naturally.
		if c := cmp.Compare(boolInt(items[a].Source != "pack"), boolInt(items[b].Source != "pack")); c != 0 {
			return c
		}
		if c := cmp.Compare(boolInt(items[a].Scope != "system"), boolInt(items[b].Scope != "system")); c != 0 {
			return c
		}
		if c := cmp.Compare(items[a].HopCount, items[b].HopCount); c != 0 {
			return c
		}
		if c := cmp.Compare(items[b].ReuseCount, items[a].ReuseCount); c != 0 {
			return c
		}
		if c := cmp.Compare(items[b].TriggerCount, items[a].TriggerCount); c != 0 {
			return c
		}
		return strings.Compare(strings.ToLower(items[a].Title), strings.ToLower(items[b].Title))
	})

	// Cluster child rules directly beneath their primary base rule inside the same firewall tier
	// ("aufbauend" progressive tree while preserving strict layer separation).
	childrenOf := make(map[int][]int)
	hasSameLayerParent := make(map[int]bool)
	for _, idx := range order {
		if !items[idx].Enabled {
			continue
		}
		for _, uid := range items[idx].UsesRuleIDs {
			if pIdx, ok := byID[uid]; ok && pIdx != idx && items[pIdx].FirewallLayer == items[idx].FirewallLayer {
				childrenOf[pIdx] = append(childrenOf[pIdx], idx)
				hasSameLayerParent[idx] = true
				break
			}
		}
	}

	emitted := make([]bool, len(items))
	out := make([]UnifiedRuleItem, 0, len(items))
	var appendNode func(idx int)
	appendNode = func(idx int) {
		if emitted[idx] {
			return
		}
		emitted[idx] = true
		out = append(out, items[idx])
		for _, ch := range childrenOf[idx] {
			appendNode(ch)
		}
	}
	for _, idx := range order {
		if !hasSameLayerParent[idx] {
			appendNode(idx)
		}
	}
	for _, idx := range order {
		appendNode(idx)
	}
	return out
}

func boolInt(b bool) int {
	if b {
		return 1
	}
	return 0
}
