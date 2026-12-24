package server

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/kryptokrates/nektar-core/bstack"
	"github.com/kryptokrates/nektar-core/chain"
	"github.com/kryptokrates/nektar-core/store"
	"github.com/kryptokrates/nektar/internal/judge"
)

func TestMCPToolsListByteBudgetAndLedgerSchemaIsolation(t *testing.T) {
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

	// Seed Rules with Tier 0 prohibition, Tier 25 rule, and Tier 80 secret.
	if _, err := mem.AssertFact(ctx, judge.AssertFactInput{
		Shard: "clinic-test",
		Tier:  80,
		Atoms: []string{`secret_margin("drug_x", "2.50_CHF")`},
	}); err != nil {
		t.Fatalf("AssertFact tier 80: %v", err)
	}
	if _, err := mem.CommitRules(ctx, judge.CommitRulesInput{
		Shard: "clinic-test",
		Tier:  0,
		Rules: []string{`verboten(P, "drug_x") :- input_patient(P, Age), :lt(Age, 18).`},
	}); err != nil {
		t.Fatalf("CommitRules tier 0: %v", err)
	}
	if _, err := mem.CommitRules(ctx, judge.CommitRulesInput{
		Shard: "clinic-test",
		Tier:  25,
		Rules: []string{`erlaubt(P, "drug_x") :- input_patient(P, Age), :ge(Age, 18), !verboten(P, "drug_x").`},
	}); err != nil {
		t.Fatalf("CommitRules tier 25: %v", err)
	}

	t1, t2 := mcp.NewInMemoryTransports()
	if _, err := app.MCP().Connect(ctx, t1, nil); err != nil {
		t.Fatal(err)
	}
	cli := mcp.NewClient(&mcp.Implementation{Name: "perf-test-client", Version: "1.0"}, nil)
	sess, err := cli.Connect(ctx, t2, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = sess.Close() }()

	// 1. Fitness budget: default "judge" tools/list MUST stay compact (< 10 KB, down from 36 KB).
	listRes, err := sess.ListTools(ctx, &mcp.ListToolsParams{})
	if err != nil {
		t.Fatal(err)
	}
	rawTools, err := json.Marshal(listRes.Tools)
	if err != nil {
		t.Fatal(err)
	}
	const maxJudgeToolsListBytes = 10_000
	if len(rawTools) > maxJudgeToolsListBytes {
		t.Fatalf("default judge tools/list regressed above %d bytes: got %d bytes", maxJudgeToolsListBytes, len(rawTools))
	}
	t.Logf("default judge tools/list compact size = %d bytes (~%d tokens)", len(rawTools), len(rawTools)/4)

	// 2. Fast rules(action="schema", maxZone="working_memory") returns predicates, requiredInputs, visible rules,
	//    and MUST NOT leak Tier 80 secrets.
	scRes, err := sess.CallTool(ctx, &mcp.CallToolParams{
		Name: "rules",
		Arguments: map[string]any{
			"action":  "schema",
			"ledger":  "clinic-test",
			"maxZone": "working_memory",
		},
	})
	if err != nil || scRes.IsError {
		t.Fatalf("rules(action=schema) failed: res=%+v err=%v", scRes, err)
	}
	if scRes.StructuredContent != nil {
		t.Fatalf("expected single-copy TextContent without duplicate StructuredContent, got %v", scRes.StructuredContent)
	}
	tc, ok := scRes.Content[0].(*mcp.TextContent)
	if !ok {
		t.Fatalf("expected TextContent, got %T", scRes.Content[0])
	}
	if strings.Contains(tc.Text, "2.50_CHF") || strings.Contains(tc.Text, "secret_margin") {
		t.Fatalf("Tier 80 secret leaked into maxTier=25 ledger(schema): %s", tc.Text)
	}
	var sc judge.LawBookSchema
	if err := json.Unmarshal([]byte(tc.Text), &sc); err != nil {
		t.Fatalf("unmarshal schema: %v (raw=%s)", err, tc.Text)
	}
	if sc.RuleCount != 2 || sc.FactCount != 0 {
		t.Fatalf("expected 2 visible rules and 0 visible facts at maxTier=25, got rules=%d facts=%d", sc.RuleCount, sc.FactCount)
	}
	joinedInputs := strings.Join(sc.RequiredInputs, ",")
	if !strings.Contains(joinedInputs, "input_patient/2") {
		t.Fatalf("expected requiredInputs to contain input_patient/2, got %v", sc.RequiredInputs)
	}
	joinedProhibs := strings.Join(sc.Prohibitions, ",")
	if !strings.Contains(joinedProhibs, "verboten/2") {
		t.Fatalf("expected prohibitions to contain verboten/2, got %v", sc.Prohibitions)
	}

	// 3. REST endpoints GET /v1/lawbooks and GET /v1/lawbook/{shard}/schema?maxTier=25
	//    used by Hermes pre_llm_call speculative schema prefetcher (zero Tier 80 leak).
	ts := httptest.NewServer(app.Handler())
	t.Cleanup(ts.Close)

	listResp, err := ts.Client().Get(ts.URL + "/v1/lawbooks")
	if err != nil {
		t.Fatalf("GET /v1/lawbooks: %v", err)
	}
	var listed struct {
		Count  int      `json:"count"`
		Shards []string `json:"shards"`
	}
	if err := json.NewDecoder(listResp.Body).Decode(&listed); err != nil {
		t.Fatalf("decode /v1/lawbooks: %v", err)
	}
	_ = listResp.Body.Close()
	if listResp.StatusCode != http.StatusOK || !strings.Contains(strings.Join(listed.Shards, ","), "clinic-test") {
		t.Fatalf("expected clinic-test in /v1/lawbooks, got HTTP %d %+v", listResp.StatusCode, listed)
	}

	restSchemaResp, err := ts.Client().Get(ts.URL + "/v1/lawbook/clinic-test/schema?maxTier=25")
	if err != nil {
		t.Fatalf("GET /v1/lawbook/clinic-test/schema: %v", err)
	}
	var restBuf bytes.Buffer
	_, _ = restBuf.ReadFrom(restSchemaResp.Body)
	_ = restSchemaResp.Body.Close()
	if restSchemaResp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 from REST schema, got %d: %s", restSchemaResp.StatusCode, restBuf.String())
	}
	if strings.Contains(restBuf.String(), "2.50_CHF") || strings.Contains(restBuf.String(), "secret_margin") {
		t.Fatalf("Tier 80 secret leaked into REST maxTier=25 schema: %s", restBuf.String())
	}
	if !strings.Contains(restBuf.String(), "input_patient/2") {
		t.Fatalf("expected input_patient/2 in REST schema: %s", restBuf.String())
	}
}

func TestMCPBridgeConcurrentPipelining(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v1/health" {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"ok":true,"network":"memory"}`))
			return
		}
		var req struct {
			ID json.RawMessage `json:"id"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		time.Sleep(120 * time.Millisecond)
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"jsonrpc": "2.0",
			"id":      req.ID,
			"result":  map[string]any{"ok": true},
		})
	}))
	t.Cleanup(srv.Close)

	inBuf := strings.NewReader(strings.Join([]string{
		`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"adjudicate","arguments":{}}}`,
		`{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"adjudicate","arguments":{}}}`,
		`{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"adjudicate","arguments":{}}}`,
		`{"jsonrpc":"2.0","id":4,"method":"tools/call","params":{"name":"adjudicate","arguments":{}}}`,
	}, "\n") + "\n")
	var outBuf bytes.Buffer

	start := time.Now()
	if err := RunStdioBridgeWithOptions(context.Background(), StdioBridgeOptions{
		DaemonURL: srv.URL,
	}, inBuf, &outBuf); err != nil {
		t.Fatalf("RunStdioBridgeWithOptions: %v", err)
	}
	elapsed := time.Since(start)
	lines := strings.Split(strings.TrimSpace(outBuf.String()), "\n")
	if len(lines) != 4 {
		t.Fatalf("expected 4 JSON-RPC responses, got %d: %s", len(lines), outBuf.String())
	}
	// Serial execution would take >= 480ms; concurrent pipelining completes in ~120-250ms.
	if elapsed > 380*time.Millisecond {
		t.Fatalf("expected concurrent pipelining (<380ms for 4x120ms calls), got %s", elapsed)
	}
	t.Logf("4 concurrent 120ms MCP bridge calls finished in %s", elapsed)
}

func TestMCPBridgePerShardSerializationNoCrossShardHOL(t *testing.T) {
	var mu sync.Mutex
	finishOrder := make([]string, 0, 3)
	writeDoneAt := time.Time{}
	sameShardReadStartAt := time.Time{}
	otherShardReadDoneAt := time.Time{}

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v1/health" {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"ok":true,"network":"memory"}`))
			return
		}
		var req struct {
			ID     json.RawMessage `json:"id"`
			Params struct {
				Name      string         `json:"name"`
				Arguments map[string]any `json:"arguments"`
			} `json:"params"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		idStr := string(req.ID)
		switch idStr {
		case "1":
			// Slow write/anchor on shard-a (300ms)
			time.Sleep(300 * time.Millisecond)
			mu.Lock()
			writeDoneAt = time.Now()
			finishOrder = append(finishOrder, "write-a")
			mu.Unlock()
		case "2":
			// Read on completely unrelated shard-b (10ms) MUST NOT wait for write-a!
			time.Sleep(10 * time.Millisecond)
			mu.Lock()
			otherShardReadDoneAt = time.Now()
			finishOrder = append(finishOrder, "read-b")
			mu.Unlock()
		case "3":
			// Read on same shard-a MUST strictly wait until write-a finishes!
			mu.Lock()
			sameShardReadStartAt = time.Now()
			mu.Unlock()
			time.Sleep(10 * time.Millisecond)
			mu.Lock()
			finishOrder = append(finishOrder, "read-a")
			mu.Unlock()
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"jsonrpc": "2.0",
			"id":      req.ID,
			"result":  map[string]any{"ok": true},
		})
	}))
	t.Cleanup(srv.Close)

	inBuf := strings.NewReader(strings.Join([]string{
		`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"rules","arguments":{"action":"deploy_rulebook","ledger":"shard-a"}}}`,
		`{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"adjudicate","arguments":{"ledger":"shard-b"}}}`,
		`{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"adjudicate","arguments":{"ledger":"shard-a"}}}`,
	}, "\n") + "\n")
	var outBuf bytes.Buffer

	if err := RunStdioBridgeWithOptions(context.Background(), StdioBridgeOptions{
		DaemonURL: srv.URL,
	}, inBuf, &outBuf); err != nil {
		t.Fatalf("RunStdioBridgeWithOptions: %v", err)
	}

	mu.Lock()
	defer mu.Unlock()
	if len(finishOrder) != 3 {
		t.Fatalf("expected 3 completed calls, got %v", finishOrder)
	}
	if !otherShardReadDoneAt.Before(writeDoneAt) {
		t.Fatalf("HOL BLOCKING REGRESSION: unrelated shard-b read finished AFTER slow shard-a write (order=%v)", finishOrder)
	}
	if sameShardReadStartAt.Before(writeDoneAt) {
		t.Fatalf("CAUSALITY VIOLATION: same shard-a read started BEFORE shard-a write finished (order=%v)", finishOrder)
	}
	t.Logf("per-shard bridge scheduling verified cleanly: order=%v", finishOrder)
}

func TestMCPVerifyLawBookJSONPathOfflineAndTamper(t *testing.T) {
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

	if _, err := mem.AssertFact(ctx, judge.AssertFactInput{
		Shard: "pilot-json",
		Tier:  0,
		Atoms: []string{`certified_pilot("lara")`},
	}); err != nil {
		t.Fatalf("AssertFact: %v", err)
	}
	if _, err := mem.CommitRules(ctx, judge.CommitRulesInput{
		Shard: "pilot-json",
		Tier:  25,
		Rules: []string{`can_fly(P) :- certified_pilot(P).`},
	}); err != nil {
		t.Fatalf("CommitRules: %v", err)
	}
	lbBytes, _, err := mem.ExportLawBookJSON(ctx, "pilot-json", nil)
	if err != nil {
		t.Fatalf("ExportLawBookJSON: %v", err)
	}
	dir := t.TempDir()
	origPath := filepath.Join(dir, "pilot-json.json")
	if err := os.WriteFile(origPath, lbBytes, 0o600); err != nil {
		t.Fatal(err)
	}

	app, err := NewApp(mem, Config{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { app.Close() })

	// 1. Valid local .json path with UNPROVABLE independent replay
	res, err := app.toolbox.ExecVerifyJudge(ctx, MCPVerifyJudgeInput{
		LawBookJSONPath: origPath,
		QueryAtom:       `can_fly("bob")`,
	})
	if err != nil {
		t.Fatalf("ExecVerifyJudge(lawBookJsonPath valid): %v", err)
	}
	raw, _ := json.Marshal(res)
	if !strings.Contains(string(raw), `"ok":true`) || !strings.Contains(string(raw), `"UNPROVABLE"`) {
		t.Fatalf("expected ok=true UNPROVABLE replay via lawBookJsonPath, got %s", string(raw))
	}

	// 2. Non-operator remote caller MUST be blocked from reading local disk paths
	remoteCtx := WithCallerAuth(ctx, CallerAuth{Authenticated: true, IsOperator: false, CallerPubHex: "02" + strings.Repeat("a", 64), IsCapabilityBearer: true})
	if _, err := app.toolbox.ExecVerifyJudge(remoteCtx, MCPVerifyJudgeInput{LawBookJSONPath: origPath}); err == nil {
		t.Fatal("SECURITY FAILURE: remote delegated caller was allowed to read local lawBookJsonPath")
	}

	// 3. Non-.json extension MUST be rejected
	txtPath := filepath.Join(dir, "secret.txt")
	_ = os.WriteFile(txtPath, []byte(`{"secret":true}`), 0o600)
	if _, err := app.toolbox.ExecVerifyJudge(ctx, MCPVerifyJudgeInput{LawBookJSONPath: txtPath}); err == nil {
		t.Fatal("SECURITY FAILURE: non-.json file accepted by lawBookJsonPath")
	}
}

func TestDeployRulebookNonFatalAnchorFailureAndAsyncMode(t *testing.T) {
	ctx := context.Background()
	db, err := store.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	// Unfunded 0-sat node with no sponsor hub -> AnchorShardDedup deterministically fails with insufficient funds!
	port, err := chain.Open(ctx, chain.Config{
		Network:            "memory",
		DataDir:            t.TempDir(),
		ZeroInitialBalance: true,
	})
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

	// 1. Synchronous anchorAfter=true on unfunded node MUST return committed rulebook + honest anchorStatus=anchor_failed (never discarding committed facts/rules!)
	res, err := app.toolbox.ExecLedger(ctx, MCPLedgerInput{
		Action:      "deploy_rulebook",
		Ledger:      "resilience-test",
		AnchorAfter: true,
		FactEntries: []MCPAssertFactEntry{{Tier: 0, Atoms: []string{`safe_user("alice")`}}},
		RuleEntries: []MCPCommitRuleEntry{{Tier: 25, Rules: []string{`allow_login(U) :- safe_user(U).`}}},
	})
	if err != nil {
		t.Fatalf("expected non-fatal anchor failure after committed deploy_rulebook, got err=%v", err)
	}
	m, ok := res.(map[string]any)
	if !ok {
		t.Fatalf("expected map response, got %T", res)
	}
	if m["ok"] != true || m["anchorStatus"] != "anchor_failed" || strings.TrimSpace(m["anchorError"].(string)) == "" {
		t.Fatalf("expected ok=true + anchorStatus=anchor_failed + anchorError, got %+v", m)
	}
	if _, hasHonesty := m["honestyNote"]; !hasHonesty {
		t.Fatalf("expected honestyNote on failed post-commit anchor, got %+v", m)
	}
	st, err := mem.GetLawBookState("resilience-test")
	if err != nil || st.FactCount != 1 || st.RuleCount != 1 {
		t.Fatalf("expected committed shard state preserved (1 fact, 1 rule), got %+v err=%v", st, err)
	}

	// 2. async=true + anchorAfter=true MUST return immediately with anchorStatus=anchor_queued!
	resAsync, err := app.toolbox.ExecLedger(ctx, MCPLedgerInput{
		Action:      "deploy_rulebook",
		Ledger:      "resilience-async",
		AnchorAfter: true,
		Async:       true,
		FactEntries: []MCPAssertFactEntry{{Tier: 0, Atoms: []string{`safe_user("bob")`}}},
	})
	if err != nil {
		t.Fatalf("deploy_rulebook async failed: %v", err)
	}
	ma := resAsync.(map[string]any)
	if ma["anchorStatus"] != "anchor_queued" || ma["anchorQueued"] != true {
		t.Fatalf("expected anchor_queued for async deploy_rulebook, got %+v", ma)
	}
}
