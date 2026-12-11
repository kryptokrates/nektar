package memory

import (
	"context"
	"strings"
	"testing"

	"github.com/kryptokrates/nektar/internal/core"
	"github.com/kryptokrates/nektar/internal/policy"
	"github.com/kryptokrates/nektar/internal/reasoning"
)

// TestCatchUpCompactionDoubleSendPreventionCursorAndOnlyMeIsolation verifies:
//  1. Indelible scenario: Agent A (codex) sends message #42 (action-receipt) and updates a plan fact
//     (superseding an older "unsent" draft). Agent B (claude) catches up after a lossy compaction
//     summary and sees the authoritative ACTION COMPLETED + UPDATED delta.
//  2. GroundedAnswer rejects/strips a false post-compaction claim ("message #42 is still unsent")
//     and grounds the true completed state ("message #42 was sent").
//  3. Session cursor advances cleanly so repeated CatchUp returns 0 duplicates until new writes arrive.
//  4. L25 locked agents receive 0 Only Me (L80) events while L80 unlocked agents receive them.
func TestCatchUpCompactionDoubleSendPreventionCursorAndOnlyMeIsolation(t *testing.T) {
	ctx := context.Background()
	svc, _ := newTestMemoryService(t)

	codexP := policy.Principal{Type: "Agent", ID: "dock:codex", Level: 25}
	claudeLockedP := policy.Principal{Type: "Agent", ID: "dock:claude", Level: 25}
	devinUnlockedP := policy.Principal{Type: "Agent", ID: "dock:devin", Level: 80}

	// 1. Initial state before compaction: draft says message #42 is unsent.
	r1, err := svc.Remember(ctx, RememberInput{
		Shard:  "ops-team",
		Path:   "tasks/msg-42",
		Source: "dock:claude",
		Level:  25,
		Text:   "Customer update message #42 is pending and has not been sent yet.",
	})
	if err != nil {
		t.Fatal(err)
	}

	// Claude records its baseline HEAD commit before compaction hits.
	baseCU, err := svc.CatchUp(ctx, CatchUpInput{
		Memory:    "ops-team",
		SessionID: "sess-claude-1",
		ClientID:  "claude",
		Principal: claudeLockedP,
	})
	if err != nil {
		t.Fatalf("baseline CatchUp: %v", err)
	}
	if baseCU.Count != 1 || len(baseCU.HeadCommit) != 64 {
		t.Fatalf("expected 1 baseline event and 64-hex HeadCommit, got %+v", baseCU)
	}

	// Second immediate CatchUp with same session MUST return 0 duplicate items!
	dupCU, err := svc.CatchUp(ctx, CatchUpInput{
		Memory:    "ops-team",
		SessionID: "sess-claude-1",
		ClientID:  "claude",
		Principal: claudeLockedP,
	})
	if err != nil {
		t.Fatal(err)
	}
	if dupCU.Count != 0 {
		t.Fatalf("expected 0 duplicate events after cursor advance, got %+v", dupCU)
	}

	// 2. While Claude compacts (and produces a lossy summary still claiming message #42 is unsent),
	//    Codex actually sends message #42, supersedes the pending note, and Owner adds an Only Me note!
	rSent, err := svc.Remember(ctx, RememberInput{
		Shard:      "ops-team",
		Path:       "actions/msg-42",
		Class:      "action-receipt",
		Source:     "dock:codex",
		Level:      25,
		Supersedes: r1.Seq,
		Text:       "Action completed (send_message): Customer update message #42 was SENT at 14:03 UTC.",
	})
	if err != nil {
		t.Fatal(err)
	}
	_, err = svc.Remember(ctx, RememberInput{
		Shard:  "ops-team",
		Path:   "secrets/margin",
		Class:  "only-me-vault",
		Source: "owner",
		Level:  80,
		Text:   "Confidential Only Me board margin floor is 71%.",
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.AnchorShard(ctx, "ops-team"); err != nil {
		t.Fatalf("AnchorShard: %v", err)
	}

	// 3. Claude wakes up post-compaction and runs CatchUp(sessionId="sess-claude-1"):
	//    - MUST see Codex's action_receipt (message #42 SENT)
	//    - MUST NOT see the Level 80 Only Me secret (71%)
	postCU, err := svc.CatchUp(ctx, CatchUpInput{
		Memory:    "ops-team",
		SessionID: "sess-claude-1",
		ClientID:  "claude",
		Principal: claudeLockedP,
	})
	if err != nil {
		t.Fatalf("post-compaction CatchUp: %v", err)
	}
	if postCU.Count != 1 {
		t.Fatalf("expected exactly 1 visible post-compaction delta for locked L25 Claude, got %d (%+v)", postCU.Count, postCU.Events)
	}
	ev := postCU.Events[0]
	if ev.ChangeKind != "action_receipt" || ev.OriginAgent != "codex" || ev.SupersedesSeq != r1.Seq || !strings.Contains(ev.Text, "message #42 was SENT") {
		t.Fatalf("unexpected catch_up event: %+v", ev)
	}
	for _, e := range postCU.Events {
		if strings.Contains(e.Text, "71%") {
			t.Fatalf("SECURITY BREACH: locked L25 CatchUp leaked Only Me secret: %+v", e)
		}
	}

	// 4. Unlocked L80 Devin catching up from Claude's baseline HEAD commit sees BOTH the action_receipt AND Only Me!
	devinCU, err := svc.CatchUp(ctx, CatchUpInput{
		Memory:      "ops-team",
		SinceCommit: baseCU.HeadCommit,
		ClientID:    "devin",
		Principal:   devinUnlockedP,
	})
	if err != nil {
		t.Fatalf("devin CatchUp: %v", err)
	}
	if devinCU.Count != 2 {
		t.Fatalf("expected L80 Devin to see both action_receipt and Only Me (2 events), got %+v", devinCU)
	}
	sawOnlyMe := false
	for _, e := range devinCU.Events {
		if strings.Contains(e.Text, "71%") {
			sawOnlyMe = true
		}
	}
	if !sawOnlyMe {
		t.Fatalf("expected L80 Devin CatchUp to decrypt Only Me secret, got %+v", devinCU.Events)
	}

	// 5. GroundedAnswer rejects a hallucinated post-compaction "unsent" claim citing superseded r1,
	//    while grounding the true "already sent" claim citing active rSent!
	gaBad, err := svc.GroundedAnswer(ctx, GroundedAnswerInput{
		Claims: []reasoning.Claim{{
			Text:   "Customer update message #42 is pending and has not been sent yet.",
			Cites:  []reasoning.FragmentRef{{Shard: "ops-team", Seq: r1.Seq}},
			Quotes: []reasoning.QuoteCite{{Shard: "ops-team", Seq: r1.Seq, Quote: "Customer update message #42 is pending and has not been sent yet."}},
		}},
		Mode:      "remove",
		Principal: claudeLockedP,
	})
	if err != nil {
		t.Fatalf("GroundedAnswer bad claim: %v", err)
	}
	if !gaBad.Ungrounded || len(gaBad.Report.Kept) != 0 {
		t.Fatalf("expected superseded 'unsent' claim to be rejected/ungrounded, got %+v", gaBad)
	}

	gaGood, err := svc.GroundedAnswer(ctx, GroundedAnswerInput{
		Claims: []reasoning.Claim{{
			Text:   "Action completed (send_message): Customer update message #42 was SENT at 14:03 UTC.",
			Cites:  []reasoning.FragmentRef{{Shard: "ops-team", Seq: rSent.Seq}},
			Quotes: []reasoning.QuoteCite{{Shard: "ops-team", Seq: rSent.Seq, Quote: "Action completed (send_message): Customer update message #42 was SENT at 14:03 UTC."}},
		}},
		Principal: codexP,
	})
	if err != nil || gaGood == nil || gaGood.ReceiptToken == "" || len(gaGood.Report.Kept) != 1 {
		t.Fatalf("expected active 'SENT' claim to ground cleanly, got ga=%+v err=%v", gaGood, err)
	}

	// 6. Contradiction edge classification check:
	_, err = svc.Remember(ctx, RememberInput{
		Shard:  "ops-team",
		Path:   "tasks/timeout",
		Source: "dock:devin",
		Level:  25,
		Refines: []core.RefinementEdge{{
			Kind:        core.RefinementContradicts,
			TargetShard: "ops-team",
			TargetSeq:   rSent.Seq,
			Reason:      "concurrent conflict",
		}},
		Text: "Timeout dispute flagged for operator review.",
	})
	if err != nil {
		t.Fatal(err)
	}
	conflictCU, err := svc.CatchUp(ctx, CatchUpInput{
		Memory:    "ops-team",
		SessionID: "sess-claude-1",
		ClientID:  "claude",
		Principal: claudeLockedP,
	})
	if err != nil {
		t.Fatal(err)
	}
	if conflictCU.Count != 1 || conflictCU.Events[0].ChangeKind != "contradicts" || conflictCU.Events[0].ConflictSeq != rSent.Seq {
		t.Fatalf("expected contradicts catch_up event targeting %d, got %+v", rSent.Seq, conflictCU)
	}
}
