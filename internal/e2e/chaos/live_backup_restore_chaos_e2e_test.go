package chaos_test

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/kryptokrates/nektar/internal/backup"
	"github.com/kryptokrates/nektar/internal/chain"
	"github.com/kryptokrates/nektar/internal/memory"
	"github.com/kryptokrates/nektar/internal/policy"
	"github.com/kryptokrates/nektar/internal/reasoning"
)

func TestLiveUnderLoadBackupAndCleanRoomRestoreE2E(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	shared := chain.NewSharedMemoryChain()

	liveDir := t.TempDir()
	backupDir := t.TempDir()
	cleanRoomDir := t.TempDir()

	db1, port1, _, mem1 := openDiskNode(t, ctx, liveDir, shared)

	// 1. Seed CLKA-encrypted private memory + public anchored memory + verified nektarr1.* receipt.
	if _, err := mem1.Remember(ctx, memory.RememberInput{
		Shard: "private-vault",
		Text:  "CLKA-sealed disaster recovery runbook key rotation schedule: every 30 days.",
		Level: 2,
	}); err != nil {
		t.Fatalf("Remember private: %v", err)
	}
	pubFrag, err := mem1.Remember(ctx, memory.RememberInput{
		Shard:      "ops",
		Text:       "WAL-safe NKTBAK02 backups verify SHA-256 and SQLite integrity_check before restore.",
		Public:     true,
		Distilled:  true,
		AutoAnchor: true,
	})
	if err != nil {
		t.Fatalf("Remember public: %v", err)
	}
	ga, err := mem1.GroundedAnswer(ctx, memory.GroundedAnswerInput{
		Claims: []reasoning.Claim{{
			Text:  "WAL-safe NKTBAK02 backups verify SHA-256 and SQLite integrity_check before restore.",
			Cites: []reasoning.FragmentRef{{Shard: "ops", Seq: pubFrag.Seq}},
		}},
		AutoAnchor: true,
	})
	if err != nil || ga.ReceiptToken == "" {
		t.Fatalf("GroundedAnswer: ga=%+v err=%v", ga, err)
	}

	// 2. Regression [F-11.2]: Hammer `hub_modules/bbox/payments.jsonl` AND concurrent SQLite `Remember` writes
	// continuously while `BackupNow` snapshots and tars `liveDir`!
	paymentsPath := filepath.Join(liveDir, "hub_modules", "bbox", "payments.jsonl")
	if err := os.MkdirAll(filepath.Dir(paymentsPath), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(paymentsPath, []byte("{\"seq\":0}\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	var stopMutators atomic.Bool
	writerDone := make(chan struct{})
	go func() {
		defer close(writerDone)
		for i := 1; !stopMutators.Load(); i++ {
			f, oErr := os.OpenFile(paymentsPath, os.O_APPEND|os.O_WRONLY, 0o600)
			if oErr == nil {
				_, _ = fmt.Fprintf(f, "{\"seq\":%d,\"sats\":10}\n", i)
				_ = f.Close()
			}
			if i <= 8 {
				_, _ = mem1.Remember(ctx, memory.RememberInput{
					Shard: "ops",
					Text:  fmt.Sprintf("concurrent live write #%d during backup", i),
				})
			}
			time.Sleep(5 * time.Millisecond)
		}
	}()

	sink, err := backup.NewLocalDirSink(backupDir)
	if err != nil {
		t.Fatal(err)
	}
	mgr := backup.NewManager(backup.Config{
		DB:      db1,
		Port:    port1,
		DataDir: liveDir,
		Sink:    sink,
		Keep:    3,
	})

	bakRes, err := mgr.BackupNow(ctx)
	stopMutators.Store(true)
	<-writerDone
	if err != nil {
		t.Fatalf("BackupNow under concurrent load failed: %v", err)
	}
	if bakRes.Manifest.Files["nektar.sqlite"].Size == 0 || bakRes.Manifest.Files["wallet/wallet.sqlite"].Size == 0 {
		t.Fatalf("expected nektar.sqlite AND wallet/wallet.sqlite in backup manifest, got %+v", bakRes.Manifest.Files)
	}

	// VerifyArchive MUST succeed with zero T0-vs-T1 SHA-256 mismatch (`[F-11.2]`)!
	archiveBytes, err := os.ReadFile(bakRes.Location)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := backup.VerifyArchive(ctx, port1.WalletInterface(), archiveBytes); err != nil {
		t.Fatalf("Regression [F-11.2]: VerifyArchive failed after concurrent hub_modules writes: %v", err)
	}
	// Save operator identity.json (simulating offline recovery seed) BEFORE closing & wiping live node!
	idJSON, err := os.ReadFile(filepath.Join(liveDir, "wallet", "identity.json"))
	if err != nil {
		t.Fatalf("read identity.json: %v", err)
	}

	// Tear down live node completely before clean-room restore!
	_ = mem1.Close()
	_ = port1.Close()
	_ = db1.Close()

	// 3. Open recovery wallet from saved identity.json, unwrap & restore into empty `cleanRoomDir`, then boot clean-room node!
	recWalletDir := filepath.Join(t.TempDir(), "wallet")
	_ = os.MkdirAll(recWalletDir, 0o700)
	_ = os.WriteFile(filepath.Join(recWalletDir, "identity.json"), idJSON, 0o600)
	recPort, err := chain.Open(ctx, chain.Config{Network: "memory", DataDir: filepath.Dir(recWalletDir), SharedMemoryChain: shared})
	if err != nil {
		t.Fatalf("open recovery wallet: %v", err)
	}
	if _, err := backup.RestoreArchive(ctx, recPort.WalletInterface(), archiveBytes, cleanRoomDir); err != nil {
		_ = recPort.Close()
		t.Fatalf("RestoreArchive to cleanRoomDir: %v", err)
	}
	_ = recPort.Close()
	// Copy identity.json into cleanRoomDir/wallet/identity.json so clean-room node boots with exact same identity!
	_ = os.MkdirAll(filepath.Join(cleanRoomDir, "wallet"), 0o700)
	_ = os.WriteFile(filepath.Join(cleanRoomDir, "wallet", "identity.json"), idJSON, 0o600)

	db2, port2, _, mem2 := openDiskNode(t, ctx, cleanRoomDir, shared)
	defer func() {
		_ = mem2.Close()
		_ = port2.Close()
		_ = db2.Close()
	}()

	// Verify CLKA-encrypted shard decrypts cleanly for Level-2 owner (while Level-0 external peer stays isolated!) & `nektarr1.*` receipt verifies green in clean room!
	if l0, _ := mem2.Recall(ctx, memory.RecallInput{
		Shard:                "private-vault",
		Principal:            policy.Principal{Type: "Agent", ID: "external-peer", Level: 0},
		AllowUnanchoredDraft: true,
	}); len(l0) != 0 {
		t.Fatalf("expected Level-0 principal to be blocked from Level-2 CLKA vault, got %+v", l0)
	}
	privRecalled, err := mem2.Recall(ctx, memory.RecallInput{
		Shard:                "private-vault",
		Principal:            policy.Principal{Type: "Agent", ID: "owner", Level: 2},
		AllowUnanchoredDraft: true,
	})
	if err != nil || len(privRecalled) == 0 || !strings.Contains(privRecalled[0].Text, "every 30 days") {
		t.Fatalf("clean-room CLKA Recall failed: recalled=%+v err=%v", privRecalled, err)
	}
	vr, err := mem2.VerifyReceipt(ctx, ga.ReceiptToken)
	if err != nil || !vr.OK || vr.Verdict != "green" {
		t.Fatalf("clean-room VerifyReceipt failed: vr=%+v err=%v", vr, err)
	}
}
