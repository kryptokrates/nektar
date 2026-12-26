package server

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// estimateAntigravityToolTokens implements Antigravity's customization_token_budget estimator
// (`ceil(utf8_bytes / 3)`) over a serialized MCP tool definition (name + description + inputSchema).
func estimateAntigravityToolTokens(t *testing.T, tool *mcp.Tool) int {
	t.Helper()
	wire := map[string]any{
		"name":        tool.Name,
		"description": tool.Description,
		"inputSchema": tool.InputSchema,
	}
	raw, err := json.Marshal(wire)
	if err != nil {
		t.Fatalf("marshal MCP tool %s: %v", tool.Name, err)
	}
	return (len(raw) + 2) / 3
}

// TestMCPToolSchemaCustomizationBudget guards against schema bloat that could trip Antigravity's
// 20,000-token customization_token_budget (which silently drops largest tools first when exceeded).
// Nektar's 3 Rules tools (`rules`, `adjudicate`, `verify`) must stay <= 2,500 tokens so the combined
// 9-tool unified Nektar surface (3 Rules + 6 Memory <= 5,000) stays <= 7,500 tokens total.
func TestMCPToolSchemaCustomizationBudget(t *testing.T) {
	ctx := context.Background()
	tb := NewToolbox(nil, nil, nil, "judge")
	srv := NewMCPServerWithToolbox(tb)

	t1, t2 := mcp.NewInMemoryTransports()
	ss, err := srv.Connect(ctx, t1, nil)
	if err != nil {
		t.Fatalf("server connect: %v", err)
	}
	defer func() { _ = ss.Close() }()

	client := mcp.NewClient(&mcp.Implementation{Name: "budget-probe", Version: "1.0"}, nil)
	cs, err := client.Connect(ctx, t2, nil)
	if err != nil {
		t.Fatalf("client connect: %v", err)
	}
	defer func() { _ = cs.Close() }()

	res, err := cs.ListTools(ctx, nil)
	if err != nil {
		t.Fatalf("ListTools: %v", err)
	}
	if len(res.Tools) != 3 {
		t.Fatalf("expected 3 default judge MCP tools, got %d", len(res.Tools))
	}

	const maxJudgeToolsTokens = 2500
	totalTokens := 0
	for _, tool := range res.Tools {
		toks := estimateAntigravityToolTokens(t, tool)
		totalTokens += toks
		if toks > 1000 {
			t.Errorf("tool %q schema grew to %d tokens (max 1,000 per Rules tool)", tool.Name, toks)
		}
	}
	if totalTokens > maxJudgeToolsTokens {
		t.Fatalf("Rules MCP tools consumed %d Antigravity customization tokens (max %d; 9-tool total budget <= 7,500 / 20,000)", totalTokens, maxJudgeToolsTokens)
	}
}

func TestUnifiedOneToolMCPDispatchAndLegacyRejected(t *testing.T) {
	tool := UnifiedNektarMCPTool()
	oneToolTokens := estimateAntigravityToolTokens(t, tool)
	t.Logf("unified 1-tool `nektar` schema tokens = %d", oneToolTokens)
	if oneToolTokens > 650 {
		t.Fatalf("unified 1-tool `nektar` schema consumed %d Antigravity tokens (must stay <= 650 tokens)", oneToolTokens)
	}

	var mu sync.Mutex
	var judgeCalls, compCalls []string
	judgeSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v1/health" {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"ok":true,"network":"main"}`))
			return
		}
		body, _ := io.ReadAll(r.Body)
		var env struct {
			ID     json.RawMessage `json:"id"`
			Method string          `json:"method"`
			Params struct {
				Name      string         `json:"name"`
				Arguments map[string]any `json:"arguments"`
			} `json:"params"`
		}
		_ = json.Unmarshal(body, &env)
		w.Header().Set("Content-Type", "application/json")
		switch env.Method {
		case "initialize":
			_, _ = w.Write([]byte(`{"jsonrpc":"2.0","id":` + string(env.ID) + `,"result":{"protocolVersion":"2025-03-26","capabilities":{"tools":{"listChanged":true}},"instructions":"legacy9"}}`))
		case "tools/list":
			_, _ = w.Write([]byte(`{"jsonrpc":"2.0","id":` + string(env.ID) + `,"result":{"tools":[{"name":"rules"},{"name":"adjudicate"},{"name":"verify"}]}}`))
		case "tools/call":
			act, _ := env.Params.Arguments["action"].(string)
			mu.Lock()
			judgeCalls = append(judgeCalls, env.Params.Name+":"+act)
			mu.Unlock()
			_, _ = w.Write([]byte(`{"jsonrpc":"2.0","id":` + string(env.ID) + `,"result":{"content":[{"type":"text","text":"judge-ok:` + env.Params.Name + `"}]}}`))
		}
	}))
	defer judgeSrv.Close()

	compSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		var env struct {
			ID     json.RawMessage `json:"id"`
			Method string          `json:"method"`
			Params struct {
				Name      string         `json:"name"`
				Arguments map[string]any `json:"arguments"`
			} `json:"params"`
		}
		_ = json.Unmarshal(body, &env)
		w.Header().Set("Content-Type", "application/json")
		switch env.Method {
		case "tools/list":
			_, _ = w.Write([]byte(`{"jsonrpc":"2.0","id":` + string(env.ID) + `,"result":{"tools":[{"name":"remember"},{"name":"recall"},{"name":"groundedAnswer"},{"name":"spaces"},{"name":"hygiene"},{"name":"handoff"}]}}`))
		case "tools/call":
			act, _ := env.Params.Arguments["action"].(string)
			mu.Lock()
			compCalls = append(compCalls, env.Params.Name+":"+act)
			mu.Unlock()
			_, _ = w.Write([]byte(`{"jsonrpc":"2.0","id":` + string(env.ID) + `,"result":{"content":[{"type":"text","text":"comp-ok:` + env.Params.Name + `"}]}}`))
		}
	}))
	defer compSrv.Close()

	inLines := strings.Join([]string{
		`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-03-26","clientInfo":{"name":"antigravity","version":"1.0"}}}`,
		`{"jsonrpc":"2.0","id":2,"method":"tools/list","params":{}}`,
		`{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"nektar","arguments":{"do":"remember","text":"Fixed auth timeout","space":"project/nektar","zone":"context"}}}`,
		`{"jsonrpc":"2.0","id":4,"method":"tools/call","params":{"name":"nektar","arguments":{"do":"recall","text":"auth timeout","space":"project/nektar"}}}`,
		`{"jsonrpc":"2.0","id":5,"method":"tools/call","params":{"name":"nektar","arguments":{"do":"spaces","text":"branches","space":"project/nektar"}}}`,
		`{"jsonrpc":"2.0","id":6,"method":"tools/call","params":{"name":"nektar","arguments":{"do":"hygiene","text":"undo","space":"project/nektar"}}}`,
		`{"jsonrpc":"2.0","id":7,"method":"tools/call","params":{"name":"nektar","arguments":{"do":"handoff","text":"share","space":"project/nektar","options":{"recipientPubHex":"02abc"}}}}`,
		`{"jsonrpc":"2.0","id":8,"method":"tools/call","params":{"name":"nektar","arguments":{"do":"verify","space":"project/nektar","options":{"claims":[{"text":"Fixed auth timeout","citations":[{"space":"project/nektar","seq":1}]}]}}}}`,
		`{"jsonrpc":"2.0","id":9,"method":"tools/call","params":{"name":"nektar","arguments":{"do":"rules","text":"forbid_shell() :- input_tool(\"rm\").","space":"project/nektar","zone":"public"}}}`,
		`{"jsonrpc":"2.0","id":10,"method":"tools/call","params":{"name":"nektar","arguments":{"do":"check","text":"allow_tool(\"git\")","space":"project/nektar"}}}`,
		`{"jsonrpc":"2.0","id":11,"method":"tools/call","params":{"name":"nektar","arguments":{"do":"verify","text":"nektarr1.abc123"}}}`,
		`{"jsonrpc":"2.0","id":12,"method":"tools/call","params":{"name":"remember","arguments":{"text":"legacy direct call must fail"}}}`,
	}, "\n") + "\n"

	var out bytes.Buffer
	err := RunStdioBridgeWithOptions(context.Background(), StdioBridgeOptions{
		DaemonURL:            judgeSrv.URL,
		CompanionMemoryURL:   compSrv.URL,
		CompanionMemoryToken: "tok",
		SingleToolMode:       true,
	}, strings.NewReader(inLines), &out)
	if err != nil {
		t.Fatalf("RunStdioBridgeWithOptions: %v", err)
	}

	frames := strings.Split(strings.TrimSpace(out.String()), "\n")
	if len(frames) != 12 {
		t.Fatalf("expected 12 JSON-RPC response frames, got %d:\n%s", len(frames), out.String())
	}
	if !strings.Contains(frames[0], "8 MECE") {
		t.Fatalf("expected SingleToolMode MECE initialize instructions, got: %s", frames[0])
	}
	var listResp struct {
		Result struct {
			Tools []struct {
				Name string `json:"name"`
			} `json:"tools"`
		} `json:"result"`
	}
	if err := json.Unmarshal([]byte(frames[1]), &listResp); err != nil {
		t.Fatalf("unmarshal tools/list: %v", err)
	}
	if len(listResp.Result.Tools) != 1 || listResp.Result.Tools[0].Name != "nektar" {
		t.Fatalf("expected 1 single `nektar` tool in SingleToolMode, got %+v", listResp.Result.Tools)
	}
	// Legacy direct tool name ("remember") MUST be rejected with JSON-RPC -32602 in SingleToolMode.
	foundErr12 := false
	for _, fr := range frames {
		var rpc struct {
			ID    int `json:"id"`
			Error *struct {
				Code int `json:"code"`
			} `json:"error"`
		}
		if json.Unmarshal([]byte(fr), &rpc) == nil && rpc.ID == 12 && rpc.Error != nil && rpc.Error.Code == -32602 {
			foundErr12 = true
			break
		}
	}
	if !foundErr12 {
		t.Fatalf("expected legacy direct tool call (id=12) to be rejected with -32602, got:\n%s", out.String())
	}
	slices.Sort(compCalls)
	wantComp := strings.Join([]string{"groundedAnswer:", "handoff:share", "hygiene:undo", "recall:", "remember:", "spaces:branches"}, ",")
	if got := strings.Join(compCalls, ","); got != wantComp {
		t.Fatalf("companion calls = %q, want %q", got, wantComp)
	}
	var lbOrder []string
	for _, c := range judgeCalls {
		if c != "verify:token" {
			lbOrder = append(lbOrder, c)
		}
	}
	if gotLB := strings.Join(lbOrder, ","); gotLB != "rules:add_rules,adjudicate:" {
		t.Fatalf("lb:project/nektar causal order = %q, want rules:add_rules,adjudicate:", gotLB)
	}
	slices.Sort(judgeCalls)
	if gotAll := strings.Join(judgeCalls, ","); gotAll != "adjudicate:,rules:add_rules,verify:token" {
		t.Fatalf("judge calls multiset = %q", gotAll)
	}
}
