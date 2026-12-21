package main

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"html"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/kryptokrates/nektar-core/memrepo"
	"github.com/kryptokrates/nektar/internal/server"
	"github.com/kryptokrates/nektar/internal/verifycore"
)

// cmdSetup is the single 1-command onboarding front door for Nektar:
//  1. Starts the unified background engine (Judge :18420 + Memory companion :18422)
//  2. Connects Claude Code, Cursor, Codex, OpenBot & Gemini with automatic work-proof memory hooks
//  3. Arms the baseline Pre-Tool Safety Shield (`soul_baseline`) unless `--no-protect` is passed
func cmdSetup(args []string) error {
	fs := flag.NewFlagSet("setup", flag.ContinueOnError)
	fs.Usage = func() {
		fmt.Fprintf(fs.Output(), `Usage: nektar setup [flags] [claude|cursor|codex|openbot|hermes|gemini]

One-command setup: starts Nektar in the background, connects your coding agents for
automatic reusable memory, and arms the baseline pre-tool Safety Shield.

Flags:
`)
		fs.PrintDefaults()
	}
	dryRun := fs.Bool("dry-run", false, "Preview detected coding agents without modifying files")
	noDaemon := fs.Bool("no-daemon", false, "Wire hooks and rules without starting background services")
	noProtect := fs.Bool("no-protect", false, "Skip arming the baseline pre-tool Safety Shield")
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
		fmt.Println("✓ Nektar is ready — reusable agent memory + pre-tool safety rules are active.")
	}
	fmt.Println()
	if daemonInfo != nil {
		memLabel := ""
		if compStatus != nil && compStatus.Running {
			memLabel = " + memory " + compStatus.URL
		}
		fmt.Printf("  Background engine : %s%s\n", daemonInfo.URL, memLabel)
	}
	if shieldSum != nil {
		fmt.Printf("  Safety Shield     : ARMED (%s · %d verified boundaries)\n", shieldSum.PackLabel, shieldSum.RuleCount)
	} else if *noProtect {
		fmt.Println("  Safety Shield     : skipped (arm anytime with `nektar protect`)")
	}
	if memSetupOut != nil {
		if clients, ok := memSetupOut["clients"].([]any); ok && len(clients) > 0 {
			fmt.Printf("  Connected agents  : %d wired for automatic memory & recall\n", len(clients))
			for _, item := range clients {
				if cm, okM := item.(map[string]any); okM {
					lbl, _ := cm["label"].(string)
					if lbl == "" {
						lbl, _ = cm["client"].(string)
					}
					if lbl != "" {
						fmt.Printf("    • %s\n", lbl)
					}
				}
			}
		}
	}
	fmt.Println("\n  Try the 60-second live demo      : nektar demo -open")
	fmt.Println("  Inspect active rules in English  : nektar rules")
	fmt.Println("  Share a secret-safe Proof Card   : nektar share -open")
	return nil
}

func buildIsolatedChildEnv(base []string, homeOverride, bridgeExe string) []string {
	overrides := make(map[string]string)
	if bridgeExe != "" {
		overrides["NEKTAR_MCP_BRIDGE_EXE"] = bridgeExe
	}
	if homeOverride != "" {
		overrides["HOME"] = homeOverride
		overrides["USERPROFILE"] = homeOverride
		overrides["APPDATA"] = filepath.Join(homeOverride, "AppData", "Roaming")
		overrides["LOCALAPPDATA"] = filepath.Join(homeOverride, "AppData", "Local")
		overrides["XDG_CONFIG_HOME"] = filepath.Join(homeOverride, ".config")
		overrides["HERMES_HOME"] = filepath.Join(homeOverride, ".hermes")
	}
	if len(overrides) == 0 {
		return base
	}
	out := make([]string, 0, len(base)+len(overrides))
	for _, kv := range base {
		k, _, ok := strings.Cut(kv, "=")
		if !ok {
			continue
		}
		matched := false
		for okKey := range overrides {
			if strings.EqualFold(k, okKey) {
				matched = true
				break
			}
		}
		if !matched {
			out = append(out, kv)
		}
	}
	for k, v := range overrides {
		out = append(out, k+"="+v)
	}
	return out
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
	return delegateToMemoryCompanion("share", "Preview Shared vs. Private secrets and export a self-verifying .proof.html Proof Card.", args)
}

func cmdProof(args []string) error {
	return delegateToMemoryCompanion("proof", "Open the latest self-verifying offline .proof.html Proof Card in one click.", args)
}

func cmdHandoff(args []string) error {
	return delegateToMemoryCompanion("handoff", "Build a compact, secret-safe context packet to switch coding agents mid-task (--copy, --out).", args)
}

func cmdAdopt(args []string) error {
	return delegateToMemoryCompanion("adopt", "Verify a .proof.html or .zip offline and adopt the solution for your own agents.", args)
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

var (
	proofArchiveTagRe = regexp.MustCompile(`(?s)<script\s+id="nektar-archive"[^>]*>(.*?)</script>`)
	proofMetaTagRe    = regexp.MustCompile(`(?s)<script\s+id="nektar-meta"[^>]*>(.*?)</script>`)
	proofWorkMDTagRe  = regexp.MustCompile(`(?s)<pre\s+id="work-md"[^>]*>(.*?)</pre>`)
)

func isProofCardHTMLOnDisk(p string) bool {
	if p == "" || !strings.HasSuffix(strings.ToLower(strings.TrimSpace(p)), ".html") {
		return false
	}
	raw, err := os.ReadFile(filepath.Clean(p)) //nolint:gosec // explicit operator CLI verification path
	if err != nil {
		return false
	}
	return strings.Contains(string(raw), `id="nektar-archive"`)
}

// verifyProofCardHTMLFileCLI verifies a standalone `.proof.html` Proof Card 100% offline in pure Go:
//  1. Verifies the visible `<pre id="work-md">` SHA-256 against `nektar-meta.mdSha256` (catches 1-char HTML edits)
//  2. Verifies the embedded base64 `.zip` SHA-256 against `nektar-meta.archiveSha256`
//  3. Runs full secp256k1 signature + Git-DAG + witnessed PoW SPV verification on the embedded `.zip` archive
func verifyProofCardHTMLFileCLI(filePath, netFlag string, offlineStructural, asJSON bool) error {
	rawHTML, err := os.ReadFile(filepath.Clean(filePath)) //nolint:gosec // explicit operator CLI verification path
	if err != nil {
		return err
	}
	text := string(rawHTML)

	metaMatch := proofMetaTagRe.FindStringSubmatch(text)
	archMatch := proofArchiveTagRe.FindStringSubmatch(text)
	mdMatch := proofWorkMDTagRe.FindStringSubmatch(text)
	if len(metaMatch) < 2 || len(archMatch) < 2 || len(mdMatch) < 2 {
		return fmt.Errorf("%s is missing embedded Proof Card verification blocks", filePath)
	}

	var meta struct {
		MDSha256      string `json:"mdSha256"`
		ArchiveSha256 string `json:"archiveSha256"`
	}
	if err := json.Unmarshal([]byte(strings.TrimSpace(metaMatch[1])), &meta); err != nil {
		return fmt.Errorf("malformed Proof Card metadata JSON: %w", err)
	}

	unescapedMD := html.UnescapeString(mdMatch[1])
	mdSum := sha256.Sum256([]byte(unescapedMD))
	if gotMD := hex.EncodeToString(mdSum[:]); meta.MDSha256 != "" && !strings.EqualFold(gotMD, meta.MDSha256) {
		return fmt.Errorf("TAMPER DETECTED in Proof Card HTML body: visible text SHA-256 %s != signed %s", gotMD, meta.MDSha256)
	}

	cleanB64 := strings.Join(strings.Fields(archMatch[1]), "")
	zipBytes, err := base64.StdEncoding.DecodeString(cleanB64)
	if err != nil || len(zipBytes) == 0 {
		return fmt.Errorf("decode embedded Proof Card .zip archive: %w", err)
	}
	zipSum := sha256.Sum256(zipBytes)
	if gotZip := hex.EncodeToString(zipSum[:]); meta.ArchiveSha256 != "" && !strings.EqualFold(gotZip, meta.ArchiveSha256) {
		return fmt.Errorf("TAMPER DETECTED in Proof Card archive payload: SHA-256 %s != signed %s", gotZip, meta.ArchiveSha256)
	}

	netName := strings.TrimSpace(netFlag)
	if netName == "" {
		netName = envOr("NEKTAR_NETWORK", "main")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	tracker, memoryMode, err := buildVerifyTracker(netName, offlineStructural)
	if err != nil {
		return err
	}
	rep, err := verifycore.VerifySpaceArchive(ctx, zipBytes, verifycore.ArchiveVerifyOptions{
		Tracker:           tracker,
		OfflineStructural: offlineStructural || memoryMode,
		ExpectedNetwork:   strings.TrimSpace(netFlag),
	})
	if err != nil {
		return err
	}
	if rep.OK && !rep.EncryptedVault {
		_, dagRep, dErr := memrepo.VerifyCapsuleStream(ctx, strings.NewReader(string(zipBytes)), memrepo.CapsuleVerifyOpts{
			Tracker:              tracker,
			MemoryMode:           offlineStructural || memoryMode,
			AllowMissingExternal: true,
		})
		if dErr != nil {
			rep.OK, rep.Verdict, rep.Reason = false, "red", dErr.Error()
		} else if dagRep != nil && !dagRep.OK {
			rep.OK, rep.Verdict, rep.Reason = false, "red", dagRep.Reason
		}
		if rep.OK {
			if fErr := verifySpaceArchiveTrajectoryFaithfulness(zipBytes, rep); fErr != nil {
				rep.OK, rep.Verdict, rep.Reason = false, "red", fErr.Error()
			}
		}
	}
	if err := printArchiveVerifyCLI(filePath, rep, asJSON); err != nil {
		return err
	}
	if !rep.OK {
		return fmt.Errorf("proof card archive verification failed: %s", rep.Reason)
	}
	return nil
}
