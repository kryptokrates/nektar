package server

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/bsv-blockchain/go-sdk/auth/brc104"
	"github.com/kryptokrates/nektar-core/chain"
	"github.com/kryptokrates/nektar-core/core"
	nwallet "github.com/kryptokrates/nektar-core/wallet"
	"github.com/lightwebinc/bstore/auth104"
	"html"
	"io"
	"net/http"
	"strings"
	"time"
)

const (
	maxPendingPairCodes  = 256
	maxBrowserSessions   = 256
	browserSessionPrefix = "nkt_sess_"
	browserSessionTTL    = 7 * 24 * time.Hour
)

// ErrPairCodeCapacityReached is returned when 256 unexpired pairing codes are already active,
// preventing flooding from evicting legitimate pending operator codes.
var ErrPairCodeCapacityReached = errors.New("server: too many active pairing codes; retry shortly")

// CreatePairCode mints a single-use 5-minute operator pairing code for `GET /pair?code=...`.
// Must only be called from startup banner or operator-authenticated routes.
func (a *App) CreatePairCode() (string, error) {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", fmt.Errorf("server: crypto/rand failed: %w", err)
	}
	code := hex.EncodeToString(b[:])
	clear(b[:])
	now := time.Now()
	key := oauthSecretKey(code)
	a.pairMu.Lock()
	defer a.pairMu.Unlock()
	for k, v := range a.pairCodes {
		if now.After(v.expires) {
			delete(a.pairCodes, k)
		}
	}
	if len(a.pairCodes) >= maxPendingPairCodes {
		return "", ErrPairCodeCapacityReached
	}
	a.pairCodes[key] = pairTicket{
		isOperator: true,
		createdAt:  now,
		expires:    now.Add(5 * time.Minute),
	}
	return code, nil
}

func (a *App) authConfigured() bool {
	return a.cfg.APIToken != "" ||
		a.cfg.DockToken != "" ||
		a.cfg.OperatorToken != "" ||
		strings.TrimSpace(a.cfg.OperatorPubKey) != "" ||
		len(a.cfg.AllowedAgentPubKeys) > 0
}

// brc104CallerAuth resolves verified BRC-104 mutual authentication (`bstore/auth104`) into a
// typed CallerAuth without requiring any static bearer token.
//   - Node's own BRC-100 wallet identity or pinned `OperatorPubKey` -> operator (`IsOperator: true`)
//   - Explicitly listed `AllowedAgentPubKeys` -> agent-scoped (`IsOperator: false`)
//   - Any other BRC-104 peer (e.g. market counterparty) -> unauthorized for private admin/tool routes.
func (a *App) brc104CallerAuth(ctx context.Context) (CallerAuth, bool) {
	who := brc104CallerFrom(ctx)
	if who == nil {
		return CallerAuth{}, false
	}
	pub := strings.ToLower(strings.TrimSpace(who.Hex))
	if pub == "" {
		return CallerAuth{}, false
	}
	if opPub := strings.TrimSpace(a.cfg.OperatorPubKey); opPub != "" && strings.EqualFold(pub, opPub) {
		return CallerAuth{Authenticated: true, IsOperator: true, CallerPubHex: pub}, true
	}
	if a.mem != nil && a.mem.Chain() != nil {
		if selfPub := strings.TrimSpace(a.mem.Chain().IdentityPubHex()); selfPub != "" && strings.EqualFold(pub, selfPub) {
			return CallerAuth{Authenticated: true, IsOperator: true, CallerPubHex: pub}, true
		}
	}
	for _, allowed := range a.cfg.AllowedAgentPubKeys {
		if s := strings.TrimSpace(allowed); s != "" && strings.EqualFold(pub, s) {
			return CallerAuth{Authenticated: true, IsOperator: false, CallerPubHex: pub}, true
		}
	}
	return CallerAuth{}, false
}

func (a *App) createBrowserSession(isOperator bool) (string, error) {
	var b [32]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", fmt.Errorf("server: crypto/rand failed: %w", err)
	}
	raw := browserSessionPrefix + base64.RawURLEncoding.EncodeToString(b[:])
	clear(b[:])
	key := oauthSecretKey(raw)
	now := time.Now()

	a.sessMu.Lock()
	defer a.sessMu.Unlock()
	if a.sessions == nil {
		a.sessions = make(map[string]browserSession)
	}
	for k, s := range a.sessions {
		if now.After(s.expiresAt) {
			delete(a.sessions, k)
		}
	}
	for len(a.sessions) >= maxBrowserSessions {
		var oldestKey string
		var oldestAt time.Time
		for k, s := range a.sessions {
			if oldestKey == "" || s.createdAt.Before(oldestAt) {
				oldestKey = k
				oldestAt = s.createdAt
			}
		}
		if oldestKey == "" {
			break
		}
		delete(a.sessions, oldestKey)
	}
	a.sessions[key] = browserSession{
		isOperator: isOperator,
		createdAt:  now,
		expiresAt:  now.Add(browserSessionTTL),
	}
	return raw, nil
}

func (a *App) matchBrowserSession(raw string, requireOperator bool) (matched bool, isOp bool) {
	if !strings.HasPrefix(raw, browserSessionPrefix) {
		return false, false
	}
	key := oauthSecretKey(raw)
	now := time.Now()
	a.sessMu.Lock()
	defer a.sessMu.Unlock()
	s, ok := a.sessions[key]
	if !ok {
		return false, false
	}
	if now.After(s.expiresAt) {
		delete(a.sessions, key)
		return false, false
	}
	if requireOperator && !s.isOperator {
		return false, false
	}
	return true, s.isOperator
}

func (a *App) tokenMatches(got string, requireOperator bool) bool {
	if got == "" {
		return false
	}
	if a.cfg.OperatorToken != "" && subtle.ConstantTimeCompare([]byte(got), []byte(a.cfg.OperatorToken)) == 1 {
		return true
	}
	if !requireOperator {
		if _, _, ok := a.matchDockToken(got); ok {
			return true
		}
	}
	if !requireOperator && a.cfg.APIToken != "" && subtle.ConstantTimeCompare([]byte(got), []byte(a.cfg.APIToken)) == 1 {
		return true
	}
	if strings.HasPrefix(got, browserSessionPrefix) {
		ok, _ := a.matchBrowserSession(got, requireOperator)
		return ok
	}
	return a.matchOAuthToken(got, requireOperator)
}

func (a *App) matchDockToken(got string) (clientID string, hmacBound, ok bool) {
	if got == "" || a.cfg.DockToken == "" {
		return "", false, false
	}
	if cid, valid := core.VerifyClientDockToken(a.cfg.DockToken, got); valid {
		return cid, true, true
	}
	if subtle.ConstantTimeCompare([]byte(got), []byte(a.cfg.DockToken)) == 1 {
		return "", false, true
	}
	return "", false, false
}

func (a *App) isOperatorToken(got string) bool {
	if got == "" || strings.HasPrefix(got, "nkt_at_") {
		return false
	}
	if strings.HasPrefix(got, browserSessionPrefix) {
		ok, isOp := a.matchBrowserSession(got, true)
		return ok && isOp
	}
	if a.cfg.OperatorToken != "" {
		return subtle.ConstantTimeCompare([]byte(got), []byte(a.cfg.OperatorToken)) == 1
	}
	return a.cfg.APIToken != "" && subtle.ConstantTimeCompare([]byte(got), []byte(a.cfg.APIToken)) == 1
}

func (a *App) extractToken(r *http.Request) string {
	if auth := r.Header.Get("Authorization"); strings.HasPrefix(auth, "Bearer ") {
		return strings.TrimSpace(strings.TrimPrefix(auth, "Bearer "))
	}
	if c, err := r.Cookie("nektar_session"); err == nil && c.Value != "" {
		return strings.TrimSpace(c.Value)
	}
	return ""
}

func attachAgentContext(ctx context.Context, r *http.Request) context.Context {
	ctx = WithCallerLabel(ctx, inferCallerLabel(r))
	if agent := strings.TrimSpace(r.Header.Get("X-Nektar-Agent")); agent != "" {
		return chain.WithAgentID(ctx, agent)
	}
	return ctx
}

func (a *App) withAuth(next http.Handler) http.Handler {
	return a.withBRC104Optional(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if brcAuth, ok := a.brc104CallerAuth(r.Context()); ok {
			ctx := attachAgentContext(WithCallerAuth(r.Context(), brcAuth), r)
			next.ServeHTTP(w, r.WithContext(ctx))
			return
		}
		if !a.authConfigured() {
			// Unauthenticated bare-metal loopback (dev/testnet/memory): local owner context.
			ctx := attachAgentContext(WithCallerAuth(r.Context(), CallerAuth{Authenticated: true, IsOperator: true}), r)
			next.ServeHTTP(w, r.WithContext(ctx))
			return
		}
		tok := a.extractToken(r)
		if !a.tokenMatches(tok, false) {
			if r.URL.Path == "/mcp" || strings.HasPrefix(r.URL.Path, "/mcp/") {
				w.Header().Set("WWW-Authenticate", fmt.Sprintf(`Bearer resource_metadata="%s/.well-known/oauth-protected-resource"`, a.oauthBaseURL(r)))
			}
			writeJSON(w, http.StatusUnauthorized, map[string]string{
				"error": "unauthorized",
				"hint":  "Authenticate via BRC-104 (POST /.well-known/auth), pass Authorization: Bearer <token> (see <data-dir>/http-token), or run 'nektar up --open' for a browser session.",
			})
			return
		}
		isOp := a.isOperatorToken(tok)
		cAuth := CallerAuth{Authenticated: true, IsOperator: isOp}
		if !isOp {
			if dockCID, _, ok := a.matchDockToken(tok); ok {
				cAuth.IsDockedApp = true
				cAuth.DockClientID = dockCID
				cAuth.ClearanceLevel = DefaultDockedAppClearance
			}
		}
		ctx := attachAgentContext(WithCallerAuth(r.Context(), cAuth), r)
		if cAuth.DockClientID != "" {
			ctx = WithCallerLabel(ctx, cAuth.DockClientID)
		}
		next.ServeHTTP(w, r.WithContext(ctx))
	}))
}

// withCapabilityAuth implements zero-directory BRC-104 capability admission ("Capability, Not Accounts")
// for routes whose authorization is enforced mathematically via a holder-bound signed KeyRing
// (`POST /v1/adjudicate`, `POST /v1/lawbook/{shard}/instance`, and `/mcp`).
//   - Known operator / allowlisted BRC-104 peer -> retains existing CallerAuth (with CallerPubHex)
//   - Any other BRC-104 peer proving live ECDH possession of `who.Hex` -> admitted with
//     `IsOperator: false, IsCapabilityBearer: true, CallerPubHex: who.Hex` (no directory needed!)
//   - Non-BRC-104 requests -> fall back identically to `withAuth`.
func (a *App) withCapabilityAuth(next http.Handler) http.Handler {
	fallback := a.withAuth(next)
	return a.withBRC104Optional(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if brcAuth, ok := a.brc104CallerAuth(r.Context()); ok {
			ctx := attachAgentContext(WithCallerAuth(r.Context(), brcAuth), r)
			next.ServeHTTP(w, r.WithContext(ctx))
			return
		}
		if who := brc104CallerFrom(r.Context()); who != nil {
			if pub := strings.ToLower(strings.TrimSpace(who.Hex)); pub != "" {
				cAuth := CallerAuth{
					Authenticated:      true,
					IsOperator:         false,
					CallerPubHex:       pub,
					IsCapabilityBearer: true,
				}
				ctx := attachAgentContext(WithCallerAuth(r.Context(), cAuth), r)
				ctx = WithCallerLabel(ctx, "brc104:"+pub[:min(12, len(pub))])
				next.ServeHTTP(w, r.WithContext(ctx))
				return
			}
		}
		fallback.ServeHTTP(w, r)
	}))
}

func (a *App) withOperatorAuth(next http.Handler) http.Handler {
	return a.withBRC104Optional(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if brcAuth, ok := a.brc104CallerAuth(r.Context()); ok {
			if !brcAuth.IsOperator {
				writeJSON(w, http.StatusForbidden, map[string]string{
					"error": "operator authentication required",
					"hint":  "This action requires the operator BRC-104 identity key or operator token.",
				})
				return
			}
			ctx := attachAgentContext(WithCallerAuth(r.Context(), brcAuth), r)
			next.ServeHTTP(w, r.WithContext(ctx))
			return
		}
		if !a.authConfigured() {
			ctx := attachAgentContext(WithCallerAuth(r.Context(), CallerAuth{Authenticated: true, IsOperator: true}), r)
			next.ServeHTTP(w, r.WithContext(ctx))
			return
		}
		tok := a.extractToken(r)
		// MCP OAuth tokens (nkt_at_*) are strictly scoped to mcp:tools and NEVER grant operator privileges,
		// even when OperatorToken is unset and APIToken is configured!
		if strings.HasPrefix(tok, "nkt_at_") {
			if a.matchOAuthToken(tok, false) {
				writeJSON(w, http.StatusForbidden, map[string]string{
					"error": "operator token required",
					"hint":  "This action requires the operator BRC-104 identity or operator token (OAuth mcp:tools tokens cannot perform operator actions). See ~/.nektar/operator-token or run 'nektar up --open'.",
				})
				return
			}
			writeJSON(w, http.StatusUnauthorized, map[string]string{
				"error": "operator token required",
				"hint":  "Authenticate via BRC-104 operator identity or pass Authorization: Bearer <operator-token> (see ~/.nektar/operator-token), or run 'nektar up --open' for a browser session.",
			})
			return
		}
		if !a.isOperatorToken(tok) {
			code := http.StatusUnauthorized
			errMsg := "operator token required"
			hint := "Authenticate via BRC-104 operator identity or pass Authorization: Bearer <operator-token> (see ~/.nektar/operator-token), or run 'nektar up --open' for a browser session."
			if a.canLoopbackBRC100Auth(r) {
				errMsg = "BSV Desktop session required"
				hint = "Connect your local BSV Desktop wallet to unlock this dashboard."
			}
			if a.tokenMatches(tok, false) {
				code = http.StatusForbidden
				if !a.canLoopbackBRC100Auth(r) {
					hint = "This action requires the operator BRC-104 identity or operator token (not the agent HTTP token). See ~/.nektar/operator-token or run 'nektar up --open'."
				}
			}
			writeJSON(w, code, map[string]string{
				"error": errMsg,
				"hint":  hint,
			})
			return
		}
		ctx := attachAgentContext(WithCallerAuth(r.Context(), CallerAuth{Authenticated: true, IsOperator: true}), r)
		next.ServeHTTP(w, r.WithContext(ctx))
	}))
}

func (a *App) setBrowserSessionCookie(w http.ResponseWriter, r *http.Request, sessTok string) {
	http.SetCookie(w, &http.Cookie{
		Name:     "nektar_session",
		Value:    sessTok,
		Path:     "/",
		HttpOnly: true,
		Secure:   isHTTPSRequest(r, a.cfg.PublicURL),
		SameSite: http.SameSiteStrictMode,
		MaxAge:   int(browserSessionTTL.Seconds()),
	})
}

func (a *App) handleAuthSession(w http.ResponseWriter, r *http.Request) {
	if brcAuth, ok := a.brc104CallerAuth(r.Context()); ok {
		sessTok, err := a.createBrowserSession(brcAuth.IsOperator)
		if err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "session creation failed"})
			return
		}
		a.setBrowserSessionCookie(w, r, sessTok)
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "auth": "brc104", "isOperator": brcAuth.IsOperator})
		return
	}
	var in struct {
		Token string `json:"token"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 8192)).Decode(&in); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	isOp := true
	if a.authConfigured() {
		if !a.tokenMatches(in.Token, false) {
			writeJSON(w, http.StatusUnauthorized, map[string]string{
				"error": "invalid token",
				"hint":  "Authenticate via BRC-104, paste the token from ~/.nektar/operator-token (or ~/.nektar/http-token), or run 'nektar up --open' for a fresh pairing link.",
			})
			return
		}
		isOp = a.isOperatorToken(in.Token)
	}
	sessTok, err := a.createBrowserSession(isOp)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "session creation failed"})
		return
	}
	a.setBrowserSessionCookie(w, r, sessTok)
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "isOperator": isOp})
}

func isDirectLoopbackRequest(r *http.Request) bool {
	if !isLoopbackRequest(r) {
		return false
	}
	for _, hdr := range []string{"X-Forwarded-For", "Forwarded", "X-Real-IP", "X-Forwarded-Host"} {
		if strings.TrimSpace(r.Header.Get(hdr)) != "" {
			return false
		}
	}
	return r.Host == "" || isLoopbackHost(r.Host)
}

func (a *App) canLoopbackBRC100Auth(r *http.Request) bool {
	return a.cfg.LoopbackBRC100Auth && isDirectLoopbackRequest(r)
}

func (a *App) handleAuthMode(w http.ResponseWriter, r *http.Request) {
	ch := a.mem.Chain()
	loopbackBRC100 := a.canLoopbackBRC100Auth(r)
	resp := map[string]any{
		"authRequired":   a.authConfigured(),
		"loopbackBrc100": loopbackBRC100,
		"walletMode":     ch.WalletMode(),
		"network":        ch.Network(),
	}
	if loopbackBRC100 {
		sess := a.loadBrc100Session()
		ep := firstNonEmpty(sess.Endpoint, nwallet.DefaultDesktopWireURL)
		probe := nwallet.ProbeDesktopWallet(r.Context(), ep)
		resp["desktopAvailable"] = probe.Available
		resp["desktopEndpoint"] = ep
		if probe.Available && probe.Network != "" {
			resp["desktopNetwork"] = normalizeBrcNet(probe.Network)
		}
	}
	writeJSON(w, http.StatusOK, resp)
}

func (a *App) validateLoopbackBrowserOrigin(w http.ResponseWriter, r *http.Request) bool {
	if !a.canLoopbackBRC100Auth(r) {
		writeJSON(w, http.StatusForbidden, map[string]any{
			"ok":    false,
			"error": "loopback BRC-100 browser unlock is disabled on this server",
		})
		return false
	}
	sfs := strings.ToLower(strings.TrimSpace(r.Header.Get("Sec-Fetch-Site")))
	if sfs == "cross-site" || sfs == "same-site" {
		writeJSON(w, http.StatusForbidden, map[string]any{"ok": false, "error": "cross-site request blocked"})
		return false
	}
	origin := strings.TrimSpace(r.Header.Get("Origin"))
	if origin == "" || !a.isAllowedOrigin(origin, r) {
		writeJSON(w, http.StatusForbidden, map[string]any{"ok": false, "error": "same-origin browser Origin header required"})
		return false
	}
	if strings.TrimSpace(r.Header.Get("X-Nektar-CSRF")) != "1" {
		writeJSON(w, http.StatusForbidden, map[string]any{"ok": false, "error": "missing X-Nektar-CSRF: 1 header"})
		return false
	}
	return true
}

func (a *App) resolveLoopbackBRC100Auth(ctx context.Context, provider, endpoint string, auto bool) (authKind string, desktopAvail bool, errStatus int, errResp map[string]any) {
	ch := a.mem.Chain()
	prev := a.loadBrc100Session()
	probe := nwallet.ProbeDesktopWallet(ctx, endpoint)
	nowMs := time.Now().UnixMilli()

	switch {
	case probe.Available:
		if mismatch, reason := a.checkPinnedDesktopIdentity(probe.IdentityPub); mismatch {
			return "", true, http.StatusForbidden, map[string]any{
				"ok":               false,
				"code":             "BRC100_IDENTITY_MISMATCH",
				"identityMismatch": true,
				"error":            reason,
			}
		}
		if !auto || !prev.Disconnected {
			_ = a.saveBrc100Session(brc100SessionRecord{
				Provider:        provider,
				Endpoint:        endpoint,
				DesktopProbed:   true,
				WalletNetwork:   normalizeBrcNet(probe.Network),
				IdentityPubKey:  firstNonEmpty(probe.IdentityPub, ch.IdentityPubHex()),
				Disconnected:    false,
				LastConnectedAt: nowMs,
			})
		}
		if ch.WalletMode() == "client" {
			a.hydrateDesktopHandleBestEffort(ctx)
		}
		return "brc100-desktop", true, 0, nil
	case ch.WalletMode() == "client" || ch.IsIdentityPinned():
		msg := firstNonEmpty(probe.Error, fmt.Sprintf("%s not reachable at %s — open your BRC-100 desktop wallet and retry", provider, endpoint))
		return "", false, http.StatusBadRequest, map[string]any{"ok": false, "desktopRequired": true, "error": msg}
	default:
		if strings.TrimSpace(ch.IdentityPubHex()) == "" {
			return "", false, http.StatusServiceUnavailable, map[string]any{"ok": false, "error": "local BRC-100 wallet identity unavailable"}
		}
		if !auto || (!prev.Disconnected && prev.IdentityPubKey == "") {
			_ = a.saveBrc100Session(brc100SessionRecord{
				Provider:        "Embedded BRC-100",
				Endpoint:        endpoint,
				DesktopProbed:   false,
				WalletNetwork:   normalizeBrcNet(ch.Network()),
				IdentityPubKey:  ch.IdentityPubHex(),
				Disconnected:    false,
				LastConnectedAt: nowMs,
			})
		}
		return "brc100-embedded", false, 0, nil
	}
}

func (a *App) handleAuthBRC100(w http.ResponseWriter, r *http.Request) {
	if !a.validateLoopbackBrowserOrigin(w, r) {
		return
	}
	var in struct {
		Provider string `json:"provider"`
		Endpoint string `json:"endpoint"`
		Auto     bool   `json:"auto"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 4096)).Decode(&in); err != nil && err != io.EOF {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": err.Error()})
		return
	}
	prev := a.loadBrc100Session()
	endpoint := firstNonEmpty(strings.TrimSpace(in.Endpoint), prev.Endpoint, nwallet.DefaultDesktopWireURL)
	if !isLoopbackEndpointURL(endpoint) {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "BRC-100 endpoint must be loopback (127.0.0.1 / localhost)"})
		return
	}
	rawProvider := strings.TrimSpace(in.Provider)
	if rawProvider != "" && !strings.EqualFold(rawProvider, "BSV Desktop") {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "only BSV Desktop is supported"})
		return
	}
	provider := "BSV Desktop"

	authKind, desktopAvail, errStatus, errResp := a.resolveLoopbackBRC100Auth(r.Context(), provider, endpoint, in.Auto)
	if errStatus != 0 {
		writeJSON(w, errStatus, errResp)
		return
	}

	sessTok, err := a.createBrowserSession(true)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"ok": false, "error": "session creation failed"})
		return
	}
	a.setBrowserSessionCookie(w, r, sessTok)
	bal, _ := a.mem.Chain().Balance(r.Context())
	brc := a.buildBrc100WalletState(bal.SpendableSats, bal.ConfirmedSats)
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":               true,
		"auth":             authKind,
		"isOperator":       true,
		"desktopAvailable": desktopAvail,
		"brc100":           brc,
	})
}

func (a *App) handlePair(w http.ResponseWriter, r *http.Request) {
	sfs := strings.ToLower(strings.TrimSpace(r.Header.Get("Sec-Fetch-Site")))
	if sfs == "cross-site" || sfs == "same-site" {
		writeJSON(w, http.StatusForbidden, map[string]string{"error": "cross-site pairing blocked"})
		return
	}
	code := strings.TrimSpace(r.URL.Query().Get("code"))
	if code == "" && r.Method == http.MethodPost {
		_ = r.ParseForm()
		code = strings.TrimSpace(r.Form.Get("code"))
	}
	// Never consume single-use pairing code on link-scanner / browser prefetch GET probes; render POST confirmation instead.
	purpose := strings.ToLower(r.Header.Get("Purpose") + " " + r.Header.Get("Sec-Purpose") + " " + r.Header.Get("X-Purpose"))
	if r.Method == http.MethodGet && (strings.Contains(purpose, "prefetch") || strings.Contains(purpose, "preview")) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.WriteHeader(http.StatusOK)
		_, _ = fmt.Fprintf(w, `<!doctype html><html><head><meta charset="utf-8"><title>Confirm Pairing — nektar</title></head><body><form method="POST" action="/pair"><input type="hidden" name="code" value=%q><button type="submit">Open Nektar Dashboard</button></form></body></html>`, html.EscapeString(code))
		return
	}
	if !a.authConfigured() {
		http.Redirect(w, r, "/", http.StatusFound)
		return
	}
	codeKey := oauthSecretKey(code)
	a.pairMu.Lock()
	tk, ok := a.pairCodes[codeKey]
	if ok {
		delete(a.pairCodes, codeKey)
	}
	a.pairMu.Unlock()
	if !ok || time.Now().After(tk.expires) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = fmt.Fprint(w, `<!doctype html><html><head><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1"><title>Pairing Link Expired — nektar</title>
<style>body{background:#120e0c;color:#ece7e4;font:15px/1.5 system-ui,sans-serif;display:flex;min-height:100vh;align-items:center;justify-content:center;margin:0;padding:16px}
.box{background:#211b17;border:1px solid #3a2f28;border-radius:14px;padding:24px;max-width:440px;width:100%}
h1{font-size:18px;margin:0 0 8px;color:#f7991b}p{color:#a89a8e;font-size:13.5px;margin:8px 0}
pre{background:#120e0c;border:1px solid #3a2f28;border-radius:8px;padding:10px 12px;color:#f7991b;font-family:ui-monospace,monospace;font-size:13px;overflow-x:auto}
a{color:#f7991b}</style></head><body><div class="box">
<h1>Pairing link expired or already used</h1>
<p>This single-use pairing code is invalid or expired pairing code (links expire after 5 minutes or one click).</p>
<p>Generate a fresh dashboard link in your terminal:</p>
<pre>nektar up --open</pre>
<p><small>Or open <a href="/">the dashboard</a> and sign in with your operator token.</small></p>
</div></body></html>`)
		return
	}
	sessTok, err := a.createBrowserSession(tk.isOperator)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "session creation failed"})
		return
	}
	a.setBrowserSessionCookie(w, r, sessTok)
	http.Redirect(w, r, "/", http.StatusFound)
}

type brc104CallerCtxKey struct{}

type brc104ReplyRecorder struct {
	headers http.Header
	body    bytes.Buffer
	status  int
}

func newBRC104ReplyRecorder() *brc104ReplyRecorder {
	return &brc104ReplyRecorder{headers: make(http.Header), status: http.StatusOK}
}

func (r *brc104ReplyRecorder) Header() http.Header { return r.headers }

func (r *brc104ReplyRecorder) WriteHeader(code int) {
	r.status = code
}

func (r *brc104ReplyRecorder) Write(b []byte) (int, error) {
	return r.body.Write(b)
}

func (a *App) handleBRC104Handshake(w http.ResponseWriter, r *http.Request) {
	if a.auth104 == nil {
		auth104.Write(w, auth104.Error(http.StatusNotFound, "ERR_NOT_FOUND", "this host offers no BRC-104 authentication"))
		return
	}
	a.auth104.Handshake(w, r)
}

// withBRC104Optional mutually authenticates and signs responses via `bstore/auth104.Server`
// whenever the caller presents BRC-104 headers (`x-bsv-auth-request-id`), while allowing
// unauthenticated HTTP probes / legacy direct headers to pass through cleanly.
// Safe to nest: if a caller is already verified in ctx, passes straight through.
func (a *App) withBRC104Optional(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if a.auth104 == nil || r.Header.Get(brc104.HeaderRequestID) == "" || brc104CallerFrom(r.Context()) != nil {
			next.ServeHTTP(w, r)
			return
		}
		const maxAuthBody = 4 << 20
		a.auth104.Serve(w, r, maxAuthBody, func(ctx context.Context, req *http.Request, body []byte, who *auth104.Caller) auth104.Reply {
			if who != nil {
				ctx = context.WithValue(ctx, brc104CallerCtxKey{}, who)
			}
			cloned := req.Clone(ctx)
			cloned.Body = io.NopCloser(bytes.NewReader(body))
			rec := newBRC104ReplyRecorder()
			next.ServeHTTP(rec, cloned)
			// Forward Set-Cookie directly onto w (bstore/auth104 only signs allowlisted BRC-104 headers).
			for _, sc := range rec.headers.Values("Set-Cookie") {
				w.Header().Add("Set-Cookie", sc)
			}
			rec.headers.Del("Set-Cookie")
			return auth104.Reply{
				Status:  rec.status,
				Headers: rec.headers,
				Body:    rec.body.Bytes(),
			}
		})
	})
}

func brc104CallerFrom(ctx context.Context) *auth104.Caller {
	if who, ok := ctx.Value(brc104CallerCtxKey{}).(*auth104.Caller); ok {
		return who
	}
	return nil
}
