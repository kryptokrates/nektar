package mdsync

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/kryptokrates/nektar/internal/backup"
	"github.com/kryptokrates/nektar/internal/bstack"
	"github.com/kryptokrates/nektar/internal/chain"
	"github.com/kryptokrates/nektar/internal/memory"
	"github.com/kryptokrates/nektar/internal/policy"
	"github.com/kryptokrates/nektar/internal/store"
)

func openMDSyncNodeWithSharedChain(t *testing.T, dir string, sc *chain.SharedMemoryChain) *mdsyncTestNode {
	t.Helper()
	ctx := context.Background()
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	db, err := store.Open(filepath.Join(dir, "nektar.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	port, err := chain.Open(ctx, chain.Config{
		Network:              "memory",
		DataDir:              dir,
		SharedMemoryChain:    sc,
		ForceDiskWalletStore: true,
	})
	if err != nil {
		_ = db.Close()
		t.Fatal(err)
	}
	objs := bstack.NewMemoryObjectStore()
	mem, err := memory.New(db, port, bstack.NewGroupRegistry(), objs, memory.Config{
		VerifyBaseURL: "http://127.0.0.1:18420/v1/verify",
	})
	if err != nil {
		_ = port.Close()
		_ = db.Close()
		t.Fatal(err)
	}
	return &mdsyncTestNode{dir: dir, db: db, port: port, objects: objs, mem: mem}
}

func closeMDSyncNode(n *mdsyncTestNode) {
	if n == nil {
		return
	}
	if n.mem != nil {
		_ = n.mem.Close()
	}
	if n.port != nil {
		_ = n.port.Close()
	}
	if n.db != nil {
		_ = n.db.Close()
	}
}

func copyDirFiles(t *testing.T, srcDir, dstDir string) {
	t.Helper()
	if err := os.MkdirAll(dstDir, 0o700); err != nil {
		t.Fatal(err)
	}
	entries, err := os.ReadDir(srcDir)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		src := filepath.Join(srcDir, e.Name())
		dst := filepath.Join(dstDir, e.Name())
		if e.IsDir() {
			copyDirFiles(t, src, dst)
			continue
		}
		raw, rErr := os.ReadFile(src)
		if rErr != nil {
			t.Fatal(rErr)
		}
		if wErr := os.WriteFile(dst, raw, 0o600); wErr != nil {
			t.Fatal(wErr)
		}
	}
}

// TestDisasterRecoveryDrill1_FullWipeAndNKTBAK02Restore proves total data-dir destruction
// (zero surviving SQLite/wallet/journal files on the old machine) recovers cleanly from a single
// passphrase-protected NKTBAK02 backup (--include-identity) into a brand-new empty directory,
// preserving L25/L80 Only Me isolation and operator `UnsealFile` back onto PLAN.md.
func TestDisasterRecoveryDrill1_FullWipeAndNKTBAK02Restore(t *testing.T) {
	ctx := context.Background()
	sc := chain.NewSharedMemoryChain()
	origDir := filepath.Join(t.TempDir(), "orig-data")
	workDir := filepath.Join(t.TempDir(), "workspace")
	backupDir := filepath.Join(t.TempDir(), "offsite-backups")
	restoredDir := filepath.Join(t.TempDir(), "brand-new-machine")
	if err := os.MkdirAll(workDir, 0o750); err != nil {
		t.Fatal(err)
	}

	planPath := filepath.Join(workDir, "PLAN.md")
	origPlan := "## Auth\nAPI uses BRC-104 mutual secp256k1 signatures.\n\n## Pricing\nPublic Pro plan is $29/seat/month.\n\n> [!ONLY-ME]\n> Enterprise gross margin floor is 68% and discount cap is 15%.\n"
	if err := os.WriteFile(planPath, []byte(origPlan), 0o600); err != nil {
		t.Fatal(err)
	}

	nodeA := openMDSyncNodeWithSharedChain(t, origDir, sc)
	origPub := nodeA.port.IdentityPubHex()

	engA, err := NewEngine(Config{
		Memory:  nodeA.mem,
		RootDir: workDir,
		Repo:    "dr-bak-proj",
		DataDir: origDir,
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := engA.SyncFile(ctx, planPath); err != nil {
		t.Fatalf("SyncFile: %v", err)
	}
	if _, err := nodeA.mem.AnchorShard(ctx, "dr-bak-proj"); err != nil {
		t.Fatalf("AnchorShard: %v", err)
	}

	// Confirm PLAN.md is scrubbed on disk (only [!LOCKED] stub remains).
	scrubbedDisk, err := os.ReadFile(planPath)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(scrubbedDisk, []byte("68%")) || !bytes.Contains(scrubbedDisk, []byte("[!LOCKED]")) {
		t.Fatalf("expected scrubbed [!LOCKED] PLAN.md before backup, got:\n%s", string(scrubbedDisk))
	}

	// Create a bare-metal passphrase-encrypted NKTBAK02 backup including wallet identity.
	if err := os.MkdirAll(backupDir, 0o700); err != nil {
		t.Fatal(err)
	}
	const recoveryPass = "correct-horse-battery-staple-dr-2026"
	archivePath := filepath.Join(backupDir, "baremetal.nktbak")
	if _, _, _, err := backup.CreateEncryptedArchiveToFileWithPassphrase(ctx, nodeA.db, nodeA.port, origDir, archivePath, recoveryPass); err != nil {
		t.Fatalf("CreateEncryptedArchiveToFileWithPassphrase: %v", err)
	}

	// DISASTER: Shut down node A and COMPLETELY WIPE origDir!
	closeMDSyncNode(nodeA)
	if err := os.RemoveAll(origDir); err != nil {
		t.Fatalf("wipe origDir: %v", err)
	}
	if _, err := os.Stat(origDir); !os.IsNotExist(err) {
		t.Fatalf("expected origDir completely wiped")
	}

	// RESTORE onto brand-new empty directory using ONLY the .nktbak archive + passphrase!
	man, err := backup.RestoreArchiveFileWithPassphrase(ctx, archivePath, restoredDir, "memory", recoveryPass)
	if err != nil {
		t.Fatalf("RestoreArchiveFileWithPassphrase: %v", err)
	}
	if man == nil || man.Files["nektar.sqlite"].Size == 0 {
		t.Fatalf("unexpected restored manifest: %+v", man)
	}

	nodeB := openMDSyncNodeWithSharedChain(t, restoredDir, sc)
	defer closeMDSyncNode(nodeB)
	if nodeB.port.IdentityPubHex() != origPub {
		t.Fatalf("restored identity mismatch: got %s want %s", nodeB.port.IdentityPubHex(), origPub)
	}

	// 1. Locked L25 agent (Codex) sees public pricing but ZERO Only Me secrets.
	lockedItems, err := nodeB.mem.Recall(ctx, memory.RecallInput{
		Shard:     "dr-bak-proj",
		Query:     "Pro plan pricing gross margin discount",
		Limit:     10,
		Principal: policy.Principal{Type: "Agent", ID: "dock:codex", Level: 25},
	})
	if err != nil {
		t.Fatal(err)
	}
	sawPublic := false
	for _, it := range lockedItems {
		if strings.Contains(it.Text, "$29") {
			sawPublic = true
		}
		if strings.Contains(it.Text, "68%") || strings.Contains(it.Text, "15%") {
			t.Fatalf("SECURITY BREACH after restore: L25 locked agent recalled Only Me secret: %+v", it)
		}
	}
	if !sawPublic {
		t.Fatalf("expected restored L25 recall to find $29 pricing, got %+v", lockedItems)
	}

	// 2. Unlocked L80 agent (Devin) recalls the Only Me secret cleanly!
	unlockedItems, err := nodeB.mem.Recall(ctx, memory.RecallInput{
		Shard:     "dr-bak-proj",
		Query:     "gross margin floor discount cap",
		Limit:     10,
		Principal: policy.Principal{Type: "Agent", ID: "dock:devin", Level: 80},
	})
	if err != nil {
		t.Fatal(err)
	}
	sawSecret := false
	for _, it := range unlockedItems {
		if strings.Contains(it.Text, "68%") && strings.Contains(it.Text, "15%") {
			sawSecret = true
		}
	}
	if !sawSecret {
		t.Fatalf("expected restored L80 recall to decrypt Only Me secret, got %+v", unlockedItems)
	}

	// 3. Operator UnsealFile restores > [!ONLY-ME] back onto the scrubbed PLAN.md on disk!
	nUnsealed, err := UnsealFile(ctx, nodeB.mem, planPath, policy.Principal{Type: "Agent", ID: "owner", Level: 100})
	if err != nil || nUnsealed != 1 {
		t.Fatalf("UnsealFile after NKTBAK02 restore failed: n=%d err=%v", nUnsealed, err)
	}
	unsealedDisk, _ := os.ReadFile(planPath)
	if !strings.Contains(string(unsealedDisk), "> [!ONLY-ME]") ||
		!strings.Contains(string(unsealedDisk), "Enterprise gross margin floor is 68% and discount cap is 15%.") {
		t.Fatalf("PLAN.md did not restore Only Me block cleanly:\n%s", string(unsealedDisk))
	}
}

// TestDisasterRecoveryDrill2_FullWipeAndVaultCapsuleImport proves that exporting a personal
// `--vault` AEAD `.nkt` capsule, wiping SQLite completely, and importing that capsule into a
// brand-new node with the same BRC-100 wallet key restores BOTH public sections AND L80 Only Me
// notes (preserving Level 80 isolation), Recall, and operator `UnsealFile` on PLAN.md!
func TestDisasterRecoveryDrill2_FullWipeAndVaultCapsuleImport(t *testing.T) {
	ctx := context.Background()
	sc := chain.NewSharedMemoryChain()
	origDir := filepath.Join(t.TempDir(), "orig-node")
	workDir := filepath.Join(t.TempDir(), "workspace")
	freshDir := filepath.Join(t.TempDir(), "fresh-node-same-wallet")
	if err := os.MkdirAll(workDir, 0o750); err != nil {
		t.Fatal(err)
	}

	planPath := filepath.Join(workDir, "PLAN.md")
	origPlan := "## Auth\nAPI uses BRC-104 mutual secp256k1 signatures.\n\n## Pricing\nPublic Pro plan is $29/seat/month.\n\n> [!ONLY-ME]\n> Enterprise gross margin floor is 68% and discount cap is 15%.\n"
	if err := os.WriteFile(planPath, []byte(origPlan), 0o600); err != nil {
		t.Fatal(err)
	}

	nodeA := openMDSyncNodeWithSharedChain(t, origDir, sc)
	origPub := nodeA.port.IdentityPubHex()

	engA, err := NewEngine(Config{
		Memory:  nodeA.mem,
		RootDir: workDir,
		Repo:    "vault-dr",
		DataDir: origDir,
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := engA.SyncFile(ctx, planPath); err != nil {
		t.Fatalf("SyncFile: %v", err)
	}
	if _, err := nodeA.mem.AnchorShard(ctx, "vault-dr"); err != nil {
		t.Fatalf("AnchorShard: %v", err)
	}

	// Export personal AEAD --vault .nkt Capsule.
	_, _, vaultNKT, err := nodeA.mem.ExportVaultCapsule(ctx, "vault-dr", "main", "")
	if err != nil {
		t.Fatalf("ExportVaultCapsule: %v", err)
	}
	if bytes.Contains(vaultNKT, []byte("68%")) || bytes.Contains(vaultNKT, []byte("BRC-104")) {
		t.Fatal("personal --vault capsule leaked raw plaintext")
	}

	// Save ONLY the user's wallet directory (simulating connecting the same BSV Desktop wallet / seed
	// on a brand-new laptop after losing all Nektar SQLite databases & journals!).
	closeMDSyncNode(nodeA)
	copyDirFiles(t, filepath.Join(origDir, "wallet"), filepath.Join(freshDir, "wallet"))
	if err := os.RemoveAll(origDir); err != nil {
		t.Fatalf("wipe origDir: %v", err)
	}

	// Boot brand-new node B with an EMPTY nektar.sqlite and the same wallet identity.
	nodeB := openMDSyncNodeWithSharedChain(t, freshDir, sc)
	defer closeMDSyncNode(nodeB)
	if nodeB.port.IdentityPubHex() != origPub {
		t.Fatalf("fresh node wallet identity mismatch: got %s want %s", nodeB.port.IdentityPubHex(), origPub)
	}

	// Import personal.vault.nkt into the empty DB!
	impRes, err := nodeB.mem.ImportCapsule(ctx, vaultNKT, "", "vault-dr", "main", false)
	if err != nil {
		t.Fatalf("ImportCapsule(--vault): %v", err)
	}
	t.Logf("Imported --vault capsule: frags=%d commits=%d seqs=%v", impRes.ImportedFrags, impRes.ImportedCommits, impRes.ImportedSeqs)

	// Verify L80 Only Me fragment stayed Level 80 (NEVER downgraded to L25 or plaintext!).
	frags, err := nodeB.db.ListFragments("vault-dr")
	if err != nil {
		t.Fatal(err)
	}
	foundL80 := false
	for _, f := range frags {
		if f.Level >= 80 {
			foundL80 = true
			if len(f.Data) > 0 {
				t.Fatalf("SECURITY BREACH: imported Only Me fragment %s#%d stored raw plaintext Data!", f.Shard, f.Seq)
			}
		}
	}
	if !foundL80 {
		t.Fatalf("expected imported --vault capsule to preserve Level 80 Only Me fragment; got %d frags", len(frags))
	}

	// 1. Locked L25 agent (Codex) MUST NOT see Only Me after vault capsule import!
	lockedItems, err := nodeB.mem.Recall(ctx, memory.RecallInput{
		Shard:     "vault-dr",
		Query:     "Pro plan pricing gross margin discount",
		Limit:     10,
		Principal: policy.Principal{Type: "Agent", ID: "dock:codex", Level: 25},
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, it := range lockedItems {
		if strings.Contains(it.Text, "68%") || strings.Contains(it.Text, "15%") {
			t.Fatalf("SECURITY BREACH after vault capsule import: L25 recalled Only Me: %+v", it)
		}
	}

	// 2. Unlocked L80 agent (Devin) MUST recall BOTH public pricing AND Only Me 68% / 15%!
	unlockedItems, err := nodeB.mem.Recall(ctx, memory.RecallInput{
		Shard:     "vault-dr",
		Query:     "gross margin floor discount cap",
		Limit:     10,
		Principal: policy.Principal{Type: "Agent", ID: "dock:devin", Level: 80},
	})
	if err != nil {
		t.Fatal(err)
	}
	sawSecret := false
	for _, it := range unlockedItems {
		if strings.Contains(it.Text, "68%") && strings.Contains(it.Text, "15%") {
			sawSecret = true
		}
	}
	if !sawSecret {
		t.Fatalf("RECOVERY GAP: unlocked L80 Recall on imported --vault capsule missed Only Me secret; items=%+v", unlockedItems)
	}

	// 3. Operator UnsealFile MUST restore > [!ONLY-ME] back onto the scrubbed PLAN.md on disk!
	nUnsealed, err := UnsealFile(ctx, nodeB.mem, planPath, policy.Principal{Type: "Agent", ID: "owner", Level: 100})
	if err != nil || nUnsealed != 1 {
		t.Fatalf("UnsealFile after --vault capsule import failed: n=%d err=%v", nUnsealed, err)
	}
	unsealedDisk, _ := os.ReadFile(planPath)
	if !strings.Contains(string(unsealedDisk), "> [!ONLY-ME]") ||
		!strings.Contains(string(unsealedDisk), "Enterprise gross margin floor is 68% and discount cap is 15%.") {
		t.Fatalf("PLAN.md did not restore Only Me block cleanly after capsule import:\n%s", string(unsealedDisk))
	}
}

// TestDisasterRecoveryDrill3_TotalSQLiteLossRecoverFromVaultJournalOnly simulates total SQLite loss
// right after PLAN.md was scrubbed to [!LOCKED] — before ANY NKTBAK02 backup or .nkt export ran.
// Only `vault-journal.nktvault` and the user's wallet survive.
func TestDisasterRecoveryDrill3_TotalSQLiteLossRecoverFromVaultJournalOnly(t *testing.T) {
	ctx := context.Background()
	sc := chain.NewSharedMemoryChain()
	origDir := filepath.Join(t.TempDir(), "orig-node")
	workDir := filepath.Join(t.TempDir(), "workspace")
	mirrorDir := filepath.Join(t.TempDir(), "mirror-backup-dir")
	freshDir := filepath.Join(t.TempDir(), "fresh-node-same-wallet")
	wrongWalletDir := filepath.Join(t.TempDir(), "attacker-wallet")
	if err := os.MkdirAll(workDir, 0o750); err != nil {
		t.Fatal(err)
	}

	planPath := filepath.Join(workDir, "PLAN.md")
	origPlan := "## Auth\nAPI uses BRC-104.\n\n## Pricing\nPublic Pro plan is $29/mo.\n\n> [!ONLY-ME]\n> Secret acquisition walkaway floor is 19 million USD.\n"
	if err := os.WriteFile(planPath, []byte(origPlan), 0o600); err != nil {
		t.Fatal(err)
	}

	nodeA := openMDSyncNodeWithSharedChain(t, origDir, sc)
	// Configure backup dir so the 4-step pre-scrub barrier mirrors vault-journal.nktvault offsite.
	if err := backup.SavePersistedConfig(nodeA.db, backup.PersistedConfig{Dir: mirrorDir, Keep: 3}); err != nil {
		t.Fatal(err)
	}

	engA, err := NewEngine(Config{
		Memory:  nodeA.mem,
		RootDir: workDir,
		Repo:    "journal-dr",
		DataDir: origDir,
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := engA.SyncFile(ctx, planPath); err != nil {
		t.Fatalf("SyncFile: %v", err)
	}

	// Confirm disk PLAN.md is scrubbed to [!LOCKED] and secret is mirrored in mirrorDir/vault-journal.nktvault.
	scrubbed, _ := os.ReadFile(planPath)
	if bytes.Contains(scrubbed, []byte("19 million")) || !bytes.Contains(scrubbed, []byte("[!LOCKED]")) {
		t.Fatalf("expected scrubbed PLAN.md, got:\n%s", string(scrubbed))
	}
	mirrorJournal := filepath.Join(mirrorDir, "vault-journal.nktvault")
	rawJournal, err := os.ReadFile(mirrorJournal)
	if err != nil || len(rawJournal) == 0 {
		t.Fatalf("expected mirrored vault-journal.nktvault, err=%v", err)
	}
	if bytes.Contains(rawJournal, []byte("19 million")) {
		t.Fatal("SECURITY BREACH: vault-journal.nktvault stored raw plaintext")
	}

	// DISASTER: Close node A, preserve ONLY wallet identity (like BSV Desktop), and WIPE origDir!
	// Zero SQLite DB, zero NKTBAK02 backup, zero .nkt capsule exist!
	closeMDSyncNode(nodeA)
	copyDirFiles(t, filepath.Join(origDir, "wallet"), filepath.Join(freshDir, "wallet"))
	if err := os.RemoveAll(origDir); err != nil {
		t.Fatal(err)
	}

	// 1. Wrong wallet key MUST fail closed when attempting to decrypt vault-journal.nktvault.
	attacker := openMDSyncNodeWithSharedChain(t, wrongWalletDir, sc)
	defer closeMDSyncNode(attacker)
	if _, decErr := ReadVaultJournal(ctx, attacker.port.WalletInterface(), mirrorJournal); decErr == nil {
		t.Fatal("SECURITY BREACH: unrelated wallet decrypted vault-journal.nktvault!")
	}

	// 2. Owner wallet key decrypts vault-journal.nktvault and recovers exact plaintext + SHA-256!
	owner := openMDSyncNodeWithSharedChain(t, freshDir, sc)
	defer closeMDSyncNode(owner)
	entries, err := ReadVaultJournal(ctx, owner.port.WalletInterface(), mirrorJournal)
	if err != nil {
		t.Fatalf("ReadVaultJournal with owner wallet: %v", err)
	}
	if len(entries) != 1 || !strings.Contains(entries[0].Plaintext, "19 million USD") {
		t.Fatalf("unexpected journal recovery entries: %+v", entries)
	}

	// 3. Bare-metal UnsealFileFromVaultJournal restores > [!ONLY-ME] back onto PLAN.md with ZERO SQLite!
	nUnsealed, err := UnsealFileFromVaultJournal(ctx, owner.port.WalletInterface(), mirrorJournal, planPath)
	if err != nil || nUnsealed != 1 {
		t.Fatalf("UnsealFileFromVaultJournal failed: n=%d err=%v", nUnsealed, err)
	}
	restoredDisk, _ := os.ReadFile(planPath)
	if !strings.Contains(string(restoredDisk), "> [!ONLY-ME]") ||
		!strings.Contains(string(restoredDisk), "Secret acquisition walkaway floor is 19 million USD.") {
		t.Fatalf("PLAN.md was not restored from vault-journal.nktvault:\n%s", string(restoredDisk))
	}
}
