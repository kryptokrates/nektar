package server

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/kryptokrates/nektar/internal/authornlp"
	"github.com/kryptokrates/nektar/internal/connprobe"
	"github.com/kryptokrates/nektar/internal/ilangpack"
	"github.com/kryptokrates/nektar/internal/judge"
)

func (a *App) registerTypeaheadRoutes(mux *http.ServeMux) {
	connHandler := connprobe.NewHTTPConnectionsHandler(func(_ *http.Request) connprobe.Options {
		dataDir := strings.TrimSpace(a.cfg.DataDir)
		if dataDir == "" && a.mem != nil && a.mem.Chain() != nil {
			dataDir = a.mem.Chain().DataDir()
		}
		return connprobe.Options{
			DataDir: dataDir,
			Network: appNetworkName(a.mem),
		}
	})
	mux.Handle("GET /v1/connections", a.withAuth(connHandler))
	mux.Handle("POST /v1/connections/test", a.withAuth(connHandler))
	mux.Handle("GET /v1/rules/schema", a.withAuth(http.HandlerFunc(a.handleRulesSchema)))
	mux.Handle("POST /v1/ilang/typeahead", a.withAuth(http.HandlerFunc(a.handleILangTypeahead)))
	mux.Handle("GET /v1/authornlp/backends", a.withAuth(http.HandlerFunc(a.handleAuthorNLPBackends)))
	mux.Handle("GET /v1/rules/overview", a.withAuth(http.HandlerFunc(a.handleRulesOverview)))
	mux.Handle("GET /v1/rules/bundle", a.withOperatorAuth(http.HandlerFunc(a.handleExportRulesBundle)))
	mux.Handle("POST /v1/rules/bundle/import", a.withOperatorAuth(http.HandlerFunc(a.handleImportRulesBundle)))
	a.registerRulesStudioRoutes(mux)
}

func (a *App) handleRulesSchema(w http.ResponseWriter, r *http.Request) {
	_ = r
	meta, err := ilangpack.BuildSchemaMetadata()
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	writeJSON(w, http.StatusOK, meta)
}

func (a *App) getAuthorNLP() *authornlp.Extractor {
	if a != nil && a.authorNLP != nil {
		return a.authorNLP
	}
	return authornlp.NewExtractor(authornlp.DiscoverOptions{})
}

func (a *App) handleAuthorNLPBackends(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":        true,
		"inventory": a.getAuthorNLP().Discover.Inventory(r.Context(), r.URL.Query().Get("refresh") == "1"),
	})
}

func (a *App) handleILangTypeahead(w http.ResponseWriter, r *http.Request) {
	start := time.Now()
	var req ilangpack.TypeaheadRequest
	if err := json.NewDecoder(io.LimitReader(r.Body, 64<<10)).Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	if len(req.AvailableRules) == 0 && a.mem != nil {
		req.AvailableRules = ilangpack.BuildSubRuleCandidates(a.buildRulesOverview(r.Context(), req.Space))
	}
	res := a.getAuthorNLP().UpgradeTypeahead(r.Context(), req, ilangpack.EvaluateRuleTypeahead(req))
	res.TotalElapsedMS = float64(time.Since(start).Microseconds()) / 1000.0
	writeJSON(w, http.StatusOK, res)
}

type cachedShardLawAtoms struct {
	cachedSeq int64
	aboxRoot  string
	rulesRoot string
	epoch     uint64
	clauses   []string
	facts     []string
}

func (a *App) getCachedShardClausesAndFacts(ctx context.Context, shard string) ([]string, []string) {
	if a == nil || a.mem == nil {
		return nil, nil
	}
	st, err := a.mem.GetLawBookState(shard)
	if err != nil || st == nil {
		return nil, nil
	}
	a.lawCacheMu.Lock()
	if hit, ok := a.lawContentsCache[shard]; ok &&
		hit.cachedSeq == st.CachedSeq &&
		hit.aboxRoot == st.ABoxRoot &&
		hit.rulesRoot == st.RulesRoot &&
		hit.epoch == st.CurrentEpoch {
		a.lawCacheMu.Unlock()
		return hit.clauses, hit.facts
	}
	a.lawCacheMu.Unlock()

	val, sErr, _ := a.lawCacheSF.Do(shard, func() (any, error) {
		contents, cErr := a.mem.GetLawBookContents(ctx, shard)
		if cErr != nil || contents == nil {
			return cachedShardLawAtoms{}, cErr
		}
		var clauses, facts []string
		for _, r := range contents.Rules {
			clauses = append(clauses, r.Clauses...)
		}
		for _, f := range contents.Facts {
			facts = append(facts, f.Atoms...)
		}
		built := cachedShardLawAtoms{
			cachedSeq: contents.Summary.CachedSeq,
			aboxRoot:  contents.Summary.ABoxRoot,
			rulesRoot: contents.Summary.RulesRoot,
			epoch:     contents.Summary.CurrentEpoch,
			clauses:   clauses,
			facts:     facts,
		}
		a.lawCacheMu.Lock()
		if a.lawContentsCache == nil {
			a.lawContentsCache = make(map[string]cachedShardLawAtoms, 4)
		}
		a.lawContentsCache[shard] = built
		a.lawCacheMu.Unlock()
		return built, nil
	})
	if sErr != nil {
		return nil, nil
	}
	res, _ := val.(cachedShardLawAtoms)
	return res.clauses, res.facts
}

func (a *App) buildRulesOverview(ctx context.Context, space string) []ilangpack.UnifiedRuleItem {
	sp := firstNonEmpty(strings.TrimSpace(space), "personal")
	var pol []string
	if dag := a.mem.PolicyDAG(); dag != nil {
		pol = dag.Rules()
	}
	packs, installed, _ := ilangpack.ComputeInstalledPacks(pol)
	rawClauses, rawFacts := a.getCachedShardClausesAndFacts(ctx, sp)
	var globalGrantItems []ilangpack.UnifiedRuleItem
	if sp != "safety" {
		if _, sysFacts := a.getCachedShardClausesAndFacts(ctx, "safety"); len(sysFacts) > 0 {
			_, globalGrantItems = ilangpack.ParseGlassWallAllowFacts("", sysFacts)
		}
	}
	out := ilangpack.BuildUnifiedRulesOverview(ilangpack.OverviewBuildInput{
		ActiveSpace: sp, Custom: a.mem.ListOwnerCustomRules(""), Packs: packs,
		InstalledPacks: installed, RawLawClauses: rawClauses, RawLawFacts: rawFacts,
		TriggerHits: a.mem.SnapshotGateTriggerHits(),
	})
	if len(globalGrantItems) > 0 {
		seen := make(map[string]bool, len(out))
		for _, it := range out {
			seen[it.ID] = true
		}
		for _, gi := range globalGrantItems {
			if !seen[gi.ID] {
				out = append(out, gi)
			}
		}
		out = ilangpack.SortRulesFirewallOrder(out)
	}
	return a.rulesStudioHandler().MergeSavedGrantsIntoOverview(sp, out)
}

func (a *App) handleRulesOverview(w http.ResponseWriter, r *http.Request) {
	space := firstNonEmpty(r.URL.Query().Get("space"), r.URL.Query().Get("shard"), "personal")
	items := a.buildRulesOverview(r.Context(), space)
	ruleSets := ilangpack.BuildRuleSetViews(a.rulesStudioHandler().ListOwnerRuleSets(), items, space)
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "space": space, "count": len(items), "items": items, "ruleSets": ruleSets})
}

func (a *App) handleExportRulesBundle(w http.ResponseWriter, r *http.Request) {
	space := firstNonEmpty(r.URL.Query().Get("space"), r.URL.Query().Get("shard"), "personal")
	var pol []string
	if dag := a.mem.PolicyDAG(); dag != nil {
		pol = dag.Rules()
	}
	rawLB, _, _ := a.mem.ExportLawBookJSON(r.Context(), space, nil)
	out, fname, err := ilangpack.BuildExportRulesBundleJSON(space, a.mem.ListOwnerCustomRules(""), pol, rawLB)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Content-Disposition", `attachment; filename="`+fname+`"`)
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(out) //nolint:gosec // G705: JSON attachment response, non-HTML content-type
}

func (a *App) handleImportRulesBundle(w http.ResponseWriter, r *http.Request) {
	qSpace := strings.TrimSpace(firstNonEmpty(r.URL.Query().Get("space"), r.URL.Query().Get("shard")))
	rawBody, err := io.ReadAll(io.LimitReader(r.Body, 16<<20))
	if err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	plan, err := ilangpack.ParseRulesImportPayload(qSpace, rawBody, a.mem.ListOwnerCustomRules(""))
	if err != nil {
		writeErr(w, http.StatusUnprocessableEntity, err)
		return
	}
	ctx := r.Context()
	if len(plan.StandaloneLawBook) > 0 {
		imp, impErr := a.mem.ImportLawBookJSON(ctx, qSpace, plan.StandaloneLawBook, "")
		if impErr != nil {
			writeErr(w, http.StatusUnprocessableEntity, impErr)
			return
		}
		a.publishTopicEvent("rules", "imported", map[string]any{"space": imp.Shard})
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "space": imp.Shard, "importedCount": imp.ImportedRules + imp.ImportedFacts, "items": a.buildRulesOverview(ctx, imp.Shard)})
		return
	}
	count := 0
	for _, pid := range plan.PacksToApply {
		if _, _, pErr := a.mem.ApplyILangPack(ctx, plan.TargetSpace, pid); pErr == nil {
			count++
		}
	}
	for _, pp := range plan.ParamPacks {
		if _, pErr := a.mem.ApplyParameterizedPack(ctx, judge.ApplyPackInput{
			Shard: pp.Shard, PackID: pp.PackID, Params: pp.Params, SeedStarterRules: true, RunSelfTests: true,
		}); pErr != nil {
			writeErr(w, http.StatusUnprocessableEntity, pErr)
			return
		}
		count++
	}
	for _, cr := range plan.CustomRules {
		if _, cErr := a.mem.CommitOwnerILangRule(ctx, judge.CommitILangRuleInput{RuleID: cr.RuleID, Shard: cr.Shard, Scope: cr.Scope, Agent: cr.Agent, Prose: cr.Prose, RuleSet: cr.RuleSet, UsesRuleIDs: cr.UsesRuleIDs, TemplateKind: cr.TemplateKind, TargetPattern: cr.TargetPattern, ILangSource: cr.ILangSource}); cErr != nil {
			writeErr(w, http.StatusUnprocessableEntity, cErr)
			return
		}
		count++
	}
	if len(plan.EmbeddedLawBook) > 0 {
		if imp, lErr := a.mem.ImportLawBookJSON(ctx, plan.TargetSpace, plan.EmbeddedLawBook, ""); lErr == nil {
			count += imp.ImportedRules + imp.ImportedFacts
		}
	}
	a.publishTopicEvent("rules", "imported", map[string]any{"space": plan.TargetSpace, "count": count})
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "space": plan.TargetSpace, "importedCount": count, "items": a.buildRulesOverview(ctx, plan.TargetSpace)})
}
