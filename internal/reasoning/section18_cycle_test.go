package reasoning

import (
	"strings"
	"testing"
)

func TestVerifyDerivationProofRejectsActiveBranchCycleSection18(t *testing.T) {
	r1 := `p(X) :- q(X).`
	r2 := `q(X) :- p(X).`
	h1 := ComputeRuleHash(r1)
	h2 := ComputeRuleHash(r2)
	ref := FragmentRef{Shard: "s", Seq: 1}
	hdp := strings.Repeat("a", 64)

	factVer := func(r FragmentRef, expectedHDP, atom string) error {
		return nil
	}
	ruleVer := func(_ *FragmentRef, ruleHash, _ string) error {
		return nil
	}

	// 1. Finite cyclic trace terminated by an EDB FactRef leaf: p("a") -> q("a") -> FactRef(p("a")).
	leafCycle := &DerivationStep{
		DerivedAtom: `p("a")`,
		RuleHash:    h1,
		RuleText:    r1,
		Bindings:    map[string]string{"X": `"a"`},
		Premises: []DerivationNode{{
			Atom: `q("a")`,
			Step: &DerivationStep{
				DerivedAtom: `q("a")`,
				RuleHash:    h2,
				RuleText:    r2,
				Bindings:    map[string]string{"X": `"a"`},
				Premises: []DerivationNode{{
					Atom:    `p("a")`,
					FactRef: &ref,
					FactHDP: hdp,
				}},
			},
		}},
	}
	if err := VerifyDerivationProof(leafCycle, factVer, ruleVer); err == nil || !strings.Contains(err.Error(), "cycle") {
		t.Fatalf("SECURITY FAILURE: expected §18.3 cycle error on leaf-terminated cycle, got %v", err)
	}

	// 2. Finite cyclic trace terminated by an abox:direct step: p("a") -> q("a") -> abox:direct(p("a")).
	stepCycle := &DerivationStep{
		DerivedAtom: `p("a")`,
		RuleHash:    h1,
		RuleText:    r1,
		Bindings:    map[string]string{"X": `"a"`},
		Premises: []DerivationNode{{
			Atom: `q("a")`,
			Step: &DerivationStep{
				DerivedAtom: `q("a")`,
				RuleHash:    h2,
				RuleText:    r2,
				Bindings:    map[string]string{"X": `"a"`},
				Premises: []DerivationNode{{
					Atom: `p("a")`,
					Step: &DerivationStep{
						DerivedAtom: `p("a")`,
						RuleHash:    "abox:direct",
						Premises: []DerivationNode{{
							Atom:    `p("a")`,
							FactRef: &ref,
							FactHDP: hdp,
						}},
					},
				}},
			},
		}},
	}
	if err := VerifyDerivationProof(stepCycle, factVer, ruleVer); err == nil || !strings.Contains(err.Error(), "cycle") {
		t.Fatalf("SECURITY FAILURE: expected §18.3 cycle error on step-terminated cycle, got %v", err)
	}

	// 3. Valid acyclic diamond DAG sharing the same EDB fact across two sibling branches MUST still pass!
	rLeft := `left(X) :- base(X).`
	rRight := `right(X) :- base(X).`
	rTop := `top(X) :- left(X), right(X).`
	diamond := &DerivationStep{
		DerivedAtom: `top("a")`,
		RuleHash:    ComputeRuleHash(rTop),
		RuleText:    rTop,
		Bindings:    map[string]string{"X": `"a"`},
		Premises: []DerivationNode{
			{
				Atom: `left("a")`,
				Step: &DerivationStep{
					DerivedAtom: `left("a")`,
					RuleHash:    ComputeRuleHash(rLeft),
					RuleText:    rLeft,
					Bindings:    map[string]string{"X": `"a"`},
					Premises:    []DerivationNode{{Atom: `base("a")`, FactRef: &ref, FactHDP: hdp}},
				},
			},
			{
				Atom: `right("a")`,
				Step: &DerivationStep{
					DerivedAtom: `right("a")`,
					RuleHash:    ComputeRuleHash(rRight),
					RuleText:    rRight,
					Bindings:    map[string]string{"X": `"a"`},
					Premises:    []DerivationNode{{Atom: `base("a")`, FactRef: &ref, FactHDP: hdp}},
				},
			},
		},
	}
	if err := VerifyDerivationProof(diamond, factVer, ruleVer); err != nil {
		t.Fatalf("valid acyclic diamond DAG rejected: %v", err)
	}
}
