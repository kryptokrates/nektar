package memory

import (
	"context"
	"encoding/hex"
	"strings"
	"testing"

	"github.com/kryptokrates/nektar/internal/core"
)

func TestCascadePushupsToBenchpressBodybuildingScenario(t *testing.T) {
	ctx := context.Background()
	svc := newTestMemoryForChain(t)

	// 1. Save premise note (CLKA encrypted-by-default).
	p1, err := svc.Remember(ctx, RememberInput{
		Shard: "fitness",
		Text:  "Pushups are best for building chest",
	})
	if err != nil {
		t.Fatalf("Remember P1: %v", err)
	}

	// 2. Save dependent note (using the user's exact phrasing, including typos!) without explicit edges.
	d1, err := svc.Remember(ctx, RememberInput{
		Shard: "fitness",
		Text:  "Prepartions for bodybilding using best chest workouts",
	})
	if err != nil {
		t.Fatalf("Remember D1: %v", err)
	}
	if d1.AORGKind != core.AORGDerived {
		t.Fatalf("expected D1 AORGKind=%q from implicit superlative role linker, got %q (refines=%+v)", core.AORGDerived, d1.AORGKind, d1.Refines)
	}
	if len(d1.PremiseStoreRoot) != 64 {
		t.Fatalf("expected 64-hex LightBSV bcommon/store PremiseStoreRoot on D1, got %q", d1.PremiseStoreRoot)
	}

	// 3. Replace "Pushups" with "Benchpress" on P1.
	p2, err := svc.Remember(ctx, RememberInput{
		Shard:      "fitness",
		Text:       "Benchpress is best for building chest",
		Supersedes: p1.Seq,
	})
	if err != nil {
		t.Fatalf("Remember P2 (supersede P1): %v", err)
	}
	if len(p2.CascadedDerivations) != 1 {
		t.Fatalf("expected 1 cascaded derivation on P2, got %d: %+v", len(p2.CascadedDerivations), p2.CascadedDerivations)
	}
	ev1 := p2.CascadedDerivations[0]
	if ev1.Status != "updated" || !strings.EqualFold(ev1.OldEntity, "Pushups") || !strings.EqualFold(ev1.NewEntity, "Benchpress") {
		t.Fatalf("unexpected cascade event: %+v", ev1)
	}
	if ev1.PrevRev != 1 || ev1.NewRev != 2 || ev1.PremiseStoreRoot == d1.PremiseStoreRoot {
		t.Fatalf("expected rev 1->2 and updated PremiseStoreRoot, got %+v (old root %s)", ev1, d1.PremiseStoreRoot)
	}

	// Verify strict HDP signature & updated plaintext on D2.
	d2Rec, err := svc.DB().GetFragment("fitness", ev1.NewDerivedSeq)
	if err != nil {
		t.Fatalf("GetFragment D2: %v", err)
	}
	d2Plain, ok := svc.OpenLocalFragmentPreview(ctx, d2Rec)
	if !ok {
		t.Fatal("OpenLocalFragmentPreview D2 failed")
	}
	if d2Plain != "Prepartions for bodybilding using best chest workouts (benchpress)" {
		t.Fatalf("unexpected D2 text: %q", d2Plain)
	}
	hdpBytes, err := hex.DecodeString(d2Rec.HDP)
	if err != nil || !core.VerifyHDP([]byte(d2Plain), d2Rec.Provenance, hdpBytes) {
		t.Fatal("strict core.VerifyHDP failed on cascaded D2")
	}

	// 4. Second edit ("Benchpress" -> "Dumbbell press") updates cleanly without stacking parentheticals.
	p3, err := svc.Remember(ctx, RememberInput{
		Shard:      "fitness",
		Text:       "Dumbbell press is best for building chest",
		Supersedes: p2.Seq,
	})
	if err != nil {
		t.Fatalf("Remember P3: %v", err)
	}
	if len(p3.CascadedDerivations) != 1 || p3.CascadedDerivations[0].Status != "updated" {
		t.Fatalf("expected P3 cascade update, got %+v", p3.CascadedDerivations)
	}
	d3Rec, err := svc.DB().GetFragment("fitness", p3.CascadedDerivations[0].NewDerivedSeq)
	if err != nil {
		t.Fatalf("GetFragment D3: %v", err)
	}
	d3Plain, ok := svc.OpenLocalFragmentPreview(ctx, d3Rec)
	if !ok || d3Plain != "Prepartions for bodybilding using best chest workouts (dumbbell press)" {
		t.Fatalf("unexpected D3 text (check stacking): %q", d3Plain)
	}

	// 5. Verify LightBSV bbox inbox privacy at rest + bbr\x01 receipt dismissal.
	var rawStored []storedCascadeEnvelope
	if found, gErr := svc.DB().GetJSON(cascadeBboxInboxKVKey, &rawStored); gErr != nil || !found || len(rawStored) != 2 {
		t.Fatalf("expected 2 stored bbox envelopes, found=%v len=%d err=%v", found, len(rawStored), gErr)
	}
	for _, item := range rawStored {
		low := strings.ToLower(item.EnvCBORB64)
		if strings.Contains(low, "benchpress") || strings.Contains(low, "pushups") {
			t.Fatal("stored bbox envelope leaked plaintext entities")
		}
	}

	inbox, err := svc.ListCascadeInbox(ctx)
	if err != nil || len(inbox) != 2 {
		t.Fatalf("ListCascadeInbox: len=%d err=%v", len(inbox), err)
	}
	rcpHash, ackCount, err := svc.AckCascadeInbox(ctx, []string{inbox[0].ID}, false)
	if err != nil || ackCount != 1 || len(rcpHash) != 64 {
		t.Fatalf("AckCascadeInbox single: hash=%s count=%d err=%v", rcpHash, ackCount, err)
	}
	inboxAfter1, _ := svc.ListCascadeInbox(ctx)
	if len(inboxAfter1) != 1 || inboxAfter1[0].ID != inbox[1].ID {
		t.Fatalf("expected 1 remaining inbox notice, got %+v", inboxAfter1)
	}
	if _, ackAllCount, aErr := svc.AckCascadeInbox(ctx, nil, true); aErr != nil || ackAllCount != 1 {
		t.Fatalf("AckCascadeInbox all: count=%d err=%v", ackAllCount, aErr)
	}
	inboxEmpty, _ := svc.ListCascadeInbox(ctx)
	if len(inboxEmpty) != 0 {
		t.Fatalf("expected empty inbox after ackAll, got %+v", inboxEmpty)
	}
}

func TestCascadeMultiHopAndFailClosedNeedsReview(t *testing.T) {
	ctx := context.Background()
	svc := newTestMemoryForChain(t)

	// Multi-hop: P1 (geo#1) -> D1 (ops#1) -> D2 (exec#1) via explicit [[shard#seq]] wiki-links.
	p1, err := svc.Remember(ctx, RememberInput{
		Shard: "geo",
		Text:  "Craig lives in Thailand",
	})
	if err != nil {
		t.Fatalf("Remember geo#1: %v", err)
	}
	d1, err := svc.Remember(ctx, RememberInput{
		Shard: "ops",
		Text:  "Regional lead contact ([[geo#1]]): Craig lives in Thailand",
	})
	if err != nil {
		t.Fatalf("Remember ops#1: %v", err)
	}
	d2, err := svc.Remember(ctx, RememberInput{
		Shard: "exec",
		Text:  "APAC escalation summary from [[ops#1]]: Craig lives in Thailand",
	})
	if err != nil {
		t.Fatalf("Remember exec#1: %v", err)
	}
	if d1.AORGKind != core.AORGDerived || d2.AORGKind != core.AORGDerived {
		t.Fatalf("expected derived AORGKind on wiki-linked notes: d1=%s d2=%s", d1.AORGKind, d2.AORGKind)
	}

	p2, err := svc.Remember(ctx, RememberInput{
		Shard:      "geo",
		Text:       "Craig lives in Japan",
		Supersedes: p1.Seq,
	})
	if err != nil {
		t.Fatalf("Supersede geo#1: %v", err)
	}
	if len(p2.CascadedDerivations) != 2 {
		t.Fatalf("expected 2 transitive cascaded derivations (ops -> exec), got %d: %+v", len(p2.CascadedDerivations), p2.CascadedDerivations)
	}

	// Fail-closed test: replacing P2 with an unrelated statement MUST NOT fabricate text on dependents;
	// it must emit status="needs_review" instead.
	p3, err := svc.Remember(ctx, RememberInput{
		Shard:      "geo",
		Text:       "Drink three liters of water every morning",
		Supersedes: p2.Seq,
	})
	if err != nil {
		t.Fatalf("Supersede geo#2 with unrelated topic: %v", err)
	}
	if len(p3.CascadedDerivations) == 0 || p3.CascadedDerivations[0].Status != "needs_review" {
		t.Fatalf("expected fail-closed needs_review cascade event, got %+v", p3.CascadedDerivations)
	}
}
