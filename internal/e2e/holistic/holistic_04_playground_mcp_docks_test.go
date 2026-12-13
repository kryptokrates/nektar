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

	// 1. Extended "agent" profile (7 tools: memory + network + node).
	agentNode := spawnHolisticNode(t, ctx, nodeOpts{
		name:          "holistic-04-agent",
		apiToken:      "pg-agent-tok",
		operatorToken: "pg-op-tok",
		toolProfile:   "agent",
		seedWelcome:   true,
	})

	// 2. Default "memory" profile (5 core tools).
	memOnlyNode := spawnHolisticNode(t, ctx, nodeOpts{
		name:          "holistic-04-memonly",
		operatorToken: "memonly-op-tok",
		toolProfile:   "memory",
	})

	// 3. "operator" profile (8 tools including security).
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

	checkMCPProfile(agentNode, 7, "network")
	checkMCPProfile(memOnlyNode, 5, "memory")
	checkMCPProfile(opNode, 8, "security")

	// --- MCP tools/call (remember -> groundedAnswer) + Resources & Prompts ---
	st, callRes, raw := agentNode.mcpCall(t, ctx, agentNode.opHeaders(), 3, "tools/call", map[string]any{
		"name": "remember",
		"arguments": map[string]any{
			"memory": "playground-lab",
			"text":   "Production Postgres runs version 16.4 on port 5432 with WAL archiving enabled.",
			"public": true,
		},
	})
	require.Equal(t, http.StatusOK, st, string(raw))
	require.Nil(t, callRes["error"], "MCP remember failed: %s", string(raw))

	// Anchor so grounded answer has a settled proof.
	st, raw = agentNode.doJSON(t, ctx, http.MethodPost, "/v1/tools/anchor", map[string]any{"shard": "playground-lab"}, nil, agentNode.opHeaders())
	require.Equal(t, http.StatusOK, st, string(raw))

	st, gaCallRes, raw := agentNode.mcpCall(t, ctx, agentNode.opHeaders(), 4, "tools/call", map[string]any{
		"name": "groundedAnswer",
		"arguments": map[string]any{
			"claims": []map[string]any{{
				"text": "Production Postgres runs version 16.4 on port 5432 with WAL archiving enabled.",
				"cites": []map[string]any{{
					"shard": "playground-lab",
					"seq":   1,
				}},
				"quotes": []map[string]any{{
					"shard": "playground-lab",
					"seq":   1,
					"quote": "Production Postgres runs version 16.4 on port 5432",
				}},
			}},
		},
	})
	require.Equal(t, http.StatusOK, st, string(raw))
	require.Nil(t, gaCallRes["error"], "MCP groundedAnswer failed: %s", string(raw))
	require.Contains(t, string(raw), "nektarr1.")

	// Static MCP Resources.
	st, resList, raw := agentNode.mcpCall(t, ctx, agentNode.opHeaders(), 5, "resources/list", map[string]any{})
	require.Equal(t, http.StatusOK, st, string(raw))
	require.NotNil(t, resList["result"])

	for _, uri := range []string{"nektar://welcome", "nektar://memories"} {
		st, readRes, rRaw := agentNode.mcpCall(t, ctx, agentNode.opHeaders(), 6, "resources/read", map[string]any{"uri": uri})
		require.Equal(t, http.StatusOK, st, "resources/read %s: %s", uri, string(rRaw))
		require.Nil(t, readRes["error"], "resources/read %s error: %s", uri, string(rRaw))
	}

	// Resource templates (`nektar://memory/{m}/tree`, `/log`).
	for _, tmplURI := range []string{"nektar://memory/playground-lab/tree", "nektar://memory/playground-lab/log"} {
		st, readRes, rRaw := agentNode.mcpCall(t, ctx, agentNode.opHeaders(), 7, "resources/read", map[string]any{"uri": tmplURI})
		require.Equal(t, http.StatusOK, st, "template %s: %s", tmplURI, string(rRaw))
		require.Nil(t, readRes["error"], "template %s error: %s", tmplURI, string(rRaw))
	}

	// MCP Workflow Prompts (`prompts/list` + `prompts/get`).
	st, pList, raw := agentNode.mcpCall(t, ctx, agentNode.opHeaders(), 8, "prompts/list", map[string]any{})
	require.Equal(t, http.StatusOK, st, string(raw))
	require.NotNil(t, pList["result"])
	for _, pName := range []string{"grounded_brief", "fork_and_investigate", "audit_provenance"} {
		st, pGet, pRaw := agentNode.mcpCall(t, ctx, agentNode.opHeaders(), 9, "prompts/get", map[string]any{
			"name":      pName,
			"arguments": map[string]any{"topic": "postgres", "memory": "playground-lab", "receipt": "nektarr1.sample"},
		})
		require.Equal(t, http.StatusOK, st, "prompts/get %s: %s", pName, string(pRaw))
		require.Nil(t, pGet["error"], "prompts/get %s error: %s", pName, string(pRaw))
	}

	// --- Full MECE MCP Coverage (memory, network, node, security) ---
	meceCalls := []struct {
		node *holisticNode
		name string
		args map[string]any
	}{
		{agentNode, "memory", map[string]any{"action": "list"}},
		{agentNode, "memory", map[string]any{"action": "show", "memory": "playground-lab"}},
		{agentNode, "memory", map[string]any{"action": "tree", "memory": "playground-lab"}},
		{agentNode, "memory", map[string]any{"action": "log", "memory": "playground-lab"}},
		{agentNode, "memory", map[string]any{"action": "commit", "memory": "playground-lab", "path": "notes/mcp.md", "text": "Committed via MECE memory tool."}},
		{agentNode, "memory", map[string]any{"action": "read", "memory": "playground-lab", "path": "notes/mcp.md"}},
		{agentNode, "memory", map[string]any{"action": "branch", "memory": "playground-lab", "branch": "mcp-feat"}},
		{agentNode, "memory", map[string]any{"action": "tag", "memory": "playground-lab", "tag": "mcp-v1"}},
		{agentNode, "memory", map[string]any{"action": "verify", "memory": "playground-lab"}},
		{agentNode, "network", map[string]any{"action": "peers"}},
		{agentNode, "network", map[string]any{"action": "handleShow"}},
		{agentNode, "node", map[string]any{"action": "status"}},
		{agentNode, "node", map[string]any{"action": "doctor"}},
		{agentNode, "node", map[string]any{"action": "approvals"}},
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
		URL:       agentNode.ts.URL,
		DataDir:   bridgeDir,
		Network:   "memory",
		PID:       os.Getpid(),
		AuthToken: agentNode.opToken,
	}))
	detected, ok := server.DetectLiveDaemon(bridgeDir)
	require.True(t, ok)
	require.Equal(t, agentNode.ts.URL, detected.URL)

	inBuf := bytes.NewBufferString("{\"jsonrpc\":\"2.0\",\"id\":1,\"method\":\"initialize\",\"params\":{\"protocolVersion\":\"2025-03-26\",\"capabilities\":{},\"clientInfo\":{\"name\":\"inproc-bridge\",\"version\":\"1.0\"}}}\n{\"jsonrpc\":\"2.0\",\"id\":2,\"method\":\"tools/list\",\"params\":{}}\n")
	var outBuf bytes.Buffer
	require.NoError(t, server.RunStdioBridge(ctx, agentNode.ts.URL, agentNode.opToken, inBuf, &outBuf))
	require.Contains(t, outBuf.String(), `"groundedAnswer"`)
	server.RemoveDaemonInfo(bridgeDir)
}
