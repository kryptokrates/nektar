package render

import (
	"encoding/hex"
	"strings"
	"testing"
	"unicode"

	ec "github.com/bsv-blockchain/go-sdk/primitives/ec"
	"github.com/kryptokrates/nektar/internal/reasoning"

	"github.com/kryptokrates/nektar-core/protocol"
)

func TestValidateTransitionTextAdversarialCorpus(t *testing.T) {
	valid := []string{
		"Based on the verified record:",
		"From the committed law book.",
		"Device Preference",
		"Compliance Finding",
		"Financial Limits and Policy",
		"Therefore:",
	}
	for _, s := range valid {
		if err := ValidateTransitionText(s); err != nil {
			t.Fatalf("expected valid transition %q to pass, got %v", s, err)
		}
	}

	invalid := []string{
		"",
		"   ",
		strings.Repeat("a", maxTransitionBytes+1),
		"Approved for 5000 CHF",
		"Budget is 100",
		"Device Preference [E001]",
		"Template {subject}",
		"Control\x00Byte",
		"Line\nBreak",
		"Alice transferred ownership to Bob",
		"Not approved",
		"Never allow this",
		"Device Preference Policy Compliance Audit Extra",
		"Devіce Preference", // Cyrillic 'і' homoglyph
	}
	for _, s := range invalid {
		if err := ValidateTransitionText(s); err == nil {
			t.Fatalf("SECURITY FAILURE: adversarial transition %q was accepted!", s)
		}
	}
}

func TestValidateAssertionTemporalWindowAndCompileEdgeCases(t *testing.T) {
	reg := DefaultRegistry()
	a := protocol.NormalizeAssertion(protocol.CanonicalAssertion{
		ID:          "A100",
		Subject:     "Alice",
		SubjectType: "person",
		Predicate:   "favourite_phone",
		Object:      "Pixel 10",
		ObjectType:  "smartphone",
		Polarity:    "affirmative",
		ValidFromMS: 1000,
		ValidToMS:   2000,
		EvidenceRef: "E100",
	})
	if err := ValidateAssertionTemporalWindow(a, 0); err != nil {
		t.Fatalf("consensusTimeMS=0 should bypass check, got %v", err)
	}
	if err := ValidateAssertionTemporalWindow(a, 1500); err != nil {
		t.Fatalf("in-window consensusTimeMS rejected: %v", err)
	}
	if err := ValidateAssertionTemporalWindow(a, 999); err == nil {
		t.Fatal("expected pre-ValidFromMS assertion to fail")
	}
	if err := ValidateAssertionTemporalWindow(a, 2001); err == nil {
		t.Fatal("expected post-ValidToMS assertion to fail")
	}

	// Nil / empty / hallucinated-ID / omitted-assertion plans MUST deterministically fall back.
	proven := []protocol.CanonicalAssertion{a}
	for name, plan := range map[string]*PresentationPlan{
		"nil-plan":   nil,
		"empty-plan": {},
		"hallucinated-id": {
			Sections: []PlanSection{{
				Blocks: []PlanBlock{{Kind: "assertion", AssertionID: "FAKE-999", TemplateID: "en.possessive_pref.v1"}},
			}},
		},
		"omitted-all-facts": {
			Sections: []PlanSection{{
				Heading: "Summary",
				Blocks:  []PlanBlock{{Kind: "transition", Text: "Verified record:"}},
			}},
		},
		"unknown-block-kind": {
			Sections: []PlanSection{{
				Blocks: []PlanBlock{{Kind: "raw_html", Text: "<script>alert(1)</script>"}},
			}},
		},
		"bad-heading": {
			Sections: []PlanSection{{
				Heading: "Secret 999 Injection",
				Blocks:  []PlanBlock{{Kind: "assertion", AssertionID: "A100", TemplateID: "en.possessive_pref.v1"}},
			}},
		},
	} {
		out := CompilePresentation(proven, plan, reg, 1500)
		if out.Mode != ModeDeterministicFallback {
			t.Fatalf("%s: expected deterministic_fallback, got %s", name, out.Mode)
		}
		if err := VerifyCompiledOutput(out, proven, reg); err != nil {
			t.Fatalf("%s: fallback output failed VerifyCompiledOutput: %v", name, err)
		}
	}
}

func TestOutputDAGBuildSignVerifyAndTamperMatrix(t *testing.T) {
	priv, err := ec.NewPrivateKey()
	if err != nil {
		t.Fatal(err)
	}
	pubHex := hex.EncodeToString(priv.PubKey().Compressed())

	atom, ok := GroundAtomToAssertion(`can_spend("agent-1", "eur", 4500)`, "E-1")
	if !ok || atom.Predicate != "can_spend" || atom.Subject != "agent-1" || !strings.Contains(atom.Object, "4500") {
		t.Fatalf("unexpected GroundAtomToAssertion: ok=%v atom=%+v", ok, atom)
	}
	if _, ok := GroundAtomToAssertion("not valid atom %%%", "E-bad"); ok {
		t.Fatal("expected invalid atom string to fail GroundAtomToAssertion")
	}

	step := &reasoning.DerivationStep{
		DerivedAtom: `can_spend("agent-1","eur",4500)`,
		RuleHash:    reasoning.ComputeRuleHash(`can_spend(A,C,Amt) :- agent_role(A,"trader").`),
		RuleText:    `can_spend(A,C,Amt) :- agent_role(A,"trader").`,
		Premises: []reasoning.DerivationNode{
			{
				Atom:    `agent_role("agent-1","trader")`,
				FactRef: &reasoning.FragmentRef{Shard: "finance", Seq: 1},
				FactHDP: strings.Repeat("a", 64),
			},
			{
				Atom:    `revoked("agent-1")`,
				Negated: true,
			},
		},
	}
	dig, err := reasoning.ComputeDerivationDigest(step)
	if err != nil {
		t.Fatal(err)
	}
	dag, err := BuildOutputDAG(step, dig)
	if err != nil || dag == nil {
		t.Fatalf("BuildOutputDAG: dag=%v err=%v", dag, err)
	}
	const tsMS int64 = 1_766_600_000_000
	dag.TimestampMS = tsMS

	out := CompilePresentation([]protocol.CanonicalAssertion{atom}, nil, DefaultRegistry(), 0)
	out.OutputDAG = dag
	out.OutputDigest = ComputeCompiledOutputDigest(out)
	signWith := func(k *ec.PrivateKey) func([]byte) ([]byte, error) {
		return func(d32 []byte) ([]byte, error) {
			sig, sErr := k.Sign(d32)
			if sErr != nil {
				return nil, sErr
			}
			return sig.Serialize(), nil
		}
	}
	if err := SignOutputDAG(dag, out.OutputDigest, tsMS, pubHex, signWith(priv)); err != nil {
		t.Fatalf("SignOutputDAG: %v", err)
	}
	if err := VerifyOutputDAGWithSigner(dag, step, out.OutputDigest, pubHex); err != nil {
		t.Fatalf("VerifyOutputDAGWithSigner(valid): %v", err)
	}
	if err := VerifyCompiledOutput(out, []protocol.CanonicalAssertion{atom}, DefaultRegistry()); err != nil {
		t.Fatalf("VerifyCompiledOutput(with signed OutputDAG): %v", err)
	}

	// Tamper 1: reversed topological edge (cycle / order violation) MUST fail.
	badOrder := *dag
	badOrder.Edges = append([]OutputDAGEdge(nil), dag.Edges...)
	if len(badOrder.Edges) > 0 {
		badOrder.Edges[0] = OutputDAGEdge{FromID: badOrder.Edges[0].ToID, ToID: badOrder.Edges[0].FromID}
		if err := VerifyOutputDAG(&badOrder, step, out.OutputDigest); err == nil {
			t.Fatal("expected reversed topological edge to fail VerifyOutputDAG")
		}
	}

	// Tamper 2: wrong outputDigest invalidates terminal ECDSA signature.
	if err := VerifyOutputDAG(dag, step, strings.Repeat("f", 64)); err == nil {
		t.Fatal("expected mismatched outputDigest to fail OutputDAG signature verification")
	}

	// Tamper 3: missing EDB leaf premise violates §18.4 completeness.
	dropped := *dag
	dropped.Nodes = nil
	for _, n := range dag.Nodes {
		if n.Kind != "edb_fact" {
			dropped.Nodes = append(dropped.Nodes, n)
		}
	}
	dropped.Edges = nil
	if err := VerifyOutputDAG(&dropped, step, out.OutputDigest); err == nil {
		t.Fatal("expected omitted EDB leaf premise to fail VerifyOutputDAG")
	}

	// Tamper 4: unsigned OutputDAG MUST fail closed (§18.5).
	unsigned := *dag
	unsigned.SignatureHex = ""
	if err := VerifyOutputDAG(&unsigned, step, out.OutputDigest); err == nil {
		t.Fatal("SECURITY FAILURE: VerifyOutputDAG accepted unsigned OutputDAG (§18.5)")
	}

	// Tamper 5: tampered TimestampMS (tau_i) MUST fail closed (§18.5).
	badTS := *dag
	badTS.TimestampMS = tsMS + 1
	if err := VerifyOutputDAG(&badTS, step, out.OutputDigest); err == nil {
		t.Fatal("SECURITY FAILURE: VerifyOutputDAG accepted altered timestampMs (§18.5)")
	}
	zeroTS := *dag
	zeroTS.TimestampMS = 0
	if err := VerifyOutputDAG(&zeroTS, step, out.OutputDigest); err == nil {
		t.Fatal("SECURITY FAILURE: VerifyOutputDAG accepted zero timestampMs (§18.5)")
	}

	// Tamper 6: rogue keypair signing OutputDAG MUST fail pinned signer verification (§18.5).
	roguePriv, err := ec.NewPrivateKey()
	if err != nil {
		t.Fatal(err)
	}
	roguePubHex := hex.EncodeToString(roguePriv.PubKey().Compressed())
	rogueDAG := *dag
	if err := SignOutputDAG(&rogueDAG, out.OutputDigest, tsMS, roguePubHex, signWith(roguePriv)); err != nil {
		t.Fatalf("SignOutputDAG(rogue): %v", err)
	}
	if err := VerifyOutputDAGWithSigner(&rogueDAG, step, out.OutputDigest, pubHex); err == nil {
		t.Fatal("SECURITY FAILURE: VerifyOutputDAGWithSigner accepted rogue signerPub (§18.5)")
	}

	// Tamper 7: non-hex 64-char CommitmentHex MUST fail strict 32-byte hex check (§18.2).
	nonHex := *dag
	nonHex.Nodes = append([]OutputDAGNode(nil), dag.Nodes...)
	nonHex.Nodes[0].CommitmentHex = strings.Repeat("z", 64)
	if err := VerifyOutputDAG(&nonHex, step, out.OutputDigest); err == nil {
		t.Fatal("SECURITY FAILURE: VerifyOutputDAG accepted non-hex 64-char commitmentHex (§18.2)")
	}

	// Tamper 8: rewired forward edge (even validly re-signed by issuer) MUST fail canonical step parity (§18.4).
	rewired := *dag
	rewired.Edges = append([]OutputDAGEdge(nil), dag.Edges...)
	rewired.Edges = append(rewired.Edges, OutputDAGEdge{FromID: dag.Nodes[0].ID, ToID: dag.TerminalNodeID})
	rewiredOut := out
	rewiredOut.OutputDAG = &rewired
	rewiredOut.OutputDigest = ComputeCompiledOutputDigest(rewiredOut)
	if err := SignOutputDAG(&rewired, rewiredOut.OutputDigest, tsMS, pubHex, signWith(priv)); err != nil {
		t.Fatalf("SignOutputDAG(rewired): %v", err)
	}
	if err := VerifyOutputDAGWithSigner(&rewired, step, rewiredOut.OutputDigest, pubHex); err == nil {
		t.Fatal("SECURITY FAILURE: VerifyOutputDAGWithSigner accepted rewired forward edge mismatching step (§18.4)")
	}
}

func FuzzValidateTransitionText(f *testing.F) {
	f.Add("Based on the verified record:")
	f.Add("Device Preference")
	f.Add("Approved for 5000 CHF")
	f.Add("However Alice hates [E01]")
	f.Add("Control\x07char")
	f.Fuzz(func(t *testing.T, text string) {
		err := ValidateTransitionText(text)
		if err != nil {
			return
		}
		clean := strings.TrimSpace(text)
		if len(clean) == 0 || len(clean) > maxTransitionBytes {
			t.Fatalf("accepted out-of-bounds transition len=%d", len(clean))
		}
		for _, r := range clean {
			if unicode.IsDigit(r) || unicode.IsControl(r) || r == '[' || r == ']' || r == '{' || r == '}' {
				t.Fatalf("SECURITY FAILURE: forbidden rune %q passed ValidateTransitionText(%q)", r, text)
			}
		}
	})
}

func FuzzCompilePresentationNeverLeaksUntrustedText(f *testing.F) {
	f.Add("Summary", "Based on the verified record:", "A042", "en.possessive_pref.v1")
	f.Add("Evil 999", "Alice owes $50000 [E99]", "FAKE", "evil.tmpl")
	f.Add("", "\x00\n", "A042", "")
	reg := DefaultRegistry()
	a := protocol.NormalizeAssertion(protocol.CanonicalAssertion{
		ID:          "A042",
		Subject:     "Alice",
		SubjectType: "person",
		Predicate:   "favourite_phone",
		Object:      "iPhone 17",
		ObjectType:  "smartphone",
		Polarity:    "affirmative",
		EvidenceRef: "E042",
	})
	proven := []protocol.CanonicalAssertion{a}

	f.Fuzz(func(t *testing.T, heading, transition, aid, tmpl string) {
		plan := &PresentationPlan{
			Sections: []PlanSection{{
				Heading: heading,
				Blocks: []PlanBlock{
					{Kind: "transition", Text: transition},
					{Kind: "assertion", AssertionID: aid, TemplateID: tmpl},
				},
			}},
		}
		out := CompilePresentation(proven, plan, reg, 1_750_000_000_000)
		if err := VerifyCompiledOutput(out, proven, reg); err != nil {
			t.Fatalf("CompilePresentation emitted output failing VerifyCompiledOutput: %v (mode=%s)", err, out.Mode)
		}
	})
}
