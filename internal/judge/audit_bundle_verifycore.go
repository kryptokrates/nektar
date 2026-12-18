package judge

import (
	"context"

	"github.com/kryptokrates/nektar-core/contracts"
	"github.com/kryptokrates/nektar/internal/reasoning"
	"github.com/kryptokrates/nektar/internal/verifycore"
)

// Standalone offline AuditBundle verification lives in internal/verifycore: one SQLite-free source of
// truth shared by `nektar verify`, POST /v1/verify/bundle, and the js/wasm browser verifier
// offline verification (CLI & local server). These aliases keep the historical memory.* API stable.
type (
	AuditBundle             = verifycore.AuditBundle
	AuditFragmentEvidence   = verifycore.AuditFragmentEvidence
	AuditRevocationProof    = verifycore.AuditRevocationProof
	AuditVerifyOptions      = verifycore.AuditVerifyOptions
	AuditBundleVerification = verifycore.AuditBundleVerification
	AuditNegationBatch      = verifycore.AuditNegationBatch
)

// VerifyAuditBundle verifies a standalone .receipt.json AuditBundle offline (zero SQLite, zero daemon).
func VerifyAuditBundle(ctx context.Context, bundle *AuditBundle, opts AuditVerifyOptions) (*AuditBundleVerification, error) {
	return verifycore.VerifyAuditBundle(ctx, bundle, opts)
}

// ExtractBlockHeightFromBEEF returns the mined block height carried in an anchor BEEF (0 if unmined).
func ExtractBlockHeightFromBEEF(beef []byte) int64 {
	return verifycore.ExtractBlockHeightFromBEEF(beef)
}

const maxAuditPremiseAncestors = verifycore.MaxAuditPremiseAncestors

var tagAuditIdentityBindV1 = verifycore.AuditIdentityBindTag()

func auditIdentityBindPayload(issuerPub, receiptHash, signerHandle string) []byte {
	return verifycore.AuditIdentityBindPayload(issuerPub, receiptHash, signerHandle)
}

func computeAuditBundleHash(b AuditBundle) (string, error) {
	return verifycore.ComputeAuditBundleHash(b)
}

func refKeyStr(ref reasoning.FragmentRef) string { return verifycore.RefKeyStr(ref) }

func extractProofTailAuthorship(pb *contracts.ProofBundle) *contracts.AnchorAuthorship {
	return verifycore.ExtractProofTailAuthorship(pb)
}

func receiptUsesNegation(rcp *reasoning.Receipt) bool { return verifycore.ReceiptUsesNegation(rcp) }

func citedUserShardsForReceipt(rcp *reasoning.Receipt) []string {
	return verifycore.CitedUserShardsForReceipt(rcp)
}
