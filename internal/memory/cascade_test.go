package memory

import (
	"context"
	"encoding/hex"
	"errors"
	"strings"
	"testing"

	"github.com/kryptokrates/nektar/internal/bstack"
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

func TestRemoteCascadeAuthorityPinAndThreeAgentSupplyChain(t *testing.T) {
	ctx := context.Background()
	alice := newTestMemoryForChain(t)
	bob := newTestMemoryForChain(t)
	charlie := newTestMemoryForChain(t)
	mallory := newTestMemoryForChain(t)

	alicePub := alice.Chain().IdentityPubHex()
	bobPub := bob.Chain().IdentityPubHex()
	charliePub := charlie.Chain().IdentityPubHex()
	malloryPub := mallory.Chain().IdentityPubHex()

	// Offline mailboxes simulating store-and-forward LightBSV tm_bbox_<office> queues while Bob & Charlie are offline.
	type queuedNotice struct {
		from string
		spec bstack.BboxCascadeNoticeSpec
	}
	var bobQueue, charlieQueue []queuedNotice

	alice.SetCascadeNetworkDispatchers(func(_ context.Context, sub CascadeSubscriber, spec bstack.BboxCascadeNoticeSpec) error {
		if strings.EqualFold(sub.RecipientPub, bobPub) {
			bobQueue = append(bobQueue, queuedNotice{from: alicePub, spec: spec})
		}
		return nil
	}, nil)

	bob.SetCascadeNetworkDispatchers(func(_ context.Context, sub CascadeSubscriber, spec bstack.BboxCascadeNoticeSpec) error {
		if strings.EqualFold(sub.RecipientPub, charliePub) {
			charlieQueue = append(charlieQueue, queuedNotice{from: bobPub, spec: spec})
		}
		return nil
	}, func(_ context.Context, upstreamPub string, sub bstack.BboxCascadeSubSpec) error {
		if strings.EqualFold(upstreamPub, alicePub) {
			_, err := alice.RegisterCascadeSubscriber(CascadeSubscriber{
				Shard:          sub.UpstreamRepo,
				GenesisShardID: sub.GenesisShardID,
				RecipientPub:   bobPub,
				AllowTextSync:  sub.AllowTextSync,
			})
			return err
		}
		return nil
	})

	charlie.SetCascadeNetworkDispatchers(nil, func(_ context.Context, upstreamPub string, sub bstack.BboxCascadeSubSpec) error {
		if strings.EqualFold(upstreamPub, bobPub) {
			_, err := bob.RegisterCascadeSubscriber(CascadeSubscriber{
				Shard:          sub.UpstreamRepo,
				GenesisShardID: sub.GenesisShardID,
				RecipientPub:   charliePub,
				AllowTextSync:  sub.AllowTextSync,
			})
			return err
		}
		return nil
	})

	// 1. Alice authors Public premise P1 ("Pushups are best for building chest"), anchors, and exports .nkt Capsule.
	p1, err := alice.Remember(ctx, RememberInput{
		Shard:      "fitness",
		Path:       "chest.md",
		Text:       "Pushups are best for building chest",
		Public:     true,
		AutoAnchor: true,
	})
	if err != nil {
		t.Fatalf("alice Remember P1: %v", err)
	}
	_, _, aliceCapBytes, err := alice.ExportCapsule(ctx, "fitness", "main", "")
	if err != nil {
		t.Fatalf("alice ExportCapsule: %v", err)
	}

	// 2. Bob imports Alice's .nkt Capsule (auto-pins AlicePub + sends cascade_sub to Alice),
	// writes derived bodybuilding note B1 in shard "coaching", anchors, and exports Bob's .nkt Capsule.
	if _, err := bob.ImportCapsule(ctx, aliceCapBytes, "", "alice-fitness", "main", false); err != nil {
		t.Fatalf("bob ImportCapsule: %v", err)
	}
	b1, err := bob.Remember(ctx, RememberInput{
		Shard:      "coaching",
		Path:       "prep.md",
		Text:       "Preparations for bodybuilding using best chest workouts: pushups",
		Public:     true,
		AutoAnchor: true,
	})
	if err != nil || b1.AORGKind != core.AORGDerived {
		t.Fatalf("bob Remember B1: kind=%v err=%v", b1.AORGKind, err)
	}
	_, _, bobCapBytes, err := bob.ExportCapsule(ctx, "coaching", "main", "")
	if err != nil {
		t.Fatalf("bob ExportCapsule: %v", err)
	}

	// 3. Charlie imports Bob's .nkt Capsule (auto-pins BobPub + sends cascade_sub to Bob)
	// and writes Charlie's own note C1 derived from [[bob-coaching#1]].
	if _, err := charlie.ImportCapsule(ctx, bobCapBytes, "", "bob-coaching", "main", false); err != nil {
		t.Fatalf("charlie ImportCapsule: %v", err)
	}
	c1, err := charlie.Remember(ctx, RememberInput{
		Shard: "gym-plan",
		Text:  "Monday gym split from [[bob-coaching#1]]: start with pushups",
	})
	if err != nil || c1.AORGKind != core.AORGDerived {
		t.Fatalf("charlie Remember C1: kind=%v err=%v", c1.AORGKind, err)
	}

	// 4. Security check: Mallory attempts to spoof a cascade update into Bob -> MUST fail closed!
	_, spoofErr := bob.ApplyRemoteCascadeNotice(ctx, malloryPub, bstack.BboxCascadeNoticeSpec{
		Status:         "updated",
		HopDepth:       1,
		PremiseShard:   "fitness",
		OldPremiseSeq:  1,
		NewPremiseSeq:  2,
		NewPremiseText: "Burpees are best for building chest",
	})
	if !errors.Is(spoofErr, ErrUnauthorizedCascadeSender) {
		t.Fatalf("expected ErrUnauthorizedCascadeSender for Mallory spoof, got %v", spoofErr)
	}

	// 5. While Bob & Charlie are offline, Alice supersedes Pushups -> Benchpress!
	if _, err := alice.Remember(ctx, RememberInput{
		Shard:      "fitness",
		Path:       "chest.md",
		Text:       "Benchpress is best for building chest",
		Public:     true,
		Supersedes: p1.Seq,
	}); err != nil {
		t.Fatalf("alice Supersede P1->P2: %v", err)
	}
	if len(bobQueue) != 1 || bobQueue[0].spec.HopDepth != 1 {
		t.Fatalf("expected 1 queued Hop-1 cascade notice for offline Bob, got %+v", bobQueue)
	}

	// 6. Offline Bob wakes up, drains Alice's Hop-1 notice -> auto-updates Bob's "coaching" note to benchpress
	// AND automatically queues a Hop-2 cascade notice to offline Charlie!
	bobEvents, err := bob.ApplyRemoteCascadeNotice(ctx, bobQueue[0].from, bobQueue[0].spec)
	if err != nil || len(bobEvents) != 1 || bobEvents[0].Status != "updated" {
		t.Fatalf("bob ApplyRemoteCascadeNotice: events=%+v err=%v", bobEvents, err)
	}
	if len(charlieQueue) != 1 || charlieQueue[0].spec.HopDepth != 2 {
		t.Fatalf("expected 1 queued Hop-2 cascade notice from Bob to offline Charlie, got %+v", charlieQueue)
	}

	// 7. Offline Charlie wakes up (while Bob is offline!), drains Bob's Hop-2 notice -> Charlie's gym-plan cascades to benchpress!
	charlieEvents, err := charlie.ApplyRemoteCascadeNotice(ctx, charlieQueue[0].from, charlieQueue[0].spec)
	if err != nil || len(charlieEvents) != 1 || charlieEvents[0].Status != "updated" {
		t.Fatalf("charlie ApplyRemoteCascadeNotice: events=%+v err=%v", charlieEvents, err)
	}
	if charlieEvents[0].DerivedShard != "gym-plan" || charlieEvents[0].NewDerivedSeq <= c1.Seq {
		t.Fatalf("expected Charlie's gym-plan note to cascade to new seq, got %+v", charlieEvents[0])
	}
	c2Rec, err := charlie.DB().GetFragment("gym-plan", charlieEvents[0].NewDerivedSeq)
	if err != nil {
		t.Fatalf("GetFragment Charlie C2: %v", err)
	}
	c2Plain, ok := charlie.OpenLocalFragmentPreview(ctx, c2Rec)
	if !ok || !strings.Contains(strings.ToLower(c2Plain), "benchpress") || strings.Contains(strings.ToLower(c2Plain), "pushups") || !strings.Contains(c2Plain, "[[bob-coaching#2]]") {
		t.Fatalf("expected Charlie's cascaded gym-plan note to say benchpress with updated [[bob-coaching#2]] link, got %q (ok=%v)", c2Plain, ok)
	}
	recalls, err := charlie.Recall(ctx, RecallInput{
		Shard:                "gym-plan",
		Query:                "Monday gym split",
		Principal:            ownerPrincipal(),
		CallerPub:            charliePub,
		AllowUnanchoredDraft: true,
	})
	if err != nil || len(recalls) != 1 || !strings.Contains(strings.ToLower(recalls[0].Text), "benchpress") {
		t.Fatalf("expected Charlie Recall on gym-plan to return 1 active updated benchpress note, got %+v (err=%v)", recalls, err)
	}
	charlieInbox, err := charlie.ListCascadeInbox(ctx)
	if err != nil || len(charlieInbox) != 1 || charlieInbox[0].Status != "updated" {
		t.Fatalf("expected Charlie's local cascadeInbox to contain 1 updated alert, got %+v (err=%v)", charlieInbox, err)
	}
}

func TestEditingDerivedNoteClearsNeedsReviewCascadeBannerAndPreservesActiveLineage(t *testing.T) {
	ctx := context.Background()
	svc := newTestMemoryForChain(t)

	p1, err := svc.Remember(ctx, RememberInput{
		Shard: "fitness",
		Text:  "Pushups are best for building chest",
	})
	if err != nil {
		t.Fatalf("Remember P1: %v", err)
	}
	d1, err := svc.Remember(ctx, RememberInput{
		Shard: "fitness",
		Text:  "Preparations for bodybuilding using best chest workouts",
	})
	if err != nil || d1.AORGKind != core.AORGDerived {
		t.Fatalf("Remember D1: kind=%v err=%v", d1.AORGKind, err)
	}

	// 1. Premise auto-cascades D1 -> D2 ("(benchpress)") and pushes an "updated" notice.
	p2, err := svc.Remember(ctx, RememberInput{
		Shard:      "fitness",
		Text:       "Benchpress is best for building chest",
		Supersedes: p1.Seq,
	})
	if err != nil || len(p2.CascadedDerivations) != 1 {
		t.Fatalf("Remember P2: cascades=%+v err=%v", p2.CascadedDerivations, err)
	}
	d2Seq := p2.CascadedDerivations[0].NewDerivedSeq

	// 2. Premise changes topic/structure -> pushes "needs_review" notice for D2.
	p3, err := svc.Remember(ctx, RememberInput{
		Shard:      "fitness",
		Text:       "Rest 48 hours between heavy compound chest sessions",
		Supersedes: p2.Seq,
	})
	if err != nil || len(p3.CascadedDerivations) != 1 || p3.CascadedDerivations[0].Status != "needs_review" {
		t.Fatalf("expected needs_review cascade on P3, got %+v (err=%v)", p3.CascadedDerivations, err)
	}
	inboxBefore, err := svc.ListCascadeInbox(ctx)
	if err != nil || len(inboxBefore) == 0 {
		t.Fatalf("expected non-empty cascadeInbox before edit, got %+v (err=%v)", inboxBefore, err)
	}

	// 3. User reviews & saves an edit on D2 (matching handleFragmentEdit's CarryForwardActiveDerivedEdges + Supersedes).
	d2Rec, err := svc.DB().GetFragment("fitness", d2Seq)
	if err != nil {
		t.Fatalf("GetFragment D2: %v", err)
	}
	carried := svc.CarryForwardActiveDerivedEdges("fitness", d2Rec)
	if len(carried) != 1 || carried[0].TargetSeq != p3.Seq {
		t.Fatalf("expected CarryForwardActiveDerivedEdges to rewire to active P3 (seq=%d), got %+v", p3.Seq, carried)
	}
	d3, err := svc.Remember(ctx, RememberInput{
		Shard:      "fitness",
		Text:       "Preparations for bodybuilding: rest 48 hours between heavy compound chest sessions",
		Supersedes: d2Seq,
		Refines:    carried,
	})
	if err != nil {
		t.Fatalf("Remember D3 (manual edit): %v", err)
	}

	// 4. Both cascade notices targeting D1/D2 must now be auto-acknowledged, and D3 must remain valid & derived!
	inboxAfter, err := svc.ListCascadeInbox(ctx)
	if err != nil || len(inboxAfter) != 0 {
		t.Fatalf("expected empty cascadeInbox after manual edit of derived note, got %+v (err=%v)", inboxAfter, err)
	}
	if val := svc.EvaluateFragmentValidity("fitness", d3.Seq); val.FragmentInvalid() {
		t.Fatalf("expected edited derived note D3 to be active/valid, got %+v", val)
	}
}
