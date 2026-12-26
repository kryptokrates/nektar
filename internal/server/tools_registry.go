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
	"github.com/kryptokrates/nektar-core/discovery"
	"github.com/kryptokrates/nektar-core/hub"
	"github.com/kryptokrates/nektar/internal/judge"
	"github.com/kryptokrates/nektar/internal/policy"
	"github.com/kryptokrates/nektar/internal/server/marketsvc"
	"github.com/kryptokrates/nektar/internal/verdictstore"

	"github.com/kryptokrates/nektar-core/sysutil"
)

// isValidToolProfile reports whether profile is a recognized server tool profile.
func isValidToolProfile(profile string) bool {
	switch strings.ToLower(strings.TrimSpace(profile)) {
	case "strict-readonly", "readonly", "verify-only", "judge", "operator", "agent", "memory":
		return true
	default:
		return false
	}
}

// isReadOnlyLedgerAction reports whether a ledger sub-action is permitted under strict-readonly profile.
func isReadOnlyLedgerAction(act string) bool {
	switch strings.ToLower(strings.TrimSpace(act)) {
	case "", "list", "status", "schema", "state", "transitions", "export_zip", "instance_dag", "get_domains", "discover_offers", "offer_manifest", "list_mounts":
		return true
	default:
		return false
	}
}

// ToolSpec describes one unified tool exposed across MCP, POST /v1/tools/{name}, and GET /v1/tools.
type ToolSpec struct {
	Name        string `json:"name"`
	Profile     string `json:"profile"` // memory | agent | operator
	Description string `json:"description"`
}

// Toolbox is the single source of truth backing MCP stdio/HTTP and REST /v1/tools/{name}.
type Toolbox struct {
	mem               *judge.Service
	disc              *discovery.Service
	hubNode           *hub.Node
	verdictStore      *verdictstore.Store
	watchdog          *autonomy.Watchdog
	backupMgr         *backup.Manager
	profile           string // "judge" (5 Glass Wall tools default) | "strict-readonly" | "memory" | "agent" | "operator"
	httpClient        *http.Client
	dataDir           string
	sessionAudit      *bstack.SessionAuditWriter
	ensureOfferTunnel func(hubURL string)
	freshness         *freshnessManager
	market            *marketsvc.Engine
	companionVerify   func(ctx context.Context, tok string) *judge.ReceiptVerification
	mu                sync.RWMutex
}

func NewToolbox(mem *judge.Service, disc *discovery.Service, hubNode *hub.Node, profile string) *Toolbox {
	if profile == "" {
		profile = "judge"
	}
	netName := ""
	if mem != nil && mem.Chain() != nil {
		netName = mem.Chain().Network()
	}
	prof := strings.ToLower(strings.TrimSpace(profile))
	return &Toolbox{
		mem:        mem,
		disc:       disc,
		hubNode:    hubNode,
		profile:    prof,
		httpClient: sysutil.SafeHTTPClientForNetwork(netName, 15*time.Second),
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

// SetFreshness attaches the App's freshness watcher & cache for MCP verify parity.
func (tb *Toolbox) SetFreshness(fm *freshnessManager) {
	if tb == nil {
		return
	}
	tb.mu.Lock()
	tb.freshness = fm
	tb.mu.Unlock()
}

func (tb *Toolbox) currentFreshness() *freshnessManager {
	if tb == nil {
		return nil
	}
	tb.mu.RLock()
	fm := tb.freshness
	tb.mu.RUnlock()
	return fm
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

// IsStrictReadOnly reports whether this toolbox enforces read-only tool access.
func (tb *Toolbox) IsStrictReadOnly() bool {
	if tb == nil {
		return true
	}
	switch tb.profile {
	case "strict-readonly", "readonly", "verify-only":
		return true
	default:
		return false
	}
}

// EnforceToolAllowed checks that tool name is permitted under the active profile (fail-closed).
func (tb *Toolbox) EnforceToolAllowed(name string) error {
	if tb == nil || !tb.IsAllowedTool(name) {
		prof := ""
		if tb != nil {
			prof = tb.profile
		}
		return fmt.Errorf("%w: tool %q is disabled under profile %q", errToolForbidden, name, prof)
	}
	return nil
}

// EnforceLedgerActionAllowed rejects mutating ledger actions under strict-readonly profile.
func (tb *Toolbox) EnforceLedgerActionAllowed(act string) error {
	if tb == nil || !isValidToolProfile(tb.profile) {
		return fmt.Errorf("%w: invalid tool profile", errToolForbidden)
	}
	if tb.IsStrictReadOnly() && !isReadOnlyLedgerAction(act) {
		return fmt.Errorf("%w: ledger action %q is disabled under strict-readonly profile", errToolForbidden, act)
	}
	return nil
}

// SetVerdictStore attaches the lean Formal Rules & Paid Verdict Store to Toolbox.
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
// (`judge` = 3 Rules tools default; `strict-readonly` = 3; `operator` = 7).
func (tb *Toolbox) ListTools() []ToolSpec {
	judgeReadOnly := []ToolSpec{
		{Name: "rules", Profile: "strict-readonly", Description: "Read-only Rules list, schema, state, transition audit history, and scoped JSON Rules snapshot export."},
		{Name: "adjudicate", Profile: "strict-readonly", Description: "Run deterministic Rules adjudication emitting PROVEN, DENIED, or UNPROVABLE."},
		{Name: "verify", Profile: "strict-readonly", Description: "Verify nektarr1.* / nektarp1.* tokens, PR proof Markdown, .receipt.json AuditBundles, or signed nektar-lawbook/json snapshots offline."},
	}
	judgeCore := []ToolSpec{
		{Name: "rules", Profile: "judge", Description: "List and inspect Policy Graph Rules, author deterministic facts and Mangle rules across Access Levels, or export scoped JSON Rules snapshots."},
		{Name: "adjudicate", Profile: "judge", Description: "Run deterministic Rules adjudication emitting PROVEN, DENIED, or UNPROVABLE with an offline-verifiable receiptToken."},
		{Name: "verify", Profile: "judge", Description: "Verify nektarr1.* / nektarp1.* tokens (from both Rules and Memory spaces), PR proof Markdown, .receipt.json bundles, or signed JSON Rules snapshots offline."},
	}
	extended := []ToolSpec{
		{Name: "network", Profile: "operator", Description: "Discover peers & BRC-180 Hubs, join/leave Hubs, or claim/show/resolve <handle>@nektar.run identities."},
		{Name: "node", Profile: "operator", Description: "Inspect active network profile, wallet balance, SpendGuard limits, funding/faucet, approvals, or run node health diagnostics."},
	}
	opOnly := []ToolSpec{
		{Name: "security", Profile: "operator", Description: "Manage BRC-369 Borg encryption groups, CLKA clearances, lattice epoch rotation, and PolicyDAG authorization."},
		{Name: "market", Profile: "operator", Description: "1bsv Fragment & Epoch KeyRing Market: publish, retract (L1 kill-switch), discover, buy, Wanted bounties, reclaim, and money-flow history."},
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

// IsAllowedTool reports whether tool name is advertised in ListTools() under the active tool profile.
func (tb *Toolbox) IsAllowedTool(name string) bool {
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
		// 3 Rules core tools (`judge` default profile):
		"rules":      tb.callRulesTool,
		"adjudicate": tb.callAdjudicateTool,
		"verify": func(ctx context.Context, raw json.RawMessage) (any, error) {
			return callTypedTool(ctx, raw, tb.ExecVerifyJudge)
		},
		// Extended operator tools (`NEKTAR_TOOL_PROFILE=operator`):
		"network": func(ctx context.Context, raw json.RawMessage) (any, error) {
			return callTypedTool(ctx, raw, tb.ExecNetworkMECE)
		},
		"node": func(ctx context.Context, raw json.RawMessage) (any, error) {
			return callTypedTool(ctx, raw, tb.ExecNodeMECE)
		},
		"security": func(ctx context.Context, raw json.RawMessage) (any, error) {
			return callTypedTool(ctx, raw, tb.ExecSecurityMECE)
		},
		"handle": func(ctx context.Context, raw json.RawMessage) (any, error) {
			return callTypedTool(ctx, raw, tb.ExecHandle)
		},
		"market": func(ctx context.Context, raw json.RawMessage) (any, error) {
			return callTypedTool(ctx, raw, tb.ExecMarketMCP)
		},
	}
}

// Call executes any tool by name from raw JSON args (used identically by HTTP /v1/tools/{name} and CLI).
func (tb *Toolbox) Call(ctx context.Context, name string, rawArgs json.RawMessage) (any, error) {
	if !isValidToolProfile(tb.profile) {
		return nil, fmt.Errorf("%w: unsupported tool profile %q (fail-closed)", errToolForbidden, tb.profile)
	}
	cc := CallerContextFor(ctx, policy.Principal{})
	if tb.IsStrictReadOnly() && !tb.IsAllowedTool(name) {
		return nil, fmt.Errorf("%w: tool %q is disabled under profile %q", errToolForbidden, name, tb.profile)
	}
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
