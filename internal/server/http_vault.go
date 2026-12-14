package server

import (
	"encoding/json"
	"errors"
	"net/http"
	"strings"

	"github.com/kryptokrates/nektar/internal/memory"
)

func (a *App) registerSpendVaultRoutes(mux *http.ServeMux) {
	mux.Handle("POST /v1/vaults", a.withOperatorAuth(http.HandlerFunc(a.handleVaultCreate)))
	mux.Handle("GET /v1/vaults", a.withOperatorAuth(http.HandlerFunc(a.handleVaultList)))
	mux.Handle("GET /v1/vaults/{id}", a.withCapabilityAuth(http.HandlerFunc(a.handleVaultGet)))
	mux.Handle("POST /v1/vaults/{id}/propose", a.withCapabilityAuth(http.HandlerFunc(a.handleVaultPropose)))
	mux.Handle("POST /v1/vaults/{id}/cosign", a.withCapabilityAuth(http.HandlerFunc(a.handleVaultCosign)))
	mux.Handle("POST /v1/vaults/{id}/retry-automaton", a.withOperatorAuth(http.HandlerFunc(a.handleVaultRetryAutomaton)))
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
	if res != nil && res.Adjudication != nil {
		payload["verdict"] = res.Adjudication.Verdict
		payload["adjudication"] = res.Adjudication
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
