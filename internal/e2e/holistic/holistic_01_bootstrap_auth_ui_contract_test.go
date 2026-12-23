package holistic_test

import (
	"bytes"
	"context"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/kryptokrates/nektar-core/chain"
	"github.com/kryptokrates/nektar/internal/server"
)

func TestHolistic01_DashboardBootstrapAuthSecurityAndUIContract(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()
	isolateHomeEnv(t)

	shared := chain.NewSharedMemoryChain()

	node := spawnHolisticNode(t, ctx, nodeOpts{
		name:               "holistic-01-auth",
		sharedChain:        shared,
		apiToken:           "holistic-agent-token-01",
		operatorToken:      "holistic-operator-token-01",
		toolProfile:        "memory",
		loopbackBRC100Auth: true,
		seedWelcome:        true,
	})

	// 1. AuthGate: unauthenticated requests to /v1/status, /v1/tools, /v1/lawbook/* must fail closed with 401.
	for _, p := range []string{"/v1/status", "/v1/tools", "/v1/lawbook/default/state"} {
		st, _, _ := node.doRaw(t, ctx, http.MethodGet, p, nil, nil)
		require.Equal(t, http.StatusUnauthorized, st, "unauthenticated GET %s must return 401", p)
	}

	// 2. Bearer token RBAC: APIToken unlocks GET /v1/status, while operator mutations return 403 for APIToken and 200 for OperatorToken.
	var statusPayload map[string]any
	st, raw := node.doJSON(t, ctx, http.MethodGet, "/v1/status", nil, &statusPayload, node.apiHeaders())
	require.Equal(t, http.StatusOK, st, string(raw))
	require.Equal(t, "memory", statusPayload["network"])

	st, _, _ = node.doRaw(t, ctx, http.MethodPost, "/v1/automation/kill", []byte(`{"enabled":false}`), node.apiHeaders())
	require.Equal(t, http.StatusForbidden, st)
	st, _, _ = node.doRaw(t, ctx, http.MethodPost, "/v1/automation/kill", []byte(`{"enabled":false}`), node.opHeaders())
	require.Equal(t, http.StatusOK, st)

	// 5. Retired Web OAuth 2.1 connector & Svelte /pair routes must return 404 Not Found,
	// while local Bearer MCP works cleanly and stays non-operator.
	for _, retired := range []string{
		"/.well-known/oauth-protected-resource",
		"/.well-known/oauth-protected-resource/mcp",
		"/.well-known/oauth-authorization-server",
		"/oauth/authorize",
		"/pair",
	} {
		st, _, _ = node.doRaw(t, ctx, http.MethodGet, retired, nil, nil)
		require.Equal(t, http.StatusNotFound, st, "retired route %s must return 404", retired)
	}

	st, mcpRes, raw := node.mcpCall(t, ctx, node.apiHeaders(), 1, "tools/list", map[string]any{})
	require.Equal(t, http.StatusOK, st, string(raw))
	require.NotNil(t, mcpRes["result"])

	st, _ = node.doJSON(t, ctx, http.MethodPost, "/v1/policies", map[string]any{"preset": "buyer"}, nil, node.apiHeaders())
	require.Equal(t, http.StatusForbidden, st, "agent bearer token must NEVER grant operator privileges")

	// 6. Security Middleware Matrix: headers, protocol version 426, Origin/Sec-Fetch-Site/415/DNS-rebinding, MaxBody 413.
	st, secHdrs, _ := node.doRaw(t, ctx, http.MethodGet, "/v1/health", nil, nil)
	require.Equal(t, http.StatusOK, st)
	require.NotEmpty(t, secHdrs.Get("X-Content-Type-Options"))
	require.NotEmpty(t, secHdrs.Get("X-Nektar-Server-Version"))
	require.NotEmpty(t, secHdrs.Get("X-Nektar-Protocol-Version"))

	// Cross-origin POST blocked (403).
	evilOrig := node.opHeaders()
	evilOrig.Set("Origin", "https://attacker.example.com")
	st, _, _ = node.doRaw(t, ctx, http.MethodPost, "/v1/adjudicate", []byte(`{"shard":"ops","queryAtom":"ok(\"a\")"}`), evilOrig)
	require.Equal(t, http.StatusForbidden, st)

	// Wrong Content-Type on JSON mutation blocked (415).
	badCT := http.Header{"Authorization": {"Bearer " + node.opToken}, "Content-Type": {"text/plain"}}
	st, _, _ = node.doRaw(t, ctx, http.MethodPost, "/v1/adjudicate", []byte(`{"shard":"ops","queryAtom":"ok(\"a\")"}`), badCT)
	require.Equal(t, http.StatusUnsupportedMediaType, st)

	// DNS rebinding Host header blocked (403).
	rebindReq, err := http.NewRequestWithContext(ctx, http.MethodGet, node.ts.URL+"/v1/status", nil)
	require.NoError(t, err)
	rebindReq.Host = "evil-rebind.example.com:18420"
	rebindReq.Header.Set("Authorization", "Bearer "+node.opToken)
	rebindResp, err := node.client.Do(rebindReq)
	require.NoError(t, err)
	_ = rebindResp.Body.Close()
	require.Equal(t, http.StatusForbidden, rebindResp.StatusCode)

	// Body ceiling >8 MiB on regular route fails closed.
	oversize := bytes.Repeat([]byte("a"), (8<<20)+1024)
	st, _, _ = node.doRaw(t, ctx, http.MethodPost, "/v1/adjudicate", oversize, node.opHeaders())
	require.True(t, st == http.StatusRequestEntityTooLarge || st == http.StatusBadRequest, "oversize >8MiB body must be rejected, got %d", st)

	// 7. Headless root service descriptor, manifest.json, and HTTP method/404 API contracts.
	st, h, body := node.doRaw(t, ctx, http.MethodGet, "/", nil, nil)
	require.Equal(t, http.StatusOK, st, "GET / headless root failed")
	require.Contains(t, strings.ToLower(h.Get("Content-Type")), "application/json")
	require.Contains(t, string(body), `"mode":"headless"`)
	require.Contains(t, string(body), `"/mcp"`)

	st, _, mBody := node.doRaw(t, ctx, http.MethodGet, "/manifest.json", nil, nil)
	require.Equal(t, http.StatusOK, st, "GET /manifest.json failed")
	require.NotEmpty(t, mBody)

	// Explicit 405 Method Not Allowed check on POST-only API route and 404 on unknown API route.
	st, allowHdrs, _ := node.doRaw(t, ctx, http.MethodGet, "/v1/anchor/policy", nil, node.opHeaders())
	require.Equal(t, http.StatusMethodNotAllowed, st)
	require.Contains(t, allowHdrs.Get("Allow"), http.MethodPost)
	st, _, _ = node.doRaw(t, ctx, http.MethodGet, "/v1/does-not-exist-holistic", nil, node.opHeaders())
	require.Equal(t, http.StatusNotFound, st)

	for _, reqKey := range []string{"network", "identityPub", "spendGuard", "shards", "contracts"} {
		_, ok := statusPayload[reqKey]
		require.True(t, ok, "GET /v1/status missing expected headless status key %q", reqKey)
	}

	// 9. Auth token generation & startup banner posture helpers (auth_tokens.go).
	tokDir := t.TempDir()
	require.True(t, server.ShouldRequireAuth("0.0.0.0:18420", "", "testnet"))
	require.True(t, server.ShouldAllowLoopbackBRC100Auth("127.0.0.1:18420", "", "", "", "", ""))
	require.False(t, server.ShouldAllowLoopbackBRC100Auth("0.0.0.0:18420", "", "", "", "", ""))
	hTok, oTok, gen, err := server.ResolveOrGenerateTokens(tokDir, "", "", true)
	require.NoError(t, err)
	require.True(t, gen)
	require.NotEmpty(t, hTok)
	require.NotEmpty(t, oTok)
	hTok2, oTok2, gen2, err := server.ResolveOrGenerateTokens(tokDir, "", "", true)
	require.NoError(t, err)
	require.False(t, gen2)
	require.Equal(t, hTok, hTok2)
	require.Equal(t, oTok, oTok2)
	banner := server.FormatStartupBanner(server.StartupBannerOpts{
		URL:             node.ts.URL,
		GeneratedTokens: true,
	})
	require.Contains(t, banner, "/mcp")
	require.Contains(t, banner, "http-token")
}
