package server

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"strconv"
	"strings"

	"github.com/kryptokrates/nektar-core/store"
	"github.com/kryptokrates/nektar/internal/judge"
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

func (a *App) readLowAlertSats() uint64 {
	if a == nil || a.mem == nil || a.mem.DB() == nil {
		return 0
	}
	raw, ok, err := a.mem.DB().GetKV(kvWalletLowAlertSats)
	if err != nil || !ok {
		return 0
	}
	v, pErr := strconv.ParseUint(strings.TrimSpace(raw), 10, 64)
	if pErr != nil {
		return 0
	}
	return v
}

func (a *App) recordAnswerPayment(ctx context.Context, shard, txID string, sats uint64) {
	if sats == 0 || strings.TrimSpace(txID) == "" || a == nil || a.mem == nil || a.mem.DB() == nil {
		return
	}
	offerID := ""
	if pol, ok := a.lookupPublishedOfferPolicy(ctx, shard); ok && pol != nil {
		offerID = pol.OfferID
	}
	if err := a.mem.DB().RecordPayment(store.PaymentRecord{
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
	if a == nil || a.mem == nil || a.mem.DB() == nil {
		writeErr(w, http.StatusServiceUnavailable, fmt.Errorf("store unavailable"))
		return
	}
	limit, _ := strconv.Atoi(strings.TrimSpace(r.URL.Query().Get("limit")))
	if limit <= 0 {
		limit = 50
	}
	sum, err := a.mem.DB().SummarizePayments(0)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	list, err := a.mem.DB().ListPayments(limit)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}

	earnedBySpace := make(map[string]store.SpaceEarnings, len(sum.BySpace))
	for _, se := range sum.BySpace {
		earnedBySpace[se.Space] = se
	}
	selling := make([]SellingSpaceItem, 0)
	for _, pol := range a.mem.ListPublishedOfferPolicies() {
		se := earnedBySpace[pol.Shard]
		selling = append(selling, SellingSpaceItem{
			OfferID:   pol.OfferID,
			Space:     pol.Shard,
			PriceSats: pol.VerdictPriceSats,
			Answers:   se.Answers,
			Sats:      se.Sats,
			Active:    true,
			HubURL:    pol.HubURL,
		})
	}
	var mounts []judge.TrustedOfferMount
	hasPaidMounts := false
	if a.mem.OfferStore() != nil {
		mounts = a.mem.OfferStore().ListMounts()
		hasPaidMounts = a.mem.OfferStore().HasActivePaidMounts()
	}
	bal, _ := a.mem.Chain().Balance(r.Context())
	lowAlert := a.readLowAlertSats()
	activeWallet := bal.SpendableSats > 0 || bal.TotalSats > 0 || sum.CountIn > 0 || sum.CountOut > 0 || len(selling) > 0 || hasPaidMounts || lowAlert > 0

	writeJSON(w, http.StatusOK, map[string]any{
		"ok":            true,
		"summary":       sum,
		"payments":      list,
		"selling":       selling,
		"mounts":        mounts,
		"hasPaidMounts": hasPaidMounts,
		"lowAlertSats":  lowAlert,
		"activeWallet":  activeWallet,
	})
}

func (a *App) handleWalletSetLowAlert(w http.ResponseWriter, r *http.Request) {
	if a == nil || a.mem == nil || a.mem.DB() == nil {
		writeErr(w, http.StatusServiceUnavailable, fmt.Errorf("store unavailable"))
		return
	}
	var req struct {
		Sats uint64 `json:"sats"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 4096)).Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	if err := a.mem.DB().SetKV(kvWalletLowAlertSats, strconv.FormatUint(req.Sats, 10)); err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "lowAlertSats": req.Sats})
}
