package server

import (
	"context"
	"encoding/json"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/kryptokrates/nektar-core/buildinfo"
	"github.com/kryptokrates/nektar/internal/capmanifest"
	"github.com/kryptokrates/nektar/internal/reasoning"
)

// BuildDynamicMCPInstructions returns concise static Glass Wall Robot Judge instructions for MCP InitializeResult.Instructions.
func BuildDynamicMCPInstructions(tb *Toolbox, _ string) string {
	if tb != nil && (tb.Profile() == "judge" || tb.Profile() == "" || tb.Profile() == "strict-readonly") {
		return "Nektar Robot Judge (Glass Wall): Deterministic Datalog Merkle Automaton. Fast path: (1) Inspect an existing Law Book's predicates, required input_* facts, and visible rules in 1 fast call via `ledger(action=\"schema\", ledger=\"...\", maxTier=25)` (never use `instance_dag` just to read rules). (2) Commit ground facts via `assert_fact` (`entries[]` batches multiple tiers) and stratified Horn clauses via `commit_rule` (`entries[]` batches L0 prohibitions + higher tiers). (3) Call `adjudicate` (`queries[]` batches up to 32 checks in 1 call; `queryFacts` passes ephemeral `input_*/req_*/case_*` facts; `maxTier` excludes higher-tier secrets via GGM KeyRing). Every verdict returns `receiptToken`, `verifyUrl`, `receiptVerifiedLocal`, and `anchorStatus` inline—skip extra `verify` calls unless asked. Proofs establish recorded + unaltered + derivable, never external truth."
	}
	return "Nektar Robot Judge & Operator Governor: (1) Inspect Law Books fast via `ledger(action=\"schema\")`, batch writes via `assert_fact`/`commit_rule` (`entries[]`), batch checks via `adjudicate` (`queries[]`, `maxTier`), and verify via `verify` (`tokens[]`). (2) Manage hubs/handles via `network`, node/wallet via `node`, CLKA/Borg via `security`, and formal Law Book trading via `store`."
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
	default: // "operator" and custom profiles
		registerMCPJudgeTools(srv, tb)
		registerMCPExtendedAgentTools(srv, tb)
		registerMCPOperatorTools(srv, tb)
	}
	_ = reasoning.TruthNote
	return srv
}

func registerMCPReadOnlyJudgeTools(srv *mcp.Server, tb *Toolbox) {
	// Pure BRC-179 READ/VERIFY default-on surface (zero OPS/CRYPTO/SPEND/ADMIN tools exposed).
	addMCPTool(srv, tb, "adjudicate",
		"Run pure keyless CLKA/GGM Robot Judge adjudication for a formal ground query atom. Returns strictly PROVEN, DENIED, or UNPROVABLE.",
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
		"Commit strict ground Mangle Datalog atoms or typed CanonicalAssertions into a Law Book (supports `entries[]` to batch multiple clearance tiers in 1 call; rejects prose).",
		func(ctx context.Context, in MCPAssertFactInput) (any, error) { return tb.ExecAssertFact(ctx, in) })

	addMCPTool(srv, tb, "commit_rule",
		"Commit stratified Mangle Horn clauses (kind=rules) or v2 PolicyDAG rules (kind=policy) with stratification and L0 monotonicity enforcement (supports `entries[]` to batch multiple tiers in 1 call).",
		func(ctx context.Context, in MCPCommitRuleInput) (any, error) { return tb.ExecCommitRule(ctx, in) })

	addMCPTool(srv, tb, "adjudicate",
		"Run pure keyless CLKA/GGM Robot Judge adjudication returning strictly PROVEN, DENIED, or UNPROVABLE with inline `receiptToken`, `verifyUrl`, and `receiptVerifiedLocal`. Supports `queries[]` for 1-call multi-query batching, ephemeral caller `queryFacts` (`input_*/req_*/case_*`), operator-only `maxTier`, and external pay-per-use Hub offers (`hubUrl` + `offerId` + `maxPriceSats` with BRC-105 HTTP 402 payment + offline AuditBundle & RulesRoot verification).",
		func(ctx context.Context, in MCPAdjudicateInput) (any, error) { return tb.ExecAdjudicate(ctx, in) })

	addMCPTool(srv, tb, "verify",
		"Verify a standalone .receipt.json AuditBundle, single or batched (`tokens[]`) nektarr1.* tokens, or signed .zip Law Book archive (including offline UNPROVABLE query replay).",
		func(ctx context.Context, in MCPVerifyJudgeInput) (any, error) { return tb.ExecVerifyJudge(ctx, in) })

	addMCPTool(srv, tb, "ledger",
		"Fast Law Book schema/rules inspection (`schema`, `state`), transition ledger, BSV anchoring (`anchor`), `.zip` export, epoch rotation, atomic `deploy_rulebook`, and Hub pay-per-use offers (`publish_offer`, `discover_offers`, `offer_manifest`, `revoke_offer`).",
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
		"Formal Law Book & Paid Verdict Store: publish signed .zip Law Books under DisclosureSale + BRC-369, create escrow orders, and unlock verified archives (`action: config|catalog|publish|order|complete`).",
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
