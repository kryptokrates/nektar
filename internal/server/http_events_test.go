package server

import (
	"bufio"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/kryptokrates/nektar-core/bstack"
	"github.com/kryptokrates/nektar-core/chain"
	"github.com/kryptokrates/nektar-core/discovery"
	"github.com/kryptokrates/nektar-core/store"
	"github.com/kryptokrates/nektar/internal/judge"

	"github.com/kryptokrates/nektar-core/protocol"
)

func TestJudgeEventsSSEAuthAndNoSecretLeak(t *testing.T) {
	db, err := store.Open(t.TempDir() + "/judge.sqlite")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	port, err := chain.Open(context.Background(), chain.Config{Network: "memory", DataDir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = port.Close() })
	mem, err := judge.New(db, port, bstack.NewGroupRegistry(), bstack.NewMemoryObjectStore(), judge.Config{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = mem.Close() })

	app, err := NewApp(mem, Config{
		OperatorPubKey: port.IdentityPubHex(),
		OperatorToken:  "op-sse-test-token",
		Discovery:      discovery.New(mem.Base(), nil, nil),
		ToolProfile:    "judge",
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(app.Close)
	ts := httptest.NewServer(app.Handler())
	defer ts.Close()

	// Unauthenticated /events MUST be rejected (401).
	unauth, err := http.Get(ts.URL + "/events")
	if err != nil {
		t.Fatal(err)
	}
	_ = unauth.Body.Close()
	if unauth.StatusCode != http.StatusUnauthorized {
		t.Fatalf("expected 401 on unauthenticated GET /events, got %d", unauth.StatusCode)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, ts.URL+"/events", nil)
	req.Header.Set("Authorization", "Bearer op-sse-test-token")
	resp, err := (&http.Client{}).Do(req)
	if err != nil {
		t.Fatalf("GET /events: %v", err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 on authenticated GET /events, got %d", resp.StatusCode)
	}

	sc := bufio.NewScanner(resp.Body)
	if !sc.Scan() || !strings.Contains(sc.Text(), `"topic":"connected"`) {
		t.Fatalf("expected connected SSE frame, got %q err=%v", sc.Text(), sc.Err())
	}

	secretTarget := "cat /home/dev/.env.prod"
	app.publishAdjudicationEvent(
		judge.AdjudicateInput{
			Shard: "safety",
			ContextAttrs: map[string]string{
				"gate_harness":    "claude",
				"gate_tool_class": "shell",
				"gate_target":     secretTarget,
			},
		},
		&judge.AdjudicateResult{
			Shard:       "safety",
			Verdict:     protocol.VerdictDenied,
			DerivedTier: 0,
		},
	)

	var frame string
	for sc.Scan() {
		l := sc.Text()
		if strings.HasPrefix(l, "data: ") {
			frame = l
			break
		}
	}
	if frame == "" {
		t.Fatalf("expected adjudication SSE frame, err=%v", sc.Err())
	}
	if strings.Contains(frame, secretTarget) || strings.Contains(frame, ".env.prod") {
		t.Fatalf("SSE frame leaked raw command target: %s", frame)
	}
	var ev map[string]any
	if err := json.Unmarshal([]byte(strings.TrimPrefix(frame, "data: ")), &ev); err != nil {
		t.Fatalf("invalid SSE JSON %q: %v", frame, err)
	}
	if ev["topic"] != "adjudication:safety" {
		t.Fatalf("expected topic=adjudication:safety, got %+v", ev)
	}
}
