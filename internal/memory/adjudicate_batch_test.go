package memory

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"

	"github.com/kryptokrates/nektar-core/bstack"
	"github.com/kryptokrates/nektar-core/chain"
	"github.com/kryptokrates/nektar-core/core"
	"github.com/kryptokrates/nektar-core/lattice"
	"github.com/kryptokrates/nektar-core/store"
	"github.com/kryptokrates/nektar/internal/reasoning"
	"github.com/kryptokrates/nektar/internal/verifycore"
)

func newBatchTestService(t *testing.T) *Service {
	t.Helper()
	ctx := context.Background()
	db, err := store.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	port, err := chain.Open(ctx, chain.Config{Network: "memory", DataDir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = port.Close() })
	svc, err := New(db, port, bstack.NewGroupRegistry(), bstack.NewMemoryObjectStore(), Config{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { svc.Close() })
	return svc
}

func TestAdjudicateMaxTierCryptographicallyExcludesTier80(t *testing.T) {
	ctx := context.Background()
	svc := newBatchTestService(t)
	const shard = "match-tickets"

	// Tier 25 standard facts + Tier 80 boss exception.
	if _, err := svc.AssertFact(ctx, AssertFactInput{
		Shard: shard,
		Tier:  25,
		Atoms: []string{`home_ticket_usd(60)`, `home_ticket_usd(140)`, `home_ticket_eur(100)`},
	}); err != nil {
		t.Fatalf("AssertFact L25: %v", err)
	}
	if _, err := svc.AssertFact(ctx, AssertFactInput{
		Shard: shard,
		Tier:  80,
		Path:  "boss/derby-exception",
		Atoms: []string{`boss_derby_limit_usd(250)`},
	}); err != nil {
		t.Fatalf("AssertFact L80: %v", err)
	}

	// Tier 0 prohibition + Tier 25 allow + Tier 80 boss override rule.
	if _, err := svc.CommitRules(ctx, CommitRulesInput{
		Shard: shard,
		Tier:  0,
		Rules: []string{`forbid_home_ticket_usd(Amt) :- home_ticket_usd(Amt), :gt(Amt, 80).`},
	}); err != nil {
		t.Fatalf("CommitRules L0: %v", err)
	}
	if _, err := svc.CommitRules(ctx, CommitRulesInput{
		Shard: shard,
		Tier:  25,
		Rules: []string{`allow_home_ticket_usd(Amt) :- home_ticket_usd(Amt), :le(Amt, 80).`},
	}); err != nil {
		t.Fatalf("CommitRules L25: %v", err)
	}
	if _, err := svc.CommitRules(ctx, CommitRulesInput{
		Shard: shard,
		Tier:  80,
		Rules: []string{`allow_boss_derby(Amt) :- home_ticket_usd(Amt), boss_derby_limit_usd(Max), :le(Amt, Max).`},
	}); err != nil {
		t.Fatalf("CommitRules L80: %v", err)
	}

	// Single batch adjudication with MaxTier=25 MUST cryptographically exclude Tier 80.
	maxTier := 25
	noBundle := false
	batchRes, err := svc.AdjudicateBatch(ctx, AdjudicateBatchInput{
		Shard:        shard,
		MaxTier:      &maxTier,
		ExportBundle: &noBundle,
		Queries: []AdjudicateBatchQuery{
			{QueryAtom: `allow_home_ticket_usd(60)`, ProhibitionQueryAtom: `forbid_home_ticket_usd(60)`},
			{QueryAtom: `allow_home_ticket_usd(140)`, ProhibitionQueryAtom: `forbid_home_ticket_usd(140)`},
			{QueryAtom: `allow_home_ticket_eur(100)`},
			{QueryAtom: `allow_boss_derby(140)`},
		},
	})
	if err != nil {
		t.Fatalf("AdjudicateBatch: %v", err)
	}
	if batchRes.Count != 4 || len(batchRes.Results) != 4 {
		t.Fatalf("expected 4 results, got %d", batchRes.Count)
	}
	wantVerdicts := []core.AdjudicationVerdict{
		core.VerdictProven,
		core.VerdictDenied,
		core.VerdictUnprovable,
		core.VerdictUnprovable,
	}
	seenTokens := map[string]bool{}
	for i, want := range wantVerdicts {
		r := batchRes.Results[i]
		if r.Verdict != want {
			t.Fatalf("query[%d] (%s): got verdict %s, want %s", i, r.QueryAtom, r.Verdict, want)
		}
		if !strings.HasPrefix(r.ReceiptToken, "nektarr1.") {
			t.Fatalf("query[%d]: missing nektarr1.* token, got %q", i, r.ReceiptToken)
		}
		if seenTokens[r.ReceiptToken] {
			t.Fatalf("query[%d]: duplicate receipt token %q", i, r.ReceiptToken)
		}
		seenTokens[r.ReceiptToken] = true
		if !r.ReceiptVerifiedLocal || r.VerifyURL == "" || r.AnchorStatus != "amber" {
			t.Fatalf("query[%d]: missing inline verify summary: verified=%v url=%q status=%q", i, r.ReceiptVerifiedLocal, r.VerifyURL, r.AnchorStatus)
		}
		if vRes, vErr := svc.VerifyReceipt(ctx, r.ReceiptToken); vErr != nil || !vRes.OK {
			t.Fatalf("query[%d]: VerifyReceipt(%s) failed: res=%+v err=%v", i, r.ReceiptToken, vRes, vErr)
		}
	}

	// Full owner evaluation (MaxTier=nil) CAN prove Tier 80 boss derby exception, confirming it was genuinely sealed at L80.
	ownerRes, err := svc.Adjudicate(ctx, AdjudicateInput{
		Shard:     shard,
		QueryAtom: `allow_boss_derby(140)`,
	})
	if err != nil || ownerRes.Verdict != core.VerdictProven {
		t.Fatalf("expected full owner adjudication to prove L80 allow_boss_derby(140), got res=%+v err=%v", ownerRes, err)
	}

	// SECURITY INVARIANT: delegated BRC-104 callers (RequireExplicitKeyRing=true) MUST be rejected fail-closed even if MaxTier is set.
	if _, err := svc.Adjudicate(ctx, AdjudicateInput{
		Shard:                  shard,
		QueryAtom:              `allow_home_ticket_usd(60)`,
		MaxTier:                &maxTier,
		RequireExplicitKeyRing: true,
	}); !errors.Is(err, ErrCredentialRequired) {
		t.Fatalf("SECURITY REGRESSION: delegated Adjudicate with MaxTier must fail with ErrCredentialRequired, got: %v", err)
	}
	if _, err := svc.AdjudicateBatch(ctx, AdjudicateBatchInput{
		Shard:                  shard,
		Queries:                []AdjudicateBatchQuery{{QueryAtom: `allow_home_ticket_usd(60)`}},
		MaxTier:                &maxTier,
		RequireExplicitKeyRing: true,
	}); !errors.Is(err, ErrCredentialRequired) {
		t.Fatalf("SECURITY REGRESSION: delegated AdjudicateBatch with MaxTier must fail with ErrCredentialRequired, got: %v", err)
	}
}

func TestOwnerKeyRingCacheInvalidatesOnEpochRotate(t *testing.T) {
	ctx := context.Background()
	svc := newBatchTestService(t)
	const shard = "cache-test"

	mt := 25
	kr1, pub1, err := svc.getOrIssueOwnerKeyRing(ctx, shard, &mt)
	if err != nil {
		t.Fatalf("getOrIssueOwnerKeyRing #1: %v", err)
	}
	kr2, pub2, err := svc.getOrIssueOwnerKeyRing(ctx, shard, &mt)
	if err != nil {
		t.Fatalf("getOrIssueOwnerKeyRing #2: %v", err)
	}
	if kr1.SignatureHex != kr2.SignatureHex || kr1.ClearanceRoot != kr2.ClearanceRoot || pub1 != pub2 {
		t.Fatalf("expected second getOrIssueOwnerKeyRing to hit cache (sig1=%s sig2=%s)", kr1.SignatureHex, kr2.SignatureHex)
	}
	if kr1 == kr2 {
		t.Fatalf("expected getOrIssueOwnerKeyRing to return an isolated deep clone, not a shared pointer")
	}

	if _, err := svc.RotateLatticeEpoch(shard); err != nil {
		t.Fatalf("RotateLatticeEpoch: %v", err)
	}
	kr3, _, err := svc.getOrIssueOwnerKeyRing(ctx, shard, &mt)
	if err != nil {
		t.Fatalf("getOrIssueOwnerKeyRing after rotate: %v", err)
	}
	if kr3 == kr1 || len(kr3.Grants) == 0 || kr3.Grants[0].Scope.MaxEpoch <= kr1.Grants[0].Scope.MaxEpoch {
		t.Fatalf("expected cache miss and updated MaxEpoch after RotateLatticeEpoch: before=%+v after=%+v", kr1.Grants, kr3.Grants)
	}
}

func TestIssueKeyRingNormalizesDefaultDomainAndZeroBounds(t *testing.T) {
	ctx := context.Background()
	svc := newBatchTestService(t)
	const shard = "norm-test"

	if _, err := svc.AssertFact(ctx, AssertFactInput{
		Shard: shard,
		Tier:  25,
		Atoms: []string{`home_ticket_usd(60)`},
	}); err != nil {
		t.Fatalf("AssertFact: %v", err)
	}
	if _, err := svc.CommitRules(ctx, CommitRulesInput{
		Shard: shard,
		Tier:  25,
		Rules: []string{`allow_home_ticket_usd(Amt) :- home_ticket_usd(Amt), :le(Amt, 80).`},
	}); err != nil {
		t.Fatalf("CommitRules: %v", err)
	}

	// Simulate a skill-less LLM passing empty principal, zero epoch bounds, and "default" domain.
	kr, err := svc.IssueKeyRing(ctx, lattice.KeyRingRequest{
		Grants: []lattice.KeyRingGrantRequest{{
			Shard:          shard,
			AllowedDomains: []string{"default"},
		}},
	})
	if err != nil {
		t.Fatalf("IssueKeyRing: %v", err)
	}
	res, err := svc.Adjudicate(ctx, AdjudicateInput{
		Shard:     shard,
		QueryAtom: `allow_home_ticket_usd(60)`,
		KeyRing:   kr,
	})
	if err != nil {
		t.Fatalf("Adjudicate: %v", err)
	}
	if res.Verdict != core.VerdictProven {
		t.Fatalf("expected PROVEN with normalized KeyRing, got %s (hint=%q)", res.Verdict, res.DiagnosticHint)
	}
}

func TestAdjudicateAutoMatchesL0ProhibitionWithoutExplicitProhibitionQuery(t *testing.T) {
	ctx := context.Background()
	svc := newBatchTestService(t)
	const shard = "auto-prohib"

	if _, err := svc.AssertFact(ctx, AssertFactInput{
		Shard: shard,
		Tier:  25,
		Atoms: []string{`home_ticket_usd(60)`, `home_ticket_usd(140)`},
	}); err != nil {
		t.Fatalf("AssertFact: %v", err)
	}
	if _, err := svc.CommitRules(ctx, CommitRulesInput{
		Shard: shard,
		Tier:  0,
		Rules: []string{`forbid_home_ticket_usd(Amt) :- home_ticket_usd(Amt), :gt(Amt, 80).`},
	}); err != nil {
		t.Fatalf("CommitRules L0: %v", err)
	}
	// Even a permissive L25 rule cannot override L0 prohibition!
	if _, err := svc.CommitRules(ctx, CommitRulesInput{
		Shard: shard,
		Tier:  25,
		Rules: []string{`allow_home_ticket_usd(Amt) :- home_ticket_usd(Amt), :le(Amt, 500).`},
	}); err != nil {
		t.Fatalf("CommitRules L25: %v", err)
	}

	// Caller omits ProhibitionQueryAtom completely!
	resDeny, err := svc.Adjudicate(ctx, AdjudicateInput{
		Shard:     shard,
		QueryAtom: `allow_home_ticket_usd(140)`,
	})
	if err != nil {
		t.Fatalf("Adjudicate(140): %v", err)
	}
	if resDeny.Verdict != core.VerdictDenied {
		t.Fatalf("expected automatic L0 DENIED for 140 without explicit prohibitionQueryAtom, got %s", resDeny.Verdict)
	}
	if resDeny.Proof == nil || !strings.Contains(resDeny.Proof.DerivedAtom, "forbid_home_ticket_usd(140)") {
		t.Fatalf("expected formal L0 prohibition derivation proof, got %+v", resDeny.Proof)
	}
	if vRes, vErr := svc.VerifyReceipt(ctx, resDeny.ReceiptToken); vErr != nil || !vRes.OK {
		t.Fatalf("VerifyReceipt on auto-DENIED token failed: res=%+v err=%v", vRes, vErr)
	}

	// Below cap (60) is NOT prohibited -> PROVEN!
	resAllow, err := svc.Adjudicate(ctx, AdjudicateInput{
		Shard:     shard,
		QueryAtom: `allow_home_ticket_usd(60)`,
	})
	if err != nil {
		t.Fatalf("Adjudicate(60): %v", err)
	}
	if resAllow.Verdict != core.VerdictProven {
		t.Fatalf("expected PROVEN for 60, got %s", resAllow.Verdict)
	}
}

func TestAdjudicateDeepRecursiveSupplyChainProof(t *testing.T) {
	svc := newBatchTestService(t)
	ctx := context.Background()
	shard := "deep-recursion-cbor-test"

	if _, err := svc.AssertFact(ctx, AssertFactInput{
		Shard: shard,
		Tier:  25,
		Atoms: []string{
			`supplies("n0", "n1")`,
			`supplies("n1", "n2")`,
			`supplies("n2", "n3")`,
			`supplies("n3", "n4")`,
			`supplies("n4", "n5")`,
			`supplies("n5", "phone_x")`,
			`sanctioned("n0")`,
			`registered("phone_x")`,
			`registered("bread_x")`,
		},
	}); err != nil {
		t.Fatalf("AssertFact: %v", err)
	}
	if _, err := svc.CommitRules(ctx, CommitRulesInput{
		Shard: shard,
		Tier:  0,
		Rules: []string{
			`upstream(P, S) :- supplies(S, P).`,
			`upstream(P, S) :- supplies(M, P), upstream(M, S).`,
			`sanctioned_upstream(P) :- upstream(P, S), sanctioned(S).`,
			`forbid_import(P) :- sanctioned_upstream(P).`,
		},
	}); err != nil {
		t.Fatalf("CommitRules L0: %v", err)
	}
	if _, err := svc.CommitRules(ctx, CommitRulesInput{
		Shard: shard,
		Tier:  25,
		Rules: []string{
			`allow_import(P) :- registered(P), !sanctioned_upstream(P).`,
		},
	}); err != nil {
		t.Fatalf("CommitRules L25: %v", err)
	}

	// 8-step deep recursive derivation proof (exceeds bcommon/cbor MaxDepth=16 -> ~27 CBOR levels).
	resDeny, err := svc.Adjudicate(ctx, AdjudicateInput{
		Shard:                shard,
		QueryAtom:            `allow_import("phone_x")`,
		ProhibitionQueryAtom: `forbid_import("phone_x")`,
	})
	if err != nil {
		t.Fatalf("Adjudicate deep recursive DENIED failed: %v", err)
	}
	if resDeny.Verdict != core.VerdictDenied || resDeny.ReceiptToken == "" {
		t.Fatalf("expected DENIED with signed receipt for 6-hop tainted phone_x, got verdict=%s tok=%q", resDeny.Verdict, resDeny.ReceiptToken)
	}
	if vRes, vErr := svc.VerifyReceipt(ctx, resDeny.ReceiptToken); vErr != nil || !vRes.OK {
		t.Fatalf("VerifyReceipt failed on deep recursive proof: res=%+v err=%v", vRes, vErr)
	}

	resAllow, err := svc.Adjudicate(ctx, AdjudicateInput{
		Shard:     shard,
		QueryAtom: `allow_import("bread_x")`,
	})
	if err != nil || resAllow.Verdict != core.VerdictProven {
		t.Fatalf("expected PROVEN for clean bread_x, got res=%+v err=%v", resAllow, err)
	}
}

func TestAutoProhibitionAuditBundleOfflineVerifyDeterministic(t *testing.T) {
	svc := newBatchTestService(t)
	ctx := context.Background()
	shard := "auto-prohib-offline-verify"

	if _, err := svc.AssertFact(ctx, AssertFactInput{
		Shard: shard, Tier: 25,
		Atoms: []string{`home_ticket_usd(140)`},
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.CommitRules(ctx, CommitRulesInput{
		Shard: shard, Tier: 0,
		Rules: []string{`forbid_home_ticket_usd(Amt) :- home_ticket_usd(Amt), :gt(Amt, 80).`},
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.CommitRules(ctx, CommitRulesInput{
		Shard: shard, Tier: 25,
		Rules: []string{`allow_home_ticket_usd(Amt) :- home_ticket_usd(Amt), :le(Amt, 500).`},
	}); err != nil {
		t.Fatal(err)
	}

	// Omit ProhibitionQueryAtom so autoProhibitionCandidates fires.
	res, err := svc.Adjudicate(ctx, AdjudicateInput{
		Shard:     shard,
		QueryAtom: `allow_home_ticket_usd(140)`,
	})
	if err != nil || res.Verdict != core.VerdictDenied || res.Bundle == nil {
		t.Fatalf("expected auto-prohibited DENIED with AuditBundle, got res=%+v err=%v", res, err)
	}
	if len(res.Bundle.Receipt.Derivations) == 0 || res.Bundle.Receipt.Derivations[0].DerivedAtom != `forbid_home_ticket_usd(140)` {
		t.Fatalf("expected exact auto-matched prohibition atom in AuditBundle, got %+v", res.Bundle.Receipt.Derivations)
	}

	// Offline verifycore verification MUST pass deterministically with zero server access!
	vRes, vErr := verifycore.VerifyAuditBundle(ctx, res.Bundle, verifycore.AuditVerifyOptions{
		OfflineStructural: true,
		AllowUnanchored:   true,
	})
	if vErr != nil || vRes == nil || !vRes.OK || vRes.AdjudicationVerdict != string(core.VerdictDenied) {
		t.Fatalf("offline VerifyAuditBundle failed on auto-prohibited DENIED bundle: res=%+v err=%v", vRes, vErr)
	}

	// Tampering DerivedAtom inside the AuditBundle MUST fail closed!
	tampered := *res.Bundle
	tampered.Receipt.Derivations = append([]reasoning.DerivationStep(nil), res.Bundle.Receipt.Derivations...)
	tampered.Receipt.Derivations[0].DerivedAtom = `forbid_home_ticket_usd(141)`
	if tv, tErr := verifycore.VerifyAuditBundle(ctx, &tampered, verifycore.AuditVerifyOptions{
		OfflineStructural: true,
		AllowUnanchored:   true,
	}); tErr == nil && tv != nil && tv.OK {
		t.Fatal("SECURITY FAILURE: tampered prohibition DerivedAtom passed offline verification")
	}
}

func TestOwnerKRCacheConcurrentImmutabilityAndInvalidation(t *testing.T) {
	svc := newBatchTestService(t)
	ctx := context.Background()
	shard := "kr-race-immutability"

	if _, err := svc.AssertFact(ctx, AssertFactInput{
		Shard: shard, Tier: 25,
		Atoms: []string{`tx_limit("usd", 500)`, `req("a", "usd", 100)`},
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.CommitRules(ctx, CommitRulesInput{
		Shard: shard, Tier: 25,
		Rules: []string{`ok_spend(A, C, Amt) :- req(A, C, Amt), tx_limit(C, Max), :le(Amt, Max).`},
	}); err != nil {
		t.Fatal(err)
	}

	// 1. Immutability: mutating a returned KeyRing MUST NOT corrupt the cached entry!
	mt := 25
	kr1, _, err := svc.getOrIssueOwnerKeyRing(ctx, shard, &mt)
	if err != nil {
		t.Fatal(err)
	}
	origTier := kr1.Scope.Grants[0].AllowedTiers[0]
	kr1.Scope.Grants[0].AllowedTiers[0] = 999
	kr1.Grants[0].TierEpochSeeds[999] = nil

	kr2, _, err := svc.getOrIssueOwnerKeyRing(ctx, shard, &mt)
	if err != nil {
		t.Fatal(err)
	}
	if kr2.Scope.Grants[0].AllowedTiers[0] != origTier {
		t.Fatalf("cache immutability violated: expected tier %d, got %d", origTier, kr2.Scope.Grants[0].AllowedTiers[0])
	}
	if _, leaked := kr2.Grants[0].TierEpochSeeds[999]; leaked {
		t.Fatal("cache immutability violated: caller map write leaked into cached KeyRing")
	}

	// 2. Explicit invalidation on RotateLatticeEpoch & CommitPolicy clears cache entries immediately.
	if _, err := svc.RotateLatticeEpoch(shard); err != nil {
		t.Fatal(err)
	}
	svc.ownerKRMu.Lock()
	afterRotate := len(svc.ownerKRCache)
	svc.ownerKRMu.Unlock()
	if afterRotate != 0 {
		t.Fatalf("expected ownerKRCache cleared on RotateLatticeEpoch, still has %d entries", afterRotate)
	}

	// 3. Concurrent AdjudicateBatch stress under -race alongside policy & domain mutations!
	var wg sync.WaitGroup
	errCh := make(chan error, 32)
	for g := 0; g < 12; g++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := 0; i < 3; i++ {
				res, bErr := svc.AdjudicateBatch(ctx, AdjudicateBatchInput{
					Shard:   shard,
					MaxTier: &mt,
					Queries: []AdjudicateBatchQuery{{QueryAtom: `ok_spend("a", "usd", 100)`}},
				})
				if bErr != nil {
					errCh <- bErr
					return
				}
				if len(res.Results) != 1 || res.Results[0].Verdict != core.VerdictProven {
					errCh <- errors.New("unexpected concurrent verdict")
					return
				}
			}
		}()
	}
	wg.Add(1)
	go func() {
		defer wg.Done()
		_ = svc.SetDomainHierarchy(shard, []lattice.DomainEdge{{Parent: "general", Child: "finance"}})
		_, _ = svc.CommitPolicy(ctx, CommitPolicyInput{Name: "default", Merge: true, Rules: []string{`forbid(P, "danger_op", R) :- req_ctx("mode", "strict").`}})
	}()
	wg.Wait()
	close(errCh)
	for e := range errCh {
		t.Fatalf("concurrent AdjudicateBatch race failure: %v", e)
	}
}
