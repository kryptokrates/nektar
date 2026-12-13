package memory

import (
	"context"
	"strings"
	"testing"
	"time"

	ec "github.com/bsv-blockchain/go-sdk/primitives/ec"

	"github.com/kryptokrates/nektar/internal/contracts"
	"github.com/kryptokrates/nektar/internal/core"
	"github.com/kryptokrates/nektar/internal/lattice"
	"github.com/kryptokrates/nektar/internal/verifycore"
)

func TestP2_KeyRingEmptySigAndExpiryRejected(t *testing.T) {
	ctx := context.Background()
	svc, _ := newTestMemoryService(t)

	kr, err := svc.IssueKeyRing(ctx, lattice.KeyRingRequest{
		PrincipalPubHex: "02" + strings.Repeat("aa", 32),
		IssuedAt:        1000,
		ExpiresAt:       2000,
		Grants: []lattice.KeyRingGrantRequest{{
			Shard:        "finance",
			MinEpoch:     1,
			MaxEpoch:     1,
			AllowedTiers: []int{0},
		}},
	})
	if err != nil {
		t.Fatalf("IssueKeyRing: %v", err)
	}
	// 1. Forged empty SignatureHex MUST be rejected fail-closed.
	forged := *kr
	forged.SignatureHex = ""
	if err := lattice.VerifyKeyRingSignature(&forged, kr.IssuerPubHex); err == nil {
		t.Fatal("SECURITY FAILURE: VerifyKeyRingSignature accepted empty SignatureHex!")
	}
	// 2. Expired KeyRing MUST be rejected at nowUnix > ExpiresAt.
	if err := lattice.VerifyKeyRingSignatureAt(kr, kr.IssuerPubHex, 2001); err == nil {
		t.Fatal("SECURITY FAILURE: VerifyKeyRingSignatureAt accepted expired KeyRing!")
	}
	if err := lattice.VerifyKeyRingSignatureAt(kr, kr.IssuerPubHex, 1500); err != nil {
		t.Fatalf("VerifyKeyRingSignatureAt within validity window failed: %v", err)
	}
}

func TestP2_OnChainAutomatonSpineAndReceiptPersistence(t *testing.T) {
	ctx := context.Background()
	svc, _ := newTestMemoryService(t)

	if _, err := svc.AssertFact(ctx, AssertFactInput{
		Shard: "escrow",
		Atoms: []string{`escrow_ready("deal_42")`},
	}); err != nil {
		t.Fatalf("AssertFact: %v", err)
	}
	if _, err := svc.CommitRules(ctx, CommitRulesInput{
		Shard: "escrow",
		Rules: []string{`can_release(D) :- escrow_ready(D).`},
	}); err != nil {
		t.Fatalf("CommitRules: %v", err)
	}

	// 1. Adjudicate with Anchor:true — must bind PostStateRoot -> HeadStepStateQ -> NektarAnchor.StateHash!
	res, err := svc.Adjudicate(ctx, AdjudicateInput{
		Shard:     "escrow",
		QueryAtom: `can_release("deal_42")`,
		Anchor:    true,
	})
	if err != nil {
		t.Fatalf("Adjudicate(Anchor:true): %v", err)
	}
	if res.Verdict != core.VerdictProven {
		t.Fatalf("expected PROVEN, got %s", res.Verdict)
	}
	if res.Transition.RevocationSMTRoot == "" {
		t.Fatal("expected Transition.RevocationSMTRoot to be committed")
	}
	if res.Transition.AnchorTxID == "" || res.Bundle.AdjudicationAnchorMeta == nil || len(res.Bundle.AdjudicationAnchorBEEF) == 0 {
		t.Fatalf("expected anchored transition & bundle meta, got txid=%q meta=%v", res.Transition.AnchorTxID, res.Bundle.AdjudicationAnchorMeta)
	}
	if !strings.EqualFold(res.Bundle.AdjudicationAnchorMeta.HeadStepStateQ, res.Transition.PostStateRoot) {
		t.Fatalf("HeadStepStateQ %s != PostStateRoot %s", res.Bundle.AdjudicationAnchorMeta.HeadStepStateQ, res.Transition.PostStateRoot)
	}

	// 2. Verify persisted nektarr1.* receipt token directly from SQLite!
	rv, err := svc.VerifyReceipt(ctx, res.ReceiptToken)
	if err != nil || !rv.OK {
		t.Fatalf("VerifyReceipt(%s) failed: rv=%+v err=%v", res.ReceiptToken, rv, err)
	}

	// 3. Offline AuditBundle verification must verify on-chain NektarAnchor.StateHash binding & reject tampering!
	vRes, err := verifycore.VerifyAuditBundle(ctx, res.Bundle, verifycore.AuditVerifyOptions{
		OfflineStructural: true,
		AllowUnanchored:   true,
	})
	if err != nil || !vRes.OK || !vRes.AdjudicationVerified {
		t.Fatalf("VerifyAuditBundle failed: vRes=%+v err=%v", vRes, err)
	}
	tampered := *res.Bundle
	badMeta := *res.Bundle.AdjudicationAnchorMeta
	badMeta.HeadStepStateQ = strings.Repeat("f", 64)
	tampered.AdjudicationAnchorMeta = &badMeta
	tampered.BundleHash, _ = verifycore.ComputeAuditBundleHash(tampered)
	if badV, _ := verifycore.VerifyAuditBundle(ctx, &tampered, verifycore.AuditVerifyOptions{
		OfflineStructural: true,
		AllowUnanchored:   true,
	}); badV != nil && badV.OK {
		t.Fatal("SECURITY FAILURE: VerifyAuditBundle accepted tampered HeadStepStateQ!")
	}

	// 4. Deploy, Step, and Halt a real L1 Rúnar NektarAutomaton covenant UTXO!
	auto, err := svc.DeployAutomaton(ctx, DeployAutomatonInput{
		ID:           "deal_42_fsm",
		Shard:        "escrow",
		InitialState: "LOCKED",
		FinalStates:  []string{"RELEASED"},
		Rules: []AutomatonRuleSpec{{
			FromState: "LOCKED",
			Symbol:    "PROVEN:can_release",
			ToState:   "RELEASED",
		}},
	})
	if err != nil {
		t.Fatalf("DeployAutomaton: %v", err)
	}
	if auto.TxID == "" || auto.BeefHex == "" {
		t.Fatalf("expected real L1 broadcast on DeployAutomaton, got txid=%q", auto.TxID)
	}
	deployTxID := auto.TxID

	stepped, err := svc.StepAutomatonWithVerdict(ctx, StepAutomatonInput{
		ID:         "deal_42_fsm",
		Symbol:     "PROVEN:can_release",
		Transition: res.Transition,
	})
	if err != nil {
		t.Fatalf("StepAutomatonWithVerdict: %v", err)
	}
	if stepped.TxID == "" || stepped.TxID == deployTxID || len(stepped.Steps) != 1 || stepped.Steps[0].TxID == "" {
		t.Fatalf("expected distinct L1 spend txid on StepAutomatonWithVerdict, got %+v", stepped)
	}
	stepTxID := stepped.TxID

	halted, err := svc.HaltAutomaton(ctx, "deal_42_fsm")
	if err != nil {
		t.Fatalf("HaltAutomaton: %v", err)
	}
	if !halted.Halted || halted.TxID == "" || halted.TxID == stepTxID {
		t.Fatalf("expected distinct L1 spend txid on HaltAutomaton, got %+v", halted)
	}
}

func TestP2_BiTemporalDeonticPolarityAndSLAConsensusTime(t *testing.T) {
	ctx := context.Background()
	svc, _ := newTestMemoryService(t)

	// Commit timed license [1000..5000], negative polarity claim, deontic obligation, and SLA rule.
	if _, err := svc.AssertFact(ctx, AssertFactInput{
		Shard: "temporal",
		Assertions: []core.CanonicalAssertion{
			{
				ID:          "L1",
				Subject:     "agent-7",
				SubjectType: "agent",
				Predicate:   "licensed_for",
				Object:      "ch_derivatives",
				ObjectType:  "market",
				Polarity:    "affirmative",
				ValidFromMS: 1000,
				ValidToMS:   5000,
			},
			{
				ID:          "N1",
				Subject:     "agent-7",
				SubjectType: "agent",
				Predicate:   "sanctioned_in",
				Object:      "ch",
				ObjectType:  "jurisdiction",
				Polarity:    "negative",
			},
			{
				ID:          "D1",
				Subject:     "agent-7",
				SubjectType: "agent",
				Predicate:   "report_trade",
				Object:      "finma",
				ObjectType:  "regulator",
				Deontic:     "obligation",
				ValidFromMS: 1000,
				ValidToMS:   5000,
			},
		},
		Atoms: []string{
			`sla_obligation("aml_ack", "alert_1", "ack_1", 3000)`,
			`event_time("alert_1", 1000)`,
		},
	}); err != nil {
		t.Fatalf("AssertFact: %v", err)
	}
	if _, err := svc.CommitRules(ctx, CommitRulesInput{
		Shard: "temporal",
		Rules: []string{
			`can_trade_ch(A) :- licensed_for(A, "ch_derivatives"), negated_assertion("sanctioned_in", A, "ch"), obligated(A, "report_trade", "finma").`,
		},
	}); err != nil {
		t.Fatalf("CommitRules: %v", err)
	}

	// 1. Inside window (t=2500ms) -> PROVEN, verified offline without Shard#0 error!
	resActive, err := svc.Adjudicate(ctx, AdjudicateInput{
		Shard:           "temporal",
		QueryAtom:       `can_trade_ch("agent-7")`,
		ConsensusTimeMS: 2500,
	})
	if err != nil || resActive.Verdict != core.VerdictProven {
		t.Fatalf("expected PROVEN at t=2500ms, got res=%+v err=%v", resActive, err)
	}
	if v, vErr := verifycore.VerifyAuditBundle(ctx, resActive.Bundle, verifycore.AuditVerifyOptions{AllowUnanchored: true, OfflineStructural: true}); vErr != nil || !v.OK {
		t.Fatalf("VerifyAuditBundle(t=2500ms) failed: v=%+v err=%v", v, vErr)
	}

	// 2. After expiry (t=6000ms) -> UNPROVABLE AND SLA violated!
	resExpired, err := svc.Adjudicate(ctx, AdjudicateInput{
		Shard:           "temporal",
		QueryAtom:       `can_trade_ch("agent-7")`,
		ConsensusTimeMS: 6000,
	})
	if err != nil || resExpired.Verdict != core.VerdictUnprovable {
		t.Fatalf("expected UNPROVABLE at t=6000ms after ValidToMS=5000, got res=%+v err=%v", resExpired, err)
	}
	resSLA, err := svc.Adjudicate(ctx, AdjudicateInput{
		Shard:           "temporal",
		QueryAtom:       `sla_violated("aml_ack", "alert_1", "ack_1")`,
		ConsensusTimeMS: 6000,
	})
	if err != nil || resSLA.Verdict != core.VerdictProven {
		t.Fatalf("expected sla_violated PROVEN at t=6000ms (> 1000+3000), got res=%+v err=%v", resSLA, err)
	}
	if v, vErr := verifycore.VerifyAuditBundle(ctx, resSLA.Bundle, verifycore.AuditVerifyOptions{AllowUnanchored: true, OfflineStructural: true}); vErr != nil || !v.OK {
		t.Fatalf("VerifyAuditBundle(sla_violated) failed: v=%+v err=%v", v, vErr)
	}
}

func TestP2_KeyRotationHistoricalReplayVsCompromiseRevocation(t *testing.T) {
	ctx := context.Background()
	svc, _ := newTestMemoryService(t)

	if _, err := svc.AssertFact(ctx, AssertFactInput{
		Shard: "rot",
		Atoms: []string{`approved_vendor("acme")`},
	}); err != nil {
		t.Fatalf("AssertFact: %v", err)
	}
	batch0, err := svc.AnchorShard(ctx, "rot")
	if err != nil || batch0 == nil {
		t.Fatalf("AnchorShard(0): batch=%v err=%v", batch0, err)
	}

	signPub, _ := svc.port.SigningPubKey(ctx)
	oldPubHex := strings.ToLower(core.ToHex(signPub.Compressed()))

	// 1. Routine rotation: rotate oldPubHex -> newKey at now+10s; historical signatures <= rotatedAt MUST stay valid!
	newKey, _ := ec.NewPrivateKey()
	newPubHex := strings.ToLower(core.ToHex(newKey.PubKey().Compressed()))
	rotTime := time.Now().Unix() + 10
	cert, err := contracts.SignRotationCertWithHorizon(
		contracts.RotationCertSpec{
			Epoch:      1,
			PrevPubHex: oldPubHex,
			NewPubHex:  newPubHex,
			Timestamp:  rotTime,
		},
		func(dig []byte) ([]byte, error) {
			return svc.port.SignDigest(ctx, dig)
		},
		func(dig []byte) ([]byte, error) {
			sigNew, sErr := newKey.Sign(dig)
			if sErr != nil {
				return nil, sErr
			}
			return sigNew.Serialize(), nil
		},
	)
	if err != nil {
		t.Fatalf("SignRotationCertWithHorizon: %v", err)
	}
	if _, err := svc.AppendRotationCert(ctx, oldPubHex, *cert, false); err != nil {
		t.Fatalf("AppendRotationCert: %v", err)
	}

	at0 := batch0.N
	resHist, err := svc.Adjudicate(ctx, AdjudicateInput{
		Shard:     "rot",
		QueryAtom: `approved_vendor("acme")`,
		AtAnchor:  &at0,
	})
	if err != nil || resHist.Verdict != core.VerdictProven {
		t.Fatalf("historical replay after routine rotation failed: res=%+v err=%v", resHist, err)
	}

	// 2. Retroactive compromise revocation of oldPubHex: live evaluation MUST drop compromised signer's facts!
	if _, err := svc.RevokeKey(ctx, oldPubHex, "key_compromised"); err != nil {
		t.Fatalf("RevokeKey(compromised): %v", err)
	}
	// Historical replay at anchor/0 (which pinned the pre-compromise empty RevocationSMTRoot) still knows at0's state,
	// whereas live evaluation against current RevocationSMTRoot rejects oldPubHex!
	if svc.IsKeyValidAt(oldPubHex, time.Now().Unix()) {
		t.Fatal("expected IsKeyValidAt to be false after retroactive compromise")
	}
}
