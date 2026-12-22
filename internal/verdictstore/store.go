package verdictstore

import (
	"bytes"
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"github.com/bsv-blockchain/go-sdk/script"
	"github.com/bsv-blockchain/go-sdk/transaction"
	"github.com/kryptokrates/nektar-core/chain"
	"github.com/kryptokrates/nektar-core/contracts"
	"github.com/kryptokrates/nektar-core/core"
	"github.com/kryptokrates/nektar-core/lattice"
	"github.com/kryptokrates/nektar/internal/judge"
	"github.com/kryptokrates/nektar/internal/verifycore"
	"net/http"
	"strings"
	"sync"
	"time"
)

const (
	defaultMaxFeeSats        = 500
	defaultOfferTTL          = 24 * time.Hour
	kvUsedBRC105TxIDs        = "verdictstore:used_brc105_txids"
	kvUsedBRC105TxMeta       = "verdictstore:used_brc105_txmeta_v1"
	maxBRC105BodyTTL         = 15 * time.Minute
	maxBRC105BodyCount       = 64
	maxBRC105BodyTotalBytes  = 8 << 20 // 8 MiB hard RAM cap for cached HTTP retry responses
	maxBRC105SingleBodyBytes = 1 << 20 // 1 MiB max per cached response body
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
	mem                *judge.Service
	cfg                Config
	offerPriceResolver BRC105OfferPriceResolver
	idempotentBodies   map[string]brc105CachedBody // strictly TTL- & byte-bounded in-memory retry body cache
	idempotentBytes    int
	inflightMu         sync.Mutex
	inflightTx         map[string]*brc105TxInflightEntry
	orderMu            sync.Mutex
	orderLocks         map[string]*sync.Mutex
}

// New creates a Formal Law Book & Verdict Store backed by mem.
func New(mem *judge.Service, cfg Config) (*Store, error) {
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
	exportKR, err := in.KeyRing, error(nil)
	if exportKR == nil {
		if exportKR, err = s.mem.IssueOwnerKeyRing(ctx, shard, 1, 0, nil, nil); err != nil {
			return nil, fmt.Errorf("verdictstore: issue scoped export KeyRing: %w", err)
		}
	}
	zipBytes, man, err := s.mem.ExportLawBookZip(ctx, shard, exportKR)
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
	unlock := s.lockOrder(cleanID)
	defer unlock()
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
	if order.Status != "escrow_pending" {
		return nil, fmt.Errorf("verdictstore: order %q is already in status %q (refusing double-funding)", cleanID, order.Status)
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
	cleanID := strings.TrimSpace(in.OrderID)
	if cleanID == "" {
		return nil, errors.New("verdictstore: orderId is required")
	}
	unlock := s.lockOrder(cleanID)
	defer unlock()
	orderID := cleanID
	isFiatCheckout := s.VerifyCheckoutToken(in.CheckoutToken, orderID)

	s.mu.RLock()
	orders := s.loadOrdersLocked()
	idx := -1
	for i := range orders {
		if orders[i].OrderID == orderID {
			idx = i
			break
		}
	}
	if idx < 0 {
		s.mu.RUnlock()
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
	s.mu.RUnlock()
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

	// Idempotency guard: if order already completed, return the unlocked Law Book without re-broadcasting.
	if order.Status == "completed" {
		zipBytes, cErr := contracts.ClaimKeyedSale(&listing.Offer, rawKey)
		if cErr != nil {
			return nil, fmt.Errorf("verdictstore: BRC-369 ClaimKeyedSale failed: %w", cErr)
		}
		verified, vErr := verifycore.VerifyLawBookZip(zipBytes, listing.SellerPub)
		if vErr != nil || !verified.OK || !verified.SignatureVerified {
			return nil, fmt.Errorf("verdictstore: unlocked Law Book failed offline verification: %w", vErr)
		}
		return &LawBookUnlockResult{
			Order:          order,
			ReleasedKeyHex: sec["keyHex"],
			BuyTxID:        order.BuyTxID,
			BuyBeefHex:     order.BuyBeefHex,
			ZipBytes:       zipBytes,
			Verified:       verified,
		}, nil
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

	s.mu.Lock()
	orders = s.loadOrdersLocked()
	for i := range orders {
		if orders[i].OrderID == orderID {
			order.Status = "completed"
			order.BuyTxID = buyTxID
			order.BuyBeefHex = buyBeefHex
			order.SettlementRef = settlementRef
			order.CompletedAt = time.Now().Unix()
			orders[i] = order
			break
		}
	}
	saveErr := s.mem.DB().SetJSON("verdictstore:orders", orders)
	s.mu.Unlock()
	if saveErr != nil {
		return nil, saveErr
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
	buyBeef, err := chain.SafeAtomicBEEF(buyTx)
	if err != nil {
		return "", "", fmt.Errorf("verdictstore: encode DisclosureSale.Buy AtomicBEEF: %w", err)
	}
	// Persist write-ahead BuyTxID / Escrow info BEFORE Broadcast so crash recovery never loses settlement proof.
	order.EscrowTxID = pv.TxID
	order.EscrowVout = escrowVout
	order.EscrowBeefHex = escrowBeefHex
	order.BuyTxID = buyTx.TxID().String()
	order.BuyBeefHex = hex.EncodeToString(buyBeef)
	s.mu.Lock()
	if curOrders := s.loadOrdersLocked(); len(curOrders) > 0 {
		for i := range curOrders {
			if curOrders[i].OrderID == order.OrderID {
				curOrders[i].EscrowTxID = order.EscrowTxID
				curOrders[i].EscrowVout = order.EscrowVout
				curOrders[i].EscrowBeefHex = order.EscrowBeefHex
				curOrders[i].BuyTxID = order.BuyTxID
				curOrders[i].BuyBeefHex = order.BuyBeefHex
				_ = s.mem.DB().SetJSON("verdictstore:orders", curOrders)
				break
			}
		}
	}
	s.mu.Unlock()
	txid, err := s.mem.Chain().Broadcast(ctx, buyTx, minerFee, 0)
	if err != nil {
		return "", "", fmt.Errorf("verdictstore: broadcast atomic DisclosureSale.Buy tx: %w", err)
	}
	return txid, order.BuyBeefHex, nil
}
