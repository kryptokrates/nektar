package main

import (
	"bytes"
	"errors"
	"flag"
	"io"
	"os"
	"strings"
	"testing"
)

func captureOutput(t *testing.T, fn func()) string {
	t.Helper()
	origOut := os.Stdout
	origErr := os.Stderr
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatalf("os.Pipe: %v", err)
	}
	os.Stdout = w
	os.Stderr = w
	defer func() {
		os.Stdout = origOut
		os.Stderr = origErr
	}()

	done := make(chan string, 1)
	go func() {
		var buf bytes.Buffer
		_, _ = io.Copy(&buf, r)
		done <- buf.String()
	}()

	fn()
	_ = w.Close()
	out := <-done
	_ = r.Close()
	return out
}

func TestCLIHelpCoversAllCommandsAndSubcommands(t *testing.T) {
	// 1. Default `nektar --help` surface MUST stay boiled down to the minimal Steve-Jobs core commands,
	// while `nektar help --all` exposes all workflow, formal Rules, Sync & Hub commands (and `nektar` opens interactive workspace).
	wantDefault := []string{
		"setup", "up", "down", "ask", "remember", "verify", "status",
	}
	wantExtended := []string{
		"protect", "rules", "demo", "pr", "proof", "handoff", "share", "adopt", "undo",
		"serve", "assert", "rule", "policy", "clearance", "adjudicate", "gate", "ledger", "eval",
		"retract", "wallet", "sync", "ingest", "materialize", "store", "trace", "doctor", "hub", "handle", "ops",
	}
	if len(defaultCLICommands) != len(wantDefault) {
		t.Fatalf("expected %d default CLI commands, got %d", len(wantDefault), len(defaultCLICommands))
	}
	if len(canonicalCLICommands) != len(wantDefault)+len(wantExtended) {
		t.Fatalf("expected %d total canonical CLI commands, got %d", len(wantDefault)+len(wantExtended), len(canonicalCLICommands))
	}

	usage := captureOutput(t, printUsage)
	if strings.Contains(usage, "template") {
		t.Fatalf("phantom 'hub template' command must not appear in printUsage:\n%s", usage)
	}
	for _, cmd := range wantDefault {
		if _, ok := canonicalCLICommands[cmd]; !ok {
			t.Fatalf("missing default CLI command %q in canonicalCLICommands", cmd)
		}
		if !strings.Contains(usage, "\n  "+cmd+" ") {
			t.Fatalf("default command %q missing from printUsage():\n%s", cmd, usage)
		}
	}
	for _, ext := range []string{"assert", "adjudicate", "hub", "handle", "ops"} {
		if strings.Contains(usage, "\n  "+ext+" ") {
			t.Fatalf("extended command %q must be hidden from default printUsage():\n%s", ext, usage)
		}
	}
	for _, grp := range []string{"memory", "rules", "system"} {
		if !strings.Contains(usage, "\n  "+grp+" ") {
			t.Fatalf("workspace noun group %q missing from printUsage():\n%s", grp, usage)
		}
	}
	for _, retiredTabGrp := range []string{"receipts", "agents"} {
		if strings.Contains(usage, "\n  "+retiredTabGrp+" ") {
			t.Fatalf("demoted 6-tab group %q must stay hidden from default 3-view printUsage():\n%s", retiredTabGrp, usage)
		}
	}

	usageAll := captureOutput(t, printUsageAll)
	for _, cmd := range append(append([]string(nil), wantDefault...), wantExtended...) {
		if _, ok := canonicalCLICommands[cmd]; !ok {
			t.Fatalf("missing canonical CLI command %q", cmd)
		}
		if !strings.Contains(usageAll, "\n  "+cmd+" ") {
			t.Fatalf("command %q missing from printUsageAll():\n%s", cmd, usageAll)
		}
	}

	// 2. Every canonical command and grouped subcommand MUST accept --help cleanly (nil or flag.ErrHelp, never unknown subcommand).
	helpInvocations := [][]string{
		{"setup", "--help"},
		{"protect", "--help"},
		{"rules", "--help"},
		{"demo", "--help"},
		{"pr", "--help"},
		{"pr", "verify", "--help"},
		{"pr", "init-ci", "--help"},
		{"proof", "--help"},
		{"handoff", "--help"},
		{"ask", "--help"},
		{"remember", "--help"},
		{"share", "--help"},
		{"adopt", "--help"},
		{"undo", "--help"},
		{"ingest", "--help"},
		{"materialize", "--help"},
		{"serve", "--help"},
		{"up", "--help"},
		{"down", "--help"},
		{"assert", "--help"},
		{"rule", "--help"},
		{"policy", "--help"},
		{"clearance", "--help"},
		{"clearance", "keygen", "--help"},
		{"clearance", "import-sealed", "--help"},
		{"adjudicate", "--help"},
		{"gate", "--help"},
		{"gate", "snippet", "--help"},
		{"gate", "proxy", "--help"},
		{"ledger", "--help"},
		{"eval", "--help"},
		{"store", "--help"},
		{"status", "--help"},
		{"doctor", "--help"},
		{"trace", "--help"},
		{"hub", "--help"},
		{"hub", "moderate", "--help"},
		{"hub", "bstore-provider", "--help"},
		{"hub", "payee", "--help"},
		{"verify", "--help"},
		{"wallet", "--help"},
		{"handle", "--help"},
		{"ops", "--help"},
		{"ops", "backup", "--help"},
		{"ops", "service", "--help"},
		{"ops", "compact-traces", "--help"},
	}

	for _, argv := range helpInvocations {
		cmdName := argv[0]
		fn, ok := resolveCLICommand(cmdName)
		if !ok {
			t.Fatalf("resolveCLICommand(%q) failed", cmdName)
		}
		var runErr error
		out := captureOutput(t, func() {
			runErr = fn(argv[1:])
		})
		if runErr != nil && !errors.Is(runErr, flag.ErrHelp) {
			t.Errorf("`nektar %s` failed with unexpected error: %v (output=%q)", strings.Join(argv, " "), runErr, out)
		}
		if strings.Contains(strings.ToLower(out), "unknown ") {
			t.Errorf("`nektar %s` printed unknown subcommand error: %q", strings.Join(argv, " "), out)
		}
	}

	// 3. Machine-invoked runtime entrypoints remain resolvable; deleted legacy commands must NOT resolve.
	for _, rtCmd := range []string{"mcp", "serve", "service", "version"} {
		if _, ok := resolveCLICommand(rtCmd); !ok {
			t.Errorf("expected runtime entrypoint %q to resolve", rtCmd)
		}
	}
	for _, removed := range []string{
		"ui", "init", "stop", "open", "buy", "sell", "switch-network", "peers", "check-mainnet",
		"dock", "hook", "agenthooks", "wrap", "import", "market",
		"recall", "prove", "mem", "vault", "automaton",
	} {
		if _, ok := resolveCLICommand(removed); ok {
			t.Errorf("expected deleted command %q to not resolve", removed)
		}
	}
}

func TestQuickstartFlagAliasesEndToEnd(t *testing.T) {
	dir := t.TempDir()
	rcptPath := dir + "/verdict.receipt.json"
	zipPath := dir + "/finance-lawbook.zip"

	_ = captureOutput(t, func() {
		if err := cmdAssert([]string{
			"-network", "memory", "-data-dir", dir,
			"-shard", "finance",
			"-atom", `tx_limit("eur", 5000)`,
			"-atom", `agent_role("agent-1", "trader")`,
			"-atom", `spend_request("agent-1", "eur", 4500)`,
		}); err != nil {
			t.Fatalf("cmdAssert Quickstart syntax failed: %v", err)
		}
		if err := cmdRule([]string{
			"-network", "memory", "-data-dir", dir,
			"-shard", "finance",
			"-rule", `can_spend(A, C, Amt) :- spend_request(A, C, Amt), agent_role(A, "trader"), tx_limit(C, Max), :le(Amt, Max), !revoked(A).`,
		}); err != nil {
			t.Fatalf("cmdRule Quickstart syntax failed: %v", err)
		}
		if err := cmdAdjudicate([]string{
			"-network", "memory", "-data-dir", dir,
			"-shard", "finance",
			"-query", `can_spend("agent-1", "eur", 4500)`,
			"-out", rcptPath,
		}); err != nil {
			t.Fatalf("cmdAdjudicate Quickstart syntax failed: %v", err)
		}
		if err := cmdVerify([]string{rcptPath, "--offline-structural"}); err != nil {
			t.Fatalf("cmdVerify receipt failed: %v", err)
		}
		if err := cmdLedger([]string{
			"export", "-network", "memory", "-data-dir", dir,
			"-shard", "finance", "-out", zipPath,
		}); err != nil {
			t.Fatalf("cmdLedger export Quickstart syntax failed: %v", err)
		}
	})
	verifyZipOut := captureOutput(t, func() {
		if err := cmdVerify([]string{zipPath, "-query", `can_spend("agent-1", "eur", 9000)`}); err != nil {
			t.Fatalf("cmdVerify .zip -query failed: %v", err)
		}
	})
	if !strings.Contains(verifyZipOut, "UNPROVABLE") {
		t.Fatalf("expected UNPROVABLE replay verdict from .zip verify, got:\n%s", verifyZipOut)
	}
}
