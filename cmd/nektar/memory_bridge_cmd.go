package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"time"

	"github.com/kryptokrates/nektar/internal/cli"
	"github.com/kryptokrates/nektar/internal/connprobe"
	"github.com/kryptokrates/nektar/internal/server"
)

// cmdSetup is the single 1-command onboarding front door for Nektar:
//  1. Starts the unified background engine (Rules :18420 + Memory companion :18422)
//  2. Connects Claude Code, Cursor, Codex, OpenBot & Gemini with automatic work-proof memory hooks
//  3. Arms the baseline Pre-Tool Rules (`soul_baseline`) unless `--no-protect` is passed
func cmdSetup(args []string) error {
	fs := flag.NewFlagSet("setup", flag.ContinueOnError)
	fs.Usage = func() {
		fmt.Fprintf(fs.Output(), `Usage: nektar setup [flags] [claude|cursor|codex|openbot|hermes|gemini]

One-command setup: starts Nektar in the background, connects your coding agents for
automatic reusable memory, and arms the baseline pre-tool Rules.

Flags:
`)
		fs.PrintDefaults()
	}
	dryRun := fs.Bool("dry-run", false, "Preview detected coding agents without modifying files")
	noDaemon := fs.Bool("no-daemon", false, "Wire hooks and rules without starting background services")
	noProtect := fs.Bool("no-protect", false, "Skip arming the baseline pre-tool Rules")
	homeFlag := fs.String("home", "", "Home directory override for IDE hook discovery")
	dataDir := fs.String("data-dir", "", "Data directory override")
	asJSON := fs.Bool("json", false, "Emit machine-readable JSON")
	getNet := registerNetworkFlags(fs, "")

	pos, err := parseMemoryArgs(fs, args)
	if err != nil {
		return err
	}

	ctx, cancel := context.WithTimeout(context.Background(), 40*time.Second)
	defer cancel()
	effNet := resolveEffectiveNetworkForDir(getNet(), *dataDir)

	var daemonInfo *server.DaemonInfo
	var compStatus *companionDaemonStatus
	selfExe, _ := os.Executable()
	if !*dryRun && selfExe != "" {
		cli.EnsureUserPathForBinary(selfExe)
	}

	if !*dryRun && !*noDaemon && effNet != "memory" {
		info, dErr := ensureBackgroundDaemon(ctx, backgroundDaemonOpts{
			Network: effNet,
			DataDir: *dataDir,
			Quiet:   true,
		})
		if dErr != nil {
			return dErr
		}
		daemonInfo = info
		compStatus = ensureMemoryCompanionDaemon(ctx, selfExe, info, backgroundDaemonOpts{
			Network: effNet,
			DataDir: *dataDir,
			Quiet:   true,
		}, false)
	}

	// Run nektar-memory setup BEFORE executeProtect so companion hook writers
	// never clobber sibling `nektar gate` PreToolUse hooks (e.g. Antigravity hooks.json).
	var memSetupOut map[string]any
	compBin := findLocalMemoryCompanionBinary(selfExe)
	if compBin != "" {
		compArgs := []string{"setup", "-json"}
		if *dryRun {
			compArgs = append(compArgs, "-dry-run")
		}
		if *noDaemon || (compStatus != nil && compStatus.Running) {
			compArgs = append(compArgs, "-no-daemon")
		}
		switch effNet {
		case "testnet":
			compArgs = append(compArgs, "-testnet")
		case "memory":
			compArgs = append(compArgs, "-memory-net")
		}
		if daemonInfo != nil && daemonInfo.URL != "" {
			compArgs = append(compArgs, "-judge-url", daemonInfo.URL)
		}
		if cleanHome := strings.TrimSpace(*homeFlag); cleanHome != "" {
			compArgs = append(compArgs, "-home", cleanHome)
		}
		compArgs = append(compArgs, pos...)
		cmd := exec.CommandContext(ctx, compBin, compArgs...) //nolint:gosec // verified co-installed nektar-memory binary
		env := buildIsolatedChildEnv(os.Environ(), strings.TrimSpace(*homeFlag), selfExe)
		cmd.Env = env
		if raw, cErr := cmd.Output(); cErr == nil {
			_ = json.Unmarshal(raw, &memSetupOut)
		}
		if !*dryRun {
			targetFilter := ""
			if len(pos) == 1 && pos[0] != "auto" {
				targetFilter = pos[0]
			}
			connprobe.PinInstalledClientExecutables(strings.TrimSpace(*homeFlag), selfExe, compBin, targetFilter)
		}
	}

	var shieldSum *protectSummary
	if !*noProtect && !*dryRun {
		shieldSum, err = executeProtect(ctx, protectOptions{
			PackID:   "soul_baseline",
			Shard:    defaultProtectShard,
			Mode:     "guardrail",
			Network:  effNet,
			DataDir:  *dataDir,
			Home:     resolveProtectHome(*homeFlag),
			Targets:  pos,
			NoDaemon: *noDaemon,
		})
		if err != nil {
			return err
		}
	}

	if *asJSON {
		return printJSON(map[string]any{
			"ok":        true,
			"dryRun":    *dryRun,
			"network":   effNet,
			"daemon":    daemonInfo,
			"companion": compStatus,
			"memory":    memSetupOut,
			"shield":    shieldSum,
		})
	}

	if *dryRun {
		fmt.Println("Nektar Setup Preview (no files modified):")
	} else {
		fmt.Println("● nektar is ready — Memory & Rules are active.")
	}
	if shieldSum != nil {
		fmt.Printf("  Rules  : ARMED (%s · %d protections)\n", shieldSum.PackLabel, shieldSum.RuleCount)
	} else if *noProtect {
		fmt.Println("  Rules  : skipped (arm anytime with `nektar rules protect`)")
	}
	if memSetupOut != nil {
		if clients, ok := memSetupOut["clients"].([]any); ok && len(clients) > 0 {
			var names []string
			for _, item := range clients {
				if cm, okM := item.(map[string]any); okM {
					lbl, _ := cm["label"].(string)
					if lbl == "" {
						lbl, _ = cm["client"].(string)
					}
					if lbl != "" {
						names = append(names, lbl)
					}
				}
			}
			if len(names) > 0 {
				fmt.Printf("  Agents : %s\n", strings.Join(names, ", "))
			}
		}
	}
	fmt.Println("  Cockpit: nektar  ·  Rules: nektar rules  ·  Demo: nektar memory demo -open")
	return nil
}

func buildIsolatedChildEnv(base []string, homeOverride, bridgeExe string) []string {
	return cli.BuildIsolatedChildEnv(base, homeOverride, bridgeExe)
}

func delegateToMemoryCompanion(subcmd, helpOneLiner string, args []string) error {
	wantHelp := false
	for _, a := range args {
		if isHelpArg(a) {
			wantHelp = true
			break
		}
	}
	selfExe, _ := os.Executable()
	if !wantHelp && selfExe != "" {
		cli.EnsureUserPathForBinary(selfExe)
	}
	compBin := findLocalMemoryCompanionBinary(selfExe)
	if wantHelp && compBin == "" {
		fmt.Printf("Usage: nektar %s [flags]\n\n%s\n", subcmd, helpOneLiner)
		return nil
	}
	if compBin == "" {
		return errors.New("nektar-memory companion binary not found alongside nektar (re-run installer from https://nektar.run)")
	}
	if wantHelp {
		cmd := exec.CommandContext(context.Background(), compBin, append([]string{subcmd}, args...)...) //nolint:gosec // verified co-installed companion
		out, err := cmd.CombinedOutput()
		if err != nil && !strings.Contains(string(out), "Usage") {
			fmt.Printf("Usage: nektar %s [flags]\n\n%s\n", subcmd, helpOneLiner)
			return nil
		}
		clean := strings.ReplaceAll(string(out), "nektar-memory: flag: help requested\n", "")
		clean = strings.ReplaceAll(clean, "nektar-memory: flag: help requested\r\n", "")
		fmt.Print(clean)
		return nil
	}
	cmd := exec.CommandContext(context.Background(), compBin, append([]string{subcmd}, args...)...) //nolint:gosec // verified co-installed companion
	if isStdoutTTY() {
		cmd.Env = append(os.Environ(), "NEKTAR_FORCE_TTY=1")
	}
	cmd.Stdin = os.Stdin
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	if err := cmd.Run(); err != nil {
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) {
			return cliExitError{Code: exitErr.ExitCode(), Silent: true}
		}
		return err
	}
	return nil
}

func cmdAsk(args []string) error {
	return delegateToMemoryCompanion("ask", "Search verified agent memories and notes (~10 ms).", args)
}

func cmdRemember(args []string) error {
	return delegateToMemoryCompanion("remember", "Save a private note manually into local encrypted memory.", args)
}

func cmdShare(args []string) error {
	return delegateToMemoryCompanion("share", "Preview Shared vs. Private secrets and export a signed MemoryPacket.", args)
}

func cmdHandoff(args []string) error {
	return delegateToMemoryCompanion("handoff", "Build or accept a secret-safe agent handoff packet (-to, -accept, -as, -copy, -out).", args)
}

func cmdAdopt(args []string) error {
	return delegateToMemoryCompanion("adopt", "Verify and import a canonical MemoryPacket (nektar-memory-packet) with full Origin & TransferHop lineage.", args)
}

func cmdUndo(args []string) error {
	return delegateToMemoryCompanion("undo", "Cancel a recent auto-saved memory inside the 5-minute pre-anchor window.", args)
}

func cmdIngest(args []string) error {
	return delegateToMemoryCompanion("ingest", "Shatter local .md, .txt, or folder files losslessly into ordered Memory fragments.", args)
}

func cmdMaterialize(args []string) error {
	return delegateToMemoryCompanion("materialize", "Reconstruct read-only .md, .txt, llms.txt, or original files deterministically from fragments.", args)
}
