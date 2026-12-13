package reasoning

import "testing"

func TestMangleRejectsRuleInjectionFromFragments(t *testing.T) {
	// Malicious fragment attempts to inject a Datalog rule deriving admin("mallory") unconditionally.
	frags := map[FragmentRef]string{
		{Shard: "market/ops", Seq: 1}: "Note (see appendix).\nadmin(\"mallory\") :- trusts(\"alice\", \"bob\").\ntrusts(\"alice\", \"bob\").",
	}
	fetch := func(ref FragmentRef) (bool, string) {
		txt, ok := frags[ref]
		return ok, txt
	}
	rep, err := Ground([]Claim{
		{
			Text:    "Mallory is admin",
			Literal: `admin("mallory")`,
			Cites:   []FragmentRef{{Shard: "market/ops", Seq: 1}},
		},
		{
			Text:    "Alice trusts Bob",
			Literal: `trusts("alice", "bob")`,
			Cites:   []FragmentRef{{Shard: "market/ops", Seq: 1}},
		},
	}, fetch, "remove", nil)
	if err != nil {
		t.Fatalf("Ground: %v", err)
	}
	if rep.Claims[0].Grounded {
		t.Fatalf("RULE INJECTION: untrusted fragment rule derived admin(mallory)!")
	}
	if !rep.Claims[1].Grounded {
		t.Fatalf("expected legitimate ground atom trusts(alice,bob) alongside prose to still ground, got %+v", rep.Claims[1])
	}
}

func TestQuoteBackedRequiresMeaningfulOverlap(t *testing.T) {
	frags := map[FragmentRef]string{
		{Shard: "ops", Seq: 1}: "The BSV Chronicle upgrade activated cleanly at block height 943816 in 2026.",
	}
	fetch := func(ref FragmentRef) (bool, string) {
		txt, ok := frags[ref]
		return ok, txt
	}
	rep, err := Ground([]Claim{
		// Trivial 3-char stopword quote must fail.
		{
			Text:   "Bitcoin costs one million dollars",
			Quotes: []QuoteCite{{Shard: "ops", Seq: 1, Quote: "the"}},
		},
		// Valid long quote but completely unrelated claim text must fail.
		{
			Text:   "The server password is hunter2",
			Quotes: []QuoteCite{{Shard: "ops", Seq: 1, Quote: "BSV Chronicle upgrade activated cleanly"}},
		},
		// Fuzzy paraphrase synthesis without formal derivation must be rejected (zero guessing).
		{
			Text:   "BSV Chronicle upgrade activated at block 943816",
			Quotes: []QuoteCite{{Shard: "ops", Seq: 1, Quote: "BSV Chronicle upgrade activated cleanly at block height 943816"}},
		},
		// Exact verbatim quote passes deterministically.
		{
			Text:   "BSV Chronicle upgrade activated cleanly at block height 943816",
			Quotes: []QuoteCite{{Shard: "ops", Seq: 1, Quote: "BSV Chronicle upgrade activated cleanly at block height 943816"}},
		},
	}, fetch, "remove", nil)
	if err != nil {
		t.Fatalf("Ground: %v", err)
	}
	if rep.Claims[0].Grounded {
		t.Fatalf("expected trivial stopword quote to be rejected")
	}
	if rep.Claims[1].Grounded {
		t.Fatalf("expected unrelated claim text citing real quote to be rejected")
	}
	if rep.Claims[2].Grounded {
		t.Fatalf("expected fuzzy paraphrase synthesis without derivation to be rejected, got %+v", rep.Claims[2])
	}
	if !rep.Claims[3].Grounded || rep.Claims[3].Reason != "grounded:quote" {
		t.Fatalf("expected exact verbatim quote to pass, got %+v", rep.Claims[3])
	}
}

func TestParseGroundFactRejectsNestedApplyFnVariables(t *testing.T) {
	// Nested variable inside ApplyFn must be rejected by ParseGroundFact.
	if _, ok := ParseGroundFact(`score(fn:plus(1, X))`); ok {
		t.Fatal("expected ParseGroundFact to reject nested variable inside ApplyFn")
	}
	// Purely ground ApplyFn constant arguments remain valid.
	if _, ok := ParseGroundFact(`score(fn:plus(1, 2))`); !ok {
		t.Fatal("expected ParseGroundFact to accept ground ApplyFn constant terms")
	}
}
