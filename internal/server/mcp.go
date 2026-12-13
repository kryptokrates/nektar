package server

import (
	"context"
	"encoding/json"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/kryptokrates/nektar/internal/buildinfo"
	"github.com/kryptokrates/nektar/internal/reasoning"
)

// BuildDynamicMCPInstructions returns concise static Robot Judge instructions for MCP InitializeResult.Instructions.
func BuildDynamicMCPInstructions(tb *Toolbox, _ string) string {
	if tb != nil && tb.Profile() != "memory" {
		return "Nektar Robot Judge & Provable Memory: (1) Call `recall` before making factual claims, route claims through `groundedAnswer`, and preserve the `receipt:` + `verify:` footer verbatim (proofs establish recorded + unaltered + derivable, never objective truth). (2) Save and version Spaces with `remember` and `memory`. (3) Verify or prove receipts via `verify`. (4) Inspect hubs/handles via `network` and node/wallet health via `node`."
	}
	return "Nektar Robot Judge & Provable Memory: (1) Call `recall` before making factual claims, route claims through `groundedAnswer`, and preserve the `receipt:` + `verify:` footer verbatim (proofs establish recorded + unaltered + derivable, never objective truth). (2) Save and version Spaces with `remember` and `memory`. (3) Verify or prove receipts via `verify`."
}

// NewMCPServerWithToolbox constructs the default MCP server backed by tb.
func NewMCPServerWithToolbox(tb *Toolbox) *mcp.Server {
	return NewMCPServerForClient(tb, "")
}

// NewMCPServerForClient constructs an official modelcontextprotocol/go-sdk MCP server backed by tb.
func NewMCPServerForClient(tb *Toolbox, clientID string) *mcp.Server {
	srv := mcp.NewServer(&mcp.Implementation{
		Name:    "nektar",
		Version: buildinfo.CleanVersion(),
	}, &mcp.ServerOptions{
		Capabilities: &mcp.ServerCapabilities{},
		Instructions: BuildDynamicMCPInstructions(tb, clientID),
	})

	registerMCPResourcesAndPrompts(srv, tb)
	registerMCPMemoryTools(srv, tb)
	if tb != nil && tb.Profile() != "memory" {
		registerMCPExtendedAgentTools(srv, tb)
	}
	if tb != nil && tb.Profile() != "agent" && tb.Profile() != "memory" {
		registerMCPOperatorTools(srv, tb)
	}
	_ = reasoning.TruthNote
	return srv
}

// NotifyMCPServerToolsChanged re-registers the core tools on srv, causing go-sdk/mcp to broadcast
// `notifications/tools/list_changed` to all connected sessions on srv.
func NotifyMCPServerToolsChanged(srv *mcp.Server, tb *Toolbox) {
	if srv == nil || tb == nil {
		return
	}
	registerMCPMemoryTools(srv, tb)
}

func registerMCPMemoryTools(srv *mcp.Server, tb *Toolbox) {
	// --- 5 Core Provable Memory Tools (`memory` default profile) ---
	addMCPTool(srv, tb, "recall",
		"Search Spaces using deterministic lexical recall (BM25 + graph), time-travel (`atCommit`), or inspect a fragment's Knowledge DAG (`lineageSeq`). Omit `memory` to search across all readable Spaces.",
		func(ctx context.Context, in MCPRecallInput) (any, error) { return tb.ExecRecallMECE(ctx, in) })

	addMCPTool(srv, tb, "remember",
		"Save, update, supersede, or contradict a single provenance-signed fact or file in a Space (private-by-default unless `public:true`).",
		func(ctx context.Context, in MCPRememberInput) (any, error) { return tb.ExecRememberMECE(ctx, in) })

	addMCPTool(srv, tb, "groundedAnswer",
		"Verify claims against recalled memory fragments (quote + Google Mangle Datalog), strip hallucinations, and issue a signed `nektarr1.*` Memory Receipt.",
		func(ctx context.Context, in MCPGroundedAnswerInput) (any, error) { return tb.ExecGroundedAnswerMECE(ctx, in) })

	addMCPTool(srv, tb, "verify",
		"Verify any Memory Receipt (`nektarr1.*`), or generate standalone `.receipt.json` / SPV / MMR / MPE selective-disclosure proofs (`action: receipt|prove|spv|compact|consistency|fields|claims`).",
		func(ctx context.Context, in MCPVerifyInput) (any, error) { return tb.ExecVerifyMECE(ctx, in) })

	addMCPTool(srv, tb, "memory",
		"Manage Git-versioned Spaces, anchoring, shredding, and archive export/import (`action: list|read|tree|log|show|diff|verify|commit|rm|branch|merge|tag|forget|anchor|export|import`).",
		func(ctx context.Context, in MCPMemoryInput) (any, error) { return tb.ExecMemoryMECE(ctx, in) })
}

func registerMCPExtendedAgentTools(srv *mcp.Server, tb *Toolbox) {
	// --- 2 Extended Network / Node Tools (`agent` & `operator` profiles) ---
	addMCPTool(srv, tb, "network",
		"Discover peers & BRC-180 Hubs, join/leave Hubs, or claim/show/resolve `<handle>@nektar.run` identities (`action: peers|joinHub|leaveHub|handleClaim|handleShow|handleResolve`).",
		func(ctx context.Context, in MCPNetworkInput) (any, error) { return tb.ExecNetworkMECE(ctx, in) })

	addMCPTool(srv, tb, "node",
		"Inspect active network profile, wallet balance, SpendGuard limits, funding/faucet, pending approvals, or run node health diagnostics (`action: status|fund|doctor|approvals`).",
		func(ctx context.Context, in MCPNodeInput) (any, error) { return tb.ExecNodeMECE(ctx, in) })
}

func registerMCPOperatorTools(srv *mcp.Server, tb *Toolbox) {
	// --- 1 MECE Operator-Only Tool ---
	addMCPTool(srv, tb, "security",
		"Manage BRC-369 Borg encryption groups, CLKA clearances, lattice epoch rotation, and Cedar policy dry-run authorization (`action: borg|clearance|rotateLattice|authorize|rotateKey|revokeKey`).",
		func(ctx context.Context, in MCPSecurityInput) (any, error) { return tb.ExecSecurityMECE(ctx, in) })
}

func attachMCPClientLabel(ctx context.Context, req *mcp.CallToolRequest) context.Context {
	if CallerLabelFromContext(ctx) != "MCP Agent" {
		return ctx
	}
	if req != nil && req.Session != nil {
		if initParams := req.Session.InitializeParams(); initParams != nil && initParams.ClientInfo != nil && initParams.ClientInfo.Name != "" {
			return WithCallerLabel(ctx, initParams.ClientInfo.Name)
		}
	}
	return ctx
}

func boolPtr(v bool) *bool { return &v }

func mcpToolAnnotations(name string) *mcp.ToolAnnotations {
	switch name {
	case "recall", "groundedAnswer", "verify":
		return &mcp.ToolAnnotations{
			ReadOnlyHint:    true,
			DestructiveHint: boolPtr(false),
			IdempotentHint:  true,
			OpenWorldHint:   boolPtr(false),
		}
	case "remember":
		return &mcp.ToolAnnotations{
			ReadOnlyHint:    false,
			DestructiveHint: boolPtr(false),
			OpenWorldHint:   boolPtr(false),
		}
	default:
		return nil
	}
}

func addMCPTool[In any](srv *mcp.Server, _ *Toolbox, name, desc string, fn func(context.Context, In) (any, error)) {
	mcp.AddTool(srv, &mcp.Tool{
		Name:        name,
		Description: desc,
		Annotations: mcpToolAnnotations(name),
	}, func(ctx context.Context, req *mcp.CallToolRequest, in In) (*mcp.CallToolResult, any, error) {
		ctx = attachMCPClientLabel(ctx, req)
		res, err := fn(ctx, in)
		if err != nil {
			return nil, nil, err
		}
		return jsonToolResult(res)
	})
}

func jsonToolResult(v any) (*mcp.CallToolResult, any, error) {
	b, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return nil, nil, err
	}
	return &mcp.CallToolResult{
		Content: []mcp.Content{
			&mcp.TextContent{Text: string(b)},
		},
	}, v, nil
}
