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
	"github.com/kryptokrates/nektar-core/core"
	"github.com/kryptokrates/nektar/internal/cli"
	"github.com/kryptokrates/nektar-frontend/localapp"
	"github.com/kryptokrates/nektar/internal/glasswall"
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
		LoadDiscipline:     loadLocalAppDiscipline,
		IsOffline:          func() bool { return isOfflineMode(resolvedDir) },
		GlassWall: &localapp.GlassWallHost{
			Status:         glasswall.BuildHostStatus,
			SetMode:        glasswall.SaveHostMode,
			SetLearn:       glasswall.SaveHostLearn,
			NormalizeAgent: glasswall.NormalizeAgentID,
			ApplySuggested: glasswall.ApplyHostSuggested,
		},
		SetMode: func(_ context.Context, mode localapp.RuleMode, arg string) (string, error) {
			return applyLocalRuleMode(resolvedDir, mode, arg)
		},
	}
	wireLocalAppActions(&cfg, opts, effNet)
	return cfg
}

func resolveLocalAppEndpoints(dataDir, effNet string) localapp.Endpoints {
	jURL, jTok := core.DefaultDaemonURLForNetwork(effNet), ""
	if info, ok := detectDaemon(dataDir, effNet); ok && info != nil {
		jURL, jTok = info.URL, resolveLiveOperatorToken(info)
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
		return "Armed " + packID + " & synced IDE hooks", nil
	}
	cfg.OpenProofCard = func(ctx context.Context) (string, error) {
		if _, err := runSelfCLICaptured(ctx, "proof"); err != nil {
			return "", err
		}
		return "Exported & opened latest offline .proof.html Proof Card", nil
	}
	cfg.CopyPRProof = func(ctx context.Context, space string) (string, error) {
		out, err := runSelfCLICaptured(ctx, cli.BuildScopedSpaceArgs([]string{"pr", "--md"}, "--space", space)...)
		if err != nil {
			return "", err
		}
		if err := cli.CopyToClipboard(ctx, string(out)); err != nil {
			return "", err
		}
		return "Copied secret-safe PR Proof Markdown to clipboard", nil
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
			return "Memory & Rules engines running", nil
		}
		return "Rules engine running", nil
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
		return "Stopped Memory & Rules background engines", nil
	}
	cfg.ConnectAgent = func(ctx context.Context, agentID string) (string, error) {
		setupArgs := []string{"setup", "--json"}
		if clean := strings.TrimSpace(agentID); clean != "" {
			setupArgs = append(setupArgs, clean)
		}
		if _, err := runSelfCLICaptured(ctx, setupArgs...); err != nil {
			return "", err
		}
		if clean := strings.TrimSpace(agentID); clean != "" {
			return "Connected & protected " + clean, nil
		}
		return "Connected & protected detected AI agents", nil
	}
	cfg.TestRule = func(ctx context.Context, space, input string) (localapp.RuleTestResult, error) {
		out, err := runSelfCLICaptured(ctx, cli.BuildTestRuleArgs(input, space, effNet, opts.DataDir)...)
		if parsed, ok := cli.ParseRuleTestJSON(out); ok {
			return localapp.RuleTestResult{
				Input: input, Space: space, Verdict: parsed.Verdict,
				Reason: parsed.Reason, Receipt: parsed.Receipt, ElapsedMs: parsed.ElapsedMs,
			}, nil
		}
		if err != nil {
			return localapp.RuleTestResult{}, err
		}
		return localapp.RuleTestResult{Input: input, Space: space, Verdict: "ALLOWED", Reason: cli.SanitizeText(string(out))}, nil
	}
	cfg.VerifyToken = func(ctx context.Context, input string) (string, error) {
		out, err := runSelfCLICaptured(ctx, "verify", strings.TrimSpace(input))
		if err != nil {
			return "", err
		}
		return strings.TrimSpace(string(out)), nil
	}
	cfg.VerifyPayload = func(ctx context.Context, filename string, rawBytes []byte, textInput string) (string, error) {
		if len(rawBytes) == 0 {
			return cfg.VerifyToken(ctx, textInput)
		}
		ext := ".zip"
		low := strings.ToLower(strings.TrimSpace(filename))
		switch {
		case strings.HasSuffix(low, ".proof.html") || strings.HasSuffix(low, ".html"):
			ext = ".proof.html"
		case strings.HasSuffix(low, ".json"):
			ext = ".receipt.json"
		}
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
		out, err := runSelfCLICaptured(ctx, "verify", "--offline", tmpPath)
		if err != nil {
			return "", err
		}
		return strings.TrimSpace(string(out)), nil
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

func loadLocalAppTriggers() []localapp.TriggerStat {
	raw := loadGateTriggerSummary()
	out := make([]localapp.TriggerStat, 0, len(raw))
	for _, c := range raw {
		out = append(out, localapp.TriggerStat{Category: c.Category, Allowed: c.Allowed, Blocked: c.Blocked, LastAtUnix: c.LastAtUnix})
	}
	return out
}

func loadLocalAppGateDecisions() []localapp.GateDecision {
	var resp struct {
		OK     bool `json:"ok"`
		Events []struct {
			AtUnix    int64  `json:"atUnix"`
			Agent     string `json:"agent"`
			Allow     bool   `json:"allow"`
			Reason    string `json:"reason"`
			Receipt   string `json:"receipt"`
			Space     string `json:"space"`
			ToolClass string `json:"toolClass"`
		} `json:"events"`
	}
	if daemonJudgeJSON("GET", "/v1/gate/events", nil, &resp) && resp.OK {
		out := make([]localapp.GateDecision, 0, len(resp.Events))
		for _, e := range resp.Events {
			dec := "BLOCKED"
			if e.Allow {
				dec = "ALLOWED"
			}
			out = append(out, localapp.GateDecision{
				AtUnix: e.AtUnix, Agent: e.Agent, Decision: dec,
				RuleSpace: e.Space, ToolClass: e.ToolClass, Why: e.Reason, Receipt: e.Receipt,
			})
		}
		return out
	}
	raw := loadGateTriggerFile().Recent
	out := make([]localapp.GateDecision, 0, len(raw))
	for _, d := range raw {
		out = append(out, localapp.GateDecision{
			AtUnix: d.AtUnix, Agent: d.Agent, Decision: d.Decision, Category: d.Category,
			RuleSpace: d.RuleSpace, ToolClass: d.ToolClass, Why: d.Why, Receipt: d.Receipt,
		})
	}
	return out
}

func loadLocalAppDiscipline() localapp.DisciplineInfo {
	var resp struct {
		OK         bool                  `json:"ok"`
		Discipline localDisciplineConfig `json:"discipline"`
	}
	if daemonJudgeJSON("GET", "/v1/glass-wall/discipline", nil, &resp) && resp.OK {
		d := resp.Discipline
		return localapp.DisciplineInfo{RequireVerify: d.RequireVerify, TDD: d.TDD, FreezePaths: d.FreezePaths}
	}
	d := loadLocalDisciplineConfig("")
	return localapp.DisciplineInfo{RequireVerify: d.RequireVerify, TDD: d.TDD, FreezePaths: d.FreezePaths}
}

func applyLocalRuleMode(dataDir string, mode localapp.RuleMode, freezeArg string) (string, error) {
	home := resolveProtectHome("")
	offlineSentinel := filepath.Join(filepath.Clean(dataDir), "OFFLINE")
	if mode == localapp.ModeOffline {
		if strings.EqualFold(strings.TrimSpace(freezeArg), "off") || strings.EqualFold(strings.TrimSpace(freezeArg), "online") {
			_ = os.Remove(offlineSentinel)
			return "Online mode: free 32-byte Hub timestamping resumed", nil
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
	disc := loadLocalDisciplineConfig(home)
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
	if daemonJudgeJSON("POST", "/v1/glass-wall/discipline", disc, nil) {
		return msg, nil
	}
	if err := saveLocalDisciplineConfig(home, disc); err != nil {
		return "", err
	}
	return msg, nil
}

func runInteractiveHomeOpts(opts cli.RootOptions) error {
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
	tabFlag := fs.String("tab", "", "Initial sheet (brain|rules|sell|market|receipts|agents)")
	_ = fs.Bool("no-anim", false, "Compatibility no-op")
	_ = fs.Bool("inline", false, "Compatibility no-op")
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
	disc := loadLocalDisciplineConfig("")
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
