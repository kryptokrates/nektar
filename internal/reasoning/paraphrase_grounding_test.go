package reasoning

import "testing"

func TestParaphraseGroundingAcceptsFaithfulParaphrasesAndRejectsHallucinations(t *testing.T) {
	if LiteNLPBuild {
		t.Skip("lite build omits the POS/NER model by design; paraphrase verdicts are deferred to the full build")
	}
	frags := map[FragmentRef]string{
		{Shard: "sports", Seq: 1}:     "messi is the best soccer worldwide",
		{Shard: "refund", Seq: 1}:     "Customer #4821 approved for $500 refund under enterprise SLA policy v2.3.",
		{Shard: "refund", Seq: 2}:     "Customer #4821 approved for $500 refund unless disputed.",
		{Shard: "refund", Seq: 3}:     "Customer #4821 approved for $500 refund after Tuesday outage.",
		{Shard: "ops", Seq: 1}:        "Primary Postgres failover enforces a 15s synchronous fence timeout with quorum witness.",
		{Shard: "ops", Seq: 2}:        "Bob paid $500 for hosting infrastructure.",
		{Shard: "ops", Seq: 3}:        "Primary node must drain connections for 15s, and standby node may page on-call.",
		{Shard: "ops", Seq: 4}:        "Always drain PgBouncer connections during maintenance.",
		{Shard: "ledger", Seq: 1}:     "Alice owes Bob $500 for consulting.",
		{Shard: "onboarding", Seq: 1}: "Nektar onboarding check: wallet holds ~64,987 sats on mainnet.",
		{Shard: "prefs", Seq: 1}:      "samsung is my favorite phone",
		{Shard: "prefs", Seq: 2}:      "Samsung ist mein Lieblingshandy.",
	}
	fetch := func(ref FragmentRef) (bool, string, string) {
		txt, ok := frags[ref.BaseRef()]
		return ok, txt, ""
	}

	accepted := []struct {
		name  string
		claim Claim
	}{
		{
			name: "conversational_paraphrase_sports",
			claim: Claim{
				Text:   "According to your notes, Messi is considered the best soccer player worldwide.",
				Cites:  []FragmentRef{{Shard: "sports", Seq: 1}},
				Quotes: []QuoteCite{{Shard: "sports", Seq: 1, Quote: "messi is the best soccer worldwide"}},
			},
		},
		{
			name: "paraphrase_synonym_global",
			claim: Claim{
				Text:   "According to your saved notes, Messi is regarded as the top soccer player globally.",
				Cites:  []FragmentRef{{Shard: "sports", Seq: 1}},
				Quotes: []QuoteCite{{Shard: "sports", Seq: 1, Quote: "messi is the best soccer worldwide"}},
			},
		},
		{
			name: "paraphrase_morphological_refund",
			claim: Claim{
				Text:   "Your notes state that customer #4821 qualifies for a $500 refunding credit under policy v2.3.",
				Cites:  []FragmentRef{{Shard: "refund", Seq: 1}},
				Quotes: []QuoteCite{{Shard: "refund", Seq: 1, Quote: "Customer #4821 approved for $500 refund under enterprise SLA policy v2.3"}},
			},
		},
		{
			name: "paraphrase_unit_expansion_15s",
			claim: Claim{
				Text:   "Primary Postgres failover requires a 15 seconds synchronous fence timeout using quorum witness.",
				Cites:  []FragmentRef{{Shard: "ops", Seq: 1}},
				Quotes: []QuoteCite{{Shard: "ops", Seq: 1, Quote: "Primary Postgres failover enforces a 15s synchronous fence timeout with quorum witness"}},
			},
		},
		{
			name: "active_to_passive_voice_preserves_direction",
			claim: Claim{
				Text:   "Bob is owed $500 by Alice for consulting.",
				Cites:  []FragmentRef{{Shard: "ledger", Seq: 1}},
				Quotes: []QuoteCite{{Shard: "ledger", Seq: 1, Quote: "Alice owes Bob $500 for consulting"}},
			},
		},
		{
			name: "mixed_modality_obligation_half",
			claim: Claim{
				Text:   "The primary node must drain connections for 15s.",
				Cites:  []FragmentRef{{Shard: "ops", Seq: 3}},
				Quotes: []QuoteCite{{Shard: "ops", Seq: 3, Quote: "Primary node must drain connections for 15s, and standby node may page on-call"}},
			},
		},
		{
			name: "mixed_modality_permission_half",
			claim: Claim{
				Text:   "The standby node may page on-call.",
				Cites:  []FragmentRef{{Shard: "ops", Seq: 3}},
				Quotes: []QuoteCite{{Shard: "ops", Seq: 3, Quote: "Primary node must drain connections for 15s, and standby node may page on-call"}},
			},
		},
		{
			name: "tilde_source_allows_approximately_paraphrase",
			claim: Claim{
				Text:   "During the Nektar onboarding check, the wallet held approximately 64,987 sats on mainnet.",
				Cites:  []FragmentRef{{Shard: "onboarding", Seq: 1}},
				Quotes: []QuoteCite{{Shard: "onboarding", Seq: 1, Quote: "Nektar onboarding check: wallet holds ~64,987 sats on mainnet"}},
			},
		},
		{
			name: "hard_guard_preserved",
			claim: Claim{
				Text:   "Customer #4821 qualifies for a $500 refund unless it is disputed.",
				Cites:  []FragmentRef{{Shard: "refund", Seq: 2}},
				Quotes: []QuoteCite{{Shard: "refund", Seq: 2, Quote: "Customer #4821 approved for $500 refund unless disputed"}},
			},
		},
		{
			name: "soft_temporal_preposition_omission_allowed",
			claim: Claim{
				Text:   "Customer #4821 is approved for a $500 refund.",
				Cites:  []FragmentRef{{Shard: "refund", Seq: 3}},
				Quotes: []QuoteCite{{Shard: "refund", Seq: 3, Quote: "Customer #4821 approved for $500 refund after Tuesday outage"}},
			},
		},
		{
			name: "faithful_favorite_phone_paraphrase",
			claim: Claim{
				Text:   "Your favorite phone is Samsung.",
				Cites:  []FragmentRef{{Shard: "prefs", Seq: 1}},
				Quotes: []QuoteCite{{Shard: "prefs", Seq: 1, Quote: "samsung is my favorite phone"}},
			},
		},
	}

	for _, tc := range accepted {
		t.Run("accept/"+tc.name, func(t *testing.T) {
			rep, err := GroundWithProofs([]Claim{tc.claim}, fetch, "remove", nil)
			if err != nil {
				t.Fatalf("GroundWithProofs: %v", err)
			}
			if len(rep.Kept) != 1 {
				t.Fatalf("expected faithful paraphrase to ground, got %+v", rep.Claims[0])
			}
		})
	}

	rejected := []struct {
		name  string
		claim Claim
	}{
		{
			name: "hallucinated_refund_amount",
			claim: Claim{
				Text:   "Customer #4821 is approved for a $900 refund under policy v2.3.",
				Cites:  []FragmentRef{{Shard: "refund", Seq: 1}},
				Quotes: []QuoteCite{{Shard: "refund", Seq: 1, Quote: "Customer #4821 approved for $500 refund under enterprise SLA policy v2.3"}},
			},
		},
		{
			name: "hallucinated_policy_version",
			claim: Claim{
				Text:   "Customer #4821 is approved for a $500 refund under policy v3.0.",
				Cites:  []FragmentRef{{Shard: "refund", Seq: 1}},
				Quotes: []QuoteCite{{Shard: "refund", Seq: 1, Quote: "Customer #4821 approved for $500 refund under enterprise SLA policy v2.3"}},
			},
		},
		{
			name: "polarity_inversion",
			claim: Claim{
				Text:   "Customer #4821 is not approved for a $500 refund under policy v2.3.",
				Cites:  []FragmentRef{{Shard: "refund", Seq: 1}},
				Quotes: []QuoteCite{{Shard: "refund", Seq: 1, Quote: "Customer #4821 approved for $500 refund under enterprise SLA policy v2.3"}},
			},
		},
		{
			name: "unrelated_fact_with_valid_quote",
			claim: Claim{
				Text:   "Ronaldo plays basketball in Madrid.",
				Cites:  []FragmentRef{{Shard: "sports", Seq: 1}},
				Quotes: []QuoteCite{{Shard: "sports", Seq: 1, Quote: "messi is the best soccer worldwide"}},
			},
		},
		{
			name: "cross_quote_entity_amount_splicing",
			claim: Claim{
				Text:  "Messi paid $500 for hosting infrastructure.",
				Cites: []FragmentRef{{Shard: "sports", Seq: 1}, {Shard: "ops", Seq: 2}},
				Quotes: []QuoteCite{
					{Shard: "sports", Seq: 1, Quote: "messi is the best soccer worldwide"},
					{Shard: "ops", Seq: 2, Quote: "Bob paid $500 for hosting infrastructure"},
				},
			},
		},
		{
			name: "deontic_softening_must_to_should",
			claim: Claim{
				Text:   "The primary node should drain connections for 15s.",
				Cites:  []FragmentRef{{Shard: "ops", Seq: 3}},
				Quotes: []QuoteCite{{Shard: "ops", Seq: 3, Quote: "Primary node must drain connections for 15s, and standby node may page on-call"}},
			},
		},
		{
			name: "deontic_escalation_may_to_must",
			claim: Claim{
				Text:   "The standby node must page on-call.",
				Cites:  []FragmentRef{{Shard: "ops", Seq: 3}},
				Quotes: []QuoteCite{{Shard: "ops", Seq: 3, Quote: "Primary node must drain connections for 15s, and standby node may page on-call"}},
			},
		},
		{
			name: "quantifier_weakening_always_to_sometimes",
			claim: Claim{
				Text:   "Sometimes drain PgBouncer connections during maintenance.",
				Cites:  []FragmentRef{{Shard: "ops", Seq: 4}},
				Quotes: []QuoteCite{{Shard: "ops", Seq: 4, Quote: "Always drain PgBouncer connections during maintenance"}},
			},
		},
		{
			name: "directional_subject_object_swap",
			claim: Claim{
				Text:   "Bob owes Alice $500 for consulting.",
				Cites:  []FragmentRef{{Shard: "ledger", Seq: 1}},
				Quotes: []QuoteCite{{Shard: "ledger", Seq: 1, Quote: "Alice owes Bob $500 for consulting"}},
			},
		},
		{
			name: "invented_numeric_hedging_about_15s",
			claim: Claim{
				Text:   "The primary node must drain connections for about 15s.",
				Cites:  []FragmentRef{{Shard: "ops", Seq: 3}},
				Quotes: []QuoteCite{{Shard: "ops", Seq: 3, Quote: "Primary node must drain connections for 15s, and standby node may page on-call"}},
			},
		},
		{
			name: "dropped_hard_unless_exception_clause",
			claim: Claim{
				Text:   "Customer #4821 qualifies for a $500 refund.",
				Cites:  []FragmentRef{{Shard: "refund", Seq: 2}},
				Quotes: []QuoteCite{{Shard: "refund", Seq: 2, Quote: "Customer #4821 approved for $500 refund unless disputed"}},
			},
		},
		{
			name: "flipped_temporal_before_after",
			claim: Claim{
				Text:   "Customer #4821 is approved for a $500 refund before Tuesday outage.",
				Cites:  []FragmentRef{{Shard: "refund", Seq: 3}},
				Quotes: []QuoteCite{{Shard: "refund", Seq: 3, Quote: "Customer #4821 approved for $500 refund after Tuesday outage"}},
			},
		},
		{
			name: "category_substitution_phone_to_car",
			claim: Claim{
				Text:   "Your favorite car is Samsung.",
				Cites:  []FragmentRef{{Shard: "prefs", Seq: 1}},
				Quotes: []QuoteCite{{Shard: "prefs", Seq: 1, Quote: "samsung is my favorite phone"}},
			},
		},
		{
			name: "category_substitution_phone_to_car_without_modifier",
			claim: Claim{
				Text:   "Your car is Samsung.",
				Cites:  []FragmentRef{{Shard: "prefs", Seq: 1}},
				Quotes: []QuoteCite{{Shard: "prefs", Seq: 1, Quote: "samsung is my favorite phone"}},
			},
		},
		{
			name: "noun_substitution_refund_to_bonus",
			claim: Claim{
				Text:   "Customer #4821 is approved for a $500 bonus under policy v2.3.",
				Cites:  []FragmentRef{{Shard: "refund", Seq: 1}},
				Quotes: []QuoteCite{{Shard: "refund", Seq: 1, Quote: "Customer #4821 approved for $500 refund under enterprise SLA policy v2.3"}},
			},
		},
		{
			name: "entity_substitution_postgres_to_mysql",
			claim: Claim{
				Text:   "Primary MySQL failover enforces a 15s synchronous fence timeout.",
				Cites:  []FragmentRef{{Shard: "ops", Seq: 1}},
				Quotes: []QuoteCite{{Shard: "ops", Seq: 1, Quote: "Primary Postgres failover enforces a 15s synchronous fence timeout with quorum witness"}},
			},
		},
		{
			name: "german_category_substitution_handy_to_auto",
			claim: Claim{
				Text:   "Dein Lieblingsauto ist Samsung.",
				Cites:  []FragmentRef{{Shard: "prefs", Seq: 2}},
				Quotes: []QuoteCite{{Shard: "prefs", Seq: 2, Quote: "Samsung ist mein Lieblingshandy."}},
			},
		},
	}

	for _, tc := range rejected {
		t.Run("reject/"+tc.name, func(t *testing.T) {
			rep, err := GroundWithProofs([]Claim{tc.claim}, fetch, "remove", nil)
			if err != nil {
				t.Fatalf("GroundWithProofs: %v", err)
			}
			if len(rep.Kept) != 0 {
				t.Fatalf("expected drifted/adversarial claim to be rejected, got kept: %+v", rep.Claims[0])
			}
		})
	}

	// Strict formal grounding mode must still reject non-verbatim paraphrases.
	repStrict, err := GroundWithProofs([]Claim{accepted[0].claim}, fetch, "strict", nil)
	if err != nil {
		t.Fatalf("GroundWithProofs strict: %v", err)
	}
	if len(repStrict.Kept) != 0 {
		t.Fatalf("expected strict mode to reject paraphrase, got %+v", repStrict.Claims[0])
	}
}
