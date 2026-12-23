package main

import (
	"context"
	"flag"
	"fmt"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/kryptokrates/nektar/internal/cli"
	"github.com/kryptokrates/nektar/internal/judge"
	"github.com/kryptokrates/nektar/internal/server"
)

func resolveMemoryDataDir(dataDirFlag, netFlag string) string {
	if d := strings.TrimSpace(dataDirFlag); d != "" {
		return d
	}
	if d := strings.TrimSpace(os.Getenv("NEKTAR_DATA_DIR")); d != "" {
		return d
	}
	return defaultDataDirForNetwork(resolveEffectiveNetworkForDir(netFlag, dataDirFlag))
}

func openMemoryNode(ctx context.Context, netName, dataDir string) (*judge.Service, func(), error) {
	rt, err := openRuntime(ctx, netName, dataDir, DefaultLocalPort)
	if err != nil {
		return nil, nil, err
	}
	return rt.mem, rt.closeFn, nil
}

// parseMemoryArgs reorders flags before positional arguments so callers can pass flags anywhere.
func parseMemoryArgs(fs *flag.FlagSet, args []string) ([]string, error) {
	var flagArgs, posArgs []string
	for i := 0; i < len(args); i++ {
		a := args[i]
		if a == "--" {
			posArgs = append(posArgs, args[i+1:]...)
			break
		}
		if strings.HasPrefix(a, "-") && len(a) > 1 {
			flagArgs = append(flagArgs, a)
			if flagTakesValue(fs, a) && i+1 < len(args) {
				i++
				flagArgs = append(flagArgs, args[i])
			}
			continue
		}
		posArgs = append(posArgs, a)
	}
	if err := fs.Parse(flagArgs); err != nil {
		return nil, err
	}
	return append(posArgs, fs.Args()...), nil
}

func flagTakesValue(fs *flag.FlagSet, arg string) bool {
	raw := strings.TrimLeft(arg, "-")
	if raw == "h" || raw == "help" || strings.ContainsRune(raw, '=') {
		return false
	}
	f := fs.Lookup(raw)
	if f == nil {
		return false
	}
	if bf, ok := f.Value.(interface{ IsBoolFlag() bool }); ok && bf.IsBoolFlag() {
		return false
	}
	return true
}

func cmdStatus(args []string) error {
	fs := flag.NewFlagSet("status", flag.ContinueOnError)
	dataDir := fs.String("data-dir", "", "Data directory override")
	netName := fs.String("network", "", "Network override (testnet|main|memory)")
	asJSON := fs.Bool("json", false, "Machine-readable JSON output")
	verbose := fs.Bool("verbose", false, "Include technical diagnostics, endpoints, and wallet telemetry")
	asLine := fs.Bool("line", false, "Single-line status snippet for Claude Code /statusline or shell prompts")
	interactive := fs.Bool("i", false, "Open the interactive Nektar terminal cockpit (`nektar`)")
	uiFlag := fs.Bool("ui", false, "Alias for -i: open the interactive Nektar terminal cockpit")
	noAnim := fs.Bool("no-anim", false, "Skip intro animation when launching with -i/--ui")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if *asLine {
		if *asJSON || *interactive || *uiFlag {
			return fmt.Errorf("cannot combine --line with --json or -i/--ui")
		}
		return printStatusLine(*dataDir, *netName)
	}
	if *interactive || *uiFlag {
		if *asJSON {
			return fmt.Errorf("cannot combine -i/--ui with --json")
		}
		var uiArgs []string
		if d := strings.TrimSpace(*dataDir); d != "" {
			uiArgs = append(uiArgs, "--data-dir", d)
		}
		if n := strings.TrimSpace(*netName); n != "" {
			uiArgs = append(uiArgs, "--network", n)
		}
		if *noAnim {
			uiArgs = append(uiArgs, "--no-anim")
		}
		return runInteractiveHome(uiArgs)
	}

	if info, ok := detectDaemon(*dataDir, *netName); ok {
		if out, err := callLiveAPI(info, http.MethodGet, "/v1/status", nil); err == nil {
			if *asJSON {
				return printJSON(out)
			}
			printStatusHuman(info, out, *dataDir, *verbose)
			return nil
		}
	}
	effectiveNet := resolveEffectiveNetworkForDir(*netName, *dataDir)
	dir := strings.TrimSpace(*dataDir)
	if dir == "" {
		dir = defaultDataDirForNetwork(effectiveNet)
	}
	if effectiveNet != "memory" {
		if _, err := os.Stat(dir + string(os.PathSeparator) + "nektar.sqlite"); os.IsNotExist(err) {
			if *asJSON {
				return printJSON(map[string]any{"running": false, "network": effectiveNet, "dataDir": dir, "next": "Start your node with `nektar up`"})
			}
			fmt.Print(formatConsoleText(cli.FormatStatusSummary(cli.StatusSummary{Running: false, Network: effectiveNet}, *verbose)))
			return nil
		}
	}
	ctx := context.Background()
	rt, err := openRuntime(ctx, effectiveNet, *dataDir, DefaultLocalPort)
	if err != nil {
		return err
	}
	defer rt.closeFn()
	st := server.BuildStatus(ctx, rt.mem)
	if *asJSON {
		return printJSON(st)
	}
	printStatusHuman(nil, st, dir, *verbose)
	return nil
}

func printStatusHuman(daemon *server.DaemonInfo, raw any, dataDirFlag string, verbose bool) {
	m, ok := raw.(map[string]any)
	if !ok {
		_ = printJSON(raw)
		return
	}
	netStr := fmt.Sprintf("%v", m["network"])
	brainDetail, agentPulse := "", ""
	if netStr != "" && netStr != "memory" {
		ctx, cancel := context.WithTimeout(context.Background(), 1200*time.Millisecond)
		if hRow, _, okH := fetchCompanionHygieneCheck(ctx, netStr); okH {
			brainDetail = fmt.Sprintf("%v", hRow["detail"])
		} else if probeCompanionHealth(ctx, "http://"+companionAddrForNetwork(netStr)) {
			brainDetail = "running"
		}
		if aRow, _, okA := fetchCompanionAgentCheck(ctx, netStr); okA {
			agentPulse = fmt.Sprintf("%v", aRow["detail"])
		}
		cancel()
	}
	disc := loadLocalDisciplineConfig("")
	mode := "Guardrail"
	switch {
	case len(disc.FreezePaths) > 0:
		mode = "Freeze"
	case disc.RequireVerify || disc.TDD:
		mode = "Strict"
	}
	var blocked24h int64
	for _, c := range loadGateTriggerSummary() {
		blocked24h += c.Blocked
	}
	cwd, _ := os.Getwd()
	resolvedDir := resolveMemoryDataDir(dataDirFlag, netStr)
	sum := cli.StatusSummary{
		Running:      daemon != nil,
		Offline:      isOfflineMode(resolvedDir),
		Network:      netStr,
		Mode:         mode,
		Space:        cli.RepoSpaceSlug(cwd),
		AgentPulse:   agentPulse,
		Blocked24h:   blocked24h,
		BrainDetail:  brainDetail,
		ArmedClients: detectArmedGateClients(""),
		IdentityPub:  fmt.Sprintf("%v", m["identityPub"]),
		LawBooks:     fmt.Sprintf("%v", m["shards"]),
		PolicyHash:   fmt.Sprintf("%v", m["policyHash"]),
	}
	if daemon != nil {
		sum.RulesURL, sum.PID = daemon.URL, daemon.PID
	}
	if verbose || cli.IsPositiveBalance(m["balanceSats"]) {
		sum.WalletAddr = fmt.Sprintf("%v", m["fundAddress"])
		sum.BalanceSats = fmt.Sprintf("%v", m["balanceSats"])
		sum.UTXOs = fmt.Sprintf("%v", m["utxos"])
		if sg, okSG := m["spendGuard"].(map[string]any); okSG {
			sum.SpendGuard = fmt.Sprintf("%v/%v sats today (maxFee=%v, txCount=%v)", sg["spentToday"], sg["maxPerDay"], sg["maxFee"], sg["txCount"])
		}
	}
	fmt.Print(formatConsoleText(cli.FormatStatusSummary(sum, verbose)))
}
