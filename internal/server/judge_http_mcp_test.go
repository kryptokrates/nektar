package server

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sort"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/kryptokrates/nektar-core/bstack"
	"github.com/kryptokrates/nektar-core/chain"
	"github.com/kryptokrates/nektar/internal/memory"
	"github.com/kryptokrates/nektar-core/store"
	"github.com/kryptokrates/nektar/internal/verdictstore"
)

func TestRobotJudgeGlassWallMCPAndRESTEndToEnd(t *testing.T) {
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
	t.Cleanup(func() { mem.Close() })

	app, err := NewApp(mem, Config{
		VerdictPriceSats:   10,
		CheckoutHMACSecret: "fiat-webhook-secret-test",
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { app.Close() })

	// 1. Verify default MCP server exposes STRICTLY the 5 Glass Wall Governor tools!
	t1, t2 := mcp.NewInMemoryTransports()
	if _, err := app.MCP().Connect(ctx, t1, nil); err != nil {
		t.Fatal(err)
	}
	cli := mcp.NewClient(&mcp.Implementation{Name: "judge-mcp-client", Version: "1.0"}, nil)
	sess, err := cli.Connect(ctx, t2, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = sess.Close() }()

	listRes, err := sess.ListTools(ctx, &mcp.ListToolsParams{})
	if err != nil {
		t.Fatal(err)
	}
	names := make([]string, 0, len(listRes.Tools))
	for _, tl := range listRes.Tools {
		names = append(names, tl.Name)
	}
	sort.Strings(names)
	want := []string{"adjudicate", "assert_fact", "commit_rule", "ledger", "verify"}
	if strings.Join(names, ",") != strings.Join(want, ",") {
		t.Fatalf("default MCP tools = %v, want %v", names, want)
	}

	// 2. Drive assert_fact -> commit_rule -> adjudicate through MCP!
	if res, err := sess.CallTool(ctx, &mcp.CallToolParams{
		Name: "assert_fact",
		Arguments: map[string]any{
			"ledger": "ops",
			"tier":   25,
			"atoms":  []string{`entity_role("alice", "approver")`, `request_tx("alice", 3000)`},
		},
	}); err != nil || res.IsError {
		t.Fatalf("MCP assert_fact failed: res=%+v err=%v", res, err)
	}
	if res, err := sess.CallTool(ctx, &mcp.CallToolParams{
		Name: "commit_rule",
		Arguments: map[string]any{
			"ledger": "ops",
			"tier":   25,
			"rules":  []string{`can_approve(A, Amt) :- entity_role(A, "approver"), request_tx(A, Amt), :le(Amt, 5000).`},
		},
	}); err != nil || res.IsError {
		t.Fatalf("MCP commit_rule failed: res=%+v err=%v", res, err)
	}
	adjRes, err := sess.CallTool(ctx, &mcp.CallToolParams{
		Name: "adjudicate",
		Arguments: map[string]any{
			"ledger":    "ops",
			"queryAtom": `can_approve("alice", 3000)`,
		},
	})
	if err != nil || adjRes.IsError || len(adjRes.Content) == 0 {
		t.Fatalf("MCP adjudicate failed: res=%+v err=%v", adjRes, err)
	}
	if tc, ok := adjRes.Content[0].(*mcp.TextContent); !ok || !strings.Contains(tc.Text, `"PROVEN"`) {
		t.Fatalf("expected PROVEN from MCP adjudicate, got %+v", adjRes.Content)
	} else {
		idx := strings.Index(tc.Text, `"receiptToken"`)
		if idx < 0 || idx > 400 || !strings.Contains(tc.Text, `nektarr1.`) {
			t.Fatalf("expected compact MCP adjudicate to place receiptToken near top (<=400B), idx=%d len=%d", idx, len(tc.Text))
		}
		if strings.Contains(tc.Text, `"bundle":`) {
			t.Fatalf("expected default MCP adjudicate to omit inline AuditBundle unless includeBundle=true, len=%d", len(tc.Text))
		}
	}

	// 3. Test REST /v1/adjudicate BRC-105 HTTP 402 paywall -> 200 with checkout token!
	ts := httptest.NewServer(app.Handler())
	defer ts.Close()
	body, _ := json.Marshal(map[string]any{"shard": "ops", "queryAtom": `can_approve("alice", 3000)`})

	resp402, err := ts.Client().Post(ts.URL+"/v1/adjudicate", "application/json", bytes.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	_ = resp402.Body.Close()
	if resp402.StatusCode != http.StatusPaymentRequired {
		t.Fatalf("expected HTTP 402 for unpaid /v1/adjudicate, got %d", resp402.StatusCode)
	}

	req200, _ := http.NewRequestWithContext(ctx, http.MethodPost, ts.URL+"/v1/adjudicate", bytes.NewReader(body))
	req200.Header.Set("Content-Type", "application/json")
	req200.Header.Set("X-Nektar-Checkout-Token", verdictstore.ComputeCheckoutToken("fiat-webhook-secret-test", "adjudicate"))
	resp200, err := ts.Client().Do(req200)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp200.Body.Close() }()
	if resp200.StatusCode != http.StatusOK {
		t.Fatalf("expected HTTP 200 for paid /v1/adjudicate, got %d", resp200.StatusCode)
	}

	// 4. Test GET /v1/lawbook/ops/export -> POST /v1/verify/lawbook offline replay!
	respZip, err := ts.Client().Get(ts.URL + "/v1/lawbook/ops/export")
	if err != nil {
		t.Fatal(err)
	}
	var zipBuf bytes.Buffer
	_, _ = zipBuf.ReadFrom(respZip.Body)
	_ = respZip.Body.Close()
	if respZip.StatusCode != http.StatusOK || zipBuf.Len() == 0 {
		t.Fatalf("expected 200 zip export, got code=%d len=%d", respZip.StatusCode, zipBuf.Len())
	}
	respVerify, err := ts.Client().Post(
		ts.URL+`/v1/verify/lawbook?queryAtom=can_approve("alice",3000)`,
		"application/zip",
		bytes.NewReader(zipBuf.Bytes()),
	)
	if err != nil {
		t.Fatal(err)
	}
	var verBuf bytes.Buffer
	_, _ = verBuf.ReadFrom(respVerify.Body)
	_ = respVerify.Body.Close()
	if respVerify.StatusCode != http.StatusOK || !strings.Contains(verBuf.String(), `"PROVEN"`) {
		t.Fatalf("expected 200 PROVEN from /v1/verify/lawbook, got code=%d body=%s", respVerify.StatusCode, verBuf.String())
	}
}
