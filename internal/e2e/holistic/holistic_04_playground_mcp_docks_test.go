package holistic_test

import (
	"bytes"
	"context"
	"net/http"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/kryptokrates/nektar/internal/server"
)

func TestHolistic04_MCPProfilesResourcesPromptsAndBridge(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()
	isolateHomeEnv(t)

	// 1. Strict read-only profile (3 read/verify tools: adjudicate, verify, ledger).
	roNode := spawnHolisticNode(t, ctx, nodeOpts{
		name:          "holistic-04-readonly",
		apiToken:      "pg-ro-tok",
		operatorToken: "pg-op-tok",
		toolProfile:   "strict-readonly",
	})

	// 2. Default "judge" profile (5 core Glass Wall tools).
	memOnlyNode := spawnHolisticNode(t, ctx, nodeOpts{
		name:          "holistic-04-judge",
		operatorToken: "memonly-op-tok",
		toolProfile:   "judge",
	})

	// 3. "operator" profile (9 Robot Judge tools: 5 judge + store + network + node + security).
	opNode := spawnHolisticNode(t, ctx, nodeOpts{
		name:          "holistic-04-operator",
		operatorToken: "op-prof-tok",
		toolProfile:   "operator",
	})

	// --- MCP Profile Matrix ---
	checkMCPProfile := func(n *holisticNode, wantTools int, requireTool string) {
		var health map[string]any
		st, raw := n.doJSON(t, ctx, http.MethodGet, "/v1/health", nil, &health, nil)
		require.Equal(t, http.StatusOK, st, string(raw))

		st, initRes, raw := n.mcpCall(t, ctx, n.opHeaders(), 1, "initialize", map[string]any{
			"protocolVersion": "2025-03-26",
			"capabilities":    map[string]any{},
			"clientInfo":      map[string]any{"name": "holistic-test", "version": "1.0.0"},
		})
		require.Equal(t, http.StatusOK, st, string(raw))
		require.NotNil(t, initRes["result"])

		st, listRes, raw := n.mcpCall(t, ctx, n.opHeaders(), 2, "tools/list", map[string]any{})
		require.Equal(t, http.StatusOK, st, string(raw))
		resultMap, ok := listRes["result"].(map[string]any)
		require.True(t, ok, "tools/list result missing: %s", string(raw))
		tools, ok := resultMap["tools"].([]any)
		require.True(t, ok)
		require.Len(t, tools, wantTools, "profile %s expected %d tools, got %d: %s", n.name, wantTools, len(tools), string(raw))

		foundReq := false
		for _, item := range tools {
			tm, _ := item.(map[string]any)
			name, _ := tm["name"].(string)
			require.False(t, strings.HasPrefix(name, "_app_"), "internal _app_* tool leaked into tools/list: %s", name)
			if name == requireTool {
				foundReq = true
			}
		}
		require.True(t, foundReq, "expected tool %q in profile %s", requireTool, n.name)
	}

	checkMCPProfile(roNode, 3, "verify")
	checkMCPProfile(memOnlyNode, 3, "rules")
	checkMCPProfile(opNode, 7, "security")

	// --- MCP tools/call (rules(add_facts) -> rules(add_rules) -> adjudicate) + Resources & Prompts ---
	st, callRes, raw := opNode.mcpCall(t, ctx, opNode.opHeaders(), 3, "tools/call", map[string]any{
		"name": "rules",
		"arguments": map[string]any{
			"action": "add_facts",
			"ledger": "playground-lab",
			"atoms":  []string{`db_version("postgres", 16)`, `wal_archiving("postgres", "enabled")`},
		},
	})
	require.Equal(t, http.StatusOK, st, string(raw))
	require.Nil(t, callRes["error"], "MCP rules(add_facts) failed: %s", string(raw))

	st, ruleRes, raw := opNode.mcpCall(t, ctx, opNode.opHeaders(), 31, "tools/call", map[string]any{
		"name": "rules",
		"arguments": map[string]any{
			"action": "add_rules",
			"ledger": "playground-lab",
			"rules":  []string{`prod_ready(DB) :- db_version(DB, 16), wal_archiving(DB, "enabled").`},
		},
	})
	require.Equal(t, http.StatusOK, st, string(raw))
	require.Nil(t, ruleRes["error"], "MCP rules(add_rules) failed: %s", string(raw))

	// Anchor so adjudication has a settled BSV proof.
	st, raw = opNode.doJSON(t, ctx, http.MethodPost, "/v1/anchor", map[string]any{"shard": "playground-lab"}, nil, opNode.opHeaders())
	require.Equal(t, http.StatusOK, st, string(raw))

	st, gaCallRes, raw := opNode.mcpCall(t, ctx, opNode.opHeaders(), 4, "tools/call", map[string]any{
		"name": "adjudicate",
		"arguments": map[string]any{
			"ledger":    "playground-lab",
			"queryAtom": `prod_ready("postgres")`,
		},
	})
	require.Equal(t, http.StatusOK, st, string(raw))
	require.Nil(t, gaCallRes["error"], "MCP adjudicate failed: %s", string(raw))
	require.Contains(t, string(raw), "PROVEN")
	require.Contains(t, string(raw), "nektarr1.")

	// Static MCP Resources.
	st, resList, raw := opNode.mcpCall(t, ctx, opNode.opHeaders(), 5, "resources/list", map[string]any{})
	require.Equal(t, http.StatusOK, st, string(raw))
	require.NotNil(t, resList["result"])

	for _, uri := range []string{"nektar://welcome", "nektar://memories", "nektar://spaces", "nektar://hygiene", "nektar://rules"} {
		st, readRes, rRaw := opNode.mcpCall(t, ctx, opNode.opHeaders(), 6, "resources/read", map[string]any{"uri": uri})
		require.Equal(t, http.StatusOK, st, "resources/read %s: %s", uri, string(rRaw))
		require.Nil(t, readRes["error"], "resources/read %s error: %s", uri, string(rRaw))
		require.Less(t, len(rRaw), 4096, "static resource %s exceeded <4 KB budget (%d bytes)", uri, len(rRaw))
	}

	// Resource templates (`nektar://memory/{m}/tree`, `/log`).
	for _, tmplURI := range []string{"nektar://memory/playground-lab/tree", "nektar://memory/playground-lab/log"} {
		st, readRes, rRaw := opNode.mcpCall(t, ctx, opNode.opHeaders(), 7, "resources/read", map[string]any{"uri": tmplURI})
		require.Equal(t, http.StatusOK, st, "template %s: %s", tmplURI, string(rRaw))
		require.Nil(t, readRes["error"], "template %s error: %s", tmplURI, string(rRaw))
	}

	// MCP Workflow Prompts (`prompts/list` + `prompts/get`).
	st, pList, raw := opNode.mcpCall(t, ctx, opNode.opHeaders(), 8, "prompts/list", map[string]any{})
	require.Equal(t, http.StatusOK, st, string(raw))
	require.NotNil(t, pList["result"])
	for _, pName := range []string{"adjudicate_action", "author_lawbook", "verify_receipt", "remember_fix", "check_drift", "prepare_pr_proof", "handoff_session"} {
		st, pGet, pRaw := opNode.mcpCall(t, ctx, opNode.opHeaders(), 9, "prompts/get", map[string]any{
			"name":      pName,
			"arguments": map[string]any{"shard": "playground-lab", "queryAtom": `allow("agent-1")`, "goal": "finance", "receipt": "nektarr1.sample", "summary": "fix retry"},
		})
		require.Equal(t, http.StatusOK, st, "prompts/get %s: %s", pName, string(pRaw))
		require.Nil(t, pGet["error"], "prompts/get %s error: %s", pName, string(pRaw))
	}

	// --- Full MECE MCP Coverage (rules, store, network, node, security) ---
	meceCalls := []struct {
		node *holisticNode
		name string
		args map[string]any
	}{
		{opNode, "rules", map[string]any{"action": "list"}},
		{opNode, "rules", map[string]any{"action": "state", "ledger": "playground-lab"}},
		{opNode, "rules", map[string]any{"action": "transitions", "ledger": "playground-lab"}},
		{opNode, "rules", map[string]any{"action": "schema", "ledger": "playground-lab"}},
		{opNode, "rules", map[string]any{"action": "export_zip", "ledger": "playground-lab"}},
		{opNode, "store", map[string]any{"action": "catalog"}},
		{opNode, "network", map[string]any{"action": "peers"}},
		{opNode, "network", map[string]any{"action": "handleShow"}},
		{opNode, "node", map[string]any{"action": "status"}},
		{opNode, "node", map[string]any{"action": "doctor"}},
		{opNode, "node", map[string]any{"action": "approvals"}},
		{opNode, "security", map[string]any{"action": "borg", "op": "create", "groupId": "grp-mcp", "pubHex": opNode.port.IdentityPubHex()}},
		{opNode, "security", map[string]any{"action": "clearance", "memory": "sec-mem", "maxLevel": 2, "pubHex": opNode.port.IdentityPubHex()}},
	}
	for i, mc := range meceCalls {
		st, res, mRaw := mc.node.mcpCall(t, ctx, mc.node.opHeaders(), 100+i, "tools/call", map[string]any{
			"name":      mc.name,
			"arguments": mc.args,
		})
		require.Equal(t, http.StatusOK, st, "MECE tool %s(%v): %s", mc.name, mc.args["action"], string(mRaw))
		require.Nil(t, res["error"], "MECE tool %s(%v) RPC error: %s", mc.name, mc.args["action"], string(mRaw))
	}

	// --- In-Process Daemon Discovery & Stdio MCP Bridge (`mcp_bridge.go`) ---
	bridgeDir := t.TempDir()
	require.NoError(t, server.WriteDaemonInfo(bridgeDir, server.DaemonInfo{
		URL:       opNode.ts.URL,
		DataDir:   bridgeDir,
		Network:   "memory",
		PID:       os.Getpid(),
		AuthToken: opNode.opToken,
	}))
	detected, ok := server.DetectLiveDaemon(bridgeDir)
	require.True(t, ok)
	require.Equal(t, opNode.ts.URL, detected.URL)

	inBuf := bytes.NewBufferString("{\"jsonrpc\":\"2.0\",\"id\":1,\"method\":\"initialize\",\"params\":{\"protocolVersion\":\"2025-03-26\",\"capabilities\":{},\"clientInfo\":{\"name\":\"inproc-bridge\",\"version\":\"1.0\"}}}\n{\"jsonrpc\":\"2.0\",\"id\":2,\"method\":\"tools/list\",\"params\":{}}\n")
	var outBuf bytes.Buffer
	require.NoError(t, server.RunStdioBridgeWithOptions(ctx, server.StdioBridgeOptions{DaemonURL: opNode.ts.URL, BearerToken: opNode.opToken}, inBuf, &outBuf))
	require.Contains(t, outBuf.String(), `"adjudicate"`)
	server.RemoveDaemonInfo(bridgeDir)
}
