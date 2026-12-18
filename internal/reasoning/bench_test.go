package reasoning

import (
	"fmt"
	"sync"
	"testing"
)

func buildBenchFactsAndRules(factCount int) ([]CommittedFact, []CommittedRule, map[int][]string, []string) {
	facts := make([]CommittedFact, 0, factCount+2)
	for i := range factCount {
		agent := fmt.Sprintf("agent-%d", i)
		role := "trader"
		if i%7 == 0 {
			role = "analyst"
		}
		facts = append(facts,
			CommittedFact{
				Atom: fmt.Sprintf(`agent_role(%q, %q)`, agent, role),
				Ref:  FragmentRef{Shard: "finance", Seq: int64(i*2 + 1)},
			},
			CommittedFact{
				Atom: fmt.Sprintf(`spend_req(%q, "eur", %d)`, agent, 1000+(i%4000)),
				Ref:  FragmentRef{Shard: "finance", Seq: int64(i*2 + 2)},
			},
		)
	}
	facts = append(facts,
		CommittedFact{
			Atom: `tx_limit("eur", 5000)`,
			Ref:  FragmentRef{Shard: "finance", Seq: int64(factCount*2 + 1)},
		},
		CommittedFact{
			Atom: `revoked("agent-13")`,
			Ref:  FragmentRef{Shard: "finance", Seq: int64(factCount*2 + 2)},
		},
	)

	rawT0 := []string{
		`forbid_spend(A) :- revoked(A).`,
	}
	rawT25 := make([]string, 0, 24)
	rawT25 = append(rawT25,
		`can_spend(A, C, Amt) :- spend_req(A, C, Amt), agent_role(A, "trader"), tx_limit(C, Max), :le(Amt, Max), !revoked(A).`,
		`high_value(A, Amt) :- spend_req(A, "eur", Amt), :ge(Amt, 4000).`,
	)
	for r := range 20 {
		rawT25 = append(rawT25, fmt.Sprintf(`audit_tag_%d(A) :- agent_role(A, "trader"), !revoked(A).`, r))
	}

	rulesByTier := map[int][]string{
		0:  rawT0,
		25: rawT25,
	}
	var rules []CommittedRule
	for _, r := range BuiltinLawBookRules() {
		rules = append(rules, CommittedRule{RuleText: r, RuleHash: ComputeRuleHash(r), Level: 0})
	}
	for tier, list := range rulesByTier {
		for idx, r := range list {
			ref := FragmentRef{Shard: "finance", Seq: int64(10000 + tier*100 + idx)}
			rules = append(rules, CommittedRule{RuleText: r, Ref: &ref, RuleHash: ComputeRuleHash(r), Level: tier})
		}
	}
	goals := []string{
		`can_spend("agent-1","eur",1001)`,
		`forbid_spend("agent-1")`,
	}
	return facts, rules, rulesByTier, goals
}

func BenchmarkEntailsManyWithProof_200Facts(b *testing.B) {
	facts, rules, _, goals := buildBenchFactsAndRules(100)
	b.ReportAllocs()
	b.ResetTimer()
	for b.Loop() {
		out, err := EntailsManyWithProof(facts, rules, goals)
		if err != nil || out[goals[0]] == nil {
			b.Fatalf("unexpected result: out=%v err=%v", out, err)
		}
	}
}

func BenchmarkEntailsManyWithProof_1000Facts(b *testing.B) {
	facts, rules, _, goals := buildBenchFactsAndRules(500)
	b.ReportAllocs()
	b.ResetTimer()
	for b.Loop() {
		out, err := EntailsManyWithProof(facts, rules, goals)
		if err != nil || out[goals[0]] == nil {
			b.Fatalf("unexpected result: out=%v err=%v", out, err)
		}
	}
}

func BenchmarkEntailsPrecompiledManyWithProof_1000Facts(b *testing.B) {
	facts, rules, _, goals := buildBenchFactsAndRules(500)
	prog, err := CompileCommittedRules(rules)
	if err != nil {
		b.Fatal(err)
	}
	preparsed := PreparseCommittedFacts(facts)
	b.ReportAllocs()
	b.ResetTimer()
	for b.Loop() {
		out, err := EntailsPrecompiledManyWithProof(preparsed, prog, goals)
		if err != nil || out[goals[0]] == nil {
			b.Fatalf("unexpected result: out=%v err=%v", out, err)
		}
	}
}

func TestCompiledProgramConcurrentRaceSafety(t *testing.T) {
	facts, rules, _, goals := buildBenchFactsAndRules(80)
	prog, err := CompileCommittedRules(rules)
	if err != nil {
		t.Fatal(err)
	}
	preparsed := PreparseCommittedFacts(facts)
	var wg sync.WaitGroup
	for g := range 16 {
		wg.Go(func() {
			q := fmt.Sprintf(`can_spend("agent-%d","eur",%d)`, g+1, 1000+((g+1)%4000))
			for range 10 {
				out, qErr := EntailsPrecompiledManyWithProof(preparsed, prog, []string{q, goals[1]})
				if qErr != nil {
					t.Errorf("concurrent eval err: %v", qErr)
					return
				}
				if (g+1)%7 != 0 && (g+1) != 13 && out[q] == nil {
					t.Errorf("expected PROVEN for %s", q)
					return
				}
			}
		})
	}
	wg.Wait()
}

func BenchmarkCompileTieredRulesDAG_23Rules(b *testing.B) {
	_, _, rulesByTier, _ := buildBenchFactsAndRules(10)
	b.ReportAllocs()
	b.ResetTimer()
	for b.Loop() {
		dag, err := CompileTieredRulesDAG(rulesByTier)
		if err != nil || dag == nil {
			b.Fatalf("CompileTieredRulesDAG failed: %v", err)
		}
	}
}
