package mdsync

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/kryptokrates/nektar/internal/backup"
	"github.com/kryptokrates/nektar/internal/bstack"
	"github.com/kryptokrates/nektar/internal/chain"
	"github.com/kryptokrates/nektar/internal/memory"
	"github.com/kryptokrates/nektar/internal/memrepo"
	"github.com/kryptokrates/nektar/internal/policy"
	"github.com/kryptokrates/nektar/internal/reasoning"
	"github.com/kryptokrates/nektar/internal/store"
)

type mdsyncTestNode struct {
	dir     string
	db      *store.DB
	port    *chain.Port
	objects bstack.ObjectStore
	mem     *memory.Service
}

func openMDSyncTestNode(t *testing.T, dir string) *mdsyncTestNode {
	t.Helper()
	ctx := context.Background()
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	db, err := store.Open(filepath.Join(dir, "nektar.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	port, err := chain.Open(ctx, chain.Config{Network: "memory", DataDir: dir})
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
	n := &mdsyncTestNode{dir: dir, db: db, port: port, objects: objs, mem: mem}
	t.Cleanup(func() {
		_ = mem.Close()
		_ = port.Close()
		_ = db.Close()
	})
	return n
}

func TestSectionGranularityVaultSiphonCapsulesProofsAndCrashRecovery(t *testing.T) {
	ctx := context.Background()
	nodeDir := filepath.Join(t.TempDir(), "nodeA")
	workDir := filepath.Join(t.TempDir(), "workspace")
	backupDir := filepath.Join(t.TempDir(), "backups")
	if err := os.MkdirAll(workDir, 0o750); err != nil {
		t.Fatal(err)
	}

	node := openMDSyncTestNode(t, nodeDir)

	// Build a 10-section PLAN.md with an [!ONLY-ME] 2-sentence private constraint in section 3.
	var sb strings.Builder
	for i := 1; i <= 10; i++ {
		fmt.Fprintf(&sb, "## Section %d\nArchitecture module %d uses deterministic Go interfaces.\n\n", i, i)
		if i == 3 {
			sb.WriteString("> [!ONLY-ME]\n")
			sb.WriteString("> Enterprise gross margin floor is 68%.\n")
			sb.WriteString("> Secret buyout walkaway price is 19 million USD.\n\n")
		}
	}
	origPlanText := sb.String()
	planPath := filepath.Join(workDir, "PLAN.md")
	if err := os.WriteFile(planPath, []byte(origPlanText), 0o600); err != nil {
		t.Fatal(err)
	}

	// 1. Fault-injection test: if the pre-scrub journal barrier fails, PLAN.md MUST NOT be scrubbed on disk!
	failEng, err := NewEngine(Config{
		Memory:  node.mem,
		RootDir: workDir,
		Repo:    "backend-v2",
		DataDir: nodeDir,
		JournalHook: func(context.Context, VaultJournalEntry) error {
			return errors.New("simulated disk full on vault journal")
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, sErr := failEng.SyncFile(ctx, planPath); sErr == nil {
		t.Fatal("expected SyncFile to fail closed when pre-scrub journal barrier errors")
	}
	diskAfterFail, _ := os.ReadFile(planPath)
	if !strings.Contains(string(diskAfterFail), "68%") || !strings.Contains(string(diskAfterFail), "19 million USD") {
		t.Fatalf("DATA LOSS BUG: PLAN.md was scrubbed even though pre-scrub journal failed:\n%s", string(diskAfterFail))
	}

	// 2. Healthy sync: commits sections + siphons [!ONLY-ME] behind durable journal + scrubs disk to [!LOCKED].
	eng, err := NewEngine(Config{
		Memory:  node.mem,
		RootDir: workDir,
		Repo:    "backend-v2",
		DataDir: nodeDir,
	})
	if err != nil {
		t.Fatal(err)
	}
	rep1, err := eng.SyncFile(ctx, planPath)
	if err != nil {
		t.Fatalf("SyncFile(1): %v", err)
	}
	if rep1.SiphonedOnlyMe != 1 {
		t.Fatalf("expected 1 siphoned Only Me block, got %+v", rep1)
	}

	diskScrubbed, err := os.ReadFile(planPath)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(diskScrubbed), "68%") || strings.Contains(string(diskScrubbed), "19 million") {
		t.Fatalf("SECURITY BREACH: secret bytes remained on disk after siphon:\n%s", string(diskScrubbed))
	}
	if !strings.Contains(string(diskScrubbed), "> [!LOCKED]") {
		t.Fatalf("expected [!LOCKED] stub on disk, got:\n%s", string(diskScrubbed))
	}

	// Verify encrypted vault-journal.nktvault round-trips cleanly via BRC-42 wallet key.
	jEntries, err := ReadVaultJournal(ctx, node.port.WalletInterface(), filepath.Join(nodeDir, "vault-journal.nktvault"))
	if err != nil || len(jEntries) == 0 {
		t.Fatalf("ReadVaultJournal failed: entries=%d err=%v", len(jEntries), err)
	}
	if !strings.Contains(jEntries[len(jEntries)-1].Plaintext, "68%") {
		t.Fatalf("unexpected journal entry plaintext: %+v", jEntries[len(jEntries)-1])
	}

	// 3. Edit ONLY Section 7 -> 9 unchanged sections MUST create 0 fragments, only 1 changed fragment!
	editedDisk := strings.Replace(string(diskScrubbed), "Architecture module 7 uses deterministic Go interfaces.", "Architecture module 7 upgraded to zero-copy ring buffers.", 1)
	if err := os.WriteFile(planPath, []byte(editedDisk), 0o600); err != nil {
		t.Fatal(err)
	}
	rep2, err := eng.SyncFile(ctx, planPath)
	if err != nil {
		t.Fatalf("SyncFile(2): %v", err)
	}
	if rep2.UpdatedSections != 1 || rep2.SkippedSections != 9 || rep2.SiphonedOnlyMe != 0 {
		t.Fatalf("expected 1 updated section and 9 skipped unchanged sections, got %+v", rep2)
	}

	// 4. Verify L25 agent vs L80 agent recall isolation.
	lockedItems, err := node.mem.Recall(ctx, memory.RecallInput{
		Shard:                "backend-v2",
		Query:                "margin floor module 7",
		Limit:                10,
		AllowUnanchoredDraft: true,
		Principal:            policy.Principal{Type: "Agent", ID: "dock:cursor", Level: 25},
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, it := range lockedItems {
		if strings.Contains(it.Text, "68%") || strings.Contains(it.Text, "19 million") {
			t.Fatalf("L25 locked agent recalled L80 Only Me vault note: %+v", it)
		}
	}

	unlockedItems, err := node.mem.Recall(ctx, memory.RecallInput{
		Shard:                "backend-v2",
		Query:                "gross margin floor",
		Limit:                10,
		AllowUnanchoredDraft: true,
		Principal:            policy.Principal{Type: "Agent", ID: "dock:claude", Level: 80},
	})
	if err != nil {
		t.Fatal(err)
	}
	foundVault := false
	var vaultSeq int64
	for _, it := range unlockedItems {
		if strings.Contains(it.Text, "68%") {
			foundVault = true
			vaultSeq = it.Seq
		}
	}
	if !foundVault {
		t.Fatalf("expected L80 unlocked agent to recall Only Me vault note, got %+v", unlockedItems)
	}

	// 5. Anchor the mixed L25 + L80 Memory in ONE single BSV NektarAnchor batch!
	anc, err := node.mem.AnchorShard(ctx, "backend-v2")
	if err != nil || anc == nil {
		t.Fatalf("AnchorShard: anc=%v err=%v", anc, err)
	}

	// 6. Capsule Split Test:
	// 6a. Default shareable .nkt Capsule MUST leak 0 bytes of Only Me while passing offline VerifyCapsule!
	_, _, shareNKT, err := node.mem.ExportCapsule(ctx, "backend-v2", "main", "")
	if err != nil {
		t.Fatalf("ExportCapsule(shareable): %v", err)
	}
	// Check multi-byte secret phrases on raw zstd/CBOR bytes (a 3-byte string like "68%" can occur by chance in compressed/signature bytes),
	// and check short secret tokens ("68%", "19 million") strictly against the decompressed/decoded capsule below.
	if bytes.Contains(shareNKT, []byte("gross margin floor is 68%")) || bytes.Contains(shareNKT, []byte("19 million USD")) {
		t.Fatal("SECURITY BREACH: shareable .nkt capsule leaked Only Me plaintext")
	}
	decShare, shareVer, err := memrepo.VerifyCapsuleStream(ctx, bytes.NewReader(shareNKT), memrepo.CapsuleVerifyOpts{
		Objects:    bstack.NewMemoryObjectStore(),
		MemoryMode: true,
	})
	if err != nil || shareVer == nil || !shareVer.OK || shareVer.BlobsRedacted < 1 || decShare == nil {
		t.Fatalf("shareable capsule offline SPV verify failed: ver=%+v err=%v", shareVer, err)
	}
	decShareJSON, _ := json.Marshal(decShare)
	if bytes.Contains(decShareJSON, []byte("68%")) || bytes.Contains(decShareJSON, []byte("19 million")) {
		t.Fatal("SECURITY BREACH: decoded shareable .nkt capsule leaked Only Me plaintext")
	}
	for _, b := range decShare.Blobs {
		if bytes.Contains(b.Inline, []byte("68%")) || bytes.Contains(b.Inline, []byte("19 million")) {
			t.Fatal("SECURITY BREACH: decoded shareable .nkt blob leaked Only Me plaintext")
		}
	}
	for _, f := range decShare.Fragments {
		if bytes.Contains(f.Data, []byte("68%")) || bytes.Contains(f.Data, []byte("19 million")) {
			t.Fatal("SECURITY BREACH: decoded shareable .nkt fragment leaked Only Me plaintext")
		}
	}

	// 6b. Personal --vault .vault.nkt Capsule uses mandatory CapsuleModeAEAD (0x01) and restores L80 on import!
	_, _, vaultNKT, err := node.mem.ExportVaultCapsule(ctx, "backend-v2", "main", "")
	if err != nil {
		t.Fatalf("ExportVaultCapsule: %v", err)
	}
	if len(vaultNKT) < 10 || vaultNKT[len(memrepo.CapsuleMagicHeader)] != memrepo.CapsuleModeAEAD {
		t.Fatalf("expected CapsuleModeAEAD (0x01) header byte on --vault capsule")
	}
	if bytes.Contains(vaultNKT, []byte("gross margin floor is 68%")) || bytes.Contains(vaultNKT, []byte("19 million USD")) {
		t.Fatal("outer AEAD --vault capsule exposed raw plaintext bytes")
	}
	// Verify unauthorized reader without UnwrapDEK fails closed!
	if _, _, uErr := memrepo.VerifyCapsuleStream(ctx, bytes.NewReader(vaultNKT), memrepo.CapsuleVerifyOpts{MemoryMode: true}); uErr == nil {
		t.Fatal("expected CapsuleModeAEAD vault capsule to fail closed without owner BRC-42 UnwrapDEK")
	}
	// Verify owner BRC-42 SelfUnwrapCapsuleDEK decodes and verifies OK!
	_, vaultVer, err := memrepo.VerifyCapsuleStream(ctx, bytes.NewReader(vaultNKT), memrepo.CapsuleVerifyOpts{
		MemoryMode: true,
		UnwrapDEK:  node.mem.SelfUnwrapCapsuleDEK(ctx),
	})
	if err != nil || vaultVer == nil || !vaultVer.OK || !vaultVer.EncryptedEnvelope {
		t.Fatalf("owner --vault capsule verify failed: ver=%+v err=%v", vaultVer, err)
	}

	// 7. .receipt.json AuditBundle Only Me Privacy Proof Test:
	// Ground an answer citing ONLY sentence 1 ("68%") of the 2-sentence Only Me note -> uncited sentence 2 ("19 million USD") MUST NOT appear in .receipt.json!
	gaRes, err := node.mem.GroundedAnswer(ctx, memory.GroundedAnswerInput{
		Claims: []reasoning.Claim{
			{
				Text:   "Enterprise gross margin floor is 68%.",
				Cites:  []reasoning.FragmentRef{{Shard: "backend-v2", Seq: vaultSeq}},
				Quotes: []reasoning.QuoteCite{{Shard: "backend-v2", Seq: vaultSeq, Quote: "Enterprise gross margin floor is 68%."}},
			},
		},
		Principal: policy.Principal{Type: "Agent", ID: "owner", Level: 100},
	})
	if err != nil || gaRes.ReceiptToken == "" {
		t.Fatalf("GroundedAnswer over Only Me citation failed: res=%+v err=%v", gaRes, err)
	}
	bundle, err := node.mem.ExportAuditBundleWithOpts(ctx, gaRes.ReceiptToken, memory.ExportAuditOptions{
		AutoAnchorLaw: true,
	})
	if err != nil {
		t.Fatalf("ExportAuditBundleWithOpts: %v", err)
	}
	evVault := bundle.Citations[fmt.Sprintf("backend-v2#%d", vaultSeq)]
	if !evVault.RedactedPlaintext || len(evVault.Data) != 0 || evVault.CiphertextSHA256 == "" {
		t.Fatalf("expected Only Me citation in .receipt.json to have RedactedPlaintext=true Data=nil CiphertextSHA256!=empty, got %+v", evVault)
	}
	bundleJSON, _ := json.Marshal(bundle)
	if bytes.Contains(bundleJSON, []byte("19 million")) {
		t.Fatalf("PRIVACY LEAK: uncited sentence from Only Me vault note leaked into .receipt.json:\n%s", string(bundleJSON))
	}
	auditVer, err := memory.VerifyAuditBundle(ctx, bundle, memory.AuditVerifyOptions{
		OfflineStructural: true,
	})
	if err != nil || auditVer == nil || !auditVer.OK {
		t.Fatalf("VerifyAuditBundle on RedactedPlaintext Only Me citation failed: ver=%+v err=%v", auditVer, err)
	}

	// 8. Event-Triggered NKTBAK02 Backup, Disaster Restore, and Operator-Only UnsealFile Test:
	bakMgr := backup.NewManager(backup.Config{
		DB:      node.db,
		Port:    node.port,
		DataDir: nodeDir,
	})
	if _, err := bakMgr.ConfigureLocalDir(ctx, backupDir, time.Hour, 5); err != nil {
		t.Fatalf("ConfigureLocalDir: %v", err)
	}
	defer bakMgr.Stop()
	bakMgr.NotifyUrgentCommit(ctx, 20*time.Millisecond)
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if bakMgr.Status().TotalBackups > 0 {
			break
		}
		time.Sleep(25 * time.Millisecond)
	}
	if bakMgr.Status().TotalBackups == 0 {
		t.Fatalf("expected NotifyUrgentCommit to complete an automated NKTBAK02 backup, status=%+v", bakMgr.Status())
	}

	// Non-operator agent principal (Level 25) MUST be refused by UnsealFile!
	if _, uErr := UnsealFile(ctx, node.mem, planPath, policy.Principal{Type: "Agent", ID: "dock:cursor", Level: 25}); !errors.Is(uErr, ErrOperatorRequiredForUnseal) {
		t.Fatalf("expected ErrOperatorRequiredForUnseal for L25 agent, got %v", uErr)
	}
	// Operator principal (Level 100) cleanly re-hydrates `[!LOCKED]` back to `> [!ONLY-ME]` on disk!
	unsealedCount, err := UnsealFile(ctx, node.mem, planPath, policy.Principal{Type: "Agent", ID: "owner", Level: 100})
	if err != nil || unsealedCount != 1 {
		t.Fatalf("UnsealFile failed: count=%d err=%v", unsealedCount, err)
	}
	restoredBytes, _ := os.ReadFile(planPath)
	if !strings.Contains(string(restoredBytes), "> [!ONLY-ME]") ||
		!strings.Contains(string(restoredBytes), "Enterprise gross margin floor is 68%.") ||
		!strings.Contains(string(restoredBytes), "Secret buyout walkaway price is 19 million USD.") {
		t.Fatalf("UnsealFile did not restore full Only Me block:\n%s", string(restoredBytes))
	}
}

func TestEightConcurrentAgentsAndThreeWaySectionMerge(t *testing.T) {
	ctx := context.Background()
	node := openMDSyncTestNode(t, filepath.Join(t.TempDir(), "nodeConc"))
	workDir := filepath.Join(t.TempDir(), "concWork")
	if err := os.MkdirAll(workDir, 0o750); err != nil {
		t.Fatal(err)
	}

	planPath := filepath.Join(workDir, "PLAN.md")
	initialMD := "## Auth\nAuth uses BRC-104 mutual signatures.\n\n## Database\nDatabase uses SQLite WAL single writer.\n"
	if err := os.WriteFile(planPath, []byte(initialMD), 0o600); err != nil {
		t.Fatal(err)
	}

	eng, err := NewEngine(Config{
		Memory:  node.mem,
		RootDir: workDir,
		Repo:    "multi-agent",
		DataDir: node.dir,
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := eng.SyncFile(ctx, planPath); err != nil {
		t.Fatal(err)
	}

	// Simulate 8 concurrent AI agents hammering the group-commit coalescer on the same Memory shard simultaneously,
	// while Agent 1 updates PLAN.md#database via MCP Remember and Agent 2 updates ## Auth on disk!
	var wg sync.WaitGroup
	errs := make(chan error, 32)
	for g := 0; g < 8; g++ {
		agentIdx := g
		wg.Add(1)
		go func() {
			defer wg.Done()
			for step := 0; step < 4; step++ {
				_, rErr := node.mem.Remember(ctx, memory.RememberInput{
					Shard:  "multi-agent",
					Text:   fmt.Sprintf("Agent %d verified invariant %d holds under load.", agentIdx, step),
					Source: fmt.Sprintf("agent-%d", agentIdx),
					Level:  25,
				})
				if rErr != nil {
					errs <- rErr
					return
				}
			}
		}()
	}
	wg.Wait()
	close(errs)
	for e := range errs {
		t.Fatalf("concurrent group-commit Remember error: %v", e)
	}

	// Agent A updates `PLAN.md#database` via MCP `Remember` (superseding initial Database section),
	// while Agent B simultaneously edits `## Auth` on disk!
	st := eng.loadFileState("PLAN.md")
	dbPrevSeq := st.Sections["database"].Seq
	if _, err := node.mem.Remember(ctx, memory.RememberInput{
		Shard:      "multi-agent",
		Path:       "PLAN.md#database",
		MediaType:  "text/markdown",
		Text:       "## Database\nDatabase uses SQLite WAL single writer plus 4 concurrent readers.",
		Level:      25,
		Supersedes: dbPrevSeq,
	}); err != nil {
		t.Fatal(err)
	}

	diskEditByAgentB := "## Auth\nAuth uses BRC-104 mutual signatures and per-client HMAC dock tokens.\n\n## Database\nDatabase uses SQLite WAL single writer.\n"
	if err := os.WriteFile(planPath, []byte(diskEditByAgentB), 0o600); err != nil {
		t.Fatal(err)
	}

	mergeRep, err := eng.SyncFile(ctx, planPath)
	if err != nil {
		t.Fatalf("3-way merge SyncFile: %v", err)
	}
	if mergeRep.MergedRemoteEdits == 0 {
		t.Fatalf("expected MergedRemoteEdits >= 1, got %+v", mergeRep)
	}

	mergedOnDisk, _ := os.ReadFile(planPath)
	mergedStr := string(mergedOnDisk)
	if !strings.Contains(mergedStr, "per-client HMAC dock tokens") || !strings.Contains(mergedStr, "4 concurrent readers") {
		t.Fatalf("3-way section merge lost either disk edit or MCP edit:\n%s", mergedStr)
	}
	if err := node.mem.FlushAsyncWorkers(ctx); err != nil {
		t.Fatalf("FlushAsyncWorkers: %v", err)
	}
}
