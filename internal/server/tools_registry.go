package server

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/kryptokrates/nektar-core/autonomy"
	"github.com/kryptokrates/nektar-core/backup"
	"github.com/kryptokrates/nektar-core/bstack"
	"github.com/kryptokrates/nektar/internal/capmanifest"
	"github.com/kryptokrates/nektar-core/core"
	"github.com/kryptokrates/nektar-core/discovery"
	"github.com/kryptokrates/nektar-core/hub"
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
	dataDir           string
	sessionAudit      *bstack.SessionAuditWriter
	ensureOfferTunnel func(hubURL string)
	companionVerify   func(ctx context.Context, tok string) *memory.ReceiptVerification
	mu                sync.RWMutex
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

// SetEnsureOfferTunnel attaches the App reverse-tunnel activator so MCP publish_offer / deploy_rulebook
// immediately open an outbound SSE tunnel when TunnelMode is enabled.
func (tb *Toolbox) SetEnsureOfferTunnel(fn func(hubURL string)) {
	if tb == nil {
		return
	}
	tb.mu.Lock()
	tb.ensureOfferTunnel = fn
	tb.mu.Unlock()
}

func (tb *Toolbox) triggerOfferTunnel(hubURL string) {
	if tb == nil || strings.TrimSpace(hubURL) == "" {
		return
	}
	tb.mu.RLock()
	fn := tb.ensureOfferTunnel
	tb.mu.RUnlock()
	if fn != nil {
		fn(hubURL)
	}
}

func (tb *Toolbox) defaultHubTargets() []string {
	var raw []string
	if tb != nil && tb.disc != nil {
		raw = append(raw, tb.disc.ActiveHosts()...)
	}
	if len(raw) == 0 {
		netName := "testnet"
		if tb != nil && tb.mem != nil && tb.mem.Chain() != nil {
			switch strings.ToLower(strings.TrimSpace(tb.mem.Chain().Network())) {
			case "main", "mainnet":
				netName = "main"
			}
		}
		if netName == "main" {
			raw = []string{"https://overlay.nektar.run", "https://overlay2.nektar.run"}
		} else {
			raw = []string{"https://testnet.nektar.run"}
		}
	}
	seen := make(map[string]struct{}, len(raw))
	out := make([]string, 0, len(raw))
	for _, u := range raw {
		norm, ok := normalizeHubOriginURL(u)
		if !ok {
			continue
		}
		if _, dup := seen[norm]; dup {
			continue
		}
		seen[norm] = struct{}{}
		out = append(out, norm)
	}
	return out
}

func (tb *Toolbox) defaultPrimaryHubURL() string {
	targets := tb.defaultHubTargets()
	if len(targets) == 0 {
		return ""
	}
	return targets[0]
}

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

// ListTools returns the canonical catalog visible to the active MCP tool profile
// (`judge` = 5 Glass Wall Robot Judge tools default; `strict-readonly` = 3; `operator` = 9).
func (tb *Toolbox) ListTools() []ToolSpec {
	judgeReadOnly := []ToolSpec{
		{Name: "adjudicate", Profile: "strict-readonly", Description: "Run pure keyless CLKA/GGM Robot Judge adjudication emitting PROVEN, DENIED, or UNPROVABLE."},
		{Name: "verify", Profile: "strict-readonly", Description: "Verify .receipt.json AuditBundles, nektarr1.* tokens, or signed .zip Law Book archives offline."},
		{Name: "ledger", Profile: "strict-readonly", Description: "Read-only Law Book roots, AdjudicationTransition chains, .zip export, and InstanceDAG export."},
	}
	judgeCore := []ToolSpec{
		{Name: "assert_fact", Profile: "judge", Description: "Commit strict ground Mangle atoms or typed CanonicalAssertions with transactional schema/consistency gates."},
		{Name: "commit_rule", Profile: "judge", Description: "Commit stratified Horn clauses or v2 PolicyDAG rules with conflict and monotonicity checks."},
		{Name: "adjudicate", Profile: "judge", Description: "Run pure keyless CLKA/GGM Robot Judge adjudication emitting PROVEN, DENIED, or UNPROVABLE."},
		{Name: "verify", Profile: "judge", Description: "Verify .receipt.json AuditBundles, nektarr1.* tokens, or signed .zip Law Book archives offline."},
		{Name: "ledger", Profile: "judge", Description: "Inspect Law Book roots, AdjudicationTransition chains, GGM KeyRings, .zip export, and L1 NektarAutomaton covenants."},
	}
	extended := []ToolSpec{
		{Name: "network", Profile: "operator", Description: "Discover peers & BRC-180 Hubs, join/leave Hubs, or claim/show/resolve <handle>@nektar.run identities."},
		{Name: "node", Profile: "operator", Description: "Inspect active network profile, wallet balance, SpendGuard limits, funding/faucet, approvals, or run node health diagnostics."},
	}
	opOnly := []ToolSpec{
		{Name: "security", Profile: "operator", Description: "Manage BRC-369 Borg encryption groups, CLKA clearances, lattice epoch rotation, and PolicyDAG authorization."},
		{Name: "store", Profile: "operator", Description: "Formal Law Book & Paid Verdict Store (DisclosureSale + BRC-369 + BRC-105)."},
	}
	switch tb.profile {
	case "strict-readonly", "readonly", "verify-only":
		return judgeReadOnly
	case "judge":
		return judgeCore
	case "operator", "agent", "memory":
		out := append([]ToolSpec(nil), judgeCore...)
		out = append(out, extended...)
		out = append(out, opOnly...)
		return out
	default:
		// Fail closed on unknown profile strings.
		return nil
	}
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
		// 5 Glass Wall Robot Judge Governor tools (`judge` default profile):
		"assert_fact": tb.callAssertFactTool,
		"commit_rule": tb.callCommitRuleTool,
		"adjudicate":  tb.callAdjudicateTool,
		"verify":      func(ctx context.Context, raw json.RawMessage) (any, error) { return callTypedTool(ctx, raw, tb.ExecVerifyJudge) },
		"ledger":      tb.callLedgerTool,
		// Extended operator tools (`NEKTAR_TOOL_PROFILE=operator`):
		"network":  func(ctx context.Context, raw json.RawMessage) (any, error) { return callTypedTool(ctx, raw, tb.ExecNetworkMECE) },
		"node":     func(ctx context.Context, raw json.RawMessage) (any, error) { return callTypedTool(ctx, raw, tb.ExecNodeMECE) },
		"security": func(ctx context.Context, raw json.RawMessage) (any, error) { return callTypedTool(ctx, raw, tb.ExecSecurityMECE) },
		"store":    tb.callStoreTool,
		// Internal console helpers:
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
	}
}

// Call executes any tool by name from raw JSON args (used identically by HTTP /v1/tools/{name} and CLI).
func (tb *Toolbox) Call(ctx context.Context, name string, rawArgs json.RawMessage) (any, error) {
	// BRC-179 §11: enforce declared MCP tool capabilities BEFORE caller auth or work!
	if !strings.HasPrefix(name, "_app_") {
		enf := tb.CapabilityEnforcer()
		if enf == nil || enf.Manifest() == nil {
			return nil, fmt.Errorf("%w: %w: capability enforcer not initialized (fail-closed)", errToolForbidden, capmanifest.ErrCapabilityDenied)
		}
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
