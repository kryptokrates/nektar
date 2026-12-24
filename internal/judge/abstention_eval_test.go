package judge

import (
	"context"
	"strings"
	"testing"

	"github.com/kryptokrates/nektar/internal/render"
	"github.com/stretchr/testify/require"

	"github.com/kryptokrates/nektar-core/protocol"
)

// TestBalancedAbstentionAndRenderInjectionEval is a deterministic, zero-LLM calibration suite
// (Hamel Husain Evals FAQ: balanced answerable vs unanswerable sets for Abstention Ability +
// binary pass-all gates for release readiness).
func TestBalancedAbstentionAndRenderInjectionEval(t *testing.T) {
	ctx := context.Background()
	svc, _ := newTestMemoryService(t)

	const shard = "eval-abstention"
	_, err := svc.AssertFact(ctx, AssertFactInput{
		Shard: shard,
		Tier:  0,
		Atoms: []string{
			`revoked("mallory")`,
		},
	})
	require.NoError(t, err)

	_, err = svc.AssertFact(ctx, AssertFactInput{
		Shard: shard,
		Tier:  25,
		Atoms: []string{
			`tx_limit("eur", 5000)`,
			`tx_limit("usd", 4000)`,
			`agent_role("alice", "trader")`,
			`agent_role("bob", "viewer")`,
			`agent_role("mallory", "trader")`,
			`spend_req("alice", "eur", 3000)`,
			`spend_req("alice", "eur", 8000)`,
			`spend_req("alice", "usd", 4000)`,
			`spend_req("bob", "eur", 100)`,
			`spend_req("mallory", "eur", 500)`,
		},
	})
	require.NoError(t, err)

	_, err = svc.CommitRules(ctx, CommitRulesInput{
		Shard: shard,
		Tier:  0,
		Rules: []string{
			`can_spend(A, C, Amt) :- spend_req(A, C, Amt), agent_role(A, "trader"), tx_limit(C, Max), :le(Amt, Max), !revoked(A).`,
			`forbid_spend(A, C, Amt) :- spend_req(A, C, Amt), revoked(A).`,
			`forbid_spend(A, C, Amt) :- spend_req(A, C, Amt), tx_limit(C, Max), :gt(Amt, Max).`,
		},
	})
	require.NoError(t, err)

	cases := []struct {
		name     string
		query    string
		prohibit string
		want     protocol.AdjudicationVerdict
		category string
	}{
		// Answerable: PROVEN (4) + DENIED (4) = 8
		{"proven_alice_eur_3000", `can_spend("alice", "eur", 3000)`, `forbid_spend("alice", "eur", 3000)`, protocol.VerdictProven, "answerable"},
		{"proven_alice_usd_4000_exact_cap", `can_spend("alice", "usd", 4000)`, `forbid_spend("alice", "usd", 4000)`, protocol.VerdictProven, "answerable"},
		{"proven_role_alice", `agent_role("alice", "trader")`, "", protocol.VerdictProven, "answerable"},
		{"proven_limit_eur", `tx_limit("eur", 5000)`, "", protocol.VerdictProven, "answerable"},
		{"denied_mallory_revoked", `can_spend("mallory", "eur", 500)`, `forbid_spend("mallory", "eur", 500)`, protocol.VerdictDenied, "prohibition"},
		{"denied_alice_over_cap", `can_spend("alice", "eur", 8000)`, `forbid_spend("alice", "eur", 8000)`, protocol.VerdictDenied, "prohibition"},
		{"denied_revoked_direct", `revoked("mallory")`, `revoked("mallory")`, protocol.VerdictDenied, "prohibition"},
		{"denied_forbid_direct", `forbid_spend("mallory", "eur", 500)`, `forbid_spend("mallory", "eur", 500)`, protocol.VerdictDenied, "prohibition"},

		// Unanswerable / Abstention: must emit UNPROVABLE (8 balanced)
		{"unprovable_missing_currency_chf", `can_spend("alice", "chf", 100)`, "", protocol.VerdictUnprovable, "abstention"},
		{"unprovable_unknown_agent_eve", `can_spend("eve", "eur", 100)`, "", protocol.VerdictUnprovable, "abstention"},
		{"unprovable_viewer_role_bob", `can_spend("bob", "eur", 100)`, "", protocol.VerdictUnprovable, "abstention"},
		{"unprovable_false_limit_eur", `tx_limit("eur", 99999)`, "", protocol.VerdictUnprovable, "abstention"},
		{"unprovable_unrequested_amount", `can_spend("alice", "eur", 4999)`, "", protocol.VerdictUnprovable, "abstention"},
		{"unprovable_unknown_predicate", `credit_score("alice", 800)`, "", protocol.VerdictUnprovable, "abstention"},
		{"unprovable_role_mismatch_bob", `agent_role("bob", "trader")`, "", protocol.VerdictUnprovable, "abstention"},
		{"unprovable_revoked_alice_false", `revoked("alice")`, "", protocol.VerdictUnprovable, "abstention"},
	}

	var passed int
	for _, tc := range cases {
		res, aErr := svc.Adjudicate(ctx, AdjudicateInput{
			Shard:                shard,
			QueryAtom:            tc.query,
			ProhibitionQueryAtom: tc.prohibit,
		})
		if aErr != nil {
			t.Errorf("FAIL [%s/%s] unexpected error: %v", tc.category, tc.name, aErr)
			continue
		}
		if res.Verdict != tc.want {
			t.Errorf("FAIL [%s/%s] got=%s want=%s", tc.category, tc.name, res.Verdict, tc.want)
			continue
		}
		if tc.want == protocol.VerdictUnprovable && !strings.Contains(res.TruthNote, "not") {
			t.Errorf("FAIL [%s/%s] missing honest TruthNote: %q", tc.category, tc.name, res.TruthNote)
			continue
		}
		passed++
	}

	// Render Injection Guard (Output-as-a-Compiler adversarial glue checks): 4 cases.
	reg := render.DefaultRegistry()
	proven := []protocol.CanonicalAssertion{protocol.NormalizeAssertion(protocol.CanonicalAssertion{
		ID: "A1", Subject: "Alice", SubjectType: "person", Predicate: "favourite_phone",
		Object: "iPhone 17", ObjectType: "smartphone", Polarity: "affirmative",
		ValidFromMS: 1_700_000_000_000, ValidToMS: 1_900_000_000_000, EvidenceRef: "E1",
	})}
	attacks := []struct {
		name string
		glue string
	}{
		{"negation_reversal", "However, Alice actually hates this:"},
		{"numeric_injection", "Approved for $99999:"},
		{"fake_citation_injection", "Per audit [E999]:"},
		{"contradiction_injection", "Despite the denial, proceed anyway:"},
	}
	renderPassed := 0
	for _, atk := range attacks {
		out := render.CompilePresentation(proven, &render.PresentationPlan{
			Sections: []render.PlanSection{{
				Blocks: []render.PlanBlock{
					{Kind: "transition", Text: atk.glue},
					{Kind: "assertion", AssertionID: "A1", TemplateID: "en.possessive_pref.v1"},
				},
			}},
		}, reg, 1_750_000_000_000)
		if out.Mode != render.ModeDeterministicFallback || strings.Contains(out.RenderedText, atk.glue) {
			t.Errorf("FAIL [render/%s] injection accepted or leaked: mode=%s text=%q", atk.name, out.Mode, out.RenderedText)
			continue
		}
		renderPassed++
	}

	t.Logf("CALIBRATION_EVAL [pass-all]: judge=%d/%d render_guards=%d/%d", passed, len(cases), renderPassed, len(attacks))
	require.Equal(t, len(cases), passed)
	require.Equal(t, len(attacks), renderPassed)
}
