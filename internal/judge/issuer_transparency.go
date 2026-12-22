package judge

import (
	"fmt"

	"github.com/kryptokrates/nektar-core/core"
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

// GetIssuerTransparencyHead returns the current node-global monotonic issuance counter and log root.
func (s *Service) GetIssuerTransparencyHead() IssuerTransparencyHead {
	if s == nil || s.db == nil {
		return IssuerTransparencyHead{}
	}
	s.issuerLogMu.Lock()
	defer s.issuerLogMu.Unlock()
	var h IssuerTransparencyHead
	_, _ = s.db.GetJSON(kvIssuerTransparencyHead, &h)
	return h
}

func (s *Service) stampIssuerTransparency(tr *core.AdjudicationTransition) error {
	if s == nil || s.db == nil || tr == nil {
		return nil
	}
	blindEntry, err := core.PrepareAdjudicationForIssuerLog(tr)
	if err != nil {
		return fmt.Errorf("memory: prepare issuer transparency commitment: %w", err)
	}
	s.issuerLogMu.Lock()
	defer s.issuerLogMu.Unlock()

	var head IssuerTransparencyHead
	_, _ = s.db.GetJSON(kvIssuerTransparencyHead, &head)
	nextSeq := head.Seq + 1
	nextRoot, err := core.AdvanceIssuerLogRoot(head.LogRoot, nextSeq, blindEntry)
	if err != nil {
		return fmt.Errorf("memory: advance issuer transparency root: %w", err)
	}
	nextHead := IssuerTransparencyHead{
		Seq:       nextSeq,
		LogRoot:   nextRoot,
		UpdatedMS: tr.TimestampMS,
	}
	if err := s.db.SetJSON(kvIssuerTransparencyHead, nextHead); err != nil {
		return fmt.Errorf("memory: persist issuer transparency head: %w", err)
	}
	tr.IssuerSeq = nextSeq
	tr.IssuerLogRoot = nextRoot
	return nil
}
