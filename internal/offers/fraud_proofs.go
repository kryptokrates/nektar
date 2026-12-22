package offers

import (
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/kryptokrates/nektar-core/core"
)

const (
	kvOracleFraudProofs = "lawbook:oracle_fraud_proofs:v1"
	maxStoredFraudProof = 256
)

// RecordAndVerifyFraudProof verifies an ECDSA OracleFraudProof offline, persists it locally,
// and immediately trips the local circuit breaker for fp.ProviderPubHex.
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

	var stored map[string]core.OracleFraudProof
	_, _ = s.db.GetJSON(kvOracleFraudProofs, &stored)
	if stored == nil {
		stored = make(map[string]core.OracleFraudProof)
	}
	if _, exists := stored[fp.ID]; !exists && len(stored) >= maxStoredFraudProof {
		// Evict oldest proof if cap reached so fresh fraud proofs always land.
		var oldestID string
		var oldestTS int64
		for id, cur := range stored {
			if oldestID == "" || cur.ReportedAt < oldestTS {
				oldestID = id
				oldestTS = cur.ReportedAt
			}
		}
		if oldestID != "" {
			delete(stored, oldestID)
		}
	}
	stored[fp.ID] = fp
	if err := s.db.SetJSON(kvOracleFraudProofs, stored); err != nil {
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
	var stored map[string]core.OracleFraudProof
	_, _ = s.db.GetJSON(kvOracleFraudProofs, &stored)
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
