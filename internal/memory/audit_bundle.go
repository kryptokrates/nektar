package memory

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"log"
	"strings"

	"github.com/kryptokrates/nektar-core/bstack"
	"github.com/kryptokrates/nektar-core/contracts"
	"github.com/kryptokrates/nektar-core/core"
	"github.com/kryptokrates/nektar/internal/policy"
	"github.com/kryptokrates/nektar/internal/reasoning"
	"github.com/kryptokrates/nektar-core/store"
	"github.com/kryptokrates/nektar/internal/verifycore"
)

// ExportAuditOptions configures ExportAuditBundleWithOpts.
type ExportAuditOptions struct {
	GenesisIssuerPub string
	SignerHandle     string
	FingerTxID       string
	AutoAnchorLaw    bool
	AllowUnanchored  bool
	DiscloseOnlyMe   bool // false (default) redacts raw Data on Level >= 80 Only Me citations, disclosing only MPE-proven cited claims + CiphertextSHA256
}

func (s *Service) collectAcceptedFragmentAtoms(_ string, _ int64, _ []byte) []string {
	return nil
}

func (s *Service) resolveFragmentAuthorship(shard string, batchN int64, pb *contracts.ProofBundle) *contracts.AnchorAuthorship {
	if auth := extractProofTailAuthorship(pb); auth != nil {
		return auth
	}
	if pb == nil || batchN < 0 || s == nil || s.db == nil {
		return nil
	}
	anchors, err := s.db.ListAnchors(shard)
	if err != nil {
		return nil
	}
	for _, a := range anchors {
		if a.N != batchN || len(a.BatchMetaJSON) == 0 {
			continue
		}
		var meta store.BatchAnchorMeta
		if json.Unmarshal(a.BatchMetaJSON, &meta) != nil || meta.AuthorPubHex == "" || meta.AuthorSigHex == "" {
			continue
		}
		method := "batch"
		if batchN == 0 {
			method = "genesis"
		}
		cand := contracts.AnchorAuthorship{
			SpendTxID:     pb.Anchor.TxID,
			Method:        method,
			Shard:         pb.Shard,
			N:             uint64(batchN),
			TimestampUnix: meta.AuthorTimeUnix,
			OwnerPubHex:   meta.AuthorPubHex,
			SigDERHex:     meta.AuthorSigHex,
			RHex:          pb.Anchor.R,
			RpHex:         pb.Anchor.Rp,
			StateHashHex:  a.StateHash,
		}
		if contracts.VerifyAnchorAuthorship(cand) == nil {
			return &cand
		}
	}
	return nil
}

func (s *Service) proveFragmentForAuditBundle(ctx context.Context, ref reasoning.FragmentRef, principal policy.Principal, unanchored, allowUnanchored bool) (*contracts.ProofBundle, error) {
	if unanchored {
		if !allowUnanchored {
			return nil, fmt.Errorf("memory: AuditBundle requires anchored fragment (%s#%d is unanchored)", ref.Shard, ref.Seq)
		}
		return nil, nil
	}
	pb, vr, _, err := s.proveWithMemo(ctx, ref.Shard, ref.Seq, principal, nil)
	if err != nil || pb == nil || vr == nil {
		return nil, fmt.Errorf("memory: SPV proof failed for %s#%d", ref.Shard, ref.Seq)
	}
	validBroadcast := vr.Reason == "Unsettled" && contracts.VerifyFragmentStructural(*pb).OK
	if !vr.OK && !validBroadcast {
		return nil, fmt.Errorf("memory: SPV proof failed for %s#%d (%s)", ref.Shard, ref.Seq, vr.Reason)
	}
	return pb, nil
}

func (s *Service) resolveAuditFragmentSPVProofs(
	ctx context.Context,
	f store.FragmentRecord,
	principal policy.Principal,
	unanchored, allowUnanchored bool,
) (*contracts.ProofBundle, *verifycore.CompositeNotarizationProof, error) {
	if !unanchored {
		if cnp, ok := s.buildSponsoredCompositeProofForFragment(f); ok {
			if _, vErr := s.verifyCompositeProofLocal(ctx, cnp); vErr != nil {
				return nil, nil, fmt.Errorf("memory: sponsored SPV proof failed for %s#%d: %w", f.Shard, f.Seq, vErr)
			}
			return nil, cnp, nil
		}
	}
	pb, err := s.proveFragmentForAuditBundle(ctx, reasoning.FragmentRef{Shard: f.Shard, Seq: f.Seq}, principal, unanchored, allowUnanchored)
	if err != nil {
		return nil, nil, err
	}
	return pb, nil, nil
}

func (s *Service) buildAuditFragmentEvidence(ctx context.Context, ref reasoning.FragmentRef, principal policy.Principal, allowUnanchored bool) (AuditFragmentEvidence, error) {
	f, err := s.db.GetFragment(ref.Shard, ref.Seq)
	if err != nil || f.Forgotten {
		return AuditFragmentEvidence{}, fmt.Errorf("memory: fragment %s#%d missing or forgotten", ref.Shard, ref.Seq)
	}
	unanchored := f.BatchN < 0
	pb, sponsoredCNP, err := s.resolveAuditFragmentSPVProofs(ctx, f, principal, unanchored, allowUnanchored)
	if err != nil {
		return AuditFragmentEvidence{}, err
	}
	plain := f.Data
	if len(plain) == 0 && (f.LatticeEpoch > 0 || f.BorgGroup != "") {
		opened, ok := s.openFragmentPlaintext(ctx, f, openPlaintextOpts{
			principal: principal,
			callerPub: s.port.IdentityPubHex(),
		})
		if !ok {
			return AuditFragmentEvidence{}, fmt.Errorf("memory: failed to open %s#%d for AuditBundle", ref.Shard, ref.Seq)
		}
		plain = opened
	}
	var ctHashHex string
	if len(f.Ciphertext) > 0 {
		ctHashHex = core.ToHex(core.ComputeEH(f.Ciphertext))
	}
	return AuditFragmentEvidence{
		Shard:            f.Shard,
		Seq:              f.Seq,
		RecordClass:      core.NormalizeRecordClass(f.RecordClass),
		Level:            f.Level,
		Class:            f.Class,
		Distilled:        f.Distilled,
		HDP:              f.HDP,
		Leaf:             f.Leaf,
		MPERoot:          f.MPERoot,
		ContentSHA256:    f.ContentSHA256,
		CiphertextSHA256: ctHashHex,
		CommitHash:       f.CommitHash,
		TransitionHash:   f.TransitionHash,
		Data:             plain,
		Provenance:       f.Provenance,
		AcceptedAtoms:    s.collectAcceptedFragmentAtoms(ref.Shard, ref.Seq, plain),
		UnanchoredDraft:  unanchored,
		Proof:            pb,
		SponsoredProof:   sponsoredCNP,
		Authorship:       s.resolveFragmentAuthorship(f.Shard, f.BatchN, pb),
	}, nil
}

// ExportAuditBundle constructs a self-contained §16 AuditBundle for receipt tokenOrHash (optionally
// anchoring __receipts__, __policies__, and __ontology__ first when autoAnchorLaw is true).
func (s *Service) ExportAuditBundle(ctx context.Context, tokenOrHash string, genesisIssuerPub string, autoAnchorLaw bool) (*AuditBundle, error) {
	return s.ExportAuditBundleWithOpts(ctx, tokenOrHash, ExportAuditOptions{
		GenesisIssuerPub: genesisIssuerPub,
		AutoAnchorLaw:    autoAnchorLaw,
	})
}

func (s *Service) signAuditIdentityBinding(ctx context.Context, bundle *AuditBundle, rcp *reasoning.Receipt) {
	if s == nil || s.port == nil || s.port.WalletInterface() == nil || bundle == nil || rcp == nil {
		return
	}
	idPub := strings.ToLower(strings.TrimSpace(s.port.IdentityPubHex()))
	if idPub == "" {
		return
	}
	rcpHash, err := reasoning.ReceiptHash(*rcp)
	if err != nil || rcpHash == "" {
		return
	}
	payload := auditIdentityBindPayload(rcp.IssuerPub, rcpHash, bundle.SignerHandle)
	var sigHex string
	if err := s.runOptionalClientWalletSig(ctx, bstack.ProtocolName, func(callCtx context.Context) error {
		var sErr error
		sigHex, sErr = bstack.SignArtifactRawWithWallet(callCtx, s.port.WalletInterface(), tagAuditIdentityBindV1, payload)
		return sErr
	}); err != nil || sigHex == "" {
		return
	}
	bundle.SignerIdentityPub = idPub
	bundle.SignerIdentitySig = sigHex
}

func (s *Service) attachAuditLawAndReceiptProofs(ctx context.Context, bundle *AuditBundle, recShardSeq int64, rcp *reasoning.Receipt, principal policy.Principal) {
	if dag := s.PolicyDAG(); dag != nil {
		bundle.PolicyDAGRoot = dag.RootHex()
	}
	if recShardSeq > 0 {
		if f, err := s.db.GetFragment(ReceiptsShard, recShardSeq); err == nil && f.BatchN >= 0 {
			if pb, vr, _, pErr := s.proveWithMemo(ctx, ReceiptsShard, recShardSeq, principal, nil); pErr == nil && vr != nil && (vr.OK || vr.Reason == "Unsettled") {
				bundle.ReceiptProof = pb
			}
		}
	}
	if rcp.PolicyRef == nil || rcp.PolicyRef.Shard == "" || rcp.PolicyRef.Seq <= 0 {
		return
	}
	if pf, fErr := s.db.GetFragment(rcp.PolicyRef.Shard, rcp.PolicyRef.Seq); fErr == nil && pf.BatchN >= 0 {
		if ev, eErr := s.buildAuditFragmentEvidence(ctx, *rcp.PolicyRef, principal, false); eErr == nil {
			bundle.PolicyFragment = &ev
		}
	}
}

func (s *Service) populateAuditRuleEvidence(ctx context.Context, bundle *AuditBundle, rcp *reasoning.Receipt, principal policy.Principal, allowUnanchored bool) error {
	seenRules := make(map[reasoning.FragmentRef]bool)
	var allRuleRefs []reasoning.FragmentRef
	for _, rr := range rcp.RuleRefs {
		if !seenRules[rr] {
			seenRules[rr] = true
			allRuleRefs = append(allRuleRefs, rr)
		}
	}
	for i := range rcp.Derivations {
		collectDerivationRuleRefs(&rcp.Derivations[i], seenRules, &allRuleRefs)
	}
	for _, rr := range allRuleRefs {
		ev, err := s.buildAuditFragmentEvidence(ctx, rr, principal, allowUnanchored)
		if err != nil {
			return err
		}
		bundle.Rules[refKeyStr(rr)] = ev
	}
	return nil
}

// ExportAuditBundleWithOpts constructs a self-contained §16 AuditBundle with configurable unanchored-draft handling.
func (s *Service) ExportAuditBundleWithOpts(ctx context.Context, tokenOrHash string, opts ExportAuditOptions) (*AuditBundle, error) {
	if opts.AutoAnchorLaw {
		for _, lawShard := range []string{IdentityShard, RevocationsShard, PoliciesShard, OntologyShard, ReceiptsShard} {
			if _, aErr := s.AnchorShard(ctx, lawShard); aErr != nil {
				log.Printf("memory: auto-anchor %s for AuditBundle: %v", lawShard, aErr)
			}
		}
	}
	rec, rcp, prelim := s.loadAndCheckReceiptEnvelope(tokenOrHash)
	if rec == nil || rcp == nil {
		if cachedBundle, ok := s.loadVerifiedPaidReceiptBundle(ctx, tokenOrHash); ok && cachedBundle != nil {
			return cachedBundle, nil
		}
		return nil, fmt.Errorf("memory: invalid receipt for AuditBundle: %s", prelim.Reason)
	}
	principal := ownerPrincipal()
	bundleNet := strings.TrimSpace(rcp.Network)
	if bundleNet == "" && s.port != nil {
		bundleNet = s.port.Network()
	}
	bundle := AuditBundle{
		Version:         1,
		Network:         bundleNet,
		SignerHandle:    strings.ToLower(strings.TrimSpace(opts.SignerHandle)),
		FingerTxID:      strings.TrimSpace(opts.FingerTxID),
		ReceiptToken:    prelim.ReceiptToken,
		Receipt:         *rcp,
		Citations:       make(map[string]AuditFragmentEvidence),
		Rules:           make(map[string]AuditFragmentEvidence),
		PolicyPrincipal: principal,
		PolicyDAGProofs: make(map[string]*policy.PolicyDAGProof),
		TruthNote:       reasoning.TruthNote,
	}
	s.signAuditIdentityBinding(ctx, &bundle, rcp)
	s.attachAuditLawAndReceiptProofs(ctx, &bundle, rec.ShardSeq, rcp, principal)
	claimIdxByKey := collectCitedClaimIndices(rcp)
	for _, ref := range rcp.FragmentRefs {
		key := refKeyStr(ref)
		if _, exists := bundle.Citations[key]; exists {
			continue
		}
		ev, err := s.buildAuditFragmentEvidence(ctx, ref.BaseRef(), principal, opts.AllowUnanchored)
		if err != nil {
			return nil, err
		}
		idxs := claimIdxByKey[key]
		if !opts.DiscloseOnlyMe && ev.Level >= 80 && !ev.UnanchoredDraft && len(idxs) == 0 {
			idxs = inferOnlyMeCitedClaimIndices(rcp, ref.BaseRef(), ev.Data)
		}
		if len(idxs) > 0 && !ev.UnanchoredDraft {
			if fp, fpErr := s.ProveFragmentClaimsAndAssertionsAuthorized(ctx, ref.Shard, ref.Seq, idxs, principal); fpErr == nil && fp != nil && fp.Proof != nil {
				ev.ClaimProof = fp.Proof
				ev.DisclosedOpenings = fp.DisclosedClaims
				ev.DisclosedAssertions = fp.DisclosedAssertions
			}
		}
		if !opts.DiscloseOnlyMe && ev.Level >= 80 && !ev.UnanchoredDraft &&
			strings.TrimSpace(ev.CiphertextSHA256) != "" && ev.ClaimProof != nil && len(ev.DisclosedOpenings) > 0 {
			ev.RedactedPlaintext = true
			ev.Data = nil
			ev.AcceptedAtoms = nil
		}
		bundle.Citations[key] = ev
		if dagProof, pErr := s.ProvePolicyAuthorization(principal, "read", policy.Resource{
			Type:      "Fragment",
			ID:        key,
			Level:     int64(ev.Level),
			Shard:     ev.Shard,
			Class:     ev.Class,
			Distilled: ev.Distilled,
		}); pErr == nil && dagProof != nil {
			bundle.PolicyDAGProofs[key] = dagProof
		}
	}
	if err := s.populateAuditPremiseAncestors(ctx, &bundle, principal, opts.AllowUnanchored); err != nil {
		return nil, err
	}
	if err := s.populateAuditRuleEvidence(ctx, &bundle, rcp, principal, opts.AllowUnanchored); err != nil {
		return nil, err
	}
	if strings.TrimSpace(opts.GenesisIssuerPub) != "" {
		bundle.GenesisIssuerPub = strings.ToLower(strings.TrimSpace(opts.GenesisIssuerPub))
		if chain, seqs, cErr := s.RotationCertChainWithSeqs(bundle.GenesisIssuerPub); cErr == nil && len(chain) > 0 {
			bundle.RotationChain = chain
			for _, idSeq := range seqs {
				if idFrag, fErr := s.db.GetFragment(IdentityShard, idSeq); fErr == nil && idFrag.BatchN >= 0 {
					if pb, vr, _, pErr := s.proveWithMemo(ctx, IdentityShard, idSeq, principal, nil); pErr == nil && pb != nil && vr != nil && (vr.OK || vr.Reason == "Unsettled") {
						bundle.RotationProofs = append(bundle.RotationProofs, pb)
					}
				}
			}
		}
	}
	preferredShards := make([]string, 0, len(bundle.Citations)+2)
	for _, ev := range bundle.Citations {
		if ev.Shard != "" {
			preferredShards = append(preferredShards, ev.Shard)
		}
	}
	preferredShards = append(preferredShards, ReceiptsShard, RevocationsShard)
	revProof := s.buildAuditNonRevocationProof(rcp.IssuerPub, preferredShards...)
	if !opts.AllowUnanchored && len(revProof.AnchorBEEF) == 0 {
		// Ensure the current RevocationSMTRoot is committed on-chain in an SPV-verifiable anchor before exporting.
		if _, aErr := s.AnchorShard(ctx, ReceiptsShard); aErr == nil {
			revProof = s.buildAuditNonRevocationProof(rcp.IssuerPub, preferredShards...)
		}
		if len(revProof.AnchorBEEF) == 0 {
			if _, aErr := s.AnchorShard(ctx, RevocationsShard); aErr == nil {
				revProof = s.buildAuditNonRevocationProof(rcp.IssuerPub, preferredShards...)
			}
		}
	}
	bundle.RevocationProofs = append(bundle.RevocationProofs, revProof)
	s.populateAuditShardTransitions(&bundle)
	if err := s.populateAuditExecutionTraces(ctx, &bundle, principal, opts.AllowUnanchored); err != nil {
		return nil, err
	}
	if err := s.populateAuditNegationSnapshots(ctx, &bundle, principal, opts); err != nil {
		return nil, err
	}
	bh, err := computeAuditBundleHash(bundle)
	if err != nil {
		return nil, err
	}
	bundle.BundleHash = bh
	return &bundle, nil
}

func (s *Service) populateAuditShardTransitions(bundle *AuditBundle) {
	if s == nil || s.db == nil || bundle == nil {
		return
	}
	seen := make(map[string]bool)
	for _, ev := range bundle.Citations {
		if ev.Shard == "" || IsSystemShard(ev.Shard) || seen[ev.Shard] {
			continue
		}
		seen[ev.Shard] = true
		rows, err := s.db.ListAllTransitions(ev.Shard)
		if err != nil || len(rows) == 0 {
			continue
		}
		recs := make([]core.TransitionRecord, 0, len(rows))
		for _, r := range rows {
			dec, dErr := core.DecodeTransitionCBOR(r.BodyCBOR)
			if dErr != nil {
				return
			}
			recs = append(recs, dec)
		}
		if bundle.ShardTransitions == nil {
			bundle.ShardTransitions = make(map[string][]core.TransitionRecord)
		}
		bundle.ShardTransitions[ev.Shard] = recs
	}
}

func anchorMatchesRevocationSMT(last store.BatchAnchor, smtRoot string) (*store.BatchAnchorMeta, bool) {
	if len(last.Beef) == 0 {
		return nil, false
	}
	var meta store.BatchAnchorMeta
	if json.Unmarshal(last.BatchMetaJSON, &meta) != nil || !strings.EqualFold(meta.RevocationSMTRoot, smtRoot) {
		return nil, false
	}
	gotMeta, okM := store.RecomputeBatchMetaHashMust(&meta)
	prevQ, _ := hex.DecodeString(meta.PrevStateQ)
	rootR, _ := hex.DecodeString(last.RootHex)
	mmrR, _ := hex.DecodeString(meta.MmrRoot)
	wantQ, _ := hex.DecodeString(last.StateHash)
	if !okM || len(rootR) != 32 || len(wantQ) != 32 || !core.EqualBytes(core.ChainStateQ(prevQ, rootR, gotMeta, mmrR), wantQ) {
		return nil, false
	}
	return &meta, true
}

func (s *Service) buildAuditNonRevocationProof(keyID string, preferredShards ...string) AuditRevocationProof {
	smtProof, smtRoot := s.ProveKeyRevocation(keyID)
	out := AuditRevocationProof{
		KeyID:      strings.ToLower(strings.TrimSpace(keyID)),
		SMTRootHex: smtRoot,
		SMTProof:   smtProof,
	}
	// Attach a verified anchored batch's BatchAnchorMeta committing this exact SMTRootHex,
	// preferring the bundle's own cited shards before falling back across other shards.
	seen := make(map[string]bool, len(preferredShards))
	candidates := make([]string, 0, len(preferredShards)+8)
	for _, sh := range preferredShards {
		if sh != "" && !seen[sh] {
			seen[sh] = true
			candidates = append(candidates, sh)
		}
	}
	if shList, err := s.db.ListShards(); err == nil {
		for _, sh := range shList {
			if sh != "" && !seen[sh] {
				seen[sh] = true
				candidates = append(candidates, sh)
			}
		}
	}
	for _, sh := range candidates {
		anchors, aErr := s.db.ListAnchors(sh)
		if aErr != nil || len(anchors) == 0 {
			continue
		}
		last := anchors[len(anchors)-1]
		if meta, ok := anchorMatchesRevocationSMT(last, smtRoot); ok {
			out.AnchorBatchR = last.RootHex
			out.AnchorStateQ = last.StateHash
			out.AnchorBatchMeta = meta
			out.AnchorBEEF = append([]byte(nil), last.Beef...)
			break
		}
	}
	return out
}

func collectCitedClaimIndices(rcp *reasoning.Receipt) map[string][]int {
	if rcp == nil {
		return nil
	}
	byKey := make(map[string]map[int]bool)
	add := func(shard string, seq int64, sel reasoning.ClaimSelector) {
		if !sel.HasIndex() || shard == "" || seq <= 0 {
			return
		}
		k := fmt.Sprintf("%s#%d", shard, seq)
		if byKey[k] == nil {
			byKey[k] = make(map[int]bool)
		}
		byKey[k][sel.Index()] = true
	}
	for _, ref := range rcp.FragmentRefs {
		add(ref.Shard, ref.Seq, ref.Claim)
	}
	for _, gc := range rcp.GroundedClaims {
		for _, ref := range gc.Cites {
			add(ref.Shard, ref.Seq, ref.Claim)
		}
		for _, q := range gc.Quotes {
			add(q.Shard, q.Seq, q.Claim)
		}
	}
	if len(byKey) == 0 {
		return nil
	}
	out := make(map[string][]int, len(byKey))
	for k, set := range byKey {
		idxs := make([]int, 0, len(set))
		for idx := range set {
			idxs = append(idxs, idx)
		}
		out[k] = idxs
	}
	return out
}

func (s *Service) buildAuditAncestorEvidence(ctx context.Context, shard string, seq int64, principal policy.Principal, allowUnanchored bool) (AuditFragmentEvidence, error) {
	f, err := s.db.GetFragment(shard, seq)
	if err != nil || f.Forgotten {
		return AuditFragmentEvidence{}, fmt.Errorf("memory: premise ancestor %s#%d missing or forgotten", shard, seq)
	}
	unanchored := f.BatchN < 0
	pb, sponsoredCNP, err := s.resolveAuditFragmentSPVProofs(ctx, f, principal, unanchored, allowUnanchored)
	if err != nil {
		return AuditFragmentEvidence{}, err
	}
	var ctHashHex string
	if len(f.Ciphertext) > 0 {
		ctHashHex = core.ToHex(core.ComputeEH(f.Ciphertext))
	}
	isPrivate := f.LatticeEpoch > 0 || f.BorgGroup != ""
	ev := AuditFragmentEvidence{
		Shard:            f.Shard,
		Seq:              f.Seq,
		Level:            f.Level,
		Class:            f.Class,
		Distilled:        f.Distilled,
		HDP:              f.HDP,
		Leaf:             f.Leaf,
		MPERoot:          f.MPERoot,
		ContentSHA256:    f.ContentSHA256,
		CiphertextSHA256: ctHashHex,
		CommitHash:       f.CommitHash,
		TransitionHash:   f.TransitionHash,
		Provenance:       f.Provenance,
		UnanchoredDraft:  unanchored,
		Proof:            pb,
		SponsoredProof:   sponsoredCNP,
		Authorship:       s.resolveFragmentAuthorship(f.Shard, f.BatchN, pb),
	}
	if isPrivate {
		// Preserve zero-plaintext confidentiality on private CLKA/Borg upstream premises while committing
		// CiphertextSHA256 + HDP + MPERoot + SPV ProofBundle for full offline leaf & DAG verification.
		ev.RedactedPlaintext = true
	} else {
		ev.Data = f.Data
		ev.AcceptedAtoms = s.collectAcceptedFragmentAtoms(shard, seq, f.Data)
	}
	return ev, nil
}

type auditBFSNode struct {
	shard string
	seq   int64
	prov  []byte
}

func (s *Service) enqueueAuditPremiseTargets(
	ctx context.Context,
	cur auditBFSNode,
	principal policy.Principal,
	allowUnanchored bool,
	visited map[string]bool,
	ancestors map[string]AuditFragmentEvidence,
) ([]auditBFSNode, error) {
	var edges []core.RefinementEdge
	if prov, pErr := core.ParseProvenance(cur.prov); pErr == nil {
		edges = prov.Refines
	}
	var next []auditBFSNode
	for _, e := range edges {
		if e.Kind == core.RefinementSupersedes || e.Kind == core.RefinementContradicts || e.TargetSeq <= 0 {
			continue
		}
		tShard := strings.TrimSpace(e.TargetShard)
		if tShard == "" {
			tShard = cur.shard
		}
		if IsSystemShard(tShard) {
			continue
		}
		tKey := fmt.Sprintf("%s#%d", tShard, e.TargetSeq)
		if visited[tKey] {
			continue
		}
		visited[tKey] = true
		if len(ancestors) >= maxAuditPremiseAncestors {
			break
		}
		ancEv, aErr := s.buildAuditAncestorEvidence(ctx, tShard, e.TargetSeq, principal, allowUnanchored)
		if aErr != nil {
			return nil, aErr
		}
		ancestors[tKey] = ancEv
		if len(ancEv.Provenance) > 0 {
			next = append(next, auditBFSNode{shard: ancEv.Shard, seq: ancEv.Seq, prov: ancEv.Provenance})
		}
	}
	return next, nil
}

func (s *Service) populateAuditPremiseAncestors(ctx context.Context, bundle *AuditBundle, principal policy.Principal, allowUnanchored bool) error {
	if bundle == nil || len(bundle.Citations) == 0 {
		return nil
	}
	visited := make(map[string]bool, len(bundle.Citations))
	var queue []auditBFSNode
	for k, ev := range bundle.Citations {
		visited[k] = true
		if len(ev.Provenance) > 0 {
			queue = append(queue, auditBFSNode{shard: ev.Shard, seq: ev.Seq, prov: ev.Provenance})
		}
	}
	ancestors := make(map[string]AuditFragmentEvidence)
	for len(queue) > 0 && len(ancestors) < maxAuditPremiseAncestors {
		cur := queue[0]
		queue = queue[1:]
		next, err := s.enqueueAuditPremiseTargets(ctx, cur, principal, allowUnanchored, visited, ancestors)
		if err != nil {
			return err
		}
		queue = append(queue, next...)
	}
	if len(ancestors) > 0 {
		bundle.PremiseAncestors = ancestors
	}
	return nil
}

func collectReceiptQuotesForRef(rcp *reasoning.Receipt, baseRef reasoning.FragmentRef) []string {
	var quotes []string
	for _, gc := range rcp.GroundedClaims {
		citesRef := false
		for _, cr := range gc.Cites {
			if cr.Shard == baseRef.Shard && cr.Seq == baseRef.Seq {
				citesRef = true
				break
			}
		}
		for _, qr := range gc.Quotes {
			if qr.Shard == baseRef.Shard && qr.Seq == baseRef.Seq {
				citesRef = true
				if q := strings.TrimSpace(qr.Quote); q != "" {
					quotes = append(quotes, q)
				}
			}
		}
		if citesRef {
			if t := strings.TrimSpace(gc.Text); t != "" {
				quotes = append(quotes, t)
			}
		}
	}
	return quotes
}

func matchAtomsAgainstQuotes(atoms []core.AtomicClaim, quotes []string) []int {
	var matched []int
	for i, a := range atoms {
		aLower := strings.ToLower(strings.TrimSpace(a.Text))
		for _, q := range quotes {
			qLower := strings.ToLower(q)
			if qLower != "" && (strings.Contains(aLower, qLower) || strings.Contains(qLower, aLower)) {
				matched = append(matched, i)
				break
			}
		}
	}
	return matched
}

func inferOnlyMeCitedClaimIndices(rcp *reasoning.Receipt, baseRef reasoning.FragmentRef, data []byte) []int {
	if len(data) == 0 {
		return nil
	}
	atoms := core.SegmentAtomicClaims(string(data))
	if len(atoms) == 0 {
		return nil
	}
	if len(atoms) == 1 || rcp == nil {
		return []int{0}
	}
	quotes := collectReceiptQuotesForRef(rcp, baseRef)
	if matched := matchAtomsAgainstQuotes(atoms, quotes); len(matched) > 0 {
		return matched
	}
	out := make([]int, len(atoms))
	for i := range atoms {
		out[i] = i
	}
	return out
}

func (s *Service) buildSnapshotFragmentEvidence(ctx context.Context, shard string, batchN int64, principal policy.Principal) ([]AuditFragmentEvidence, error) {
	frags, err := s.db.ListBatchFragments(shard, batchN)
	if err != nil {
		return nil, err
	}
	if len(frags) == 0 {
		return nil, fmt.Errorf("memory: batch %s#%d has zero fragments for negation snapshot", shard, batchN)
	}
	callerPub := ""
	if s.port != nil {
		callerPub = s.port.IdentityPubHex()
	}
	out := make([]AuditFragmentEvidence, 0, len(frags))
	for _, f := range frags {
		var ctHashHex string
		if len(f.Ciphertext) > 0 {
			ctHashHex = core.ToHex(core.ComputeEH(f.Ciphertext))
		}
		ev := AuditFragmentEvidence{
			Shard:            f.Shard,
			Seq:              f.Seq,
			Level:            f.Level,
			Class:            f.Class,
			Distilled:        f.Distilled,
			HDP:              f.HDP,
			Leaf:             f.Leaf,
			MPERoot:          f.MPERoot,
			ContentSHA256:    f.ContentSHA256,
			CiphertextSHA256: ctHashHex,
			CommitHash:       f.CommitHash,
			TransitionHash:   f.TransitionHash,
			Provenance:       f.Provenance,
		}
		if f.Forgotten {
			return nil, fmt.Errorf("memory: cannot export SPV-complete negation snapshot with shredded fragment %s#%d", f.Shard, f.Seq)
		}
		plain := f.Data
		if len(plain) == 0 && (f.LatticeEpoch > 0 || f.BorgGroup != "") {
			opened, ok := s.openFragmentPlaintext(ctx, f, openPlaintextOpts{principal: principal, callerPub: callerPub})
			if !ok {
				ev.RedactedPlaintext = true
			} else {
				plain = opened
			}
		}
		if !ev.RedactedPlaintext {
			ev.Data = plain
			ev.AcceptedAtoms = s.collectAcceptedFragmentAtoms(f.Shard, f.Seq, plain)
		}
		out = append(out, ev)
	}
	return out, nil
}

func (s *Service) populateAuditNegationSnapshots(
	ctx context.Context,
	bundle *AuditBundle,
	principal policy.Principal,
	opts ExportAuditOptions,
) error {
	if bundle == nil || !receiptUsesNegation(&bundle.Receipt) {
		return nil
	}
	shards := citedUserShardsForReceipt(&bundle.Receipt)
	if len(shards) == 0 {
		return nil
	}
	snapshots := make(map[string][]AuditNegationBatch, len(shards))
	for _, sh := range shards {
		if opts.AutoAnchorLaw {
			if _, aErr := s.AnchorShard(ctx, sh); aErr != nil && !opts.AllowUnanchored {
				return fmt.Errorf("memory: auto-anchor shard %q for negation AuditBundle: %w", sh, aErr)
			}
		}
		unanc, uErr := s.db.ListUnanchored(sh)
		if uErr != nil {
			return uErr
		}
		if len(unanc) > 0 && !opts.AllowUnanchored {
			return fmt.Errorf("memory: closed-world negation AuditBundle requires shard %q to have zero unanchored fragments", sh)
		}
		anchors, aErr := s.db.ListAnchors(sh)
		if aErr != nil {
			return aErr
		}
		if len(anchors) == 0 && !opts.AllowUnanchored {
			return fmt.Errorf("memory: closed-world negation AuditBundle requires anchored shard %q", sh)
		}
		batches := make([]AuditNegationBatch, 0, len(anchors))
		for _, anc := range anchors {
			evs, eErr := s.buildSnapshotFragmentEvidence(ctx, sh, anc.N, principal)
			if eErr != nil {
				return eErr
			}
			batches = append(batches, AuditNegationBatch{
				N:          anc.N,
				RootHex:    anc.RootHex,
				ChainedHex: anc.ChainedHex,
				AnchorBEEF: append([]byte(nil), anc.Beef...),
				Fragments:  evs,
			})
		}
		if len(batches) > 0 {
			snapshots[sh] = batches
		}
	}
	if len(snapshots) > 0 {
		bundle.NegationSnapshots = snapshots
	}
	return nil
}
