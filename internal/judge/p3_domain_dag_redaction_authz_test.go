package judge

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	ec "github.com/bsv-blockchain/go-sdk/primitives/ec"

	"github.com/kryptokrates/nektar-core/core"
	"github.com/kryptokrates/nektar-core/lattice"
	"github.com/kryptokrates/nektar/internal/policy"
	"github.com/kryptokrates/nektar/internal/verifycore"

	"github.com/kryptokrates/nektar-core/protocol"
)

func TestP3_GGMDomainDAGDownwardUnwrapAndTwoPartyECDH(t *testing.T) {
	ctx := context.Background()
	svc, _ := newTestMemoryService(t)

	// 1. Configure 3-level Domain DAG: finance -> finance/eu -> finance/eu/aml + external 2-party ECDH counterparty!
	cpKey, _ := ec.NewPrivateKey()
	cpPubHex := core.ToHex(cpKey.PubKey().Compressed())
	if err := svc.SetDomainHierarchy("reg", []lattice.DomainEdge{
		{Parent: "finance", Child: "finance/eu"},
		{Parent: "finance/eu", Child: "finance/eu/aml"},
	}); err != nil {
		t.Fatalf("SetDomainHierarchy: %v", err)
	}
	if err := svc.SetCounterpartyPub("reg", cpPubHex); err != nil {
		t.Fatalf("SetCounterpartyPub: %v", err)
	}

	// Commit leaf fact deep in finance/eu/aml at Tier 50 and rule in finance/eu at Tier 25.
	if _, err := svc.AssertFact(ctx, AssertFactInput{
		Shard:  "reg",
		Domain: "finance/eu/aml",
		Tier:   50,
		Atoms:  []string{`kyc_cleared("client_99")`},
	}); err != nil {
		t.Fatalf("AssertFact(finance/eu/aml): %v", err)
	}
	if _, err := svc.CommitRules(ctx, CommitRulesInput{
		Shard:  "reg",
		Domain: "finance/eu",
		Tier:   25,
		Rules:  []string{`aml_approved(C) :- kyc_cleared(C).`},
	}); err != nil {
		t.Fatalf("CommitRules(finance/eu): %v", err)
	}

	// 2. Grant ONLY parent domain "finance" (Tiers 0, 25, 50) -> must downward-unwrap finance/eu AND finance/eu/aml!
	parentKR, err := svc.IssueKeyRing(ctx, lattice.KeyRingRequest{
		PrincipalPubHex: cpPubHex,
		Grants: []lattice.KeyRingGrantRequest{{
			Shard:           "reg",
			MinEpoch:        1,
			MaxEpoch:        1,
			AllowedTiers:    []int{0, 25, 50},
			AllowedDomains:  []string{"finance"},
			CounterpartyPub: cpPubHex,
		}},
	})
	if err != nil {
		t.Fatalf("IssueKeyRing(parent finance): %v", err)
	}
	resParent, err := svc.Adjudicate(ctx, AdjudicateInput{
		Shard:     "reg",
		QueryAtom: `aml_approved("client_99")`,
		KeyRing:   parentKR,
	})
	if err != nil || resParent.Verdict != protocol.VerdictProven {
		t.Fatalf("expected parent finance KeyRing to unwrap finance/eu & finance/eu/aml -> PROVEN, got res=%+v err=%v", resParent, err)
	}
	if resParent.DerivedTier != 50 {
		t.Fatalf("expected DerivedTier=50 (max of L50 fact and L25 rule), got %d", resParent.DerivedTier)
	}

	// 3. Grant ONLY leaf domain "finance/eu/aml" -> upward traversal to "finance/eu" rule MUST fail -> UNPROVABLE!
	leafOnlyKR, err := svc.IssueKeyRing(ctx, lattice.KeyRingRequest{
		PrincipalPubHex: cpPubHex,
		Grants: []lattice.KeyRingGrantRequest{{
			Shard:           "reg",
			MinEpoch:        1,
			MaxEpoch:        1,
			AllowedTiers:    []int{0, 25, 50},
			AllowedDomains:  []string{"finance/eu/aml"},
			CounterpartyPub: cpPubHex,
		}},
	})
	if err != nil {
		t.Fatalf("IssueKeyRing(leaf finance/eu/aml): %v", err)
	}
	resLeaf, err := svc.Adjudicate(ctx, AdjudicateInput{
		Shard:     "reg",
		QueryAtom: `aml_approved("client_99")`,
		KeyRing:   leafOnlyKR,
	})
	if err != nil || resLeaf.Verdict != protocol.VerdictUnprovable {
		t.Fatalf("expected leaf-only KeyRing to fail upward domain unwrap -> UNPROVABLE, got res=%+v err=%v", resLeaf, err)
	}
}

func TestP3_PartiallyRedactedAttestationAndKeylessSealedReplay(t *testing.T) {
	ctx := context.Background()
	svc, _ := newTestMemoryService(t)

	// Commit L80 secret fact and L0 rule.
	if _, err := svc.AssertFact(ctx, AssertFactInput{
		Shard: "classified",
		Tier:  80,
		Atoms: []string{`secret_reserve("vault_ch", 9000000)`},
	}); err != nil {
		t.Fatalf("AssertFact(L80): %v", err)
	}
	if _, err := svc.CommitRules(ctx, CommitRulesInput{
		Shard: "classified",
		Tier:  0,
		Rules: []string{`solvent(V) :- secret_reserve(V, Amt), :ge(Amt, 1000000).`},
	}); err != nil {
		t.Fatalf("CommitRules: %v", err)
	}

	// Adjudicate with MaxDisclosedTier=25: L80 plaintext MUST NOT appear in .receipt.json, only SealedEnvelope!
	maxTier := 25
	res, err := svc.Adjudicate(ctx, AdjudicateInput{
		Shard:            "classified",
		QueryAtom:        `solvent("vault_ch")`,
		MaxDisclosedTier: &maxTier,
	})
	if err != nil || res.Verdict != protocol.VerdictProven {
		t.Fatalf("Adjudicate(MaxDisclosedTier=25): res=%+v err=%v", res, err)
	}
	if !res.PartiallyRedacted || res.DerivedTier != 80 {
		t.Fatalf("expected PartiallyRedacted=true DerivedTier=80, got %+v", res)
	}
	rawBundle, _ := json.Marshal(res.Bundle)
	if strings.Contains(string(rawBundle), "9000000") || strings.Contains(string(rawBundle), "vault_ch\" , 9000000") {
		t.Fatalf("PRIVACY LEAK: L80 plaintext leaked in partially redacted AuditBundle!")
	}

	// 1. Public verifier WITHOUT L80 KeyRing gets honest PARTIALLY_REDACTED_ATTESTATION + verified azr\x01 receipt!
	vPublic, err := verifycore.VerifyAuditBundle(ctx, res.Bundle, verifycore.AuditVerifyOptions{
		AllowUnanchored:   true,
		OfflineStructural: true,
	})
	if err != nil || !vPublic.OK || vPublic.Verdict != verifycore.VerdictPartiallyRedactedAttestation || !vPublic.AuthzReceiptVerified {
		t.Fatalf("expected PARTIALLY_REDACTED_ATTESTATION + AuthzReceiptVerified, got v=%+v err=%v", vPublic, err)
	}

	// 2. Owner-internal L80 KeyRing unlocks SealedEnvelope offline via pure OpenWithKeyRing -> full trustless replay!
	auditorKR, err := svc.IssueKeyRing(ctx, lattice.KeyRingRequest{
		PrincipalPubHex:         "02" + strings.Repeat("bb", 32),
		AllowOwnerVaultInternal: true,
		Grants: []lattice.KeyRingGrantRequest{{
			Shard:        "classified",
			MinEpoch:     1,
			MaxEpoch:     1,
			AllowedTiers: []int{0, 25, 80},
		}},
	})
	if err != nil {
		t.Fatalf("IssueKeyRing(auditor L80): %v", err)
	}
	mans, _ := svc.BuildGGMManifests(ctx, "classified")
	vAuditor, err := verifycore.VerifyAuditBundle(ctx, res.Bundle, verifycore.AuditVerifyOptions{
		AllowUnanchored:     true,
		OfflineStructural:   true,
		DisclosureKeyRing:   auditorKR,
		DisclosureManifests: mans,
	})
	if err != nil || !vAuditor.OK || vAuditor.PartiallyRedacted || vAuditor.DerivationsVerified != 1 {
		t.Fatalf("expected full trustless derivation replay with L80 DisclosureKeyRing, got v=%+v err=%v", vAuditor, err)
	}
}

func TestP3_AlwaysOnPolicyDAGWriteAndCitationReadDenialWithAzr01(t *testing.T) {
	ctx := context.Background()
	svc, _ := newTestMemoryService(t)
	t.Setenv("NEKTAR_ACCESS_LOG", "1")

	commitRes, err := svc.AssertFact(ctx, AssertFactInput{
		Shard: "govpol",
		Tier:  25,
		Atoms: []string{`elig("bob")`},
	})
	if err != nil {
		t.Fatalf("AssertFact: %v", err)
	}
	if commitRes.AuthzReceipt == nil || policy.VerifyDecisionReceipt(*commitRes.AuthzReceipt) != nil {
		t.Fatalf("expected valid azr\\x01 AuthzReceipt on AssertFact, got %+v", commitRes.AuthzReceipt)
	}
	if _, err := svc.CommitRules(ctx, CommitRulesInput{
		Shard: "govpol",
		Tier:  0,
		Rules: []string{`allow_bob(X) :- elig(X).`},
	}); err != nil {
		t.Fatalf("CommitRules: %v", err)
	}

	// Commit PolicyDAG forbidding principal "quarantined_bot" from writing OR reading cited fragments!
	rules := append(append([]string(nil), policy.DefaultPolicyDAGRules...),
		`forbid("quarantined_bot", "write", R) :- requested_action("quarantined_bot", "write", R).`,
		`forbid("quarantined_bot", "read", R) :- requested_action("quarantined_bot", "read", R), resource_class(R, "lawbook_fact").`,
	)
	if _, err := svc.CommitPolicy(ctx, CommitPolicyInput{Name: "strict", Rules: rules}); err != nil {
		t.Fatalf("CommitPolicy: %v", err)
	}

	// 1. Write by quarantined_bot MUST be rejected by PolicyDAG!
	qPrinc := &policy.Principal{Type: "Agent", ID: "quarantined_bot", Level: 50}
	if _, err := svc.AssertFact(ctx, AssertFactInput{
		Shard:           "govpol",
		Tier:            0,
		Atoms:           []string{`elig("mallory")`},
		PolicyPrincipal: qPrinc,
	}); err == nil {
		t.Fatal("SECURITY FAILURE: AssertFact permitted forbidden PolicyDAG write!")
	}

	// 2. Adjudicate by quarantined_bot (who CAN unlock L25 via KeyRing, and CAN read shard "lawbook",
	//    but is FORBIDDEN by PolicyDAG from reading cited `lawbook_fact` fragments!) MUST emit DENIED!
	resDenied, err := svc.Adjudicate(ctx, AdjudicateInput{
		Shard:           "govpol",
		QueryAtom:       `allow_bob("bob")`,
		PolicyPrincipal: qPrinc,
	})
	if err != nil || resDenied.Verdict != protocol.VerdictDenied {
		t.Fatalf("expected citation PolicyDAG read denial -> DENIED, got res=%+v err=%v", resDenied, err)
	}
	if resDenied.AuthzReceipt == nil || resDenied.AuthzReceipt.Decision != "Deny" || policy.VerifyDecisionReceipt(*resDenied.AuthzReceipt) != nil {
		t.Fatalf("expected signed Deny azr\\x01 AuthzReceipt, got %+v", resDenied.AuthzReceipt)
	}

	// 3. __access__ shard MUST contain audit fragments recorded under NEKTAR_ACCESS_LOG=1!
	accFrags, err := svc.db.ListFragments(AccessLogShard)
	if err != nil || len(accFrags) < 2 {
		t.Fatalf("expected __access__ audit records under NEKTAR_ACCESS_LOG=1, got count=%d err=%v", len(accFrags), err)
	}
}
