package server

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/lightwebinc/bstore/auth104"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	"golang.org/x/sync/singleflight"

	"github.com/kryptokrates/nektar-core/autonomy"
	"github.com/kryptokrates/nektar-core/backup"
	"github.com/kryptokrates/nektar-core/bstack"
	"github.com/kryptokrates/nektar-core/buildinfo"
	"github.com/kryptokrates/nektar-core/contracts"
	"github.com/kryptokrates/nektar-core/discovery"
	"github.com/kryptokrates/nektar-core/hub"
	"github.com/kryptokrates/nektar-core/telemetry"
	"github.com/kryptokrates/nektar/internal/authornlp"
	"github.com/kryptokrates/nektar/internal/judge"
	"github.com/kryptokrates/nektar/internal/policy"
	"github.com/kryptokrates/nektar/internal/reasoning"
	"github.com/kryptokrates/nektar/internal/server/fastlane"
	"github.com/kryptokrates/nektar/internal/verdictstore"

	"github.com/kryptokrates/nektar-core/spendguard"
	"github.com/kryptokrates/nektar-core/sysutil"
)

// Config configures the headless HTTP / MCP / Hub server.
type Config struct {
	ListenAddr          string
	PublicURL           string
	DataDir             string            // explicit runtime data directory (injected from CLI/config)
	APIToken            string            // optional HTTP/agent bearer token (Public Access Level, wire 0)
	DockToken           string            // optional local client bearer token (Context Access Level, wire 25)
	OperatorToken       string            // optional higher-privilege operator token (admin/policies/Vault Access Level)
	OperatorPubKey      string            // optional BRC-104 compressed secp256k1 operator pubkey (NEKTAR_OPERATOR_PUBKEY)
	AllowedAgentPubKeys []string          // optional BRC-104 compressed secp256k1 agent pubkeys (NEKTAR_ALLOWED_AGENT_PUBKEYS)
	ToolProfile         string            // judge (default 3-tool Rules) | strict-readonly | operator
	ToolPrices          map[string]uint64 // optional BRC-105/402 satoshi price per route/tool name
	VerdictPriceSats    uint64            // optional BRC-105 pay-per-verdict price on POST /v1/adjudicate
	AllowZeroConf       *bool             // optional explicit 0-conf policy for BRC-105 oracles (nil => false on main)
	CheckoutHMACSecret  string            // optional enterprise fiat checkout HMAC secret for /v1/clearances & /v1/store
	Hub                 *hub.Node         // optional co-process LightBSV overlay host (served on bare OverlayOrigin)
	OverlayOrigin       string            // bare origin of co-process or domain overlay host (e.g. http://127.0.0.1:18421 or https://overlay.example.com)
	Discovery           *discovery.Service
	Watchdog            *autonomy.Watchdog // optional consensus clock-skew & spend anomaly safety watchdog
	Backup              *backup.Manager    // optional scheduled encrypted state backup manager
	SyncWorker          *judge.SyncWorker  // optional multi-device real-time sync worker (auto-created when nil)
	LoopbackBRC100Auth  bool               // allow direct bare-metal loopback browser sessions via local BRC-100 wallet (never set for remote/container/explicit-token deployments)
	DenyList            *policy.DenyList
	HTTPClient          *http.Client
	AuthorNLP           *authornlp.Extractor
}

// App bundles all Nektar headless HTTP & MCP interfaces into one net/http Handler.
type App struct {
	mem          *judge.Service
	disc         *discovery.Service
	verdictStore *verdictstore.Store
	watchdog     *autonomy.Watchdog
	backupMgr    *backup.Manager
	syncWorker   *judge.SyncWorker
	freshness    *freshnessManager
	toolbox      *Toolbox
	mcpSrv       *mcp.Server
	authorNLP    *authornlp.Extractor
	cfg          Config
	startedAt    time.Time
	httpClient   *http.Client
	denyList     *policy.DenyList
	sponsor      *sponsorBreaker
	handler      http.Handler

	metricsSF    singleflight.Group
	metricsCache *ttlCache[string, []byte]
	tel          *telemetry.Collector

	lawCacheMu       sync.Mutex
	lawCacheSF       singleflight.Group
	lawContentsCache map[string]cachedShardLawAtoms

	verifyRateMu        sync.Mutex
	verifyRateIPs       map[string][]int64
	verifyRateLastPrune int64
	verifySem           chan struct{}

	faucetMu        sync.Mutex
	faucetIPs       map[string][]int64
	faucetLastPrune int64

	verifyViews atomic.Int64

	stopCh    chan struct{}
	closeOnce sync.Once
	bgMu      sync.Mutex
	bgCtx     context.Context
	bgCancel  context.CancelFunc
	bgWG      sync.WaitGroup
	closed    bool

	auth104                        *auth104.Server
	fastVault                      *fastlane.TicketVault
	externalAdjudicateHandler      http.Handler
	externalAdjudicateBatchHandler http.Handler
	tunnelMu                       sync.Mutex
	offerTunnels                   map[string]context.CancelFunc
	sessionAudit                   *bstack.SessionAuditWriter
}

func appNetworkName(mem *judge.Service) string {
	if mem != nil && mem.Chain() != nil && mem.Chain().Network() != "" {
		return mem.Chain().Network()
	}
	return "memory"
}

func resolveAppHTTPClient(mem *judge.Service, cfg Config) *http.Client {
	if cfg.HTTPClient != nil {
		return cfg.HTTPClient
	}
	return sysutil.SafeHTTPClientForNetwork(appNetworkName(mem), 60*time.Second)
}

// NewApp wires headless MCP Streamable HTTP, Unified Tools API, Rules REST API, BRC-105/402 payment claims, and Hub.
func NewApp(mem *judge.Service, cfg Config) (*App, error) {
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
	if !isValidToolProfile(toolProfile) {
		bgCancel()
		return nil, fmt.Errorf("server: unsupported tool profile %q (expected strict-readonly, judge, or operator)", toolProfile)
	}
	tb := NewToolbox(mem, disc, cfg.Hub, toolProfile)
	var vs *verdictstore.Store
	if mem != nil {
		vdPol := verdictstore.DefaultValueDiscriminatorPolicy()
		var payeeLedger string
		if strings.TrimSpace(cfg.DataDir) != "" {
			payeeLedger = filepath.Join(cfg.DataDir, "payments.jsonl")
		}
		if created, vsErr := verdictstore.New(mem, verdictstore.Config{
			VerdictPriceSats:   cfg.VerdictPriceSats,
			CheckoutHMACSecret: cfg.CheckoutHMACSecret,
			AllowZeroConf:      cfg.AllowZeroConf,
			AcceptancePolicy:   &vdPol,
			PayeeLedgerPath:    payeeLedger,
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
		mem.Chain().SpendGuard().SetAuditHook(func(ev spendguard.SpendAuditEvent) {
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
	authNLP := cfg.AuthorNLP
	if authNLP == nil {
		authNLP = authornlp.NewExtractor(authornlp.DiscoverOptions{})
	}
	app := &App{
		mem:           mem,
		disc:          disc,
		verdictStore:  vs,
		watchdog:      wd,
		backupMgr:     cfg.Backup,
		toolbox:       tb,
		mcpSrv:        NewMCPServerWithToolbox(tb),
		authorNLP:     authNLP,
		cfg:           cfg,
		startedAt:     time.Now(),
		httpClient:    hc,
		denyList:      dl,
		sponsor:       newSponsorBreaker(),
		tel:           tel,
		metricsCache:  newTTLCache[string, []byte](4),
		fastVault:     fastlane.NewTicketVault(),
		verifyRateIPs: make(map[string][]int64),
		verifySem:     make(chan struct{}, max(runtime.GOMAXPROCS(0), 4)),
		faucetIPs:     make(map[string][]int64),
		stopCh:        make(chan struct{}),
		bgCtx:         bgCtx,
		bgCancel:      bgCancel,
		sessionAudit:  sessionAudit,
	}
	app.freshness = newFreshnessManager(app)
	tb.SetFreshness(app.freshness)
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
	app.handler = app.buildMux()
	if cfg.SyncWorker != nil {
		app.syncWorker = cfg.SyncWorker
	} else if mem != nil {
		app.syncWorker = judge.NewSyncWorker(mem, disc.ActiveHosts, nil)
	}
	if app.syncWorker != nil {
		app.syncWorker.Start(bgCtx)
	}
	if app.freshness != nil {
		app.goBackground(app.freshness.runLoop)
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

// BuildStatus computes the live node status payload shared by MCP, REST, and CLI.
func BuildStatus(ctx context.Context, mem *judge.Service) map[string]any {
	shards, _ := mem.ListUserShards() //nolint:contextcheck // judge.Service.ListUserShards has no context parameter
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
		"depthCappedSats":          bal.DepthCappedSats,
		"depthCappedCount":         bal.DepthCappedCount,
		"internalizedSats":         bal.InternalizedSats,
		"internalizedCount":        bal.InternalizedCount,
		"internalizedLifetimeSats": bal.InternalizedLifetimeSats,
		"fundingSats":              bal.FundingSats,
		"maxUnprovenDepth":         bal.MaxUnprovenDepth,
		"utxos":            bal.SpendableCount,
		"killSwitch":       killSwitchActive(mem),
		"spendGuard": map[string]any{
			"spentToday": spentToday,
			"maxPerDay":  maxDay,
			"maxFee":     maxFee,
			"txCount":    txCount,
		},
		"policyHash": mem.PolicyCommit().Hash, //nolint:contextcheck // judge.Service.PolicyCommit has no context parameter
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

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}
