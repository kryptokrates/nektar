package judge

import (
	"bytes"
	"crypto/rand"
	"encoding/base64"
	"fmt"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"sync"
	"testing"
	"time"

	"github.com/kryptokrates/nektar-core/bstack"
	"github.com/kryptokrates/nektar-core/hub"
	"github.com/kryptokrates/nektar-core/p2pgasp"
)

func TestP2PSyncChaosRecovery(t *testing.T) {
	t.Run("AbortedAndResumedDiskStagedChunkTransfer", func(t *testing.T) {
		stagingDir := filepath.Join(t.TempDir(), "sync-staging")

		// Synthesize an incompressible 300 KiB payload (~400 KiB base64 JSON => 3 streaming chunks).
		rawZip := make([]byte, 300*1024)
		if _, rErr := rand.Read(rawZip); rErr != nil {
			t.Fatal(rErr)
		}
		domains := map[string]string{
			"aaaa1111": "finance",
			"bbbb2222": "medical",
		}
		chunks, tid, totalBytes, err := bstack.EncodeSyncShardChunks(bstack.SyncDeltaEnvelope{
			Shard:      "chaos-large",
			HeadCommit: "commit-chaos-1",
		}, domains, rawZip)
		if err != nil {
			t.Fatalf("EncodeSyncShardChunks: %v", err)
		}
		if len(chunks) < 3 || tid == "" || totalBytes <= bstack.SyncChunkSize*2 {
			t.Fatalf("expected >=3 chunks for 420 KiB payload, got chunks=%d totalBytes=%d", len(chunks), totalBytes)
		}

		// Phase 1: Deliver chunks 0 and 2 out-of-order, dropping chunk 1 (simulating link drop / sleep).
		asm1 := bstack.NewSyncChunkAssembler(stagingDir)
		if _, _, complete, err := asm1.Accept(chunks[0]); err != nil || complete {
			t.Fatalf("chunk 0: complete=%v err=%v", complete, err)
		}
		if _, _, complete, err := asm1.Accept(chunks[2]); err != nil || complete {
			t.Fatalf("chunk 2: complete=%v err=%v", complete, err)
		}

		// Verify partial transfer is staged on disk cleanly.
		entries, err := os.ReadDir(filepath.Join(stagingDir, tid))
		if err != nil || len(entries) != 2 {
			t.Fatalf("expected 2 staged chunk files on disk, got entries=%d err=%v", len(entries), err)
		}

		// Phase 2: Simulate daemon restart with a fresh SyncChunkAssembler on the same stagingDir.
		asm2 := bstack.NewSyncChunkAssembler(stagingDir)

		// Re-deliver duplicate chunk 0 (idempotent) and then valid chunk 1 after restart.
		if _, _, complete, err := asm2.Accept(chunks[0]); err != nil || complete {
			t.Fatalf("re-deliver chunk 0: complete=%v err=%v", complete, err)
		}
		gotDomains, gotZip, complete, err := asm2.Accept(chunks[1])
		if err != nil || !complete {
			t.Fatalf("resumed chunk 1 failed: complete=%v err=%v", complete, err)
		}
		if !bytes.Equal(gotZip, rawZip) {
			t.Fatalf("reassembled archive bytes mismatch (got=%d want=%d)", len(gotZip), len(rawZip))
		}
		if gotDomains["aaaa1111"] != "finance" || gotDomains["bbbb2222"] != "medical" {
			t.Fatalf("reassembled domains mismatch: %+v", gotDomains)
		}

		// Completed transfer staging folder must be cleaned up automatically.
		if _, err := os.Stat(filepath.Join(stagingDir, tid)); !os.IsNotExist(err) {
			t.Fatalf("expected completed transfer staging dir removed, stat err=%v", err)
		}

		// Phase 3: Poisoned chunk must fail SHA-256 verification and purge staging so a clean retry succeeds.
		badChunk1 := chunks[1]
		badRaw, err := base64.StdEncoding.DecodeString(badChunk1.ChunkB64)
		if err != nil {
			t.Fatalf("decode chunk 1: %v", err)
		}
		badRaw[0] ^= 0xff
		badChunk1.ChunkB64 = base64.StdEncoding.EncodeToString(badRaw)
		_, _, _, _ = asm2.Accept(chunks[0])
		_, _, _, _ = asm2.Accept(chunks[2])
		if _, _, complete, err := asm2.Accept(badChunk1); err == nil || complete {
			t.Fatalf("expected SHA-256 rejection for tampered chunk 1, got complete=%v err=%v", complete, err)
		}
		// Clean full retry recovers cleanly after poisoned attempt purged staging.
		_, _, _, _ = asm2.Accept(chunks[0])
		_, _, _, _ = asm2.Accept(chunks[1])
		_, retryZip, retryComplete, retryErr := asm2.Accept(chunks[2])
		if retryErr != nil || !retryComplete || !bytes.Equal(retryZip, rawZip) {
			t.Fatalf("clean retry after tamper failed: complete=%v err=%v", retryComplete, retryErr)
		}
	})

	t.Run("ConcurrentSyncNowAndSQLiteWALStormWithGoroutineLeakCheck", func(t *testing.T) {
		ctx := t.Context()

		hubNode, err := hub.NewNode(hub.Config{Network: "memory", DataDir: t.TempDir()})
		if err != nil {
			t.Fatalf("hub.NewNode: %v", err)
		}
		ts := httptest.NewServer(hubNode.Handler())

		svcA, _ := newTestMemoryService(t)
		svcB, _ := newTestMemoryService(t)

		// Establish goroutine baseline after test SQLite pools exist, before starting paired SyncWorkers.
		runtime.GC()
		time.Sleep(50 * time.Millisecond)
		baseGoroutines := runtime.NumGoroutine()

		// Seed initial facts on two shards before pairing.
		for _, shard := range []string{"chaos-alpha", "chaos-beta"} {
			if _, err := svcA.AssertFact(ctx, AssertFactInput{
				Shard: shard,
				Tier:  25,
				Atoms: []string{fmt.Sprintf(`seed_fact(%q, 0)`, shard)},
			}); err != nil {
				t.Fatalf("seed %s: %v", shard, err)
			}
		}

		swA := NewSyncWorker(svcA, func() []string { return []string{ts.URL} }, nil)
		swA.SetP2PConfig(p2pgasp.MeshConfig{
			ListenAddr:       "127.0.0.1:0",
			DisableLAN:       true,
			DisablePortMap:   true,
			DisableRoamWatch: true,
		})
		swA.Start(ctx)

		pairToken, _, err := swA.Pair(ctx, "chaos-node-a", []string{ts.URL}, bstack.SyncTransportRing, 10*time.Minute)
		if err != nil {
			swA.Stop()
			ts.Close()
			_ = hubNode.Close()
			t.Fatalf("Pair A: %v", err)
		}

		swB := NewSyncWorker(svcB, func() []string { return []string{ts.URL} }, nil)
		swB.SetP2PConfig(p2pgasp.MeshConfig{
			ListenAddr:       "127.0.0.1:0",
			DisableLAN:       true,
			DisablePortMap:   true,
			DisableRoamWatch: true,
		})
		swB.Start(ctx)

		if _, err := swB.Join(ctx, pairToken, "chaos-node-b"); err != nil {
			swB.Stop()
			swA.Stop()
			ts.Close()
			_ = hubNode.Close()
			t.Fatalf("Join B: %v", err)
		}

		// Hammer SQLite WAL + SyncNow concurrently across 4 writers + 2 sync storms.
		const (
			writersPerShard = 2
			writesPerWorker = 4
		)
		var wg sync.WaitGroup
		errCh := make(chan error, 64)

		for _, shard := range []string{"chaos-alpha", "chaos-beta"} {
			for wID := range writersPerShard {
				wg.Add(1)
				go func(sh string, worker int) {
					defer wg.Done()
					for step := range writesPerWorker {
						atom := fmt.Sprintf(`chaos_event(%q, %d, %d)`, sh, worker, step)
						if _, aErr := svcA.AssertFact(ctx, AssertFactInput{
							Shard: sh,
							Tier:  25,
							Atoms: []string{atom},
						}); aErr != nil {
							errCh <- fmt.Errorf("AssertFact(%s,w%d,s%d): %w", sh, worker, step, aErr)
							return
						}
					}
				}(shard, wID)
			}
		}

		for _, sw := range []*SyncWorker{swA, swB} {
			wg.Add(1)
			go func(worker *SyncWorker) {
				defer wg.Done()
				for range 3 {
					_, _ = worker.SyncNow(ctx)
					time.Sleep(25 * time.Millisecond)
				}
			}(sw)
		}

		wg.Wait()
		close(errCh)
		for wErr := range errCh {
			t.Fatalf("concurrent WAL/sync storm error: %v", wErr)
		}

		// Final deterministic catch-up and strict root convergence verification.
		if _, err := swA.SyncNow(ctx); err != nil {
			t.Fatalf("final swA.SyncNow: %v", err)
		}
		if _, err := swB.SyncNow(ctx); err != nil {
			t.Fatalf("final swB.SyncNow: %v", err)
		}

		for _, shard := range []string{"chaos-alpha", "chaos-beta"} {
			stA, err := svcA.GetLawBookState(shard)
			if err != nil {
				t.Fatalf("GetLawBookState A (%s): %v", shard, err)
			}
			stB, err := svcB.GetLawBookState(shard)
			if err != nil {
				t.Fatalf("GetLawBookState B (%s): %v", shard, err)
			}
			if stA.ABoxRoot == "" || stA.ABoxRoot != stB.ABoxRoot {
				t.Fatalf("shard %s failed to converge under WAL/sync chaos: A=%s B=%s", shard, stA.ABoxRoot, stB.ABoxRoot)
			}
			// Spot-check that Node B can independently adjudicate the last asserted fact.
			lastAtom := fmt.Sprintf(`chaos_event(%q, %d, %d)`, shard, writersPerShard-1, writesPerWorker-1)
			res, err := svcB.Adjudicate(ctx, AdjudicateInput{
				Shard:     shard,
				QueryAtom: lastAtom,
			})
			if err != nil || res.Verdict != "PROVEN" {
				t.Fatalf("Node B failed to prove %s after chaos sync: verdict=%+v err=%v", lastAtom, res, err)
			}
		}

		// Clean shutdown of both workers, HTTP server, and Hub; verify zero goroutine leaks.
		swB.Stop()
		swA.Stop()
		ts.Close()
		_ = hubNode.Close()

		// Allow idle HTTP/QUIC transport goroutines a brief grace period to drain cleanly.
		const maxAllowedDelta = 6
		deadline := time.Now().Add(4 * time.Second)
		var finalGoroutines int
		for {
			runtime.GC()
			finalGoroutines = runtime.NumGoroutine()
			if finalGoroutines <= baseGoroutines+maxAllowedDelta {
				break
			}
			if time.Now().After(deadline) {
				buf := make([]byte, 1<<20)
				n := runtime.Stack(buf, true)
				t.Fatalf("goroutine leak after SyncWorker Stop(): baseline=%d final=%d (delta=%d > %d)\n%s",
					baseGoroutines, finalGoroutines, finalGoroutines-baseGoroutines, maxAllowedDelta, string(buf[:n]))
			}
			time.Sleep(100 * time.Millisecond)
		}
		t.Logf("chaos sync converged & cleaned up: goroutines baseline=%d final=%d (delta=%+d)",
			baseGoroutines, finalGoroutines, finalGoroutines-baseGoroutines)
	})
}
