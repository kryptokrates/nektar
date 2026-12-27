package judge_test

import (
	"context"
	"strings"
	"testing"

	"github.com/kryptokrates/nektar-core/bstack"
	"github.com/kryptokrates/nektar-core/chain"
	"github.com/kryptokrates/nektar-core/store"
	"github.com/kryptokrates/nektar/internal/judge"
	"github.com/kryptokrates/nektar/internal/verifycore"
)

func openTestJudge(t *testing.T) (*judge.Service, *chain.Port) {
	t.Helper()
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
	svc, err := judge.New(db, port, bstack.NewGroupRegistry(), bstack.NewMemoryObjectStore(), judge.Config{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { svc.Close() })
	return svc, port
}

func TestStockScamCrossShardTransparencyGapAndEquivocation(t *testing.T) {
	ctx := context.Background()
	svc, _ := openTestJudge(t)

	// Operator commits contradictory predictions across TWO hidden shards ("pred-up" and "pred-down")
	// plus a 3rd ZeroRetention verdict ("pred-flat").
	for _, tc := range []struct {
		shard string
		atom  string
	}{
		{"pred-up", `direction("ACME", "up")`},
		{"pred-down", `direction("ACME", "down")`},
	} {
		if _, err := svc.AssertFact(ctx, judge.AssertFactInput{
			Shard: tc.shard,
			Tier:  0,
			Atoms: []string{tc.atom},
		}); err != nil {
			t.Fatalf("AssertFact(%s): %v", tc.shard, err)
		}
	}

	resUp, err := svc.Adjudicate(ctx, judge.AdjudicateInput{
		Shard:     "pred-up",
		QueryAtom: `direction("ACME", "up")`,
	})
	if err != nil || resUp.Transition.IssuerSeq != 1 {
		t.Fatalf("expected global IssuerSeq=1 on pred-up, got seq=%d err=%v", resUp.Transition.IssuerSeq, err)
	}

	resDown, err := svc.Adjudicate(ctx, judge.AdjudicateInput{
		Shard:     "pred-down",
		QueryAtom: `direction("ACME", "down")`,
	})
	if err != nil || resDown.Transition.IssuerSeq != 2 {
		t.Fatalf("expected global IssuerSeq=2 across distinct shard pred-down, got seq=%d err=%v", resDown.Transition.IssuerSeq, err)
	}

	resZero, err := svc.Adjudicate(ctx, judge.AdjudicateInput{
		Shard:         "pred-up",
		QueryAtom:     `direction("ACME", "up")`,
		ZeroRetention: true,
	})
	if err != nil || resZero.Transition.IssuerSeq != 3 {
		t.Fatalf("expected ZeroRetention verdict to advance blind global IssuerSeq=3, got seq=%d err=%v", resZero.Transition.IssuerSeq, err)
	}

	head := svc.GetIssuerTransparencyHead()
	if head.Seq != 3 || head.LogRoot != resZero.Transition.IssuerLogRoot {
		t.Fatalf("unexpected transparency head: %+v", head)
	}

	// 1. Cherry-picking ONLY resUp (IssuerSeq=1) when KnownIssuerHeadSeq=3 exposes 2 undisclosed verdicts!
	verGap, err := verifycore.VerifyAuditBundle(ctx, resUp.Bundle, verifycore.AuditVerifyOptions{
		OfflineStructural:  true,
		AllowUnanchored:    true,
		KnownIssuerHeadSeq: head.Seq,
	})
	if err != nil || !verGap.OK || verGap.Transparency == nil {
		t.Fatalf("VerifyAuditBundle failed: ver=%+v err=%v", verGap, err)
	}
	if verGap.Transparency.Status != "partial_disclosure_gap" || verGap.Transparency.UndisclosedVerdicts != 2 {
		t.Fatalf("expected partial_disclosure_gap with 2 undisclosed verdicts, got %+v", verGap.Transparency)
	}

	// 2. Split-view equivocation (conflicting KnownIssuerLogRoots at IssuerSeq=1) MUST fail closed!
	verEq, err := verifycore.VerifyAuditBundle(ctx, resUp.Bundle, verifycore.AuditVerifyOptions{
		OfflineStructural: true,
		AllowUnanchored:   true,
		KnownIssuerLogRoots: map[uint64]string{
			1: strings.Repeat("f", 64),
		},
	})
	if err == nil && (verEq == nil || verEq.OK) {
		t.Fatalf("expected fail-closed rejection on split-view IssuerLogRoot equivocation, got ver=%+v", verEq)
	}
}
