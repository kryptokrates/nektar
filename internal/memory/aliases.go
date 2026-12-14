package memory

import (
	"github.com/kryptokrates/nektar-core/memengine"
	"github.com/kryptokrates/nektar-core/store"
	"github.com/kryptokrates/nektar/internal/policy"
)

// Re-export shared verifiable memory engine types, constants, and helpers from nektar-core/memengine.
const (
	ReceiptsShard                 = memengine.ReceiptsShard
	DealsShard                    = memengine.DealsShard
	PoliciesShard                 = memengine.PoliciesShard
	OntologyShard                 = memengine.OntologyShard
	RevocationsShard              = memengine.RevocationsShard
	IdentityShard                 = memengine.IdentityShard
	AccessLogShard                = memengine.AccessLogShard
	DecisionsShard                = memengine.DecisionsShard
	OriginTierSelf                = memengine.OriginTierSelf
	OriginTierPurchased           = memengine.OriginTierPurchased
	OriginTierImportedCapsule     = memengine.OriginTierImportedCapsule
	OriginTierWasmSkill           = memengine.OriginTierWasmSkill
	OriginTierExternal            = memengine.OriginTierExternal
	MaxTracePayloadRawBytes       = memengine.MaxTracePayloadRawBytes
	MaxTraceDecompressedBytes     = memengine.MaxTraceDecompressedBytes
	RestrictedTierLevel           = memengine.RestrictedTierLevel
	LockedNoteLevel               = memengine.LockedNoteLevel
	ClassAdjudicationCheckpoint   = memengine.ClassAdjudicationCheckpoint
	DefaultUniversalVerifyBaseURL = memengine.DefaultUniversalVerifyBaseURL
	MaxShareableCapsuleLevel      = memengine.MaxShareableCapsuleLevel
)

type (
	AppendTraceInput          = memengine.AppendTraceInput
	AppendTraceResult         = memengine.AppendTraceResult
	CapsuleExportOpts         = memengine.CapsuleExportOpts
	CapsuleExportResult       = memengine.CapsuleExportResult
	CapsuleImportOpts         = memengine.CapsuleImportOpts
	CapsuleImportResult       = memengine.CapsuleImportResult
	CapsuleInspectResult      = memengine.CapsuleInspectResult
	ClaimSpec                 = memengine.ClaimSpec
	Config                    = memengine.Config
	DisclosedAssertionOpening = memengine.DisclosedAssertionOpening
	DisclosedClaimOpening     = memengine.DisclosedClaimOpening
	EditFragmentInput         = memengine.EditFragmentInput
	ForgetOptions             = memengine.ForgetOptions
	FragmentFieldProof        = memengine.FragmentFieldProof
	FragmentValidity          = memengine.FragmentValidity
	GroundedAnswerInput       = memengine.GroundedAnswerInput
	GroundedAnswerResult      = memengine.GroundedAnswerResult
	LineageGraphEdge          = memengine.LineageGraphEdge
	LineageNode               = memengine.LineageNode
	LineageReport             = memengine.LineageReport
	MergeBranchInput          = memengine.MergeBranchInput
	MergeBranchResult         = memengine.MergeBranchResult
	OntologyCommitResult      = memengine.OntologyCommitResult
	OpenPlaintextOpts         = memengine.OpenPlaintextOpts
	RecallInput               = memengine.RecallInput
	RecalledClaim             = memengine.RecalledClaim
	RecalledFragment          = memengine.RecalledFragment
	ReceiptVerification       = memengine.ReceiptVerification
	RememberInput             = memengine.RememberInput
	RememberResult            = memengine.RememberResult
	RepoAnchorSummary         = memengine.RepoAnchorSummary
	RepoSummary               = memengine.RepoSummary
	SellEvaluation            = memengine.SellEvaluation
	ShardChainReport          = memengine.ShardChainReport
	ShardPackResult           = memengine.ShardPackResult
	SponsoredBatchEnvelope    = memengine.SponsoredBatchEnvelope
	SupersessionEvent         = memengine.SupersessionEvent
	TraceView                 = memengine.TraceView
	VerifiedFactInfo          = memengine.VerifiedFactInfo
	rememberTxOutcome         = memengine.RememberTxOutcome
)

var (
	ComputeJointPolicyHash          = memengine.ComputeJointPolicyHash
	ErrHolderMismatch               = memengine.ErrHolderMismatch
	ErrMergeConflict                = memengine.ErrMergeConflict
	FormatVerifyURL                 = memengine.FormatVerifyURL
	IsPrivilegedSchemaShard         = memengine.IsPrivilegedSchemaShard
	IsSystemShard                   = memengine.IsSystemShard
	OpenSealedKeyRingWithWallet     = memengine.OpenSealedKeyRingWithWallet
	RevocationKeyDigest             = memengine.RevocationKeyDigest
	ShareableCapsulePrincipal       = memengine.ShareableCapsulePrincipal
	ValidateExternalImportShardName = memengine.ValidateExternalImportShardName
	ValidateShardName               = memengine.ValidateShardName
)

func ownerPrincipal() policy.Principal           { return memengine.OwnerPrincipal() }
func isOperatorPrincipal(p policy.Principal) bool { return memengine.IsOperatorPrincipal(p) }
func verifyStoredFragmentLeaf(f store.FragmentRecord) bool {
	return memengine.VerifyStoredFragmentLeaf(f)
}
func strictStoredFragmentHDPValid(f store.FragmentRecord) bool {
	return memengine.StrictStoredFragmentHDPValid(f)
}
func decodeHex32(s string) []byte { return memengine.DecodeHex32(s) }
func formatVerifyURL(baseURL, token string) string {
	return memengine.FormatVerifyURL(baseURL, token)
}
func isInsufficientFundsAnchorErr(err error) bool {
	return memengine.IsInsufficientFundsAnchorErr(err)
}
