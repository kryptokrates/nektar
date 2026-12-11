package server

import (
	"encoding/json"
	"io"
	"net/http"
	"strings"
)

func (a *App) buildBfingerIdentityState() map[string]any {
	idPub := ""
	netName := ""
	if a.mem != nil && a.mem.Chain() != nil {
		idPub = a.mem.Chain().IdentityPubHex()
		netName = a.mem.Chain().Network()
	}
	defaultDomain := "nektar.run"
	if netName == "testnet" {
		defaultDomain = "testnet.nektar.run"
	}
	var handle any
	var localPart any
	domain := defaultDomain
	var resolveURL any
	var verifiedAt any
	tofuPinned := false
	if a.disc != nil {
		if rec, ok := a.disc.LocalClaimedHandle(); ok && strings.TrimSpace(rec.Acct) != "" {
			handle = rec.Acct
			localPart = rec.Handle
			if strings.TrimSpace(rec.Domain) != "" {
				domain = rec.Domain
			}
			resolveURL = "https://" + domain + "/.well-known/bsvalias"
			tofuPinned = true
			if rec.UpdatedAt > 0 {
				verifiedAt = rec.UpdatedAt
			}
		}
	}
	var pubVal any
	if idPub != "" {
		pubVal = idPub
	}
	return map[string]any{
		"handle":           handle,
		"localPart":        localPart,
		"domain":           domain,
		"identityPubKey":   pubVal,
		"boundViaBrc100":   a.mem != nil && a.mem.Chain() != nil && a.mem.Chain().WalletMode() == "client",
		"signedByProvider": nil,
		"verifiedAt":       verifiedAt,
		"resolveUrl":       resolveURL,
		"tofuPinned":       tofuPinned,
		"signatureHex":     nil,
	}
}

func (a *App) handleIdentityBfingerGet(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":       true,
		"identity": a.buildBfingerIdentityState(),
	})
}

func (a *App) handleIdentityBfingerClaim(w http.ResponseWriter, r *http.Request) {
	if a.toolbox == nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]any{"ok": false, "error": "handle service unavailable"})
		return
	}
	var in struct {
		LocalPart    string `json:"localPart"`
		Handle       string `json:"handle"`
		Domain       string `json:"domain"`
		SkipRegister bool   `json:"skipRegister"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 8192)).Decode(&in); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": err.Error()})
		return
	}
	name := firstNonEmpty(strings.TrimSpace(in.LocalPart), strings.TrimSpace(in.Handle))
	if name == "" {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "localPart is required"})
		return
	}
	domain := strings.TrimSpace(in.Domain)
	if domain == "" {
		domain = "nektar.run"
	}
	skipReg := in.SkipRegister
	if a.mem != nil && a.mem.Chain() != nil {
		netName := a.mem.Chain().Network()
		if netName == "memory" || netName == "regtest" {
			skipReg = true
		}
	}
	if _, err := a.toolbox.ExecHandle(r.Context(), HandleToolInput{
		Action:       "claim",
		Handle:       name,
		Domain:       domain,
		SkipRegister: skipReg,
	}); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": err.Error()})
		return
	}
	a.BroadcastDashboardEvent("identity_updated")
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":       true,
		"identity": a.buildBfingerIdentityState(),
	})
}

func (a *App) handleIdentityBfingerResolve(w http.ResponseWriter, r *http.Request) {
	if a.toolbox == nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]any{"ok": false, "error": "handle service unavailable"})
		return
	}
	target := strings.TrimSpace(r.URL.Query().Get("handle"))
	if target == "" {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "handle query parameter is required"})
		return
	}
	res, err := a.toolbox.ExecHandle(r.Context(), HandleToolInput{
		Action: "resolve",
		Handle: target,
	})
	if err != nil {
		writeJSON(w, http.StatusNotFound, map[string]any{"ok": false, "error": err.Error()})
		return
	}
	m, _ := res.(map[string]any)
	idKey, _ := m["identityKey"].(string)
	acct, _ := m["acct"].(string)
	if acct == "" {
		acct = target
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":             true,
		"handle":         acct,
		"identityPubKey": idKey,
		"tofuPinned":     true,
		"messagebox":     m["messagebox"],
		"publicUrl":      m["publicUrl"],
	})
}
