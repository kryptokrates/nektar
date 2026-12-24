package judge

import (
	"context"
	"encoding/hex"
	"testing"

	"github.com/kryptokrates/nektar-core/core"
	"github.com/kryptokrates/nektar-core/lattice"
	"github.com/kryptokrates/nektar/internal/reasoning"
)

func TestR2KeylessKeyRingMathematicalIsolationAndMonotonicity(t *testing.T) {
	ctx := context.Background()
	svc, _ := newTestMemoryService(t)

	signPub, err := svc.port.SigningPubKey(ctx)
	if err != nil {
		t.Fatalf("SigningPubKey: %v", err)
	}
	signerPubHex := hex.EncodeToString(signPub.Compressed())

	// Helper: seal fact or rule under CLKA v4 GGM at exact (epoch, tier, domain) with ECDSA-signed HDP.
	sealRecord := func(shard string, seq int64, epoch uint64, tier int, domain string, isRule bool, text string) SealedLawBookRecord {
		for svc.lattice.CurrentEpoch(shard) < epoch {
			if _, err := svc.lattice.RotateEpoch(shard); err != nil {
				t.Fatalf("RotateEpoch: %v", err)
			}
		}
		provStruct := core.Provenance{Source: "judge-authority", Time: 1700000000, SignerPub: signerPubHex}
		sig, sErr := svc.port.SignDigest(ctx, core.ProvenanceDigest([]byte(text), provStruct))
		if sErr != nil {
			t.Fatalf("SignDigest: %v", sErr)
		}
		provStruct.Signature = sig
		prov := core.SerializeProvenance(provStruct)
		hdp := core.ComputeHDPV2([]byte(text), provStruct)
		var cid [32]byte
		copy(cid[:], hdp)
		env, _, err := svc.lattice.SealFragmentGGM(ctx, lattice.GGMSealInput{
			Shard:     shard,
			Level:     tier,
			Domain:    domain,
			ContentID: cid,
			Plaintext: []byte(text),
		})
		if err != nil {
			t.Fatalf("SealFragmentGGM(%s e=%d L=%d d=%s): %v", shard, epoch, tier, domain, err)
		}
		return SealedLawBookRecord{
			Shard:      shard,
			Seq:        seq,
			Tier:       tier,
			Domain:     domain,
			Epoch:      epoch,
			IsRule:     isRule,
			HDP:        hex.EncodeToString(hdp),
			Provenance: prov,
			Envelope:   env,
		}
	}

	// Verify lattice monotonicity rejects sealing revoked(...) at L80!
	if err := reasoning.ValidateLatticeMonotonicity(80, []string{`revoked("agent-bad")`}, nil); err == nil {
		t.Fatal("expected lattice monotonicity to reject sealing revoked(...) at L80")
	}

	// Build ONE shared encrypted Rules shard across tiers L0, L25, L80 and epochs 1, 2, 3
	// (respecting monotonically advancing lattice epochs: 1 -> 2 -> 3).
	factL0Ep1 := sealRecord("finance", 1, 1, 0, "default", false, `revoked("agent-bad")`)
	factL25Ep2a := sealRecord("finance", 2, 2, 25, "finance/public", false, `entity_role("alice", "analyst")`)
	factL25Ep2b := sealRecord("finance", 3, 2, 25, "finance/public", false, `spend_request("alice", 4000)`)
	factL25Ep2c := sealRecord("finance", 4, 2, 25, "finance/public", false, `spend_request("agent-bad", 500)`)
	factL80Ep2 := sealRecord("finance", 5, 2, 80, "finance/restricted", false, `executive_override("alice", 50000)`)
	ruleL25Ep2 := sealRecord("finance", 10, 2, 25, "finance/public", true,
		`can_spend(Agent, Amt) :- spend_request(Agent, Amt), :le(Amt, 5000), !revoked(Agent).`)
	ruleL80Ep2 := sealRecord("finance", 11, 2, 80, "finance/restricted", true,
		`can_override(Agent, Amt) :- executive_override(Agent, Lim), spend_request(Agent, Amt), :le(Amt, Lim), !revoked(Agent).`)
	// Advance to epoch 3 (beyond Analyst's MaxEpoch=2):
	factL25Ep3 := sealRecord("finance", 6, 3, 25, "finance/public", false, `spend_request("alice", 4500)`)

	factRecords := []SealedLawBookRecord{factL0Ep1, factL25Ep2a, factL25Ep2b, factL25Ep2c, factL80Ep2, factL25Ep3}
	ruleRecords := []SealedLawBookRecord{ruleL25Ep2, ruleL80Ep2}

	// Issue signed KeyRing #1: Analyst — finance, epochs [1..2] ONLY, tiers [0, 25], domains [default, finance/public].
	analystKR, err := svc.IssueKeyRing(ctx, lattice.KeyRingRequest{
		PrincipalPubHex: "02aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
		Grants: []lattice.KeyRingGrantRequest{{
			Shard:          "finance",
			MinEpoch:       1,
			MaxEpoch:       2,
			AllowedTiers:   []int{0, 25},
			AllowedDomains: []string{"default", "finance/public"},
		}},
	})
	if err != nil {
		t.Fatalf("IssueKeyRing(analyst): %v", err)
	}

	// External KeyRing export MUST reject Locked Vault (Tier 80) unless AllowOwnerVaultInternal is set (Spec 03 I2).
	if _, err := svc.IssueKeyRing(ctx, lattice.KeyRingRequest{
		PrincipalPubHex: "02bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb",
		Grants: []lattice.KeyRingGrantRequest{{
			Shard:          "finance",
			MinEpoch:       1,
			MaxEpoch:       3,
			AllowedTiers:   []int{0, 25, 80},
			AllowedDomains: []string{"default", "finance/public", "finance/restricted"},
		}},
	}); err == nil {
		t.Fatal("SECURITY FAILURE: external IssueKeyRing allowed exporting Locked Vault tier 80")
	}

	// Issue signed KeyRing #2: Owner-internal Compliance KeyRing — finance, epochs [1..3], tiers [0, 25, 80], both domains.
	complianceKR, err := svc.IssueKeyRing(ctx, lattice.KeyRingRequest{
		PrincipalPubHex:         "02bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb",
		AllowOwnerVaultInternal: true,
		Grants: []lattice.KeyRingGrantRequest{{
			Shard:          "finance",
			MinEpoch:       1,
			MaxEpoch:       3,
			AllowedTiers:   []int{0, 25, 80},
			AllowedDomains: []string{"default", "finance/public", "finance/restricted"},
		}},
	})
	if err != nil {
		t.Fatalf("IssueKeyRing(compliance): %v", err)
	}
	if analystKR.ClearanceRoot == complianceKR.ClearanceRoot {
		t.Fatal("distinct clearances must produce distinct ClearanceRoots")
	}

	issuerPub, err := svc.port.SigningPubKey(ctx)
	if err != nil {
		t.Fatalf("SigningPubKey: %v", err)
	}
	issuerPubHex := hex.EncodeToString(issuerPub.Compressed())

	// 1. Analyst runs PURE KEYLESS EvaluateLawBookWithKeyRing (zero svc/lattice/wallet access!):
	// (a) L25 epoch 2 spend_request("alice", 4000) -> PROVEN!
	resA1, err := EvaluateLawBookWithKeyRing(KeylessEvalInput{
		Shard:                "finance",
		KeyRing:              analystKR,
		ExpectedIssuerPubHex: issuerPubHex,
		FactRecords:          factRecords,
		RuleRecords:          ruleRecords,
		QueryAtom:            `can_spend("alice", 4000)`,
	})
	if err != nil {
		t.Fatalf("analyst can_spend(alice, 4000): %v", err)
	}
	if !resA1.Entailed || resA1.Proof == nil {
		t.Fatalf("expected analyst to prove can_spend(alice, 4000), got entailed=%v facts=%d (%v) rules=%d (%v)",
			resA1.Entailed, resA1.UnlockedFactCount, resA1.DecryptedFactsByTier, resA1.UnlockedRuleCount, resA1.DecryptedRulesByTier)
	}
	// (b) L0 revocation blocks agent-bad even at Analyst clearance (monotone safety!):
	resA2, err := EvaluateLawBookWithKeyRing(KeylessEvalInput{
		Shard:                "finance",
		KeyRing:              analystKR,
		ExpectedIssuerPubHex: issuerPubHex,
		FactRecords:          factRecords,
		RuleRecords:          ruleRecords,
		QueryAtom:            `can_spend("agent-bad", 500)`,
	})
	if err != nil {
		t.Fatalf("analyst can_spend(agent-bad, 500): %v", err)
	}
	if resA2.Entailed {
		t.Fatal("SECURITY FAILURE: revoked agent-bad was proven despite L0 prohibition!")
	}
	// (c) L80 restricted rule/fact -> MATHEMATICALLY UNPROVABLE for Analyst!
	resA3, err := EvaluateLawBookWithKeyRing(KeylessEvalInput{
		Shard:                "finance",
		KeyRing:              analystKR,
		ExpectedIssuerPubHex: issuerPubHex,
		FactRecords:          factRecords,
		RuleRecords:          ruleRecords,
		QueryAtom:            `can_override("alice", 4000)`,
	})
	if err != nil {
		t.Fatalf("analyst can_override: %v", err)
	}
	if resA3.Entailed {
		t.Fatal("SECURITY FAILURE: Analyst L25 KeyRing derived L80 restricted conclusion!")
	}
	// (d) Epoch 3 fact (> MaxEpoch=2) -> MATHEMATICALLY UNPROVABLE for Analyst!
	resA4, err := EvaluateLawBookWithKeyRing(KeylessEvalInput{
		Shard:                "finance",
		KeyRing:              analystKR,
		ExpectedIssuerPubHex: issuerPubHex,
		FactRecords:          factRecords,
		RuleRecords:          ruleRecords,
		QueryAtom:            `can_spend("alice", 4500)`,
	})
	if err != nil {
		t.Fatalf("analyst epoch-3 check: %v", err)
	}
	if resA4.Entailed {
		t.Fatal("SECURITY FAILURE: Analyst [1..2] KeyRing unlocked epoch 3 fact past MaxEpoch!")
	}

	// 2. Compliance Officer runs against the EXACT SAME encrypted records:
	// Unlocks L80 rule+fact AND epoch 3 fact -> PROVEN!
	resC1, err := EvaluateLawBookWithKeyRing(KeylessEvalInput{
		Shard:                "finance",
		KeyRing:              complianceKR,
		ExpectedIssuerPubHex: issuerPubHex,
		FactRecords:          factRecords,
		RuleRecords:          ruleRecords,
		QueryAtom:            `can_override("alice", 4500)`,
	})
	if err != nil {
		t.Fatalf("compliance can_override(alice, 4500): %v", err)
	}
	if !resC1.Entailed || resC1.Proof == nil || resC1.DerivationDigest == "" {
		t.Fatalf("expected Compliance KeyRing to prove L80+epoch3 can_override(alice, 4500), got entailed=%v", resC1.Entailed)
	}
	if resC1.RulesDAG == nil || resC1.ABoxIndex == nil {
		t.Fatal("expected non-nil TieredRulesDAG and ShardABoxIndex in KeylessEvalResult")
	}
}

func TestMixedCustodyShardSkipsForeignRecordsAndFailsClosedOnTamper(t *testing.T) {
	ctx := context.Background()
	oldSvc, _ := newTestMemoryService(t)
	newSvc, _ := newTestMemoryService(t)

	if _, err := oldSvc.AssertFact(ctx, AssertFactInput{
		Shard:  "default",
		Tier:   25,
		Domain: "general",
		Atoms:  []string{`legacy_embedded_fact("old")`},
	}); err != nil {
		t.Fatalf("oldSvc AssertFact: %v", err)
	}
	if _, err := newSvc.AssertFact(ctx, AssertFactInput{
		Shard:  "default",
		Tier:   0,
		Domain: "general",
		Atoms:  []string{`desktop_fact("active")`},
	}); err != nil {
		t.Fatalf("newSvc AssertFact: %v", err)
	}

	oldFacts, _, _, err := oldSvc.LoadEncryptedLawBookRecords(ctx, "default", 0)
	if err != nil || len(oldFacts) != 1 {
		t.Fatalf("oldSvc LoadEncryptedLawBookRecords: len=%d err=%v", len(oldFacts), err)
	}
	newFacts, _, manifests, err := newSvc.LoadEncryptedLawBookRecords(ctx, "default", 0)
	if err != nil || len(newFacts) != 1 {
		t.Fatalf("newSvc LoadEncryptedLawBookRecords: len=%d err=%v", len(newFacts), err)
	}
	// Combine historical embedded-wallet record + active BSV Desktop record in one mixed-custody shard!
	mixedFacts := []SealedLawBookRecord{oldFacts[0], newFacts[0]}

	ownerKR, err := newSvc.IssueOwnerKeyRing(ctx, "default", 1, 1, []int{0, 25}, []string{"general"})
	if err != nil {
		t.Fatalf("newSvc IssueOwnerKeyRing: %v", err)
	}

	// 1. Modern KeyRing carrying CounterpartyPub cleanly skips old embedded record and proves desktop_fact("active")!
	res, err := EvaluateLawBookWithKeyRing(KeylessEvalInput{
		Shard:                "default",
		KeyRing:              ownerKR,
		ExpectedIssuerPubHex: ownerKR.IssuerPubHex,
		Manifests:            manifests,
		FactRecords:          mixedFacts,
		QueryAtom:            `desktop_fact("active")`,
	})
	if err != nil || !res.Entailed {
		t.Fatalf("expected mixed-custody evaluation to succeed and prove desktop_fact: res=%+v err=%v", res, err)
	}

	// 2. Legacy pre-CounterpartyPub KeyRing (CounterpartyPub cleared) ALSO cleanly skips foreign-signer old record!
	legacyKR := *ownerKR
	legacyKR.Grants = append([]lattice.ClearanceGrant(nil), ownerKR.Grants...)
	legacyKR.Grants[0].CounterpartyPub = ""
	resLegacy, err := EvaluateLawBookWithKeyRing(KeylessEvalInput{
		Shard:                "default",
		KeyRing:              &legacyKR,
		ExpectedIssuerPubHex: legacyKR.IssuerPubHex,
		Manifests:            manifests,
		FactRecords:          mixedFacts,
		QueryAtom:            `desktop_fact("active")`,
	})
	if err != nil || !resLegacy.Entailed {
		t.Fatalf("expected legacy KeyRing mixed-custody evaluation to succeed: res=%+v err=%v", resLegacy, err)
	}

	// 3. Tampering 1 byte of the active-custody record MUST STILL FAIL CLOSED!
	tamperedNew := newFacts[0]
	envCopy := *tamperedNew.Envelope
	ctBytes, dErr := hex.DecodeString(envCopy.Ciphertext)
	if dErr != nil || len(ctBytes) == 0 {
		t.Fatalf("decode ciphertext: %v", dErr)
	}
	ctBytes[0] ^= 0xff
	envCopy.Ciphertext = hex.EncodeToString(ctBytes)
	tamperedNew.Envelope = &envCopy
	if _, err := EvaluateLawBookWithKeyRing(KeylessEvalInput{
		Shard:                "default",
		KeyRing:              ownerKR,
		ExpectedIssuerPubHex: ownerKR.IssuerPubHex,
		Manifests:            manifests,
		FactRecords:          []SealedLawBookRecord{oldFacts[0], tamperedNew},
		QueryAtom:            `desktop_fact("active")`,
	}); err == nil {
		t.Fatal("SECURITY FAILURE: tampered active-custody record did not fail closed!")
	}
}
