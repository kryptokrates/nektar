package server

import (
	"context"
	"embed"
	"encoding/json"
	"io/fs"
	"net/http"
	"os"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/lightwebinc/bcommon/payee"
	"github.com/lightwebinc/bstore/auth104"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	"golang.org/x/sync/singleflight"

	"github.com/kryptokrates/nektar/internal/autonomy"
	"github.com/kryptokrates/nektar/internal/backup"
	"github.com/kryptokrates/nektar/internal/bstack"
	"github.com/kryptokrates/nektar/internal/contracts"
	"github.com/kryptokrates/nektar/internal/core"
	"github.com/kryptokrates/nektar/internal/discovery"
	"github.com/kryptokrates/nektar/internal/extract"
	"github.com/kryptokrates/nektar/internal/hub"
	"github.com/kryptokrates/nektar/internal/market"
	"github.com/kryptokrates/nektar/internal/memory"
	"github.com/kryptokrates/nektar/internal/policy"
	"github.com/kryptokrates/nektar/internal/reasoning"
	"github.com/kryptokrates/nektar/internal/telemetry"
)

//go:embed all:ui_dist
var uiDistFS embed.FS

// Config configures the unified v0.1 HTTP / MCP / A2A / L0-Proxy / Dashboard / Hub / Workflows server.
type Config struct {
	ListenAddr        string
	PublicURL         string
	DataDir           string            // explicit runtime data directory (injected from CLI/config)
	APIToken            string            // optional HTTP/agent bearer token (Level 0: Shareable / Market)
	DockToken           string            // optional local docked-app bearer token (Level 25: My AI Apps; Level 80 when Vault unlocked)
	OperatorToken       string            // optional higher-privilege operator token (Level 100: approvals/policies/hosts/Only Me)
	OperatorPubKey      string            // optional BRC-104 compressed secp256k1 operator pubkey (NEKTAR_OPERATOR_PUBKEY)
	AllowedAgentPubKeys []string          // optional BRC-104 compressed secp256k1 agent pubkeys (NEKTAR_ALLOWED_AGENT_PUBKEYS)
	ToolProfile         string            // memory | agent | operator (default memory; agent when EnableMarket)
	ToolPrices          map[string]uint64 // optional BRC-105/402 satoshi price per route/tool name
	Hub                 *hub.Node         // optional co-process LightBSV overlay host (served on bare OverlayOrigin)
	OverlayOrigin       string            // bare origin of co-process or domain overlay host (e.g. http://127.0.0.1:18421 or https://overlay.example.com)
	Discovery           *discovery.Service
	Broker              *market.Broker
	Watchdog            *autonomy.Watchdog     // optional SNTP clock-skew & spend anomaly safety watchdog
	Backup              *backup.Manager        // optional scheduled encrypted state backup manager
	WorkflowClient      *market.WorkflowClient // active embedded go-workflows durable execution client
	WorkflowAdminURL    string
	LoopbackBRC100Auth  bool // allow direct bare-metal loopback browser sessions via local BRC-100 wallet (never set for remote/container/explicit-token deployments)
	EnableMarket        bool // opt-in flag to enable manual Capsule market/hub tools (disabled by default)
	DenyList            *policy.DenyList
	HTTPClient          *http.Client
}

type pairTicket struct {
	isOperator bool
	createdAt  time.Time
	expires    time.Time
}

type browserSession struct {
	isOperator bool
	createdAt  time.Time
	expiresAt  time.Time
}

type cachedReceiptVerdict struct {
	verdict      string
	anchoredRecs int
}

type stateCacheKey struct {
	baseURL    string
	busSeq     int64
	dashGen    int64
	hasWF      bool
	isOperator bool
}

// App bundles all Nektar v0.1 HTTP interfaces into one net/http Handler.
type App struct {
	mem            *memory.Service
	mkt            *market.Engine
	broker         *market.Broker
	disc           *discovery.Service
	watchdog       *autonomy.Watchdog
	backupMgr      *backup.Manager
	toolbox        *Toolbox
	graceQueue     *extract.GraceQueue
	mcpSrv         *mcp.Server
	mcpMu          sync.Mutex
	clientMCPSrvs  map[string]*mcp.Server
	priorMCPSrvs   []*mcp.Server
	cfg            Config
	startedAt  time.Time
	httpClient *http.Client
	denyList   *policy.DenyList
	sponsor        *sponsorBreaker
	handler        http.Handler

	evMu   sync.Mutex
	evSubs map[chan []byte]struct{}

	feedMu       sync.Mutex
	feedSubs     map[string]map[chan shardFeedFrame]struct{}
	feedSubCount int
	feedTicketMu sync.Mutex
	feedTickets  map[string]feedStreamTicket

	rcpVerdictCache *ttlCache[string, cachedReceiptVerdict]
	stateSF         singleflight.Group
	stateCache      *ttlCache[stateCacheKey, map[string]any]
	claimableCache  *ttlCache[string, []ClaimableMatch]

	metricsSF    singleflight.Group
	metricsCache *ttlCache[string, []byte]
	tel          *telemetry.Collector

	pairMu    sync.Mutex
	pairCodes map[string]pairTicket

	sessMu   sync.Mutex
	sessions map[string]browserSession

	brcProbeMu sync.Mutex
	brcProbeAt time.Time

	secMu sync.Mutex

	verifyRateMu        sync.Mutex
	verifyRateIPs       map[string][]int64
	verifyRateLastPrune int64
	verifySem           chan struct{}

	faucetMu        sync.Mutex
	faucetIPs       map[string][]int64
	faucetLastPrune int64

	oauthRegMu        sync.Mutex
	oauthRegIPs       map[string][]int64
	oauthRegLastPrune int64

	oauthMu      sync.Mutex
	oauthClients map[string]oauthClient
	oauthCodes   map[string]oauthCode
	oauthTokens  map[string]oauthAccessToken

	ttfvMs      atomic.Int64
	verifyViews atomic.Int64
	dashGen     atomic.Int64

	stopCh    chan struct{}
	closeOnce sync.Once
	bgMu      sync.Mutex
	bgCtx     context.Context
	bgCancel  context.CancelFunc
	bgWG      sync.WaitGroup
	closed    bool

	workflowMu      sync.RWMutex
	workflowAliveFn func() bool

	auth104      *auth104.Server
	payMu        sync.Mutex
	payeeClaims  *payee.Claims
	sessionAudit *bstack.SessionAuditWriter
}

func appNetworkName(mem *memory.Service) string {
	if mem != nil && mem.Chain() != nil && mem.Chain().Network() != "" {
		return mem.Chain().Network()
	}
	return "memory"
}

func resolveAppHTTPClient(mem *memory.Service, cfg Config) *http.Client {
	if cfg.HTTPClient != nil {
		return cfg.HTTPClient
	}
	return core.SafeHTTPClientForNetwork(appNetworkName(mem), 60*time.Second)
}

func (a *App) attachMemoryEventBridge(mem *memory.Service) {
	if mem == nil {
		return
	}
	mem.SetOnSupersede(func(ev memory.SupersessionEvent) {
		a.BroadcastShardFeedEvent(ev.Shard, "fragment_superseded", ev)
	})
	bus := mem.EventBus()
	if bus == nil {
		return
	}
	sub := bus.Subscribe([]string{
		"shard:*",
		"deal:*",
		"hub:*",
		"fabric:*",
		"chain:*",
		"anchor:*",
		"wallet:*",
		"system:*",
	}, 64)
	a.goBackground(func(bCtx context.Context) {
		defer sub.Close()
		for {
			select {
			case <-bCtx.Done():
				return
			case ev, ok := <-sub.Events():
				if !ok {
					return
				}
				kind := ev.Kind
				if kind == "" {
					kind = "memory_updated"
				}
				if ev.Topic == "shard:"+memory.PersonalSpace {
					a.invalidateClientMCPServers()
				}
				if kind == "chain_reorg" || ev.Topic == "chain:reorg" {
					a.rcpVerdictCache.Clear()
					a.stateCache.Clear()
				}
				a.BroadcastDashboardEvent(kind)
			case _, ok := <-sub.Wake():
				if !ok {
					return
				}
				if sub.TakeGap() {
					a.BroadcastDashboardEvent("memory_updated")
				}
			}
		}
	})
}

// NewApp wires MCP Streamable HTTP, Unified Tools API, REST API, BRC-105/402 payment claims,
// Svelte 5 Dashboard (/state + /events + /pair), Hub, and Workflows.
func NewApp(mem *memory.Service, mkt *market.Engine, cfg Config) (*App, error) {
	hc := resolveAppHTTPClient(mem, cfg)
	disc := cfg.Discovery
	if disc == nil && cfg.Broker != nil {
		disc = cfg.Broker.Discovery()
	}
	if disc == nil {
		disc = discovery.New(mem, nil, nil)
	}
	bgCtx, bgCancel := context.WithCancel(context.Background())
	sessionAudit := bstack.NewSessionAuditWriter("session")
	toolProfile := strings.TrimSpace(cfg.ToolProfile)
	if toolProfile == "" {
		if cfg.EnableMarket {
			toolProfile = "agent"
		} else {
			toolProfile = "memory"
		}
	}
	tb := NewToolbox(mem, mkt, cfg.Broker, disc, cfg.Hub, toolProfile)
	tb.SetDataDir(cfg.DataDir)
	HardenDataDirSecretACLs(cfg.DataDir)
	tb.SetSessionAudit(sessionAudit)
	if mem != nil && mem.Chain() != nil && mem.Chain().SpendGuard() != nil {
		restoreSpendGuardLimitsFromKV(mem)
		mem.Chain().SpendGuard().SetAuditHook(func(ev core.SpendAuditEvent) {
			_, _ = sessionAudit.AppendEvent("spendguard", map[string]any{
				"op":           ev.Op,
				"resId":        ev.ResID,
				"txid":         ev.TxID,
				"spendSats":    ev.SpendSats,
				"feeSats":      ev.FeeSats,
				"spentToday":   ev.SpentToday,
				"reservedSats": ev.ReservedSats,
			})
		})
	}
	wd := cfg.Watchdog
	if wd == nil && cfg.Broker != nil {
		wd = cfg.Broker.Watchdog()
	}
	if wd != nil {
		tb.SetWatchdog(wd)
	}
	if cfg.Backup != nil {
		tb.SetBackup(cfg.Backup)
	}
	dl := cfg.DenyList
	if dl == nil && cfg.Hub != nil {
		dl = cfg.Hub.DenyList()
	}
	if dl == nil {
		dl = policy.NewDenyListFromEnv(cfg.DataDir)
	}
	tel := telemetry.NewCollector(appNetworkName(mem))
	if cfg.Broker != nil {
		cfg.Broker.SetTelemetry(tel)
	}
	if cfg.Hub != nil {
		cfg.Hub.SetTelemetry(tel)
	}
	graceQ := extract.NewGraceQueue(extract.AutoCaptureUndoGraceWindow)
	if mem != nil {
		mem.SetAnchorHoldCheck(graceQ.IsNoteHeldFromAnchor)
	}
	app := &App{
		mem:        mem,
		mkt:        mkt,
		broker:     cfg.Broker,
		disc:       disc,
		watchdog:   wd,
		backupMgr:  cfg.Backup,
		toolbox:    tb,
		graceQueue: graceQ,
		mcpSrv:     NewMCPServerWithToolbox(tb),
		clientMCPSrvs: make(map[string]*mcp.Server),
		cfg:        cfg,
		startedAt:  time.Now(),
		httpClient: hc,
		denyList:   dl,
		sponsor:         newSponsorBreaker(),
		tel:             tel,
		evSubs:          make(map[chan []byte]struct{}),
		feedSubs:        make(map[string]map[chan shardFeedFrame]struct{}),
		feedTickets:     make(map[string]feedStreamTicket),
		rcpVerdictCache: newTTLCache[string, cachedReceiptVerdict](512),
		stateCache:      newTTLCache[stateCacheKey, map[string]any](8),
		claimableCache:  newTTLCache[string, []ClaimableMatch](16),
		metricsCache:    newTTLCache[string, []byte](4),
		pairCodes:       make(map[string]pairTicket),
		sessions:        make(map[string]browserSession),
		verifyRateIPs:   make(map[string][]int64),
		verifySem:       make(chan struct{}, max(runtime.GOMAXPROCS(0), 4)),
		faucetIPs:       make(map[string][]int64),
		oauthRegIPs:     make(map[string][]int64),
		oauthClients:    make(map[string]oauthClient),
		oauthCodes:      make(map[string]oauthCode),
		oauthTokens:     make(map[string]oauthAccessToken),
		stopCh:          make(chan struct{}),
		bgCtx:           bgCtx,
		bgCancel:        bgCancel,
		payeeClaims:     &payee.Claims{},
		sessionAudit:    sessionAudit,
	}
	if mem != nil && mem.Chain() != nil && mem.Chain().WalletInterface() != nil {
		if aSrv, aErr := auth104.New(bgCtx, auth104.Config{
			Wallet:     mem.Chain().WalletInterface(),
			ClientAddr: extractClientIP,
			Handshakes: auth104.Budget{Rate: 100, Burst: 200},
			PerAddress: auth104.Budget{Rate: 50, Burst: 100},
			Responses:  auth104.Budget{Rate: 250, Burst: 500},
		}); aErr == nil {
			app.auth104 = aSrv
		}
	}
	if tb != nil {
		tb.SetAccessAuditHook(app.recordAccessAudit)
	}
	if tb != nil && tb.activity != nil {
		tb.activity.SetOnActivity(func(_ string, _ bool) {
			app.BroadcastDashboardEvent("dock_activity")
		})
	}
	if cfg.Broker != nil {
		cfg.Broker.OnMarketTape(func(event string, ev market.MarketTapeEvent) {
			evCopy := ev
			app.BroadcastDashboardPayload(event, &evCopy)
		})
	}
	app.loadOAuthState()
	app.attachMemoryEventBridge(mem)
	app.handler = app.buildMux()
	return app, nil
}

func (a *App) Handler() http.Handler { return a.handler }
func (a *App) MCP() *mcp.Server      { return a.mcpSrv }
func (a *App) Toolbox() *Toolbox     { return a.toolbox }

// MCPForRequest resolves (and tracks) a client-tailored *mcp.Server so Streamable HTTP `/mcp`
// handshakes deliver Hook-Aware Tier-2 InitializeResult.Instructions while receiving live tool-list updates.
func (a *App) MCPForRequest(r *http.Request) *mcp.Server {
	if a == nil {
		return nil
	}
	var cid string
	if r != nil {
		if auth, ok := CallerAuthFromContext(r.Context()); ok && auth.DockClientID != "" {
			cid = normalizeDockClientID(auth.DockClientID)
		}
		if cid == "" {
			cid = normalizeDockClientID(r.Header.Get("X-Nektar-Client"))
		}
	}
	if cid == "" {
		return a.mcpSrv
	}
	a.mcpMu.Lock()
	if existing, ok := a.clientMCPSrvs[cid]; ok && existing != nil {
		a.mcpMu.Unlock()
		return existing
	}
	a.mcpMu.Unlock()

	srv := NewMCPServerForClient(a.toolbox, cid)
	a.mcpMu.Lock()
	if a.clientMCPSrvs == nil {
		a.clientMCPSrvs = make(map[string]*mcp.Server)
	}
	if existing, ok := a.clientMCPSrvs[cid]; ok && existing != nil {
		a.mcpMu.Unlock()
		return existing
	}
	a.clientMCPSrvs[cid] = srv
	a.mcpMu.Unlock()
	return srv
}

func (a *App) invalidateClientMCPServers() {
	if a == nil {
		return
	}
	a.mcpMu.Lock()
	for _, srv := range a.clientMCPSrvs {
		a.priorMCPSrvs = append(a.priorMCPSrvs, srv)
	}
	if len(a.priorMCPSrvs) > 32 {
		a.priorMCPSrvs = a.priorMCPSrvs[len(a.priorMCPSrvs)-32:]
	}
	clear(a.clientMCPSrvs)
	a.mcpMu.Unlock()
}

// NotifyMCPToolsListChanged broadcasts `notifications/tools/list_changed` across the default and
// client-scoped MCP servers whenever a DockGrant or Paused state changes in the daemon.
func (a *App) NotifyMCPToolsListChanged() {
	if a == nil || a.toolbox == nil {
		return
	}
	NotifyMCPServerToolsChanged(a.mcpSrv, a.toolbox)
	a.mcpMu.Lock()
	srvs := make([]*mcp.Server, 0, len(a.clientMCPSrvs)+len(a.priorMCPSrvs))
	srvs = append(srvs, a.priorMCPSrvs...)
	for _, srv := range a.clientMCPSrvs {
		srvs = append(srvs, srv)
		a.priorMCPSrvs = append(a.priorMCPSrvs, srv)
	}
	if len(a.priorMCPSrvs) > 32 {
		a.priorMCPSrvs = a.priorMCPSrvs[len(a.priorMCPSrvs)-32:]
	}
	clear(a.clientMCPSrvs)
	a.mcpMu.Unlock()
	for _, srv := range srvs {
		NotifyMCPServerToolsChanged(srv, a.toolbox)
	}
}

// Close wakes and disconnects active Dashboard SSE streams and drains tracked background goroutines.
func (a *App) Close() {
	a.closeOnce.Do(func() {
		a.bgMu.Lock()
		a.closed = true
		a.bgMu.Unlock()
		if a.bgCancel != nil {
			a.bgCancel()
		}
		if a.toolbox != nil {
			a.toolbox.CloseMDWatchers()
		}
		if a.stopCh != nil {
			close(a.stopCh)
		}
		a.bgWG.Wait()
	})
}

func (a *App) goBackground(fn func(ctx context.Context)) {
	a.bgMu.Lock()
	if a.closed {
		a.bgMu.Unlock()
		return
	}
	ctx := a.bgCtx
	if ctx == nil {
		ctx = context.Background()
	}
	a.bgWG.Add(1)
	a.bgMu.Unlock()
	go func() {
		defer a.bgWG.Done()
		fn(ctx)
	}()
}

// SetWorkflowClient attaches the active WorkflowClient and Admin URL after Broker/HTTP initialization.
func (a *App) SetWorkflowClient(wc *market.WorkflowClient, adminURL string) {
	a.workflowMu.Lock()
	a.cfg.WorkflowClient = wc
	if adminURL != "" {
		a.cfg.WorkflowAdminURL = adminURL
	}
	a.workflowMu.Unlock()
}

// SetWorkflowLiveness registers a liveness probe for the embedded go-workflows runtime.
func (a *App) SetWorkflowLiveness(aliveFn func() bool) {
	a.workflowMu.Lock()
	a.workflowAliveFn = aliveFn
	a.workflowMu.Unlock()
	if a.toolbox != nil {
		a.toolbox.SetWorkflowLiveness(aliveFn)
	}
}

func (a *App) workflowClient() *market.WorkflowClient {
	a.workflowMu.RLock()
	defer a.workflowMu.RUnlock()
	return a.cfg.WorkflowClient
}

func (a *App) workflowAdminURL() string {
	a.workflowMu.RLock()
	defer a.workflowMu.RUnlock()
	return a.cfg.WorkflowAdminURL
}

func (a *App) isWorkflowAlive() bool {
	a.workflowMu.RLock()
	fn := a.workflowAliveFn
	a.workflowMu.RUnlock()
	return fn == nil || fn()
}

type dashboardSSEFrame struct {
	Event string                  `json:"event"`
	Ts    int64                   `json:"ts"`
	Tape  *market.MarketTapeEvent `json:"tape,omitempty"`
}

// BroadcastDashboardEvent wakes connected Svelte Dashboard SSE subscribers immediately.
func (a *App) BroadcastDashboardEvent(kind string) {
	a.BroadcastDashboardPayload(kind, nil)
}

// BroadcastDashboardPayload pushes a typed live SSE frame (with optional market tape event) to dashboard subscribers.
func (a *App) BroadcastDashboardPayload(kind string, tape *market.MarketTapeEvent) {
	a.dashGen.Add(1)
	a.evMu.Lock()
	if len(a.evSubs) == 0 {
		a.evMu.Unlock()
		return
	}
	a.evMu.Unlock()
	raw, err := json.Marshal(dashboardSSEFrame{
		Event: kind,
		Ts:    time.Now().UnixMilli(),
		Tape:  tape,
	})
	if err != nil {
		return
	}
	a.evMu.Lock()
	for ch := range a.evSubs {
		select {
		case ch <- raw:
		default:
		}
	}
	a.evMu.Unlock()
}

// MarketEnabled reports whether opt-in market features are active on this server (false by default).
func (a *App) MarketEnabled() bool {
	return a != nil && a.cfg.EnableMarket
}

// BuildStatus computes the live node status payload shared by MCP, REST, and CLI.
func BuildStatus(ctx context.Context, mem *memory.Service, mkt *market.Engine) map[string]any {
	shards, _ := mem.ListUserShards() //nolint:contextcheck // memory.Service.ListUserShards has no context parameter
	addr, _ := mem.Chain().FundAddress()
	h, _ := mem.Chain().HeightCached(ctx)
	deals, _ := mem.DB().ListDeals(50) //nolint:contextcheck // store.DB.ListDeals has no context parameter
	var engDeals []market.DealState
	if mkt != nil {
		engDeals = mkt.ListDeals() //nolint:contextcheck // market.Engine.ListDeals has no ctx
	}
	spentToday, maxDay, maxFee, txCount := mem.Chain().SpendGuard().Stats()
	return map[string]any{
		"version":     "0.1.0",
		"runtime":     "go-single-binary",
		"network":     mem.Chain().Network(),
		"height":      h,
		"identityPub": mem.Chain().IdentityPubHex(),
		"fundAddress": addr,
		"balanceSats": mem.Chain().BalanceSats(), //nolint:contextcheck // chain.Port.BalanceSats has no context parameter
		"utxos":       mem.Chain().UTXOCount(),   //nolint:contextcheck // chain.Port.UTXOCount has no context parameter
		"spendGuard": map[string]any{
			"spentToday": spentToday,
			"maxPerDay":  maxDay,
			"maxFee":     maxFee,
			"txCount":    txCount,
		},
		"policyHash": mem.PolicyCommit().Hash, //nolint:contextcheck // memory.Service.PolicyCommit has no context parameter
		"shards":     shards,
		"contracts":  contracts.ListArtifacts(),
		"deals":      deals,
		"liveDeals":  engDeals,
		"truthNote":  reasoning.TruthNote,
	}
}

func resolveForwardedHost(r *http.Request) string {
	xfHost := strings.TrimSpace(r.Header.Get("X-Forwarded-Host"))
	if xfHost == "" {
		return ""
	}
	if first, _, ok := strings.Cut(xfHost, ","); ok {
		xfHost = strings.TrimSpace(first)
	}
	if isValidHostHeader(xfHost) {
		return xfHost
	}
	return ""
}

func requestBaseURL(r *http.Request) string {
	scheme := "http"
	if r.TLS != nil {
		scheme = "https"
	}
	host := r.Host
	if os.Getenv("NEKTAR_TRUST_PROXY") == "1" {
		if strings.EqualFold(strings.TrimSpace(r.Header.Get("X-Forwarded-Proto")), "https") {
			scheme = "https"
		}
		if xfHost := resolveForwardedHost(r); xfHost != "" {
			host = xfHost
		}
	}
	if !isValidHostHeader(host) {
		host = "127.0.0.1:18420"
	}
	return scheme + "://" + host
}

func serveEmbeddedIndex(w http.ResponseWriter, uiSub fs.FS) {
	b, err := fs.ReadFile(uiSub, "index.html")
	if err != nil {
		http.Error(w, "dashboard not built", http.StatusNotFound)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(b)
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}

func shortStr(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n]
}

func maxI64(a, b int64) int64 {
	if a > b {
		return a
	}
	return b
}
