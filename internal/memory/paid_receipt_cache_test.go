package memory

import (
	"context"
	"encoding/hex"
	"strings"
	"testing"

	"github.com/kryptokrates/nektar/internal/policy"
	"github.com/kryptokrates/nektar/internal/reasoning"
)

func TestPaidReceiptCacheVerifyClearanceAndTamperFailClosed(t *testing.T) {
	ctx := context.Background()
	provider := newBatchTestService(t)
	buyer := newBatchTestService(t)

	if _, err := provider.AssertFact(ctx, AssertFactInput{
		Shard: "demo-offer",
		Tier:  25,
		Atoms: []string{`eligible("alice")`},
	}); err != nil {
		t.Fatalf("AssertFact: %v", err)
	}
	if _, err := provider.CommitRules(ctx, CommitRulesInput{
		Shard: "demo-offer",
		Tier:  25,
		Rules: []string{`approved(X) :- eligible(X).`},
	}); err != nil {
		t.Fatalf("CommitRules: %v", err)
	}

	exportBundle := true
	adj, err := provider.Adjudicate(ctx, AdjudicateInput{
		Shard:         "demo-offer",
		QueryAtom:     `approved("alice")`,
		ExportBundle:  &exportBundle,
		ZeroRetention: true,
	})
	if err != nil || adj.Bundle == nil || adj.ReceiptToken == "" {
		t.Fatalf("Provider Adjudicate: res=%+v err=%v", adj, err)
	}

	// Provider ZeroRetention: Provider does NOT store the receipt.
	provVer, err := provider.VerifyReceipt(ctx, adj.ReceiptToken)
	if err != nil || provVer == nil || provVer.OK || provVer.Reason != "receipt not found" {
		t.Fatalf("expected Provider receipt not found under ZeroRetention, got ver=%+v err=%v", provVer, err)
	}

	// Before caching, Buyer also sees receipt not found.
	beforeVer, err := buyer.VerifyReceipt(ctx, adj.ReceiptToken)
	if err != nil || beforeVer == nil || beforeVer.OK || beforeVer.Reason != "receipt not found" {
		t.Fatalf("expected Buyer receipt not found before cache, got ver=%+v err=%v", beforeVer, err)
	}

	// Cache verified paid bundle on Buyer.
	pub, err := provider.Chain().SigningPubKey(ctx)
	if err != nil || pub == nil {
		t.Fatalf("provider pubkey: %v", err)
	}
	provPubHex := strings.ToLower(hex.EncodeToString(pub.Compressed()))
	buyer.cacheVerifiedPaidReceipt(CachedPaidReceipt{
		ReceiptToken:       adj.ReceiptToken,
		OfferID:            "demo-offer",
		ProviderPubHex:     provPubHex,
		ExpectedRulesRoot:  adj.Bundle.Adjudication.RulesRoot,
		ExpectedPolicyRoot: adj.Bundle.PolicyDAGRoot,
		ExpectedABoxMode:   "anchored_tip",
		PaidSats:           25,
		Bundle:             adj.Bundle,
	})

	// 1. Buyer VerifyReceipt succeeds!
	afterVer, err := buyer.VerifyReceipt(ctx, adj.ReceiptToken)
	if err != nil || afterVer == nil || !afterVer.OK || afterVer.Receipt == nil {
		t.Fatalf("expected Buyer VerifyReceipt OK after cache, got ver=%+v err=%v", afterVer, err)
	}

	// 2. Buyer ExportAuditBundleWithOpts returns the verified bundle.
	exp, err := buyer.ExportAuditBundleWithOpts(ctx, adj.ReceiptToken, ExportAuditOptions{AllowUnanchored: true})
	if err != nil || exp == nil || exp.ReceiptToken != adj.ReceiptToken {
		t.Fatalf("expected Buyer ExportAuditBundleWithOpts to succeed, got exp=%+v err=%v", exp, err)
	}

	// 3. Low-clearance unauthenticated principal cannot verify Tier-25 cached paid receipt.
	lowVer, err := buyer.VerifyReceiptAuthorized(ctx, adj.ReceiptToken, 0, policy.Principal{Type: "Agent", ID: "verifier", Level: 0})
	if err != nil || lowVer == nil || lowVer.OK || lowVer.Verdict != "red" {
		t.Fatalf("expected clearance denial for Level 0 on Tier 25 paid receipt, got ver=%+v err=%v", lowVer, err)
	}

	// 4. Tampering with the cached KV entry in SQLite MUST fail closed!
	h, err := reasoning.ParseReceiptToken(adj.ReceiptToken)
	if err != nil {
		t.Fatalf("parse token: %v", err)
	}
	var tampered CachedPaidReceipt
	ok, err := buyer.db.GetJSON(kvPaidReceiptPrefix+h, &tampered)
	if err != nil || !ok {
		t.Fatalf("load cached kv: ok=%v err=%v", ok, err)
	}
	tampered.Bundle.Receipt.Answer = "FORGED_VERDICT"
	if err := buyer.db.SetJSON(kvPaidReceiptPrefix+h, tampered); err != nil {
		t.Fatalf("overwrite tampered kv: %v", err)
	}
	tampVer, err := buyer.VerifyReceipt(ctx, adj.ReceiptToken)
	if err != nil || tampVer == nil || tampVer.OK || tampVer.Verdict != "red" {
		t.Fatalf("SECURITY FAILURE: tampered cached paid receipt did not fail closed, got ver=%+v err=%v", tampVer, err)
	}
	if _, expErr := buyer.ExportAuditBundleWithOpts(ctx, adj.ReceiptToken, ExportAuditOptions{AllowUnanchored: true}); expErr == nil {
		t.Fatal("SECURITY FAILURE: ExportAuditBundleWithOpts returned tampered cached paid bundle")
	}
}
