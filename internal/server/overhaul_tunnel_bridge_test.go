package server

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strings"
	"testing"

	"github.com/kryptokrates/nektar-core/bstack"
	"github.com/kryptokrates/nektar-core/chain"
	"github.com/kryptokrates/nektar-core/hub"
	"github.com/kryptokrates/nektar-core/store"
	"github.com/kryptokrates/nektar/internal/judge"
)

// TestOfferTunnelClientStrictPathAllowlistAndAuthStrip proves a compromised Hub cannot reach
// internal operator endpoints (/v1/wallet, /v1/clearances, /v1/vaults) or inject Authorization/Cookie headers.
func TestOfferTunnelClientStrictPathAllowlistAndAuthStrip(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	db, err := store.Open(filepath.Join(dir, "node.sqlite"))
	if err != nil {
		t.Fatalf("store.Open: %v", err)
	}
	defer func() { _ = db.Close() }()
	port, err := chain.Open(ctx, chain.Config{Network: "memory", DataDir: dir})
	if err != nil {
		t.Fatalf("chain.Open: %v", err)
	}
	defer func() { _ = port.Close() }()
	mem, err := judge.New(db, port, bstack.NewGroupRegistry(), bstack.NewMemoryObjectStore(), judge.Config{})
	if err != nil {
		t.Fatalf("judge.New: %v", err)
	}
	defer mem.Close()

	app, err := NewApp(mem, Config{
		OperatorToken:    "super-secret-op-token",
		VerdictPriceSats: 5,
	})
	if err != nil {
		t.Fatalf("NewApp: %v", err)
	}
	defer app.Close()

	// Forbidden paths MUST all fail closed with 403 ERR_TUNNEL_PATH_FORBIDDEN!
	for _, badPath := range []string{"/v1/wallet", "/v1/clearances", "/v1/vaults", "/v1/status", "/v1/lawbook/default/facts", "/mcp"} {
		status, _, body := app.dispatchTunneledOfferRequest(ctx, "evil.hub", hub.OfferTunnelRequest{
			ReqID:      "r1",
			Method:     http.MethodPost,
			Path:       badPath,
			Headers:    map[string]string{"Authorization": "Bearer super-secret-op-token", "Cookie": "nektar_session=admin"},
			BodyBase64: base64.StdEncoding.EncodeToString([]byte(`{}`)),
		})
		if status != http.StatusForbidden || !strings.Contains(string(body), "ERR_TUNNEL_PATH_FORBIDDEN") {
			t.Fatalf("SECURITY FAILURE: tunnel allowed path %q with status=%d body=%s", badPath, status, string(body))
		}
	}

	// Non-POST method MUST fail closed with 405!
	statusGet, _, _ := app.dispatchTunneledOfferRequest(ctx, "evil.hub", hub.OfferTunnelRequest{
		ReqID:  "r2",
		Method: http.MethodGet,
		Path:   "/v1/adjudicate",
	})
	if statusGet != http.StatusMethodNotAllowed {
		t.Fatalf("expected 405 for GET over tunnel, got %d", statusGet)
	}

	// Even with valid operator Authorization header on allowed path /v1/adjudicate for an unpublished shard,
	// operator auth MUST be stripped so request fails closed with 403!
	statusUnpub, _, _ := app.dispatchTunneledOfferRequest(ctx, "evil.hub", hub.OfferTunnelRequest{
		ReqID:  "r3",
		Method: http.MethodPost,
		Path:   "/v1/adjudicate",
		Headers: map[string]string{
			"Authorization": "Bearer super-secret-op-token",
			"Content-Type":  "application/json",
		},
		BodyBase64: base64.StdEncoding.EncodeToString([]byte(`{"shard":"private-shard","queryAtom":"secret(1)"}`)),
	})
	if statusUnpub != http.StatusForbidden {
		t.Fatalf("SECURITY FAILURE: tunnel did not strip operator Authorization header (got status=%d)", statusUnpub)
	}
}

// TestMCPBridgePinnedDataDirAndListChangedNotification verifies Track 6:
//   - When PinnedDataDir is set, reconnect calls detectPinnedDaemonFn(PinnedDataDir) and NEVER touches global active-daemon.json.
//   - When the reconnected daemon has a new PID/Version fingerprint, the bridge emits `notifications/tools/list_changed`.
func TestMCPBridgePinnedDataDirAndListChangedNotification(t *testing.T) {
	restarted := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusOK, map[string]any{"jsonrpc": "2.0", "id": 42, "result": map[string]any{"ok": true}})
	}))
	defer restarted.Close()

	dead := httptest.NewServer(http.NotFoundHandler())
	deadURL := dead.URL
	dead.Close()

	origGlobal := detectLiveDaemonFn
	origPinned := detectPinnedDaemonFn
	globalCalled := 0
	pinnedDirGot := ""
	detectLiveDaemonFn = func(string) (*DaemonInfo, bool) {
		globalCalled++
		return nil, false
	}
	detectPinnedDaemonFn = func(dir string) (*DaemonInfo, bool) {
		pinnedDirGot = dir
		return &DaemonInfo{
			PID:       9999,
			Version:   "0.6.0-new",
			StartedAt: 1797500000,
			URL:       restarted.URL,
			AuthToken: "pinned-tok",
		}, true
	}
	defer func() {
		detectLiveDaemonFn = origGlobal
		detectPinnedDaemonFn = origPinned
	}()

	var out bytes.Buffer
	err := RunStdioBridgeWithOptions(context.Background(), StdioBridgeOptions{
		DaemonURL:                deadURL,
		BearerToken:              "old-tok",
		PinnedDataDir:            "/custom/provider-dir",
		InitialDaemonFingerprint: "1111|0.5.5|1797400000|" + deadURL,
	}, strings.NewReader(`{"jsonrpc":"2.0","id":42,"method":"ping"}`+"\n"), &out)
	if err != nil {
		t.Fatalf("RunStdioBridgeWithOptions: %v", err)
	}
	if globalCalled != 0 {
		t.Fatalf("PINNED VIOLATION: global active-daemon.json was queried %d times despite PinnedDataDir", globalCalled)
	}
	if pinnedDirGot != "/custom/provider-dir" {
		t.Fatalf("expected detectPinnedDaemonFn called with /custom/provider-dir, got %q", pinnedDirGot)
	}
	gotOut := out.String()
	if !strings.Contains(gotOut, `"method":"notifications/tools/list_changed"`) {
		t.Fatalf("expected notifications/tools/list_changed emitted on daemon fingerprint change, got %q", gotOut)
	}
	if !strings.Contains(gotOut, `"id":42`) || !strings.Contains(gotOut, `"ok":true`) {
		t.Fatalf("expected recovered JSON-RPC response after notification, got %q", gotOut)
	}
}

// TestOfferTunnelMultiHubDistinctPricingAndNonDestructiveRevoke proves that the same shard
// published on two distinct Hubs with different satoshi prices (10 sats on Hub A, 15 sats on Hub B)
// emits exact per-Hub HTTP 402 challenges over reverse-tunnels, and revoking Hub B's offer
// preserves Hub A's 10-sat offer policy cleanly.
func TestOfferTunnelMultiHubDistinctPricingAndNonDestructiveRevoke(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	db, err := store.Open(filepath.Join(dir, "node.sqlite"))
	if err != nil {
		t.Fatalf("store.Open: %v", err)
	}
	defer func() { _ = db.Close() }()
	port, err := chain.Open(ctx, chain.Config{Network: "memory", DataDir: dir})
	if err != nil {
		t.Fatalf("chain.Open: %v", err)
	}
	defer func() { _ = port.Close() }()
	mem, err := judge.New(db, port, bstack.NewGroupRegistry(), bstack.NewMemoryObjectStore(), judge.Config{})
	if err != nil {
		t.Fatalf("judge.New: %v", err)
	}
	defer mem.Close()

	if _, err := mem.CommitRules(ctx, judge.CommitRulesInput{
		Shard: "wire-multi",
		Tier:  0,
		Rules: []string{`forbid_wire(B, A) :- sanctioned(B), input_wire(B, A).`},
	}); err != nil {
		t.Fatalf("CommitRules L0: %v", err)
	}
	if _, err := mem.CommitRules(ctx, judge.CommitRulesInput{
		Shard: "wire-multi",
		Tier:  25,
		Rules: []string{`allow_wire(B, A) :- input_wire(B, A), :le(A, 10000), !forbid_wire(B, A).`},
	}); err != nil {
		t.Fatalf("CommitRules L25: %v", err)
	}

	newRealHub := func() *httptest.Server {
		t.Helper()
		hNode, hErr := hub.NewNode(hub.Config{Network: "memory", DataDir: t.TempDir()})
		if hErr != nil {
			t.Fatalf("hub.NewNode: %v", hErr)
		}
		t.Cleanup(func() { _ = hNode.Close() })
		srv := httptest.NewServer(hNode.Handler())
		t.Cleanup(srv.Close)
		return srv
	}
	hubA := newRealHub()
	hubB := newRealHub()

	if _, err := mem.BuildAndPublishServiceOffer(ctx, judge.PublishServiceOfferInput{
		HubURL:           hubA.URL,
		OfferID:          "offer-a",
		Shard:            "wire-multi",
		Title:            "Hub A Offer",
		Tunnel:           true,
		MaxPublicTier:    func(v int) *int { return &v }(25),
		VerdictPriceSats: 10,
	}); err != nil {
		t.Fatalf("publish Hub A: %v", err)
	}
	if _, err := mem.BuildAndPublishServiceOffer(ctx, judge.PublishServiceOfferInput{
		HubURL:           hubB.URL,
		OfferID:          "offer-b",
		Shard:            "wire-multi",
		Title:            "Hub B Offer",
		Tunnel:           true,
		MaxPublicTier:    func(v int) *int { return &v }(25),
		VerdictPriceSats: 15,
	}); err != nil {
		t.Fatalf("publish Hub B: %v", err)
	}

	app, err := NewApp(mem, Config{OperatorToken: "op-secret"})
	if err != nil {
		t.Fatalf("NewApp: %v", err)
	}
	defer app.Close()

	uA, _ := url.Parse(hubA.URL)
	uB, _ := url.Parse(hubB.URL)
	reqBody := base64.StdEncoding.EncodeToString([]byte(`{"shard":"wire-multi","queryAtom":"allow_wire(\"ch\", 5000)","queryFacts":["input_wire(\"ch\", 5000)"]}`))

	check402 := func(label, hubHost, offerID string, wantSats int) {
		t.Helper()
		status, _, body := app.dispatchTunneledOfferRequest(ctx, hubHost, hub.OfferTunnelRequest{
			ReqID:      "req-" + label,
			OfferID:    offerID,
			Method:     http.MethodPost,
			Path:       "/v1/adjudicate",
			Headers:    map[string]string{"Content-Type": "application/json"},
			BodyBase64: reqBody,
		})
		if status != http.StatusPaymentRequired {
			t.Fatalf("%s: expected 402, got %d body=%s", label, status, string(body))
		}
		var resp struct {
			SatoshisRequired int `json:"satoshisRequired"`
		}
		if err := json.Unmarshal(body, &resp); err != nil {
			t.Fatalf("%s: decode 402 body: %v (%s)", label, err, string(body))
		}
		if resp.SatoshisRequired != wantSats {
			t.Fatalf("%s: expected satoshisRequired=%d, got %d (body=%s)", label, wantSats, resp.SatoshisRequired, string(body))
		}
	}

	check402("hubA-before-revoke", uA.Host, "offer-a", 10)
	check402("hubB-before-revoke", uB.Host, "offer-b", 15)

	// Revoke Hub B ONLY -> Hub A MUST still return 10 sats!
	if err := mem.RevokeServiceOfferOnHub(ctx, hubB.URL, "offer-b", "wire-multi"); err != nil {
		t.Fatalf("RevokeServiceOfferOnHub hubB: %v", err)
	}
	check402("hubA-after-hubB-revoke", uA.Host, "offer-a", 10)
}
