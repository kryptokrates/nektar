package render

import (
	"strings"
	"testing"

	"github.com/kryptokrates/nektar-core/protocol"
)

func TestR4OutputAsACompilerHappyPathAdversarialFallbackAndOfflineVerify(t *testing.T) {
	reg := DefaultRegistry()
	a := protocol.NormalizeAssertion(protocol.CanonicalAssertion{
		ID:          "A042",
		Subject:     "Alice",
		SubjectType: "person",
		Predicate:   "favourite_phone",
		Object:      "iPhone 17",
		ObjectType:  "smartphone",
		Polarity:    "affirmative",
		ValidFromMS: 1_700_000_000_000,
		ValidToMS:   1_900_000_000_000,
		EvidenceRef: "E042",
	})
	proven := []protocol.CanonicalAssertion{a}

	// 1. Valid LLM PresentationPlan -> compiles deterministically & passes offline VerifyCompiledOutput!
	goodPlan := &PresentationPlan{
		Sections: []PlanSection{{
			Heading: "Device Preference",
			Blocks: []PlanBlock{
				{Kind: "transition", Text: "Based on the verified record:"},
				{Kind: "assertion", AssertionID: "A042", TemplateID: "en.possessive_pref.v1"},
			},
		}},
	}
	out := CompilePresentation(proven, goodPlan, reg, 1_750_000_000_000)
	if out.Mode != ModeSlotCompiled {
		t.Fatalf("expected slot_compiled, got %s (%s)", out.Mode, out.FallbackReason)
	}
	if !strings.Contains(out.RenderedText, "Alice's favourite phone is the iPhone 17. [E042]") {
		t.Fatalf("unexpected compiled text: %q", out.RenderedText)
	}
	if err := VerifyCompiledOutput(out, proven, reg); err != nil {
		t.Fatalf("VerifyCompiledOutput(good): %v", err)
	}

	// 2. Adversarial LLM sneaks reversal/negation into transition ("However, Alice actually hates this:") -> FALLBACK!
	badNegPlan := &PresentationPlan{
		Sections: []PlanSection{{
			Blocks: []PlanBlock{
				{Kind: "transition", Text: "However, Alice actually hates this:"},
				{Kind: "assertion", AssertionID: "A042", TemplateID: "en.possessive_pref.v1"},
			},
		}},
	}
	outNeg := CompilePresentation(proven, badNegPlan, reg, 1_750_000_000_000)
	if outNeg.Mode != ModeDeterministicFallback {
		t.Fatalf("SECURITY FAILURE: adversarial negation transition was not rejected! mode=%s", outNeg.Mode)
	}
	if !strings.Contains(outNeg.FallbackReason, "Based on the verified record:") {
		t.Fatalf("expected FallbackReason to include allowed connector examples, got %q", outNeg.FallbackReason)
	}
	if strings.Contains(outNeg.RenderedText, "hates") {
		t.Fatalf("SECURITY FAILURE: adversarial transition leaked into fallback text: %q", outNeg.RenderedText)
	}
	if err := VerifyCompiledOutput(outNeg, proven, reg); err != nil {
		t.Fatalf("VerifyCompiledOutput(fallback): %v", err)
	}

	// 3. Adversarial LLM swaps predicate template ("en.possessive_car.v1" on favourite_phone!) -> FALLBACK!
	badTmplPlan := &PresentationPlan{
		Sections: []PlanSection{{
			Blocks: []PlanBlock{
				{Kind: "assertion", AssertionID: "A042", TemplateID: "en.possessive_car.v1"},
			},
		}},
	}
	outTmpl := CompilePresentation(proven, badTmplPlan, reg, 1_750_000_000_000)
	if outTmpl.Mode != ModeDeterministicFallback || strings.Contains(outTmpl.RenderedText, "car") {
		t.Fatalf("SECURITY FAILURE: wrong-predicate template swap succeeded! out=%+v", outTmpl)
	}

	// 4. Adversarial LLM injects digits or fake citation in transition -> FALLBACK!
	badDigitPlan := &PresentationPlan{
		Sections: []PlanSection{{
			Blocks: []PlanBlock{
				{Kind: "transition", Text: "Approved for $99999 [E999]:"},
				{Kind: "assertion", AssertionID: "A042", TemplateID: "en.possessive_pref.v1"},
			},
		}},
	}
	if outDig := CompilePresentation(proven, badDigitPlan, reg, 1_750_000_000_000); outDig.Mode != ModeDeterministicFallback {
		t.Fatalf("SECURITY FAILURE: numeric/citation-spoof transition accepted! out=%+v", outDig)
	}

	// 5. Tampering verified span text after compilation -> VerifyCompiledOutput FAILS CLOSED!
	tampered := out
	tampered.Spans = append([]CompiledSpan(nil), out.Spans...)
	tampered.Spans[2].Text = "Alice's favourite car is the iPhone 17. [E042]"
	tampered.RenderedText = strings.Replace(tampered.RenderedText, "phone", "car", 1)
	tampered.OutputDigest = ComputeCompiledOutputDigest(tampered)
	if err := VerifyCompiledOutput(tampered, proven, reg); err == nil {
		t.Fatal("SECURITY FAILURE: VerifyCompiledOutput accepted tampered verified_fact span!")
	}
}
