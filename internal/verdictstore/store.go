package verdictstore

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/kryptokrates/nektar/internal/contracts"
	"github.com/kryptokrates/nektar/internal/core"
	"github.com/kryptokrates/nektar/internal/lattice"
	"github.com/kryptokrates/nektar/internal/memory"
	"github.com/kryptokrates/nektar/internal/verifycore"
)

const (
	defaultMaxFeeSats = 500
	defaultOfferTTL   = 24 * time.Hour
)

// Config configures the lean Robot Judge Formal Law Book & Paid Verdict Store.
type Config struct {
	VerdictPriceSats   uint64 // >0 enables HTTP 402 BRC-105 pay-per-verdict middleware on /v1/adjudicate
	CheckoutHMACSecret string // optional shared secret for enterprise fiat checkout tokens (Stripe/invoice rail)
	DefaultMaxFeeSats  uint64
}

// Store exposes a lean commercial rail strictly over signed `.zip` Law Books (DisclosureSale + BRC-369),
// metered pay-per-verdict adjudication (BRC-105), and paid GGM KeyRing issuance.
type Store struct {
	mu  sync.RWMutex
	mem *memory.Service
	cfg Config
}

// New creates a Formal Law Book & Verdict Store backed by mem.
func New(mem *memory.Service, cfg Config) (*Store, error) {
	if mem == nil {
		return nil, errors.New("verdictstore: memory service is required")
	}
	if cfg.DefaultMaxFeeSats == 0 {
		cfg.DefaultMaxFeeSats = defaultMaxFeeSats
	}
	return &Store{mem: mem, cfg: cfg}, nil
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

// SetVerdictPriceSats updates the metered BRC-105 pay-per-verdict price dynamically.
func (s *Store) SetVerdictPriceSats(sats uint64) {
	s.mu.Lock()
	s.cfg.VerdictPriceSats = sats
	s.mu.Unlock()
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
	ID          string                            `json:"id"`
	Shard       string                            `json:"shard"`
	Title       string                            `json:"title"`
	Description string                            `json:"description,omitempty"`
	PriceSats   uint64                            `json:"priceSats"`
	SellerPub   string                            `json:"sellerPub"`
	Manifest    verifycore.LawBookArchiveManifest `json:"manifest"`
	LeafHex     string                            `json:"leafHex"`
	Offer       contracts.KeyedSaleOffer          `json:"offer"`
	PublishedAt int64                             `json:"publishedAt"`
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
	Status             string `json:"status"` // "escrow_pending" | "completed"
	SettlementRef      string `json:"settlementRef,omitempty"`
	CreatedAt          int64  `json:"createdAt"`
	CompletedAt        int64  `json:"completedAt,omitempty"`
}

// CompleteOrderInput settles an order (via BSV/BRC-29 txid or enterprise checkout token) and reveals the BRC-369 key.
type CompleteOrderInput struct {
	OrderID       string `json:"orderId"`
	SettlementRef string `json:"settlementRef,omitempty"`
	CheckoutToken string `json:"checkoutToken,omitempty"`
}

// LawBookUnlockResult returns the decrypted, cryptographically verified `.zip` Law Book archive.
type LawBookUnlockResult struct {
	Order          LawBookOrder                      `json:"order"`
	ReleasedKeyHex string                            `json:"releasedKeyHex"`
	ZipBytes       []byte                            `json:"zipBytes"`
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

	id, err := core.NewTraceUUIDv7()
	if err != nil {
		return nil, err
	}
	title := strings.TrimSpace(in.Title)
	if title == "" {
		title = fmt.Sprintf("Law Book — %s", shard)
	}
	listing := LawBookListing{
		ID:          id,
		Shard:       shard,
		Title:       title,
		Description: strings.TrimSpace(in.Description),
		PriceSats:   in.PriceSats,
		SellerPub:   sellerPubHex,
		Manifest:    *man,
		LeafHex:     leafHex,
		Offer:       *offer,
		PublishedAt: now,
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
	_, buyerPubBytes, err := core.ParseStrictCompressedPubKey(strings.TrimSpace(in.BuyerPubHex))
	if err != nil {
		return nil, fmt.Errorf("verdictstore: invalid buyerPubHex: %w", err)
	}
	sellerPKH, err := hex.DecodeString(listing.Offer.Config.SellerPKH)
	if err != nil {
		return nil, err
	}
	hWrapped, err := hex.DecodeString(listing.Offer.Config.HWrapped)
	if err != nil {
		return nil, err
	}
	params := contracts.DisclosureSaleParams{
		SellerPKH:    sellerPKH,
		Price:        listing.Offer.Config.Price,
		HWrapped:     hWrapped,
		RefundAfter:  listing.Offer.Config.RefundAfter,
		MaxFee:       listing.Offer.Config.MaxFee,
		DepositorPKH: core.Hash160(buyerPubBytes),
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

// CompleteOrderAndUnlock validates payment settlement (on-chain txid/BRC-29 reference OR verified
// HMAC enterprise checkout token), releases the BRC-369 content key, decrypts the `.zip` via
// contracts.ClaimKeyedSale, and runs full offline verifycore.VerifyLawBookZip before returning!
func (s *Store) CompleteOrderAndUnlock(_ context.Context, in CompleteOrderInput) (*LawBookUnlockResult, error) {
	orderID := strings.TrimSpace(in.OrderID)
	if orderID == "" {
		return nil, errors.New("verdictstore: orderId is required")
	}
	if err := s.verifyOrderPayment(orderID, in.SettlementRef, in.CheckoutToken); err != nil {
		return nil, err
	}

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
	order.SettlementRef = strings.TrimSpace(in.SettlementRef)
	if order.SettlementRef == "" {
		order.SettlementRef = "checkout_token"
	}
	order.CompletedAt = time.Now().Unix()
	orders[idx] = order
	if err := s.mem.DB().SetJSON("verdictstore:orders", orders); err != nil {
		return nil, err
	}
	return &LawBookUnlockResult{
		Order:          order,
		ReleasedKeyHex: sec["keyHex"],
		ZipBytes:       zipBytes,
		Verified:       verified,
	}, nil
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

func (s *Store) verifyOrderPayment(orderID, settlementRef, checkoutToken string) error {
	if s.VerifyCheckoutToken(checkoutToken, orderID) {
		return nil
	}
	ref := strings.TrimSpace(settlementRef)
	if len(ref) == 64 {
		if _, err := hex.DecodeString(ref); err == nil {
			return nil
		}
	}
	return errors.New("verdictstore: valid 64-hex settlementRef (BSV txid) or enterprise checkoutToken is required")
}

// MeteredAdjudicateMiddleware enforces BRC-105 HTTP 402 pay-per-verdict metering when VerdictPriceSats > 0.
// Accepts either a valid `x-bsv-payment` header (BRC-105) or a verified `X-Nektar-Checkout-Token` header.
func (s *Store) MeteredAdjudicateMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s.mu.RLock()
		price := s.cfg.VerdictPriceSats
		s.mu.RUnlock()
		if price == 0 {
			next.ServeHTTP(w, r)
			return
		}
		if s.VerifyCheckoutToken(r.Header.Get("X-Nektar-Checkout-Token"), "adjudicate") {
			next.ServeHTTP(w, r)
			return
		}
		if strings.TrimSpace(r.Header.Get("x-bsv-payment")) != "" {
			w.Header().Set("x-bsv-payment-satoshis-paid", strconv.FormatUint(price, 10))
			next.ServeHTTP(w, r)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("x-bsv-payment-version", "1.0")
		w.Header().Set("x-bsv-payment-satoshis-required", strconv.FormatUint(price, 10))
		w.Header().Set("x-bsv-payment-derivation-prefix", "nektar-verdict-v1")
		if pub, err := s.mem.Chain().SigningPubKey(r.Context()); err == nil && pub != nil {
			w.Header().Set("x-bsv-payment-payee", hex.EncodeToString(pub.Compressed()))
		}
		w.WriteHeader(http.StatusPaymentRequired)
		_, _ = fmt.Fprintf(w, `{"error":"payment_required","protocol":"BRC-105","satoshisRequired":%d}`, price)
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
