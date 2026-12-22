package server

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
)

func TestStdioBridgeUnifiedCompanionMultiplexing(t *testing.T) {
	var judgeVerifyCalls atomic.Int32
	var compRememberCalls atomic.Int32
	var compVerifyCalls atomic.Int32

	judgeSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v1/health" {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"ok":true,"network":"main"}`))
			return
		}
		var req struct {
			ID     any    `json:"id"`
			Method string `json:"method"`
			Params struct {
				Name string `json:"name"`
			} `json:"params"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		w.Header().Set("Content-Type", "application/json")
		switch req.Method {
		case "tools/list":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"jsonrpc": "2.0",
				"id":      req.ID,
				"result": map[string]any{
					"tools": []map[string]any{
						{"name": "rules", "description": "judge rules"},
						{"name": "verify", "description": "judge verify"},
					},
				},
			})
		case "tools/call":
			if req.Params.Name == "verify" {
				judgeVerifyCalls.Add(1)
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"jsonrpc": "2.0",
				"id":      req.ID,
				"result":  map[string]any{"source": "judge", "tool": req.Params.Name},
			})
		}
	}))
	defer judgeSrv.Close()

	compSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if got := r.Header.Get("Authorization"); got != "Bearer comp-tok-42" {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		var req struct {
			ID     any    `json:"id"`
			Method string `json:"method"`
			Params struct {
				Name string `json:"name"`
			} `json:"params"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		w.Header().Set("Content-Type", "text/event-stream")
		var payload map[string]any
		switch req.Method {
		case "tools/list":
			payload = map[string]any{
				"jsonrpc": "2.0",
				"id":      req.ID,
				"result": map[string]any{
					"tools": []map[string]any{
						{"name": "remember", "description": "save note"},
						{"name": "recall", "description": "search notes"},
						{"name": "verify", "description": "companion verify (must not shadow judge)"},
					},
				},
			}
		case "tools/call":
			switch req.Params.Name {
			case "remember":
				compRememberCalls.Add(1)
			case "verify":
				compVerifyCalls.Add(1)
			}
			payload = map[string]any{
				"jsonrpc": "2.0",
				"id":      req.ID,
				"result":  map[string]any{"source": "companion", "tool": req.Params.Name},
			}
		}
		b, _ := json.Marshal(payload)
		_, _ = w.Write([]byte("event: message\ndata: " + string(b) + "\n\n"))
	}))
	defer compSrv.Close()

	stdin := strings.Join([]string{
		`{"jsonrpc":"2.0","id":1,"method":"tools/list","params":{}}`,
		`{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"remember","arguments":{"text":"hi"}}}`,
		`{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"verify","arguments":{"token":"nektarr1.x"}}}`,
	}, "\n") + "\n"

	var stdout bytes.Buffer
	err := RunStdioBridgeWithOptions(context.Background(), StdioBridgeOptions{
		DaemonURL:            judgeSrv.URL,
		CompanionMemoryURL:   compSrv.URL,
		CompanionMemoryToken: "comp-tok-42",
	}, strings.NewReader(stdin), &stdout)
	if err != nil {
		t.Fatalf("RunStdioBridgeWithOptions: %v", err)
	}

	lines := strings.Split(strings.TrimSpace(stdout.String()), "\n")
	if len(lines) != 3 {
		t.Fatalf("expected 3 JSON-RPC response lines, got %d:\n%s", len(lines), stdout.String())
	}

	byID := make(map[int]string, len(lines))
	for _, ln := range lines {
		var env struct {
			ID int `json:"id"`
		}
		if err := json.Unmarshal([]byte(ln), &env); err == nil {
			byID[env.ID] = ln
		}
	}

	var listResp struct {
		Result struct {
			Tools []struct {
				Name        string `json:"name"`
				Description string `json:"description"`
			} `json:"tools"`
		} `json:"result"`
	}
	if err := json.Unmarshal([]byte(byID[1]), &listResp); err != nil {
		t.Fatalf("decode tools/list: %v", err)
	}
	seen := make(map[string]string)
	for _, tool := range listResp.Result.Tools {
		seen[tool.Name] = tool.Description
	}
	if len(listResp.Result.Tools) != 4 {
		t.Fatalf("expected 4 deduplicated tools (rules, verify, remember, recall), got %d: %+v", len(listResp.Result.Tools), listResp.Result.Tools)
	}
	if seen["verify"] != "judge verify" {
		t.Fatalf("expected judge verify to win deduplication, got %q", seen["verify"])
	}
	if seen["remember"] != "save note" || seen["recall"] != "search notes" {
		t.Fatalf("missing companion memory tools in merged list: %+v", seen)
	}

	if !strings.Contains(byID[2], `"source":"companion"`) || compRememberCalls.Load() != 1 {
		t.Fatalf("expected remember call routed to companion, got line=%s calls=%d", byID[2], compRememberCalls.Load())
	}
	if !strings.Contains(byID[3], `"source":"judge"`) || judgeVerifyCalls.Load() != 1 || compVerifyCalls.Load() != 0 {
		t.Fatalf("expected verify call routed to judge, got line=%s judge=%d comp=%d", byID[3], judgeVerifyCalls.Load(), compVerifyCalls.Load())
	}
}

func TestStdioBridgeCompanionGracefulOfflineAndLoopbackGuard(t *testing.T) {
	if ep, _, _ := resolveCompanionBridgeEndpoint(StdioBridgeOptions{CompanionMemoryURL: "https://evil.example.com"}); ep != "" {
		t.Fatalf("expected non-loopback companion URL to be rejected, got %q", ep)
	}

	judgeSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"jsonrpc":"2.0","id":1,"result":{"tools":[{"name":"rules"}]}}`))
	}))
	defer judgeSrv.Close()

	deadComp := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {}))
	deadURL := deadComp.URL
	deadComp.Close()

	var stdout bytes.Buffer
	err := RunStdioBridgeWithOptions(context.Background(), StdioBridgeOptions{
		DaemonURL:          judgeSrv.URL,
		CompanionMemoryURL: deadURL,
	}, strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"tools/list","params":{}}`+"\n"), &stdout)
	if err != nil {
		t.Fatalf("RunStdioBridgeWithOptions offline companion: %v", err)
	}
	if !strings.Contains(stdout.String(), `"rules"`) {
		t.Fatalf("expected judge tools returned when companion offline, got: %s", stdout.String())
	}
}

func TestStdioBridgeAutoDiscoverRetriesColdBootCompanion(t *testing.T) {
	var attempts atomic.Int32
	compDir := t.TempDir()

	judgeSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"jsonrpc":"2.0","id":1,"result":{"tools":[{"name":"rules"},{"name":"adjudicate"},{"name":"verify"}]}}`))
	}))
	defer judgeSrv.Close()

	compSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := attempts.Add(1)
		if n == 1 {
			// Simulate companion still initializing on the first probe, then writing http-token before retry.
			_ = writeTestCompanionToken(compDir, "late-boot-tok")
			http.Error(w, "starting", http.StatusServiceUnavailable)
			return
		}
		if r.Header.Get("Authorization") != "Bearer late-boot-tok" {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"jsonrpc":"2.0","id":1,"result":{"tools":[{"name":"remember"},{"name":"recall"},{"name":"groundedAnswer"},{"name":"spaces"},{"name":"hygiene"},{"name":"handoff"},{"name":"verify"}]}}`))
	}))
	defer compSrv.Close()

	t.Setenv("NEKTAR_MEMORY_URL", compSrv.URL)

	var stdout bytes.Buffer
	err := RunStdioBridgeWithOptions(context.Background(), StdioBridgeOptions{
		DaemonURL:             judgeSrv.URL,
		PinnedDataDir:         compDir,
		AutoDiscoverCompanion: true,
	}, strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"tools/list","params":{}}`+"\n"), &stdout)
	if err != nil {
		t.Fatalf("RunStdioBridgeWithOptions cold-boot retry: %v", err)
	}
	got := stdout.String()
	for _, want := range []string{`"rules"`, `"adjudicate"`, `"verify"`, `"remember"`, `"recall"`, `"groundedAnswer"`, `"spaces"`, `"hygiene"`, `"handoff"`} {
		if !strings.Contains(got, want) {
			t.Fatalf("expected unified cold-boot tools/list to include %s, got: %s", want, got)
		}
	}
	if attempts.Load() < 2 {
		t.Fatalf("expected cold-boot retry on transient 503, got %d attempt(s)", attempts.Load())
	}
}

func writeTestCompanionToken(pinnedDir, tok string) error {
	memDir := filepath.Join(pinnedDir, "memory")
	if err := os.MkdirAll(memDir, 0o700); err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(memDir, "http-token"), []byte(tok+"\n"), 0o600)
}

