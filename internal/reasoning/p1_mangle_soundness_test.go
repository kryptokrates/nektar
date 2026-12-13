package reasoning_test

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/kryptokrates/nektar/internal/reasoning"
)

func TestP1_MangleDeterminismBan_RejectsFloatsAndWallClock(t *testing.T) {
	_, ok := reasoning.ParseGroundFact(`price("btc", 98765.43)`)
	require.False(t, ok, "float64 constants must be rejected in ground facts")

	_, err := reasoning.EvalDatalog(`now_ts(T) :- T = fn:time:now().`)
	require.ErrorContains(t, err, "fn:time:now")

	_, err = reasoning.CompileTieredRulesDAG(map[int][]string{
		0: {`bad(X) :- val(X), :float:lt(X, 10).`},
	})
	require.ErrorContains(t, err, ":float:lt")

	_, err = reasoning.CompileTieredRulesDAG(map[int][]string{
		0: {`Decl score(A, S) bound [/string, /float64].`},
	})
	require.ErrorContains(t, err, "/float64")
}

func TestP1_DeclBuiltinsFnExprsAndLetTransforms(t *testing.T) {
	facts := []reasoning.CommittedFact{
		{Atom: `invoice("inv-101", "eu-zurich", 4000, 250)`, Ref: reasoning.FragmentRef{Shard: "fin", Seq: 1}},
	}
	rules := []reasoning.CommittedRule{
		{
			RuleText: `Decl invoice(ID, Region, Gross, Fee) bound [/string, /string, /number, /number].`,
			RuleHash: reasoning.ComputeRuleHash(`Decl invoice(ID, Region, Gross, Fee) bound [/string, /string, /number, /number].`),
		},
		{
			RuleText: `eu_net_invoice(ID, Net) :- invoice(ID, Region, Gross, Fee), :string:starts_with(Region, "eu-"), :le(fn:plus(Gross, Fee), 5000) |> let Net = fn:minus(Gross, Fee).`,
			RuleHash: reasoning.ComputeRuleHash(`eu_net_invoice(ID, Net) :- invoice(ID, Region, Gross, Fee), :string:starts_with(Region, "eu-"), :le(fn:plus(Gross, Fee), 5000) |> let Net = fn:minus(Gross, Fee).`),
		},
	}

	step, ok, err := reasoning.EntailsWithProof(facts, rules, `eu_net_invoice("inv-101", 3750)`)
	require.NoError(t, err)
	require.True(t, ok)
	require.NotNil(t, step)
	require.NoError(t, reasoning.VerifyDerivationProof(step, nil, nil))

	// Forging the let-transform output (3750 -> 100) MUST fail VerifyDerivationProof!
	forged := *step
	forged.DerivedAtom = `eu_net_invoice("inv-101", 100)`
	require.Error(t, reasoning.VerifyDerivationProof(&forged, nil, nil))
}

func TestP1_DoGroupByAggregation_CanonicalProofAndAntiForgery(t *testing.T) {
	facts := []reasoning.CommittedFact{
		{Atom: `spend_event("agent-1", "t3", 1500)`, Ref: reasoning.FragmentRef{Shard: "fin", Seq: 3}},
		{Atom: `spend_event("agent-1", "t1", 2000)`, Ref: reasoning.FragmentRef{Shard: "fin", Seq: 1}},
		{Atom: `spend_event("agent-1", "t2", 1000)`, Ref: reasoning.FragmentRef{Shard: "fin", Seq: 2}},
		{Atom: `spend_event("agent-2", "t9", 9900)`, Ref: reasoning.FragmentRef{Shard: "fin", Seq: 4}},
	}
	aggRule := `total_spend(A, Total) :- spend_event(A, TxID, Amt) |> do fn:group_by(A), let Total = fn:sum(Amt).`
	capRule := `within_budget(A) :- total_spend(A, Total), :le(Total, 5000).`
	rules := []reasoning.CommittedRule{
		{RuleText: aggRule, RuleHash: reasoning.ComputeRuleHash(aggRule)},
		{RuleText: capRule, RuleHash: reasoning.ComputeRuleHash(capRule)},
	}

	step, ok, err := reasoning.EntailsWithProof(facts, rules, `within_budget("agent-1")`)
	require.NoError(t, err)
	require.True(t, ok)
	require.NotNil(t, step)
	require.NoError(t, reasoning.VerifyDerivationProof(step, nil, nil))

	// Inspect inner aggregation step: must carry 3 canonically sorted rows for agent-1 and BoundPrefix=["\"agent-1\""].
	require.Len(t, step.Premises, 1)
	aggStep := step.Premises[0].Step
	require.NotNil(t, aggStep)
	require.NotNil(t, aggStep.Aggregation)
	require.Len(t, aggStep.Aggregation.SortedBodyRows, 3)
	require.Equal(t, []string{`"agent-1"`}, aggStep.Aggregation.CoveredPreds[0].BoundPrefix)

	// Determinism: digest must be identical across repeated evaluations despite Go map iteration randomness.
	d1, err := reasoning.ComputeDerivationDigest(step)
	require.NoError(t, err)
	for range 10 {
		s2, ok2, err2 := reasoning.EntailsWithProof(facts, rules, `within_budget("agent-1")`)
		require.NoError(t, err2)
		require.True(t, ok2)
		d2, err2 := reasoning.ComputeDerivationDigest(s2)
		require.NoError(t, err2)
		require.Equal(t, d1, d2)
	}

	// Forgery 1: Stripping AggregationProof MUST fail closed!
	stripped := *aggStep
	stripped.Aggregation = nil
	require.ErrorContains(t, reasoning.VerifyDerivationProof(&stripped, nil, nil), "requires non-nil AggregationProof")

	// Forgery 2: Forging aggregate sum (4500 -> 500) MUST fail closed!
	forgedSum := *aggStep
	forgedSum.DerivedAtom = `total_spend("agent-1", 500)`
	require.ErrorContains(t, reasoning.VerifyDerivationProof(&forgedSum, nil, nil), "forged aggregation output")

	// Forgery 3: Out-of-order / duplicate SortedBodyRows MUST fail closed!
	unsortedAgg := *aggStep.Aggregation
	unsortedAgg.SortedBodyRows = []reasoning.AggregationRow{
		aggStep.Aggregation.SortedBodyRows[1],
		aggStep.Aggregation.SortedBodyRows[0],
		aggStep.Aggregation.SortedBodyRows[2],
	}
	forgedOrder := *aggStep
	forgedOrder.Aggregation = &unsortedAgg
	require.ErrorContains(t, reasoning.VerifyDerivationProof(&forgedOrder, nil, nil), "strictly canonically sorted")
}
