package verifycore

import (
	"github.com/kryptokrates/nektar-core/archive"
)

// Re-export pure Open Memory Archive, SPV, CompositeNotarization, bfinger, and system shard primitives from nektar-core/archive.
const (
	ReceiptsShard            = archive.ReceiptsShard
	DealsShard               = archive.DealsShard
	PoliciesShard            = archive.PoliciesShard
	OntologyShard            = archive.OntologyShard
	RevocationsShard         = archive.RevocationsShard
	IdentityShard            = archive.IdentityShard
	AccessLogShard           = archive.AccessLogShard
	DecisionsShard           = archive.DecisionsShard
	ArchiveFormatV2          = archive.ArchiveFormatV2
	ArchiveVaultFormatV2     = archive.ArchiveVaultFormatV2
	ArchiveManifestPath      = archive.ArchiveManifestPath
	ArchiveProofPath         = archive.ArchiveProofPath
	ArchiveVaultEnvelopePath = archive.ArchiveVaultEnvelopePath
	ArchiveVaultPayloadPath  = archive.ArchiveVaultPayloadPath
	ArchiveRenewalFormatV1   = archive.ArchiveRenewalFormatV1
	ArchiveRenewalPath       = archive.ArchiveRenewalPath
	ArchivePriorZipPath      = archive.ArchivePriorZipPath
	MaxArchiveEntries        = archive.MaxArchiveEntries
	MaxArchiveEntryBytes     = archive.MaxArchiveEntryBytes
)

type (
	ArchiveAnchorProof         = archive.ArchiveAnchorProof
	ArchiveFragmentProof       = archive.ArchiveFragmentProof
	ArchiveManifest            = archive.ArchiveManifest
	ArchiveProofDoc            = archive.ArchiveProofDoc
	ArchiveRenewalRecord       = archive.ArchiveRenewalRecord
	ArchiveVaultEnvelope       = archive.ArchiveVaultEnvelope
	ArchiveVerifyOptions       = archive.ArchiveVerifyOptions
	ArchiveVerifyReport        = archive.ArchiveVerifyReport
	CompositeNotarizationProof = archive.CompositeNotarizationProof
	DisclosedAssertionOpening  = archive.DisclosedAssertionOpening
	DisclosedClaimOpening      = archive.DisclosedClaimOpening
	InstanceLineageEdge        = archive.InstanceLineageEdge
	VerifiedArchiveNote        = archive.VerifiedArchiveNote
)

var (
	ArchiveManifestDigest    = archive.ArchiveManifestDigest
	ArchiveRenewalDigest     = archive.ArchiveRenewalDigest
	BuildRenewedSpaceArchive = archive.BuildRenewedSpaceArchive
	ComputeJointPolicyHash   = archive.ComputeJointPolicyHash
	IsNektarArchiveZIP       = archive.IsNektarArchiveZIP
	IsSystemShard            = archive.IsSystemShard
	RevocationKeyDigest      = archive.RevocationKeyDigest
	VerifyBfingerHandleProof = archive.VerifyBfingerHandleProof
	VerifySpaceArchive       = archive.VerifySpaceArchive
)

// verifiedFactInfo carries the offline-verified text and HDP of a cited fact during AuditBundle verification.
type verifiedFactInfo struct {
	text string
	hdp  string
}
