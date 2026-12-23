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
	"github.com/kryptokrates/nektar/internal/judge"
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
	mem, err := judge.New(db, port, bstack.NewGroupRegistry(), bstack.NewMemoryObjectStore(), judge.Config{})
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
		if tl.Title == "" || tl.Annotations == nil {
			t.Fatalf("expected MCP 2025-06-18 Title and Annotations on %q, got title=%q ann=%+v", tl.Name, tl.Title, tl.Annotations)
		}
	}
	sort.Strings(names)
	want := []string{"adjudicate", "rules", "verify"}
	if strings.Join(names, ",") != strings.Join(want, ",") {
		t.Fatalf("default MCP tools = %v, want %v", names, want)
	}

	// 2. Drive rules(add_facts) -> rules(add_rules) -> adjudicate through MCP!
	if res, err := sess.CallTool(ctx, &mcp.CallToolParams{
		Name: "rules",
		Arguments: map[string]any{
			"action": "add_facts",
			"ledger": "ops",
			"zone":   "working_memory",
			"atoms":  []string{`entity_role("alice", "approver")`, `request_tx("alice", 3000)`},
		},
	}); err != nil || res.IsError {
		t.Fatalf("MCP rules(add_facts) failed: res=%+v err=%v", res, err)
	}
	if res, err := sess.CallTool(ctx, &mcp.CallToolParams{
		Name: "rules",
		Arguments: map[string]any{
			"action": "add_rules",
			"ledger": "ops",
			"zone":   "working_memory",
			"rules":  []string{`can_approve(A, Amt) :- entity_role(A, "approver"), request_tx(A, Amt), :le(Amt, 5000).`},
		},
	}); err != nil || res.IsError {
		t.Fatalf("MCP rules(add_rules) failed: res=%+v err=%v", res, err)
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
	req200.Header.Set("X-Nektar-Checkout-Token", verdictstore.ComputeCheckoutTokenForRequest("fiat-webhook-secret-test", "adjudicate", body))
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

func TestRobotJudgeFastPathBatchedMCPTwoTurns(t *testing.T) {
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
	mem, err := judge.New(db, port, bstack.NewGroupRegistry(), bstack.NewMemoryObjectStore(), judge.Config{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { mem.Close() })

	app, err := NewApp(mem, Config{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { app.Close() })

	t1, t2 := mcp.NewInMemoryTransports()
	if _, err := app.MCP().Connect(ctx, t1, nil); err != nil {
		t.Fatal(err)
	}
	cli := mcp.NewClient(&mcp.Implementation{Name: "hermes-fast-path-test", Version: "1.0"}, nil)
	sess, err := cli.Connect(ctx, t2, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = sess.Close() }()

	// Turn 1: Multi-zone rules(add_facts, entries) + multi-zone rules(add_rules, entries) in 2 calls.
	if res, err := sess.CallTool(ctx, &mcp.CallToolParams{
		Name: "rules",
		Arguments: map[string]any{
			"action": "add_facts",
			"ledger": "match-tickets",
			"entries": []map[string]any{
				{"zone": "working_memory", "atoms": []string{`home_ticket_usd(60)`, `home_ticket_usd(140)`, `home_ticket_eur(100)`}},
				{"zone": "locked_vault", "path": "boss/derby-exception", "atoms": []string{`boss_derby_limit_usd(250)`}},
			},
		},
	}); err != nil || res.IsError {
		t.Fatalf("MCP batched rules(add_facts) failed: res=%+v err=%v", res, err)
	}
	if res, err := sess.CallTool(ctx, &mcp.CallToolParams{
		Name: "rules",
		Arguments: map[string]any{
			"action": "add_rules",
			"ledger": "match-tickets",
			"entries": []map[string]any{
				{"zone": "public", "rules": []string{`forbid_home_ticket_usd(Amt) :- home_ticket_usd(Amt), :gt(Amt, 80).`}},
				{"zone": "working_memory", "rules": []string{`allow_home_ticket_usd(Amt) :- home_ticket_usd(Amt), :le(Amt, 80).`}},
				{"zone": "locked_vault", "rules": []string{`allow_boss_derby(Amt) :- home_ticket_usd(Amt), boss_derby_limit_usd(Max), :le(Amt, Max).`}},
			},
		},
	}); err != nil || res.IsError {
		t.Fatalf("MCP batched rules(add_rules) failed: res=%+v err=%v", res, err)
	}

	// Turn 2: Single batched adjudicate with maxZone="working_memory" evaluates all 4 queries in 1 MCP call.
	adjRes, err := sess.CallTool(ctx, &mcp.CallToolParams{
		Name: "adjudicate",
		Arguments: map[string]any{
			"ledger":  "match-tickets",
			"maxZone": "working_memory",
			"queries": []map[string]any{
				{"queryAtom": `allow_home_ticket_usd(60)`, "prohibitionQueryAtom": `forbid_home_ticket_usd(60)`},
				{"queryAtom": `allow_home_ticket_usd(140)`, "prohibitionQueryAtom": `forbid_home_ticket_usd(140)`},
				{"queryAtom": `allow_home_ticket_eur(100)`},
				{"queryAtom": `allow_boss_derby(140)`},
			},
		},
	})
	if err != nil || adjRes.IsError || len(adjRes.Content) == 0 {
		t.Fatalf("MCP batched adjudicate failed: res=%+v err=%v", adjRes, err)
	}
	tc, ok := adjRes.Content[0].(*mcp.TextContent)
	if !ok {
		t.Fatalf("expected TextContent, got %T", adjRes.Content[0])
	}
	var parsed struct {
		Count   int `json:"count"`
		Results []struct {
			Verdict              string `json:"verdict"`
			ReceiptToken         string `json:"receiptToken"`
			VerifyURL            string `json:"verifyUrl"`
			ReceiptVerifiedLocal bool   `json:"receiptVerifiedLocal"`
		} `json:"results"`
	}
	if err := json.Unmarshal([]byte(tc.Text), &parsed); err != nil {
		t.Fatalf("unmarshal batch adjudicate: %v\nbody=%s", err, tc.Text)
	}
	if parsed.Count != 4 || len(parsed.Results) != 4 {
		t.Fatalf("expected 4 batch results, got %d", parsed.Count)
	}
	if len(tc.Text) > 6000 {
		t.Fatalf("expected compact batched MCP adjudicate response <= 6 KiB (avoiding host spillover), got %d bytes", len(tc.Text))
	}
	wantV := []string{"PROVEN", "DENIED", "UNPROVABLE", "UNPROVABLE"}
	tokens := make([]string, 0, 4)
	for i, w := range wantV {
		if parsed.Results[i].Verdict != w {
			t.Fatalf("result[%d]: verdict=%s want=%s", i, parsed.Results[i].Verdict, w)
		}
		if !strings.HasPrefix(parsed.Results[i].ReceiptToken, "nektarr1.") || !parsed.Results[i].ReceiptVerifiedLocal || !strings.HasPrefix(parsed.Results[i].VerifyURL, "/v1/verify/nektarr1.") {
			t.Fatalf("result[%d]: incomplete inline receipt fields: %+v", i, parsed.Results[i])
		}
		tokens = append(tokens, parsed.Results[i].ReceiptToken)
	}

	// Single batched verify(tokens[]) verifies all 4 tokens in 1 call.
	verRes, err := sess.CallTool(ctx, &mcp.CallToolParams{
		Name:      "verify",
		Arguments: map[string]any{"tokens": tokens},
	})
	if err != nil || verRes.IsError {
		t.Fatalf("MCP batched verify failed: res=%+v err=%v", verRes, err)
	}
	vtc, ok := verRes.Content[0].(*mcp.TextContent)
	if !ok {
		t.Fatalf("unexpected batched verify output: %+v", verRes.Content)
	}
	var verParsed struct {
		OK    bool `json:"ok"`
		Count int  `json:"count"`
	}
	if err := json.Unmarshal([]byte(vtc.Text), &verParsed); err != nil || !verParsed.OK || verParsed.Count != 4 {
		t.Fatalf("unexpected batched verify output: %s", vtc.Text)
	}

	// Single-call rules(action="anchor", includeTransitions=true) returns anchor + state + transitions together.
	ancRes, err := sess.CallTool(ctx, &mcp.CallToolParams{
		Name: "rules",
		Arguments: map[string]any{
			"action":             "anchor",
			"ledger":             "match-tickets",
			"includeTransitions": true,
		},
	})
	if err != nil || ancRes.IsError {
		t.Fatalf("MCP ledger anchor(includeTransitions) failed: res=%+v err=%v", ancRes, err)
	}
	atc, ok := ancRes.Content[0].(*mcp.TextContent)
	if !ok {
		t.Fatalf("unexpected anchor output: %+v", ancRes.Content)
	}
	var ancParsed struct {
		AnchorTxID      string `json:"anchorTxid"`
		TransitionCount int    `json:"transitionCount"`
	}
	if err := json.Unmarshal([]byte(atc.Text), &ancParsed); err != nil || ancParsed.AnchorTxID == "" || ancParsed.TransitionCount != 4 {
		t.Fatalf("expected inline anchorTxid and transitionCount=4, got: %s", atc.Text)
	}
}
