package main

import (
	"context"
	"flag"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/kryptokrates/nektar/internal/core"
	"github.com/kryptokrates/nektar/internal/memory"
	"github.com/kryptokrates/nektar/internal/reasoning"
	"github.com/kryptokrates/nektar/internal/server"
)

// cmdInit executes <3s zero-daemon cold-start initialization:
//  1. Resolves isolated profile directory (~/.nektar/test vs ~/.nektar/main) and writes <dataDir>/NETWORK sentinel
//  2. Initializes SQLite WAL Memory store + embedded BRC-100 wallet + welcome Memory
//  3. Verifies a live local nektarr1.* receipt offline in <10ms
func cmdInit(args []string) error {
	t0 := time.Now()
	fs := flag.NewFlagSet("init", flag.ContinueOnError)
	getNet := registerNetworkFlags(fs, "")
	confirmFlag := fs.String("confirm", "", "Deprecated no-op flag")
	dataDirFlag := fs.String("data-dir", "", "Data directory override")
	_ = fs.Bool("no-open", false, "No-op compatibility flag (offline init never opens a browser)")
	asJSON := fs.Bool("json", false, "Machine-readable JSON output")
	if err := fs.Parse(args); err != nil {
		return err
	}

	effNet, _, _ := resolveNetworkWithWallet(context.Background(), getNet(), *dataDirFlag, os.Getenv("NEKTAR_WALLET_WIRE_URL"))
	confirm := strings.TrimSpace(*confirmFlag)
	if confirm != "" {
		_ = os.Setenv("NEKTAR_MAINNET_CONFIRM", confirm)
	}

	spec := core.SpecForNetwork(effNet)
	portStr := fmt.Sprintf("%d", spec.DefaultHTTPPort)

	// If a daemon is already live on this profile, reuse it instead of contending on instance.lock.
	if info, ok := detectDaemon(*dataDirFlag, effNet); ok && info != nil {
		if shouldPersistActiveProfile(*dataDirFlag, info.Network) {
			_ = persistActiveNetworkProfile(info.Network, confirm)
		}
		fundAddr, walletMode, balSats := fetchLiveWalletSummary(info)
		out := map[string]any{
			"ok":          true,
			"elapsedMs":   time.Since(t0).Milliseconds(),
			"network":     info.Network,
			"dataDir":     info.DataDir,
			"daemonUrl":   info.URL,
			"running":     true,
			"walletMode":  walletMode,
			"fundAddress": fundAddr,
			"balanceSats": balSats,
		}
		if *asJSON {
			return printJSON(out)
		}
		fmt.Printf("✓ Nektar %s already initialized and running at %s (%dms)\n", info.Network, info.URL, out["elapsedMs"])
		return nil
	}

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	rt, err := openRuntime(ctx, effNet, *dataDirFlag, portStr)
	if err != nil {
		return err
	}
	defer rt.closeFn()

	if shouldPersistActiveProfile(*dataDirFlag, rt.mem.Chain().Network()) {
		_ = persistActiveNetworkProfile(rt.mem.Chain().Network(), confirm)
	}

	// Ensure at least one welcome fragment exists so offline receipt self-verification works immediately.
	recalled, rErr := rt.mem.Recall(ctx, memory.RecallInput{Shard: "welcome", Limit: 1, AllowUnanchoredDraft: true})
	if rErr != nil || len(recalled) == 0 {
		if _, wErr := rt.mem.Remember(ctx, memory.RememberInput{
			Shard:     "welcome",
			Path:      "README.md",
			Text:      "Nektar local verifiable memory initialized: remember -> anchor -> prove -> verify.",
			Source:    "nektar-init",
			Public:    true,
			Distilled: true,
		}); wErr != nil {
			return fmt.Errorf("seed welcome memory: %w", wErr)
		}
		recalled, rErr = rt.mem.Recall(ctx, memory.RecallInput{Shard: "welcome", Limit: 1, AllowUnanchoredDraft: true})
	}

	// Offline local nektarr1.* receipt self-verification (<10ms).
	receiptToken := ""
	receiptOK := false
	if rErr == nil && len(recalled) > 0 {
		first := recalled[0]
		if ga, gErr := rt.mem.GroundedAnswer(ctx, memory.GroundedAnswerInput{
			Claims: []reasoning.Claim{{
				Text:   first.Text,
				Cites:  []reasoning.FragmentRef{{Shard: first.Shard, Seq: first.Seq}},
				Quotes: []reasoning.QuoteCite{{Quote: first.Text, Shard: first.Shard, Seq: first.Seq}},
			}},
			AllowUnanchoredDraft: true,
		}); gErr == nil && ga != nil && ga.ReceiptToken != "" {
			receiptToken = ga.ReceiptToken
			if vr, vErr := rt.mem.VerifyReceipt(ctx, ga.ReceiptToken); vErr == nil && vr != nil && vr.OK {
				receiptOK = true
			}
		}
	}

	liveURL := core.DefaultDaemonURLForNetwork(rt.mem.Chain().Network())
	_, _, _, _ = server.ResolveOrGenerateTokens(rt.dataDir, server.EnvAPIToken(), os.Getenv("NEKTAR_OPERATOR_TOKEN"), false)

	fundAddr, _ := rt.mem.Chain().FundAddress()
	balSats := rt.mem.Chain().BalanceSats()
	elapsedMs := time.Since(t0).Milliseconds()

	if *asJSON {
		return printJSON(map[string]any{
			"ok":            true,
			"elapsedMs":     elapsedMs,
			"network":       rt.mem.Chain().Network(),
			"dataDir":       rt.dataDir,
			"defaultUrl":    liveURL,
			"identityPub":   rt.mem.Chain().IdentityPubHex(),
			"fundAddress":   fundAddr,
			"balanceSats":   balSats,
			"walletMode":    rt.mem.Chain().WalletMode(),
			"receiptOk":     receiptOK,
			"receiptSample": truncateStr(receiptToken, 48),
		})
	}

	fmt.Printf("✓ Initialized Nektar %s profile in %dms\n", rt.mem.Chain().Network(), elapsedMs)
	fmt.Printf("  DataDir  : %s (NETWORK sentinel locked)\n", rt.dataDir)
	fmt.Printf("  Endpoint : %s\n", liveURL)
	fmt.Printf("  Wallet   : %s (%d sats · %s)\n", fundAddr, balSats, rt.mem.Chain().WalletMode())
	fmt.Printf("  Receipt  : verified=%v\n", receiptOK)
	fmt.Printf("  Start    : `nektar up --network %s`\n", rt.mem.Chain().Network())
	return nil
}

// cmdSwitchNetwork atomically toggles ~/.nektar/active-profile.json between BSV Mainnet (:18420, ~/.nektar/main)
// and BSV Testnet (:18430, ~/.nektar/test), and optionally starts/attaches the target profile's background daemon (--start).
func cmdSwitchNetwork(args []string) error {
	fs := flag.NewFlagSet("switch-network", flag.ContinueOnError)
	getNet := registerNetworkFlags(fs, "")
	confirmFlag := fs.String("confirm", "", "Deprecated no-op flag")
	startDaemon := fs.Bool("start", false, "Ensure the target network's background daemon is started immediately")
	noStart := fs.Bool("no-start", false, "Only switch active-profile.json without auto-starting the target daemon")
	asJSON := fs.Bool("json", false, "Machine-readable JSON output")
	posArgs, err := parseInterspersedFlags(fs, args)
	if err != nil {
		return err
	}

	rawTarget := getNet()
	if rawTarget == "" && len(posArgs) > 0 {
		rawTarget = strings.TrimSpace(posArgs[0])
	}
	if rawTarget == "" {
		// Toggle between main and testnet if no argument given!
		cur := core.ResolveEffectiveNetwork("", "")
		if cur == "main" {
			rawTarget = "testnet"
		} else {
			rawTarget = "main"
		}
	}
	targetNet := core.NormalizeNetwork(rawTarget)
	if targetNet != "main" && targetNet != "testnet" && targetNet != "regtest" {
		return fmt.Errorf("invalid target network %q (expected main, testnet, or regtest)", rawTarget)
	}

	confirm := strings.TrimSpace(*confirmFlag)
	prevNet := core.ResolveEffectiveNetwork("", "")
	otherDaemonLive := prevNet != targetNet && func() bool {
		_, ok := server.DetectLiveDaemon(defaultDataDirForNetwork(prevNet))
		return ok
	}()
	shouldStart := *startDaemon || (!*noStart && otherDaemonLive)

	targetDir := defaultDataDirForNetwork(targetNet)
	if err := core.VerifyOrInitDataDirSentinel(targetDir, targetNet); err != nil {
		return err
	}
	if err := persistActiveNetworkProfile(targetNet, confirm); err != nil {
		return err
	}

	spec := core.SpecForNetwork(targetNet)
	targetURL := core.DefaultDaemonURLForNetwork(targetNet)
	_, _, _, _ = server.ResolveOrGenerateTokens(targetDir, server.EnvAPIToken(), os.Getenv("NEKTAR_OPERATOR_TOKEN"), false)

	var daemonInfo *server.DaemonInfo
	if info, ok := server.DetectLiveDaemon(targetDir); ok && info != nil {
		daemonInfo = info
		targetURL = info.URL
		_ = server.WriteActiveDaemonPointer("", targetDir, *info)
	} else if shouldStart {
		ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
		defer cancel()
		info, sErr := ensureBackgroundDaemon(ctx, backgroundDaemonOpts{
			Network: targetNet,
			Confirm: confirm,
			DataDir: targetDir,
			Quiet:   *asJSON,
		})
		if sErr != nil {
			return sErr
		}
		daemonInfo = info
		targetURL = info.URL
	}

	if *asJSON {
		return printJSON(map[string]any{
			"ok":          true,
			"network":     targetNet,
			"port":        spec.DefaultHTTPPort,
			"url":         targetURL,
			"dataDir":     targetDir,
			"daemonLive":  daemonInfo != nil,
			"daemon":      daemonInfo,
			"profilePath": core.NektarBaseDir() + "/" + core.ActiveProfileFileName,
		})
	}
	badge := "TESTNET (Amber)"
	switch targetNet {
	case "main":
		badge = "MAINNET (Emerald)"
	case "regtest":
		badge = "REGTEST"
	}
	fmt.Printf("✓ Active Nektar profile switched -> %s\n", badge)
	fmt.Printf("  DataDir : %s\n", targetDir)
	fmt.Printf("  URL     : %s\n", targetURL)
	if daemonInfo != nil {
		fmt.Printf("  Daemon  : UP (pid %d)\n", daemonInfo.PID)
	} else {
		fmt.Printf("  Daemon  : stopped (run `nektar up --network %s` or pass `--start`)\n", targetNet)
	}
	return nil
}

func truncateStr(s string, max int) string {
	if len(s) <= max {
		return s
	}
	return s[:max] + "…"
}
