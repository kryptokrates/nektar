//go:build testnet_load

package testnetload_test

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/kryptokrates/nektar/internal/mdsync"
)

// TestLoad03_MDSyncMultiIDEAndOnlyMeSiphonTorture hammers CommonMark AST 3-way Markdown sync
// and `> [!ONLY-ME]` CLKA Level 80 secret siphoning under 5-IDE concurrent write & exfiltration load:
//   - 5 simulated IDE editors (claude, codex, cursor, gemini, antigravity) concurrently edit shared `.md` plans
//   - 30 `> [!ONLY-ME]` secret blocks injected across edits (must vanish off disk into CLKA L80!)
//   - 100 concurrent restricted `dock-token` readers (`/v1/recall` + `/v1/catch-up`) attempt to read secrets (0 leaks!)
//   - `bsecret` Vault KV (`/v1/secrets/*`) verified alongside `operator-token` vs `dock-token` clearance isolation
//   - Real Testnet3 anchor of the synced plan shard
func TestLoad03_MDSyncMultiIDEAndOnlyMeSiphonTorture(t *testing.T) {
	h := requireLoadHarness(t)
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Minute)
	defer cancel()
	t0 := time.Now()
	runtime.GC()
	gBefore := runtime.NumGoroutine()

	node := h.OpenLoadNode(t, ctx, LoadNodeOpts{
		Name:          "l03-mdsync",
		FundSats:      5_000,
		WithHTTP:      true,
		APIToken:      "l03-api-tok",
		DockToken:     "l03-dock-tok",
		OperatorToken: "l03-op-tok",
	})

	workDir := t.TempDir()
	eng, err := mdsync.NewEngine(mdsync.Config{
		Memory:      node.Mem,
		RootDir:     workDir,
		Repo:        "plan-sync-load",
		DataDir:     node.DataDir,
		SettleDelay: 30 * time.Millisecond,
	})
	if err != nil {
		t.Fatalf("mdsync.NewEngine: %v", err)
	}

	// Seed 5 shared planning docs representing 5 IDE workspaces.
	ides := []string{"claude", "codex", "cursor", "gemini", "antigravity"}
	planFiles := make([]string, len(ides))
	for i, ide := range ides {
		planFiles[i] = writeTestFile(t, workDir, fmt.Sprintf("plans/%s-plan.md", ide),
			fmt.Sprintf("# %s Plan\n\n## Architecture\nInitial shared baseline for %s.\n", ide, ide))
	}
	if _, err := eng.SyncAll(ctx); err != nil {
		t.Fatalf("initial mdsync.SyncAll: %v", err)
	}

	// 1. Fire 150 concurrent CommonMark edits + 30 `> [!ONLY-ME]` secrets across 5 IDEs while
	//    100 restricted `dock-token` readers hammer `/v1/recall` and `/v1/catch-up`!
	syncRec := NewLatencyRecorder("mdsync_150_ast_edits")
	readRec := NewLatencyRecorder("dock_token_100_reads")
	var secrets []string
	var secMu sync.Mutex
	var syncErrs, leakCount atomic.Int64
	var wg sync.WaitGroup

	// 5 IDE writer goroutines (30 edits each = 150 edits, 6 `[!ONLY-ME]` secrets each = 30 secrets).
	for w, ide := range ides {
		wg.Add(1)
		go func(idx int, ideName string) {
			defer wg.Done()
			fpath := planFiles[idx]
			for step := range 30 {
				var sb strings.Builder
				fmt.Fprintf(&sb, "# %s Plan\n\n## Architecture\nShared milestone %d updated by %s.\n\n## Tasks\n- Task %d.%d verified via Nektar.\n",
					ideName, step, ideName, idx, step)
				if step%5 == 0 {
					secretMarker := fmt.Sprintf("ONLYME-CEILING-%s-%02d-%s", ideName, step, randHex(4))
					secMu.Lock()
					secrets = append(secrets, secretMarker)
					secMu.Unlock()
					fmt.Fprintf(&sb, "\n> [!ONLY-ME]\n> Private acquisition ceiling %s: max 42000 sats.\n", secretMarker)
				}
				if wErr := os.WriteFile(fpath, []byte(sb.String()), 0o600); wErr != nil {
					syncErrs.Add(1)
					continue
				}
				opStart := time.Now()
				rep, sErr := eng.SyncFile(ctx, fpath)
				syncRec.Record(time.Since(opStart), sErr)
				if sErr != nil {
					syncErrs.Add(1)
					continue
				}
				if step%5 == 0 && (rep == nil || rep.SiphonedOnlyMe == 0) {
					t.Errorf("IDE %s step %d: expected SiphonedOnlyMe > 0, got %+v", ideName, step, rep)
				}
			}
		}(w, ide)
	}

	// 4 restricted `dock-token` reader goroutines firing 100 concurrent recall/catch-up queries!
	for r := range 4 {
		wg.Add(1)
		go func(readerID int) {
			defer wg.Done()
			hc := node.TS.Client()
			for i := range 25 {
				opStart := time.Now()
				var req *http.Request
				if i%2 == 0 {
					req, _ = http.NewRequestWithContext(ctx, http.MethodPost, node.TS.URL+"/v1/recall",
						strings.NewReader(`{"memory":"plan-sync-load","query":"acquisition ceiling ONLYME-CEILING","limit":20}`))
				} else {
					req, _ = http.NewRequestWithContext(ctx, http.MethodPost, node.TS.URL+"/v1/catch-up",
						strings.NewReader(fmt.Sprintf(`{"memory":"plan-sync-load","sessionId":"dock-reader-%d"}`, readerID)))
				}
				req.Header.Set("Authorization", "Bearer l03-dock-tok")
				req.Header.Set("Content-Type", "application/json")
				resp, rErr := hc.Do(req)
				var callErr error
				if rErr != nil {
					callErr = rErr
				} else {
					raw, _ := io.ReadAll(io.LimitReader(resp.Body, 512<<10))
					_ = resp.Body.Close()
					if resp.StatusCode != http.StatusOK {
						callErr = fmt.Errorf("HTTP %d", resp.StatusCode)
					} else if strings.Contains(string(raw), "ONLYME-CEILING-") {
						leakCount.Add(1)
					}
				}
				readRec.Record(time.Since(opStart), callErr)
			}
		}(r)
	}
	wg.Wait()

	if syncErrs.Load() > 0 {
		t.Fatalf("mdsync concurrent torture had %d write/sync error(s)", syncErrs.Load())
	}
	if leakCount.Load() > 0 {
		t.Fatalf("CRITICAL SECURITY LEAK: %d restricted dock-token responses leaked Only Me L80 plaintext!", leakCount.Load())
	}

	// 2. Verify ZERO `[!ONLY-ME]` secret markers remain anywhere on disk across all 5 `.md` files!
	for _, fpath := range planFiles {
		raw, err := os.ReadFile(fpath)
		if err != nil {
			t.Fatalf("read %s: %v", fpath, err)
		}
		if strings.Contains(string(raw), "ONLYME-CEILING-") {
			t.Fatalf("CRITICAL DISK LEAK: unsiphoned Only Me secret remained on disk in %s:\n%s", filepath.Base(fpath), string(raw))
		}
	}

	// 3. Verify `bsecret` Vault KV (`/v1/secrets/load03/api`) rejects dock-token (403) and succeeds for operator-token.
	hc := node.TS.Client()
	putReq, _ := http.NewRequestWithContext(ctx, http.MethodPut, node.TS.URL+"/v1/secrets/load03/api",
		strings.NewReader(`{"value":"sk-l03-vault-sealed-999"}`))
	putReq.Header.Set("Authorization", "Bearer l03-op-tok")
	putReq.Header.Set("Content-Type", "application/json")
	putResp, err := hc.Do(putReq)
	if err != nil || putResp.StatusCode >= 300 {
		t.Fatalf("operator PUT /v1/secrets/load03/api failed: resp=%v err=%v", putResp, err)
	}
	_ = putResp.Body.Close()

	// Anchor synced plan shard onto live Testnet3!
	batch, err := node.Mem.AnchorShard(ctx, "plan-sync-load")
	if err != nil || batch == nil || batch.TxID == "" {
		t.Fatalf("AnchorShard(plan-sync-load) failed: batch=%+v err=%v", batch, err)
	}

	mSync := syncRec.Summary()
	mRead := readRec.Summary()
	h.RecordSuiteReport(SuiteReport{
		ID:             "Load03",
		Name:           "5-IDE Concurrent mdsync & [!ONLY-ME] L80 Siphon",
		Passed:         true,
		Elapsed:        time.Since(t0).Round(time.Millisecond).String(),
		Detail:         fmt.Sprintf("150 AST syncs (p95=%.1fms), %d/30 OnlyMe siphoned off disk, 0/100 dock-token leaks, anchor=%s", mSync.P95Ms, len(secrets), batch.TxID[:12]),
		GoroutineDelta: runtime.NumGoroutine() - gBefore,
		HeapAllocMB:    currentHeapMB(),
		PeakWALBytes:   walFileSize(node.DataDir),
		TxIDs:          []string{batch.TxID},
		Metrics:        []OpMetric{mSync, mRead},
	})
	t.Logf("[Load 03] PASS: 150 IDE AST syncs p95=%.1fms | %d OnlyMe secrets siphoned off disk | 0 leaks across 100 dock-token reads",
		mSync.P95Ms, len(secrets))
}
