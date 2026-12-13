package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"

	"github.com/kardianos/service"

	"github.com/kryptokrates/nektar/internal/server"
)

type serviceInstallOpts struct {
	Name         string
	Network      string
	Confirm      string
	DataDir      string
	ListenAddr   string
	WalletMode   string
	PublicURL    string
	Hosts        string
	WithHub      bool
	EnableMarket bool
	SystemWide   bool
	Executable   string
}

type nektarServiceProgram struct {
	serveArgs []string
	serveFn   func(context.Context, []string) error

	mu     sync.Mutex
	cancel context.CancelFunc
	done   chan error
}

func (p *nektarServiceProgram) Start(_ service.Service) error {
	p.mu.Lock()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	p.cancel = cancel
	p.done = done
	fn := p.serveFn
	if fn == nil {
		fn = cmdServeWithContext
	}
	args := append([]string(nil), p.serveArgs...)
	p.mu.Unlock()

	go func() {
		done <- fn(ctx, args)
	}()
	return nil
}

func (p *nektarServiceProgram) Stop(_ service.Service) error {
	p.mu.Lock()
	cancel := p.cancel
	done := p.done
	p.mu.Unlock()

	if cancel != nil {
		cancel()
	}
	if done != nil {
		select {
		case err := <-done:
			_ = err
		case <-time.After(15 * time.Second):
			return errors.New("service stop timed out waiting for nektar serve shutdown")
		}
	}
	return nil
}

func buildServiceConfig(opts serviceInstallOpts) (*service.Config, error) {
	name := strings.TrimSpace(opts.Name)
	if name == "" {
		name = "nektar"
	}
	netName := strings.ToLower(strings.TrimSpace(opts.Network))
	if netName == "" {
		netName = strings.ToLower(strings.TrimSpace(envOr("NEKTAR_NETWORK", "main")))
	}
	if netName == "mainnet" {
		netName = "main"
	}

	execPath, err := resolveServiceExecutable(opts.Executable)
	if err != nil {
		return nil, err
	}

	dataDir := strings.TrimSpace(opts.DataDir)
	if dataDir == "" {
		dataDir = defaultDataDirForNetwork(netName)
	}
	if absDir, absErr := filepath.Abs(dataDir); absErr == nil {
		dataDir = absDir
	}

	listen := strings.TrimSpace(opts.ListenAddr)
	if listen == "" {
		listen = "127.0.0.1:" + envOr("NEKTAR_HTTP_PORT", DefaultLocalPort)
	}

	args := buildServiceRunArgs(netName, dataDir, listen, opts)
	envVars := buildServiceEnvVars(netName, dataDir, opts.EnableMarket)

	svcOpts := service.KeyValue{
		"Restart":   "on-failure",
		"KeepAlive": true,
		"RunAtLoad": true,
	}
	if !opts.SystemWide && runtime.GOOS != "windows" {
		svcOpts["UserService"] = true
	}

	return &service.Config{
		Name:        name,
		DisplayName: "Nektar Verifiable AI Memory Daemon",
		Description: "Private memory and verifiable execution traces across AI apps, anchored on BSV (nektar.run)",
		Executable:  execPath,
		Arguments:   args,
		Option:      svcOpts,
		EnvVars:     envVars,
	}, nil
}

func resolveServiceExecutable(explicit string) (string, error) {
	if execPath := strings.TrimSpace(explicit); execPath != "" {
		return execPath, nil
	}
	exe, err := os.Executable()
	if err != nil {
		return "", fmt.Errorf("resolve executable path: %w", err)
	}
	if resolved, rErr := filepath.EvalSymlinks(exe); rErr == nil {
		return resolved, nil
	}
	return exe, nil
}

func buildServiceRunArgs(netName, dataDir, listen string, opts serviceInstallOpts) []string {
	args := []string{
		"service", "run",
		"--network", netName,
		"--data-dir", dataDir,
		"--listen", listen,
	}
	if w := strings.TrimSpace(opts.WalletMode); w != "" {
		args = append(args, "--wallet", w)
	}
	if u := strings.TrimSpace(opts.PublicURL); u != "" {
		args = append(args, "--public-url", u)
	}
	if h := strings.TrimSpace(opts.Hosts); h != "" {
		args = append(args, "--hosts", h)
	}
	if opts.WithHub {
		args = append(args, "--hub")
	}
	if opts.EnableMarket {
		args = append(args, "--enable-market")
	}
	return args
}

func buildServiceEnvVars(netName, dataDir string, enableMarket bool) map[string]string {
	envVars := map[string]string{
		"NEKTAR_NETWORK":  netName,
		"NEKTAR_DATA_DIR": dataDir,
	}
	if enableMarket {
		envVars["NEKTAR_ENABLE_MARKET"] = "1"
	}
	for _, passthrough := range []string{
		"NEKTAR_WALLET",
		"NEKTAR_WALLET_WIRE_URL",
		"NEKTAR_ENABLE_MARKET",
		"NEKTAR_TOOL_PROFILE",
		"NEKTAR_SPONSOR_NOTARIZE_URL",
		"NEKTAR_BACKUP_DIR",
		"NEKTAR_BACKUP_BSTORE_URL",
		"NEKTAR_BACKUP_INDEX_PATH",
		"NEKTAR_BACKUP_INTERVAL",
		"NEKTAR_BACKUP_KEEP",
		"NEKTAR_MAX_MTP_DRIFT_MIN",
	} {
		if v := strings.TrimSpace(os.Getenv(passthrough)); v != "" {
			envVars[passthrough] = v
		}
	}
	return envVars
}

func useWindowsUserTask(systemWide bool) bool {
	return runtime.GOOS == "windows" && !systemWide
}

func windowsUserTaskName(name string) string {
	clean := strings.TrimSpace(name)
	if clean == "" || strings.EqualFold(clean, "nektar") {
		return "Nektar"
	}
	var b strings.Builder
	b.WriteString("Nektar-")
	for _, r := range clean {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '-' || r == '_' {
			b.WriteRune(r)
		} else {
			b.WriteByte('-')
		}
	}
	return b.String()
}

func quoteWindowsTaskArg(arg string) string {
	if arg == "" {
		return `""`
	}
	if !strings.ContainsAny(arg, " \t\"") {
		return arg
	}
	return `"` + strings.ReplaceAll(arg, `"`, `\"`) + `"`
}

func formatWindowsTaskCommandLine(execPath string, args []string) string {
	parts := make([]string, 0, len(args)+1)
	parts = append(parts, quoteWindowsTaskArg(execPath))
	for _, a := range args {
		parts = append(parts, quoteWindowsTaskArg(a))
	}
	return strings.Join(parts, " ")
}

func buildWindowsUserTaskCommand(cfg *service.Config) string {
	taskArgs := make([]string, 0, len(cfg.Arguments))
	for i, a := range cfg.Arguments {
		if i == 1 && a == "run" {
			taskArgs = append(taskArgs, "autostart")
			continue
		}
		taskArgs = append(taskArgs, a)
	}
	cmdLine := formatWindowsTaskCommandLine(cfg.Executable, taskArgs)
	if len(cmdLine) <= 255 {
		return cmdLine
	}
	// Guard schtasks.exe's 261-character /TR limit by omitting --data-dir when it matches the network default.
	netName := cfg.EnvVars["NEKTAR_NETWORK"]
	defDir := defaultDataDirForNetwork(netName)
	if absDef, err := filepath.Abs(defDir); err == nil {
		defDir = absDef
	}
	compact := make([]string, 0, len(taskArgs))
	for i := 0; i < len(taskArgs); i++ {
		if taskArgs[i] == "--data-dir" && i+1 < len(taskArgs) && strings.EqualFold(taskArgs[i+1], defDir) {
			i++
			continue
		}
		compact = append(compact, taskArgs[i])
	}
	return formatWindowsTaskCommandLine(cfg.Executable, compact)
}

func buildWindowsUserTaskCreateArgs(cfg *service.Config) []string {
	return []string{
		"/Create",
		"/F",
		"/SC", "ONLOGON",
		"/RL", "LIMITED",
		"/TN", windowsUserTaskName(cfg.Name),
		"/TR", buildWindowsUserTaskCommand(cfg),
	}
}

func schtasksBinaryPath() string {
	if p, err := exec.LookPath("schtasks.exe"); err == nil {
		return p
	}
	return "schtasks.exe"
}

func runSchtasks(ctx context.Context, args ...string) error {
	tCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	bin := schtasksBinaryPath()
	cmd := exec.CommandContext(tCtx, bin, args...) //nolint:gosec // G204: validated local schtasks.exe arguments
	out, err := cmd.CombinedOutput()
	if err != nil {
		trimmed := strings.TrimSpace(string(out))
		if trimmed != "" {
			return fmt.Errorf("schtasks %s: %w (%s)", args[0], err, trimmed)
		}
		return fmt.Errorf("schtasks %s: %w", args[0], err)
	}
	return nil
}

func isWindowsUserTaskInstalled(ctx context.Context, taskName string) bool {
	return runSchtasks(ctx, "/Query", "/TN", taskName) == nil
}

func stopWindowsUserDaemon(opts serviceInstallOpts) {
	info, ok := detectDaemon(opts.DataDir, opts.Network)
	if !ok || info == nil || info.PID <= 0 {
		return
	}
	terminatePIDGracefully(info.PID)
	deadline := time.Now().Add(4 * time.Second)
	for time.Now().Before(deadline) && isPIDAlive(info.PID) {
		time.Sleep(100 * time.Millisecond)
	}
	if isPIDAlive(info.PID) {
		if p, err := os.FindProcess(info.PID); err == nil {
			_ = p.Kill()
		}
	}
	_ = os.Remove(server.DaemonInfoPath(info.DataDir))
}

func cmdService(args []string) error {
	if len(args) == 0 || isHelpArg(args[0]) {
		printServiceUsage()
		return nil
	}
	action := strings.ToLower(strings.TrimSpace(args[0]))
	subArgs := args[1:]

	if action == "run" {
		return cmdServiceRun(subArgs)
	}
	if action == "autostart" {
		return cmdServiceAutostart(subArgs)
	}

	opts, err := parseServiceFlags(action, subArgs)
	if err != nil {
		return err
	}
	if useWindowsUserTask(opts.SystemWide) {
		return cmdWindowsUserTaskService(context.Background(), action, opts)
	}

	cfg, err := resolveServiceConfig(action, opts)
	if err != nil {
		return err
	}
	svc, err := service.New(&nektarServiceProgram{}, cfg)
	if err != nil {
		return err
	}

	switch action {
	case "install":
		return cmdServiceInstall(svc, cfg)
	case "uninstall":
		if err := svc.Uninstall(); err != nil {
			return err
		}
		fmt.Printf("uninstalled service %q (%s)\n", cfg.Name, svc.Platform())
		return nil
	case "start", "stop", "restart":
		if err := service.Control(svc, action); err != nil {
			return err
		}
		fmt.Printf("service %q %s ok (%s)\n", cfg.Name, action, svc.Platform())
		return nil
	case "status":
		return cmdServiceStatus(svc, cfg)
	default:
		printServiceUsage()
		return fmt.Errorf("unknown service action %q", action)
	}
}

func cmdWindowsUserTaskService(ctx context.Context, action string, opts serviceInstallOpts) error {
	taskName := windowsUserTaskName(opts.Name)
	switch action {
	case "install":
		cfg, err := buildServiceConfig(opts)
		if err != nil {
			return err
		}
		createArgs := buildWindowsUserTaskCreateArgs(cfg)
		if err := runSchtasks(ctx, createArgs...); err != nil {
			return err
		}
		return printJSON(map[string]any{
			"ok":         true,
			"action":     "install",
			"platform":   "windows-task",
			"name":       taskName,
			"executable": cfg.Executable,
			"arguments":  createArgs,
			"nextStep":   fmt.Sprintf("Run `nektar service start --name %s` to launch the supervised daemon.", opts.Name),
		})
	case "uninstall":
		stopWindowsUserDaemon(opts)
		if err := runSchtasks(ctx, "/Delete", "/F", "/TN", taskName); err != nil {
			return err
		}
		fmt.Printf("uninstalled service %q (windows-task)\n", taskName)
		return nil
	case "start":
		if err := runSchtasks(ctx, "/Run", "/TN", taskName); err != nil {
			return err
		}
		fmt.Printf("service %q start ok (windows-task)\n", taskName)
		return nil
	case "stop":
		stopWindowsUserDaemon(opts)
		fmt.Printf("service %q stop ok (windows-task)\n", taskName)
		return nil
	case "restart":
		stopWindowsUserDaemon(opts)
		if err := runSchtasks(ctx, "/Run", "/TN", taskName); err != nil {
			return err
		}
		fmt.Printf("service %q restart ok (windows-task)\n", taskName)
		return nil
	case "status":
		statusText := "not_installed"
		if isWindowsUserTaskInstalled(ctx, taskName) {
			statusText = "stopped"
			if _, live := detectDaemon(opts.DataDir, opts.Network); live { //nolint:contextcheck // detectDaemon inspects local daemon.json + loopback health
				statusText = "running"
			}
		}
		return printJSON(map[string]any{
			"ok":       true,
			"name":     taskName,
			"platform": "windows-task",
			"status":   statusText,
		})
	default:
		printServiceUsage()
		return fmt.Errorf("unknown service action %q", action)
	}
}

// installNektarService unifies `nektar up --install-service` with `nektar ops service install`:
// per-user LaunchAgent / systemd --user on macOS & Linux, and non-admin per-user ONLOGON
// Windows Scheduled Task by default (`--system` opts into system-wide SCM/daemon supervision).
func installNektarService(opts serviceInstallOpts) (string, bool, error) {
	cfg, err := buildServiceConfig(opts)
	if err != nil {
		return "", false, err
	}
	if useWindowsUserTask(opts.SystemWide) {
		taskName := windowsUserTaskName(cfg.Name)
		stopWindowsUserDaemon(opts)
		if sErr := runSchtasks(context.Background(), buildWindowsUserTaskCreateArgs(cfg)...); sErr != nil {
			return "", false, sErr
		}
		started := cmdServiceAutostart(cfg.Arguments[2:]) == nil
		return "windows-task:" + taskName, started, nil
	}
	svc, err := service.New(&nektarServiceProgram{}, cfg)
	if err != nil {
		return "", false, err
	}
	_ = service.Control(svc, "stop")
	_ = svc.Uninstall()
	if err := svc.Install(); err != nil {
		return "", false, err
	}
	started := service.Control(svc, "start") == nil
	return fmt.Sprintf("%s:%s", svc.Platform(), cfg.Name), started, nil
}

func stopNektarService(name string) {
	if strings.TrimSpace(name) == "" {
		name = "nektar"
	}
	if useWindowsUserTask(false) {
		stopWindowsUserDaemon(serviceInstallOpts{Name: name})
		return
	}
	cfg, err := resolveServiceConfig("stop", serviceInstallOpts{Name: name})
	if err != nil {
		return
	}
	if svc, sErr := service.New(&nektarServiceProgram{}, cfg); sErr == nil {
		_ = service.Control(svc, "stop")
	}
}

func uninstallNektarService(name string) (string, error) {
	if strings.TrimSpace(name) == "" {
		name = "nektar"
	}
	if useWindowsUserTask(false) {
		ctx := context.Background()
		taskName := windowsUserTaskName(name)
		stopWindowsUserDaemon(serviceInstallOpts{Name: name})
		if !isWindowsUserTaskInstalled(ctx, taskName) {
			return "", nil
		}
		if err := runSchtasks(ctx, "/Delete", "/F", "/TN", taskName); err != nil {
			return "", err
		}
		return "windows-task:" + taskName, nil
	}
	cfg, err := resolveServiceConfig("uninstall", serviceInstallOpts{Name: name})
	if err != nil {
		return "", err
	}
	svc, err := service.New(&nektarServiceProgram{}, cfg)
	if err != nil {
		return "", err
	}
	_ = service.Control(svc, "stop")
	if uErr := svc.Uninstall(); uErr != nil {
		if errors.Is(uErr, service.ErrNotInstalled) {
			return "", nil
		}
		return "", uErr
	}
	return fmt.Sprintf("%s:%s", svc.Platform(), cfg.Name), nil
}

func cmdServiceRun(subArgs []string) error {
	if envFile := strings.TrimSpace(os.Getenv("NEKTAR_SERVICE_ENV_FILE")); envFile != "" {
		if err := loadServiceEnvFile(envFile); err != nil {
			return fmt.Errorf("load service env file %s: %w", envFile, err)
		}
	}
	prog := &nektarServiceProgram{serveArgs: subArgs}
	svc, err := service.New(prog, &service.Config{
		Name:        "nektar",
		DisplayName: "Nektar Verifiable AI Memory Daemon",
	})
	if err != nil {
		return err
	}
	return svc.Run()
}

// cmdServiceAutostart launches a windowless detached background daemon and exits immediately,
// used by the non-admin Windows ONLOGON Scheduled Task so zero console window remains on the desktop.
func cmdServiceAutostart(subArgs []string) error {
	opts, err := parseServiceFlags("autostart", subArgs)
	if err != nil {
		return err
	}
	if u := strings.TrimSpace(opts.PublicURL); u != "" {
		_ = os.Setenv("NEKTAR_PUBLIC_URL", u)
	}
	if h := strings.TrimSpace(opts.Hosts); h != "" {
		_ = os.Setenv("NEKTAR_MARKET_HOSTS", h)
	}
	_, err = ensureBackgroundDaemon(context.Background(), backgroundDaemonOpts{
		Network:      opts.Network,
		Confirm:      opts.Confirm,
		WalletMode:   opts.WalletMode,
		Listen:       opts.ListenAddr,
		DataDir:      opts.DataDir,
		WithHub:      opts.WithHub,
		EnableMarket: opts.EnableMarket,
		Quiet:        true,
	})
	return err
}

func parseServiceFlags(action string, subArgs []string) (serviceInstallOpts, error) {
	fs := flag.NewFlagSet("service "+action, flag.ContinueOnError)
	nameFlag := fs.String("name", "nektar", "OS service name")
	netFlag := fs.String("network", "", "Network (main|testnet)")
	confirmFlag := fs.String("confirm", "", "Deprecated no-op flag")
	dataDirFlag := fs.String("data-dir", "", "Data directory override")
	listenFlag := fs.String("listen", "", "HTTP listen address (default 127.0.0.1:18420)")
	walletFlag := fs.String("wallet", os.Getenv("NEKTAR_WALLET"), "Wallet custody mode (auto|embedded|client)")
	publicURLFlag := fs.String("public-url", os.Getenv("NEKTAR_PUBLIC_URL"), "Publicly reachable HTTP base URL")
	hostsFlag := fs.String("hosts", os.Getenv("NEKTAR_MARKET_HOSTS"), "Comma-separated market hub URLs")
	withHub := fs.Bool("hub", os.Getenv("NEKTAR_EMBED_HUB") == "1", "Mount embedded overlay hub")
	enableMarket := fs.Bool("enable-market", envMarketEnabled(), "Enable opt-in Capsule market and 8-tool MCP profile")
	systemWide := fs.Bool("system", false, "Install as a system-wide service instead of user-level service")
	if err := fs.Parse(subArgs); err != nil {
		return serviceInstallOpts{}, err
	}
	return serviceInstallOpts{
		Name:         *nameFlag,
		Network:      *netFlag,
		Confirm:      *confirmFlag,
		DataDir:      *dataDirFlag,
		ListenAddr:   *listenFlag,
		WalletMode:   *walletFlag,
		PublicURL:    *publicURLFlag,
		Hosts:        *hostsFlag,
		WithHub:      *withHub,
		EnableMarket: *enableMarket,
		SystemWide:   *systemWide,
	}, nil
}

func resolveServiceConfig(action string, opts serviceInstallOpts) (*service.Config, error) {
	if action == "install" {
		return buildServiceConfig(opts)
	}
	svcOpts := service.KeyValue{}
	if !opts.SystemWide && runtime.GOOS != "windows" {
		svcOpts["UserService"] = true
	}
	return &service.Config{
		Name:        strings.TrimSpace(opts.Name),
		DisplayName: "Nektar Verifiable AI Memory Daemon",
		Option:      svcOpts,
	}, nil
}

func cmdServiceInstall(svc service.Service, cfg *service.Config) error {
	if err := svc.Install(); err != nil {
		return err
	}
	resp := map[string]any{
		"ok":         true,
		"action":     "install",
		"platform":   svc.Platform(),
		"name":       cfg.Name,
		"executable": cfg.Executable,
		"arguments":  cfg.Arguments,
		"nextStep":   fmt.Sprintf("Run `nektar service start --name %s` to launch the supervised daemon.", cfg.Name),
	}
	out, _ := json.MarshalIndent(resp, "", "  ")
	fmt.Println(string(out))
	return nil
}

func cmdServiceStatus(svc service.Service, cfg *service.Config) error {
	st, err := svc.Status()
	statusText := "unknown"
	switch st {
	case service.StatusRunning:
		statusText = "running"
	case service.StatusStopped:
		statusText = "stopped"
	}
	if errors.Is(err, service.ErrNotInstalled) {
		statusText = "not_installed"
		err = nil
	}
	out, _ := json.MarshalIndent(map[string]any{
		"ok":       err == nil,
		"name":     cfg.Name,
		"platform": svc.Platform(),
		"status":   statusText,
	}, "", "  ")
	fmt.Println(string(out))
	return err
}

func printServiceUsage() {
	fmt.Println(`nektar service — Cross-platform per-user OS login autostart (launchd / systemd --user / Windows Scheduled Task)

Usage:
  nektar service install   [--name nektar] [--network main|testnet] [--data-dir <dir>] [--listen 127.0.0.1:18420] [--wallet embedded|client] [--hub] [--enable-market] [--system]
  nektar service start     [--name nektar] [--system]
  nektar service stop      [--name nektar] [--system]
  nektar service restart   [--name nektar] [--system]
  nektar service status    [--name nektar] [--system]
  nektar service uninstall [--name nektar] [--system]`)
}

// loadServiceEnvFile loads KEY=VALUE pairs from a 0600 secrets env file into the process
// environment without overriding variables already explicitly set by the caller.
func loadServiceEnvFile(path string) error {
	raw, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	for line := range strings.SplitSeq(string(raw), "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		k, v, ok := strings.Cut(line, "=")
		if !ok {
			continue
		}
		k = strings.TrimSpace(k)
		v = strings.TrimSpace(v)
		if k == "" {
			continue
		}
		if strings.TrimSpace(os.Getenv(k)) == "" {
			_ = os.Setenv(k, v)
		}
	}
	return nil
}
