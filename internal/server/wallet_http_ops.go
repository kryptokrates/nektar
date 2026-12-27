package server

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"strings"

	nwallet "github.com/kryptokrates/nektar-core/wallet"
)

func decodeAndWriteWallet[In any](w http.ResponseWriter, r *http.Request, limit int64, strict bool, fn func(context.Context, In) (any, error)) {
	var in In
	if err := json.NewDecoder(io.LimitReader(r.Body, limit)).Decode(&in); err != nil && strict {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	out, err := fn(r.Context(), in)
	writeWalletResult(w, out, err, http.StatusBadRequest)
}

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
	a.publishTopicEvent("wallet", "sync", nil)
	writeJSON(w, http.StatusOK, out)
}

func (a *App) handleWalletConnect(w http.ResponseWriter, r *http.Request) {
	decodeAndWriteWallet(w, r, 8192, true, func(ctx context.Context, in WalletBridgeInput) (any, error) {
		out, err := a.toolbox.ExecWalletConnect(ctx, in.URL, in.Disconnect)
		if err == nil {
			a.publishTopicEvent("wallet", "connect", nil)
		}
		return out, err
	})
}

func (a *App) handleWalletTopUp(w http.ResponseWriter, r *http.Request) {
	decodeAndWriteWallet(w, r, 8192, true, func(ctx context.Context, in WalletBridgeInput) (any, error) {
		out, err := a.toolbox.ExecWalletTopUp(ctx, in.URL, in.Sats, in.Description)
		if err == nil {
			a.publishTopicEvent("wallet", "topup", map[string]any{"sats": in.Sats})
		}
		return out, err
	})
}

func (a *App) handleWalletWithdraw(w http.ResponseWriter, r *http.Request) {
	decodeAndWriteWallet(w, r, 8192, true, func(ctx context.Context, in WalletBridgeInput) (any, error) {
		out, err := a.toolbox.ExecWalletWithdraw(ctx, in.URL, in.Sats, in.Description)
		if err == nil {
			a.publishTopicEvent("wallet", "withdraw", map[string]any{"sats": in.Sats})
		}
		return out, err
	})
}

func (a *App) handleWalletImport(w http.ResponseWriter, r *http.Request) {
	decodeAndWriteWallet(w, r, 8<<20, true, func(ctx context.Context, in WalletImportInput) (any, error) {
		out, err := a.toolbox.ExecWalletImport(ctx, in)
		if err == nil {
			a.publishTopicEvent("wallet", "import", nil)
		}
		return out, err
	})
}

func (a *App) handleWalletSend(w http.ResponseWriter, r *http.Request) {
	decodeAndWriteWallet(w, r, 16384, true, func(ctx context.Context, in WalletSendInput) (any, error) {
		out, err := a.toolbox.ExecWalletSend(ctx, in)
		if err == nil {
			a.publishTopicEvent("wallet", "send", nil)
		}
		return out, err
	})
}

func (a *App) handleWalletSweep(w http.ResponseWriter, r *http.Request) {
	decodeAndWriteWallet(w, r, 16384, true, func(ctx context.Context, in WalletSweepInput) (any, error) {
		out, err := a.toolbox.ExecWalletSweep(ctx, in)
		if err == nil {
			a.publishTopicEvent("wallet", "sweep", nil)
		}
		return out, err
	})
}

func (a *App) handleWalletConsolidate(w http.ResponseWriter, r *http.Request) {
	decodeAndWriteWallet(w, r, 8192, false, func(ctx context.Context, in nwallet.ConsolidateArgs) (any, error) {
		out, err := a.toolbox.ExecWalletConsolidate(ctx, in)
		if err == nil {
			a.publishTopicEvent("wallet", "consolidate", nil)
		}
		return out, err
	})
}

func (a *App) handleWalletFuel(w http.ResponseWriter, r *http.Request) {
	type fuelIn struct {
		Target int    `json:"target"`
		Sats   uint64 `json:"sats"`
	}
	decodeAndWriteWallet(w, r, 8192, false, func(ctx context.Context, in fuelIn) (any, error) {
		out, err := a.toolbox.ExecWalletFuel(ctx, in.Target, in.Sats)
		if err == nil {
			a.publishTopicEvent("wallet", "fuel", nil)
		}
		return out, err
	})
}

func resolveSendTarget(to, toAddress, toIdentityKey string) (addr, idKey, handleAcct string) {
	if toAddress != "" || toIdentityKey != "" {
		return strings.TrimSpace(toAddress), strings.TrimSpace(toIdentityKey), ""
	}
	t := strings.TrimSpace(to)
	if after, ok := strings.CutPrefix(t, "bitcoin:"); ok {
		rawAddr, _, _ := strings.Cut(after, "?")
		return strings.TrimSpace(rawAddr), "", ""
	}
	if len(t) == 66 && (strings.HasPrefix(t, "02") || strings.HasPrefix(t, "03")) {
		if _, err := hex.DecodeString(t); err == nil {
			return "", t, ""
		}
	}
	if acct, ok := normalizeBFingerTarget(t); ok {
		return "", "", acct
	}
	return t, "", ""
}

func normalizeBFingerTarget(raw string) (string, bool) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return "", false
	}
	if strings.HasPrefix(s, "@") {
		rest := strings.TrimSpace(strings.TrimPrefix(s, "@"))
		if rest == "" {
			return "", false
		}
		if strings.Contains(rest, "@") {
			return strings.ToLower(rest), true
		}
		return strings.ToLower(rest) + "@nektar.run", true
	}
	if strings.Contains(s, "@") {
		return strings.ToLower(s), true
	}
	if len(s) > 32 || (len(s) > 24 && !strings.ContainsAny(s, "._-")) {
		return "", false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		isLowAlphaNum := (c >= 'a' && c <= 'z') || (c >= '0' && c <= '9')
		if !isLowAlphaNum && (i == 0 || (c != '.' && c != '_' && c != '-')) {
			return "", false
		}
	}
	return s + "@nektar.run", true
}
