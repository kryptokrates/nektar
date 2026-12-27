package server

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"slices"
	"strings"

	"github.com/kryptokrates/nektar-core/ilangcore"
	"github.com/kryptokrates/nektar/internal/ilangpack"
	"github.com/kryptokrates/nektar/internal/judge"
	"github.com/kryptokrates/nektar/internal/render"
	"github.com/kryptokrates/nektar/internal/verdictstore"
)

func (a *App) registerILangCoreRoutes(mux *http.ServeMux) {
	mux.Handle("POST /v1/rules/explain", a.withAuth(http.HandlerFunc(a.handleExplainRules)))
	mux.Handle("GET /v1/rules/drafts", a.withAuth(http.HandlerFunc(a.handleListRuleDrafts)))
	mux.Handle("POST /v1/rules/drafts", a.withAuth(http.HandlerFunc(a.handleCreateRuleDraft)))
	mux.Handle("POST /v1/rules/drafts/{id}/decide", a.withOperatorAuth(http.HandlerFunc(a.handleDecideRuleDraft)))
	mux.Handle("POST /v1/ilang/compile", a.withAuth(http.HandlerFunc(a.handleILangCompile)))
	mux.Handle("POST /v1/ilang/apply-source", a.withOperatorAuth(http.HandlerFunc(a.handleILangApplySource)))
	mux.Handle("GET /v1/ilang/custom-rules", a.withAuth(http.HandlerFunc(a.handleListOwnerCustomRules)))
	mux.Handle("POST /v1/ilang/custom-rules/revoke", a.withOperatorAuth(http.HandlerFunc(a.handleRevokeOwnerCustomRule)))
	mux.Handle("GET /v1/ilang/packs", a.withAuth(http.HandlerFunc(a.handleILangPacksList)))
	mux.Handle("POST /v1/ilang/packs/install-hub", a.withOperatorAuth(http.HandlerFunc(a.handleILangPackInstallHub)))
	mux.Handle("POST /v1/ilang/packs/{id}/apply", a.withOperatorAuth(http.HandlerFunc(a.handleILangPackApply)))
	mux.Handle("POST /v1/ilang/packs/{id}/publish-hub", a.withOperatorAuth(http.HandlerFunc(a.handleILangPackPublishHub)))
	mux.Handle("POST /v1/offers/publish", a.withOperatorAuth(http.HandlerFunc(a.handleHubOfferPublish)))
	mux.Handle("DELETE /v1/offers/revoke", a.withOperatorAuth(http.HandlerFunc(a.handleHubOfferRevoke)))
	mux.Handle("GET /v1/offers/discover", a.withAuth(http.HandlerFunc(a.handleHubOffersDiscover)))
	mux.Handle("POST /v1/offers/query", a.withOperatorAuth(http.HandlerFunc(a.handleHubOfferQueryPaid)))
	a.registerOfferMountRoutes(mux)
	a.registerTypeaheadRoutes(mux)
	mux.Handle("POST /v1/lawbook/{shard}/sync-ilang", a.withOperatorAuth(http.HandlerFunc(a.handleLawBookSyncVerifiedILang)))
	mux.Handle("POST /v1/lawbook/sync-remember-batch", a.withOperatorAuth(http.HandlerFunc(a.handleLawBookSyncRememberBatch)))
}

// handleExplainRules provides deterministic 1:1 plain-language back-translation of compiled
// Mangle Horn clauses (zero LLM, zero reflection) so humans can audit exact rule meaning before signing.
func (a *App) handleExplainRules(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Rules []string `json:"rules"`
		Lang  string   `json:"lang,omitempty"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 1<<20)).Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	explanations := render.ExplainMangleClauses(req.Rules, req.Lang)
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":           true,
		"count":        len(explanations),
		"explanations": explanations,
	})
}

func (a *App) handleLawBookSyncVerifiedILang(w http.ResponseWriter, r *http.Request) {
	var in judge.SyncSpaceILangInput
	if err := json.NewDecoder(io.LimitReader(r.Body, 2<<20)).Decode(&in); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	if sh := strings.TrimSpace(r.PathValue("shard")); sh != "" {
		in.Shard = sh
	}
	callerIsOperator := true
	if auth, hasAuth := CallerAuthFromContext(r.Context()); hasAuth {
		callerIsOperator = auth.IsOperator
	}
	res, err := a.mem.SyncVerifiedSpaceILang(r.Context(), in, callerIsOperator)
	if err != nil {
		switch {
		case errors.Is(err, judge.ErrProvenanceSignatureRequired):
			writeJSON(w, http.StatusForbidden, map[string]string{
				"error": err.Error(),
				"code":  "ERR_PROVENANCE_SIGNATURE_REQUIRED",
			})
		case errors.Is(err, judge.ErrDoorOwnerKeyMismatch):
			writeJSON(w, http.StatusForbidden, map[string]string{
				"error": err.Error(),
				"code":  "ERR_DOOR_OWNER_MISMATCH",
			})
		default:
			writeErr(w, http.StatusUnprocessableEntity, err)
		}
		return
	}
	writeJSON(w, http.StatusOK, res)
}

func (a *App) handleILangCompile(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Shard       string           `json:"shard,omitempty"`
		Tier        int              `json:"tier,omitempty"`
		ILangSource string           `json:"ilangSource"`
		JudgeBlock  string           `json:"judgeBlock,omitempty"`
		VectorBPS   map[string]int64 `json:"vectorBps,omitempty"`
		Verb        string           `json:"verb,omitempty"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 2<<20)).Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}

	resp := map[string]any{"ok": true, "compilerVersion": ilangcore.CompilerVersion}
	if strings.TrimSpace(req.ILangSource) != "" {
		unit, err := a.mem.CompileILangForShard(req.Shard, req.ILangSource, req.Tier)
		if err != nil {
			writeErr(w, http.StatusUnprocessableEntity, err)
			return
		}
		resp["compiled"] = unit
		resp["allGroundAtoms"] = unit.AllGroundAtoms()
		resp["allLawBookRules"] = unit.AllLawBookRules()
		resp["explainedRules"] = render.ExplainMangleClauses(unit.AllLawBookRules(), "en")
		if len(unit.PolicyDAGRules) > 0 {
			resp["explainedPolicyRules"] = render.ExplainMangleClauses(unit.PolicyDAGRules, "en")
		}
	}
	if strings.TrimSpace(req.JudgeBlock) != "" || len(req.VectorBPS) > 0 {
		attrs, verdict, forged := ilangcore.AttachZeroTrustJudgeAttrsWithAction(
			nil, req.JudgeBlock, req.VectorBPS, ilangcore.ActionClampContext{Verb: req.Verb},
		)
		resp["fv5Verdict"] = verdict
		resp["fv5Forged"] = forged
		resp["contextAttrs"] = attrs
	}
	writeJSON(w, http.StatusOK, resp)
}

func (a *App) handleILangPacksList(w http.ResponseWriter, r *http.Request) {
	packs, err := ilangpack.ListPacks()
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	lang := strings.TrimSpace(r.URL.Query().Get("lang"))
	includeHub := strings.EqualFold(strings.TrimSpace(r.URL.Query().Get("includeHub")), "true") ||
		strings.TrimSpace(r.URL.Query().Get("includeHub")) == "1"

	var activeRules []string
	var policyRoot string
	if dag := a.mem.PolicyDAG(); dag != nil {
		activeRules = dag.Rules()
		policyRoot = dag.RootHex()
	}

	hubByID := make(map[string]judge.CatalogPackItem)
	var extraHubPacks []judge.CatalogPackItem
	hubURLs := a.metricsHubTargets()
	if includeHub && len(hubURLs) > 0 {
		for _, hp := range a.mem.FetchHubPackCatalog(r.Context(), hubURLs) {
			hubByID[hp.ID] = hp
		}
	}

	items := make([]judge.CatalogPackItem, 0, len(packs)+len(hubByID))
	seen := make(map[string]bool, len(packs))
	for _, p := range packs {
		seen[p.ID] = true
		if lang != "" && !strings.EqualFold(lang, "en") {
			if plan, pErr := ilangpack.RenderParameterizedPack(p.ID, nil, lang); pErr == nil {
				expl := append([]render.RuleExplanation(nil), plan.ExplainedPolicy...)
				expl = append(expl, plan.ExplainedL0...)
				expl = append(expl, plan.ExplainedL25...)
				p.ExplainedRules = expl
			}
		}
		installed := len(p.PolicyDAGRules) > 0
		for _, pr := range p.PolicyDAGRules {
			if !slices.Contains(activeRules, pr) {
				installed = false
				break
			}
		}
		item := judge.CatalogPackItem{
			PackSpec:  p,
			Installed: installed,
			Source:    "builtin-verified",
		}
		if hp, ok := hubByID[p.ID]; ok {
			item.Source = "hub"
			item.HubURL = hp.HubURL
			item.PublisherPubHex = hp.PublisherPubHex
			item.ZipSHA256 = hp.ZipSHA256
			item.PriceSats = hp.PriceSats
			item.DefaultParams = hp.DefaultParams
			item.PublishedAt = hp.PublishedAt
		}
		items = append(items, item)
	}
	for id, hp := range hubByID {
		if !seen[id] {
			extraHubPacks = append(extraHubPacks, hp)
		}
	}
	items = append(items, extraHubPacks...)
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":              true,
		"compilerVersion": ilangcore.CompilerVersion,
		"policyRoot":      policyRoot,
		"hubs":            hubURLs,
		"packs":           items,
	})
}

func (a *App) handleILangPackApply(w http.ResponseWriter, r *http.Request) {
	packID := strings.TrimSpace(r.PathValue("id"))
	var req struct {
		Shard            string            `json:"shard,omitempty"`
		Params           map[string]string `json:"params,omitempty"`
		Lang             string            `json:"lang,omitempty"`
		SeedStarterRules bool              `json:"seedStarterRules,omitempty"`
		RunSelfTests     bool              `json:"runSelfTests,omitempty"`
	}
	_ = json.NewDecoder(r.Body).Decode(&req)

	if len(req.Params) > 0 || req.SeedStarterRules || req.RunSelfTests {
		res, err := a.mem.ApplyParameterizedPack(r.Context(), judge.ApplyPackInput{
			Shard:            req.Shard,
			PackID:           packID,
			Params:           req.Params,
			Lang:             req.Lang,
			SeedStarterRules: req.SeedStarterRules,
			RunSelfTests:     req.RunSelfTests,
		})
		if err != nil {
			writeErr(w, http.StatusUnprocessableEntity, err)
			return
		}
		a.publishTopicEvent("rules", "pack_applied", map[string]any{"packId": packID, "shard": res.Shard})
		writeJSON(w, http.StatusOK, map[string]any{
			"ok":              true,
			"compilerVersion": ilangcore.CompilerVersion,
			"shard":           res.Shard,
			"pack":            res.Pack,
			"resolvedParams":  res.ResolvedParams,
			"policyRoot":      res.PolicyRoot,
			"ruleCount":       res.RuleCount,
			"rules":           res.Rules,
			"explainedRules":  res.ExplainedRules,
			"selfTests":       res.SelfTests,
			"allTestsPassed":  res.AllTestsPassed,
		})
		return
	}

	pack, dag, err := a.mem.ApplyILangPack(r.Context(), req.Shard, packID)
	if err != nil {
		writeErr(w, http.StatusUnprocessableEntity, err)
		return
	}
	a.publishTopicEvent("rules", "pack_applied", map[string]any{"packId": packID, "shard": req.Shard})
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":              true,
		"compilerVersion": ilangcore.CompilerVersion,
		"pack":            pack,
		"policyRoot":      dag.RootHex(),
		"ruleCount":       len(dag.Rules()),
		"rules":           dag.Rules(),
		"explainedRules":  pack.ExplainedRules,
	})
}

func (a *App) handleILangPackPublishHub(w http.ResponseWriter, r *http.Request) {
	packID := strings.TrimSpace(r.PathValue("id"))
	var req struct {
		HubURL string            `json:"hubUrl,omitempty"`
		Params map[string]string `json:"params,omitempty"`
	}
	_ = json.NewDecoder(io.LimitReader(r.Body, 256<<10)).Decode(&req)
	hubURL := strings.TrimSpace(req.HubURL)
	if hubURL == "" {
		if targets := a.metricsHubTargets(); len(targets) > 0 {
			hubURL = targets[0]
		}
	}
	if hubURL == "" {
		writeErr(w, http.StatusBadRequest, errors.New("hubUrl is required (no default hub configured)"))
		return
	}
	res, err := a.mem.PublishDefaultPackToHub(r.Context(), packID, req.Params, hubURL)
	if err != nil {
		writeErr(w, http.StatusBadGateway, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":        true,
		"published": res,
	})
}

func (a *App) handleILangPackInstallHub(w http.ResponseWriter, r *http.Request) {
	var req struct {
		HubURL string `json:"hubUrl"`
		PackID string `json:"packId"`
		Shard  string `json:"shard,omitempty"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 256<<10)).Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	res, err := a.mem.InstallPackFromHub(r.Context(), req.HubURL, req.PackID, req.Shard)
	if err != nil {
		writeErr(w, http.StatusUnprocessableEntity, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":       true,
		"imported": res,
	})
}

func (a *App) handleHubOfferPublish(w http.ResponseWriter, r *http.Request) {
	var in judge.PublishServiceOfferInput
	if err := json.NewDecoder(io.LimitReader(r.Body, 128<<10)).Decode(&in); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	if strings.TrimSpace(in.HubURL) == "" {
		if targets := a.metricsHubTargets(); len(targets) > 0 {
			in.HubURL = targets[0]
		}
	}
	if strings.TrimSpace(in.AdjudicateURL) == "" {
		in.AdjudicateURL = a.manifestOrigin(r) + "/v1/adjudicate"
	}
	if in.VerdictPriceSats == 0 && a.verdictStore != nil && a.verdictStore.VerdictPriceSats() > 0 {
		in.VerdictPriceSats = a.verdictStore.VerdictPriceSats()
	}
	offer, err := a.mem.BuildAndPublishServiceOffer(r.Context(), in)
	if err != nil {
		writeErr(w, http.StatusUnprocessableEntity, err)
		return
	}
	if offer.TunnelMode && strings.TrimSpace(in.HubURL) != "" {
		a.EnsureOfferTunnel(in.HubURL)
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":    true,
		"offer": offer,
	})
}

func (a *App) handleHubOfferRevoke(w http.ResponseWriter, r *http.Request) {
	var req struct {
		HubURL  string `json:"hubUrl,omitempty"`
		OfferID string `json:"offerId"`
		Shard   string `json:"shard,omitempty"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 64<<10)).Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	if strings.TrimSpace(req.HubURL) == "" {
		if targets := a.metricsHubTargets(); len(targets) > 0 {
			req.HubURL = targets[0]
		}
	}
	if err := a.mem.RevokeServiceOfferOnHub(r.Context(), req.HubURL, req.OfferID, req.Shard); err != nil {
		writeErr(w, http.StatusBadGateway, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "offerId": req.OfferID, "status": "revoked"})
}

func (a *App) handleHubOffersDiscover(w http.ResponseWriter, r *http.Request) {
	hubURLs := a.metricsHubTargets()
	if raw := strings.TrimSpace(r.URL.Query().Get("hubUrl")); raw != "" {
		hubURLs = []string{raw}
	}
	offers := a.mem.DiscoverHubOffers(r.Context(), hubURLs)
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":     true,
		"hubs":   hubURLs,
		"count":  len(offers),
		"offers": offers,
	})
}

func (a *App) handleHubOfferQueryPaid(w http.ResponseWriter, r *http.Request) {
	var in judge.QueryPaidOfferInput
	if err := json.NewDecoder(io.LimitReader(r.Body, 128<<10)).Decode(&in); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	if strings.TrimSpace(in.HubURL) == "" {
		if targets := a.metricsHubTargets(); len(targets) > 0 {
			in.HubURL = targets[0]
		}
	}
	in.PayUnbroadcast = func(ctx context.Context, payeePubHex string, sats uint64, memo string) (string, func(context.Context) error, func(context.Context) error, error) {
		ub, uErr := verdictstore.BuildUnbroadcastBRC105PaymentWithMemo(ctx, a.mem.Chain(), payeePubHex, sats, memo)
		if uErr != nil {
			return "", nil, nil, uErr
		}
		return ub.Header, ub.Settle, ub.Abort, nil
	}
	res, err := a.mem.QueryPaidHubOffer(r.Context(), in)
	if err != nil {
		code := http.StatusUnprocessableEntity
		switch {
		case errors.Is(err, judge.ErrOfferPaymentHeld):
			code = http.StatusAccepted
		case errors.Is(err, judge.ErrOfferPriceExceedsCap), errors.Is(err, judge.ErrOfferPayeeMismatch):
			code = http.StatusPaymentRequired
		case errors.Is(err, judge.ErrOfferProviderTripped), errors.Is(err, judge.ErrOfferRulesRootMismatch):
			code = http.StatusConflict
		}
		writeErr(w, code, err)
		return
	}
	recordOutgoingOfferPaymentDB(a.mem, res)
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":     true,
		"result": res,
	})
}

func (a *App) handleListRuleDrafts(w http.ResponseWriter, r *http.Request) {
	st := strings.TrimSpace(r.URL.Query().Get("status"))
	if st == "" {
		st = "pending"
	}
	drafts := a.mem.ListRuleDrafts(st)
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "count": len(drafts), "drafts": drafts})
}

func (a *App) handleCreateRuleDraft(w http.ResponseWriter, r *http.Request) {
	var in judge.CreateRuleDraftInput
	if err := json.NewDecoder(io.LimitReader(r.Body, 256<<10)).Decode(&in); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	if strings.TrimSpace(in.DraftedBy) == "" {
		in.DraftedBy = CallerLabelFromContext(r.Context())
	}
	draft, err := a.mem.CreateRuleDraft(r.Context(), in)
	if err != nil {
		writeErr(w, http.StatusUnprocessableEntity, err)
		return
	}
	a.publishTopicEvent("rules", "draft_created", map[string]any{"draftId": draft.ID, "space": draft.Shard})
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "draft": draft})
}

func (a *App) handleDecideRuleDraft(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Approve bool `json:"approve"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 4096)).Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	res, err := a.mem.DecideRuleDraft(r.Context(), r.PathValue("id"), req.Approve)
	if err != nil {
		writeErr(w, http.StatusUnprocessableEntity, err)
		return
	}
	a.publishTopicEvent("rules", "draft_decided", map[string]any{"draftId": r.PathValue("id"), "approve": req.Approve})
	writeJSON(w, http.StatusOK, res)
}

func (a *App) handleILangApplySource(w http.ResponseWriter, r *http.Request) {
	var in judge.CommitILangRuleInput
	if err := json.NewDecoder(io.LimitReader(r.Body, 256<<10)).Decode(&in); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	res, err := a.mem.CommitOwnerILangRule(r.Context(), in)
	if err != nil {
		writeErr(w, http.StatusUnprocessableEntity, err)
		return
	}
	a.publishTopicEvent("rules", "updated", map[string]any{"shard": in.Shard})
	writeJSON(w, http.StatusOK, res)
}

func (a *App) handleListOwnerCustomRules(w http.ResponseWriter, r *http.Request) {
	shard := strings.TrimSpace(r.URL.Query().Get("shard"))
	if shard == "" {
		shard = strings.TrimSpace(r.URL.Query().Get("space"))
	}
	rules := a.mem.ListOwnerCustomRules(shard)
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":    true,
		"count": len(rules),
		"rules": rules,
	})
}

func (a *App) handleRevokeOwnerCustomRule(w http.ResponseWriter, r *http.Request) {
	var req struct {
		RuleID string `json:"ruleId"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 8192)).Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	if sg, ok := a.rulesStudioHandler().DeleteSavedAllowGrant(r.Context(), req.RuleID); ok {
		a.publishTopicEvent("rules", "revoked", map[string]any{"ruleId": req.RuleID})
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "grant": sg})
		return
	}
	rec, err := a.mem.RevokeOwnerCustomRule(r.Context(), req.RuleID)
	if err != nil {
		writeErr(w, http.StatusUnprocessableEntity, err)
		return
	}
	a.publishTopicEvent("rules", "revoked", map[string]any{"ruleId": req.RuleID})
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":   true,
		"rule": rec,
	})
}
