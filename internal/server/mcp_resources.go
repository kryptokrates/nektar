package server

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/kryptokrates/nektar/internal/judge"
	"github.com/kryptokrates/nektar-core/memrepo"
	"github.com/kryptokrates/nektar/internal/policy"
)

func registerMCPResourcesAndPrompts(srv *mcp.Server, tb *Toolbox) {
	registerMCPStaticResources(srv, tb)
	registerMCPMemoryResourceTemplates(srv, tb)
	registerMCPWorkflowPrompts(srv)
}

func registerMCPStaticResources(srv *mcp.Server, tb *Toolbox) {
	srv.AddResource(&mcp.Resource{
		URI:         "nektar://welcome",
		Name:        "Nektar Welcome Memory",
		Description: "Seeded starter memory fragments and usage instructions.",
		MIMEType:    "application/json",
	}, func(ctx context.Context, req *mcp.ReadResourceRequest) (*mcp.ReadResourceResult, error) {
		cc := CallerContextFor(ctx, policy.Principal{})
		items, err := tb.mem.Recall(ctx, judge.RecallInput{Memory: "welcome", Limit: 20, Principal: cc.Principal, DisallowPrivate: !cc.IsOperator, DisallowBorg: cc.DisallowBorg})
		if err != nil {
			return nil, err
		}
		return jsonResourceResult(req.Params.URI, map[string]any{"items": items, "count": len(items)}), nil
	})

	srv.AddResource(&mcp.Resource{
		URI:         "nektar://memories",
		Name:        "Nektar Memories",
		Description: "List of all Git-compatible, BSV UTXO-anchored Memories with branch heads and anchor status.",
		MIMEType:    "application/json",
	}, func(ctx context.Context, req *mcp.ReadResourceRequest) (*mcp.ReadResourceResult, error) {
		cc := CallerContextFor(ctx, policy.Principal{})
		repos, err := tb.mem.ListReposAuthorized(ctx, cc.Principal)
		if err != nil {
			return nil, err
		}
		return jsonResourceResult(req.Params.URI, map[string]any{"memories": repos, "repos": repos, "count": len(repos)}), nil
	})
}

func jsonResourceResult(uri string, payload any) *mcp.ReadResourceResult {
	b, _ := json.Marshal(payload)
	return &mcp.ReadResourceResult{
		Contents: []*mcp.ResourceContents{{
			URI:      uri,
			MIMEType: "application/json",
			Text:     string(b),
		}},
	}
}

func registerMCPMemoryResourceTemplates(srv *mcp.Server, tb *Toolbox) {
	srv.AddResourceTemplate(&mcp.ResourceTemplate{
		URITemplate: "nektar://memory/{memory}/tree",
		Name:        "Memory File Tree",
		Description: "Active file tree snapshot of a Memory (default branch main).",
		MIMEType:    "application/json",
	}, func(ctx context.Context, req *mcp.ReadResourceRequest) (*mcp.ReadResourceResult, error) {
		memName := extractMemoryFromResourceURI(req.Params.URI, "/tree")
		if memName == "" {
			return nil, fmt.Errorf("invalid memory tree URI %q", req.Params.URI)
		}
		cc := CallerContextFor(ctx, policy.Principal{})
		c, tr, _, err := tb.mem.RepoTreeAuthorized(ctx, memName, memrepo.DefaultBranch, "", cc.Principal, cc.DisallowBorg)
		if err != nil {
			return nil, err
		}
		return jsonResourceResult(req.Params.URI, map[string]any{"memory": memName, "repo": memName, "commit": c, "tree": tr}), nil
	})

	srv.AddResourceTemplate(&mcp.ResourceTemplate{
		URITemplate: "nektar://memory/{memory}/log",
		Name:        "Memory Commit Log",
		Description: "Recent signed Git/Metanet commits and BSV UTXO anchors for a Memory.",
		MIMEType:    "application/json",
	}, func(ctx context.Context, req *mcp.ReadResourceRequest) (*mcp.ReadResourceResult, error) {
		memName := extractMemoryFromResourceURI(req.Params.URI, "/log")
		if memName == "" {
			return nil, fmt.Errorf("invalid memory log URI %q", req.Params.URI)
		}
		cc := CallerContextFor(ctx, policy.Principal{})
		commits, err := tb.mem.RepoLogAuthorized(ctx, memName, "", 50, cc.Principal)
		if err != nil {
			return nil, err
		}
		return jsonResourceResult(req.Params.URI, map[string]any{"memory": memName, "repo": memName, "commits": commits}), nil
	})

	srv.AddResourceTemplate(&mcp.ResourceTemplate{
		URITemplate: "nektar://lawbook/{shard}/schema",
		Name:        "Law Book Schema",
		Description: "Compact predicates, required input_* atoms, and visible Mangle rules for a Law Book shard.",
		MIMEType:    "application/json",
	}, func(ctx context.Context, req *mcp.ReadResourceRequest) (*mcp.ReadResourceResult, error) {
		shard := strings.TrimSpace(strings.TrimSuffix(strings.TrimPrefix(req.Params.URI, "nektar://lawbook/"), "/schema"))
		if shard == "" {
			return nil, fmt.Errorf("invalid lawbook schema URI %q", req.Params.URI)
		}
		maxT := 25
		if auth, ok := CallerAuthFromContext(ctx); ok && auth.IsOperator {
			maxT = 100
		}
		sc, err := tb.mem.GetLawBookSchema(ctx, shard, &maxT, nil)
		if err != nil {
			return nil, err
		}
		return jsonResourceResult(req.Params.URI, sc), nil
	})

	srv.AddResourceTemplate(&mcp.ResourceTemplate{
		URITemplate: "nektar://receipt/{token}",
		Name:        "Verified Receipt Provenance",
		Description: "Verify a nektarr1.* receipt token and return its cited source fragments, strict verified-word spans, and SPV status.",
		MIMEType:    "application/json",
	}, func(ctx context.Context, req *mcp.ReadResourceRequest) (*mcp.ReadResourceResult, error) {
		tok := strings.TrimSpace(strings.TrimPrefix(req.Params.URI, "nektar://receipt/"))
		if tok == "" {
			return nil, fmt.Errorf("invalid receipt URI %q", req.Params.URI)
		}
		ver, err := tb.verifyReceiptTokenWithCompanion(ctx, tok)
		if err != nil {
			return nil, err
		}
		return jsonResourceResult(req.Params.URI, ver), nil
	})
}

func registerMCPWorkflowPrompts(srv *mcp.Server) {
	srv.AddPrompt(&mcp.Prompt{
		Name:        "adjudicate_action",
		Description: "Adjudicate a proposed action formally against a Nektar Law Book and report strictly PROVEN, DENIED, or UNPROVABLE with its verifiable receipt.",
		Arguments: []*mcp.PromptArgument{
			{Name: "queryAtom", Description: "Ground Mangle query atom to prove or refute (e.g. can_spend(\"agent-1\", \"eur\", 4500))", Required: true},
			{Name: "ledger", Description: "Optional Law Book name (default: default)", Required: false},
		},
	}, func(_ context.Context, req *mcp.GetPromptRequest) (*mcp.GetPromptResult, error) {
		q := req.Params.Arguments["queryAtom"]
		ledger := firstNonEmpty(req.Params.Arguments["ledger"], req.Params.Arguments["shard"], "default")
		return &mcp.GetPromptResult{
			Description: "Formally adjudicate a ground Mangle query atom across the Glass Wall",
			Messages: []*mcp.PromptMessage{{
				Role: mcp.Role("user"),
				Content: &mcp.TextContent{
					Text: fmt.Sprintf("1. Call adjudicate with {ledger:%q, queryAtom:%q}.\n2. Report the exact deterministic verdict (PROVEN, DENIED, or UNPROVABLE).\n3. Emit receipt: <receiptToken> ONLY when returned by adjudicate; if UNPROVABLE, maintain epistemic silence and never guess.", ledger, q),
				},
			}},
		}, nil
	})

	srv.AddPrompt(&mcp.Prompt{
		Name:        "author_lawbook",
		Description: "Author typed ground facts and stratified Mangle rules into a Nektar Law Book with L0 prohibition safety.",
		Arguments: []*mcp.PromptArgument{
			{Name: "ledger", Description: "Target Law Book name", Required: true},
			{Name: "goal", Description: "Safety or governance policy to encode", Required: true},
		},
	}, func(_ context.Context, req *mcp.GetPromptRequest) (*mcp.GetPromptResult, error) {
		ledger := firstNonEmpty(req.Params.Arguments["ledger"], req.Params.Arguments["shard"], "default")
		goal := req.Params.Arguments["goal"]
		return &mcp.GetPromptResult{
			Description: "Author typed facts, L0 prohibitions, and stratified Horn clauses",
			Messages: []*mcp.PromptMessage{{
				Role: mcp.Role("user"),
				Content: &mcp.TextContent{
					Text: fmt.Sprintf("In Law Book %q for goal %q:\n1. Call ledger {action:\"schema\", ledger:%q} to inspect existing predicates.\n2. Commit typed ground Mangle atoms via assert_fact {ledger:%q, atoms:[...]} (zero raw prose or floats).\n3. Commit L0 prohibitions (tier:0) and stratified Horn clauses via commit_rule {ledger:%q, rules:[...]}, then test positive and negative cases with adjudicate.", ledger, goal, ledger, ledger, ledger),
				},
			}},
		}, nil
	})

	srv.AddPrompt(&mcp.Prompt{
		Name:        "verify_receipt",
		Description: "Verify a standalone .receipt.json AuditBundle, nektarr1.* / nektarp1.* token, or signed .zip Law Book offline.",
		Arguments: []*mcp.PromptArgument{
			{Name: "token", Description: "nektarr1.* or nektarp1.* receipt token (or path via lawBookZipPath)", Required: true},
		},
	}, func(_ context.Context, req *mcp.GetPromptRequest) (*mcp.GetPromptResult, error) {
		tok := req.Params.Arguments["token"]
		return &mcp.GetPromptResult{
			Description: "Independently verify cryptographic selective-disclosure and SPV provenance",
			Messages: []*mcp.PromptMessage{{
				Role: mcp.Role("user"),
				Content: &mcp.TextContent{
					Text: fmt.Sprintf("1. Call verify {token:%q} to verify signatures, Merkle paths, and derivation integrity.\n2. Summarize the verified verdict, anchor finality, and TruthNote honestly (recorded + unaltered + derivable from the locked Law Book).", tok),
				},
			}},
		}, nil
	})
}

func extractMemoryFromResourceURI(uri, suffix string) string {
	for _, prefix := range []string{"nektar://memory/", "nektar://repo/"} {
		if strings.HasPrefix(uri, prefix) && strings.HasSuffix(uri, suffix) {
			return strings.TrimSpace(strings.TrimSuffix(strings.TrimPrefix(uri, prefix), suffix))
		}
	}
	return ""
}
