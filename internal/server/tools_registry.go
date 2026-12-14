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
	"github.com/kryptokrates/nektar/internal/capmanifest"
	"github.com/kryptokrates/nektar/internal/core"
	"github.com/kryptokrates/nektar/internal/discovery"
	"github.com/kryptokrates/nektar/internal/hub"
	"github.com/kryptokrates/nektar/internal/memory"
	"github.com/kryptokrates/nektar/internal/policy"
	"github.com/kryptokrates/nektar/internal/verdictstore"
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
	verdictStore  *verdictstore.Store
	watchdog      *autonomy.Watchdog
	backupMgr     *backup.Manager
	xray          *XRayTracker
	profile       string // "judge" (5 Glass Wall tools default) | "strict-readonly" | "memory" | "agent" | "operator"
	capEnforcer   *capmanifest.Enforcer
	httpClient    *http.Client
	dataDir       string
	sessionAudit  *bstack.SessionAuditWriter
	mu            sync.RWMutex
	onAccessAudit func(AccessAuditEntry)
}

func NewToolbox(mem *memory.Service, disc *discovery.Service, hubNode *hub.Node, profile string) *Toolbox {
	if profile == "" {
		profile = "judge"
	}
	netName := ""
	if mem != nil && mem.Chain() != nil {
		netName = mem.Chain().Network()
	}
	prof := strings.ToLower(strings.TrimSpace(profile))
	var capEnf *capmanifest.Enforcer
	if m, pin, mErr := capmanifest.BuiltinManifestForProfile(prof); mErr == nil {
		capEnf, _ = capmanifest.NewEnforcer(m, pin)
	}
	return &Toolbox{
		mem:         mem,
		disc:        disc,
		hubNode:     hubNode,
		xray:        newXRayTracker(),
		profile:     prof,
		capEnforcer: capEnf,
		httpClient:  core.SafeHTTPClientForNetwork(netName, 15*time.Second),
	}
}

func (tb *Toolbox) Profile() string { return tb.profile }

// CapabilityEnforcer returns the active build-pinned BRC-179 enforcer.
func (tb *Toolbox) CapabilityEnforcer() *capmanifest.Enforcer {
	if tb == nil {
		return nil
	}
	tb.mu.RLock()
	e := tb.capEnforcer
	tb.mu.RUnlock()
	return e
}

// SetCapabilityEnforcer attaches an explicitly verified BRC-179 enforcer to Toolbox.
func (tb *Toolbox) SetCapabilityEnforcer(e *capmanifest.Enforcer) {
	if tb == nil {
		return
	}
	tb.mu.Lock()
	tb.capEnforcer = e
	tb.mu.Unlock()
}

// EnforceCapability runs the fail-closed BRC-179 §11 capability gate BEFORE caller auth or work.
func (tb *Toolbox) EnforceCapability(capID string) error {
	enf := tb.CapabilityEnforcer()
	if enf == nil {
		return fmt.Errorf("%w: %s: capability enforcer not initialized (fail-closed)", capmanifest.ErrCapabilityDenied, capID)
	}
	return enf.Enforce(capID)
}

// SetVerdictStore attaches the lean Formal Law Book & Paid Verdict Store to Toolbox.
func (tb *Toolbox) SetVerdictStore(vs *verdictstore.Store) {
	tb.mu.Lock()
	tb.verdictStore = vs
	tb.mu.Unlock()
}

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
// (`judge` = 5 Glass Wall Robot Judge tools default; `memory` = 5 legacy tools; `agent` = 7; `operator` = 9).
func (tb *Toolbox) ListTools() []ToolSpec {
	judgeCore := []ToolSpec{
		{Name: "assert_fact", Profile: "judge", Description: "Commit strict ground Mangle atoms or typed CanonicalAssertions with transactional schema/consistency gates."},
		{Name: "commit_rule", Profile: "judge", Description: "Commit stratified Horn clauses or v2 PolicyDAG rules with conflict and monotonicity checks."},
		{Name: "adjudicate", Profile: "judge", Description: "Run pure keyless CLKA/GGM Robot Judge adjudication emitting PROVEN, DENIED, or UNPROVABLE."},
		{Name: "verify", Profile: "judge", Description: "Verify .receipt.json AuditBundles, nektarr1.* tokens, or signed .zip Law Book archives offline."},
		{Name: "ledger", Profile: "judge", Description: "Inspect Law Book roots, AdjudicationTransition chains, GGM KeyRings, .zip export, and L1 NektarAutomaton covenants."},
	}
	legacyMem := []ToolSpec{
		{Name: "recall", Profile: "memory", Description: "Search ledgers using deterministic lexical recall, time-travel, or Knowledge DAG lineage."},
		{Name: "remember", Profile: "memory", Description: "Save, update, supersede, or contradict a provenance-signed record."},
		{Name: "groundedAnswer", Profile: "memory", Description: "Verify claims against recalled fragments (exact + Google Mangle Datalog) and issue a signed nektarr1.* receipt."},
		{Name: "verify", Profile: "memory", Description: "Verify any receipt (nektarr1.*) or generate standalone .receipt.json / SPV / MMR / selective-disclosure proofs."},
		{Name: "memory", Profile: "memory", Description: "Manage Git-versioned ledgers, anchoring, shredding, and archive export/import."},
	}
	extended := []ToolSpec{
		{Name: "network", Profile: "agent", Description: "Discover peers & BRC-180 Hubs, join/leave Hubs, or claim/show/resolve <handle>@nektar.run identities."},
		{Name: "node", Profile: "agent", Description: "Inspect active network profile, wallet balance, SpendGuard limits, funding/faucet, approvals, or run node health diagnostics."},
	}
	opOnly := []ToolSpec{
		{Name: "security", Profile: "operator", Description: "Manage BRC-369 Borg encryption groups, CLKA clearances, lattice epoch rotation, and PolicyDAG authorization."},
		{Name: "store", Profile: "operator", Description: "Formal Law Book & Paid Verdict Store (DisclosureSale + BRC-369 + BRC-105)."},
	}
	switch tb.profile {
	case "judge":
		return judgeCore
	case "memory":
		return legacyMem
	case "agent":
		return append(append([]ToolSpec(nil), legacyMem...), extended...)
	default: // "operator"
		out := append([]ToolSpec(nil), judgeCore...)
		out = append(out, extended...)
		out = append(out, opOnly...)
		return out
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
		// 5 Glass Wall Robot Judge Governor tools (`judge` default profile) + `store`:
		"assert_fact": tb.callAssertFactTool,
		"commit_rule": tb.callCommitRuleTool,
		"adjudicate":  tb.callAdjudicateTool,
		"ledger":      tb.callLedgerTool,
		"store":       tb.callStoreTool,
		// Legacy MECE tools + shared verify/network/node/security:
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
	// BRC-179 §11: enforce declared MCP tool capabilities BEFORE caller auth or work!
	if enf := tb.CapabilityEnforcer(); enf != nil && enf.Manifest() != nil {
		capID := capmanifest.MCPToolCapability(name)
		if _, declared := enf.Manifest().Lookup(capID); declared {
			if err := enf.Enforce(capID); err != nil {
				return nil, fmt.Errorf("%w: %w", errToolForbidden, err)
			}
		}
	}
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
