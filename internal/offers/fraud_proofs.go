package offers

import (
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/kryptokrates/nektar-core/core"
)

func (s *Store) replayFraudProofs() map[string]core.OracleFraudProof {
	out := make(map[string]core.OracleFraudProof)
	s.replayStateFrags(accessShard, kindOracleFraudProof, func(key string, payload json.RawMessage) {
		var fp core.OracleFraudProof
		if key != "" && json.Unmarshal(payload, &fp) == nil {
			out[key] = fp
		}
	})
	return out
}

// RecordAndVerifyFraudProof verifies an ECDSA OracleFraudProof offline, persists it as a
// signed fragment in __access__, and immediately trips the local circuit breaker for fp.ProviderPubHex.
func (s *Store) RecordAndVerifyFraudProof(fp core.OracleFraudProof) (core.OracleFraudProof, error) {
	if s == nil || s.db == nil {
		return core.OracleFraudProof{}, errors.New("offers: store unavailable")
	}
	if err := core.VerifyOracleFraudProof(fp); err != nil {
		return core.OracleFraudProof{}, err
	}
	fp.ProviderPubHex = strings.ToLower(strings.TrimSpace(fp.ProviderPubHex))
	fp.ID = core.ComputeOracleFraudProofID(fp)
	if fp.ReportedAt <= 0 {
		fp.ReportedAt = time.Now().Unix()
	}
	if err := s.putStateFrag(accessShard, kindOracleFraudProof, fp.ID, fp); err != nil {
		return core.OracleFraudProof{}, err
	}
	s.TripProvider(fp.ProviderPubHex, fmt.Sprintf("slashed by verified OracleFraudProof %s (%s)", fp.Kind, fp.ID))
	return fp, nil
}

// ListFraudProofs returns locally verified OracleFraudProofs (optionally filtered by providerPubHex).
func (s *Store) ListFraudProofs(providerPubHex string) []core.OracleFraudProof {
	if s == nil || s.db == nil {
		return nil
	}
	filter := strings.ToLower(strings.TrimSpace(providerPubHex))
	stored := s.replayFraudProofs()
	if len(stored) == 0 {
		return nil
	}
	out := make([]core.OracleFraudProof, 0, len(stored))
	for _, fp := range stored {
		if filter != "" && !strings.EqualFold(fp.ProviderPubHex, filter) {
			continue
		}
		out = append(out, fp)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ReportedAt > out[j].ReportedAt })
	return out
}
