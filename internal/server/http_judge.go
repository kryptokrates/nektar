package server

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/kryptokrates/nektar-core/lattice"
	"github.com/kryptokrates/nektar/internal/memory"
	"github.com/kryptokrates/nektar/internal/policy"
	"github.com/kryptokrates/nektar/internal/reasoning"
	"github.com/kryptokrates/nektar/internal/verifycore"
	"net/http"
	"sort"
	"strconv"
	"strings"
)

func (a *App) registerRobotJudgeRoutes(mux *http.ServeMux) {
	// Law Book CRUD + Schema + Export + Import + Epoch Rotation
	mux.Handle("GET /v1/lawbooks", a.withAuth(http.HandlerFunc(a.handleListLawBooks)))
	mux.Handle("GET /v1/lawbook/{shard}/schema", a.withAuth(http.HandlerFunc(a.handleLawBookSchema)))
	mux.Handle("GET /v1/lawbook/{shard}/state", a.withAuth(http.HandlerFunc(a.handleLawBookState)))
	mux.Handle("GET /v1/lawbook/{shard}/contents", a.withAuth(http.HandlerFunc(a.handleLawBookContents)))
	mux.Handle("POST /v1/lawbook/{shard}/facts", a.withOperatorAuth(http.HandlerFunc(a.handleLawBookAssertFact)))
	mux.Handle("POST /v1/lawbook/{shard}/rules", a.withOperatorAuth(http.HandlerFunc(a.handleLawBookCommitRules)))
	mux.Handle("GET /v1/lawbook/{shard}/export", a.withAuth(http.HandlerFunc(a.handleLawBookExportZip)))
	mux.Handle("POST /v1/lawbook/{shard}/import", a.withOperatorAuth(http.HandlerFunc(a.handleLawBookImportZip)))
	mux.Handle("POST /v1/lawbook/{shard}/rotate-epoch", a.withOperatorAuth(http.HandlerFunc(a.handleLawBookRotateEpoch)))
	mux.Handle("GET /v1/lawbook/{shard}/domains", a.withAuth(http.HandlerFunc(a.handleLawBookGetDomains)))
	mux.Handle("POST /v1/lawbook/{shard}/domains", a.withOperatorAuth(http.HandlerFunc(a.handleLawBookSetDomains)))
	mux.Handle("POST /v1/lawbook/{shard}/counterparty", a.withOperatorAuth(http.HandlerFunc(a.handleLawBookSetCounterparty)))
	mux.Handle("POST /v1/lawbook/{shard}/instance", a.withCapabilityAuth(http.HandlerFunc(a.handleLawBookInstanceDAG)))

	// PolicyDAG v2, iLang v5.0 Core Compiler/Packs & GGM KeyRing Issuance + bbox/bsecret/borg Vaulting & Identity bfinger
	mux.Handle("POST /v1/policies/dag", a.withOperatorAuth(http.HandlerFunc(a.handleCommitPolicyDAG)))
	a.registerILangCoreRoutes(mux)
	mux.Handle("GET /v1/clearances", a.withAuth(http.HandlerFunc(a.handleListAccessPasses)))
	mux.Handle("POST /v1/clearances", a.withOperatorAuth(http.HandlerFunc(a.handleIssueKeyRing)))
	mux.Handle("POST /v1/clearances/seal", a.withOperatorAuth(http.HandlerFunc(a.handleSealKeyRing)))
	mux.Handle("POST /v1/clearances/open", a.withOperatorAuth(http.HandlerFunc(a.handleOpenKeyRing)))
	mux.Handle("POST /v1/clearances/revoke-rotate", a.withOperatorAuth(http.HandlerFunc(a.handleRevokeBorgAndRotateEpoch)))
	mux.Handle("POST /v1/identity/bfinger/proof", a.withOperatorAuth(http.HandlerFunc(a.handlePublishBfingerHandle)))
	mux.Handle("GET /v1/identity/bfinger/proof", a.withAuth(http.HandlerFunc(a.handleGetBfingerHandle)))
	mux.Handle("POST /v1/lawbook/{shard}/publish-overlay", a.withOperatorAuth(http.HandlerFunc(a.handleLawBookPublishOverlay)))

	// Deterministic Adjudication (zero-directory BRC-104 capability auth + optional BRC-105 pay-per-use metering)
	// Store dedicated metered handlers (WITHOUT operator-token bypass) for Track 3 Hub reverse-tunnel dispatch.
	adjHandler := http.Handler(http.HandlerFunc(a.handleAdjudicate))
	adjBatchHandler := http.Handler(http.HandlerFunc(a.handleAdjudicateBatch))
	if a.verdictStore != nil {
		a.verdictStore.SetOfferPriceResolver(a.resolvePublishedOfferPrice)
		adjHandler = a.verdictStore.MeteredAdjudicateMiddlewareWithValidator(a.validatePaidSingleAdjudicateBody, adjHandler)
		adjBatchHandler = a.verdictStore.MeteredBatchAdjudicateMiddleware(a.validatePaidBatchAdjudicateBody, adjBatchHandler)
	}
	a.externalAdjudicateHandler = adjHandler
	a.externalAdjudicateBatchHandler = adjBatchHandler
	mux.Handle("POST /v1/adjudicate", a.withAdjudicateAuth(adjHandler))
	mux.Handle("POST /v1/adjudicate/batch", a.withAdjudicateAuth(adjBatchHandler))

	// Output-as-a-Compiler standalone Glass Wall renderer
	mux.Handle("POST /v1/render", a.withAuth(http.HandlerFunc(a.handleRenderCompile)))

	// Unified v2 AdjudicationTransition Audit Ledger & Explicit BSV Anchor
	mux.Handle("GET /v1/ledger/{shard}/transitions", a.withAuth(http.HandlerFunc(a.handleLedgerTransitions)))
	mux.Handle("POST /v1/anchor", a.withOperatorAuth(http.HandlerFunc(a.handleAnchorShard)))

	// Decoupled L1 NektarAutomaton Covenant Adapter & 2-of-2 Policy-Cosigned Spend Vaults
	mux.Handle("GET /v1/automaton", a.withAuth(http.HandlerFunc(a.handleAutomatonList)))
	mux.Handle("POST /v1/automaton/deploy", a.withOperatorAuth(http.HandlerFunc(a.handleAutomatonDeploy)))
	mux.Handle("POST /v1/automaton/step", a.withOperatorAuth(http.HandlerFunc(a.handleAutomatonStep)))
	mux.Handle("POST /v1/automaton/halt", a.withOperatorAuth(http.HandlerFunc(a.handleAutomatonHalt)))
	mux.Handle("GET /v1/automaton/{id}", a.withAuth(http.HandlerFunc(a.handleAutomatonGet)))
	a.registerSpendVaultRoutes(mux)

	// Offline Law Book .zip Verification & Independent UNPROVABLE Replay (public / IP-throttled & concurrency-bounded)
	mux.HandleFunc("POST /v1/verify/lawbook", a.handleVerifyLawBookZip)
	mux.HandleFunc("OPTIONS /v1/verify/lawbook", a.handleVerifyLawBookZip)
	mux.HandleFunc("POST /v1/verify/instance", a.handleVerifyInstanceDAG)
	mux.HandleFunc("OPTIONS /v1/verify/instance", a.handleVerifyInstanceDAG)

	// Lean Formal Law Book & Paid Verdict Store (DisclosureSale + BRC-105)
	mux.HandleFunc("GET /v1/store/config", a.handleVerdictStoreConfig)
	mux.HandleFunc("GET /v1/store/catalog", a.handleVerdictStoreCatalog)
	mux.Handle("POST /v1/store/publish", a.withOperatorAuth(http.HandlerFunc(a.handleVerdictStorePublish)))
	mux.Handle("POST /v1/store/orders", a.withOperatorAuth(http.HandlerFunc(a.handleVerdictStoreCreateOrder)))
	mux.Handle("POST /v1/store/orders/{id}/fund", a.withOperatorAuth(http.HandlerFunc(a.handleVerdictStoreFundOrder)))
	mux.Handle("POST /v1/store/orders/{id}/complete", a.withOperatorAuth(http.HandlerFunc(a.handleVerdictStoreCompleteOrder)))
}

func (a *App) handleListLawBooks(w http.ResponseWriter, _ *http.Request) {
	shards, err := a.mem.DB().ListShards()
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	sort.Strings(shards)
	writeJSON(w, http.StatusOK, map[string]any{"count": len(shards), "shards": shards})
}

func (a *App) handleLawBookSchema(w http.ResponseWriter, r *http.Request) {
	shard := strings.TrimSpace(r.PathValue("shard"))
	var maxTierPtr *int
	if raw := strings.TrimSpace(r.URL.Query().Get("maxTier")); raw != "" {
		v, err := strconv.Atoi(raw)
		if err != nil || v < 0 || v > 100 {
			writeErr(w, http.StatusBadRequest, fmt.Errorf("invalid maxTier %q (expected 0..100)", raw))
			return
		}
		maxTierPtr = &v
	}
	sc, err := a.mem.GetLawBookSchema(r.Context(), shard, maxTierPtr, nil)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	writeJSON(w, http.StatusOK, sc)
}

func (a *App) handleLawBookState(w http.ResponseWriter, r *http.Request) {
	shard := strings.TrimSpace(r.PathValue("shard"))
	st, err := a.mem.GetLawBookState(shard)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	writeJSON(w, http.StatusOK, st)
}

func (a *App) handleLawBookContents(w http.ResponseWriter, r *http.Request) {
	shard := strings.TrimSpace(r.PathValue("shard"))
	contents, err := a.mem.GetLawBookContents(r.Context(), shard)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	writeJSON(w, http.StatusOK, contents)
}

func (a *App) handleLawBookImportZip(w http.ResponseWriter, r *http.Request) {
	shard := strings.TrimSpace(r.PathValue("shard"))
	zipBytes, _, expectedPub, err := decodeLawBookVerifyBody(r)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	res, err := a.mem.ImportLawBookZip(r.Context(), shard, zipBytes, expectedPub)
	if err != nil {
		writeErr(w, http.StatusUnprocessableEntity, err)
		return
	}
	a.BroadcastDashboardEvent("lawbook_imported")
	writeJSON(w, http.StatusOK, res)
}

func (a *App) handleLawBookAssertFact(w http.ResponseWriter, r *http.Request) {
	var in memory.AssertFactInput
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	if sh := strings.TrimSpace(r.PathValue("shard")); sh != "" {
		in.Shard = sh
	}
	res, err := a.mem.AssertFact(r.Context(), in)
	if err != nil {
		writeErr(w, http.StatusUnprocessableEntity, err)
		return
	}
	writeJSON(w, http.StatusOK, res)
}

func (a *App) handleLawBookCommitRules(w http.ResponseWriter, r *http.Request) {
	var in memory.CommitRulesInput
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	if sh := strings.TrimSpace(r.PathValue("shard")); sh != "" {
		in.Shard = sh
	}
	res, err := a.mem.CommitRules(r.Context(), in)
	if err != nil {
		writeErr(w, http.StatusUnprocessableEntity, err)
		return
	}
	writeJSON(w, http.StatusOK, res)
}

func (a *App) handleLawBookExportZip(w http.ResponseWriter, r *http.Request) {
	shard := strings.TrimSpace(r.PathValue("shard"))
	zipBytes, man, err := a.mem.ExportLawBookZip(r.Context(), shard, nil)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	w.Header().Set("Content-Type", "application/zip")
	w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="nektar-lawbook-%s.zip"`, man.Shard))
	w.Header().Set("X-Nektar-ABox-Root", man.ABoxRoot)
	w.Header().Set("X-Nektar-Rules-Root", man.RulesRoot)
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(zipBytes)
}

func (a *App) handleLawBookRotateEpoch(w http.ResponseWriter, r *http.Request) {
	shard := strings.TrimSpace(r.PathValue("shard"))
	ep, err := a.mem.RotateLatticeEpoch(shard)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"shard": shard, "epoch": ep})
}

func (a *App) handleLawBookGetDomains(w http.ResponseWriter, r *http.Request) {
	shard := strings.TrimSpace(r.PathValue("shard"))
	edges := a.mem.DomainHierarchy(shard)
	writeJSON(w, http.StatusOK, map[string]any{"shard": shard, "edges": edges})
}

func (a *App) handleLawBookSetDomains(w http.ResponseWriter, r *http.Request) {
	shard := strings.TrimSpace(r.PathValue("shard"))
	var req struct {
		Edges []lattice.DomainEdge `json:"edges"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	if err := a.mem.SetDomainHierarchy(shard, req.Edges); err != nil {
		writeErr(w, http.StatusUnprocessableEntity, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "shard": shard, "edges": a.mem.DomainHierarchy(shard)})
}

func (a *App) handleLawBookSetCounterparty(w http.ResponseWriter, r *http.Request) {
	shard := strings.TrimSpace(r.PathValue("shard"))
	var req struct {
		CounterpartyPubHex string `json:"counterpartyPubHex"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	if err := a.mem.SetCounterpartyPub(shard, req.CounterpartyPubHex); err != nil {
		writeErr(w, http.StatusUnprocessableEntity, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "shard": shard, "counterpartyPubHex": strings.ToLower(strings.TrimSpace(req.CounterpartyPubHex))})
}

func (a *App) handleLawBookInstanceDAG(w http.ResponseWriter, r *http.Request) {
	shard := strings.TrimSpace(r.PathValue("shard"))
	var req struct {
		Predicates  []string         `json:"predicates,omitempty"`
		ClassFilter string           `json:"classFilter,omitempty"`
		ContextTag  string           `json:"contextTag,omitempty"`
		KeyRing     *lattice.KeyRing `json:"keyRing,omitempty"`
	}
	if r.ContentLength != 0 {
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			writeErr(w, http.StatusBadRequest, err)
			return
		}
	}
	if auth, hasAuth := CallerAuthFromContext(r.Context()); hasAuth && !auth.IsOperator {
		if err := a.mem.VerifyActiveKeyRingForCaller(r.Context(), req.KeyRing, auth.CallerPubHex); err != nil {
			writeCapabilityAuthErr(w, err)
			return
		}
	}
	dag, err := a.mem.InstanceDAGWithOptions(r.Context(), shard, memory.InstanceDAGOptions{
		Predicates:  req.Predicates,
		ClassFilter: req.ClassFilter,
		ContextTag:  req.ContextTag,
		KeyRing:     req.KeyRing,
	}, CallerContextFor(r.Context(), policy.Principal{}).Principal)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	writeJSON(w, http.StatusOK, dag)
}

func (a *App) handleVerifyInstanceDAG(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Access-Control-Allow-Origin", "*")
	w.Header().Set("Access-Control-Allow-Methods", "POST, OPTIONS")
	w.Header().Set("Access-Control-Allow-Headers", "Content-Type, Accept")
	if r.Method == http.MethodOptions {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	if !a.allowVerifyIP(r) {
		writeJSON(w, http.StatusTooManyRequests, map[string]string{"error": "rate limit exceeded"})
		return
	}
	releaseVerify, ok := a.acquireVerifySlot(r.Context())
	if !ok {
		writeJSON(w, http.StatusTooManyRequests, map[string]string{"error": "verification capacity busy; retry shortly"})
		return
	}
	defer releaseVerify()

	var b verifycore.InstanceDAGBundle
	if err := json.NewDecoder(r.Body).Decode(&b); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	if err := verifycore.VerifyInstanceDAGSigned(&b); err != nil {
		writeJSON(w, http.StatusOK, map[string]any{"ok": false, "verdict": "red", "reason": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":          true,
		"verdict":     "green",
		"shard":       b.Shard,
		"headMmrRoot": b.HeadMMRRoot,
		"vertexCount": len(b.Vertices),
		"edgeCount":   len(b.Edges),
		"issuerPub":   b.IssuerPub,
	})
}

func (a *App) handleCommitPolicyDAG(w http.ResponseWriter, r *http.Request) {
	var in memory.CommitPolicyInput
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	dag, err := a.mem.CommitPolicy(r.Context(), in)
	if err != nil {
		writeErr(w, http.StatusUnprocessableEntity, err)
		return
	}
	a.BroadcastDashboardEvent("policy_updated")
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":         true,
		"policyRoot": dag.RootHex(),
		"ruleCount":  len(dag.Rules()),
		"rules":      dag.Rules(),
	})
}

func (a *App) handleListAccessPasses(w http.ResponseWriter, r *http.Request) {
	shard := strings.TrimSpace(r.URL.Query().Get("shard"))
	passes, err := a.mem.ListAccessPasses(shard)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"count": len(passes), "passes": passes})
}

func resolveAccessPassLabel(label, recipientHandle string) string {
	if lbl := strings.TrimSpace(label); lbl != "" {
		return lbl
	}
	if h := strings.TrimSpace(recipientHandle); h != "" {
		return h + " Pass"
	}
	return "Access Pass"
}

type issueKeyRingHTTPRequest struct {
	lattice.KeyRingRequest
	Label            string `json:"label,omitempty"`
	RecipientHandle  string `json:"recipientHandle,omitempty"`
	ExpiresAtUnix    int64  `json:"expiresAtUnix,omitempty"`
	SealForRecipient bool   `json:"sealForRecipient,omitempty"`
}

func (a *App) maybePersistIssuedAccessPass(kr *lattice.KeyRing, in issueKeyRingHTTPRequest, sealedHex string) string {
	if len(in.Grants) == 0 {
		return ""
	}
	g := in.Grants[0]
	saved, err := a.mem.SaveAccessPass(memory.AccessPassRecord{
		Label:             resolveAccessPassLabel(in.Label, in.RecipientHandle),
		Shard:             g.Shard,
		RecipientHandle:   strings.TrimSpace(in.RecipientHandle),
		RecipientPubHex:   strings.TrimSpace(in.PrincipalPubHex),
		Tiers:             g.AllowedTiers,
		Domains:           g.AllowedDomains,
		MinEpoch:          g.MinEpoch,
		MaxEpoch:          g.MaxEpoch,
		ClearanceRoot:     kr.ClearanceRoot,
		IssuedAt:          kr.Scope.IssuedAt,
		ExpiresAtUnix:     in.ExpiresAtUnix,
		Status:            "active",
		SealedEnvelopeHex: sealedHex,
		KeyRing:           nil, // Verification Without Custody: never persist secret GGM seeds on server
	})
	if err != nil || saved == nil {
		return ""
	}
	return saved.ID
}

func (a *App) handleIssueKeyRing(w http.ResponseWriter, r *http.Request) {
	var in issueKeyRingHTTPRequest
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	kr, err := a.mem.IssueKeyRing(r.Context(), in.KeyRingRequest)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	sealedHex := ""
	if in.SealForRecipient && strings.TrimSpace(in.PrincipalPubHex) != "" {
		if env, sErr := a.mem.SealKeyRingForRecipient(r.Context(), kr, in.PrincipalPubHex); sErr == nil && len(env) > 0 {
			sealedHex = hex.EncodeToString(env)
		}
	}
	passID := a.maybePersistIssuedAccessPass(kr, in, sealedHex)
	writeJSON(w, http.StatusOK, struct {
		*lattice.KeyRing
		PassID            string `json:"passId,omitempty"`
		SealedEnvelopeHex string `json:"sealedEnvelopeHex,omitempty"`
	}{
		KeyRing:           kr,
		PassID:            passID,
		SealedEnvelopeHex: sealedHex,
	})
}

func writeCapabilityAuthErr(w http.ResponseWriter, err error) {
	code := ""
	switch {
	case errors.Is(err, memory.ErrCredentialRequired):
		code = "ERR_CREDENTIAL_REQUIRED"
	case errors.Is(err, memory.ErrHolderMismatch):
		code = "ERR_HOLDER_MISMATCH"
	case errors.Is(err, memory.ErrCredentialRevoked):
		code = "ERR_CREDENTIAL_REVOKED"
	}
	if code != "" {
		writeJSON(w, http.StatusForbidden, map[string]string{
			"error": err.Error(),
			"code":  code,
		})
		return
	}
	writeErr(w, http.StatusBadRequest, err)
}

func (a *App) lookupPublishedOfferPolicy(ctx context.Context, shard string) (*memory.PublishedOfferPolicy, bool) {
	if a == nil || a.mem == nil {
		return nil, false
	}
	if meta, ok := offerTunnelMetaFromContext(ctx); ok {
		return a.mem.GetPublishedOfferPolicyForTunnel(meta.HubHost, meta.OfferID, shard)
	}
	return a.mem.GetPublishedOfferPolicy(shard)
}

func (a *App) resolvePublishedOfferPrice(r *http.Request, reqBody []byte) uint64 {
	if a == nil || a.mem == nil {
		return 0
	}
	if auth, hasAuth := CallerAuthFromContext(r.Context()); !hasAuth || auth.Authenticated {
		return 0
	}
	var probe struct {
		Shard string `json:"shard"`
	}
	if json.Unmarshal(reqBody, &probe) != nil {
		return 0
	}
	pol, ok := a.lookupPublishedOfferPolicy(r.Context(), probe.Shard)
	if !ok || pol == nil {
		return 0
	}
	return pol.VerdictPriceSats
}

func (a *App) withAdjudicateAuth(next http.Handler) http.Handler {
	capWrapped := a.withCapabilityAuth(next)
	return a.withBRC104Optional(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if a.verdictStore == nil || (a.verdictStore.VerdictPriceSats() == 0 && !a.verdictStore.HasOfferPriceResolver()) {
			capWrapped.ServeHTTP(w, r)
			return
		}
		if brcAuth, ok := a.brc104CallerAuth(r.Context()); ok {
			ctx := attachAgentContext(WithCallerAuth(r.Context(), brcAuth), r)
			next.ServeHTTP(w, r.WithContext(ctx))
			return
		}
		if who := brc104CallerFrom(r.Context()); who != nil {
			if pub := strings.ToLower(strings.TrimSpace(who.Hex)); pub != "" {
				cAuth := CallerAuth{
					Authenticated:      true,
					IsOperator:         false,
					CallerPubHex:       pub,
					IsCapabilityBearer: true,
				}
				ctx := attachAgentContext(WithCallerAuth(r.Context(), cAuth), r)
				next.ServeHTTP(w, r.WithContext(ctx))
				return
			}
		}
		if !a.authConfigured() {
			ctx := attachAgentContext(WithCallerAuth(r.Context(), CallerAuth{Authenticated: true, IsOperator: true}), r)
			next.ServeHTTP(w, r.WithContext(ctx))
			return
		}
		tok := a.extractToken(r)
		if tok != "" && (a.isOperatorToken(tok) || a.tokenMatches(tok, false)) {
			ctx := attachAgentContext(WithCallerAuth(r.Context(), CallerAuth{
				Authenticated: true,
				IsOperator:    a.isOperatorToken(tok),
			}), r)
			next.ServeHTTP(w, r.WithContext(ctx))
			return
		}
		// Unauthenticated external pay-per-use caller: admitted strictly into MeteredAdjudicateMiddleware
		// with Authenticated=false; handleAdjudicate enforces verified BRC-105 payment + published-shard allowlist!
		ctx := attachAgentContext(WithCallerAuth(r.Context(), CallerAuth{Authenticated: false, IsOperator: false}), r)
		next.ServeHTTP(w, r.WithContext(ctx))
	}))
}

func (a *App) validatePaidSingleAdjudicateBody(r *http.Request, reqBody []byte) (int, int, error) {
	auth, hasAuth := CallerAuthFromContext(r.Context())
	if !hasAuth || auth.Authenticated {
		return 1, 0, nil
	}
	var in memory.AdjudicateInput
	if err := json.Unmarshal(reqBody, &in); err != nil {
		return 0, http.StatusBadRequest, fmt.Errorf("invalid adjudicate JSON payload: %w", err)
	}
	pol, allowed := a.lookupPublishedOfferPolicy(r.Context(), in.Shard)
	if !allowed || pol == nil {
		return 0, http.StatusForbidden, errors.New("access denied")
	}
	if _, ok := reasoning.ParseGroundFact(in.QueryAtom); !ok {
		return 0, http.StatusBadRequest, errors.New("queryAtom must be a strict ground Mangle atom")
	}
	if pq := strings.TrimSpace(in.ProhibitionQueryAtom); pq != "" {
		if _, ok := reasoning.ParseGroundFact(pq); !ok {
			return 0, http.StatusBadRequest, errors.New("prohibitionQueryAtom must be a strict ground Mangle atom")
		}
	}
	if _, err := a.mem.ValidateCallerQueryFactsForShard(in.Shard, in.QueryFacts); err != nil {
		return 0, http.StatusBadRequest, err
	}
	return 1, 0, nil
}

func (a *App) validatePaidBatchAdjudicateBody(r *http.Request, reqBody []byte) (int, int, error) {
	var in memory.AdjudicateBatchInput
	if err := json.Unmarshal(reqBody, &in); err != nil {
		return 0, http.StatusBadRequest, fmt.Errorf("invalid batch adjudicate JSON payload: %w", err)
	}
	if len(in.Queries) == 0 || len(in.Queries) > 32 {
		return 0, http.StatusBadRequest, fmt.Errorf("batch adjudicate requires 1..32 queries (got %d)", len(in.Queries))
	}
	auth, hasAuth := CallerAuthFromContext(r.Context())
	if hasAuth && !auth.Authenticated {
		pol, allowed := a.lookupPublishedOfferPolicy(r.Context(), in.Shard)
		if !allowed || pol == nil {
			return 0, http.StatusForbidden, errors.New("access denied")
		}
		for i, q := range in.Queries {
			if _, ok := reasoning.ParseGroundFact(q.QueryAtom); !ok {
				return 0, http.StatusBadRequest, fmt.Errorf("queries[%d].queryAtom must be a strict ground Mangle atom", i)
			}
			if pq := strings.TrimSpace(q.ProhibitionQueryAtom); pq != "" {
				if _, ok := reasoning.ParseGroundFact(pq); !ok {
					return 0, http.StatusBadRequest, fmt.Errorf("queries[%d].prohibitionQueryAtom must be a strict ground Mangle atom", i)
				}
			}
			if _, err := a.mem.ValidateCallerQueryFactsForShard(in.Shard, q.QueryFacts); err != nil {
				return 0, http.StatusBadRequest, fmt.Errorf("queries[%d]: %w", i, err)
			}
		}
	}
	return len(in.Queries), 0, nil
}
