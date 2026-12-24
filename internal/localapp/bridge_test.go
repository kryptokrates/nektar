package localapp

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestBridgeSessionAuthHostGuardAndLoopbackProxy(t *testing.T) {
	var gotJudgeBearer, gotMemBearer, gotMemEscapedPath string
	mockJudge := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotJudgeBearer = r.Header.Get("Authorization")
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"ok":true,"network":"main"}`))
	}))
	defer mockJudge.Close()

	mockMem := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotMemBearer = r.Header.Get("Authorization")
		gotMemEscapedPath = r.URL.EscapedPath()
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"ok":true,"app":"nektar-memory"}`))
	}))
	defer mockMem.Close()

	curMode := ModeGuardrail
	b, err := newBridgeServer(Config{
		Version: "1.3.0-test",
		Network: "main",
		DataDir: t.TempDir(),
		CWD:     t.TempDir(),
		ResolveEndpoints: func() Endpoints {
			return Endpoints{
				JudgeURL:    mockJudge.URL,
				JudgeToken:  "judge-op-tok",
				MemoryURL:   mockMem.URL,
				MemoryToken: "mem-http-tok",
			}
		},
		LoadDiscipline: func() DisciplineInfo {
			return DisciplineInfo{RequireVerify: curMode == ModeStrict, TDD: curMode == ModeStrict}
		},
		SetMode: func(_ context.Context, m RuleMode, _ string) (string, error) {
			curMode = m
			return "ok", nil
		},
		VerifyPayload: func(_ context.Context, filename string, rawBytes []byte, textInput string) (string, error) {
			if len(rawBytes) > 0 {
				return "verified:" + filename, nil
			}
			return "verified:" + textInput, nil
		},
	})
	if err != nil {
		t.Fatalf("newBridgeServer: %v", err)
	}
	defer b.close()

	cli := &http.Client{}

	// 1. Static embedded index.html loads on exact loopback Host, rejects DNS-rebinding Host.
	respIndex, err := cli.Get(b.baseURL + "/")
	if err != nil {
		t.Fatalf("GET /: %v", err)
	}
	rawIndex, _ := io.ReadAll(respIndex.Body)
	_ = respIndex.Body.Close()
	if respIndex.StatusCode != http.StatusOK || !strings.Contains(string(rawIndex), "tab-memory") || !strings.Contains(string(rawIndex), "tab-law") || !strings.Contains(string(rawIndex), "/logo.svg") {
		t.Fatalf("expected Startpage-Unified Control Panel HTML, got code=%d len=%d", respIndex.StatusCode, len(rawIndex))
	}
	respFont, err := cli.Get(b.baseURL + "/fonts/plus-jakarta-sans-latin.woff2")
	if err != nil {
		t.Fatalf("GET offline WOFF2 font: %v", err)
	}
	fontBytes, _ := io.ReadAll(respFont.Body)
	_ = respFont.Body.Close()
	if respFont.StatusCode != http.StatusOK || len(fontBytes) < 20_000 {
		t.Fatalf("expected embedded offline WOFF2 font (>=20KB), got code=%d len=%d", respFont.StatusCode, len(fontBytes))
	}

	rebindReq, _ := http.NewRequest(http.MethodGet, b.baseURL+"/", nil)
	rebindReq.Host = "evil.attacker.invalid"
	respRebind, err := cli.Do(rebindReq)
	if err != nil {
		t.Fatalf("rebind req: %v", err)
	}
	_ = respRebind.Body.Close()
	if respRebind.StatusCode != http.StatusForbidden {
		t.Fatalf("SECURITY REGRESSION: expected 403 on DNS-rebinding Host header, got %d", respRebind.StatusCode)
	}

	// 2. /api/host/state without X-Nektar-App-Session MUST fail closed with 401.
	respNoAuth, err := cli.Get(b.baseURL + "/api/host/state")
	if err != nil {
		t.Fatal(err)
	}
	_ = respNoAuth.Body.Close()
	if respNoAuth.StatusCode != http.StatusUnauthorized {
		t.Fatalf("SECURITY REGRESSION: expected 401 without session token, got %d", respNoAuth.StatusCode)
	}

	doAuth := func(method, path string, body any) (int, map[string]any) {
		var buf bytes.Buffer
		if body != nil {
			_ = json.NewEncoder(&buf).Encode(body)
		}
		req, _ := http.NewRequest(method, b.baseURL+path, &buf)
		req.Header.Set(sessionHeaderName, b.sessionTok)
		if body != nil {
			req.Header.Set("Content-Type", "application/json")
		}
		r, rErr := cli.Do(req)
		if rErr != nil {
			t.Fatalf("%s %s: %v", method, path, rErr)
		}
		defer func() { _ = r.Body.Close() }()
		var out map[string]any
		_ = json.NewDecoder(r.Body).Decode(&out)
		return r.StatusCode, out
	}

	// 3. Authenticated state, persistent alert dismissal, mode switch, and loopback token injection.
	code, stOut := doAuth(http.MethodGet, "/api/host/state", nil)
	if code != http.StatusOK || stOut["mode"] != string(ModeGuardrail) {
		t.Fatalf("expected Guardrail state, got code=%d out=%+v", code, stOut)
	}
	code, _ = doAuth(http.MethodPost, "/api/host/dismiss", map[string]any{"key": "drifted", "fingerprint": "drifted:3"})
	if code != http.StatusOK {
		t.Fatalf("dismiss failed: %d", code)
	}
	code, modeOut := doAuth(http.MethodPost, "/api/host/mode", map[string]any{"mode": "Strict"})
	if code != http.StatusOK || modeOut["mode"] != string(ModeStrict) {
		t.Fatalf("mode switch failed: code=%d out=%+v", code, modeOut)
	}

	code, _ = doAuth(http.MethodGet, "/api/judge/v1/status", nil)
	if code != http.StatusOK || gotJudgeBearer != "Bearer judge-op-tok" {
		t.Fatalf("judge proxy failed to inject server-side bearer token: code=%d bearer=%q", code, gotJudgeBearer)
	}
	code, _ = doAuth(http.MethodGet, "/api/memory/v1/health", nil)
	if code != http.StatusOK || gotMemBearer != "Bearer mem-http-tok" {
		t.Fatalf("memory proxy failed to inject server-side bearer token: code=%d bearer=%q", code, gotMemBearer)
	}
	code, _ = doAuth(http.MethodPost, "/api/memory/v1/spaces/project%2Fnektar/view-as", map[string]any{"space": "project/nektar"})
	if code != http.StatusOK || gotMemEscapedPath != "/v1/spaces/project%2Fnektar/view-as" {
		t.Fatalf("memory proxy dropped %%2F escaping on space route: code=%d got=%q", code, gotMemEscapedPath)
	}

	code, vOut := doAuth(http.MethodPost, "/api/host/verify", map[string]any{
		"filename":      "card.proof.html",
		"payloadBase64": base64.StdEncoding.EncodeToString([]byte("<html>proof</html>")),
	})
	if code != http.StatusOK || vOut["ok"] != true || vOut["detail"] != "verified:card.proof.html" {
		t.Fatalf("expected in-memory /api/host/verify to succeed without path prompt, got code=%d out=%+v", code, vOut)
	}
}
