package memory_test

import (
	"bytes"
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/lightwebinc/bcommon/guard"

	"github.com/kryptokrates/nektar/internal/bstack"
	"github.com/kryptokrates/nektar/internal/chain"
	"github.com/kryptokrates/nektar/internal/lattice"
	"github.com/kryptokrates/nektar/internal/memory"
	"github.com/kryptokrates/nektar/internal/store"
	"github.com/kryptokrates/nektar/internal/verifycore"
)

func openP5Node(t *testing.T) (*memory.Service, *chain.Port, *bstack.GroupRegistry) {
	t.Helper()
	ctx := context.Background()
	dir := t.TempDir()
	db, err := store.Open(filepath.Join(dir, "mem.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	port, err := chain.Open(ctx, chain.Config{Network: "memory", DataDir: dir})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = port.Close() })
	groups := bstack.NewGroupRegistry()
	svc, err := memory.New(db, port, groups, bstack.NewMemoryObjectStore(), memory.Config{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { svc.Close() })
	return svc, port, groups
}

func TestP5_OfflineBfingerSPVKeyRingVaultsBorgRotationAndReplication(t *testing.T) {
	ctx := context.Background()
	judgeSvc, judgePort, judgeGroups := openP5Node(t)
	auditorSvc, auditorPort, _ := openP5Node(t)

	// 1. Mint & SPV-settle genuine LightBSV bfinger handle ("judge@nektar.run")!
	fp, err := judgeSvc.PublishBfingerHandle(ctx, "judge@nektar.run")
	if err != nil {
		t.Fatalf("PublishBfingerHandle: %v", err)
	}
	if err := verifycore.VerifyBfingerHandleProof(ctx, fp, judgePort.IdentityPubHex(), judgePort.Tracker(), true); err != nil {
		t.Fatalf("VerifyBfingerHandleProof (mined SPV): %v", err)
	}
	tamperedFP := *fp
	tamperedFP.Handle = "impersonator@nektar.run"
	if err := verifycore.VerifyBfingerHandleProof(ctx, &tamperedFP, judgePort.IdentityPubHex(), nil, false); err == nil {
		t.Fatal("SECURITY FAILURE: tampered bfinger handle verified offline!")
	}

	// 2. Assert Law Book facts/rules, adjudicate, and verify embedded offline bfinger proof in .receipt.json & .zip!
	if _, err := judgeSvc.AssertFact(ctx, memory.AssertFactInput{
		Shard: "compliance", Tier: 25,
		Atoms: []string{`approved_vendor("acme")`, `invoice_ok("inv-1", "acme", 4200)`},
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := judgeSvc.CommitRules(ctx, memory.CommitRulesInput{
		Shard: "compliance", Tier: 25,
		Rules: []string{`payable(Inv, Amt) :- invoice_ok(Inv, V, Amt), approved_vendor(V), :le(Amt, 5000).`},
	}); err != nil {
		t.Fatal(err)
	}
	adjRes, err := judgeSvc.Adjudicate(ctx, memory.AdjudicateInput{
		Shard:     "compliance",
		QueryAtom: `payable("inv-1", 4200)`,
	})
	if err != nil || adjRes.Verdict != "PROVEN" || adjRes.Bundle == nil {
		t.Fatalf("Adjudicate: res=%+v err=%v", adjRes, err)
	}
	if adjRes.Bundle.FingerProof == nil || adjRes.Bundle.SignerHandle != "judge@nektar.run" {
		t.Fatalf("expected embedded FingerProof in AuditBundle, got handle=%q fp=%+v", adjRes.Bundle.SignerHandle, adjRes.Bundle.FingerProof)
	}
	verBundle, err := verifycore.VerifyAuditBundle(ctx, adjRes.Bundle, verifycore.AuditVerifyOptions{
		OfflineStructural: true,
		AllowUnanchored:   true,
	})
	if err != nil || !verBundle.OK || !verBundle.HandleVerified || verBundle.SignerHandle != "judge@nektar.run" {
		t.Fatalf("expected offline HandleVerified=true on AuditBundle, got %+v err=%v", verBundle, err)
	}

	zipBytes, _, err := judgeSvc.ExportLawBookZip(ctx, "compliance", nil)
	if err != nil {
		t.Fatal(err)
	}
	verZip, err := verifycore.VerifyLawBookZip(zipBytes, "")
	if err != nil || !verZip.OK || !verZip.HandleVerified || verZip.Manifest.IssuerHandle != "judge@nektar.run" {
		t.Fatalf("expected offline HandleVerified=true on LawBook .zip, got %+v err=%v", verZip, err)
	}

	// 3. bbox ECDH KeyRing delivery + bsecret owner self-vault + borg member revocation -> epoch rotation!
	auditorPubHex := auditorPort.IdentityPubHex()
	if _, err := judgeGroups.CreateGroup("org-audit", "Audit Group", judgePort.IdentityPubHex()); err != nil {
		t.Fatal(err)
	}
	if err := judgeGroups.AddMember("org-audit", auditorPubHex, "auditor"); err != nil {
		t.Fatal(err)
	}
	krEpoch1, err := judgeSvc.IssueKeyRing(ctx, lattice.KeyRingRequest{
		PrincipalPubHex: auditorPubHex,
		Grants: []lattice.KeyRingGrantRequest{{
			Shard:          "compliance",
			MinEpoch:       1,
			MaxEpoch:       1,
			AllowedTiers:   []int{0, 25},
			AllowedDomains: []string{lattice.DefaultDomain},
		}},
	})
	if err != nil || krEpoch1.IssuerFingerProof == nil {
		t.Fatalf("IssueKeyRing: kr=%+v err=%v", krEpoch1, err)
	}
	boxEnv, err := judgeSvc.SealKeyRingForRecipient(ctx, krEpoch1, auditorPubHex)
	if err != nil {
		t.Fatalf("SealKeyRingForRecipient (bbox): %v", err)
	}
	unboxedKR, err := auditorSvc.OpenSealedKeyRing(ctx, boxEnv)
	if err != nil || unboxedKR.ClearanceRoot != krEpoch1.ClearanceRoot {
		t.Fatalf("OpenSealedKeyRing (bbox) mismatch: got=%+v err=%v", unboxedKR, err)
	}
	secVault, err := judgeSvc.VaultKeyRingBsecret(ctx, krEpoch1)
	if err != nil {
		t.Fatalf("VaultKeyRingBsecret: %v", err)
	}
	restoredKR, err := judgeSvc.RestoreKeyRingBsecret(ctx, secVault)
	if err != nil || restoredKR.ClearanceRoot != krEpoch1.ClearanceRoot {
		t.Fatalf("RestoreKeyRingBsecret mismatch: got=%+v err=%v", restoredKR, err)
	}

	// Revoke auditor from BorgGroup -> updates __revocations__ SMT AND advances CLKA epoch to 2!
	newEp, smtRoot, err := judgeSvc.RevokeBorgMemberAndRotateEpoch(ctx, "org-audit", "compliance", auditorPubHex)
	if err != nil || newEp != 2 || smtRoot == "" || !judgeSvc.IsKeyRevoked(auditorPubHex) {
		t.Fatalf("RevokeBorgMemberAndRotateEpoch: newEp=%d smtRoot=%q err=%v", newEp, smtRoot, err)
	}
	if _, err := judgeSvc.AssertFact(ctx, memory.AssertFactInput{
		Shard: "compliance", Tier: 25,
		Atoms: []string{`invoice_ok("inv-epoch2", "acme", 1000)`},
	}); err != nil {
		t.Fatal(err)
	}
	// Auditor's epoch-1 KeyRing MUST mathematically fail to derive epoch-2 invoice!
	factRecs, ruleRecs, manifests, err := judgeSvc.LoadEncryptedLawBookRecords(ctx, "compliance", 0)
	if err != nil {
		t.Fatal(err)
	}
	evalRevoked, err := memory.EvaluateLawBookWithKeyRing(memory.KeylessEvalInput{
		Shard:       "compliance",
		KeyRing:     unboxedKR,
		Manifests:   manifests,
		FactRecords: factRecs,
		RuleRecords: ruleRecs,
		QueryAtom:   `payable("inv-epoch2", 1000)`,
	})
	if err != nil || evalRevoked.Entailed {
		t.Fatalf("SECURITY FAILURE: revoked epoch-1 KeyRing decrypted post-rotation epoch-2 fact! res=%+v err=%v", evalRevoked, err)
	}

	// 4. blogs (blb\x01 + bla\x01), bstore, beefcat (>64 KiB streaming SPV chunks), and ls_nektar carriers!
	batchRes, anchorRes, err := judgeSvc.AppendAuditEvent(ctx, adjRes.Transition, true)
	if err != nil || batchRes == nil || anchorRes == nil {
		t.Fatalf("AppendAuditEvent (blogs blb/bla): batch=%+v anchor=%+v err=%v", batchRes, anchorRes, err)
	}
	// Build a >64 KiB payload (padded Law Book .zip buffer) to exercise multi-chunk beefcat SPV streaming!
	largePayload := append(append([]byte(nil), zipBytes...), bytes.Repeat([]byte("nektar-lawbook-pad-"), 4096)...)
	bstoreHash, err := judgeSvc.StoreArtifactInBstore(largePayload)
	if err != nil {
		t.Fatalf("StoreArtifactInBstore: %v", err)
	}
	loadedBstore, err := judgeSvc.LoadArtifactFromBstore(bstoreHash)
	if err != nil || !bytes.Equal(loadedBstore, largePayload) {
		t.Fatalf("LoadArtifactFromBstore mismatch: err=%v", err)
	}
	var streamBuf bytes.Buffer
	sendSum, err := judgeSvc.StreamArtifactViaBeefcat(ctx, largePayload, &streamBuf, 32<<10)
	if err != nil || sendSum.Carriers < 2 {
		t.Fatalf("StreamArtifactViaBeefcat: sum=%+v err=%v", sendSum, err)
	}
	recvBytes, recvSum, err := judgeSvc.ReceiveArtifactViaBeefcat(ctx, &streamBuf, []string{judgePort.IdentityPubHex()})
	if err != nil || !recvSum.Pinned || !bytes.Equal(recvBytes, largePayload) {
		t.Fatalf("ReceiveArtifactViaBeefcat mismatch: sum=%+v err=%v", recvSum, err)
	}

	// Publish ls_nektar LawBookRelease & AdjudicationHead carriers and verify MarketTopicManager admission!
	rel, relTopic, relBeef, err := judgeSvc.PublishLawBookReleaseCarrier(ctx, "compliance", 500)
	if err != nil || rel == nil || len(relBeef) == 0 {
		t.Fatalf("PublishLawBookReleaseCarrier: err=%v", err)
	}
	head, headTopic, headBeef, err := judgeSvc.PublishAdjudicationHeadCarrier(ctx, "compliance")
	if err != nil || head == nil || len(headBeef) == 0 {
		t.Fatalf("PublishAdjudicationHeadCarrier: err=%v", err)
	}
	tm := &bstack.MarketTopicManager{
		Net:    judgePort.Network(),
		Topic:  relTopic,
		Nibble: bstack.LaneNibble("compliance"),
		Now:    time.Now,
	}
	parsedRelBeef, _, relTxID, err := guard.ParseBEEF(relBeef, guard.DefaultBound)
	if err != nil {
		t.Fatal(err)
	}
	admRel, err := tm.IdentifyAdmissibleOutputs(ctx, parsedRelBeef, relTxID, nil)
	if err != nil || len(admRel.OutputsToAdmit) == 0 {
		t.Fatalf("MarketTopicManager rejected LawBookRelease carrier on %s: adm=%+v err=%v", relTopic, admRel, err)
	}
	parsedHeadBeef, _, headTxID, err := guard.ParseBEEF(headBeef, guard.DefaultBound)
	if err != nil {
		t.Fatal(err)
	}
	admHead, err := tm.IdentifyAdmissibleOutputs(ctx, parsedHeadBeef, headTxID, nil)
	if err != nil || headTopic != relTopic || len(admHead.OutputsToAdmit) == 0 {
		t.Fatalf("MarketTopicManager rejected AdjudicationHead carrier on %s: adm=%+v err=%v", headTopic, admHead, err)
	}
}
