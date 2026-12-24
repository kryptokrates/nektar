package reasoning

import (
	"strings"
	"testing"

	"github.com/kryptokrates/nektar-core/protocol"
)

func TestR3PredicateSchemaDeterministicallyRejectsTypeMismatch(t *testing.T) {
	schemas := []string{
		FormatPredicateSchemaAtom("favourite_phone", "person", "smartphone"),
		FormatPredicateSchemaAtom("favourite_car", "person", "vehicle"),
	}
	validAssertion := protocol.NormalizeAssertion(protocol.CanonicalAssertion{
		ID:          "A042",
		Subject:     "Alice",
		SubjectType: "person",
		Predicate:   "favourite_phone",
		Object:      "iPhone 17",
		ObjectType:  "smartphone",
		Polarity:    "affirmative",
		EvidenceRef: "E042",
	})
	factsValid := append([]string(nil), schemas...)
	factsValid = append(factsValid, validAssertion.ToMangleAtoms()...)
	if violations, err := ValidateAssertionSchemas(factsValid, nil); err != nil || len(violations) > 0 {
		t.Fatalf("expected valid assertion to satisfy schema, got err=%v violations=%v", err, violations)
	}

	// Adversarial swap: favourite_car(Alice, iPhone 17) where iPhone 17 has ObjectType="smartphone" != "vehicle"!
	badAssertion := protocol.NormalizeAssertion(protocol.CanonicalAssertion{
		ID:          "A043",
		Subject:     "Alice",
		SubjectType: "person",
		Predicate:   "favourite_car",
		Object:      "iPhone 17",
		ObjectType:  "smartphone",
		Polarity:    "affirmative",
		EvidenceRef: "E042",
	})
	factsBad := append([]string(nil), schemas...)
	factsBad = append(factsBad, badAssertion.ToMangleAtoms()...)
	violations, err := ValidateAssertionSchemas(factsBad, nil)
	if err != nil {
		t.Fatalf("ValidateAssertionSchemas(bad): %v", err)
	}
	if len(violations) == 0 || !strings.Contains(violations[0], "smartphone") || !strings.Contains(violations[0], "vehicle") {
		t.Fatalf("expected deterministic schema_violation(smartphone != vehicle), got %v", violations)
	}
}

func TestR3MonotonicEpochRevisionAndRetractionWithProof(t *testing.T) {
	rules := make([]CommittedRule, 0, len(BuiltinRevisionRules()))
	for i, r := range BuiltinRevisionRules() {
		ref := FragmentRef{Shard: "__rules__", Seq: int64(i + 1)}
		rules = append(rules, CommittedRule{RuleText: r, RuleHash: ComputeRuleHash(r), Ref: &ref})
	}

	// Snapshot at epoch 1: tx_limit:eur = 5000 -> active_fact("tx_limit:eur", 5000, 1) PROVEN!
	ep1Facts := []CommittedFact{
		{Atom: FormatAssertedFactAtom("tx_limit:eur", 5000, 1), Ref: FragmentRef{Shard: "law", Seq: 1}, HDP: "h1"},
	}
	step1, ok1, err := EntailsWithProof(ep1Facts, rules, `active_fact("tx_limit:eur", 5000, 1)`)
	if err != nil || !ok1 || step1 == nil {
		t.Fatalf("expected active_fact at epoch 1, got step=%v ok=%v err=%v", step1, ok1, err)
	}

	// Snapshot at epoch 2: revised to 2000 -> epoch 1 MUST become UNPROVABLE, epoch 2 PROVEN!
	ep2Facts := append(append([]CommittedFact(nil), ep1Facts...),
		CommittedFact{Atom: FormatAssertedFactAtom("tx_limit:eur", 2000, 2), Ref: FragmentRef{Shard: "law", Seq: 2}, HDP: "h2"},
	)
	if _, stillActive, err := EntailsWithProof(ep2Facts, rules, `active_fact("tx_limit:eur", 5000, 1)`); err != nil || stillActive {
		t.Fatalf("expected superseded epoch 1 fact to be inactive, got ok=%v err=%v", stillActive, err)
	}
	step2, ok2, err := EntailsWithProof(ep2Facts, rules, `active_fact("tx_limit:eur", 2000, 2)`)
	if err != nil || !ok2 || step2 == nil {
		t.Fatalf("expected active_fact at epoch 2, got step=%v ok=%v err=%v", step2, ok2, err)
	}

	// Snapshot at epoch 3: non-destructive tombstone retracted_key("tx_limit:eur", 3) -> epoch 2 ALSO inactive!
	ep3Facts := append(append([]CommittedFact(nil), ep2Facts...),
		CommittedFact{Atom: FormatRetractedKeyAtom("tx_limit:eur", 3), Ref: FragmentRef{Shard: "law", Seq: 3}, HDP: "h3"},
	)
	if _, stillActive, err := EntailsWithProof(ep3Facts, rules, `active_fact("tx_limit:eur", 2000, 2)`); err != nil || stillActive {
		t.Fatalf("expected retracted key at epoch 3 to deactivate epoch 2, got ok=%v err=%v", stillActive, err)
	}
}
