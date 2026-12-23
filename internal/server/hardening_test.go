package server

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/kryptokrates/nektar-core/bstack"
	"github.com/kryptokrates/nektar-core/chain"
	"github.com/kryptokrates/nektar-core/hub"
	"github.com/kryptokrates/nektar/internal/judge"
	"github.com/kryptokrates/nektar/internal/reasoning"
	"github.com/kryptokrates/nektar-core/store"
)

func TestServerSecurityOAuthProxyAdaptersMetricsAndBadge(t *testing.T) {
	ctx := context.Background()
	db, err := store.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	port, err := chain.Open(ctx, chain.Config{Network: "memory", DataDir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	mem, err := judge.New(db, port, bstack.NewGroupRegistry(), bstack.NewMemoryObjectStore(), judge.Config{})
	if err != nil {
		t.Fatal(err)
	}
	hubNode, err := hub.NewNode(hub.Config{Network: "memory"})
	if err != nil && !errors.Is(err, hub.ErrHubRequiresUnix) {
		t.Fatal(err)
	}
	if hubNode != nil {
		defer hubNode.Close()
	}

	// Seed a fragment so L0 proxy injects it.
	r1, err := mem.Remember(ctx, judge.RememberInput{
		Shard: "ops", Text: "Chronicle hardfork activated smoothly at height 943816.", AutoAnchor: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	ga, err := mem.GroundedAnswer(ctx, judge.GroundedAnswerInput{
		Claims: []reasoning.Claim{{
			Text:  "Chronicle hardfork activated smoothly at height 943816",
			Cites: []reasoning.FragmentRef{{Shard: "ops", Seq: r1.Seq}},
		}},
		AutoAnchor: true,
	})
	if err != nil {
		t.Fatal(err)
	}

	app, err := NewApp(mem, Config{
		APIToken:      "agent-secret-tok",
		OperatorToken: "op-secret-tok",
		ToolProfile:   "agent",
		Hub:           hubNode,
	})
	if err != nil {
		t.Fatal(err)
	}
	ts := httptest.NewServer(app.Handler())
	defer ts.Close()

	// 1. Auth gates on /v1/status and /v1/wallet; /v1/health remains public.
	if resp, err := http.Get(ts.URL + "/v1/health"); err != nil || resp.StatusCode != 200 {
		t.Fatalf("GET /v1/health expected 200, got %+v %v", resp, err)
	}
	for _, p := range []string{"/v1/status", "/v1/wallet"} {
		resp, _ := http.Get(ts.URL + p)
		if resp.StatusCode != http.StatusUnauthorized {
			t.Fatalf("GET %s without auth expected 401, got %d", p, resp.StatusCode)
		}
		resp.Body.Close()
	}

	// 2. Agent ToolProfile must block operator-only tools like borgGroup.
	reqTool, _ := http.NewRequest(http.MethodPost, ts.URL+"/v1/tools/borgGroup", strings.NewReader(`{"action":"list"}`))
	reqTool.Header.Set("Authorization", "Bearer agent-secret-tok")
	respTool, _ := http.DefaultClient.Do(reqTool)
	if respTool.StatusCode != http.StatusForbidden {
		t.Fatalf("expected agent profile to block borgGroup with 403, got %d", respTool.StatusCode)
	}
	respTool.Body.Close()

	// 3. Retired Web OAuth 2.1 connector & Svelte /pair routes MUST return 404 Not Found.
	for _, retired := range []struct{ method, path string }{
		{http.MethodPost, "/oauth/register"},
		{http.MethodGet, "/oauth/authorize"},
		{http.MethodPost, "/oauth/token"},
		{http.MethodGet, "/.well-known/oauth-authorization-server"},
		{http.MethodGet, "/.well-known/oauth-protected-resource"},
		{http.MethodGet, "/pair"},
	} {
		rReq, _ := http.NewRequest(retired.method, ts.URL+retired.path, nil)
		rResp, err := http.DefaultClient.Do(rReq)
		if err != nil {
			t.Fatalf("%s %s: %v", retired.method, retired.path, err)
		}
		rResp.Body.Close()
		if rResp.StatusCode != http.StatusNotFound {
			t.Fatalf("retired web connector route %s %s expected 404, got %d", retired.method, retired.path, rResp.StatusCode)
		}
	}
	// Agent bearer token calls protected /v1/status cleanly.
	stReq, _ := http.NewRequest(http.MethodGet, ts.URL+"/v1/status", nil)
	stReq.Header.Set("Authorization", "Bearer agent-secret-tok")
	stResp, err := http.DefaultClient.Do(stReq)
	if err != nil || stResp.StatusCode != 200 {
		t.Fatalf("GET /v1/status with agent token failed: %+v %v", stResp, err)
	}
	stResp.Body.Close()

	// 5. Root manifest & authenticated Prometheus /v1/metrics (ARCH-F9).
	for _, ep := range []string{"/manifest.json", "/v1/metrics"} {
		req, _ := http.NewRequest(http.MethodGet, ts.URL+ep, nil)
		if ep == "/v1/metrics" {
			req.Header.Set("Authorization", "Bearer agent-secret-tok")
		}
		r, err := http.DefaultClient.Do(req)
		if err != nil || r.StatusCode != 200 {
			t.Fatalf("GET %s failed: %+v %v", ep, r, err)
		}
		b, _ := io.ReadAll(r.Body)
		r.Body.Close()
		if ep == "/v1/metrics" && !strings.Contains(string(b), "nektar_uptime_seconds") {
			t.Fatalf("expected Prometheus metrics, got: %s", string(b))
		}
	}
	badgeResp, err := http.Get(ts.URL + "/v1/widgets/badge/" + ga.ReceiptToken)
	if err != nil || badgeResp.StatusCode != 200 || !strings.Contains(badgeResp.Header.Get("Content-Type"), "image/svg+xml") {
		t.Fatalf("GET /v1/badge failed: %+v %v", badgeResp, err)
	}
	badgeBytes, _ := io.ReadAll(badgeResp.Body)
	badgeResp.Body.Close()
	if !strings.Contains(string(badgeBytes), "verified") {
		t.Fatalf("expected verified badge SVG, got: %s", string(badgeBytes))
	}
}
