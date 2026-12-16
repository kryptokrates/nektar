package verifycore

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"strings"

	"github.com/bsv-blockchain/go-sdk/transaction/chaintracker"
	"github.com/kryptokrates/nektar-core/artifactsig"
	"github.com/kryptokrates/nektar-core/contracts"
	"github.com/kryptokrates/nektar-core/core"
	"github.com/kryptokrates/nektar-core/lattice"
	"github.com/kryptokrates/nektar/internal/policy"
	"github.com/kryptokrates/nektar/internal/reasoning"
	"github.com/kryptokrates/nektar/internal/render"
	"github.com/lightwebinc/bcommon/guard"
)

// AuditFragmentEvidence packages one anchored fragment's payload, provenance, leaf preimage metadata,
// SPV ProofBundle, and extracted on-chain authorship for standalone offline verification (§16).
type AuditFragmentEvidence struct {
	Shard               string                         `json:"shard"`
	Seq                 int64                          `json:"seq"`
	RecordClass         string                         `json:"recordClass,omitempty"` // "note" (default) | "trace" (0x02)
	Level               int                            `json:"level,omitempty"`
	Class               string                         `json:"class,omitempty"`
	Distilled           bool                           `json:"distilled,omitempty"`
	HDP                 string                         `json:"hdp"`
	Leaf                string                         `json:"leaf"`
	MPERoot             string                         `json:"mpeRoot"`
	ContentSHA256       string                         `json:"contentSha256,omitempty"`
	CiphertextSHA256    string                         `json:"ciphertextSha256,omitempty"`
	CommitHash          string                         `json:"commitHash,omitempty"`
	TransitionHash      string                         `json:"transitionHash,omitempty"`
	Data                []byte                         `json:"data,omitempty"`
	Provenance          []byte                         `json:"provenance,omitempty"`
	AcceptedAtoms       []string                       `json:"acceptedAtoms,omitempty"`
	UnanchoredDraft     bool                           `json:"unanchoredDraft,omitempty"`
	RedactedPlaintext   bool                           `json:"redactedPlaintext,omitempty"`
	SealedEnvelope      *lattice.SealedEnvelope        `json:"sealedEnvelope,omitempty"`
	ClaimProof          *core.SelectiveDisclosureProof `json:"claimProof,omitempty"`
	DisclosedOpenings   []DisclosedClaimOpening        `json:"disclosedOpenings,omitempty"`
	DisclosedAssertions []DisclosedAssertionOpening    `json:"disclosedAssertions,omitempty"`
	Proof               *contracts.ProofBundle         `json:"proof,omitempty"`
	SponsoredProof      *CompositeNotarizationProof    `json:"sponsoredProof,omitempty"`
	Authorship          *contracts.AnchorAuthorship    `json:"authorship,omitempty"`
}

// AuditRevocationProof binds a 256-bit Sparse Merkle non-inclusion proof to an anchored batch's
// BatchAnchorZKMeta (which commits RevocationSMTRoot inside NektarAnchor.StateHash, §19).
type AuditRevocationProof struct {
	KeyID           string                `json:"keyId"`
	SMTRootHex      string                `json:"smtRootHex"`
	SMTProof        *core.SMTProof        `json:"smtProof"`
	AnchorBatchR    string                `json:"anchorBatchR,omitempty"`
	AnchorStateQ    string                `json:"anchorStateQ,omitempty"`
	AnchorBatchMeta *core.BatchAnchorMeta `json:"anchorBatchMeta,omitempty"`
	AnchorBEEF      []byte                `json:"anchorBeef,omitempty"`
}

// AuditBundle is a self-contained, SQLite-free verification artifact (§16) bundling a signed
// nektarr1.* Receipt, SPV ProofBundles for every citation/rule/policy, Merkle-committed PolicyDAGProofs,
// optional §19 RotationCert chains, and 256-bit Sparse Merkle non-revocation proofs.
type AuditBundle struct {
	Version                  int                                   `json:"v"`
	Network                  string                                `json:"network,omitempty"`
	BundleHash               string                                `json:"bundleHash"`
	SignerHandle             string                                `json:"signerHandle,omitempty"`
	FingerTxID               string                                `json:"fingerTxId,omitempty"`
	FingerProof              *core.BfingerHandleProof              `json:"fingerProof,omitempty"`
	SignerIdentityPub        string                                `json:"signerIdentityPub,omitempty"`
	SignerIdentitySig        string                                `json:"signerIdentitySig,omitempty"`
	ReceiptToken             string                                `json:"receiptToken"`
	Receipt                  reasoning.Receipt                     `json:"receipt"`
	ReceiptProof             *contracts.ProofBundle                `json:"receiptProof,omitempty"`
	Citations                map[string]AuditFragmentEvidence      `json:"citations,omitempty"`
	PremiseAncestors         map[string]AuditFragmentEvidence      `json:"premiseAncestors,omitempty"`
	Rules                    map[string]AuditFragmentEvidence      `json:"rules,omitempty"`
	PolicyFragment           *AuditFragmentEvidence                `json:"policyFragment,omitempty"`
	PolicyDAGRoot            string                                `json:"policyDagRoot,omitempty"`
	PolicyPrincipal          policy.Principal                      `json:"policyPrincipal"`
	PolicyDAGProofs          map[string]*policy.PolicyDAGProof     `json:"policyDagProofs,omitempty"`
	AuthzReceipt             *policy.DecisionReceipt               `json:"authzReceipt,omitempty"`
	GenesisIssuerPub         string                                `json:"genesisIssuerPub,omitempty"`
	RotationChain            []contracts.RotationCert              `json:"rotationChain,omitempty"`
	RotationProofs           []*contracts.ProofBundle              `json:"rotationProofs,omitempty"`
	RevocationProofs         []AuditRevocationProof                `json:"revocationProofs,omitempty"`
	ShardTransitions         map[string][]core.TransitionRecord    `json:"shardTransitions,omitempty"`
	ExecutionTraces          map[string][]core.CanonicalTransition `json:"executionTraces,omitempty"`
	TraceEvidence            map[string]AuditFragmentEvidence      `json:"traceEvidence,omitempty"`
	NegationSnapshots        map[string][]AuditNegationBatch       `json:"negationSnapshots,omitempty"`
	ABoxRoot                 string                                `json:"aboxRoot,omitempty"`
	ABoxTierInclusions       []core.ABoxTierInclusionProof         `json:"aboxTierInclusions,omitempty"`
	ABoxNonMembershipProofs  []core.ABoxNonMembershipProof         `json:"aboxNonMembershipProofs,omitempty"`
	ABoxNoNewerEpochProofs   []core.ABoxNoNewerEpochProof          `json:"aboxNoNewerEpochProofs,omitempty"`
	ABoxPrefixSliceProofs    []core.ABoxPrefixSliceProof           `json:"aboxPrefixSliceProofs,omitempty"`
	PredicatePartitionProofs []core.PredicatePartitionProof        `json:"predicatePartitionProofs,omitempty"`
	RulesRoot                string                                `json:"rulesRoot,omitempty"`
	TierRulesProofs          []reasoning.TierRulesProof            `json:"tierRulesProofs,omitempty"`
	Adjudication             *core.AdjudicationTransition          `json:"adjudication,omitempty"`
	AdjudicationChain        []core.AdjudicationTransition         `json:"adjudicationChain,omitempty"`
	ContextAttrs             map[string]string                     `json:"contextAttrs,omitempty"`
	AdjudicationAnchorMeta   *core.BatchAnchorMeta                 `json:"adjudicationAnchorMeta,omitempty"`
	AdjudicationAnchorBEEF   []byte                                `json:"adjudicationAnchorBeef,omitempty"`
	ConsensusTimeMS          int64                                 `json:"consensusTimeMs,omitempty"`
	ConsensusHeight          int64                                 `json:"consensusHeight,omitempty"`
	ConsensusHeaderHex       string                                `json:"consensusHeaderHex,omitempty"`
	DerivedTier              int                                   `json:"derivedTier,omitempty"`
	PartiallyRedacted        bool                                  `json:"partiallyRedacted,omitempty"`
	SealedDerivations        *lattice.SealedEnvelope               `json:"sealedDerivations,omitempty"`
	SealedTierRules          map[int]*lattice.SealedEnvelope       `json:"sealedTierRules,omitempty"`
	CausalityTrail           []string                              `json:"causalityTrail,omitempty"`
	ProvenAssertions         []core.CanonicalAssertion             `json:"provenAssertions,omitempty"`
	CompiledOutput           *render.CompiledOutput                `json:"compiledOutput,omitempty"`
	AttestationOnly          bool                                  `json:"attestationOnly,omitempty"`
	HonestyNote              string                                `json:"honestyNote,omitempty"`
	TruthNote                string                                `json:"truthNote"`
}

// AuditVerifyOptions configures standalone offline VerifyAuditBundle (§16).
type AuditVerifyOptions struct {
	Tracker              chaintracker.ChainTracker
	MinDepth             int
	OfflineStructural    bool
	AllowUnanchored      bool                                                     // opt-in acceptance of signed unanchored draft citations (Verdict="amber")
	RequireMined         bool                                                     // reject 0-conf broadcast citations even when SPV input ancestry verifies
	ExpectedNetwork      string                                                   // optional active BSV network ("main" | "testnet") enforced fail-closed
	TrustedPolicyDAGRoot string                                                   // optional pinned PolicyDAG root required by the external verifier
	ExpectedGenesisPub   string                                                   // optional pinned genesis issuer pubkey hex (verified via RotationChain -> Receipt.IssuerPub)
	DisclosureKeyRing    *lattice.KeyRing                                         // optional higher-tier GGM KeyRing to decrypt redacted SealedEnvelopes for trustless replay
	DisclosureManifests  map[string]*lattice.Manifest                             // optional GGM domain-DAG manifests accompanying DisclosureKeyRing
	ResolveHandlePub     func(ctx context.Context, handle string) (string, error) // optional bfinger/BRC-169 handle -> pubkey resolver; mismatches fail closed
}

// AuditBundleVerification summarizes the standalone offline verification verdict for an AuditBundle.
type AuditBundleVerification struct {
	OK                       bool   `json:"ok"`
	Verdict                  string `json:"verdict"`            // green | amber | red
	Finality                 string `json:"finality,omitempty"` // local_signed | mempool_accepted | block_settled
	Network                  string `json:"network,omitempty"`
	Reason                   string `json:"reason"`
	BundleHash               string `json:"bundleHash"`
	ReceiptHash              string `json:"receiptHash"`
	SignerHandle             string `json:"signerHandle,omitempty"`
	SignerIdentityPub        string `json:"signerIdentityPub,omitempty"`
	HandleVerified           bool   `json:"handleVerified,omitempty"`
	CitationsVerified        int    `json:"citationsVerified"`
	CitationsMined           int    `json:"citationsMined,omitempty"`
	CitationsBroadcast       int    `json:"citationsBroadcast,omitempty"`
	CitationsDraft           int    `json:"citationsDraft,omitempty"`
	RulesVerified            int    `json:"rulesVerified"`
	DerivationsVerified      int    `json:"derivationsVerified"`
	ABoxProofsVerified       int    `json:"aboxProofsVerified,omitempty"`
	TierRulesProofsVerified  int    `json:"tierRulesProofsVerified,omitempty"`
	PolicyDAGVerified        int    `json:"policyDagVerified"`
	RevocationsVerified      int    `json:"revocationsVerified"`
	PremiseAncestorsVerified int    `json:"premiseAncestorsVerified,omitempty"`
	ClaimProofsVerified      int    `json:"claimProofsVerified,omitempty"`
	AssertionProofsVerified  int    `json:"assertionProofsVerified,omitempty"`
	TransitionsVerified      int    `json:"transitionsVerified,omitempty"`
	ExecutionTracesVerified  int    `json:"executionTracesVerified,omitempty"`
	SponsoredProofsVerified  int    `json:"sponsoredProofsVerified,omitempty"`
	RotationVerified         bool   `json:"rotationVerified,omitempty"`
	AdjudicationVerdict      string `json:"adjudicationVerdict,omitempty"`
	AdjudicationVerified     bool   `json:"adjudicationVerified,omitempty"`
	AuthzReceiptVerified     bool   `json:"authzReceiptVerified,omitempty"`
	DerivedTier              int    `json:"derivedTier,omitempty"`
	PartiallyRedacted        bool   `json:"partiallyRedacted,omitempty"`
	CompiledOutputVerified   bool   `json:"compiledOutputVerified,omitempty"`
	AttestationOnly          bool   `json:"attestationOnly,omitempty"`
	HonestyNote              string `json:"honestyNote,omitempty"`
	TruthNote                string `json:"truthNote"`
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
	for shard, trs := range bundle.ShardTransitions {
		if _, err := core.VerifyTransitionChain(core.Zero32Bytes(), trs); err != nil {
			return fmt.Errorf("shard %q automaton transition chain invalid: %w", shard, err)
		}
		hset := make(map[string]bool, len(trs))
		for _, tr := range trs {
			hset[strings.ToLower(core.ToHex(tr.Hash))] = true
		}
		hashSets[shard] = hset
		out.TransitionsVerified += len(trs)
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

func pad32Zero(b []byte) []byte {
	if len(b) == 32 {
		return b
	}
	return make([]byte, 32)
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
	return core.ToHex(core.SHA256(core.Concat(
		core.TagLeaf,
		pad32Zero(hdpBytes),
		ehBytes,
		pad32Zero(mpeBytes),
		pad32Zero(contentB),
		pad32Zero(commitB),
		pad32Zero(transB),
	))), nil
}

func recomputeAuditTraceLeaf(ev AuditFragmentEvidence, hdpBytes, ehBytes []byte) (string, error) {
	transB, tErr := hex.DecodeString(strings.TrimSpace(ev.TransitionHash))
	if tErr != nil || len(transB) != 32 {
		return "", fmt.Errorf("trace %s#%d missing 32-byte TransitionHash", ev.Shard, ev.Seq)
	}
	if !ev.RedactedPlaintext {
		ct, dErr := core.DecodeCanonicalTransitionCBOR(ev.Data)
		if dErr != nil {
			return "", fmt.Errorf("trace %s#%d invalid CanonicalTransition CBOR: %w", ev.Shard, ev.Seq, dErr)
		}
		if vErr := core.VerifyCanonicalTransition(ct); vErr != nil {
			return "", fmt.Errorf("trace %s#%d %w", ev.Shard, ev.Seq, vErr)
		}
		_, gotTH, hErr := core.ComputeCanonicalTransitionHash(ct)
		if hErr != nil || !core.EqualBytes(gotTH, transB) {
			return "", fmt.Errorf("trace %s#%d TransitionHash mismatch", ev.Shard, ev.Seq)
		}
	}
	return core.ToHex(core.ComputeTraceLeafEnvelope(hdpBytes, ehBytes, transB)), nil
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

func extractConsensusTimeFromProof(pb *contracts.ProofBundle) (blockHeight, headerUnix int64) {
	if pb == nil {
		return 0, 0
	}
	bh := extractBlockHeightFromBEEF(pb.AnchorBEEF)
	if strings.TrimSpace(pb.Anchor.BlockHeaderHex) == "" {
		return bh, pb.Anchor.HeaderTimeUnix
	}
	_, tx, _, err := guard.ParseBEEF(pb.AnchorBEEF, guard.DefaultBound)
	if err != nil || tx == nil || tx.MerklePath == nil {
		return bh, pb.Anchor.HeaderTimeUnix
	}
	bumpRoot, rErr := tx.MerklePath.ComputeRoot(tx.TxID())
	if rErr != nil {
		return bh, pb.Anchor.HeaderTimeUnix
	}
	if ts, hErr := contracts.VerifyBlockHeaderForMerkleRoot(pb.Anchor.BlockHeaderHex, bumpRoot); hErr == nil {
		return bh, ts
	}
	return bh, pb.Anchor.HeaderTimeUnix
}

func verifyAuditEvidenceAuthorship(ev AuditFragmentEvidence) error {
	if ev.Authorship == nil {
		return errors.New("missing batch/spend anchor authorship signature (§4)")
	}
	if err := contracts.VerifyAnchorAuthorship(*ev.Authorship); err != nil {
		return fmt.Errorf("anchor authorship verification failed: %w", err)
	}
	if ev.Proof == nil {
		return nil
	}
	if !strings.EqualFold(ev.Authorship.Shard, ev.Proof.Shard) {
		return errors.New("anchor authorship shard mismatches SPV ProofBundle shard")
	}
	if ev.Authorship.Method == "genesis" || ev.Authorship.Method == "batch" {
		if ev.Authorship.N != ev.Proof.N || !strings.EqualFold(ev.Authorship.RHex, ev.Proof.Anchor.R) {
			return errors.New("batch authorship (N, R) mismatches SPV ProofBundle anchor")
		}
		return nil
	}
	if len(ev.Proof.ChainTail) > 0 {
		tail := ev.Proof.ChainTail[len(ev.Proof.ChainTail)-1]
		if ev.Authorship.N != tail.N || !strings.EqualFold(ev.Authorship.RHex, tail.R) {
			return errors.New("spend authorship (N, R) mismatches SPV ProofBundle tail")
		}
	}
	return nil
}

func verifyAuditFragmentEvidence(ctx context.Context, ev AuditFragmentEvidence, opts AuditVerifyOptions) (string, string, error) {
	return verifyAuditFragmentEvidenceWithPolicy(ctx, ev, opts, false)
}

func verifyAuditEvidenceClaimProofs(ev AuditFragmentEvidence) error { //nolint:gocognit // moved verbatim from internal/memory (crypto verifier; complexity predates the move - refactor separately under crypto-audit)
	if ev.ClaimProof == nil {
		if len(ev.DisclosedOpenings) > 0 || len(ev.DisclosedAssertions) > 0 {
			return errors.New("disclosed claim/assertion openings present without selective MPE ClaimProof")
		}
		return nil
	}
	if err := core.VerifySelectiveDisclosure(ev.MPERoot, ev.ClaimProof); err != nil {
		return fmt.Errorf("selective MPE claim proof failed: %w", err)
	}
	fieldByKey := make(map[string]core.DisclosedField, len(ev.ClaimProof.Fields))
	for _, f := range ev.ClaimProof.Fields {
		fieldByKey[f.Key] = f
	}
	claimTextByIdx := make(map[int]string, len(ev.DisclosedOpenings))
	for _, op := range ev.DisclosedOpenings {
		key := core.MPEClaimKey(op.Claim.Index)
		df, ok := fieldByKey[key]
		if !ok {
			return fmt.Errorf("missing MPE disclosed field %s for opening", key)
		}
		if err := core.VerifyDisclosedClaimField(df, op.Claim, op.BlindingTokenHex); err != nil {
			return err
		}
		if !ev.RedactedPlaintext && len(ev.Data) > 0 && op.Claim.EndOffset > op.Claim.StartOffset {
			if op.Claim.StartOffset < 0 || op.Claim.EndOffset > len(ev.Data) ||
				string(ev.Data[op.Claim.StartOffset:op.Claim.EndOffset]) != op.Claim.Text {
				return fmt.Errorf("disclosed claim %d span mismatches fragment plaintext", op.Claim.Index)
			}
		}
		claimTextByIdx[op.Claim.Index] = op.Claim.Text
	}
	assertOpenedKeys := make(map[string]bool, len(ev.DisclosedAssertions))
	for _, aop := range ev.DisclosedAssertions {
		key := core.MPEAssertionKey(aop.Assertion.Index)
		df, ok := fieldByKey[key]
		if !ok {
			return fmt.Errorf("missing MPE disclosed field %s for assertion opening", key)
		}
		if err := core.VerifyDisclosedAssertionField(df, aop.Assertion, aop.BlindingTokenHex); err != nil {
			return err
		}
		if !ev.RedactedPlaintext {
			if err := verifyAssertionMatchesDisclosedClaimText(aop.Assertion, claimTextByIdx); err != nil {
				return err
			}
		}
		assertOpenedKeys[key] = true
	}
	for _, f := range ev.ClaimProof.Fields {
		if strings.HasPrefix(f.Key, "assert/") && !assertOpenedKeys[f.Key] {
			return fmt.Errorf("MPE disclosed assertion field %s missing opening in DisclosedAssertions", f.Key)
		}
	}
	return nil
}

func verifyAssertionMatchesDisclosedClaimText(a core.CanonicalAssertion, _ map[int]string) error {
	if strings.TrimSpace(a.AssertionHash) == "" {
		return nil
	}
	if !strings.EqualFold(a.AssertionHash, core.ComputeAssertionHash(a)) {
		return fmt.Errorf("disclosed assertion %d hash mismatch", a.Index)
	}
	return nil
}

func verifySingleNodePremiseEdge(nodeKey string, ev AuditFragmentEvidence, e core.RefinementEdge, allNodes map[string]AuditFragmentEvidence, requireAncestors bool) error {
	if e.Kind == core.RefinementSupersedes || e.Kind == core.RefinementContradicts || e.TargetSeq <= 0 {
		return nil
	}
	tShard := strings.TrimSpace(e.TargetShard)
	if tShard == "" {
		tShard = ev.Shard
	}
	if IsSystemShard(tShard) {
		return nil
	}
	tKey := fmt.Sprintf("%s#%d", tShard, e.TargetSeq)
	tgt, present := allNodes[tKey]
	if !present {
		if requireAncestors || e.Kind == core.RefinementDerivedFrom {
			return fmt.Errorf("node %s missing committed AORG premise ancestor %s in AuditBundle", nodeKey, tKey)
		}
		return nil
	}
	if e.TargetHDP != "" && !strings.EqualFold(e.TargetHDP, tgt.HDP) {
		return fmt.Errorf("node %s edge to %s TargetHDP mismatch", nodeKey, tKey)
	}
	if e.TargetLeaf != "" && !strings.EqualFold(e.TargetLeaf, tgt.Leaf) {
		return fmt.Errorf("node %s edge to %s TargetLeaf mismatch", nodeKey, tKey)
	}
	if e.TargetClaim != nil && e.TargetClaimHash != "" && !tgt.RedactedPlaintext && len(tgt.Data) > 0 {
		tgtClaims := core.SegmentAtomicClaims(string(tgt.Data))
		cIdx := *e.TargetClaim
		if cIdx < 0 || cIdx >= len(tgtClaims) || !strings.EqualFold(tgtClaims[cIdx].ClaimHash, e.TargetClaimHash) {
			return fmt.Errorf("node %s edge to %s#%d TargetClaimHash mismatch", nodeKey, tKey, cIdx)
		}
	}
	if ev.Proof != nil && tgt.Proof != nil {
		conclH, conclT := extractConsensusTimeFromProof(ev.Proof)
		premH, premT := extractConsensusTimeFromProof(tgt.Proof)
		if err := reasoning.ValidateCausalTimeOrder(premH, premT, conclH, conclT); err != nil {
			return fmt.Errorf("node %s -> %s: %w", nodeKey, tKey, err)
		}
	}
	return nil
}

func resolveOfflineCitedFactInfo(ev AuditFragmentEvidence, ref reasoning.FragmentRef, baseInfo verifiedFactInfo) (verifiedFactInfo, bool) {
	if !ref.Claim.HasIndex() {
		return baseInfo, true
	}
	claimTxt, okC := extractOfflineAuditClaimText(ev, ref)
	if !okC {
		return verifiedFactInfo{}, false
	}
	if ev.Proof != nil {
		if bh, hdrUnix := extractConsensusTimeFromProof(ev.Proof); bh > 0 {
			claimTxt = reasoning.AppendConsensusTimeAtoms(ref, bh, reasoning.ConsensusTimeForAnchor(bh, hdrUnix), claimTxt)
		}
	}
	return verifiedFactInfo{text: claimTxt, hdp: ev.HDP}, true
}

func verifyAuditPremiseAncestryOffline(ctx context.Context, bundle *AuditBundle, opts AuditVerifyOptions, out *AuditBundleVerification) error {
	allNodes := make(map[string]AuditFragmentEvidence, len(bundle.Citations)+len(bundle.PremiseAncestors))
	maps.Copy(allNodes, bundle.Citations)
	for k, ancEv := range bundle.PremiseAncestors {
		if _, _, err := verifyAuditFragmentEvidenceWithPolicy(ctx, ancEv, opts, true); err != nil {
			return fmt.Errorf("premise ancestor %s: %w", k, err)
		}
		allNodes[k] = ancEv
		out.PremiseAncestorsVerified++
	}
	requireAncestors := len(bundle.PremiseAncestors) > 0
	for k, ev := range allNodes {
		if len(ev.Provenance) == 0 {
			continue
		}
		prov, err := core.ParseProvenance(ev.Provenance)
		if err != nil {
			return fmt.Errorf("node %s invalid provenance: %w", k, err)
		}
		for _, e := range prov.Refines {
			if err := verifySingleNodePremiseEdge(k, ev, e, allNodes, requireAncestors); err != nil {
				return err
			}
		}
	}
	return nil
}

// VerifyAuditBundle verifies an §16 AuditBundle completely offline without any SQLite store:
// checks canonical BundleHash, receipt signature + delegations, TruthNote, optional RotationCertChain,
// 256-bit SMT non-revocation proofs, SPV ProofBundles for every citation/rule/policy, Merkle-committed
// PolicyDAGProofs against TrustedPolicyDAGRoot, and full Mangle + quote claim re-grounding.
func VerifyAuditBundle(ctx context.Context, bundle *AuditBundle, opts AuditVerifyOptions) (*AuditBundleVerification, error) {
	out := &AuditBundleVerification{Verdict: "red", TruthNote: reasoning.TruthNote}
	if bundle == nil {
		out.Reason = "nil AuditBundle"
		return out, nil
	}
	fail := func(reason string) (*AuditBundleVerification, error) {
		out.OK = false
		out.Verdict = "red"
		out.Reason = reason
		return out, nil
	}
	wantBH, err := computeAuditBundleHash(*bundle)
	if err != nil || !strings.EqualFold(wantBH, bundle.BundleHash) {
		return fail("AuditBundle hash mismatch (tampered)")
	}
	out.BundleHash = wantBH
	if bundle.TruthNote != reasoning.TruthNote || bundle.Receipt.TruthNote != reasoning.TruthNote {
		return fail("Honesty Rule violated: missing or altered TruthNote")
	}
	rcpHash, err := reasoning.ReceiptHash(bundle.Receipt)
	if err != nil {
		return fail("invalid receipt hash computation")
	}
	out.ReceiptHash = rcpHash
	if bundle.ReceiptToken != "" {
		parsedHash, pErr := reasoning.ParseReceiptToken(bundle.ReceiptToken)
		if pErr != nil || parsedHash != rcpHash {
			return fail("receiptToken mismatches ReceiptHash")
		}
	}
	if err := reasoning.VerifyDelegations(bundle.Receipt); err != nil {
		return fail(err.Error())
	}
	if err := reasoning.VerifyReceiptSignature(bundle.Receipt); err != nil {
		return fail(err.Error())
	}
	if okHandle, reason := verifyAuditSignerHandle(ctx, bundle, rcpHash, opts, out); !okHandle {
		return fail(reason)
	}
	bundleNet := strings.TrimSpace(bundle.Receipt.Network)
	if bundleNet == "" {
		bundleNet = strings.TrimSpace(bundle.Network)
	}
	out.Network = bundleNet
	if opts.ExpectedNetwork != "" && bundleNet != "" {
		wantNet := core.NormalizeNetwork(opts.ExpectedNetwork)
		gotNet := core.NormalizeNetwork(bundleNet)
		if wantNet != "" && gotNet != "" && wantNet != gotNet {
			return fail(fmt.Sprintf("%s: receipt network %q does not match verifier network %q", core.ErrCrossNetworkArtifact.Error(), gotNet, wantNet))
		}
	}
	if okRot, reason := verifyAuditRotationAndRevocation(ctx, bundle, opts, out); !okRot {
		return fail(reason)
	}
	if bundle.ReceiptProof != nil {
		if _, err := verifyAuditSPVBundle(ctx, bundle.ReceiptProof, opts); err != nil {
			return fail("receipt anchor " + err.Error())
		}
	}
	if okPol, reason := verifyAuditPolicyProofs(ctx, bundle, opts, out); !okPol {
		return fail(reason)
	}
	return verifyAuditCitationsRulesAndClaims(ctx, bundle, opts, out)
}

var tagAuditIdentityBindV1 = []byte("nektar:audit-identity-bind:v1\x00")

func auditIdentityBindPayload(issuerPub, receiptHash, signerHandle string) []byte {
	return []byte(strings.ToLower(strings.TrimSpace(issuerPub)) + "|" +
		strings.ToLower(strings.TrimSpace(receiptHash)) + "|" +
		strings.ToLower(strings.TrimSpace(signerHandle)))
}

func verifyAuditSignerHandle(ctx context.Context, bundle *AuditBundle, rcpHash string, opts AuditVerifyOptions, out *AuditBundleVerification) (bool, string) {
	idPub := strings.ToLower(strings.TrimSpace(bundle.SignerIdentityPub))
	idSig := strings.TrimSpace(bundle.SignerIdentitySig)
	handle := strings.ToLower(strings.TrimSpace(bundle.SignerHandle))
	if idPub != "" || idSig != "" {
		if idPub == "" || idSig == "" {
			return false, "incomplete signerIdentityPub/signerIdentitySig binding"
		}
		payload := auditIdentityBindPayload(bundle.Receipt.IssuerPub, rcpHash, handle)
		if err := artifactsig.VerifyRaw(idPub, idSig, tagAuditIdentityBindV1, payload); err != nil {
			return false, fmt.Sprintf("signerIdentitySig invalid for %s: %v", idPub, err)
		}
		out.SignerIdentityPub = idPub
	}
	if handle == "" && bundle.FingerProof != nil {
		handle = strings.TrimSpace(bundle.FingerProof.Handle)
	}
	if handle == "" {
		return true, ""
	}
	out.SignerHandle = handle
	wantPub := idPub
	if wantPub == "" {
		wantPub = strings.ToLower(strings.TrimSpace(bundle.Receipt.IssuerPub))
	}
	if bundle.FingerProof != nil {
		if !strings.EqualFold(strings.TrimSpace(bundle.FingerProof.Handle), handle) {
			return false, fmt.Sprintf("signerHandle %q mismatches embedded fingerProof handle %q", handle, bundle.FingerProof.Handle)
		}
		if err := VerifyBfingerHandleProof(ctx, bundle.FingerProof, wantPub, opts.Tracker, !opts.OfflineStructural && opts.RequireMined); err != nil {
			return false, fmt.Sprintf("embedded bfinger handle proof invalid: %v", err)
		}
		out.HandleVerified = true
	}
	if opts.ResolveHandlePub == nil {
		return true, ""
	}
	resolvedPub, err := opts.ResolveHandlePub(ctx, handle)
	if err != nil {
		return false, fmt.Sprintf("signerHandle %q verification failed: %v", handle, err)
	}
	resolvedPub = strings.ToLower(strings.TrimSpace(resolvedPub))
	if resolvedPub == "" {
		return true, ""
	}
	if !strings.EqualFold(resolvedPub, wantPub) {
		return false, fmt.Sprintf("signerHandle %q resolves to identity key %s, not signer identity %s", handle, resolvedPub, wantPub)
	}
	out.HandleVerified = true
	return true, ""
}

func bundleHasAnchoredEvidence(bundle *AuditBundle) bool {
	if bundle == nil {
		return false
	}
	if bundle.ReceiptProof != nil || len(bundle.RotationProofs) > 0 || len(bundle.AdjudicationAnchorBEEF) > 0 {
		return true
	}
	if bundle.PolicyFragment != nil && !bundle.PolicyFragment.UnanchoredDraft {
		return true
	}
	for _, ev := range bundle.Citations {
		if !ev.UnanchoredDraft {
			return true
		}
	}
	for _, ev := range bundle.PremiseAncestors {
		if !ev.UnanchoredDraft {
			return true
		}
	}
	for _, ev := range bundle.Rules {
		if !ev.UnanchoredDraft {
			return true
		}
	}
	return false
}

func verifyAuditRevocationAnchorBinding(ctx context.Context, rp AuditRevocationProof, opts AuditVerifyOptions) (bool, string) {
	if rp.AnchorBatchMeta == nil || rp.AnchorBatchR == "" || rp.AnchorStateQ == "" || len(rp.AnchorBEEF) == 0 {
		return false, "missing SPV-anchored BatchAnchorZKMeta / AnchorBEEF for RevocationSMTRoot (§19)"
	}
	if !strings.EqualFold(rp.AnchorBatchMeta.RevocationSMTRoot, rp.SMTRootHex) {
		return false, "SMT root mismatches anchored BatchAnchorZKMeta.RevocationSMTRoot"
	}
	gotMeta, okM := core.RecomputeBatchMetaHashMust(rp.AnchorBatchMeta)
	prevQ, _ := hex.DecodeString(rp.AnchorBatchMeta.PrevStateQ)
	rootR, _ := hex.DecodeString(rp.AnchorBatchR)
	mmrR, _ := hex.DecodeString(rp.AnchorBatchMeta.MmrRoot)
	wantQ, _ := hex.DecodeString(rp.AnchorStateQ)
	if !okM || len(rootR) != 32 || len(wantQ) != 32 || !core.EqualBytes(core.ChainStateQ(prevQ, rootR, gotMeta, mmrR), wantQ) {
		return false, "anchored RevocationSMTRoot failed NektarAnchor.StateHash binding check"
	}
	if len(rp.AnchorBatchMeta.SponsoredEnvelope) > 0 {
		return verifySponsoredRevocationAnchorBinding(ctx, rp, opts)
	}
	minDepth := opts.MinDepth
	if minDepth <= 0 {
		minDepth = 1
	}
	st, vr := contracts.VerifyAnchorTxBEEF(ctx, rp.AnchorBEEF, opts.Tracker, !opts.OfflineStructural, minDepth)
	validBroadcast := !opts.RequireMined && vr.Reason == "Unsettled" && vr.AncestryVerified
	if st == nil || (!vr.OK && !validBroadcast) {
		return false, fmt.Sprintf("revocation anchor SPV verification failed: %s", vr.Reason)
	}
	if !strings.EqualFold(core.ToHex(st.R), rp.AnchorBatchR) || !strings.EqualFold(core.ToHex(st.StateHash), rp.AnchorStateQ) {
		return false, "revocation proof (AnchorBatchR, AnchorStateQ) mismatches on-chain NektarAnchor state"
	}
	return true, ""
}

func verifyAuditRotationChain(ctx context.Context, bundle *AuditBundle, opts AuditVerifyOptions, out *AuditBundleVerification) (bool, string) {
	genPub := strings.TrimSpace(opts.ExpectedGenesisPub)
	if genPub == "" {
		genPub = strings.TrimSpace(bundle.GenesisIssuerPub)
	}
	if genPub == "" {
		return true, ""
	}
	if len(bundle.RotationChain) == 0 {
		if !strings.EqualFold(genPub, bundle.Receipt.IssuerPub) {
			return false, "receipt issuerPub mismatches expected genesis pubkey (missing RotationChain)"
		}
		return true, ""
	}
	tipPub, rErr := contracts.VerifyRotationCertChainAt(genPub, bundle.RotationChain, bundle.Receipt.Timestamp)
	if rErr != nil {
		return false, fmt.Sprintf("rotation certificate chain invalid: %v", rErr)
	}
	if !strings.EqualFold(tipPub, bundle.Receipt.IssuerPub) {
		return false, "rotation certificate chain tip mismatches receipt issuerPub"
	}
	for i, rpb := range bundle.RotationProofs {
		if _, err := verifyAuditSPVBundle(ctx, rpb, opts); err != nil {
			return false, fmt.Sprintf("rotation proof %d %v", i, err)
		}
	}
	out.RotationVerified = true
	return true, ""
}

func verifyAuditRotationAndRevocation(ctx context.Context, bundle *AuditBundle, opts AuditVerifyOptions, out *AuditBundleVerification) (bool, string) {
	if okChain, reason := verifyAuditRotationChain(ctx, bundle, opts, out); !okChain {
		return false, reason
	}
	if len(bundle.RevocationProofs) == 0 {
		return false, "missing §19 Sparse Merkle non-revocation proof for receipt issuer"
	}
	requireAnchoredSMT := !opts.AllowUnanchored || bundleHasAnchoredEvidence(bundle)
	issuerCovered := false
	for _, rp := range bundle.RevocationProofs {
		if strings.EqualFold(rp.KeyID, bundle.Receipt.IssuerPub) {
			issuerCovered = true
		}
		if rp.SMTProof == nil || rp.SMTProof.Included {
			return false, fmt.Sprintf("key %s is revoked or missing SMT non-inclusion proof", rp.KeyID)
		}
		wantKey := RevocationKeyDigest(rp.KeyID)
		if !strings.EqualFold(rp.SMTProof.KeyHex, hex.EncodeToString(wantKey[:])) {
			return false, fmt.Sprintf("SMT proof keyHex mismatch for %s", rp.KeyID)
		}
		if err := core.VerifySMTProof(rp.SMTProof, rp.SMTRootHex); err != nil {
			return false, fmt.Sprintf("SMT non-inclusion proof failed for %s: %v", rp.KeyID, err)
		}
		if requireAnchoredSMT || rp.AnchorBatchMeta != nil || len(rp.AnchorBEEF) > 0 {
			if okB, reasonB := verifyAuditRevocationAnchorBinding(ctx, rp, opts); !okB {
				return false, reasonB
			}
		}
		out.RevocationsVerified++
	}
	if !issuerCovered {
		return false, "receipt issuerPub missing from RevocationProofs"
	}
	return true, ""
}

func verifyAuditPolicyProofs(ctx context.Context, bundle *AuditBundle, opts AuditVerifyOptions, out *AuditBundleVerification) (bool, string) {
	//nolint:nestif // moved verbatim from internal/memory (crypto verifier)
	if bundle.PolicyFragment != nil {
		if _, _, err := verifyAuditFragmentEvidence(ctx, *bundle.PolicyFragment, opts); err != nil {
			return false, "policy fragment: " + err.Error()
		}
		if bundle.Receipt.PolicyCommitHash != "" {
			var pObj struct {
				Hash string `json:"hash"`
			}
			if json.Unmarshal(bundle.PolicyFragment.Data, &pObj) != nil {
				return false, "policy fragment: invalid JSON payload"
			}
			joint := ComputeJointPolicyHash(pObj.Hash, bundle.PolicyDAGRoot)
			if !strings.EqualFold(pObj.Hash, bundle.Receipt.PolicyCommitHash) && !strings.EqualFold(joint, bundle.Receipt.PolicyCommitHash) {
				return false, "policy fragment hash mismatches receipt policyCommitHash"
			}
		}
	}
	wantDAGRoot := strings.TrimSpace(opts.TrustedPolicyDAGRoot)
	if wantDAGRoot != "" && !strings.EqualFold(wantDAGRoot, bundle.PolicyDAGRoot) {
		return false, fmt.Sprintf("AuditBundle policyDagRoot %s != verifier trusted root %s", bundle.PolicyDAGRoot, wantDAGRoot)
	}
	if wantDAGRoot == "" {
		wantDAGRoot = bundle.PolicyDAGRoot
	}
	if wantDAGRoot == "" {
		return true, ""
	}
	for _, ref := range bundle.Receipt.FragmentRefs {
		key := refKeyStr(ref)
		ev, okE := bundle.Citations[key]
		if !okE {
			return false, fmt.Sprintf("missing citation evidence for %s", key)
		}
		dp, okP := bundle.PolicyDAGProofs[key]
		if !okP || dp == nil {
			return false, fmt.Sprintf("missing PolicyDAGProof for citation %s", key)
		}
		res := policy.Resource{
			Type:      "Fragment",
			ID:        key,
			Level:     int64(ev.Level),
			Shard:     ev.Shard,
			Class:     ev.Class,
			Distilled: ev.Distilled,
		}
		if err := policy.VerifyPolicyDAGProof(dp, wantDAGRoot, bundle.PolicyPrincipal, "read", res); err != nil {
			return false, fmt.Sprintf("PolicyDAGProof failed for %s: %v", key, err)
		}
		out.PolicyDAGVerified++
	}
	return true, ""
}

//nolint:gocognit,funlen // moved verbatim from internal/memory (crypto verifier; complexity predates the move - refactor separately under crypto-audit)
func verifyAuditCitationsRulesAndClaims(
	ctx context.Context,
	bundle *AuditBundle,
	opts AuditVerifyOptions,
	out *AuditBundleVerification,
) (*AuditBundleVerification, error) {
	fail := func(reason string) (*AuditBundleVerification, error) {
		out.OK = false
		out.Verdict = "red"
		out.Reason = reason
		return out, nil
	}
	factsByRef := make(map[reasoning.FragmentRef]verifiedFactInfo, len(bundle.Citations))
	verifiedEvByKey := make(map[string]verifiedFactInfo, len(bundle.Citations))
	hasUndisclosedRedactedCitation := false
	for _, ref := range bundle.Receipt.FragmentRefs {
		key := refKeyStr(ref)
		ev, ok := bundle.Citations[key]
		if !ok {
			return fail(fmt.Sprintf("missing citation %s#%d in AuditBundle", ref.Shard, ref.Seq))
		}
		baseInfo, already := verifiedEvByKey[key]
		if !already {
			txt, anchorState, err := verifyAuditFragmentEvidence(ctx, ev, opts)
			if err != nil {
				return fail(err.Error())
			}
			if ev.RedactedPlaintext && strings.TrimSpace(txt) == "" {
				hasUndisclosedRedactedCitation = true
			}
			switch anchorState {
			case "mined":
				out.CitationsMined++
			case "broadcast":
				out.CitationsBroadcast++
			case "draft":
				out.CitationsDraft++
			}
			if ev.ClaimProof != nil {
				out.ClaimProofsVerified += len(ev.DisclosedOpenings)
				out.AssertionProofsVerified += len(ev.DisclosedAssertions)
			}
			baseInfo = verifiedFactInfo{text: txt, hdp: ev.HDP}
			verifiedEvByKey[key] = baseInfo
			factsByRef[ref.BaseRef()] = baseInfo
			out.CitationsVerified++
		}
		resolvedInfo, okInfo := resolveOfflineCitedFactInfo(ev, ref, baseInfo)
		if !okInfo {
			return fail(fmt.Sprintf("citation %s claim index out of bounds or hash mismatch", ref.String()))
		}
		factsByRef[ref] = resolvedInfo
		if ref.ClaimHash != "" {
			factsByRef[reasoning.FragmentRef{Shard: ref.Shard, Seq: ref.Seq, Claim: ref.Claim}] = resolvedInfo
		}
	}
	if err := verifyAuditPremiseAncestryOffline(ctx, bundle, opts, out); err != nil {
		return fail(err.Error())
	}
	if err := verifyAuditShardTransitionsOffline(bundle, out); err != nil {
		return fail(err.Error())
	}
	if err := verifyAuditExecutionTracesOffline(ctx, bundle, opts, out); err != nil {
		return fail(err.Error())
	}
	for _, ev := range bundle.Citations {
		if ev.SponsoredProof != nil && !ev.UnanchoredDraft {
			out.SponsoredProofsVerified++
		}
	}

	ruleHashesByRef := make(map[reasoning.FragmentRef]map[string]bool, len(bundle.Rules))
	var committedRules []reasoning.CommittedRule
	for _, ev := range bundle.Rules {
		if _, _, err := verifyAuditFragmentEvidence(ctx, ev, opts); err != nil {
			return fail(err.Error())
		}
		rr := reasoning.FragmentRef{Shard: ev.Shard, Seq: ev.Seq}
		hset, reason := ExtractRuleHashesFromData(rr, ev.Data)
		if reason != "" {
			return fail(reason)
		}
		ruleHashesByRef[rr] = hset
		for _, rt := range ExtractStoredAxiomRules(ev.Data) {
			rc := rr
			committedRules = append(committedRules, reasoning.CommittedRule{
				RuleText: rt,
				Ref:      &rc,
				RuleHash: reasoning.ComputeRuleHash(rt),
			})
		}
		out.RulesVerified++
	}

	workBundle, redactedRulesRemain, unlockErr := unlockAuditSealedTierRules(bundle, opts)
	if unlockErr != nil {
		return fail(unlockErr.Error())
	}
	if redactedRulesRemain {
		hasUndisclosedRedactedCitation = true
	}
	negSnapshotFacts, err := verifyAuditNegationSnapshotsOffline(ctx, &workBundle, opts)
	if err != nil {
		return fail(err.Error())
	}
	if err := verifyAuditABoxAndTierRulesOffline(&workBundle, out); err != nil {
		return fail(err.Error())
	}
	if err := verifyAuditAdjudicationAndRenderOffline(ctx, &workBundle, opts, out); err != nil {
		return fail(err.Error())
	}
	if err := injectVerifiedConsensusClockFacts(&workBundle, factsByRef); err != nil {
		return fail(err.Error())
	}
	tierRuleHashes, tierCommittedRules := collectVerifiedTierRules(&workBundle)
	committedRules = append(committedRules, tierCommittedRules...)
	negSnapshotFacts = append(negSnapshotFacts, collectVerifiedPartitionFacts(&workBundle)...)
	derivRcp := workBundle.Receipt
	if bundle.SealedDerivations != nil && len(derivRcp.Derivations) == 0 {
		if opts.DisclosureKeyRing == nil {
			hasUndisclosedRedactedCitation = true
		} else {
			plainDeriv, okOpen, oErr := lattice.OpenWithKeyRing(bundle.SealedDerivations, opts.DisclosureKeyRing, opts.DisclosureManifests)
			if oErr != nil {
				return fail(fmt.Sprintf("AuditBundle SealedDerivations OpenWithKeyRing failed: %v", oErr))
			}
			if !okOpen {
				hasUndisclosedRedactedCitation = true
			} else {
				var openedSteps []reasoning.DerivationStep
				if err := json.Unmarshal(plainDeriv, &openedSteps); err != nil || len(openedSteps) == 0 {
					return fail("AuditBundle SealedDerivations malformed JSON")
				}
				if bundle.Adjudication != nil {
					gotDig, dErr := reasoning.ComputeDerivationDigest(&openedSteps[0])
					if dErr != nil || !strings.EqualFold(gotDig, bundle.Adjudication.DerivationDigest) {
						return fail("AuditBundle unlocked SealedDerivations digest mismatches AdjudicationTransition.DerivationDigest")
					}
				}
				derivRcp.Derivations = openedSteps
				workBundle.Receipt = derivRcp
			}
		}
	}
	if hasUndisclosedRedactedCitation {
		if bundle.PartiallyRedacted && !out.PartiallyRedacted && out.DerivationsVerified > 0 {
			out.AttestationOnly = false
			out.HonestyNote = ""
		}
		out.OK = true
		out.Verdict = VerdictPartiallyRedactedAttestation
		out.PartiallyRedacted = true
		out.AttestationOnly = true
		out.HonestyNote = PartiallyRedactedAttestationHonestyNote
		return out, nil
	}
	if err := verifyAuditDerivationsOffline(auditDerivCtx{
		rcp:                    &derivRcp,
		factsByRef:             factsByRef,
		ruleHashesByRef:        ruleHashesByRef,
		verifiedTierRuleHashes: tierRuleHashes,
		committedRules:         committedRules,
		extraNegFacts:          negSnapshotFacts,
		out:                    out,
	}); err != nil {
		return fail(err.Error())
	}
	if err := verifyAdjudicationNegationCoverage(&workBundle); err != nil {
		return fail(err.Error())
	}
	if len(bundle.Receipt.GroundedClaims) > 0 && len(bundle.Receipt.Derivations) == 0 {
		rep, err := reasoning.GroundWithProofs(bundle.Receipt.GroundedClaims, func(ref reasoning.FragmentRef) (bool, string, string) {
			info, ok := factsByRef[ref]
			return ok, info.text, info.hdp
		}, "strict", committedRules)
		if err != nil || len(rep.Kept) != len(bundle.Receipt.GroundedClaims) {
			return fail("AuditBundle claims failed offline strict re-grounding against SPV-verified citations")
		}
	}
	if bundle.PartiallyRedacted && !out.PartiallyRedacted && out.DerivationsVerified > 0 {
		out.AttestationOnly = false
		out.HonestyNote = ""
	}
	out.OK = true
	switch {
	case out.CitationsDraft > 0:
		out.Verdict = "amber"
		out.Finality = "local_signed"
		out.Reason = "signed unanchored draft AuditBundle verified offline (--allow-unanchored)"
	case out.CitationsBroadcast > 0:
		out.Verdict = "amber"
		out.Finality = "mempool_accepted"
		out.Reason = "AuditBundle SPV-verified offline (anchor broadcast on-chain with mined input ancestry; awaiting block confirmation)"
	case bundle.Receipt.GroundingTier == "quote-synthesis":
		out.Verdict = "amber"
		out.Finality = "local_signed"
		out.Reason = "AuditBundle verified offline (lexical quote synthesis without formal derivation or full verbatim span, §18)"
	default:
		out.Verdict = "green"
		if out.CitationsMined > 0 || out.SponsoredProofsVerified > 0 || (bundle.AdjudicationAnchorMeta != nil && bundle.AdjudicationAnchorMeta.BlockHeaderHex != "") {
			out.Finality = "block_settled"
		} else {
			out.Finality = "local_signed"
		}
		out.Reason = "self-contained AuditBundle SPV, PolicyDAG, non-revocation, and grounding proofs verified offline"
	}
	return out, nil
}

func verifyAuditABoxTierInclusions(bundle *AuditBundle, out *AuditBundleVerification) (map[int]string, error) {
	verified := make(map[int]string, len(bundle.ABoxTierInclusions))
	if strings.TrimSpace(bundle.ABoxRoot) == "" {
		return verified, nil
	}
	for i := range bundle.ABoxTierInclusions {
		inc := &bundle.ABoxTierInclusions[i]
		if err := core.VerifyABoxTierInclusion(inc, bundle.ABoxRoot); err != nil {
			return nil, fmt.Errorf("AuditBundle ABox tier %d inclusion failed: %w", inc.Commitment.Tier, err)
		}
		verified[inc.Commitment.Tier] = inc.Commitment.TierRootHex
		out.ABoxProofsVerified++
	}
	return verified, nil
}

func resolveAuditABoxTierRoot(aboxRoot string, verified map[int]string, tier int, fallback string) (string, error) {
	if strings.TrimSpace(aboxRoot) == "" {
		return fallback, nil
	}
	tr, ok := verified[tier]
	if !ok {
		return "", fmt.Errorf("AuditBundle missing tier inclusion proof for ABox tier %d under ABoxRoot", tier)
	}
	return tr, nil
}

func unlockAuditSealedTierRules(bundle *AuditBundle, opts AuditVerifyOptions) (AuditBundle, bool, error) {
	workBundle := *bundle
	if len(bundle.SealedTierRules) == 0 || len(bundle.TierRulesProofs) == 0 {
		return workBundle, false, nil
	}
	tps := append([]reasoning.TierRulesProof(nil), bundle.TierRulesProofs...)
	redactedRemain := false
	for i := range tps {
		env := bundle.SealedTierRules[tps[i].Commitment.Tier]
		if len(tps[i].Rules) > 0 || tps[i].Commitment.RuleCount == 0 || env == nil {
			continue
		}
		if opts.DisclosureKeyRing == nil {
			redactedRemain = true
			continue
		}
		plainRules, okOpen, oErr := lattice.OpenWithKeyRing(env, opts.DisclosureKeyRing, opts.DisclosureManifests)
		if oErr != nil {
			return workBundle, false, fmt.Errorf("AuditBundle SealedTierRules[%d] OpenWithKeyRing failed: %w", tps[i].Commitment.Tier, oErr)
		}
		if !okOpen {
			redactedRemain = true
			continue
		}
		var openedRules []string
		if err := json.Unmarshal(plainRules, &openedRules); err != nil {
			return workBundle, false, errors.New("AuditBundle SealedTierRules malformed JSON")
		}
		tps[i].Rules = openedRules
	}
	workBundle.TierRulesProofs = tps
	return workBundle, redactedRemain, nil
}

func verifyAuditTierRulesProofs(bundle *AuditBundle, out *AuditBundleVerification) error {
	if len(bundle.TierRulesProofs) == 0 {
		return nil
	}
	if strings.TrimSpace(bundle.RulesRoot) == "" {
		return errors.New("AuditBundle carries TierRulesProofs without RulesRoot")
	}
	for i := range bundle.TierRulesProofs {
		tp := &bundle.TierRulesProofs[i]
		if len(tp.Rules) == 0 && tp.Commitment.RuleCount > 0 && bundle.SealedTierRules != nil && bundle.SealedTierRules[tp.Commitment.Tier] != nil {
			if err := reasoning.VerifyTierRulesCommitmentInclusion(tp, bundle.RulesRoot); err != nil {
				return fmt.Errorf("AuditBundle redacted tier rules commitment %d (tier=%d) failed: %w", i, tp.Commitment.Tier, err)
			}
			out.TierRulesProofsVerified++
			continue
		}
		if err := reasoning.VerifyTierRulesCompleteness(tp, bundle.RulesRoot); err != nil {
			return fmt.Errorf("AuditBundle tier rules proof %d (tier=%d) failed: %w", i, tp.Commitment.Tier, err)
		}
		out.TierRulesProofsVerified++
	}
	return nil
}

// verifyAuditABoxAndTierRulesOffline verifies per-tier ordered ABox non-membership / epoch-range /
// predicate-partition proofs against ABoxRoot and per-tier RulesDAG completeness proofs against RulesRoot.
func verifyAuditABoxAndTierRulesOffline(bundle *AuditBundle, out *AuditBundleVerification) error {
	if bundle == nil {
		return nil
	}
	verifiedTierRoots, err := verifyAuditABoxTierInclusions(bundle, out)
	if err != nil {
		return err
	}
	for i := range bundle.ABoxNonMembershipProofs {
		p := &bundle.ABoxNonMembershipProofs[i]
		tr, tErr := resolveAuditABoxTierRoot(bundle.ABoxRoot, verifiedTierRoots, p.TierCommitment.Tier, p.TierCommitment.TierRootHex)
		if tErr != nil {
			return tErr
		}
		if err := core.VerifyABoxNonMembershipProof(p, tr); err != nil {
			return fmt.Errorf("AuditBundle ABox non-membership proof %d failed: %w", i, err)
		}
		out.ABoxProofsVerified++
	}
	for i := range bundle.ABoxNoNewerEpochProofs {
		p := &bundle.ABoxNoNewerEpochProofs[i]
		tr, tErr := resolveAuditABoxTierRoot(bundle.ABoxRoot, verifiedTierRoots, p.TierCommitment.Tier, p.TierCommitment.TierRootHex)
		if tErr != nil {
			return tErr
		}
		if err := core.VerifyNoNewerEpochProof(p, tr); err != nil {
			return fmt.Errorf("AuditBundle ABox no-newer-epoch proof %d failed: %w", i, err)
		}
		out.ABoxProofsVerified++
	}
	for i := range bundle.ABoxPrefixSliceProofs {
		p := &bundle.ABoxPrefixSliceProofs[i]
		if _, tErr := resolveAuditABoxTierRoot(bundle.ABoxRoot, verifiedTierRoots, p.Tier, p.TierProof.Commitment.TierRootHex); tErr != nil {
			return tErr
		}
		if err := core.VerifyABoxPrefixSliceProof(p, bundle.ABoxRoot); err != nil {
			return fmt.Errorf("AuditBundle ABox prefix-slice proof %d (%s) failed: %w", i, p.Predicate, err)
		}
		out.ABoxProofsVerified++
	}
	for i := range bundle.PredicatePartitionProofs {
		p := &bundle.PredicatePartitionProofs[i]
		tr, tErr := resolveAuditABoxTierRoot(bundle.ABoxRoot, verifiedTierRoots, p.TierCommitment.Tier, p.TierCommitment.TierRootHex)
		if tErr != nil {
			return tErr
		}
		if err := core.VerifyPredicatePartitionProof(p, tr); err != nil {
			return fmt.Errorf("AuditBundle predicate partition proof %d (%s) failed: %w", i, p.Predicate, err)
		}
		out.ABoxProofsVerified++
	}
	return verifyAuditTierRulesProofs(bundle, out)
}

type auditDerivCtx struct {
	rcp                    *reasoning.Receipt
	factsByRef             map[reasoning.FragmentRef]verifiedFactInfo
	ruleHashesByRef        map[reasoning.FragmentRef]map[string]bool
	verifiedTierRuleHashes map[string]bool
	committedRules         []reasoning.CommittedRule
	extraNegFacts          []string
	out                    *AuditBundleVerification
}

//nolint:gocognit // moved verbatim from internal/memory (crypto verifier; complexity predates the move - refactor separately under crypto-audit)
func verifyAuditDerivationsOffline(dctx auditDerivCtx) error {
	rcp := dctx.rcp
	factsByRef := dctx.factsByRef
	ruleHashesByRef := dctx.ruleHashesByRef
	verifiedTierRuleHashes := dctx.verifiedTierRuleHashes
	committedRules := dctx.committedRules
	extraNegFacts := dctx.extraNegFacts
	out := dctx.out
	builtinRuleHashes := make(map[string]bool)
	for _, br := range reasoning.BuiltinLawBookRules() {
		builtinRuleHashes[reasoning.ComputeRuleHash(br)] = true
	}
	verifiedPartitionFacts := make(map[string]bool, len(extraNegFacts))
	declaredCallerInputs := make(map[string]bool)
	for _, ef := range extraNegFacts {
		if a, okA := reasoning.ParseGroundFact(ef); okA {
			verifiedPartitionFacts[a.String()] = true
			if a.Predicate.Symbol == "caller_input_pred" && len(a.Args) == 2 {
				predName := strings.Trim(a.Args[0].String(), `"`)
				arityStr := strings.TrimSpace(a.Args[1].String())
				if predName != "" && arityStr != "" && !strings.HasPrefix(strings.ToLower(predName), "forbid") &&
					predName != "revoked" && predName != "retracted_key" && predName != "caller_input_pred" {
					declaredCallerInputs[predName+"/"+arityStr] = true
				}
			}
		}
	}
	factVer := func(ref reasoning.FragmentRef, expectedHDP string, atom string) error {
		wantAtom, okA := reasoning.ParseGroundFact(atom)
		if !okA {
			return fmt.Errorf("invalid ground atom %q", atom)
		}
		if ref.Seq == 0 && expectedHDP == "" && verifiedPartitionFacts[wantAtom.String()] {
			// Ephemeral caller-input facts (input_*/req_*/case_* or ABox-proved caller_input_pred/2)
			// and consensus clock facts share Seq == 0 and are cryptographically proved under ABoxRoot
			// via verified PredicatePartitionProofs. Check this before factsByRef[ref] so
			// injectVerifiedConsensusClockFacts on {Shard, Seq: 0} never shadows caller queryFacts!
			sym := wantAtom.Predicate.Symbol
			predArity := fmt.Sprintf("%s/%d", sym, len(wantAtom.Args))
			if strings.HasPrefix(sym, "input_") || strings.HasPrefix(sym, "req_") || strings.HasPrefix(sym, "case_") ||
				declaredCallerInputs[predArity] ||
				sym == "consensus_clock_ms" || sym == "consensus_tip_height" || sym == "consensus_time" || sym == "consensus_height" {
				return nil
			}
		}
		info, ok := factsByRef[ref]
		if !ok {
			return fmt.Errorf("cited fact %s#%d missing", ref.Shard, ref.Seq)
		}
		if expectedHDP != "" && !strings.EqualFold(info.hdp, expectedHDP) {
			return fmt.Errorf("cited fact %s#%d HDP mismatch", ref.Shard, ref.Seq)
		}
		for _, candidate := range extractAtomsFromVerifiedFactText(info.text) {
			if candidate == wantAtom.String() {
				return nil
			}
		}
		return fmt.Errorf("atom %s not found in %s#%d", wantAtom.String(), ref.Shard, ref.Seq)
	}
	ruleVer := func(ref *reasoning.FragmentRef, ruleHash string, _ string) error {
		if builtinRuleHashes[ruleHash] || verifiedTierRuleHashes[ruleHash] {
			return nil
		}
		if ref == nil {
			return errors.New("uncommitted rule (missing ruleRef)")
		}
		if hset, ok := ruleHashesByRef[*ref]; !ok || !hset[ruleHash] {
			return fmt.Errorf("rule %s not verified at %s#%d", ruleHash, ref.Shard, ref.Seq)
		}
		return nil
	}
	var allFacts, allRules []string
	for _, info := range factsByRef {
		allFacts = append(allFacts, extractAtomsFromVerifiedFactText(info.text)...)
	}
	allFacts = append(allFacts, extraNegFacts...)
	allRules = append(allRules, reasoning.BuiltinLawBookRules()...)
	for _, cr := range committedRules {
		allRules = append(allRules, cr.RuleText)
	}
	negVer := func(posAtom string) error {
		return reasoning.CheckNotEntailed(allFacts, allRules, posAtom)
	}
	for i := range rcp.Derivations {
		if err := reasoning.VerifyDerivationProofWithNegation(&rcp.Derivations[i], factVer, ruleVer, negVer); err != nil {
			return fmt.Errorf("derivation %d invalid: %w", i, err)
		}
		out.DerivationsVerified++
	}
	return nil
}

func extractOfflineAuditClaimText(ev AuditFragmentEvidence, ref reasoning.FragmentRef) (string, bool) {
	if !ref.Claim.HasIndex() {
		if ev.RedactedPlaintext && len(ev.Data) == 0 && len(ev.DisclosedOpenings) > 0 {
			return reconstructDisclosedOpeningsText(ev), true
		}
		return string(ev.Data), true
	}
	idx := ref.Claim.Index()
	for _, op := range ev.DisclosedOpenings {
		if op.Claim.Index == idx {
			if ref.ClaimHash != "" && !strings.EqualFold(ref.ClaimHash, op.Claim.ClaimHash) {
				return "", false
			}
			txt := op.Claim.Text
			if op.Claim.Literal != "" && !strings.Contains(txt, op.Claim.Literal) {
				txt = strings.TrimRight(txt, "\n") + "\n" + op.Claim.Literal
			}
			return txt, true
		}
	}
	claims := core.SegmentAtomicClaims(string(ev.Data))
	if idx < 0 || idx >= len(claims) {
		return "", false
	}
	c := claims[idx]
	if ref.ClaimHash != "" && !strings.EqualFold(ref.ClaimHash, c.ClaimHash) {
		return "", false
	}
	return c.Text, true
}

// AuditNegationBatch captures one complete anchored batch (n, R_n, Rp_n, AnchorBEEF, ordered leaves 0..k-1)
// so offline VerifyAuditBundle can cryptographically rule out omitted counter-facts for stratified negation (!atom).
type AuditNegationBatch struct {
	N          int64                   `json:"n"`
	RootHex    string                  `json:"rootHex"`
	ChainedHex string                  `json:"chainedHex"`
	AnchorBEEF []byte                  `json:"anchorBeef,omitempty"`
	Fragments  []AuditFragmentEvidence `json:"fragments"`
}

func verifySingleNegationBatch(
	ctx context.Context,
	shard string,
	expectedN int64,
	prevRp []byte,
	b AuditNegationBatch,
	opts AuditVerifyOptions,
) ([]byte, error) {
	if b.N < 0 || b.N != expectedN {
		return nil, fmt.Errorf("shard %q negation snapshot missing batch %d (got %d)", shard, expectedN, b.N)
	}
	if len(b.Fragments) == 0 || len(b.AnchorBEEF) == 0 {
		return nil, fmt.Errorf("shard %q negation batch %d missing fragments or AnchorBEEF", shard, b.N)
	}
	leaves := make([][]byte, len(b.Fragments))
	for i, ev := range b.Fragments {
		if !strings.EqualFold(ev.Shard, shard) {
			return nil, fmt.Errorf("negation batch %s#%d contains cross-shard fragment %s#%d", shard, b.N, ev.Shard, ev.Seq)
		}
		gotLeaf, lErr := recomputeAuditEvidenceLeafWithPolicy(ev, true)
		if lErr != nil || !strings.EqualFold(gotLeaf, ev.Leaf) {
			return nil, fmt.Errorf("negation batch %s#%d fragment #%d leaf mismatch", shard, b.N, ev.Seq)
		}
		lb, dErr := hex.DecodeString(ev.Leaf)
		if dErr != nil || len(lb) != 32 {
			return nil, fmt.Errorf("negation batch %s#%d fragment #%d invalid leaf hex", shard, b.N, ev.Seq)
		}
		leaves[i] = lb
	}
	root, rErr := core.MerkleRoot(leaves)
	if rErr != nil {
		return nil, rErr
	}
	if !strings.EqualFold(core.ToHex(root), b.RootHex) {
		return nil, fmt.Errorf("negation batch %s#%d Merkle root mismatch (omitted or altered fragment)", shard, b.N)
	}
	wantRp := core.ChainRp(prevRp, root, uint64(len(leaves)))
	if !strings.EqualFold(core.ToHex(wantRp), b.ChainedHex) {
		return nil, fmt.Errorf("negation batch %s#%d ChainedRp continuity mismatch", shard, b.N)
	}
	minDepth := max(opts.MinDepth, 1)
	st, vr := contracts.VerifyAnchorTxBEEF(ctx, b.AnchorBEEF, opts.Tracker, !opts.OfflineStructural, minDepth)
	validBroadcast := !opts.RequireMined && vr.Reason == "Unsettled" && vr.AncestryVerified
	if st == nil || (!vr.OK && !validBroadcast) {
		return nil, fmt.Errorf("negation batch %s#%d SPV failed: %s", shard, b.N, vr.Reason)
	}
	if st.N != uint64(b.N) || st.Size != uint64(len(leaves)) || !core.EqualBytes(st.R, root) || !core.EqualBytes(st.Rp, wantRp) { //nolint:gosec // b.N >= 0 checked above
		return nil, fmt.Errorf("negation batch %s#%d mismatches on-chain NektarAnchor state", shard, b.N)
	}
	return wantRp, nil
}

func collectOfflineSupersededSeqs(batches []AuditNegationBatch) map[int64]bool {
	sup := make(map[int64]bool)
	for _, b := range batches {
		for _, ev := range b.Fragments {
			if len(ev.Provenance) == 0 {
				continue
			}
			prov, err := core.ParseProvenance(ev.Provenance)
			if err != nil {
				continue
			}
			for _, e := range prov.Refines {
				if e.Kind == core.RefinementSupersedes && e.TargetSeq > 0 && (e.TargetShard == "" || strings.EqualFold(e.TargetShard, ev.Shard)) {
					sup[e.TargetSeq] = true
				}
			}
		}
	}
	return sup
}

func extractFactsFromSnapshotFragment(ev AuditFragmentEvidence) []string {
	if ev.RedactedPlaintext {
		return nil
	}
	txt := string(ev.Data)
	if len(ev.AcceptedAtoms) > 0 {
		txt = strings.TrimRight(txt, "\n") + "\n" + strings.Join(ev.AcceptedAtoms, "\n")
	}
	var out []string
	for line := range strings.SplitSeq(txt, "\n") {
		if a, okA := reasoning.ParseGroundFact(line); okA {
			out = append(out, a.String())
		} else if tr, okT := reasoning.ParseNTripleLine(line); okT {
			if atoms, aErr := tr.ToMangleAtoms(); aErr == nil {
				out = append(out, atoms...)
			}
		}
	}
	return out
}

func verifyAuditNegationSnapshotsOffline(
	ctx context.Context,
	bundle *AuditBundle,
	opts AuditVerifyOptions,
) ([]string, error) {
	if bundle == nil || !ReceiptUsesNegation(&bundle.Receipt) {
		return nil, nil
	}
	// When the bundle carries cryptographic per-tier ABox negation/partition proofs bound to ABoxRoot,
	// negation completeness is verified directly against ABoxRoot (zero legacy prose snapshot required).
	if bundle.ABoxRoot != "" && (len(bundle.ABoxNonMembershipProofs) > 0 || len(bundle.ABoxNoNewerEpochProofs) > 0 || len(bundle.PredicatePartitionProofs) > 0) {
		return nil, nil
	}
	shards := CitedUserShardsForReceipt(&bundle.Receipt)
	if len(shards) == 0 {
		return nil, nil
	}
	var allFacts []string
	for _, sh := range shards {
		batches, ok := bundle.NegationSnapshots[sh]
		if !ok || len(batches) == 0 {
			if opts.AllowUnanchored {
				continue
			}
			return nil, errors.New("stratified negation derivation requires SPV-complete NegationSnapshots for cited shard " + sh)
		}
		prevRp := core.Zero32Bytes()
		for idx, b := range batches {
			nextRp, err := verifySingleNegationBatch(ctx, sh, int64(idx), prevRp, b, opts)
			if err != nil {
				return nil, err
			}
			prevRp = nextRp
		}
		sup := collectOfflineSupersededSeqs(batches)
		for _, b := range batches {
			for _, ev := range b.Fragments {
				if !sup[ev.Seq] {
					allFacts = append(allFacts, extractFactsFromSnapshotFragment(ev)...)
				}
			}
		}
	}
	return allFacts, nil
}
