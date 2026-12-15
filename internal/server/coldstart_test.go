package server

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/kryptokrates/nektar-core/bstack"
	"github.com/kryptokrates/nektar-core/chain"
	"github.com/kryptokrates/nektar-core/discovery"
	"github.com/kryptokrates/nektar-core/hub"
	"github.com/kryptokrates/nektar/internal/memory"
	"github.com/kryptokrates/nektar-core/store"
	"github.com/kryptokrates/nektar-core/testkit"
)

func TestColdStartDashboardParityPairingAndStdioMCPBridge(t *testing.T) {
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
	mem, err := memory.New(db, port, bstack.NewGroupRegistry(), bstack.NewMemoryObjectStore(), memory.Config{})
	if err != nil {
		t.Fatal(err)
	}
	for _, txt := range []string{
		"Welcome to Nektar provable memory.",
		"Nektar anchors Git-versioned Spaces on BSV.",
		"Every grounded answer carries a verifiable nektarr1 receipt.",
	} {
		if _, err := mem.Remember(ctx, memory.RememberInput{Shard: "welcome", Text: txt, Public: true}); err != nil {
			t.Fatalf("seed welcome: %v", err)
		}
	}
	_, _ = mem.AnchorShard(ctx, "welcome")
	hubNode, err := hub.NewNode(hub.Config{Network: "memory", EnableFinger: true})
	if err != nil && !errors.Is(err, hub.ErrHubRequiresUnix) {
		t.Fatal(err)
	}
	if hubNode != nil {
		defer hubNode.Close()
	}
	disc := discovery.New(mem.Base(), nil, nil)

	app, err := NewApp(mem, Config{
		APIToken:      "http-secret-1",
		OperatorToken: "op-secret-2",
		Hub:           hubNode,
		Discovery:     disc,
		ToolProfile:   "agent",
	})
	if err != nil {
		t.Fatal(err)
	}
	ts := httptest.NewServer(app.Handler())
	defer ts.Close()

	// 1. Auth gate: GET /state without token returns 401!
	r401, err := http.Get(ts.URL + "/state")
	if err != nil || r401.StatusCode != http.StatusUnauthorized {
		t.Fatalf("expected 401 on unauthenticated GET /state, got %+v err=%v", r401, err)
	}
	r401.Body.Close()

	// 2. 1-click pairing URL `/pair?code=...` sets HttpOnly opaque session cookie (never raw bearer token)!
	code, err := app.CreatePairCode()
	if err != nil {
		t.Fatalf("CreatePairCode: %v", err)
	}
	noRedirClient := &http.Client{
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	pResp, err := noRedirClient.Get(ts.URL + "/pair?code=" + code)
	if err != nil || pResp.StatusCode != http.StatusFound {
		t.Fatalf("GET /pair expected 302, got %+v err=%v", pResp, err)
	}
	cookies := pResp.Cookies()
	pResp.Body.Close()
	if len(cookies) == 0 || cookies[0].Name != "nektar_session" || !cookies[0].HttpOnly {
		t.Fatalf("expected HttpOnly nektar_session cookie from /pair, got %+v", cookies)
	}
	if !strings.HasPrefix(cookies[0].Value, browserSessionPrefix) || cookies[0].Value == "op-secret-2" || cookies[0].Value == "http-secret-1" {
		t.Fatalf("expected opaque browser session cookie (not raw bearer token), got %q", cookies[0].Value)
	}

	// 3. GET /state with session cookie returns full Svelte 5 typed State!
	reqState, _ := http.NewRequest(http.MethodGet, ts.URL+"/state", nil)
	reqState.AddCookie(cookies[0])
	stResp, err := http.DefaultClient.Do(reqState)
	if err != nil || stResp.StatusCode != http.StatusOK {
		t.Fatalf("GET /state with cookie failed: %+v err=%v", stResp, err)
	}
	var state map[string]any
	_ = json.NewDecoder(stResp.Body).Decode(&state)
	stResp.Body.Close()
	for _, k := range []string{"network", "pub", "loop", "treasury", "receipts", "memory", "net", "automation", "share", "settings"} {
		if _, ok := state[k]; !ok {
			t.Fatalf("GET /state missing expected Svelte key %q", k)
		}
	}

	// 4. Robot Judge flow: POST /v1/tools/assert_fact + /v1/tools/adjudicate + GET /v1/verify?r=<token>!
	reqAssert, _ := http.NewRequest(http.MethodPost, ts.URL+"/v1/tools/assert_fact", strings.NewReader(`{"shard":"welcome-judge","atoms":["ready(\"ok\")"]}`))
	reqAssert.Header.Set("Authorization", "Bearer op-secret-2")
	reqAssert.Header.Set("Content-Type", "application/json")
	assResp, err := http.DefaultClient.Do(reqAssert)
	if err != nil || assResp.StatusCode != http.StatusOK {
		t.Fatalf("POST /v1/tools/assert_fact failed: %+v err=%v", assResp, err)
	}
	assResp.Body.Close()

	reqAdj, _ := http.NewRequest(http.MethodPost, ts.URL+"/v1/tools/adjudicate", strings.NewReader(`{"shard":"welcome-judge","queryAtom":"ready(\"ok\")"}`))
	reqAdj.Header.Set("Authorization", "Bearer http-secret-1")
	reqAdj.Header.Set("Content-Type", "application/json")
	adjResp, err := http.DefaultClient.Do(reqAdj)
	if err != nil || adjResp.StatusCode != http.StatusOK {
		t.Fatalf("POST /v1/tools/adjudicate failed: %+v err=%v", adjResp, err)
	}
	var adjOut struct {
		Verdict      string `json:"verdict"`
		ReceiptToken string `json:"receiptToken"`
	}
	_ = json.NewDecoder(adjResp.Body).Decode(&adjOut)
	adjResp.Body.Close()
	if adjOut.Verdict != "PROVEN" || !strings.HasPrefix(adjOut.ReceiptToken, "nektarr1.") {
		t.Fatalf("expected PROVEN + nektarr1.* receiptToken, got %+v", adjOut)
	}
	vResp, err := http.Get(ts.URL + "/v1/verify?r=" + adjOut.ReceiptToken)
	if err != nil || vResp.StatusCode != http.StatusOK {
		t.Fatalf("GET /v1/verify?r= failed: %+v err=%v", vResp, err)
	}
	vBody, _ := io.ReadAll(vResp.Body)
	vResp.Body.Close()
	if !strings.Contains(string(vBody), `"receiptToken":"nektarr1.`) {
		t.Fatalf("unexpected /v1/verify?r= body: %s", string(vBody))
	}

	// 6. Discovery manifest (/.well-known/nektar) exposes /mcp!
	cResp, err := http.Get(ts.URL + "/.well-known/nektar")
	if err != nil || cResp.StatusCode != http.StatusOK {
		t.Fatal(err)
	}
	var wk map[string]any
	_ = json.NewDecoder(cResp.Body).Decode(&wk)
	cResp.Body.Close()
	if wk["mcp"] != "/mcp" {
		t.Fatalf("expected /.well-known/nektar mcp==\"/mcp\", got %v", wk["mcp"])
	}

	// 7. Policy creation + bare-origin hub join!
	reqPol, _ := http.NewRequest(http.MethodPost, ts.URL+"/v1/policies", strings.NewReader(`{"preset":"both"}`))
	reqPol.Header.Set("Authorization", "Bearer op-secret-2")
	polResp, err := http.DefaultClient.Do(reqPol)
	if err != nil || polResp.StatusCode != http.StatusOK {
		t.Fatalf("POST /v1/policies failed: %+v err=%v", polResp, err)
	}
	polResp.Body.Close()

	// Join bare-origin LightBSV overlay host via POST /v1/hubs!
	overlayHost := testkit.NewLightBSVOverlay(t, port.Tracker())
	reqJoin, _ := http.NewRequest(http.MethodPost, ts.URL+"/v1/hubs", strings.NewReader(`{"url":"`+overlayHost.URL()+`"}`))
	reqJoin.Header.Set("Authorization", "Bearer op-secret-2")
	jResp, err := http.DefaultClient.Do(reqJoin)
	if err != nil || jResp.StatusCode != http.StatusOK {
		t.Fatalf("POST /v1/hubs failed: %+v err=%v", jResp, err)
	}
	jResp.Body.Close()

	// 8. Multi-client stdio -> Streamable HTTP `/mcp` bridge ("one brain, many mouths")!
	stdinPayload := strings.Join([]string{
		`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2024-11-05","capabilities":{},"clientInfo":{"name":"test-cli","version":"1.0"}}}`,
		`{"jsonrpc":"2.0","id":2,"method":"tools/list","params":{}}`,
		`{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"ledger","arguments":{"action":"state","ledger":"welcome-judge"}}}`,
	}, "\n") + "\n"
	var stdout bytes.Buffer
	if err := RunStdioBridgeWithOptions(ctx, StdioBridgeOptions{DaemonURL: ts.URL, BearerToken: "http-secret-1"}, strings.NewReader(stdinPayload), &stdout); err != nil {
		t.Fatalf("RunStdioBridge failed: %v", err)
	}
	outStr := stdout.String()
	if !strings.Contains(outStr, `"name":"adjudicate"`) || !strings.Contains(outStr, `"name":"ledger"`) {
		t.Fatalf("expected MCP bridge tools/list to include adjudicate & ledger, got:\n%s", outStr)
	}
	if !strings.Contains(outStr, "welcome-judge") {
		t.Fatalf("expected MCP bridge ledger state to return welcome-judge shard, got:\n%s", outStr)
	}
}
