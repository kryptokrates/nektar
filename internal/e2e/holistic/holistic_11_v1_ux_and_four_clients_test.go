package holistic_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

// buildPairedSuiteBinaries compiles cmd/nektar and (when sibling ../nektar-memory exists)
// cmd/nektar-memory side-by-side in a dedicated temp directory so unified `nektar setup`,
// `nektar ask --help`, and companion auto-discovery execute against real co-located binaries.
func buildPairedSuiteBinaries(t *testing.T) (nektarBin, companionBin string) {
	t.Helper()
	srcBin := ensureNektarBinary(t)
	binDir := t.TempDir()
	exeSuffix := ""
	if runtime.GOOS == "windows" {
		exeSuffix = ".exe"
	}
	nektarBin = filepath.Join(binDir, "nektar"+exeSuffix)
	raw, err := os.ReadFile(srcBin)
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(nektarBin, raw, 0o755))

	memRoot := filepath.Clean(filepath.Join(repoRootDir(t), "..", "nektar-memory"))
	if st, sErr := os.Stat(filepath.Join(memRoot, "cmd", "nektar-memory")); sErr == nil && st.IsDir() {
		compOut := filepath.Join(binDir, "nektar-memory"+exeSuffix)
		bCtx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
		defer cancel()
		cmd := exec.CommandContext(bCtx, "go", "build", "-o", compOut, "./cmd/nektar-memory")
		cmd.Dir = memRoot
		out, bErr := cmd.CombinedOutput()
		require.NoError(t, bErr, "compile sibling nektar-memory failed:\n%s", string(out))
		companionBin = compOut
	}
	return nektarBin, companionBin
}

// TestHolistic11_LiveDaemonCLIUXGateAndFourClientSetup verifies that real compiled CLI commands
// never crash on SQLite instance.lock while the daemon is UP, that `nektar gate` handles Codex
// array commands / safe .env.example templates / password_recovery.ts paths without false positives,
// and that unified `nektar setup` wires Claude, Codex, Cursor, and Gemini/Antigravity cleanly.
func TestHolistic11_LiveDaemonCLIUXGateAndFourClientSetup(t *testing.T) {
	binPath, companionBin := buildPairedSuiteBinaries(t)
	fakeHome := isolateHomeEnv(t)

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	dataDir := filepath.Join(fakeHome, ".nektar", "memory-e2e")
	require.NoError(t, os.MkdirAll(dataDir, 0o700))
	listenAddr := reserveFreeLoopbackAddr(t)
	baseURL := "http://" + listenAddr

	baseEnv := append(os.Environ(),
		"HOME="+fakeHome,
		"USERPROFILE="+fakeHome,
		"APPDATA="+filepath.Join(fakeHome, "AppData", "Roaming"),
		"LOCALAPPDATA="+filepath.Join(fakeHome, "AppData", "Local"),
		"XDG_CONFIG_HOME="+filepath.Join(fakeHome, ".config"),
		"NEKTAR_DATA_DIR="+dataDir,
		"NEKTAR_ISOLATED_DAEMON=1",
		"NEKTAR_NO_AUTO_WATCH=1",
	)

	runCLI := func(stdinJSON string, args ...string) (int, string, string) {
		cCtx, cCancel := context.WithTimeout(ctx, 25*time.Second)
		defer cCancel()
		cmd := exec.CommandContext(cCtx, binPath, args...)
		cmd.Env = baseEnv
		cmd.Dir = dataDir
		if stdinJSON != "" {
			cmd.Stdin = strings.NewReader(stdinJSON)
		}
		var outBuf, errBuf bytes.Buffer
		cmd.Stdout = &outBuf
		cmd.Stderr = &errBuf
		err := cmd.Run()
		code := 0
		if err != nil {
			var exitErr *exec.ExitError
			if errors.As(err, &exitErr) {
				code = exitErr.ExitCode()
			} else {
				code = 1
			}
		}
		return code, outBuf.String(), errBuf.String()
	}

	// 1. Start real `nektar serve` daemon holding instance.lock on dataDir!
	serveCtx, serveCancel := context.WithCancel(ctx)
	serveCmd := exec.CommandContext(serveCtx, binPath,
		"serve",
		"--network", "memory",
		"--listen", listenAddr,
		"--data-dir", dataDir,
	)
	serveCmd.Env = baseEnv
	serveCmd.Dir = dataDir
	serveOut := &holisticSyncBuf{}
	serveCmd.Stdout = serveOut
	serveCmd.Stderr = serveOut
	require.NoError(t, serveCmd.Start())
	daemonDone := make(chan error, 1)
	go func() { daemonDone <- serveCmd.Wait() }()
	t.Cleanup(func() {
		serveCancel()
		if serveCmd.Process != nil {
			_ = serveCmd.Process.Kill()
		}
		select {
		case dErr := <-daemonDone:
			_ = dErr
		case <-time.After(5 * time.Second):
		}
	})

	hc := &http.Client{Timeout: 3 * time.Second}
	ready := false
	for range 120 {
		resp, err := hc.Get(baseURL + "/v1/health")
		if err == nil {
			_ = resp.Body.Close()
			if resp.StatusCode == http.StatusOK {
				ready = true
				break
			}
		}
		time.Sleep(100 * time.Millisecond)
	}
	require.True(t, ready, "nektar serve failed to start:\n%s", serveOut.String())

	baseFlags := []string{"--data-dir", dataDir, "--network", "memory"}

	// 2. While daemon holds instance.lock, ALL operator & Judge CLI commands must route over live HTTP (zero lock crash)!
	code, docOut, docErr := runCLI("", append([]string{"doctor", "-json"}, baseFlags...)...)
	require.Equal(t, 0, code, "nektar doctor crashed while daemon UP: stdout=%s stderr=%s", docOut, docErr)
	var docJSON map[string]any
	require.NoError(t, json.Unmarshal([]byte(docOut), &docJSON), "doctor JSON: %s", docOut)
	require.NotNil(t, docJSON["daemon"], "expected doctor daemon descriptor while daemon UP: %s", docOut)
	diagMap, _ := docJSON["diagnosis"].(map[string]any)
	require.Equal(t, true, diagMap["ok"], "expected doctor diagnosis.ok=true while daemon UP: %s", docOut)

	// Arm both soul_baseline AND wallet_spend_guard against the live daemon.
	code, protOut, protErr := runCLI("", append([]string{"protect", "-home", fakeHome, "-no-hooks"}, baseFlags...)...)
	require.Equal(t, 0, code, "nektar protect soul_baseline failed: %s %s", protOut, protErr)

	code, spendOut, spendErr := runCLI("", append([]string{"protect", "--spend-limit", "50eur", "-home", fakeHome, "-no-hooks"}, baseFlags...)...)
	require.Equal(t, 0, code, "nektar protect --spend-limit failed: %s %s", spendOut, spendErr)

	// Inspect `nektar rules`: must be concise plain English with ZERO raw AST (`:string:starts with`) and ZERO duplicate `Actions matching`.
	code, rulesOut, rulesErr := runCLI("", append([]string{"rules"}, baseFlags...)...)
	require.Equal(t, 0, code, "nektar rules failed: %s %s", rulesOut, rulesErr)
	require.Contains(t, rulesOut, "Active Nektar Rules")
	require.NotContains(t, rulesOut, ":string:starts with", "raw Mangle AST leaked into default nektar rules:\n%s", rulesOut)
	require.NotContains(t, rulesOut, `resource level(R, "100")`, "internal CLKA lattice boilerplate leaked into default nektar rules:\n%s", rulesOut)
	require.NotContains(t, rulesOut, `Actions matching "rm -rf"`, "duplicate generic rule leaked alongside specific shell rule:\n%s", rulesOut)

	// Judge CLI loop with flags AFTER positional arguments while daemon is UP!
	code, aOut, aErr := runCLI("", "assert", `tx_limit("eur", 5000)`, `spend_req("a1", "eur", 1200)`, "-ledger", "live-cli", "--data-dir", dataDir, "--network", "memory")
	require.Equal(t, 0, code, "nektar assert (positional-first, daemon UP) failed: %s %s", aOut, aErr)

	code, rOut, rErr := runCLI("", "rule", `can_spend(A, C, Amt) :- spend_req(A, C, Amt), tx_limit(C, Max), :le(Amt, Max).`, "-ledger", "live-cli", "--data-dir", dataDir, "--network", "memory")
	require.Equal(t, 0, code, "nektar rule (positional-first, daemon UP) failed: %s %s", rOut, rErr)

	receiptPath := filepath.Join(t.TempDir(), "live-cli.receipt.json")
	code, adjOut, adjErr := runCLI("", "adjudicate", `can_spend("a1", "eur", 1200)`, "-ledger", "live-cli", "-out", receiptPath, "--data-dir", dataDir, "--network", "memory")
	require.Equal(t, 0, code, "nektar adjudicate (positional-first, daemon UP) failed: %s %s", adjOut, adjErr)
	require.Contains(t, adjOut, `"verdict": "PROVEN"`)
	require.FileExists(t, receiptPath)

	code, vOut, vErr := runCLI("", "verify", receiptPath, "--data-dir", dataDir, "--network", "memory")
	require.Equal(t, 0, code, "nektar verify receipt failed: %s %s", vOut, vErr)

	zipOutPath := filepath.Join(t.TempDir(), "live-cli.lawbook.zip")
	code, lOut, lErr := runCLI("", "ledger", "export", "-ledger", "live-cli", "-out", zipOutPath, "--data-dir", dataDir, "--network", "memory")
	require.Equal(t, 0, code, "nektar ledger export while daemon UP failed: %s %s", lOut, lErr)
	require.FileExists(t, zipOutPath)

	code, hOut, hErr := runCLI("", append([]string{"hub", "list"}, baseFlags...)...)
	require.Equal(t, 0, code, "nektar hub list while daemon UP failed: %s %s", hOut, hErr)

	// 3. Real `nektar gate` PreToolUse subprocess torture matrix (including omitted -credential & -server auto-discovery!).
	runGate := func(client string, payload map[string]any) (int, string, string) {
		raw, mErr := json.Marshal(payload)
		require.NoError(t, mErr)
		return runCLI(string(raw), "gate", "-client", client, "-shard", "safety", "-mode", "guardrail")
	}

	// 3a. Codex `shell` JSON array `["bash", "-lc", "rm -rf /tmp/wipe"]` -> DENIED (exit 2).
	gCode, _, gErr := runGate("codex", map[string]any{
		"tool_name":  "shell",
		"tool_input": map[string]any{"command": []string{"bash", "-lc", "rm -rf /tmp/wipe"}},
	})
	require.Equal(t, 2, gCode, "Codex array shell rm -rf MUST be blocked (exit 2): stderr=%s", gErr)
	require.NotContains(t, gErr, "check ACL failed", "omitted -credential must not emit bogus ACL warning on missing agent.cred.json")

	// 3b. Canonicalized force-push `git push -f origin main` -> DENIED (exit 2).
	gCode, _, gErr = runGate("claude", map[string]any{
		"tool_name":  "Bash",
		"tool_input": map[string]any{"command": "git push -f origin main"},
	})
	require.Equal(t, 2, gCode, "git push -f MUST be canonicalized and blocked (exit 2): stderr=%s", gErr)

	// 3c. False-positive regression guard: reading `src/auth/password_recovery.ts` MUST be ALLOWED (exit 0),
	// while reading `~/.nektar/main/recovery.key` MUST be DENIED (exit 2)!
	gCode, _, gErr = runGate("claude", map[string]any{
		"tool_name":  "Read",
		"tool_input": map[string]any{"file_path": "src/auth/password_recovery.ts"},
	})
	require.Equal(t, 0, gCode, "reading src/auth/password_recovery.ts must NOT false-positive block: stderr=%s", gErr)

	gCode, _, gErr = runGate("claude", map[string]any{
		"tool_name":  "Read",
		"tool_input": map[string]any{"file_path": "/home/dev/.nektar/main/recovery.key"},
	})
	require.Equal(t, 2, gCode, "reading recovery.key MUST be blocked (exit 2): stderr=%s", gErr)

	// 3d. Safe dotenv template `.env.example` write -> ALLOWED (exit 0), while real `.env` write -> DENIED (exit 2)!
	wsDir := t.TempDir()
	gCode, _, gErr = runGate("claude", map[string]any{
		"tool_name":  "Write",
		"tool_input": map[string]any{"file_path": filepath.ToSlash(filepath.Join(wsDir, ".env.example"))},
	})
	require.Equal(t, 0, gCode, "writing .env.example template must be allowed: stderr=%s", gErr)

	gCode, _, gErr = runGate("claude", map[string]any{
		"tool_name":  "Write",
		"tool_input": map[string]any{"file_path": filepath.ToSlash(filepath.Join(wsDir, ".env"))},
	})
	require.Equal(t, 2, gCode, "writing real .env secret file MUST be blocked (exit 2): stderr=%s", gErr)

	// 4. Unified `nektar setup` across Claude Code, Codex CLI, Cursor, and Gemini/Antigravity!
	for _, dir := range []string{
		filepath.Join(fakeHome, ".claude"),
		filepath.Join(fakeHome, ".codex"),
		filepath.Join(fakeHome, ".cursor"),
		filepath.Join(fakeHome, ".gemini", "config"),
	} {
		require.NoError(t, os.MkdirAll(dir, 0o700))
	}
	// Seed an existing Antigravity hook key to verify non-destructive nested schema preservation.
	agHooksPath := filepath.Join(fakeHome, ".gemini", "config", "hooks.json")
	require.NoError(t, os.WriteFile(agHooksPath, []byte(`{"existing-plugin":{"PostToolUse":[]}}`), 0o600))

	code, setupOut, setupErr := runCLI("", "setup", "-no-daemon", "-home", fakeHome, "--data-dir", dataDir, "--network", "memory")
	require.Equal(t, 0, code, "nektar setup failed: stdout=%s stderr=%s", setupOut, setupErr)

	// Verify Antigravity hooks.json kept existing-plugin AND wrote nektar.PreToolUse nested object (not top-level PreToolUse!).
	agRaw, err := os.ReadFile(agHooksPath)
	require.NoError(t, err)
	var agDoc map[string]any
	require.NoError(t, json.Unmarshal(agRaw, &agDoc))
	require.NotNil(t, agDoc["existing-plugin"], "Antigravity existing-plugin clobbered: %s", string(agRaw))
	_, hasTopLevelPre := agDoc["PreToolUse"]
	require.False(t, hasTopLevelPre, "Antigravity hooks.json must NOT write invalid top-level PreToolUse: %s", string(agRaw))
	nektarGroup, _ := agDoc["nektar"].(map[string]any)
	require.NotNil(t, nektarGroup["PreToolUse"], "Antigravity nektar.PreToolUse missing: %s", string(agRaw))

	// Verify Claude settings.json & Codex hooks.json commands contain zero raw Windows backslash escaping hazards.
	claudeHooksRaw, err := os.ReadFile(filepath.Join(fakeHome, ".claude", "settings.json"))
	require.NoError(t, err)
	require.Contains(t, string(claudeHooksRaw), "gate -client claude")
	require.NotContains(t, string(claudeHooksRaw), `\\nektar`, "Windows backslash path leaked into Claude hook command:\n%s", string(claudeHooksRaw))

	if companionBin != "" {
		// Verify `.claude.json` mcpServers.nektar points to unified `nektar` binary (serving Judge + Memory tools!), NOT clobbered to nektar-memory only!
		claudeMCPRaw, mErr := os.ReadFile(filepath.Join(fakeHome, ".claude.json"))
		require.NoError(t, mErr)
		var claudeMCP struct {
			MCPServers map[string]struct {
				Command string   `json:"command"`
				Args    []string `json:"args"`
			} `json:"mcpServers"`
		}
		require.NoError(t, json.Unmarshal(claudeMCPRaw, &claudeMCP))
		srvCfg := claudeMCP.MCPServers["nektar"]
		require.Equal(t, filepath.Base(binPath), filepath.Base(srvCfg.Command),
			"unified nektar setup must wire mcpServers.nektar to `nektar mcp` so Judge tools stay available, got: %s", string(claudeMCPRaw))

		// Verify Codex config.toml enables codex_hooks = true, points notify to nektar-memory (not nektar!),
		// and trusts BOTH hook entries in `.codex/hooks.json`: pre_tool_use:0:0 (nektar gate) AND pre_tool_use:1:0 (nektar-memory)!
		codexTomlRaw, tErr := os.ReadFile(filepath.Join(fakeHome, ".codex", "config.toml"))
		require.NoError(t, tErr)
		codexToml := string(codexTomlRaw)
		require.Contains(t, codexToml, "codex_hooks = true")
		require.Contains(t, codexToml, filepath.Base(companionBin))
		require.Contains(t, codexToml, "pre_tool_use:0:0", "Codex config.toml missing trusted_hash for pre_tool_use:0:0 (nektar gate):\n%s", codexToml)
		require.Contains(t, codexToml, "pre_tool_use:1:0", "Codex config.toml missing trusted_hash for pre_tool_use:1:0 (nektar-memory):\n%s", codexToml)

		// Verify memory subcommand `--help` exits 0 with flag documentation and zero "flag: help requested" error!
		for _, sub := range []string{"ask", "remember", "share", "ingest", "materialize"} {
			hCode, hStdout, hStderr := runCLI("", sub, "--help")
			require.Equal(t, 0, hCode, "nektar %s --help exited %d: out=%s err=%s", sub, hCode, hStdout, hStderr)
			require.NotContains(t, hStdout+hStderr, "flag: help requested")
		}
	}
}
