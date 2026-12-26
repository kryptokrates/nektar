package ilangpack

import (
	"fmt"
	"slices"
	"strings"
)

// OwnerRuleSet groups multiple user-authored rules (and optional built-in Rule Packs) under a named summary bundle.
type OwnerRuleSet struct {
	ID        string   `json:"id"`
	Name      string   `json:"name"`
	Summary   string   `json:"summary"`
	Space     string   `json:"space,omitempty"`
	RuleIDs   []string `json:"ruleIds"`
	PackIDs   []string `json:"packIds,omitempty"`
	Enabled   bool     `json:"enabled"`
	Deleted   bool     `json:"deleted,omitempty"`
	CreatedAt int64    `json:"createdAt"`
	UpdatedAt int64    `json:"updatedAt"`
}

// SavedAllowGrant tracks a toggleable Proven Grant (`allow_tool`) across pause/resume cycles.
type SavedAllowGrant struct {
	ID           string         `json:"id"`
	ActiveRuleID string         `json:"activeRuleId"`
	Grant        AllowGrantView `json:"grant"`
	RuleSet      string         `json:"ruleSet,omitempty"`
	RuleSetID    string         `json:"ruleSetId,omitempty"`
	Paused       bool           `json:"paused,omitempty"`
	Deleted      bool           `json:"deleted,omitempty"`
	CreatedAt    int64          `json:"createdAt"`
	UpdatedAt    int64          `json:"updatedAt"`
}

// RuleSetView enriches an OwnerRuleSet with live active/total/locked counts and trigger telemetry.
type RuleSetView struct {
	OwnerRuleSet
	TotalCount   int `json:"totalCount"`
	ActiveCount  int `json:"activeCount"`
	LockedCount  int `json:"lockedCount"`
	TriggerCount int `json:"triggerCount"`
}

// SynthesizeRuleSetName derives a short, zero-configuration default title for a Rule Set from its members.
func SynthesizeRuleSetName(ruleTitles, packLabels []string) string {
	var parts []string
	for _, t := range ruleTitles {
		if clean := strings.TrimSpace(t); clean != "" {
			parts = append(parts, clean)
		}
	}
	for _, p := range packLabels {
		if clean := strings.TrimSpace(p); clean != "" {
			parts = append(parts, clean)
		}
	}
	if len(parts) == 0 {
		return "Custom Rule Set"
	}
	head := parts[0]
	if len(head) > 38 {
		head = strings.TrimSpace(head[:35]) + "…"
	}
	if len(parts) == 1 {
		return head + " Set"
	}
	if len(parts) == 2 {
		return fmt.Sprintf("%s + 1 rule", head)
	}
	return fmt.Sprintf("%s + %d rules", head, len(parts)-1)
}

// SynthesizeRuleSetSummary builds a concise 1-line plain-English summary from member rule titles and packs.
func SynthesizeRuleSetSummary(ruleTitles, packLabels []string) string {
	var parts []string
	for _, t := range ruleTitles {
		if clean := strings.TrimSpace(t); clean != "" {
			parts = append(parts, clean)
		}
	}
	for _, p := range packLabels {
		if clean := strings.TrimSpace(p); clean != "" {
			parts = append(parts, "Pack: "+clean)
		}
	}
	if len(parts) == 0 {
		return "Custom rule set"
	}
	if len(parts) <= 3 {
		return strings.Join(parts, " · ")
	}
	return fmt.Sprintf("%s · +%d more", strings.Join(parts[:3], " · "), len(parts)-3)
}

// SavedGrantToUnifiedItem converts a tracked SavedAllowGrant (including paused grants) into a UnifiedRuleItem.
func SavedGrantToUnifiedItem(sg SavedAllowGrant) UnifiedRuleItem {
	g := sg.Grant
	if sg.ActiveRuleID != "" {
		g.RuleID = sg.ActiveRuleID
	} else if g.RuleID == "" {
		g.RuleID = sg.ID
	}
	it := allowGrantToUnifiedItem(g)
	it.ID = sg.ID
	it.CustomRuleID = sg.ID
	it.RuleSet = strings.TrimSpace(sg.RuleSet)
	it.RuleSetID = strings.TrimSpace(sg.RuleSetID)
	it.Enabled = !sg.Paused
	it.Toggleable = true
	it.Removable = true
	if sg.Paused {
		it.FirewallLayer = "off"
	}
	return it
}

// BuildRuleSetViews projects saved OwnerRuleSets (plus implicit RuleSet groupings from imported/tagged rules)
// against the active space's UnifiedRuleItems.
func BuildRuleSetViews(sets []OwnerRuleSet, items []UnifiedRuleItem, activeSpace string) []RuleSetView {
	sp := strings.TrimSpace(activeSpace)
	byID := indexRuleItemsByID(items)
	out := make([]RuleSetView, 0, len(sets)+2)
	coveredNames := make(map[string]bool, len(sets))
	coveredRuleIDs := make(map[string]bool)

	for _, s := range sets {
		if s.Deleted {
			continue
		}
		v := projectSingleRuleSetView(s, items, byID)
		spaceMatches := s.Space == "" || s.Space == "safety" || sp == "" || strings.EqualFold(s.Space, sp)
		if !spaceMatches && v.TotalCount == 0 {
			continue
		}
		if clean := strings.ToLower(strings.TrimSpace(v.Name)); clean != "" {
			coveredNames[clean] = true
		}
		for _, rid := range v.RuleIDs {
			coveredRuleIDs[rid] = true
		}
		out = append(out, v)
	}
	out = append(out, synthesizeImplicitRuleSetViews(items, coveredNames, coveredRuleIDs)...)
	return out
}

func synthesizeImplicitRuleSetViews(items []UnifiedRuleItem, coveredNames, coveredRuleIDs map[string]bool) []RuleSetView {
	type group struct {
		name   string
		space  string
		items  []UnifiedRuleItem
		titles []string
	}
	var order []string
	byLow := make(map[string]*group)
	for _, it := range items {
		if it.Source == "pack" || coveredRuleIDs[it.ID] || (it.CustomRuleID != "" && coveredRuleIDs[it.CustomRuleID]) {
			continue
		}
		rsName := strings.TrimSpace(it.RuleSet)
		if rsName == "" {
			continue
		}
		low := strings.ToLower(rsName)
		if coveredNames[low] {
			continue
		}
		g, ok := byLow[low]
		if !ok {
			sp := ""
			if it.Scope == "space" && it.Where != "" && !strings.EqualFold(it.Where, "All spaces") {
				sp = it.Where
			}
			g = &group{name: rsName, space: sp}
			byLow[low] = g
			order = append(order, low)
		}
		g.items = append(g.items, it)
		g.titles = append(g.titles, nonEmptyOr(it.Title, it.What))
	}

	out := make([]RuleSetView, 0, len(order))
	for _, low := range order {
		g := byLow[low]
		slug := slugifyAlphaNumLower(g.name)
		if slug == "" {
			slug = "bundle"
		}
		v := RuleSetView{
			OwnerRuleSet: OwnerRuleSet{
				ID:      "implicit:" + slug,
				Name:    g.name,
				Summary: SynthesizeRuleSetSummary(g.titles, nil),
				Space:   g.space,
			},
			TotalCount: len(g.items),
		}
		for _, it := range g.items {
			rid := nonEmptyOr(it.CustomRuleID, it.ID)
			v.RuleIDs = append(v.RuleIDs, rid)
			if it.Enabled {
				v.ActiveCount++
			}
			if it.Locked {
				v.LockedCount++
			}
			v.TriggerCount += it.TriggerCount
		}
		v.Enabled = v.ActiveCount > 0
		out = append(out, v)
	}
	return out
}

func indexRuleItemsByID(items []UnifiedRuleItem) map[string]UnifiedRuleItem {
	byID := make(map[string]UnifiedRuleItem, len(items)*2)
	for _, it := range items {
		byID[it.ID] = it
		if it.CustomRuleID != "" {
			byID[it.CustomRuleID] = it
		}
		if it.AllowGrant != nil && it.AllowGrant.RuleID != "" {
			byID[it.AllowGrant.RuleID] = it
		}
		if it.PackID != "" {
			byID["pack_"+it.PackID] = it
		}
	}
	return byID
}

func projectSingleRuleSetView(s OwnerRuleSet, items []UnifiedRuleItem, byID map[string]UnifiedRuleItem) RuleSetView {
	v := RuleSetView{OwnerRuleSet: s}
	var memberTitles, packLabels []string
	counted := make(map[string]bool)
	addItem := func(it UnifiedRuleItem) {
		if counted[it.ID] {
			return
		}
		counted[it.ID] = true
		v.TotalCount++
		if it.Enabled {
			v.ActiveCount++
		}
		if it.Locked {
			v.LockedCount++
		}
		v.TriggerCount += it.TriggerCount
		if it.PackID != "" {
			packLabels = append(packLabels, it.Title)
		} else {
			memberTitles = append(memberTitles, nonEmptyOr(it.Title, it.What))
		}
	}
	for _, rid := range s.RuleIDs {
		if it, ok := byID[rid]; ok {
			addItem(it)
		}
	}
	for _, pid := range s.PackIDs {
		if it, ok := byID["pack_"+pid]; ok {
			addItem(it)
		}
	}
	for _, it := range items {
		if (s.ID != "" && it.RuleSetID == s.ID) || (s.Name != "" && strings.EqualFold(it.RuleSet, s.Name)) {
			addItem(it)
			if it.CustomRuleID != "" && !slices.Contains(v.RuleIDs, it.CustomRuleID) {
				v.RuleIDs = append(v.RuleIDs, it.CustomRuleID)
			}
		}
	}
	if strings.TrimSpace(v.Name) == "" {
		v.Name = SynthesizeRuleSetName(memberTitles, packLabels)
	}
	if strings.TrimSpace(v.Summary) == "" {
		v.Summary = SynthesizeRuleSetSummary(memberTitles, packLabels)
	}
	if v.TotalCount > 0 {
		v.Enabled = v.ActiveCount > 0
	}
	return v
}
