package verdictstore

import (
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"strings"
	"time"

	"github.com/lightwebinc/bcommon/guard"
)

type brc105PaymentError struct {
	Code            string
	TxID            string
	QueryHash       string
	RequiredSats    uint64
	ObservedSats    uint64
	DoNotPayAgain   bool
	RecordException bool
	Message         string
	Reason          string
}

func (e *brc105PaymentError) Error() string {
	if e.Reason != "" {
		return e.Reason
	}
	return e.Message
}

func (s *Store) recordPaymentException(pe *brc105PaymentError) {
	if s == nil || s.mem == nil || s.mem.DB() == nil || pe == nil || !pe.RecordException || pe.TxID == "" {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	var list []BRC105PaymentException
	_, _ = s.mem.DB().GetJSON(kvBRC105PaymentExceptions, &list)
	for i := range list {
		if list[i].TxID == pe.TxID && list[i].Code == pe.Code && list[i].QueryHash == pe.QueryHash {
			return
		}
	}
	list = append(list, BRC105PaymentException{
		TxID:          pe.TxID,
		Code:          pe.Code,
		QueryHash:     pe.QueryHash,
		RequiredSats:  pe.RequiredSats,
		ObservedSats:  pe.ObservedSats,
		Reason:        pe.Reason,
		CreatedAtUnix: time.Now().Unix(),
	})
	if len(list) > maxBRC105Exceptions {
		list = list[len(list)-maxBRC105Exceptions:]
	}
	_ = s.mem.DB().SetJSON(kvBRC105PaymentExceptions, list)
}

// ListPaymentExceptions returns recent BRC-105 payment exceptions held for reconciliation.
func (s *Store) ListPaymentExceptions() []BRC105PaymentException {
	if s == nil || s.mem == nil || s.mem.DB() == nil {
		return nil
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	var list []BRC105PaymentException
	_, _ = s.mem.DB().GetJSON(kvBRC105PaymentExceptions, &list)
	out := make([]BRC105PaymentException, len(list))
	copy(out, list)
	return out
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
