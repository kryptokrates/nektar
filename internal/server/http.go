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

	"github.com/kryptokrates/nektar-core/autonomy"
	"github.com/kryptokrates/nektar-core/backup"
	"github.com/kryptokrates/nektar-core/bstack"
	"github.com/kryptokrates/nektar-core/buildinfo"
	"github.com/kryptokrates/nektar-core/chain"
	"github.com/kryptokrates/nektar/internal/capmanifest"
	"github.com/kryptokrates/nektar-core/contracts"
	"github.com/kryptokrates/nektar-core/core"
	"github.com/kryptokrates/nektar-core/discovery"
	"github.com/kryptokrates/nektar-core/hub"
	"github.com/kryptokrates/nektar/internal/memory"
	"github.com/kryptokrates/nektar/internal/policy"
	"github.com/kryptokrates/nektar/internal/reasoning"
	"github.com/kryptokrates/nektar-core/telemetry"
	"github.com/kryptokrates/nektar/internal/verdictstore"
)

//go:embed all:ui_dist
var uiDistFS embed.FS

// Config configures the unified HTTP / MCP / Dashboard / Hub server.
type Config struct {
	ListenAddr          string
	PublicURL           string
	DataDir             string            // explicit runtime data directory (injected from CLI/config)
	APIToken            string            // optional HTTP/agent bearer token (Level 0: Shareable)
	DockToken           string            // optional local client bearer token (Level 25: Private)
	OperatorToken       string            // optional higher-privilege operator token (Level 100: approvals/policies/hosts/Locked)
	OperatorPubKey      string            // optional BRC-104 compressed secp256k1 operator pubkey (NEKTAR_OPERATOR_PUBKEY)
	AllowedAgentPubKeys []string          // optional BRC-104 compressed secp256k1 agent pubkeys (NEKTAR_ALLOWED_AGENT_PUBKEYS)
	ToolProfile            string                // judge (default 5-tool Glass Wall) | strict-readonly | memory | agent | operator
	CapabilityEnforcer     *capmanifest.Enforcer // optional explicit build-pinned BRC-179 enforcer
	CapabilityManifestFile string                // optional on-disk BRC-179 manifest checked strictly against build pin
	ToolPrices             map[string]uint64     // optional BRC-105/402 satoshi price per route/tool name
	VerdictPriceSats    uint64            // optional BRC-105 pay-per-verdict price on POST /v1/adjudicate
	CheckoutHMACSecret  string            // optional enterprise fiat checkout HMAC secret for /v1/clearances & /v1/store
	Hub                 *hub.Node         // optional co-process LightBSV overlay host (served on bare OverlayOrigin)
	OverlayOrigin       string            // bare origin of co-process or domain overlay host (e.g. http://127.0.0.1:18421 or https://overlay.example.com)
	Discovery           *discovery.Service
	Watchdog            *autonomy.Watchdog // optional consensus clock-skew & spend anomaly safety watchdog
	Backup              *backup.Manager    // optional scheduled encrypted state backup manager
	SyncWorker          *memory.SyncWorker // optional multi-device real-time sync worker (auto-created when nil)
	LoopbackBRC100Auth  bool               // allow direct bare-metal loopback browser sessions via local BRC-100 wallet (never set for remote/container/explicit-token deployments)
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
	isOperator bool
}

// App bundles all Nektar HTTP interfaces into one net/http Handler.
type App struct {
	mem          *memory.Service
	disc         *discovery.Service
	verdictStore *verdictstore.Store
	watchdog     *autonomy.Watchdog
	backupMgr    *backup.Manager
	syncWorker   *memory.SyncWorker
	toolbox    *Toolbox
	mcpSrv     *mcp.Server
	cfg        Config
	startedAt  time.Time
	httpClient *http.Client
	denyList   *policy.DenyList
	sponsor    *sponsorBreaker
	handler    http.Handler

	evMu   sync.Mutex
	evSubs map[chan []byte]struct{}

	rcpVerdictCache *ttlCache[string, cachedReceiptVerdict]
	stateSF         singleflight.Group
	stateCache      *ttlCache[stateCacheKey, map[string]any]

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

	auth104      *auth104.Server
	payMu        sync.Mutex
	externalAdjudicateHandler      http.Handler
	externalAdjudicateBatchHandler http.Handler
	tunnelMu                       sync.Mutex
	offerTunnels                   map[string]context.CancelFunc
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
	bus := mem.EventBus()
	if bus == nil {
		return
	}
	sub := bus.Subscribe([]string{
		"shard:*",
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
// Dashboard (/state + /events + /pair), and Hub.
func NewApp(mem *memory.Service, cfg Config) (*App, error) {
	hc := resolveAppHTTPClient(mem, cfg)
	disc := cfg.Discovery
	if disc == nil {
		disc = discovery.New(mem.Base(), nil, nil)
	}
	bgCtx, bgCancel := context.WithCancel(context.Background())
	sessionAudit := bstack.NewSessionAuditWriter("session")
	toolProfile := strings.TrimSpace(cfg.ToolProfile)
	if toolProfile == "" {
		toolProfile = "judge"
	}
	tb := NewToolbox(mem, disc, cfg.Hub, toolProfile)
	if cfg.CapabilityEnforcer != nil {
		tb.SetCapabilityEnforcer(cfg.CapabilityEnforcer)
	} else if mfPath := strings.TrimSpace(cfg.CapabilityManifestFile); mfPath != "" {
		rawMF, rErr := os.ReadFile(mfPath) // #nosec G304 -- explicit operator config path checked against build pin
		if rErr != nil {
			bgCancel()
			return nil, rErr
		}
		parsedMF, pErr := capmanifest.ParseManifestJSON(rawMF)
		if pErr != nil {
			bgCancel()
			return nil, pErr
		}
		_, wantPin, bErr := capmanifest.BuiltinManifestForProfile(toolProfile)
		if bErr != nil {
			bgCancel()
			return nil, bErr
		}
		enf, eErr := capmanifest.NewEnforcer(parsedMF, wantPin)
		if eErr != nil {
			bgCancel()
			return nil, eErr
		}
		tb.SetCapabilityEnforcer(enf)
	} else if tb.CapabilityEnforcer() == nil {
		bgCancel()
		return nil, capmanifest.ErrManifestPinMismatch
	}
	var vs *verdictstore.Store
	if mem != nil {
		if created, vsErr := verdictstore.New(mem, verdictstore.Config{
			VerdictPriceSats:   cfg.VerdictPriceSats,
			CheckoutHMACSecret: cfg.CheckoutHMACSecret,
		}); vsErr == nil {
			vs = created
			tb.SetVerdictStore(vs)
		}
	}
	tb.SetDataDir(cfg.DataDir)
	HardenDataDirSecretACLs(cfg.DataDir)
	tb.SetSessionAudit(sessionAudit)
	if mem != nil && mem.Chain() != nil && mem.Chain().SpendGuard() != nil {
		restoreSpendGuardLimitsFromKV(mem)
		restoreKillSwitchFromKV(mem)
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
	if cfg.Hub != nil {
		cfg.Hub.SetTelemetry(tel)
	}
	app := &App{
		mem:             mem,
		disc:            disc,
		verdictStore:    vs,
		watchdog:        wd,
		backupMgr:       cfg.Backup,
		toolbox:         tb,
		mcpSrv:          NewMCPServerWithToolbox(tb),
		cfg:             cfg,
		startedAt:       time.Now(),
		httpClient:      hc,
		denyList:        dl,
		sponsor:         newSponsorBreaker(),
		tel:             tel,
		evSubs:          make(map[chan []byte]struct{}),
		rcpVerdictCache: newTTLCache[string, cachedReceiptVerdict](512),
		stateCache:      newTTLCache[stateCacheKey, map[string]any](8),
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
	tb.SetCompanionVerifier(app.tryVerifyCompanionReceipt)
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
	app.loadOAuthState()
	app.attachMemoryEventBridge(mem)
	if mem != nil && mem.Chain() != nil {
		mem.Chain().SetWalletApprovalHook(func(_ chain.WalletApprovalEvent) {
			app.stateCache.Clear()
			app.BroadcastDashboardEvent("wallet_approval_changed")
		})
	}
	app.handler = app.buildMux()
	if cfg.SyncWorker != nil {
		app.syncWorker = cfg.SyncWorker
	} else if mem != nil {
		app.syncWorker = memory.NewSyncWorker(mem, disc.ActiveHosts, func(kind string) {
			app.BroadcastDashboardEvent(kind)
		})
	}
	if app.syncWorker != nil {
		app.syncWorker.Start(bgCtx)
	}
	if tb != nil {
		tb.SetEnsureOfferTunnel(app.EnsureOfferTunnel)
	}
	// Auto-reconnect outbound Hub reverse-tunnels for any locally published tunnel-mode offers.
	if mem != nil {
		for _, pol := range mem.ListPublishedOfferPolicies() {
			if pol.TunnelMode && strings.TrimSpace(pol.HubURL) != "" {
				app.EnsureOfferTunnel(pol.HubURL)
			}
		}
	}
	return app, nil
}

func (a *App) Handler() http.Handler { return a.handler }
func (a *App) MCP() *mcp.Server      { return a.mcpSrv }
func (a *App) Toolbox() *Toolbox     { return a.toolbox }

// MCPForRequest resolves the live *mcp.Server for Streamable HTTP `/mcp` requests.
func (a *App) MCPForRequest(_ *http.Request) *mcp.Server {
	if a == nil {
		return nil
	}
	return a.mcpSrv
}

// Close wakes and disconnects active Dashboard SSE streams and drains tracked background goroutines.
func (a *App) Close() {
	a.closeOnce.Do(func() {
		a.bgMu.Lock()
		a.closed = true
		a.bgMu.Unlock()
		if a.syncWorker != nil {
			a.syncWorker.Stop()
		}
		if a.bgCancel != nil {
			a.bgCancel()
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

type dashboardSSEFrame struct {
	Event string `json:"event"`
	Ts    int64  `json:"ts"`
}

// BroadcastDashboardEvent wakes connected Svelte Dashboard SSE subscribers immediately.
func (a *App) BroadcastDashboardEvent(kind string) {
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

// BuildStatus computes the live node status payload shared by MCP, REST, and CLI.
func BuildStatus(ctx context.Context, mem *memory.Service) map[string]any {
	shards, _ := mem.ListUserShards() //nolint:contextcheck // memory.Service.ListUserShards has no context parameter
	addr, _ := mem.Chain().FundAddress()
	h, _ := mem.Chain().HeightCached(ctx)
	bal, _ := mem.Chain().Balance(ctx)
	spentToday, maxDay, maxFee, txCount := mem.Chain().SpendGuard().Stats()
	return map[string]any{
		"version":          buildinfo.CleanVersion(),
		"runtime":          "go-single-binary",
		"network":          mem.Chain().Network(),
		"height":           h,
		"identityPub":      mem.Chain().IdentityPubHex(),
		"fundAddress":      addr,
		"balanceSats":      bal.SpendableSats,
		"totalSats":        bal.TotalSats,
		"confirmedSats":    bal.ConfirmedSats,
		"unprovenSats":     bal.UnprovenSats,
		"depthCappedSats":  bal.DepthCappedSats,
		"depthCappedCount": bal.DepthCappedCount,
		"maxUnprovenDepth": bal.MaxUnprovenDepth,
		"utxos":            bal.SpendableCount,
		"killSwitch":       killSwitchActive(mem),
		"spendGuard": map[string]any{
			"spentToday": spentToday,
			"maxPerDay":  maxDay,
			"maxFee":     maxFee,
			"txCount":    txCount,
		},
		"policyHash": mem.PolicyCommit().Hash, //nolint:contextcheck // memory.Service.PolicyCommit has no context parameter
		"shards":     shards,
		"contracts":  contracts.ListArtifacts(),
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
