package server

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"

	"github.com/kryptokrates/nektar/internal/discovery"
)

func (a *App) buildBfingerIdentityState() map[string]any {
	idPub := ""
	netName := ""
	identityPinned := false
	var pinnedPubVal any
	var boundViaBrc100 bool
	if a.mem != nil && a.mem.Chain() != nil {
		ch := a.mem.Chain()
		idPub = ch.IdentityPubHex()
		netName = ch.Network()
		identityPinned = ch.IsIdentityPinned()
		boundViaBrc100 = ch.WalletMode() == "client" || identityPinned
		if pp := strings.TrimSpace(ch.PinnedIdentityPub()); pp != "" {
			pinnedPubVal = pp
		}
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
	derivedFromKey := false
	source := "identity_key"
	if a.disc != nil {
		if rec, ok := a.disc.LocalClaimedHandle(); ok && strings.TrimSpace(rec.Acct) != "" {
			handle = rec.Acct
			localPart = rec.Handle
			domain = firstNonEmpty(strings.TrimSpace(rec.Domain), domain)
			resolveURL = "https://" + domain + "/.well-known/bsvalias"
			tofuPinned = true
			source = "bfinger"
			if rec.UpdatedAt > 0 {
				verifiedAt = rec.UpdatedAt
			}
		}
	}
	if handle == nil && idPub != "" {
		if lp, acct := discovery.DeriveKeyIdentityHandle(idPub, domain); acct != "" {
			handle = acct
			localPart = lp
			tofuPinned = true
			derivedFromKey = true
		}
	}
	var pubVal any
	if idPub != "" {
		pubVal = idPub
	}
	return map[string]any{
		"handle":            handle,
		"localPart":         localPart,
		"domain":            domain,
		"identityPubKey":    pubVal,
		"boundViaBrc100":    boundViaBrc100,
		"identityPinned":    identityPinned,
		"pinnedIdentityPub": pinnedPubVal,
		"source":            source,
		"derivedFromKey":    derivedFromKey,
		"signedByProvider":  nil,
		"verifiedAt":        verifiedAt,
		"resolveUrl":        resolveURL,
		"tofuPinned":        tofuPinned,
		"signatureHex":      nil,
	}
}

func (a *App) handleIdentityBfingerGet(w http.ResponseWriter, r *http.Request) {
	if r != nil && r.URL.Query().Get("refresh") == "1" {
		a.hydrateDesktopHandleBestEffort(r.Context())
	}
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
	netName := ""
	if a.mem != nil && a.mem.Chain() != nil {
		netName = a.mem.Chain().Network()
	}
	if netName == "memory" || netName == "regtest" {
		skipReg = true
	} else {
		if ok, code, reason := a.checkBrc100SigningAllowed(r.Context()); !ok {
			writeJSON(w, http.StatusConflict, map[string]any{"ok": false, "code": code, "error": reason})
			return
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
	a.BroadcastDashboardEvent("wallet_updated")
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
	expectedPub := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("expectedPub")))
	if expectedPub != "" && !strings.EqualFold(strings.TrimSpace(idKey), expectedPub) {
		writeJSON(w, http.StatusConflict, map[string]any{
			"ok":             false,
			"matched":        false,
			"code":           "BFINGER_KEY_MISMATCH",
			"handle":         acct,
			"identityPubKey": idKey,
			"expectedPub":    expectedPub,
			"error":          fmt.Sprintf("bfinger handle %s resolves to a different identity key than expected", acct),
		})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":             true,
		"matched":        true,
		"handle":         acct,
		"identityPubKey": idKey,
		"tofuPinned":     true,
		"messagebox":     m["messagebox"],
		"publicUrl":      m["publicUrl"],
	})
}
