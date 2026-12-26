package judge

import (
	"context"
	"path/filepath"
	"strings"
	"testing"

	"github.com/kryptokrates/nektar-core/bstack"
	"github.com/kryptokrates/nektar-core/chain"
	"github.com/kryptokrates/nektar-core/hub"
	"github.com/kryptokrates/nektar-core/store"
	"github.com/kryptokrates/nektar/internal/judge/auditring"
)

func TestSyncPoisonFrameQuarantineAfter5StrikesAndQuietFlowCursorRewind(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	db, err := store.Open(filepath.Join(dir, "sync.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	port, err := chain.Open(ctx, chain.Config{Network: "memory", DataDir: dir})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = port.Close() })
	svc, err := New(db, port, bstack.NewGroupRegistry(), bstack.NewMemoryObjectStore(), Config{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = svc.Close() })

	w := NewSyncWorker(svc, nil, nil)
	grp, err := bstack.NewPersonalSyncGroup(port.IdentityPubHex(), "laptop-a", []string{"http://127.0.0.1:19999"}, bstack.SyncTransportRing)
	if err != nil {
		t.Fatal(err)
	}
	w.cfg = grp

	poison := hub.SyncRingFrame{
		Seq:           7,
		FrameHash:     "poison-hash-seq-7",
		WriterPub:     "02" + strings.Repeat("a", 64),
		CiphertextB64: "%%%not-valid-base64%%%",
	}
	localPub := strings.ToLower(port.IdentityPubHex())

	fkey := auditring.FrameKey("http://127.0.0.1:19999", poison.FrameHash, poison.Seq)
	// Strikes 1..4 hold the frame for retry without marking AppliedFrames.
	for i := 1; i < maxSyncPoisonFrameRetries; i++ {
		_, _, _, rErr := w.processPulledFrame(ctx, localPub, poison)
		if rErr == nil {
			t.Fatalf("expected retryable error on corrupt poison frame strike %d", i)
		}
		if got := w.poison.Bump(fkey); got != i {
			t.Fatalf("expected strike %d, got %d", i, got)
		}
	}
	if w.cfg.AppliedFrames[poison.FrameHash] > 0 {
		t.Fatal("poison frame must not be marked applied before strike 5")
	}

	// Strike 5 triggers quarantine!
	if got := w.poison.Bump(fkey); got != maxSyncPoisonFrameRetries {
		t.Fatalf("expected strike %d, got %d", maxSyncPoisonFrameRetries, got)
	}
	w.poison.Clear(fkey)
	w.markApplied(poison.FrameHash)
	w.recordConflict(SyncConflict{
		Shard:            "sync-ring",
		QuarantineBranch: "quarantine/poison-frame",
		Reason:           "quarantined poison sync frame seq=7 after 5 failed attempts",
	})
	if w.cfg.AppliedFrames[poison.FrameHash] == 0 || len(w.Status().Conflicts) != 1 {
		t.Fatalf("expected quarantined poison frame marked applied with 1 conflict, status=%+v", w.Status())
	}

	// Paper 015 §10 quiet-flow cursor rewind when Hub ring resets (HeadSeq < LastPulledSeq).
	hubURL := "http://127.0.0.1:19999"
	w.cfg.LastPulledSeq[hubURL] = 42
	w.rewindPullCursor(hubURL, 3)
	if w.cfg.LastPulledSeq[hubURL] != 0 || w.quietHeadSeq[hubURL] != 3 {
		t.Fatalf("expected LastPulledSeq rewound to 0 and quietHeadSeq=3, got seq=%d head=%d",
			w.cfg.LastPulledSeq[hubURL], w.quietHeadSeq[hubURL])
	}
}
