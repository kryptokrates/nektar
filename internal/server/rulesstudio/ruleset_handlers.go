package rulesstudio

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/kryptokrates/nektar/internal/glasswall"
	"github.com/kryptokrates/nektar/internal/ilangpack"
	"github.com/kryptokrates/nektar/internal/ilangpack/studio"
	"github.com/kryptokrates/nektar/internal/judge"
)

const (
	kindOwnerRuleSet    = "owner-rule-set"
	kindSavedAllowGrant = "owner-allow-grant"
)

func (h *Handler) registerRuleSetRoutes(mux *http.ServeMux) {
	mux.Handle("POST /v1/ilang/custom-rules/toggle", h.d.WithOperator(http.HandlerFunc(h.handleToggleCustomRuleOrGrant)))
	mux.Handle("GET /v1/rules/sets", h.d.WithAuth(http.HandlerFunc(h.handleListRuleSets)))
	mux.Handle("POST /v1/rules/sets/analyze", h.d.WithAuth(http.HandlerFunc(h.handleAnalyzeRuleSet)))
	mux.Handle("POST /v1/rules/sets", h.d.WithOperator(http.HandlerFunc(h.handleUpsertRuleSet)))
	mux.Handle("POST /v1/rules/sets/{id}/toggle", h.d.WithOperator(http.HandlerFunc(h.handleToggleRuleSet)))
	mux.Handle("DELETE /v1/rules/sets/{id}", h.d.WithOperator(http.HandlerFunc(h.handleDeleteRuleSet)))
}

// ListOwnerRuleSets replays active non-deleted OwnerRuleSet definitions from PoliciesShard.
func (h *Handler) ListOwnerRuleSets() []ilangpack.OwnerRuleSet {
	byID := make(map[string]ilangpack.OwnerRuleSet)
	var order []string
	h.d.Mem.ReplayStateFrags(judge.PoliciesShard, kindOwnerRuleSet, func(_ string, payload json.RawMessage) {
		var s ilangpack.OwnerRuleSet
		if json.Unmarshal(payload, &s) != nil || s.ID == "" {
			return
		}
		if _, seen := byID[s.ID]; !seen {
			order = append(order, s.ID)
		}
		byID[s.ID] = s
	})
	out := make([]ilangpack.OwnerRuleSet, 0, len(order))
	for _, id := range slices.Backward(order) {
		if s := byID[id]; !s.Deleted {
			out = append(out, s)
		}
	}
	return out
}

// ListSavedAllowGrants replays active non-deleted toggleable Proven Grant records.
func (h *Handler) ListSavedAllowGrants() []ilangpack.SavedAllowGrant {
	byID := make(map[string]ilangpack.SavedAllowGrant)
	var order []string
	h.d.Mem.ReplayStateFrags(judge.PoliciesShard, kindSavedAllowGrant, func(_ string, payload json.RawMessage) {
		var sg ilangpack.SavedAllowGrant
		if json.Unmarshal(payload, &sg) != nil || sg.ID == "" {
			return
		}
		if _, seen := byID[sg.ID]; !seen {
			order = append(order, sg.ID)
		}
		byID[sg.ID] = sg
	})
	out := make([]ilangpack.SavedAllowGrant, 0, len(order))
	for _, id := range slices.Backward(order) {
		if sg := byID[id]; !sg.Deleted {
			out = append(out, sg)
		}
	}
	return out
}

// MergeSavedGrantsIntoOverview binds stable toggle IDs, RuleSet links, and paused Proven Grants into items.
func (h *Handler) MergeSavedGrantsIntoOverview(space string, items []ilangpack.UnifiedRuleItem) []ilangpack.UnifiedRuleItem {
	saved := h.ListSavedAllowGrants()
	if len(saved) == 0 {
		return items
	}
	sp := strings.TrimSpace(space)
	byActive := make(map[string]*ilangpack.SavedAllowGrant, len(saved)*2)
	for i := range saved {
		sg := &saved[i]
		byActive[sg.ID] = sg
		if sg.ActiveRuleID != "" {
			byActive[sg.ActiveRuleID] = sg
		}
	}
	matchedSaved := make(map[string]bool)
	for i := range items {
		if items[i].Source != "allow_grant" {
			continue
		}
		if sg, ok := byActive[items[i].ID]; ok {
			matchedSaved[sg.ID] = true
			items[i].ID = sg.ID
			items[i].CustomRuleID = sg.ID
			items[i].RuleSet = sg.RuleSet
			items[i].RuleSetID = sg.RuleSetID
			items[i].Toggleable = true
		}
	}
	for _, sg := range saved {
		if matchedSaved[sg.ID] {
			continue
		}
		gSp := strings.TrimSpace(sg.Grant.Space)
		if gSp != "" && gSp != "safety" && sp != "" && !strings.EqualFold(gSp, sp) {
			continue
		}
		if sg.Paused {
			items = append(items, ilangpack.SavedGrantToUnifiedItem(sg))
		}
	}
	return ilangpack.SortRulesFirewallOrder(items)
}

// DeleteSavedAllowGrant permanently deletes a tracked Proven Grant (revoking it in LawBook if active).
func (h *Handler) DeleteSavedAllowGrant(ctx context.Context, id string) (*ilangpack.SavedAllowGrant, bool) {
	want := strings.TrimSpace(id)
	if want == "" {
		return nil, false
	}
	for _, sg := range h.ListSavedAllowGrants() {
		if sg.ID == want || sg.ActiveRuleID == want {
			if !sg.Paused {
				allProjects := sg.Grant.Space == "" || sg.Grant.Space == "safety"
				sp := sg.Grant.Space
				if allProjects {
					sp = ""
				}
				_ = h.d.Mem.RevokeGlassWallAllowRule(ctx, firstNonEmpty(sg.ActiveRuleID, sg.Grant.RuleID, sg.ID), sp, allProjects)
			}
			sg.Deleted = true
			sg.UpdatedAt = time.Now().Unix()
			_ = h.d.Mem.AppendKeyedStateFrag(ctx, judge.PoliciesShard, kindSavedAllowGrant, sg.ID, sg)
			return &sg, true
		}
	}
	return nil, false
}

func (h *Handler) buildOverview(ctx context.Context, sp string) []ilangpack.UnifiedRuleItem {
	if h.d.BuildOverview == nil {
		return nil
	}
	return h.d.BuildOverview(ctx, sp)
}

func (h *Handler) handleToggleCustomRuleOrGrant(w http.ResponseWriter, r *http.Request) {
	var req struct {
		RuleID  string `json:"ruleId"`
		Space   string `json:"space,omitempty"`
		Enabled bool   `json:"enabled"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 8192)).Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	id := strings.TrimSpace(req.RuleID)
	if id == "" {
		writeErr(w, http.StatusBadRequest, errors.New("ruleId is required"))
		return
	}
	if sg, ok := h.tryToggleAllowGrant(r.Context(), id, req.Space, req.Enabled); ok {
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "grant": sg, "enabled": !sg.Paused})
		return
	}
	rec, err := h.d.Mem.ToggleOwnerCustomRule(r.Context(), id, req.Enabled)
	if err != nil {
		if errors.Is(err, ilangpack.ErrPublicLockImmutable) {
			writeJSON(w, http.StatusConflict, map[string]string{"error": err.Error(), "code": "ERR_PUBLIC_LOCK_IMMUTABLE"})
			return
		}
		writeErr(w, http.StatusUnprocessableEntity, err)
		return
	}
	h.publishEvent("rules", "toggled", map[string]any{"ruleId": rec.RuleID, "enabled": !rec.Paused})
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "rule": rec, "enabled": !rec.Paused})
}

func (h *Handler) tryToggleAllowGrant(ctx context.Context, id, fallbackSpace string, enabled bool) (*ilangpack.SavedAllowGrant, bool) {
	for _, sg := range h.ListSavedAllowGrants() {
		if sg.ID == id || sg.ActiveRuleID == id {
			return h.applySavedGrantToggle(ctx, sg, enabled)
		}
	}
	sp := firstNonEmpty(strings.TrimSpace(fallbackSpace), "personal")
	for _, it := range h.buildOverview(ctx, sp) {
		if it.Source == "allow_grant" && it.AllowGrant != nil && (it.ID == id || it.AllowGrant.RuleID == id) {
			now := time.Now().Unix()
			sg := ilangpack.SavedAllowGrant{
				ID: it.AllowGrant.RuleID, ActiveRuleID: it.AllowGrant.RuleID,
				Grant: *it.AllowGrant, CreatedAt: now, UpdatedAt: now,
			}
			return h.applySavedGrantToggle(ctx, sg, enabled)
		}
	}
	return nil, false
}

func (h *Handler) applySavedGrantToggle(ctx context.Context, sg ilangpack.SavedAllowGrant, enabled bool) (*ilangpack.SavedAllowGrant, bool) {
	allProjects := sg.Grant.Space == "" || sg.Grant.Space == "safety"
	sp := sg.Grant.Space
	if allProjects {
		sp = ""
	}
	if !enabled && !sg.Paused {
		actID := firstNonEmpty(sg.ActiveRuleID, sg.Grant.RuleID, sg.ID)
		_ = h.d.Mem.RevokeGlassWallAllowRule(ctx, actID, sp, allProjects)
		sg.Paused = true
		sg.UpdatedAt = time.Now().Unix()
		_ = h.d.Mem.AppendKeyedStateFrag(ctx, judge.PoliciesShard, kindSavedAllowGrant, sg.ID, sg)
		return &sg, true
	}
	if enabled && sg.Paused {
		comp, err := h.d.Mem.CommitGlassWallAllowRule(ctx, glasswall.AllowRuleSpec{
			Agent: sg.Grant.Agent, Space: sp, AllProjects: allProjects, ToolClass: sg.Grant.ToolClass, Prefix: sg.Grant.Prefix,
		})
		if err != nil {
			return nil, false
		}
		sg.ActiveRuleID = comp.RuleID
		sg.Grant.RuleID = comp.RuleID
		sg.Paused = false
		sg.UpdatedAt = time.Now().Unix()
		_ = h.d.Mem.AppendKeyedStateFrag(ctx, judge.PoliciesShard, kindSavedAllowGrant, sg.ID, sg)
		return &sg, true
	}
	return &sg, true
}

func (h *Handler) handleListRuleSets(w http.ResponseWriter, r *http.Request) {
	sp := firstNonEmpty(r.URL.Query().Get("space"), r.URL.Query().Get("shard"), "personal")
	items := h.buildOverview(r.Context(), sp)
	views := ilangpack.BuildRuleSetViews(h.ListOwnerRuleSets(), items, sp)
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "space": sp, "count": len(views), "ruleSets": views})
}

func (h *Handler) handleAnalyzeRuleSet(w http.ResponseWriter, r *http.Request) {
	var req studio.RuleSetDraftInput
	if err := json.NewDecoder(io.LimitReader(r.Body, 256<<10)).Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	now := time.Now().Unix()
	sp := firstNonEmpty(strings.TrimSpace(req.Space), "personal")
	snap := h.buildStudioSnapshotForSpace(r.Context(), sp)
	events := h.recentStudioEvents(40, sp, now)
	writeJSON(w, http.StatusOK, studio.AnalyzeRuleSetDraft(req, snap, events, now))
}

func (h *Handler) handleUpsertRuleSet(w http.ResponseWriter, r *http.Request) {
	var req studio.RuleSetDraftInput
	if err := json.NewDecoder(io.LimitReader(r.Body, 256<<10)).Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	ctx := r.Context()
	now := time.Now().Unix()
	sp := firstNonEmpty(strings.TrimSpace(req.Space), "personal")
	snap := h.buildStudioSnapshotForSpace(ctx, sp)
	an := studio.AnalyzeRuleSetDraft(req, snap, nil, now)
	if !an.Valid {
		msg := "invalid rule set"
		if len(an.Issues) > 0 {
			msg = an.Issues[0].Message
		}
		writeErr(w, http.StatusUnprocessableEntity, errors.New(msg))
		return
	}

	setID, createdAt, prevRuleIDs := h.resolveExistingRuleSet(req.ID, now)
	committedIDs, err := h.commitRuleSetMembers(ctx, setID, an.Name, req, an.MemberAnalyses, now)
	if err != nil {
		writeErr(w, http.StatusUnprocessableEntity, err)
		return
	}
	h.revokeDroppedSetMembers(ctx, prevRuleIDs, committedIDs)
	for _, pid := range req.PackIDs {
		_, _, _ = h.d.Mem.ApplyILangPack(ctx, req.Space, pid)
	}

	rec := ilangpack.OwnerRuleSet{
		ID: setID, Name: an.Name, Summary: an.Summary, Space: strings.TrimSpace(req.Space),
		RuleIDs: committedIDs, PackIDs: req.PackIDs, Enabled: true, CreatedAt: createdAt, UpdatedAt: now,
	}
	if err := h.d.Mem.AppendKeyedStateFrag(ctx, judge.PoliciesShard, kindOwnerRuleSet, rec.ID, rec); err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	h.publishEvent("rules", "set_upserted", map[string]any{"setId": rec.ID, "space": sp})
	items := h.buildOverview(ctx, sp)
	views := ilangpack.BuildRuleSetViews(h.ListOwnerRuleSets(), items, sp)
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "ruleSet": rec, "ruleSets": views, "items": items})
}

func (h *Handler) resolveExistingRuleSet(rawID string, now int64) (string, int64, []string) {
	setID := strings.TrimSpace(rawID)
	if setID == "" {
		return ilangpack.NewRandomID("rset_"), now, nil
	}
	for _, existing := range h.ListOwnerRuleSets() {
		if existing.ID == setID {
			return setID, existing.CreatedAt, existing.RuleIDs
		}
	}
	return setID, now, nil
}

type setCommitCtx struct {
	setID        string
	setName      string
	defaultSpace string
	now          int64
}

func (h *Handler) commitRuleSetMembers(ctx context.Context, setID, setName string, req studio.RuleSetDraftInput, analyses []studio.RuleAnalysisResult, now int64) ([]string, error) {
	sc := setCommitCtx{setID: setID, setName: setName, defaultSpace: req.Space, now: now}
	var ids []string
	for idx, m := range req.Members {
		an := analyses[idx]
		if m.AllowGrant != nil {
			gid, err := h.commitSetGrantMember(ctx, sc, m.RuleID, *m.AllowGrant)
			if err != nil {
				return nil, err
			}
			ids = append(ids, gid)
			continue
		}
		if m.Spec != nil {
			rid, err := h.commitSetUniversalMember(ctx, sc, m.RuleID, *m.Spec, an)
			if err != nil {
				return nil, err
			}
			ids = append(ids, rid)
		}
	}
	return ids, nil
}

func (h *Handler) commitSetGrantMember(ctx context.Context, sc setCommitCtx, prevID string, g ilangpack.AllowGrantView) (string, error) {
	effSpace := firstNonEmpty(strings.TrimSpace(g.Space), strings.TrimSpace(sc.defaultSpace))
	allProjects := effSpace == "" || effSpace == "safety"
	if allProjects {
		effSpace = ""
	}
	comp, err := h.d.Mem.CommitGlassWallAllowRule(ctx, glasswall.AllowRuleSpec{
		Agent: g.Agent, Space: effSpace, AllProjects: allProjects, ToolClass: g.ToolClass, Prefix: g.Prefix,
	})
	if err != nil {
		return "", err
	}
	stableID := firstNonEmpty(strings.TrimSpace(prevID), comp.RuleID)
	g.RuleID = comp.RuleID
	g.Space = effSpace
	sg := ilangpack.SavedAllowGrant{
		ID: stableID, ActiveRuleID: comp.RuleID, Grant: g,
		RuleSet: sc.setName, RuleSetID: sc.setID, CreatedAt: sc.now, UpdatedAt: sc.now,
	}
	_ = h.d.Mem.AppendKeyedStateFrag(ctx, judge.PoliciesShard, kindSavedAllowGrant, sg.ID, sg)
	return sg.ID, nil
}

func (h *Handler) commitSetUniversalMember(ctx context.Context, sc setCommitCtx, prevID string, spec ilangpack.UniversalRuleSpec, an studio.RuleAnalysisResult) (string, error) {
	if prevID != "" {
		_, _ = h.d.Mem.RevokeOwnerCustomRule(ctx, prevID)
	}
	effSpace := firstNonEmpty(strings.TrimSpace(spec.Space), strings.TrimSpace(sc.defaultSpace))
	targetShard := firstNonEmpty(effSpace, "safety")
	scope := "system"
	if effSpace != "" && effSpace != "safety" {
		scope = "space"
	}
	targetPat := "*"
	if len(spec.Targets) > 0 && spec.Targets[0].Pattern != "" {
		targetPat = spec.Targets[0].Pattern
	}
	agentStr := ""
	if spec.SubjectScope == "agent" {
		agentStr = strings.Join(spec.Agents, ", ")
	}
	saved, err := h.d.Mem.CommitOwnerILangRule(ctx, judge.CommitILangRuleInput{
		Shard: targetShard, Scope: scope, Agent: agentStr, Prose: an.Title,
		RuleSet: sc.setName, RuleSetID: sc.setID, TemplateKind: spec.ActionScope,
		TargetPattern: targetPat, ILangSource: an.ILangSource,
	})
	if err != nil || saved.CustomRule == nil {
		return "", fmt.Errorf("commit rule %q: %w", an.Title, err)
	}
	return saved.CustomRule.RuleID, nil
}

func (h *Handler) revokeDroppedSetMembers(ctx context.Context, prevIDs, nextIDs []string) {
	keep := make(map[string]bool, len(nextIDs))
	for _, id := range nextIDs {
		keep[id] = true
	}
	for _, oldID := range prevIDs {
		if keep[oldID] {
			continue
		}
		if _, ok := h.DeleteSavedAllowGrant(ctx, oldID); ok {
			continue
		}
		_, _ = h.d.Mem.RevokeOwnerCustomRule(ctx, oldID)
	}
}

func (h *Handler) findOrSynthesizeRuleSet(ctx context.Context, setID, fallbackSpace string, allSets []ilangpack.OwnerRuleSet) *ilangpack.OwnerRuleSet {
	for i := range allSets {
		if allSets[i].ID == setID {
			cp := allSets[i]
			return &cp
		}
	}
	if strings.HasPrefix(setID, "implicit:") {
		sp := firstNonEmpty(strings.TrimSpace(fallbackSpace), "personal")
		for _, v := range ilangpack.BuildRuleSetViews(allSets, h.buildOverview(ctx, sp), sp) {
			if v.ID == setID {
				cp := v.OwnerRuleSet
				return &cp
			}
		}
	}
	return nil
}

func (h *Handler) handleToggleRuleSet(w http.ResponseWriter, r *http.Request) {
	setID := strings.TrimSpace(r.PathValue("id"))
	var req struct {
		Enabled bool   `json:"enabled"`
		Space   string `json:"space,omitempty"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 8192)).Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	ctx := r.Context()
	allSets := h.ListOwnerRuleSets()
	target := h.findOrSynthesizeRuleSet(ctx, setID, req.Space, allSets)
	if target == nil {
		writeErr(w, http.StatusNotFound, fmt.Errorf("rule set %q not found", setID))
		return
	}

	lockedKept := 0
	for _, rid := range target.RuleIDs {
		if _, ok := h.tryToggleAllowGrant(ctx, rid, target.Space, req.Enabled); ok {
			continue
		}
		if _, err := h.d.Mem.ToggleOwnerCustomRule(ctx, rid, req.Enabled); err != nil && errors.Is(err, ilangpack.ErrPublicLockImmutable) {
			lockedKept++
		}
	}
	h.toggleRuleSetPacks(ctx, *target, allSets, req.Enabled)

	target.Enabled = req.Enabled || lockedKept > 0
	target.UpdatedAt = time.Now().Unix()
	if err := h.d.Mem.AppendKeyedStateFrag(ctx, judge.PoliciesShard, kindOwnerRuleSet, target.ID, *target); err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	h.publishEvent("rules", "set_toggled", map[string]any{"setId": target.ID, "enabled": target.Enabled})
	sp := firstNonEmpty(strings.TrimSpace(req.Space), target.Space, "personal")
	items := h.buildOverview(ctx, sp)
	views := ilangpack.BuildRuleSetViews(h.ListOwnerRuleSets(), items, sp)
	writeJSON(w, http.StatusOK, map[string]any{
		"ok": true, "ruleSet": target, "lockedKeptActive": lockedKept, "ruleSets": views, "items": items,
	})
}

func (h *Handler) toggleRuleSetPacks(ctx context.Context, target ilangpack.OwnerRuleSet, allSets []ilangpack.OwnerRuleSet, enabled bool) {
	for _, pid := range target.PackIDs {
		if enabled {
			_, _, _ = h.d.Mem.ApplyILangPack(ctx, target.Space, pid)
			continue
		}
		stillUsed := false
		for _, other := range allSets {
			if other.ID != target.ID && other.Enabled && slices.Contains(other.PackIDs, pid) {
				stillUsed = true
				break
			}
		}
		if stillUsed {
			continue
		}
		if pack, err := ilangpack.GetPack(pid); err == nil && len(pack.PolicyDAGRules) > 0 {
			_, _ = h.d.Mem.CommitPolicy(ctx, judge.CommitPolicyInput{Merge: true, RemoveRules: pack.PolicyDAGRules})
		}
	}
}

func (h *Handler) handleDeleteRuleSet(w http.ResponseWriter, r *http.Request) {
	setID := strings.TrimSpace(r.PathValue("id"))
	deleteMembers := r.URL.Query().Get("deleteMembers") == "1" || strings.EqualFold(r.URL.Query().Get("deleteMembers"), "true")
	ctx := r.Context()
	target := h.findOrSynthesizeRuleSet(ctx, setID, r.URL.Query().Get("space"), h.ListOwnerRuleSets())
	if target == nil {
		writeErr(w, http.StatusNotFound, fmt.Errorf("rule set %q not found", setID))
		return
	}
	if deleteMembers {
		for _, rid := range target.RuleIDs {
			if _, ok := h.DeleteSavedAllowGrant(ctx, rid); ok {
				continue
			}
			_, _ = h.d.Mem.RevokeOwnerCustomRule(ctx, rid)
		}
	}
	target.Deleted = true
	target.UpdatedAt = time.Now().Unix()
	if err := h.d.Mem.AppendKeyedStateFrag(ctx, judge.PoliciesShard, kindOwnerRuleSet, target.ID, *target); err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	h.publishEvent("rules", "set_deleted", map[string]any{"setId": setID})
	sp := firstNonEmpty(r.URL.Query().Get("space"), target.Space, "personal")
	items := h.buildOverview(ctx, sp)
	views := ilangpack.BuildRuleSetViews(h.ListOwnerRuleSets(), items, sp)
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "deletedId": setID, "ruleSets": views, "items": items})
}
