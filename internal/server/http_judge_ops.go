package server

import (
	"context"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/kryptokrates/nektar-core/core"
	"github.com/kryptokrates/nektar-core/lattice"
	nwallet "github.com/kryptokrates/nektar-core/wallet"
	"github.com/kryptokrates/nektar/internal/judge"
	"github.com/kryptokrates/nektar/internal/render"
	"github.com/kryptokrates/nektar/internal/verdictstore"
	"github.com/kryptokrates/nektar/internal/verifycore"
	"io"
	"net/http"
	"strings"
	"time"
)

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
	var in judge.AdjudicateInput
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
			writeJSON(w, http.StatusForbidden, map[string]string{
				"error": "operator authentication required to trigger L1 anchoring",
				"code":  "ERR_OPERATOR_REQUIRED",
			})
			return
		}
		in.PolicyPrincipal = nil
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
	var in judge.AdjudicateBatchInput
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
			writeJSON(w, http.StatusForbidden, map[string]string{
				"error": "operator authentication required to trigger L1 anchoring",
				"code":  "ERR_OPERATOR_REQUIRED",
			})
			return
		}
		in.PolicyPrincipal = nil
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
	var in judge.DeployAutomatonInput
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
	var in judge.StepAutomatonInput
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
