package server

import (
	"context"
	"encoding/json"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/kryptokrates/nektar/internal/buildinfo"
	"github.com/kryptokrates/nektar/internal/capmanifest"
	"github.com/kryptokrates/nektar/internal/reasoning"
)

// BuildDynamicMCPInstructions returns concise static Glass Wall Robot Judge instructions for MCP InitializeResult.Instructions.
func BuildDynamicMCPInstructions(tb *Toolbox, _ string) string {
	if tb != nil && (tb.Profile() == "judge" || tb.Profile() == "") {
		return "Nektar Robot Judge (Glass Wall): Pure deterministic Datalog Merkle Automaton. (1) Commit strict ground Mangle facts or typed CanonicalAssertions via `assert_fact` (raw prose is rejected). (2) Commit stratified Horn clauses or PolicyDAG rules via `commit_rule`. (3) Call `adjudicate` for deterministic `PROVEN`, `DENIED`, or `UNPROVABLE` verdicts with BSV-anchored proofs (zero guessing; proofs establish recorded + unaltered + derivable, never external truth). (4) Verify `.receipt.json` bundles or signed `.zip` Law Books via `verify`. (5) Manage ledgers, GGM KeyRings, and L1 NektarAutomaton covenants via `ledger`."
	}
	if tb != nil && tb.Profile() != "memory" {
		return "Nektar Robot Judge & Provable Ledger: (1) Use `adjudicate` / `assert_fact` / `commit_rule` / `ledger` / `verify` for formal proofs. (2) Inspect hubs/handles via `network`, node/wallet health via `node`, and formal Law Book trading via `store`."
	}
	return "Nektar Provable Memory & Robot Judge: (1) Call `recall` before making factual claims, route claims through `groundedAnswer`, and preserve the `receipt:` + `verify:` footer verbatim (proofs establish recorded + unaltered + derivable, never objective truth). (2) Save and version ledgers with `remember` and `memory`. (3) Verify or prove receipts via `verify`."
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
	prof := "judge"
	if tb != nil && tb.Profile() != "" {
		prof = tb.Profile()
	}
	switch prof {
	case "strict-readonly", "readonly", "verify-only":
		registerMCPReadOnlyJudgeTools(srv, tb)
	case "judge":
		registerMCPJudgeTools(srv, tb)
	case "memory":
		registerMCPMemoryTools(srv, tb)
	case "agent":
		registerMCPMemoryTools(srv, tb)
		registerMCPExtendedAgentTools(srv, tb)
	default: // "operator" and custom profiles
		registerMCPJudgeTools(srv, tb)
		registerMCPExtendedAgentTools(srv, tb)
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
	if tb.Profile() == "memory" || tb.Profile() == "agent" {
		registerMCPMemoryTools(srv, tb)
		return
	}
	registerMCPJudgeTools(srv, tb)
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

//nolint:dupl // distinct 5-tool Glass Wall Robot Judge profile vs legacy 5-tool memory profile
func registerMCPJudgeTools(srv *mcp.Server, tb *Toolbox) {
	// --- 5 Glass Wall Robot Judge Governor Tools (`judge` default profile) ---
	addMCPTool(srv, tb, "assert_fact",
		"Commit strict ground Mangle Datalog atoms or typed CanonicalAssertions into a Law Book (rejects unstructured prose, enforces predicate_schema/3, L0 monotonicity, and active-ABox consistency).",
		func(ctx context.Context, in MCPAssertFactInput) (any, error) { return tb.ExecAssertFact(ctx, in) })

	addMCPTool(srv, tb, "commit_rule",
		"Commit stratified Mangle Horn clauses (kind=rules) or v2 PolicyDAG rules (kind=policy) with stratification, conflict sweep, and L0 monotonicity enforcement.",
		func(ctx context.Context, in MCPCommitRuleInput) (any, error) { return tb.ExecCommitRule(ctx, in) })

	addMCPTool(srv, tb, "adjudicate",
		"Run pure keyless CLKA/GGM Robot Judge adjudication for a formal ground query atom. Returns strictly PROVEN, DENIED, or UNPROVABLE with DerivationStep, per-tier ABox negation proofs, signed AdjudicationTransition, and safe rendered spans.",
		func(ctx context.Context, in MCPAdjudicateInput) (any, error) { return tb.ExecAdjudicate(ctx, in) })

	addMCPTool(srv, tb, "verify",
		"Verify a standalone .receipt.json AuditBundle, nektarr1.* token, or signed .zip Law Book archive (including independent offline UNPROVABLE query replay).",
		func(ctx context.Context, in MCPVerifyJudgeInput) (any, error) { return tb.ExecVerifyJudge(ctx, in) })

	addMCPTool(srv, tb, "ledger",
		"Inspect Law Book ABoxRoot/RulesRoot state, v2 AdjudicationTransition chain, anchor on BSV, export signed .zip Law Book, issue GGM KeyRings, rotate lattice epochs, or drive decoupled L1 NektarAutomaton covenants.",
		func(ctx context.Context, in MCPLedgerInput) (any, error) { return tb.ExecLedger(ctx, in) })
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
	// --- Operator-Only Tools (security + Formal Law Book & Paid Verdict Store) ---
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

func boolPtr(v bool) *bool { return &v }

func mcpToolAnnotations(name string) *mcp.ToolAnnotations {
	switch name {
	case "recall", "groundedAnswer", "verify", "adjudicate":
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

func addMCPTool[In any](srv *mcp.Server, tb *Toolbox, name, desc string, fn func(context.Context, In) (any, error)) {
	mcp.AddTool(srv, &mcp.Tool{
		Name:        name,
		Description: desc,
		Annotations: mcpToolAnnotations(name),
	}, func(ctx context.Context, req *mcp.CallToolRequest, in In) (*mcp.CallToolResult, any, error) {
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
