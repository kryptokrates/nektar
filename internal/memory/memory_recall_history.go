package memory

import (
	"context"
	"fmt"
	"sort"
	"strings"

	"github.com/kryptokrates/nektar/internal/memrepo"
	"github.com/kryptokrates/nektar/internal/policy"
	"github.com/kryptokrates/nektar/internal/store"
	"github.com/kryptokrates/nektar/internal/vector"
)

func (s *Service) resolveCommitAnchorState(shard, anchorTxID string) string {
	if anchorTxID == "" {
		return "unanchored"
	}
	if anchors, aErr := s.db.ListAnchorSummaries(shard); aErr == nil {
		for _, a := range anchors {
			if a.TxID == anchorTxID && a.Settled {
				return "mined"
			}
		}
	}
	return "broadcast"
}

func resolveEntryLevelAndClass(e memrepo.TreeEntry, b memrepo.BlobObject) (int, string) {
	lvl := max(b.Level, e.Level)
	cls := e.Class
	if cls == "" {
		cls = b.Class
	}
	if cls == "" {
		cls = "repo"
	}
	return lvl, cls
}

// recallAtCommit performs epistemic time-travel recall against the immutable TreeObject & Blobs
// at in.AtCommit (commit SHA/prefix or tag) or in.Branch, enforcing Cedar authorization and CLKA/Borg decryption.
func (s *Service) recallAtCommit(ctx context.Context, in RecallInput) ([]RecalledFragment, error) {
	ref := strings.TrimSpace(in.AtCommit)
	if ref == "" {
		ref = strings.TrimSpace(in.Branch)
	}
	c, tr, blobs, err := s.RepoTree(ctx, in.Shard, in.Branch, ref)
	if err != nil || c == nil || tr == nil {
		return nil, err
	}
	// Paper §6 & §13 Verify-Before-Decrypt on historical commit recall:
	// unanchored commits are skipped unless AllowUnanchoredDraft is explicitly set;
	// anchored commits MUST verify against their persisted NektarAnchor batch before decrypting blobs.
	if c.AnchorN < 0 && strings.TrimSpace(c.AnchorTxID) == "" {
		if !in.AllowUnanchoredDraft {
			return nil, nil
		}
	} else if !s.verifyAnchoredCommitSPV(ctx, in.Shard, *c, in.AllowUnanchoredDraft) {
		return nil, nil
	}
	principal := in.Principal
	if principal.ID == "" {
		principal = policy.Principal{Type: "Agent", ID: "owner", Level: 100}
	}
	action := strings.TrimSpace(in.Action)
	if action == "" {
		action = "read"
	}
	callerPub := in.CallerPub
	if callerPub == "" && !in.DisallowBorg {
		callerPub = s.port.IdentityPubHex()
	}
	s.mu.RLock()
	polText := s.policyText
	s.mu.RUnlock()

	qLower := strings.ToLower(strings.TrimSpace(in.Query))
	anchorState := s.resolveCommitAnchorState(in.Shard, c.AnchorTxID)
	openOpts := openPlaintextOpts{
		principal:       principal,
		callerPub:       callerPub,
		clearance:       in.Clearance,
		disallowBorg:    in.DisallowBorg,
		disallowPrivate: in.DisallowPrivate,
	}

	fragByBlob := make(map[string]store.FragmentRecord)
	if frags, fErr := s.db.ListFragments(in.Shard); fErr == nil {
		for _, f := range frags {
			if !f.Forgotten && f.BlobHash != "" {
				if _, exists := fragByBlob[f.BlobHash]; !exists {
					fragByBlob[f.BlobHash] = f
				}
			}
		}
	}
	commitMaxSeq := c.Seq
	for _, e := range tr.Entries {
		if matched, okF := fragByBlob[e.BlobHash]; okF && matched.Seq > commitMaxSeq {
			commitMaxSeq = matched.Seq
		}
	}

	out := make([]RecalledFragment, 0, len(tr.Entries))
	for idx, e := range tr.Entries {
		b, ok := blobs[e.BlobHash]
		if !ok || b.Forgotten {
			continue
		}
		matched, hasFrag := fragByBlob[e.BlobHash]
		var val FragmentValidity
		if hasFrag {
			val = s.EvaluateFragmentValidityUpTo(in.Shard, matched.Seq, commitMaxSeq, c.Timestamp)
			if !in.IncludeSuperseded && val.FragmentInvalid() {
				continue
			}
		}
		lvl, cls := resolveEntryLevelAndClass(e, b)
		dec, aErr := policy.Authorize(polText, principal, action, policy.Resource{
			Type:  "Fragment",
			ID:    fmt.Sprintf("%s@%s:%s", in.Shard, c.CommitHash[:min(7, len(c.CommitHash))], e.Path),
			Level: int64(lvl),
			Shard: in.Shard,
			Class: cls,
		})
		if aErr != nil || !dec.Allow {
			s.logAccessEvent(ctx, action, in.Shard, int64(idx+1), principal, false)
			continue
		}
		plaintext, opened := s.openBlobPlaintext(ctx, b, openOpts)
		if !opened {
			if b.Encrypted || b.ChirpURL == "" {
				continue
			}
			plaintext = []byte(fmt.Sprintf("[chirp:%s %d bytes]", b.ChirpURL, b.Size))
		}
		txt := string(plaintext)
		seq := int64(idx + 1)
		hdp := b.ContentSHA256
		leaf := c.FragmentLeaf
		var histClaims []RecalledClaim
		if hasFrag {
			seq = matched.Seq
			hdp = matched.HDP
			leaf = matched.Leaf
			histClaims = s.buildRecalledClaims(matched, plaintext, val)
			txt = projectActiveRecalledText(txt, histClaims, val, in.IncludeSuperseded)
		}
		if len(histClaims) == 0 {
			histClaims = buildHistoricalRecalledClaims(txt)
			for ci := range histClaims {
				if histClaims[ci].Assertion != nil {
					cp := *histClaims[ci].Assertion
					cp.EvidenceRef = fmt.Sprintf("%s#%d#%d", in.Shard, seq, histClaims[ci].Index)
					histClaims[ci].Assertion = &cp
				}
			}
		}
		entryAnchorTxID := c.AnchorTxID
		entryAnchorState := anchorState
		if hasFrag && matched.AnchorTxID != "" && entryAnchorTxID == "" {
			entryAnchorTxID = matched.AnchorTxID
			entryAnchorState = s.resolveCommitAnchorState(in.Shard, entryAnchorTxID)
		}
		out = append(out, RecalledFragment{
			Shard:        in.Shard,
			Seq:          seq,
			AORGKind:     "episode",
			Claims:       histClaims,
			Path:         e.Path,
			CommitHash:   c.CommitHash,
			Text:         txt,
			HDP:          hdp,
			Leaf:         leaf,
			Level:        lvl,
			Class:        cls,
			Public:       !b.Encrypted,
			LatticeEpoch: b.LatticeEpoch,
			BorgGroup:    b.BorgGroup,
			BorgEpoch:    b.BorgEpoch,
			AnchorTxID:   entryAnchorTxID,
			AnchorState:  entryAnchorState,
			CreatedAt:    c.Timestamp,
		})
		s.logAccessEvent(ctx, action, in.Shard, int64(idx+1), principal, true)
		if qLower == "" && in.Limit > 0 && len(out) >= in.Limit {
			break
		}
	}
	if qLower != "" {
		return s.rankHistoricalRecallCandidates(ctx, in, out), nil
	}
	return out, nil
}

func (s *Service) scoreHistoricalCandidateVectors(
	ctx context.Context,
	in RecallInput,
	candidates []RecalledFragment,
) (map[store.FragmentCoord]int, map[store.FragmentCoord]float64) {
	if s == nil || s.db == nil || in.DeterministicLexicalOnly || len(candidates) == 0 {
		return nil, nil
	}
	emb, modelID := s.activeEmbedderAndModel()
	if emb == nil || modelID == "" {
		return nil, nil
	}
	queryVec := s.embedQueryCached(ctx, emb, in.Query)
	qUnit := vector.NormalizeL2(queryVec)
	if len(qUnit) == 0 {
		return nil, nil
	}
	minCos := float32(minSemanticCosine)
	if isNeuralModelID(modelID) {
		minCos = float32(minNeuralCosine)
	}
	allowPriv := !in.DisallowPrivate && !in.DisallowBorg
	type scoredHistVec struct {
		coord store.FragmentCoord
		score float32
	}
	var hits []scoredHistVec
	for _, it := range candidates {
		if it.Seq <= 0 {
			continue
		}
		row, ok, err := s.db.GetFragmentEmbedding(it.Shard, it.Seq, modelID)
		if err != nil || !ok || len(row.VecBlob) == 0 {
			continue
		}
		plainBlob, isPriv, _, openOK := s.openStoredVectorBlob(ctx, it.Shard, row.VecBlob)
		if !openOK || (isPriv && !allowPriv) {
			continue
		}
		sim, simOK := vector.CosineFloat32Int8(qUnit, plainBlob)
		if !simOK || sim < minCos {
			continue
		}
		hits = append(hits, scoredHistVec{
			coord: store.FragmentCoord{Shard: it.Shard, Seq: it.Seq},
			score: sim,
		})
	}
	if len(hits) == 0 {
		return nil, nil
	}
	sort.SliceStable(hits, func(i, j int) bool {
		if hits[i].score != hits[j].score {
			return hits[i].score > hits[j].score
		}
		return hits[i].coord.Seq > hits[j].coord.Seq
	})
	ranks := make(map[store.FragmentCoord]int, len(hits))
	sims := make(map[store.FragmentCoord]float64, len(hits))
	for i, h := range hits {
		ranks[h.coord] = i
		sims[h.coord] = float64(h.score)
	}
	return ranks, sims
}

func (s *Service) rankHistoricalRecallCandidates(
	ctx context.Context,
	in RecallInput,
	candidates []RecalledFragment,
) []RecalledFragment {
	if len(candidates) == 0 {
		return nil
	}
	qLower := strings.ToLower(strings.TrimSpace(in.Query))
	byCoord := make(map[store.FragmentCoord]RecalledFragment, len(candidates))
	coords := make([]store.FragmentCoord, 0, len(candidates))
	texts := make([]string, 0, len(candidates))
	subHits := make(map[store.FragmentCoord]bool)
	for _, it := range candidates {
		c := store.FragmentCoord{Shard: it.Shard, Seq: it.Seq}
		if _, dup := byCoord[c]; dup {
			continue
		}
		byCoord[c] = it
		coords = append(coords, c)
		texts = append(texts, composeEmbeddingText(it.Path, it.Class, it.Text))
		if qLower != "" && (strings.Contains(strings.ToLower(it.Text), qLower) || strings.Contains(strings.ToLower(it.Path), qLower)) {
			subHits[c] = true
		}
	}
	bm25Scores := scoreBM25Batch(in.Query, texts)
	lexRanks := buildLexicalRankMap(coords, bm25Scores, nil)
	vecRanks, vecSims := s.scoreHistoricalCandidateVectors(ctx, in, candidates)

	fused := fuseHybridRRF(rrfFusionInput{
		coords:   coords,
		lexRanks: lexRanks,
		vecRanks: vecRanks,
		subHits:  subHits,
	})
	if len(fused) == 0 {
		return nil
	}
	if in.Limit > 0 && len(fused) > in.Limit {
		fused = fused[:in.Limit]
	}
	ranked := make([]RecalledFragment, 0, len(fused))
	for _, f := range fused {
		it := byCoord[f.Coord]
		it.Score = f.Score
		it.VectorScore = vecSims[f.Coord]
		it.MatchMode = f.MatchMode
		ranked = append(ranked, it)
	}
	return ranked
}

func (s *Service) verifyAnchoredCommitSPV(ctx context.Context, shard string, c memrepo.CommitObject, allowUnanchoredDraft bool) bool {
	if strings.TrimSpace(c.FragmentLeaf) == "" || c.AnchorN < 0 {
		return false
	}
	frags, err := s.db.ListFragments(shard)
	if err != nil {
		return false
	}
	for _, f := range frags {
		if f.BatchN == c.AnchorN && strings.EqualFold(f.Leaf, c.FragmentLeaf) {
			_, vr, _, pErr := s.proveWithMemo(ctx, shard, f.Seq, ownerPrincipal(), nil)
			if pErr != nil || vr == nil {
				return false
			}
			if vr.OK {
				return true
			}
			if vr.Reason == "Unsettled" || vr.Reason == "InsufficientDepth" || vr.Reason == "TrackerUnavailable" {
				return vr.AncestryVerified || allowUnanchoredDraft
			}
			return false
		}
	}
	return false
}
