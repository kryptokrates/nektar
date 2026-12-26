package judge_test

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/kryptokrates/nektar-core/bstack"
	"github.com/kryptokrates/nektar-core/chain"
	"github.com/kryptokrates/nektar-core/core"
	"github.com/kryptokrates/nektar-core/store"
	"github.com/kryptokrates/nektar/internal/ilangpack"
	"github.com/kryptokrates/nektar/internal/judge"
)

func TestDoorGateVaultSubpathsAndRequireApproval(t *testing.T) {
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

	ownerPub, err := port.SigningPubKeyHex(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := svc.AdvanceDoorHandoffSeqFloor(ctx, "finance", 1, ownerPub, true); err != nil {
		t.Fatal(err)
	}

	signProgress := func(seq uint64, next string) string {
		raw := fmt.Sprintf("::PROGRESS{date:2026-12-26|done:init|next:%s|unverified:none|handoff_seq:%d}", next, seq)
		blk, dig, pErr := core.PrepareBlockForOwnerSigning("finance", raw, map[string]string{"pub": ownerPub})
		if pErr != nil {
			t.Fatal(pErr)
		}
		sig, sErr := port.SignDigest(ctx, dig[:])
		if sErr != nil {
			t.Fatal(sErr)
		}
		blk.SigHex = fmt.Sprintf("%x", sig)
		return core.FormatProvenanceBlock(blk)
	}

	// 1. Install `require_approval` rule on `aws/prod/*` in Space `finance` + Context Exception on `aws/prod/READONLY_KEY`.
	askCard, _, err := ilangpack.CompileUniversalRule(ilangpack.UniversalRuleSpec{
		Effect: "require_approval", IsRule: true, Zone: "context", Space: "finance",
		SubjectScope: "all_agents", ActionScope: "doors",
		Targets: []ilangpack.UniversalTargetMatch{{Match: "prefix", Pattern: "aws/prod/*"}},
	}, ilangpack.CompileSpecOptions{DefaultSpace: "finance"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.CommitOwnerILangRule(ctx, judge.CommitILangRuleInput{
		Shard: "finance", Scope: "space", TemplateKind: "doors", TargetPattern: "aws/prod/*", ILangSource: askCard.ILangSource,
	}); err != nil {
		t.Fatal(err)
	}

	excCard, _, err := ilangpack.CompileUniversalRule(ilangpack.UniversalRuleSpec{
		Effect: "allow", IsRule: true, Zone: "context", Space: "finance",
		SubjectScope: "all_agents", ActionScope: "doors",
		Targets: []ilangpack.UniversalTargetMatch{{Match: "exact", Pattern: "aws/prod/READONLY_KEY"}},
	}, ilangpack.CompileSpecOptions{DefaultSpace: "finance"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.CommitOwnerILangRule(ctx, judge.CommitILangRuleInput{
		Shard: "finance", Scope: "space", TemplateKind: "doors", TargetPattern: "aws/prod/READONLY_KEY", ILangSource: excCard.ILangSource,
	}); err != nil {
		t.Fatal(err)
	}

	// 2. Even with a fresh Owner-signed ::PROGRESS block, `aws/prod/STRIPE_KEY` escalates to ESCALATED_PENDING_APPROVAL (NOT ERR_DOOR_FORBIDDEN_L0!).
	res1, err1 := svc.AdjudicateDoorUnlock(ctx, judge.DoorAdjudicateInput{
		Space: "finance", Vault: "finance", CallerPubHex: ownerPub, OwnerPubHex: ownerPub,
		DoorName: "aws/prod/stripe-key", DoorKind: "token", GrantMode: "standing",
		RawProgressBlock: signProgress(1, "charge @aws/prod/STRIPE_KEY"),
	})
	if !errors.Is(err1, judge.ErrDoorUnlockEscalated) || res1 == nil || res1.Verdict != "ESCALATED_PENDING_APPROVAL" || res1.EscalationKind != "rule_door_approval" {
		t.Fatalf("expected aws/prod/STRIPE_KEY held in rule_door_approval escalation, got res=%+v err=%v", res1, err1)
	}

	// 3. Single-use Owner OTP (`nktotp1.*`) unlocks `aws/prod/STRIPE_KEY` -> PROVEN!
	expUnix := time.Now().Add(5 * time.Minute).Unix()
	otpDig := judge.FormatDoorOTPDigest("finance", "finance", "aws/prod/stripe-key", "aabbccdd", expUnix)
	otpSig, err := port.SignDigest(ctx, otpDig[:])
	if err != nil {
		t.Fatal(err)
	}
	otpTicket := fmt.Sprintf("nktotp1.%d.aabbccdd.%x", expUnix, otpSig)
	resOTP, errOTP := svc.AdjudicateDoorUnlock(ctx, judge.DoorAdjudicateInput{
		Space: "finance", Vault: "finance", CallerPubHex: ownerPub, OwnerPubHex: ownerPub,
		DoorName: "aws/prod/stripe-key", DoorKind: "token", GrantMode: "standing",
		ApprovalTicket: otpTicket,
	})
	if errOTP != nil || resOTP == nil || resOTP.Verdict != "PROVEN" {
		t.Fatalf("expected single-use Owner OTP to unlock aws/prod/STRIPE_KEY, got res=%+v err=%v", resOTP, errOTP)
	}

	// 4. Segment-boundary check: `aws/prod_test/STRIPE_KEY` is NOT inside `aws/prod/*`, so signed ::PROGRESS unlocks automatically -> PROVEN!
	resSib, errSib := svc.AdjudicateDoorUnlock(ctx, judge.DoorAdjudicateInput{
		Space: "finance", Vault: "finance", CallerPubHex: ownerPub, OwnerPubHex: ownerPub,
		DoorName: "aws/prod_test/stripe-key", DoorKind: "token", GrantMode: "standing",
		RawProgressBlock: signProgress(2, "test @aws/prod_test/STRIPE_KEY"),
	})
	if errSib != nil || resSib == nil || resSib.Verdict != "PROVEN" {
		t.Fatalf("expected sibling aws/prod_test/STRIPE_KEY unaffected by aws/prod/*, got res=%+v err=%v", resSib, errSib)
	}

	// 5. Exempted child `aws/prod/READONLY_KEY` falls back to signed ::PROGRESS -> PROVEN!
	resExc, errExc := svc.AdjudicateDoorUnlock(ctx, judge.DoorAdjudicateInput{
		Space: "finance", Vault: "finance", CallerPubHex: ownerPub, OwnerPubHex: ownerPub,
		DoorName: "aws/prod/readonly-key", DoorKind: "token", GrantMode: "standing",
		RawProgressBlock: signProgress(3, "inspect @aws/prod/READONLY_KEY"),
	})
	if errExc != nil || resExc == nil || resExc.Verdict != "PROVEN" {
		t.Fatalf("expected Context Exception on aws/prod/READONLY_KEY to allow signed handoff, got res=%+v err=%v", resExc, errExc)
	}
}
