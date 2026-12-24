package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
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

func parseMemoryArgs(fs *flag.FlagSet, args []string) ([]string, error) {
	return cli.ParseArgsReordered(fs, args)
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
	brainDetail, agentPulse, vaultSummary, defense24h := "", "", "", ""
	if netStr != "" && netStr != "memory" {
		ctx, cancel := context.WithTimeout(context.Background(), 1200*time.Millisecond)
		if hs, okH := fetchCompanionHygieneSummary(ctx, netStr); okH {
			brainDetail = fmt.Sprintf("%d space(s) · Public=%d · Working Memory=%d · drifted=%d", hs.SpacesCount, hs.PublicNotes, hs.WorkingMemoryNotes, hs.DriftedNotes)
			vaultSummary = fmt.Sprintf("%d [!LOCK] block(s) hidden · Glass Wall audit=%d", hs.LockedVaultNotes, hs.VaultAuditEvents)
		} else if probeCompanionHealth(ctx, "http://"+companionAddrForNetwork(netStr)) {
			brainDetail = "running"
		} else {
			vaultSummary = "unknown (Memory stopped)"
		}
		if aRow, _, okA := fetchCompanionAgentCheck(ctx, netStr); okA {
			agentPulse = fmt.Sprintf("%v", aRow["detail"])
		}
		defense24h = fetchCompanionDefenseSummary(ctx, netStr)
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
	blocked24h, is24h := cli.CountGateBlockedSince(loadGateTriggerFile(), time.Now().Add(-24*time.Hour).Unix())
	cwd, _ := os.Getwd()
	resolvedDir := resolveMemoryDataDir(dataDirFlag, netStr)
	sum := cli.StatusSummary{
		Running:      daemon != nil,
		Offline:      isOfflineMode(resolvedDir),
		Network:      netStr,
		Mode:         mode,
		Space:        cli.RepoSpaceSlug(cwd),
		AgentPulse:   agentPulse,
		VaultSummary: vaultSummary,
		Defense24h:   defense24h,
		Blocked24h:   blocked24h,
		BlockedIs24h: is24h,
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
	plain := cli.FormatStatusSummary(sum, verbose)
	useColor := isStdoutTTY() && strings.TrimSpace(os.Getenv("NO_COLOR")) == "" && strings.TrimSpace(os.Getenv("TERM")) != "dumb"
	fmt.Print(formatConsoleText(cli.ColorizeStatusEspressoHoney(plain, useColor)))
}

func fetchCompanionDefenseSummary(ctx context.Context, effNet string) string {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://"+companionAddrForNetwork(effNet)+"/v1/hygiene/defense-digest", nil)
	if err != nil {
		return ""
	}
	if tok := readCompanionBearerToken(effNet); tok != "" {
		req.Header.Set("Authorization", "Bearer "+tok)
	}
	resp, err := (&http.Client{Timeout: 450 * time.Millisecond}).Do(req)
	if err != nil {
		return ""
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return ""
	}
	var dig struct {
		BlockedInjections     int `json:"blockedInjections"`
		BlockedSizeAnomalies  int `json:"blockedSizeAnomalies"`
		BlockedTamperAttempts int `json:"blockedTamperAttempts"`
		SiphonedLockBlocks    int `json:"siphonedLockBlocks"`
		HarvestedSecretDoors  int `json:"harvestedSecretDoors"`
		AuthorityConflicts    int `json:"authorityConflicts"`
	}
	if json.NewDecoder(io.LimitReader(resp.Body, 64<<10)).Decode(&dig) != nil {
		return ""
	}
	blocked := dig.BlockedInjections + dig.BlockedSizeAnomalies + dig.BlockedTamperAttempts
	if blocked == 0 && dig.SiphonedLockBlocks == 0 && dig.HarvestedSecretDoors == 0 && dig.AuthorityConflicts == 0 {
		return ""
	}
	return fmt.Sprintf("24h digest: %d attack(s) blocked · %d [!LOCK] siphoned · %d Secret Door(s) swapped · %d Authority conflict(s)",
		blocked, dig.SiphonedLockBlocks, dig.HarvestedSecretDoors, dig.AuthorityConflicts)
}
