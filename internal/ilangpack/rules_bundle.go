package ilangpack

import (
	"encoding/json"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/kryptokrates/nektar/internal/shellcanon"
)

// RulesBundleFormatV1 identifies a portable Nektar Rule Set JSON bundle.
const RulesBundleFormatV1 = "nektar-ruleset/v1"

// RulesBundle packages human-readable custom rules, active baseline packs,
// optional plain-English sentences, and an embedded signed nektar-lawbook/json snapshot.
type RulesBundle struct {
	Format      string            `json:"format"`
	Name        string            `json:"name,omitempty"`
	Space       string            `json:"space"`
	ActivePacks []string          `json:"activePacks,omitempty"`
	CustomRules []OwnerCustomRule `json:"customRules,omitempty"`
	PlainRules  []string          `json:"plainRules,omitempty"`
	LawBook     json.RawMessage   `json:"lawBook,omitempty"`
}

// RuleUsageRef records one Rule Set, Space, or Parent Nested Rule that reuses a rule.
type RuleUsageRef struct {
	ID    string `json:"id"`
	Label string `json:"label"`
	Kind  string `json:"kind"` // "ruleset" | "parent_rule" | "space"
}

// ExplorerHop is one sequential node along a multi-hop or nested enforcement lane.
type ExplorerHop struct {
	Step         int            `json:"step"`
	Role         string         `json:"role"` // "condition" | "action"
	Verb         string         `json:"verb"`
	Target       string         `json:"target"`
	Branches     []ExplorerHop  `json:"branches,omitempty"`     // Nested `(A or B)` disjunctive sub-branches
	SubRuleID    string         `json:"subRuleId,omitempty"`    // Referenced reusable sub-rule ID
	SubRuleTitle string         `json:"subRuleTitle,omitempty"` // Referenced reusable sub-rule title
	SubLanes     []ExplorerLane `json:"subLanes,omitempty"`     // Expandable nested sub-rule lanes
	AntiBypass   []string       `json:"antiBypass,omitempty"`   // AST anti-circumvention guarantees
}

// ExplorerLane represents one visual lane (single-hop, multi-hop chain, or nested sub-rule) in the enforcement circuit.
type ExplorerLane struct {
	Verb   string        `json:"verb"`
	Target string        `json:"target"`
	State  string        `json:"state"` // "blocked" | "allowed"
	Hops   []ExplorerHop `json:"hops,omitempty"`
}

// UnifiedRuleItem is one deduplicated rule row in the Active Rules Explorer,
// carrying Who / What / Where applicability, nested sub-rules, anti-bypass proofs, and reuse attribution.
type UnifiedRuleItem struct {
	ID           string         `json:"id"`
	Source       string         `json:"source"` // "custom" | "pack" | "imported"
	PackID       string         `json:"packId,omitempty"`
	CustomRuleID string         `json:"customRuleId,omitempty"`
	RuleSet      string         `json:"ruleSet,omitempty"`
	RuleSetID    string         `json:"ruleSetId,omitempty"`
	Title         string         `json:"title"`
	Sentence      string         `json:"sentence"`
	Who           string         `json:"who"`
	What          string         `json:"what"`
	Where         string         `json:"where"`
	Scope         string         `json:"scope"` // "system" | "space"
	Zone          string         `json:"zone,omitempty"`
	Effect        string         `json:"effect,omitempty"`
	FirewallLayer string         `json:"firewallLayer,omitempty"`
	HopCount     int            `json:"hopCount,omitempty"`
	IsNested     bool           `json:"isNested,omitempty"`
	UsesRuleIDs  []string       `json:"usesRuleIds,omitempty"`
	ReuseCount   int            `json:"reuseCount"`
	TriggerCount int            `json:"triggerCount"`
	UsedBy       []RuleUsageRef `json:"usedBy,omitempty"`
	AntiBypass   []string       `json:"antiBypass,omitempty"`
	Enabled      bool           `json:"enabled"`
	Removable    bool           `json:"removable"`
	Toggleable   bool           `json:"toggleable"`
	Locked       bool           `json:"locked,omitempty"`
	Prose        string             `json:"prose,omitempty"`
	Spec         *UniversalRuleSpec `json:"spec,omitempty"`
	AllowGrant   *AllowGrantView    `json:"allowGrant,omitempty"`
	Lanes        []ExplorerLane     `json:"lanes"`
}

// OverviewBuildInput groups inputs for BuildUnifiedRulesOverview.
type OverviewBuildInput struct {
	ActiveSpace    string
	Custom         []OwnerCustomRule
	Packs          []PackSpec
	InstalledPacks map[string]bool
	RawLawClauses  []string
	RawLawFacts    []string
	TriggerHits    map[string]int
}

// BuildUnifiedRulesOverview merges custom rules, imported LawBook clauses, and baseline packs
// with full structural reuse attribution and live runtime trigger counts.
func BuildUnifiedRulesOverview(in OverviewBuildInput) []UnifiedRuleItem {
	sp := strings.TrimSpace(in.ActiveSpace)
	if sp == "" {
		sp = "personal"
	}
	coveredClauses := make(map[string]bool)
	var items []UnifiedRuleItem

	for _, r := range FilterApplicableCustomRules(in.Custom, sp) {
		if r.Revoked {
			continue
		}
		for _, c := range r.PolicyRules {
			coveredClauses[normalizeClauseKey(c)] = true
		}
		for _, c := range r.LawRules {
			coveredClauses[normalizeClauseKey(c)] = true
		}
		items = append(items, customRuleToUnifiedItem(r))
	}

	items = append(items, importedClausesToUnifiedItems(sp, in.RawLawClauses, in.RawLawFacts, coveredClauses)...)

	packOrder := []string{"soul_baseline", "web_chat_shield", "overnight_autopilot", "wallet_spend_guard"}
	byID := make(map[string]PackSpec, len(in.Packs))
	for _, p := range in.Packs {
		byID[p.ID] = p
	}
	for _, pid := range packOrder {
		if p, ok := byID[pid]; ok {
			items = append(items, packToUnifiedItem(p, in.InstalledPacks[pid]))
		}
	}

	wireNestedSubRulesAndUsageDAG(items, in.Custom, in.TriggerHits)
	return SortRulesFirewallOrder(items)
}

func addItemUsedBy(items []UnifiedRuleItem, idx int, ref RuleUsageRef) {
	if ref.Label == "" {
		return
	}
	if !slices.ContainsFunc(items[idx].UsedBy, func(u RuleUsageRef) bool {
		return u.Kind == ref.Kind && strings.EqualFold(u.Label, ref.Label)
	}) {
		items[idx].UsedBy = append(items[idx].UsedBy, ref)
	}
}

func wireNestedSubRulesAndUsageDAG(items []UnifiedRuleItem, allCustom []OwnerCustomRule, triggerHits map[string]int) {
	byID := make(map[string]int, len(items)*2)
	for i := range items {
		byID[items[i].ID] = i
		if items[i].CustomRuleID != "" {
			byID[items[i].CustomRuleID] = i
		}
		if slug := slugifyAlphaNumLower(items[i].Title); slug != "" {
			byID[slug] = i
			byID[strings.ReplaceAll(slug, "-", "_")] = i
		}
		if items[i].RuleSet != "" {
			addItemUsedBy(items, i, RuleUsageRef{ID: "set:" + slugifyAlphaNumLower(items[i].RuleSet), Label: items[i].RuleSet, Kind: "ruleset"})
		}
	}
	attributeCrossSpaceRuleSets(items, allCustom)
	for pIdx := range items {
		linkParentRuleChildren(items, pIdx, byID)
	}
	finalizeItemReuseAndTriggers(items, triggerHits)
}

func attributeCrossSpaceRuleSets(items []UnifiedRuleItem, allCustom []OwnerCustomRule) {
	for _, cr := range allCustom {
		if cr.Revoked {
			continue
		}
		rs := strings.TrimSpace(cr.RuleSet)
		parentLabel := nonEmptyOr(strings.TrimSpace(cr.PlainSummary), strings.TrimSpace(cr.Prose))
		for i := range items {
			if items[i].ID == cr.RuleID || items[i].CustomRuleID == cr.RuleID {
				continue
			}
			if rs != "" && items[i].TargetMatches(cr.TargetPattern) {
				addItemUsedBy(items, i, RuleUsageRef{ID: "set:" + slugifyAlphaNumLower(rs), Label: rs, Kind: "ruleset"})
			}
			if ruleUsesItem(cr.UsesRuleIDs, items[i]) {
				if parentLabel != "" {
					addItemUsedBy(items, i, RuleUsageRef{ID: cr.RuleID, Label: parentLabel, Kind: "parent_rule"})
				}
				if rs != "" {
					addItemUsedBy(items, i, RuleUsageRef{ID: "set:" + slugifyAlphaNumLower(rs), Label: rs, Kind: "ruleset"})
				}
				if sp := strings.TrimSpace(cr.TargetShard); sp != "" && sp != "safety" {
					addItemUsedBy(items, i, RuleUsageRef{ID: "space:" + slugifyAlphaNumLower(sp), Label: sp, Kind: "space"})
				}
			}
		}
	}
}

func ruleUsesItem(uses []string, it UnifiedRuleItem) bool {
	if len(uses) == 0 {
		return false
	}
	bareItemID := strings.TrimPrefix(it.ID, "custom_")
	for _, u := range uses {
		cleanU := strings.TrimSpace(u)
		bareU := strings.TrimPrefix(cleanU, "custom_")
		if cleanU == it.ID || (it.CustomRuleID != "" && bareU == it.CustomRuleID) || (bareItemID != "" && bareU == bareItemID) {
			return true
		}
	}
	return false
}

func linkParentRuleChildren(items []UnifiedRuleItem, pIdx int, byID map[string]int) {
	parent := &items[pIdx]
	linkChild := func(childIdx int, hop *ExplorerHop) {
		if childIdx == pIdx || childIdx < 0 || childIdx >= len(items) {
			return
		}
		child := &items[childIdx]
		if slices.Contains(child.UsesRuleIDs, parent.ID) {
			return
		}
		parent.IsNested = true
		if !slices.Contains(parent.UsesRuleIDs, child.ID) {
			parent.UsesRuleIDs = append(parent.UsesRuleIDs, child.ID)
		}
		if hop != nil {
			hop.SubRuleID, hop.SubRuleTitle, hop.SubLanes = child.ID, child.Title, cloneShallowLanes(child.Lanes)
		}
		addItemUsedBy(items, childIdx, RuleUsageRef{ID: parent.ID, Label: parent.Title, Kind: "parent_rule"})
	}
	for _, uid := range parent.UsesRuleIDs {
		if cIdx, ok := byID[uid]; ok {
			linkChild(cIdx, findHopMatchingChild(parent, uid, items[cIdx].PrimaryBlockedTarget(), items[cIdx].Title))
		}
	}
	if parent.HopCount >= 2 {
		linkImplicitHopBuildingBlocks(items, pIdx, linkChild)
	}
}

func linkImplicitHopBuildingBlocks(items []UnifiedRuleItem, pIdx int, linkChild func(int, *ExplorerHop)) {
	parent := &items[pIdx]
	for lIdx := range parent.Lanes {
		if parent.Lanes[lIdx].State != "blocked" {
			continue
		}
		for hIdx := range parent.Lanes[lIdx].Hops {
			hp := &parent.Lanes[lIdx].Hops[hIdx]
			tryLinkImplicitHop(items, pIdx, hp, linkChild)
			for bIdx := range hp.Branches {
				tryLinkImplicitHop(items, pIdx, &hp.Branches[bIdx], linkChild)
			}
		}
	}
}

func tryLinkImplicitHop(items []UnifiedRuleItem, pIdx int, hp *ExplorerHop, linkChild func(int, *ExplorerHop)) {
	if hp.SubRuleID != "" || len(hp.Branches) > 0 {
		return
	}
	if cIdx := findReusableBuildingBlockRule(items, pIdx, hp); cIdx >= 0 {
		linkChild(cIdx, hp)
	}
}

func findHopMatchingChild(parent *UnifiedRuleItem, uid, childTarget, childTitle string) *ExplorerHop {
	matches := func(hp *ExplorerHop) bool {
		return hp.SubRuleID == uid ||
			(childTarget != "" && strings.EqualFold(hp.Target, childTarget)) ||
			(childTitle != "" && strings.EqualFold(hp.Target, childTitle))
	}
	for lIdx := range parent.Lanes {
		for hIdx := range parent.Lanes[lIdx].Hops {
			hp := &parent.Lanes[lIdx].Hops[hIdx]
			for bIdx := range hp.Branches {
				if matches(&hp.Branches[bIdx]) {
					return &hp.Branches[bIdx]
				}
			}
			if matches(hp) {
				return hp
			}
		}
	}
	return nil
}

func finalizeItemReuseAndTriggers(items []UnifiedRuleItem, triggerHits map[string]int) {
	for i := range items {
		items[i].ReuseCount = len(items[i].UsedBy)
		if len(triggerHits) > 0 {
			hits := triggerHits[items[i].ID]
			if tgt := strings.ToLower(items[i].PrimaryBlockedTarget()); tgt != "" {
				hits += triggerHits["target:"+tgt]
			}
			items[i].TriggerCount = hits
		}
	}
}

func findReusableBuildingBlockRule(items []UnifiedRuleItem, parentIdx int, hp *ExplorerHop) int {
	want := strings.ToLower(strings.TrimSpace(hp.Target))
	if want == "" {
		return -1
	}
	for i := range items {
		if i == parentIdx || items[i].HopCount >= items[parentIdx].HopCount {
			continue
		}
		candTgt := strings.ToLower(items[i].PrimaryBlockedTarget())
		if candTgt != "" && candTgt == want {
			return i
		}
		if (want == "untrusted web" || want == "untrusted chat" || want == "untrusted web/chat") && items[i].PackID == "web_chat_shield" {
			return i
		}
		if want == "unattended run" && items[i].PackID == "overnight_autopilot" {
			return i
		}
		if (want == "approval" || want == "owner approval") && items[i].PackID == "wallet_spend_guard" {
			return i
		}
	}
	return -1
}

// PrimaryBlockedTarget returns the primary blocked target string for a UnifiedRuleItem.
func (it UnifiedRuleItem) PrimaryBlockedTarget() string {
	for _, ln := range it.Lanes {
		if ln.State == "blocked" && strings.TrimSpace(ln.Target) != "" {
			return strings.TrimSpace(ln.Target)
		}
	}
	return ""
}

// TargetMatches reports whether rawTarget matches this rule's primary blocked target.
func (it UnifiedRuleItem) TargetMatches(rawTarget string) bool {
	p := strings.ToLower(it.PrimaryBlockedTarget())
	r := strings.ToLower(strings.TrimSpace(rawTarget))
	return p != "" && p == r
}

func cloneShallowLanes(src []ExplorerLane) []ExplorerLane {
	out := make([]ExplorerLane, 0, len(src))
	for _, ln := range src {
		if ln.State != "blocked" {
			continue
		}
		cp := ExplorerLane{Verb: ln.Verb, Target: ln.Target, State: ln.State}
		for _, hp := range ln.Hops {
			cp.Hops = append(cp.Hops, ExplorerHop{Step: hp.Step, Role: hp.Role, Verb: hp.Verb, Target: hp.Target})
		}
		out = append(out, cp)
	}
	return out
}

func parseRuleAgentComment(src string) string {
	for _, rawLine := range strings.Split(src, "\n") {
		line := strings.TrimSpace(rawLine)
		if after, ok := strings.CutPrefix(line, "# @agent:"); ok {
			return NormalizeAgentName(after)
		}
	}
	return ""
}

func customRuleToUnifiedItem(r OwnerCustomRule) UnifiedRuleItem {
	who := "All agents"
	agentVal := NormalizeAgentName(r.Agent)
	if agentVal == "" {
		agentVal = parseRuleAgentComment(r.ILangSource)
	}
	if agentVal != "" {
		who = titleWord(agentVal)
	}
	isGlobal := r.Scope == "system" || r.TargetShard == "" || r.TargetShard == "safety"
	where := "All spaces"
	scope := "system"
	if !isGlobal {
		where = r.TargetShard
		scope = "space"
	}

	uMeta, _, _, hasUniversalMeta := ParseUniversalRuleSourceWithPolicy(r.ILangSource)
	ruleZone := "context"
	ruleEffect := "deny"
	var roundTripSpec *UniversalRuleSpec
	if hasUniversalMeta {
		ruleZone = nonEmptyOr(uMeta.Zone, "context")
		ruleEffect = nonEmptyOr(uMeta.Effect, "deny")
		if uMeta.RequiresApproval {
			ruleEffect = "require_approval"
		}
		roundTripSpec = uMeta.Spec
	}

	lanes, condHops, commentUsedIDs := parseBoundaryLanes(r.ILangSource, r.TemplateKind, r.TargetPattern)
	usedIDs := append([]string(nil), r.UsesRuleIDs...)
	for _, uid := range commentUsedIDs {
		if !slices.Contains(usedIDs, uid) {
			usedIDs = append(usedIDs, uid)
		}
	}

	var whatParts []string
	var sentenceParts []string
	var antiBypass []string
	maxHops := max(1, len(condHops)+1)
	if len(condHops) == 0 {
		maxHops = 1
	}
	isNested := len(usedIDs) > 0
	for _, ch := range condHops {
		if len(ch.Branches) >= 2 {
			isNested = true
		}
	}
	for _, ln := range lanes {
		if len(ln.Hops) > maxHops {
			maxHops = len(ln.Hops)
		}
		if ln.State == "blocked" {
			lbl := humanizeActionLabel(ln.Verb, ln.Target)
			whatParts = append(whatParts, lbl)
			sentenceParts = append(sentenceParts, strings.ToLower(lbl))
			if len(antiBypass) == 0 && len(ln.Hops) > 0 {
				antiBypass = ln.Hops[len(ln.Hops)-1].AntiBypass
			}
		}
	}
	what := strings.Join(whatParts, " · ")
	if what == "" {
		what = humanizeActionLabel("Block", nonEmptyOr(r.TargetPattern, "Custom protection"))
	}
	title := what
	if len(condHops) > 0 {
		var hopLabels []string
		for _, ch := range condHops {
			if lbl := formatConditionHopTitleLabel(ch); lbl != "" {
				hopLabels = append(hopLabels, lbl)
			}
		}
		if len(hopLabels) > 0 {
			title = strings.Join(hopLabels, " → ") + " → " + what
		}
	}
	wherePhrase := "across all spaces"
	if !isGlobal {
		wherePhrase = "in " + where
	}
	sentence := fmt.Sprintf("%s cannot %s %s.", who, strings.Join(sentenceParts, " or "), wherePhrase)
	if ruleEffect == "allow" && len(sentenceParts) > 0 {
		sentence = fmt.Sprintf("Exception: %s may %s %s.", who, strings.Join(sentenceParts, " or "), wherePhrase)
	} else if len(condHops) > 0 && len(sentenceParts) > 0 {
		var condWords []string
		for _, ch := range condHops {
			condWords = append(condWords, strings.ToLower(formatConditionHopTitleLabel(ch)))
		}
		sentence = fmt.Sprintf("If %s, %s cannot %s %s.", strings.Join(condWords, " → "), who, strings.Join(sentenceParts, " or "), wherePhrase)
	} else if len(sentenceParts) == 0 {
		sentence = nonEmptyOr(r.Prose, fmt.Sprintf("%s protected %s.", who, wherePhrase))
	}

	isLocked := ruleZone == "public"
	fwLayer := ""
	if r.Paused {
		fwLayer = "off"
	}
	return UnifiedRuleItem{
		ID:            r.RuleID,
		Source:        "custom",
		CustomRuleID:  r.RuleID,
		RuleSet:       strings.TrimSpace(r.RuleSet),
		RuleSetID:     strings.TrimSpace(r.RuleSetID),
		Title:         title,
		Sentence:      sentence,
		Who:           who,
		What:          what,
		Where:         where,
		Scope:         scope,
		Zone:          ruleZone,
		Effect:        ruleEffect,
		FirewallLayer: fwLayer,
		HopCount:      maxHops,
		IsNested:      isNested,
		UsesRuleIDs:   usedIDs,
		AntiBypass:    antiBypass,
		Enabled:       !r.Paused,
		Removable:     true,
		Toggleable:    !isLocked,
		Locked:        isLocked,
		Prose:         r.Prose,
		Spec:          roundTripSpec,
		Lanes:         lanes,
	}
}

func stripLeadingIfWhenWord(s string) string {
	low := strings.ToLower(s)
	for _, pref := range []string{"if ", "when ", "after "} {
		if strings.HasPrefix(low, pref) {
			return strings.TrimSpace(s[len(pref):])
		}
	}
	return s
}

func parseBoundaryLanes(src, fallbackKind, fallbackTarget string) ([]ExplorerLane, []TypeaheadConditionHop, []string) {
	var lanes []ExplorerLane
	condHops, usedIDs := parseChainHopComments(src)
	var prefixHops []ExplorerHop
	for idx, ch := range condHops {
		eh := ExplorerHop{
			Step:   idx + 1,
			Role:   "condition",
			Verb:   ch.Verb,
			Target: ch.Target,
		}
		for _, br := range ch.Branches {
			eh.Branches = append(eh.Branches, ExplorerHop{
				Step:   idx + 1,
				Role:   "condition",
				Verb:   br.Verb,
				Target: br.Target,
			})
		}
		prefixHops = append(prefixHops, eh)
	}
	makeLane := func(tool, verb, target string) ExplorerLane {
		hops := append([]ExplorerHop(nil), prefixHops...)
		hops = append(hops, ExplorerHop{
			Step:       len(hops) + 1,
			Role:       "action",
			Verb:       verb,
			Target:     target,
			AntiBypass: shellcanon.AntiBypassProofs(tool, target),
		})
		return ExplorerLane{Verb: verb, Target: target, State: "blocked", Hops: hops}
	}

	for _, body := range extractBlockBodiesLex(src, "::BOUNDARY{") {
		kv := parsePipeKV(body)
		tool := firstNonEmptyStr(kv["tool"], kv["verb"])
		target := firstNonEmptyStr(kv["target_contains"], kv["door"], kv["memory_op"], fallbackTarget)
		if target != "" {
			lanes = append(lanes, makeLane(tool, verbForTool(tool), target))
		}
	}

	if len(lanes) == 0 {
		seenTargets := make(map[string]bool)
		for _, body := range extractBlockBodiesLex(src, "::RULE{") {
			if !strings.Contains(body, "requested_action(") && !strings.Contains(body, "forbid_") {
				continue
			}
			tool := extractMangleToolClassLex(body)
			target := firstNonEmptyStr(extractMangleStringCallArgLex(body, ":string:contains("), extractMangleDoorArgLex(body), fallbackTarget)
			key := tool + "|" + target
			if target != "" && !seenTargets[key] {
				seenTargets[key] = true
				lanes = append(lanes, makeLane(tool, verbForTool(tool), target))
			}
		}
	}

	if len(lanes) == 0 && strings.TrimSpace(fallbackTarget) != "" {
		tool := fallbackToolForKind(fallbackKind)
		lanes = append(lanes, makeLane(tool, verbForTool(tool), fallbackTarget))
	}
	return lanes, condHops, usedIDs
}

func fallbackToolForKind(kind string) string {
	switch strings.ToLower(strings.TrimSpace(kind)) {
	case "forbid_cmd", "shell":
		return "shell"
	case "forbid_write", "file_write":
		return "file_write"
	case "forbid_read", "file_read":
		return "file_read"
	case "forbid_delete", "file_delete", "delete":
		return "DEL"
	case "forbid_network", "network":
		return "network"
	case "forbid_mcp", "mcp":
		return "mcp"
	case "forbid_door", "door", "door_unlock":
		return "door"
	case "forbid_untrusted_memory", "memory_export":
		return "memory_export"
	default:
		return kind
	}
}

func extractBlockBodiesLex(src, openTag string) []string {
	var out []string
	rem := src
	for {
		idx := strings.Index(rem, openTag)
		if idx < 0 {
			break
		}
		rem = rem[idx+len(openTag):]
		end := strings.IndexByte(rem, '}')
		if end < 0 {
			break
		}
		out = append(out, rem[:end])
		rem = rem[end+1:]
	}
	return out
}

func extractMangleStringCallArgLex(clause, prefix string) string {
	idx := strings.Index(clause, prefix)
	if idx < 0 {
		return ""
	}
	sub := clause[idx+len(prefix):]
	end := strings.IndexByte(sub, ')')
	if end < 0 {
		return ""
	}
	args := extractQuotedLiteralsLex(sub[:end])
	if len(args) > 0 {
		return args[len(args)-1]
	}
	return ""
}

func extractMangleToolClassLex(clause string) string {
	for _, marker := range []string{`context_attr("gate_tool_class",`, `req_tool(`} {
		if idx := strings.Index(clause, marker); idx >= 0 {
			sub := clause[idx+len(marker):]
			if end := strings.IndexByte(sub, ')'); end >= 0 {
				if q := extractQuotedLiteralsLex(sub[:end]); len(q) > 0 {
					return q[0]
				}
			}
		}
	}
	if strings.Contains(clause, `"DEL"`) {
		return "DEL"
	}
	if strings.Contains(clause, "door_name") || strings.Contains(clause, "req_door_unlock") {
		return "door"
	}
	return ""
}

func extractMangleDoorArgLex(clause string) string {
	for _, marker := range []string{`context_attr("door_name",`, `req_door_unlock(`} {
		if idx := strings.Index(clause, marker); idx >= 0 {
			sub := clause[idx+len(marker):]
			if end := strings.IndexByte(sub, ')'); end >= 0 {
				if q := extractQuotedLiteralsLex(sub[:end]); len(q) > 0 {
					return q[len(q)-1]
				}
			}
		}
	}
	return ""
}

func extractQuotedLiteralsLex(s string) []string {
	var out []string
	for i := 0; i < len(s); i++ {
		if s[i] != '"' {
			continue
		}
		j := i + 1
		for j < len(s) {
			if s[j] == '\\' && j+1 < len(s) {
				j += 2
				continue
			}
			if s[j] == '"' {
				break
			}
			j++
		}
		if j < len(s) {
			if uq, err := strconv.Unquote(s[i : j+1]); err == nil {
				out = append(out, uq)
			}
			i = j
		}
	}
	return out
}
