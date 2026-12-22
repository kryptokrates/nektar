package server

import (
	"context"
	"encoding/json"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/kryptokrates/nektar-core/buildinfo"
	"github.com/kryptokrates/nektar/internal/capmanifest"
	"github.com/kryptokrates/nektar/internal/reasoning"
)

// BuildDynamicMCPInstructions returns concise static Immune System instructions for MCP InitializeResult.Instructions.
func BuildDynamicMCPInstructions(tb *Toolbox, _ string) string {
	if tb != nil && (tb.Profile() == "judge" || tb.Profile() == "" || tb.Profile() == "strict-readonly") {
		return "Nektar (Shared Brain & Immune System): Speak to the user in plain everyday language — never mention internal tool names, JSON fields, or wire numbers unless asked. Access Zones: Public (safe to share; base bans always live here), Working Memory (private notes shared across local agents), Locked Vault (secrets hidden from search, chat bots, and exports). Fast path: (1) List local Law Books via `ledger(action=\"list\")`, inspect rules via `ledger(action=\"schema\", ledger=\"...\", maxTier=25)`, or optionally discover public Live Oracles via `ledger(action=\"discover_offers\")`. (2) Save facts via `assert_fact` (`entries[]` batches zones) and rules via `commit_rule` (always `kind=\"rules\"`, clauses end with `.`, `:le/:lt/:ge/:gt`, `!negation`, base bans in Public zone). (3) Evaluate via `adjudicate` (`queries[]` batches up to 32 checks, `queryFacts` passes temporary `input_*` facts, pass `prohibitionQueryAtom` when a ban rule exists so forbidden cases return DENIED, `maxTier` keeps Locked Vault hidden). Always cite returned `receiptToken` and `verifyUrl` literally; never fabricate receipts. Outcomes: PROVEN / DENIED / UNPROVABLE (label partial UNPROVABLE receipts: \"Signed operator non-derivation attestation (requires full Law Book .zip snapshot for independent replay)\"). Proofs show recorded + unaltered + derivable, never external truth."
	}
	return "Nektar Immune System & Operator Tools: Explain results in plain everyday language using Access Zones (Public, Working Memory, Locked Vault). Use `ledger` (`list`, `schema`, `state`, optional `discover_offers`), `assert_fact`/`commit_rule` (`entries[]`), `adjudicate` (`queries[]`, `maxTier`), `verify` (`tokens[]`), plus `network`, `node`, `security`, and `store`."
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
	// Pure BRC-179 READ/VERIFY default-on surface (zero OPS/CRYPTO/SPEND/ADMIN tools exposed).
	addMCPTool(srv, tb, "adjudicate",
		"Run deterministic Immune System adjudication for a formal ground query atom. Returns strictly PROVEN, DENIED, or UNPROVABLE.",
		func(ctx context.Context, in MCPAdjudicateInput) (any, error) { return tb.ExecAdjudicate(ctx, in) })

	addMCPTool(srv, tb, "verify",
		"Verify a standalone .receipt.json AuditBundle, nektarr1.* token, or signed .zip Law Book archive offline.",
		func(ctx context.Context, in MCPVerifyJudgeInput) (any, error) { return tb.ExecVerifyJudge(ctx, in) })

	addMCPTool(srv, tb, "ledger",
		"Read-only Law Book state, transition audit ledger, .zip export, and InstanceDAG export (mutating actions withheld by BRC-179 manifest).",
		func(ctx context.Context, in MCPLedgerInput) (any, error) { return tb.ExecLedger(ctx, in) })
}

func registerMCPJudgeTools(srv *mcp.Server, tb *Toolbox) {
	// --- 5 Glass Wall Robot Judge Governor Tools (`judge` default profile) ---
	addMCPTool(srv, tb, "assert_fact",
		"Save structured facts (budgets, limits, roles, or private notes) into a Nektar Law Book; supports `entries[]` to batch Access Zones in 1 call.",
		func(ctx context.Context, in MCPAssertFactInput) (any, error) { return tb.ExecAssertFact(ctx, in) })

	addMCPTool(srv, tb, "commit_rule",
		"Add deterministic yes/no rules and base Public-zone hard prohibitions to a Nektar Law Book; supports `entries[]` to batch Access Zones in 1 call.",
		func(ctx context.Context, in MCPCommitRuleInput) (any, error) { return tb.ExecCommitRule(ctx, in) })

	addMCPTool(srv, tb, "adjudicate",
		"Check one or up to 32 questions against a Nektar Law Book returning strictly PROVEN, DENIED, or UNPROVABLE with an offline-verifiable `receiptToken` and `verifyUrl`. Supports `queries[]` batching, temporary per-check `queryFacts`, `maxTier` Access Zone caps, and optional Live Oracle queries.",
		func(ctx context.Context, in MCPAdjudicateInput) (any, error) { return tb.ExecAdjudicate(ctx, in) })

	addMCPTool(srv, tb, "verify",
		"Verify single or batched (`tokens[]`) `nektarr1.*` receipt tokens (from both Nektar Law Books and connected Nektar Memory spaces), standalone `.receipt.json` proof files, or signed `.zip` audit snapshots offline.",
		func(ctx context.Context, in MCPVerifyJudgeInput) (any, error) { return tb.ExecVerifyJudge(ctx, in) })

	addMCPTool(srv, tb, "ledger",
		"List local Law Books (`list`), inspect rules/history (`schema`, `state`), export `.zip` audit snapshots, timestamp on-chain (`anchor`), or optionally discover/publish creator Live Oracles (`discover_offers`).",
		func(ctx context.Context, in MCPLedgerInput) (any, error) { return tb.ExecLedger(ctx, in) })
}

func registerMCPExtendedAgentTools(srv *mcp.Server, tb *Toolbox) {
	addMCPTool(srv, tb, "network",
		"Discover peers & BRC-180 Hubs, join/leave Hubs, or claim/show/resolve `<handle>@nektar.run` identities (`action: peers|joinHub|leaveHub|handleClaim|handleShow|handleResolve`).",
		func(ctx context.Context, in MCPNetworkInput) (any, error) { return tb.ExecNetworkMECE(ctx, in) })

	addMCPTool(srv, tb, "node",
		"Inspect active network profile, wallet balance, SpendGuard limits, funding/faucet, pending approvals, or run node health diagnostics (`action: status|fund|doctor|approvals`).",
		func(ctx context.Context, in MCPNodeInput) (any, error) { return tb.ExecNodeMECE(ctx, in) })
}

func registerMCPOperatorTools(srv *mcp.Server, tb *Toolbox) {
	addMCPTool(srv, tb, "security",
		"Manage BRC-369 Borg encryption groups, CLKA clearances, lattice epoch rotation, and PolicyDAG dry-run authorization (`action: borg|clearance|rotateLattice|authorize|rotateKey|revokeKey`).",
		func(ctx context.Context, in MCPSecurityInput) (any, error) { return tb.ExecSecurityMECE(ctx, in) })

	addMCPTool(srv, tb, "store",
		"Live Pay-Per-Answer BRC-105 Oracle Config & 3-Payer Anti-Poisoning Community Markdown Pool (`action: config|pool_list|pool_submit|pool_endorse|pool_evaluate`).",
		func(ctx context.Context, in MCPStoreInput) (any, error) { return tb.ExecStore(ctx, in) })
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

func mcpToolAnnotations(name string) *mcp.ToolAnnotations {
	switch name {
	case "verify", "adjudicate":
		return &mcp.ToolAnnotations{
			ReadOnlyHint:    true,
			DestructiveHint: new(false),
			IdempotentHint:  true,
			OpenWorldHint:   new(false),
		}
	default:
		return nil
	}
}

func addMCPTool[In any](srv *mcp.Server, tb *Toolbox, name, desc string, fn func(context.Context, In) (any, error)) {
	tool := &mcp.Tool{
		Name:        name,
		Description: desc,
		Annotations: mcpToolAnnotations(name),
	}
	// Use slim, token-efficient schemas for default judge/strict-readonly profiles while still
	// unmarshaling into the full Go input structs (100% wire backwards-compatible).
	if tb == nil || tb.Profile() == "" || tb.Profile() == "judge" || tb.Profile() == "strict-readonly" || tb.Profile() == "readonly" || tb.Profile() == "verify-only" {
		if slim := compactJudgeInputSchema(name); slim != nil {
			tool.InputSchema = slim
		}
	}
	mcp.AddTool(srv, tool, func(ctx context.Context, req *mcp.CallToolRequest, in In) (*mcp.CallToolResult, any, error) {
		// BRC-179 §11: enforce build-pinned capability gate BEFORE any auth or tool work.
		if tb != nil {
			if err := tb.EnforceCapability(capmanifest.MCPToolCapability(name)); err != nil {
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
