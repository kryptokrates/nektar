package offers

import (
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/kryptokrates/nektar-core/protocol"
)

func (s *Store) replayFraudProofs() map[string]protocol.OracleFraudProof {
	out := make(map[string]protocol.OracleFraudProof)
	s.replayStateFrags(accessShard, kindOracleFraudProof, func(key string, payload json.RawMessage) {
		var fp protocol.OracleFraudProof
		if key != "" && json.Unmarshal(payload, &fp) == nil {
			out[key] = fp
		}
	})
	return out
}

// RecordAndVerifyFraudProof verifies an ECDSA OracleFraudProof offline, persists it as a
// signed fragment in __access__, and immediately trips the local circuit breaker for fp.ProviderPubHex.
func (s *Store) RecordAndVerifyFraudProof(fp protocol.OracleFraudProof) (protocol.OracleFraudProof, error) {
	if s == nil || s.db == nil {
		return protocol.OracleFraudProof{}, errors.New("offers: store unavailable")
	}
	if err := protocol.VerifyOracleFraudProof(fp); err != nil {
		return protocol.OracleFraudProof{}, err
	}
	fp.ProviderPubHex = strings.ToLower(strings.TrimSpace(fp.ProviderPubHex))
	fp.ID = protocol.ComputeOracleFraudProofID(fp)
	if fp.ReportedAt <= 0 {
		fp.ReportedAt = time.Now().Unix()
	}
	if err := s.putStateFrag(accessShard, kindOracleFraudProof, fp.ID, fp); err != nil {
		return protocol.OracleFraudProof{}, err
	}
	s.TripProvider(fp.ProviderPubHex, fmt.Sprintf("slashed by verified OracleFraudProof %s (%s)", fp.Kind, fp.ID))
	return fp, nil
}

// ListFraudProofs returns locally verified OracleFraudProofs (optionally filtered by providerPubHex).
func (s *Store) ListFraudProofs(providerPubHex string) []protocol.OracleFraudProof {
	if s == nil || s.db == nil {
		return nil
	}
	filter := strings.ToLower(strings.TrimSpace(providerPubHex))
	stored := s.replayFraudProofs()
	if len(stored) == 0 {
		return nil
	}
	out := make([]protocol.OracleFraudProof, 0, len(stored))
	for _, fp := range stored {
		if filter != "" && !strings.EqualFold(fp.ProviderPubHex, filter) {
			continue
		}
		out = append(out, fp)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ReportedAt > out[j].ReportedAt })
	return out
}
