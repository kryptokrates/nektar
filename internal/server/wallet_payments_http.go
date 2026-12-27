package server

import (
	"encoding/json"
	"io"
	"net/http"
	"strconv"
	"strings"
)

const kvWalletLowAlertSats = "wallet_low_alert_sats_v1"

func (a *App) registerWalletPaymentsRoutes(mux *http.ServeMux) {
	mux.Handle("GET /v1/wallet/payments", a.withOperatorAuth(http.HandlerFunc(a.handleWalletPayments)))
	mux.Handle("POST /v1/wallet/low-alert", a.withOperatorAuth(http.HandlerFunc(a.handleWalletSetLowAlert)))
}

func (a *App) handleWalletPayments(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	limit, _ := strconv.Atoi(strings.TrimSpace(r.URL.Query().Get("limit")))
	out, err := a.toolbox.ExecWalletPayments(r.Context(), limit)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	writeJSON(w, http.StatusOK, out)
}

func (a *App) handleWalletSetLowAlert(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Sats uint64 `json:"sats"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 4096)).Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	out, err := a.toolbox.ExecWalletSetLowAlert(r.Context(), req.Sats)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	writeJSON(w, http.StatusOK, out)
}
