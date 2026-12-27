package server

import (
	"context"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/bsv-blockchain/go-sdk/auth/brc104"
	"github.com/kryptokrates/nektar/internal/policy"

	"github.com/kryptokrates/nektar-core/sysutil"
)

type callerAuthKey struct{}

// CallerAuth carries server-verified caller privilege derived strictly from authentication middleware.
type CallerAuth struct {
	Authenticated      bool
	IsOperator         bool
	IsDockedApp        bool
	DockClientID       string
	ClearanceLevel     int
	CallerPubHex       string // Verified BRC-104 peer compressed secp256k1 pubkey hex (live ECDH proof-of-possession)
	IsCapabilityBearer bool   // True when admitted via zero-directory BRC-104 capability auth
}

// WithCallerAuth attaches server-verified caller privilege to ctx.
func WithCallerAuth(ctx context.Context, auth CallerAuth) context.Context {
	return context.WithValue(ctx, callerAuthKey{}, auth)
}

// CallerAuthFromContext returns any server-attached CallerAuth.
func CallerAuthFromContext(ctx context.Context) (CallerAuth, bool) {
	if ctx == nil {
		return CallerAuth{}, false
	}
	v, ok := ctx.Value(callerAuthKey{}).(CallerAuth)
	return v, ok
}

// CallerContext carries typed server-verified authorization context derived strictly
// from authentication middleware (never from untrusted JSON fields).
type CallerContext struct {
	Principal    policy.Principal
	IsOperator   bool
	DisallowBorg bool
	FromHTTP     bool
}

// CallerContextFor derives a typed CallerContext strictly from server-side authentication context.
// When called over HTTP/MCP/A2A (CallerAuth present), FromHTTP is true and untrusted JSON
// principal/level/callerPub fields are ignored so low-privilege tokens cannot escalate clearance
// or spoof Borg members. Unauthenticated bare-metal loopback preserves IsOperator=true (owner Level 100),
// while agent APIToken receives IsOperator=false (agent Level 0, DisallowBorg=true).
func CallerContextFor(ctx context.Context, fallback policy.Principal) CallerContext {
	auth, ok := CallerAuthFromContext(ctx)
	if !ok {
		if fallback.ID == "" {
			fallback = policy.Principal{Type: "Agent", ID: "owner", Level: 100}
		}
		return CallerContext{
			Principal:    fallback,
			IsOperator:   true,
			DisallowBorg: false,
			FromHTTP:     false,
		}
	}
	if auth.IsOperator {
		return CallerContext{
			Principal:    policy.Principal{Type: "Agent", ID: "owner", Level: 100},
			IsOperator:   true,
			DisallowBorg: false,
			FromHTTP:     true,
		}
	}
	lvl := int64(max(0, auth.ClearanceLevel))
	id := "agent"
	if auth.CallerPubHex != "" {
		id = "brc104:" + strings.ToLower(strings.TrimSpace(auth.CallerPubHex))
	} else if auth.IsDockedApp {
		id = "docked-app"
		if auth.DockClientID != "" {
			id = "dock:" + auth.DockClientID
		}
	}
	return CallerContext{
		Principal:    policy.Principal{Type: "Agent", ID: id, Level: lvl},
		IsOperator:   false,
		DisallowBorg: true,
		FromHTTP:     true,
	}
}

func isLoopbackURL(raw string) bool {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.Host == "" {
		return false
	}
	return isLoopbackHost(u.Host)
}

func isHTTPSRequest(r *http.Request, publicURL string) bool {
	if r != nil {
		if r.TLS != nil {
			return true
		}
		if os.Getenv("NEKTAR_TRUST_PROXY") == "1" && strings.EqualFold(strings.TrimSpace(r.Header.Get("X-Forwarded-Proto")), "https") {
			return true
		}
	}
	return strings.HasPrefix(strings.ToLower(strings.TrimSpace(publicURL)), "https://")
}

func isLoopbackHost(hostport string) bool {
	return sysutil.IsLoopbackHostString(hostport)
}

// isValidHostHeader validates RFC host[:port] without HTML-special characters, whitespace, or path separators.
func isValidHostHeader(hostport string) bool {
	h := strings.TrimSpace(hostport)
	if h == "" || len(h) > 255 {
		return false
	}
	for _, c := range h {
		if c <= 0x20 || c >= 0x7f || strings.ContainsRune(`<>'"/\@?#`, c) {
			return false
		}
	}
	host := h
	if parsed, port, err := net.SplitHostPort(h); err == nil {
		host = parsed
		if port == "" {
			return false
		}
		for _, c := range port {
			if c < '0' || c > '9' {
				return false
			}
		}
	}
	host = strings.Trim(host, "[]")
	if host == "" {
		return false
	}
	if _, err := netip.ParseAddr(host); err == nil {
		return true
	}
	// DNS hostname characters: letters, digits, hyphen, dot.
	for _, c := range host {
		if !isDNSHostChar(c) {
			return false
		}
	}
	return true
}

func isDNSHostChar(c rune) bool {
	return (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') || c == '-' || c == '.'
}

// extractClientIP computes a GDPR-safe HMAC rate-limit bucket key (IPv4 /32, IPv6 /64) using
// trusted-proxy CIDR validation and right-to-left X-Forwarded-For hop extraction.
func extractClientIP(r *http.Request) string {
	return sysutil.ClientRateKey(r, sysutil.TrustedProxiesFromEnv(), sysutil.ProcessHMACSalt())
}

const maxRateLimitKeys = 4096

type ipRateLimit struct {
	limit     int
	windowSec int64
	maxKeys   int
}

// normalizeRateLimitIP maps IPv6 addresses onto their /64 prefix so a single residential
// or cloud IPv6 allocation cannot bypass per-IP rate limits or exhaust memory via /128 rotation.
func normalizeRateLimitIP(ip string) string {
	addr, err := netip.ParseAddr(strings.TrimSpace(ip))
	if err != nil {
		return ip
	}
	addr = addr.Unmap()
	if addr.Is6() {
		return netip.PrefixFrom(addr, 64).Masked().String()
	}
	return addr.String()
}

// allowRateLimitedIP enforces a sliding-window per-IP rate limit with IPv6 /64 normalization,
// amortized expired-key pruning (preventing O(N^2) scans), and a hard map cap (fail-closed 429).
func allowRateLimitedIP(mu *sync.Mutex, buckets map[string][]int64, lastPrune *int64, rawIP string, lim ipRateLimit) bool {
	ip := normalizeRateLimitIP(rawIP)
	now := time.Now().Unix()
	mu.Lock()
	defer mu.Unlock()

	maxKeys := lim.maxKeys
	if maxKeys <= 0 {
		maxKeys = maxRateLimitKeys
	}
	pruneExpired := func() {
		for k, times := range buckets {
			active := false
			for _, ts := range times {
				if now-ts < lim.windowSec {
					active = true
					break
				}
			}
			if !active {
				delete(buckets, k)
			}
		}
		if lastPrune != nil {
			*lastPrune = now
		}
	}

	prev, exists := buckets[ip]
	if !exists && len(buckets) >= maxKeys {
		if lastPrune == nil || *lastPrune == 0 || now-*lastPrune >= 60 {
			pruneExpired()
		}
		if len(buckets) >= maxKeys {
			return false
		}
	}

	kept := prev[:0]
	for _, ts := range prev {
		if now-ts < lim.windowSec {
			kept = append(kept, ts)
		}
	}
	if len(kept) >= lim.limit {
		buckets[ip] = kept
		return false
	}
	buckets[ip] = append(kept, now)
	return true
}

func (a *App) isAllowedOrigin(origin string, r *http.Request) bool {
	u, err := url.Parse(strings.TrimSpace(origin))
	if err != nil || u.Host == "" {
		return false
	}
	if strings.EqualFold(u.Host, r.Host) {
		return true
	}
	if a.cfg.PublicURL != "" {
		if pu, pErr := url.Parse(a.cfg.PublicURL); pErr == nil && pu.Host != "" && strings.EqualFold(u.Host, pu.Host) {
			return true
		}
	}
	return false
}

func isJSONMutationPath(p string) bool {
	return strings.HasPrefix(p, "/v1/")
}

func (a *App) checkBrowserMutationCSRF(w http.ResponseWriter, r *http.Request) bool {
	if r.Method == http.MethodGet || r.Method == http.MethodHead || r.Method == http.MethodOptions {
		return true
	}
	p := r.URL.Path
	// Public read-only / zero-state-mutation endpoints (intentionally CORS-enabled for offline verifiers & faucets).
	if p == "/v1/faucet" || p == "/v1/postage/sponsor" ||
		p == "/v1/verify" || p == "/v1/verify/bundle" || p == "/v1/verify/archive" ||
		p == "/v1/verify/lawbook" || p == "/v1/verify/instance" {
		return true
	}
	sfs := strings.ToLower(strings.TrimSpace(r.Header.Get("Sec-Fetch-Site")))
	if sfs == "cross-site" || sfs == "same-site" {
		writeJSON(w, http.StatusForbidden, map[string]string{"error": "cross-site or cross-port request blocked"})
		return false
	}
	if origin := strings.TrimSpace(r.Header.Get("Origin")); origin != "" && !a.isAllowedOrigin(origin, r) {
		writeJSON(w, http.StatusForbidden, map[string]string{"error": "cross-origin request blocked"})
		return false
	}
	// Require explicit custom header X-Nektar-CSRF: 1 on browser-initiated cookie/loopback mutations
	// (when Sec-Fetch-Site is sent by a browser without an explicit Bearer/API/payment header).
	if sfs != "" &&
		r.Header.Get("Authorization") == "" &&
		r.Header.Get("X-Nektar-Token") == "" &&
		r.Header.Get("X-BSV-Payment") == "" &&
		r.Header.Get(brc104.HeaderRequestID) == "" &&
		p != "/mcp" {
		if strings.TrimSpace(r.Header.Get("X-Nektar-CSRF")) != "1" {
			writeJSON(w, http.StatusForbidden, map[string]string{"error": "missing X-Nektar-CSRF: 1 header on browser mutation"})
			return false
		}
	}
	if isJSONMutationPath(p) && r.ContentLength != 0 {
		ct := strings.ToLower(strings.TrimSpace(r.Header.Get("Content-Type")))
		allowBinary := p == "/v1/verify/lawbook" || p == "/v1/verify/archive" ||
			(strings.HasPrefix(p, "/v1/lawbook/") && strings.HasSuffix(p, "/import"))
		isBinary := allowBinary && (strings.HasPrefix(ct, "application/octet-stream") || strings.HasPrefix(ct, "application/zip") || strings.HasPrefix(ct, "application/x-zip"))
		if ct != "" && !strings.HasPrefix(ct, "application/json") && !isBinary {
			writeJSON(w, http.StatusUnsupportedMediaType, map[string]string{"error": "Content-Type must be application/json"})
			return false
		}
	}
	return true
}

// withSecurityHeaders attaches baseline HTTP security headers to every response.
// HSTS is emitted when the request arrives over HTTPS (direct TLS, trusted X-Forwarded-Proto,
// or configured https:// PublicURL).
func (a *App) withSecurityHeaders(next http.Handler) http.Handler {
	const defaultCSP = "default-src 'self'; script-src 'self' 'unsafe-inline'; style-src 'self' 'unsafe-inline'; img-src 'self' data: blob:; connect-src 'self'; font-src 'self' data:; worker-src 'self'; manifest-src 'self'; object-src 'none'; base-uri 'self'; frame-ancestors 'self'"
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("Referrer-Policy", "strict-origin-when-cross-origin")
		h.Set("X-Frame-Options", "SAMEORIGIN")
		h.Set("Content-Security-Policy", defaultCSP)
		if isHTTPSRequest(r, a.cfg.PublicURL) {
			h.Set("Strict-Transport-Security", "max-age=31536000; includeSubDomains")
		}
		next.ServeHTTP(w, r)
	})
}

// withBrowserOriginGuard blocks DNS-rebinding Host headers on loopback listeners,
// rejects cross-site browser CSRF requests on mutation routes, and requires application/json
// for browser-originated JSON API mutations.
func (a *App) withBrowserOriginGuard(next http.Handler) http.Handler {
	loopbackOnly := !IsNonLoopbackListen(a.cfg.ListenAddr)
	var publicHost string
	if a.cfg.PublicURL != "" {
		if pu, err := url.Parse(a.cfg.PublicURL); err == nil {
			publicHost = strings.ToLower(pu.Host)
		}
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if loopbackOnly && r.Host != "" && r.RemoteAddr != "" && isLoopbackRequest(r) {
			if !isLoopbackHost(r.Host) && (publicHost == "" || strings.ToLower(r.Host) != publicHost) {
				writeJSON(w, http.StatusForbidden, map[string]string{"error": "forbidden host header"})
				return
			}
		}
		if !a.checkBrowserMutationCSRF(w, r) {
			return
		}
		next.ServeHTTP(w, r)
	})
}
