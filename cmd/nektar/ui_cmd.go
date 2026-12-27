package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/kryptokrates/nektar-core/buildinfo"
	"github.com/kryptokrates/nektar-frontend/localapp"
	"github.com/kryptokrates/nektar/internal/cli"
	"github.com/kryptokrates/nektar/internal/connprobe"
	"github.com/kryptokrates/nektar/internal/glasswall"

	"github.com/kryptokrates/nektar-core/protocol"
)

func buildLocalAppConfig(opts cli.RootOptions, autoStart bool) localapp.Config {
	effNet := resolveEffectiveNetworkForDir(opts.Network, opts.DataDir)
	if info, ok := detectDaemon(opts.DataDir, effNet); ok && info != nil && info.Network != "" {
		effNet = info.Network
	}
	resolvedDir := resolveMemoryDataDir(opts.DataDir, effNet)
	cwd, _ := os.Getwd()
	cfg := localapp.Config{
		Version:            buildinfo.CleanVersion(),
		Network:            effNet,
		DataDir:            resolvedDir,
		CWD:                cwd,
		InitialSheet:       cli.MapInitialSheetName(opts.Tab),
		AutoStartEngines:   autoStart && !opts.TrayOnly,
		StartMinimized:     opts.TrayOnly,
		OpenBrowserApp:     opts.OpenUI,
		ResolveEndpoints:   func() localapp.Endpoints { return resolveLocalAppEndpoints(opts.DataDir, effNet) },
		DetectArmedClients: func() []string { return detectArmedGateClients("") },
		LoadTriggers:       loadLocalAppTriggers,
		LoadGateDecisions:  loadLocalAppGateDecisions,
		LoadGateSnapshot:   loadLocalAppGateSnapshot,
		LoadDiscipline:     loadLocalAppDiscipline,
		IsOffline:          func() bool { return isOfflineMode(resolvedDir) },
		GlassWall: &localapp.GlassWallHost{
			Status: func(sp string) ([]map[string]any, any, bool, error) {
				u, t := hostGWEndpoint()
				return cli.HostGlassWallStatus(u, t, sp)
			},
			SetMode: func(a, sp, m string) (string, error) {
				u, t := hostGWEndpoint()
				return cli.HostGlassWallAction(u, t, map[string]any{"action": "mode", "agent": a, "space": sp, "mode": m})
			},
			SetLearn: func(a string, en bool) (string, error) {
				u, t := hostGWEndpoint()
				return cli.HostGlassWallAction(u, t, map[string]any{"action": "learn", "agent": a, "enabled": en})
			},
			NormalizeAgent: glasswall.NormalizeAgentID,
			ApplySuggested: func(a, sp string, px []string) error {
				u, t := hostGWEndpoint()
				_, e := cli.HostGlassWallAction(u, t, map[string]any{"action": "suggest_apply", "agent": a, "space": sp, "appliedPrefixes": px})
				return e
			},
		},
		SetMode: func(_ context.Context, mode localapp.RuleMode, arg string) (string, error) {
			return applyLocalRuleMode(resolvedDir, mode, arg)
		},
		HubHost: buildUIHubHost(effNet, resolvedDir),
	}
	wireLocalAppActions(&cfg, opts, effNet)
	return cfg
}

func buildUIHubHost(effNet, resolvedDir string) *localapp.HubHost {
	denyPath := resolveModerateDenyPath("", resolvedDir, effNet)
	rulesFn, addFn, rmFn := bindLocalAppDenyCallbacks(denyPath)
	return cli.BuildLocalAppHubHost(cli.LocalAppHubHostDeps{
		Network:    effNet,
		HubDir:     defaultHubDir(),
		DenyPath:   denyPath,
		DenyRules:  rulesFn,
		DenyAdd:    addFn,
		DenyRemove: rmFn,
		RunSelfCLI: runSelfCLICaptured,
	})
}

func resolveLocalAppEndpoints(dataDir, effNet string) localapp.Endpoints {
	jURL, jTok := protocol.DefaultDaemonURLForNetwork(effNet), ""
	if info, ok := detectDaemon(dataDir, effNet); ok && info != nil {
		jURL, jTok = info.URL, resolveLiveOperatorToken(info)
	}
	if jTok == "" {
		resolvedDir := resolveMemoryDataDir(dataDir, effNet)
		if rawOp, err := os.ReadFile(filepath.Join(filepath.Clean(resolvedDir), "operator-token")); err == nil { //nolint:gosec // fixed local operator-token file
			jTok = strings.TrimSpace(string(rawOp))
		}
	}
	return localapp.Endpoints{
		JudgeURL:    jURL,
		JudgeToken:  jTok,
		MemoryURL:   "http://" + companionAddrForNetwork(effNet),
		MemoryToken: readCompanionBearerToken(effNet),
	}
}

func wireLocalAppActions(cfg *localapp.Config, opts cli.RootOptions, effNet string) {
	cfg.ApplyPack = func(ctx context.Context, packID string) (string, error) {
		if _, err := runSelfCLICaptured(ctx, cli.ProtectArgsForPack(packID, effNet, opts.DataDir)...); err != nil {
			return "", err
		}
		connprobe.InvalidateCache()
		return "Armed " + packID + " & synced IDE hooks", nil
	}
	cfg.CopyHandoffSpace = func(ctx context.Context, space string) (string, error) {
		if _, err := runSelfCLICaptured(ctx, cli.BuildScopedSpaceArgs([]string{"handoff", "-copy"}, "-space", space)...); err != nil {
			return "", err
		}
		return "Copied secret-safe handoff packet for " + strings.TrimSpace(space), nil
	}
	cfg.ExportMarkdown = func(ctx context.Context, space, outDir string) (string, error) {
		if _, err := runSelfCLICaptured(ctx, cli.BuildScopedSpaceArgs([]string{"materialize", outDir, "-format", "md"}, "-space", space)...); err != nil {
			return "", err
		}
		return "Exported plain Markdown to " + outDir, nil
	}
	wireLocalAppEngineCallbacks(cfg, opts, effNet)
}

func wireLocalAppEngineCallbacks(cfg *localapp.Config, opts cli.RootOptions, effNet string) {
	cfg.StartEngines = func(ctx context.Context) (string, error) {
		bgOpts := backgroundDaemonOpts{Network: effNet, DataDir: opts.DataDir, Quiet: true}
		info, err := ensureBackgroundDaemon(ctx, bgOpts)
		if err != nil {
			return "", err
		}
		selfExe, _ := os.Executable()
		if comp := ensureMemoryCompanionDaemon(ctx, selfExe, info, bgOpts, false); comp != nil && comp.Running {
			reconcileInstalledClientsBackground(info.DataDir)
			return "Nektar background service running", nil
		}
		reconcileInstalledClientsBackground(info.DataDir)
		return "Nektar service running", nil
	}
	cfg.StopEngines = func(ctx context.Context) (string, error) {
		stopArgs := []string{"down"}
		if opts.DataDir != "" {
			stopArgs = append(stopArgs, "--data-dir", opts.DataDir)
		}
		if effNet != "" {
			stopArgs = append(stopArgs, "--network", effNet)
		}
		if _, err := runSelfCLICaptured(ctx, stopArgs...); err != nil {
			return "", err
		}
		return "Stopped Nektar background service", nil
	}
	cfg.ConnectAgent = func(ctx context.Context, agentID string) (string, error) {
		setupArgs := []string{"setup", "--json"}
		clean := strings.TrimSpace(agentID)
		if clean != "" {
			cli.SetAgentOptOut(resolveMemoryDataDir(opts.DataDir, effNet), clean, false)
			setupArgs = append(setupArgs, clean)
		}
		if _, err := runSelfCLICaptured(ctx, setupArgs...); err != nil {
			return "", err
		}
		selfExe, _ := os.Executable()
		connprobe.PinInstalledClientExecutables("", selfExe, findLocalMemoryCompanionBinary(selfExe), clean)
		connprobe.InvalidateCache()
		if clean != "" {
			return "Connected " + clean, nil
		}
		return "Connected installed AI agents", nil
	}
	cfg.DisconnectAgent = func(ctx context.Context, agentID string) (string, error) {
		clean := strings.ToLower(strings.TrimSpace(agentID))
		if clean == "" {
			return "", errors.New("agentId is required to disconnect")
		}
		cli.SetAgentOptOut(resolveMemoryDataDir(opts.DataDir, effNet), clean, true)
		selfExe, _ := os.Executable()
		if compBin := findLocalMemoryCompanionBinary(selfExe); compBin != "" {
			uCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
			_ = exec.CommandContext(uCtx, compBin, "dock", "-uninstall", clean).Run() //nolint:gosec // verified co-installed companion
			cancel()
		}
		_, credPath := resolveLocalGateIdentityAndCredPaths()
		syncGateHooksAcrossClients("", "guardrail", defaultProtectShard, credPath, []string{clean}, true)
		connprobe.InvalidateCache()
		return "Disconnected " + clean, nil
	}
	runRuleCheck := func(ctx context.Context, space, tool, input string) (localapp.RuleTestResult, error) {
		out, err := runSelfCLICaptured(ctx, cli.BuildTestRuleArgsWithTool(input, tool, space, effNet, opts.DataDir)...)
		if parsed, ok := cli.ParseRuleTestJSON(out); ok {
			return localapp.RuleTestResult{
				Input: input, Tool: tool, Space: space, Verdict: parsed.Verdict,
				Reason: parsed.Reason, Receipt: parsed.Receipt, ElapsedMs: parsed.ElapsedMs,
			}, nil
		}
		if err != nil {
			return localapp.RuleTestResult{}, err
		}
		return localapp.RuleTestResult{Input: input, Tool: tool, Space: space, Verdict: "ALLOWED", Reason: cli.SanitizeText(string(out))}, nil
	}
	cfg.TestRule = func(ctx context.Context, space, input string) (localapp.RuleTestResult, error) {
		return runRuleCheck(ctx, space, "", input)
	}
	cfg.TestRuleWithTool = runRuleCheck
	cfg.VerifyToken = func(ctx context.Context, input string) (string, error) {
		out, err := runSelfCLICaptured(ctx, "verify", "--offline", "--allow-unanchored", "--json", strings.TrimSpace(input))
		if err != nil {
			return "", err
		}
		return strings.TrimSpace(string(out)), nil
	}
	cfg.VerifyPayload = func(ctx context.Context, filename string, rawBytes []byte, textInput string) (string, error) {
		if len(rawBytes) == 0 {
			return cfg.VerifyToken(ctx, textInput)
		}
		ext := verifyTempFileExt(filename)
		tmpF, err := os.CreateTemp("", "nektar-verify-*"+ext)
		if err != nil {
			return "", err
		}
		tmpPath := tmpF.Name()
		defer func() { _ = os.Remove(tmpPath) }()
		if _, wErr := tmpF.Write(rawBytes); wErr != nil {
			_ = tmpF.Close()
			return "", wErr
		}
		_ = tmpF.Close()
		out, err := runSelfCLICaptured(ctx, "verify", "--offline", "--allow-unanchored", "--json", tmpPath)
		if err != nil {
			return "", err
		}
		return strings.TrimSpace(string(out)), nil
	}
}

func verifyTempFileExt(filename string) string {
	low := strings.ToLower(strings.TrimSpace(filename))
	switch {
	case strings.HasSuffix(low, ".receipt.json"):
		return ".receipt.json"
	case strings.HasSuffix(low, ".markdown"):
		return ".markdown"
	case strings.HasSuffix(low, ".md"):
		return ".md"
	default:
		return ".json"
	}
}

func runSelfCLICaptured(ctx context.Context, args ...string) ([]byte, error) {
	selfExe, err := os.Executable()
	if err != nil {
		return nil, err
	}
	out, runErr := exec.CommandContext(ctx, selfExe, args...).CombinedOutput() //nolint:gosec // self-invoked nektar binary
	if runErr != nil {
		if msg := strings.TrimSpace(string(out)); msg != "" {
			return out, errors.New(msg)
		}
		return out, runErr
	}
	return out, nil
}

// loadLocalAppGateSnapshot fetches GET /v1/gate/events ONCE and derives both aggregate
// trigger counters and recent decisions (eliminating duplicate Judge HTTP round-trips).
func loadLocalAppGateSnapshot() ([]localapp.TriggerStat, []localapp.GateDecision) {
	if info, ok := detectDaemon("", ""); ok && info != nil {
		if evs, fetched := cli.FetchDaemonGateEvents(info.URL, resolveLiveOperatorToken(info)); fetched {
			var agg cli.GateTriggerFile
			agg.Counters = make(map[string]cli.GateTriggerCounter)
			decisions := make([]localapp.GateDecision, 0, len(evs))
			for _, e := range evs {
				cli.AppendGateDecision(&agg, e.AtUnix, e.Agent, e.Allow, e.Reason, e.Receipt)
				dec := "BLOCKED"
				if e.Allow {
					dec = "ALLOWED"
				}
				decisions = append(decisions, localapp.GateDecision{
					AtUnix:    e.AtUnix,
					Agent:     e.Agent,
					Decision:  dec,
					RuleSpace: e.Space,
					ToolClass: e.ToolClass,
					Prefix:    e.Prefix,
					Seq:       e.Seq,
					HDP:       e.HDP,
					Why:       e.Reason,
					Receipt:   e.Receipt,
				})
			}
			sorted := cli.SortedGateCounters(agg.Counters)
			triggers := make([]localapp.TriggerStat, 0, len(sorted))
			for _, c := range sorted {
				triggers = append(triggers, localapp.TriggerStat{Category: c.Category, Allowed: c.Allowed, Blocked: c.Blocked, LastAtUnix: c.LastAtUnix})
			}
			return triggers, decisions
		}
	}
	return loadLocalAppTriggers(), loadLocalAppGateDecisions()
}

func loadLocalAppTriggers() []localapp.TriggerStat {
	raw := loadGateTriggerSummary()
	out := make([]localapp.TriggerStat, 0, len(raw))
	for _, c := range raw {
		out = append(out, localapp.TriggerStat{Category: c.Category, Allowed: c.Allowed, Blocked: c.Blocked, LastAtUnix: c.LastAtUnix})
	}
	return out
}

func loadLocalAppGateDecisions() []localapp.GateDecision {
	if info, ok := detectDaemon("", ""); ok && info != nil {
		if evs, fetched := cli.FetchDaemonGateEvents(info.URL, resolveLiveOperatorToken(info)); fetched {
			out := make([]localapp.GateDecision, 0, len(evs))
			for _, e := range evs {
				dec := "BLOCKED"
				if e.Allow {
					dec = "ALLOWED"
				}
				out = append(out, localapp.GateDecision{
					AtUnix:    e.AtUnix,
					Agent:     e.Agent,
					Decision:  dec,
					RuleSpace: e.Space,
					ToolClass: e.ToolClass,
					Prefix:    e.Prefix,
					Seq:       e.Seq,
					HDP:       e.HDP,
					Why:       e.Reason,
					Receipt:   e.Receipt,
				})
			}
			return out
		}
	}
	raw := loadDaemonGateTriggerFile("", "").Recent
	out := make([]localapp.GateDecision, 0, len(raw))
	for _, d := range raw {
		out = append(out, localapp.GateDecision{AtUnix: d.AtUnix, Agent: d.Agent, Decision: d.Decision, Category: d.Category, RuleSpace: d.RuleSpace, ToolClass: d.ToolClass, Why: d.Why, Receipt: d.Receipt})
	}
	return out
}

func hostGWEndpoint() (string, string) {
	if info, ok := detectDaemon("", ""); ok && info != nil {
		return info.URL, resolveLiveOperatorToken(info)
	}
	return "", ""
}

func loadLocalAppDiscipline() localapp.DisciplineInfo {
	d := loadDisciplineConfig("")
	return localapp.DisciplineInfo{RequireVerify: d.RequireVerify, TDD: d.TDD, FreezePaths: d.FreezePaths}
}

func applyLocalRuleMode(dataDir string, mode localapp.RuleMode, freezeArg string) (string, error) {
	offlineSentinel := filepath.Join(filepath.Clean(dataDir), "OFFLINE")
	if mode == localapp.ModeOffline {
		if strings.EqualFold(strings.TrimSpace(freezeArg), "off") || strings.EqualFold(strings.TrimSpace(freezeArg), "online") {
			_ = os.Remove(offlineSentinel)
			return "Online mode: free 32-byte Hub Clock Anchoring resumed", nil
		}
		if err := os.MkdirAll(filepath.Dir(offlineSentinel), 0o700); err != nil {
			return "", err
		}
		if err := os.WriteFile(offlineSentinel, []byte("1\n"), 0o600); err != nil {
			return "", err
		}
		return "Mode: Offline sentinel set (restart daemon with `nektar down && nektar up --offline`)", nil
	}
	_ = os.Remove(offlineSentinel)
	disc := loadDisciplineConfig(dataDir)
	disc.UpdatedAt = time.Now().Unix()
	var msg string
	switch mode {
	case localapp.ModeGuardrail:
		disc.RequireVerify, disc.TDD, disc.FreezePaths = false, false, nil
		msg = "Mode: Guardrail (baseline rules active)"
	case localapp.ModeStrict:
		disc.RequireVerify, disc.TDD, disc.FreezePaths = true, true, nil
		msg = "Mode: Strict (require-verify + Smart TDD active)"
	case localapp.ModeFreeze:
		paths := parseLocalFreezePaths(freezeArg)
		if len(paths) == 0 {
			paths = disc.FreezePaths
		}
		if len(paths) == 0 {
			paths = []string{"."}
		}
		disc.FreezePaths = paths
		msg = fmt.Sprintf("Mode: Freeze [%s]", strings.Join(paths, ", "))
	default:
		return "Mode unchanged", nil
	}
	if err := saveDisciplineConfig(dataDir, disc); err != nil {
		return "", err
	}
	return msg, nil
}

func runInteractiveHomeOpts(opts cli.RootOptions) error {
	if selfExe, err := os.Executable(); err == nil && selfExe != "" {
		cli.EnsureUserPathForBinary(selfExe)
	}
	explicitGUI := (opts.TrayOnly || opts.OpenUI) && os.Getenv("NEKTAR_NO_TTY") != "1" && os.Getenv("NEKTAR_NO_GUI") != "1"
	if (!explicitGUI && !isStdoutTTY()) || strings.TrimSpace(os.Getenv("CI")) != "" {
		return errors.New("local control panel requires an interactive desktop/TTY session (use `nektar -p`, `nektar status --json`, or `nektar status --line` in scripts/CI)")
	}
	cfg := buildLocalAppConfig(opts, true)
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	err := localapp.Run(ctx, cfg)
	if errors.Is(err, localapp.ErrDesktopWindowUnavailable) {
		var statusArgs []string
		if opts.DataDir != "" {
			statusArgs = append(statusArgs, "--data-dir", opts.DataDir)
		}
		if opts.Network != "" {
			statusArgs = append(statusArgs, "--network", opts.Network)
		}
		return cmdStatus(statusArgs)
	}
	return err
}

func runInteractiveHome(args []string) error {
	fs := flag.NewFlagSet("nektar", flag.ContinueOnError)
	dataDir := fs.String("data-dir", "", "Data directory override")
	tabFlag := fs.String("tab", "", "Initial sheet (live|memory|vault|rules|proofs|wallet|agents)")
	trayOnly := fs.Bool("tray", false, "Start minimized in the Windows System Tray")
	openUI := fs.Bool("open", false, "Open the native Nektar Control Panel window")
	refresh := fs.Duration("refresh", 5*time.Second, "Auto-refresh interval")
	getNet := registerNetworkFlags(fs, "")
	if _, err := parseMemoryArgs(fs, args); err != nil {
		return err
	}
	return runInteractiveHomeOpts(cli.RootOptions{
		DataDir: *dataDir, Network: getNet(), Tab: *tabFlag, Refresh: *refresh, TrayOnly: *trayOnly, OpenUI: *openUI,
	})
}

func runPrintModeOpts(opts cli.RootOptions) error {
	input := strings.TrimSpace(strings.Join(opts.Args, " "))
	switch input {
	case "-":
		input = cli.ReadOptionalPipeStdin(os.Stdin, true)
	case "":
		input = cli.ReadOptionalPipeStdin(os.Stdin, false)
	}
	effNet := resolveEffectiveNetworkForDir(opts.Network, opts.DataDir)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	return cli.RunHeadlessPrint(ctx, cli.PrintOptions{
		Version:     buildinfo.CleanVersion(),
		Input:       input,
		Limit:       opts.Limit,
		AsJSON:      opts.AsJSON,
		MemoryURL:   "http://" + companionAddrForNetwork(effNet),
		MemoryToken: readCompanionBearerToken(effNet),
		Out:         os.Stdout,
		VerifyFn: func(tok string, jsonOut bool) error {
			if jsonOut {
				return cmdVerify([]string{tok, "--json"})
			}
			return cmdVerify([]string{tok})
		},
	})
}

func runStreamJSONOpts(opts cli.RootOptions) error {
	effNet := resolveEffectiveNetworkForDir(opts.Network, opts.DataDir)
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	return cli.StreamMemoryEventsNDJSON(ctx, "http://"+companionAddrForNetwork(effNet), readCompanionBearerToken(effNet), os.Stdout)
}

func printStatusLine(dataDir, netName string) error {
	effNet := resolveEffectiveNetworkForDir(netName, dataDir)
	_, rulesOnline := detectDaemon(dataDir, effNet)
	disc := loadDisciplineConfig("")
	mode := "Guardrail"
	switch {
	case len(disc.FreezePaths) > 0:
		mode = "Freeze"
	case disc.RequireVerify || disc.TDD:
		mode = "Strict"
	}
	brainOnline := false
	totalNotes, drifted := 0, 0
	if effNet != "memory" {
		ctx, cancel := context.WithTimeout(context.Background(), 1000*time.Millisecond)
		if hs, ok := fetchCompanionHygieneSummary(ctx, effNet); ok {
			brainOnline = true
			totalNotes = hs.PublicNotes + hs.WorkingMemoryNotes + hs.LockedVaultNotes
			drifted = hs.DriftedNotes
		} else if probeCompanionHealth(ctx, "http://"+companionAddrForNetwork(effNet)) {
			brainOnline = true
		}
		cancel()
	}
	fmt.Println(cli.FormatOneLineStatus(mode, rulesOnline, brainOnline, totalNotes, drifted))
	return nil
}

func cmdAgentsList(args []string) error {
	fs := flag.NewFlagSet("agents", flag.ContinueOnError)
	asJSON := fs.Bool("json", false, "Machine-readable JSON output")
	dataDir := fs.String("data-dir", "", "Data directory override")
	getNet := registerNetworkFlags(fs, "")
	if _, err := parseMemoryArgs(fs, args); err != nil {
		return err
	}
	effNet := resolveEffectiveNetworkForDir(getNet(), *dataDir)
	armed := detectArmedGateClients("")
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	clients, rows := cli.FetchDockClients(ctx, "http://"+companionAddrForNetwork(effNet), readCompanionBearerToken(effNet), armed)
	if *asJSON {
		return printJSON(map[string]any{"ok": true, "armedRules": armed, "agents": clients})
	}
	fmt.Print(formatConsoleText(cli.FormatAgentsSummary(rows, armed)))
	return nil
}

func reconcileInstalledClientsBackground(dataDir string) {
	if os.Getenv("NEKTAR_ISOLATED_DAEMON") == "1" || os.Getenv("NEKTAR_NO_AUTO_CONNECT") == "1" || isTempDirPath(dataDir) {
		return
	}
	selfExe, err := os.Executable()
	if err != nil || strings.TrimSpace(selfExe) == "" || strings.Contains(strings.ToLower(filepath.Base(selfExe)), ".test") {
		return
	}
	dir := strings.TrimSpace(dataDir)
	if dir == "" {
		dir = defaultDataDirForNetwork("main")
	}
	go func() {
		optOuts := cli.ReadAgentOptOuts(dir)
		compBin := findLocalMemoryCompanionBinary(selfExe)
		_, credPath := resolveLocalGateIdentityAndCredPaths()
		for _, sp := range connprobe.AllClientSpecs() {
			if !sp.TopTier || optOuts[sp.ID] || connprobe.ResolveHostAppPath("", sp.ID) == "" {
				continue
			}
			connprobe.EnsureAndPinClients("", selfExe, compBin, sp.ID, true)
			if _, sErr := os.Stat(credPath); sErr == nil {
				syncGateHooksAcrossClients("", "guardrail", defaultProtectShard, credPath, []string{sp.ID}, false)
			}
		}
	}()
}
