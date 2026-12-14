package server

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/kryptokrates/nektar/internal/capmanifest"
	"github.com/kryptokrates/nektar/internal/memory"
	"github.com/kryptokrates/nektar/internal/spendpolicy"
)

// withCapabilityGate enforces BRC-179 §11 BEFORE authentication or handler execution:
// if capID is not declared and effective-enabled in the build-pinned manifest, the request
// fails closed immediately with 403 ERR_CAPABILITY_DENIED before BRC-104/BRC-100 logic runs.
func (a *App) withCapabilityGate(capID string, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if a.toolbox == nil {
			writeJSON(w, http.StatusForbidden, map[string]string{
				"code":       "ERR_CAPABILITY_DENIED",
				"capability": capID,
				"error":      "capability enforcer unavailable (fail-closed)",
			})
			return
		}
		if err := a.toolbox.EnforceCapability(capID); err != nil {
			writeJSON(w, http.StatusForbidden, map[string]string{
				"code":       "ERR_CAPABILITY_DENIED",
				"capability": capID,
				"error":      err.Error(),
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

	// BRC-181 signed Spend Policy management routes for Gate 2 vaults.
	mux.Handle("GET /v1/vaults/{id}/policy", a.withCapabilityGate(capmanifest.CapVaultPolicyStatus, a.withOperatorAuth(http.HandlerFunc(a.handleVaultPolicyStatus))))
	mux.Handle("POST /v1/vaults/{id}/policy", a.withCapabilityGate(capmanifest.CapVaultPolicyAttach, a.withOperatorAuth(http.HandlerFunc(a.handleVaultPolicyAttach))))
	mux.Handle("POST /v1/vaults/{id}/freeze", a.withCapabilityGate(capmanifest.CapVaultPolicyFreeze, a.withOperatorAuth(http.HandlerFunc(a.handleVaultPolicyFreeze))))
	mux.Handle("POST /v1/vaults/{id}/unfreeze", a.withCapabilityGate(capmanifest.CapVaultPolicyUnfreeze, a.withOperatorAuth(http.HandlerFunc(a.handleVaultPolicyUnfreeze))))

	// Opt-in BRC-181 isolated autonomous agent BRC-100 createAction routes (default-off SPEND tier in judge/readonly).
	mux.Handle("POST /v1/agent-wallet/policy", a.withCapabilityGate(capmanifest.CapVaultPolicyAttach, a.withOperatorAuth(http.HandlerFunc(a.handleAgentWalletPolicyRegister))))
	mux.Handle("POST /v1/agent-wallet/create-action", a.withCapabilityGate(capmanifest.CapAgentWalletCreateAction, a.withBRC104Optional(http.HandlerFunc(a.handleAgentWalletCreateAction))))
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
	status := http.StatusBadRequest
	code := "ERR_VAULT_COSIGN_FAILED"
	switch {
	case errors.Is(err, memory.ErrCredentialRequired):
		status, code = http.StatusForbidden, "ERR_CREDENTIAL_REQUIRED"
	case errors.Is(err, memory.ErrHolderMismatch):
		status, code = http.StatusForbidden, "ERR_HOLDER_MISMATCH"
	case errors.Is(err, memory.ErrCredentialRevoked):
		status, code = http.StatusForbidden, "ERR_CREDENTIAL_REVOKED"
	case errors.Is(err, memory.ErrVaultSpendPolicyRejected):
		status, code = http.StatusForbidden, "ERR_BRC181_POLICY_REJECTED"
	case errors.Is(err, spendpolicy.ErrBroadcastUncertain):
		status, code = http.StatusBadGateway, "ERR_BROADCAST_UNCERTAIN"
	case errors.Is(err, memory.ErrVaultSpendNotProven):
		status, code = http.StatusForbidden, "ERR_SPEND_NOT_PROVEN"
	case errors.Is(err, memory.ErrVaultTxTopology):
		status, code = http.StatusBadRequest, "ERR_VAULT_TX_TOPOLOGY"
	case errors.Is(err, memory.ErrVaultExcessiveFee):
		status, code = http.StatusForbidden, "ERR_VAULT_EXCESSIVE_FEE"
	case errors.Is(err, memory.ErrVaultDustChange):
		status, code = http.StatusBadRequest, "ERR_VAULT_DUST_CHANGE"
	case errors.Is(err, memory.ErrVaultAlreadySpent):
		status, code = http.StatusConflict, "ERR_VAULT_ALREADY_SPENT"
	case errors.Is(err, memory.ErrVaultPartialSigInvalid):
		status, code = http.StatusForbidden, "ERR_VAULT_PARTIAL_SIG"
	}
	payload := map[string]any{
		"error": err.Error(),
		"code":  code,
	}
	if res != nil {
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
	writeJSON(w, http.StatusOK, rec)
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
	writeJSON(w, http.StatusOK, snap)
}

func (a *App) handleVaultPolicyUnfreeze(w http.ResponseWriter, r *http.Request) {
	id := strings.TrimSpace(r.PathValue("id"))
	snap, err := a.mem.UnfreezeVaultSpendPolicy(r.Context(), id)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	writeJSON(w, http.StatusOK, snap)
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
			writeJSON(w, http.StatusUnauthorized, map[string]string{
				"code":  "ERR_AGENT_TOKEN_INVALID",
				"error": "invalid or revoked X-Agent-Token",
			})
			return
		}
		resolvedOrigin = b.AgentID
		resolvedAccountID = b.AccountID
		hasBoundAccount = true
	} else if who := brc104CallerFrom(r.Context()); who != nil && who.Hex != "" {
		resolvedOrigin = strings.ToLower(who.Hex)
	} else {
		writeJSON(w, http.StatusUnauthorized, map[string]string{
			"code":  "ERR_AUTH_REQUIRED",
			"error": "autonomous createAction requires BRC-104 mutual auth or valid X-Agent-Token",
		})
		return
	}

	var in memory.AutonomousActionInput
	if err := json.NewDecoder(io.LimitReader(r.Body, 2<<20)).Decode(&in); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{
			"code":  "ERR_MALFORMED_REQUEST",
			"error": err.Error(),
		})
		return
	}
	in.OriginToken = resolvedOrigin
	if hasBoundAccount {
		in.AccountID = resolvedAccountID
	}
	res, err := a.mem.ExecuteAutonomousPolicyAction(r.Context(), in)
	if err != nil {
		status := http.StatusForbidden
		code := "ERR_BRC181_POLICY_REJECTED"
		if errors.Is(err, spendpolicy.ErrBroadcastUncertain) {
			status, code = http.StatusBadGateway, "ERR_BROADCAST_UNCERTAIN"
		}
		payload := map[string]any{"code": code, "error": err.Error()}
		if res != nil {
			payload["verdict"] = res.Verdict
			payload["reason"] = res.Reason
			payload["spentTotal"] = res.SpentTotal
		}
		writeJSON(w, status, payload)
		return
	}
	writeJSON(w, http.StatusOK, res)
}
