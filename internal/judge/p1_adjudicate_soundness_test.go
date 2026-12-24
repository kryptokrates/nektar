package judge

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/kryptokrates/nektar/internal/verifycore"
	"github.com/stretchr/testify/require"

	"github.com/kryptokrates/nektar-core/protocol"
)

func TestP1_AdjudicateOfflineSoundness_PrefixSliceAggregationAndIDBNegation(t *testing.T) {
	ctx := context.Background()
	svc, _ := newTestMemoryService(t)

	// Commit operational spend events for agent-1 (total 4500) and agent-2 (secret 88000), plus alias/watchlist facts.
	_, err := svc.AssertFact(ctx, AssertFactInput{
		Shard: "fin-p1",
		Tier:  25,
		Atoms: []string{
			`applicant("agent-1")`,
			`spend_event("agent-1", "tx1", 2000)`,
			`spend_event("agent-1", "tx2", 2500)`,
			`daily_cap("agent-1", 5000)`,
			`sanctioned_alias("agent-1", "clean-handle")`,
		},
	})
	require.NoError(t, err)

	// Separate fragment for agent-2 and watchlist entry to verify zero cross-entity leakage in agent-1's receipt!
	_, err = svc.AssertFact(ctx, AssertFactInput{
		Shard: "fin-p1",
		Tier:  25,
		Atoms: []string{
			`spend_event("agent-2", "tx99", 88000)`,
			`sanctioned_alias("agent-2", "bad-handle")`,
			`watchlisted("bad-handle")`,
		},
	})
	require.NoError(t, err)

	// Commit multi-stratum IDB negation + do-group_by aggregation rules.
	_, err = svc.CommitRules(ctx, CommitRulesInput{
		Shard: "fin-p1",
		Tier:  0,
		Rules: []string{
			`Decl spend_event(Agent, Tx, Amt) bound [/string, /string, /number].`,
			`total_spend(A, Total) :- spend_event(A, _, Amt) |> do fn:group_by(A), let Total = fn:sum(Amt).`,
			`over_budget(A) :- total_spend(A, Total), daily_cap(A, Max), :gt(Total, Max).`,
			`blocked(A) :- sanctioned_alias(A, Alias), watchlisted(Alias).`,
			`approved_payout(A) :- applicant(A), total_spend(A, Total), :le(Total, 5000), !over_budget(A), !blocked(A).`,
		},
	})
	require.NoError(t, err)

	res, err := svc.Adjudicate(ctx, AdjudicateInput{
		Shard:     "fin-p1",
		QueryAtom: `approved_payout("agent-1")`,
	})
	require.NoError(t, err)
	require.Equal(t, protocol.VerdictProven, res.Verdict)
	require.NotNil(t, res.Bundle)
	require.NotEmpty(t, res.Bundle.ABoxPrefixSliceProofs)

	// 1. Offline VerifyAuditBundle must verify completely!
	v, err := verifycore.VerifyAuditBundle(ctx, res.Bundle, verifycore.AuditVerifyOptions{
		OfflineStructural: true,
		AllowUnanchored:   true,
	})
	require.NoError(t, err)
	require.True(t, v.OK, "expected OK, got reason=%s", v.Reason)

	// 2. Zero cross-entity leakage of agent-2's spend_event rows!
	for _, sp := range res.Bundle.ABoxPrefixSliceProofs {
		if sp.Predicate == "spend_event" {
			rawSlice, mErr := json.Marshal(sp)
			require.NoError(t, mErr)
			require.False(t, strings.Contains(string(rawSlice), "agent-2"), "spend_event slice leaked agent-2!")
			require.False(t, strings.Contains(string(rawSlice), "88000"), "spend_event slice leaked 88000!")
		}
	}

	// 3. Adversarial Attack A: Omitting ABoxPrefixSliceProofs (trying to forge !blocked / !over_budget / fn:sum) MUST fail!
	forgedNoSlices := *res.Bundle
	forgedNoSlices.ABoxPrefixSliceProofs = nil
	forgedNoSlices.BundleHash, err = verifycore.ComputeAuditBundleHash(forgedNoSlices)
	require.NoError(t, err)

	vForgedA, err := verifycore.VerifyAuditBundle(ctx, &forgedNoSlices, verifycore.AuditVerifyOptions{
		OfflineStructural: true,
		AllowUnanchored:   true,
	})
	require.NoError(t, err)
	require.False(t, vForgedA.OK, "omitting ABoxPrefixSliceProofs must fail VerifyAuditBundle!")

	// 4. Adversarial Attack B: Omitting one tier from ABoxTierInclusions MUST fail!
	if len(res.Bundle.ABoxTierInclusions) > 1 {
		forgedTiers := *res.Bundle
		forgedTiers.ABoxTierInclusions = res.Bundle.ABoxTierInclusions[:1]
		forgedTiers.BundleHash, err = verifycore.ComputeAuditBundleHash(forgedTiers)
		require.NoError(t, err)
		vForgedB, err := verifycore.VerifyAuditBundle(ctx, &forgedTiers, verifycore.AuditVerifyOptions{
			OfflineStructural: true,
			AllowUnanchored:   true,
		})
		require.NoError(t, err)
		require.False(t, vForgedB.OK, "omitting ABoxTierInclusion must fail VerifyAuditBundle!")
	}
}
