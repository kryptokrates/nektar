package verifycore

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/kryptokrates/nektar-core/artifactsig"
	"github.com/kryptokrates/nektar-core/contracts"
	"github.com/kryptokrates/nektar-core/core"
	"github.com/kryptokrates/nektar-core/lattice"
	"github.com/kryptokrates/nektar/internal/policy"
	"github.com/kryptokrates/nektar/internal/reasoning"
	"github.com/lightwebinc/bcommon/guard"
	"maps"
	"strings"
)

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
		out.RefusalCode = ClassifyRefusalCode(reason)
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
		out.RefusalCode = ClassifyRefusalCode(reason)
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
