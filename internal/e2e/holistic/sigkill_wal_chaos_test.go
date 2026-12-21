package holistic_test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/kryptokrates/nektar-core/store"
)

// TestViolentSIGKILL_MultiAgentWALWriteStormAndDAGIntegrity executes Checklist #4 (SQLite howtocorrupt.html / WAL):
//   - Spawns real disk-backed `nektar serve` and `nektar-memory serve` daemon processes.
//   - Across 3 consecutive violent `Process.Kill()` (`SIGKILL` / `TerminateProcess`) crash-restart cycles,
//     hammers both daemons from 6 concurrent agent writers, kills both mid-flight, restarts immediately
//     with zero manual cleanup, and verifies 100% survival of acknowledged writes + `PRAGMA integrity_check == "ok"`.
func TestViolentSIGKILL_MultiAgentWALWriteStormAndDAGIntegrity(t *testing.T) {
	binPath, companionBin := buildPairedSuiteBinaries(t)
	fakeHome := isolateHomeEnv(t)

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()

	judgeDir := filepath.Join(fakeHome, ".nektar", "chaos-wal")
	memDir := filepath.Join(fakeHome, ".nektar-memory", "chaos-wal")
	require.NoError(t, os.MkdirAll(judgeDir, 0o700))
	require.NoError(t, os.MkdirAll(memDir, 0o700))

	opToken := "chaos-op-token-0123456789abcdef0123456789abcdef"
	memToken := "chaos-mem-token-0123456789abcdef0123456789abcdef"

	baseEnv := append(os.Environ(),
		"HOME="+fakeHome,
		"USERPROFILE="+fakeHome,
		"NEKTAR_DATA_DIR="+judgeDir,
		"NEKTAR_MEMORY_DATA_DIR="+memDir,
		"NEKTAR_OPERATOR_TOKEN="+opToken,
		"NEKTAR_HTTP_TOKEN="+opToken,
		"NEKTAR_MEMORY_TOKEN="+memToken,
		"NEKTAR_ISOLATED_DAEMON=1",
		"NEKTAR_NO_AUTO_WATCH=1",
		"NEKTAR_NO_AUTOSTART=1",
		"NEKTAR_NO_MEMORY=1",
	)

	hc := &http.Client{Timeout: 2 * time.Second}

	bootJudge := func() (baseURL string, killFn func()) {
		addr := reserveFreeLoopbackAddr(t)
		cmd := exec.CommandContext(ctx, binPath,
			"serve", "--network", "testnet", "--listen", addr, "--data-dir", judgeDir,
		) //nolint:gosec // controlled test binary
		cmd.Env = baseEnv
		out := &holisticSyncBuf{}
		cmd.Stdout = out
		cmd.Stderr = out
		require.NoError(t, cmd.Start())
		done := make(chan struct{})
		go func() {
			_ = cmd.Wait()
			close(done)
		}()

		u := "http://" + addr
		up := false
		for range 120 {
			if resp, err := hc.Get(u + "/v1/health"); err == nil {
				_ = resp.Body.Close()
				if resp.StatusCode == http.StatusOK {
					up = true
					break
				}
			}
			time.Sleep(80 * time.Millisecond)
		}
		require.True(t, up, "nektar serve failed to boot after crash:\n%s", out.String())
		killFn = func() {
			if cmd.Process != nil {
				_ = cmd.Process.Kill()
			}
			select {
			case <-done:
			case <-time.After(5 * time.Second):
			}
		}
		t.Cleanup(killFn)
		return u, killFn
	}

	bootMemory := func() (baseURL string, killFn func()) {
		if companionBin == "" {
			return "", func() {}
		}
		addr := reserveFreeLoopbackAddr(t)
		cmd := exec.CommandContext(ctx, companionBin,
			"serve", "-testnet", "-addr", addr, "-data-dir", memDir,
		) //nolint:gosec // controlled test binary
		cmd.Env = baseEnv
		out := &holisticSyncBuf{}
		cmd.Stdout = out
		cmd.Stderr = out
		require.NoError(t, cmd.Start())
		done := make(chan struct{})
		go func() {
			_ = cmd.Wait()
			close(done)
		}()

		u := "http://" + addr
		up := false
		for range 120 {
			if resp, err := hc.Get(u + "/v1/health"); err == nil {
				_ = resp.Body.Close()
				if resp.StatusCode == http.StatusOK {
					up = true
					break
				}
			}
			time.Sleep(80 * time.Millisecond)
		}
		require.True(t, up, "nektar-memory serve failed to boot after crash:\n%s", out.String())
		killFn = func() {
			if cmd.Process != nil {
				_ = cmd.Process.Kill()
			}
			select {
			case <-done:
			case <-time.After(5 * time.Second):
			}
		}
		t.Cleanup(killFn)
		return u, killFn
	}

	var ackMu sync.Mutex
	var ackJudgeAtoms []string
	var ackMemMarkers []string

	for cycle := range 3 {
		judgeURL, killJudge := bootJudge()
		memURL, killMem := bootMemory()

		stopWriters := make(chan struct{})
		var wg sync.WaitGroup

		// 3 concurrent Judge fact writers
		for w := range 3 {
			wg.Add(1)
			go func(worker int) {
				defer wg.Done()
				seq := 0
				for {
					select {
					case <-stopWriters:
						return
					default:
					}
					seq++
					atomID := fmt.Sprintf("c%d_w%d_s%d", cycle, worker, seq)
					atom := fmt.Sprintf(`chaos_fact(%q, %d)`, atomID, seq)
					body, _ := json.Marshal(map[string]any{
						"atoms": []string{atom},
						"tier":  25,
					})
					req, _ := http.NewRequestWithContext(ctx, http.MethodPost, judgeURL+"/v1/lawbook/chaos/facts", bytes.NewReader(body))
					req.Header.Set("Content-Type", "application/json")
					req.Header.Set("Authorization", "Bearer "+opToken)
					if resp, err := hc.Do(req); err == nil {
						_ = resp.Body.Close()
						if resp.StatusCode == http.StatusOK {
							ackMu.Lock()
							ackJudgeAtoms = append(ackJudgeAtoms, atomID)
							ackMu.Unlock()
						}
					}
				}
			}(w)
		}

		// 3 concurrent Memory writers (Claude/Codex/Obsidian simulation)
		if memURL != "" {
			for w := range 3 {
				wg.Add(1)
				go func(worker int) {
					defer wg.Done()
					seq := 0
					for {
						select {
						case <-stopWriters:
							return
						default:
						}
						seq++
						marker := fmt.Sprintf("CHAOS_MEM_C%d_W%d_S%d", cycle, worker, seq)
						body, _ := json.Marshal(map[string]any{
							"space": "project/chaos-repo",
							"path":  fmt.Sprintf("notes/%s.md", marker),
							"text":  "Verified durability marker " + marker,
						})
						req, _ := http.NewRequestWithContext(ctx, http.MethodPost, memURL+"/v1/remember", bytes.NewReader(body))
						req.Header.Set("Content-Type", "application/json")
						req.Header.Set("Authorization", "Bearer "+memToken)
						if resp, err := hc.Do(req); err == nil {
							_ = resp.Body.Close()
							if resp.StatusCode == http.StatusOK {
								ackMu.Lock()
								ackMemMarkers = append(ackMemMarkers, marker)
								ackMu.Unlock()
							}
						}
					}
				}(w)
			}
		}

		// Let writers saturate SQLite WAL for 260ms, then pull the plug violently mid-transaction!
		time.Sleep(260 * time.Millisecond)
		killJudge()
		killMem()
		close(stopWriters)
		wg.Wait()
	}

	require.NotEmpty(t, ackJudgeAtoms, "expected committed Judge facts before SIGKILLs")

	// Final boot after 3 violent SIGKILLs: verify EVERY acknowledged fact & memory survived + doctor shard_integrity!
	judgeURL, killJudge := bootJudge()
	memURL, killMem := bootMemory()

	reqContents, _ := http.NewRequestWithContext(ctx, http.MethodGet, judgeURL+"/v1/lawbook/chaos/contents", nil)
	reqContents.Header.Set("Authorization", "Bearer "+opToken)
	respC, err := hc.Do(reqContents)
	require.NoError(t, err)
	var contentsRaw bytes.Buffer
	_, _ = contentsRaw.ReadFrom(respC.Body)
	_ = respC.Body.Close()
	require.Equal(t, http.StatusOK, respC.StatusCode, contentsRaw.String())
	contentsStr := contentsRaw.String()
	for _, id := range ackJudgeAtoms {
		require.Contains(t, contentsStr, id, "HTTP-200 acknowledged Judge fact %q lost across SIGKILL!", id)
	}

	reqDoc, _ := http.NewRequestWithContext(ctx, http.MethodPost, judgeURL+"/v1/doctor", bytes.NewReader([]byte(`{}`)))
	reqDoc.Header.Set("Content-Type", "application/json")
	reqDoc.Header.Set("Authorization", "Bearer "+opToken)
	respDoc, err := hc.Do(reqDoc)
	require.NoError(t, err)
	var docBody bytes.Buffer
	_, _ = docBody.ReadFrom(respDoc.Body)
	_ = respDoc.Body.Close()
	require.Equal(t, http.StatusOK, respDoc.StatusCode)
	require.NotContains(t, docBody.String(), `"status":"red"`, "doctor reported red check after 3x SIGKILL: %s", docBody.String())

	if memURL != "" && len(ackMemMarkers) > 0 {
		for _, mk := range ackMemMarkers {
			qBody, _ := json.Marshal(map[string]any{
				"space":                "project/chaos-repo",
				"query":                mk,
				"limit":                5,
				"allowUnanchoredDraft": true,
				"ownerView":            true,
			})
			reqR, _ := http.NewRequestWithContext(ctx, http.MethodPost, memURL+"/v1/recall", bytes.NewReader(qBody))
			reqR.Header.Set("Content-Type", "application/json")
			reqR.Header.Set("Authorization", "Bearer "+memToken)
			respR, rErr := hc.Do(reqR)
			require.NoError(t, rErr)
			var rBuf bytes.Buffer
			_, _ = rBuf.ReadFrom(respR.Body)
			_ = respR.Body.Close()
			require.Equal(t, http.StatusOK, respR.StatusCode)
			require.Contains(t, rBuf.String(), mk, "HTTP-200 acknowledged memory %q lost across SIGKILL!", mk)
		}
	}

	killJudge()
	killMem()
	time.Sleep(250 * time.Millisecond)

	// Direct SQLite PRAGMA integrity_check on the surviving on-disk WAL files!
	jDB, err := store.Open(filepath.Join(judgeDir, "nektar.sqlite"))
	require.NoError(t, err)
	defer func() { _ = jDB.Close() }()
	var jInt string
	require.NoError(t, jDB.Conn().QueryRowContext(ctx, `PRAGMA integrity_check`).Scan(&jInt))
	require.Equal(t, "ok", jInt)
}
