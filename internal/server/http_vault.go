package server

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/kryptokrates/nektar/internal/capmanifest"
	"github.com/kryptokrates/nektar-core/core"
	nwallet "github.com/kryptokrates/nektar-core/wallet"
	"github.com/kryptokrates/nektar/internal/memory"
	"github.com/kryptokrates/nektar/internal/spendpolicy"
)

// withCapabilityGate enforces BRC-179 §11 BEFORE authentication or handler execution:
// if capID is not declared and effective-enabled in the build-pinned manifest, the request
// fails closed immediately with 403 ERR_CAPABILITY_DENIED + BRC-326 `policy-blocked` failure
// before BRC-104/BRC-100 logic runs.
func (a *App) withCapabilityGate(capID string, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if a.toolbox == nil {
			fail := core.NewPolicyBlockedFailure(
				"ERR_CAPABILITY_DENIED",
				"brc179-manifest",
				"Blocked by Capability Manifest",
				"This node's capability enforcer is unavailable (fail-closed). No human approval prompt was shown.",
			)
			writeJSON(w, http.StatusForbidden, map[string]any{
				"code":       "ERR_CAPABILITY_DENIED",
				"capability": capID,
				"error":      "capability enforcer unavailable (fail-closed)",
				"failure":    fail,
			})
			return
		}
		if err := a.toolbox.EnforceCapability(capID); err != nil {
			fail := core.NewPolicyBlockedFailure(
				"ERR_CAPABILITY_DENIED",
				"brc179-manifest",
				"Blocked by Capability Manifest",
				"This action is turned off in this node's pinned exposure profile. You were not asked to approve it.",
			)
			writeJSON(w, http.StatusForbidden, map[string]any{
				"code":       "ERR_CAPABILITY_DENIED",
				"capability": capID,
				"error":      err.Error(),
				"failure":    fail,
			})
			return
		}
		next.ServeHTTP(w, r)
	})
}

func (a *App) registerSpendVaultRoutes(mux *http.ServeMux) {
	mux.Handle("POST /v1/vaults", a.withCapabilityGate(capmanifest.CapVaultCreate, a.withOperatorAuth(http.HandlerFunc(a.handleVaultCreate))))
	mux.Handle("GET /v1/vaults", a.withCapabilityGate(capmanifest.CapVaultList, a.withOperatorAuth(http.HandlerFunc(a.handleVaultList))))
	mux.Handle("GET /v1/vaults/{id}", a.withCapabilityGate(capmanifest.CapVaultGet, a.withCapabilityAuth(http.HandlerFunc(a.handleVaultGet))))
	mux.Handle("POST /v1/vaults/{id}/propose", a.withCapabilityGate(capmanifest.CapVaultPropose, a.withCapabilityAuth(http.HandlerFunc(a.handleVaultPropose))))
	mux.Handle("POST /v1/vaults/{id}/cosign", a.withCapabilityGate(capmanifest.CapVaultCosign, a.withCapabilityAuth(http.HandlerFunc(a.handleVaultCosign))))
	mux.Handle("POST /v1/vaults/{id}/retry-automaton", a.withCapabilityGate(capmanifest.CapVaultRetryAutomaton, a.withOperatorAuth(http.HandlerFunc(a.handleVaultRetryAutomaton))))

	// BRC-181 signed Spend Policy management, safe reconciliation & attended escalation routes.
	mux.Handle("GET /v1/vaults/{id}/policy", a.withCapabilityGate(capmanifest.CapVaultPolicyStatus, a.withOperatorAuth(http.HandlerFunc(a.handleVaultPolicyStatus))))
	mux.Handle("POST /v1/vaults/{id}/policy", a.withCapabilityGate(capmanifest.CapVaultPolicyAttach, a.withOperatorAuth(http.HandlerFunc(a.handleVaultPolicyAttach))))
	mux.Handle("POST /v1/vaults/{id}/policy/sign-attach", a.withCapabilityGate(capmanifest.CapVaultPolicySignAttach, a.withOperatorAuth(http.HandlerFunc(a.handleVaultPolicySignAttach))))
	mux.Handle("POST /v1/vaults/{id}/freeze", a.withCapabilityGate(capmanifest.CapVaultPolicyFreeze, a.withOperatorAuth(http.HandlerFunc(a.handleVaultPolicyFreeze))))
	mux.Handle("POST /v1/vaults/{id}/unfreeze", a.withCapabilityGate(capmanifest.CapVaultPolicyUnfreeze, a.withOperatorAuth(http.HandlerFunc(a.handleVaultPolicyUnfreeze))))
	mux.Handle("POST /v1/vaults/{id}/reconcile/{seq}", a.withCapabilityGate(capmanifest.CapVaultReconcile, a.withOperatorAuth(http.HandlerFunc(a.handleVaultReconcile))))
	mux.Handle("GET /v1/escalations", a.withCapabilityGate(capmanifest.CapEscalationList, a.withOperatorAuth(http.HandlerFunc(a.handleEscalationsList))))
	mux.Handle("POST /v1/escalations/{id}/decide", a.withCapabilityGate(capmanifest.CapEscalationDecide, a.withOperatorAuth(http.HandlerFunc(a.handleEscalationDecide))))

	// Opt-in BRC-181 isolated autonomous agent BRC-100 createAction routes (default-off SPEND tier in judge/readonly).
	mux.Handle("POST /v1/agent-wallet/policy", a.withCapabilityGate(capmanifest.CapVaultPolicyAttach, a.withOperatorAuth(http.HandlerFunc(a.handleAgentWalletPolicyRegister))))
	mux.Handle("POST /v1/agent-wallet/create-action", a.withCapabilityGate(capmanifest.CapAgentWalletCreateAction, a.withBRC104Optional(http.HandlerFunc(a.handleAgentWalletCreateAction))))

	// Glass Wall Just-in-Time Door Gate & Anti-Replay Floor routes.
	a.registerDoorGateRoutes(mux)
}

func (a *App) handleVaultCreate(w http.ResponseWriter, r *http.Request) {
	var in memory.CreateSpendVaultInput
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	rec, err := a.mem.CreateSpendVault(r.Context(), in)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	a.BroadcastDashboardEvent("vault_updated")
	writeJSON(w, http.StatusOK, rec)
}

func (a *App) handleVaultList(w http.ResponseWriter, r *http.Request) {
	shard := strings.TrimSpace(r.URL.Query().Get("shard"))
	items, err := a.mem.ListSpendVaults(shard)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"count": len(items), "vaults": items})
}

func (a *App) handleVaultGet(w http.ResponseWriter, r *http.Request) {
	id := strings.TrimSpace(r.PathValue("id"))
	rec, err := a.mem.GetSpendVault(id)
	if err != nil {
		writeErr(w, http.StatusNotFound, err)
		return
	}
	if auth, has := CallerAuthFromContext(r.Context()); has && !auth.IsOperator && !strings.EqualFold(auth.CallerPubHex, rec.AgentPubHex) {
		writeJSON(w, http.StatusForbidden, map[string]string{
			"error": "caller identity does not match vault agentPubHex",
			"code":  "ERR_HOLDER_MISMATCH",
		})
		return
	}
	writeJSON(w, http.StatusOK, rec)
}

func (a *App) handleVaultPropose(w http.ResponseWriter, r *http.Request) {
	id := strings.TrimSpace(r.PathValue("id"))
	var req struct {
		DestAddress string `json:"destAddress"`
		AmountSats  uint64 `json:"amountSats"`
		FeeSats     uint64 `json:"feeSats,omitempty"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	rec, err := a.mem.GetSpendVault(id)
	if err != nil {
		writeErr(w, http.StatusNotFound, err)
		return
	}
	if auth, has := CallerAuthFromContext(r.Context()); has && !auth.IsOperator && !strings.EqualFold(auth.CallerPubHex, rec.AgentPubHex) {
		writeJSON(w, http.StatusForbidden, map[string]string{
			"error": "caller identity does not match vault agentPubHex",
			"code":  "ERR_HOLDER_MISMATCH",
		})
		return
	}
	prop, err := a.mem.PrepareVaultSpendProposal(id, req.DestAddress, req.AmountSats, req.FeeSats)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	writeJSON(w, http.StatusOK, prop)
}

func writeVaultCosignErr(w http.ResponseWriter, res *memory.CosignVaultSpendResult, err error) {
	if errors.Is(err, memory.ErrVaultSpendEscalated) {
		payload := map[string]any{
			"status":        "ESCALATED_PENDING_APPROVAL",
			"code":          "ERR_BRC181_ESCALATED",
			"policyVerdict": string(spendpolicy.VerdictEscalate),
			"error":         err.Error(),
		}
		if res != nil {
			payload["vaultId"] = res.VaultID
			payload["destAddress"] = res.DestAddress
			payload["externalSpendSats"] = res.ExternalSpendSats
			payload["feeSats"] = res.FeeSats
			payload["policyReason"] = res.PolicyReason
			payload["escalationId"] = res.EscalationID
			payload["escalationKind"] = res.EscalationKind
			payload["expiresAt"] = res.EscalationExpiresAt
		}
		writeJSON(w, http.StatusAccepted, payload)
		return
	}

	status := http.StatusBadRequest
	code := "ERR_VAULT_COSIGN_FAILED"
	var failure core.FailurePresentation
	switch {
	case errors.Is(err, memory.ErrCredentialRequired):
		status, code = http.StatusForbidden, "ERR_CREDENTIAL_REQUIRED"
		failure = core.NewInvalidRequestFailure(code, "Agent Credential Required", "This agent must present a valid scoped Access Pass credential.")
	case errors.Is(err, memory.ErrHolderMismatch):
		status, code = http.StatusForbidden, "ERR_HOLDER_MISMATCH"
		failure = core.NewInvalidRequestFailure(code, "Agent Identity Mismatch", "The caller's cryptographic identity does not match this vault's assigned agent.")
	case errors.Is(err, memory.ErrCredentialRevoked):
		status, code = http.StatusForbidden, "ERR_CREDENTIAL_REVOKED"
		failure = core.NewPolicyBlockedFailure(code, "clka-revocation", "Blocked — Access Pass Revoked", "This agent's Access Pass was revoked. Stopped automatically without prompting.")
	case errors.Is(err, memory.ErrVaultSpendPolicyRejected):
		status, code = http.StatusForbidden, "ERR_BRC181_POLICY_REJECTED"
		failure = core.NewPolicyBlockedFailure(
			code,
			"brc181-spend-policy",
			"Blocked by Spend Policy",
			"Stopped automatically by this vault's signed spend policy — no human approval prompt was shown.",
		)
	case errors.Is(err, spendpolicy.ErrBroadcastUncertain):
		status, code = http.StatusBadGateway, "ERR_BROADCAST_UNCERTAIN"
		var (
			txid    string
			vid     string
			balPtr  *uint64
			resSeq  uint64
		)
		if res != nil {
			txid = res.TxID
			vid = res.VaultID
			bal := res.RemainingSats
			balPtr = &bal
			resSeq = res.ReservationSeq
		}
		failure = core.NewUncertainDeliveryFailure(txid, vid, balPtr, resSeq)
	case errors.Is(err, memory.ErrVaultSpendNotProven):
		status, code = http.StatusForbidden, "ERR_SPEND_NOT_PROVEN"
		failure = core.NewPolicyBlockedFailure(
			code,
			"mangle-rulebook",
			"Blocked by Rulebook",
			"The Robot Judge could not derive a valid approval proof for this spend. Stopped automatically without signing.",
		)
	case errors.Is(err, memory.ErrVaultTxTopology):
		status, code = http.StatusBadRequest, "ERR_VAULT_TX_TOPOLOGY"
		failure = core.NewInvalidRequestFailure(code, "Invalid Spend Transaction", "The proposed vault transaction structure did not match single-destination 2-of-2 vault rules.")
	case errors.Is(err, memory.ErrVaultExcessiveFee):
		status, code = http.StatusForbidden, "ERR_VAULT_EXCESSIVE_FEE"
		failure = core.NewPolicyBlockedFailure(code, "vault-fee-cap", "Blocked by Fee Limit", "The transaction's implied miner fee exceeded this vault's maximum fee cap.")
	case errors.Is(err, memory.ErrVaultDustChange):
		status, code = http.StatusBadRequest, "ERR_VAULT_DUST_CHANGE"
		failure = core.NewInvalidRequestFailure(code, "Change Below Dust Floor", "The remaining vault change is below 546 sats. Adjust the amount or sweep the full balance.")
	case errors.Is(err, memory.ErrVaultAlreadySpent):
		status, code = http.StatusConflict, "ERR_VAULT_ALREADY_SPENT"
		bal := uint64(0)
		vid := ""
		if res != nil {
			vid = res.VaultID
		}
		failure = core.NewInsufficientFundsFailure(code, vid, &bal, "This vault's active UTXO is already spent or has zero remaining balance.")
	case errors.Is(err, memory.ErrVaultPartialSigInvalid):
		status, code = http.StatusForbidden, "ERR_VAULT_PARTIAL_SIG"
		failure = core.NewInvalidRequestFailure(code, "Invalid Agent Signature", "The agent's partial signature did not verify against this vault UTXO.")
	case nwallet.IsWalletUserDeclinedError(err):
		status, code = http.StatusForbidden, "ERR_WALLET_USER_DECLINED"
		failure = core.NewWalletDeclinedFailure("")
	case errors.Is(err, nwallet.ErrBroadcastUnknown):
		status, code = http.StatusBadGateway, "ERR_BROADCAST_UNCERTAIN"
		failure = core.NewDesktopUncertainDeliveryFailure("")
	default:
		failure = core.NewInvalidRequestFailure(code, "Vault Spend Rejected", "The spend proposal could not be verified.")
	}
	if res != nil && failure.VaultID == "" {
		failure.VaultID = res.VaultID
	}
	payload := map[string]any{
		"error":   err.Error(),
		"code":    code,
		"failure": failure,
	}
	if res != nil {
		if res.TxID != "" {
			payload["txid"] = res.TxID
		}
		if res.ReservationSeq > 0 {
			payload["reservationSeq"] = res.ReservationSeq
		}
		if res.VaultID != "" {
			payload["vaultId"] = res.VaultID
			payload["vaultBalanceSats"] = res.RemainingSats
		}
		if res.PolicyVerdict != "" {
			payload["policyVerdict"] = res.PolicyVerdict
			payload["policyReason"] = res.PolicyReason
		}
		if res.Adjudication != nil {
			payload["verdict"] = res.Adjudication.Verdict
			payload["adjudication"] = res.Adjudication
		}
	}
	writeJSON(w, status, payload)
}

func (a *App) handleVaultCosign(w http.ResponseWriter, r *http.Request) {
	id := strings.TrimSpace(r.PathValue("id"))
	var in memory.CosignVaultSpendInput
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	if id != "" {
		in.VaultID = id
	}
	if auth, hasAuth := CallerAuthFromContext(r.Context()); hasAuth && !auth.IsOperator {
		in.RequireExplicitKeyRing = true
		in.AuthenticatedCallerPubHex = auth.CallerPubHex
	}
	res, err := a.mem.CosignVaultSpend(r.Context(), in)
	if err != nil {
		writeVaultCosignErr(w, res, err)
		return
	}
	writeJSON(w, http.StatusOK, res)
}

func (a *App) handleVaultRetryAutomaton(w http.ResponseWriter, r *http.Request) {
	id := strings.TrimSpace(r.PathValue("id"))
	rec, txids, err := a.mem.RetryPendingVaultAutomatonSteps(r.Context(), id)
	if err != nil {
		writeJSON(w, http.StatusBadGateway, map[string]any{
			"error":     err.Error(),
			"code":      "ERR_AUTOMATON_RETRY_FAILED",
			"stepTxids": txids,
			"vault":     rec,
		})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":        true,
		"stepTxids": txids,
		"vault":     rec,
	})
}

func (a *App) handleVaultPolicyStatus(w http.ResponseWriter, r *http.Request) {
	id := strings.TrimSpace(r.PathValue("id"))
	snap, err := a.mem.GetVaultSpendPolicyStatus(r.Context(), id, 5*time.Minute)
	if err != nil {
		writeErr(w, http.StatusNotFound, err)
		return
	}
	writeJSON(w, http.StatusOK, snap)
}

func (a *App) handleVaultPolicyAttach(w http.ResponseWriter, r *http.Request) {
	id := strings.TrimSpace(r.PathValue("id"))
	raw, err := io.ReadAll(io.LimitReader(r.Body, 512*1024))
	if err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	env, err := spendpolicy.ParseSignedEnvelopeJSON(raw)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	rec, err := a.mem.AttachVaultSpendPolicy(r.Context(), id, env)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	a.BroadcastDashboardEvent("vault_updated")
	writeJSON(w, http.StatusOK, rec)
}

func (a *App) handleVaultPolicySignAttach(w http.ResponseWriter, r *http.Request) {
	id := strings.TrimSpace(r.PathValue("id"))
	var in memory.SignVaultPolicyInput
	if err := json.NewDecoder(io.LimitReader(r.Body, 512*1024)).Decode(&in); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{
			"code":    "ERR_MALFORMED_REQUEST",
			"error":   err.Error(),
			"failure": core.NewInvalidRequestFailure("ERR_MALFORMED_REQUEST", "Invalid Policy Settings", "Check the spend limits and destination addresses and try again."),
		})
		return
	}
	res, err := a.mem.SignAndAttachVaultPolicy(r.Context(), id, in)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{
			"code":    "ERR_POLICY_SIGN_FAILED",
			"error":   err.Error(),
			"failure": core.NewInvalidRequestFailure("ERR_POLICY_SIGN_FAILED", "Could Not Sign Spend Policy", err.Error()),
		})
		return
	}
	if !in.DryRun {
		a.BroadcastDashboardEvent("vault_updated")
	}
	writeJSON(w, http.StatusOK, res)
}

func (a *App) handleVaultPolicyFreeze(w http.ResponseWriter, r *http.Request) {
	id := strings.TrimSpace(r.PathValue("id"))
	var req struct {
		Reason string `json:"reason"`
	}
	_ = json.NewDecoder(io.LimitReader(r.Body, 4096)).Decode(&req)
	snap, err := a.mem.FreezeVaultSpendPolicy(r.Context(), id, req.Reason)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	a.BroadcastDashboardEvent("vault_updated")
	writeJSON(w, http.StatusOK, snap)
}

func (a *App) handleVaultPolicyUnfreeze(w http.ResponseWriter, r *http.Request) {
	id := strings.TrimSpace(r.PathValue("id"))
	snap, err := a.mem.UnfreezeVaultSpendPolicy(r.Context(), id)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	a.BroadcastDashboardEvent("vault_updated")
	writeJSON(w, http.StatusOK, snap)
}

func (a *App) handleVaultReconcile(w http.ResponseWriter, r *http.Request) {
	id := strings.TrimSpace(r.PathValue("id"))
	seqStr := strings.TrimSpace(r.PathValue("seq"))
	seq, err := strconv.ParseUint(seqStr, 10, 64)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{
			"code":    "ERR_MALFORMED_REQUEST",
			"error":   "invalid reservation sequence number",
			"failure": core.NewInvalidRequestFailure("ERR_MALFORMED_REQUEST", "Invalid Reservation Sequence", "Provide a valid numeric reservation sequence ID."),
		})
		return
	}
	var req struct {
		ManualConfirm *bool `json:"manualConfirm,omitempty"`
	}
	_ = json.NewDecoder(io.LimitReader(r.Body, 4096)).Decode(&req)
	res, err := a.mem.ReconcileVaultReservation(r.Context(), id, seq, req.ManualConfirm)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	a.BroadcastDashboardEvent("vault_reconciled")
	writeJSON(w, http.StatusOK, res)
}

func (a *App) handleEscalationsList(w http.ResponseWriter, r *http.Request) {
	status := strings.TrimSpace(r.URL.Query().Get("status"))
	vaultID := strings.TrimSpace(r.URL.Query().Get("vaultId"))
	limit := 50
	if raw := strings.TrimSpace(r.URL.Query().Get("limit")); raw != "" {
		if n, err := strconv.Atoi(raw); err == nil && n > 0 {
			limit = n
		}
	}
	items, err := a.mem.ListBRC181Escalations(status, vaultID, limit)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"count":       len(items),
		"escalations": items,
	})
}

func (a *App) handleEscalationDecide(w http.ResponseWriter, r *http.Request) {
	id := strings.TrimSpace(r.PathValue("id"))
	var req struct {
		Approve bool   `json:"approve"`
		Note    string `json:"note,omitempty"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 8192)).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{
			"code":    "ERR_MALFORMED_REQUEST",
			"error":   err.Error(),
			"failure": core.NewInvalidRequestFailure("ERR_MALFORMED_REQUEST", "Invalid Approval Payload", "Expected JSON with boolean approve field."),
		})
		return
	}
	res, err := a.mem.DecideBRC181Escalation(r.Context(), id, req.Approve, req.Note)
	if err != nil {
		if errors.Is(err, memory.ErrEscalationNotPending) {
			writeJSON(w, http.StatusConflict, map[string]any{
				"code":    "ERR_ESCALATION_NOT_PENDING",
				"error":   err.Error(),
				"failure": core.NewInvalidRequestFailure("ERR_ESCALATION_NOT_PENDING", "Approval Already Handled or Expired", "This escalated spend request was already decided or expired."),
			})
			return
		}
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	a.BroadcastDashboardEvent("brc181_escalation_decided")
	writeJSON(w, http.StatusOK, res)
}

func (a *App) handleAgentWalletPolicyRegister(w http.ResponseWriter, r *http.Request) {
	raw, err := io.ReadAll(io.LimitReader(r.Body, 512*1024))
	if err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	var req struct {
		Envelope        json.RawMessage `json:"envelope"`
		MintBearerToken bool            `json:"mintBearerToken"`
	}
	var env *spendpolicy.SignedPolicyEnvelope
	if json.Unmarshal(raw, &req) == nil && len(req.Envelope) > 0 {
		env, err = spendpolicy.ParseSignedEnvelopeJSON(req.Envelope)
	} else {
		env, err = spendpolicy.ParseSignedEnvelopeJSON(raw)
	}
	if err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	snap, tok, err := a.mem.RegisterAutonomousAgentPolicy(r.Context(), env, req.MintBearerToken)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	resp := map[string]any{"ok": true, "allowance": snap}
	if tok != "" {
		resp["agentToken"] = tok
	}
	writeJSON(w, http.StatusOK, resp)
}

func (a *App) handleAgentWalletCreateAction(w http.ResponseWriter, r *http.Request) {
	// Resolve caller via opt-in BRC-181 §4 constant-time X-Agent-Token OR BRC-104 holder-of-key auth.
	var (
		resolvedOrigin    string
		resolvedAccountID int64
		hasBoundAccount   bool
	)
	if rawTok := r.Header.Get("X-Agent-Token"); rawTok != "" {
		b, ok := a.mem.BRC181TokenRegistry().Resolve(rawTok)
		if !ok {
			// BRC-181 §5.5: malformed or unknown X-Agent-Token MUST be rejected, never silently ignored!
			writeJSON(w, http.StatusUnauthorized, map[string]any{
				"code":    "ERR_AGENT_TOKEN_INVALID",
				"error":   "invalid or revoked X-Agent-Token",
				"failure": core.NewLockedFailure("ERR_AGENT_TOKEN_INVALID", "This agent session token is invalid or revoked."),
			})
			return
		}
		resolvedOrigin = b.AgentID
		resolvedAccountID = b.AccountID
		hasBoundAccount = true
	} else if who := brc104CallerFrom(r.Context()); who != nil && who.Hex != "" {
		resolvedOrigin = strings.ToLower(who.Hex)
	} else {
		writeJSON(w, http.StatusUnauthorized, map[string]any{
			"code":    "ERR_AUTH_REQUIRED",
			"error":   "autonomous createAction requires BRC-104 mutual auth or valid X-Agent-Token",
			"failure": core.NewLockedFailure("ERR_AUTH_REQUIRED", "Autonomous spend actions require BRC-104 mutual auth or a valid X-Agent-Token."),
		})
		return
	}

	var in memory.AutonomousActionInput
	if err := json.NewDecoder(io.LimitReader(r.Body, 2<<20)).Decode(&in); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{
			"code":    "ERR_MALFORMED_REQUEST",
			"error":   err.Error(),
			"failure": core.NewInvalidRequestFailure("ERR_MALFORMED_REQUEST", "Malformed Spend Request", "Could not decode autonomous createAction payload."),
		})
		return
	}
	in.OriginToken = resolvedOrigin
	if hasBoundAccount {
		in.AccountID = resolvedAccountID
	}
	res, err := a.mem.ExecuteAutonomousPolicyAction(r.Context(), in)
	if err != nil {
		if errors.Is(err, memory.ErrVaultSpendEscalated) {
			payload := map[string]any{
				"status": "ESCALATED_PENDING_APPROVAL",
				"code":   "ERR_BRC181_ESCALATED",
				"error":  err.Error(),
			}
			if res != nil {
				payload["verdict"] = res.Verdict
				payload["reason"] = res.Reason
				payload["escalationId"] = res.EscalationID
				payload["escalationKind"] = res.EscalationKind
				payload["expiresAt"] = res.EscalationExpiresAt
			}
			writeJSON(w, http.StatusAccepted, payload)
			return
		}
		status := http.StatusForbidden
		code := "ERR_BRC181_POLICY_REJECTED"
		failure := core.NewPolicyBlockedFailure(
			code,
			"brc181-spend-policy",
			"Blocked by Spend Policy",
			"Stopped automatically by this agent's signed BRC-181 spend policy — no human approval prompt was shown.",
		)
		if errors.Is(err, spendpolicy.ErrBroadcastUncertain) {
			status, code = http.StatusBadGateway, "ERR_BROADCAST_UNCERTAIN"
			txid := ""
			var resSeq uint64
			if res != nil {
				txid = res.TxID
				resSeq = res.ReservationSeq
			}
			failure = core.NewUncertainDeliveryFailure(txid, "", nil, resSeq)
		}
		payload := map[string]any{"code": code, "error": err.Error(), "failure": failure}
		if res != nil {
			if res.TxID != "" {
				payload["txid"] = res.TxID
			}
			if res.ReservationSeq > 0 {
				payload["reservationSeq"] = res.ReservationSeq
			}
			payload["verdict"] = res.Verdict
			payload["reason"] = res.Reason
			payload["spentTotal"] = res.SpentTotal
		}
		writeJSON(w, status, payload)
		return
	}
	writeJSON(w, http.StatusOK, res)
}
