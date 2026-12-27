package server

import (
	"context"
	"strings"
	"testing"

	"github.com/kryptokrates/nektar-core/bstack"
	"github.com/kryptokrates/nektar-core/chain"
	"github.com/kryptokrates/nektar-core/store"
	"github.com/kryptokrates/nektar/internal/judge"
)

func TestSpecCompliance_DefaultImmuneGate(t *testing.T) {
	ctx := context.Background()
	shared := chain.NewSharedMemoryChain()

	sellerDB, err := store.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = sellerDB.Close() })
	sellerPort, err := chain.Open(ctx, chain.Config{Network: "memory", DataDir: t.TempDir(), SharedMemoryChain: shared})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = sellerPort.Close() })
	sellerMem, err := judge.New(sellerDB, sellerPort, bstack.NewGroupRegistry(), bstack.NewMemoryObjectStore(), judge.Config{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { sellerMem.Close() })

	// Default-Armed Governance Rules Shard (Specs 01 & 02)
	if err := sellerMem.EnsureBaselineGovernanceImmuneShard(ctx); err != nil {
		t.Fatalf("EnsureBaselineGovernanceImmuneShard: %v", err)
	}
	okAdj, err := sellerMem.Adjudicate(ctx, judge.AdjudicateInput{
		Shard:                judge.DefaultGovernanceImmuneShard,
		QueryAtom:            `allow_write("hermes", "personal", "memory/notes.md")`,
		ProhibitionQueryAtom: `forbid_memory_op("write", "hermes", "personal", "memory/notes.md")`,
		QueryFacts:           []string{`req_memory_op("write", "hermes", "personal", "memory/notes.md")`},
	})
	if err != nil || okAdj.Verdict != "PROVEN" || !strings.HasPrefix(okAdj.ReceiptToken, "nektarr1.") {
		t.Fatalf("expected trusted local write PROVEN by default governance shard, got %+v err=%v", okAdj, err)
	}
	denySoul, err := sellerMem.Adjudicate(ctx, judge.AdjudicateInput{
		Shard:                judge.DefaultGovernanceImmuneShard,
		QueryAtom:            `allow_write("telegram", "personal", "soul/soul.md")`,
		ProhibitionQueryAtom: `forbid_memory_op("write", "telegram", "personal", "soul/soul.md")`,
		QueryFacts:           []string{`req_memory_op("write", "telegram", "personal", "soul/soul.md")`},
	})
	if err != nil || denySoul.Verdict != "DENIED" {
		t.Fatalf("expected untrusted telegram write to soul/soul.md DENIED, got %+v err=%v", denySoul, err)
	}
	denyUnseal, err := sellerMem.Adjudicate(ctx, judge.AdjudicateInput{
		Shard:                judge.DefaultGovernanceImmuneShard,
		QueryAtom:            `allow_unseal("web", "personal", "vault#1")`,
		ProhibitionQueryAtom: `forbid_memory_op("unseal", "web", "personal", "vault#1")`,
		QueryFacts:           []string{`req_memory_op("unseal", "web", "personal", "vault#1")`},
	})
	if err != nil || denyUnseal.Verdict != "DENIED" {
		t.Fatalf("expected untrusted web unseal DENIED, got %+v err=%v", denyUnseal, err)
	}
}
