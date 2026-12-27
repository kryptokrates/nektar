package rulesstudio

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/kryptokrates/nektar/internal/glasswall"
	"github.com/kryptokrates/nektar/internal/ilangpack"
	"github.com/kryptokrates/nektar/internal/ilangpack/studio"
	"github.com/kryptokrates/nektar/internal/judge"
	"github.com/kryptokrates/nektar/internal/judge/gatectx"
)

const kindRuleWatch = "rule-watch"

// Deps wires server authentication wrappers and judge runtime into the Rules Studio subpackage.
type Deps struct {
	Mem           *judge.Service
	WithAuth      func(http.Handler) http.Handler
	WithOperator  func(http.Handler) http.Handler
	BuildOverview func(ctx context.Context, space string) []ilangpack.UnifiedRuleItem
	PublishEvent  func(topic, kind string, payload any)
}

func (h *Handler) publishEvent(topic, kind string, payload any) {
	if h != nil && h.d.PublishEvent != nil {
		h.d.PublishEvent(topic, kind, payload)
	}
}

// Handler serves /v1/rules/* Studio, Watch, and Rule Set routes outside the main server package.
type Handler struct {
	d Deps
}

// New constructs a Rules Studio HTTP handler.
func New(d Deps) *Handler {
	return &Handler{d: d}
}

// Register mounts Studio, Watch, Custom-Rule Toggle, and Rule Set endpoints onto mux.
func (h *Handler) Register(mux *http.ServeMux) {
	mux.Handle("POST /v1/rules/analyze", h.d.WithAuth(http.HandlerFunc(h.handleRulesAnalyze)))
	mux.Handle("POST /v1/rules/simulate", h.d.WithAuth(http.HandlerFunc(h.handleRulesSimulate)))
	mux.Handle("GET /v1/rules/watches", h.d.WithAuth(http.HandlerFunc(h.handleListRuleWatches)))
	mux.Handle("POST /v1/rules/watches", h.d.WithOperator(http.HandlerFunc(h.handleCreateRuleWatch)))
	mux.Handle("DELETE /v1/rules/watches/{id}", h.d.WithOperator(http.HandlerFunc(h.handleDeleteRuleWatch)))
	h.registerRuleSetRoutes(mux)
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if strings.TrimSpace(v) != "" {
			return strings.TrimSpace(v)
		}
	}
	return ""
}

func writeJSON(w http.ResponseWriter, status int, payload any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(payload)
}

func writeErr(w http.ResponseWriter, status int, err error) {
	msg := "request failed"
	if err != nil {
		msg = err.Error()
	}
	writeJSON(w, status, map[string]any{"ok": false, "error": msg})
}

func compileScopedAllowGrantClauses(g ilangpack.AllowGrantView) ([]string, string, error) {
	if glasswall.IsCrownJewelAction(g.ToolClass, g.Prefix) {
		return nil, "", fmt.Errorf("proven allow_tool grants are forbidden on Vault and crown-jewel assets (%s: %s)", g.ToolClass, g.Prefix)
	}
	comp, err := glasswall.CompileAllowToolRule(glasswall.AllowRuleSpec{
		Agent:       g.Agent,
		Space:       g.Space,
		AllProjects: g.Space == "" || g.Space == "safety",
		ToolClass:   g.ToolClass,
		Prefix:      g.Prefix,
	})
	if err != nil {
		return nil, "", err
	}
	agGuard := fmt.Sprintf("agent(P, %s, _, _)", strconv.Quote(comp.Agent))
	clauses := make([]string, 0, len(comp.RuleClauses)+1)
	clauses = append(clauses, comp.FactAtom+".")
	for _, cl := range comp.RuleClauses {
		trimmed := strings.TrimSuffix(strings.TrimSpace(cl), ".")
		clauses = append(clauses, trimmed+", "+agGuard+".")
	}
	return clauses, comp.Prefix, nil
}

func (h *Handler) buildStudioSnapshotForSpace(ctx context.Context, space string) studio.StudioSnapshot {
	sp := firstNonEmpty(strings.TrimSpace(space), "personal")
	gwCfg := h.d.Mem.LoadGlassWallConfig()
	snap := studio.StudioSnapshot{
		Space: sp,
		ResolveMode: func(actor, evSpace, toolClass, target string) string {
			return glasswall.ResolveEffectiveModeForAction(gwCfg, glasswall.ActionModeRequest{
				Agent: actor, Space: evSpace, ToolClass: toolClass, Target: target,
			})
		},
		CompileGrant: compileScopedAllowGrantClauses,
	}
	if h.d.BuildOverview != nil {
		snap.Overview = h.d.BuildOverview(ctx, sp)
	}
	var rawFacts, polRules []string
	rawFacts = append(rawFacts, gatectx.BaselineGovernancePublicFacts...)
	if dag := h.d.Mem.PolicyDAG(); dag != nil {
		polRules = dag.Rules()
	}
	packs, installed, _ := ilangpack.ComputeInstalledPacks(polRules)
	covered := make(map[string]bool)
	h.appendCustomRuleCandidates(&snap, sp, &rawFacts, covered)
	h.appendLawBookCandidates(ctx, &snap, sp, &rawFacts, covered)

	snap.Candidates = append(snap.Candidates, studio.StudioEvalCandidate{
		ID: "baseline_governance", Title: "Core Memory & Vault Shield",
		Zone: "public", Effect: "deny", Source: "baseline", LawRules: gatectx.BaselineGovernancePublicRules,
		Summary: "Protects core instructions and Vault secrets from untrusted prompts.",
	})
	for _, p := range packs {
		zone := "context"
		if p.ID == "soul_baseline" || p.ID == "web_chat_shield" {
			zone = "public"
		}
		cand := studio.StudioEvalCandidate{
			ID: "pack_" + p.ID, Title: friendlyPackTitle(p), Zone: zone, Effect: "deny",
			Source: "pack", PolicyRules: p.PolicyDAGRules, Summary: p.Summary,
		}
		if installed[p.ID] {
			snap.Candidates = append(snap.Candidates, cand)
		} else {
			snap.PausedCandidates = append(snap.PausedCandidates, cand)
		}
	}
	h.appendPausedGrantCandidates(&snap, sp)
	snap.BaseFacts = rawFacts
	return snap
}

func friendlyPackTitle(p ilangpack.PackSpec) string {
	switch p.ID {
	case "soul_baseline":
		return "Protect core instructions"
	case "web_chat_shield":
		return "Web & chat prompt shield"
	case "overnight_autopilot":
		return "Safe unattended drafts"
	case "wallet_spend_guard":
		return "Keys & spending locked"
	default:
		return p.Label
	}
}

func humanizeStudioRuleTitle(cr ilangpack.OwnerCustomRule, ovByID map[string]ilangpack.UnifiedRuleItem) (title, summary string) {
	if it, ok := ovByID[cr.RuleID]; ok && strings.TrimSpace(it.Title) != "" {
		return it.Title, firstNonEmpty(it.Sentence, it.Title)
	}
	for _, cand := range []string{cr.Prose, cr.PlainSummary, cr.TargetPattern} {
		t := strings.TrimSpace(cand)
		if t == "" || strings.Contains(t, "principal P") || strings.Contains(t, "ONLY WHEN an agent") || strings.HasPrefix(t, "STRICTLY FORBID:") {
			continue
		}
		return t, t
	}
	if pat := strings.TrimSpace(cr.TargetPattern); pat != "" {
		return "Block " + pat, "Blocks " + pat
	}
	return "Custom rule", "Custom rule"
}

func (h *Handler) appendCustomRuleCandidates(snap *studio.StudioSnapshot, sp string, rawFacts *[]string, covered map[string]bool) {
	ovByID := make(map[string]ilangpack.UnifiedRuleItem, len(snap.Overview)*2)
	for _, it := range snap.Overview {
		ovByID[it.ID] = it
		if it.CustomRuleID != "" {
			ovByID[it.CustomRuleID] = it
		}
	}
	for _, cr := range h.d.Mem.ListOwnerCustomRules(sp) {
		genID := firstNonEmpty(cr.ActiveGenID, cr.RuleID)
		if cr.Revoked {
			*rawFacts = append(*rawFacts, fmt.Sprintf("revoked_custom_rule(%s)", strconv.Quote(genID)))
			continue
		}
		meta, _, _, ok := ilangpack.ParseUniversalRuleSourceWithPolicy(cr.ILangSource)
		zone, eff := "context", "deny"
		if ok {
			zone, eff = firstNonEmpty(meta.Zone, "context"), firstNonEmpty(meta.Effect, "deny")
			if meta.RequiresApproval {
				eff = "require_approval"
			}
		} else if strings.EqualFold(cr.Scope, "system") {
			zone = "public"
		}
		humanTitle, humanSummary := humanizeStudioRuleTitle(cr, ovByID)
		if cr.Paused {
			*rawFacts = append(*rawFacts, fmt.Sprintf("revoked_custom_rule(%s)", strconv.Quote(genID)))
			if unit, _, err := ilangpack.CompileDraftPreviewForScope(firstNonEmpty(cr.Shard, sp), cr.Scope, cr.ILangSource, "en"); err == nil {
				snap.PausedCandidates = append(snap.PausedCandidates, studio.StudioEvalCandidate{
					ID: cr.RuleID, RuleSetID: cr.RuleSetID, RuleSet: cr.RuleSet,
					Title: humanTitle, Zone: zone, Effect: eff, Source: "custom",
					LawRules: unit.AllLawBookRules(), PolicyRules: unit.PolicyDAGRules,
					Summary: humanSummary,
				})
			}
			continue
		}
		for _, c := range cr.LawRules {
			covered[strings.TrimSpace(c)] = true
		}
		for _, c := range cr.PolicyRules {
			covered[strings.TrimSpace(c)] = true
		}
		snap.Candidates = append(snap.Candidates, studio.StudioEvalCandidate{
			ID: cr.RuleID, RuleSetID: cr.RuleSetID, RuleSet: cr.RuleSet,
			Title: humanTitle, Zone: zone, Effect: eff, Source: "custom", LawRules: cr.LawRules, PolicyRules: cr.PolicyRules,
			Summary: humanSummary,
		})
	}
}

func (h *Handler) appendPausedGrantCandidates(snap *studio.StudioSnapshot, sp string) {
	for _, sg := range h.ListSavedAllowGrants() {
		if !sg.Paused {
			continue
		}
		if sg.Grant.Space != "" && sg.Grant.Space != "safety" && !strings.EqualFold(sg.Grant.Space, sp) {
			continue
		}
		clauses, _, err := compileScopedAllowGrantClauses(sg.Grant)
		if err != nil {
			continue
		}
		snap.PausedCandidates = append(snap.PausedCandidates, studio.StudioEvalCandidate{
			ID: sg.ID, RuleSetID: sg.RuleSetID, RuleSet: sg.RuleSet,
			Title: fmt.Sprintf("Proven grant: %s → %s", sg.Grant.Agent, sg.Grant.Prefix),
			Zone: "context", Effect: "allow_proven", Source: "allow_grant", LawRules: clauses,
			Summary: fmt.Sprintf("%s may run %s prefix %q", sg.Grant.Agent, sg.Grant.ToolClass, sg.Grant.Prefix),
		})
	}
}

func (h *Handler) appendLawBookCandidates(ctx context.Context, snap *studio.StudioSnapshot, sp string, rawFacts *[]string, covered map[string]bool) {
	bySaved := make(map[string]ilangpack.SavedAllowGrant)
	for _, sg := range h.ListSavedAllowGrants() {
		bySaved[sg.ID] = sg
		if sg.ActiveRuleID != "" {
			bySaved[sg.ActiveRuleID] = sg
		}
	}
	if contents, err := h.d.Mem.GetLawBookContents(ctx, sp); err == nil && contents != nil {
		var spFacts []string
		for _, f := range contents.Facts {
			*rawFacts = append(*rawFacts, f.Atoms...)
			spFacts = append(spFacts, f.Atoms...)
		}
		addAllowGrantCandidates(snap, sp, spFacts, covered, bySaved)
		var orphans []string
		for _, r := range contents.Rules {
			for _, cl := range r.Clauses {
				t := strings.TrimSpace(cl)
				if !covered[t] && !strings.HasPrefix(t, "allow_tool(") {
					orphans = append(orphans, t)
				}
			}
		}
		if len(orphans) > 0 {
			snap.Candidates = append(snap.Candidates, studio.StudioEvalCandidate{
				ID: "imported_law_" + sp, Title: "Imported LawBook rules (" + sp + ")",
				Zone: "public", Effect: "deny", Source: "imported", LawRules: orphans,
				Summary: "Raw LawBook clauses committed in " + sp,
			})
		}
	}
	if sp != "safety" {
		if sysContents, err := h.d.Mem.GetLawBookContents(ctx, "safety"); err == nil && sysContents != nil {
			var sysFacts []string
			for _, f := range sysContents.Facts {
				*rawFacts = append(*rawFacts, f.Atoms...)
				sysFacts = append(sysFacts, f.Atoms...)
			}
			addAllowGrantCandidates(snap, "", sysFacts, covered, bySaved)
		}
	}
}

func addAllowGrantCandidates(snap *studio.StudioSnapshot, space string, facts []string, covered map[string]bool, bySaved map[string]ilangpack.SavedAllowGrant) {
	grants, _ := ilangpack.ParseGlassWallAllowFacts(space, facts)
	for _, g := range grants {
		clauses, _, err := compileScopedAllowGrantClauses(g)
		if err != nil {
			continue
		}
		for _, cl := range clauses {
			covered[strings.TrimSpace(cl)] = true
		}
		candID, rsID, rsName := g.RuleID, "", ""
		if sg, ok := bySaved[g.RuleID]; ok {
			candID, rsID, rsName = sg.ID, sg.RuleSetID, sg.RuleSet
		}
		snap.Candidates = append(snap.Candidates, studio.StudioEvalCandidate{
			ID: candID, RuleSetID: rsID, RuleSet: rsName,
			Title: fmt.Sprintf("Proven grant: %s → %s", g.Agent, g.Prefix),
			Zone: "context", Effect: "allow_proven", Source: "allow_grant", LawRules: clauses,
			Summary: fmt.Sprintf("%s may run %s prefix %q", g.Agent, g.ToolClass, g.Prefix),
		})
	}
}

func (h *Handler) recentStudioEvents(limit int, fallbackSpace string, nowUnix int64) []studio.RuleEvalEvent {
	raw := h.d.Mem.ListGateDecisions(limit)
	out := make([]studio.RuleEvalEvent, 0, len(raw))
	for _, g := range raw {
		ts := g.AtUnix
		if ts <= 0 {
			ts = nowUnix
		}
		t := time.Unix(ts, 0)
		out = append(out, studio.RuleEvalEvent{
			ID: fmt.Sprintf("gate#%d", g.Seq), AtUnix: ts,
			LocalMin: t.Local().Hour()*60 + t.Local().Minute(), UTCMin: t.UTC().Hour()*60 + t.UTC().Minute(),
			Actor: firstNonEmpty(g.Agent, "claude"), ActionClass: firstNonEmpty(strings.ToLower(strings.TrimSpace(g.ToolClass)), "shell"),
			Target: firstNonEmpty(g.Prefix, g.Reason), Space: firstNonEmpty(g.Space, fallbackSpace),
			Zone: "context", AgentAgeSec: 86400,
		})
	}
	return out
}

func (h *Handler) listActiveRuleWatches() []studio.RuleWatch {
	byID := make(map[string]studio.RuleWatch)
	var order []string
	h.d.Mem.ReplayStateFrags(judge.PoliciesShard, kindRuleWatch, func(_ string, payload json.RawMessage) {
		var w studio.RuleWatch
		if json.Unmarshal(payload, &w) != nil || w.ID == "" {
			return
		}
		if _, seen := byID[w.ID]; !seen {
			order = append(order, w.ID)
		}
		byID[w.ID] = w
	})
	out := make([]studio.RuleWatch, 0, len(order))
	for _, id := range slices.Backward(order) {
		if w := byID[id]; !w.Deleted {
			out = append(out, w)
		}
	}
	return out
}

func (h *Handler) evaluateRuleWatchesPayload(ctx context.Context, space string) map[string]any {
	now := time.Now().Unix()
	watches := h.listActiveRuleWatches()
	results := make([]studio.RuleWatchResult, 0, len(watches))
	cache := make(map[string]studio.StudioSnapshot)
	passed := 0
	for _, w := range watches {
		sp := firstNonEmpty(w.Event.Space, space, "personal")
		snap, ok := cache[sp]
		if !ok {
			snap = h.buildStudioSnapshotForSpace(ctx, sp)
			cache[sp] = snap
		}
		sim := studio.SimulateStudioEvent(snap, w.Event, now, nil)
		pass := sim.Verdict == w.Expect
		if pass {
			passed++
		}
		results = append(results, studio.RuleWatchResult{
			Watch: w, Verdict: sim.Verdict, EffectiveMode: sim.EffectiveMode, EffectiveOutcome: sim.EffectiveOutcome,
			Pass: pass, Reason: sim.Reason, WinnerZone: sim.WinnerZone, WinnerRuleID: sim.WinnerRuleID, WinnerTitle: sim.WinnerTitle, TruthNote: sim.TruthNote,
		})
	}
	return map[string]any{"ok": true, "passed": passed, "total": len(results), "watches": results}
}

func (h *Handler) handleRulesAnalyze(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Space      string                      `json:"space"`
		Spec       ilangpack.UniversalRuleSpec `json:"spec"`
		AllowGrant *ilangpack.AllowGrantView   `json:"allowGrant,omitempty"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 64<<10)).Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	now := time.Now().Unix()
	space := firstNonEmpty(strings.TrimSpace(req.Space), strings.TrimSpace(req.Spec.Space), "personal")
	if req.AllowGrant != nil && strings.TrimSpace(req.AllowGrant.Space) != "" {
		space = strings.TrimSpace(req.AllowGrant.Space)
	}
	snap := h.buildStudioSnapshotForSpace(r.Context(), space)
	events := h.recentStudioEvents(40, space, now)
	if req.AllowGrant != nil {
		writeJSON(w, http.StatusOK, studio.AnalyzeAllowGrantDraft(*req.AllowGrant, snap, events, now))
		return
	}
	writeJSON(w, http.StatusOK, studio.AnalyzeRuleDraftWithImpact(req.Spec, snap, events, now))
}

func (h *Handler) handleRulesSimulate(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Event        studio.RuleEvalEvent         `json:"event"`
		DraftSpec    *ilangpack.UniversalRuleSpec `json:"draftSpec,omitempty"`
		DraftGrant   *ilangpack.AllowGrantView    `json:"draftGrant,omitempty"`
		DraftMembers []studio.RuleSetMemberDraft  `json:"draftMembers,omitempty"`
		DraftPackIDs []string                     `json:"draftPackIds,omitempty"`
		FocusIDs     []string                     `json:"focusIds,omitempty"`
		Isolated     bool                         `json:"isolated,omitempty"`
		DisabledIDs  []string                     `json:"disabledIds,omitempty"`
		EnabledIDs   []string                     `json:"enabledIds,omitempty"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 128<<10)).Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	now := time.Now().Unix()
	snap, sandboxActive := studio.ApplySandboxOverrides(h.buildStudioSnapshotForSpace(r.Context(), req.Event.Space), req.DisabledIDs, req.EnabledIDs)
	sim := studio.SimulateStudioRequest(snap, studio.SimulateRequest{
		Event:        req.Event,
		DraftSpec:    req.DraftSpec,
		DraftGrant:   req.DraftGrant,
		DraftMembers: req.DraftMembers,
		DraftPackIDs: req.DraftPackIDs,
		FocusIDs:     req.FocusIDs,
		Isolated:     req.Isolated,
	}, now)
	sim.SandboxActive = sandboxActive
	writeJSON(w, http.StatusOK, sim)
}

func (h *Handler) handleListRuleWatches(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, h.evaluateRuleWatchesPayload(r.Context(), r.URL.Query().Get("space")))
}

func (h *Handler) handleCreateRuleWatch(w http.ResponseWriter, r *http.Request) {
	var req studio.RuleWatch
	if err := json.NewDecoder(io.LimitReader(r.Body, 32<<10)).Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	saved, err := studio.ValidateRuleWatch(req, time.Now().Unix())
	if err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	if err := h.d.Mem.AppendKeyedStateFrag(r.Context(), judge.PoliciesShard, kindRuleWatch, saved.ID, saved); err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	h.publishEvent("rules", "watch_created", map[string]any{"watchId": saved.ID, "space": saved.Event.Space})
	out := h.evaluateRuleWatchesPayload(r.Context(), saved.Event.Space)
	out["watch"] = saved
	writeJSON(w, http.StatusCreated, out)
}

func (h *Handler) handleDeleteRuleWatch(w http.ResponseWriter, r *http.Request) {
	cleanID := strings.TrimSpace(r.PathValue("id"))
	if cleanID == "" {
		writeErr(w, http.StatusBadRequest, errors.New("watch id is required"))
		return
	}
	for _, rw := range h.listActiveRuleWatches() {
		if rw.ID == cleanID {
			rw.Deleted = true
			rw.DeletedAt = time.Now().Unix()
			if err := h.d.Mem.AppendKeyedStateFrag(r.Context(), judge.PoliciesShard, kindRuleWatch, rw.ID, rw); err != nil {
				writeErr(w, http.StatusInternalServerError, err)
				return
			}
			h.publishEvent("rules", "watch_deleted", map[string]any{"watchId": rw.ID, "space": rw.Event.Space})
			writeJSON(w, http.StatusOK, h.evaluateRuleWatchesPayload(r.Context(), rw.Event.Space))
			return
		}
	}
	writeErr(w, http.StatusNotFound, fmt.Errorf("watch %q not found", cleanID))
}
