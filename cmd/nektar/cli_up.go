package main

import (
	"context"
	"flag"
	"fmt"
	nwallet "github.com/kryptokrates/nektar-core/wallet"
	"github.com/kryptokrates/nektar-frontend/localapp"
	"github.com/kryptokrates/nektar/internal/cli"
	"github.com/kryptokrates/nektar/internal/server"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/kryptokrates/nektar-core/protocol"
	"github.com/kryptokrates/nektar-core/sysutil"
)

// resolveNetworkWithWallet determines the effective BSV network following:
//  1. explicit --network / --mainnet / --testnet flag or NEKTAR_NETWORK env var
//  2. explicit --data-dir / NEKTAR_DATA_DIR sentinel (or "main" if fresh)
//  3. running BSV Desktop wallet (BRC-100 loopback probe -> matches wallet's Mainnet/Testnet)
//  4. persisted ~/.nektar/active-profile.json
//  5. default "main" (BSV Mainnet, :18420, ~/.nektar/main)
func resolveNetworkWithWallet(ctx context.Context, flagNet, dataDirOverride, wireURL string) (string, nwallet.DesktopProbeStatus, bool) {
	if raw := strings.TrimSpace(flagNet); raw != "" {
		return protocol.NormalizeNetwork(raw), nwallet.DesktopProbeStatus{}, false
	}
	if envNet := strings.TrimSpace(os.Getenv("NEKTAR_NETWORK")); envNet != "" {
		return protocol.NormalizeNetwork(envNet), nwallet.DesktopProbeStatus{}, false
	}
	dir := strings.TrimSpace(dataDirOverride)
	if dir == "" {
		dir = strings.TrimSpace(os.Getenv("NEKTAR_DATA_DIR"))
	}
	if dir != "" {
		return resolveEffectiveNetworkForDir("", dir), nwallet.DesktopProbeStatus{}, false
	}
	// Skip probing the host's BSV Desktop wallet inside CI or isolated test sandboxes.
	if os.Getenv("CI") == "" && os.Getenv("NEKTAR_ISOLATED_DAEMON") != "1" && strings.TrimSpace(os.Getenv("NEKTAR_HOME")) == "" {
		dCtx, dCancel := context.WithTimeout(ctx, 400*time.Millisecond)
		probe := nwallet.ProbeDesktopWallet(dCtx, wireURL)
		dCancel()
		if probe.Available {
			wNet := protocol.NormalizeNetwork(probe.Network)
			if wNet == "main" || wNet == "testnet" {
				return wNet, probe, true
			}
		}
		return protocol.ResolveEffectiveNetwork("", ""), probe, true
	}
	return protocol.ResolveEffectiveNetwork("", ""), nwallet.DesktopProbeStatus{}, false
}

type backgroundDaemonOpts struct {
	Network       string
	WalletMode    string
	WalletWireURL string
	Listen        string
	DataDir       string
	WithHub       bool
	Offline       bool
	Quiet         bool
}

func buildServeArgs(opts backgroundDaemonOpts) []string {
	args := []string{"serve"}
	if strings.TrimSpace(opts.Network) != "" {
		args = append(args, "--network", strings.TrimSpace(opts.Network))
	}
	if strings.TrimSpace(opts.WalletMode) != "" {
		args = append(args, "--wallet", strings.TrimSpace(opts.WalletMode))
	}
	if strings.TrimSpace(opts.WalletWireURL) != "" {
		args = append(args, "--wallet-wire-url", strings.TrimSpace(opts.WalletWireURL))
	}
	if strings.TrimSpace(opts.Listen) != "" {
		args = append(args, "--listen", strings.TrimSpace(opts.Listen))
	}
	if strings.TrimSpace(opts.DataDir) != "" {
		args = append(args, "--data-dir", strings.TrimSpace(opts.DataDir))
	}
	if opts.WithHub {
		args = append(args, "--hub")
	}
	if opts.Offline {
		args = append(args, "--offline")
	}
	return args
}

// ensureBackgroundDaemon returns an already-running daemon or spawns a detached `nektar serve`
// child process and waits until /v1/health responds (survives terminal close!).
func ensureBackgroundDaemon(ctx context.Context, opts backgroundDaemonOpts) (*server.DaemonInfo, error) {
	effectiveNet := protocol.ResolveEffectiveNetwork(opts.Network, "")
	dir := strings.TrimSpace(opts.DataDir)
	if dir == "" {
		dir = defaultDataDirForNetwork(effectiveNet)
	}
	if info, ok := server.DetectLiveDaemon(dir); ok { //nolint:contextcheck // DetectLiveDaemon has no ctx
		reqWallet := strings.ToLower(strings.TrimSpace(opts.WalletMode))
		if reqWallet == "client" || reqWallet == "embedded" {
			_, liveMode, _ := fetchLiveWalletSummary(info)
			if liveMode != "" && !strings.EqualFold(liveMode, reqWallet) {
				if !opts.Quiet {
					fmt.Fprintf(os.Stderr, "• Switching running daemon wallet custody %s -> %s (pid %d)…\n", liveMode, reqWallet, info.PID)
				}
				restartLiveDaemonGracefully(info)
				info = nil
			}
		}
		if info != nil {
			return info, nil
		}
	}
	opts.Network = effectiveNet
	if err := os.MkdirAll(dir, 0o750); err != nil {
		return nil, fmt.Errorf("create data dir %s: %w", dir, err)
	}
	exePath, err := os.Executable()
	if err != nil || exePath == "" {
		return nil, fmt.Errorf("resolve executable: %w", err)
	}
	logPath := filepath.Join(dir, "daemon.log")
	logFile, err := os.OpenFile(logPath, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		return nil, fmt.Errorf("open daemon log %s: %w", logPath, err)
	}
	_ = sysutil.HardenSecretFileACL(logPath)

	serveArgs := buildServeArgs(opts)
	cmd, brokeAway, err := startDetachedExec(func() *exec.Cmd {
		c := exec.CommandContext(context.WithoutCancel(ctx), exePath, serveArgs...)
		c.Env = os.Environ()
		if opts.Offline {
			c.Env = append(c.Env, "NEKTAR_OFFLINE=1")
		}
		c.Stdout = logFile
		c.Stderr = logFile
		c.Stdin = nil
		return c
	})
	if err != nil {
		_ = logFile.Close()
		return nil, fmt.Errorf("start background daemon: %w", err)
	}
	_ = logFile.Close()
	if !brokeAway && !opts.Quiet {
		fmt.Fprintln(os.Stderr, "! warning: parent Windows Job Object blocked breakaway; daemon may stop when this shell exits. Run 'nektar service install' for persistent background operation.")
	}

	exited := make(chan error, 1)
	go func() {
		exited <- cmd.Wait()
	}()

	const readyTimeout = 40 * time.Second
	deadline := time.Now().Add(readyTimeout)
	progressShown := false
	startWait := time.Now()
	for time.Now().Before(deadline) {
		if info, ok := server.DetectLiveDaemon(dir); ok { //nolint:contextcheck // DetectLiveDaemon has no ctx
			return info, nil
		}
		if !opts.Quiet && !progressShown && time.Since(startWait) >= 1500*time.Millisecond {
			fmt.Fprintf(os.Stderr, "• Starting nektar daemon (waiting up to %s for /v1/health)…\n", readyTimeout)
			progressShown = true
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case wErr := <-exited:
			tail := readTailText(logPath, 600)
			if tail != "" {
				return nil, fmt.Errorf("daemon exited early (%w):\n%s", wErr, tail)
			}
			return nil, fmt.Errorf("daemon exited early: %w (see %s)", wErr, logPath)
		case <-time.After(80 * time.Millisecond):
		}
	}
	tail := readTailText(logPath, 600)
	if tail != "" {
		return nil, fmt.Errorf("daemon did not become ready within %s (see %s):\n%s", readyTimeout, logPath, tail)
	}
	return nil, fmt.Errorf("daemon did not become ready within %s (see %s)", readyTimeout, logPath)
}

func readTailText(path string, maxBytes int) string {
	b, err := os.ReadFile(path)
	if err != nil || len(b) == 0 {
		return ""
	}
	if len(b) > maxBytes {
		b = b[len(b)-maxBytes:]
	}
	return strings.TrimSpace(string(b))
}

type upFlags struct {
	opts       backgroundDaemonOpts
	handle     string
	noMemory   bool
	openOnly   bool
	offline    bool
	foreground bool
	installSvc bool
	asJSON     bool
	verbose    bool
}

func stripBoolFlag(args []string, names ...string) ([]string, bool) {
	out := make([]string, 0, len(args))
	found := false
	for _, a := range args {
		matched := false
		for _, n := range names {
			if a == "-"+n || a == "--"+n {
				matched = true
				found = true
				break
			}
		}
		if !matched {
			out = append(out, a)
		}
	}
	return out, found
}

func parseUpFlags(args []string) (upFlags, error) {
	fs := flag.NewFlagSet("up", flag.ContinueOnError)
	netName := fs.String("network", "", "Network: main (default, or follows running BSV Wallet) | testnet | memory")
	mainnetShort := fs.Bool("mainnet", false, "Shorthand for --network main")
	testnetShort := fs.Bool("testnet", false, "Shorthand for --network testnet")
	walletMode := fs.String("wallet", os.Getenv("NEKTAR_WALLET"), "Wallet custody mode: embedded (default) | auto | client")
	walletWireURL := fs.String("wallet-wire-url", os.Getenv("NEKTAR_WALLET_WIRE_URL"), "BSV Desktop / BRC-100 wire URL (default http://127.0.0.1:3321)")
	listenAddr := fs.String("listen", "", "HTTP listen address override (default 127.0.0.1:18420 main | 127.0.0.1:18430 testnet)")
	dataDir := fs.String("data-dir", "", "Data directory override")
	withHub := fs.Bool("hub", false, "Also start bare-origin LightBSV Overlay Hub on :18421")
	handleFlag := fs.String("handle", "", "Optional LightBSV handle to claim (e.g. alice -> alice@nektar.run)")
	noMemory := fs.Bool("no-memory", false, "Do not auto-start the co-located nektar-memory companion")
	openOnly := fs.Bool("open", false, "Launch the interactive terminal workspace (`nektar`) after starting")
	offline := fs.Bool("offline", false, "Start daemon in strict offline mode (zero outbound network, anchoring, or Hub/P2P sync)")
	foreground := fs.Bool("foreground", false, "Run the Nektar daemon in the foreground instead of detaching")
	installSvc := fs.Bool("install-service", false, "Install supervised OS service (launchd / systemd --user / Windows Service)")
	asJSON := fs.Bool("json", false, "Machine-readable JSON output")
	verbose := fs.Bool("verbose", false, "Show endpoints, PID, logs, and optional wallet diagnostics")
	if err := fs.Parse(args); err != nil {
		return upFlags{}, err
	}
	if *mainnetShort && strings.TrimSpace(*netName) == "" {
		*netName = "main"
	} else if *testnetShort && strings.TrimSpace(*netName) == "" {
		*netName = "testnet"
	}
	return upFlags{
		opts: backgroundDaemonOpts{
			Network:       *netName,
			WalletMode:    *walletMode,
			WalletWireURL: *walletWireURL,
			Listen:        *listenAddr,
			DataDir:       *dataDir,
			WithHub:       *withHub,
			Offline:       *offline,
			Quiet:         *asJSON,
		},
		handle:     strings.TrimSpace(*handleFlag),
		noMemory:   *noMemory,
		openOnly:   *openOnly,
		offline:    *offline,
		foreground: *foreground,
		installSvc: *installSvc,
		asJSON:     *asJSON,
		verbose:    *verbose,
	}, nil
}

func validateUpTargetDir(opts backgroundDaemonOpts) (string, error) {
	effectiveNet := protocol.ResolveEffectiveNetwork(opts.Network, "")
	targetDir := strings.TrimSpace(opts.DataDir)
	if targetDir == "" {
		targetDir = defaultDataDirForNetwork(effectiveNet)
	}
	return targetDir, nil
}

// cmdUp is the flagship 1-command zero-config onboarding path (`nektar up`):
//  1. Starts (or attaches to) the detached background pure-Go Nektar daemon
//  2. Auto-arms safe bounded trading policy
//  3. Auto-docks all detected AI apps (Claude, Codex, Hermes, OpenClaw, Antigravity, Cursor, VS Code…)
//  4. Runs a live remember/recall/groundedAnswer/verifyReceipt probe (Magic Moment #1 — works free at 0 sats)
//  5. Prints optional funding address & QR when balance is 0 and opens the paired Dashboard
func restartLiveDaemonGracefully(info *server.DaemonInfo) {
	if info == nil || info.PID <= 0 {
		return
	}
	terminatePIDGracefully(info.PID)
	stopDeadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(stopDeadline) && isPIDAlive(info.PID) {
		time.Sleep(100 * time.Millisecond)
	}
	if isPIDAlive(info.PID) {
		if p, err := os.FindProcess(info.PID); err == nil {
			_ = p.Kill()
		}
	}
	_ = os.Remove(server.DaemonInfoPath(info.DataDir))
}

func cmdUp(args []string) error {
	if cleanArgs, isFG := stripBoolFlag(args, "foreground"); isFG {
		return cmdServe(cleanArgs)
	}
	t0 := time.Now()
	cfg, err := parseUpFlags(args)
	if err != nil {
		return err
	}
	offlineDir := cfg.opts.DataDir
	if offlineDir == "" {
		offlineDir = defaultDataDirForNetwork(envOr("NEKTAR_NETWORK", "main"))
	}
	if cfg.offline || strings.TrimSpace(os.Getenv("NEKTAR_OFFLINE")) == "1" {
		cfg.offline = true
		cfg.opts.Offline = true
		_ = os.Setenv("NEKTAR_OFFLINE", "1")
		_ = os.MkdirAll(offlineDir, 0o700)
		_ = os.WriteFile(filepath.Join(offlineDir, "OFFLINE"), []byte("1\n"), 0o600)
	} else {
		_ = os.Remove(filepath.Join(offlineDir, "OFFLINE"))
	}
	if cfg.openOnly {
		if _, ok := detectDaemon(cfg.opts.DataDir, cfg.opts.Network); ok {
			cleanArgs, _ := stripBoolFlag(args, "open")
			return cmdOpen(cleanArgs)
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()

	resolvedNet, desktopProbe, probedDesktop := resolveNetworkWithWallet(ctx, cfg.opts.Network, cfg.opts.DataDir, cfg.opts.WalletWireURL)
	if cfg.opts.Network == "" {
		cfg.opts.Network = resolvedNet
		if probedDesktop && desktopProbe.Available && !cfg.asJSON && cfg.verbose {
			fmt.Fprintf(os.Stderr, "• BSV Wallet detected on %s (%s) — matching wallet network\n", resolvedNet, desktopProbe.WireURL)
		}
	}

	runtimeDesc := "pure-Go single binary (SQLite WAL · zero sidecars)"
	exePath, _ := os.Executable()
	if exePath == "" {
		exePath = "nektar"
	}
	targetDir, err := validateUpTargetDir(cfg.opts)
	if err != nil {
		return err
	}

	var svcPath, svcErr string
	var info *server.DaemonInfo
	if cfg.installSvc {
		info, svcPath, svcErr = installUpAutostartService(exePath, targetDir, cfg.opts)
	}
	if info == nil {
		info, err = ensureBackgroundDaemon(ctx, cfg.opts)
		if err != nil {
			return err
		}
	}
	if shouldPersistActiveProfile(cfg.opts.DataDir, info.Network) {
		_ = persistActiveNetworkProfile(info.Network, "")
	}
	compStatus := ensureMemoryCompanionDaemon(ctx, exePath, info, cfg.opts, cfg.noMemory)

	fundAddr, activeWalletMode, balanceSats := fetchLiveWalletSummary(info)
	if cfg.handle != "" {
		maybeClaimHandleOnUp(cfg.handle, cfg.opts.DataDir, info.Network)
	}

	if info.Network != "memory" && !probedDesktop {
		dCtx, dCancel := context.WithTimeout(ctx, 800*time.Millisecond)
		desktopProbe = nwallet.ProbeDesktopWallet(dCtx, cfg.opts.WalletWireURL)
		dCancel()
	}
	cleanDashURL := strings.TrimRight(info.URL, "/")

	elapsedMs := time.Since(t0).Milliseconds()
	if cfg.asJSON {
		return printJSON(map[string]any{
			"ok":          true,
			"elapsedMs":   elapsedMs,
			"daemon":      map[string]any{"pid": info.PID, "url": info.URL, "network": info.Network, "dataDir": info.DataDir, "version": info.Version},
			"dashboard":   cleanDashURL,
			"runtime":     runtimeDesc,
			"fundAddress": fundAddr,
			"balanceSats": balanceSats,
			"walletMode":  activeWalletMode,
			"desktop":     desktopProbe,
			"companion":   compStatus,
			"servicePath": svcPath,
			"serviceErr":  svcErr,
		})
	}

	printUpSummaryCard(upSummaryView{
		info:             info,
		elapsedMs:        elapsedMs,
		dashURL:          cleanDashURL,
		runtimeDesc:      runtimeDesc,
		fundAddr:         fundAddr,
		activeWalletMode: activeWalletMode,
		balanceSats:      balanceSats,
		desktopProbe:     desktopProbe,
		companion:        compStatus,
		svcPath:          svcPath,
		svcErr:           svcErr,
		offline:          cfg.offline,
		verbose:          cfg.verbose,
	})
	if cfg.openOnly && isStdoutTTY() && os.Getenv("CI") == "" {
		return runInteractiveHome(nil)
	}
	if !testing.Testing() {
		if selfExe, err := os.Executable(); err == nil {
			localapp.EnsureBackgroundTray(selfExe, info.DataDir, info.Network)
		}
	}
	return nil
}

type upSummaryView struct {
	info             *server.DaemonInfo
	elapsedMs        int64
	dashURL          string
	runtimeDesc      string
	fundAddr         string
	activeWalletMode string
	balanceSats      uint64
	desktopProbe     nwallet.DesktopProbeStatus
	companion        *companionDaemonStatus
	svcPath          string
	svcErr           string
	offline          bool
	verbose          bool
}

func installUpAutostartService(exePath, targetDir string, opts backgroundDaemonOpts) (*server.DaemonInfo, string, string) {
	_ = os.MkdirAll(targetDir, 0o750)
	if existing, ok := server.DetectLiveDaemon(targetDir); ok && existing != nil && existing.PID > 0 {
		terminatePIDGracefully(existing.PID)
		stopDeadline := time.Now().Add(3 * time.Second)
		for time.Now().Before(stopDeadline) && isPIDAlive(existing.PID) {
			time.Sleep(100 * time.Millisecond)
		}
	}
	p, startedBySvc, iErr := installNektarService(serviceInstallOpts{
		Name:       "nektar",
		Network:    opts.Network,
		DataDir:    targetDir,
		ListenAddr: opts.Listen,
		WalletMode: opts.WalletMode,
		WithHub:    opts.WithHub,
		Executable: exePath,
	})
	if iErr != nil {
		return nil, "", iErr.Error()
	}
	if !startedBySvc {
		return nil, p, ""
	}
	waitUntil := time.Now().Add(10 * time.Second)
	for time.Now().Before(waitUntil) {
		if dInfo, ok := server.DetectLiveDaemon(targetDir); ok {
			return dInfo, p, ""
		}
		time.Sleep(100 * time.Millisecond)
	}
	return nil, p, ""
}

func fetchLiveWalletSummary(info *server.DaemonInfo) (fundAddr, walletMode string, balanceSats uint64) {
	wOut, wErr := callLiveWallet(info, http.MethodGet, "/v1/wallet", nil)
	if wErr != nil {
		return "", "", 0
	}
	wm, ok := wOut.(map[string]any)
	if !ok {
		return "", "", 0
	}
	fundAddr, _ = wm["fundAddress"].(string)
	walletMode, _ = wm["walletMode"].(string)
	if b, ok := wm["balanceSats"].(float64); ok {
		balanceSats = uint64(b)
	}
	return fundAddr, walletMode, balanceSats
}

func printUpSummaryCard(v upSummaryView) {
	brainURL := ""
	brainUp := v.companion != nil && v.companion.Running
	if brainUp {
		brainURL = v.companion.URL
	}
	out := cli.FormatUpSummary(cli.UpSummary{
		Version:          Version,
		Network:          v.info.Network,
		PID:              v.info.PID,
		ElapsedMs:        v.elapsedMs,
		RulesURL:         v.dashURL,
		BrainURL:         brainURL,
		BrainRunning:     brainUp,
		DataDir:          v.info.DataDir,
		LogPath:          filepath.Join(v.info.DataDir, "daemon.log"),
		Offline:          v.offline,
		ArmedClients:     detectArmedGateClients(""),
		ServicePath:      v.svcPath,
		ServiceErr:       v.svcErr,
		WalletAddr:       v.fundAddr,
		WalletMode:       v.activeWalletMode,
		BalanceSats:      v.balanceSats,
		DesktopAvailable: v.desktopProbe.Available,
		DesktopWireURL:   v.desktopProbe.WireURL,
		DesktopNetwork:   v.desktopProbe.Network,
	}, v.verbose)
	fmt.Print(formatConsoleText(out))
}

// cmdStop gracefully terminates the running background Nektar daemon and optionally removes login autostart.
func cmdStop(args []string) error {
	fs := flag.NewFlagSet("down", flag.ContinueOnError)
	dataDir := fs.String("data-dir", "", "Data directory override")
	netName := fs.String("network", "", "Network override")
	uninstallSvc := fs.Bool("uninstall-service", false, "Also stop and uninstall the supervised OS service")
	verbose := fs.Bool("verbose", false, "Show stopped PIDs and endpoints")
	if err := fs.Parse(args); err != nil {
		return err
	}

	if *uninstallSvc {
		removed, err := uninstallNektarService("nektar")
		if err != nil {
			return fmt.Errorf("uninstall service: %w", err)
		}
		if removed != "" {
			fmt.Printf("Removed service: %s\n", removed)
		} else {
			fmt.Println("No supervised service installed.")
		}
	} else {
		// Stop OS service manager first so launchd KeepAlive / systemd Restart does not respawn after down.
		stopNektarService("nektar")
	}

	localapp.StopRunningInstance(resolveMemoryDataDir(*dataDir, *netName))
	info, ok := detectDaemon(*dataDir, *netName)
	if !ok || info == nil {
		if !*uninstallSvc {
			fmt.Println(formatConsoleText("○ nektar is already stopped"))
		}
		return nil
	}
	localapp.StopRunningInstance(info.DataDir)
	if info.PID <= 0 {
		return fmt.Errorf("daemon at %s has no recorded PID", info.URL)
	}
	terminatePIDGracefully(info.PID)
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if !isPIDAlive(info.PID) {
			break
		}
		time.Sleep(100 * time.Millisecond)
	}
	if isPIDAlive(info.PID) {
		if p, err := os.FindProcess(info.PID); err == nil {
			_ = p.Kill()
		}
	}
	_ = os.Remove(server.DaemonInfoPath(info.DataDir))
	if p := server.ActiveDaemonPointerPath(""); p != "" {
		if raw, err := os.ReadFile(p); err == nil && strings.Contains(string(raw), fmt.Sprintf(`"pid": %d`, info.PID)) {
			_ = os.Remove(p)
		}
	}
	compPID := stopMemoryCompanionDaemon(info.DataDir)
	if *verbose {
		if compPID > 0 {
			fmt.Printf("Stopped Memory companion (pid=%d)\n", compPID)
		}
		fmt.Printf("Stopped Rules daemon (pid=%d, network=%s, url=%s)\n", info.PID, info.Network, info.URL)
		return nil
	}
	fmt.Println(formatConsoleText("○ nektar stopped"))
	return nil
}
