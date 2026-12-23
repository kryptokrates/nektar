package verdictstore

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/kryptokrates/nektar/internal/judge"
)

const (
	kvUsedBRC105TxIDs         = "verdictstore:used_brc105_txids"
	kvUsedBRC105TxMeta        = "verdictstore:used_brc105_txmeta_v1"
	kvUsedCheckoutOrders      = "verdictstore:used_checkout_orders_v1"
	kvBRC105PaymentExceptions = "verdictstore:brc105_exceptions_v1"
	maxBRC105Exceptions       = 256
	maxBRC105BodyTTL          = 15 * time.Minute
	maxBRC105BodyCount        = 64
	maxBRC105BodyTotalBytes   = 8 << 20 // 8 MiB hard RAM cap for cached HTTP retry responses
	maxBRC105SingleBodyBytes  = 1 << 20 // 1 MiB max per cached response body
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

// Config configures metered Live Pay-Per-Answer BRC-105 Oracles and the 3-Payer Anti-Poisoning Community Pool.
type Config struct {
	VerdictPriceSats       uint64 // >0 enables HTTP 402 BRC-105 pay-per-verdict middleware on /v1/adjudicate
	CheckoutHMACSecret     string // optional shared secret for enterprise fiat checkout tokens
	AllowZeroConf          *bool  // optional explicit 0-conf policy (nil defaults to false on "main", true on non-main networks)
	PoolMinEndorsementSats uint64 // optional per-endorsement satoshi floor (0 uses network default: 1,000 on main, 25 on non-main)
	PoolMinSettledSats     uint64 // optional cumulative settled satoshi floor (0 uses network default: 3,000 on main, 75 on non-main)
}

func (s *Store) effectivePoolSatsFloors() (minEndorse uint64, minSettled uint64) {
	s.mu.RLock()
	eFloor, sFloor := s.cfg.PoolMinEndorsementSats, s.cfg.PoolMinSettledSats
	s.mu.RUnlock()
	isMain := s.mem != nil && s.mem.Chain() != nil && s.mem.Chain().Network() == "main"
	if eFloor == 0 {
		if isMain {
			eFloor = MainnetPoolMinEndorsementSats
		} else {
			eFloor = DefaultPoolMinEndorsementSats
		}
	}
	if sFloor == 0 {
		if isMain {
			sFloor = MainnetPoolMinSettledSats
		} else {
			sFloor = DefaultPoolMinSettledSats
		}
	}
	return eFloor, sFloor
}

func (s *Store) allowZeroConf() bool {
	s.mu.RLock()
	pol := s.cfg.AllowZeroConf
	s.mu.RUnlock()
	if pol != nil {
		return *pol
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

// Store powers Live Pay-Per-Answer BRC-105 Oracles (zero .zip piracy) and the 3-Payer Anti-Poisoning Community Pool.
type Store struct {
	mu                 sync.RWMutex
	mem                *judge.Service
	cfg                Config
	offerPriceResolver BRC105OfferPriceResolver
	onPoolPromote      func(ctx context.Context, sub CommunityPoolSubmission) error
	idempotentBodies   map[string]brc105CachedBody // strictly TTL- & byte-bounded in-memory retry body cache
	idempotentBytes    int
	inflightMu         sync.Mutex
	inflightTx         map[string]*brc105TxInflightEntry
}

// SetOnPoolPromote registers a hook invoked whenever a quarantined Community Pool note earns a formal PROVEN verdict
// (used by the server to bridge promoted Markdown notes into loopback nektar-memory).
func (s *Store) SetOnPoolPromote(fn func(ctx context.Context, sub CommunityPoolSubmission) error) {
	if s == nil {
		return
	}
	s.mu.Lock()
	s.onPoolPromote = fn
	s.mu.Unlock()
}

// New creates a Live BRC-105 Oracle & Anti-Poisoning Pool Store backed by mem.
func New(mem *judge.Service, cfg Config) (*Store, error) {
	if mem == nil {
		return nil, errors.New("verdictstore: judge service is required")
	}
	return &Store{
		mem:              mem,
		cfg:              cfg,
		idempotentBodies: make(map[string]brc105CachedBody),
		inflightTx:       make(map[string]*brc105TxInflightEntry),
	}, nil
}

// SettlementSummary reports durable settled BRC-105 oracle queries and earned satoshis
// for operator-only `nektar store status` reporting (never exposed on unauthenticated config endpoints).
type SettlementSummary struct {
	SettledQueries  int    `json:"settledQueries"`
	SettledSats     uint64 `json:"settledSats"`
	ExceptionsCount int    `json:"exceptionsCount"`
}

// SettlementStats aggregates fulfilled BRC-105 oracle queries and payment exceptions from SQLite.
func (s *Store) SettlementStats() SettlementSummary {
	if s == nil || s.mem == nil || s.mem.DB() == nil {
		return SettlementSummary{}
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	var meta map[string]brc105UsedTxMeta
	_, _ = s.mem.DB().GetJSON(kvUsedBRC105TxMeta, &meta)
	var out SettlementSummary
	for _, rec := range meta {
		if strings.EqualFold(strings.TrimSpace(rec.Status), "fulfilled") || rec.Status == "" {
			out.SettledQueries++
			out.SettledSats += rec.PaidSats
		}
	}
	var ex []BRC105PaymentException
	_, _ = s.mem.DB().GetJSON(kvBRC105PaymentExceptions, &ex)
	out.ExceptionsCount = len(ex)
	return out
}

// ConfigSnapshot returns the active BRC-105 live-oracle and anti-poisoning pool configuration (without exposing HMAC secret).
func (s *Store) ConfigSnapshot() map[string]any {
	minEndorse, minSettled := s.effectivePoolSatsFloors()
	s.mu.RLock()
	defer s.mu.RUnlock()
	return map[string]any{
		"verdictPriceSats":           s.cfg.VerdictPriceSats,
		"fiatCheckoutEnabled":        strings.TrimSpace(s.cfg.CheckoutHMACSecret) != "",
		"acceptZeroConf":             s.allowZeroConf(),
		"liveOracleEnabled":          true,
		"communityPoolMinPayers":     DefaultPoolMinUniquePayers,
		"communityPoolMinEndorseSats": minEndorse,
		"communityPoolMinSats":       minSettled,
	}
}
