package server

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/kryptokrates/nektar/internal/buildinfo"
	"github.com/kryptokrates/nektar/internal/memory"
	"github.com/kryptokrates/nektar/internal/policy"
	"github.com/kryptokrates/nektar/internal/reasoning"
)

// MaxMCPHandshakeInstructionsBytes bounds Tier-2 MCP handshake pre-seeding to <= 1.5 KB
// so MCP-only clients (Claude Desktop, Windsurf, Zed, Cline, etc.) get durable personal preferences
// without bloating prompt budgets.
const MaxMCPHandshakeInstructionsBytes = 1500

// BuildDynamicMCPInstructions constructs Hook-Aware Tier-2 MCP InitializeResult.Instructions:
//   - When HooksWired == true (Claude Code, Cursor, Codex, Gemini, etc.): emits a single-line tool hint
//     so hooked clients never suffer double token injection alongside Tier-1 agenthooks WithContext.
//   - When HooksWired == false (MCP-only clients): injects bounded (<= 1.5 KB) durable `personal` preferences
//     plus a concise reminder to call `recall` for live project state and `groundedAnswer` for verified receipts.
func BuildDynamicMCPInstructions(tb *Toolbox, clientID string) string {
	cid := normalizeDockClientID(clientID)
	if cid == "" {
		cid = strings.ToLower(strings.TrimSpace(clientID))
	}
	if tb != nil && cid != "" {
		grant := tb.DockGrantFor(cid)
		if grant.Paused {
			return "Nektar memory is currently paused for this app by the user. Do not call `remember`; tell the user memory is paused if asked."
		}
		if grant.EffectiveHooksWired() {
			return "Nektar Memory (hooks active): live notes are pre-injected automatically; call `recall` for deeper search, `remember` to save durable facts, and `groundedAnswer` (preserving its `receipt:`/`verify:` footer) for verified claims."
		}
		return buildMCPOnlyClientInstructions(tb, grant)
	}
	return defaultProfileMCPInstructions(tb)
}

func defaultProfileMCPInstructions(tb *Toolbox) string {
	if tb != nil && tb.Profile() != "memory" {
		return "Nektar v0.2 Toolset (Memory, Space Archive, Hub, Receipt): (1) Factual grounding: call `recall` first, route factual claims through `groundedAnswer`, and preserve the `receipt: nektarr1.*` + `verify:` footer verbatim (proofs show recorded + unaltered + derivable, never objective truth). On CLI / non-SEP-1865 hosts, render `refLinkedAnswer` (or `linkedAnswer`) verbatim so verified phrases appear as underlined clickable links; never link unverified phrasing. (2) Write/manage Spaces: `remember` for 1-call notes/files, `memory` for version control, local ingest, .md watch, anchor, forget, and standard .zip/.md import/export. (3) Verify or prove receipts via `verify` (`nektarr1.*`, `.receipt.json`, Space `.zip`). (4) Trade scrubbed Space archives via `market`, manage Hubs/handles via `network`, and inspect wallet/health via `node`."
	}
	return "Nektar Provable Agent Memory: (1) Factual grounding: call `recall` first, route factual claims through `groundedAnswer`, and preserve the `receipt: nektarr1.*` + `verify:` footer verbatim (proofs show recorded + unaltered + derivable, never objective truth). On CLI / non-SEP-1865 hosts (Claude Code, Codex, Gemini CLI, OpenCode, Hermes), render `refLinkedAnswer` (or `linkedAnswer`) verbatim so verified phrases appear as underlined clickable links; never link unverified phrasing. (2) Write/manage Spaces: `remember` for 1-call notes/files, `memory` for Git version control, local ingest, .md watch, anchor, forget, and standard .zip/.md Space import/export. (3) Verify or prove receipts via `verify`."
}

func buildMCPOnlyClientInstructions(tb *Toolbox, grant DockGrant) string {
	const header = "Nektar Memory: call `recall` for live project notes, `remember` to save durable preferences/decisions, and `groundedAnswer` (preserving `receipt:`/`verify:` footer; recorded != true) for factual claims."
	if tb == nil || tb.mem == nil || !grant.CanRead(memory.PersonalSpace) {
		return header
	}
	now := time.Now()
	maxLvl := DefaultDockedAppClearance
	if grant.LockedActive(now) {
		maxLvl = VaultUnlockedClearance
	}
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	items, err := tb.mem.Recall(ctx, memory.RecallInput{
		Memory:                   memory.PersonalSpace,
		Principal:                policy.Principal{Type: "Agent", ID: "dock:" + grant.ClientID, Level: int64(maxLvl)},
		AllowUnanchoredDraft:     true,
		DeterministicLexicalOnly: true,
		HidePaused:               true,
		Limit:                    10,
	})
	if err != nil || len(items) == 0 {
		return header
	}
	var sb strings.Builder
	sb.WriteString(header)
	sb.WriteString("\nStanding personal preferences:")
	added := 0
	for _, it := range items {
		if it.Level > maxLvl {
			continue
		}
		clean := strings.Join(strings.Fields(strings.TrimSpace(it.Text)), " ")
		if clean == "" {
			continue
		}
		if len(clean) > 200 {
			clean = truncateUTF8(clean, 197) + "..."
		}
		line := fmt.Sprintf("\n- [%s#%d] %s", it.Shard, it.Seq, clean)
		if sb.Len()+len(line) > MaxMCPHandshakeInstructionsBytes {
			break
		}
		sb.WriteString(line)
		added++
	}
	if added == 0 {
		return header
	}
	return sb.String()
}

func truncateUTF8(s string, maxBytes int) string {
	if len(s) <= maxBytes {
		return s
	}
	b := s[:maxBytes]
	for len(b) > 0 && !utf8.ValidString(b) {
		b = b[:len(b)-1]
	}
	return b
}

// NewMCPServerWithToolbox constructs the default MCP server without a pre-bound client ID.
func NewMCPServerWithToolbox(tb *Toolbox) *mcp.Server {
	return NewMCPServerForClient(tb, "")
}

// NewMCPServerForClient constructs an official modelcontextprotocol/go-sdk MCP server tailored
// to clientID's Hook-Aware Tier-2 handshake instructions while sharing the live Toolbox.
func NewMCPServerForClient(tb *Toolbox, clientID string) *mcp.Server {
	caps := &mcp.ServerCapabilities{}
	caps.AddExtension("io.modelcontextprotocol/ui", map[string]any{
		"mimeTypes": []string{MCPAppMIMEType},
	})
	instructions := BuildDynamicMCPInstructions(tb, clientID)
	srv := mcp.NewServer(&mcp.Implementation{
		Name:    "nektar",
		Version: buildinfo.CleanVersion(),
	}, &mcp.ServerOptions{
		Capabilities: caps,
		Instructions: instructions,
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
	groundedAppMeta := mcp.Meta{
		"ui": map[string]any{
			"resourceUri": MCPAppGroundedAnswerURI,
			"visibility":  []string{"model", "app"},
		},
	}

	// --- 5 Core Provable Memory Tools (`memory` default profile) ---
	addMCPToolWithMeta(srv, tb, "recall",
		"Search Memories using hybrid recall (BM25 + HNSW vectors + graph), time-travel (`atCommit`), or inspect a fragment's Knowledge DAG (`lineageSeq`). Omit `memory` to search across all readable Memories.",
		groundedAppMeta,
		func(ctx context.Context, in MCPRecallInput) (any, error) { return tb.ExecRecallMECE(ctx, in) })

	addMCPTool(srv, tb, "remember",
		"Save, update, supersede, or contradict a single provenance-signed fact or file in a Memory (private-by-default unless `public:true`).",
		func(ctx context.Context, in MCPRememberInput) (any, error) { return tb.ExecRememberMECE(ctx, in) })

	addMCPToolWithMeta(srv, tb, "groundedAnswer",
		"Verify claims against recalled memory fragments (faithful paraphrase or exact quote + Google Mangle Datalog), strip hallucinations, and issue a signed `nektarr1.*` Memory Receipt. Agents may paraphrase naturally in `claims[].text` as long as facts, numbers, dates, and polarity stay faithful to the cited verbatim excerpts in `claims[].quotes`. On CLI / non-SEP-1865 hosts, output `refLinkedAnswer` (reference-style clickable links) or `linkedAnswer` verbatim plus the `receipt:` / `verify:` footer.",
		groundedAppMeta,
		func(ctx context.Context, in MCPGroundedAnswerInput) (any, error) { return tb.ExecGroundedAnswerMECE(ctx, in) })

	addMCPToolWithMeta(srv, tb, "verify",
		"Verify any Memory Receipt (`nektarr1.*`), or generate standalone `.receipt.json` / SPV / MMR / MPE selective-disclosure proofs (`action: receipt|prove|spv|compact|consistency|fields`).",
		groundedAppMeta,
		func(ctx context.Context, in MCPVerifyInput) (any, error) { return tb.ExecVerifyMECE(ctx, in) })

	addMCPTool(srv, tb, "memory",
		"Manage Git-versioned Spaces, local ingestion, Markdown workspace sync, anchoring, shredding, and standard .zip/.md export/import (`action: list|read|tree|log|show|diff|verify|commit|rm|forget|anchor|share|export|import|ingest|watch|unwatch|sync`).",
		func(ctx context.Context, in MCPMemoryInput) (any, error) { return tb.ExecMemoryMECE(ctx, in) })
}

func registerMCPExtendedAgentTools(srv *mcp.Server, tb *Toolbox) {
	walletAppMeta := mcp.Meta{
		"ui": map[string]any{
			"resourceUri": MCPAppWalletSwitchboardURI,
			"visibility":  []string{"model", "app"},
		},
	}
	marketAppMeta := mcp.Meta{
		"ui": map[string]any{
			"resourceUri": MCPAppMarketExplorerURI,
			"visibility":  []string{"model", "app"},
		},
	}

	// --- 3 Opt-In Market / Network / Node Tools (`agent` & `operator` profiles when --enable-market) ---
	addMCPToolWithMeta(srv, tb, "market",
		"Search Hubs, manually buy or sell scrubbed Capsules, inspect deals, and manage shard subscriptions (`action: search|buy|sell|deals|subscriptions|revokeSubscription`).",
		marketAppMeta,
		func(ctx context.Context, in MCPMarketInput) (any, error) { return tb.ExecMarketMECE(ctx, in) })

	addMCPToolWithMeta(srv, tb, "network",
		"Discover peers & BRC-180 Hubs, join/leave Hubs, or claim/show/resolve `<handle>@nektar.run` identities (`action: peers|joinHub|leaveHub|handleClaim|handleShow|handleResolve`).",
		marketAppMeta,
		func(ctx context.Context, in MCPNetworkInput) (any, error) { return tb.ExecNetworkMECE(ctx, in) })

	addMCPToolWithMeta(srv, tb, "node",
		"Inspect active network profile, wallet balance, SpendGuard limits, funding/faucet, pending approvals, or run node health diagnostics (`action: status|fund|doctor|approvals`).",
		walletAppMeta,
		func(ctx context.Context, in MCPNodeInput) (any, error) { return tb.ExecNodeMECE(ctx, in) })
}

func registerMCPOperatorTools(srv *mcp.Server, tb *Toolbox) {
	// --- 1 MECE Operator-Only Tool ---
	addMCPTool(srv, tb, "security",
		"Manage BRC-369 Borg encryption groups, CLKA clearances, lattice epoch rotation, and Cedar policy dry-run authorization (`action: borg|clearance|rotateLattice|authorize`).",
		func(ctx context.Context, in MCPSecurityInput) (any, error) { return tb.ExecSecurityMECE(ctx, in) })
}

func addMCPTool[In any](srv *mcp.Server, tb *Toolbox, name, desc string, fn func(context.Context, In) (any, error)) {
	addMCPToolWithMeta(srv, tb, name, desc, nil, fn)
}

func clientSupportsMCPApps(ctx context.Context, req *mcp.CallToolRequest) bool {
	if meta, ok := mcpClientMetaFrom(ctx); ok && meta.MCPApps {
		return true
	}
	if req == nil || req.Session == nil {
		return false
	}
	initParams := req.Session.InitializeParams()
	if initParams == nil || initParams.Capabilities == nil {
		return false
	}
	if _, ok := initParams.Capabilities.Extensions["io.modelcontextprotocol/ui"]; ok {
		return true
	}
	if _, ok := initParams.Capabilities.Experimental["io.modelcontextprotocol/ui"]; ok {
		return true
	}
	return false
}

func recordMCPToolClientActivity(ctx context.Context, tb *Toolbox, req *mcp.CallToolRequest, toolName string) context.Context {
	var cName, cVer string
	if req != nil && req.Session != nil {
		if initParams := req.Session.InitializeParams(); initParams != nil && initParams.ClientInfo != nil {
			cName = initParams.ClientInfo.Name
			cVer = initParams.ClientInfo.Version
		}
	}
	if cName == "" {
		if meta, ok := mcpClientMetaFrom(ctx); ok && meta.Name != "" {
			cName = meta.Name
			cVer = meta.Version
		}
	}
	if cName == "" {
		cName = CallerLabelFromContext(ctx)
	}
	if auth, ok := CallerAuthFromContext(ctx); ok && auth.DockClientID != "" {
		cName = auth.DockClientID
	}
	if cName != "" {
		if tb != nil && tb.activity != nil {
			tb.activity.Record(cName, cVer, toolName)
		}
		if CallerLabelFromContext(ctx) == "" {
			ctx = WithCallerLabel(ctx, cName)
		}
	}
	if auth, ok := CallerAuthFromContext(ctx); ok && auth.IsDockedApp && !auth.IsOperator && tb != nil {
		// Refresh live Only Me clearance strictly from the authenticated DockClientID (never from self-reported ClientInfo.Name).
		if auth.DockClientID != "" {
			auth.ClearanceLevel = tb.ResolveDockedClientClearance(auth.DockClientID)
		} else {
			auth.ClearanceLevel = tb.ResolveUnboundDockClearance()
		}
		ctx = WithCallerAuth(ctx, auth)
	}
	return ctx
}

func attachMCPDisplayMeta(ctx context.Context, req *mcp.CallToolRequest, name string, res any) any {
	if name != "groundedAnswer" || res == nil {
		return res
	}
	b, err := json.Marshal(res)
	if err != nil {
		return res
	}
	var m map[string]any
	if uErr := json.Unmarshal(b, &m); uErr != nil || m == nil {
		return res
	}
	if clientSupportsMCPApps(ctx, req) {
		m["renderMode"] = "mcp-app"
		return m
	}
	m["renderMode"] = "cli-markdown"
	m["displayHint"] = "This MCP host does not advertise SEP-1865 MCP Apps. Output `refLinkedAnswer` (or `linkedAnswer`) verbatim so verified phrases render as underlined clickable terminal links, followed by `footer` outside code fences. Never hyperlink unverified phrasing."
	return m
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

func addMCPToolWithMeta[In any](srv *mcp.Server, tb *Toolbox, name, desc string, meta mcp.Meta, fn func(context.Context, In) (any, error)) {
	mcp.AddTool(srv, &mcp.Tool{
		Name:        name,
		Description: desc,
		Meta:        meta,
		Annotations: mcpToolAnnotations(name),
	}, func(ctx context.Context, req *mcp.CallToolRequest, in In) (*mcp.CallToolResult, any, error) {
		ctx = recordMCPToolClientActivity(ctx, tb, req, name)
		rawIn, _ := json.Marshal(in)
		gctx, notice, gErr := tb.gateDockedCall(ctx, name, rawIn)
		if gErr != nil {
			return nil, nil, gErr
		}
		if notice != nil {
			return jsonToolResult(notice)
		}
		ctx = gctx
		res, err := fn(ctx, in)
		if err != nil {
			return nil, nil, err
		}
		tb.logDockedAccess(ctx, name, res)
		return jsonToolResult(attachMCPDisplayMeta(ctx, req, name, res))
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
