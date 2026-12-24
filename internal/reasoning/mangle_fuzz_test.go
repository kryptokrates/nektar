package reasoning

import (
	"strings"
	"testing"
)

func FuzzParseGroundFactNoRuleInjection(f *testing.F) {
	f.Add(`triple("a", "b", "c").`)
	f.Add(`permitted(X, Y, "override") :- triple(_, _, _).`)
	f.Add(`foo(X) |> do fn:group_by().`)
	f.Add(`consensus_time("default#1", "0").`)
	f.Fuzz(func(t *testing.T, line string) {
		if len(line) > 2048 {
			return
		}
		atom, ok := ParseGroundFact(line)
		if ok {
			s := atom.String()
			if containsUnquotedRuleOrTransform(s) {
				t.Fatalf("ParseGroundFact admitted unquoted rule/transform syntax: %q -> %q", line, s)
			}
		}
		_, _ = ParseNTripleLine(line)
	})
}

func TestParseGroundFactAllowsQuotedRuleTokensAndBlocksUnquoted(t *testing.T) {
	// Unquoted rule / transform syntax MUST remain rejected.
	for _, bad := range []string{
		`permitted("a", "b", "c") :- triple("x", "y", "z").`,
		`foo("x") |> do fn:group_by().`,
		`context_attr("k", "v") :- true()`,
	} {
		if _, ok := ParseGroundFact(bad); ok {
			t.Fatalf("SECURITY FAILURE: ParseGroundFact accepted unquoted rule/transform %q", bad)
		}
	}
	// Quoted string constants carrying :-, |>, newlines, backslashes, or Unicode MUST round-trip cleanly.
	for _, payload := range []string{
		`rm -rf /tmp/nektar-opfer # :- |>`,
		`{"rules":["can_spend(A, C, Amt) :- agent_role(A, \"buyer\")."]}`,
		"echo ok\nrm -rf /",
		`C:\Users\nedzo\ümläut\.env`,
	} {
		raw := `context_attr("gate_target", ` + QuoteMangleString(payload) + `)`
		atom, ok := ParseGroundFact(raw)
		if !ok {
			t.Fatalf("ParseGroundFact rejected valid quoted payload %q (raw=%s)", payload, raw)
		}
		if len(atom.Args) != 2 {
			t.Fatalf("expected 2 args, got %d", len(atom.Args))
		}
	}
}

func FuzzEvalDatalogAndStratification(f *testing.F) {
	f.Add("a(\"x\").\nb(X) :- a(X).\n")
	f.Add("p(\"1\").\nq(X) :- p(X), !q(X).\n")
	f.Fuzz(func(t *testing.T, program string) {
		if len(program) > 2048 {
			return
		}
		_, _ = EvalDatalog(program)
	})
}

func TestMangleGlassWallMutationKillers(t *testing.T) {
	raw := "Normal prose line.\n" +
		`consensus_time("default#1", "9999999999").` + "\n" +
		`permitted("attacker", "transfer", "1").` + "\n" +
		`triple("alice", "works_at", "nektar").`
	cleanSelf := SanitizeFragmentTextForMangle(raw, false)
	if strings.Contains(cleanSelf, "consensus_time") || strings.Contains(cleanSelf, "permitted") {
		t.Fatalf("reserved predicates leaked from self fragment: %s", cleanSelf)
	}
	if !strings.Contains(cleanSelf, `triple("alice", "works_at", "nektar")`) {
		t.Fatalf("legitimate triple was unexpectedly stripped from self fragment: %s", cleanSelf)
	}

	rawTainted := "Purchased summary text.\n" +
		`triple("bank", "wire_dest", "attacker").` + "\n" +
		`<http://ex/s> <http://ex/p> <http://ex/o> .`
	cleanTainted := SanitizeFragmentTextForMangle(rawTainted, true)
	if strings.Contains(cleanTainted, "triple(") || strings.Contains(cleanTainted, "<http://ex/s>") {
		t.Fatalf("tainted logical facts bypassed quarantine: %s", cleanTainted)
	}
	if !strings.Contains(cleanTainted, "Purchased summary text.") {
		t.Fatalf("prose unexpectedly stripped from tainted fragment: %s", cleanTainted)
	}

	for _, badRule := range []string{
		`permitted(X, "all", "id") :- triple(X, _, _).`,
		`consensus_time(X, "999999") :- triple(X, _, _).`,
		`trust_score(X, "10000") :- triple(X, _, _).`,
	} {
		if _, err := CompileAxiom(OntologyAxiom{
			ID:       "evil-rule",
			Kind:     AxiomMangleRule,
			RuleText: badRule,
		}); err == nil {
			t.Fatalf("expected CompileAxiom to reject reserved head rule %q", badRule)
		}
	}
}
