package server

import (
	"context"
	"encoding/json"
	"io"
	"log"
	"net/http"
	"strconv"
	"strings"

	"github.com/kryptokrates/nektar-core/store"
)

const kvWalletLowAlertSats = "wallet_low_alert_sats_v1"

// SellingSpaceItem joins one published paid offer with real settled earnings from `payments`.
type SellingSpaceItem struct {
	OfferID   string `json:"offerId"`
	Space     string `json:"space"`
	PriceSats uint64 `json:"priceSats"`
	Answers   int    `json:"answers"`
	Sats      uint64 `json:"sats"`
	Active    bool   `json:"active"`
	HubURL    string `json:"hubUrl,omitempty"`
}

func (a *App) registerWalletPaymentsRoutes(mux *http.ServeMux) {
	mux.Handle("GET /v1/wallet/payments", a.withOperatorAuth(http.HandlerFunc(a.handleWalletPayments)))
	mux.Handle("POST /v1/wallet/low-alert", a.withOperatorAuth(http.HandlerFunc(a.handleWalletSetLowAlert)))
}

func (a *App) recordAnswerPayment(ctx context.Context, shard, txID string, sats uint64) {
	if sats == 0 || strings.TrimSpace(txID) == "" || a == nil || a.mem == nil || a.mem.DB() == nil {
		return
	}
	offerID := ""
	if pol, ok := a.lookupPublishedOfferPolicy(ctx, shard); ok && pol != nil {
		offerID = pol.OfferID
	}
	if err := a.mem.DB().RecordPayment(store.PaymentRecord{ //nolint:contextcheck // store.DB has no ctx
		Direction: store.PaymentDirIn,
		Sats:      sats,
		Space:     strings.TrimSpace(shard),
		OfferID:   offerID,
		TxID:      strings.TrimSpace(txID),
		Kind:      store.PaymentKindAnswer,
	}); err != nil {
		log.Printf("wallet payments: record incoming payment %s failed: %v", strings.TrimSpace(txID), err)
	}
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
