package verdictstore

import (
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"strings"
	"sync"

	"github.com/lightwebinc/bcommon/guard"
)

func (s *Store) lockOrder(orderID string) func() {
	s.orderMu.Lock()
	if s.orderLocks == nil {
		s.orderLocks = make(map[string]*sync.Mutex)
	}
	mu, ok := s.orderLocks[orderID]
	if !ok {
		mu = &sync.Mutex{}
		s.orderLocks[orderID] = mu
	}
	s.orderMu.Unlock()
	mu.Lock()
	return mu.Unlock
}

func (s *Store) acquireBRC105TxLock(txID string) func() {
	if txID == "" {
		return func() {}
	}
	s.inflightMu.Lock()
	if s.inflightTx == nil {
		s.inflightTx = make(map[string]*brc105TxInflightEntry)
	}
	entry, ok := s.inflightTx[txID]
	if !ok {
		entry = &brc105TxInflightEntry{}
		s.inflightTx[txID] = entry
	}
	entry.refs++
	s.inflightMu.Unlock()

	entry.mu.Lock()
	return func() {
		entry.mu.Unlock()
		s.inflightMu.Lock()
		entry.refs--
		if entry.refs <= 0 {
			delete(s.inflightTx, txID)
		}
		s.inflightMu.Unlock()
	}
}

func peekBRC105TxIDFromHeader(rawHeader string) string {
	if len(rawHeader) == 0 || len(rawHeader) > 256<<10 {
		return ""
	}
	var env brc105PaymentEnvelope
	if json.Unmarshal([]byte(rawHeader), &env) != nil {
		return ""
	}
	var rawBeef []byte
	var err error
	switch {
	case strings.TrimSpace(env.Transaction) != "":
		rawBeef, err = base64.StdEncoding.DecodeString(strings.TrimSpace(env.Transaction))
	case strings.TrimSpace(env.BeefHex) != "":
		rawBeef, err = hex.DecodeString(strings.TrimSpace(env.BeefHex))
	default:
		return ""
	}
	if err != nil || len(rawBeef) == 0 {
		return ""
	}
	_, tx, _, pErr := guard.ParseBEEF(rawBeef, guard.DefaultBound)
	if pErr != nil || tx == nil {
		return ""
	}
	return tx.TxID().String()
}

// IdempotentCacheStats returns the current in-memory cached response body count and total bytes (for tests/metrics).
func (s *Store) IdempotentCacheStats() (count int, totalBytes int) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return len(s.idempotentBodies), s.idempotentBytes
}
