package verdictstore

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/kryptokrates/nektar/internal/judge"
	"github.com/lightwebinc/bcommon/acceptance"
	"github.com/lightwebinc/bcommon/payee"
)

const (
	kindBRC105UsedTxMeta     = "brc105-used-txmeta"
	kindBRC105CheckoutOrder  = "brc105-checkout-order"
	kindBRC105PaymentEx      = "brc105-payment-exception"
	maxBRC105Exceptions      = 256
	maxBRC105BodyTTL         = 15 * time.Minute
	maxBRC105BodyCount       = 64
	maxBRC105BodyTotalBytes  = 8 << 20 // 8 MiB hard RAM cap for cached HTTP retry responses
	maxBRC105SingleBodyBytes = 1 << 20 // 1 MiB max per cached response body
)

// BRC105PaymentException records a presented payment txid that could not be matched or settled
// automatically (e.g. underpaid, wrong recipient, or pending confirmation) for operator reconciliation.
type BRC105PaymentException struct {
	TxID          string `json:"txid"`
	Code          string `json:"code"`
	QueryHash     string `json:"queryHash,omitempty"`
	RequiredSats  uint64 `json:"requiredSats"`
	ObservedSats  uint64 `json:"observedSats,omitempty"`
	Reason        string `json:"reason"`
	CreatedAtUnix int64  `json:"createdAtUnix"`
}

type brc105PaidCtxKey struct{}

// BRC105PaymentContext carries verified BRC-105 payment metadata attached by MeteredAdjudicateMiddleware.
type BRC105PaymentContext struct {
	TxID       string
	PaidSats   uint64
	QueryHash  string
	QueryCount int
}

// ErrBRC105PaymentReplayed is returned with HTTP 409 Conflict when an already-spent BRC-105 txid
// is resubmitted for a DIFFERENT query hash (preventing cross-query replay while allowing exact-query retries).
var ErrBRC105PaymentReplayed = errors.New("ERR_PAYMENT_REPLAYED: BRC-105 payment transaction already used for a different query")

// BRC105RequestValidator validates a request body BEFORE any BRC-105 payment is accepted or verified.
// Returning statusCode != 0 (default 400) and err != nil aborts immediately with zero payment charge.
type BRC105RequestValidator func(r *http.Request, reqBody []byte) (queryCount int, statusCode int, err error)

// BRC105PaymentFromContext returns verified BRC-105 payment info when the request passed MeteredAdjudicateMiddleware.
func BRC105PaymentFromContext(ctx context.Context) (BRC105PaymentContext, bool) {
	v, ok := ctx.Value(brc105PaidCtxKey{}).(BRC105PaymentContext)
	return v, ok && v.PaidSats > 0
}

// brc105UsedTxMeta is the lightweight durable SQLite anti-replay record (zero response body bloat).
type brc105UsedTxMeta struct {
	QueryHash string `json:"queryHash"`
	PaidSats  uint64 `json:"paidSats"`
	CreatedAt int64  `json:"createdAt"`
	Status    string `json:"status,omitempty"` // "inflight" | "fulfilled"
}

// brc105CachedBody holds a strictly TTL- and byte-bounded in-memory HTTP retry body.
type brc105CachedBody struct {
	TxID         string
	QueryHash    string
	PaidSats     uint64
	StatusCode   int
	ResponseBody []byte
	ExpiresAt    time.Time
	StoredAt     time.Time
}

// BRC105OfferPriceResolver dynamically resolves a per-shard published offer price (in satoshis)
// for external unauthenticated callers when global Config.VerdictPriceSats is 0.
type BRC105OfferPriceResolver func(r *http.Request, body []byte) uint64

// VerdictPriceSats returns the active BRC-105 per-verdict price in satoshis.
func (s *Store) VerdictPriceSats() uint64 {
	if s == nil {
		return 0
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.cfg.VerdictPriceSats
}

// SetOfferPriceResolver attaches a per-offer dynamic BRC-105 price resolver used when
// global VerdictPriceSats is 0 (e.g. a node publishing a paid offer on a Hub without
// setting NEKTAR_VERDICT_PRICE_SATS globally).
func (s *Store) SetOfferPriceResolver(fn BRC105OfferPriceResolver) {
	if s == nil {
		return
	}
	s.mu.Lock()
	s.offerPriceResolver = fn
	s.mu.Unlock()
}

// HasOfferPriceResolver reports whether a dynamic per-offer BRC-105 price resolver is attached.
func (s *Store) HasOfferPriceResolver() bool {
	if s == nil {
		return false
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.offerPriceResolver != nil
}

// Config configures metered Live Pay-Per-Answer BRC-105 Oracles.
type Config struct {
	VerdictPriceSats   uint64             // >0 enables HTTP 402 BRC-105 pay-per-verdict middleware on /v1/adjudicate
	CheckoutHMACSecret string             // optional shared secret for enterprise fiat checkout tokens
	AllowZeroConf      *bool              // optional explicit 0-conf policy (nil defers to AcceptancePolicy or false on "main")
	AcceptancePolicy   *acceptance.Policy // optional LightBSV value-discriminator 0-conf policy (<= ThresholdSats fast, > ThresholdSats HTTP 202 ERR_PAYMENT_HELD)
	PayeeLedgerPath    string             // optional bcommon/payee payments.jsonl ledger file path
}

func (s *Store) allowZeroConf() bool {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.allowZeroConfLocked()
}

func (s *Store) allowZeroConfLocked() bool {
	pol := s.cfg.AllowZeroConf
	if pol != nil {
		return *pol
	}
	if s.cfg.AcceptancePolicy != nil {
		th, why := s.cfg.AcceptancePolicy.Threshold(context.Background())
		return why == "" && th > 0 && (s.cfg.VerdictPriceSats == 0 || s.cfg.VerdictPriceSats <= th)
	}
	if s.mem != nil && s.mem.Chain() != nil {
		return s.mem.Chain().Network() != "main"
	}
	return false
}

type brc105TxInflightEntry struct {
	mu   sync.Mutex
	refs int
}

// Store powers Live Pay-Per-Answer BRC-105 Oracles.
type Store struct {
	mu                 sync.RWMutex
	mem                *judge.Service
	cfg                Config
	offerPriceResolver BRC105OfferPriceResolver
	idempotentBodies   map[string]brc105CachedBody // strictly TTL- & byte-bounded in-memory retry body cache
	idempotentBytes    int
	stateHydrated      bool
	txMetaCache        map[string]brc105UsedTxMeta
	channelCache       map[string]channelLedgerState
	checkoutCache      map[string]int64
	inflightMu         sync.Mutex
	inflightTx         map[string]*brc105TxInflightEntry
	exposure           *acceptance.Exposure
	payeeClaims        *payee.Claims
}

// New creates a Live BRC-105 Oracle Store backed by mem.
func New(mem *judge.Service, cfg Config) (*Store, error) {
	if mem == nil {
		return nil, errors.New("verdictstore: judge service is required")
	}
	var exp *acceptance.Exposure
	if mem.Chain() != nil {
		exp = mem.Chain().AcceptanceExposure()
	}
	if exp == nil {
		exp = &acceptance.Exposure{}
	}
	claims := &payee.Claims{}
	if p := strings.TrimSpace(cfg.PayeeLedgerPath); p != "" {
		if ps, err := payee.ReadLedgers(nil, p); err == nil && len(ps) > 0 {
			claims = payee.ClaimsOf(ps)
		}
	}
	return &Store{
		mem:              mem,
		cfg:              cfg,
		idempotentBodies: make(map[string]brc105CachedBody),
		txMetaCache:      make(map[string]brc105UsedTxMeta),
		channelCache:     make(map[string]channelLedgerState),
		checkoutCache:    make(map[string]int64),
		inflightTx:       make(map[string]*brc105TxInflightEntry),
		exposure:         exp,
		payeeClaims:      claims,
	}, nil
}

func (s *Store) ensureStateHydratedLocked() {
	if s == nil || s.stateHydrated || s.mem == nil {
		return
	}
	if s.txMetaCache == nil {
		s.txMetaCache = make(map[string]brc105UsedTxMeta)
	}
	if s.channelCache == nil {
		s.channelCache = make(map[string]channelLedgerState)
	}
	if s.checkoutCache == nil {
		s.checkoutCache = make(map[string]int64)
	}
	s.mem.ReplayStateFrags(judge.AccessLogShard, kindBRC105UsedTxMeta, func(key string, payload json.RawMessage) {
		var rec brc105UsedTxMeta
		if json.Unmarshal(payload, &rec) != nil {
			return
		}
		if rec.Status == "released" {
			delete(s.txMetaCache, key)
			return
		}
		s.txMetaCache[key] = rec
	})
	s.mem.ReplayStateFrags(judge.AccessLogShard, kindBRC105ChannelState, func(key string, payload json.RawMessage) {
		var st channelLedgerState
		if json.Unmarshal(payload, &st) == nil && st.ChannelID != "" {
			s.channelCache[key] = st
		}
	})
	s.mem.ReplayStateFrags(judge.AccessLogShard, kindBRC105CheckoutOrder, func(key string, payload json.RawMessage) {
		var ts int64
		if json.Unmarshal(payload, &ts) == nil {
			s.checkoutCache[key] = ts
		}
	})
	s.stateHydrated = true
}

// SettlementSummary reports durable settled BRC-105 oracle queries and earned satoshis
// for operator-only `nektar store status` reporting (never exposed on unauthenticated config endpoints).
type SettlementSummary struct {
	SettledQueries  int    `json:"settledQueries"`
	SettledSats     uint64 `json:"settledSats"`
	ExceptionsCount int    `json:"exceptionsCount"`
}

func (s *Store) replayBRC105TxMeta() map[string]brc105UsedTxMeta {
	if s == nil {
		return nil
	}
	s.ensureStateHydratedLocked()
	return s.txMetaCache
}

func (s *Store) replayCheckoutOrders() map[string]int64 {
	if s == nil {
		return nil
	}
	s.ensureStateHydratedLocked()
	return s.checkoutCache
}

func (s *Store) replayPaymentExceptions() []BRC105PaymentException {
	var list []BRC105PaymentException
	if s == nil || s.mem == nil {
		return list
	}
	s.mem.ReplayStateFrags(judge.AccessLogShard, kindBRC105PaymentEx, func(_ string, payload json.RawMessage) {
		var ex BRC105PaymentException
		if json.Unmarshal(payload, &ex) == nil {
			list = append(list, ex)
		}
	})
	if len(list) > maxBRC105Exceptions {
		list = list[len(list)-maxBRC105Exceptions:]
	}
	return list
}

// SettlementStats aggregates fulfilled BRC-105 oracle queries and payment exceptions from __access__ fragments.
func (s *Store) SettlementStats() SettlementSummary {
	if s == nil || s.mem == nil || s.mem.DB() == nil {
		return SettlementSummary{}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	meta := s.replayBRC105TxMeta()
	var out SettlementSummary
	for _, rec := range meta {
		if strings.EqualFold(strings.TrimSpace(rec.Status), "fulfilled") || rec.Status == "" {
			out.SettledQueries++
			out.SettledSats += rec.PaidSats
		}
	}
	for _, ch := range s.replayChannelStates() {
		if ch.SettledSats > 0 {
			out.SettledQueries += int(min(ch.Seq, 1<<30)) // #nosec G115 -- clamped <= 1<<30
			out.SettledSats += ch.SettledSats
		}
	}
	out.ExceptionsCount = len(s.replayPaymentExceptions())
	return out
}

func (s *Store) ConfigSnapshot() map[string]any {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return map[string]any{
		"verdictPriceSats":    s.cfg.VerdictPriceSats,
		"fiatCheckoutEnabled": strings.TrimSpace(s.cfg.CheckoutHMACSecret) != "",
		"acceptZeroConf":      s.allowZeroConfLocked(),
		"liveOracleEnabled":   true,
		"channelMetering":     true,
		"dualSidedMeterRule":  "min(buyer, seller)",
	}
}
