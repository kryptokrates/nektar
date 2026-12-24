package judge

import (
	"encoding/json"
	"fmt"

	"github.com/kryptokrates/nektar-core/protocol"
)

const kvIssuerTransparencyHead = "judge:issuer_transparency_head:v1"

// IssuerTransparencyHead tracks the node-global monotonic issuance counter and rolling blind log root
// across ALL shards (and ZeroRetention paid oracle verdicts) signed by this node's identity.
// Defends against Stock-Scam selective cherry-picking (arXiv:2507.08844v1 §3.1).
type IssuerTransparencyHead struct {
	Seq       uint64 `json:"seq"`
	LogRoot   string `json:"logRoot"`
	UpdatedMS int64  `json:"updatedMs,omitempty"`
}

func (s *Service) ensureIssuerHeadLoadedLocked() {
	if s.issuerHeadLoaded || s.db == nil {
		return
	}
	var h IssuerTransparencyHead
	_, _ = s.db.GetJSON(kvIssuerTransparencyHead, &h)
	// Recover deterministically from adjudication_transitions if cached KV head was wiped or lags.
	if shards, err := s.db.ListShards(); err == nil {
		for _, sh := range shards {
			rows, rErr := s.db.ListAdjudicationTransitionRows(sh)
			if rErr != nil || len(rows) == 0 {
				continue
			}
			var tr protocol.AdjudicationTransition
			if json.Unmarshal(rows[len(rows)-1].BodyJSON, &tr) == nil && tr.IssuerSeq > h.Seq {
				h = IssuerTransparencyHead{Seq: tr.IssuerSeq, LogRoot: tr.IssuerLogRoot, UpdatedMS: tr.TimestampMS}
			}
		}
	}
	s.issuerHead = h
	s.issuerHeadLoaded = true
}

// GetIssuerTransparencyHead returns the current node-global monotonic issuance counter and log root.
func (s *Service) GetIssuerTransparencyHead() IssuerTransparencyHead {
	if s == nil || s.db == nil {
		return IssuerTransparencyHead{}
	}
	s.issuerLogMu.Lock()
	defer s.issuerLogMu.Unlock()
	s.ensureIssuerHeadLoadedLocked()
	return s.issuerHead
}

// computeNextIssuerTransparencyLocked computes (nextSeq, nextRoot) purely in RAM while s.issuerLogMu
// is held (safe to call inside store.DB write callbacks without re-entering db.writeMu).
func (s *Service) computeNextIssuerTransparencyLocked(tr *protocol.AdjudicationTransition) (IssuerTransparencyHead, error) {
	blindEntry, err := protocol.PrepareAdjudicationForIssuerLog(tr)
	if err != nil {
		return IssuerTransparencyHead{}, fmt.Errorf("memory: prepare issuer transparency commitment: %w", err)
	}
	nextSeq := s.issuerHead.Seq + 1
	nextRoot, err := protocol.AdvanceIssuerLogRoot(s.issuerHead.LogRoot, nextSeq, blindEntry)
	if err != nil {
		return IssuerTransparencyHead{}, fmt.Errorf("memory: advance issuer transparency root: %w", err)
	}
	tr.IssuerSeq = nextSeq
	tr.IssuerLogRoot = nextRoot
	return IssuerTransparencyHead{
		Seq:       nextSeq,
		LogRoot:   nextRoot,
		UpdatedMS: tr.TimestampMS,
	}, nil
}

func (s *Service) commitIssuerTransparencyHeadLocked(next IssuerTransparencyHead) error {
	s.issuerHead = next
	if s.db == nil {
		return nil
	}
	if err := s.db.SetJSON(kvIssuerTransparencyHead, next); err != nil {
		return fmt.Errorf("memory: persist issuer transparency head: %w", err)
	}
	return nil
}

// stampIssuerTransparency allocates and persists the next global IssuerSeq/IssuerLogRoot for detached
// transitions (acquiring s.issuerLogMu -> db.writeMu in strict non-reentrant lock order).
func (s *Service) stampIssuerTransparency(tr *protocol.AdjudicationTransition) error {
	if s == nil || s.db == nil || tr == nil {
		return nil
	}
	s.issuerLogMu.Lock()
	defer s.issuerLogMu.Unlock()
	s.ensureIssuerHeadLoadedLocked()
	next, err := s.computeNextIssuerTransparencyLocked(tr)
	if err != nil {
		return err
	}
	return s.commitIssuerTransparencyHeadLocked(next)
}
