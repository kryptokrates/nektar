package studio

import (
	"fmt"
	"strings"

	"github.com/kryptokrates/nektar/internal/ilangpack"
)

// RuleSetMemberDraft describes one staged member rule or Proven Grant inside a Rule Set composer draft.
type RuleSetMemberDraft struct {
	RuleID     string                       `json:"ruleId,omitempty"`
	Spec       *ilangpack.UniversalRuleSpec `json:"spec,omitempty"`
	AllowGrant *ilangpack.AllowGrantView    `json:"allowGrant,omitempty"`
}

// RuleSetDraftInput configures pre-Save whole-set validation and impact preview for a Rule Set.
type RuleSetDraftInput struct {
	ID      string               `json:"id,omitempty"`
	Name    string               `json:"name"`
	Summary string               `json:"summary,omitempty"`
	Space   string               `json:"space,omitempty"`
	Members []RuleSetMemberDraft `json:"members"`
	PackIDs []string             `json:"packIds,omitempty"`
}

// RuleSetAnalysisResult reports combined validation, roll-up summary, per-member diagnostics, and impact diff.
type RuleSetAnalysisResult struct {
	OK             bool                 `json:"ok"`
	Valid          bool                 `json:"valid"`
	Name           string               `json:"name"`
	Summary        string               `json:"summary"`
	Issues         []RuleLintIssue      `json:"issues"`
	MemberAnalyses []RuleAnalysisResult `json:"memberAnalyses"`
	Impact         RuleImpactSummary    `json:"impact"`
}

// ApplySandboxOverrides returns a shallow copy of snap with virtual What-If mute/enable overrides applied in memory.
func ApplySandboxOverrides(snap StudioSnapshot, disabledIDs, enabledIDs []string) (StudioSnapshot, bool) {
	if len(disabledIDs) == 0 && len(enabledIDs) == 0 {
		return snap, false
	}
	dis := toTrimmedSet(disabledIDs)
	ena := toTrimmedSet(enabledIDs)
	if len(dis) == 0 && len(ena) == 0 {
		return snap, false
	}
	cp := snap
	changed := false
	next := make([]StudioEvalCandidate, 0, len(snap.Candidates)+len(snap.PausedCandidates))
	for _, c := range snap.Candidates {
		if matchesOverrideSet(c, dis) {
			changed = true
			continue
		}
		next = append(next, c)
	}
	for _, pc := range snap.PausedCandidates {
		if matchesOverrideSet(pc, ena) && !matchesOverrideSet(pc, dis) {
			next = append(next, pc)
			changed = true
		}
	}
	cp.Candidates = next
	return cp, changed
}

func toTrimmedSet(ids []string) map[string]bool {
	m := make(map[string]bool, len(ids))
	for _, id := range ids {
		if t := strings.TrimSpace(id); t != "" {
			m[t] = true
		}
	}
	return m
}

func matchesOverrideSet(c StudioEvalCandidate, set map[string]bool) bool {
	if len(set) == 0 {
		return false
	}
	if set[c.ID] || (c.RuleSetID != "" && set[c.RuleSetID]) {
		return true
	}
	if after, ok := strings.CutPrefix(c.ID, "pack_"); ok && set[after] {
		return true
	}
	return false
}

// StudioMemberSimMatch reports whether one individual lane of a Rule Set matched the simulated event.
type StudioMemberSimMatch struct {
	Index   int    `json:"index"`
	RuleID  string `json:"ruleId,omitempty"`
	Title   string `json:"title"`
	Zone    string `json:"zone"`
	Effect  string `json:"effect"`
	Matched bool   `json:"matched"`
}

// SimulateRequest configures single-rule, multi-lane Rule Set, or full-stack studio simulation.
type SimulateRequest struct {
	Event        RuleEvalEvent
	DraftSpec    *ilangpack.UniversalRuleSpec
	DraftGrant   *ilangpack.AllowGrantView
	DraftMembers []RuleSetMemberDraft
	DraftPackIDs []string
	FocusIDs     []string
	Isolated     bool
}

// AnalyzeRuleSetDraft validates all staged members of a Rule Set together and computes their combined impact.
func AnalyzeRuleSetDraft(in RuleSetDraftInput, snap StudioSnapshot, events []RuleEvalEvent, fallbackNow int64) RuleSetAnalysisResult {
	res := RuleSetAnalysisResult{
		OK:             true,
		Valid:          true,
		Name:           strings.TrimSpace(in.Name),
		Issues:         []RuleLintIssue{},
		MemberAnalyses: make([]RuleAnalysisResult, 0, len(in.Members)),
	}
	if len(in.Members) == 0 && len(in.PackIDs) == 0 {
		res.Valid = false
		res.Issues = append(res.Issues, RuleLintIssue{Level: "error", Code: "empty_set", Message: "Add at least one rule or built-in Rule Pack to this Rule Set."})
	}

	var titles []string
	var syntheticOverview []ilangpack.UnifiedRuleItem
	syntheticOverview = append(syntheticOverview, snap.Overview...)
	simSnap := snap
	simSnap.Candidates = append([]StudioEvalCandidate(nil), snap.Candidates...)

	for idx, m := range in.Members {
		an := analyzeOneSetMember(idx, m, in.Space, snap, syntheticOverview, fallbackNow)
		res.MemberAnalyses = append(res.MemberAnalyses, an)
		if !an.Valid {
			res.Valid = false
			res.Issues = append(res.Issues, RuleLintIssue{
				Level:   "error",
				Code:    "invalid_member",
				Message: fmt.Sprintf("Rule #%d: %s", idx+1, nonEmpty(an.FixHint, "incomplete rule")),
			})
			continue
		}
		titles = append(titles, nonEmpty(an.Title, fmt.Sprintf("Rule #%d", idx+1)))
		for _, iss := range an.Issues {
			if iss.Level == "warn" || iss.Level == "error" {
				res.Issues = append(res.Issues, RuleLintIssue{
					Level:   iss.Level,
					Code:    iss.Code,
					Message: fmt.Sprintf("Rule #%d (%s): %s", idx+1, an.Title, iss.Message),
				})
			}
		}
		syntheticOverview = append(syntheticOverview, memberAnalysisToOverviewItem(idx, an))
		if len(an.MangleClauses) > 0 {
			simSnap.Candidates = append(simSnap.Candidates, StudioEvalCandidate{
				ID: fmt.Sprintf("_set_member_%d", idx), Title: an.Title,
				Zone: nonEmpty(an.Zone, "context"), Effect: nonEmpty(an.Effect, "deny"),
				Source: "draft", LawRules: an.MangleClauses,
			})
		}
	}

	packLabels := collectPackLabels(in.PackIDs, &simSnap)
	if res.Name == "" {
		res.Name = ilangpack.SynthesizeRuleSetName(titles, packLabels)
	}
	res.Summary = strings.TrimSpace(in.Summary)
	if res.Summary == "" {
		res.Summary = ilangpack.SynthesizeRuleSetSummary(titles, packLabels)
	}
	if res.Valid && len(events) > 0 {
		res.Impact = computeSetCombinedImpact(snap, simSnap, events, fallbackNow)
	}
	return res
}

// SimulateStudioRequest evaluates a tool/Vault/memory call against either an isolated Rule/Rule Set or the full active stack.
func SimulateStudioRequest(snap StudioSnapshot, req SimulateRequest, fallbackNow int64) StudioSimulationResult {
	draftCands, laneCands := compileDraftSimulationCandidates(snap, req, fallbackNow)
	workSnap := snap
	if req.Isolated {
		workSnap.Candidates = buildIsolatedCandidateSet(snap, req.FocusIDs, draftCands)
		if len(laneCands) == 0 && len(req.FocusIDs) > 0 {
			laneCands = workSnap.Candidates
		}
	} else if len(draftCands) > 0 {
		workSnap.Candidates = append(append([]StudioEvalCandidate(nil), snap.Candidates...), draftCands...)
	}
	sim := SimulateStudioEvent(workSnap, req.Event, fallbackNow, nil)
	if len(laneCands) > 0 {
		sim.MemberMatches = evaluateMemberLaneMatches(workSnap, req.Event, laneCands, fallbackNow)
	}
	return sim
}

func compileDraftSimulationCandidates(snap StudioSnapshot, req SimulateRequest, now int64) (allDraft, laneCands []StudioEvalCandidate) {
	if len(req.DraftMembers) > 0 || len(req.DraftPackIDs) > 0 {
		for idx, m := range req.DraftMembers {
			an := analyzeOneSetMember(idx, m, req.Event.Space, snap, snap.Overview, now)
			cand := StudioEvalCandidate{
				ID:     nonEmpty(m.RuleID, fmt.Sprintf("_set_lane_%d", idx)),
				Title:  nonEmpty(an.Title, fmt.Sprintf("Rule #%d", idx+1)),
				Zone:   nonEmpty(an.Zone, "context"),
				Effect: nonEmpty(an.Effect, "deny"),
				Source: "draft",
			}
			if an.Valid && len(an.MangleClauses) > 0 {
				cand.LawRules = an.MangleClauses
				allDraft = append(allDraft, cand)
			}
			laneCands = append(laneCands, cand)
		}
		tmp := snap
		_ = collectPackLabels(req.DraftPackIDs, &tmp)
		want := toTrimmedSet(req.DraftPackIDs)
		for _, c := range tmp.Candidates {
			if after, ok := strings.CutPrefix(c.ID, "pack_"); ok && want[after] {
				allDraft = append(allDraft, c)
				laneCands = append(laneCands, c)
			}
		}
		return allDraft, laneCands
	}
	if req.DraftGrant != nil {
		an := AnalyzeAllowGrantDraft(*req.DraftGrant, snap, nil, now)
		if an.Valid && len(an.MangleClauses) > 0 {
			c := StudioEvalCandidate{ID: "_draft_grant", Title: an.Title, Zone: "context", Effect: "allow_proven", Source: "draft", LawRules: an.MangleClauses}
			return []StudioEvalCandidate{c}, []StudioEvalCandidate{c}
		}
	} else if req.DraftSpec != nil && req.DraftSpec.IsRule {
		an := AnalyzeRuleDraft(*req.DraftSpec, snap.Overview, nil)
		if an.Valid && len(an.MangleClauses) > 0 {
			c := StudioEvalCandidate{ID: "_draft_spec", Title: nonEmpty(an.Title, "Draft rule"), Zone: an.Zone, Effect: an.Effect, Source: "draft", LawRules: an.MangleClauses}
			return []StudioEvalCandidate{c}, []StudioEvalCandidate{c}
		}
	}
	return nil, nil
}

func buildIsolatedCandidateSet(snap StudioSnapshot, focusIDs []string, draftCands []StudioEvalCandidate) []StudioEvalCandidate {
	if len(draftCands) > 0 && len(focusIDs) == 0 {
		return draftCands
	}
	want := toTrimmedSet(focusIDs)
	var out []StudioEvalCandidate
	seen := make(map[string]bool)
	add := func(c StudioEvalCandidate) {
		if !seen[c.ID] {
			seen[c.ID] = true
			out = append(out, c)
		}
	}
	for _, c := range snap.Candidates {
		if matchesOverrideSet(c, want) {
			add(c)
		}
	}
	for _, pc := range snap.PausedCandidates {
		if matchesOverrideSet(pc, want) {
			add(pc)
		}
	}
	for _, dc := range draftCands {
		add(dc)
	}
	return out
}

func evaluateMemberLaneMatches(snap StudioSnapshot, rawEv RuleEvalEvent, laneCands []StudioEvalCandidate, now int64) []StudioMemberSimMatch {
	ev := NormalizeStudioEvent(rawEv, now)
	baseFacts := studioCommittedFacts(snap.BaseFacts, "__studio_base__")
	evs := []RuleEvalEvent{ev}
	if ev.ActionScope == "tool_classes" && ev.ActionClass == "shell" && strings.TrimSpace(ev.Target) != "" && ev.Actor != "owner" {
		if subs := decomposeShellStudioEvents(ev); len(subs) > 0 {
			evs = subs
		}
	}
	out := make([]StudioMemberSimMatch, 0, len(laneCands))
	for idx, c := range laneCands {
		matched := false
		for _, subEv := range evs {
			atoms := BuildStudioEventAtoms(subEv, subEv.AtUnix)
			if evalStudioCandidate(c, baseFacts, atoms) {
				matched = true
				break
			}
		}
		out = append(out, StudioMemberSimMatch{
			Index:   idx,
			RuleID:  c.ID,
			Title:   c.Title,
			Zone:    c.Zone,
			Effect:  c.Effect,
			Matched: matched,
		})
	}
	return out
}

func analyzeOneSetMember(idx int, m RuleSetMemberDraft, defaultSpace string, snap StudioSnapshot, ov []ilangpack.UnifiedRuleItem, now int64) RuleAnalysisResult {
	_ = idx
	if m.AllowGrant != nil {
		g := *m.AllowGrant
		if strings.TrimSpace(g.Space) == "" && strings.TrimSpace(defaultSpace) != "" {
			g.Space = strings.TrimSpace(defaultSpace)
		}
		cpSnap := snap
		cpSnap.Overview = ov
		return AnalyzeAllowGrantDraft(g, cpSnap, nil, now)
	}
	if m.Spec != nil {
		sp := *m.Spec
		sp.IsRule = true
		if strings.TrimSpace(sp.Space) == "" && strings.TrimSpace(defaultSpace) != "" {
			sp.Space = strings.TrimSpace(defaultSpace)
		}
		return AnalyzeRuleDraft(sp, ov, nil)
	}
	return RuleAnalysisResult{OK: true, Valid: false, FixHint: "empty member rule"}
}

func memberAnalysisToOverviewItem(idx int, an RuleAnalysisResult) ilangpack.UnifiedRuleItem {
	who := "All agents"
	what := an.Title
	if an.AllowGrant != nil {
		who = an.AllowGrant.Agent
		what = an.AllowGrant.Prefix
	} else if an.Spec != nil {
		if an.Spec.SubjectScope == "agent" && len(an.Spec.Agents) > 0 {
			who = strings.Join(an.Spec.Agents, ", ")
		} else if an.Spec.SubjectScope == "untrusted_channels" {
			who = "untrusted"
		}
		if len(an.Spec.Targets) > 0 && an.Spec.Targets[0].Pattern != "" {
			what = an.Spec.Targets[0].Pattern
		}
	}
	return ilangpack.UnifiedRuleItem{
		ID: fmt.Sprintf("_draft_%d", idx), Source: "custom", Title: an.Title,
		Who: who, What: what, Zone: nonEmpty(an.Zone, "context"),
		Effect: nonEmpty(an.Effect, "deny"), Enabled: true, Spec: an.Spec, AllowGrant: an.AllowGrant,
		Lanes: []ilangpack.ExplorerLane{{Verb: "Guard", Target: what, State: "blocked"}},
	}
}

func collectPackLabels(packIDs []string, simSnap *StudioSnapshot) []string {
	if len(packIDs) == 0 {
		return nil
	}
	want := toTrimmedSet(packIDs)
	var labels []string
	for _, pc := range simSnap.PausedCandidates {
		if after, ok := strings.CutPrefix(pc.ID, "pack_"); ok && want[after] {
			simSnap.Candidates = append(simSnap.Candidates, pc)
			labels = append(labels, pc.Title)
		}
	}
	for _, c := range simSnap.Candidates {
		if after, ok := strings.CutPrefix(c.ID, "pack_"); ok && want[after] {
			if !containsString(labels, c.Title) {
				labels = append(labels, c.Title)
			}
		}
	}
	return labels
}

func containsString(xs []string, target string) bool {
	for _, x := range xs {
		if x == target {
			return true
		}
	}
	return false
}

func computeSetCombinedImpact(beforeSnap, afterSnap StudioSnapshot, events []RuleEvalEvent, fallbackNow int64) RuleImpactSummary {
	impact := RuleImpactSummary{Total: len(events), Rows: make([]RuleImpactRow, 0, len(events))}
	for _, ev := range events {
		before := SimulateStudioEvent(beforeSnap, ev, fallbackNow, nil)
		after := SimulateStudioEvent(afterSnap, ev, fallbackNow, nil)
		changed := before.Verdict != after.Verdict || before.EffectiveOutcome != after.EffectiveOutcome
		if changed {
			impact.Changed++
			switch after.EffectiveOutcome {
			case "block_denied", "block_strict_unprovable":
				impact.NewlyDenied++
			case "require_approval":
				impact.NewlyApproval++
			default:
				impact.NewlyAllowed++
			}
		}
		impact.Rows = append(impact.Rows, RuleImpactRow{
			Event: ev, Before: formatImpactState(before), After: formatImpactState(after), Changed: changed, AfterReason: after.Reason,
		})
	}
	return impact
}
