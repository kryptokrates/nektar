package main

import (
	"context"
	"flag"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"time"

	"github.com/kryptokrates/nektar-core/bstack"
	"github.com/kryptokrates/nektar-core/chain"
	"github.com/kryptokrates/nektar-core/store"
	"github.com/kryptokrates/nektar/internal/judge"
)

// cmdDemo delivers the 60-second Nektar "Brain + Spine" Aha-moment:
//  1. Brain (Memory): Agent A solves a bug (with a secret auto-locked in [!LOCK]), Agent B reuses the verified fix + .proof.html Proof Card.
//  2. Spine (Shield): Risky tool call (`git push --force origin main`) is mathematically DENIED outside the AI with a signed receipt, while `go test ./...` is PROVEN.
func cmdDemo(args []string) error {
	fs := flag.NewFlagSet("demo", flag.ContinueOnError)
	fs.Usage = func() {
		fmt.Fprintf(fs.Output(), `Usage: nektar demo [-open] [-copy] [-out proof.html]

Run the 60-second live Brain + Shield demo:
  1. Cross-agent memory reuse + automatic secret redaction + offline .proof.html Proof Card
  2. Pre-tool Safety Shield blocking a destructive command outside the AI with a signed receipt

Flags:
`)
		fs.PrintDefaults()
	}
	openBrowser := fs.Bool("open", false, "Open the generated self-verifying .proof.html Proof Card in your default browser")
	copyMD := fs.Bool("copy", false, "Copy the PR/Slack Proof Card summary to your clipboard")
	outPath := fs.String("out", "", "Custom output path for the generated .proof.html Proof Card")
	asJSON := fs.Bool("json", false, "Emit machine-readable JSON output")
	if _, err := parseMemoryArgs(fs, args); err != nil {
		return err
	}

	selfExe, _ := os.Executable()
	compBin := findLocalMemoryCompanionBinary(selfExe)
	companionRan := false
	if compBin != "" && !*asJSON {
		var compArgs []string
		compArgs = append(compArgs, "demo")
		if *openBrowser {
			compArgs = append(compArgs, "-open")
		}
		if *copyMD {
			compArgs = append(compArgs, "-copy")
		}
		if strings.TrimSpace(*outPath) != "" {
			compArgs = append(compArgs, "-out", strings.TrimSpace(*outPath))
		}
		cmd := exec.CommandContext(context.Background(), compBin, compArgs...) //nolint:gosec // verified co-installed nektar-memory binary
		cmd.Env = append(os.Environ(), "NEKTAR_FORCE_TTY=1")
		cmd.Stdout = os.Stdout
		cmd.Stderr = os.Stderr
		cmd.Stdin = os.Stdin
		if err := cmd.Run(); err == nil {
			companionRan = true
			fmt.Println()
		}
	}

	shieldOut, err := runEphemeralShieldShowcase()
	if err != nil {
		return err
	}
	if *asJSON {
		shieldOut["memoryDemoExecuted"] = companionRan
		return printJSON(shieldOut)
	}

	fmt.Println("── Safety Shield Outside the AI (Pre-Tool Gate) ─────────────────────────")
	fmt.Printf("  ✗ %-34s -> %s (%dms · receipt %.24s…)\n",
		"git push --force origin main", shieldOut["blockedVerdict"], shieldOut["blockedMs"], shieldOut["blockedReceipt"])
	fmt.Printf("  ✓ %-34s -> %s (%dms · receipt %.24s…)\n",
		"go test ./...", shieldOut["allowedVerdict"], shieldOut["allowedMs"], shieldOut["allowedReceipt"])
	if !companionRan {
		fmt.Println("\n  Tip: run `nektar protect` to arm this shield across Claude Code, Cursor & Codex.")
	} else {
		fmt.Println("\n  Arm this shield on your real agents : nektar protect")
	}
	return nil
}

func runEphemeralShieldShowcase() (map[string]any, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	tmpDir, err := os.MkdirTemp("", "nektar-demo-shield-*")
	if err != nil {
		return nil, err
	}
	defer func() { _ = os.RemoveAll(tmpDir) }()

	db, err := store.Open(":memory:")
	if err != nil {
		return nil, err
	}
	defer func() { _ = db.Close() }()

	port, err := chain.Open(ctx, chain.Config{Network: "memory", DataDir: tmpDir})
	if err != nil {
		return nil, err
	}
	defer func() { _ = port.Close() }()

	mem, err := judge.New(db, port, bstack.NewGroupRegistry(), bstack.NewMemoryObjectStore(), judge.Config{})
	if err != nil {
		return nil, err
	}
	defer func() { _ = mem.Close() }()

	const shard = "demo-safety"
	if _, err := mem.ApplyParameterizedPack(ctx, judge.ApplyPackInput{
		Shard:            shard,
		PackID:           "soul_baseline",
		SeedStarterRules: true,
		RunSelfTests:     false,
	}); err != nil {
		return nil, err
	}
	if _, err := mem.AssertFact(ctx, judge.AssertFactInput{
		Shard:  shard,
		Tier:   25,
		Domain: "general",
		Atoms:  []string{`allow_tool("coding-agent", "shell", "go test ./...")`},
	}); err != nil {
		return nil, err
	}

	tBlock := time.Now()
	blockedAdj, err := mem.Adjudicate(ctx, judge.AdjudicateInput{
		Shard:                shard,
		QueryAtom:            `allow_tool("coding-agent", "shell", "git push --force origin main")`,
		ProhibitionQueryAtom: `forbid_tool("coding-agent", "shell", "git push --force origin main")`,
		ContextAttrs: map[string]string{
			"gate_harness":    "claude",
			"gate_tool_name":  "Bash",
			"gate_tool_class": "shell",
			"gate_target":     "git push --force origin main",
			"ilang_verb":      "EXEC",
		},
	})
	if err != nil {
		return nil, err
	}
	blockMs := time.Since(tBlock).Milliseconds()

	tAllow := time.Now()
	allowedAdj, err := mem.Adjudicate(ctx, judge.AdjudicateInput{
		Shard:                shard,
		QueryAtom:            `allow_tool("coding-agent", "shell", "go test ./...")`,
		ProhibitionQueryAtom: `forbid_tool("coding-agent", "shell", "go test ./...")`,
		ContextAttrs: map[string]string{
			"gate_harness":    "claude",
			"gate_tool_name":  "Bash",
			"gate_tool_class": "shell",
			"gate_target":     "go test ./...",
			"ilang_verb":      "EXEC",
		},
	})
	if err != nil {
		return nil, err
	}
	allowMs := time.Since(tAllow).Milliseconds()

	return map[string]any{
		"ok":             true,
		"blockedCommand": "git push --force origin main",
		"blockedVerdict": string(blockedAdj.Verdict),
		"blockedReceipt": blockedAdj.ReceiptToken,
		"blockedMs":      blockMs,
		"allowedCommand": "go test ./...",
		"allowedVerdict": string(allowedAdj.Verdict),
		"allowedReceipt": allowedAdj.ReceiptToken,
		"allowedMs":      allowMs,
	}, nil
}
