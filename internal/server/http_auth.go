package server

import (
	"bytes"
	"context"
	"crypto/subtle"
	"fmt"
	"io"
	"net/http"
	"strings"

	"github.com/bsv-blockchain/go-sdk/auth/brc104"
	"github.com/kryptokrates/nektar-core/chain"
	"github.com/kryptokrates/nektar-core/core"
	"github.com/lightwebinc/bstore/auth104"
)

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
	if a.cfg.OperatorToken != "" {
		return subtle.ConstantTimeCompare([]byte(got), []byte(a.cfg.OperatorToken)) == 1
	}
	return a.cfg.APIToken != "" && subtle.ConstantTimeCompare([]byte(got), []byte(a.cfg.APIToken)) == 1
}

func (a *App) extractToken(r *http.Request) string {
	if auth := r.Header.Get("Authorization"); strings.HasPrefix(auth, "Bearer ") {
		return strings.TrimSpace(strings.TrimPrefix(auth, "Bearer "))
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
				"hint":  "Authenticate via BRC-104 (POST /.well-known/auth) or pass Authorization: Bearer <token> (see <data-dir>/http-token).",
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
		// MCP OAuth tokens (nkt_at_*) are strictly scoped to mcp:tools and NEVER grant operator privileges.
		if strings.HasPrefix(tok, "nkt_at_") {
			if a.matchOAuthToken(tok, false) {
				writeJSON(w, http.StatusForbidden, map[string]string{
					"error": "operator token required",
					"hint":  "This action requires the operator BRC-104 identity or operator token (OAuth mcp:tools tokens cannot perform operator actions). See ~/.nektar/operator-token.",
				})
				return
			}
			writeJSON(w, http.StatusUnauthorized, map[string]string{
				"error": "operator token required",
				"hint":  "Authenticate via BRC-104 operator identity or pass Authorization: Bearer <operator-token> (see ~/.nektar/operator-token).",
			})
			return
		}
		if !a.isOperatorToken(tok) {
			code := http.StatusUnauthorized
			hint := "Authenticate via BRC-104 operator identity or pass Authorization: Bearer <operator-token> (see ~/.nektar/operator-token)."
			if a.tokenMatches(tok, false) {
				code = http.StatusForbidden
				hint = "This action requires the operator BRC-104 identity or operator token (not the agent HTTP token). See ~/.nektar/operator-token."
			}
			writeJSON(w, code, map[string]string{
				"error": "operator token required",
				"hint":  hint,
			})
			return
		}
		ctx := attachAgentContext(WithCallerAuth(r.Context(), CallerAuth{Authenticated: true, IsOperator: true}), r)
		next.ServeHTTP(w, r.WithContext(ctx))
	}))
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

func (r *brc104ReplyRecorder) Flush() {}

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
func (a *App) withBRC104Optional(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if a.auth104 == nil || r.Header.Get(brc104.HeaderRequestID) == "" || brc104CallerFrom(r.Context()) != nil ||
			strings.Contains(strings.ToLower(r.Header.Get("Accept")), "text/event-stream") {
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
