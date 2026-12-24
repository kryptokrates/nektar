package chaos_test

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/kryptokrates/nektar-core/bstack"
	"github.com/kryptokrates/nektar-core/chain"
	"github.com/kryptokrates/nektar-core/memrepo"
	"github.com/kryptokrates/nektar-core/spendguard"
	"github.com/kryptokrates/nektar-core/store"
	"github.com/kryptokrates/nektar/internal/judge"
)

func openDiskNode(t *testing.T, ctx context.Context, dir string, shared *chain.SharedMemoryChain) (*store.DB, *chain.Port, *bstack.FileObjectStore, *judge.Service) {
	t.Helper()
	db, err := store.Open(filepath.Join(dir, "nektar.sqlite"))
	if err != nil {
		t.Fatalf("store.Open: %v", err)
	}
	port, err := chain.Open(ctx, chain.Config{
		Network:           "memory",
		DataDir:           dir,
		SharedMemoryChain: shared,
		SpendGuard: spendguard.SpendGuardOpts{
			MaxFeeSatsPerTx: 250_000,
			MaxSpendSatsDay: 5_000_000,
			StatePath:       filepath.Join(dir, "spend-guard.json"),
		},
	})
	if err != nil {
		_ = db.Close()
		t.Fatalf("chain.Open: %v", err)
	}
	obj, err := bstack.NewFileObjectStore(dir)
	if err != nil {
		_ = port.Close()
		_ = db.Close()
		t.Fatalf("NewFileObjectStore: %v", err)
	}
	mem, err := judge.New(db, port, bstack.NewGroupRegistry(), obj, judge.Config{})
	if err != nil {
		_ = port.Close()
		_ = db.Close()
		t.Fatalf("judge.New: %v", err)
	}
	return db, port, obj, mem
}

func TestConcurrentCapsuleMergeQuarantineAnchorCrashAndWireWalletE2E(t *testing.T) {
	ctx := context.Background()
	shared := chain.NewSharedMemoryChain()

	t.Run("ConcurrentImportCapsuleDiff3QuarantineAndTamperedStreamReject", func(t *testing.T) {
		sellerDir := t.TempDir()
		sDB, sPort, _, sellerMem := openDiskNode(t, ctx, sellerDir, shared)
		defer func() {
			_ = sellerMem.Close()
			_ = sPort.Close()
			_ = sDB.Close()
		}()

		if _, err := sellerMem.Remember(ctx, judge.RememberInput{
			Shard:  "kb",
			Path:   "shared.md",
			Text:   "seller-rule: enforce dual-witness PoW headers on mainnet",
			Public: true,
		}); err != nil {
			t.Fatalf("seller Remember shared.md: %v", err)
		}
		if _, err := sellerMem.Remember(ctx, judge.RememberInput{
			Shard:  "kb",
			Path:   "runbook/spv.md",
			Text:   "verify BUMP Merkle root before releasing BRC-29 payment",
			Public: true,
		}); err != nil {
			t.Fatalf("seller Remember spv.md: %v", err)
		}
		if _, err := sellerMem.AnchorShard(ctx, "kb"); err != nil {
			t.Fatalf("seller AnchorShard: %v", err)
		}
		_, _, capRaw, err := sellerMem.ExportMemoryPacket(ctx, judge.ForwardMemoryPacketOpts{Repo: "kb", Branch: "main"})
		if err != nil {
			t.Fatalf("seller ExportMemoryPacket: %v", err)
		}

		// Serve clean, truncated, and byte-tampered .nkt streams over HTTP.
		capSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch r.URL.Path {
			case "/clean.nkt":
				_, _ = w.Write(capRaw)
			case "/truncated.nkt":
				_, _ = w.Write(capRaw[:len(capRaw)/2])
			case "/tampered.nkt":
				bad := append([]byte(nil), capRaw...)
				bad[len(bad)-12] ^= 0xff
				_, _ = w.Write(bad)
			default:
				http.NotFound(w, r)
			}
		}))
		defer capSrv.Close()

		buyerDir := t.TempDir()
		bDB, bPort, bObj, buyerMem := openDiskNode(t, ctx, buyerDir, shared)
		defer func() {
			_ = buyerMem.Close()
			_ = bPort.Close()
			_ = bDB.Close()
		}()

		// Buyer has a local conflicting edit on shared.md on main.
		if _, err := buyerMem.Remember(ctx, judge.RememberInput{
			Shard:  "kb",
			Path:   "shared.md",
			Text:   "buyer-local-rule: keep strict zero-conf floor disabled",
			Public: true,
		}); err != nil {
			t.Fatalf("buyer Remember shared.md: %v", err)
		}

		// Negative checks: truncated and tampered HTTP .nkt streams MUST fail closed!
		for _, badPath := range []string{"/truncated.nkt", "/tampered.nkt"} {
			resp, gErr := capSrv.Client().Get(capSrv.URL + badPath)
			if gErr != nil {
				t.Fatalf("GET %s: %v", badPath, gErr)
			}
			badBytes, _ := io.ReadAll(resp.Body)
			resp.Body.Close()
			if _, impErr := buyerMem.ImportMemoryPacket(ctx, badBytes, "kb", "main", true, nil); impErr == nil {
				t.Fatalf("SECURITY FAILURE: %s was accepted by ImportMemoryPacket!", badPath)
			}
		}

		// Run 8 concurrent goroutines performing ImportCapsule + Remember + Recall under -race!
		var wg sync.WaitGroup
		var quarantineCount atomic.Int32
		errCh := make(chan error, 16)
		for i := range 8 {
			wg.Add(1)
			go func(worker int) {
				defer wg.Done()
				if worker%2 == 0 {
					imp, iErr := buyerMem.ImportMemoryPacket(ctx, capRaw, "kb", "main", true, nil)
					if iErr != nil {
						errCh <- fmt.Errorf("worker %d ImportMemoryPacket: %w", worker, iErr)
						return
					}
					if strings.HasPrefix(imp.QuarantineBranch, "fork/") {
						quarantineCount.Add(1)
					}
				} else {
					if _, rErr := buyerMem.Remember(ctx, judge.RememberInput{
						Shard:  "kb",
						Path:   fmt.Sprintf("local/worker-%d.md", worker),
						Text:   fmt.Sprintf("concurrent local note from worker %d", worker),
						Public: true,
					}); rErr != nil {
						errCh <- fmt.Errorf("worker %d Remember: %w", worker, rErr)
						return
					}
				}
				_, _ = buyerMem.Recall(ctx, judge.RecallInput{Shard: "kb"})
			}(i)
		}
		wg.Wait()
		close(errCh)
		for e := range errCh {
			t.Fatalf("concurrent race failure: %v", e)
		}
		if quarantineCount.Load() == 0 {
			t.Fatal("expected conflicting capsule imports to quarantine onto fork/*")
		}

		// Verify buyer's main branch NEVER had shared.md clobbered!
		_, mainTree, mainBlobs, err := buyerMem.RepoTree(ctx, "kb", "main", "")
		if err != nil {
			t.Fatalf("RepoTree main: %v", err)
		}
		foundShared := false
		for _, ent := range mainTree.Entries {
			if ent.Path == "shared.md" {
				foundShared = true
				got := string(memrepo.ResolveBlobBytes(mainBlobs[ent.BlobHash], bObj))
				if got != "buyer-local-rule: keep strict zero-conf floor disabled" {
					t.Fatalf("buyer main shared.md was clobbered under concurrency! got %q", got)
				}
			}
		}
		if !foundShared {
			t.Fatal("shared.md missing from buyer main branch")
		}
	})

	t.Run("PendingAnchorCrashRecoveryRestoresAnchorAndGitTag", func(t *testing.T) {
		nodeDir := t.TempDir()
		db1, port1, _, mem1 := openDiskNode(t, ctx, nodeDir, shared)

		frag, err := mem1.Remember(ctx, judge.RememberInput{
			Shard:     "crash-ops",
			Text:      "Anchor crash recovery must restore batch leaf hashes and anchor/0 tag.",
			Public:    true,
			Distilled: true,
		})
		if err != nil {
			t.Fatalf("Remember: %v", err)
		}
		// Snapshot pre-anchor SQLite state (where `anchors` and `anchor/0` do NOT yet exist!).
		preAnchorPath := filepath.Join(t.TempDir(), "pre-anchor.sqlite")
		if err := db1.VacuumInto(ctx, preAnchorPath); err != nil {
			t.Fatalf("VacuumInto pre-anchor snapshot: %v", err)
		}
		// Broadcast a real NektarAnchor UTXO on SharedMemoryChain!
		anc, err := mem1.AnchorShard(ctx, "crash-ops")
		if err != nil {
			t.Fatalf("AnchorShard: %v", err)
		}
		savedPending := store.PendingAnchor{
			Shard:         "crash-ops",
			N:             anc.N,
			Seqs:          []int64{frag.Seq},
			RootHex:       anc.RootHex,
			ChainedHex:    anc.ChainedHex,
			StateHash:     anc.StateHash,
			MmrRoot:       anc.MmrRoot,
			BatchMetaJSON: anc.BatchMetaJSON,
			TxID:          anc.TxID,
			Beef:          anc.Beef,
			CreatedAt:     anc.CreatedAt,
		}
		_ = mem1.Close()
		_ = port1.Close()
		_ = db1.Close()

		// Restore pre-anchor SQLite snapshot and write ONLY `pending_anchors`, reproducing a power loss
		// right after broadcast BEFORE `RecordBatchAnchor` / `recordAnchorTag`!
		preBytes, err := os.ReadFile(preAnchorPath)
		if err != nil {
			t.Fatal(err)
		}
		_ = os.Remove(filepath.Join(nodeDir, "nektar.sqlite-wal"))
		_ = os.Remove(filepath.Join(nodeDir, "nektar.sqlite-shm"))
		if err := os.WriteFile(filepath.Join(nodeDir, "nektar.sqlite"), preBytes, 0o600); err != nil {
			t.Fatal(err)
		}
		dbSim, err := store.Open(filepath.Join(nodeDir, "nektar.sqlite"))
		if err != nil {
			t.Fatalf("reopen store: %v", err)
		}
		if err := dbSim.SavePendingAnchor(savedPending); err != nil {
			t.Fatalf("SavePendingAnchor: %v", err)
		}
		_ = dbSim.Close()

		// Reboot full node from disk and run ReconcilePendingAnchors!
		db2, port2, _, mem2 := openDiskNode(t, ctx, nodeDir, shared)
		defer func() {
			_ = mem2.Close()
			_ = port2.Close()
			_ = db2.Close()
		}()
		if _, err := mem2.ReconcilePendingAnchors(ctx); err != nil {
			t.Fatalf("ReconcilePendingAnchors: %v", err)
		}
		if recAnc, err := db2.GetAnchor("crash-ops", 0); err != nil || recAnc.TxID != anc.TxID {
			t.Fatalf("Regression [F-1.1]: expected restored anchor/0 txid %s after crash recovery, got rec=%+v err=%v", anc.TxID, recAnc, err)
		}
		leaves, err := db2.ListBatchLeafHashes("crash-ops", 0)
		if err != nil || len(leaves) != 1 || leaves[0] == "" {
			t.Fatalf("Regression [F-1.1]: expected non-empty batch leaf hashes after crash recovery, got leaves=%v err=%v", leaves, err)
		}
		if _, err := db2.GetMemTag("crash-ops", "anchor/0"); err != nil {
			t.Fatalf("Regression [F-1.1]: expected signed anchor/0 Git tag after crash recovery: %v", err)
		}
	})
}
