package server

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httputil"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// CompanionMemoryStatus reports whether the optional headless `nektar-memory` companion daemon
// (`:18422` Mainnet / `:18432` Testnet) is reachable from the unified Nektar Console.
// Zero Go packages from `nektar-memory` are imported — communication is strictly HTTP across the Glass Wall.
type CompanionMemoryStatus struct {
	Connected    bool           `json:"connected"`
	BaseURL      string         `json:"baseUrl"`
	Version      string         `json:"version,omitempty"`
	Network      string         `json:"network,omitempty"`
	IdentityPub  string         `json:"identityPub,omitempty"`
	SessionCount int            `json:"sessionCount,omitempty"`
	Judge        map[string]any `json:"judge,omitempty"`
	ILangCanon   map[string]any `json:"ilangCanon,omitempty"`
	StartCommand string         `json:"startCommand"`
	Error        string         `json:"error,omitempty"`
}

func (a *App) registerCompanionProxyRoutes(mux *http.ServeMux) {
	mux.Handle("GET /v1/companion/status", a.withAuth(http.HandlerFunc(a.handleCompanionStatus)))
	mux.Handle("/v1/companion/memory/", a.withOperatorAuth(http.HandlerFunc(a.handleCompanionMemoryProxy)))
}

func (a *App) resolveCompanionMemoryTarget() (*url.URL, string) {
	netName := "main"
	if a.mem != nil && a.mem.Chain() != nil && strings.TrimSpace(a.mem.Chain().Network()) != "" {
		netName = strings.ToLower(strings.TrimSpace(a.mem.Chain().Network()))
	}
	rawURL := strings.TrimSpace(os.Getenv("NEKTAR_MEMORY_URL"))
	if rawURL == "" {
		if netName == "testnet" {
			rawURL = "http://127.0.0.1:18432"
		} else {
			rawURL = "http://127.0.0.1:18422"
		}
	}
	u, err := url.Parse(strings.TrimRight(rawURL, "/"))
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		u, _ = url.Parse("http://127.0.0.1:18422")
	}
	tok := strings.TrimSpace(os.Getenv("NEKTAR_MEMORY_TOKEN"))
	if tok == "" {
		if home, hErr := os.UserHomeDir(); hErr == nil && home != "" {
			sub := "main"
			if netName == "testnet" {
				sub = "test"
			}
			if rawTok, rErr := os.ReadFile(filepath.Join(home, ".nektar-memory", sub, "http-token")); rErr == nil {
				tok = strings.TrimSpace(string(rawTok))
			}
		}
	}
	return u, tok
}

func (a *App) handleCompanionStatus(w http.ResponseWriter, r *http.Request) {
	target, _ := a.resolveCompanionMemoryTarget()
	st := CompanionMemoryStatus{
		Connected:    false,
		BaseURL:      target.String(),
		StartCommand: "nektar-memory up",
	}
	ctx, cancel := context.WithTimeout(r.Context(), 900*time.Millisecond)
	defer cancel()
	client := &http.Client{Timeout: 900 * time.Millisecond}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, target.String()+"/v1/health", nil)
	if err != nil {
		st.Error = err.Error()
		writeJSON(w, http.StatusOK, st)
		return
	}
	resp, err := client.Do(req)
	if err != nil {
		st.Error = "companion daemon not running"
		writeJSON(w, http.StatusOK, st)
		return
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		st.Error = "companion health returned HTTP " + resp.Status
		writeJSON(w, http.StatusOK, st)
		return
	}
	var payload struct {
		OK           bool           `json:"ok"`
		Version      string         `json:"version"`
		Network      string         `json:"network"`
		IdentityPub  string         `json:"identityPub"`
		SessionCount int            `json:"sessionCount"`
		Judge        map[string]any `json:"judge"`
		ILangCanon   map[string]any `json:"ilangCanon"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&payload); err != nil {
		st.Error = "invalid companion health response"
		writeJSON(w, http.StatusOK, st)
		return
	}
	st.Connected = payload.OK
	st.Version = payload.Version
	st.Network = payload.Network
	st.IdentityPub = payload.IdentityPub
	st.SessionCount = payload.SessionCount
	st.Judge = payload.Judge
	st.ILangCanon = payload.ILangCanon
	writeJSON(w, http.StatusOK, st)
}

func (a *App) handleCompanionMemoryProxy(w http.ResponseWriter, r *http.Request) {
	target, tok := a.resolveCompanionMemoryTarget()
	suffix := strings.TrimPrefix(r.URL.Path, "/v1/companion/memory")
	if suffix == "" || suffix == "/" {
		suffix = "/health"
	}
	upstreamPath := "/v1" + suffix
	if suffix == "/events" {
		upstreamPath = "/events"
	}
	proxy := &httputil.ReverseProxy{
		Rewrite: func(pr *httputil.ProxyRequest) {
			pr.SetURL(target)
			pr.Out.URL.Path = upstreamPath
			pr.Out.URL.RawPath = ""
			pr.Out.URL.RawQuery = r.URL.RawQuery
			pr.Out.Host = target.Host
			// Strip browser origin/CSRF headers so loopback companion sees a trusted server-side proxy call.
			pr.Out.Header.Del("Origin")
			pr.Out.Header.Del("Sec-Fetch-Site")
			pr.Out.Header.Del("Cookie")
			pr.Out.Header.Set("X-Nektar-CSRF", "1")
			if tok != "" {
				pr.Out.Header.Set("Authorization", "Bearer "+tok)
			}
		},
		ErrorHandler: func(rw http.ResponseWriter, _ *http.Request, err error) {
			writeJSON(rw, http.StatusBadGateway, map[string]any{
				"ok":    false,
				"error": "companion nektar-memory unreachable (" + target.String() + "): " + err.Error(),
			})
		},
	}
	proxy.ServeHTTP(w, r)
}
