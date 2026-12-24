package judge

import (
	"context"
	"github.com/kryptokrates/nektar/internal/policy"
	"github.com/kryptokrates/nektar/internal/reasoning"
	"strings"
	"testing"

	"github.com/kryptokrates/nektar-core/protocol"
)

func TestAuditBundleAssertionTamperAndOfflineVerification(t *testing.T) {
	ctx := context.Background()
	svc := newTestMemoryForChain(t)

	// UC18: Commit & anchor typed canonical assertion ("Alice's favourite phone is the iPhone 17.")
	rem, err := svc.Remember(ctx, RememberInput{
		Shard:      "prefs",
		Public:     true,
		AutoAnchor: true,
		Claims: []ClaimSpec{{
			Text: "Alice's favourite phone is the iPhone 17.",
			Assertion: &protocol.CanonicalAssertion{
				Subject:    "Alice",
				Predicate:  "favorite_phone",
				Object:     "iPhone 17",
				ObjectType: "smartphone",
			},
		}},
	})
	if err != nil {
		t.Fatalf("Remember: %v", err)
	}
	if len(rem.Claims) != 1 || rem.Claims[0].Assertion == nil {
		t.Fatalf("expected 1 compiled assertion on write, got %+v", rem.Claims)
	}
	ca := rem.Claims[0].Assertion
	if ca.Subject != "Alice" || ca.Predicate != "favorite_phone" || ca.Object != "iPhone 17" || ca.ObjectType != "smartphone" {
		t.Fatalf("unexpected compiled assertion fields: %+v", ca)
	}

	ga, err := svc.GroundedAnswer(ctx, GroundedAnswerInput{
		Claims: []reasoning.Claim{{
			Text:  "Alice's favourite phone is the iPhone 17.",
			Cites: []reasoning.FragmentRef{{Shard: "prefs", Seq: rem.Seq, Claim: reasoning.ClaimAt(0)}},
		}},
		AutoAnchor: true,
	})
	if err != nil || ga.Ungrounded || ga.ReceiptToken == "" {
		t.Fatalf("GroundedAnswer failed: err=%v res=%+v", err, ga)
	}

	bundle, err := svc.ExportAuditBundle(ctx, ga.ReceiptToken, "", true)
	if err != nil {
		t.Fatalf("ExportAuditBundle: %v", err)
	}
	ev, ok := bundle.Citations["prefs#1"]
	if !ok || len(ev.DisclosedAssertions) != 1 {
		t.Fatalf("expected 1 DisclosedAssertion in AuditBundle, got %+v", ev.DisclosedAssertions)
	}

	ver, err := VerifyAuditBundle(ctx, bundle, AuditVerifyOptions{OfflineStructural: true})
	if err != nil || !ver.OK || ver.AssertionProofsVerified != 1 {
		t.Fatalf("VerifyAuditBundle clean bundle failed: err=%v ver=%+v", err, ver)
	}

	// Tamper 1: Mutate Object ("iPhone 17" -> "iPhone 16") AND recompute BundleHash to simulate sophisticated attacker.
	tamperedObj := *bundle
	tamperedObj.Citations = map[string]AuditFragmentEvidence{"prefs#1": cloneAuditEvidenceForTamper(ev)}
	cEv1 := tamperedObj.Citations["prefs#1"]
	cEv1.DisclosedAssertions[0].Assertion.Object = "iPhone 16"
	tamperedObj.Citations["prefs#1"] = cEv1
	tamperedObj.BundleHash, _ = computeAuditBundleHash(tamperedObj)

	verObj, _ := VerifyAuditBundle(ctx, &tamperedObj, AuditVerifyOptions{OfflineStructural: true})
	if verObj.OK {
		t.Fatalf("SECURITY FAILURE: VerifyAuditBundle accepted tampered Assertion.Object: %+v", verObj)
	}

	// Tamper 2: Mutate ObjectType ("smartphone" -> "vehicle") AND recompute AssertionHash + BundleHash.
	tamperedType := *bundle
	tamperedType.Citations = map[string]AuditFragmentEvidence{"prefs#1": cloneAuditEvidenceForTamper(ev)}
	cEv2 := tamperedType.Citations["prefs#1"]
	cEv2.DisclosedAssertions[0].Assertion.ObjectType = "vehicle"
	cEv2.DisclosedAssertions[0].Assertion.AssertionHash = ""
	tamperedType.Citations["prefs#1"] = cEv2
	tamperedType.BundleHash, _ = computeAuditBundleHash(tamperedType)

	verType, _ := VerifyAuditBundle(ctx, &tamperedType, AuditVerifyOptions{OfflineStructural: true})
	if verType.OK {
		t.Fatalf("SECURITY FAILURE: VerifyAuditBundle accepted tampered Assertion.ObjectType: %+v", verType)
	}
}

func cloneAuditEvidenceForTamper(ev AuditFragmentEvidence) AuditFragmentEvidence {
	cp := ev
	cp.DisclosedAssertions = append([]DisclosedAssertionOpening(nil), ev.DisclosedAssertions...)
	return cp
}

func TestTimeTravelAndPrivateCLKAAndForgetAssertions(t *testing.T) {
	ctx := context.Background()
	svc := newTestMemoryForChain(t)

	// UC06 & UC07: v1 ("Craig lives in the UK.") -> anchor/0 -> v2 ("Craig lives in Thailand.") -> anchor/1
	v1, err := svc.Remember(ctx, RememberInput{
		Shard:      "people",
		Path:       "facts/craig.md",
		Public:     true,
		AutoAnchor: true,
		Claims: []ClaimSpec{{
			Text: "Craig lives in the UK.",
			Assertion: &protocol.CanonicalAssertion{
				Subject:    "Craig",
				Predicate:  "lives_in",
				Object:     "UK",
				ObjectType: "location",
			},
		}},
	})
	if err != nil {
		t.Fatalf("Remember v1: %v", err)
	}
	v2, err := svc.Remember(ctx, RememberInput{
		Shard:      "people",
		Path:       "facts/craig.md",
		Supersedes: v1.Seq,
		Public:     true,
		AutoAnchor: true,
		Claims: []ClaimSpec{{
			Text: "Craig lives in Thailand.",
			Assertion: &protocol.CanonicalAssertion{
				Subject:    "Craig",
				Predicate:  "lives_in",
				Object:     "Thailand",
				ObjectType: "location",
			},
		}},
	})
	if err != nil {
		t.Fatalf("Remember v2: %v", err)
	}

	headItems, err := svc.Recall(ctx, RecallInput{Shard: "people", Query: "Craig"})
	if err != nil || len(headItems) != 1 || len(headItems[0].Claims) == 0 || headItems[0].Claims[0].Assertion == nil {
		t.Fatalf("HEAD Recall unexpected: err=%v items=%+v", err, headItems)
	}
	if headItems[0].Claims[0].Assertion.Object != "Thailand" {
		t.Fatalf("HEAD Assertion.Object = %q, want Thailand", headItems[0].Claims[0].Assertion.Object)
	}

	pastItems, err := svc.Recall(ctx, RecallInput{Shard: "people", AtCommit: "anchor/0", Query: "Craig"})
	if err != nil || len(pastItems) != 1 || len(pastItems[0].Claims) == 0 || pastItems[0].Claims[0].Assertion == nil {
		t.Fatalf("AtCommit=anchor/0 Recall unexpected: err=%v items=%+v", err, pastItems)
	}
	if pastItems[0].Claims[0].Assertion.Object != "UK" || pastItems[0].Seq != v1.Seq {
		t.Fatalf("AtCommit=anchor/0 Assertion = %+v (seq=%d), want UK seq=%d", pastItems[0].Claims[0].Assertion, pastItems[0].Seq, v1.Seq)
	}

	// GroundedAnswer at HEAD must refuse superseded v1, while GroundedAnswer(AtCommit: "anchor/0") issues a valid receipt!
	gaHeadOld, err := svc.GroundedAnswer(ctx, GroundedAnswerInput{
		Claims: []reasoning.Claim{{
			Text:  "Craig lives in the UK.",
			Cites: []reasoning.FragmentRef{{Shard: "people", Seq: v1.Seq, Claim: reasoning.ClaimAt(0)}},
		}},
	})
	if err != nil || !gaHeadOld.Ungrounded {
		t.Fatalf("expected superseded v1 to be ungrounded at HEAD, got err=%v res=%+v", err, gaHeadOld)
	}
	gaPast, err := svc.GroundedAnswer(ctx, GroundedAnswerInput{
		AtCommit: "anchor/0",
		Claims: []reasoning.Claim{{
			Text:  "Craig lives in the UK.",
			Cites: []reasoning.FragmentRef{{Shard: "people", Seq: v1.Seq, Claim: reasoning.ClaimAt(0)}},
		}},
	})
	if err != nil || gaPast.Ungrounded || !strings.HasPrefix(gaPast.ReceiptToken, "nektarr1.") {
		t.Fatalf("expected valid historical receipt at anchor/0, got err=%v res=%+v", err, gaPast)
	}
	_ = v2

	// UC19: Private Level-3 CLKA fragment leaks zero assertion metadata in SQLite, blocks Level-0, opens for Level-3.
	priv, err := svc.Remember(ctx, RememberInput{
		Shard:      "treasury",
		Level:      3,
		Public:     false,
		AutoAnchor: true,
		Claims: []ClaimSpec{{
			Text: "Treasury cold key resides in Zurich vault.",
			Assertion: &protocol.CanonicalAssertion{
				Subject:    "Treasury cold key",
				Predicate:  "resides_in",
				Object:     "Zurich vault",
				ObjectType: "location",
			},
		}},
	})
	if err != nil {
		t.Fatalf("Remember private Level-3: %v", err)
	}
	rows, err := svc.DB().ListFragmentClaims("treasury", priv.Seq)
	if err != nil || len(rows) != 1 {
		t.Fatalf("ListFragmentClaims treasury: err=%v rows=%+v", err, rows)
	}
	if rows[0].AssertionJSON != "" || rows[0].AssertionHash != "" || rows[0].SubjectNorm != "" || rows[0].PredicateNorm != "" || rows[0].ObjectType != "" {
		t.Fatalf("PRIVACY LEAK: encrypted CLKA row leaked assertion columns in SQLite: %+v", rows[0])
	}
	lvl0Items, err := svc.Recall(ctx, RecallInput{
		Shard:     "treasury",
		Query:     "Zurich",
		Principal: policy.Principal{Type: "Agent", ID: "guest", Level: 0},
	})
	if err != nil || len(lvl0Items) != 0 {
		t.Fatalf("Level-0 caller should see 0 Level-3 items, got err=%v items=%+v", err, lvl0Items)
	}
	lvl3Items, err := svc.Recall(ctx, RecallInput{
		Shard:     "treasury",
		Query:     "Zurich",
		Principal: policy.Principal{Type: "Agent", ID: "exec", Level: 3},
	})
	if err != nil || len(lvl3Items) != 1 || len(lvl3Items[0].Claims) != 1 {
		t.Fatalf("Level-3 caller expected decrypted claim in RAM, got err=%v items=%+v", err, lvl3Items)
	}
	if !strings.Contains(lvl3Items[0].Text, "Zurich vault") {
		t.Fatalf("Level-3 decrypted text = %q, want Zurich vault", lvl3Items[0].Text)
	}

	// UC20: Right-to-Forget purges fragment_claims assertion rows and refuses subsequent recall.
	pii, err := svc.Remember(ctx, RememberInput{
		Shard:      "crm",
		Text:       "Customer #9912 phone is +41-44-555-0199.",
		Public:     true,
		AutoAnchor: true,
	})
	if err != nil {
		t.Fatalf("Remember crm: %v", err)
	}
	if err := svc.Forget(ctx, "crm", pii.Seq); err != nil {
		t.Fatalf("Forget crm: %v", err)
	}
	afterRows, err := svc.DB().ListFragmentClaims("crm", pii.Seq)
	if err != nil || len(afterRows) != 0 {
		t.Fatalf("expected 0 fragment_claims rows after Forget, got err=%v rows=%+v", err, afterRows)
	}
	afterRecall, _ := svc.Recall(ctx, RecallInput{Shard: "crm", Query: "9912"})
	if len(afterRecall) != 0 {
		t.Fatalf("expected 0 recalled fragments after Forget, got %+v", afterRecall)
	}
}
