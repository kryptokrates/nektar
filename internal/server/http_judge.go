package server

import (
	"context"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/kryptokrates/nektar-core/core"
	"github.com/kryptokrates/nektar-core/lattice"
	nwallet "github.com/kryptokrates/nektar-core/wallet"
	"github.com/kryptokrates/nektar/internal/memory"
	"github.com/kryptokrates/nektar/internal/policy"
	"github.com/kryptokrates/nektar/internal/reasoning"
	"github.com/kryptokrates/nektar/internal/render"
	"github.com/kryptokrates/nektar/internal/verdictstore"
	"github.com/kryptokrates/nektar/internal/verifycore"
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

func (a *App) handleAdjudicate(w http.ResponseWriter, r *http.Request) {
	if auth, hasAuth := CallerAuthFromContext(r.Context()); hasAuth && !auth.Authenticated {
		if _, paid := verdictstore.BRC105PaymentFromContext(r.Context()); !paid {
			writeJSON(w, http.StatusUnauthorized, map[string]string{
				"error": "authentication or verified BRC-105 payment required",
				"code":  "ERR_AUTH_OR_PAYMENT_REQUIRED",
			})
			return
		}
	}
	var in memory.AdjudicateInput
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	adjCtx := r.Context()
	if auth, hasAuth := CallerAuthFromContext(r.Context()); hasAuth && !auth.Authenticated {
		// External pay-per-use BRC-105 caller: strictly require verified payment + published-shard allowlist
		// + server-forced MaxTier + ZeroRetention detached mode + 2s CPU budget (never leaking private shards or hoarding PII).
		payCtx, paid := verdictstore.BRC105PaymentFromContext(r.Context())
		if !paid {
			writeJSON(w, http.StatusUnauthorized, map[string]string{
				"error": "authentication or verified BRC-105 payment required",
				"code":  "ERR_AUTH_OR_PAYMENT_REQUIRED",
			})
			return
		}
		pol, allowed := a.lookupPublishedOfferPolicy(r.Context(), in.Shard)
		if !allowed || pol == nil {
			writeJSON(w, http.StatusForbidden, map[string]string{
				"error": "access denied",
				"code":  "ERR_OFFER_SHARD_NOT_PUBLISHED",
			})
			return
		}
		maxT := pol.MaxPublicTier
		exportTrue := true
		in.Anchor = false
		in.SimulatePassID = ""
		in.KeyRing = nil
		in.RequireExplicitKeyRing = false
		in.AuthenticatedCallerPubHex = ""
		in.MaxTier = &maxT
		in.ExportBundle = &exportTrue
		in.ZeroRetention = true
		in.PaidTxID = payCtx.TxID
		in.PaidSats = payCtx.PaidSats
		var cancel context.CancelFunc
		adjCtx, cancel = context.WithTimeout(r.Context(), 8*time.Second)
		defer cancel()
	} else if hasAuth && !auth.IsOperator {
		if in.Anchor {
			writeJSON(w, http.StatusForbidden, map[string]string{
				"error": "operator authentication required to trigger L1 anchoring",
				"code":  "ERR_OPERATOR_REQUIRED",
			})
			return
		}
		in.SimulatePassID = ""
		in.RequireExplicitKeyRing = true
		in.AuthenticatedCallerPubHex = auth.CallerPubHex
	}
	res, err := a.mem.Adjudicate(adjCtx, in)
	if err != nil {
		if auth, hasAuth := CallerAuthFromContext(r.Context()); hasAuth && !auth.Authenticated {
			writeJSON(w, http.StatusBadRequest, map[string]string{
				"error": "adjudication failed for published offer",
				"code":  "ERR_PAID_ADJUDICATION_FAILED",
			})
			return
		}
		writeCapabilityAuthErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, res)
}

func (a *App) handleAdjudicateBatch(w http.ResponseWriter, r *http.Request) {
	if auth, hasAuth := CallerAuthFromContext(r.Context()); hasAuth && !auth.Authenticated {
		if _, paid := verdictstore.BRC105PaymentFromContext(r.Context()); !paid {
			writeJSON(w, http.StatusUnauthorized, map[string]string{
				"error": "authentication or verified BRC-105 payment required",
				"code":  "ERR_AUTH_OR_PAYMENT_REQUIRED",
			})
			return
		}
	}
	var in memory.AdjudicateBatchInput
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	adjCtx := r.Context()
	if auth, hasAuth := CallerAuthFromContext(r.Context()); hasAuth && !auth.Authenticated {
		payCtx, paid := verdictstore.BRC105PaymentFromContext(r.Context())
		if !paid {
			writeJSON(w, http.StatusUnauthorized, map[string]string{
				"error": "authentication or verified BRC-105 payment required",
				"code":  "ERR_AUTH_OR_PAYMENT_REQUIRED",
			})
			return
		}
		pol, allowed := a.lookupPublishedOfferPolicy(r.Context(), in.Shard)
		if !allowed || pol == nil {
			writeJSON(w, http.StatusForbidden, map[string]string{
				"error": "access denied",
				"code":  "ERR_OFFER_SHARD_NOT_PUBLISHED",
			})
			return
		}
		maxT := pol.MaxPublicTier
		exportTrue := true
		in.Anchor = false
		in.SimulatePassID = ""
		in.KeyRing = nil
		in.RequireExplicitKeyRing = false
		in.AuthenticatedCallerPubHex = ""
		in.MaxTier = &maxT
		in.ExportBundle = &exportTrue
		in.ZeroRetention = true
		in.PaidTxID = payCtx.TxID
		in.PaidSats = payCtx.PaidSats
		budget := min(time.Duration(max(len(in.Queries), 1))*2*time.Second, 8*time.Second)
		var cancel context.CancelFunc
		adjCtx, cancel = context.WithTimeout(r.Context(), budget)
		defer cancel()
	} else if hasAuth && !auth.IsOperator {
		if in.Anchor {
			writeJSON(w, http.StatusForbidden, map[string]string{
				"error": "operator authentication required to trigger L1 anchoring",
				"code":  "ERR_OPERATOR_REQUIRED",
			})
			return
		}
		in.SimulatePassID = ""
		in.RequireExplicitKeyRing = true
		in.AuthenticatedCallerPubHex = auth.CallerPubHex
	}
	res, err := a.mem.AdjudicateBatch(adjCtx, in)
	if err != nil {
		if auth, hasAuth := CallerAuthFromContext(r.Context()); hasAuth && !auth.Authenticated {
			writeJSON(w, http.StatusBadRequest, map[string]string{
				"error": "batch adjudication failed for published offer",
				"code":  "ERR_PAID_ADJUDICATION_FAILED",
			})
			return
		}
		writeCapabilityAuthErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, res)
}

func (a *App) handleRenderCompile(w http.ResponseWriter, r *http.Request) {
	var req struct {
		ProvenAssertions []core.CanonicalAssertion `json:"provenAssertions"`
		Plan             *render.PresentationPlan  `json:"plan,omitempty"`
		ConsensusTimeMS  int64                     `json:"consensusTimeMs,omitempty"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	out := render.CompilePresentation(req.ProvenAssertions, req.Plan, nil, req.ConsensusTimeMS)
	writeJSON(w, http.StatusOK, out)
}

func (a *App) handleLedgerTransitions(w http.ResponseWriter, r *http.Request) {
	shard := strings.TrimSpace(r.PathValue("shard"))
	trs, err := a.mem.ListAdjudicationTransitions(shard)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"shard": shard, "count": len(trs), "transitions": trs})
}

func (a *App) handleAutomatonDeploy(w http.ResponseWriter, r *http.Request) {
	var in memory.DeployAutomatonInput
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	rec, err := a.mem.DeployAutomaton(r.Context(), in)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	writeJSON(w, http.StatusOK, rec)
}

func (a *App) handleAutomatonStep(w http.ResponseWriter, r *http.Request) {
	var in memory.StepAutomatonInput
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	rec, err := a.mem.StepAutomatonWithVerdict(r.Context(), in)
	if err != nil {
		writeErr(w, http.StatusUnprocessableEntity, err)
		return
	}
	writeJSON(w, http.StatusOK, rec)
}

func (a *App) handleAutomatonHalt(w http.ResponseWriter, r *http.Request) {
	var req struct {
		ID string `json:"id"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	rec, err := a.mem.HaltAutomaton(r.Context(), req.ID)
	if err != nil {
		writeErr(w, http.StatusUnprocessableEntity, err)
		return
	}
	writeJSON(w, http.StatusOK, rec)
}

func (a *App) handleAutomatonList(w http.ResponseWriter, r *http.Request) {
	shard := strings.TrimSpace(r.URL.Query().Get("shard"))
	items, err := a.mem.ListAutomatons(shard)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"count": len(items), "automatons": items})
}

func (a *App) handleAutomatonGet(w http.ResponseWriter, r *http.Request) {
	rec, err := a.mem.GetAutomaton(strings.TrimSpace(r.PathValue("id")))
	if err != nil {
		writeErr(w, http.StatusNotFound, err)
		return
	}
	writeJSON(w, http.StatusOK, rec)
}

func decodeLawBookVerifyBody(r *http.Request) (zipBytes []byte, queryAtom, expectedPub string, err error) {
	queryAtom = strings.TrimSpace(r.URL.Query().Get("queryAtom"))
	expectedPub = strings.TrimSpace(r.URL.Query().Get("expectedIssuerPub"))
	ct := strings.ToLower(strings.TrimSpace(r.Header.Get("Content-Type")))
	if !strings.Contains(ct, "application/json") {
		raw, rErr := io.ReadAll(r.Body)
		return raw, queryAtom, expectedPub, rErr
	}
	var req struct {
		ZipBase64         string `json:"zipBase64"`
		QueryAtom         string `json:"queryAtom,omitempty"`
		ExpectedIssuerPub string `json:"expectedIssuerPub,omitempty"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		return nil, "", "", err
	}
	raw, err := base64.StdEncoding.DecodeString(strings.TrimSpace(req.ZipBase64))
	if err != nil {
		return nil, "", "", fmt.Errorf("invalid zipBase64: %w", err)
	}
	if req.QueryAtom != "" {
		queryAtom = req.QueryAtom
	}
	if req.ExpectedIssuerPub != "" {
		expectedPub = req.ExpectedIssuerPub
	}
	return raw, queryAtom, expectedPub, nil
}

func (a *App) handleVerifyLawBookZip(w http.ResponseWriter, r *http.Request) {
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

	zipBytes, queryAtom, expectedPub, err := decodeLawBookVerifyBody(r)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}

	if queryAtom != "" {
		res, err := verifycore.ReplayQueryAgainstLawBookZip(zipBytes, queryAtom, expectedPub)
		if err != nil {
			writeErr(w, http.StatusUnprocessableEntity, err)
			return
		}
		writeJSON(w, http.StatusOK, res)
		return
	}
	res, err := verifycore.VerifyLawBookZip(zipBytes, expectedPub)
	if err != nil {
		writeErr(w, http.StatusUnprocessableEntity, err)
		return
	}
	writeJSON(w, http.StatusOK, res)
}

func (a *App) handleVerdictStoreConfig(w http.ResponseWriter, _ *http.Request) {
	if a.verdictStore == nil {
		writeJSON(w, http.StatusOK, map[string]any{"enabled": false})
		return
	}
	writeJSON(w, http.StatusOK, a.verdictStore.ConfigSnapshot())
}

func (a *App) handleVerdictStoreCatalog(w http.ResponseWriter, _ *http.Request) {
	if a.verdictStore == nil {
		writeJSON(w, http.StatusOK, map[string]any{"count": 0, "listings": []any{}})
		return
	}
	items, err := a.verdictStore.ListCatalog()
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"count": len(items), "listings": items})
}

func (a *App) handleVerdictStorePublish(w http.ResponseWriter, r *http.Request) {
	if a.verdictStore == nil {
		writeErr(w, http.StatusServiceUnavailable, fmt.Errorf("verdictstore unavailable"))
		return
	}
	var in verdictstore.PublishLawBookInput
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	listing, err := a.verdictStore.PublishLawBook(r.Context(), in)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	writeJSON(w, http.StatusOK, listing)
}

func (a *App) handleVerdictStoreCreateOrder(w http.ResponseWriter, r *http.Request) {
	if a.verdictStore == nil {
		writeErr(w, http.StatusServiceUnavailable, fmt.Errorf("verdictstore unavailable"))
		return
	}
	var in verdictstore.CreateOrderInput
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	order, err := a.verdictStore.CreateOrder(r.Context(), in)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	writeJSON(w, http.StatusOK, order)
}

func (a *App) handleVerdictStoreFundOrder(w http.ResponseWriter, r *http.Request) {
	if a.verdictStore == nil {
		writeErr(w, http.StatusServiceUnavailable, fmt.Errorf("verdictstore unavailable"))
		return
	}
	orderID := strings.TrimSpace(r.PathValue("id"))
	order, err := a.verdictStore.FundOrderEscrow(r.Context(), orderID)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	writeJSON(w, http.StatusOK, order)
}

func (a *App) handleSealKeyRing(w http.ResponseWriter, r *http.Request) {
	var in struct {
		KeyRing         *lattice.KeyRing `json:"keyRing"`
		RecipientPubHex string           `json:"recipientPubHex,omitempty"`
		Mode            string           `json:"mode,omitempty"` // "bbox" (default) | "bsecret"
	}
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	mode := strings.ToLower(strings.TrimSpace(in.Mode))
	if mode == "bsecret" || (mode == "" && strings.TrimSpace(in.RecipientPubHex) == "") {
		rec, err := a.mem.VaultKeyRingBsecret(r.Context(), in.KeyRing)
		if err != nil {
			writeErr(w, http.StatusBadRequest, err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"mode": "bsecret", "envelopeHex": hex.EncodeToString(rec)})
		return
	}
	env, err := a.mem.SealKeyRingForRecipient(r.Context(), in.KeyRing, in.RecipientPubHex)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"mode": "bbox", "envelopeHex": hex.EncodeToString(env)})
}

func (a *App) handleOpenKeyRing(w http.ResponseWriter, r *http.Request) {
	var in struct {
		EnvelopeHex string `json:"envelopeHex"`
		Mode        string `json:"mode,omitempty"` // "bbox" (default) | "bsecret"
	}
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	raw, err := hex.DecodeString(strings.TrimSpace(in.EnvelopeHex))
	if err != nil || len(raw) == 0 {
		writeErr(w, http.StatusBadRequest, fmt.Errorf("invalid envelopeHex"))
		return
	}
	var kr *lattice.KeyRing
	if strings.EqualFold(strings.TrimSpace(in.Mode), "bsecret") {
		kr, err = a.mem.RestoreKeyRingBsecret(r.Context(), raw)
	} else {
		kr, err = a.mem.OpenSealedKeyRing(r.Context(), raw)
	}
	if err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"keyRing": kr})
}

func (a *App) revokePassByClearanceOnly(w http.ResponseWriter, r *http.Request, shard, passID, clearanceRoot string) {
	if strings.TrimSpace(passID) == "" {
		writeErr(w, http.StatusBadRequest, errors.New("memberPubHex (distinct from node issuer key) or passId is required"))
		return
	}
	var smtRoot string
	if clearanceRoot != "" {
		var rErr error
		smtRoot, rErr = a.mem.RevokeKey(r.Context(), "clearance:"+clearanceRoot, "access_pass_revoked")
		if rErr != nil {
			writeErr(w, http.StatusBadRequest, rErr)
			return
		}
	}
	newEpoch, err := a.mem.RotateLatticeEpoch(shard)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	a.mem.MarkAccessPassesRevokedByMember(shard, "", passID)
	writeJSON(w, http.StatusOK, map[string]any{
		"shard":             shard,
		"newEpoch":          newEpoch,
		"passId":            passID,
		"revocationSmtRoot": smtRoot,
		"revoked":           true,
	})
}

func (a *App) handleRevokeBorgAndRotateEpoch(w http.ResponseWriter, r *http.Request) {
	var in struct {
		GroupID      string `json:"groupId,omitempty"`
		Shard        string `json:"shard"`
		MemberPubHex string `json:"memberPubHex"`
		PassID       string `json:"passId,omitempty"`
	}
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	var passClearanceRoot string
	if strings.TrimSpace(in.PassID) != "" {
		if pRec, ok := a.mem.GetAccessPass(in.Shard, in.PassID); ok && pRec != nil {
			passClearanceRoot = strings.ToLower(strings.TrimSpace(pRec.ClearanceRoot))
			if strings.TrimSpace(in.MemberPubHex) == "" && strings.TrimSpace(pRec.RecipientPubHex) != "" {
				in.MemberPubHex = pRec.RecipientPubHex
			}
		}
	}
	selfPub := ""
	if a.mem != nil && a.mem.Chain() != nil {
		selfPub = strings.ToLower(strings.TrimSpace(a.mem.Chain().IdentityPubHex()))
	}
	cleanMember := strings.ToLower(strings.TrimSpace(in.MemberPubHex))
	if cleanMember == "" || (selfPub != "" && strings.EqualFold(cleanMember, selfPub)) {
		a.revokePassByClearanceOnly(w, r, in.Shard, in.PassID, passClearanceRoot)
		return
	}
	newEpoch, smtRoot, err := a.mem.RevokeBorgMemberAndRotateEpoch(r.Context(), in.GroupID, in.Shard, cleanMember)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	if passClearanceRoot != "" {
		if nextRoot, rErr := a.mem.RevokeKey(r.Context(), "clearance:"+passClearanceRoot, "access_pass_revoked"); rErr == nil && nextRoot != "" {
			smtRoot = nextRoot
		}
	}
	if strings.TrimSpace(in.PassID) != "" {
		a.mem.MarkAccessPassesRevokedByMember(in.Shard, cleanMember, in.PassID)
	}
	writeJSON(w, http.StatusOK, map[string]any{"shard": in.Shard, "newEpoch": newEpoch, "revocationSmtRoot": smtRoot})
}

func (a *App) handlePublishBfingerHandle(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Handle string `json:"handle"`
	}
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	fp, err := a.mem.PublishBfingerHandle(r.Context(), in.Handle)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	writeJSON(w, http.StatusOK, fp)
}

func (a *App) handleGetBfingerHandle(w http.ResponseWriter, _ *http.Request) {
	fp := a.mem.SignerFingerProof()
	if fp == nil {
		writeJSON(w, http.StatusOK, map[string]any{"registered": false})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"registered": true, "fingerProof": fp})
}

func (a *App) handleLawBookPublishOverlay(w http.ResponseWriter, r *http.Request) {
	shard := strings.TrimSpace(r.PathValue("shard"))
	var in struct {
		PriceSats uint64 `json:"priceSats,omitempty"`
	}
	_ = json.NewDecoder(r.Body).Decode(&in)
	rel, topic, beef, err := a.mem.PublishLawBookReleaseCarrier(r.Context(), shard, in.PriceSats)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"release": rel,
		"topic":   topic,
		"beefHex": hex.EncodeToString(beef),
	})
}

func (a *App) handleVerdictStoreCompleteOrder(w http.ResponseWriter, r *http.Request) {
	if a.verdictStore == nil {
		writeErr(w, http.StatusServiceUnavailable, fmt.Errorf("verdictstore unavailable"))
		return
	}
	var in verdictstore.CompleteOrderInput
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	if id := strings.TrimSpace(r.PathValue("id")); id != "" {
		in.OrderID = id
	}
	res, err := a.verdictStore.CompleteOrderAndUnlock(r.Context(), in)
	if err != nil {
		writeErr(w, http.StatusPaymentRequired, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"order":          res.Order,
		"releasedKeyHex": res.ReleasedKeyHex,
		"verified":       res.Verified,
		"zipBase64":      base64.StdEncoding.EncodeToString(res.ZipBytes),
	})
}

func (a *App) handleAnchorShard(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Shard string `json:"shard"`
	}
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	shard := strings.TrimSpace(in.Shard)
	if shard == "" {
		shard = "default"
	}
	batch, err := a.mem.AnchorShard(r.Context(), shard)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	writeJSON(w, http.StatusOK, batch)
}

func writeErr(w http.ResponseWriter, code int, err error) {
	msg := "request failed"
	if err != nil {
		msg = err.Error()
		if nwallet.IsWalletUserDeclinedError(err) {
			failure := core.NewWalletDeclinedFailure("")
			writeJSON(w, http.StatusForbidden, map[string]any{
				"error":   msg,
				"code":    failure.Code,
				"failure": failure,
			})
			return
		}
		if errors.Is(err, nwallet.ErrBroadcastUnknown) {
			failure := core.NewDesktopUncertainDeliveryFailure("")
			writeJSON(w, http.StatusBadGateway, map[string]any{
				"error":   msg,
				"code":    failure.Code,
				"failure": failure,
			})
			return
		}
	}
	writeJSON(w, code, map[string]any{"error": msg})
}
