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
	"github.com/kryptokrates/nektar-tui/tui"
	"github.com/kryptokrates/nektar/internal/cli"
)

func buildTUIConfig(opts cli.RootOptions, autoStart bool) tui.Config {
	effNet := resolveEffectiveNetworkForDir(opts.Network, opts.DataDir)
	judgeURL, judgeTok := core.DefaultDaemonURLForNetwork(effNet), ""
	if info, ok := detectDaemon(opts.DataDir, effNet); ok && info != nil {
		judgeURL, judgeTok = info.URL, resolveLiveOperatorToken(info)
		if info.Network != "" {
			effNet = info.Network
		}
	}
	resolvedDir := resolveMemoryDataDir(opts.DataDir, effNet)
	refresh := opts.Refresh
	if refresh <= 0 {
		refresh = 5 * time.Second
	}

	return tui.Config{
		Version:            buildinfo.CleanVersion(),
		Network:            effNet,
		DataDir:            resolvedDir,
		JudgeURL:           judgeURL,
		JudgeToken:         judgeTok,
		MemoryURL:          "http://" + companionAddrForNetwork(effNet),
		MemoryToken:        readCompanionBearerToken(effNet),
		InitialTab:         tui.ParseTabName(opts.Tab),
		SkipIntro:          opts.NoAnim,
		InlineMode:         opts.Inline,
		AutoStartEngines:   autoStart,
		RefreshInterval:    refresh,
		DetectArmedClients: func() []string { return detectArmedGateClients("") },
		LoadTriggers:       loadTUITriggers,
		LoadDiscipline:     loadTUIDiscipline,
		IsOffline:          func() bool { return isOfflineMode(resolvedDir) },
		SetMode: func(_ context.Context, mode tui.RuleMode, arg string) (string, error) {
			return applyTUIRuleMode(resolvedDir, mode, arg)
		},
		OpenProofCard: func(ctx context.Context) (string, error) {
			if _, err := runSelfCLICaptured(ctx, "proof"); err != nil {
				return "", err
			}
			return "Exported & opened latest shareable HTML receipt", nil
		},
		CopyHandoff: func(ctx context.Context) (string, error) {
			if _, err := runSelfCLICaptured(ctx, "handoff", "-copy"); err != nil {
				return "", err
			}
			return "Copied secret-safe handoff packet to clipboard", nil
		},
		StartEngines: func(ctx context.Context) (string, error) {
			info, err := ensureBackgroundDaemon(ctx, backgroundDaemonOpts{Network: effNet, DataDir: opts.DataDir, Quiet: true})
			if err != nil {
				return "", err
			}
			selfExe, _ := os.Executable()
			comp := ensureMemoryCompanionDaemon(ctx, selfExe, info, backgroundDaemonOpts{Network: effNet, DataDir: opts.DataDir, Quiet: true}, false)
			if comp != nil && comp.Running {
				return "Brain & Rules engines running", nil
			}
			return "Rules engine running", nil
		},
		ConnectAgent: func(ctx context.Context, agentID string) (string, error) {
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
		},
		TestRule: func(ctx context.Context, space, input string) (tui.RuleTestResult, error) {
			args := []string{"protect", "--test", input, "--json"}
			if clean := strings.TrimSpace(space); clean != "" {
				args = append(args, "--shard", clean)
			}
			if effNet != "" {
				args = append(args, "--network", effNet)
			}
			if strings.TrimSpace(opts.DataDir) != "" {
				args = append(args, "--data-dir", strings.TrimSpace(opts.DataDir))
			}
			out, err := runSelfCLICaptured(ctx, args...)
			if parsed, ok := cli.ParseRuleTestJSON(out); ok {
				return tui.RuleTestResult{Input: input, Space: space, Verdict: parsed.Verdict, Reason: parsed.Reason, Receipt: parsed.Receipt, ElapsedMs: parsed.ElapsedMs}, nil
			}
			if err != nil {
				return tui.RuleTestResult{}, err
			}
			return tui.RuleTestResult{Input: input, Space: space, Verdict: "ALLOWED", Reason: tui.SanitizeText(string(out))}, nil
		},
	}
}

func runSelfCLICaptured(ctx context.Context, args ...string) ([]byte, error) {
	// Run interactive cockpit actions in a captured child process so stdout/stderr
	// never leak onto Bubble Tea's active alt-screen.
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

func loadTUITriggers() []tui.TriggerStat {
	raw := loadGateTriggerSummary()
	out := make([]tui.TriggerStat, 0, len(raw))
	for _, c := range raw {
		out = append(out, tui.TriggerStat{
			Category:   c.Category,
			Allowed:    c.Allowed,
			Blocked:    c.Blocked,
			LastAtUnix: c.LastAtUnix,
		})
	}
	return out
}

func loadTUIDiscipline() tui.DisciplineInfo {
	d := loadLocalDisciplineConfig("")
	return tui.DisciplineInfo{
		RequireVerify: d.RequireVerify,
		TDD:           d.TDD,
		FreezePaths:   d.FreezePaths,
	}
}

func applyTUIRuleMode(dataDir string, mode tui.RuleMode, freezeArg string) (string, error) {
	home := resolveProtectHome("")
	offlineSentinel := filepath.Join(filepath.Clean(dataDir), "OFFLINE")
	if mode == tui.ModeOffline {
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
	case tui.ModeGuardrail:
		disc.RequireVerify, disc.TDD, disc.FreezePaths = false, false, nil
		msg = "Mode: Guardrail (baseline rules active)"
	case tui.ModeStrict:
		disc.RequireVerify, disc.TDD, disc.FreezePaths = true, true, nil
		msg = "Mode: Strict (require-verify + Smart TDD active)"
	case tui.ModeFreeze:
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
	if err := saveLocalDisciplineConfig(home, disc); err != nil {
		return "", err
	}
	return msg, nil
}

func runInteractiveHomeOpts(opts cli.RootOptions) error {
	if !isStdoutTTY() || strings.TrimSpace(os.Getenv("CI")) != "" {
		return errors.New("interactive cockpit requires a TTY (use `nektar -p`, `nektar status --json`, or `nektar status --line` in scripts/CI)")
	}
	cfg := buildTUIConfig(opts, true)
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	return tui.Run(ctx, cfg, tui.NewHTTPDataSource(cfg))
}

// runInteractiveHome parses legacy flag slices (`nektar status -i`, `nektar up --open`)
// and opens the embedded cockpit directly with zero external binary dependencies.
func runInteractiveHome(args []string) error {
	fs := flag.NewFlagSet("nektar", flag.ContinueOnError)
	dataDir := fs.String("data-dir", "", "Data directory override")
	tabFlag := fs.String("tab", "home", "Initial view")
	noAnim := fs.Bool("no-anim", false, "Skip intro animation")
	inlineMode := fs.Bool("inline", false, "Inline scrollback renderer")
	refresh := fs.Duration("refresh", 5*time.Second, "Auto-refresh interval")
	getNet := registerNetworkFlags(fs, "")
	if _, err := parseMemoryArgs(fs, args); err != nil {
		return err
	}
	return runInteractiveHomeOpts(cli.RootOptions{
		DataDir: *dataDir,
		Network: getNet(),
		Tab:     *tabFlag,
		NoAnim:  *noAnim,
		Inline:  *inlineMode,
		Refresh: *refresh,
	})
}

func runPrintModeOpts(opts cli.RootOptions) error {
	input := strings.TrimSpace(strings.Join(opts.Args, " "))
	switch input {
	case "-":
		input = tui.ReadOptionalPipeStdin(os.Stdin, true)
	case "":
		input = tui.ReadOptionalPipeStdin(os.Stdin, false)
	}
	cfg := buildTUIConfig(opts, false)
	ds := tui.NewHTTPDataSource(cfg)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	limit := opts.Limit
	if limit <= 0 {
		limit = 10
	}
	return tui.RunPrint(ctx, ds, tui.PrintOptions{
		Version: buildinfo.CleanVersion(),
		Input:   input,
		Limit:   limit,
		AsJSON:  opts.AsJSON,
		Out:     os.Stdout,
		VerifyFn: func(tok string, jsonOut bool) error {
			vArgs := []string{tok}
			if jsonOut {
				vArgs = append(vArgs, "--json")
			}
			return cmdVerify(vArgs)
		},
	})
}

func runStreamJSONOpts(opts cli.RootOptions) error {
	cfg := buildTUIConfig(opts, false)
	ds := tui.NewHTTPDataSource(cfg)
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	return ds.StreamEventsNDJSON(ctx, os.Stdout)
}

func printStatusLine(dataDir, netName string) error {
	cfg := buildTUIConfig(cli.RootOptions{DataDir: dataDir, Network: netName}, false)
	ds := tui.NewHTTPDataSource(cfg)
	ctx, cancel := context.WithTimeout(context.Background(), 1200*time.Millisecond)
	defer cancel()
	snap, err := ds.FetchSnapshot(ctx)
	if err != nil {
		return err
	}
	fmt.Println(tui.FormatStatusLine(snap))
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
	cfg := buildTUIConfig(cli.RootOptions{DataDir: *dataDir, Network: getNet()}, false)
	ds := tui.NewHTTPDataSource(cfg)
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	snap, _ := ds.FetchSnapshot(ctx)
	if *asJSON {
		return printJSON(map[string]any{"ok": true, "armedRules": snap.ArmedRules, "agents": snap.Agents})
	}
	rows := make([]cli.AgentSummary, 0, len(snap.Agents))
	for _, a := range snap.Agents {
		rows = append(rows, cli.AgentSummary{Label: firstNonEmpty(a.Label, a.ID), Docked: a.Docked, RulesArmed: a.RulesArmed})
	}
	fmt.Print(formatConsoleText(cli.FormatAgentsSummary(rows, snap.ArmedRules)))
	return nil
}
