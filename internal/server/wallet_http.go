package server

import (
	"errors"
	"net"
	"net/http"
	"strconv"
	"strings"

	"github.com/kryptokrates/nektar-core/sysutil"
	nwallet "github.com/kryptokrates/nektar-core/wallet"
)

func (a *App) registerWalletRoutes(mux *http.ServeMux) {
	mux.Handle("GET /v1/wallet", a.withAuth(http.HandlerFunc(a.handleWalletStatus)))
	mux.Handle("GET /v1/wallet/baskets", a.withOperatorAuth(http.HandlerFunc(a.handleWalletBaskets)))
	mux.Handle("GET /v1/wallet/utxos", a.withOperatorAuth(http.HandlerFunc(a.handleWalletUTXOs)))
	mux.Handle("GET /v1/wallet/actions", a.withOperatorAuth(http.HandlerFunc(a.handleWalletActions)))
	mux.Handle("GET /v1/wallet/ledger", a.withOperatorAuth(http.HandlerFunc(a.handleWalletLedger)))
	a.registerWalletPaymentsRoutes(mux)
	mux.Handle("POST /v1/wallet/sync", a.withOperatorAuth(http.HandlerFunc(a.handleWalletSync)))
	mux.Handle("POST /v1/wallet/import", a.withOperatorAuth(http.HandlerFunc(a.handleWalletImport)))
	mux.Handle("POST /v1/wallet/send", a.withOperatorAuth(http.HandlerFunc(a.handleWalletSend)))
	mux.Handle("POST /v1/wallet/sweep", a.withOperatorAuth(http.HandlerFunc(a.handleWalletSweep)))
	mux.Handle("POST /v1/wallet/consolidate", a.withOperatorAuth(http.HandlerFunc(a.handleWalletConsolidate)))
	mux.Handle("POST /v1/wallet/fuel", a.withOperatorAuth(http.HandlerFunc(a.handleWalletFuel)))
	mux.Handle("GET /v1/wallet/qr", a.withAuth(http.HandlerFunc(a.handleWalletQR)))
	mux.Handle("POST /v1/wallet/spendguard", a.withOperatorAuth(http.HandlerFunc(a.handleUpdateSpendGuard)))
}

func (a *App) handleWalletLedger(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	fmtLower := strings.ToLower(strings.TrimSpace(q.Get("format")))
	if fmtLower == "" {
		fmtLower = "json"
	}
	if fmtLower != "csv" && fmtLower != "json" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "format must be csv or json"})
		return
	}
	sinceUnix, _ := strconv.ParseInt(strings.TrimSpace(q.Get("since")), 10, 64)
	untilUnix, _ := strconv.ParseInt(strings.TrimSpace(q.Get("until")), 10, 64)
	fiatRate, _ := strconv.ParseFloat(strings.TrimSpace(q.Get("fiat_rate")), 64)
	limit, _ := strconv.Atoi(strings.TrimSpace(q.Get("limit")))

	entries, err := a.toolbox.ExecWalletLedger(r.Context(), nwallet.LedgerFilter{
		SinceUnix:   sinceUnix,
		UntilUnix:   untilUnix,
		Direction:   q.Get("direction"),
		FiatRateUSD: fiatRate,
		Limit:       limit,
	})
	if err != nil {
		if errors.Is(err, errEmbeddedWalletUnavailable) {
			writeJSON(w, http.StatusNotImplemented, map[string]string{"error": "wallet ledger requires embedded wallet mode"})
			return
		}
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	if fmtLower == "csv" {
		w.Header().Set("Content-Type", "text/csv; charset=utf-8")
		w.Header().Set("Content-Disposition", `attachment; filename="nektar-ledger.csv"`)
		w.WriteHeader(http.StatusOK)
		_ = nwallet.WriteLedgerCSV(w, entries)
		return
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(http.StatusOK)
	_ = nwallet.WriteLedgerJSON(w, entries)
}

func isLoopbackRequest(r *http.Request) bool {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		host = r.RemoteAddr
	}
	ip := net.ParseIP(strings.Trim(host, "[]"))
	return ip != nil && ip.IsLoopback()
}

func (a *App) handleWalletStatus(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, a.toolbox.BuildWalletSnapshot(r.Context(), false))
}

func (a *App) handleWalletUTXOs(w http.ResponseWriter, r *http.Request) {
	limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
	out, err := a.toolbox.ExecWalletUTXOs(r.Context(), r.URL.Query().Get("basket"), limit)
	if err != nil {
		if errors.Is(err, errEmbeddedWalletUnavailable) {
			writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": err.Error()})
			return
		}
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, out)
}

func (a *App) handleWalletBaskets(w http.ResponseWriter, r *http.Request) {
	out, err := a.toolbox.ExecWalletBaskets(r.Context())
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, out)
}

func (a *App) handleWalletActions(w http.ResponseWriter, r *http.Request) {
	limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
	out, err := a.toolbox.ExecWalletActions(r.Context(), limit)
	if err != nil {
		if errors.Is(err, errEmbeddedWalletUnavailable) {
			writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": err.Error()})
			return
		}
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, out)
}

func (a *App) handleWalletQR(w http.ResponseWriter, r *http.Request) {
	target := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("target")))
	addr, err := a.mem.Chain().FundAddress()
	idPub := strings.TrimSpace(a.mem.Chain().IdentityPubHex())
	var payload string
	switch target {
	case "identity", "pubkey":
		if idPub == "" {
			writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "wallet identity pubkey unavailable"})
			return
		}
		payload = idPub
	default:
		if err != nil || strings.TrimSpace(addr) == "" {
			writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "wallet funding address unavailable"})
			return
		}
		payload = "bitcoin:" + addr
		if strings.EqualFold(strings.TrimSpace(r.URL.Query().Get("mode")), "raw") {
			payload = addr
		}
	}
	svg, err := sysutil.RenderQRSVG(payload)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	if strings.EqualFold(strings.TrimSpace(r.URL.Query().Get("format")), "json") {
		writeJSON(w, http.StatusOK, map[string]any{
			"address":     addr,
			"identityPub": idPub,
			"payload":     payload,
			"svg":         svg,
		})
		return
	}
	w.Header().Set("Content-Type", "image/svg+xml; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write([]byte(svg))
}
