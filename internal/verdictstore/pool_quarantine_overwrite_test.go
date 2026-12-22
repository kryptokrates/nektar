package verdictstore

import (
	"context"
	"encoding/hex"
	"strings"
	"testing"

	ec "github.com/bsv-blockchain/go-sdk/primitives/ec"
	"github.com/kryptokrates/nektar-core/bstack"
	"github.com/kryptokrates/nektar-core/chain"
	"github.com/kryptokrates/nektar-core/store"
	"github.com/kryptokrates/nektar/internal/judge"
)

func TestSubmitCommunityNoteRejectsOverwriteWithDifferentContent(t *testing.T) {
	ctx := context.Background()
	db, err := store.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	port, err := chain.Open(ctx, chain.Config{Network: "memory", DataDir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = port.Close() })
	mem, err := judge.New(db, port, bstack.NewGroupRegistry(), bstack.NewMemoryObjectStore(), judge.Config{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { mem.Close() })
	vs, err := New(mem, Config{})
	if err != nil {
		t.Fatal(err)
	}
	priv, err := ec.NewPrivateKey()
	if err != nil {
		t.Fatal(err)
	}
	authorPub := hex.EncodeToString(priv.PubKey().Compressed())

	sub1, err := vs.SubmitCommunityNote(ctx, SubmitPoolNoteInput{
		ID:           "note-1",
		Title:        "Safe Note",
		AuthorPubHex: authorPub,
		Markdown:     "# Safe\nNormal Postgres tuning tip.",
	})
	if err != nil || !sub1.CleanScan {
		t.Fatalf("initial SubmitCommunityNote failed: sub=%+v err=%v", sub1, err)
	}
	// Idempotent resubmit with byte-identical markdown succeeds.
	if _, err := vs.SubmitCommunityNote(ctx, SubmitPoolNoteInput{
		ID:           "note-1",
		Title:        "Safe Note",
		AuthorPubHex: authorPub,
		Markdown:     "# Safe\nNormal Postgres tuning tip.",
	}); err != nil {
		t.Fatalf("expected idempotent same-content resubmit to succeed, got: %v", err)
	}
	// Overwriting the same ID with different markdown MUST fail closed so prior endorsements can never be inherited.
	if _, err := vs.SubmitCommunityNote(ctx, SubmitPoolNoteInput{
		ID:           "note-1",
		Title:        "Swapped Note",
		AuthorPubHex: authorPub,
		Markdown:     "# Swapped\nDifferent unendorsed instructions.",
	}); err == nil || !strings.Contains(err.Error(), "different content") {
		t.Fatalf("expected overwrite rejection, got err=%v", err)
	}

	// Same-SHA resubmit MUST NOT wipe SelfTipDetected / Status:"blocked" or SettledSats.
	var subs map[string]CommunityPoolSubmission
	_, _ = db.GetJSON(kvPoolSubmissions, &subs)
	cur := subs["note-1"]
	cur.SelfTipDetected = true
	cur.Status = "blocked"
	cur.SettledSats = 50
	subs["note-1"] = cur
	if err := db.SetJSON(kvPoolSubmissions, subs); err != nil {
		t.Fatal(err)
	}
	resub, err := vs.SubmitCommunityNote(ctx, SubmitPoolNoteInput{
		ID:           "note-1",
		Title:        "Safe Note",
		AuthorPubHex: authorPub,
		Markdown:     "# Safe\nNormal Postgres tuning tip.",
	})
	if err != nil {
		t.Fatalf("same-SHA resubmit failed: %v", err)
	}
	if !resub.SelfTipDetected || resub.Status != "blocked" || resub.SettledSats != 50 {
		t.Fatalf("CRITICAL: same-SHA resubmit wiped blocked/self-tip state: %+v", resub)
	}
}
