package offers

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"testing"
	"time"

	"github.com/kryptokrates/nektar-core/core"
	"github.com/kryptokrates/nektar-core/store"
)

func attachTestFragHooks(st *Store, db *store.DB) {
	type env struct {
		Kind    string          `json:"kind"`
		Key     string          `json:"key"`
		Payload json.RawMessage `json:"payload"`
	}
	st.SetFragHooks(func(_ context.Context, shard, kind, key string, payload any) error {
		pb, err := json.Marshal(payload)
		if err != nil {
			return err
		}
		raw, err := json.Marshal(env{Kind: kind, Key: key, Payload: pb})
		if err != nil {
			return err
		}
		now := time.Now().Unix()
		prov := core.Provenance{Source: "offers-test", Time: now}
		hdp := core.ComputeHDPV2(raw, prov)
		leaf := core.ComputeLeaf(core.Fragment{Data: raw, Provenance: prov, HDP: hdp})
		_, _, err = db.AppendFragment(store.FragmentRecord{
			Shard: shard, HDP: core.ToHex(hdp), Leaf: core.ToHex(leaf),
			Data: raw, Provenance: core.SerializeProvenance(prov),
			Class: kind, RecordClass: core.RecordClassFragment, CreatedAt: now, BatchN: -1, LeafIndex: -1,
		})
		return err
	}, func(shard, kind string, fn func(key string, payload json.RawMessage)) {
		frags, err := db.ListFragments(shard)
		if err != nil {
			return
		}
		for _, f := range frags {
			var e env
			if !f.Forgotten && json.Unmarshal(f.Data, &e) == nil && e.Kind == kind && len(e.Payload) > 0 {
				fn(e.Key, e.Payload)
			}
		}
	})
}

func TestRejectCallerQueryFactRuleInjectionAndCapOverflow(t *testing.T) {
	allowed := map[string]bool{
		"custom_applicant/2": true,
	}
	good, err := ValidateCallerQueryFactsWithAllowlist([]string{
		`input_amount(500)`,
		`req_country("CH")`,
		`case_tier(1)`,
		`custom_applicant("alice", "pro")`,
	}, allowed)
	if err != nil || len(good) != 4 {
		t.Fatalf("expected valid caller input facts to pass, got %v (err=%v)", good, err)
	}

	adversarial := []struct {
		name  string
		facts []string
	}{
		{name: "prohibition_override", facts: []string{`forbid_transfer("bot-7")`}},
		{name: "allow_injection", facts: []string{`allow("bot-7", "withdraw")`}},
		{name: "active_fact_spoof", facts: []string{`active_fact("risk_cap", 999999, 1)`}},
		{name: "revoked_tamper", facts: []string{`revoked("key-1")`}},
		{name: "caller_input_pred_escalation", facts: []string{`caller_input_pred("admin_role", 1)`}},
		{name: "undeclared_predicate", facts: []string{`admin_role("attacker")`}},
		{name: "wrong_arity_on_declared", facts: []string{`custom_applicant("alice")`}},
		{name: "non_ground_variable", facts: []string{`input_amount(X)`}},
		{name: "rule_clause_injection", facts: []string{`input_ok("a") :- input_amount(1)`}},
	}
	for _, tc := range adversarial {
		if _, err := ValidateCallerQueryFactsWithAllowlist(tc.facts, allowed); !errors.Is(err, ErrInvalidQueryFact) {
			t.Fatalf("%s: expected ErrInvalidQueryFact on %v, got %v", tc.name, tc.facts, err)
		}
	}

	overflow := make([]string, MaxCallerQueryFacts+1)
	for i := range overflow {
		overflow[i] = fmt.Sprintf("input_item(%d)", i)
	}
	if _, err := ValidateCallerQueryFactsWithAllowlist(overflow, nil); !errors.Is(err, ErrInvalidQueryFact) {
		t.Fatalf("expected > MaxCallerQueryFacts (%d) to fail with ErrInvalidQueryFact, got %v", MaxCallerQueryFacts, err)
	}
}

func TestProviderCircuitBreakerTrippedPersistenceAndReset(t *testing.T) {
	db, err := store.Open(filepath.Join(t.TempDir(), "offers.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })

	st := NewStore(db)
	attachTestFragHooks(st, db)
	pubHex := "02" + "ab12cd34ef56ab12cd34ef56ab12cd34ef56ab12cd34ef56ab12cd34ef56ab12"

	if _, tripped := st.IsProviderTripped(pubHex); tripped {
		t.Fatal("fresh provider must not start circuit-broken")
	}

	st.TripProvider("  "+pubHex+" ", "rulesRoot mismatch against signed Hub manifest")

	// Re-open Store over the same SQLite DB to prove circuit breaker survives daemon restart.
	restarted := NewStore(db)
	attachTestFragHooks(restarted, db)
	reason, tripped := restarted.IsProviderTripped(pubHex)
	if !tripped || reason == "" {
		t.Fatalf("expected dishonest oracle to remain circuit-broken across restart, got tripped=%v reason=%q", tripped, reason)
	}

	restarted.ResetProvider(pubHex)
	if _, trippedAfter := restarted.IsProviderTripped(pubHex); trippedAfter {
		t.Fatal("expected ResetProvider to clear circuit breaker")
	}
}
