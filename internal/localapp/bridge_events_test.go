package localapp

import (
	"bufio"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestBridgeNormalizedSSEAndGateEvents(t *testing.T) {
	memSSE := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		flusher, _ := w.(http.Flusher)
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = w.Write([]byte("event: shard:nedzo\ndata: {\"client\":\"claude-code\",\"op\":\"write\"}\n\n"))
		if flusher != nil {
			flusher.Flush()
		}
		time.Sleep(150 * time.Millisecond)
	}))
	defer memSSE.Close()

	var mu sync.Mutex
	gates := []GateDecision{
		{AtUnix: 100, Agent: "claude", Decision: "ALLOWED", Category: "git", Why: "initial"},
	}

	b, err := newBridgeServer(Config{
		Version: "test",
		DataDir: t.TempDir(),
		CWD:     t.TempDir(),
		ResolveEndpoints: func() Endpoints {
			return Endpoints{MemoryURL: memSSE.URL, MemoryToken: "mem-tok", JudgeURL: memSSE.URL, JudgeToken: "judge-tok"}
		},
		LoadGateDecisions: func() []GateDecision {
			mu.Lock()
			defer mu.Unlock()
			out := make([]GateDecision, len(gates))
			copy(out, gates)
			return out
		},
	})
	if err != nil {
		t.Fatalf("newBridgeServer: %v", err)
	}
	defer b.close()

	// 1. Named SSE event from nektar-memory is flattened into unnamed `data:` frame with topic preserved.
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, b.baseURL+"/api/host/memory-events?s="+b.sessionTok, nil)
	resp, err := (&http.Client{}).Do(req)
	if err != nil {
		t.Fatalf("GET memory-events: %v", err)
	}
	defer func() { _ = resp.Body.Close() }()
	sc := bufio.NewScanner(resp.Body)
	if !sc.Scan() {
		t.Fatalf("expected SSE line from memory-events, err=%v", sc.Err())
	}
	line := sc.Text()
	if !strings.HasPrefix(line, "data: ") {
		t.Fatalf("expected unnamed data frame, got %q", line)
	}
	var payload map[string]any
	if err := json.Unmarshal([]byte(strings.TrimPrefix(line, "data: ")), &payload); err != nil {
		t.Fatalf("invalid SSE JSON %q: %v", line, err)
	}
	if payload["topic"] != "shard:nedzo" || payload["client"] != "claude-code" {
		t.Fatalf("expected topic=shard:nedzo and client=claude-code, got %+v", payload)
	}

	// 2. Unauthenticated query session is rejected.
	badResp, err := http.Get(b.baseURL + "/api/host/gate-events?s=wrong")
	if err != nil {
		t.Fatal(err)
	}
	_ = badResp.Body.Close()
	if badResp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("expected 401 on wrong session token, got %d", badResp.StatusCode)
	}

	// 3. New gate decision is pushed live over /api/host/gate-events.
	gCtx, gCancel := context.WithTimeout(context.Background(), 4*time.Second)
	defer gCancel()
	gReq, _ := http.NewRequestWithContext(gCtx, http.MethodGet, b.baseURL+"/api/host/gate-events?s="+b.sessionTok, nil)
	gResp, err := (&http.Client{}).Do(gReq)
	if err != nil {
		t.Fatalf("GET gate-events: %v", err)
	}
	defer func() { _ = gResp.Body.Close() }()
	gSc := bufio.NewScanner(gResp.Body)
	if !gSc.Scan() || !strings.Contains(gSc.Text(), `"topic":"connected"`) {
		t.Fatalf("expected connected frame from gate-events, got %q err=%v", gSc.Text(), gSc.Err())
	}
	mu.Lock()
	gates = append([]GateDecision{{AtUnix: 200, Agent: "hermes", Decision: "BLOCKED", Category: "shell", Why: "strict default-deny"}}, gates...)
	mu.Unlock()

	var gotGate string
	for gSc.Scan() {
		l := gSc.Text()
		if strings.HasPrefix(l, "data: ") {
			gotGate = l
			break
		}
	}
	if !strings.Contains(gotGate, `"agent":"hermes"`) || !strings.Contains(gotGate, `"decision":"BLOCKED"`) {
		t.Fatalf("expected live gate decision frame, got %q", gotGate)
	}
}
