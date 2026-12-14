package memory

import (
	"context"
	"encoding/hex"
	"fmt"
	"strings"
	"time"

	"github.com/kryptokrates/nektar-core/contracts"
	"github.com/kryptokrates/nektar-core/core"
	"github.com/kryptokrates/nektar-core/lattice"
	"github.com/kryptokrates/nektar/internal/policy"
	"github.com/kryptokrates/nektar/internal/reasoning"
	"github.com/kryptokrates/nektar-core/store"
	"github.com/kryptokrates/nektar/internal/verifycore"
)

// InstanceDAGOptions configures predicate, class, and context projection for G(I, Psi) (§17).
type InstanceDAGOptions struct {
	Predicates  []string
	ClassFilter string
	ContextTag  string
	KeyRing     *lattice.KeyRing
}

// InstanceDAGVertex aliases verifycore.InstanceDAGVertex so CLI, server, and verifycore.wasm share one schema.
type InstanceDAGVertex = verifycore.InstanceDAGVertex

// InstanceDAGBundle aliases verifycore.InstanceDAGBundle (§17).
type InstanceDAGBundle = verifycore.InstanceDAGBundle

// ComputeInstanceDAGDigest computes H(G'_{A'} || Psi || tau) over the canonical unsigned InstanceDAGBundle (§17).
func ComputeInstanceDAGDigest(b InstanceDAGBundle) ([]byte, error) {
	return verifycore.ComputeInstanceDAGDigest(b)
}

// InstanceDAG extracts the anchored, Cedar-authorized, predicate-filtered AORG subgraph G(I, Psi) (§17)
// with Merkle batch inclusion and MMR accumulator proofs for every selected vertex.
func (s *Service) InstanceDAG(ctx context.Context, shard string, predicates []string) (*InstanceDAGBundle, error) {
	return s.InstanceDAGAuthorized(ctx, shard, predicates, ownerPrincipal())
}

// InstanceDAGAuthorized enforces Cedar + PolicyDAG read authorization and strict upward premise closure when projecting G(I, Psi) (§17).
func (s *Service) InstanceDAGAuthorized(
	ctx context.Context,
	shard string,
	predicates []string,
	principal policy.Principal,
) (*InstanceDAGBundle, error) {
	return s.InstanceDAGWithOptions(ctx, shard, InstanceDAGOptions{Predicates: predicates}, principal)
}

// InstanceDAGWithOptions projects G(I, Psi) with optional class/context scoping, strict upward premise closure,
// and agent signature sigma_{A'} = Sign_{sk_{A'}}(H(G'_{A'} || Psi || tau)) (§17).
func (s *Service) InstanceDAGWithOptions(
	ctx context.Context,
	shard string,
	opts InstanceDAGOptions,
	principal policy.Principal,
) (*InstanceDAGBundle, error) {
	if err := ValidateShardName(shard, false); err != nil {
		return nil, err
	}
	if principal.ID == "" {
		principal = ownerPrincipal()
	}
	predFilter := make(map[string]bool, len(opts.Predicates))
	var normPreds []string
	for _, p := range opts.Predicates {
		clean := strings.TrimSpace(p)
		if clean != "" && !predFilter[clean] {
			predFilter[clean] = true
			normPreds = append(normPreds, clean)
		}
	}

	anchors, err := s.db.ListAnchors(shard)
	if err != nil {
		return nil, err
	}
	if len(anchors) == 0 {
		out := &InstanceDAGBundle{
			Shard:       shard,
			Predicates:  normPreds,
			ClassFilter: strings.TrimSpace(opts.ClassFilter),
			ContextTag:  strings.TrimSpace(opts.ContextTag),
			Timestamp:   time.Now().Unix(),
		}
		_ = s.signInstanceDAGBundle(ctx, out)
		return out, nil
	}
	anchorByN := make(map[int64]store.BatchAnchor, len(anchors))
	batchRoots := make([][]byte, 0, len(anchors))
	for _, a := range anchors {
		anchorByN[a.N] = a
		rb, dErr := hex.DecodeString(a.RootHex)
		if dErr != nil || len(rb) != 32 {
			return nil, fmt.Errorf("memory: invalid batch root hex at %s#%d", shard, a.N)
		}
		batchRoots = append(batchRoots, rb)
	}
	mmr, err := core.NewMMR(batchRoots)
	if err != nil {
		return nil, err
	}
	headMMRHex := core.ToHex(mmr.Root())

	records, err := s.db.ListFragments(shard)
	if err != nil {
		return nil, err
	}
	sup := s.CollectSupersededSeqs(shard)
	recBySeq := make(map[int64]store.FragmentRecord, len(records))
	for _, r := range records {
		recBySeq[r.Seq] = r
	}

	selected, atomsBySeq := s.selectInstanceDAGSeqs(ctx, shard, records, sup, predFilter, opts, principal)
	s.expandInstanceDAGAncestors(shard, recBySeq, sup, principal, selected)
	s.pruneUnauthorizedDerivedVertices(shard, principal, selected)

	batchLeavesCache := make(map[int64][][]byte)
	var vertices []InstanceDAGVertex
	var edges []LineageGraphEdge
	for _, r := range records {
		if !selected[r.Seq] || r.BatchN < 0 {
			continue
		}
		v, vEdges, bErr := s.buildInstanceDAGVertex(shard, r, anchorByN, mmr, batchLeavesCache, atomsBySeq[r.Seq], selected)
		if bErr != nil {
			return nil, bErr
		}
		vertices = append(vertices, v)
		edges = append(edges, vEdges...)
	}
	out := &InstanceDAGBundle{
		Shard:       shard,
		Predicates:  normPreds,
		ClassFilter: strings.TrimSpace(opts.ClassFilter),
		ContextTag:  strings.TrimSpace(opts.ContextTag),
		ScopedRules: s.collectScopedInstanceRules(ctx, shard, records, predFilter, openPlaintextOpts{principal: principal, callerPub: s.port.IdentityPubHex(), keyRing: opts.KeyRing}),
		HeadMMRRoot: headMMRHex,
		BatchCount:  len(anchors),
		Timestamp:   time.Now().Unix(),
		Vertices:    vertices,
		Edges:       edges,
	}
	if err := s.signInstanceDAGBundle(ctx, out); err != nil {
		return nil, err
	}
	return out, nil
}

func (s *Service) signInstanceDAGBundle(ctx context.Context, out *InstanceDAGBundle) error {
	if out == nil || s == nil || s.port == nil {
		return nil
	}
	pub, _ := s.port.SigningPubKey(ctx)
	if pub == nil {
		return nil
	}
	dig, err := ComputeInstanceDAGDigest(*out)
	if err != nil {
		return err
	}
	sig, err := s.port.SignDigest(ctx, dig)
	if err != nil {
		return err
	}
	out.BundleDigest = core.ToHex(dig)
	out.IssuerPub = hex.EncodeToString(pub.Compressed())
	out.IssuerSig = hex.EncodeToString(sig)
	return nil
}

func (s *Service) collectScopedInstanceRules(
	ctx context.Context,
	shard string,
	records []store.FragmentRecord,
	predFilter map[string]bool,
	openOpts openPlaintextOpts,
) []string {
	var rawRules []string
	for _, cr := range s.CommittedRules() {
		if rt := strings.TrimSpace(cr.RuleText); rt != "" {
			rawRules = append(rawRules, rt)
		}
	}
	for _, r := range records {
		if r.Forgotten || !strings.EqualFold(strings.TrimSpace(r.Class), ClassLawBookRule) {
			continue
		}
		if pt, ok := s.openFragmentPlaintext(ctx, r, openOpts); ok {
			rawRules = append(rawRules, splitNonEmptyRuleClauses(string(pt))...)
		}
	}
	if len(rawRules) == 0 {
		return nil
	}
	seen := make(map[string]bool, len(rawRules))
	var out []string
	for _, rt := range rawRules {
		if seen[rt] {
			continue
		}
		if len(predFilter) == 0 {
			seen[rt] = true
			out = append(out, rt)
			continue
		}
		for p := range predFilter {
			if strings.Contains(rt, p+"(") {
				seen[rt] = true
				out = append(out, rt)
				break
			}
		}
	}
	return out
}

func matchesInstanceContextTag(r store.FragmentRecord, pt string, ctxTag string) bool {
	tag := strings.ToLower(strings.TrimSpace(ctxTag))
	if tag == "" {
		return true
	}
	if strings.Contains(strings.ToLower(r.Path), tag) || strings.EqualFold(r.Class, tag) {
		return true
	}
	if len(r.Provenance) > 0 {
		if prov, err := core.ParseProvenance(r.Provenance); err == nil && prov.Modality != nil {
			if strings.Contains(strings.ToLower(prov.Modality.Kind), tag) || strings.Contains(strings.ToLower(prov.Modality.Qualifier), tag) {
				return true
			}
		}
	}
	return strings.Contains(strings.ToLower(pt), tag)
}

func (s *Service) selectInstanceDAGSeqs(
	ctx context.Context,
	shard string,
	records []store.FragmentRecord,
	sup map[int64]int64,
	predFilter map[string]bool,
	opts InstanceDAGOptions,
	principal policy.Principal,
) (map[int64]bool, map[int64][]string) {
	classFilter := strings.TrimSpace(opts.ClassFilter)
	ctxTag := strings.TrimSpace(opts.ContextTag)
	selected := make(map[int64]bool)
	atomsBySeq := make(map[int64][]string)
	openOpts := openPlaintextOpts{principal: principal, callerPub: s.port.IdentityPubHex(), keyRing: opts.KeyRing}
	spvMemos := make(map[int64]*contracts.AnchorBatchMemo)
	for _, r := range records {
		if r.Forgotten || r.BatchN < 0 || sup[r.Seq] > 0 {
			continue
		}
		if classFilter != "" && !strings.EqualFold(r.Class, classFilter) {
			continue
		}
		if contra, _ := s.HasUnresolvedContradiction(shard, r.Seq); contra {
			continue
		}
		if !s.authorizeRecallRecord("", principal, "read", r) {
			s.logAccessEvent(ctx, "read", shard, r.Seq, principal, false)
			continue
		}
		if !verifyStoredFragmentLeaf(r) {
			continue
		}
		// Paper §6 & §13 Verify-Before-Decrypt: anchored InstanceDAG vertices MUST pass SPV before opening plaintext.
		_, vr, nextMemo, pErr := s.proveWithMemo(ctx, r.Shard, r.Seq, ownerPrincipal(), spvMemos[r.BatchN])
		if nextMemo != nil {
			spvMemos[r.BatchN] = nextMemo
		}
		if pErr != nil || vr == nil || !vr.OK || !vr.Settled {
			continue
		}
		pt, ok := s.openFragmentPlaintext(ctx, r, openOpts)
		if !ok {
			continue
		}
		if !matchesInstanceContextTag(r, string(pt), ctxTag) {
			continue
		}
		s.logAccessEvent(ctx, "read", shard, r.Seq, principal, true)
		matched := extractMatchingInstanceAtoms(string(pt), predFilter)
		if len(predFilter) > 0 && len(matched) == 0 {
			continue
		}
		selected[r.Seq] = true
		atomsBySeq[r.Seq] = matched
	}
	return selected, atomsBySeq
}

func extractMatchingInstanceAtoms(text string, predFilter map[string]bool) []string {
	var out []string
	seen := make(map[string]bool)
	checkAtomStr := func(str string) {
		open := strings.IndexByte(str, '(')
		if open <= 0 {
			return
		}
		pred := strings.TrimSpace(str[:open])
		if len(predFilter) > 0 && !predFilter[pred] {
			return
		}
		if !seen[str] {
			seen[str] = true
			out = append(out, str)
		}
	}
	for _, a := range extractStrictGroundAtomsFromPayload([]byte(text)) {
		checkAtomStr(a)
	}
	for line := range strings.SplitSeq(text, "\n") {
		if atom, okA := reasoning.ParseGroundFact(line); okA {
			checkAtomStr(atom.String())
		} else if tr, okT := reasoning.ParseNTripleLine(line); okT {
			if atoms, aErr := tr.ToMangleAtoms(); aErr == nil {
				for _, as := range atoms {
					if parsed, okP := reasoning.ParseGroundFact(as); okP {
						checkAtomStr(parsed.String())
					}
				}
			}
		}
	}
	return out
}

func (s *Service) expandInstanceDAGAncestors(
	shard string,
	recBySeq map[int64]store.FragmentRecord,
	sup map[int64]int64,
	principal policy.Principal,
	selected map[int64]bool,
) {
	var queue []int64
	for sq := range selected {
		queue = append(queue, sq)
	}
	for len(queue) > 0 {
		cur := queue[0]
		queue = queue[1:]
		for _, e := range s.loadFragmentRefines(shard, cur) {
			if (e.TargetShard != "" && e.TargetShard != shard) || e.TargetSeq <= 0 || selected[e.TargetSeq] {
				continue
			}
			anc, ok := recBySeq[e.TargetSeq]
			if !ok || anc.Forgotten || anc.BatchN < 0 || sup[anc.Seq] > 0 {
				continue
			}
			if !s.authorizeRecallRecord("", principal, "read", anc) {
				continue
			}
			selected[anc.Seq] = true
			queue = append(queue, anc.Seq)
		}
	}
}

// pruneUnauthorizedDerivedVertices enforces §17 upward premise closure: if a selected vertex v_j derives
// from or refines any premise v_i (same-shard or cross-shard) for which principal lacks read clearance,
// v_j (and any vertex transitively derived from v_j) is evicted from selected!
func (s *Service) pruneUnauthorizedDerivedVertices(
	shard string,
	principal policy.Principal,
	selected map[int64]bool,
) {
	if isOperatorPrincipal(principal) || len(selected) == 0 {
		return
	}
	for changed := true; changed; {
		changed = false
		for seq := range selected {
			if s.hasUnauthorizedPremise(shard, seq, principal, selected) {
				delete(selected, seq)
				changed = true
			}
		}
	}
}

func (s *Service) hasUnauthorizedPremise(shard string, seq int64, principal policy.Principal, selected map[int64]bool) bool {
	for _, e := range s.loadFragmentRefines(shard, seq) {
		if e.Kind == core.RefinementSupersedes || e.Kind == core.RefinementContradicts || e.TargetSeq <= 0 {
			continue
		}
		tShard := strings.TrimSpace(e.TargetShard)
		if tShard == "" {
			tShard = shard
		}
		if IsSystemShard(tShard) {
			continue
		}
		if tShard == shard && !selected[e.TargetSeq] {
			return true
		}
		tgt, err := s.db.GetFragment(tShard, e.TargetSeq)
		if err != nil || tgt.Forgotten || !s.authorizeRecallRecord("", principal, "read", tgt) {
			return true
		}
	}
	return false
}

func (s *Service) buildInstanceDAGVertex(
	shard string,
	r store.FragmentRecord,
	anchorByN map[int64]store.BatchAnchor,
	mmr *core.MMR,
	batchLeavesCache map[int64][][]byte,
	matchedAtoms []string,
	selected map[int64]bool,
) (InstanceDAGVertex, []LineageGraphEdge, error) {
	anc, ok := anchorByN[r.BatchN]
	if !ok {
		return InstanceDAGVertex{}, nil, fmt.Errorf("memory: missing anchor %s#%d", shard, r.BatchN)
	}
	leaves, okL := batchLeavesCache[r.BatchN]
	if !okL {
		lh, lErr := s.db.ListBatchLeafHashes(shard, r.BatchN)
		if lErr != nil {
			return InstanceDAGVertex{}, nil, lErr
		}
		leaves = make([][]byte, len(lh))
		for i, hx := range lh {
			b, dErr := hex.DecodeString(hx)
			if dErr != nil {
				return InstanceDAGVertex{}, nil, dErr
			}
			leaves[i] = b
		}
		batchLeavesCache[r.BatchN] = leaves
	}
	mp, err := core.ComputeMerkleProof(leaves, r.LeafIndex)
	if err != nil {
		return InstanceDAGVertex{}, nil, err
	}
	mmrProof, err := mmr.ProveInclusion(uint64(r.BatchN))
	if err != nil {
		return InstanceDAGVertex{}, nil, err
	}
	refines := s.loadFragmentRefines(shard, r.Seq)
	var vEdges []LineageGraphEdge
	for _, e := range refines {
		tShard := e.TargetShard
		if tShard == "" {
			tShard = shard
		}
		if tShard == shard && selected[e.TargetSeq] {
			vEdges = append(vEdges, LineageGraphEdge{
				FromShard:       shard,
				FromSeq:         r.Seq,
				SourceClaim:     e.SourceClaim,
				ToShard:         tShard,
				ToSeq:           e.TargetSeq,
				TargetClaim:     e.TargetClaim,
				Kind:            e.Kind,
				Reason:          e.Reason,
				TargetHDP:       e.TargetHDP,
				TargetLeaf:      e.TargetLeaf,
				TargetClaimHash: e.TargetClaimHash,
				Verified:        true,
			})
		}
	}
	return InstanceDAGVertex{
		Shard:         shard,
		Seq:           r.Seq,
		AORGKind:      core.ClassifyAORGKind(refines),
		HDP:           r.HDP,
		Leaf:          r.Leaf,
		BatchN:        r.BatchN,
		BatchSize:     anc.Size,
		BatchRoot:     anc.RootHex,
		AnchorTxID:    anc.TxID,
		MatchedAtoms:  matchedAtoms,
		Refines:       refines,
		BatchProof:    mp,
		BatchMMRProof: mmrProof,
	}, vEdges, nil
}

// VerifyInstanceDAG delegates to verifycore.VerifyInstanceDAG (§17).
func VerifyInstanceDAG(bundle *InstanceDAGBundle) error {
	return verifycore.VerifyInstanceDAG(bundle)
}

// VerifyInstanceDAGSigned delegates to verifycore.VerifyInstanceDAGSigned (§17).
func VerifyInstanceDAGSigned(bundle *InstanceDAGBundle) error {
	return verifycore.VerifyInstanceDAGSigned(bundle)
}

// VerifyInstanceDAGSignature delegates to verifycore.VerifyInstanceDAGSignature (§17).
func VerifyInstanceDAGSignature(bundle *InstanceDAGBundle) error {
	return verifycore.VerifyInstanceDAGSignature(bundle)
}
