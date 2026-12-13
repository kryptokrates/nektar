//go:build !nektar_lite

package policy

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"

	sdkwallet "github.com/bsv-blockchain/go-sdk/wallet"
	"github.com/lightwebinc/bcommon/authz"

	"github.com/kryptokrates/nektar/internal/core"
)

// SignDecisionReceipt encodes and signs a canonical LightBSV `bcommon/authz.Signed` (`azr\x01`)
// decision receipt via BRC-100 `sdkwallet.Interface` (`[1, "authz decision"]` key `"receipt"`),
// binding the exact structured DecisionReceiptDigest into `Policies[0]`.
func SignDecisionReceipt(ctx context.Context, w sdkwallet.Interface, originator string, dr *DecisionReceipt) error {
	if w == nil || dr == nil {
		return errors.New("policy: wallet and decision receipt are required")
	}
	if originator == "" {
		originator = "nektar"
	}
	idRes, err := w.GetPublicKey(ctx, sdkwallet.GetPublicKeyArgs{IdentityKey: true}, originator)
	if err != nil || idRes == nil || idRes.PublicKey == nil {
		return fmt.Errorf("policy: resolve wallet identity key: %w", err)
	}
	byBytes := idRes.PublicKey.Compressed()
	subjBytes := byBytes
	if _, parsedSubj, pErr := core.ParseStrictCompressedPubKey(dr.PrincipalID); pErr == nil {
		subjBytes = parsedSubj
	}
	hall := dr.ResourceShard
	if hall == "" || len(hall) > authz.MaxHall {
		hall = "nektar"
	}
	perm := dr.Action
	if perm == "" {
		perm = "read"
	}
	if len(perm) > authz.MaxPermission {
		perm = perm[:authz.MaxPermission]
	}
	allow := dr.Decision == "Allow"
	reason := ""
	if !allow {
		reason = "policydag-deny"
	}
	ts := uint64(max(dr.Time, 1))
	commitDigest := sha256.Sum256(DecisionReceiptDigest(*dr))
	var polToken [32]byte
	if b, dErr := hex.DecodeString(dr.PolicySetHash); dErr == nil && len(b) == 32 {
		copy(polToken[:], b)
	}
	signed, err := authz.Sign(ctx, w, originator, &authz.Receipt{
		By:         byBytes,
		Org:        byBytes,
		Hall:       hall,
		Subject:    subjBytes,
		Permission: perm,
		Allow:      allow,
		Seq:        0,
		Token:      polToken,
		Policies:   [][32]byte{commitDigest},
		Time:       ts,
		Reason:     reason,
	})
	if err != nil {
		return err
	}
	dr.IssuerPub = hex.EncodeToString(byBytes)
	dr.AuthzRecordHex = hex.EncodeToString(signed.Record)
	dr.Signature = hex.EncodeToString(signed.Signature)
	return nil
}

// VerifyDecisionReceipt cryptographically verifies the embedded LightBSV `bcommon/authz.Signed`
// receipt (`azr\x01` + BRC-43 `[1, "authz decision"]` signature) and checks exact structured field binding.
func VerifyDecisionReceipt(dr DecisionReceipt) error {
	if dr.IssuerPub == "" || dr.Signature == "" || dr.AuthzRecordHex == "" {
		return errors.New("policy: unsigned authz decision receipt")
	}
	_, wantBy, err := core.ParseStrictCompressedPubKey(dr.IssuerPub)
	if err != nil {
		return fmt.Errorf("policy: invalid issuerPub: %w", err)
	}
	recBytes, err := hex.DecodeString(dr.AuthzRecordHex)
	if err != nil {
		return fmt.Errorf("policy: invalid authzRecordHex: %w", err)
	}
	sigBytes, err := hex.DecodeString(dr.Signature)
	if err != nil {
		return fmt.Errorf("policy: invalid signature hex: %w", err)
	}
	signed := &authz.Signed{Record: recBytes, Signature: sigBytes}
	verified, err := signed.Verify()
	if err != nil {
		return fmt.Errorf("policy: authz receipt verification failed: %w", err)
	}
	if !bytes.Equal(verified.By, wantBy) {
		return errors.New("policy: authz receipt signer mismatch")
	}
	if verified.Allow != (dr.Decision == "Allow") {
		return errors.New("policy: authz receipt allow mismatch")
	}
	wantCommit := sha256.Sum256(DecisionReceiptDigest(dr))
	if len(verified.Policies) != 1 || verified.Policies[0] != wantCommit {
		return errors.New("policy: authz receipt commitment mismatch")
	}
	return nil
}
