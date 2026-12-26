package server

import (
	"context"
	"encoding/json"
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
