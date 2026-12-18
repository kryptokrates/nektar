package server

import (
	"context"
	"encoding/hex"
	"net/http"
	"net/http/httptest"
	"testing"

	authhttp "github.com/bsv-blockchain/go-sdk/auth/clients/authhttp"
	ec "github.com/bsv-blockchain/go-sdk/primitives/ec"
	sdkwallet "github.com/bsv-blockchain/go-sdk/wallet"

	"github.com/kryptokrates/nektar-core/bstack"
	"github.com/kryptokrates/nektar-core/chain"
	"github.com/kryptokrates/nektar-core/discovery"
	"github.com/kryptokrates/nektar/internal/memory"
	"github.com/kryptokrates/nektar-core/store"
)

func newEphemeralProtoWallet(t *testing.T) (sdkwallet.Interface, string) {
	t.Helper()
	priv, err := ec.NewPrivateKey()
	if err != nil {
		t.Fatalf("NewPrivateKey: %v", err)
	}
	pw, err := sdkwallet.NewCompletedProtoWallet(priv)
	if err != nil {
		t.Fatalf("NewCompletedProtoWallet: %v", err)
	}
	return pw, hex.EncodeToString(priv.PubKey().Compressed())
}

func newTestAuthApp(t *testing.T, cfg Config) (*App, *chain.Port) {
	t.Helper()
	ctx := context.Background()
	db, err := store.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	port, err := chain.Open(ctx, chain.Config{Network: "memory", DataDir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = port.Close() })
	mem, err := memory.New(db, port, bstack.NewGroupRegistry(), bstack.NewMemoryObjectStore(), memory.Config{})
	if err != nil {
		t.Fatal(err)
	}
	disc := discovery.New(mem.Base(), nil, nil)
	cfg.Discovery = disc
	if cfg.ToolProfile == "" {
		cfg.ToolProfile = "agent"
	}
	app, err := NewApp(mem, cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(app.Close)
	return app, port
}

func TestBRC104MutualAuthZeroBearerTokens(t *testing.T) {
	opWallet, opPub := newEphemeralProtoWallet(t)
	agentWallet, agentPub := newEphemeralProtoWallet(t)
	strangerWallet, _ := newEphemeralProtoWallet(t)

	// Pure BRC-104 config: zero static bearer tokens!
	app, port := newTestAuthApp(t, Config{
		OperatorPubKey:      opPub,
		AllowedAgentPubKeys: []string{agentPub},
	})
	ts := httptest.NewServer(app.Handler())
	defer ts.Close()

	// 1. Unauthenticated caller is rejected with 401 on both agent and operator routes.
	resp, err := http.Get(ts.URL + "/v1/status")
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("unauthenticated GET /v1/status = %d, want 401", resp.StatusCode)
	}

	// 2. Unknown BRC-104 peer completes handshake but is rejected (401) on private routes.
	strangerAF := authhttp.New(strangerWallet, authhttp.WithHttpClient(ts.Client()), authhttp.WithoutLogging())
	sResp, err := strangerAF.Fetch(context.Background(), ts.URL+"/v1/status", &authhttp.SimplifiedFetchRequestOptions{Method: http.MethodGet})
	if err != nil {
		t.Fatalf("stranger Fetch: %v", err)
	}
	sResp.Body.Close()
	if sResp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("stranger BRC-104 GET /v1/status = %d, want 401", sResp.StatusCode)
	}

	// 3. Allowed agent BRC-104 identity accesses /v1/status (200) but is forbidden (403) on operator /v1/policies.
	agentAF := authhttp.New(agentWallet, authhttp.WithHttpClient(ts.Client()), authhttp.WithoutLogging())
	aStatus, err := agentAF.Fetch(context.Background(), ts.URL+"/v1/status", &authhttp.SimplifiedFetchRequestOptions{Method: http.MethodGet})
	if err != nil {
		t.Fatalf("agent Fetch /v1/status: %v", err)
	}
	aStatus.Body.Close()
	if aStatus.StatusCode != http.StatusOK {
		t.Fatalf("agent BRC-104 GET /v1/status = %d, want 200", aStatus.StatusCode)
	}
	aPol, err := agentAF.Fetch(context.Background(), ts.URL+"/v1/policies", &authhttp.SimplifiedFetchRequestOptions{Method: http.MethodGet})
	if err != nil {
		t.Fatalf("agent Fetch /v1/policies: %v", err)
	}
	aPol.Body.Close()
	if aPol.StatusCode != http.StatusForbidden {
		t.Fatalf("agent BRC-104 GET /v1/policies = %d, want 403", aPol.StatusCode)
	}

	// 4. Pinned operator BRC-104 identity accesses operator routes (200).
	opAF := authhttp.New(opWallet, authhttp.WithHttpClient(ts.Client()), authhttp.WithoutLogging())
	oPol, err := opAF.Fetch(context.Background(), ts.URL+"/v1/policies", &authhttp.SimplifiedFetchRequestOptions{Method: http.MethodGet})
	if err != nil {
		t.Fatalf("operator Fetch /v1/policies: %v", err)
	}
	oPol.Body.Close()
	if oPol.StatusCode != http.StatusOK {
		t.Fatalf("operator BRC-104 GET /v1/policies = %d, want 200", oPol.StatusCode)
	}

	// 5. Node's own BRC-100 wallet identity also authenticates as operator via BRC-104.
	selfAF := authhttp.New(port.WalletInterface(), authhttp.WithHttpClient(ts.Client()), authhttp.WithoutLogging())
	selfPol, err := selfAF.Fetch(context.Background(), ts.URL+"/v1/policies", &authhttp.SimplifiedFetchRequestOptions{Method: http.MethodGet})
	if err != nil {
		t.Fatalf("self Fetch /v1/policies: %v", err)
	}
	selfPol.Body.Close()
	if selfPol.StatusCode != http.StatusOK {
		t.Fatalf("self wallet BRC-104 GET /v1/policies = %d, want 200", selfPol.StatusCode)
	}
}

func TestShouldRequireAuthAndEnvAlias(t *testing.T) {
	t.Setenv("NEKTAR_CONTAINER", "")
	t.Setenv("NEKTAR_TRUST_PROXY", "")
	t.Setenv("NEKTAR_INSECURE_LOOPBACK", "")
	for _, net := range []string{"testnet", "regtest", "memory", "main"} {
		if !ShouldRequireAuth("127.0.0.1:18430", "", net) {
			t.Fatalf("%s bare-metal loopback must require auth (clearance isolation)", net)
		}
	}
	t.Setenv("NEKTAR_INSECURE_LOOPBACK", "1")
	if ShouldRequireAuth("127.0.0.1:18430", "", "testnet") {
		t.Fatal("NEKTAR_INSECURE_LOOPBACK=1 should allow legacy open loopback on testnet")
	}
	if !ShouldRequireAuth("127.0.0.1:18420", "", "main") {
		t.Fatal("NEKTAR_INSECURE_LOOPBACK must never disable auth on mainnet")
	}
	if !ShouldRequireAuth("0.0.0.0:18430", "", "testnet") {
		t.Fatal("NEKTAR_INSECURE_LOOPBACK must never disable auth on non-loopback binds")
	}
	t.Setenv("NEKTAR_INSECURE_LOOPBACK", "")
	if !ShouldRequireAuth("127.0.0.1:18430", "https://agent.example.com", "testnet") {
		t.Fatal("non-loopback PublicURL behind local reverse proxy must require auth")
	}
	t.Setenv("NEKTAR_TRUST_PROXY", "1")
	if !ShouldRequireAuth("127.0.0.1:18430", "", "testnet") {
		t.Fatal("NEKTAR_TRUST_PROXY=1 must require auth")
	}
	t.Setenv("NEKTAR_API_TOKEN", "")
	t.Setenv("NEKTAR_HTTP_TOKEN", "legacy-http-tok")
	if got := EnvAPIToken(); got != "legacy-http-tok" {
		t.Fatalf("EnvAPIToken() = %q, want legacy-http-tok", got)
	}
}

func TestVerifyRouteRateLimited(t *testing.T) {
	app, _ := newTestAuthApp(t, Config{})
	ts := httptest.NewServer(app.Handler())
	defer ts.Close()

	got429 := false
	for range 65 {
		resp, err := http.Get(ts.URL + "/v1/verify?r=nektarr1.invalid")
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode == http.StatusTooManyRequests {
			got429 = true
			break
		}
	}
	if !got429 {
		t.Fatal("expected HTTP 429 rate limit on /v1/verify burst")
	}
}

func TestShouldAllowLoopbackBRC100Auth(t *testing.T) {
	t.Setenv("NEKTAR_CONTAINER", "")
	t.Setenv("NEKTAR_TRUST_PROXY", "")
	if !ShouldAllowLoopbackBRC100Auth("127.0.0.1:18420", "", "", "", "", "") {
		t.Fatal("bare-metal loopback with no explicit env tokens should allow loopback BRC-100 auth")
	}
	if ShouldAllowLoopbackBRC100Auth("0.0.0.0:18420", "", "", "", "", "") {
		t.Fatal("non-loopback listen must disable loopback BRC-100 auth")
	}
	if ShouldAllowLoopbackBRC100Auth("127.0.0.1:18420", "https://agent.example.com", "", "", "", "") {
		t.Fatal("non-loopback PublicURL must disable loopback BRC-100 auth")
	}
	if ShouldAllowLoopbackBRC100Auth("127.0.0.1:18420", "", "explicit-api-tok", "", "", "") {
		t.Fatal("explicit API token must disable loopback BRC-100 auth")
	}
	if ShouldAllowLoopbackBRC100Auth("127.0.0.1:18420", "", "", "explicit-op-tok", "", "") {
		t.Fatal("explicit operator token must disable loopback BRC-100 auth")
	}
	if ShouldAllowLoopbackBRC100Auth("127.0.0.1:18420", "", "", "", "02abcd", "") {
		t.Fatal("explicit OperatorPubKey must disable loopback BRC-100 auth")
	}
	t.Setenv("NEKTAR_TRUST_PROXY", "1")
	if ShouldAllowLoopbackBRC100Auth("127.0.0.1:18420", "", "", "", "", "") {
		t.Fatal("NEKTAR_TRUST_PROXY=1 must disable loopback BRC-100 auth")
	}
}

func TestRefreshDesktopBrc100SessionDetectsNetworkSwitch(t *testing.T) {
	currentNet := "main"
	mockDesktop := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/getNetwork":
			_, _ = w.Write([]byte(`{"network":"` + currentNet + `"}`))
		case "/getPublicKey":
			_, _ = w.Write([]byte(`{"publicKey":"0279be667ef9dcbbac55a06295ce870b07029bfcdb2dce28d959f2815b16f81798"}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer mockDesktop.Close()

	app, _ := newTestAuthApp(t, Config{})
	if err := app.saveBrc100Session(brc100SessionRecord{
		Provider:      "BSV Desktop",
		Endpoint:      mockDesktop.URL,
		DesktopProbed: true,
		WalletNetwork: "main",
	}); err != nil {
		t.Fatal(err)
	}
	// Memory-network test node normalizes to "testnet", so initial "main" desktop wallet is mismatched.
	st1 := app.buildBrc100WalletState(100, 100)
	if st1.NetworkMatched {
		t.Fatalf("expected mismatch while desktop=main and node=memory(testnet), got %+v", st1)
	}

	// Switch mock desktop wallet to "testnet" and force refresh -> must update immediately!
	currentNet = "testnet"
	app.refreshDesktopBrc100Session(context.Background(), true)
	st2 := app.buildBrc100WalletState(100, 100)
	if !st2.NetworkMatched || st2.WalletNetwork == nil || *st2.WalletNetwork != "testnet" {
		t.Fatalf("expected live desktop network switch to testnet + NetworkMatched=true, got %+v", st2)
	}
}
