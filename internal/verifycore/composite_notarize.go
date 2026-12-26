package verifycore

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/kryptokrates/nektar-core/archive"
	"github.com/kryptokrates/nektar-core/contracts"
	"github.com/kryptokrates/nektar-core/core"
	"github.com/kryptokrates/nektar-core/protocol"
)

// VerifyCompositeNotarizationProof cryptographically verifies both Merkle levels, anti-CVE-2012-2459
// batch-size authentication, 0x03 Hub domain separation, and outer BSV SPV settlement.
func VerifyCompositeNotarizationProof(ctx context.Context, cnp *CompositeNotarizationProof, opts AuditVerifyOptions) (string, error) {
	if err := archive.VerifyCompositeSpaceToHubBinding(cnp); err != nil {
		return "", err
	}
	anchorState, err := verifyAuditSPVBundle(ctx, &cnp.HubProof, opts)
	if err != nil {
		return "", fmt.Errorf("sponsored proof hub anchor: %w", err)
	}
	if cnp.HubAuthorship == nil {
		return "", errors.New("sponsored proof: missing hubAuthorship signature (§4)")
	}
	ev := AuditFragmentEvidence{
		Proof:      &cnp.HubProof,
		Authorship: cnp.HubAuthorship,
	}
	if err := verifyAuditEvidenceAuthorship(ev); err != nil {
		return "", fmt.Errorf("sponsored proof hub authorship: %w", err)
	}
	return anchorState, nil
}

func verifyAuditExecutionTracesOffline(
	ctx context.Context,
	bundle *AuditBundle,
	opts AuditVerifyOptions,
	out *AuditBundleVerification,
) error {
	if bundle == nil || (len(bundle.ExecutionTraces) == 0 && len(bundle.TraceEvidence) == 0) {
		return nil
	}
	verifiedTraceHashes := make(map[string]bool, len(bundle.TraceEvidence))
	for key, ev := range bundle.TraceEvidence {
		ev.RecordClass = core.RecordClassTrace
		if _, _, err := verifyAuditFragmentEvidenceWithPolicy(ctx, ev, opts, false); err != nil {
			return fmt.Errorf("execution trace evidence %s: %w", key, err)
		}
		if ev.SponsoredProof != nil && !ev.UnanchoredDraft {
			out.SponsoredProofsVerified++
		}
		verifiedTraceHashes[strings.ToLower(strings.TrimSpace(ev.TransitionHash))] = true
	}
	for sessionKey, steps := range bundle.ExecutionTraces {
		hashes, err := protocol.VerifyCanonicalTransitionChain(steps, true)
		if err != nil {
			return fmt.Errorf("execution trace chain %q invalid: %w", sessionKey, err)
		}
		for i, h := range hashes {
			if !verifiedTraceHashes[strings.ToLower(h)] {
				return fmt.Errorf("execution trace %q step %d (%s) missing verified SPV/draft TraceEvidence", sessionKey, i, steps[i].ID)
			}
		}
		out.ExecutionTracesVerified += len(steps)
	}
	return nil
}

type sponsoredRevocationEnvelope struct {
	ShardID        string                      `json:"shardId"`
	BatchN         uint64                      `json:"batchN"`
	SpaceBatchSize uint64                      `json:"spaceBatchSize"`
	SpaceBatchSig  string                      `json:"spaceBatchSig"`
	SubmitterPub   string                      `json:"submitterPub"`
	HubProof       contracts.ProofBundle       `json:"hubProof"`
	HubAuthorship  *contracts.AnchorAuthorship `json:"hubAuthorship"`
}

func verifySponsoredRevocationAnchorBinding(ctx context.Context, rp AuditRevocationProof, opts AuditVerifyOptions) (bool, string) {
	var env sponsoredRevocationEnvelope
	if err := json.Unmarshal(rp.AnchorBatchMeta.SponsoredEnvelope, &env); err != nil || env.SpaceBatchSize == 0 {
		return false, "revocation proof carries malformed sponsoredEnvelope"
	}
	meta := rp.AnchorBatchMeta
	if meta.AuthorPubHex == "" || meta.AuthorSigHex == "" || !strings.EqualFold(meta.AuthorPubHex, env.SubmitterPub) {
		return false, "revocation proof sponsoredEnvelope submitterPub mismatches BatchAnchorMeta author"
	}
	method := "batch"
	if env.BatchN == 0 {
		method = "genesis"
	}
	if err := contracts.VerifyAnchorAuthorship(contracts.AnchorAuthorship{
		Method:        method,
		Shard:         env.ShardID,
		N:             env.BatchN,
		TimestampUnix: meta.AuthorTimeUnix,
		OwnerPubHex:   meta.AuthorPubHex,
		SigDERHex:     meta.AuthorSigHex,
		RHex:          rp.AnchorBatchR,
		RpHex:         meta.RpHex,
		StateHashHex:  rp.AnchorStateQ,
	}); err != nil {
		return false, fmt.Sprintf("revocation proof BatchAnchorMeta authorship failed: %v", err)
	}
	batchDigest, err := protocol.SponsoredSpaceBatchDigest(strings.ToLower(strings.TrimSpace(rp.AnchorBatchR)), env.SpaceBatchSize)
	if err != nil {
		return false, err.Error()
	}
	if err := core.FastVerifyStrictHex(env.SubmitterPub, env.SpaceBatchSig, batchDigest); err != nil {
		return false, fmt.Sprintf("revocation proof spaceBatchSig invalid: %v", err)
	}
	hubLeafBytes, err := protocol.ComputeHubNotarizeLeaf(rp.AnchorBatchR, env.SubmitterPub)
	if err != nil || !strings.EqualFold(core.ToHex(hubLeafBytes), strings.TrimSpace(env.HubProof.Leaf)) {
		return false, "revocation proof 0x03 Hub leaf mismatch"
	}
	if !bytes.Equal(rp.AnchorBEEF, env.HubProof.AnchorBEEF) {
		// RefreshAnchorProofs upgrades BatchAnchor.Beef in place once the Hub's sponsored anchor TX
		// is mined (attaching its BUMP), while BatchAnchorMeta.SponsoredEnvelope preserves the original
		// signed 0-conf HubProof. Strictly enforce identical Hub anchor TxID + valid BEEF via
		// archive.UpgradeHubProofBEEF before SPV verification (rejecting any foreign/tampered BEEF).
		if len(rp.AnchorBEEF) == 0 || strings.TrimSpace(env.HubProof.Anchor.TxID) == "" {
			return false, "revocation proof AnchorBEEF mismatches sponsored HubProof"
		}
		upgraded, uErr := archive.UpgradeHubProofBEEF(&env.HubProof, rp.AnchorBEEF)
		if uErr != nil {
			return false, fmt.Sprintf("revocation proof AnchorBEEF mismatches sponsored HubProof: %v", uErr)
		}
		env.HubProof = upgraded
	}
	if _, err := verifyAuditSPVBundle(ctx, &env.HubProof, opts); err != nil {
		return false, fmt.Sprintf("revocation sponsored hub SPV failed: %v", err)
	}
	if env.HubAuthorship == nil {
		return false, "revocation sponsored hub missing hubAuthorship"
	}
	if err := verifyAuditEvidenceAuthorship(AuditFragmentEvidence{Proof: &env.HubProof, Authorship: env.HubAuthorship}); err != nil {
		return false, fmt.Sprintf("revocation sponsored hub authorship failed: %v", err)
	}
	return true, ""
}
