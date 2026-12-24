package judge

import (
	"context"
	"encoding/hex"
	"github.com/kryptokrates/nektar/internal/reasoning"
	"github.com/kryptokrates/nektar/internal/verifycore"
	"strings"
	"sync"
	"testing"

	"github.com/kryptokrates/nektar-core/protocol"
)

func TestR3LawBookStrictTypedFactsSchemaGateAndZeroTOCTOU(t *testing.T) {
	ctx := context.Background()
	svc, _ := newTestMemoryService(t)

	// 1. Raw unstructured English prose MUST be rejected deterministically!
	if _, err := svc.AssertFact(ctx, AssertFactInput{
		Shard: "compliance",
		Tier:  25,
		Atoms: []string{"Alice's favourite phone is the iPhone 17."},
	}); err == nil {
		t.Fatal("expected AssertFact to reject raw English prose")
	}

	// 2. Lattice monotonicity MUST reject sealing revoked(...) above L0!
	if _, err := svc.AssertFact(ctx, AssertFactInput{
		Shard: "compliance",
		Tier:  80,
		Atoms: []string{`revoked("agent-bad")`},
	}); err == nil {
		t.Fatal("expected AssertFact to reject L80 prohibition atom")
	}

	// 3. Commit predicate schemas at L0, then verify valid vs mismatched CanonicalAssertion!
	if _, err := svc.AssertFact(ctx, AssertFactInput{
		Shard: "compliance",
		Tier:  0,
		Atoms: []string{
			reasoning.FormatPredicateSchemaAtom("favourite_phone", "person", "smartphone"),
			reasoning.FormatPredicateSchemaAtom("favourite_car", "person", "vehicle"),
		},
	}); err != nil {
		t.Fatalf("AssertFact(schemas): %v", err)
	}

	okRes, err := svc.AssertFact(ctx, AssertFactInput{
		Shard:      "compliance",
		Tier:       25,
		Annotation: "Recorded from verified customer preference form (non-executable display note).",
		Assertions: []protocol.CanonicalAssertion{{
			ID:          "A042",
			Subject:     "Alice",
			SubjectType: "person",
			Predicate:   "favourite_phone",
			Object:      "iPhone 17",
			ObjectType:  "smartphone",
			Polarity:    "affirmative",
			EvidenceRef: "E042",
		}},
	})
	if err != nil {
		t.Fatalf("AssertFact(valid assertion): %v", err)
	}
	if okRes.ABoxRoot == "" || okRes.ABoxRoot == strings.Repeat("0", 64) {
		t.Fatalf("expected non-zero ABoxRoot, got %q", okRes.ABoxRoot)
	}

	// Mismatched type: favourite_car with smartphone != vehicle MUST abort BEFORE writing!
	if _, err := svc.AssertFact(ctx, AssertFactInput{
		Shard: "compliance",
		Tier:  25,
		Assertions: []protocol.CanonicalAssertion{{
			ID:          "A043",
			Subject:     "Alice",
			SubjectType: "person",
			Predicate:   "favourite_car",
			Object:      "iPhone 17",
			ObjectType:  "smartphone",
			Polarity:    "affirmative",
			EvidenceRef: "E042",
		}},
	}); err == nil || !strings.Contains(err.Error(), "schema_violation") {
		t.Fatalf("expected schema_violation rejection for favourite_car(smartphone), got err=%v", err)
	}

	// 4. Transactional zero-TOCTOU concurrency test: two goroutines race to commit mutually disjoint facts!
	if _, err := svc.CommitRules(ctx, CommitRulesInput{
		Shard: "toctou",
		Tier:  0,
		Rules: []string{
			`ontology_conflict(X, "disjoint", "status") :- account_state(X, "frozen"), account_state(X, "active").`,
		},
	}); err != nil {
		t.Fatalf("CommitRules(disjoint): %v", err)
	}
	var wg sync.WaitGroup
	errs := make([]error, 2)
	wg.Add(2)
	go func() {
		defer wg.Done()
		_, errs[0] = svc.AssertFact(ctx, AssertFactInput{Shard: "toctou", Tier: 0, Atoms: []string{`account_state("acct-1", "active")`}})
	}()
	go func() {
		defer wg.Done()
		_, errs[1] = svc.AssertFact(ctx, AssertFactInput{Shard: "toctou", Tier: 0, Atoms: []string{`account_state("acct-1", "frozen")`}})
	}()
	wg.Wait()
	succeeded := 0
	for _, e := range errs {
		if e == nil {
			succeeded++
		}
	}
	if succeeded != 1 {
		t.Fatalf("TOCTOU FAILURE: expected exactly 1 concurrent conflicting write to commit and 1 to reject, got succeeded=%d errs=%v", succeeded, errs)
	}

	// 5. Export signed JSON Rules snapshot and verify + replay offline via verifycore!
	lbBytes, man, err := svc.ExportLawBookJSON(ctx, "compliance", nil)
	if err != nil {
		t.Fatalf("ExportLawBookJSON: %v", err)
	}
	pub, err := svc.port.SigningPubKey(ctx)
	if err != nil {
		t.Fatal(err)
	}
	pubHex := hex.EncodeToString(pub.Compressed())
	ver, err := verifycore.VerifyLawBookJSON(lbBytes, pubHex)
	if err != nil || !ver.OK || !ver.SignatureVerified || ver.Manifest.ABoxRoot != man.ABoxRoot {
		t.Fatalf("VerifyLawBookJSON failed: ver=%+v err=%v", ver, err)
	}
	rep, err := verifycore.ReplayQueryAgainstLawBookJSON(lbBytes, `favourite_phone("Alice", "iPhone 17")`, pubHex)
	if err != nil || !rep.Entailed || rep.Verdict != "PROVEN" {
		t.Fatalf("expected offline replay to prove favourite_phone(Alice, iPhone 17), got %+v err=%v", rep, err)
	}

	// 6. Scoped KeyRing export MUST omit node-global PolicyDAG rules; owner export MUST drop rules scoped to other shards.
	if _, err := svc.CommitPolicy(ctx, CommitPolicyInput{
		Name:  "default",
		Merge: true,
		Rules: []string{
			`forbid(P, "read", R) :- principal(P, _, _), resource(R, _, _, _), resource_shard(R, "hr-secrets").`,
			`forbid(P, "read", R) :- principal(P, _, _), resource(R, _, _, _), resource_shard(R, "compliance").`,
			`forbid("internal-cfo", "write", R) :- principal("internal-cfo", _, _), resource(R, _, _, _).`,
		},
	}); err != nil {
		t.Fatalf("CommitPolicy: %v", err)
	}
	ownerLB, ownerMan, err := svc.ExportLawBookJSON(ctx, "compliance", nil)
	if err != nil {
		t.Fatalf("owner ExportLawBookJSON: %v", err)
	}
	ownerVer, err := verifycore.VerifyLawBookJSON(ownerLB, pubHex)
	if err != nil || !ownerVer.OK {
		t.Fatalf("owner VerifyLawBookJSON: %v", err)
	}
	joinedOwnerPol := strings.Join(ownerVer.PolicyRules, "\n")
	if strings.Contains(joinedOwnerPol, "hr-secrets") {
		t.Fatalf("SECURITY FAILURE: owner export of compliance leaked hr-secrets policy rule: %s", joinedOwnerPol)
	}
	if !strings.Contains(joinedOwnerPol, "compliance") {
		t.Fatalf("expected owner export to retain compliance-scoped rule, got: %s", joinedOwnerPol)
	}
	if ownerMan.PolicyRuleCount != len(ownerVer.PolicyRules) {
		t.Fatalf("manifest PolicyRuleCount mismatch: %d != %d", ownerMan.PolicyRuleCount, len(ownerVer.PolicyRules))
	}

	buyerKR, err := svc.IssueOwnerKeyRing(ctx, "compliance", 1, 0, []int{0, 25}, nil)
	if err != nil {
		t.Fatalf("IssueOwnerKeyRing: %v", err)
	}
	scopedLB, scopedMan, err := svc.ExportLawBookJSON(ctx, "compliance", buyerKR)
	if err != nil {
		t.Fatalf("scoped ExportLawBookJSON: %v", err)
	}
	if scopedMan.PolicyRuleCount != 0 || scopedMan.PolicyRoot != "" {
		t.Fatalf("SECURITY FAILURE: scoped KeyRing export leaked PolicyDAG metadata: %+v", scopedMan)
	}
	scopedVer, err := verifycore.VerifyLawBookJSON(scopedLB, pubHex)
	if err != nil || !scopedVer.OK || len(scopedVer.PolicyRules) != 0 {
		t.Fatalf("SECURITY FAILURE: scoped KeyRing export must carry 0 policy rules, ver=%+v err=%v", scopedVer, err)
	}
}
