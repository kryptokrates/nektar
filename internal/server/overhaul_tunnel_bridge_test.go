package server

import (
	"bytes"
	"context"
	"encoding/base64"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/kryptokrates/nektar-core/bstack"
	"github.com/kryptokrates/nektar-core/chain"
	"github.com/kryptokrates/nektar-core/hub"
	"github.com/kryptokrates/nektar-core/store"
	"github.com/kryptokrates/nektar/internal/memory"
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
	mem, err := memory.New(db, port, bstack.NewGroupRegistry(), bstack.NewMemoryObjectStore(), memory.Config{})
	if err != nil {
		t.Fatalf("memory.New: %v", err)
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
