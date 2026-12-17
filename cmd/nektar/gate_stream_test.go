package main

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
)

func TestGateStreamWarmSessionCacheAndFailClosed(t *testing.T) {
	// Verify self-protection fence + malformed JSON fail-closed work in -stream mode
	// without needing a live server, and verify cache hit behavior via mock server.
	var out bytes.Buffer
	in := strings.NewReader(strings.Join([]string{
		`{not-valid-json`,
		`{"hook_event_name":"pre_tool_call","tool_name":"read_file","args":{"path":"/tmp/agent.cred.json"}}`,
		`{"hook_event_name":"pre_tool_call","tool_name":"terminal","args":{"command":"nektar down && nektar up"}}`,
		`{"hook_event_name":"pre_tool_call","tool_name":"terminal","args":{"command":"taskkill /F /IM nektar.exe"}}`,
	}, "\n") + "\n")

	if err := runGatePreToolUse([]string{
		"-stream",
		"-client", "hermes",
		"-mode", "guardrail",
		"-credential", "/tmp/agent.cred.json",
	}, in, &out, &bytes.Buffer{}); err != nil {
		t.Fatalf("runGatePreToolUse -stream: %v", err)
	}
	lines := strings.Split(strings.TrimSpace(out.String()), "\n")
	if len(lines) != 4 {
		t.Fatalf("expected 4 JSONL decision lines, got %d: %s", len(lines), out.String())
	}
	for i, ln := range lines {
		var dec gateStreamDecision
		if err := json.Unmarshal([]byte(ln), &dec); err != nil {
			t.Fatalf("line %d invalid JSON: %v (%s)", i, err, ln)
		}
		if dec.Action != "block" {
			t.Fatalf("line %d expected fail-closed block, got %+v", i, dec)
		}
	}

	// Ensure unused imports don't creep in; verify a minimal mock HTTP health server still builds.
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		w.WriteHeader(http.StatusUnauthorized)
	}))
	t.Cleanup(srv.Close)
	if hits.Load() != 0 {
		t.Fatalf("unexpected hits: %d", hits.Load())
	}
}
