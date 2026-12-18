package main

import (
	"context"
	"flag"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/kryptokrates/nektar-core/core"
	"github.com/kryptokrates/nektar/internal/server"
	nwallet "github.com/kryptokrates/nektar-core/wallet"
)

// resolveNetworkWithWallet determines the effective BSV network following:
//  1. explicit --network / --mainnet / --testnet flag or NEKTAR_NETWORK env var
//  2. explicit --data-dir / NEKTAR_DATA_DIR sentinel (or "main" if fresh)
//  3. running BSV Desktop wallet (BRC-100 loopback probe -> matches wallet's Mainnet/Testnet)
//  4. persisted ~/.nektar/active-profile.json
//  5. default "main" (BSV Mainnet, :18420, ~/.nektar/main)
func resolveNetworkWithWallet(ctx context.Context, flagNet, dataDirOverride, wireURL string) (string, nwallet.DesktopProbeStatus, bool) {
	if raw := strings.TrimSpace(flagNet); raw != "" {
		return core.NormalizeNetwork(raw), nwallet.DesktopProbeStatus{}, false
	}
	if envNet := strings.TrimSpace(os.Getenv("NEKTAR_NETWORK")); envNet != "" {
		return core.NormalizeNetwork(envNet), nwallet.DesktopProbeStatus{}, false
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
			wNet := core.NormalizeNetwork(probe.Network)
			if wNet == "main" || wNet == "testnet" {
				return wNet, probe, true
			}
		}
		return core.ResolveEffectiveNetwork("", ""), probe, true
	}
	return core.ResolveEffectiveNetwork("", ""), nwallet.DesktopProbeStatus{}, false
}

type backgroundDaemonOpts struct {
	Network       string
	WalletMode    string
	WalletWireURL string
	Listen        string
	DataDir       string
	WithHub       bool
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
	return args
}

// ensureBackgroundDaemon returns an already-running daemon or spawns a detached `nektar serve`
// child process and waits until /v1/health responds (survives terminal close!).
func ensureBackgroundDaemon(ctx context.Context, opts backgroundDaemonOpts) (*server.DaemonInfo, error) {
	effectiveNet := core.ResolveEffectiveNetwork(opts.Network, "")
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
	_ = core.HardenSecretFileACL(logPath)

	serveArgs := buildServeArgs(opts)
	cmd := exec.CommandContext(context.WithoutCancel(ctx), exePath, serveArgs...)
	cmd.Env = os.Environ()
	cmd.Stdout = logFile
	cmd.Stderr = logFile
	cmd.Stdin = nil
	detachCmd(cmd)
	if err := cmd.Start(); err != nil {
		_ = logFile.Close()
		return nil, fmt.Errorf("start background daemon: %w", err)
	}
	_ = logFile.Close()

	exited := make(chan error, 1)
	go func() {
		exited <- cmd.Wait()
	}()

	const readyTimeout = 40 * time.Second
	deadline := time.Now().Add(readyTimeout)
	progressShown := false
	startWait := time.Now()
	for time.Now().Before(deadline) {
		if info, ok := server.DetectLiveDaemon(dir); ok { //nolint:contextcheck // DetectLiveDaemon has no ctx //nolint:contextcheck // DetectLiveDaemon has no ctx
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
	s := strings.TrimSpace(string(b))
	if idx := strings.Index(s, "/pair?code="); idx >= 0 {
		end := idx + len("/pair?code=")
		for end < len(s) && s[end] != ' ' && s[end] != '\n' && s[end] != '\r' && s[end] != '\t' {
			end++
		}
		s = s[:idx] + "/pair?code=[REDACTED]" + s[end:]
	}
	return s
}

type upFlags struct {
	opts       backgroundDaemonOpts
	handle     string
	noOpen     bool
	noMemory   bool
	openOnly   bool
	offline    bool
	foreground bool
	installSvc bool
	asJSON     bool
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
	noOpen := fs.Bool("no-open", false, "Do not auto-open the Dashboard in your browser")
	noMemory := fs.Bool("no-memory", false, "Do not auto-start the co-located nektar-memory companion")
	openOnly := fs.Bool("open", false, "Open the Dashboard for an already-running daemon (starts one if stopped)")
	offline := fs.Bool("offline", false, "Initialize offline workspace + local receipt check without starting a daemon")
	foreground := fs.Bool("foreground", false, "Run the Nektar daemon in the foreground instead of detaching")
	installSvc := fs.Bool("install-service", false, "Install supervised OS service (launchd / systemd --user / Windows Service)")
	asJSON := fs.Bool("json", false, "Machine-readable JSON output")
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
			Quiet:         *asJSON,
		},
		handle:     strings.TrimSpace(*handleFlag),
		noOpen:     *noOpen,
		noMemory:   *noMemory,
		openOnly:   *openOnly,
		offline:    *offline,
		foreground: *foreground,
		installSvc: *installSvc,
		asJSON:     *asJSON,
	}, nil
}

func validateUpTargetDir(opts backgroundDaemonOpts) (string, error) {
	effectiveNet := core.ResolveEffectiveNetwork(opts.Network, "")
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
	if cleanArgs, isOffline := stripBoolFlag(args, "offline"); isOffline {
		return cmdInit(cleanArgs)
	}
	if cleanArgs, isFG := stripBoolFlag(args, "foreground"); isFG {
		return cmdServe(cleanArgs)
	}
	t0 := time.Now()
	cfg, err := parseUpFlags(args)
	if err != nil {
		return err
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
		if probedDesktop && desktopProbe.Available && !cfg.asJSON {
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
	browserDashURL, authReq := resolveOpenDashURL(info)
	cardDashURL := cleanDashURL
	if authReq && cfg.noOpen {
		cardDashURL = browserDashURL
	}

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
		dashURL:          cardDashURL,
		runtimeDesc:      runtimeDesc,
		fundAddr:         fundAddr,
		activeWalletMode: activeWalletMode,
		balanceSats:      balanceSats,
		desktopProbe:     desktopProbe,
		companion:        compStatus,
		svcPath:          svcPath,
		svcErr:           svcErr,
	})
	if cfg.openOnly && os.Getenv("CI") == "" && os.Getenv("NO_BROWSER") == "" && os.Getenv("SSH_CONNECTION") == "" {
		_ = openBrowserURL(browserDashURL)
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

func resolveOpenDashURL(info *server.DaemonInfo) (string, bool) {
	dashURL := strings.TrimRight(info.URL, "/")
	out, pErr := callLiveAPI(info, http.MethodPost, "/v1/auth/pair-code", map[string]any{})
	if pErr != nil {
		return dashURL, false
	}
	if m, ok := out.(map[string]any); ok {
		if authReq, hasKey := m["authRequired"].(bool); hasKey && !authReq {
			return dashURL, false
		}
		if code, _ := m["code"].(string); code != "" {
			return dashURL + "/pair?code=" + code, true
		}
	}
	return dashURL, false
}

func desktopNetworkMatches(nodeNet, desktopNet string) bool {
	if strings.TrimSpace(desktopNet) == "" {
		return true
	}
	n1 := core.NormalizeNetwork(nodeNet)
	n2 := core.NormalizeNetwork(desktopNet)
	return n1 == n2
}

func printUpSummaryCard(v upSummaryView) {
	var card strings.Builder
	fmt.Fprintf(&card, "\n╭─ nektar v%s UP (%s · pid %d · ready in %dms)\n", Version, v.info.Network, v.info.PID, v.elapsedMs)
	fmt.Fprintf(&card, "│ Endpoint  : %s  (headless REST + 5-tool MCP at %s/mcp)\n", v.dashURL, strings.TrimRight(v.info.URL, "/"))
	fmt.Fprintf(&card, "│ Daemon    : %s  (background · logs: %s)\n", v.info.URL, filepath.Join(v.info.DataDir, "daemon.log"))
	if v.companion != nil && v.companion.Running {
		fmt.Fprintf(&card, "│ Memory    : %s  (Markdown/Git/Obsidian engine ready)\n", v.companion.URL)
	}
	fmt.Fprintf(&card, "│ Runtime   : %s\n", v.runtimeDesc)
	if v.fundAddr != "" {
		custodyTag := "embedded BRC-100"
		if v.activeWalletMode == "client" {
			custodyTag = "BSV Desktop BRC-100 (zero local spending keys)"
		}
		fmt.Fprintf(&card, "│ Wallet    : %s (%d sats · %s)\n", v.fundAddr, v.balanceSats, custodyTag)
	}
	if v.activeWalletMode != "client" && v.desktopProbe.Available && v.balanceSats > 0 {
		if desktopNetworkMatches(v.info.Network, v.desktopProbe.Network) {
			fmt.Fprintf(&card, "│ Desktop   : BSV Desktop detected on %s (%s) — top up: `nektar wallet fund --from-desktop --sats 10000`\n", v.desktopProbe.WireURL, v.desktopProbe.Network)
		} else {
			fmt.Fprintf(&card, "│ Desktop   : BSV Desktop detected on %s (%s · different network from %s)\n", v.desktopProbe.WireURL, v.desktopProbe.Network, v.info.Network)
		}
	}
	if v.svcPath != "" {
		fmt.Fprintf(&card, "│ Autostart : installed -> %s  (remove with `nektar down --uninstall-service`)\n", v.svcPath)
	} else if v.svcErr != "" {
		fmt.Fprintf(&card, "│ Autostart : warning (%s)\n", v.svcErr)
	}
	card.WriteString("╰─\n")
	fmt.Print(formatConsoleText(card.String()))

	if (v.info.Network == "main" || v.info.Network == "testnet") && v.activeWalletMode != "client" && v.balanceSats == 0 && v.fundAddr != "" {
		fmt.Println("\nOptional funding (Rulebooks, receipts & 0-sat anchoring already work free):")
		switch {
		case v.desktopProbe.Available && desktopNetworkMatches(v.info.Network, v.desktopProbe.Network):
			fmt.Printf("  Option 1 — BSV Desktop detected on %s (%s):\n", v.desktopProbe.WireURL, v.desktopProbe.Network)
			fmt.Println(formatConsoleText("             Use BSV Desktop custody directly: `nektar up --wallet client`"))
			fmt.Println(formatConsoleText("             Or top up embedded wallet: `nektar wallet fund --from-desktop --sats 10000`"))
		case v.desktopProbe.Available:
			fmt.Printf("  Option 1 — BSV Desktop detected on %s (%s — different from this %s node):\n", v.desktopProbe.WireURL, v.desktopProbe.Network, v.info.Network)
			if core.NormalizeNetwork(v.desktopProbe.Network) == "main" {
				fmt.Println(formatConsoleText("             Switch Nektar to Mainnet to use it: `nektar up --mainnet` (or switch BSV Desktop to Testnet)."))
			} else {
				fmt.Println(formatConsoleText("             Switch BSV Desktop to Mainnet (or start Nektar on Testnet with `nektar up --testnet`)."))
			}
		default:
			fmt.Println(formatConsoleText("  Option 1 — Connect BSV Desktop wallet (:3321):"))
			fmt.Println(formatConsoleText("             Open BSV Desktop, then run `nektar up --wallet client` (or connect from the Dashboard Wallet tab)."))
		}
		if v.info.Network == "main" {
			fmt.Printf("  Option 2 — Or send BSV Mainnet funds directly to %s (5,000–10,000 sats is a few cents).\n", v.fundAddr)
		} else {
			fmt.Printf("  Option 2 — Or send BSV Testnet funds directly to %s.\n", v.fundAddr)
		}
	}

	fmt.Println("\nNext:")
	fmt.Println(`  1. Robot Judge loop: ` + "`nektar assert -ledger finance 'tx_limit(\"eur\", 5000)'`" + ` -> ` + "`nektar rule -ledger finance '...'`" + ` -> ` + "`nektar adjudicate -ledger finance -o verdict.receipt.json '...'`" + ` -> ` + "`nektar verify verdict.receipt.json`")
	fmt.Println(formatConsoleText("  2. Status: `nektar status` · Doctor: `nektar doctor` · Stop: `nektar down`"))
}

// cmdStop gracefully terminates the running background Nektar daemon and optionally removes login autostart.
func cmdStop(args []string) error {
	fs := flag.NewFlagSet("down", flag.ContinueOnError)
	dataDir := fs.String("data-dir", "", "Data directory override")
	netName := fs.String("network", "", "Network override")
	uninstallSvc := fs.Bool("uninstall-service", false, "Also stop and uninstall the supervised OS service")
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

	info, ok := detectDaemon(*dataDir, *netName)
	if !ok || info == nil {
		if !*uninstallSvc {
			fmt.Println("nektar down: no running daemon found")
		}
		return nil
	}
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
	if compPID := stopMemoryCompanionDaemon(info.DataDir); compPID > 0 {
		fmt.Printf("Stopped nektar-memory companion (pid=%d)\n", compPID)
	}
	fmt.Printf("Stopped nektar daemon (pid=%d, network=%s, url=%s)\n", info.PID, info.Network, info.URL)
	return nil
}
