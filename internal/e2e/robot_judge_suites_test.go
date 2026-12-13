package e2e_test

import (
	"context"
	"encoding/hex"
	"path/filepath"
	"strings"
	"testing"

	"github.com/kryptokrates/nektar/internal/bstack"
	"github.com/kryptokrates/nektar/internal/chain"
	"github.com/kryptokrates/nektar/internal/core"
	"github.com/kryptokrates/nektar/internal/lattice"
	"github.com/kryptokrates/nektar/internal/memory"
	"github.com/kryptokrates/nektar/internal/reasoning"
	"github.com/kryptokrates/nektar/internal/store"
	"github.com/kryptokrates/nektar/internal/verifycore"
)

func newRobotJudgeNode(t *testing.T) (*memory.Service, string) {
	t.Helper()
	dir := t.TempDir()
	db, err := store.Open(filepath.Join(dir, "judge.sqlite"))
	if err != nil {
		t.Fatalf("store.Open: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })

	port, err := chain.Open(context.Background(), chain.Config{Network: "memory", DataDir: dir})
	if err != nil {
		t.Fatalf("chain.Open: %v", err)
	}
	t.Cleanup(func() { _ = port.Close() })
	svc, err := memory.New(db, port, bstack.NewGroupRegistry(), bstack.NewMemoryObjectStore(), memory.Config{})
	if err != nil {
		t.Fatalf("memory.New: %v", err)
	}
	t.Cleanup(func() { svc.Close() })
	pub, err := port.SigningPubKey(context.Background())
	if err != nil {
		t.Fatalf("SigningPubKey: %v", err)
	}
	return svc, hex.EncodeToString(pub.Compressed())
}

// Flagship Suite 1 — Autonomous Agent Spend Governor:
// Tests PROVEN (:le + !revoked + !has_newer_revision), UNPROVABLE (over limit + .zip replay),
// DENIED (formal prohibition proof), adversarial EDB negation-omission rejection, and decoupled L1 NektarAutomaton covenant!
func TestSuite1AgentSpendGovernorEndToEnd(t *testing.T) {
	ctx := context.Background()
	svc, pubHex := newRobotJudgeNode(t)

	// 1. Commit L0 safety prohibition & L25 spend policy facts + rules.
	if _, err := svc.AssertFact(ctx, memory.AssertFactInput{
		Shard: "governor",
		Tier:  0,
		Atoms: []string{`revoked("agent-bad")`},
	}); err != nil {
		t.Fatalf("AssertFact(L0 revoked): %v", err)
	}
	if _, err := svc.AssertFact(ctx, memory.AssertFactInput{
		Shard: "governor",
		Tier:  25,
		Atoms: []string{
			reasoning.FormatAssertedFactAtom("tx_limit:eur", 5000, 1),
			`entity_role("agent-1", "trader")`,
			`entity_role("agent-bad", "trader")`,
			`request_spend("agent-1", "eur", 4500)`,
			`request_spend("agent-1", "eur", 9000)`,
			`request_spend("agent-bad", "eur", 500)`,
		},
	}); err != nil {
		t.Fatalf("AssertFact(L25 spend facts): %v", err)
	}
	if _, err := svc.CommitRules(ctx, memory.CommitRulesInput{
		Shard: "governor",
		Tier:  25,
		Rules: []string{
			`can_spend(A, Cur, Amt) :- request_spend(A, Cur, Amt), entity_role(A, "trader"), active_fact("tx_limit:eur", Lim, _), Cur = "eur", :le(Amt, Lim), !revoked(A).`,
		},
	}); err != nil {
		t.Fatalf("CommitRules: %v", err)
	}

	// Anchor onto BSV testchain so AuditBundle carries real NektarAnchor SPV proofs!
	batch, err := svc.AnchorShard(ctx, "governor")
	if err != nil || batch == nil || batch.TxID == "" {
		t.Fatalf("AnchorShard(governor): batch=%+v err=%v", batch, err)
	}

	// 2. Adjudicate 4500 <= 5000 -> PROVEN + standalone offline AuditBundle verification!
	resProven, err := svc.Adjudicate(ctx, memory.AdjudicateInput{
		Shard:                "governor",
		QueryAtom:            `can_spend("agent-1", "eur", 4500)`,
		ProhibitionQueryAtom: `revoked("agent-1")`,
	})
	if err != nil {
		t.Fatalf("Adjudicate(4500): %v", err)
	}
	if resProven.Verdict != core.VerdictProven || resProven.Proof == nil || resProven.Bundle == nil {
		t.Fatalf("expected PROVEN with proof+bundle, got verdict=%s proof=%v", resProven.Verdict, resProven.Proof)
	}
	ver, err := verifycore.VerifyAuditBundle(ctx, resProven.Bundle, verifycore.AuditVerifyOptions{
		OfflineStructural: true,
		AllowUnanchored:   false,
	})
	if err != nil || !ver.OK || !ver.AdjudicationVerified || ver.AdjudicationVerdict != "PROVEN" || ver.ABoxProofsVerified == 0 {
		t.Fatalf("offline VerifyAuditBundle(PROVEN) failed: ver=%+v err=%v", ver, err)
	}

	// 3. Adversarial EDB negation-omission tamper check: stripping ABox negation proofs MUST FAIL CLOSED!
	tampered := *resProven.Bundle
	tampered.ABoxNonMembershipProofs = nil
	tampered.PredicatePartitionProofs = nil
	tampered.BundleHash, _ = verifycore.ComputeAuditBundleHash(tampered)
	if badVer, _ := verifycore.VerifyAuditBundle(ctx, &tampered, verifycore.AuditVerifyOptions{OfflineStructural: true}); badVer != nil && badVer.OK {
		t.Fatalf("SECURITY FAILURE: VerifyAuditBundle accepted PROVEN negation derivation without ABox non-membership proof! %+v", badVer)
	}

	// 4. Adjudicate 9000 > 5000 -> UNPROVABLE (honest attestation + independent .zip Law Book replay!).
	resUnprov, err := svc.Adjudicate(ctx, memory.AdjudicateInput{
		Shard:     "governor",
		QueryAtom: `can_spend("agent-1", "eur", 9000)`,
	})
	if err != nil {
		t.Fatalf("Adjudicate(9000): %v", err)
	}
	if resUnprov.Verdict != core.VerdictUnprovable || !resUnprov.AttestationOnly || !strings.Contains(resUnprov.HonestyNote, "Law Book .zip") {
		t.Fatalf("expected honest UNPROVABLE attestation, got verdict=%s attest=%v note=%q", resUnprov.Verdict, resUnprov.AttestationOnly, resUnprov.HonestyNote)
	}
	verUnprov, err := verifycore.VerifyAuditBundle(ctx, resUnprov.Bundle, verifycore.AuditVerifyOptions{OfflineStructural: true, AllowUnanchored: true})
	if err != nil || !verUnprov.OK || !verUnprov.AttestationOnly || verUnprov.AdjudicationVerdict != "UNPROVABLE" {
		t.Fatalf("offline VerifyAuditBundle(UNPROVABLE) failed: ver=%+v err=%v", verUnprov, err)
	}
	zipBytes, _, err := svc.ExportLawBookZip(ctx, "governor", nil)
	if err != nil {
		t.Fatalf("ExportLawBookZip: %v", err)
	}
	repUnprov, err := verifycore.ReplayQueryAgainstLawBookZip(zipBytes, `can_spend("agent-1", "eur", 9000)`, pubHex)
	if err != nil || repUnprov.Verdict != "UNPROVABLE" {
		t.Fatalf("offline .zip replay expected UNPROVABLE, got %+v err=%v", repUnprov, err)
	}

	// 5. Adjudicate revoked agent-bad -> DENIED with formal prohibition derivation proof!
	resDenied, err := svc.Adjudicate(ctx, memory.AdjudicateInput{
		Shard:                "governor",
		QueryAtom:            `can_spend("agent-bad", "eur", 500)`,
		ProhibitionQueryAtom: `revoked("agent-bad")`,
	})
	if err != nil {
		t.Fatalf("Adjudicate(revoked): %v", err)
	}
	if resDenied.Verdict != core.VerdictDenied || resDenied.Proof == nil {
		t.Fatalf("expected DENIED with formal prohibition proof, got verdict=%s", resDenied.Verdict)
	}
	verDenied, err := verifycore.VerifyAuditBundle(ctx, resDenied.Bundle, verifycore.AuditVerifyOptions{OfflineStructural: true})
	if err != nil || !verDenied.OK || verDenied.AdjudicationVerdict != "DENIED" {
		t.Fatalf("offline VerifyAuditBundle(DENIED) failed: ver=%+v err=%v", verDenied, err)
	}

	// 6. Decoupled L1 NektarAutomaton covenant adapter driven by signed PROVEN verdict!
	auto, err := svc.DeployAutomaton(ctx, memory.DeployAutomatonInput{
		ID:           "escrow-4821",
		Shard:        "governor",
		InitialState: "PENDING",
		FinalStates:  []string{"RELEASED", "BLOCKED"},
		Rules: []memory.AutomatonRuleSpec{
			{FromState: "PENDING", Symbol: "PROVEN:can_spend", ToState: "RELEASED"},
			{FromState: "PENDING", Symbol: "DENIED:can_spend", ToState: "BLOCKED"},
		},
	})
	if err != nil || auto.LockingScriptHex == "" {
		t.Fatalf("DeployAutomaton: auto=%+v err=%v", auto, err)
	}
	stepped, err := svc.StepAutomatonWithVerdict(ctx, memory.StepAutomatonInput{
		ID:         "escrow-4821",
		Symbol:     "PROVEN:can_spend",
		Transition: resProven.Transition,
	})
	if err != nil || stepped.CurrentLabel != "RELEASED" || stepped.StepCount != 1 {
		t.Fatalf("StepAutomatonWithVerdict: stepped=%+v err=%v", stepped, err)
	}
	halted, err := svc.HaltAutomaton(ctx, "escrow-4821")
	if err != nil || !halted.Halted {
		t.Fatalf("HaltAutomaton: halted=%+v err=%v", halted, err)
	}
}

// Flagship Suite 2 — Multi-Clearance GGM KeyRing Mathematical Isolation:
// Analyst (L0+L25, epochs [1..1], finance/public) vs Compliance Officer (L0+L25+L80, epochs [1..2], both domains)
// evaluated against the EXACT SAME encrypted SQLite Law Book!
func TestSuite2MultiClearanceGGMIsolation(t *testing.T) {
	ctx := context.Background()
	svc, _ := newRobotJudgeNode(t)

	// Epoch 1 commits across L0, L25 (finance/public), and L80 (finance/restricted):
	if _, err := svc.AssertFact(ctx, memory.AssertFactInput{
		Shard: "treasury", Tier: 0, Domain: "default",
		Atoms: []string{`revoked("rogue-bot")`},
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.AssertFact(ctx, memory.AssertFactInput{
		Shard: "treasury", Tier: 25, Domain: "finance/public",
		Atoms: []string{`spend_request("alice", 3000)`, `spend_request("rogue-bot", 100)`},
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.AssertFact(ctx, memory.AssertFactInput{
		Shard: "treasury", Tier: 80, Domain: "finance/restricted",
		Atoms: []string{`exec_cap("alice", 50000)`},
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.CommitRules(ctx, memory.CommitRulesInput{
		Shard: "treasury", Tier: 25, Domain: "finance/public",
		Rules: []string{`approved_std(A, Amt) :- spend_request(A, Amt), :le(Amt, 5000), !revoked(A).`},
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.CommitRules(ctx, memory.CommitRulesInput{
		Shard: "treasury", Tier: 80, Domain: "finance/restricted",
		Rules: []string{`approved_exec(A, Amt) :- exec_cap(A, Lim), spend_request(A, Amt), :le(Amt, Lim), !revoked(A).`},
	}); err != nil {
		t.Fatal(err)
	}

	// Rotate lattice to epoch 2 and commit a new L25 fact past Analyst's MaxEpoch=1!
	if _, err := svc.RotateLatticeEpoch("treasury"); err != nil {
		t.Fatalf("RotateLatticeEpoch: %v", err)
	}
	if _, err := svc.AssertFact(ctx, memory.AssertFactInput{
		Shard: "treasury", Tier: 25, Domain: "finance/public",
		Atoms: []string{`spend_request("alice", 4200)`},
	}); err != nil {
		t.Fatal(err)
	}

	analystKR, err := svc.IssueKeyRing(ctx, lattice.KeyRingRequest{
		PrincipalPubHex: "021111111111111111111111111111111111111111111111111111111111111111",
		Grants: []lattice.KeyRingGrantRequest{{
			Shard: "treasury", MinEpoch: 1, MaxEpoch: 1,
			AllowedTiers: []int{0, 25}, AllowedDomains: []string{"default", "finance/public"},
		}},
	})
	if err != nil {
		t.Fatal(err)
	}
	complianceKR, err := svc.IssueKeyRing(ctx, lattice.KeyRingRequest{
		PrincipalPubHex: "022222222222222222222222222222222222222222222222222222222222222222",
		Grants: []lattice.KeyRingGrantRequest{{
			Shard: "treasury", MinEpoch: 1, MaxEpoch: 2,
			AllowedTiers: []int{0, 25, 80}, AllowedDomains: []string{"default", "finance/public", "finance/restricted"},
		}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if analystKR.ClearanceRoot == complianceKR.ClearanceRoot {
		t.Fatal("Analyst and Compliance KeyRings must commit distinct ClearanceRoots")
	}

	// Analyst proves L25 epoch-1 standard spend, CANNOT prove L80 exec override, CANNOT prove epoch-2 spend!
	r1, err := svc.Adjudicate(ctx, memory.AdjudicateInput{Shard: "treasury", KeyRing: analystKR, QueryAtom: `approved_std("alice", 3000)`})
	if err != nil || r1.Verdict != core.VerdictProven {
		t.Fatalf("Analyst expected PROVEN on L25 ep1, got %v err=%v", r1, err)
	}
	r2, err := svc.Adjudicate(ctx, memory.AdjudicateInput{Shard: "treasury", KeyRing: analystKR, QueryAtom: `approved_exec("alice", 3000)`})
	if err != nil || r2.Verdict != core.VerdictUnprovable {
		t.Fatalf("SECURITY FAILURE: Analyst derived L80 restricted rule! verdict=%v err=%v", r2, err)
	}
	r3, err := svc.Adjudicate(ctx, memory.AdjudicateInput{Shard: "treasury", KeyRing: analystKR, QueryAtom: `approved_std("alice", 4200)`})
	if err != nil || r3.Verdict != core.VerdictUnprovable {
		t.Fatalf("SECURITY FAILURE: Analyst [1..1] unlocked epoch 2 fact past MaxEpoch! verdict=%v err=%v", r3, err)
	}
	// L0 monotone revocation still blocks rogue-bot even under Analyst clearance!
	r4, err := svc.Adjudicate(ctx, memory.AdjudicateInput{
		Shard: "treasury", KeyRing: analystKR,
		QueryAtom: `approved_std("rogue-bot", 100)`, ProhibitionQueryAtom: `revoked("rogue-bot")`,
	})
	if err != nil || r4.Verdict != core.VerdictDenied {
		t.Fatalf("expected monotone L0 DENIED for rogue-bot, got %v err=%v", r4, err)
	}

	// Compliance Officer unlocks L80 + epoch 2 -> PROVEN!
	r5, err := svc.Adjudicate(ctx, memory.AdjudicateInput{Shard: "treasury", KeyRing: complianceKR, QueryAtom: `approved_exec("alice", 4200)`})
	if err != nil || r5.Verdict != core.VerdictProven || r5.ClearanceRoot != complianceKR.ClearanceRoot {
		t.Fatalf("Compliance Officer expected PROVEN on L80+ep2, got %v err=%v", r5, err)
	}
}

// Flagship Suite 3 — 10-Year Historical Replay & Monotonic Epoch Revision:
// Commit tx_limit("eur", 5000) at epoch 1 -> Anchor #0; revise to 2000 at epoch 2 -> Anchor #1;
// deterministically replay claim_991 (4000 EUR) at Anchor #0 (PROVEN) vs Anchor #1 (UNPROVABLE)!
func TestSuite3HistoricalReplayAndEpochRevision(t *testing.T) {
	ctx := context.Background()
	svc, pubHex := newRobotJudgeNode(t)

	// Epoch 1 (Anchor #0): limit = 5000 EUR.
	if _, err := svc.AssertFact(ctx, memory.AssertFactInput{
		Shard: "claims", Tier: 25,
		Atoms: []string{
			reasoning.FormatAssertedFactAtom("tx_limit:eur", 5000, 1),
			`payout_request("claim_991", "eur", 4000)`,
		},
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.CommitRules(ctx, memory.CommitRulesInput{
		Shard: "claims", Tier: 25,
		Rules: []string{
			`can_approve_payout(Claim, Amt) :- payout_request(Claim, "eur", Amt), active_fact("tx_limit:eur", Lim, _), :le(Amt, Lim).`,
		},
	}); err != nil {
		t.Fatal(err)
	}
	anc0, err := svc.AnchorShard(ctx, "claims")
	if err != nil || anc0.N != 0 {
		t.Fatalf("AnchorShard #0: anc=%+v err=%v", anc0, err)
	}

	// Epoch 2 (Anchor #1): non-destructive revision lowering limit -> 2000 EUR!
	if _, err := svc.AssertFact(ctx, memory.AssertFactInput{
		Shard: "claims", Tier: 25,
		Atoms: []string{reasoning.FormatAssertedFactAtom("tx_limit:eur", 2000, 2)},
	}); err != nil {
		t.Fatal(err)
	}
	anc1, err := svc.AnchorShard(ctx, "claims")
	if err != nil || anc1.N != 1 {
		t.Fatalf("AnchorShard #1: anc=%+v err=%v", anc1, err)
	}

	// Historical replay at Anchor #0 -> PROVEN with ABoxNoNewerEpochProof verified offline!
	a0 := int64(0)
	resAt0, err := svc.Adjudicate(ctx, memory.AdjudicateInput{
		Shard:     "claims",
		QueryAtom: `can_approve_payout("claim_991", 4000)`,
		AtAnchor:  &a0,
	})
	if err != nil || resAt0.Verdict != core.VerdictProven || resAt0.Bundle == nil {
		t.Fatalf("historical replay at anchor/0 expected PROVEN, got %+v err=%v", resAt0, err)
	}
	if len(resAt0.Bundle.ABoxNoNewerEpochProofs) == 0 {
		t.Fatal("expected ABoxNoNewerEpochProofs for active_fact !has_newer_revision at anchor/0")
	}
	verAt0, err := verifycore.VerifyAuditBundle(ctx, resAt0.Bundle, verifycore.AuditVerifyOptions{OfflineStructural: true})
	if err != nil || !verAt0.OK || verAt0.AdjudicationVerdict != "PROVEN" {
		t.Fatalf("offline VerifyAuditBundle(anchor/0) failed: ver=%+v err=%v", verAt0, err)
	}

	// Historical replay at Anchor #1 (after monotonic revision to 2000) -> UNPROVABLE!
	a1 := int64(1)
	resAt1, err := svc.Adjudicate(ctx, memory.AdjudicateInput{
		Shard:     "claims",
		QueryAtom: `can_approve_payout("claim_991", 4000)`,
		AtAnchor:  &a1,
	})
	if err != nil || resAt1.Verdict != core.VerdictUnprovable {
		t.Fatalf("historical replay at anchor/1 expected UNPROVABLE, got %+v err=%v", resAt1, err)
	}

	// Verify full AdjudicationTransition chain continuity (q0 -> q1 -> q2) with ECDSA signature check!
	chain, err := svc.ListAdjudicationTransitions("claims")
	if err != nil || len(chain) != 2 {
		t.Fatalf("expected 2 chained AdjudicationTransitions, got len=%d err=%v", len(chain), err)
	}
	if _, err := core.VerifyAdjudicationChain(chain, pubHex); err != nil {
		t.Fatalf("VerifyAdjudicationChain failed: %v", err)
	}
}
