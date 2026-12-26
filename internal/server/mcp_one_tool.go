package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/kryptokrates/nektar-core/buildinfo"
	"github.com/kryptokrates/nektar/internal/server/mcpone"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

type UnifiedNektarMCPInput = mcpone.Input

func UnifiedOneToolMCPInstructions() string { return mcpone.Instructions() }
func UnifiedNektarMCPTool() *mcp.Tool       { return mcpone.Tool() }
func TranslateUnifiedToolCallLine(line string) (mcpone.Translation, error) {
	return mcpone.TranslateCallLine(line)
}

func classifyUnifiedNektarFrame(line string) (bool, string, bool) {
	return mcpone.ClassifyFrame(line)
}

func RewriteToolsListToSingleTool(judgeCT string, judgeBody []byte) ([]byte, bool) {
	frame, ok := extractJSONRPCResponsePayload(judgeCT, judgeBody)
	if !ok {
		return nil, false
	}
	return mcpone.RewriteToolsListFrame(frame)
}

func RewriteInitializeForSingleTool(judgeCT string, judgeBody []byte) ([]byte, bool) {
	frame, ok := extractJSONRPCResponsePayload(judgeCT, judgeBody)
	if !ok {
		return nil, false
	}
	return mcpone.RewriteInitializeFrame(frame)
}

// NewSingleToolMCPServerForClient constructs an in-process MCP server exposing the 1-tool `nektar` surface.
func NewSingleToolMCPServerForClient(tb *Toolbox, clientID string) *mcp.Server {
	srv := mcp.NewServer(&mcp.Implementation{
		Name:    "nektar",
		Version: buildinfo.CleanVersion(),
	}, &mcp.ServerOptions{
		Capabilities: &mcp.ServerCapabilities{Tools: &mcp.ToolCapabilities{ListChanged: true}},
		Instructions: mcpone.Instructions(),
	})
	registerMCPResourcesAndPrompts(srv, tb)
	mcp.AddTool(srv, mcpone.Tool(), func(ctx context.Context, req *mcp.CallToolRequest, in mcpone.Input) (*mcp.CallToolResult, any, error) {
		ctx = attachMCPClientLabel(ctx, req)
		rawArgs, _ := json.Marshal(in)
		rawCall, _ := json.Marshal(map[string]any{
			"jsonrpc": "2.0", "id": 1, "method": "tools/call",
			"params": map[string]any{"name": "nektar", "arguments": json.RawMessage(rawArgs)},
		})
		tr, err := mcpone.TranslateCallLine(string(rawCall))
		if err != nil {
			return nil, nil, err
		}
		if tr.TargetBackend == "companion" {
			return nil, nil, errors.New("nektar-memory companion is not running in --direct mode; run 'nektar up' for Memory operations")
		}
		var parsed struct {
			Params struct {
				Arguments json.RawMessage `json:"arguments"`
			} `json:"params"`
		}
		_ = json.Unmarshal([]byte(tr.RewrittenLine), &parsed)
		if tb != nil {
			if err := tb.EnforceToolAllowed(tr.TargetTool); err != nil {
				return nil, nil, err
			}
		}
		var res any
		switch tr.TargetTool {
		case "rules":
			var rIn MCPRulesInput
			if err = json.Unmarshal(parsed.Params.Arguments, &rIn); err == nil {
				res, err = tb.ExecRules(ctx, rIn)
			}
		case "adjudicate":
			var aIn MCPAdjudicateInput
			if err = json.Unmarshal(parsed.Params.Arguments, &aIn); err == nil {
				res, err = tb.ExecAdjudicate(ctx, aIn)
			}
		case "verify":
			var vIn MCPVerifyJudgeInput
			if err = json.Unmarshal(parsed.Params.Arguments, &vIn); err == nil {
				res, err = tb.ExecVerifyJudge(ctx, vIn)
			}
		default:
			err = fmt.Errorf("unsupported direct tool %q", tr.TargetTool)
		}
		if err != nil {
			return nil, nil, err
		}
		return jsonToolResult(res)
	})
	_ = clientID
	return srv
}
