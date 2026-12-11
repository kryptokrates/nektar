package memory

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/kryptokrates/nektar/internal/reasoning"
)

func TestAuditBundleSignerHandleVerification(t *testing.T) {
	ctx := context.Background()
	svc := newTestMemoryForChain(t)

	rec, err := svc.Remember(ctx, RememberInput{
		Shard:      "notes",
		Text:       "Customer #4821 approved for $500 refund under policy v2.3.",
		Public:     true,
		AutoAnchor: true,
	})
	if err != nil {
		t.Fatalf("Remember: %v", err)
	}
	ga, err := svc.GroundedAnswer(ctx, GroundedAnswerInput{
		Claims: []reasoning.Claim{{
			Text:  "Customer #4821 approved for $500 refund under policy v2.3.",
			Cites: []reasoning.FragmentRef{{Shard: "notes", Seq: rec.Seq, Claim: reasoning.ClaimAt(0)}},
		}},
		AutoAnchor: true,
	})
	if err != nil || ga.Ungrounded || ga.ReceiptToken == "" {
		t.Fatalf("GroundedAnswer failed: err=%v res=%+v", err, ga)
	}

	bundle, err := svc.ExportAuditBundleWithOpts(ctx, ga.ReceiptToken, ExportAuditOptions{
		SignerHandle:  "Alice@Nektar.Run",
		FingerTxID:    strings.Repeat("ab", 32),
		AutoAnchorLaw: true,
	})
	if err != nil {
		t.Fatalf("ExportAuditBundleWithOpts: %v", err)
	}
	if bundle.SignerHandle != "alice@nektar.run" {
		t.Fatalf("SignerHandle = %q, want alice@nektar.run", bundle.SignerHandle)
	}
	rootIDPub := svc.Chain().IdentityPubHex()
	if !strings.EqualFold(bundle.SignerIdentityPub, rootIDPub) || bundle.SignerIdentitySig == "" {
		t.Fatalf("expected signed root identity binding for %s, got pub=%q sigLen=%d", rootIDPub, bundle.SignerIdentityPub, len(bundle.SignerIdentitySig))
	}

	// 1. Matching bfinger root identity key resolver -> green + HandleVerified=true.
	verOK, err := VerifyAuditBundle(ctx, bundle, AuditVerifyOptions{
		OfflineStructural: true,
		ResolveHandlePub: func(_ context.Context, handle string) (string, error) {
			if handle != "alice@nektar.run" {
				t.Fatalf("unexpected handle lookup %q", handle)
			}
			return rootIDPub, nil
		},
	})
	if err != nil {
		t.Fatalf("VerifyAuditBundle matching handle: %v", err)
	}
	if !verOK.OK || verOK.Verdict != "green" || !verOK.HandleVerified || verOK.SignerHandle != "alice@nektar.run" || !strings.EqualFold(verOK.SignerIdentityPub, rootIDPub) {
		t.Fatalf("expected green + HandleVerified=true + SignerIdentityPub, got %+v", verOK)
	}

	// 2. Spoofed handle (handle resolves to a different root identity pubkey) -> fail closed RED!
	otherPub := "02" + strings.Repeat("99", 32)
	verSpoof, err := VerifyAuditBundle(ctx, bundle, AuditVerifyOptions{
		OfflineStructural: true,
		ResolveHandlePub: func(_ context.Context, _ string) (string, error) {
			return otherPub, nil
		},
	})
	if err != nil {
		t.Fatalf("VerifyAuditBundle spoofed handle: %v", err)
	}
	if verSpoof.OK || verSpoof.Verdict != "red" || !strings.Contains(verSpoof.Reason, "not signer identity") {
		t.Fatalf("expected fail-closed red on spoofed handle, got %+v", verSpoof)
	}

	// 2b. Replaying/forging SignerIdentityPub with another pubkey (even after recomputing BundleHash) -> fail closed RED!
	forged := *bundle
	forged.SignerIdentityPub = otherPub
	if bh, bhErr := computeAuditBundleHash(forged); bhErr == nil {
		forged.BundleHash = bh
	}
	verForged, err := VerifyAuditBundle(ctx, &forged, AuditVerifyOptions{OfflineStructural: true})
	if err != nil {
		t.Fatalf("VerifyAuditBundle forged identity pub: %v", err)
	}
	if verForged.OK || verForged.Verdict != "red" || !strings.Contains(verForged.Reason, "signerIdentitySig invalid") {
		t.Fatalf("expected fail-closed red on forged SignerIdentityPub, got %+v", verForged)
	}

	// 3. Resolver TOFU conflict error -> fail closed RED!
	verErr, err := VerifyAuditBundle(ctx, bundle, AuditVerifyOptions{
		OfflineStructural: true,
		ResolveHandlePub: func(_ context.Context, _ string) (string, error) {
			return "", errors.New("TOFU key changed")
		},
	})
	if err != nil {
		t.Fatalf("VerifyAuditBundle resolver error: %v", err)
	}
	if verErr.OK || verErr.Verdict != "red" || !strings.Contains(verErr.Reason, "TOFU key changed") {
		t.Fatalf("expected fail-closed red on resolver error, got %+v", verErr)
	}

	// 4. Air-gapped verifier (no resolver) -> still passes SPV + grounding with HandleVerified=false.
	verOffline, err := VerifyAuditBundle(ctx, bundle, AuditVerifyOptions{
		OfflineStructural: true,
	})
	if err != nil {
		t.Fatalf("VerifyAuditBundle air-gapped: %v", err)
	}
	if !verOffline.OK || verOffline.Verdict != "green" || verOffline.HandleVerified || verOffline.SignerHandle != "alice@nektar.run" {
		t.Fatalf("expected green + HandleVerified=false offline, got %+v", verOffline)
	}
}
