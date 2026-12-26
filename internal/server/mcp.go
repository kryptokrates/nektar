package server

import (
	"context"
	"encoding/json"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/kryptokrates/nektar-core/buildinfo"
	"github.com/kryptokrates/nektar/internal/reasoning"
)

// BuildDynamicMCPInstructions returns concise unified Memory & Rules instructions for MCP InitializeResult.Instructions.
func BuildDynamicMCPInstructions(tb *Toolbox, _ string) string {
	if tb != nil && (tb.Profile() == "judge" || tb.Profile() == "" || tb.Profile() == "strict-readonly") {
		return "Nektar (Immutable Memory & Policy Graph Rules): Speak to the user in plain everyday language — never mention internal tool names, JSON fields, or wire numbers unless asked. Two orthogonal axes: `space` (where — project namespace holding both Memory Fragments and Policy Graph Rules, e.g. `space=\"finance\"`) and `zone` (Access Level in the Access Lattice: `context` = default private AI context shared across connected local agents, `public` = safe to share & base bans, `vault` or `> [!LOCK]` = isolated secrets hidden from prompts). Memory (6 tools): `remember` saves fixes/decisions/fragments; `recall` searches across Spaces with Contextual Drift checks; `groundedAnswer` verifies cited claims with a proof; `spaces` browses/edits memories across all Spaces or manages Git branches/diffs/tags; `hygiene` checks workspace health (`summary`, `verify_workspace`), `undo`, `confirm`/`refute`, `doors` (`bsecret://` Vault handles), `clients`, `audit`, and paired `sync`; `handoff` creates `boot_packet`, `share`/`adopt` MemoryPacket Delegated Graph Instances, `promote_to_judge`, and scoped Clearance KeyRings. Rules (3 tools): `rules` inspects Policy Graph Rules by `space` (`list`, `schema`, `state`, `transitions`, `export_json`) and authors user facts/rules (`add_facts`, `add_rules` with `entries[]`, clauses end with `.`, `:le/:lt/:ge/:gt`, `!negation`, base bans in `zone=\"public\"`); `adjudicate` evaluates 1..32 `queries[]` for a `space` (pass temporary `input_*` `queryFacts` and `prohibitionQueryAtom`; `maxZone=\"context\"` excludes Vault); `verify` checks `nektarr1.*`/`nektarp1.*` proofs, PR `markdown`, `.receipt.json` Reconstructive Certificates, or `nektar-lawbook/json` snapshots offline. Outcomes: PROVEN / DENIED / UNPROVABLE (label partial UNPROVABLE proofs: \"Signed operator non-derivation attestation (requires full JSON Rules snapshot for independent replay)\"; never omit `TruthNote`). Cite returned `receiptToken` and `verifyUrl` literally; never fabricate proofs. Proofs show recorded + unaltered + derivable, never external truth."
	}
	return "Nektar Immutable Memory, Policy Graph Rules & Operator Tools: Speak in plain everyday language using one-word Access Levels (`context`, `public`, `vault`). Use Memory tools (`remember`, `recall`, `groundedAnswer`, `spaces`, `hygiene`, `handoff`) and Rules tools (`rules`, `adjudicate`, `verify`), plus operator tools (`network`, `node`, `security`, `market`)."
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
		Capabilities: &mcp.ServerCapabilities{
			Tools: &mcp.ToolCapabilities{ListChanged: true},
		},
		Instructions: BuildDynamicMCPInstructions(tb, clientID),
	})

	registerMCPResourcesAndPrompts(srv, tb)
	prof := "judge"
	if tb != nil && tb.Profile() != "" {
		prof = tb.Profile()
	}
	switch prof {
	case "strict-readonly", "readonly", "verify-only":
		registerMCPReadOnlyJudgeTools(srv, tb)
	case "judge":
		registerMCPJudgeTools(srv, tb)
	case "operator", "agent", "memory":
		registerMCPJudgeTools(srv, tb)
		registerMCPExtendedAgentTools(srv, tb)
		registerMCPOperatorTools(srv, tb)
	default:
		// Fail closed: never grant operator tools on an unrecognized tool profile.
		registerMCPReadOnlyJudgeTools(srv, tb)
	}
	_ = reasoning.TruthNote
	return srv
}

func registerMCPReadOnlyJudgeTools(srv *mcp.Server, tb *Toolbox) {
	// Pure read/verify default-on surface (zero mutating/admin/spend tools exposed).
	addMCPTool(srv, tb, "rules",
		"Read-only Rules list, schema, state, transition history, and scoped JSON Rules export per Space (mutating actions withheld under strict-readonly profile).",
		func(ctx context.Context, in MCPRulesInput) (any, error) { return tb.ExecRules(ctx, in) })

	addMCPTool(srv, tb, "adjudicate",
		"Run deterministic Rules adjudication for 1..32 formal ground queries in a Space. Returns strictly PROVEN, DENIED, or UNPROVABLE.",
		func(ctx context.Context, in MCPAdjudicateInput) (any, error) { return tb.ExecAdjudicate(ctx, in) })

	addMCPTool(srv, tb, "verify",
		"Verify nektarr1.* / nektarp1.* tokens, PR proof Markdown, standalone .receipt.json AuditBundles, or signed JSON Rules snapshots offline.",
		func(ctx context.Context, in MCPVerifyJudgeInput) (any, error) { return tb.ExecVerifyJudge(ctx, in) })
}

func registerMCPJudgeTools(srv *mcp.Server, tb *Toolbox) {
	// --- 3 Memory-First Rules Tools (`judge` default profile) ---
	addMCPTool(srv, tb, "rules",
		"List and inspect Rules by `space` (`list`, `schema`, `state`, `transitions`), author deterministic facts and Mangle rules (`add_facts`, `add_rules` across `zone=\"public\"` or `\"context\"`), or export scoped JSON Rules snapshots (`export_json`).",
		func(ctx context.Context, in MCPRulesInput) (any, error) { return tb.ExecRules(ctx, in) })

	addMCPTool(srv, tb, "adjudicate",
		"Check 1..32 questions against a Space's Rules returning strictly PROVEN, DENIED, or UNPROVABLE with an offline-verifiable `receiptToken` and `verifyUrl`. Supports `queries[]` batching, temporary `input_*` `queryFacts`, `prohibitionQueryAtom`, and `maxZone` caps.",
		func(ctx context.Context, in MCPAdjudicateInput) (any, error) { return tb.ExecAdjudicate(ctx, in) })

	addMCPTool(srv, tb, "verify",
		"Verify single or batched (`tokens[]`) `nektarr1.*` / `nektarp1.*` proof tokens (across both Memory Spaces and Rules), PR proof `markdown`, standalone `.receipt.json` bundles, or signed JSON Rules snapshots offline.",
		func(ctx context.Context, in MCPVerifyJudgeInput) (any, error) { return tb.ExecVerifyJudge(ctx, in) })
}

func registerMCPExtendedAgentTools(srv *mcp.Server, tb *Toolbox) {
	addMCPTool(srv, tb, "network",
		"Discover peers & BRC-180 Hubs, join/leave Hubs, or claim/show/resolve `<handle>@nektar.run` identities (`action: peers|joinHub|leaveHub|handleClaim|handleShow|handleResolve`).",
		func(ctx context.Context, in MCPNetworkInput) (any, error) { return tb.ExecNetworkMECE(ctx, in) })

	addMCPTool(srv, tb, "node",
		"Inspect active network profile, BRC-100 wallet balance & internalized sats, LightBSV stack connections (BSV Desktop :3321 jsonwallet, wirewallet, walletgate, walletfund topup/withdraw, unlinkable Space contextkey), UTXOs/baskets/actions/ledger, send/receive/sweep/consolidate/fuel, SpendGuard limits, funding/faucet, pending approvals, or run node health diagnostics (`action: status|wallet|connections|connectWallet|topup|withdraw|contextKey|fund|sync|utxos|baskets|actions|ledger|payments|lowAlert|import|send|sweep|consolidate|fuel|doctor|approvals`).",
		func(ctx context.Context, in MCPNodeInput) (any, error) { return tb.ExecNodeMECE(ctx, in) })
}

func registerMCPOperatorTools(srv *mcp.Server, tb *Toolbox) {
	addMCPTool(srv, tb, "security",
		"Manage BRC-369 Borg encryption groups, CLKA clearances, lattice epoch rotation, and PolicyDAG dry-run authorization (`action: borg|clearance|rotateLattice|authorize|rotateKey|revokeKey`).",
		func(ctx context.Context, in MCPSecurityInput) (any, error) { return tb.ExecSecurityMECE(ctx, in) })

	addMCPTool(srv, tb, "market",
		"1bsv Fragment & Epoch KeyRing Market (`action: overview|publish|retract|discover|buy|bounty|reclaim|history`).",
		func(ctx context.Context, in MCPMarketInput) (any, error) { return tb.ExecMarketMCP(ctx, in) })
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

func mcpToolTitle(name string) string {
	switch name {
	case "rules":
		return "Rules"
	case "adjudicate":
		return "Check Rule Verdict"
	case "verify":
		return "Verify Proof"
	case "network":
		return "Manage Hubs & Handles"
	case "node":
		return "Node Status & Diagnostics"
	case "security":
		return "Keys, Clearances & Policy"
	case "market":
		return "Memory Fragment Market"
	default:
		return name
	}
}

func mcpToolAnnotations(tb *Toolbox, name string) *mcp.ToolAnnotations {
	isROProf := tb != nil && tb.IsStrictReadOnly()
	isOpProf := tb != nil && (tb.Profile() == "operator" || tb.Profile() == "agent" || tb.Profile() == "memory")
	switch name {
	case "verify":
		return &mcp.ToolAnnotations{
			ReadOnlyHint:    true,
			DestructiveHint: new(false),
			IdempotentHint:  true,
			OpenWorldHint:   new(false),
		}
	case "adjudicate":
		return &mcp.ToolAnnotations{
			ReadOnlyHint:    true,
			DestructiveHint: new(false),
			IdempotentHint:  true,
			OpenWorldHint:   new(isOpProf),
		}
	case "rules":
		return &mcp.ToolAnnotations{
			ReadOnlyHint:    isROProf,
			DestructiveHint: new(false),
			IdempotentHint:  isROProf,
			OpenWorldHint:   new(isOpProf),
		}
	case "network", "market":
		return &mcp.ToolAnnotations{
			ReadOnlyHint:    false,
			DestructiveHint: new(false),
			IdempotentHint:  false,
			OpenWorldHint:   new(true),
		}
	case "node", "security":
		return &mcp.ToolAnnotations{
			ReadOnlyHint:    false,
			DestructiveHint: new(true),
			IdempotentHint:  false,
			OpenWorldHint:   new(false),
		}
	default:
		return nil
	}
}

func addMCPTool[In any](srv *mcp.Server, tb *Toolbox, name, desc string, fn func(context.Context, In) (any, error)) {
	tool := &mcp.Tool{
		Name:        name,
		Title:       mcpToolTitle(name),
		Description: desc,
		Annotations: mcpToolAnnotations(tb, name),
	}
	// Use slim, token-efficient schemas for default judge/strict-readonly profiles while still
	// unmarshaling into the full Go input structs (100% wire backwards-compatible).
	if tb == nil || tb.Profile() == "" || tb.Profile() == "judge" || tb.Profile() == "strict-readonly" || tb.Profile() == "readonly" || tb.Profile() == "verify-only" {
		if slim := compactJudgeInputSchema(name); slim != nil {
			tool.InputSchema = slim
		}
	}
	mcp.AddTool(srv, tool, func(ctx context.Context, req *mcp.CallToolRequest, in In) (*mcp.CallToolResult, any, error) {
		if tb != nil {
			if err := tb.EnforceToolAllowed(name); err != nil {
				return nil, nil, err
			}
		}
		ctx = attachMCPClientLabel(ctx, req)
		res, err := fn(ctx, in)
		if err != nil {
			return nil, nil, err
		}
		return jsonToolResult(res)
	})
}

func jsonToolResult(v any) (*mcp.CallToolResult, any, error) {
	// Compact single-copy JSON (no indentation bloat, no duplicate StructuredContent copy on wire).
	b, err := json.Marshal(v)
	if err != nil {
		return nil, nil, err
	}
	return &mcp.CallToolResult{
		Content: []mcp.Content{
			&mcp.TextContent{Text: string(b)},
		},
	}, nil, nil
}
