package server

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/kryptokrates/nektar-core/sysutil"
	"github.com/kryptokrates/nektar/internal/authornlp"
	"github.com/kryptokrates/nektar/internal/ilangpack"
	"github.com/kryptokrates/nektar/internal/judge"
)

const (
	envDecisionModelURL      = "NEKTAR_DECISION_URL"
	envDecisionModelKey      = "NEKTAR_DECISION_KEY"
	envDecisionModelName     = "NEKTAR_DECISION_MODEL"
	envDecisionModelProvider = "NEKTAR_DECISION_PROVIDER" // "jev" | "openjev" | "gemini" | "json"
	typeaheadDecisionWait    = 380 * time.Millisecond
)

func (a *App) registerTypeaheadRoutes(mux *http.ServeMux) {
	mux.Handle("POST /v1/ilang/typeahead", a.withAuth(http.HandlerFunc(a.handleILangTypeahead)))
	mux.Handle("GET /v1/authornlp/backends", a.withAuth(http.HandlerFunc(a.handleAuthorNLPBackends)))
	mux.Handle("GET /v1/rules/overview", a.withAuth(http.HandlerFunc(a.handleRulesOverview)))
	mux.Handle("GET /v1/rules/bundle", a.withOperatorAuth(http.HandlerFunc(a.handleExportRulesBundle)))
	mux.Handle("POST /v1/rules/bundle/import", a.withOperatorAuth(http.HandlerFunc(a.handleImportRulesBundle)))
}

func (a *App) getAuthorNLP() *authornlp.Extractor {
	if a != nil && a.authorNLP != nil {
		return a.authorNLP
	}
	return authornlp.NewExtractor(authornlp.DiscoverOptions{})
}

func (a *App) handleAuthorNLPBackends(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "inventory": a.getAuthorNLP().Discover.Inventory(r.Context(), r.URL.Query().Get("refresh") == "1")})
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
	if ext := a.queryOptionalDecisionModel(r.Context(), req); ext != nil {
		req.ExternalScores = ext
	}
	res := a.getAuthorNLP().UpgradeTypeahead(r.Context(), req, ilangpack.EvaluateRuleTypeahead(req))
	res.TotalElapsedMS = float64(time.Since(start).Microseconds()) / 1000.0
	writeJSON(w, http.StatusOK, res)
}

// queryOptionalDecisionModel executes a fast parallel typed DecisionBatch when configured via Jev/OpenJev/Gemini.
func (a *App) queryOptionalDecisionModel(ctx context.Context, req ilangpack.TypeaheadRequest) *ilangpack.TypeaheadModelScores {
	rawURL := strings.TrimSpace(os.Getenv(envDecisionModelURL))
	if rawURL == "" || strings.TrimSpace(req.Input) == "" {
		return nil
	}
	modelName := strings.TrimSpace(os.Getenv(envDecisionModelName))
	provider := ilangpack.ResolveDecisionProvider(rawURL, os.Getenv(envDecisionModelProvider), modelName)
	dCtx, cancel := context.WithTimeout(ctx, typeaheadDecisionWait)
	defer cancel()
	bodyBytes, err := json.Marshal(ilangpack.BuildDecisionBatchPayload(provider, modelName, req))
	if err != nil {
		return nil
	}
	httpReq, err := http.NewRequestWithContext(dCtx, http.MethodPost, rawURL, bytes.NewReader(bodyBytes))
	if err != nil {
		return nil
	}
	httpReq.Header.Set("Content-Type", "application/json")
	if key := strings.TrimSpace(os.Getenv(envDecisionModelKey)); key != "" {
		if provider == "gemini" {
			httpReq.Header.Set("x-goog-api-key", key)
		} else {
			httpReq.Header.Set("Authorization", "Bearer "+key)
		}
	}
	resp, err := sysutil.SafeHTTPClientForNetwork(appNetworkName(a.mem), typeaheadDecisionWait).Do(httpReq) //nolint:gosec // SSRF-guarded
	if err != nil {
		return nil
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return nil
	}
	rawResp, err := io.ReadAll(io.LimitReader(resp.Body, 48<<10))
	if err != nil {
		return nil
	}
	return ilangpack.DecodeDecisionBatchResponse(provider, modelName, rawResp)
}

func (a *App) buildRulesOverview(ctx context.Context, space string) []ilangpack.UnifiedRuleItem {
	sp := firstNonEmpty(strings.TrimSpace(space), "personal")
	var pol, rawClauses, rawFacts []string
	if dag := a.mem.PolicyDAG(); dag != nil {
		pol = dag.Rules()
	}
	packs, installed, _ := ilangpack.ComputeInstalledPacks(pol)
	if contents, err := a.mem.GetLawBookContents(ctx, sp); err == nil && contents != nil {
		for _, r := range contents.Rules {
			rawClauses = append(rawClauses, r.Clauses...)
		}
		for _, f := range contents.Facts {
			rawFacts = append(rawFacts, f.Atoms...)
		}
	}
	return ilangpack.BuildUnifiedRulesOverviewFrom(ilangpack.OverviewBuildInput{
		ActiveSpace: sp, Custom: a.mem.ListOwnerCustomRules(""), Packs: packs,
		InstalledPacks: installed, RawLawClauses: rawClauses, RawLawFacts: rawFacts,
		TriggerHits: a.mem.SnapshotGateTriggerHits(),
	})
}

func (a *App) handleRulesOverview(w http.ResponseWriter, r *http.Request) {
	space := firstNonEmpty(r.URL.Query().Get("space"), r.URL.Query().Get("shard"), "personal")
	items := a.buildRulesOverview(r.Context(), space)
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "space": space, "count": len(items), "items": items})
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
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "space": plan.TargetSpace, "importedCount": count, "items": a.buildRulesOverview(ctx, plan.TargetSpace)})
}
