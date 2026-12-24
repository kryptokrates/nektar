package judge

import (
	"context"
	"fmt"
	"strings"

	"github.com/kryptokrates/nektar-core/core"
	"github.com/kryptokrates/nektar/internal/policy"
	"github.com/kryptokrates/nektar/internal/reasoning"

	"github.com/kryptokrates/nektar-core/protocol"
)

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
		RecordClass:      f.RecordClass,
		Level:            f.Level,
		Public:           f.Public,
		Tainted:          f.Tainted,
		Class:            f.Class,
		Distilled:        f.Distilled,
		DeltaPatchHash:   f.DeltaPatchHash,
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

func matchAtomsAgainstQuotes(atoms []protocol.AtomicClaim, quotes []string) []int {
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
	atoms := protocol.SegmentAtomicClaims(string(data))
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
			RecordClass:      f.RecordClass,
			Level:            f.Level,
			Public:           f.Public,
			Tainted:          f.Tainted,
			Class:            f.Class,
			Distilled:        f.Distilled,
			DeltaPatchHash:   f.DeltaPatchHash,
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
