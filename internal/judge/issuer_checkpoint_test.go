package judge

import (
	"context"
	"path/filepath"
	"strings"
	"testing"

	"github.com/kryptokrates/nektar-core/bstack"
	"github.com/kryptokrates/nektar-core/chain"
	"github.com/kryptokrates/nektar-core/protocol"
	"github.com/kryptokrates/nektar-core/store"
)

func TestIssuerCheckpointEquivocation(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	db, err := store.Open(filepath.Join(dir, "cp.sqlite"))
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
	t.Cleanup(func() { svc.Close() })

	peerPub := "02" + strings.Repeat("ab", 32)
	if err := svc.RecordObservedIssuerTransition(&protocol.AdjudicationTransition{
		SignerPub:     peerPub,
		IssuerSeq:     1,
		IssuerLogRoot: strings.Repeat("1", 64),
	}); err != nil {
		t.Fatalf("RecordObservedIssuerTransition(seq=1): %v", err)
	}
	headSeq, roots := svc.GetIssuerCheckpoint(peerPub)
	if headSeq != 1 || roots[1] != strings.Repeat("1", 64) {
		t.Fatalf("unexpected checkpoint: headSeq=%d roots=%v", headSeq, roots)
	}

	// Conflicting IssuerLogRoot at seq=1 MUST fail closed with equivocation error!
	if err := svc.RecordObservedIssuerTransition(&protocol.AdjudicationTransition{
		SignerPub:     peerPub,
		IssuerSeq:     1,
		IssuerLogRoot: strings.Repeat("f", 64),
	}); err == nil {
		t.Fatal("SECURITY FAILURE: conflicting IssuerLogRoot at same seq was not flagged as equivocation")
	}
}
