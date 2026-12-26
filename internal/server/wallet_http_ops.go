package server

import (
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"strings"

	nwallet "github.com/kryptokrates/nektar-core/wallet"
)

func (a *App) handleWalletSync(w http.ResponseWriter, r *http.Request) {
	out, err := a.toolbox.ExecWalletSync(r.Context())
	if err != nil {
		if out != nil {
			writeJSON(w, http.StatusBadGateway, out)
			return
		}
		writeJSON(w, http.StatusBadGateway, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, out)
}

func (a *App) handleWalletImport(w http.ResponseWriter, r *http.Request) {
	var in WalletImportInput
	if err := json.NewDecoder(io.LimitReader(r.Body, 8<<20)).Decode(&in); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	out, err := a.toolbox.ExecWalletImport(r.Context(), in)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, out)
}

func (a *App) handleWalletSend(w http.ResponseWriter, r *http.Request) {
	var in WalletSendInput
	if err := json.NewDecoder(io.LimitReader(r.Body, 16384)).Decode(&in); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	out, err := a.toolbox.ExecWalletSend(r.Context(), in)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, out)
}

func (a *App) handleWalletSweep(w http.ResponseWriter, r *http.Request) {
	var in WalletSweepInput
	if err := json.NewDecoder(io.LimitReader(r.Body, 16384)).Decode(&in); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	res, err := a.toolbox.ExecWalletSweep(r.Context(), in)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, res)
}

func (a *App) handleWalletConsolidate(w http.ResponseWriter, r *http.Request) {
	var in nwallet.ConsolidateArgs
	_ = json.NewDecoder(io.LimitReader(r.Body, 8192)).Decode(&in)
	res, err := a.toolbox.ExecWalletConsolidate(r.Context(), in)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, res)
}

func (a *App) handleWalletFuel(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Target int    `json:"target"`
		Sats   uint64 `json:"sats"`
	}
	_ = json.NewDecoder(io.LimitReader(r.Body, 8192)).Decode(&in)
	out, err := a.toolbox.ExecWalletFuel(r.Context(), in.Target, in.Sats)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, out)
}

func resolveSendTarget(to, toAddress, toIdentityKey string) (addr, idKey string) {
	if toAddress != "" || toIdentityKey != "" {
		return strings.TrimSpace(toAddress), strings.TrimSpace(toIdentityKey)
	}
	t := strings.TrimSpace(to)
	if len(t) == 66 && (strings.HasPrefix(t, "02") || strings.HasPrefix(t, "03")) {
		if _, err := hex.DecodeString(t); err == nil {
			return "", t
		}
	}
	return t, ""
}
