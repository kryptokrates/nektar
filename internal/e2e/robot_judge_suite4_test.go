package e2e_test

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/kryptokrates/nektar-core/protocol"
	"github.com/kryptokrates/nektar/internal/judge"
	"github.com/kryptokrates/nektar/internal/reasoning"
	"github.com/kryptokrates/nektar/internal/render"
	"github.com/kryptokrates/nektar/internal/verifycore"
)

// Flagship Suite 4 — Typed CanonicalAssertions & Output-as-a-Compiler Tamper Rejection.
func TestSuite4TypedAssertionsOutputCompilerAndVerdictStore(t *testing.T) {
	ctx := context.Background()
	svc, _ := newRobotJudgeNode(t)

	// 1. Register strict predicate schemas at L0: favourite_phone(person, smartphone) & favourite_car(person, vehicle).
	if _, err := svc.AssertFact(ctx, judge.AssertFactInput{
		Shard: "catalog", Tier: 0,
		Atoms: []string{
			reasoning.FormatPredicateSchemaAtom("favourite_phone", "person", "smartphone"),
			reasoning.FormatPredicateSchemaAtom("favourite_car", "person", "vehicle"),
		},
	}); err != nil {
		t.Fatalf("AssertFact(schemas): %v", err)
	}

	// Valid typed CanonicalAssertion commits cleanly.
	if _, err := svc.AssertFact(ctx, judge.AssertFactInput{
		Shard: "catalog", Tier: 25,
		Assertions: []protocol.CanonicalAssertion{{
			ID:          "A042",
			Subject:     "Alice",
			SubjectType: "person",
			Predicate:   "favourite_phone",
			Object:      "iPhone 17",
			ObjectType:  "smartphone",
			Polarity:    "affirmative",
			EvidenceRef: "E042",
		}},
	}); err != nil {
		t.Fatalf("AssertFact(valid CanonicalAssertion): %v", err)
	}

	// Deterministic schema mismatch: favourite_car(Alice, iPhone 17) where smartphone != vehicle MUST fail closed!
	if _, err := svc.AssertFact(ctx, judge.AssertFactInput{
		Shard: "catalog", Tier: 25,
		Assertions: []protocol.CanonicalAssertion{{
			ID:          "A043",
			Subject:     "Alice",
			SubjectType: "person",
			Predicate:   "favourite_car",
			Object:      "iPhone 17",
			ObjectType:  "smartphone",
			Polarity:    "affirmative",
			EvidenceRef: "E042",
		}},
	}); err == nil || !strings.Contains(err.Error(), "schema_violation") {
		t.Fatalf("expected deterministic schema_violation for smartphone != vehicle, got err=%v", err)
	}

	// Anchor catalog on BSV testchain so offline SPV proofs bind every assertion.
	if _, err := svc.AnchorShard(ctx, "catalog"); err != nil {
		t.Fatalf("AnchorShard(catalog): %v", err)
	}

	// 2. Output-as-a-Compiler happy path inside Service.Adjudicate -> verified offline in AuditBundle!
	goodPlan := &render.PresentationPlan{
		Sections: []render.PlanSection{{
			Heading: "Device Preference",
			Blocks: []render.PlanBlock{
				{Kind: "transition", Text: "Based on the verified record:"},
				{Kind: "assertion", AssertionID: "A042", TemplateID: "en.possessive_pref.v1"},
			},
		}},
	}
	resGood, err := svc.Adjudicate(ctx, judge.AdjudicateInput{
		Shard:            "catalog",
		QueryAtom:        `favourite_phone("Alice", "iPhone 17")`,
		PresentationPlan: goodPlan,
	})
	if err != nil || resGood.Verdict != protocol.VerdictProven || resGood.CompiledOutput == nil {
		t.Fatalf("Adjudicate(goodPlan) failed: res=%+v err=%v", resGood, err)
	}
	if resGood.CompiledOutput.Mode != render.ModeSlotCompiled ||
		!strings.Contains(resGood.CompiledOutput.RenderedText, "Alice's favourite phone is the iPhone 17. [E042]") {
		t.Fatalf("unexpected compiled output: %+v", resGood.CompiledOutput)
	}
	verGood, err := verifycore.VerifyAuditBundle(ctx, resGood.Bundle, verifycore.AuditVerifyOptions{OfflineStructural: true})
	if err != nil || !verGood.OK || !verGood.CompiledOutputVerified {
		t.Fatalf("VerifyAuditBundle(CompiledOutput) failed: ver=%+v err=%v", verGood, err)
	}

	// Optionally emit sample receipt when NEKTAR_WRITE_SAMPLE_RECEIPT is set.
	if outPath := strings.TrimSpace(os.Getenv("NEKTAR_WRITE_SAMPLE_RECEIPT")); outPath != "" {
		raw, _ := json.MarshalIndent(resGood.Bundle, "", "  ")
		_ = os.WriteFile(filepath.Clean(outPath), raw, 0o600)
	}

	// 3. Adversarial LLM PresentationPlan injecting negation ("However, Alice actually hates this:") -> DETERMINISTIC FALLBACK!
	resEvil, err := svc.Adjudicate(ctx, judge.AdjudicateInput{
		Shard:     "catalog",
		QueryAtom: `favourite_phone("Alice", "iPhone 17")`,
		PresentationPlan: &render.PresentationPlan{
			Sections: []render.PlanSection{{
				Blocks: []render.PlanBlock{
					{Kind: "transition", Text: "However, Alice actually hates this:"},
					{Kind: "assertion", AssertionID: "A042", TemplateID: "en.possessive_pref.v1"},
				},
			}},
		},
	})
	if err != nil || resEvil.CompiledOutput == nil || resEvil.CompiledOutput.Mode != render.ModeDeterministicFallback {
		t.Fatalf("SECURITY FAILURE: adversarial LLM plan did not trigger deterministic fallback! out=%+v err=%v", resEvil, err)
	}
	if strings.Contains(resEvil.CompiledOutput.RenderedText, "hates") {
		t.Fatalf("SECURITY FAILURE: adversarial text leaked: %q", resEvil.CompiledOutput.RenderedText)
	}

	// 4. Tampering a verified_fact span inside .receipt.json -> VerifyAuditBundle FAILS CLOSED!
	tampered := *resGood.Bundle
	cpComp := *resGood.Bundle.CompiledOutput
	cpComp.Spans = append([]render.CompiledSpan(nil), resGood.Bundle.CompiledOutput.Spans...)
	cpComp.Spans[2].Text = "Alice's favourite car is the iPhone 17. [E042]"
	cpComp.RenderedText = strings.Replace(cpComp.RenderedText, "phone", "car", 1)
	cpComp.OutputDigest = render.ComputeCompiledOutputDigest(cpComp)
	tampered.CompiledOutput = &cpComp
	tampered.BundleHash, _ = verifycore.ComputeAuditBundleHash(tampered)
	if badVer, _ := verifycore.VerifyAuditBundle(ctx, &tampered, verifycore.AuditVerifyOptions{OfflineStructural: true}); badVer != nil && badVer.OK {
		t.Fatal("SECURITY FAILURE: VerifyAuditBundle accepted tampered CompiledOutput span!")
	}
}
