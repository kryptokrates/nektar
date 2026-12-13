package server

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/kryptokrates/nektar/internal/bstack"
	"github.com/kryptokrates/nektar/internal/chain"
	"github.com/kryptokrates/nektar/internal/memory"
	"github.com/kryptokrates/nektar/internal/store"
)

func TestRecallPropagatesCallerPrincipal(t *testing.T) {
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
	defer port.Close()
	mem, err := memory.New(db, port, bstack.NewGroupRegistry(), bstack.NewMemoryObjectStore(), memory.Config{})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := mem.Remember(ctx, memory.RememberInput{
		Shard: "secret-probe", Text: "TOP-SECRET-PROBE-LEVEL-10", Level: 10,
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := mem.Groups().CreateGroup("probe-borg", "Probe Borg", port.IdentityPubHex()); err != nil {
		t.Fatal(err)
	}
	if _, err := mem.Remember(ctx, memory.RememberInput{
		Shard: "borg-probe", Text: "TOP-SECRET-BORG-PROBE", BorgGroup: "probe-borg", Level: 0,
	}); err != nil {
		t.Fatal(err)
	}
	app, err := NewApp(mem, Config{
		APIToken:      "agent-probe-tok",
		OperatorToken: "op-probe-tok",
	})
	if err != nil {
		t.Fatal(err)
	}
	defer app.Close()
	ts := httptest.NewServer(app.Handler())
	defer ts.Close()

	req, _ := http.NewRequest(http.MethodPost, ts.URL+"/v1/recall", strings.NewReader(`{}`))
	req.Header.Set("Authorization", "Bearer agent-probe-tok")
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("POST /v1/recall status=%d body=%s", resp.StatusCode, string(body))
	}
	if strings.Contains(string(body), "TOP-SECRET") {
		t.Fatalf("POST /v1/recall leaked Level>0 or Borg shard to Level-0 agent token: %s", string(body))
	}
}

func TestRateLimiterIPv6Slash64AndHardCap(t *testing.T) {
	var mu sync.Mutex
	buckets := make(map[string][]int64)
	var lastPrune int64

	// 5 requests from different hosts in the same IPv6 /64 share one rate-limit bucket.
	for i := 1; i <= 5; i++ {
		ip := "2001:db8:abcd:0012::" + strconv.Itoa(i)
		if !allowRateLimitedIP(&mu, buckets, &lastPrune, ip, ipRateLimit{limit: 5, windowSec: 3600, maxKeys: 16}) {
			t.Fatalf("expected IPv6 request %d allowed", i)
		}
	}
	if allowRateLimitedIP(&mu, buckets, &lastPrune, "2001:db8:abcd:0012::9999", ipRateLimit{limit: 5, windowSec: 3600, maxKeys: 16}) {
		t.Fatal("expected 6th request in same IPv6 /64 prefix to be rate-limited")
	}
	if len(buckets) != 1 {
		t.Fatalf("expected 1 normalized /64 bucket, got %d", len(buckets))
	}

	// Fill up to maxKeys=4 and ensure 5th distinct IP fails closed without growing map.
	buckets2 := make(map[string][]int64)
	var lastPrune2 int64
	for i := 1; i <= 4; i++ {
		if !allowRateLimitedIP(&mu, buckets2, &lastPrune2, "198.51.100."+strconv.Itoa(i), ipRateLimit{limit: 5, windowSec: 3600, maxKeys: 4}) {
			t.Fatalf("expected distinct IP %d allowed under cap", i)
		}
	}
	if allowRateLimitedIP(&mu, buckets2, &lastPrune2, "198.51.100.200", ipRateLimit{limit: 5, windowSec: 3600, maxKeys: 4}) {
		t.Fatal("expected new IP to fail closed when rate-limiter map is at hard cap")
	}
	if len(buckets2) != 4 {
		t.Fatalf("rate-limiter map exceeded hard cap: got %d want 4", len(buckets2))
	}
}

func TestMCPPaywallGatesResourcesRead(t *testing.T) {
	app, _ := newServerHardeningFixture(t)
	defer app.Close()
	ts := httptest.NewServer(app.Handler())
	defer ts.Close()

	// Fixture prices "recall": 100, which backs nektar://welcome.
	req, _ := http.NewRequest(http.MethodPost, ts.URL+"/mcp",
		strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"resources/read","params":{"uri":"nektar://welcome"}}`))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusPaymentRequired {
		t.Fatalf("expected 402 on priced MCP resources/read, got %d", resp.StatusCode)
	}

	// Batched priced resources/read MUST be rejected with 400.
	bReq, _ := http.NewRequest(http.MethodPost, ts.URL+"/mcp",
		strings.NewReader(`[{"jsonrpc":"2.0","id":1,"method":"resources/read","params":{"uri":"nektar://welcome"}}]`))
	bReq.Header.Set("Content-Type", "application/json")
	bReq.Header.Set("Accept", "application/json, text/event-stream")
	bResp, err := http.DefaultClient.Do(bReq)
	if err != nil {
		t.Fatal(err)
	}
	bResp.Body.Close()
	if bResp.StatusCode != http.StatusBadRequest {
		t.Fatalf("expected 400 on batched priced MCP resources/read, got %d", bResp.StatusCode)
	}
}

func TestAppCloseDrainsBackgroundGoroutines(t *testing.T) {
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
	defer port.Close()
	mem, err := memory.New(db, port, bstack.NewGroupRegistry(), bstack.NewMemoryObjectStore(), memory.Config{})
	if err != nil {
		t.Fatal(err)
	}
	app, err := NewApp(mem, Config{})
	if err != nil {
		t.Fatal(err)
	}

	// Verify app.Close() cancels bgCtx and waits for tracked background goroutines.
	var bgFinished atomic.Bool
	app.goBackground(func(bgCtx context.Context) {
		<-bgCtx.Done()
		time.Sleep(10 * time.Millisecond)
		bgFinished.Store(true)
	})
	app.Close()
	if !bgFinished.Load() {
		t.Fatal("app.Close() returned before tracked background goroutine finished")
	}
}

func TestHubBundleDomainValidationAndJSONMutationRoutes(t *testing.T) {
	app, _ := newServerHardeningFixture(t)
	defer app.Close()
	ts := httptest.NewServer(app.Handler())
	defer ts.Close()

	// Default-on isJSONMutation routes MUST reject text/plain POSTs with 415.
	for _, p := range []string{
		"/v1/hubs",
		"/v1/policies",
		"/v1/memories/demo/commit",
		"/v1/recall",
		"/v1/remember",
		"/v1/automation/kill",
	} {
		req, _ := http.NewRequest(http.MethodPost, ts.URL+p, strings.NewReader(`{}`))
		req.Header.Set("Content-Type", "text/plain")
		r, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		r.Body.Close()
		if r.StatusCode != http.StatusUnsupportedMediaType {
			t.Fatalf("expected 415 on text/plain POST %s, got %d", p, r.StatusCode)
		}
	}
}
