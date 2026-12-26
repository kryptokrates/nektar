package server

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/bsv-blockchain/go-sdk/transaction/chaintracker"
	"github.com/kryptokrates/nektar-core/lattice"
	nwallet "github.com/kryptokrates/nektar-core/wallet"
	"github.com/kryptokrates/nektar/internal/judge"
	"github.com/kryptokrates/nektar/internal/render"
	"github.com/kryptokrates/nektar/internal/verdictstore"
	"github.com/kryptokrates/nektar/internal/verifycore"
	"io"
	"net/http"
	"sort"
	"strings"
	"time"

	"github.com/kryptokrates/nektar-core/protocol"
)

func (a *App) handleAdjudicate(w http.ResponseWriter, r *http.Request) {
	checkoutOK := verdictstore.CheckoutAuthorizedFromContext(r.Context())
	if auth, hasAuth := CallerAuthFromContext(r.Context()); hasAuth && !auth.Authenticated {
		if _, paid := verdictstore.BRC105PaymentFromContext(r.Context()); !paid && !checkoutOK {
			writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "authentication or verified BRC-105 payment required", "code": "ERR_AUTH_OR_PAYMENT_REQUIRED"})
			return
		}
	}
	var in judge.AdjudicateInput
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	adjCtx := r.Context()
	var paidOfferSpace string
	if auth, hasAuth := CallerAuthFromContext(r.Context()); hasAuth && !auth.Authenticated {
		// External pay-per-use BRC-105 (or checkout-token) caller: strictly require verified payment + published-shard allowlist
		// + server-forced MaxTier + ZeroRetention detached mode + 2s CPU budget (never leaking private shards or hoarding PII).
		payCtx, paid := verdictstore.BRC105PaymentFromContext(r.Context())
		if !paid && !checkoutOK {
			writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "authentication or verified BRC-105 payment required", "code": "ERR_AUTH_OR_PAYMENT_REQUIRED"})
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
		if strings.TrimSpace(in.PublicQuery) != "" {
			if !pol.AllowPublicMemory {
				writeJSON(w, http.StatusForbidden, map[string]string{
					"error": "public memory recall is not enabled on this offer",
					"code":  "ERR_OFFER_PUBLIC_MEMORY_DISABLED",
				})
				return
			}
			paidOfferSpace = strings.TrimSpace(pol.MemorySpace)
			if paidOfferSpace == "" {
				paidOfferSpace = in.Shard
			}
			if strings.TrimSpace(in.QueryAtom) == "" {
				in.QueryAtom = fmt.Sprintf("public_oracle_space(%q)", in.Shard)
			}
		}
		maxT := pol.MaxPublicTier
		exportTrue := true
		in.Anchor = false
		in.PolicyPrincipal = nil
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
			writeJSON(w, http.StatusForbidden, map[string]string{"error": "operator authentication required to trigger L1 anchoring", "code": "ERR_OPERATOR_REQUIRED"})
			return
		}
		in.PolicyPrincipal = nil
		in.SimulatePassID = ""
		in.RequireExplicitKeyRing = true
		in.AuthenticatedCallerPubHex = auth.CallerPubHex
		in.AuthenticatedDockClient = auth.DockClientID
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
	if strings.TrimSpace(in.PublicQuery) != "" {
		targetSpace := paidOfferSpace
		if targetSpace == "" {
			if auth, hasAuth := CallerAuthFromContext(r.Context()); !hasAuth || auth.IsOperator {
				targetSpace = in.Shard
			}
		}
		if targetSpace != "" {
			res.PublicSnippets = a.recallPublicSpaceFromCompanion(adjCtx, targetSpace, in.PublicQuery)
		}
	}
	a.recordAnswerPayment(r.Context(), in.Shard, in.PaidTxID, in.PaidSats)
	a.publishAdjudicationEvent(in, res)
	a.maybeIssueLoopbackGateTicket(w, r, in.KeyRing)
	writeJSON(w, http.StatusOK, res)
}

func (a *App) handleAdjudicateBatch(w http.ResponseWriter, r *http.Request) {
	checkoutOK := verdictstore.CheckoutAuthorizedFromContext(r.Context())
	if auth, hasAuth := CallerAuthFromContext(r.Context()); hasAuth && !auth.Authenticated {
		if _, paid := verdictstore.BRC105PaymentFromContext(r.Context()); !paid && !checkoutOK {
			writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "authentication or verified BRC-105 payment required", "code": "ERR_AUTH_OR_PAYMENT_REQUIRED"})
			return
		}
	}
	var in judge.AdjudicateBatchInput
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	adjCtx := r.Context()
	if auth, hasAuth := CallerAuthFromContext(r.Context()); hasAuth && !auth.Authenticated {
		payCtx, paid := verdictstore.BRC105PaymentFromContext(r.Context())
		if !paid && !checkoutOK {
			writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "authentication or verified BRC-105 payment required", "code": "ERR_AUTH_OR_PAYMENT_REQUIRED"})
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
		in.PolicyPrincipal = nil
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
			writeJSON(w, http.StatusForbidden, map[string]string{"error": "operator authentication required to trigger L1 anchoring", "code": "ERR_OPERATOR_REQUIRED"})
			return
		}
		in.PolicyPrincipal = nil
		in.SimulatePassID = ""
		in.RequireExplicitKeyRing = true
		in.AuthenticatedCallerPubHex = auth.CallerPubHex
		in.AuthenticatedDockClient = auth.DockClientID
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
	a.recordAnswerPayment(r.Context(), in.Shard, in.PaidTxID, in.PaidSats)
	writeJSON(w, http.StatusOK, res)
}

type renderCompileRequest struct {
	Bundle            *verifycore.AuditBundle  `json:"bundle"`
	Plan              *render.PresentationPlan `json:"plan,omitempty"`
	ConsensusTimeMS   int64                    `json:"consensusTimeMs,omitempty"`
	OfflineStructural bool                     `json:"offlineStructural,omitempty"`
	AllowUnanchored   bool                     `json:"allowUnanchored,omitempty"`
}

func verifyBundleWithCheckpoint(
	ctx context.Context,
	mem *judge.Service,
	bundle *verifycore.AuditBundle,
	opts verifycore.AuditVerifyOptions,
) (*verifycore.AuditBundleVerification, error) {
	if mem != nil && bundle != nil {
		pub := strings.TrimSpace(bundle.Receipt.IssuerPub)
		if bundle.Adjudication != nil && strings.TrimSpace(bundle.Adjudication.SignerPub) != "" {
			pub = strings.TrimSpace(bundle.Adjudication.SignerPub)
		}
		if pub != "" {
			opts.KnownIssuerHeadSeq, opts.KnownIssuerLogRoots = mem.GetIssuerCheckpoint(pub)
		}
	}
	ver, err := verifycore.VerifyAuditBundle(ctx, bundle, opts)
	if err == nil && ver != nil && ver.OK && mem != nil && bundle != nil && bundle.Adjudication != nil {
		if cErr := mem.RecordObservedIssuerTransition(bundle.Adjudication); cErr != nil {
			ver.OK = false
			ver.Verdict = "red"
			ver.Reason = cErr.Error()
		}
	}
	return ver, err
}

func (a *App) verifyRenderBundleRequest(ctx context.Context, req renderCompileRequest) (int, string, string) {
	if req.Bundle == nil {
		return http.StatusBadRequest, "ERR_RENDER_BUNDLE_REQUIRED",
			"render requires a verified AuditBundle (§18); raw unverified provenAssertions are rejected"
	}
	netName := ""
	memoryMode := false
	var tracker chaintracker.ChainTracker
	if a.mem != nil && a.mem.Chain() != nil {
		netName = a.mem.Chain().Network()
		memoryMode = netName == "memory"
		tracker = a.mem.Chain().Tracker()
	}
	ver, err := verifyBundleWithCheckpoint(ctx, a.mem, req.Bundle, verifycore.AuditVerifyOptions{
		Tracker:           tracker,
		OfflineStructural: memoryMode || req.OfflineStructural,
		AllowUnanchored:   memoryMode || req.AllowUnanchored,
		ExpectedNetwork:   netName,
	})
	if err != nil || ver == nil || !ver.OK {
		reason := "AuditBundle verification failed"
		if err != nil {
			reason = err.Error()
		} else if ver != nil && ver.Reason != "" {
			reason = ver.Reason
		}
		return http.StatusForbidden, "ERR_RENDER_PROOF_INVALID", "render rejected unverified AuditBundle (§18): " + reason
	}
	if req.Bundle.PartiallyRedacted || ver.AttestationOnly || len(req.Bundle.Receipt.Derivations) == 0 {
		return http.StatusForbidden, "ERR_RENDER_DERIVATION_REQUIRED",
			"render requires an unredacted AuditBundle with a formal derivation proof (§18)"
	}
	return 0, "", ""
}

func extractVerifiedRenderAssertions(bundle *verifycore.AuditBundle, reqPlan *render.PresentationPlan) ([]protocol.CanonicalAssertion, *render.PresentationPlan) {
	step := &bundle.Receipt.Derivations[0]
	proven := append([]protocol.CanonicalAssertion(nil), bundle.ProvenAssertions...)
	plan := reqPlan
	isDenied := bundle.Adjudication != nil && bundle.Adjudication.Verdict == protocol.VerdictDenied
	shardRef := ""
	if bundle.Adjudication != nil {
		shardRef = bundle.Adjudication.Shard
	}
	if isDenied {
		plan = nil
		if lifted, ok := render.GroundAtomToAssertionWithModality(step.DerivedAtom, shardRef, "prohibition"); ok {
			proven = []protocol.CanonicalAssertion{lifted}
		}
	} else if len(proven) == 0 {
		if lifted, ok := render.GroundAtomToAssertion(step.DerivedAtom, shardRef); ok {
			proven = []protocol.CanonicalAssertion{lifted}
		}
	}
	return proven, plan
}

func (a *App) handleRenderCompile(w http.ResponseWriter, r *http.Request) {
	var req renderCompileRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	if status, code, msg := a.verifyRenderBundleRequest(r.Context(), req); code != "" {
		writeJSON(w, status, map[string]string{"error": msg, "code": code})
		return
	}
	step := &req.Bundle.Receipt.Derivations[0]
	proven, plan := extractVerifiedRenderAssertions(req.Bundle, req.Plan)
	effTimeMS := req.ConsensusTimeMS
	if effTimeMS <= 0 {
		effTimeMS = req.Bundle.ConsensusTimeMS
	}
	out := render.CompilePresentation(proven, plan, nil, effTimeMS)
	outDAG, err := render.BuildOutputDAG(step, "")
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	tsMS := time.Now().UnixMilli()
	outDAG.TimestampMS = tsMS
	out.OutputDAG = outDAG
	out.OutputDigest = render.ComputeCompiledOutputDigest(out)
	if err := a.mem.SignOutputDAG(r.Context(), out.OutputDAG, out.OutputDigest, tsMS); err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	if err := render.VerifyCompiledOutput(out, proven, nil); err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	if err := render.VerifyOutputDAG(out.OutputDAG, step, out.OutputDigest); err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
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

func decodeLawBookVerifyBody(r *http.Request) (rawJSON []byte, queryAtom, expectedPub string, err error) {
	queryAtom = strings.TrimSpace(r.URL.Query().Get("queryAtom"))
	expectedPub = strings.TrimSpace(r.URL.Query().Get("expectedIssuerPub"))
	body, rErr := io.ReadAll(r.Body)
	if rErr != nil {
		return nil, "", "", rErr
	}
	var env struct {
		LawBook           json.RawMessage `json:"lawbook,omitempty"`
		QueryAtom         string          `json:"queryAtom,omitempty"`
		ExpectedIssuerPub string          `json:"expectedIssuerPub,omitempty"`
		Manifest          json.RawMessage `json:"manifest,omitempty"`
	}
	if json.Unmarshal(body, &env) == nil && len(env.LawBook) > 0 {
		if env.QueryAtom != "" {
			queryAtom = env.QueryAtom
		}
		if env.ExpectedIssuerPub != "" {
			expectedPub = env.ExpectedIssuerPub
		}
		return env.LawBook, queryAtom, expectedPub, nil
	}
	if len(env.Manifest) > 0 {
		return body, queryAtom, expectedPub, nil
	}
	return body, queryAtom, expectedPub, nil
}

func (a *App) handleVerifyLawBookJSON(w http.ResponseWriter, r *http.Request) {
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

	rawJSON, queryAtom, expectedPub, err := decodeLawBookVerifyBody(r)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}

	if queryAtom != "" {
		res, err := verifycore.ReplayQueryAgainstLawBookJSON(rawJSON, queryAtom, expectedPub)
		if err != nil {
			writeErr(w, http.StatusUnprocessableEntity, err)
			return
		}
		writeJSON(w, http.StatusOK, res)
		return
	}
	res, err := verifycore.VerifyLawBookJSON(rawJSON, expectedPub)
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

func (a *App) handleVerdictStoreStatus(w http.ResponseWriter, _ *http.Request) {
	var cfg map[string]any
	var settlement map[string]any
	if a.verdictStore != nil {
		cfg = a.verdictStore.ConfigSnapshot()
		st := a.verdictStore.SettlementStats()
		settlement = map[string]any{
			"settledQueries":  st.SettledQueries,
			"settledSats":     st.SettledSats,
			"exceptionsCount": st.ExceptionsCount,
		}
	}
	var offerCount, tunnelOfferCount int
	if a.mem != nil {
		pols := a.mem.ListPublishedOfferPolicies()
		offerCount = len(pols)
		for _, p := range pols {
			if p.TunnelMode {
				tunnelOfferCount++
			}
		}
	}
	a.tunnelMu.Lock()
	activeHubs := make([]string, 0, len(a.offerTunnels))
	for hubURL := range a.offerTunnels {
		activeHubs = append(activeHubs, hubURL)
	}
	a.tunnelMu.Unlock()
	sort.Strings(activeHubs)
	writeJSON(w, http.StatusOK, map[string]any{
		"config":     cfg,
		"settlement": settlement,
		"tunnel": map[string]any{
			"offerCount":       offerCount,
			"tunnelOfferCount": tunnelOfferCount,
			"activeHubs":       activeHubs,
		},
	})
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
	if strings.TrimSpace(passID) == "" && strings.TrimSpace(clearanceRoot) == "" {
		writeErr(w, http.StatusBadRequest, errors.New("memberPubHex (distinct from node issuer key), passId, or clearanceRoot is required"))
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
	if strings.TrimSpace(passID) != "" {
		a.mem.MarkAccessPassesRevokedByMember(shard, "", passID)
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"shard":             shard,
		"newEpoch":          newEpoch,
		"passId":            passID,
		"clearanceRoot":     clearanceRoot,
		"revocationSmtRoot": smtRoot,
		"revoked":           true,
	})
}

func (a *App) handleRevokeBorgAndRotateEpoch(w http.ResponseWriter, r *http.Request) {
	var in struct {
		GroupID       string `json:"groupId,omitempty"`
		Shard         string `json:"shard"`
		MemberPubHex  string `json:"memberPubHex"`
		PassID        string `json:"passId,omitempty"`
		ClearanceRoot string `json:"clearanceRoot,omitempty"`
	}
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	passClearanceRoot := strings.ToLower(strings.TrimSpace(in.ClearanceRoot))
	if strings.TrimSpace(in.PassID) != "" {
		if pRec, ok := a.mem.GetAccessPass(in.Shard, in.PassID); ok && pRec != nil {
			if passClearanceRoot == "" {
				passClearanceRoot = strings.ToLower(strings.TrimSpace(pRec.ClearanceRoot))
			}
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

// writeVerifyReceiptJSONWithOpts enriches ReceiptVerification with evaluated trust report metadata.
func (a *App) writeVerifyReceiptJSONWithOpts(w http.ResponseWriter, ver *judge.ReceiptVerification, asOfBlock int64, skipLiveFreshness bool) {
	if ver == nil {
		writeJSON(w, http.StatusOK, ver)
		return
	}
	raw, err := json.Marshal(ver)
	if err != nil {
		writeJSON(w, http.StatusOK, ver)
		return
	}
	var payload map[string]any
	if err := json.Unmarshal(raw, &payload); err != nil {
		writeJSON(w, http.StatusOK, ver)
		return
	}
	if tr := a.buildReceiptTrustReport(ver, asOfBlock); tr != nil {
		payload["trustReport"] = tr
	}
	if !skipLiveFreshness && ver.OK && ver.Receipt != nil && a.freshness != nil && a.mem != nil && a.mem.DB() != nil && !isOfflineFreshnessEnv(a) {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		freshMap := make(map[string]verifycore.FreshnessVerdict)
		for _, ref := range ver.Receipt.FragmentRefs {
			f, fErr := a.mem.DB().GetFragment(ref.Shard, ref.Seq)
			if fErr != nil || f.BatchN < 0 || f.Leaf == "" {
				continue
			}
			key := fmt.Sprintf("%s#%d", ref.Shard, ref.Seq)
			if v, vErr := a.freshness.check(ctx, FreshnessCheckRequest{Shard: ref.Shard, OldBatchN: f.BatchN, OldLeafHex: f.Leaf}); vErr == nil {
				freshMap[key] = v
			}
		}
		cancel()
		if len(freshMap) > 0 {
			payload["freshness"] = freshMap
		}
	}
	writeJSON(w, http.StatusOK, payload)
}

func writeErr(w http.ResponseWriter, code int, err error) {
	msg := "request failed"
	if err != nil {
		msg = err.Error()
		if errors.Is(err, nwallet.ErrBroadcastUnknown) {
			failure := protocol.FailurePresentation{
				Code:  "UNCERTAIN_DELIVERY",
				Class: protocol.FailureUncertainDelivery,
				Retry: protocol.RetryCheckFirst,
			}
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
