package server

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"sort"
	"strings"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/kryptokrates/nektar/internal/judge"
	"github.com/kryptokrates/nektar/internal/policy"
	"github.com/kryptokrates/nektar/internal/reasoning"
)

const maxStaticResourceItems = 16

func registerMCPResourcesAndPrompts(srv *mcp.Server, tb *Toolbox) {
	registerMCPStaticResources(srv, tb)
	registerMCPMemoryResourceTemplates(srv, tb)
	registerBridgedMemoryUIResources(srv, tb)
	registerMCPWorkflowPrompts(srv)
}

func truncateResourceStr(s string, maxLen int) string {
	s = strings.TrimSpace(s)
	if len(s) <= maxLen {
		return s
	}
	return s[:maxLen] + "..."
}

func (tb *Toolbox) companionNetworkAndDataDir() (string, string, bool) {
	if tb == nil {
		return "main", "", true
	}
	tb.mu.RLock()
	pinnedDir := tb.dataDir
	tb.mu.RUnlock()
	if tb.mem == nil || tb.mem.Chain() == nil {
		return "main", pinnedDir, true
	}
	n := strings.ToLower(strings.TrimSpace(tb.mem.Chain().Network()))
	if n == "memory" && strings.TrimSpace(os.Getenv("NEKTAR_MEMORY_URL")) == "" {
		return "", pinnedDir, false
	}
	if n == "" {
		n = "main"
	}
	return n, pinnedDir, true
}

func (tb *Toolbox) companionBaseURLAndToken() (string, string) {
	if strings.TrimSpace(os.Getenv("NEKTAR_MCP_NO_COMPANION")) == "1" {
		return "", ""
	}
	netName, pinnedDir, ok := tb.companionNetworkAndDataDir()
	if !ok {
		return "", ""
	}
	rawURL := strings.TrimSpace(os.Getenv("NEKTAR_MEMORY_URL"))
	if rawURL == "" {
		rawURL = "http://127.0.0.1:18422"
		if netName == "testnet" || netName == "test" {
			rawURL = "http://127.0.0.1:18432"
		}
	}
	tok := readCompanionMemoryTokenWithDataDir(netName, pinnedDir)
	return strings.TrimRight(rawURL, "/"), tok
}

func (tb *Toolbox) fetchCompanionResourceRawText(ctx context.Context, path string) (string, bool) {
	baseURL, tok := tb.companionBaseURLAndToken()
	if baseURL == "" {
		return "", false
	}
	cCtx, cancel := context.WithTimeout(ctx, 1200*time.Millisecond)
	defer cancel()
	req, err := http.NewRequestWithContext(cCtx, http.MethodGet, baseURL+path, nil)
	if err != nil {
		return "", false
	}
	if tok != "" {
		req.Header.Set("Authorization", "Bearer "+tok)
	}
	hc := &http.Client{Timeout: 1200 * time.Millisecond}
	resp, err := hc.Do(req)
	if err != nil {
		return "", false
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return "", false
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, 2<<20))
	if err != nil || len(body) == 0 {
		return "", false
	}
	return string(body), true
}

func (tb *Toolbox) fetchCompanionResourceJSON(ctx context.Context, path string) (map[string]any, bool) {
	baseURL, tok := tb.companionBaseURLAndToken()
	if baseURL == "" {
		return nil, false
	}
	cCtx, cancel := context.WithTimeout(ctx, 800*time.Millisecond)
	defer cancel()
	req, err := http.NewRequestWithContext(cCtx, http.MethodGet, baseURL+path, nil)
	if err != nil {
		return nil, false
	}
	if tok != "" {
		req.Header.Set("Authorization", "Bearer "+tok)
	}
	hc := &http.Client{Timeout: 800 * time.Millisecond}
	resp, err := hc.Do(req)
	if err != nil {
		return nil, false
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, false
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, 128<<10))
	if err != nil {
		return nil, false
	}
	var out map[string]any
	if json.Unmarshal(body, &out) != nil {
		return nil, false
	}
	return out, true
}

func compactRepoListPayload(repos any) map[string]any {
	raw, err := json.Marshal(repos)
	if err != nil {
		return map[string]any{"count": 0, "memories": []any{}}
	}
	var rows []map[string]any
	if json.Unmarshal(raw, &rows) != nil {
		return map[string]any{"count": 0, "memories": []any{}}
	}
	total := len(rows)
	limit := min(total, maxStaticResourceItems)
	slim := make([]map[string]any, 0, limit)
	for i := range limit {
		r := rows[i]
		item := map[string]any{}
		for _, k := range []string{"name", "space", "memory", "repo", "defaultBranch", "branch", "headCommit", "headTree", "fragmentCount", "commitCount", "updatedAt"} {
			if v, ok := r[k]; ok && v != nil && v != "" {
				item[k] = v
			}
		}
		if anchors, ok := r["anchors"].([]any); ok && len(anchors) > 0 {
			item["anchorCount"] = len(anchors)
		}
		slim = append(slim, item)
	}
	return map[string]any{
		"count":     total,
		"truncated": total > limit,
		"memories":  slim,
		"spaces":    slim,
	}
}

func registerMCPStaticResources(srv *mcp.Server, tb *Toolbox) {
	srv.AddResource(&mcp.Resource{
		URI:         "nektar://welcome",
		Name:        "Nektar Welcome Guide",
		Description: "Compact starter notes and Memory + Rules quickstart (<4 KB).",
		MIMEType:    "application/json",
	}, func(ctx context.Context, req *mcp.ReadResourceRequest) (*mcp.ReadResourceResult, error) {
		cc := CallerContextFor(ctx, policy.Principal{})
		items, err := tb.mem.Recall(ctx, judge.RecallInput{
			Memory:          "welcome",
			Limit:           6,
			Principal:       cc.Principal,
			DisallowPrivate: !cc.IsOperator,
			DisallowBorg:    cc.DisallowBorg,
		})
		if err != nil {
			return nil, err
		}
		raw, _ := json.Marshal(items)
		var rows []map[string]any
		_ = json.Unmarshal(raw, &rows)
		slim := make([]map[string]any, 0, len(rows))
		for _, r := range rows {
			entry := map[string]any{}
			if seq, ok := r["seq"]; ok {
				entry["seq"] = seq
			}
			if p, ok := r["path"].(string); ok && p != "" {
				entry["path"] = p
			}
			if txt, ok := r["text"].(string); ok && txt != "" {
				entry["text"] = truncateResourceStr(txt, 220)
			}
			slim = append(slim, entry)
		}
		return jsonResourceResult(req.Params.URI, map[string]any{
			"count": len(slim),
			"zones": []string{"public", "context", "vault"},
			"items": slim,
		}), nil
	})

	srv.AddResource(&mcp.Resource{
		URI:         "nektar://spaces",
		Name:        "Memory Spaces",
		Description: "Compact list of active Memory spaces across connected local agents (<4 KB).",
		MIMEType:    "application/json",
	}, func(ctx context.Context, req *mcp.ReadResourceRequest) (*mcp.ReadResourceResult, error) {
		if comp, ok := tb.fetchCompanionResourceJSON(ctx, "/v1/spaces"); ok {
			if rawSpaces, has := comp["spaces"]; has {
				out := compactRepoListPayload(rawSpaces)
				out["companionOnline"] = true
				return jsonResourceResult(req.Params.URI, out), nil
			}
		}
		cc := CallerContextFor(ctx, policy.Principal{})
		repos, err := tb.mem.ListReposAuthorized(ctx, cc.Principal)
		if err != nil {
			return nil, err
		}
		out := compactRepoListPayload(repos)
		out["companionOnline"] = false
		return jsonResourceResult(req.Params.URI, out), nil
	})

	srv.AddResource(&mcp.Resource{
		URI:         "nektar://hygiene",
		Name:        "Memory Hygiene & Drift Summary",
		Description: "Compact workspace drift, stale-note, and Vault isolation health summary (<4 KB).",
		MIMEType:    "application/json",
	}, func(ctx context.Context, req *mcp.ReadResourceRequest) (*mcp.ReadResourceResult, error) {
		if comp, ok := tb.fetchCompanionResourceJSON(ctx, "/v1/hygiene/summary"); ok {
			slim := map[string]any{"ok": true, "companionOnline": true}
			for _, k := range []string{"workingMemoryNotes", "publicNotes", "lockedVaultNotes", "driftedNotes", "staleNotes", "contradictions", "pendingUndoCount", "spaceCount"} {
				if v, has := comp[k]; has {
					slim[k] = v
				}
			}
			return jsonResourceResult(req.Params.URI, slim), nil
		}
		shards, _ := tb.mem.DB().ListShards()
		userCount := 0
		for _, s := range shards {
			if !strings.HasPrefix(s, "__") {
				userCount++
			}
		}
		return jsonResourceResult(req.Params.URI, map[string]any{
			"ok":              true,
			"companionOnline": false,
			"lawBookCount":    userCount,
			"hint":            "Start unified Nektar (`nektar up`) or call `hygiene(action=\"summary\")` when nektar-memory is running.",
		}), nil
	})

	srv.AddResource(&mcp.Resource{
		URI:         "nektar://rules",
		Name:        "Rules Summary",
		Description: "Compact list of local Rules, fact/rule counts, and active PolicyDAG root (<4 KB).",
		MIMEType:    "application/json",
	}, func(_ context.Context, req *mcp.ReadResourceRequest) (*mcp.ReadResourceResult, error) {
		shards, err := tb.mem.DB().ListShards()
		if err != nil {
			return nil, err
		}
		names := make([]string, 0, len(shards))
		for _, s := range shards {
			if !strings.HasPrefix(s, "__") {
				names = append(names, s)
			}
		}
		sort.Strings(names)
		limit := min(len(names), maxStaticResourceItems)
		summaries := make([]map[string]any, 0, limit)
		for i := range limit {
			name := names[i]
			item := map[string]any{
				"space":     name,
				"ledger":    name,
				"protected": isProtectedBootShieldShard(name),
			}
			if st, sErr := tb.mem.GetLawBookState(name); sErr == nil && st != nil {
				item["factCount"] = st.FactCount
				item["ruleCount"] = st.RuleCount
			}
			summaries = append(summaries, item)
		}
		polRoot := ""
		if dag := tb.mem.PolicyDAG(); dag != nil {
			polRoot = dag.RootHex()
		}
		return jsonResourceResult(req.Params.URI, map[string]any{
			"ok":         true,
			"count":      len(names),
			"truncated":  len(names) > limit,
			"policyRoot": polRoot,
			"rulebooks":  summaries,
			"truthNote":  reasoning.TruthNote,
		}), nil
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
		URITemplate: "nektar://memory/{space}/fragments",
		Name:        "Space Fragment Stream",
		Description: "Immutable hash-addressed Memory Fragments (space#seq, HDP, Access Level, Domain, Epoch) in a Space.",
		MIMEType:    "application/json",
	}, func(ctx context.Context, req *mcp.ReadResourceRequest) (*mcp.ReadResourceResult, error) {
		memName := extractMemoryFromResourceURI(req.Params.URI, "/fragments")
		if memName == "" {
			return nil, fmt.Errorf("invalid space fragments URI %q", req.Params.URI)
		}
		cc := CallerContextFor(ctx, policy.Principal{})
		frags, err := tb.mem.DB().ListRecentShardFragments(memName, 120)
		if err != nil {
			return nil, err
		}
		items := make([]map[string]any, 0, len(frags))
		for _, f := range frags {
			if f.Forgotten || (cc.DisallowBorg && f.BorgGroup != "") {
				continue
			}
			if int64(f.Level) > cc.Principal.Level {
				continue
			}
			items = append(items, map[string]any{
				"space": f.Shard, "seq": f.Seq, "id": fmt.Sprintf("%s#%d", f.Shard, f.Seq),
				"hdp": f.HDP, "zone": f.Level, "class": f.Class,
				"supersedes": f.Supersedes, "createdAt": f.CreatedAt,
			})
		}
		return jsonResourceResult(req.Params.URI, map[string]any{"space": memName, "fragments": items}), nil
	})

	srv.AddResourceTemplate(&mcp.ResourceTemplate{
		URITemplate: "nektar://memory/{space}/log",
		Name:        "Space Commit Log",
		Description: "Recent signed Git commits and timestamps for a Memory Space.",
		MIMEType:    "application/json",
	}, func(ctx context.Context, req *mcp.ReadResourceRequest) (*mcp.ReadResourceResult, error) {
		memName := extractMemoryFromResourceURI(req.Params.URI, "/log")
		if memName == "" {
			return nil, fmt.Errorf("invalid space log URI %q", req.Params.URI)
		}
		cc := CallerContextFor(ctx, policy.Principal{})
		commits, err := tb.mem.RepoLogAuthorized(ctx, memName, "", 25, cc.Principal)
		if err != nil {
			return nil, err
		}
		return jsonResourceResult(req.Params.URI, map[string]any{"space": memName, "memory": memName, "repo": memName, "commits": commits}), nil
	})

	srv.AddResourceTemplate(&mcp.ResourceTemplate{
		URITemplate: "nektar://lawbook/{space}/schema",
		Name:        "Rules Schema",
		Description: "Compact predicates, required input_* atoms, and visible Mangle rules for a Space's Rules.",
		MIMEType:    "application/json",
	}, func(ctx context.Context, req *mcp.ReadResourceRequest) (*mcp.ReadResourceResult, error) {
		shard := strings.TrimSpace(strings.TrimSuffix(strings.TrimPrefix(req.Params.URI, "nektar://lawbook/"), "/schema"))
		if shard == "" {
			return nil, fmt.Errorf("invalid lawbook schema URI %q", req.Params.URI)
		}
		maxT := dockedWorkingMemoryMaxTier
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
		URITemplate: "nektar://spaces/{space}/active-law",
		Name:        "Space Rules",
		Description: "Fragment-backed PreToolUse & LawBook rules mechanically enforced by nektar gate for a Space.",
		MIMEType:    "application/json",
	}, func(ctx context.Context, req *mcp.ReadResourceRequest) (*mcp.ReadResourceResult, error) {
		sp := strings.TrimSpace(strings.TrimSuffix(strings.TrimPrefix(req.Params.URI, "nektar://spaces/"), "/active-law"))
		if sp == "" {
			sp = "safety"
		}
		if comp, ok := tb.fetchCompanionResourceJSON(ctx, "/v1/spaces/"+url.PathEscape(sp)+"/active-law"); ok {
			return jsonResourceResult(req.Params.URI, comp), nil
		}
		maxT := 0
		sc, _ := tb.mem.GetLawBookSchema(ctx, sp, &maxT, nil)
		return jsonResourceResult(req.Params.URI, map[string]any{
			"ok":              true,
			"space":           sp,
			"companionOnline": false,
			"publicSchema":    sc,
		}), nil
	})

	srv.AddResourceTemplate(&mcp.ResourceTemplate{
		URITemplate: "nektar://receipt/{token}",
		Name:        "Verified Proof Provenance",
		Description: "Verify a nektarr1.* proof token and return its cited source fragments and verification status.",
		MIMEType:    "application/json",
	}, func(ctx context.Context, req *mcp.ReadResourceRequest) (*mcp.ReadResourceResult, error) {
		tok := strings.TrimSpace(strings.TrimPrefix(req.Params.URI, "nektar://receipt/"))
		if tok == "" {
			return nil, fmt.Errorf("invalid proof URI %q", req.Params.URI)
		}
		ver, err := tb.verifyReceiptTokenWithCompanion(ctx, tok)
		if err != nil {
			return nil, err
		}
		return jsonResourceResult(req.Params.URI, ver), nil
	})
}

func userPromptResult(desc, text string) (*mcp.GetPromptResult, error) {
	return &mcp.GetPromptResult{
		Description: desc,
		Messages:    []*mcp.PromptMessage{{Role: mcp.Role("user"), Content: &mcp.TextContent{Text: text}}},
	}, nil
}

func registerMCPWorkflowPrompts(srv *mcp.Server) {
	srv.AddPrompt(&mcp.Prompt{
		Name:        "adjudicate_action",
		Description: "Adjudicate a proposed action formally against a Space's Rules returning PROVEN, DENIED, or UNPROVABLE.",
		Arguments: []*mcp.PromptArgument{
			{Name: "queryAtom", Description: "Ground Mangle query atom to prove or refute", Required: true},
			{Name: "space", Description: "Optional Space name holding the Rules (default: default)", Required: false},
		},
	}, func(_ context.Context, req *mcp.GetPromptRequest) (*mcp.GetPromptResult, error) {
		q := req.Params.Arguments["queryAtom"]
		space := firstNonEmpty(req.Params.Arguments["space"], req.Params.Arguments["ledger"], req.Params.Arguments["shard"], "default")
		return userPromptResult("Formally adjudicate a ground Mangle query atom",
			fmt.Sprintf("1. Call adjudicate with {space:%q, queryAtom:%q, maxZone:\"context\"}.\n2. Report the exact deterministic verdict (PROVEN, DENIED, or UNPROVABLE).\n3. Cite receiptToken ONLY when returned verbatim by adjudicate; if UNPROVABLE, maintain epistemic silence.", space, q))
	})

	srv.AddPrompt(&mcp.Prompt{
		Name:        "author_lawbook",
		Description: "Author typed ground facts and stratified Mangle rules into a Space's Rules with Public-zone prohibition safety.",
		Arguments: []*mcp.PromptArgument{
			{Name: "space", Description: "Target Space name for the Rules (e.g. project or finance)", Required: true},
			{Name: "goal", Description: "Safety, budget, or governance rule to encode", Required: true},
		},
	}, func(_ context.Context, req *mcp.GetPromptRequest) (*mcp.GetPromptResult, error) {
		space := firstNonEmpty(req.Params.Arguments["space"], req.Params.Arguments["ledger"], req.Params.Arguments["shard"], "project")
		goal := req.Params.Arguments["goal"]
		return userPromptResult("Author typed facts, Public-zone bans, and Context rules via `rules`",
			fmt.Sprintf("In Space %q for goal %q:\n1. Call rules {action:\"schema\", space:%q, maxZone:\"context\"} to inspect existing predicates.\n2. Save typed ground Mangle atoms via rules {action:\"add_facts\", space:%q, zone:\"context\", atoms:[...]}.\n3. Save base bans in Public (zone:\"public\") and allow rules in Context (zone:\"context\") via rules {action:\"add_rules\", space:%q, entries:[...]}, then test positive and negative cases with adjudicate.", space, goal, space, space, space))
	})

	srv.AddPrompt(&mcp.Prompt{
		Name:        "verify_receipt",
		Description: "Verify a nektarr1.* / nektarp1.* proof token, PR proof Markdown block, proof JSON bundle, or signed nektar-lawbook/json snapshot offline.",
		Arguments: []*mcp.PromptArgument{
			{Name: "token", Description: "nektarr1.* / nektarp1.* proof token or PR proof Markdown", Required: true},
		},
	}, func(_ context.Context, req *mcp.GetPromptRequest) (*mcp.GetPromptResult, error) {
		tok := firstNonEmpty(req.Params.Arguments["token"], req.Params.Arguments["receipt"])
		return userPromptResult("Independently verify selective-disclosure provenance offline",
			fmt.Sprintf("1. Call verify {token:%q} to check signatures, Merkle paths, and derivation integrity.\n2. Report the verified outcome and TruthNote honestly in plain English (recorded + unaltered + derivable, never external real-world truth).", tok))
	})

	srv.AddPrompt(&mcp.Prompt{
		Name:        "remember_fix",
		Description: "Save a verified root-cause bugfix or architectural decision into Context so all connected local agents reuse it.",
		Arguments: []*mcp.PromptArgument{
			{Name: "summary", Description: "Root cause and fix summary to remember", Required: true},
			{Name: "space", Description: "Optional memory space (default: active project)", Required: false},
		},
	}, func(_ context.Context, req *mcp.GetPromptRequest) (*mcp.GetPromptResult, error) {
		sp := firstNonEmpty(req.Params.Arguments["space"], "default")
		sum := req.Params.Arguments["summary"]
		return userPromptResult("Save a durable fix or decision to Context",
			fmt.Sprintf("1. Call recall {space:%q, query:%q} to check if an older note should be superseded.\n2. Call remember {space:%q, zone:\"context\", text:%q} (pass `supersedes` if updating an older note; wrap any secrets in `> [!LOCK]` callouts or `[LOCK]...[/LOCK]`).", sp, sum, sp, sum))
	})

	srv.AddPrompt(&mcp.Prompt{
		Name:        "check_drift",
		Description: "Check Memory workspace hygiene, code-pinned note drift, and stale notes.",
		Arguments: []*mcp.PromptArgument{
			{Name: "space", Description: "Optional memory space to audit", Required: false},
		},
	}, func(_ context.Context, req *mcp.GetPromptRequest) (*mcp.GetPromptResult, error) {
		sp := firstNonEmpty(req.Params.Arguments["space"], "default")
		return userPromptResult("Audit Memory workspace drift and memory hygiene",
			fmt.Sprintf("1. Call hygiene {action:\"verify_workspace\", space:%q} and hygiene {action:\"summary\", space:%q}.\n2. Summarize any drifted code-pinned notes or contradictions in plain English and offer to confirm, update, or refute them.", sp, sp))
	})

	srv.AddPrompt(&mcp.Prompt{
		Name:        "prepare_pr_proof",
		Description: "Generate and verify a secret-free PR proof block citing Memory notes and Rule checks.",
		Arguments: []*mcp.PromptArgument{
			{Name: "space", Description: "Space name for cited notes and optional Rules checks", Required: false},
			{Name: "ruleSpace", Description: "Optional separate Space name for safety/governance rules (defaults to space)", Required: false},
		},
	}, func(_ context.Context, req *mcp.GetPromptRequest) (*mcp.GetPromptResult, error) {
		sp := firstNonEmpty(req.Params.Arguments["space"], "default")
		lb := firstNonEmpty(req.Params.Arguments["ruleSpace"], req.Params.Arguments["ledger"], sp)
		return userPromptResult("Build and offline-verify a PR proof block",
			fmt.Sprintf("1. Call handoff {action:\"pr_proof\", space:%q} (and adjudicate against Space %q if safety rules apply).\n2. Call verify {markdown:\"<generated PR proof>\"} to confirm every embedded nektarr1.* proof verifies offline before sharing.", sp, lb))
	})

	srv.AddPrompt(&mcp.Prompt{
		Name:        "handoff_session",
		Description: "Package a clean, secret-free session handoff summary for the next agent or teammate.",
		Arguments: []*mcp.PromptArgument{
			{Name: "space", Description: "Memory space for the session handoff", Required: false},
		},
	}, func(_ context.Context, req *mcp.GetPromptRequest) (*mcp.GetPromptResult, error) {
		sp := firstNonEmpty(req.Params.Arguments["space"], "default")
		return userPromptResult("Create a clean session handoff packet without leaking Vault secrets",
			fmt.Sprintf("1. Call handoff {action:\"handoff_review\", space:%q} and handoff {action:\"boot_packet\", space:%q}.\n2. Present a concise, secret-free handoff summary for the next session.", sp, sp))
	})
}

func registerBridgedMemoryUIResources(srv *mcp.Server, tb *Toolbox) {
	const a2uiCatalog = "https://a2ui.org/specification/v1_0/catalogs/basic/catalog.json"
	addA2UI := func(uri, name, title, desc, tpl string) {
		srv.AddResource(&mcp.Resource{URI: uri, Name: name, Title: title, Description: desc, MIMEType: "application/a2ui+json"},
			func(_ context.Context, req *mcp.ReadResourceRequest) (*mcp.ReadResourceResult, error) {
				return &mcp.ReadResourceResult{Contents: []*mcp.ResourceContents{{URI: req.Params.URI, MIMEType: "application/a2ui+json", Text: tpl}}}, nil
			})
	}
	addA2UI("a2ui://nektar/memory", "nektar_memory_a2ui", "Nektar Memory A2UI v1.0 Surface",
		"Declarative A2UI v1.0 layout template for Context and Public AI memories across all Spaces.",
		`[{"version":"1.0","createSurface":{"surfaceId":"nektar-memory","catalogId":"`+a2uiCatalog+`"}},{"version":"1.0","updateComponents":{"surfaceId":"nektar-memory","components":[{"id":"root","component":"Column","children":["surface_title","cards_list"]},{"id":"surface_title","component":"Text","text":"Nektar Memory (Context · Public)","variant":"h3"},{"id":"cards_list","component":"List","items":{"@path":"/items"},"itemTemplate":"memory_card"},{"id":"memory_card","component":"Card","child":"card_body"},{"id":"card_body","component":"Text","text":{"@path":"text"}}]}}]`)
	addA2UI("a2ui://nektar/vault", "nektar_vault_a2ui", "Nektar Vault A2UI v1.0 Surface",
		"Declarative A2UI v1.0 layout template for isolated Vault secret handles.",
		`[{"version":"1.0","createSurface":{"surfaceId":"nektar-vault","catalogId":"`+a2uiCatalog+`"}},{"version":"1.0","updateComponents":{"surfaceId":"nektar-vault","components":[{"id":"root","component":"Column","children":["vault_title","vault_list"]},{"id":"vault_title","component":"Text","text":"Nektar Vault","variant":"h3"},{"id":"vault_list","component":"List","items":{"@path":"/items"},"itemTemplate":"vault_row"},{"id":"vault_row","component":"Card","child":"vault_name"},{"id":"vault_name","component":"Text","text":{"@path":"name"}}]}}]`)
	srv.AddResource(&mcp.Resource{
		URI: "ui://nektar/memory", Name: "nektar_memory_app", Title: "Nektar Memory & Vault App",
		Description: "Interactive Memory (Context · Public) and Vault surface across all Spaces.",
		MIMEType:    "text/html;profile=mcp-app", Meta: mcp.Meta{"ui": map[string]any{"prefersBorder": false}},
	}, func(ctx context.Context, req *mcp.ReadResourceRequest) (*mcp.ReadResourceResult, error) {
		html, ok := tb.fetchCompanionResourceRawText(ctx, "/v1/ui/memory")
		if !ok {
			html = "<!doctype html><html><body style='font-family:system-ui;padding:16px'>Start <code>nektar up</code> to load Nektar Memory &amp; Vault.</body></html>"
		}
		return &mcp.ReadResourceResult{Contents: []*mcp.ResourceContents{{URI: req.Params.URI, MIMEType: "text/html;profile=mcp-app", Text: html}}}, nil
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
