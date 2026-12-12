package verifycore

import (
	"github.com/kryptokrates/nektar/internal/contracts"
	"github.com/kryptokrates/nektar/internal/reasoning"
)

// MaxAuditPremiseAncestors caps premise-ancestry BFS depth for AuditBundle export and verification.
const MaxAuditPremiseAncestors = maxAuditPremiseAncestors

// AuditIdentityBindTag is the domain-separation tag for AuditBundle signer identity bindings.
func AuditIdentityBindTag() []byte { return append([]byte(nil), tagAuditIdentityBindV1...) }

// AuditIdentityBindPayload builds the canonical identity-binding payload signed by the bundle issuer.
func AuditIdentityBindPayload(issuerPub, receiptHash, signerHandle string) []byte {
	return auditIdentityBindPayload(issuerPub, receiptHash, signerHandle)
}

// ComputeAuditBundleHash returns the canonical hash committed in AuditBundle.BundleHash.
func ComputeAuditBundleHash(b AuditBundle) (string, error) { return computeAuditBundleHash(b) }

// RefKeyStr renders the canonical "<shard>#<seq>" citation map key.
func RefKeyStr(ref reasoning.FragmentRef) string { return refKeyStr(ref) }

// ExtractProofTailAuthorship extracts on-chain anchor authorship embedded in a ProofBundle tail.
func ExtractProofTailAuthorship(pb *contracts.ProofBundle) *contracts.AnchorAuthorship {
	return extractProofTailAuthorship(pb)
}
