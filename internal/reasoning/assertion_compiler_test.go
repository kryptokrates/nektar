package reasoning

import (
	"strings"
	"testing"
)

func TestAssertionCompilerAndQuestionConstraints(t *testing.T) {
	t.Run("uc01_phone_vs_car_type_gate", func(t *testing.T) {
		a, ok := CompileClaimAssertion(0, "Samsung is my favorite phone.")
		if !ok || a == nil {
			t.Fatalf("expected structured assertion")
		}
		if a.Subject != "user" || a.Predicate != "favorite_phone" || a.Object != "Samsung" || a.ObjectType != "smartphone" {
			t.Fatalf("unexpected assertion: %+v", a)
		}
		qcCar := ParseQuestionConstraint("What is my favorite car?")
		if sat, reason := AssertionSatisfiesQuestion(qcCar, *a); sat {
			t.Fatalf("expected car question to fail smartphone assertion, got sat=true")
		} else if !strings.Contains(reason, "predicate_mismatch") && !strings.Contains(reason, "type_mismatch") {
			t.Fatalf("unexpected mismatch reason: %s", reason)
		}
		qcPhone := ParseQuestionConstraint("What is my afvorite phone?")
		if sat, reason := AssertionSatisfiesQuestion(qcPhone, *a); !sat {
			t.Fatalf("expected phone question (with typo) to satisfy smartphone assertion, got reason=%s", reason)
		}
		if got := RenderCanonicalAssertion(*a, "possessive"); got != "Your favorite phone is Samsung." {
			t.Fatalf("unexpected render: %q", got)
		}
	})

	t.Run("uc02_alice_iphone17_canonical", func(t *testing.T) {
		a, ok := CompileClaimAssertion(0, "Alice's favourite phone is the iPhone 17.")
		if !ok || a == nil || a.Subject != "Alice" || a.Predicate != "favorite_phone" || a.Object != "iPhone 17" || a.ObjectType != "smartphone" {
			t.Fatalf("unexpected Alice assertion: %+v", a)
		}
		qc := ParseQuestionConstraint("What phone does Alice prefer?")
		if sat, reason := AssertionSatisfiesQuestion(qc, *a); !sat {
			t.Fatalf("expected prefer question to match Alice assertion: %s", reason)
		}
		if got := RenderCanonicalAssertion(*a, "possessive"); got != "Alice's favorite phone is iPhone 17." {
			t.Fatalf("unexpected render: %q", got)
		}
	})

	t.Run("uc03_postgres_vs_mysql_port", func(t *testing.T) {
		a, ok := CompileClaimAssertion(0, "Primary Postgres runs on port 5432.")
		if !ok || a == nil || a.ObjectType != "port" {
			t.Fatalf("unexpected port assertion: %+v", a)
		}
		if sat, _ := AssertionSatisfiesQuestion(ParseQuestionConstraint("What port does MySQL run on?"), *a); sat {
			t.Fatalf("expected MySQL query to reject Primary Postgres assertion")
		}
		if sat, reason := AssertionSatisfiesQuestion(ParseQuestionConstraint("What port does Primary Postgres run on?"), *a); !sat {
			t.Fatalf("expected Primary Postgres query to match: %s", reason)
		}
	})

	t.Run("uc04_refund_vs_bonus", func(t *testing.T) {
		a, ok := CompileClaimAssertion(0, "Customer #4821 approved for $500 refund.")
		if !ok || a == nil || a.Predicate != "approved_for_refund" || a.ObjectType != "currency_amount" {
			t.Fatalf("unexpected refund assertion: %+v", a)
		}
		if sat, _ := AssertionSatisfiesQuestion(ParseQuestionConstraint("Was Customer #4821 approved for a $500 bonus?"), *a); sat {
			t.Fatalf("expected bonus query to reject refund assertion")
		}
		if sat, reason := AssertionSatisfiesQuestion(ParseQuestionConstraint("Was Customer #4821 approved for a refund?"), *a); !sat {
			t.Fatalf("expected refund query to match: %s", reason)
		}
	})

	t.Run("uc05_german_lieblingshandy_vs_lieblingsauto", func(t *testing.T) {
		a, ok := CompileClaimAssertion(0, "Mein Lieblingshandy ist Samsung.")
		if !ok || a == nil || a.Predicate != "favorite_phone" || a.ObjectType != "smartphone" {
			t.Fatalf("unexpected DE assertion: %+v", a)
		}
		if sat, _ := AssertionSatisfiesQuestion(ParseQuestionConstraint("Was ist mein Lieblingsauto?"), *a); sat {
			t.Fatalf("expected Lieblingsauto query to reject Lieblingshandy assertion")
		}
		if sat, reason := AssertionSatisfiesQuestion(ParseQuestionConstraint("Was ist mein Lieblingshandy?"), *a); !sat {
			t.Fatalf("expected Lieblingshandy query to match: %s", reason)
		}
	})

	t.Run("uc09_10_11_12_13_14_qualifiers_modality_polarity_direction", func(t *testing.T) {
		// UC 09: Temporal window
		a9, ok := CompileClaimAssertion(0, "Vendor token active until 2026-06-30.")
		if !ok || a9.Temporal != "until 2026-06-30" {
			t.Fatalf("expected temporal qualifier, got %+v", a9)
		}
		if got := RenderCanonicalAssertion(*a9, ""); !strings.Contains(got, "until 2026-06-30") {
			t.Fatalf("rendered assertion dropped temporal window: %q", got)
		}

		// UC 10: Unless disputed
		a10, ok := CompileClaimAssertion(0, "Customer #4821 approved for $500 refund unless disputed.")
		if !ok || lookupQualifier(a10.Qualifiers, "unless") != "disputed" {
			t.Fatalf("expected unless=disputed qualifier, got %+v", a10)
		}
		if got := RenderCanonicalAssertion(*a10, ""); !strings.Contains(got, "unless disputed") {
			t.Fatalf("rendered assertion dropped unless qualifier: %q", got)
		}

		// UC 11: Deontic obligation
		a11, ok := CompileClaimAssertion(0, "Primary node must drain connections for 15s.")
		if !ok || a11.Deontic != "obligation" || a11.Object != "15s" {
			t.Fatalf("expected obligation + 15s, got %+v", a11)
		}
		if got := RenderCanonicalAssertion(*a11, ""); got != "Primary node must drain connections for 15s." {
			t.Fatalf("unexpected deontic render: %q", got)
		}

		// UC 12: Negative polarity
		a12, ok := CompileClaimAssertion(0, "Legacy API v1 is not enabled in production.")
		if !ok || a12.Polarity != "negative" {
			t.Fatalf("expected negative polarity, got %+v", a12)
		}
		if got := RenderCanonicalAssertion(*a12, ""); got != "Legacy API v1 is not enabled in production." {
			t.Fatalf("unexpected negative render: %q", got)
		}

		// UC 13: Directional debt
		a13, ok := CompileClaimAssertion(0, "Alice owes Bob $500 for consulting.")
		if !ok || lookupQualifier(a13.Qualifiers, "recipient") != "Bob" {
			t.Fatalf("expected recipient=Bob, got %+v", a13)
		}
		if sat, _ := AssertionSatisfiesQuestion(ParseQuestionConstraint("Who owes Alice $500?"), *a13); sat {
			t.Fatalf("expected reversed debt direction to fail")
		}
		if sat, reason := AssertionSatisfiesQuestion(ParseQuestionConstraint("How much does Alice owe Bob?"), *a13); !sat {
			t.Fatalf("expected forward debt direction to pass: %s", reason)
		}

		// UC 14: Universal quantifier
		a14, ok := CompileClaimAssertion(0, "All production keys rotate every 90 days.")
		if !ok || a14.Quantifier != "universal" {
			t.Fatalf("expected universal quantifier, got %+v", a14)
		}
		if got := RenderCanonicalAssertion(*a14, ""); got != "All production keys rotate every 90 days." {
			t.Fatalf("unexpected quantifier render: %q", got)
		}
	})

	t.Run("uc17_complex_procedural_prose_returns_nil", func(t *testing.T) {
		a, ok := CompileClaimAssertion(0, "When migrating WAL checkpoints under Windows NTFS locks, close temporary handles before os.Rename to avoid ERROR_SHARING_VIOLATION.")
		if ok || a != nil {
			t.Fatalf("expected complex procedural paragraph to stay unstructured prose, got %+v", a)
		}
	})
}
