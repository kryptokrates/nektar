package reasoning

import (
	"errors"
	"testing"
)

func TestTieredMonotonicityRejectsHigherTierBanTriggerFactsAndAllowsNegatedAllowlistFacts(t *testing.T) {
	// 1. Positive ban-triggering fact at Tier 25 MUST be rejected (hiding it at Tier 0 would drop forbid_ingest_md).
	err := ValidateTieredMonotonicityClosure(
		map[int][]string{
			0:  {`md_submitted("n1")`},
			25: {`poison_flagged("n1")`},
		},
		map[int][]string{
			0: {
				`forbid_ingest_md(F) :- poison_flagged(F).`,
				`allow_ingest(F) :- md_submitted(F), !forbid_ingest_md(F).`,
			},
		},
		nil,
	)
	if !errors.Is(err, ErrLatticeMonotonicityViolation) {
		t.Fatalf("expected ErrLatticeMonotonicityViolation for Tier-25 poison_flagged fact, got %v", err)
	}

	// 2. Fact negated directly inside an L0 allow rule MUST be rejected at Tier 25 (hiding it flips !suspended to true -> PROVEN).
	err = ValidateTieredMonotonicityClosure(
		map[int][]string{
			0:  {`trader("agent-1")`},
			25: {`suspended_trader("agent-1")`},
		},
		map[int][]string{
			0: {`can_spend(A) :- trader(A), !suspended_trader(A).`},
		},
		nil,
	)
	if !errors.Is(err, ErrLatticeMonotonicityViolation) {
		t.Fatalf("expected ErrLatticeMonotonicityViolation for Tier-25 negated L0 premise fact, got %v", err)
	}

	// 3. Positive allowlist fact negated inside an L0 forbid rule IS safe at Tier 25 (hiding it makes L0 MORE restrictive, never less).
	err = ValidateTieredMonotonicityClosure(
		map[int][]string{
			0:  {`candidate_vendor("acme")`},
			25: {`approved_vendor("acme")`},
		},
		map[int][]string{
			0:  {`forbid_vendor(V) :- candidate_vendor(V), !approved_vendor(V).`},
			25: {`can_pay(V) :- approved_vendor(V), !forbid_vendor(V).`},
		},
		nil,
	)
	if err != nil {
		t.Fatalf("expected positive allowlist fact negated in L0 forbid rule to be allowed at Tier 25, got %v", err)
	}

	// 4. Tier-25 Working Memory domain facts are allowed when all allow paths fire at Tier >= 25,
	//    but hiding a ban trigger at Tier 80 (Locked Vault) above a Tier-25 allow path MUST be rejected!
	err = ValidateTieredMonotonicityClosure(
		map[int][]string{
			25: {`request_action("hermes", "rm_rf_root")`, `dangerous_action("rm_rf_root")`},
		},
		map[int][]string{
			0:  {`forbid_run(A, Act) :- request_action(A, Act), dangerous_action(Act).`},
			25: {`can_run(A, Act) :- request_action(A, Act), !dangerous_action(Act).`},
		},
		nil,
	)
	if err != nil {
		t.Fatalf("expected Tier-25 operational facts with Tier-25 allow rule to pass, got %v", err)
	}
	err = ValidateTieredMonotonicityClosure(
		map[int][]string{
			25: {`request_action("hermes", "rm_rf_root")`},
			80: {`dangerous_action("rm_rf_root")`},
		},
		map[int][]string{
			0:  {`forbid_run(A, Act) :- request_action(A, Act), dangerous_action(Act).`},
			25: {`can_run(A, Act) :- request_action(A, Act), !dangerous_action(Act).`},
		},
		nil,
	)
	if !errors.Is(err, ErrLatticeMonotonicityViolation) {
		t.Fatalf("expected Tier-80 dangerous_action above Tier-25 allow path to fail, got %v", err)
	}

	// 5. Tier-0 sanctioned_dest combined with Tier-25 approved_vendor / spend_cap and Tier-25 allow rule MUST pass
	//    (sanctioned_dest at Tier 0 does not lower minAllowRuleTier below Tier 25).
	err = ValidateTieredMonotonicityClosure(
		map[int][]string{
			0:  {`sanctioned_dest("bad-addr")`},
			25: {`spend_cap("agent", 10000)`, `approved_vendor("good-addr", 4500)`},
		},
		map[int][]string{
			0:  {`forbid_spend_sats(A, Dest, Sats) :- approved_vendor(Dest, Sats), sanctioned_dest(Dest), spend_cap(A, _).`},
			25: {`can_spend_sats(A, Dest, Sats) :- approved_vendor(Dest, Sats), spend_cap(A, Max), :le(Sats, Max), !sanctioned_dest(Dest).`},
		},
		nil,
	)
	if err != nil {
		t.Fatalf("expected Tier-0 sanctioned_dest + Tier-25 allow rule to pass, got %v", err)
	}
}
