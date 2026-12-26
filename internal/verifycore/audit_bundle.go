package verifycore

import (
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"github.com/bsv-blockchain/go-sdk/transaction/chaintracker"
	"github.com/kryptokrates/nektar-core/contracts"
	"github.com/kryptokrates/nektar-core/core"
	"github.com/kryptokrates/nektar-core/lattice"
	"github.com/kryptokrates/nektar/internal/policy"
	"github.com/kryptokrates/nektar/internal/reasoning"
	"github.com/kryptokrates/nektar/internal/render"
	"github.com/lightwebinc/bcommon/guard"
	"strings"

	"github.com/kryptokrates/nektar-core/abox"
	"github.com/kryptokrates/nektar-core/merkle"
	"github.com/kryptokrates/nektar-core/protocol"
)

// AuditFragmentEvidence packages one anchored fragment's payload, provenance, leaf preimage metadata,
// SPV ProofBundle, and extracted on-chain authorship for standalone offline verification (§16).
type AuditFragmentEvidence struct {
	Shard               string                           `json:"shard"`
	Seq                 int64                            `json:"seq"`
	RecordClass         string                           `json:"recordClass,omitempty"` // "note" (default) | "trace" (0x02)
	Level               int                              `json:"level,omitempty"`
	Public              bool                             `json:"public,omitempty"`
	Tainted             bool                             `json:"tainted,omitempty"`
	Class               string                           `json:"class,omitempty"`
	Distilled           bool                             `json:"distilled,omitempty"`
	DeltaPatchHash      string                           `json:"deltaPatchHash,omitempty"`
	OriginHash          string                           `json:"originHash,omitempty"`
	HDP                 string                           `json:"hdp"`
	Leaf                string                           `json:"leaf"`
	MPERoot             string                           `json:"mpeRoot"`
	ContentSHA256       string                           `json:"contentSha256,omitempty"`
	CiphertextSHA256    string                           `json:"ciphertextSha256,omitempty"`
	CommitHash          string                           `json:"commitHash,omitempty"`
	TransitionHash      string                           `json:"transitionHash,omitempty"`
	Data                []byte                           `json:"data,omitempty"`
	Provenance          []byte                           `json:"provenance,omitempty"`
	AcceptedAtoms       []string                         `json:"acceptedAtoms,omitempty"`
	UnanchoredDraft     bool                             `json:"unanchoredDraft,omitempty"`
	RedactedPlaintext   bool                             `json:"redactedPlaintext,omitempty"`
	SealedEnvelope      *lattice.SealedEnvelope          `json:"sealedEnvelope,omitempty"`
	ClaimProof          *merkle.SelectiveDisclosureProof `json:"claimProof,omitempty"`
	DisclosedOpenings   []DisclosedClaimOpening          `json:"disclosedOpenings,omitempty"`
	DisclosedAssertions []DisclosedAssertionOpening      `json:"disclosedAssertions,omitempty"`
	Proof               *contracts.ProofBundle           `json:"proof,omitempty"`
	SponsoredProof      *CompositeNotarizationProof      `json:"sponsoredProof,omitempty"`
	Authorship          *contracts.AnchorAuthorship      `json:"authorship,omitempty"`
}

// AuditRevocationProof binds a 256-bit Sparse Merkle non-inclusion proof to an anchored batch's
// BatchAnchorZKMeta (which commits RevocationSMTRoot inside NektarAnchor.StateHash, §19).
type AuditRevocationProof struct {
	KeyID           string                    `json:"keyId"`
	SMTRootHex      string                    `json:"smtRootHex"`
	SMTProof        *merkle.SMTProof          `json:"smtProof"`
	AnchorBatchR    string                    `json:"anchorBatchR,omitempty"`
	AnchorStateQ    string                    `json:"anchorStateQ,omitempty"`
	AnchorBatchMeta *protocol.BatchAnchorMeta `json:"anchorBatchMeta,omitempty"`
	AnchorBEEF      []byte                    `json:"anchorBeef,omitempty"`
}

// AuditBundle is a self-contained, SQLite-free verification artifact (§16) bundling a signed
// nektarr1.* Receipt, SPV ProofBundles for every citation/rule/policy, Merkle-committed PolicyDAGProofs,
// optional §19 RotationCert chains, and 256-bit Sparse Merkle non-revocation proofs.
type AuditBundle struct {
	Version                  int                                       `json:"v"`
	Network                  string                                    `json:"network,omitempty"`
	BundleHash               string                                    `json:"bundleHash"`
	SignerHandle             string                                    `json:"signerHandle,omitempty"`
	FingerTxID               string                                    `json:"fingerTxId,omitempty"`
	FingerProof              *core.BfingerHandleProof                  `json:"fingerProof,omitempty"`
	SignerIdentityPub        string                                    `json:"signerIdentityPub,omitempty"`
	SignerIdentitySig        string                                    `json:"signerIdentitySig,omitempty"`
	ReceiptToken             string                                    `json:"receiptToken"`
	Receipt                  reasoning.Receipt                         `json:"receipt"`
	ReceiptProof             *contracts.ProofBundle                    `json:"receiptProof,omitempty"`
	Citations                map[string]AuditFragmentEvidence          `json:"citations,omitempty"`
	PremiseAncestors         map[string]AuditFragmentEvidence          `json:"premiseAncestors,omitempty"`
	Rules                    map[string]AuditFragmentEvidence          `json:"rules,omitempty"`
	PolicyFragment           *AuditFragmentEvidence                    `json:"policyFragment,omitempty"`
	PolicyDAGRoot            string                                    `json:"policyDagRoot,omitempty"`
	PolicyPrincipal          policy.Principal                          `json:"policyPrincipal"`
	PolicyDAGProofs          map[string]*policy.PolicyDAGProof         `json:"policyDagProofs,omitempty"`
	AuthzReceipt             *policy.DecisionReceipt                   `json:"authzReceipt,omitempty"`
	GenesisIssuerPub         string                                    `json:"genesisIssuerPub,omitempty"`
	RotationChain            []contracts.RotationCert                  `json:"rotationChain,omitempty"`
	RotationProofs           []*contracts.ProofBundle                  `json:"rotationProofs,omitempty"`
	RevocationProofs         []AuditRevocationProof                    `json:"revocationProofs,omitempty"`
	ShardTransitions         map[string][]core.TransitionRecord        `json:"shardTransitions,omitempty"`
	ExecutionTraces          map[string][]protocol.CanonicalTransition `json:"executionTraces,omitempty"`
	TraceEvidence            map[string]AuditFragmentEvidence          `json:"traceEvidence,omitempty"`
	NegationSnapshots        map[string][]AuditNegationBatch           `json:"negationSnapshots,omitempty"`
	ABoxRoot                 string                                    `json:"aboxRoot,omitempty"`
	ABoxTierInclusions       []abox.ABoxTierInclusionProof             `json:"aboxTierInclusions,omitempty"`
	ABoxNonMembershipProofs  []abox.ABoxNonMembershipProof             `json:"aboxNonMembershipProofs,omitempty"`
	ABoxNoNewerEpochProofs   []abox.ABoxNoNewerEpochProof              `json:"aboxNoNewerEpochProofs,omitempty"`
	ABoxPrefixSliceProofs    []abox.ABoxPrefixSliceProof               `json:"aboxPrefixSliceProofs,omitempty"`
	PredicatePartitionProofs []abox.PredicatePartitionProof            `json:"predicatePartitionProofs,omitempty"`
	RulesRoot                string                                    `json:"rulesRoot,omitempty"`
	TierRulesProofs          []reasoning.TierRulesProof                `json:"tierRulesProofs,omitempty"`
	Adjudication             *protocol.AdjudicationTransition          `json:"adjudication,omitempty"`
	AdjudicationChain        []protocol.AdjudicationTransition         `json:"adjudicationChain,omitempty"`
	ContextAttrs             map[string]string                         `json:"contextAttrs,omitempty"`
	QueryFacts               []string                                  `json:"queryFacts,omitempty"`
	CausalLinks              []protocol.CausalLink                     `json:"causalLinks,omitempty"`
	AdjudicationAnchorMeta   *protocol.BatchAnchorMeta                 `json:"adjudicationAnchorMeta,omitempty"`
	AdjudicationAnchorBEEF   []byte                                    `json:"adjudicationAnchorBeef,omitempty"`
	ConsensusTimeMS          int64                                     `json:"consensusTimeMs,omitempty"`
	ConsensusHeight          int64                                     `json:"consensusHeight,omitempty"`
	ConsensusHeaderHex       string                                    `json:"consensusHeaderHex,omitempty"`
	DerivedTier              int                                       `json:"derivedTier,omitempty"`
	PartiallyRedacted        bool                                      `json:"partiallyRedacted,omitempty"`
	SealedDerivations        *lattice.SealedEnvelope                   `json:"sealedDerivations,omitempty"`
	SealedTierRules          map[int]*lattice.SealedEnvelope           `json:"sealedTierRules,omitempty"`
	CausalityTrail           []string                                  `json:"causalityTrail,omitempty"`
	ProvenAssertions         []protocol.CanonicalAssertion             `json:"provenAssertions,omitempty"`
	CompiledOutput           *render.CompiledOutput                    `json:"compiledOutput,omitempty"`
	AttestationOnly          bool                                      `json:"attestationOnly,omitempty"`
	HonestyNote              string                                    `json:"honestyNote,omitempty"`
	TruthNote                string                                    `json:"truthNote"`
}

// AuditVerifyOptions configures standalone offline VerifyAuditBundle (§16).
type AuditVerifyOptions struct {
	Tracker                  chaintracker.ChainTracker
	MinDepth                 int
	OfflineStructural        bool
	AllowUnanchored          bool                                                     // opt-in acceptance of signed unanchored draft citations (Verdict="amber")
	RequireMined             bool                                                     // reject 0-conf broadcast citations even when SPV input ancestry verifies
	ExpectedNetwork          string                                                   // optional active BSV network ("main" | "testnet") enforced fail-closed
	TrustedPolicyDAGRoot     string                                                   // optional pinned PolicyDAG root required by the external verifier
	ExpectedGenesisPub       string                                                   // optional pinned genesis issuer pubkey hex (verified via RotationChain -> Receipt.IssuerPub)
	DisclosureKeyRing        *lattice.KeyRing                                         // optional higher-tier GGM KeyRing to decrypt redacted SealedEnvelopes for trustless replay
	DisclosureManifests      map[string]*lattice.Manifest                             // optional GGM domain-DAG manifests accompanying DisclosureKeyRing
	ResolveHandlePub         func(ctx context.Context, handle string) (string, error) // optional bfinger/BRC-169 handle -> pubkey resolver; mismatches fail closed
	KnownIssuerHeadSeq       uint64                                                   // optional observed node-global IssuerSeq head for cherry-pick gap detection
	KnownIssuerLogRoots      map[uint64]string                                        // optional pinned IssuerSeq -> IssuerLogRoot checkpoints for split-view equivocation detection
	RequireStateReachability bool                                                     // fail closed when !Adjudication.Detached && Adjudication.Seq > 1 omits AdjudicationChain (§16)
	MaxOfflineAnchorAgeSec   int64                                                    // optional bound on offline anchor consensus age when Tracker == nil (Paper Limit #6)
	NowUnix                  int64                                                    // optional deterministic clock override for MaxOfflineAnchorAgeSec checks
}

// AuditBundleVerification summarizes the standalone offline verification verdict for an AuditBundle.
type AuditBundleVerification struct {
	OK                        bool                      `json:"ok"`
	Verdict                   string                    `json:"verdict"` // green | amber | red
	RefusalCode               string                    `json:"refusalCode,omitempty"`
	Finality                  string                    `json:"finality,omitempty"` // local_signed | mempool_accepted | block_settled | reorged_orphaned
	LatencyNote               string                    `json:"latencyNote,omitempty"`
	NotBeforeMinHeight        uint32                    `json:"notBeforeMinHeight,omitempty"`
	AnchoredMaxHeight         int64                     `json:"anchoredMaxHeight,omitempty"`
	Network                   string                    `json:"network,omitempty"`
	Reason                    string                    `json:"reason"`
	BundleHash                string                    `json:"bundleHash"`
	ReceiptHash               string                    `json:"receiptHash"`
	SignerHandle              string                    `json:"signerHandle,omitempty"`
	SignerIdentityPub         string                    `json:"signerIdentityPub,omitempty"`
	HandleVerified            bool                      `json:"handleVerified,omitempty"`
	CitationsVerified         int                       `json:"citationsVerified"`
	CitationsMined            int                       `json:"citationsMined,omitempty"`
	CitationsBroadcast        int                       `json:"citationsBroadcast,omitempty"`
	CitationsDraft            int                       `json:"citationsDraft,omitempty"`
	RulesVerified             int                       `json:"rulesVerified"`
	DerivationsVerified       int                       `json:"derivationsVerified"`
	ABoxProofsVerified        int                       `json:"aboxProofsVerified,omitempty"`
	TierRulesProofsVerified   int                       `json:"tierRulesProofsVerified,omitempty"`
	PolicyDAGVerified         int                       `json:"policyDagVerified"`
	RevocationsVerified       int                       `json:"revocationsVerified"`
	PremiseAncestorsVerified  int                       `json:"premiseAncestorsVerified,omitempty"`
	ClaimProofsVerified       int                       `json:"claimProofsVerified,omitempty"`
	AssertionProofsVerified   int                       `json:"assertionProofsVerified,omitempty"`
	TransitionsVerified       int                       `json:"transitionsVerified,omitempty"`
	TransitionHeadPhases      map[string]string         `json:"transitionHeadPhases,omitempty"`
	TransitionAccepting       map[string]bool           `json:"transitionAccepting,omitempty"`
	ExecutionTracesVerified   int                       `json:"executionTracesVerified,omitempty"`
	SponsoredProofsVerified   int                       `json:"sponsoredProofsVerified,omitempty"`
	RotationVerified          bool                      `json:"rotationVerified,omitempty"`
	AdjudicationVerdict       string                    `json:"adjudicationVerdict,omitempty"`
	AdjudicationVerified      bool                      `json:"adjudicationVerified,omitempty"`
	StateReachabilityVerified bool                      `json:"stateReachabilityVerified,omitempty"`
	CausalLinksVerified       bool                      `json:"causalLinksVerified,omitempty"`
	DelegationsVerified       int                       `json:"delegationsVerified,omitempty"`
	AuthzReceiptVerified      bool                      `json:"authzReceiptVerified,omitempty"`
	DerivedTier               int                       `json:"derivedTier,omitempty"`
	PartiallyRedacted         bool                      `json:"partiallyRedacted,omitempty"`
	CompiledOutputVerified    bool                      `json:"compiledOutputVerified,omitempty"`
	Transparency              *TransparencyVerification `json:"transparency,omitempty"`
	OutpointUnspentChecked    bool                      `json:"outpointUnspentChecked"`
	UnspentCheckNote          string                    `json:"unspentCheckNote,omitempty"`
	AttestationOnly           bool                      `json:"attestationOnly,omitempty"`
	HonestyNote               string                    `json:"honestyNote,omitempty"`
	TruthNote                 string                    `json:"truthNote"`
}

func computeAuditBundleHash(b AuditBundle) (string, error) {
	b.BundleHash = ""
	raw, err := core.CanonicalJSON(b)
	if err != nil {
		return "", err
	}
	return core.ToHex(core.DSHA256(core.Concat(core.TagAuditBundleV1, raw))), nil
}

func refKeyStr(ref reasoning.FragmentRef) string {
	return fmt.Sprintf("%s#%d", ref.Shard, ref.Seq)
}

// ExtractBlockHeightFromBEEF returns the mined block height embedded in an AtomicBEEF's BUMP, or 0 if unmined.
func ExtractBlockHeightFromBEEF(beef []byte) int64 {
	return extractBlockHeightFromBEEF(beef)
}

func extractBlockHeightFromBEEF(beef []byte) int64 {
	if len(beef) == 0 {
		return 0
	}
	_, tx, _, err := guard.ParseBEEF(beef, guard.DefaultBound)
	if err != nil || tx == nil || tx.MerklePath == nil {
		return 0
	}
	return int64(tx.MerklePath.BlockHeight)
}

func extractProofTailAuthorship(pb *contracts.ProofBundle) *contracts.AnchorAuthorship {
	if pb == nil || len(pb.ChainTail) < 2 {
		return nil
	}
	prev := pb.ChainTail[len(pb.ChainTail)-2]
	cur := pb.ChainTail[len(pb.ChainTail)-1]
	_, prevTx, _, err1 := guard.ParseBEEF(prev.AnchorBEEF, guard.DefaultBound)
	_, curTx, _, err2 := guard.ParseBEEF(cur.AnchorBEEF, guard.DefaultBound)
	if err1 != nil || err2 != nil || prevTx == nil || curTx == nil || len(prevTx.Outputs) == 0 {
		return nil
	}
	auth, err := contracts.ExtractAnchorAuthorship(curTx, 0, prevTx.Outputs[0])
	if err != nil {
		return nil
	}
	return auth
}

func verifyAuditShardTransitionsOffline(bundle *AuditBundle, out *AuditBundleVerification) error {
	if bundle == nil || len(bundle.ShardTransitions) == 0 {
		return nil
	}
	hashSets := make(map[string]map[string]bool, len(bundle.ShardTransitions))
	out.TransitionHeadPhases = make(map[string]string, len(bundle.ShardTransitions))
	out.TransitionAccepting = make(map[string]bool, len(bundle.ShardTransitions))
	for shard, trs := range bundle.ShardTransitions {
		res, err := core.VerifyTransitionChainWithOptions(core.Zero32Bytes(), trs, core.TransitionVerifyOptions{})
		if err != nil {
			return fmt.Errorf("shard %q automaton transition chain invalid: %w", shard, err)
		}
		out.TransitionHeadPhases[shard] = string(res.FinalPhase)
		out.TransitionAccepting[shard] = res.Accepting
		if bundle.AdjudicationAnchorMeta != nil && bundle.AdjudicationAnchorMeta.Version >= 4 && bundle.AdjudicationAnchorMeta.TransitionMerkleRoot != "" {
			if mErr := merkle.VerifyTransitionPrefixMerkleRoot(trs, bundle.AdjudicationAnchorMeta.HeadStepStateQ, bundle.AdjudicationAnchorMeta.TransitionMerkleRoot); mErr == nil {
				if !core.HasAcceptingPhase(trs) {
					return fmt.Errorf("shard %q v4-anchored automaton trace has no accepting state in F", shard)
				}
			}
		}
		hset := make(map[string]bool, len(trs))
		for _, tr := range trs {
			hset[strings.ToLower(core.ToHex(tr.Hash))] = true
		}
		hashSets[shard] = hset
		out.TransitionsVerified += res.Count
	}
	for _, ev := range bundle.Citations {
		if ev.TransitionHash == "" {
			continue
		}
		if hset, ok := hashSets[ev.Shard]; ok && !hset[strings.ToLower(strings.TrimSpace(ev.TransitionHash))] {
			return fmt.Errorf("citation %s#%d transitionHash %s missing from verified shard transition chain", ev.Shard, ev.Seq, ev.TransitionHash)
		}
	}
	return nil
}

func verifyAuditSPVBundle(ctx context.Context, pb *contracts.ProofBundle, opts AuditVerifyOptions) (string, error) {
	if pb == nil {
		return "", errors.New("missing SPV ProofBundle")
	}
	minDepth := opts.MinDepth
	if minDepth <= 0 {
		minDepth = 1
	}
	if opts.OfflineStructural {
		vr := contracts.VerifyFragmentStructural(*pb)
		if !vr.OK {
			return "", fmt.Errorf("structural SPV verification failed: %s", vr.Reason)
		}
		return "mined", nil
	}
	vr, _ := contracts.VerifyFragmentWithMemo(ctx, *pb, opts.Tracker, minDepth, nil)
	if vr.OK {
		return "mined", nil
	}
	if !opts.RequireMined && vr.Reason == "Unsettled" && vr.AncestryVerified && contracts.VerifyFragmentStructural(*pb).OK {
		return "broadcast", nil
	}
	return "", fmt.Errorf("SPV verification failed: %s", vr.Reason)
}

const maxAuditPremiseAncestors = 64

func isAllowedOnlyMeRedactedCitation(ev AuditFragmentEvidence) bool {
	return ev.Level >= 80 &&
		strings.TrimSpace(ev.CiphertextSHA256) != "" &&
		len(ev.Data) == 0 &&
		ev.ClaimProof != nil &&
		len(ev.DisclosedOpenings) > 0
}

func reconstructDisclosedOpeningsText(ev AuditFragmentEvidence) string {
	parts := make([]string, 0, len(ev.DisclosedOpenings))
	for _, op := range ev.DisclosedOpenings {
		txt := strings.TrimSpace(op.Claim.Text)
		if op.Claim.Literal != "" && !strings.Contains(txt, op.Claim.Literal) {
			txt = strings.TrimRight(txt, "\n") + "\n" + op.Claim.Literal
		}
		if txt != "" {
			parts = append(parts, txt)
		}
	}
	return strings.Join(parts, "\n")
}

func isAllowedSealedRedactedCitation(ev AuditFragmentEvidence) bool {
	if ev.SealedEnvelope == nil || len(ev.Data) > 0 || strings.TrimSpace(ev.CiphertextSHA256) == "" {
		return false
	}
	ctBytes, err := hex.DecodeString(strings.TrimSpace(ev.SealedEnvelope.Ciphertext))
	if err != nil {
		return false
	}
	return strings.EqualFold(core.ToHex(core.ComputeEH(ctBytes)), strings.TrimSpace(ev.CiphertextSHA256))
}

func recomputeAuditEvidenceLeafWithPolicy(ev AuditFragmentEvidence, allowRedactedPlaintext bool) (string, error) {
	if ev.RedactedPlaintext {
		if !allowRedactedPlaintext && !isAllowedOnlyMeRedactedCitation(ev) && !isAllowedSealedRedactedCitation(ev) {
			return "", fmt.Errorf("fragment %s#%d redactedPlaintext is forbidden on direct citations/rules", ev.Shard, ev.Seq)
		}
		if strings.TrimSpace(ev.CiphertextSHA256) == "" || len(ev.Data) > 0 {
			return "", fmt.Errorf("fragment %s#%d invalid redactedPlaintext ancestor envelope", ev.Shard, ev.Seq)
		}
	}
	hdpBytes, err := hex.DecodeString(strings.TrimSpace(ev.HDP))
	if err != nil || len(hdpBytes) != 32 {
		return "", fmt.Errorf("fragment %s#%d invalid 32-byte HDP", ev.Shard, ev.Seq)
	}
	if ev.UnanchoredDraft && len(ev.Provenance) == 0 {
		return "", fmt.Errorf("fragment %s#%d unanchored draft missing signed provenance", ev.Shard, ev.Seq)
	}
	if !ev.RedactedPlaintext && (len(ev.Provenance) == 0 || !core.VerifyHDP(ev.Data, ev.Provenance, hdpBytes)) {
		return "", fmt.Errorf("fragment %s#%d plaintext/provenance HDP verification failed", ev.Shard, ev.Seq)
	}
	ehBytes := core.ComputeEH(nil)
	if ctHex := strings.TrimSpace(ev.CiphertextSHA256); ctHex != "" {
		decodedEH, ehErr := hex.DecodeString(ctHex)
		if ehErr != nil || len(decodedEH) != 32 {
			return "", fmt.Errorf("fragment %s#%d invalid 32-byte CiphertextSHA256", ev.Shard, ev.Seq)
		}
		ehBytes = decodedEH
	}
	if core.NormalizeRecordClass(ev.RecordClass) == core.RecordClassTrace {
		return recomputeAuditTraceLeaf(ev, hdpBytes, ehBytes)
	}
	mpeBytes, err := hex.DecodeString(strings.TrimSpace(ev.MPERoot))
	if err != nil || len(mpeBytes) != 32 {
		return "", fmt.Errorf("fragment %s#%d invalid 32-byte MPERoot", ev.Shard, ev.Seq)
	}
	contentB, _ := hex.DecodeString(ev.ContentSHA256)
	commitB, _ := hex.DecodeString(ev.CommitHash)
	transB, _ := hex.DecodeString(ev.TransitionHash)
	if !ev.RedactedPlaintext && len(contentB) == 32 && !core.EqualBytes(core.SHA256(ev.Data), contentB) {
		return "", fmt.Errorf("fragment %s#%d decrypted data SHA-256 mismatches ContentSHA256", ev.Shard, ev.Seq)
	}
	if strings.TrimSpace(ev.CiphertextSHA256) != "" && !ev.RedactedPlaintext && len(ev.Provenance) == 0 && len(contentB) != 32 {
		return "", fmt.Errorf("fragment %s#%d encrypted citation missing signed provenance/contentSha256", ev.Shard, ev.Seq)
	}
	var deltaB []byte
	if s := strings.TrimSpace(ev.DeltaPatchHash); s != "" {
		db, dErr := hex.DecodeString(s)
		if dErr != nil || len(db) != 32 {
			return "", fmt.Errorf("fragment %s#%d invalid 32-byte DeltaPatchHash", ev.Shard, ev.Seq)
		}
		deltaB = db
	}
	var originB []byte
	if s := strings.TrimSpace(ev.OriginHash); s != "" {
		ob, oErr := hex.DecodeString(s)
		if oErr != nil || len(ob) != 32 {
			return "", fmt.Errorf("fragment %s#%d invalid 32-byte OriginHash", ev.Shard, ev.Seq)
		}
		originB = ob
	}
	return core.ToHex(core.ComputeLeafWithEH(core.Fragment{
		HDP:            hdpBytes,
		MPERoot:        mpeBytes,
		ContentSHA256:  contentB,
		CommitHash:     commitB,
		TransitionHash: transB,
		RecordClass:    ev.RecordClass,
		Level:          ev.Level,
		Public:         ev.Public,
		Tainted:        ev.Tainted,
		Distilled:      ev.Distilled,
		DeltaPatchHash: deltaB,
		OriginHash:     originB,
	}, ehBytes)), nil
}

func recomputeAuditTraceLeaf(ev AuditFragmentEvidence, hdpBytes, ehBytes []byte) (string, error) {
	transB, tErr := hex.DecodeString(strings.TrimSpace(ev.TransitionHash))
	if tErr != nil || len(transB) != 32 {
		return "", fmt.Errorf("trace %s#%d missing 32-byte TransitionHash", ev.Shard, ev.Seq)
	}
	if !ev.RedactedPlaintext {
		ct, dErr := protocol.DecodeCanonicalTransitionCBOR(ev.Data)
		if dErr != nil {
			return "", fmt.Errorf("trace %s#%d invalid CanonicalTransition CBOR: %w", ev.Shard, ev.Seq, dErr)
		}
		if vErr := protocol.VerifyCanonicalTransition(ct); vErr != nil {
			return "", fmt.Errorf("trace %s#%d %w", ev.Shard, ev.Seq, vErr)
		}
		_, gotTH, hErr := protocol.ComputeCanonicalTransitionHash(ct)
		if hErr != nil || !core.EqualBytes(gotTH, transB) {
			return "", fmt.Errorf("trace %s#%d TransitionHash mismatch", ev.Shard, ev.Seq)
		}
	}
	return core.ToHex(protocol.ComputeTraceLeafEnvelope(hdpBytes, ehBytes, transB)), nil
}

func verifyAuditFragmentEvidenceWithPolicy(ctx context.Context, ev AuditFragmentEvidence, opts AuditVerifyOptions, allowRedactedPlaintext bool) (string, string, error) {
	if !ev.UnanchoredDraft {
		switch {
		case ev.Proof != nil:
			if !strings.EqualFold(ev.Leaf, ev.Proof.Leaf) {
				return "", "", fmt.Errorf("fragment %s#%d leaf does not match SPV ProofBundle leaf", ev.Shard, ev.Seq)
			}
		case ev.SponsoredProof != nil:
			if !strings.EqualFold(ev.Leaf, ev.SponsoredProof.SpaceLeaf) {
				return "", "", fmt.Errorf("fragment %s#%d leaf does not match SponsoredProof spaceLeaf", ev.Shard, ev.Seq)
			}
		default:
			return "", "", fmt.Errorf("fragment %s#%d missing SPV ProofBundle and SponsoredProof", ev.Shard, ev.Seq)
		}
	} else if !opts.AllowUnanchored {
		return "", "", fmt.Errorf("fragment %s#%d is unanchored (pass --offline-structural to accept signed draft)", ev.Shard, ev.Seq)
	}
	gotLeaf, err := recomputeAuditEvidenceLeafWithPolicy(ev, allowRedactedPlaintext)
	if err != nil {
		return "", "", err
	}
	if !strings.EqualFold(gotLeaf, ev.Leaf) {
		return "", "", fmt.Errorf("fragment %s#%d recomputed Leaf mismatch", ev.Shard, ev.Seq)
	}
	if ev.ClaimProof != nil || len(ev.DisclosedOpenings) > 0 || len(ev.DisclosedAssertions) > 0 {
		if err := verifyAuditEvidenceClaimProofs(ev); err != nil {
			return "", "", fmt.Errorf("fragment %s#%d %w", ev.Shard, ev.Seq, err)
		}
	}
	anchorState := "draft"
	if !ev.UnanchoredDraft {
		if ev.Proof != nil {
			var spvErr error
			anchorState, spvErr = verifyAuditSPVBundle(ctx, ev.Proof, opts)
			if spvErr != nil {
				return "", "", fmt.Errorf("fragment %s#%d %w", ev.Shard, ev.Seq, spvErr)
			}
			if err := verifyAuditEvidenceAuthorship(ev); err != nil {
				return "", "", fmt.Errorf("fragment %s#%d %w", ev.Shard, ev.Seq, err)
			}
		} else {
			if len(ev.Provenance) > 0 {
				prov, pErr := core.ParseProvenance(ev.Provenance)
				if pErr != nil || strings.TrimSpace(prov.SignerPub) == "" {
					return "", "", fmt.Errorf("fragment %s#%d malformed provenance on sponsored proof", ev.Shard, ev.Seq)
				}
				if !strings.EqualFold(prov.SignerPub, ev.SponsoredProof.SubmitterPub) {
					return "", "", fmt.Errorf("fragment %s#%d sponsored submitterPub mismatches provenance signerPub", ev.Shard, ev.Seq)
				}
			}
			var spvErr error
			anchorState, spvErr = VerifyCompositeNotarizationProof(ctx, ev.SponsoredProof, opts)
			if spvErr != nil {
				return "", "", fmt.Errorf("fragment %s#%d %w", ev.Shard, ev.Seq, spvErr)
			}
		}
	}
	txt := string(ev.Data)
	if ev.RedactedPlaintext && len(ev.Data) == 0 {
		if ev.SealedEnvelope != nil && opts.DisclosureKeyRing != nil {
			if err := lattice.VerifyKeyRingSignature(opts.DisclosureKeyRing, ""); err != nil {
				return "", "", fmt.Errorf("fragment %s#%d invalid DisclosureKeyRing: %w", ev.Shard, ev.Seq, err)
			}
			plain, okOpen, oErr := lattice.OpenWithKeyRing(ev.SealedEnvelope, opts.DisclosureKeyRing, opts.DisclosureManifests)
			if oErr != nil {
				return "", "", fmt.Errorf("fragment %s#%d OpenWithKeyRing failed: %w", ev.Shard, ev.Seq, oErr)
			}
			if okOpen {
				hdpBytes, _ := hex.DecodeString(strings.TrimSpace(ev.HDP))
				if len(ev.Provenance) == 0 || !core.VerifyHDP(plain, ev.Provenance, hdpBytes) {
					return "", "", fmt.Errorf("fragment %s#%d unlocked SealedEnvelope HDP mismatch", ev.Shard, ev.Seq)
				}
				txt = string(plain)
			}
		}
		if txt == "" && len(ev.DisclosedOpenings) > 0 {
			txt = reconstructDisclosedOpeningsText(ev)
		}
	}
	if len(ev.AcceptedAtoms) > 0 {
		txt = strings.TrimRight(txt, "\n") + "\n" + strings.Join(ev.AcceptedAtoms, "\n")
	}
	if ev.Proof != nil {
		if bh, hdrUnix := extractConsensusTimeFromProof(ev.Proof); bh > 0 {
			ref := reasoning.FragmentRef{Shard: ev.Shard, Seq: ev.Seq}
			txt = reasoning.AppendConsensusTimeAtoms(ref, bh, reasoning.ConsensusTimeForAnchor(bh, hdrUnix), txt)
		}
	}
	return txt, anchorState, nil
}
