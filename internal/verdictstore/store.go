package verdictstore

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/bsv-blockchain/go-sdk/script"
	"github.com/bsv-blockchain/go-sdk/transaction"
	"github.com/lightwebinc/bcommon/guard"

	"github.com/kryptokrates/nektar-core/chain"
	"github.com/kryptokrates/nektar-core/contracts"
	"github.com/kryptokrates/nektar-core/core"
	"github.com/kryptokrates/nektar-core/lattice"
	"github.com/kryptokrates/nektar/internal/memory"
	"github.com/kryptokrates/nektar/internal/verifycore"
)

const (
	defaultMaxFeeSats           = 500
	defaultOfferTTL             = 24 * time.Hour
	kvUsedBRC105TxIDs           = "verdictstore:used_brc105_txids"
	kvUsedBRC105TxMeta          = "verdictstore:used_brc105_txmeta_v1"
	maxBRC105BodyTTL            = 15 * time.Minute
	maxBRC105BodyCount          = 64
	maxBRC105BodyTotalBytes     = 8 << 20 // 8 MiB hard RAM cap for cached HTTP retry responses
	maxBRC105SingleBodyBytes    = 1 << 20 // 1 MiB max per cached response body
)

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

// ErrEscrowUnverified is returned whenever CompleteOrderAndUnlock is called without a verified
// L1 DisclosureSale escrow BEEF UTXO or a constant-time enterprise HMAC checkoutToken.
var ErrEscrowUnverified = errors.New("ERR_ESCROW_UNVERIFIED: verified L1 DisclosureSale escrow BEEF or enterprise checkoutToken is required")

// Config configures the lean Robot Judge Formal Law Book & Paid Verdict Store.
type Config struct {
	VerdictPriceSats   uint64 // >0 enables HTTP 402 BRC-105 pay-per-verdict middleware on /v1/adjudicate
	CheckoutHMACSecret string // optional shared secret for enterprise fiat checkout tokens (Stripe/invoice rail)
	DefaultMaxFeeSats  uint64
}

type brc105TxInflightEntry struct {
	mu   sync.Mutex
	refs int
}

// Store exposes a lean commercial rail strictly over signed `.zip` Law Books (DisclosureSale + BRC-369),
// metered pay-per-verdict adjudication (BRC-105), and paid GGM KeyRing issuance.
type Store struct {
	mu                 sync.RWMutex
	mem                *memory.Service
	cfg                Config
	offerPriceResolver BRC105OfferPriceResolver
	idempotentBodies   map[string]brc105CachedBody // strictly TTL- & byte-bounded in-memory retry body cache
	idempotentBytes  int
	inflightMu       sync.Mutex
	inflightTx       map[string]*brc105TxInflightEntry
}

// New creates a Formal Law Book & Verdict Store backed by mem.
func New(mem *memory.Service, cfg Config) (*Store, error) {
	if mem == nil {
		return nil, errors.New("verdictstore: memory service is required")
	}
	if cfg.DefaultMaxFeeSats == 0 {
		cfg.DefaultMaxFeeSats = defaultMaxFeeSats
	}
	return &Store{
		mem:              mem,
		cfg:              cfg,
		idempotentBodies: make(map[string]brc105CachedBody),
		inflightTx:       make(map[string]*brc105TxInflightEntry),
	}, nil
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

// ConfigSnapshot returns the active store pricing and checkout configuration (without exposing HMAC secret).
func (s *Store) ConfigSnapshot() map[string]any {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return map[string]any{
		"verdictPriceSats":      s.cfg.VerdictPriceSats,
		"fiatCheckoutEnabled":   strings.TrimSpace(s.cfg.CheckoutHMACSecret) != "",
		"defaultMaxFeeSats":     s.cfg.DefaultMaxFeeSats,
		"disclosureSaleEnabled": true,
	}
}

// PublishLawBookInput specifies parameters for listing a signed `.zip` Law Book for atomic DisclosureSale.
type PublishLawBookInput struct {
	Shard       string           `json:"shard"`
	Title       string           `json:"title"`
	Description string           `json:"description,omitempty"`
	PriceSats   uint64           `json:"priceSats"`
	RefundAfter uint64           `json:"refundAfter,omitempty"`
	KeyRing     *lattice.KeyRing `json:"keyRing,omitempty"`
}

// LawBookListing is a public catalog entry committing a BRC-369 sealed `.zip` Law Book and signed DisclosureSale offer.
type LawBookListing struct {
	ID                string                            `json:"id"`
	Shard             string                            `json:"shard"`
	Title             string                            `json:"title"`
	Description       string                            `json:"description,omitempty"`
	PriceSats         uint64                            `json:"priceSats"`
	SellerPub         string                            `json:"sellerPub"`
	SellerHandle      string                            `json:"sellerHandle,omitempty"`
	SellerFingerProof *core.BfingerHandleProof          `json:"sellerFingerProof,omitempty"`
	BstoreHashHex     string                            `json:"bstoreHashHex,omitempty"`
	Manifest          verifycore.LawBookArchiveManifest `json:"manifest"`
	LeafHex           string                            `json:"leafHex"`
	Offer             contracts.KeyedSaleOffer          `json:"offer"`
	PublishedAt       int64                             `json:"publishedAt"`
}

// CreateOrderInput creates a buyer escrow order backed by a real Rúnar DisclosureSale locking script.
type CreateOrderInput struct {
	ListingID   string `json:"listingId"`
	BuyerPubHex string `json:"buyerPubHex"`
}

// LawBookOrder tracks a buyer's atomic DisclosureSale escrow order for a signed `.zip` Law Book.
type LawBookOrder struct {
	OrderID            string `json:"orderId"`
	ListingID          string `json:"listingId"`
	Shard              string `json:"shard"`
	BuyerPubHex        string `json:"buyerPubHex"`
	SellerPubHex       string `json:"sellerPubHex"`
	PriceSats          uint64 `json:"priceSats"`
	RequiredEscrowSats uint64 `json:"requiredEscrowSats"`
	EscrowScriptHex    string `json:"escrowScriptHex"`
	KeyCommitment      string `json:"keyCommitment"`
	EscrowTxID         string `json:"escrowTxId,omitempty"`
	EscrowVout         uint32 `json:"escrowVout,omitempty"`
	EscrowBeefHex      string `json:"escrowBeefHex,omitempty"`
	BuyTxID            string `json:"buyTxId,omitempty"`
	BuyBeefHex         string `json:"buyBeefHex,omitempty"`
	Status             string `json:"status"` // "escrow_pending" | "escrow_funded" | "completed"
	SettlementRef      string `json:"settlementRef,omitempty"`
	CreatedAt          int64  `json:"createdAt"`
	CompletedAt        int64  `json:"completedAt,omitempty"`
}

// CompleteOrderInput settles an order (via SPV-verified L1 DisclosureSale escrow BEEF or enterprise checkout token)
// and atomically reveals the BRC-369 content key on BSV L1 via `DisclosureSale.Buy`.
type CompleteOrderInput struct {
	OrderID       string `json:"orderId"`
	EscrowBeefHex string `json:"escrowBeefHex,omitempty"`
	EscrowVout    uint32 `json:"escrowVout,omitempty"`
	SettlementRef string `json:"settlementRef,omitempty"`
	CheckoutToken string `json:"checkoutToken,omitempty"`
}

// LawBookUnlockResult returns the decrypted, cryptographically verified `.zip` Law Book archive.
type LawBookUnlockResult struct {
	Order          LawBookOrder                       `json:"order"`
	ReleasedKeyHex string                             `json:"releasedKeyHex"`
	BuyTxID        string                             `json:"buyTxId,omitempty"`
	BuyBeefHex     string                             `json:"buyBeefHex,omitempty"`
	ZipBytes       []byte                             `json:"zipBytes"`
	Verified       *verifycore.LawBookZipVerifyResult `json:"verified"`
}

// PublishLawBook exports a signed `.zip` Law Book archive, seals it under a fresh BRC-369 content key,
// signs a v2 DisclosureSale offer binding KeyCommitment == hWrapped, and persists the public listing.
func (s *Store) PublishLawBook(ctx context.Context, in PublishLawBookInput) (*LawBookListing, error) {
	shard := strings.TrimSpace(in.Shard)
	if shard == "" {
		shard = "default"
	}
	if in.PriceSats == 0 {
		return nil, errors.New("verdictstore: priceSats must be > 0")
	}
	zipBytes, man, err := s.mem.ExportLawBookZip(ctx, shard, in.KeyRing)
	if err != nil {
		return nil, fmt.Errorf("verdictstore: export Law Book zip: %w", err)
	}
	manDig, err := verifycore.ComputeLawBookManifestDigest(*man)
	if err != nil {
		return nil, err
	}
	leafHex := hex.EncodeToString(manDig)

	pub, err := s.mem.Chain().SigningPubKey(ctx)
	if err != nil {
		return nil, fmt.Errorf("verdictstore: signing pubkey unavailable: %w", err)
	}
	sellerPubHex := hex.EncodeToString(pub.Compressed())
	now := time.Now().Unix()
	refundAfter := in.RefundAfter
	if refundAfter == 0 {
		refundAfter = uint64(now + int64(24*time.Hour/time.Second)) // #nosec G115 -- unix timestamp > 0
	}
	expiresAt := uint64(now + int64(defaultOfferTTL/time.Second)) // #nosec G115 -- unix timestamp > 0

	offer, err := contracts.CreateKeyedSaleOfferWithSigner(
		sellerPubHex,
		func(digest []byte) ([]byte, error) {
			return s.mem.Chain().SignDigest(ctx, digest)
		},
		zipBytes,
		in.PriceSats,
		refundAfter,
		s.cfg.DefaultMaxFeeSats,
		expiresAt,
		"",
		leafHex,
		false,
	)
	if err != nil {
		return nil, fmt.Errorf("verdictstore: create DisclosureSale offer: %w", err)
	}
	contentKey := offer.ContentKey()
	defer core.Zero32Array(&contentKey)
	offer.ClearContentKey()

	bstoreHash := ""
	if ctBytes, cErr := hex.DecodeString(offer.CiphertextHex); cErr == nil && len(ctBytes) > 0 {
		if h, sErr := s.mem.StoreArtifactInBstore(ctBytes); sErr == nil {
			bstoreHash = h
		}
	}

	id, err := core.NewTraceUUIDv7()
	if err != nil {
		return nil, err
	}
	title := strings.TrimSpace(in.Title)
	if title == "" {
		title = fmt.Sprintf("Law Book — %s", shard)
	}
	var sellerHandle string
	fp := s.mem.SignerFingerProof()
	if fp != nil {
		sellerHandle = fp.Handle
	}
	listing := LawBookListing{
		ID:                id,
		Shard:             shard,
		Title:             title,
		Description:       strings.TrimSpace(in.Description),
		PriceSats:         in.PriceSats,
		SellerPub:         sellerPubHex,
		SellerHandle:      sellerHandle,
		SellerFingerProof: fp,
		BstoreHashHex:     bstoreHash,
		Manifest:          *man,
		LeafHex:           leafHex,
		Offer:             *offer,
		PublishedAt:       now,
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	listings := s.loadListingsLocked()
	listings = append(listings, listing)
	if err := s.mem.DB().SetJSON("verdictstore:listings", listings); err != nil {
		return nil, err
	}
	if err := s.mem.DB().SetJSON("verdictstore:secret:"+id, map[string]string{
		"keyHex": hex.EncodeToString(contentKey[:]),
	}); err != nil {
		return nil, err
	}
	return &listing, nil
}

// ListCatalog returns all published signed Law Book listings.
func (s *Store) ListCatalog() ([]LawBookListing, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.loadListingsLocked(), nil
}

// GetListing looks up one published Law Book listing by ID.
func (s *Store) GetListing(id string) (*LawBookListing, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	for _, l := range s.loadListingsLocked() {
		if l.ID == id {
			cp := l
			return &cp, nil
		}
	}
	return nil, fmt.Errorf("verdictstore: listing %q not found", id)
}

func buildDisclosureSaleParams(listing *LawBookListing, buyerPubHex string) (contracts.DisclosureSaleParams, []byte, error) {
	_, buyerPubBytes, err := core.ParseStrictCompressedPubKey(strings.TrimSpace(buyerPubHex))
	if err != nil {
		return contracts.DisclosureSaleParams{}, nil, fmt.Errorf("verdictstore: invalid buyerPubHex: %w", err)
	}
	sellerPKH, err := hex.DecodeString(listing.Offer.Config.SellerPKH)
	if err != nil {
		return contracts.DisclosureSaleParams{}, nil, err
	}
	hWrapped, err := hex.DecodeString(listing.Offer.Config.HWrapped)
	if err != nil {
		return contracts.DisclosureSaleParams{}, nil, err
	}
	return contracts.DisclosureSaleParams{
		SellerPKH:    sellerPKH,
		Price:        listing.Offer.Config.Price,
		HWrapped:     hWrapped,
		RefundAfter:  listing.Offer.Config.RefundAfter,
		MaxFee:       listing.Offer.Config.MaxFee,
		DepositorPKH: core.Hash160(buyerPubBytes),
	}, buyerPubBytes, nil
}

// CreateOrder verifies the seller's signed DisclosureSale offer and encodes the exact L1 Rúnar
// DisclosureSale escrow locking script binding (SellerPKH, Price, hWrapped, RefundAfter, MaxFee, BuyerPKH).
func (s *Store) CreateOrder(_ context.Context, in CreateOrderInput) (*LawBookOrder, error) {
	listing, err := s.GetListing(strings.TrimSpace(in.ListingID))
	if err != nil {
		return nil, err
	}
	if err := contracts.VerifySaleOffer(&listing.Offer, "", listing.LeafHex); err != nil {
		return nil, fmt.Errorf("verdictstore: offer signature/commitment invalid: %w", err)
	}
	params, buyerPubBytes, err := buildDisclosureSaleParams(listing, in.BuyerPubHex)
	if err != nil {
		return nil, err
	}
	escrowScript, err := contracts.EncodeDisclosureSaleLockingScript(params)
	if err != nil {
		return nil, fmt.Errorf("verdictstore: encode DisclosureSale escrow script: %w", err)
	}
	orderID, err := core.NewTraceUUIDv7()
	if err != nil {
		return nil, err
	}
	order := LawBookOrder{
		OrderID:            orderID,
		ListingID:          listing.ID,
		Shard:              listing.Shard,
		BuyerPubHex:        hex.EncodeToString(buyerPubBytes),
		SellerPubHex:       listing.SellerPub,
		PriceSats:          listing.PriceSats,
		RequiredEscrowSats: params.RequiredEscrowSatoshis(),
		EscrowScriptHex:    hex.EncodeToString(escrowScript.Bytes()),
		KeyCommitment:      listing.Offer.KeyCommitment,
		Status:             "escrow_pending",
		CreatedAt:          time.Now().Unix(),
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	orders := s.loadOrdersLocked()
	orders = append(orders, order)
	if err := s.mem.DB().SetJSON("verdictstore:orders", orders); err != nil {
		return nil, err
	}
	return &order, nil
}

// FundOrderEscrow funds a real SpendGuard-checked L1 Rúnar DisclosureSale escrow UTXO for `orderID`
// using the local node's wallet (convenience wrapper over `FundOrderEscrowWithChain`).
func (s *Store) FundOrderEscrow(ctx context.Context, orderID string) (*LawBookOrder, error) {
	return s.FundOrderEscrowWithChain(ctx, s.mem.Chain(), orderID)
}

// FundOrderEscrowWithChain builds, SpendGuard-checks, and broadcasts a real L1 BSV transaction locking
// `order.RequiredEscrowSats` into `order.EscrowScriptHex` using `buyerChain`.
func (s *Store) FundOrderEscrowWithChain(ctx context.Context, buyerChain *chain.Port, orderID string) (*LawBookOrder, error) {
	if buyerChain == nil {
		return nil, errors.New("verdictstore: buyerChain is required to fund DisclosureSale escrow")
	}
	cleanID := strings.TrimSpace(orderID)
	s.mu.RLock()
	orders := s.loadOrdersLocked()
	idx := -1
	for i := range orders {
		if orders[i].OrderID == cleanID {
			idx = i
			break
		}
	}
	var order LawBookOrder
	if idx >= 0 {
		order = orders[idx]
	}
	s.mu.RUnlock()
	if idx < 0 {
		return nil, fmt.Errorf("verdictstore: order %q not found", cleanID)
	}
	rawLock, err := hex.DecodeString(order.EscrowScriptHex)
	if err != nil || len(rawLock) == 0 {
		return nil, errors.New("verdictstore: invalid order escrowScriptHex")
	}
	lockScript := script.Script(rawLock)
	tx, beef, feeSats, spendSats, err := buyerChain.BuildFundedTxWithMeta(
		ctx,
		[]*transaction.TransactionOutput{{Satoshis: order.RequiredEscrowSats, LockingScript: &lockScript}},
		fmt.Sprintf("nektar DisclosureSale escrow %s", order.OrderID),
		[]string{"verdictstore", "escrow"},
	)
	if err != nil {
		return nil, fmt.Errorf("verdictstore: build escrow funding tx: %w", err)
	}
	txid, err := buyerChain.Broadcast(ctx, tx, feeSats, spendSats)
	if err != nil {
		return nil, fmt.Errorf("verdictstore: broadcast escrow funding tx: %w", err)
	}
	if tx.MerklePath != nil || len(beef) == 0 {
		if freshBeef, bErr := chain.SafeAtomicBEEF(tx); bErr == nil && len(freshBeef) > 0 {
			beef = freshBeef
		}
	}
	matchedVout := uint32(0)
	foundOut := false
	for vi, out := range tx.Outputs {
		if out != nil && out.LockingScript != nil && bytes.Equal(*out.LockingScript, rawLock) && out.Satoshis >= order.RequiredEscrowSats {
			matchedVout = uint32(vi) // #nosec G115 -- bounded by tx.Outputs length
			foundOut = true
			break
		}
	}
	if !foundOut {
		return nil, errors.New("verdictstore: broadcast escrow tx missing expected DisclosureSale output")
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	orders = s.loadOrdersLocked()
	for i := range orders {
		if orders[i].OrderID == cleanID {
			orders[i].EscrowTxID = txid
			orders[i].EscrowVout = matchedVout
			orders[i].EscrowBeefHex = hex.EncodeToString(beef)
			orders[i].Status = "escrow_funded"
			if err := s.mem.DB().SetJSON("verdictstore:orders", orders); err != nil {
				return nil, err
			}
			cp := orders[i]
			return &cp, nil
		}
	}
	return nil, fmt.Errorf("verdictstore: order %q disappeared during escrow funding", cleanID)
}

// CompleteOrderAndUnlock validates payment settlement strictly via SPV-verified L1 DisclosureSale escrow BEEF
// (executing and broadcasting the real atomic Chronicle-VM-verified `DisclosureSale.Buy` key-reveal transaction!)
// OR a constant-time HMAC enterprise checkout token, decrypts the `.zip` via `contracts.ClaimKeyedSale`,
// and runs full offline `verifycore.VerifyLawBookZip` before returning.
func (s *Store) CompleteOrderAndUnlock(ctx context.Context, in CompleteOrderInput) (*LawBookUnlockResult, error) {
	orderID := strings.TrimSpace(in.OrderID)
	if orderID == "" {
		return nil, errors.New("verdictstore: orderId is required")
	}
	isFiatCheckout := s.VerifyCheckoutToken(in.CheckoutToken, orderID)

	s.mu.Lock()
	defer s.mu.Unlock()
	orders := s.loadOrdersLocked()
	idx := -1
	for i := range orders {
		if orders[i].OrderID == orderID {
			idx = i
			break
		}
	}
	if idx < 0 {
		return nil, fmt.Errorf("verdictstore: order %q not found", orderID)
	}
	order := orders[idx]
	var listing *LawBookListing
	for _, l := range s.loadListingsLocked() {
		if l.ID == order.ListingID {
			cp := l
			listing = &cp
			break
		}
	}
	if listing == nil {
		return nil, fmt.Errorf("verdictstore: listing %q missing", order.ListingID)
	}
	var sec map[string]string
	ok, err := s.mem.DB().GetJSON("verdictstore:secret:"+listing.ID, &sec)
	if err != nil || !ok || sec["keyHex"] == "" {
		return nil, errors.New("verdictstore: seller BRC-369 content key unavailable")
	}
	rawKey, err := hex.DecodeString(sec["keyHex"])
	if err != nil {
		return nil, err
	}

	var buyTxID, buyBeefHex, settlementRef string
	if isFiatCheckout {
		settlementRef = "checkout_token"
	} else {
		buyTxID, buyBeefHex, err = s.verifyEscrowAndBroadcastAtomicBuyLocked(ctx, &order, listing, in, rawKey)
		if err != nil {
			return nil, err
		}
		settlementRef = buyTxID
	}

	zipBytes, err := contracts.ClaimKeyedSale(&listing.Offer, rawKey)
	if err != nil {
		return nil, fmt.Errorf("verdictstore: BRC-369 ClaimKeyedSale failed: %w", err)
	}
	verified, err := verifycore.VerifyLawBookZip(zipBytes, listing.SellerPub)
	if err != nil || !verified.OK || !verified.SignatureVerified {
		return nil, fmt.Errorf("verdictstore: unlocked Law Book failed offline verification: %w", err)
	}
	if !strings.EqualFold(verified.Manifest.ABoxRoot, listing.Manifest.ABoxRoot) ||
		!strings.EqualFold(verified.Manifest.RulesRoot, listing.Manifest.RulesRoot) {
		return nil, errors.New("verdictstore: unlocked Law Book roots mismatch advertised listing")
	}

	order.Status = "completed"
	order.BuyTxID = buyTxID
	order.BuyBeefHex = buyBeefHex
	order.SettlementRef = settlementRef
	order.CompletedAt = time.Now().Unix()
	orders[idx] = order
	if err := s.mem.DB().SetJSON("verdictstore:orders", orders); err != nil {
		return nil, err
	}
	return &LawBookUnlockResult{
		Order:          order,
		ReleasedKeyHex: sec["keyHex"],
		BuyTxID:        buyTxID,
		BuyBeefHex:     buyBeefHex,
		ZipBytes:       zipBytes,
		Verified:       verified,
	}, nil
}

func (s *Store) verifyEscrowAndBroadcastAtomicBuyLocked(
	ctx context.Context,
	order *LawBookOrder,
	listing *LawBookListing,
	in CompleteOrderInput,
	rawKey []byte,
) (buyTxID, buyBeefHex string, err error) {
	escrowBeefHex := strings.TrimSpace(in.EscrowBeefHex)
	escrowVout := in.EscrowVout
	if escrowBeefHex == "" && order.EscrowBeefHex != "" {
		ref := strings.TrimSpace(in.SettlementRef)
		if ref == "" || strings.EqualFold(ref, order.EscrowTxID) {
			escrowBeefHex = order.EscrowBeefHex
			escrowVout = order.EscrowVout
		}
	}
	if escrowBeefHex == "" {
		return "", "", ErrEscrowUnverified
	}
	rawBeef, err := hex.DecodeString(escrowBeefHex)
	if err != nil || len(rawBeef) == 0 {
		return "", "", fmt.Errorf("%w: invalid escrowBeefHex", ErrEscrowUnverified)
	}
	pv, err := s.mem.Chain().VerifyPaymentBEEF(ctx, rawBeef, chain.PaymentVerifyOpts{
		ExpectedAmountSats:       order.RequiredEscrowSats,
		AllowZeroConf:            true,
		ZeroConfMaxSats:          max(order.RequiredEscrowSats, 100_000_000),
		ZeroConfMaxAggregateSats: max(order.RequiredEscrowSats*16, 1_000_000_000),
		MaxUnconfirmedAncestors:  chain.DefaultMaxUnconfirmedAncestors,
	})
	if err != nil {
		return "", "", fmt.Errorf("%w: SPV verification failed: %w", ErrEscrowUnverified, err)
	}
	if pv == nil || pv.Tx == nil || (!pv.SettledAtDepth && !pv.ZeroConfEligible) {
		return "", "", fmt.Errorf("%w: SPV verification failed: transaction not settled or zero-conf eligible", ErrEscrowUnverified)
	}
	wantScript, err := hex.DecodeString(order.EscrowScriptHex)
	if err != nil || int(escrowVout) >= len(pv.Tx.Outputs) || pv.Tx.Outputs[escrowVout] == nil || pv.Tx.Outputs[escrowVout].LockingScript == nil {
		return "", "", fmt.Errorf("%w: escrow vout %d missing", ErrEscrowUnverified, escrowVout)
	}
	escOut := pv.Tx.Outputs[escrowVout]
	if !bytes.Equal(*escOut.LockingScript, wantScript) || escOut.Satoshis < order.RequiredEscrowSats {
		return "", "", fmt.Errorf("%w: output script or satoshis (%d < %d) mismatch DisclosureSale escrow",
			ErrEscrowUnverified, escOut.Satoshis, order.RequiredEscrowSats)
	}
	params, _, err := buildDisclosureSaleParams(listing, order.BuyerPubHex)
	if err != nil {
		return "", "", err
	}
	minerFee := min(params.MaxFee, uint64(300))
	buyTx, err := contracts.BuildDisclosureSaleBuyTx(pv.Tx, escrowVout, params, rawKey, minerFee)
	if err != nil {
		return "", "", fmt.Errorf("%w: build atomic DisclosureSale.Buy tx: %w", ErrEscrowUnverified, err)
	}
	txid, err := s.mem.Chain().Broadcast(ctx, buyTx, minerFee, 0)
	if err != nil {
		return "", "", fmt.Errorf("verdictstore: broadcast atomic DisclosureSale.Buy tx: %w", err)
	}
	buyBeef, err := chain.SafeAtomicBEEF(buyTx)
	if err != nil {
		return "", "", fmt.Errorf("verdictstore: encode DisclosureSale.Buy AtomicBEEF: %w", err)
	}
	order.EscrowTxID = pv.TxID
	order.EscrowVout = escrowVout
	order.EscrowBeefHex = escrowBeefHex
	return txid, hex.EncodeToString(buyBeef), nil
}

// ComputeCheckoutToken computes a deterministic HMAC-SHA256 enterprise checkout token binding `subject`
// (e.g. orderID, principalPubHex, or "adjudicate") to the operator's fiat billing webhook secret.
func ComputeCheckoutToken(secret, subject string) string {
	mac := hmac.New(sha256.New, []byte(secret))
	_, _ = mac.Write([]byte("nektar:checkout:v1:"))
	_, _ = mac.Write([]byte(strings.TrimSpace(subject)))
	return hex.EncodeToString(mac.Sum(nil))
}

// VerifyCheckoutToken checks a fiat/enterprise checkout token in constant time.
func (s *Store) VerifyCheckoutToken(token, subject string) bool {
	s.mu.RLock()
	secret := strings.TrimSpace(s.cfg.CheckoutHMACSecret)
	s.mu.RUnlock()
	if secret == "" || strings.TrimSpace(token) == "" {
		return false
	}
	want := ComputeCheckoutToken(secret, subject)
	return hmac.Equal([]byte(strings.ToLower(strings.TrimSpace(token))), []byte(want))
}

type brc105PaymentEnvelope struct {
	DerivationPrefix string `json:"derivationPrefix,omitempty"`
	DerivationSuffix string `json:"derivationSuffix,omitempty"`
	Transaction      string `json:"transaction,omitempty"` // base64 AtomicBEEF
	BeefHex          string `json:"beefHex,omitempty"`     // optional hex AtomicBEEF
}

// BuildBRC105PaymentHeader builds, SpendGuard-checks, and broadcasts a real funded AtomicBEEF BSV
// payment transaction paying `sats` to `sellerPubHex`'s P2PKH locking script and returns the JSON
// `x-bsv-payment` header value accepted by `MeteredAdjudicateMiddleware`.
func BuildBRC105PaymentHeader(ctx context.Context, buyerChain *chain.Port, sellerPubHex string, sats uint64) (string, error) {
	return BuildBRC105PaymentHeaderWithMemo(ctx, buyerChain, sellerPubHex, sats, "")
}

// BuildBRC105PaymentHeaderWithMemo builds a real SPV AtomicBEEF BRC-105 payment header, optionally
// binding a request-specific memo (e.g. "offerId|rulesRoot|queryHash") into the derivation suffix.
func BuildBRC105PaymentHeaderWithMemo(ctx context.Context, buyerChain *chain.Port, sellerPubHex string, sats uint64, memo string) (string, error) {
	if buyerChain == nil {
		return "", errors.New("verdictstore: buyerChain is required")
	}
	if sats == 0 {
		return "", errors.New("verdictstore: sats must be > 0")
	}
	_, sellerBytes, err := core.ParseStrictCompressedPubKey(strings.TrimSpace(sellerPubHex))
	if err != nil {
		return "", fmt.Errorf("verdictstore: invalid sellerPubHex: %w", err)
	}
	lockBytes := core.P2PKHLockScript(core.Hash160(sellerBytes))
	lockScript := script.Script(lockBytes)
	tx, beef, feeSats, spendSats, err := buyerChain.BuildFundedTxWithMeta(
		ctx,
		[]*transaction.TransactionOutput{{Satoshis: sats, LockingScript: &lockScript}},
		fmt.Sprintf("nektar BRC-105 verdict payment (%d sats)", sats),
		[]string{"brc105", "adjudicate"},
	)
	if err != nil {
		return "", err
	}
	if _, err := buyerChain.Broadcast(ctx, tx, feeSats, spendSats); err != nil {
		return "", err
	}
	if tx.MerklePath != nil || len(beef) == 0 {
		if fresh, bErr := chain.SafeAtomicBEEF(tx); bErr == nil && len(fresh) > 0 {
			beef = fresh
		}
	}
	suffixRaw := tx.TxID().String()[:16]
	if cleanMemo := strings.TrimSpace(memo); cleanMemo != "" {
		sum := sha256.Sum256([]byte(cleanMemo))
		suffixRaw = suffixRaw + ":" + hex.EncodeToString(sum[:8])
	}
	rawJSON, err := json.Marshal(brc105PaymentEnvelope{
		DerivationPrefix: base64.StdEncoding.EncodeToString([]byte("nektar-verdict-v1")),
		DerivationSuffix: base64.StdEncoding.EncodeToString([]byte(suffixRaw)),
		Transaction:      base64.StdEncoding.EncodeToString(beef),
	})
	if err != nil {
		return "", err
	}
	return string(rawJSON), nil
}

func (s *Store) verifyBRC105PaymentHeader(ctx context.Context, rawHeader string, requiredSats uint64, queryHash string) (txID string, paidSats uint64, cached *brc105CachedBody, err error) {
	if len(rawHeader) == 0 || len(rawHeader) > 256<<10 {
		return "", 0, nil, errors.New("verdictstore: missing or oversized x-bsv-payment header")
	}
	var env brc105PaymentEnvelope
	if err := json.Unmarshal([]byte(rawHeader), &env); err != nil {
		return "", 0, nil, fmt.Errorf("verdictstore: malformed x-bsv-payment JSON: %w", err)
	}
	var rawBeef []byte
	switch {
	case strings.TrimSpace(env.Transaction) != "":
		rawBeef, err = base64.StdEncoding.DecodeString(strings.TrimSpace(env.Transaction))
		if err != nil || len(rawBeef) == 0 {
			return "", 0, nil, errors.New("verdictstore: invalid base64 AtomicBEEF in x-bsv-payment.transaction")
		}
	case strings.TrimSpace(env.BeefHex) != "":
		rawBeef, err = hex.DecodeString(strings.TrimSpace(env.BeefHex))
		if err != nil || len(rawBeef) == 0 {
			return "", 0, nil, errors.New("verdictstore: invalid hex AtomicBEEF in x-bsv-payment.beefHex")
		}
	default:
		return "", 0, nil, errors.New("verdictstore: x-bsv-payment missing AtomicBEEF transaction")
	}
	_, parsedTx, _, pErr := guard.ParseBEEF(rawBeef, guard.DefaultBound)
	if pErr != nil || parsedTx == nil {
		return "", 0, nil, fmt.Errorf("verdictstore: invalid AtomicBEEF: %w", pErr)
	}
	if queryHash != "" {
		parsedTxID := parsedTx.TxID().String()
		s.mu.Lock()
		nowFast := time.Now()
		s.pruneIdempotentBodiesLocked(nowFast)
		if prev, seen := s.idempotentBodies[parsedTxID]; seen &&
			prev.QueryHash == queryHash &&
			prev.PaidSats >= requiredSats &&
			len(prev.ResponseBody) > 0 &&
			nowFast.Before(prev.ExpiresAt) {
			cp := prev
			s.mu.Unlock()
			return parsedTxID, prev.PaidSats, &cp, nil
		}
		s.mu.Unlock()
	}
	pv, err := s.mem.Chain().VerifyPaymentBEEF(ctx, rawBeef, chain.PaymentVerifyOpts{
		ExpectedAmountSats:       requiredSats,
		AllowZeroConf:            true,
		ZeroConfMaxSats:          max(requiredSats, 10_000_000),
		ZeroConfMaxAggregateSats: max(requiredSats*128, 100_000_000),
		MaxUnconfirmedAncestors:  chain.DefaultMaxUnconfirmedAncestors,
		TrackOnZeroConf:          true,
	})
	if err != nil {
		return "", 0, nil, fmt.Errorf("verdictstore: BRC-105 payment SPV verification failed: %w", err)
	}
	if pv == nil || pv.Tx == nil || (!pv.SettledAtDepth && !pv.ZeroConfEligible) {
		return "", 0, nil, errors.New("verdictstore: BRC-105 payment SPV verification failed: transaction not settled or zero-conf eligible")
	}
	sellerPub, err := s.mem.Chain().SigningPubKey(ctx)
	if err != nil || sellerPub == nil {
		return "", 0, nil, errors.New("verdictstore: seller signing pubkey unavailable")
	}
	wantScript := core.P2PKHLockScript(core.Hash160(sellerPub.Compressed()))
	for _, out := range pv.Tx.Outputs {
		if out != nil && out.LockingScript != nil && bytes.Equal(*out.LockingScript, wantScript) && out.Satoshis >= requiredSats {
			paidSats = out.Satoshis
			break
		}
	}
	if paidSats < requiredSats {
		return "", 0, nil, fmt.Errorf("verdictstore: BRC-105 payment outputs do not pay >= %d sats to judge P2PKH", requiredSats)
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	nowTime := time.Now()
	s.pruneIdempotentBodiesLocked(nowTime)

	// 1. Check strictly bounded in-memory retry cache for identical (txid, queryHash).
	if prev, seen := s.idempotentBodies[pv.TxID]; seen {
		if queryHash != "" && prev.QueryHash == queryHash && len(prev.ResponseBody) > 0 && nowTime.Before(prev.ExpiresAt) {
			cp := prev
			return pv.TxID, prev.PaidSats, &cp, nil
		}
		if prev.QueryHash != "" && queryHash != "" && prev.QueryHash != queryHash {
			return "", 0, nil, ErrBRC105PaymentReplayed
		}
		return "", 0, nil, errors.New("verdictstore: replayed BRC-105 payment transaction rejected")
	}

	// 2. Durable SQLite anti-replay check (survives process restarts with zero response-body bloat).
	var usedMeta map[string]brc105UsedTxMeta
	_, _ = s.mem.DB().GetJSON(kvUsedBRC105TxMeta, &usedMeta)
	if usedMeta == nil {
		usedMeta = make(map[string]brc105UsedTxMeta)
	}
	if prevMeta, replay := usedMeta[pv.TxID]; replay {
		if prevMeta.QueryHash != "" && queryHash != "" && prevMeta.QueryHash != queryHash {
			return "", 0, nil, ErrBRC105PaymentReplayed
		}
		return "", 0, nil, errors.New("verdictstore: replayed BRC-105 payment transaction rejected")
	}
	var usedLegacy map[string]int64
	_, _ = s.mem.DB().GetJSON(kvUsedBRC105TxIDs, &usedLegacy)
	if usedLegacy == nil {
		usedLegacy = make(map[string]int64)
	}
	if _, replay := usedLegacy[pv.TxID]; replay {
		return "", 0, nil, errors.New("verdictstore: replayed BRC-105 payment transaction rejected")
	}

	nowUnix := nowTime.Unix()
	usedLegacy[pv.TxID] = nowUnix
	if err := s.mem.DB().SetJSON(kvUsedBRC105TxIDs, usedLegacy); err != nil {
		return "", 0, nil, err
	}
	usedMeta[pv.TxID] = brc105UsedTxMeta{
		QueryHash: queryHash,
		PaidSats:  paidSats,
		CreatedAt: nowUnix,
	}
	if err := s.mem.DB().SetJSON(kvUsedBRC105TxMeta, usedMeta); err != nil {
		return "", 0, nil, err
	}
	return pv.TxID, paidSats, nil, nil
}

func (s *Store) pruneIdempotentBodiesLocked(now time.Time) {
	if s.idempotentBodies == nil {
		s.idempotentBodies = make(map[string]brc105CachedBody)
		s.idempotentBytes = 0
		return
	}
	for k, v := range s.idempotentBodies {
		if !now.Before(v.ExpiresAt) {
			s.idempotentBytes -= len(v.ResponseBody)
			delete(s.idempotentBodies, k)
		}
	}
	if s.idempotentBytes < 0 {
		s.idempotentBytes = 0
	}
}

func (s *Store) storeBRC105IdempotentResponse(txID, queryHash string, paidSats uint64, status int, body []byte) {
	if txID == "" || queryHash == "" || status != http.StatusOK || len(body) == 0 || len(body) > maxBRC105SingleBodyBytes {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	now := time.Now()
	s.pruneIdempotentBodiesLocked(now)

	// Evict oldest cached bodies until both count and total byte budgets have headroom.
	for len(s.idempotentBodies) >= maxBRC105BodyCount || s.idempotentBytes+len(body) > maxBRC105BodyTotalBytes {
		oldestKey := ""
		var oldestTime time.Time
		for k, v := range s.idempotentBodies {
			if oldestKey == "" || v.StoredAt.Before(oldestTime) {
				oldestKey = k
				oldestTime = v.StoredAt
			}
		}
		if oldestKey == "" {
			break
		}
		s.idempotentBytes -= len(s.idempotentBodies[oldestKey].ResponseBody)
		delete(s.idempotentBodies, oldestKey)
	}
	if s.idempotentBytes < 0 {
		s.idempotentBytes = 0
	}
	cp := make([]byte, len(body))
	copy(cp, body)
	s.idempotentBodies[txID] = brc105CachedBody{
		TxID:         txID,
		QueryHash:    queryHash,
		PaidSats:     paidSats,
		StatusCode:   status,
		ResponseBody: cp,
		ExpiresAt:    now.Add(maxBRC105BodyTTL),
		StoredAt:     now,
	}
	s.idempotentBytes += len(cp)
}

type responseCaptureWriter struct {
	http.ResponseWriter
	status int
	buf    bytes.Buffer
}

func (rw *responseCaptureWriter) WriteHeader(code int) {
	rw.status = code
	rw.ResponseWriter.WriteHeader(code)
}

func (rw *responseCaptureWriter) Write(p []byte) (int, error) {
	if rw.status == 0 {
		rw.status = http.StatusOK
	}
	if rw.buf.Len()+len(p) <= 2<<20 {
		_, _ = rw.buf.Write(p)
	}
	return rw.ResponseWriter.Write(p)
}

func computeBRC105RequestQueryHash(body []byte) string {
	trimmed := bytes.TrimSpace(body)
	if len(trimmed) == 0 {
		return ""
	}
	var m map[string]any
	if json.Unmarshal(trimmed, &m) == nil && len(m) > 0 {
		if canon, err := core.CanonicalJSON(m); err == nil {
			sum := sha256.Sum256(canon)
			return hex.EncodeToString(sum[:])
		}
	}
	sum := sha256.Sum256(trimmed)
	return hex.EncodeToString(sum[:])
}

// MeteredAdjudicateMiddleware enforces BRC-105 HTTP 402 pay-per-verdict metering when VerdictPriceSats > 0.
// Accepts ONLY a cryptographically SPV-verified `x-bsv-payment` AtomicBEEF header (BRC-105) or a constant-time
// HMAC `X-Nektar-Checkout-Token` header. Supports idempotent retries for identical (txid, queryHash).
func (s *Store) MeteredAdjudicateMiddleware(next http.Handler) http.Handler {
	return s.MeteredAdjudicateMiddlewareWithValidator(nil, next)
}

// MeteredBatchAdjudicateMiddleware enforces Validate-Before-Charge atomic BRC-105 HTTP 402 metering for
// multi-query adjudication batches (1..32 queries billed in ONE single BSV transaction).
func (s *Store) MeteredBatchAdjudicateMiddleware(validateFn BRC105RequestValidator, next http.Handler) http.Handler {
	return s.MeteredAdjudicateMiddlewareWithValidator(validateFn, next)
}

// MeteredAdjudicateMiddlewareWithValidator enforces bounded request body reading, Validate-Before-Charge
// pre-flight syntax & allowlist validation, per-txid inflight deduplication, 409 ERR_PAYMENT_REPLAYED
// cross-query replay rejection, and idempotent retry caching for identical (txid, queryHash).
func (s *Store) MeteredAdjudicateMiddlewareWithValidator(validateFn BRC105RequestValidator, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s.mu.RLock()
		price := s.cfg.VerdictPriceSats
		resolver := s.offerPriceResolver
		s.mu.RUnlock()
		if price == 0 && resolver == nil {
			next.ServeHTTP(w, r)
			return
		}
		if s.VerifyCheckoutToken(r.Header.Get("X-Nektar-Checkout-Token"), "adjudicate") {
			next.ServeHTTP(w, r)
			return
		}
		var reqBody []byte
		if r.Body != nil {
			r.Body = http.MaxBytesReader(w, r.Body, 1<<20)
			var readErr error
			reqBody, readErr = io.ReadAll(r.Body)
			if readErr != nil {
				var maxErr *http.MaxBytesError
				if errors.As(readErr, &maxErr) {
					w.Header().Set("Content-Type", "application/json")
					w.WriteHeader(http.StatusRequestEntityTooLarge)
					_, _ = w.Write([]byte(`{"code":"ERR_BODY_TOO_LARGE","error":"request body exceeds 1 MiB limit"}`))
					return
				}
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(http.StatusBadRequest)
				_, _ = w.Write([]byte(`{"code":"ERR_READ_BODY","error":"failed to read request body"}`))
				return
			}
			r.Body = io.NopCloser(bytes.NewReader(reqBody))
		}
		if price == 0 && resolver != nil {
			price = resolver(r, reqBody)
		}
		if price == 0 {
			next.ServeHTTP(w, r)
			return
		}

		// Validate-Before-Charge: reject malformed queries or disallowed shards BEFORE touching x-bsv-payment!
		queryCount := 1
		if validateFn != nil {
			qc, errStatus, vErr := validateFn(r, reqBody)
			if vErr != nil {
				if errStatus == 0 {
					errStatus = http.StatusBadRequest
				}
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(errStatus)
				_ = json.NewEncoder(w).Encode(map[string]string{
					"code":  "ERR_PREFLIGHT_VALIDATION_FAILED",
					"error": vErr.Error(),
				})
				return
			}
			if qc > 1 {
				queryCount = qc
			}
		}

		requiredSats := price * uint64(queryCount)
		qHash := computeBRC105RequestQueryHash(reqBody)

		if payHdr := strings.TrimSpace(r.Header.Get("x-bsv-payment")); payHdr != "" {
			peekTx := peekBRC105TxIDFromHeader(payHdr)
			release := s.acquireBRC105TxLock(peekTx)
			defer release()

			txID, paidSats, cached, err := s.verifyBRC105PaymentHeader(r.Context(), payHdr, requiredSats, qHash)
			if errors.Is(err, ErrBRC105PaymentReplayed) {
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(http.StatusConflict)
				_ = json.NewEncoder(w).Encode(map[string]string{
					"code":  "ERR_PAYMENT_REPLAYED",
					"error": err.Error(),
				})
				return
			}
			if err == nil {
				w.Header().Set("x-bsv-payment-satoshis-paid", strconv.FormatUint(paidSats, 10))
				w.Header().Set("x-bsv-payment-txid", txID)
				if queryCount > 1 {
					w.Header().Set("x-nektar-batch-count", strconv.Itoa(queryCount))
				}
				if cached != nil {
					w.Header().Set("Content-Type", "application/json")
					w.Header().Set("x-bsv-payment-idempotent-replay", "true")
					w.WriteHeader(cached.StatusCode)
					_, _ = w.Write(cached.ResponseBody)
					return
				}
				paidCtx := context.WithValue(r.Context(), brc105PaidCtxKey{}, BRC105PaymentContext{
					TxID:       txID,
					PaidSats:   paidSats,
					QueryHash:  qHash,
					QueryCount: queryCount,
				})
				rec := &responseCaptureWriter{ResponseWriter: w}
				next.ServeHTTP(rec, r.WithContext(paidCtx))
				s.storeBRC105IdempotentResponse(txID, qHash, paidSats, rec.status, rec.buf.Bytes())
				return
			}
		}
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("x-bsv-payment-version", "1.0")
		w.Header().Set("x-bsv-payment-protocol", "BRC-105")
		w.Header().Set("x-bsv-payment-satoshis-required", strconv.FormatUint(requiredSats, 10))
		w.Header().Set("x-bsv-payment-derivation-prefix", base64.StdEncoding.EncodeToString([]byte("nektar-verdict-v1")))
		if queryCount > 1 {
			w.Header().Set("x-nektar-batch-count", strconv.Itoa(queryCount))
		}
		if pub, err := s.mem.Chain().SigningPubKey(r.Context()); err == nil && pub != nil {
			pubHex := hex.EncodeToString(pub.Compressed())
			w.Header().Set("x-bsv-payment-payee", pubHex)
			w.Header().Set("x-nektar-payee-pubkey", pubHex)
		}
		w.WriteHeader(http.StatusPaymentRequired)
		_, _ = fmt.Fprintf(w, `{"error":"payment_required","protocol":"BRC-105","satoshisRequired":%d,"queryCount":%d}`, requiredSats, queryCount)
	})
}

func (s *Store) loadListingsLocked() []LawBookListing {
	var out []LawBookListing
	_, _ = s.mem.DB().GetJSON("verdictstore:listings", &out)
	return out
}

func (s *Store) loadOrdersLocked() []LawBookOrder {
	var out []LawBookOrder
	_, _ = s.mem.DB().GetJSON("verdictstore:orders", &out)
	return out
}
