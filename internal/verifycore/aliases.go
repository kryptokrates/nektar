package verifycore

import (
	"github.com/kryptokrates/nektar-core/archive"
)

// Re-export pure SPV, CompositeNotarization, bfinger, and system shard primitives from nektar-core/archive.
const (
	ReceiptsShard    = archive.ReceiptsShard
	DealsShard       = archive.DealsShard
	PoliciesShard    = archive.PoliciesShard
	OntologyShard    = archive.OntologyShard
	RevocationsShard = archive.RevocationsShard
	IdentityShard    = archive.IdentityShard
	AccessLogShard   = archive.AccessLogShard
	DecisionsShard   = archive.DecisionsShard
)

type (
	CompositeNotarizationProof = archive.CompositeNotarizationProof
	DisclosedAssertionOpening  = archive.DisclosedAssertionOpening
	DisclosedClaimOpening      = archive.DisclosedClaimOpening
	InstanceLineageEdge        = archive.InstanceLineageEdge
)

var (
	ComputeJointPolicyHash   = archive.ComputeJointPolicyHash
	IsSystemShard            = archive.IsSystemShard
	RevocationKeyDigest      = archive.RevocationKeyDigest
	VerifyBfingerHandleProof = archive.VerifyBfingerHandleProof
)

// verifiedFactInfo carries the offline-verified text and HDP of a cited fact during AuditBundle verification.
type verifiedFactInfo struct {
	text string
	hdp  string
}
