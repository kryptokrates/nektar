package server

import (
	"context"
	"encoding/json"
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

func (a *App) registerRulesStudioRoutes(mux *http.ServeMux) {
	mux.Handle("POST /v1/rules/analyze", a.withAuth(http.HandlerFunc(a.handleRulesAnalyze)))
	mux.Handle("POST /v1/rules/simulate", a.withAuth(http.HandlerFunc(a.handleRulesSimulate)))
	mux.Handle("GET /v1/rules/watches", a.withAuth(http.HandlerFunc(a.handleListRuleWatches)))
	mux.Handle("POST /v1/rules/watches", a.withOperatorAuth(http.HandlerFunc(a.handleCreateRuleWatch)))
	mux.Handle("DELETE /v1/rules/watches/{id}", a.withOperatorAuth(http.HandlerFunc(a.handleDeleteRuleWatch)))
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

func (a *App) buildStudioSnapshotForSpace(ctx context.Context, space string) studio.StudioSnapshot {
	sp := firstNonEmpty(strings.TrimSpace(space), "personal")
	gwCfg := a.mem.LoadGlassWallConfig()
	snap := studio.StudioSnapshot{
		Space: sp,
		ResolveMode: func(actor, evSpace, toolClass, target string) string {
			return glasswall.ResolveEffectiveModeForAction(gwCfg, glasswall.ActionModeRequest{
				Agent: actor, Space: evSpace, ToolClass: toolClass, Target: target,
			})
		},
		CompileGrant: compileScopedAllowGrantClauses,
	}
	var rawFacts, polRules []string
	rawFacts = append(rawFacts, gatectx.BaselineGovernancePublicFacts...)
	if dag := a.mem.PolicyDAG(); dag != nil {
		polRules = dag.Rules()
	}
	packs, installed, _ := ilangpack.ComputeInstalledPacks(polRules)
	covered := make(map[string]bool)
	a.appendCustomRuleCandidates(&snap, sp, &rawFacts, covered)
	a.appendLawBookCandidates(ctx, &snap, sp, &rawFacts, covered)

	snap.Candidates = append(snap.Candidates, studio.StudioEvalCandidate{
		ID: "baseline_governance", Title: "Core Memory & Vault Shield",
		Zone: "public", Effect: "deny", Source: "baseline", LawRules: gatectx.BaselineGovernancePublicRules,
		Summary: "Base Public-zone bans for untrusted channels, revoked actors, and protected brain paths.",
	})
	for _, p := range packs {
		if !installed[p.ID] {
			continue
		}
		zone := "context"
		if p.ID == "soul_baseline" || p.ID == "web_chat_shield" {
			zone = "public"
		}
		snap.Candidates = append(snap.Candidates, studio.StudioEvalCandidate{
			ID: "pack_" + p.ID, Title: p.Label, Zone: zone, Effect: "deny",
			Source: "pack", PolicyRules: p.PolicyDAGRules, Summary: p.Summary,
		})
	}
	snap.BaseFacts = rawFacts
	snap.Overview = a.buildRulesOverview(ctx, sp)
	return snap
}

func (a *App) appendCustomRuleCandidates(snap *studio.StudioSnapshot, sp string, rawFacts *[]string, covered map[string]bool) {
	for _, cr := range a.mem.ListOwnerCustomRules(sp) {
		if cr.Revoked {
			*rawFacts = append(*rawFacts, fmt.Sprintf("revoked_custom_rule(%s)", strconv.Quote(cr.RuleID)))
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
		for _, c := range cr.LawRules {
			covered[strings.TrimSpace(c)] = true
		}
		for _, c := range cr.PolicyRules {
			covered[strings.TrimSpace(c)] = true
		}
		snap.Candidates = append(snap.Candidates, studio.StudioEvalCandidate{
			ID: cr.RuleID, Title: firstNonEmpty(cr.PlainSummary, cr.TargetPattern, cr.RuleID),
			Zone: zone, Effect: eff, Source: "custom", LawRules: cr.LawRules, PolicyRules: cr.PolicyRules,
			Summary: firstNonEmpty(cr.PlainSummary, cr.Prose),
		})
	}
}

func (a *App) appendLawBookCandidates(ctx context.Context, snap *studio.StudioSnapshot, sp string, rawFacts *[]string, covered map[string]bool) {
	if contents, err := a.mem.GetLawBookContents(ctx, sp); err == nil && contents != nil {
		var spFacts []string
		for _, f := range contents.Facts {
			*rawFacts = append(*rawFacts, f.Atoms...)
			spFacts = append(spFacts, f.Atoms...)
		}
		addAllowGrantCandidates(snap, sp, spFacts, covered)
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
		if sysContents, err := a.mem.GetLawBookContents(ctx, "safety"); err == nil && sysContents != nil {
			var sysFacts []string
			for _, f := range sysContents.Facts {
				*rawFacts = append(*rawFacts, f.Atoms...)
				sysFacts = append(sysFacts, f.Atoms...)
			}
			addAllowGrantCandidates(snap, "", sysFacts, covered)
		}
	}
}

func addAllowGrantCandidates(snap *studio.StudioSnapshot, space string, facts []string, covered map[string]bool) {
	grants, _ := ilangpack.ParseGlassWallAllowFacts(space, facts)
	for _, g := range grants {
		clauses, _, err := compileScopedAllowGrantClauses(g)
		if err != nil {
			continue
		}
		for _, cl := range clauses {
			covered[strings.TrimSpace(cl)] = true
		}
		snap.Candidates = append(snap.Candidates, studio.StudioEvalCandidate{
			ID: g.RuleID, Title: fmt.Sprintf("Proven grant: %s → %s", g.Agent, g.Prefix),
			Zone: "context", Effect: "allow_proven", Source: "allow_grant", LawRules: clauses,
			Summary: fmt.Sprintf("%s may run %s prefix %q", g.Agent, g.ToolClass, g.Prefix),
		})
	}
}

func (a *App) recentStudioEvents(limit int, fallbackSpace string, nowUnix int64) []studio.RuleEvalEvent {
	raw := a.mem.ListGateDecisions(limit)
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

func (a *App) listActiveRuleWatches() []studio.RuleWatch {
	byID := make(map[string]studio.RuleWatch)
	var order []string
	a.mem.ReplayStateFrags(judge.PoliciesShard, kindRuleWatch, func(_ string, payload json.RawMessage) {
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

func (a *App) evaluateRuleWatchesPayload(ctx context.Context, space string) map[string]any {
	now := time.Now().Unix()
	watches := a.listActiveRuleWatches()
	results := make([]studio.RuleWatchResult, 0, len(watches))
	cache := make(map[string]studio.StudioSnapshot)
	passed := 0
	for _, w := range watches {
		sp := firstNonEmpty(w.Event.Space, space, "personal")
		snap, ok := cache[sp]
		if !ok {
			snap = a.buildStudioSnapshotForSpace(ctx, sp)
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

func (a *App) handleRulesAnalyze(w http.ResponseWriter, r *http.Request) {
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
	snap := a.buildStudioSnapshotForSpace(r.Context(), space)
	events := a.recentStudioEvents(40, space, now)
	if req.AllowGrant != nil {
		writeJSON(w, http.StatusOK, studio.AnalyzeAllowGrantDraft(*req.AllowGrant, snap, events, now))
		return
	}
	writeJSON(w, http.StatusOK, studio.AnalyzeRuleDraftWithImpact(req.Spec, snap, events, now))
}

func (a *App) handleRulesSimulate(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Event      studio.RuleEvalEvent         `json:"event"`
		DraftSpec  *ilangpack.UniversalRuleSpec `json:"draftSpec,omitempty"`
		DraftGrant *ilangpack.AllowGrantView    `json:"draftGrant,omitempty"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 64<<10)).Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	now := time.Now().Unix()
	snap := a.buildStudioSnapshotForSpace(r.Context(), req.Event.Space)
	var extra *studio.StudioEvalCandidate
	if req.DraftGrant != nil {
		an := studio.AnalyzeAllowGrantDraft(*req.DraftGrant, snap, nil, now)
		if an.Valid && len(an.MangleClauses) > 0 {
			extra = &studio.StudioEvalCandidate{ID: "_draft_grant", Title: an.Title, Zone: "context", Effect: "allow_proven", Source: "draft", LawRules: an.MangleClauses}
		}
	} else if req.DraftSpec != nil && req.DraftSpec.IsRule {
		an := studio.AnalyzeRuleDraft(*req.DraftSpec, snap.Overview, nil)
		if an.Valid && len(an.MangleClauses) > 0 {
			extra = &studio.StudioEvalCandidate{ID: "_draft_spec", Title: firstNonEmpty(an.Title, "Draft rule"), Zone: an.Zone, Effect: an.Effect, Source: "draft", LawRules: an.MangleClauses}
		}
	}
	writeJSON(w, http.StatusOK, studio.SimulateStudioEvent(snap, req.Event, now, extra))
}

func (a *App) handleListRuleWatches(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, a.evaluateRuleWatchesPayload(r.Context(), r.URL.Query().Get("space")))
}

func (a *App) handleCreateRuleWatch(w http.ResponseWriter, r *http.Request) {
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
	if err := a.mem.AppendKeyedStateFrag(r.Context(), judge.PoliciesShard, kindRuleWatch, saved.ID, saved); err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	out := a.evaluateRuleWatchesPayload(r.Context(), saved.Event.Space)
	out["watch"] = saved
	writeJSON(w, http.StatusCreated, out)
}

func (a *App) handleDeleteRuleWatch(w http.ResponseWriter, r *http.Request) {
	cleanID := strings.TrimSpace(r.PathValue("id"))
	if cleanID == "" {
		writeErr(w, http.StatusBadRequest, fmt.Errorf("watch id is required"))
		return
	}
	for _, rw := range a.listActiveRuleWatches() {
		if rw.ID == cleanID {
			rw.Deleted = true
			rw.DeletedAt = time.Now().Unix()
			if err := a.mem.AppendKeyedStateFrag(r.Context(), judge.PoliciesShard, kindRuleWatch, rw.ID, rw); err != nil {
				writeErr(w, http.StatusInternalServerError, err)
				return
			}
			writeJSON(w, http.StatusOK, a.evaluateRuleWatchesPayload(r.Context(), rw.Event.Space))
			return
		}
	}
	writeErr(w, http.StatusNotFound, fmt.Errorf("watch %q not found", cleanID))
}
