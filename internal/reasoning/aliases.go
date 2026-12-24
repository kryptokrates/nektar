package reasoning

import (
	"github.com/kryptokrates/nektar-core/receipt"
)

// Re-export pure receipt, grounding, triple, and consensus-time primitives from nektar-core/receipt.
const (
	TruthNote                = receipt.TruthNote
	ReceiptTokenPrefix       = receipt.ReceiptTokenPrefix
	MaxMangleFacts           = receipt.MaxMangleFacts
	MaxMangleRules           = receipt.MaxMangleRules
	MaxMangleProgramBytes    = receipt.MaxMangleProgramBytes
	MaxMangleDerivedFacts    = receipt.MaxMangleDerivedFacts
	MaxDerivationDepth       = receipt.MaxDerivationDepth
	GenesisConsensusBaseUnix = receipt.GenesisConsensusBaseUnix

	AxiomSubClassOf          = receipt.AxiomSubClassOf
	AxiomSubPropertyOf       = receipt.AxiomSubPropertyOf
	AxiomDomain              = receipt.AxiomDomain
	AxiomRange               = receipt.AxiomRange
	AxiomInverseOf           = receipt.AxiomInverseOf
	AxiomTransitiveProperty  = receipt.AxiomTransitiveProperty
	AxiomSymmetricProperty   = receipt.AxiomSymmetricProperty
	AxiomIrreflexiveProperty = receipt.AxiomIrreflexiveProperty
	AxiomFunctionalProperty  = receipt.AxiomFunctionalProperty
	AxiomPropertyChain       = receipt.AxiomPropertyChain
	AxiomSameAs              = receipt.AxiomSameAs
	AxiomDifferentFrom       = receipt.AxiomDifferentFrom
	AxiomDisjointWith        = receipt.AxiomDisjointWith
	AxiomComplementOf        = receipt.AxiomComplementOf
	AxiomDeonticObligation   = receipt.AxiomDeonticObligation
	AxiomDeonticProhibition  = receipt.AxiomDeonticProhibition
	AxiomDeonticPermission   = receipt.AxiomDeonticPermission
	AxiomMangleRule          = receipt.AxiomMangleRule
)

type (
	ClaimSelector           = receipt.ClaimSelector
	FragmentRef             = receipt.FragmentRef
	QuoteCite               = receipt.QuoteCite
	Claim                   = receipt.Claim
	GroundedClaim           = receipt.GroundedClaim
	GroundingReport         = receipt.GroundingReport
	FragmentFetcher         = receipt.FragmentFetcher
	DetailedFragmentFetcher = receipt.DetailedFragmentFetcher
	FetchedFragment         = receipt.FetchedFragment
	EntailFunc              = receipt.EntailFunc
	ModelIdentity           = receipt.ModelIdentity
	Delegation              = receipt.Delegation
	PaymentSummary          = receipt.PaymentSummary
	Receipt                 = receipt.Receipt
	CommittedFact           = receipt.CommittedFact
	CommittedRule           = receipt.CommittedRule
	DerivationNode          = receipt.DerivationNode
	CoveredPredRef          = receipt.CoveredPredRef
	AggregationRow          = receipt.AggregationRow
	AggregationProof        = receipt.AggregationProof
	DerivationStep          = receipt.DerivationStep
	FactVerifier            = receipt.FactVerifier
	RuleVerifier            = receipt.RuleVerifier
	NegationVerifier        = receipt.NegationVerifier
	AxiomKind               = receipt.AxiomKind
	OntologyAxiom           = receipt.OntologyAxiom
	ConsistencyReport       = receipt.ConsistencyReport
	Triple                  = receipt.Triple
)

var (
	ClaimAt                   = receipt.ClaimAt
	ClaimSelectorFromPtr      = receipt.ClaimSelectorFromPtr
	ComputeAxiomHash          = receipt.ComputeAxiomHash
	ComputeDelegationsDigest  = receipt.ComputeDelegationsDigest
	ComputeDerivationDigest   = receipt.ComputeDerivationDigest
	ComputeRuleHash           = receipt.ComputeRuleHash
	ComputeTripleHash         = receipt.ComputeTripleHash
	ConsensusTimeForAnchor    = receipt.ConsensusTimeForAnchor
	DecodeTripleCBOR          = receipt.DecodeTripleCBOR
	DelegationDigestV2        = receipt.DelegationDigestV2
	DelegationDigestV3        = receipt.DelegationDigestV3
	EncodeDerivationCBOR      = receipt.EncodeDerivationCBOR
	EncodeReceiptCBOR         = receipt.EncodeReceiptCBOR
	EncodeTripleCBOR          = receipt.EncodeTripleCBOR
	FinalizeTriple            = receipt.FinalizeTriple
	IsAssertoricModality      = receipt.IsAssertoricModality
	IsReservedSystemPredicate = receipt.IsReservedSystemPredicate
	ParseNTripleLine          = receipt.ParseNTripleLine
	ParseReceiptToken         = receipt.ParseReceiptToken
	ReceiptHash               = receipt.ReceiptHash
	ReceiptSignDigest         = receipt.ReceiptSignDigest
	ReceiptToken              = receipt.ReceiptToken
	ValidateCausalTimeOrder   = receipt.ValidateCausalTimeOrder
	VerifyDelegations         = receipt.VerifyDelegations
	VerifyReceiptSignature    = receipt.VerifyReceiptSignature
)
