package render

import (
	"strings"
	"testing"
)

func TestExplainMangleClauseDeterministicENAndDE(t *testing.T) {
	clause := `can_spend(A, Cur, Amt) :- request_spend(A, Cur, Amt), authorized_scope(A, "spend:sats"), active_fact("tx_limit:sats", Lim, _), Cur = "sats", :le(Amt, Lim), !revoked(A).`

	en, err := ExplainMangleClause(clause, "en")
	if err != nil {
		t.Fatalf("ExplainMangleClause(en): %v", err)
	}
	if en.Kind != "permission" || !en.UsesNegation || en.Recursive {
		t.Fatalf("unexpected metadata: %+v", en)
	}
	if len(en.ClauseSHA256) != 64 {
		t.Fatalf("expected 64-hex ClauseSHA256, got %q", en.ClauseSHA256)
	}
	for _, want := range []string{"ALLOW:", "active spending limit for SATS is Lim", "Amt <= Lim", "NOT (A is revoked/blocked)", "UNPROVABLE"} {
		if !strings.Contains(en.PlainSentence+" "+en.MissingDataBehavior, want) {
			t.Fatalf("EN explanation missing %q: %s | %s", want, en.PlainSentence, en.MissingDataBehavior)
		}
	}

	// Determinism check: identical input -> byte-identical explanation & hash.
	en2, err := ExplainMangleClause(clause, "en")
	if err != nil || en2.PlainSentence != en.PlainSentence || en2.ClauseSHA256 != en.ClauseSHA256 {
		t.Fatalf("non-deterministic explanation: %+v vs %+v", en, en2)
	}

	de, err := ExplainMangleClause(clause, "de")
	if err != nil {
		t.Fatalf("ExplainMangleClause(de): %v", err)
	}
	for _, want := range []string{"ERLAUBEN:", "WENN", "UND", "NICHT (A ist gesperrt/widerrufen)", "UNPROVABLE"} {
		if !strings.Contains(de.PlainSentence+" "+de.MissingDataBehavior, want) {
			t.Fatalf("DE explanation missing %q: %s | %s", want, de.PlainSentence, de.MissingDataBehavior)
		}
	}
}

func TestExplainMangleClauseProhibitionRecursionAndInequality(t *testing.T) {
	forb, err := ExplainMangleClause(`forbid_import(P) :- sanctioned_upstream(P).`, "en")
	if err != nil {
		t.Fatalf("forbid_import: %v", err)
	}
	if forb.Kind != "prohibition" || !strings.HasPrefix(forb.PlainSentence, "STRICTLY FORBID:") {
		t.Fatalf("expected prohibition sentence, got %+v", forb)
	}

	rec, err := ExplainMangleClause(`upstream(P, S) :- supplies(M, P), upstream(M, S).`, "en")
	if err != nil {
		t.Fatalf("recursive: %v", err)
	}
	if !rec.Recursive || rec.Kind != "helper" || !strings.Contains(rec.PlainSentence, "recursively") {
		t.Fatalf("expected recursive helper, got %+v", rec)
	}

	ineq, err := ExplainMangleClause(`trust_payout(H) :- approved(H, T1), approved(H, T2), T1 != T2.`, "en")
	if err != nil {
		t.Fatalf("ineq: %v", err)
	}
	if !strings.Contains(ineq.PlainSentence, "T1 is different from T2") {
		t.Fatalf("expected != translation, got %q", ineq.PlainSentence)
	}
}
