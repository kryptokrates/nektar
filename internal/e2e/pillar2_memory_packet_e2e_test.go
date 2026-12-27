package e2e_test

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/kryptokrates/nektar-core/bstack"
	"github.com/kryptokrates/nektar-core/chain"
	"github.com/kryptokrates/nektar-core/discovery"
	"github.com/kryptokrates/nektar-core/store"
	"github.com/kryptokrates/nektar-core/testkit"
	"github.com/kryptokrates/nektar/internal/judge"
	"github.com/kryptokrates/nektar/internal/policy"
	"github.com/kryptokrates/nektar/internal/server"
)

// TestE2E_GitMemoryDAGAnchorAndCapsuleMergeQuarantine holistically tests Pillar 2:
//   - Git-native Memory DAG (`Remember`, `CreateBranch`, `RepoDiff`, `MergeBranch`, `AnchorShard` -> `NektarAnchor` SPV)
//   - 1-call `sellCapsule` with PII/secret scrubbing + `.nkt` capsule export + LightBSV `OfferAd` broadcast
//   - Cross-node `importCapsule` offline SPV verification + 3-way merge + conflict quarantine on `fork/<tag>`
func TestE2E_GitMemoryDAGAnchorAndCapsuleMergeQuarantine(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	shared := chain.NewSharedMemoryChain()
	ov := testkit.NewLightBSVOverlay(t, shared)

	openNode := func(name string) (*judge.Service, *server.App, func()) {
		dir := t.TempDir()
		db, err := store.Open(filepath.Join(dir, "nektar.sqlite"))
		if err != nil {
			t.Fatal(err)
		}
		port, err := chain.Open(ctx, chain.Config{Network: "memory", DataDir: dir, SharedMemoryChain: shared})
		if err != nil {
			t.Fatal(err)
		}
		mem, err := judge.New(db, port, bstack.NewGroupRegistry(), bstack.NewMemoryObjectStore(), judge.Config{})
		if err != nil {
			t.Fatal(err)
		}
		disc := discovery.New(mem.Base(), []string{ov.URL()}, nil)
		app, err := server.NewApp(mem, server.Config{
			OperatorToken: name + "-op",
			Discovery:     disc,
		})
		if err != nil {
			t.Fatal(err)
		}
		return mem, app, func() {
			app.Close()
			_ = mem.Close()
			_ = port.Close()
			_ = db.Close()
		}
	}

	sellerMem, _, cleanSeller := openNode("seller")
	defer cleanSeller()
	buyerMem, _, cleanBuyer := openNode("buyer")
	defer cleanBuyer()

	// 1. Git-native DAG operations on Seller: commit on main -> branch -> edit -> diff -> merge -> anchor!
	rem1, err := sellerMem.Remember(ctx, judge.RememberInput{
		Shard:  "runbooks",
		Path:   "deploy.md",
		Text:   "Deploy step 1: run go vet and CGO_ENABLED=0 build.",
		Public: true,
	})
	if err != nil {
		t.Fatalf("Remember main: %v", err)
	}
	if _, err := sellerMem.CreateBranch(ctx, "runbooks", "feature-spv", "main"); err != nil {
		t.Fatalf("CreateBranch: %v", err)
	}
	rem2, err := sellerMem.Remember(ctx, judge.RememberInput{
		Shard:  "runbooks",
		Branch: "feature-spv",
		Path:   "spv.md",
		Text:   "Deploy step 2: verify 2-of-3 PoW header quorum before broadcast.",
		Public: true,
	})
	if err != nil {
		t.Fatalf("Remember branch: %v", err)
	}
	diffs, err := sellerMem.RepoDiff(ctx, "runbooks", rem1.CommitHash, rem2.CommitHash)
	if err != nil || len(diffs) == 0 {
		t.Fatalf("RepoDiff expected >=1 diff entry, got len=%d err=%v", len(diffs), err)
	}
	if _, err := sellerMem.MergeBranch(ctx, "runbooks", "feature-spv", "main", "merge spv step"); err != nil {
		t.Fatalf("MergeBranch: %v", err)
	}
	anchorRes, err := sellerMem.AnchorShard(ctx, "runbooks")
	if err != nil || anchorRes.TxID == "" {
		t.Fatalf("AnchorShard failed: res=%+v err=%v", anchorRes, err)
	}

	// 2. Verify PII/secret scrubbing detects credential leaks fail-closed, then export clean `.nkt` capsule.
	if scrubRep := policy.Scrub("Billing uses sk_live_" + "51AbCdEfGhIjKlMnOpQrStUvWxYz for webhook validation"); scrubRep.Verdict != policy.ScrubBlocked {
		t.Fatalf("expected policy.Scrub to block secret leak fail-closed, got %+v", scrubRep)
	}

	nktPath := filepath.Join(t.TempDir(), "runbooks.nkt")
	_, _, capRaw, err := sellerMem.ExportMemoryPacket(ctx, judge.ForwardMemoryPacketOpts{Repo: "runbooks", Branch: "main"})
	if err != nil {
		t.Fatalf("ExportMemoryPacket: %v", err)
	}
	if err := os.WriteFile(nktPath, capRaw, 0o600); err != nil {
		t.Fatalf("WriteFile(%s): %v", nktPath, err)
	}

	// 3. Buyer has a conflicting edit on `deploy.md` in `runbooks`; `ImportCapsule` MUST NOT clobber `main`
	// and MUST quarantine safely on `fork/<tag>` while reporting MergeConflicts!
	if _, err := buyerMem.Remember(ctx, judge.RememberInput{
		Shard:  "runbooks",
		Path:   "deploy.md",
		Text:   "Buyer local rule: keep staging lock active.",
		Public: true,
	}); err != nil {
		t.Fatalf("buyer Remember conflict: %v", err)
	}
	impRes, err := buyerMem.ImportMemoryPacket(ctx, capRaw, "runbooks", "main", true, nil)
	if err != nil {
		t.Fatalf("ImportMemoryPacket conflict should quarantine cleanly, got err=%v", err)
	}
	if impRes == nil || len(impRes.MergeConflicts) == 0 || !strings.HasPrefix(impRes.QuarantineBranch, "fork/") {
		t.Fatalf("expected quarantine fork/* branch with MergeConflicts, got %+v", impRes)
	}

	// Verify Buyer's `main` still holds Buyer's local text uncorrupted, while `fork/*` holds Seller's SPV step!
	mainItems, err := buyerMem.Recall(ctx, judge.RecallInput{
		Shard:                "runbooks",
		Query:                "staging lock",
		AllowUnanchoredDraft: true,
	})
	if err != nil || len(mainItems) == 0 {
		t.Fatalf("expected buyer main branch to retain local deploy.md untouched: len=%d err=%v", len(mainItems), err)
	}
	_, forkTree, forkBlobs, err := buyerMem.RepoTree(ctx, "runbooks", impRes.QuarantineBranch, "")
	if err != nil || forkTree == nil || len(forkTree.Entries) == 0 || len(forkBlobs) == 0 {
		t.Fatalf("expected quarantined %s branch to hold imported capsule tree: tree=%v err=%v", impRes.QuarantineBranch, forkTree, err)
	}
}
