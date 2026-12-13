package verifycore

import (
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"

	"github.com/kryptokrates/nektar/internal/contracts"
	"github.com/kryptokrates/nektar/internal/core"
)

// CompositeNotarizationProof proves a Space leaf (0x01 ClassNote or 0x02 ClassTrace) was anchored on BSV
// through a Zero-Wallet Sponsored Notarization Hub without exposing user content or Space metadata to the Hub:
//
//	SpaceLeaf -> SpacePath (pinned to SpaceBatchSize via SpaceBatchSig) -> SpaceMerkleRoot
//	  -> 0x03 HubLeaf = DSHA256(TagHubNotarizeLeafV1 || SpaceMerkleRoot || SubmitterPub)
//	  -> HubProof.Path -> HubBatchRoot -> BSV NektarAnchor UTXO + BUMP.
type CompositeNotarizationProof struct {
	Version         int                         `json:"v"`
	SpaceLeaf       string                      `json:"spaceLeaf"`
	SpaceLeafIndex  int                         `json:"spaceLeafIndex"`
	SpaceBatchSize  uint64                      `json:"spaceBatchSize"`
	SpacePath       []string                    `json:"spacePath"`
	SpaceMerkleRoot string                      `json:"spaceMerkleRoot"`
	SpaceBatchSig   string                      `json:"spaceBatchSig"`
	SubmitterPub    string                      `json:"submitterPub"`
	HubProof        contracts.ProofBundle       `json:"hubProof"`
	HubAuthorship   *contracts.AnchorAuthorship `json:"hubAuthorship,omitempty"`
}

// VerifyCompositeNotarizationProof cryptographically verifies both Merkle levels, anti-CVE-2012-2459
// batch-size authentication, 0x03 Hub domain separation, and outer BSV SPV settlement.
func VerifyCompositeNotarizationProof(ctx context.Context, cnp *CompositeNotarizationProof, opts AuditVerifyOptions) (string, error) {
	if cnp == nil {
		return "", errors.New("missing CompositeNotarizationProof")
	}
	if cnp.Version != 1 {
		return "", fmt.Errorf("unsupported CompositeNotarizationProof version %d", cnp.Version)
	}
	if cnp.SpaceBatchSize == 0 || cnp.SpaceBatchSize > contracts.MaxMerkleBatchSize {
		return "", errors.New("sponsored proof: spaceBatchSize out of bounds")
	}
	if len(cnp.SpacePath) > core.MaxMerkleProofDepth {
		return "", errors.New("sponsored proof: spacePath depth exceeds cap")
	}
	if cnp.SpaceLeafIndex < 0 || uint64(cnp.SpaceLeafIndex) >= cnp.SpaceBatchSize {
		return "", errors.New("sponsored proof: spaceLeafIndex outside spaceBatchSize")
	}
	if len(cnp.SpacePath) != core.HeightForLeafCount(int(cnp.SpaceBatchSize)) {
		return "", errors.New("sponsored proof: spacePath height mismatches committed spaceBatchSize")
	}
	leafBytes, err := hex.DecodeString(strings.TrimSpace(cnp.SpaceLeaf))
	if err != nil || len(leafBytes) != 32 {
		return "", errors.New("sponsored proof: spaceLeaf must be 32-byte hex")
	}
	sibs := make([][]byte, len(cnp.SpacePath))
	for i, s := range cnp.SpacePath {
		b, dErr := hex.DecodeString(strings.TrimSpace(s))
		if dErr != nil || len(b) != 32 {
			return "", errors.New("sponsored proof: spacePath sibling must be 32-byte hex")
		}
		sibs[i] = b
	}
	recomputedSpaceRoot, err := core.ReconstructRootChecked(leafBytes, &core.MerkleProof{
		Index:    cnp.SpaceLeafIndex,
		Siblings: sibs,
	})
	if err != nil {
		return "", fmt.Errorf("sponsored proof: reconstruct space root: %w", err)
	}
	wantRootHex := strings.ToLower(strings.TrimSpace(cnp.SpaceMerkleRoot))
	if core.ToHex(recomputedSpaceRoot) != wantRootHex {
		return "", errors.New("sponsored proof: recomputed SpaceMerkleRoot mismatch")
	}
	// Verify SpaceBatchSig by SubmitterPub over (SpaceMerkleRoot, SpaceBatchSize) so an attacker
	// cannot forge odd-leaf duplication at the inner Space Merkle level.
	batchDigest, err := core.SponsoredSpaceBatchDigest(wantRootHex, cnp.SpaceBatchSize)
	if err != nil {
		return "", err
	}
	if err := core.FastVerifyStrictHex(strings.TrimSpace(cnp.SubmitterPub), strings.TrimSpace(cnp.SpaceBatchSig), batchDigest); err != nil {
		return "", fmt.Errorf("sponsored proof: spaceBatchSig invalid: %w", err)
	}
	// Recompute 0x03-tagged Hub leaf and ensure it equals HubProof.Leaf.
	hubLeafBytes, err := core.ComputeHubNotarizeLeaf(wantRootHex, strings.TrimSpace(cnp.SubmitterPub))
	if err != nil {
		return "", err
	}
	if !strings.EqualFold(core.ToHex(hubLeafBytes), strings.TrimSpace(cnp.HubProof.Leaf)) {
		return "", errors.New("sponsored proof: 0x03 Hub leaf does not match HubProof.Leaf")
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
		hashes, err := core.VerifyCanonicalTransitionChain(steps, true)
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

