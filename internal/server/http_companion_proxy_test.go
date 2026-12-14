package server

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestCompanionMemoryProxyStatusAndServerSideTokenInjection(t *testing.T) {
	// Mock headless nektar-memory companion requiring Bearer token.
	const wantTok = "companion-secret-tok-991"
	var sawAuth, sawPath string
	mockMem := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v1/health" {
			writeJSON(w, http.StatusOK, map[string]any{
				"ok":         true,
				"version":    "0.2.0",
				"network":    "memory",
				"ilangCanon": map[string]any{"offline": true},
			})
			return
		}
		sawAuth = r.Header.Get("Authorization")
		sawPath = r.URL.Path
		if sawAuth != "Bearer "+wantTok {
			writeJSON(w, http.StatusUnauthorized, map[string]any{"ok": false, "error": "unauthorized"})
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"spaces": []map[string]any{{"repo": "my-brain"}}})
	}))
	defer mockMem.Close()

	t.Setenv("NEKTAR_MEMORY_URL", mockMem.URL)
	t.Setenv("NEKTAR_MEMORY_TOKEN", wantTok)

	app, _ := newTestAuthApp(t, Config{})
	ts := httptest.NewServer(app.Handler())
	defer ts.Close()

	// 1. GET /v1/companion/status reports connected=true & offline iLang canon.
	resp, err := ts.Client().Get(ts.URL + "/v1/companion/status")
	if err != nil {
		t.Fatalf("GET /v1/companion/status: %v", err)
	}
	defer func() { _ = resp.Body.Close() }()
	var st CompanionMemoryStatus
	if err := json.NewDecoder(resp.Body).Decode(&st); err != nil {
		t.Fatalf("decode status: %v", err)
	}
	if !st.Connected || st.Version != "0.2.0" {
		t.Fatalf("expected connected companion v0.2.0, got %+v", st)
	}

	// 2. GET /v1/companion/memory/spaces forwards cleanly to /v1/spaces with server-side Bearer injection!
	pResp, err := ts.Client().Get(ts.URL + "/v1/companion/memory/spaces")
	if err != nil {
		t.Fatalf("GET /v1/companion/memory/spaces: %v", err)
	}
	defer func() { _ = pResp.Body.Close() }()
	if pResp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 from companion proxy, got %d (sawAuth=%q sawPath=%q)", pResp.StatusCode, sawAuth, sawPath)
	}
	if sawAuth != "Bearer "+wantTok || !strings.HasPrefix(sawPath, "/v1/spaces") {
		t.Fatalf("unexpected upstream call: auth=%q path=%q", sawAuth, sawPath)
	}
}
