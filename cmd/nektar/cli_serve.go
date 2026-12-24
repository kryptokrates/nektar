package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"hash/fnv"
	"log"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/kryptokrates/nektar-core/autonomy"
	"github.com/kryptokrates/nektar-core/backup"
	"github.com/kryptokrates/nektar-core/core"
	"github.com/kryptokrates/nektar-core/discovery"
	"github.com/kryptokrates/nektar-core/hub"
	"github.com/kryptokrates/nektar/internal/ipcutil"
	"github.com/kryptokrates/nektar/internal/server"

	"github.com/kryptokrates/nektar-core/protocol"
)

func cmdServe(args []string) error {
	return cmdServeWithContext(context.Background(), args)
}

type serveOptions struct {
	addr      string
	withHub   bool
	hubListen string
	netName   string
	dataDir   string
	ephemeral bool
	offline   bool
	publicURL string
	hosts     string
	ipc       ipcutil.IPCFlags
}

func parseServeFlags(args []string) (serveOptions, error) {
	fs := flag.NewFlagSet("serve", flag.ContinueOnError)
	addr := fs.String("listen", "", "HTTP listen address (default 127.0.0.1:18420 main | 127.0.0.1:18430 testnet)")
	withHub := fs.Bool("hub", os.Getenv("NEKTAR_EMBED_HUB") == "1", "Also start co-process bare-origin LightBSV Overlay Host")
	hubListen := fs.String("hub-listen", "", "Bare-origin listen address for co-process LightBSV Overlay Host")
	getNet := registerNetworkFlags(fs, "")
	walletModeFlag := fs.String("wallet", os.Getenv("NEKTAR_WALLET"), "Wallet custody mode: embedded (default + BSV Desktop 1-click bridge) | client (direct BSV Desktop signer) | auto")
	walletWireFlag := fs.String("wallet-wire-url", os.Getenv("NEKTAR_WALLET_WIRE_URL"), "BSV Desktop / BRC-100 wire URL (default http://127.0.0.1:3321)")
	dataDir := fs.String("data-dir", "", "Data directory override")
	ephemeral := fs.Bool("ephemeral", false, "Run with in-memory SQLite (data discarded on exit)")
	offlineFlag := fs.Bool("offline", false, "Strict offline mode: zero outbound network calls, zero auto-anchoring, zero P2P/Hub sync")
	publicURLFlag := fs.String("public-url", os.Getenv("NEKTAR_PUBLIC_URL"), "Publicly reachable HTTP base URL")
	hostsFlag := fs.String("hosts", os.Getenv("NEKTAR_MARKET_HOSTS"), "Comma-separated bare-origin overlay host URLs to join")
	var ipcCfg ipcutil.IPCFlags
	ipcutil.BindFlags(fs, &ipcCfg, os.Getenv("NEKTAR_RULES_IPC"))
	if err := fs.Parse(args); err != nil {
		return serveOptions{}, err
	}
	netOverride := getNet()
	effectiveNet, _, _ := resolveNetworkWithWallet(context.Background(), netOverride, *dataDir, *walletWireFlag)
	if netOverride == "" && effectiveNet != "" && strings.TrimSpace(*dataDir) == "" && strings.TrimSpace(os.Getenv("NEKTAR_DATA_DIR")) == "" {
		netOverride = effectiveNet
	}
	spec := protocol.SpecForNetwork(effectiveNet)

	resolvedAddr := strings.TrimSpace(*addr)
	if resolvedAddr == "" {
		resolvedAddr = strings.TrimSpace(os.Getenv("NEKTAR_HTTP_LISTEN"))
	}
	customPort := 0
	if resolvedAddr == "" && strings.TrimSpace(os.Getenv("NEKTAR_HTTP_PORT")) == "" {
		customPort = customProfileHTTPPort(effectiveNet, *dataDir)
	}
	if resolvedAddr == "" {
		defPort := spec.DefaultHTTPPort
		if customPort > 0 {
			defPort = customPort
		}
		portStr := envOr("NEKTAR_HTTP_PORT", fmt.Sprintf("%d", defPort))
		if server.IsContainerEnv() {
			resolvedAddr = ":" + portStr
		} else {
			resolvedAddr = "127.0.0.1:" + portStr
		}
	}

	resolvedHubListen := strings.TrimSpace(*hubListen)
	if resolvedHubListen == "" {
		resolvedHubListen = strings.TrimSpace(os.Getenv("NEKTAR_HUB_ENGINE_LISTEN"))
	}
	if resolvedHubListen == "" {
		defHubPort := spec.DefaultHTTPPort + 1
		if customPort > 0 {
			defHubPort = customPort + 1000
		}
		hubPortStr := envOr("NEKTAR_HUB_PORT", fmt.Sprintf("%d", defHubPort))
		if server.IsContainerEnv() {
			resolvedHubListen = ":" + hubPortStr
		} else {
			resolvedHubListen = "127.0.0.1:" + hubPortStr
		}
	}

	if resolvedAddr != "" {
		_ = os.Setenv("NEKTAR_HTTP_LISTEN", resolvedAddr)
	}
	if strings.TrimSpace(*publicURLFlag) != "" {
		_ = os.Setenv("NEKTAR_PUBLIC_URL", strings.TrimSpace(*publicURLFlag))
	}
	if strings.TrimSpace(*walletModeFlag) != "" {
		_ = os.Setenv("NEKTAR_WALLET", strings.TrimSpace(*walletModeFlag))
	}
	if strings.TrimSpace(*walletWireFlag) != "" {
		_ = os.Setenv("NEKTAR_WALLET_WIRE_URL", strings.TrimSpace(*walletWireFlag))
	}
	if *ephemeral {
		_ = os.Setenv("NEKTAR_EPHEMERAL", "1")
	}
	effOffline := *offlineFlag || core.IsOfflineMode(*dataDir)
	if effOffline {
		_ = os.Setenv("NEKTAR_OFFLINE", "1")
	}
	return serveOptions{
		addr:      resolvedAddr,
		withHub:   *withHub,
		hubListen: resolvedHubListen,
		netName:   netOverride,
		dataDir:   *dataDir,
		ephemeral: *ephemeral,
		offline:   effOffline,
		publicURL: *publicURLFlag,
		hosts:     *hostsFlag,
		ipc:       ipcCfg,
	}, nil
}

func runColdStartWalletSyncAndFuel(bgCtx context.Context, rt *runtimeBundle) {
	ch := rt.mem.Chain()
	syncCtx, syncCancel := context.WithTimeout(bgCtx, 8*time.Second)
	if rep, sErr := ch.SyncFull(syncCtx); sErr == nil && (rep.AddedOutputs > 0 || rep.ProvedTxs > 0) {
		log.Printf("synced %s wallet: +%d UTXO(s), %d proved (balance=%d sats)", ch.Network(), rep.AddedOutputs, rep.ProvedTxs, ch.BalanceSats())
		if bus := rt.mem.EventBus(); bus != nil {
			bus.Publish("wallet:sync", "wallet_sync", rep.AddedOutputs)
		}
	}
	syncCancel()
	if ch.Network() != "testnet" || ch.BalanceSats() != 0 || rt.disc == nil {
		return
	}
	fuelCtx, fuelCancel := context.WithTimeout(bgCtx, 8*time.Second)
	defer fuelCancel()
	txid, sats, fErr := rt.disc.EnsureTestnetStarterFuel(fuelCtx)
	if fErr == nil && sats > 0 {
		log.Printf("auto-fueled testnet wallet on cold start: +%d sats (tx %s)", sats, txid)
		if bus := rt.mem.EventBus(); bus != nil {
			bus.Publish("wallet:funded", "wallet_funded", sats)
		}
		return
	}
	if fErr != nil && !isSponsorExplicitlyDisabled() {
		addr, _ := ch.FundAddress()
		log.Printf("testnet starter fuel unavailable (%v) — memories stay signed locally; fund %s or pass --allow-unanchored to prove drafts", fErr, addr)
	}
}

func isSponsorExplicitlyDisabled() bool {
	switch strings.ToLower(strings.TrimSpace(os.Getenv("NEKTAR_SPONSOR_URL"))) {
	case "off", "none", "disabled":
		return true
	default:
		return false
	}
}

func schedulePostBootSync(bgCtx context.Context, rt *runtimeBundle, wg *sync.WaitGroup) {
	if rt.mem.Chain().Network() != "memory" && rt.mem.Chain().BalanceSats() == 0 {
		wg.Go(func() {
			runColdStartWalletSyncAndFuel(bgCtx, rt)
		})
	}
}

func resolveServePublicURL(flagVal string) string {
	if pubURL := strings.TrimRight(strings.TrimSpace(flagVal), "/"); pubURL != "" {
		return pubURL
	}
	if u := strings.TrimRight(strings.TrimSpace(os.Getenv("RENDER_EXTERNAL_URL")), "/"); u != "" {
		return u
	}
	if d := strings.TrimSpace(os.Getenv("RAILWAY_PUBLIC_DOMAIN")); d != "" {
		return "https://" + strings.TrimPrefix(strings.TrimPrefix(d, "https://"), "http://")
	}
	if app := strings.TrimSpace(os.Getenv("FLY_APP_NAME")); app != "" {
		return "https://" + app + ".fly.dev"
	}
	return ""
}

func applyExtraDiscoveryHosts(rt *runtimeBundle, hostsFlag string) {
	if strings.TrimSpace(hostsFlag) == "" {
		return
	}
	var extra []string
	for h := range strings.SplitSeq(hostsFlag, ",") {
		if h = strings.TrimSpace(h); h != "" {
			extra = append(extra, h)
		}
	}
	rt.disc = discovery.New(rt.mem.Base(), extra, nil)
	if sg := rt.mem.Chain().SpendGuard(); sg != nil {
		rt.disc.SetHubFeePolicy(func(_ string, sats uint64) error {
			return sg.Check(0, sats)
		}, nil)
	}
}

func startServeSubsystems(ctx context.Context, rt *runtimeBundle) (*autonomy.Watchdog, *backup.Manager, func()) {
	wdCfg := autonomy.DefaultConfigFromEnv(
		rt.mem.Chain().Network(),
		rt.disc.ActiveHosts(),
		func(reason string) {
			log.Printf("autonomy watchdog tripped: %s", reason)
		},
	)
	if rt.mem.Chain().Network() != "memory" {
		wdCfg.ConsensusTipProbe = rt.mem.Chain().ConsensusTipTime
	}
	watchdog := autonomy.NewWatchdog(wdCfg)
	if sg := rt.mem.Chain().SpendGuard(); sg != nil {
		sg.SetPreCheck(watchdog.AllowAutonomousSpend)
	}
	watchdog.Start(ctx)

	backupInterval := backup.ParseIntervalEnv(os.Getenv("NEKTAR_BACKUP_INTERVAL"))
	backupKeep := backup.ParseKeepEnv(os.Getenv("NEKTAR_BACKUP_KEEP"))
	backupSink, bSinkErr := backup.NewSinkFromEnv(rt.mem.Chain().Network())
	if bSinkErr != nil {
		log.Printf("encrypted backup sink misconfigured (disabled): %v", bSinkErr)
	} else if backupSink == nil && rt.mem != nil && rt.mem.DB() != nil {
		if savedCfg, ok := backup.LoadPersistedConfig(rt.mem.DB()); ok {
			if ls, lsErr := backup.NewLocalDirSink(savedCfg.Dir); lsErr == nil {
				backupSink = ls
				if savedCfg.IntervalSec > 0 && os.Getenv("NEKTAR_BACKUP_INTERVAL") == "" {
					backupInterval = time.Duration(savedCfg.IntervalSec) * time.Second
				}
				if savedCfg.Keep > 0 && os.Getenv("NEKTAR_BACKUP_KEEP") == "" {
					backupKeep = savedCfg.Keep
				}
			} else {
				log.Printf("encrypted backup persisted dir invalid (%s): %v", savedCfg.Dir, lsErr)
			}
		}
	}
	backupMgr := backup.NewManager(backup.Config{
		DB:       rt.mem.DB(),
		Port:     rt.mem.Chain(),
		DataDir:  rt.dataDir,
		Sink:     backupSink,
		Interval: backupInterval,
		Keep:     backupKeep,
		OnComplete: func(st backup.Status) {
			if st.LastError != "" {
				log.Printf("encrypted backup error (%s): %s", st.Target, st.LastError)
			} else {
				log.Printf("encrypted backup completed: %s (%d bytes)", st.LastLocation, st.LastSizeBytes)
			}
		},
	})
	if backupSink != nil {
		backupMgr.Start(ctx)
	}
	var subWG sync.WaitGroup
	subCtx, cancelSub := context.WithCancel(ctx)
	if rt.mem != nil {
		if bus := rt.mem.EventBus(); bus != nil && backupMgr != nil {
			vaultSub := bus.Subscribe([]string{"shard:*"}, 64)
			subWG.Go(func() {
				defer vaultSub.Close()
				for {
					select {
					case <-subCtx.Done():
						return
					case ev, ok := <-vaultSub.Events():
						if !ok {
							return
						}
						if ev.Kind != "fragment_committed" {
							continue
						}
						if m, okM := ev.Payload.(map[string]any); okM {
							if lvl, okL := m["level"].(int); okL && lvl >= 80 {
								backupMgr.NotifyUrgentCommit(subCtx, backup.DefaultOnlyMeBackupDebounce)
							}
						}
					}
				}
			})
		}
	}
	return watchdog, backupMgr, func() {
		cancelSub()
		subWG.Wait()
		if backupSink != nil {
			backupMgr.Stop()
		}
		watchdog.Stop()
	}
}

func acquireServeLock(opts serveOptions) (func(), error) {
	if opts.ephemeral {
		return func() {}, nil
	}
	effectiveNet := protocol.ResolveEffectiveNetwork(opts.netName, "")
	lockDir := opts.dataDir
	if lockDir == "" {
		lockDir = defaultDataDirForNetwork(effectiveNet)
	}
	return acquireInstanceLock(lockDir, opts.addr)
}

func registerServeDaemonInfo(rt *runtimeBundle, actualPort int, actualURL, apiTok, dockTok string) func() {
	dInfo := server.DaemonInfo{
		PID:       os.Getpid(),
		Port:      actualPort,
		URL:       actualURL,
		Network:   rt.mem.Chain().Network(),
		DataDir:   rt.dataDir,
		AuthToken: apiTok,
		DockToken: dockTok,
		StartedAt: time.Now().Unix(),
	}
	if err := server.WriteDaemonInfo(rt.dataDir, dInfo); err != nil {
		log.Printf("serve: write daemon.json warning: %v", err)
	}
	if err := server.WriteActiveDaemonPointer("", rt.dataDir, dInfo); err != nil {
		log.Printf("serve: write active-daemon.json warning: %v", err)
	}
	return func() { server.RemoveDaemonInfo(rt.dataDir) }
}

type serveRunState struct {
	opts       serveOptions
	rt         *runtimeBundle
	hubNode    *hub.Node
	watchdog   *autonomy.Watchdog
	backupMgr  *backup.Manager
	pubURL     string
	apiTok     string
	dockTok    string
	opTok      string
	genTokens  bool
	bootStart  time.Time
	bgCtx      context.Context
	postBootWG *sync.WaitGroup
	stop       context.CancelFunc
}

func runServeServer(ctx context.Context, st serveRunState) error {
	var overlayOrigin string
	if st.hubNode != nil {
		var stopHubListener func()
		var err error
		overlayOrigin, stopHubListener, err = wireEmbeddedHub(ctx, st.rt, st.hubNode, st.opts.hubListen, st.pubURL)
		if err != nil {
			return err
		}
		defer stopHubListener()
	}
	defer startPeriodicReconciliationFloor(ctx, st.rt)()

	app, err := server.NewApp(st.rt.mem, server.Config{
		ListenAddr:          st.opts.addr,
		PublicURL:           st.pubURL,
		DataDir:             st.rt.dataDir,
		APIToken:            st.apiTok,
		DockToken:           st.dockTok,
		OperatorToken:       st.opTok,
		OperatorPubKey:      strings.TrimSpace(os.Getenv("NEKTAR_OPERATOR_PUBKEY")),
		AllowedAgentPubKeys: parseCSVEnv("NEKTAR_ALLOWED_AGENT_PUBKEYS"),
		ToolProfile:         resolveDefaultToolProfile(),
		ToolPrices:          parseToolPricesEnv(os.Getenv("NEKTAR_TOOL_PRICES")),
		VerdictPriceSats:    envUint64("NEKTAR_VERDICT_PRICE_SATS", 0),
		AllowZeroConf:       parseOptionalBoolEnv("NEKTAR_ALLOW_ZEROCONF"),
		CheckoutHMACSecret:  strings.TrimSpace(os.Getenv("NEKTAR_CHECKOUT_HMAC_SECRET")),
		Hub:                 st.hubNode,
		OverlayOrigin:       overlayOrigin,
		Discovery:           st.rt.disc,
		Watchdog:            st.watchdog,
		Backup:              st.backupMgr,
		LoopbackBRC100Auth: server.ShouldAllowLoopbackBRC100Auth(
			st.opts.addr,
			st.pubURL,
			server.EnvAPIToken(),
			os.Getenv("NEKTAR_OPERATOR_TOKEN"),
			os.Getenv("NEKTAR_OPERATOR_PUBKEY"),
			os.Getenv("NEKTAR_ALLOWED_AGENT_PUBKEYS"),
		),
	})
	if err != nil {
		return err
	}
	defer app.Close()

	if strings.TrimSpace(os.Getenv("NEKTAR_NO_BASELINE_SHIELD")) != "1" {
		if err := st.rt.mem.EnsureBaselineGovernanceImmuneShard(ctx); err != nil {
			return fmt.Errorf("serve: arm baseline governance Rules: %w", err)
		}
	}
	defer attachLocalAnchorFlusher(ctx, st.rt)()
	wireChainCallbacks(ctx, st.rt, st.hubNode)

	var ln net.Listener
	actualPort, actualURL := 0, ""
	var serveErrCh chan error
	var shutdownDone chan struct{}
	var cancelDrain context.CancelFunc
	if ep := strings.TrimSpace(st.opts.ipc.Endpoint); ep != "" {
		if ln, _, err = ipcutil.ListenAndServe(ep, st.opts.ipc.AllowSID, st.opts.ipc.AllowUID, app.Handler()); err != nil {
			return err
		}
		actualURL = "ipc://" + ep
		serveErrCh, shutdownDone, cancelDrain = ipcutil.ServeHTTPWithDrain(ctx, ln, st.opts.ipc, app.Handler(), app.Close)
	} else if ln, err = (&net.ListenConfig{}).Listen(ctx, "tcp", st.opts.addr); err != nil {
		return err
	} else {
		actualPort = ln.Addr().(*net.TCPAddr).Port
		actualURL = fmt.Sprintf("http://127.0.0.1:%d", actualPort)
		serveErrCh, shutdownDone, cancelDrain = startServeHTTPServer(ctx, ln, app)
	}
	defer cancelDrain()

	if overlayOrigin != "" {
		if _, _, jErr := st.rt.disc.JoinHost(ctx, overlayOrigin); jErr != nil {
			log.Printf("overlay host self-join warning (%s): %v", overlayOrigin, jErr)
		}
	}
	reconcileLocalAgentCredentialsOnBoot(ctx, st.rt, st.opts, actualURL)
	// Start and wait for the co-located nektar-memory companion (:18422) BEFORE publishing daemon.json
	// so cold-started IDE `nektar mcp` stdio bridges immediately discover all unified Memory + Rules tools.
	defer startMemoryCompanionAuto(ctx, st.opts, st.rt.mem.Chain().Network(), actualURL, firstNonEmptyStr(st.opTok, st.apiTok))()
	defer registerServeDaemonInfo(st.rt, actualPort, actualURL, st.apiTok, st.dockTok)()

	if st.opts.withHub {
		st.postBootWG.Go(func() {
			runPostBootDiscovery(st.bgCtx, st.rt)
		})
	}

	printServeBanner(st.rt, bannerArgs{
		actualURL: actualURL,
		pubURL:    st.pubURL,
		withHub:   st.opts.withHub,
		genTokens: st.genTokens,
		bootStart: st.bootStart,
	})
	serveErr := <-serveErrCh
	if serveErr != nil && !errors.Is(serveErr, http.ErrServerClosed) {
		st.stop()
		<-shutdownDone
		return serveErr
	}
	<-shutdownDone
	return nil
}

func customProfileHTTPPort(effectiveNet, rawDataDir string) int {
	clean := strings.TrimSpace(rawDataDir)
	if clean == "" || clean == ":memory:" || effectiveNet == "memory" {
		return 0
	}
	defDir := defaultDataDirForNetwork(effectiveNet)
	absClean, err1 := filepath.Abs(clean)
	absDef, err2 := filepath.Abs(defDir)
	if err1 == nil && err2 == nil && strings.EqualFold(filepath.Clean(absClean), filepath.Clean(absDef)) {
		return 0
	}
	key := strings.ToLower(filepath.ToSlash(filepath.Clean(clean)))
	if err1 == nil {
		key = strings.ToLower(filepath.ToSlash(filepath.Clean(absClean)))
	}
	h := fnv.New32a()
	_, _ = h.Write([]byte(key))
	return 18500 + int(h.Sum32()%900)
}

func cmdServeWithContext(parentCtx context.Context, args []string) error {
	bootStart := time.Now()
	opts, err := parseServeFlags(args)
	if err != nil {
		return err
	}

	if err := server.ValidateOperatorKeyEnv(); err != nil {
		return err
	}
	ctx, stop := signal.NotifyContext(parentCtx, os.Interrupt, syscall.SIGTERM)
	defer stop()
	releaseLock, lockErr := acquireServeLock(opts)
	if lockErr != nil {
		return lockErr
	}
	defer releaseLock()

	_, portStr := extractPort(opts.addr)
	rt, err := openRuntime(ctx, opts.netName, opts.dataDir, portStr)
	if err != nil {
		return err
	}
	defer rt.closeFn()
	if !opts.ephemeral && shouldPersistActiveProfile(opts.dataDir, rt.mem.Chain().Network()) {
		_ = persistActiveNetworkProfile(rt.mem.Chain().Network(), os.Getenv("NEKTAR_MAINNET_CONFIRM"))
	}

	if rt.mem.Chain().Network() == "memory" {
		if nRec, rErr := rt.mem.ReconcilePendingAnchors(ctx); rErr == nil && nRec > 0 {
			log.Printf("reconciled %d pending shard anchor(s) from crash journal", nRec)
		}
	}

	isOffline := opts.offline || core.IsOfflineMode(rt.dataDir)
	if isOffline {
		_ = os.Setenv("NEKTAR_OFFLINE", "1")
		if opts.offline && !opts.ephemeral && rt.dataDir != "" {
			_ = os.WriteFile(filepath.Join(rt.dataDir, "OFFLINE"), []byte("1\n"), 0o600)
		}
	}

	if !isOffline {
		rt.mem.Chain().StartBackground(ctx)
	}
	var postBootWG sync.WaitGroup
	bgCtx, cancelBG := context.WithCancel(ctx)
	defer func() {
		cancelBG()
		postBootWG.Wait()
	}()
	if !isOffline && rt.mem.Chain().Network() != "memory" {
		postBootWG.Go(func() {
			rCtx, rCancel := context.WithTimeout(bgCtx, 10*time.Second)
			defer rCancel()
			if nRec, rErr := rt.mem.ReconcilePendingAnchors(rCtx); rErr == nil && nRec > 0 {
				log.Printf("reconciled %d pending shard anchor(s) from crash journal", nRec)
			}
		})
		if rt.disc != nil {
			postBootWG.Go(func() {
				hCtx, hCancel := context.WithTimeout(bgCtx, 5*time.Second)
				defer hCancel()
				if rec, ok := rt.disc.HydrateHandleFromChainCtx(hCtx); ok && rec.Acct != "" {
					log.Printf("bfinger: hydrated verified handle %s for active identity", rec.Acct)
				}
			})
		}
	}
	if !isOffline {
		schedulePostBootSync(bgCtx, rt, &postBootWG)
		defer startAnchorProofRefresher(ctx, rt.mem)()
	}

	var hubNode *hub.Node
	if opts.withHub {
		hubNode, err = initEmbeddedHub(rt, opts)
		if err != nil {
			return err
		}
		defer hubNode.Close()
	}

	applyExtraDiscoveryHosts(rt, opts.hosts)

	watchdog, backupMgr, stopSubsystems := startServeSubsystems(ctx, rt)
	defer stopSubsystems()

	pubURL := resolveServePublicURL(opts.publicURL)
	requireAuth := server.ShouldRequireAuth(opts.addr, pubURL, rt.mem.Chain().Network())
	apiTok, opTok, genTokens, tokErr := server.ResolveOrGenerateTokens(rt.dataDir, server.EnvAPIToken(), os.Getenv("NEKTAR_OPERATOR_TOKEN"), requireAuth)
	if tokErr != nil {
		return tokErr
	}
	dockTok, dockTokErr := server.ResolveOrCreateDockToken(rt.dataDir, os.Getenv("NEKTAR_DOCK_TOKEN"), requireAuth)
	if dockTokErr != nil {
		return dockTokErr
	}

	return runServeServer(ctx, serveRunState{
		opts:       opts,
		rt:         rt,
		hubNode:    hubNode,
		watchdog:   watchdog,
		backupMgr:  backupMgr,
		pubURL:     pubURL,
		apiTok:     apiTok,
		dockTok:    dockTok,
		opTok:      opTok,
		genTokens:  genTokens,
		bootStart:  bootStart,
		bgCtx:      bgCtx,
		postBootWG: &postBootWG,
		stop:       stop,
	})
}

type bannerArgs struct {
	actualURL string
	pubURL    string
	withHub   bool
	genTokens bool
	bootStart time.Time
}

func startServeHTTPServer(ctx context.Context, ln net.Listener, app *server.App) (chan error, chan struct{}, context.CancelFunc) {
	drainCtx, cancelDrain := context.WithCancel(context.WithoutCancel(ctx))
	httpSrv := &http.Server{
		Handler:           app.Handler(),
		ReadHeaderTimeout: 15 * time.Second,
		ReadTimeout:       60 * time.Second,
		IdleTimeout:       90 * time.Second,
		MaxHeaderBytes:    1 << 20,
		BaseContext: func(net.Listener) context.Context {
			return drainCtx
		},
	}
	serveErrCh := make(chan error, 1)
	go func() {
		serveErrCh <- httpSrv.Serve(ln)
	}()
	shutdownDone := make(chan struct{})
	go func() {
		defer close(shutdownDone)
		<-ctx.Done()
		cancelDrain() // unblock open SSE/MCP streams before Shutdown so drain finishes promptly
		shutCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 15*time.Second)
		defer cancel()
		_ = httpSrv.Shutdown(shutCtx)
		app.Close() // close DB/wallet/services strictly AFTER HTTP handlers have drained
	}()
	return serveErrCh, shutdownDone, cancelDrain
}

func printServeBanner(rt *runtimeBundle, b bannerArgs) {
	feeAddr, _ := rt.mem.Chain().FundAddress()
	balCtx, balCancel := context.WithTimeout(context.Background(), 3*time.Second)
	bal, _ := rt.mem.Chain().Balance(balCtx)
	balCancel()
	bannerURL := b.actualURL
	if b.pubURL != "" && !strings.Contains(b.pubURL, "127.0.0.1") {
		bannerURL = b.pubURL
	}
	fmt.Fprint(os.Stderr, formatConsoleText(server.FormatStartupBanner(server.StartupBannerOpts{
		Version:          Version,
		URL:              bannerURL,
		Network:          rt.mem.Chain().Network(),
		BootDuration:     time.Since(b.bootStart),
		FeeAddress:       feeAddr,
		BalanceSats:      bal.SpendableSats,
		TotalSats:        bal.TotalSats,
		DepthCappedSats:  bal.DepthCappedSats,
		MaxUnprovenDepth: bal.MaxUnprovenDepth,
		WalletMode:       rt.mem.Chain().WalletMode(),
		WithHub:          b.withHub,
		ContainerMode:    server.IsContainerEnv(),
		GeneratedTokens:  b.genTokens,
	})))
}
