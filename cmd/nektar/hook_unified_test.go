package main

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestUnifiedHookLifecycleForwardingAndFailOpen(t *testing.T) {
	var gotProvider, gotEvent, gotBody string
	compSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/hooks/event" {
			http.NotFound(w, r)
			return
		}
		gotProvider = r.URL.Query().Get("provider")
		gotEvent = r.URL.Query().Get("event")
		b, _ := io.ReadAll(r.Body)
		gotBody = strings.TrimSpace(string(b))
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"additionalContext":"[Nektar Memory] project/nektar#1"}`))
	}))
	defer compSrv.Close()

	t.Setenv("NEKTAR_MEMORY_URL", compSrv.URL)
	t.Setenv("NEKTAR_MEMORY_TOKEN", "test-tok")

	// JSONC input with // comment and trailing comma should be normalized before forwarding.
	jsoncInput := "// IDE comment\n{\n  \"hook_event_name\": \"SessionStart\",\n  \"cwd\": \"/repo\",\n}\n"
	var out, errBuf bytes.Buffer
	if err := runUnifiedHook([]string{"--client", "claude"}, strings.NewReader(jsoncInput), &out, &errBuf); err != nil {
		t.Fatalf("runUnifiedHook SessionStart: %v (stderr=%s)", err, errBuf.String())
	}
	if gotProvider != "claude-code" || gotEvent != "SessionStart" {
		t.Fatalf("got provider=%q event=%q, want claude-code / SessionStart", gotProvider, gotEvent)
	}
	if strings.Contains(gotBody, "//") || strings.Contains(gotBody, ",\n}") {
		t.Fatalf("expected StripJSONC body forwarded to companion, got: %s", gotBody)
	}
	if !strings.Contains(out.String(), "project/nektar#1") {
		t.Fatalf("expected additionalContext on stdout, got: %s", out.String())
	}

	// Offline companion must fail open cleanly (emitting `{}` for non-Codex and empty stdout for Codex).
	t.Setenv("NEKTAR_MEMORY_URL", "http://127.0.0.1:1")
	out.Reset()
	if err := runUnifiedHook([]string{"run", "--provider=claude-code"}, strings.NewReader(`{"hook_event_name":"Stop"}`), &out, &errBuf); err != nil {
		t.Fatalf("offline Stop should fail open: %v", err)
	}
	if strings.TrimSpace(out.String()) != "{}" {
		t.Fatalf("expected fail-open `{}` for claude, got %q", out.String())
	}
	out.Reset()
	if err := runUnifiedHook([]string{"run", "--provider=codex", "--async"}, strings.NewReader(`{"hook_event_name":"PostToolUse"}`), &out, &errBuf); err != nil {
		t.Fatalf("offline Codex PostToolUse should fail open: %v", err)
	}
	if strings.TrimSpace(out.String()) != "" {
		t.Fatalf("expected empty fail-open stdout for codex, got %q", out.String())
	}
}

func TestUnifiedHookDynamicWorkspaceSpaceAndSelfProtection(t *testing.T) {
	tmpRepo := t.TempDir()
	if err := os.MkdirAll(filepath.Join(tmpRepo, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	gotSpace := resolveHookWorkspaceSpace(tmpRepo)
	if !strings.HasPrefix(gotSpace, "project/") {
		t.Fatalf("resolveHookWorkspaceSpace(%q) = %q, want project/* prefix", tmpRepo, gotSpace)
	}

	// Self-protection fence must block tampering with ~/.gemini/config/hooks.json even before any daemon call.
	fakeCred := filepath.Join(t.TempDir(), "protect-gate-antigravity.cred.json")
	payload, _ := json.Marshal(map[string]any{
		"toolCall": map[string]any{
			"name": "write_file",
			"args": map[string]any{
				"Path": fakeCred,
			},
		},
		"cwd": tmpRepo,
	})
	var out, errBuf bytes.Buffer
	_ = runUnifiedHook([]string{"--client", "antigravity", "--event=PreToolUse", "-credential", fakeCred}, bytes.NewReader(payload), &out, &errBuf)
	var resp map[string]any
	if err := json.Unmarshal(out.Bytes(), &resp); err != nil {
		t.Fatalf("decode Antigravity deny JSON: %v (raw=%s)", err, out.String())
	}
	if resp["decision"] != "deny" {
		t.Fatalf("expected self-protection fence deny, got %+v", resp)
	}
}

func TestUnifiedHookCredentialFreeLoopbackPublicSafetyBlock(t *testing.T) {
	judgeSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/tools/adjudicate" {
			http.NotFound(w, r)
			return
		}
		var req map[string]any
		_ = json.NewDecoder(r.Body).Decode(&req)
		attrs, _ := req["contextAttrs"].(map[string]any)
		w.Header().Set("Content-Type", "application/json")
		if tgt, _ := attrs["gate_target"].(string); strings.Contains(tgt, "rm -rf") {
			_, _ = w.Write([]byte(`{"verdict":"DENIED","receiptToken":"nektarr1.TEST_PUBLIC_BLOCK"}`))
			return
		}
		_, _ = w.Write([]byte(`{"verdict":"UNPROVABLE","receiptToken":"nektarr1.TEST_PUBLIC_PASS"}`))
	}))
	defer judgeSrv.Close()

	t.Setenv("HOME", t.TempDir())
	t.Setenv("USERPROFILE", t.TempDir())
	t.Setenv("NEKTAR_HTTP_TOKEN", "loopback-tok")

	var out, errBuf bytes.Buffer
	err := runUnifiedHook(
		[]string{"--client", "hermes", "-server", judgeSrv.URL},
		strings.NewReader(`{"hook_event_name":"pre_tool_call","tool_name":"terminal","args":{"command":"rm -rf /"}}`),
		&out, &errBuf,
	)
	if err == nil || !strings.Contains(out.String(), `"action":"block"`) || !strings.Contains(out.String(), "nektarr1.TEST_PUBLIC_BLOCK") {
		t.Fatalf("expected credential-free Public safety block with receipt, err=%v stdout=%s", err, out.String())
	}
}
