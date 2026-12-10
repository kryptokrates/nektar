package memory

import (
	"context"
	"runtime"
	"strings"

	"github.com/sourcegraph/conc/pool"

	"github.com/kryptokrates/nektar/internal/core"
	"github.com/kryptokrates/nektar/internal/store"
)

type preparedRememberItem struct {
	in              RememberInput
	branch          string
	normPath        string
	deltaHash       string
	resolvedRefines []core.RefinementEdge
	txParams        rememberTxParams
}

func (s *Service) prepareRememberItem(ctx context.Context, in RememberInput) (*preparedRememberItem, error) {
	if err := s.expandRememberAORGInputs(ctx, &in); err != nil {
		return nil, err
	}
	branch, normPath, err := s.validateAndAuthorizeRemember(&in)
	if err != nil {
		return nil, err
	}
	deltaHash := s.maybeAttachPathDelta(ctx, &in, normPath)
	resolvedRefines, err := s.resolveRememberRefinements(in)
	if err != nil {
		return nil, err
	}
	if err := s.enforcePremiseLevelFloor(&in, resolvedRefines); err != nil {
		return nil, err
	}
	txParams, err := s.buildRememberTxParams(ctx, in, branch, normPath, resolvedRefines)
	if err != nil {
		return nil, err
	}
	return &preparedRememberItem{
		in:              in,
		branch:          branch,
		normPath:        normPath,
		deltaHash:       deltaHash,
		resolvedRefines: resolvedRefines,
		txParams:        txParams,
	}, nil
}

func (s *Service) finalizeRememberOutcome(ctx context.Context, prep *preparedRememberItem, out rememberTxOutcome, skipAnchor bool) (*RememberResult, error) {
	in := prep.in
	var impacted []string
	var cascaded []CascadeEvent
	if !out.dedup {
		if strings.TrimSpace(in.DerivedQuestion) != "" {
			s.saveDerivedQuestionMeta(out.stored.Shard, out.stored.Seq, in.DerivedQuestion)
		}
		s.indexFragmentEmbeddingBestEffort(ctx, out.stored, string(prep.txParams.data))
		impacted = s.notifyRememberCommitAndSupersessions(ctx, in, out.stored, prep.resolvedRefines, prep.txParams.graph.edgesRoot, prep.txParams.now)
		cascaded = s.cascadeSupersessions(ctx, in, out.stored, string(prep.txParams.data), prep.resolvedRefines, prep.txParams.now)
		s.dispatchOutboundCascadeForSupersession(ctx, in, out.stored, string(prep.txParams.data), prep.resolvedRefines, prep.txParams.now)
	}

	var anchorTxID string
	if !skipAnchor {
		if in.AutoAnchor {
			a, aErr := s.AnchorShard(ctx, in.Shard)
			if aErr != nil {
				return nil, aErr
			}
			if a != nil {
				anchorTxID = a.TxID
			}
		} else if !out.dedup {
			s.notifyRemember(in.Shard)
		}
	}

	return &RememberResult{
		Shard:               out.stored.Shard,
		Branch:              prep.branch,
		Path:                out.finalPath,
		Seq:                 out.stored.Seq,
		AORGKind:            core.ClassifyAORGKind(prep.resolvedRefines),
		Claims:              attachShardSeqEvidenceRefs(out.stored.Shard, out.stored.Seq, prep.txParams.claims),
		HDP:                 out.stored.HDP,
		Leaf:                out.stored.Leaf,
		MPERoot:             out.stored.MPERoot,
		CommitHash:          out.commitHash,
		TreeHash:            out.treeHash,
		TransitionHash:      out.transitionHash,
		DeltaPatchHash:      prep.deltaHash,
		StateQ:              out.stateQHex,
		ChirpURL:            out.stored.ChirpURL,
		Encrypted:           out.stored.BorgGroup != "" || out.stored.LatticeEpoch > 0,
		Public:              out.stored.Public,
		Distilled:           out.stored.Distilled,
		LatticeEpoch:        out.stored.LatticeEpoch,
		BorgGroup:           out.stored.BorgGroup,
		BorgEpoch:           out.stored.BorgEpoch,
		Refines:             prep.resolvedRefines,
		PremiseStoreRoot:    s.ComputePremiseStoreRoot(out.stored.Shard, prep.resolvedRefines),
		CascadedDerivations: cascaded,
		Dedup:               out.dedup,
		AnchorTxID:          anchorTxID,
		ImpactedReceipts:    impacted,
		OntologyID:          prep.txParams.rec.OntologyID,
		EdgesRoot:           prep.txParams.graph.edgesRoot,
		Extraction:          prep.txParams.graph.extractionRes,
		NMU:                 prep.txParams.computedNMU,
	}, nil
}

// RememberBatch prepares multiple fragments in parallel across CPU cores via sourcegraph/conc
// (scrubbing, NLP claim extraction, MPE Merkle trees, CLKA AEAD encryption) and commits them in
// one atomic SQLite RunRepoTx per target Memory.
func (s *Service) RememberBatch(ctx context.Context, inputs []RememberInput) ([]*RememberResult, error) {
	if len(inputs) == 0 {
		return nil, nil
	}
	if len(inputs) == 1 {
		res, err := s.Remember(ctx, inputs[0])
		if err != nil {
			return nil, err
		}
		return []*RememberResult{res}, nil
	}
	s.TouchActivity()

	workers := max(2, runtime.GOMAXPROCS(0))
	prepPool := pool.NewWithResults[*preparedRememberItem]().WithContext(ctx).WithCancelOnError().WithMaxGoroutines(workers)
	for i := range inputs {
		inCopy := inputs[i]
		prepPool.Go(func(pCtx context.Context) (*preparedRememberItem, error) {
			return s.prepareRememberItem(pCtx, inCopy)
		})
	}
	prepared, err := prepPool.Wait()
	if err != nil {
		return nil, err
	}

	return s.commitPreparedBatchByShard(ctx, prepared)
}

func (s *Service) commitPreparedBatchByShard(ctx context.Context, prepared []*preparedRememberItem) ([]*RememberResult, error) {
	type indexedItem struct {
		idx  int
		prep *preparedRememberItem
	}
	var shardOrder []string
	byShard := make(map[string][]indexedItem)
	for i, p := range prepared {
		sh := p.in.Shard
		if _, seen := byShard[sh]; !seen {
			shardOrder = append(shardOrder, sh)
		}
		byShard[sh] = append(byShard[sh], indexedItem{idx: i, prep: p})
	}

	results := make([]*RememberResult, len(prepared))
	for _, sh := range shardOrder {
		group := byShard[sh]
		outcomes := make([]rememberTxOutcome, len(group))
		unlock := s.lockShard(sh)
		txErr := s.db.RunRepoTx(func(rtx *store.RepoTx) error {
			for i, g := range group {
				out, pErr := s.persistRememberTx(ctx, rtx, g.prep.txParams)
				if pErr != nil {
					return pErr
				}
				outcomes[i] = out
			}
			return nil
		})
		unlock()
		if txErr != nil {
			return nil, txErr
		}

		wantAnchor := false
		wroteAny := false
		for i, g := range group {
			if g.prep.in.AutoAnchor {
				wantAnchor = true
			}
			if !outcomes[i].dedup {
				wroteAny = true
			}
			res, fErr := s.finalizeRememberOutcome(ctx, g.prep, outcomes[i], true)
			if fErr != nil {
				return nil, fErr
			}
			results[g.idx] = res
		}
		if wantAnchor {
			a, aErr := s.AnchorShard(ctx, sh)
			if aErr != nil {
				return nil, aErr
			}
			if a != nil {
				for _, g := range group {
					results[g.idx].AnchorTxID = a.TxID
				}
			}
		} else if wroteAny {
			s.notifyRemember(sh)
		}
	}
	return results, nil
}

// FlushAsyncWorkers waits for all in-flight asynchronous supersession/cascade hooks to complete,
// returning early only if ctx is cancelled.
func (s *Service) FlushAsyncWorkers(ctx context.Context) error {
	if s == nil {
		return nil
	}
	done := make(chan struct{})
	go func() {
		s.hookWG.Wait()
		close(done)
	}()
	select {
	case <-done:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}
