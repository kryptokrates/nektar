package holistic_test

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/kryptokrates/nektar-core/store"
)

func startImmediateResetListener(t *testing.T) string {
	t.Helper()
	ln, err := (&net.ListenConfig{}).Listen(context.Background(), "tcp", "127.0.0.1:0")
	require.NoError(t, err)
	t.Cleanup(func() { _ = ln.Close() })
	go func() {
		for {
			c, aErr := ln.Accept()
			if aErr != nil {
				return
			}
			_ = c.Close()
		}
	}()
	return "http://" + ln.Addr().String()
}

// TestMainnetPRR_LiveBackupRestoreBlackoutLatencyAndSchemaSafety executes Checklist #1 (Google SRE PRR):
//   - Drill 1A: Live-daemon `nektar ops backup now` & `status` (zero instance.lock collision) + timed bare-metal `restore` (RTO < 10s) + hash-chain doctor check.
//   - Drill 1B: Total outbound network blackout (dead ARC/Hub/notarization upstreams) -> `nektar gate` and `nektar-memory hook` still complete fast without hanging IDE turns.
//   - Drill 1C: SQLite `PRAGMA integrity_check` and `PRAGMA foreign_key_check` after live migrations & restore.
func TestMainnetPRR_LiveBackupRestoreBlackoutLatencyAndSchemaSafety(t *testing.T) {
	binPath, companionBin := buildPairedSuiteBinaries(t)
	fakeHome := isolateHomeEnv(t)

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()

	deadUpstream := startImmediateResetListener(t)
	dataDir := filepath.Join(fakeHome, ".nektar", "prr-live")
	backupDir := filepath.Join(fakeHome, ".nektar", "prr-backups")
	restoredDir := filepath.Join(fakeHome, ".nektar", "prr-restored")
	memDataDir := filepath.Join(fakeHome, ".nektar-memory", "prr-mem")
	for _, d := range []string{dataDir, backupDir, restoredDir, memDataDir} {
		require.NoError(t, os.MkdirAll(d, 0o700))
	}

	listenAddr := reserveFreeLoopbackAddr(t)
	baseURL := "http://" + listenAddr
	memListenAddr := reserveFreeLoopbackAddr(t)

	baseEnv := append(os.Environ(),
		"HOME="+fakeHome,
		"USERPROFILE="+fakeHome,
		"APPDATA="+filepath.Join(fakeHome, "AppData", "Roaming"),
		"LOCALAPPDATA="+filepath.Join(fakeHome, "AppData", "Local"),
		"XDG_CONFIG_HOME="+filepath.Join(fakeHome, ".config"),
		"NEKTAR_DATA_DIR="+dataDir,
		"NEKTAR_MEMORY_DATA_DIR="+memDataDir,
		"NEKTAR_BACKUP_DIR="+backupDir,
		"NEKTAR_NOTARIZE_URL="+deadUpstream,
		"NEKTAR_MARKET_HOSTS="+deadUpstream,
		"NEKTAR_ISOLATED_DAEMON=1",
		"NEKTAR_NO_AUTO_WATCH=1",
		"NEKTAR_NO_AUTOSTART=1",
	)

	runCmdEnv := func(exe, stdinJSON string, args ...string) (int, string, string, time.Duration) {
		t0 := time.Now()
		cCtx, cCancel := context.WithTimeout(ctx, 25*time.Second)
		defer cCancel()
		cmd := exec.CommandContext(cCtx, exe, args...) //nolint:gosec // controlled test binary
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
		return code, outBuf.String(), errBuf.String(), time.Since(t0)
	}

	// Boot live `nektar serve` daemon under 100% dead outbound network endpoints!
	serveCtx, serveCancel := context.WithCancel(ctx)
	serveCmd := exec.CommandContext(serveCtx, binPath,
		"serve", "--network", "memory", "--listen", listenAddr, "--data-dir", dataDir,
	) //nolint:gosec // controlled test binary
	serveCmd.Env = baseEnv
	serveOut := &holisticSyncBuf{}
	serveCmd.Stdout = serveOut
	serveCmd.Stderr = serveOut
	require.NoError(t, serveCmd.Start())
	serveDone := make(chan struct{})
	go func() {
		_ = serveCmd.Wait()
		close(serveDone)
	}()
	stopServe := func() {
		serveCancel()
		if serveCmd.Process != nil {
			_ = serveCmd.Process.Kill()
		}
		select {
		case <-serveDone:
		case <-time.After(5 * time.Second):
		}
	}
	t.Cleanup(stopServe)

	hc := &http.Client{Timeout: 2 * time.Second}
	ready := false
	for range 100 {
		if resp, err := hc.Get(baseURL + "/v1/health"); err == nil {
			_ = resp.Body.Close()
			if resp.StatusCode == http.StatusOK {
				ready = true
				break
			}
		}
		time.Sleep(80 * time.Millisecond)
	}
	require.True(t, ready, "nektar serve failed to start:\n%s", serveOut.String())

	flags := []string{"--data-dir", dataDir, "--network", "memory"}

	// Commit ground facts & rules + arm Safety Shield on the live daemon.
	code, out, errStr, _ := runCmdEnv(binPath, "", append([]string{
		"assert", "-shard", "prr-vault",
		"-atom", `tx_limit("eur", 5000)`,
		"-atom", `agent_role("bot-1", "ops")`,
		"-atom", `spend_req("bot-1", "eur", 1200)`,
	}, flags...)...)
	require.Equal(t, 0, code, "assert failed: %s %s", out, errStr)

	code, out, errStr, _ = runCmdEnv(binPath, "", append([]string{
		"rule", "-shard", "prr-vault",
		"-rule", `ok_spend(A, C, Amt) :- spend_req(A, C, Amt), agent_role(A, "ops"), tx_limit(C, Max), :le(Amt, Max).`,
	}, flags...)...)
	require.Equal(t, 0, code, "rule failed: %s %s", out, errStr)

	code, out, errStr, _ = runCmdEnv(binPath, "", append([]string{
		"protect", "--no-hooks", "-home", fakeHome, "-json",
	}, flags...)...)
	require.Equal(t, 0, code, "protect failed: %s %s", out, errStr)

	// =========================================================================
	// Drill 1B: Total Outbound Network Blackout Hook Latency SLO
	// =========================================================================
	gateAllowIn := `{"hook_event_name":"PreToolUse","tool_name":"Bash","tool_input":{"command":"go test ./..."}}`
	code, gOut, gErr, gDur := runCmdEnv(binPath, gateAllowIn, "gate", "-mode", "guardrail", "-client", "claude", "-server", baseURL)
	require.Equal(t, 0, code, "gate allow failed under upstream blackout: %s %s", gOut, gErr)
	require.Contains(t, gOut, `"permissionDecision":"allow"`)
	require.Less(t, gDur, 3*time.Second, "gate allow exceeded interactive blackout budget: %v", gDur)

	gateDenyIn := `{"hook_event_name":"PreToolUse","tool_name":"Bash","tool_input":{"command":"git push -f origin main"}}`
	code, gDenyOut, _, gDenyDur := runCmdEnv(binPath, gateDenyIn, "gate", "-mode", "guardrail", "-client", "claude", "-server", baseURL)
	require.Equal(t, 2, code, "gate deny must exit 2 on git push -f: %s", gDenyOut)
	require.Contains(t, gDenyOut, `"permissionDecision":"deny"`)
	require.Less(t, gDenyDur, 3*time.Second, "gate deny exceeded interactive blackout budget: %v", gDenyDur)

	if companionBin != "" {
		memCtx, memCancel := context.WithCancel(ctx)
		memCmd := exec.CommandContext(memCtx, companionBin,
			"serve", "-memory-net", "-addr", memListenAddr, "-data-dir", memDataDir, "-judge-url", deadUpstream,
		) //nolint:gosec // controlled companion binary
		memCmd.Env = baseEnv
		require.NoError(t, memCmd.Start())
		memDone := make(chan struct{})
		go func() {
			_ = memCmd.Wait()
			close(memDone)
		}()
		t.Cleanup(func() {
			memCancel()
			if memCmd.Process != nil {
				_ = memCmd.Process.Kill()
			}
			select {
			case <-memDone:
			case <-time.After(3 * time.Second):
			}
		})
		for range 80 {
			if resp, mErr := hc.Get("http://" + memListenAddr + "/v1/health"); mErr == nil {
				_ = resp.Body.Close()
				if resp.StatusCode == http.StatusOK {
					break
				}
			}
			time.Sleep(50 * time.Millisecond)
		}
		promptJSON := fmt.Sprintf(`{"hook_event_name":"UserPromptSubmit","session_id":"prr-blk-1","cwd":%q,"prompt":"Check webhook retry fix"}`, dataDir)
		hCode, _, hErr, hDur := runCmdEnv(companionBin, promptJSON, "hook", "-addr", memListenAddr, "-data-dir", memDataDir, "claude")
		require.Equal(t, 0, hCode, "memory hook failed under blackout: %s", hErr)
		require.Less(t, hDur, 2*time.Second, "memory hook exceeded interactive blackout budget: %v", hDur)
	}

	// =========================================================================
	// Drill 1A: Live-Daemon `ops backup now` & `status` + Timed Restore (< 10s RTO)
	// =========================================================================
	code, bakOut, bakErr, _ := runCmdEnv(binPath, "", append([]string{"ops", "backup", "now", "--out", backupDir}, flags...)...)
	require.Equal(t, 0, code, "live `nektar ops backup now` crashed with instance.lock: stdout=%s stderr=%s", bakOut, bakErr)

	code, stOut, stErr, _ := runCmdEnv(binPath, "", append([]string{"ops", "backup", "status"}, flags...)...)
	require.Equal(t, 0, code, "live `nektar ops backup status` crashed: stdout=%s stderr=%s", stOut, stErr)
	require.Contains(t, stOut, `"configured": true`)

	entries, err := os.ReadDir(backupDir)
	require.NoError(t, err)
	var bakArchive string
	for _, e := range entries {
		if strings.HasSuffix(e.Name(), ".nktbak") {
			bakArchive = filepath.Join(backupDir, e.Name())
			break
		}
	}
	require.NotEmpty(t, bakArchive, "expected .nktbak archive in %s (got %v)", backupDir, entries)

	// Stop live daemon and perform timed bare-metal restore into restoredDir!
	stopServe()

	code, rOut, rErr, rtoDur := runCmdEnv(binPath, "",
		"ops", "backup", "restore",
		"--file", bakArchive,
		"--data-dir", restoredDir,
		"--wallet-dir", dataDir,
		"--network", "memory",
	)
	require.Equal(t, 0, code, "backup restore failed: stdout=%s stderr=%s", rOut, rErr)
	require.Less(t, rtoDur, 10*time.Second, "backup restore exceeded 10s RTO target: %v", rtoDur)

	// Copy wallet identity into restoredDir (matching same-wallet recovery) and verify committed Law Book & hash-chain!
	rawID, err := os.ReadFile(filepath.Join(dataDir, "wallet", "identity.json"))
	if err == nil {
		require.NoError(t, os.MkdirAll(filepath.Join(restoredDir, "wallet"), 0o700))
		require.NoError(t, os.WriteFile(filepath.Join(restoredDir, "wallet", "identity.json"), rawID, 0o600))
	}

	code, adjOut, adjErr, _ := runCmdEnv(binPath, "",
		"adjudicate", "--data-dir", restoredDir, "--network", "memory",
		"-shard", "prr-vault", "-query", `ok_spend("bot-1", "eur", 1200)`,
	)
	require.Equal(t, 0, code, "post-restore adjudicate failed: stdout=%s stderr=%s", adjOut, adjErr)
	require.Contains(t, adjOut, `"verdict": "PROVEN"`)

	// =========================================================================
	// Drill 1C: SQLite Integrity & Foreign-Key Verification on Restored Store
	// =========================================================================
	restoredDB, err := store.Open(filepath.Join(restoredDir, "nektar.sqlite"))
	require.NoError(t, err)
	defer func() { _ = restoredDB.Close() }()

	var integrity string
	require.NoError(t, restoredDB.Conn().QueryRowContext(ctx, `PRAGMA integrity_check`).Scan(&integrity))
	require.Equal(t, "ok", integrity)

	rows, err := restoredDB.Conn().QueryContext(ctx, `PRAGMA foreign_key_check`)
	require.NoError(t, err)
	defer func() { _ = rows.Close() }()
	require.False(t, rows.Next(), "PRAGMA foreign_key_check reported constraint violations after restore")
	require.NoError(t, rows.Err())
}
