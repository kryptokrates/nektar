package server

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/kryptokrates/nektar/internal/autonomy"
	"github.com/kryptokrates/nektar/internal/backup"
	"github.com/kryptokrates/nektar/internal/bstack"
	"github.com/kryptokrates/nektar/internal/core"
	"github.com/kryptokrates/nektar/internal/discovery"
	"github.com/kryptokrates/nektar/internal/hub"
	"github.com/kryptokrates/nektar/internal/memory"
	"github.com/kryptokrates/nektar/internal/policy"
)

// ToolSpec describes one unified tool exposed across MCP, POST /v1/tools/{name}, and GET /v1/tools.
type ToolSpec struct {
	Name        string `json:"name"`
	Profile     string `json:"profile"` // memory | agent | operator
	Description string `json:"description"`
}

// Toolbox is the single source of truth backing MCP stdio/HTTP and REST /v1/tools/{name}.
type Toolbox struct {
	mem           *memory.Service
	disc          *discovery.Service
	hubNode       *hub.Node
	watchdog      *autonomy.Watchdog
	backupMgr     *backup.Manager
	xray          *XRayTracker
	profile       string // "memory" (5 core tools default) | "agent" (7 tools) | "operator" (8 tools)
	httpClient    *http.Client
	dataDir       string
	sessionAudit  *bstack.SessionAuditWriter
	mu            sync.RWMutex
	onAccessAudit func(AccessAuditEntry)
}

func NewToolbox(mem *memory.Service, disc *discovery.Service, hubNode *hub.Node, profile string) *Toolbox {
	if profile == "" {
		profile = "memory"
	}
	netName := ""
	if mem != nil && mem.Chain() != nil {
		netName = mem.Chain().Network()
	}
	return &Toolbox{
		mem:        mem,
		disc:       disc,
		hubNode:    hubNode,
		xray:       newXRayTracker(),
		profile:    strings.ToLower(strings.TrimSpace(profile)),
		httpClient: core.SafeHTTPClientForNetwork(netName, 15*time.Second),
	}
}

func (tb *Toolbox) Profile() string { return tb.profile }

// SetDataDir records the active profile dataDir on Toolbox.
func (tb *Toolbox) SetDataDir(dir string) {
	tb.mu.Lock()
	tb.dataDir = dir
	tb.mu.Unlock()
}

// SetAccessAuditHook registers an App-level access audit sink for MCP/REST recall and grounding reads.
func (tb *Toolbox) SetAccessAuditHook(fn func(AccessAuditEntry)) {
	tb.mu.Lock()
	tb.onAccessAudit = fn
	tb.mu.Unlock()
}

func (tb *Toolbox) emitAccessAudit(entry AccessAuditEntry) {
	if tb == nil {
		return
	}
	tb.mu.RLock()
	fn := tb.onAccessAudit
	tb.mu.RUnlock()
	if fn != nil {
		fn(entry)
	}
}

// SetSessionAudit attaches the verifiable LightBSV blogs SessionAuditWriter.
func (tb *Toolbox) SetSessionAudit(w *bstack.SessionAuditWriter) {
	tb.mu.Lock()
	tb.sessionAudit = w
	tb.mu.Unlock()
}

// SetWatchdog attaches the autonomy clock-skew & spend-breaker Watchdog for doctor diagnostics.
func (tb *Toolbox) SetWatchdog(w *autonomy.Watchdog) {
	tb.mu.Lock()
	tb.watchdog = w
	tb.mu.Unlock()
}

func (tb *Toolbox) currentWatchdog() *autonomy.Watchdog {
	tb.mu.RLock()
	w := tb.watchdog
	tb.mu.RUnlock()
	return w
}

// SetBackup attaches the encrypted backup manager for doctor diagnostics.
func (tb *Toolbox) SetBackup(b *backup.Manager) {
	tb.mu.Lock()
	tb.backupMgr = b
	tb.mu.Unlock()
}

func (tb *Toolbox) currentBackup() *backup.Manager {
	tb.mu.RLock()
	b := tb.backupMgr
	tb.mu.RUnlock()
	return b
}

// ListTools returns the canonical MECE catalog visible to the active MCP tool profile
// (`memory` = 5 provable-memory tools default; `agent` = 7 tools; `operator` = 8 tools).
func (tb *Toolbox) ListTools() []ToolSpec {
	all := []ToolSpec{
		// Core 5-tool Provable Memory profile (default):
		{Name: "recall", Profile: "memory", Description: "Search Spaces using deterministic lexical recall (BM25 + graph), time-travel, or Knowledge DAG lineage."},
		{Name: "remember", Profile: "memory", Description: "Save, update, supersede, or contradict a single provenance-signed fact or file in a Space."},
		{Name: "groundedAnswer", Profile: "memory", Description: "Verify claims against recalled fragments (quote + Google Mangle Datalog), strip hallucinations, and emit a nektarr1.* receipt."},
		{Name: "verify", Profile: "memory", Description: "Verify any Memory Receipt (nektarr1.*) or generate standalone .receipt.json / SPV / MMR / selective-disclosure proofs."},
		{Name: "memory", Profile: "memory", Description: "Manage Git-versioned Spaces, anchoring, shredding, and archive export/import."},
		// Extended Network / Node tools (`agent` & `operator` profiles):
		{Name: "network", Profile: "agent", Description: "Discover peers & BRC-180 Hubs, join/leave Hubs, or claim/show/resolve <handle>@nektar.run identities."},
		{Name: "node", Profile: "agent", Description: "Inspect active network profile, wallet balance, SpendGuard limits, funding/faucet, approvals, or run node health diagnostics."},
		// Operator-only tool:
		{Name: "security", Profile: "operator", Description: "Manage BRC-369 Borg encryption groups, CLKA clearances, lattice epoch rotation, and policy authorization."},
	}
	switch tb.profile {
	case "memory":
		out := make([]ToolSpec, 0, 5)
		for _, t := range all {
			if t.Profile == "memory" {
				out = append(out, t)
			}
		}
		return out
	case "agent":
		out := make([]ToolSpec, 0, 7)
		for _, t := range all {
			if t.Profile == "memory" || t.Profile == "agent" {
				out = append(out, t)
			}
		}
		return out
	default:
		return all
	}
}

// legacyRestToolProfile maps backward-compatible REST /v1/tools/{name} shims
// to their minimum required profile ("memory" | "agent" | "operator") without inflating MCP tools/list.
var legacyRestToolProfile = map[string]string{
	// Memory-core shims (allowed under "memory", "agent", and "operator"):
	"repo":          "memory",
	"forget":        "memory",
	"verifyReceipt": "memory",
	"fund":          "memory",
	"doctor":        "memory",
	"lineage":       "memory",
	"catchUp":       "memory",
	// Network shims (blocked under "memory" profile; allowed under "agent" and "operator"):
	"peers":  "agent",
	"handle": "agent",
	// Operator-only shims:
	"anchor":             "operator",
	"prove":              "operator",
	"borgGroup":          "operator",
	"exportPack":         "operator",
	"authorize":          "operator",
	"status":             "operator",
	"provisionClearance": "operator",
	"rotateLattice":      "operator",
}

// IsAllowedTool reports whether tool name is permitted on REST /v1/tools/{name} under the active tool profile.
func (tb *Toolbox) IsAllowedTool(name string) bool {
	if strings.HasPrefix(name, "_app_") {
		return true
	}
	for _, t := range tb.ListTools() {
		if t.Name == name {
			return true
		}
	}
	if tb.profile == "memory" && name == "node" {
		return true
	}
	if prof, ok := legacyRestToolProfile[name]; ok {
		switch tb.profile {
		case "memory":
			return prof == "memory"
		case "agent":
			return prof == "memory" || prof == "agent"
		default:
			return true
		}
	}
	return false
}

func callTypedTool[In any, Out any](ctx context.Context, rawArgs json.RawMessage, fn func(context.Context, In) (Out, error)) (any, error) {
	var in In
	if err := json.Unmarshal(rawArgs, &in); err != nil {
		return nil, err
	}
	return fn(ctx, in)
}

func (tb *Toolbox) toolHandlers() map[string]func(context.Context, json.RawMessage) (any, error) {
	return map[string]func(context.Context, json.RawMessage) (any, error){
		// Canonical MECE tools (5 memory + 2 agent + 1 operator):
		"recall":         tb.callRecallTool,
		"remember":       tb.callRememberTool,
		"groundedAnswer": tb.callGroundedAnswerTool,
		"verify":         func(ctx context.Context, raw json.RawMessage) (any, error) { return callTypedTool(ctx, raw, tb.ExecVerifyMECE) },
		"memory":         func(ctx context.Context, raw json.RawMessage) (any, error) { return callTypedTool(ctx, raw, tb.ExecRepo) },
		"network":        func(ctx context.Context, raw json.RawMessage) (any, error) { return callTypedTool(ctx, raw, tb.ExecNetworkMECE) },
		"node":           func(ctx context.Context, raw json.RawMessage) (any, error) { return callTypedTool(ctx, raw, tb.ExecNodeMECE) },
		"security":       func(ctx context.Context, raw json.RawMessage) (any, error) { return callTypedTool(ctx, raw, tb.ExecSecurityMECE) },
		// Backward-compatible REST /v1/tools/* shims (not exposed on MCP tools/list):
		"repo":          func(ctx context.Context, raw json.RawMessage) (any, error) { return callTypedTool(ctx, raw, tb.ExecRepo) },
		"forget":        tb.callForgetTool,
		"verifyReceipt": tb.callVerifyReceiptTool,
		"fund":          func(ctx context.Context, raw json.RawMessage) (any, error) { return callTypedTool(ctx, raw, tb.ExecFund) },
		"doctor":        func(ctx context.Context, raw json.RawMessage) (any, error) { return callTypedTool(ctx, raw, tb.ExecDoctorWithInput) },
		"peers":         func(ctx context.Context, raw json.RawMessage) (any, error) { return callTypedTool(ctx, raw, tb.ExecPeersWithInput) },
		"handle":        func(ctx context.Context, raw json.RawMessage) (any, error) { return callTypedTool(ctx, raw, tb.ExecHandle) },
		"lineage":       func(ctx context.Context, raw json.RawMessage) (any, error) { return callTypedTool(ctx, raw, tb.ExecLineage) },
		"catchUp":       func(ctx context.Context, raw json.RawMessage) (any, error) { return callTypedTool(ctx, raw, tb.ExecCatchUp) },
		"anchor":        tb.callAnchorTool,
		"prove":         tb.callProveTool,
		"borgGroup":     func(ctx context.Context, raw json.RawMessage) (any, error) { return callTypedTool(ctx, raw, tb.ExecBorgGroupCtx) },
		"exportPack":    tb.callExportPackTool,
		"authorize":     tb.callAuthorizeTool,
		"status":        func(ctx context.Context, _ json.RawMessage) (any, error) { return BuildStatus(ctx, tb.mem), nil },
		"provisionClearance": func(ctx context.Context, raw json.RawMessage) (any, error) {
			return callTypedTool(ctx, raw, tb.ExecProvisionClearance)
		},
		"rotateLattice":       func(ctx context.Context, raw json.RawMessage) (any, error) { return callTypedTool(ctx, raw, tb.ExecRotateLattice) },
		"_app_network_profile": func(ctx context.Context, _ json.RawMessage) (any, error) { return tb.BuildNetworkProfile(ctx), nil },
		"_app_switch_network":  func(ctx context.Context, raw json.RawMessage) (any, error) { return callTypedTool(ctx, raw, tb.ExecSwitchNetwork) },
		"_app_update_spendguard": func(ctx context.Context, raw json.RawMessage) (any, error) {
			return callTypedTool(ctx, raw, tb.ExecUpdateSpendGuard)
		},
		"_app_list_approvals": func(ctx context.Context, _ json.RawMessage) (any, error) {
			return tb.ExecListApprovals(ctx)
		},
		"_app_decide_approval": func(ctx context.Context, raw json.RawMessage) (any, error) {
			return callTypedTool(ctx, raw, tb.ExecDecideApproval)
		},
		"_app_contradict": func(ctx context.Context, raw json.RawMessage) (any, error) {
			return callTypedTool(ctx, raw, tb.ExecFeedbackContradicts)
		},
	}
}

// Call executes any tool by name from raw JSON args (used identically by HTTP /v1/tools/{name} and CLI).
func (tb *Toolbox) Call(ctx context.Context, name string, rawArgs json.RawMessage) (any, error) {
	cc := CallerContextFor(ctx, policy.Principal{})
	if !tb.IsAllowedTool(name) && !cc.IsOperator {
		return nil, fmt.Errorf("%w: tool %q is disabled under profile %q (set NEKTAR_TOOL_PROFILE=operator to enable)", errToolForbidden, name, tb.profile)
	}
	if len(rawArgs) == 0 {
		rawArgs = json.RawMessage(`{}`)
	}
	fn, ok := tb.toolHandlers()[name]
	if !ok {
		return nil, fmt.Errorf("unknown tool %q", name)
	}
	return fn(ctx, rawArgs)
}
