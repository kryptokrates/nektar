package judge

import (
	"fmt"
	"strings"

	"github.com/kryptokrates/nektar-core/protocol"
)

const kvIssuerCheckpointPrefix = "lawbook:issuer_cp:v1:"

// PeerIssuerCheckpoint tracks monotonically observed IssuerSeq and LogRoots per remote issuer.
type PeerIssuerCheckpoint struct {
	HeadSeq  uint64            `json:"headSeq"`
	LogRoots map[uint64]string `json:"logRoots,omitempty"`
}

// GetIssuerCheckpoint returns tracked HeadSeq and seq->logRoot map for issuerPubHex.
func (s *Service) GetIssuerCheckpoint(issuerPubHex string) (uint64, map[uint64]string) {
	pub := strings.ToLower(strings.TrimSpace(issuerPubHex))
	if s == nil || s.db == nil || pub == "" {
		return 0, nil
	}
	s.checkpointMu.Lock()
	defer s.checkpointMu.Unlock()
	var cp PeerIssuerCheckpoint
	if ok, err := s.db.GetJSON(kvIssuerCheckpointPrefix+pub, &cp); err != nil || !ok {
		return 0, nil
	}
	return cp.HeadSeq, cp.LogRoots
}

// RecordObservedIssuerTransition records (IssuerSeq, IssuerLogRoot) and rejects equivocation fail-closed.
func (s *Service) RecordObservedIssuerTransition(tr *protocol.AdjudicationTransition) error {
	if s == nil || s.db == nil || tr == nil || tr.IssuerSeq == 0 {
		return nil
	}
	pub, root := strings.ToLower(strings.TrimSpace(tr.SignerPub)), strings.ToLower(strings.TrimSpace(tr.IssuerLogRoot))
	if pub == "" || root == "" {
		return nil
	}
	s.checkpointMu.Lock()
	defer s.checkpointMu.Unlock()
	var cp PeerIssuerCheckpoint
	_, _ = s.db.GetJSON(kvIssuerCheckpointPrefix+pub, &cp)
	if cp.LogRoots == nil {
		cp.LogRoots = make(map[uint64]string)
	}
	if prev, exists := cp.LogRoots[tr.IssuerSeq]; exists && !strings.EqualFold(prev, root) {
		return fmt.Errorf("issuer %s equivocated at seq %d: saw %s previously, got %s", pub, tr.IssuerSeq, prev, root)
	}
	cp.LogRoots[tr.IssuerSeq] = root
	if tr.IssuerSeq > cp.HeadSeq {
		cp.HeadSeq = tr.IssuerSeq
	}
	for len(cp.LogRoots) > 256 {
		oldest := ^uint64(0)
		for k := range cp.LogRoots {
			if k < oldest {
				oldest = k
			}
		}
		delete(cp.LogRoots, oldest)
	}
	return s.db.SetJSON(kvIssuerCheckpointPrefix+pub, cp)
}
