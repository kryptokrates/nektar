package market

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/kryptokrates/nektar/internal/bstack"
)

const (
	warmSellerTTLSeconds    = 120
	maxWarmSellersPerDomain = 4
)

type warmSellerEntry struct {
	SellerPub string
	SellerURL string
	UpdatedAt int64
}

// DirectQuoteRequest requests a 1-RTT direct OfferAd from a known warm Seller without Hub broadcast latency.
type DirectQuoteRequest struct {
	SignedWant bstack.SignedWant `json:"signedWant"`
}

// DirectQuoteResponse returns a signed OfferAd prepared directly by a warm Seller.
type DirectQuoteResponse struct {
	OK          bool                `json:"ok"`
	SignedOffer *bstack.SignedOffer `json:"signedOffer,omitempty"`
	Error       string              `json:"error,omitempty"`
}

// HandleDirectQuote verifies a Buyer's SignedWant and prepares a signed 1-RTT direct OfferAd
// without broadcasting WantAd/OfferAd carriers through the Hub.
func (b *Broker) HandleDirectQuote(ctx context.Context, req DirectQuoteRequest) (*DirectQuoteResponse, error) {
	if b == nil || b.mem == nil || b.engine == nil {
		return nil, errors.New("market: broker unavailable")
	}
	want := req.SignedWant.Want
	if want.WantID == "" || want.Pub == "" || req.SignedWant.Sig == "" {
		return nil, errors.New("market: signedWant (wantId, pub, sig) is required")
	}
	if want.Net != "" && b.mem.Chain() != nil && !strings.EqualFold(want.Net, b.mem.Chain().Network()) {
		return nil, errors.New("market: direct quote network mismatch")
	}
	if err := bstack.VerifyArtifact(want.Pub, req.SignedWant.Sig, want); err != nil {
		return nil, fmt.Errorf("market: invalid WantAd signature: %w", err)
	}
	offer, _, ok := b.buildOfferForWant(ctx, want, true)
	if !ok || offer == nil {
		return &DirectQuoteResponse{OK: false, Error: "no_matching_offer"}, nil
	}
	sig, err := bstack.SignArtifactWithSigner(b.engine.signer, *offer)
	if err != nil {
		return nil, fmt.Errorf("market: sign direct OfferAd: %w", err)
	}
	return &DirectQuoteResponse{
		OK:          true,
		SignedOffer: &bstack.SignedOffer{Offer: *offer, Sig: sig},
	}, nil
}

// RecordWarmSeller caches a verified direct-HTTP Seller endpoint for offer.Domains so subsequent
// HFT Wants on the same domain can quote in 1 HTTP RTT via POST /v1/market/direct-quote.
func (b *Broker) RecordWarmSeller(offer bstack.OfferAd) {
	if b == nil || b.warmSellers == nil {
		return
	}
	sellerURL := strings.TrimRight(strings.TrimSpace(offer.SellerURL), "/")
	sellerPub := strings.ToLower(strings.TrimSpace(offer.Pub))
	if sellerURL == "" || sellerPub == "" || strings.EqualFold(sellerPub, b.PubHex()) {
		return
	}
	nowUnix := time.Now().Unix()
	for _, rawDom := range offer.Domains {
		dom := strings.ToLower(strings.TrimSpace(rawDom))
		if dom == "" || strings.HasPrefix(dom, "cluster:") {
			continue
		}
		cur, _ := b.warmSellers.Get(dom)
		next := make([]warmSellerEntry, 0, min(len(cur)+1, maxWarmSellersPerDomain))
		next = append(next, warmSellerEntry{SellerPub: sellerPub, SellerURL: sellerURL, UpdatedAt: nowUnix})
		for _, e := range cur {
			if e.SellerURL == sellerURL || nowUnix-e.UpdatedAt > warmSellerTTLSeconds {
				continue
			}
			if len(next) < maxWarmSellersPerDomain {
				next = append(next, e)
			}
		}
		b.warmSellers.Add(dom, next)
	}
}

func (b *Broker) evictWarmSeller(domains []string, sellerURL string) {
	if b == nil || b.warmSellers == nil {
		return
	}
	for _, rawDom := range domains {
		dom := strings.ToLower(strings.TrimSpace(rawDom))
		cur, ok := b.warmSellers.Get(dom)
		if !ok {
			continue
		}
		kept := cur[:0:0]
		for _, e := range cur {
			if e.SellerURL != sellerURL {
				kept = append(kept, e)
			}
		}
		if len(kept) == 0 {
			b.warmSellers.Remove(dom)
		} else {
			b.warmSellers.Add(dom, kept)
		}
	}
}

// TryWarmDirectQuotes fans out 1-RTT POST /v1/market/direct-quote requests to cached warm Sellers
// for want.Domains. If zero valid offers come back, CollectOffersForWant transparently falls back
// to the standard Hub WantAd broadcast.
func (b *Broker) TryWarmDirectQuotes(ctx context.Context, want bstack.WantAd) ([]bstack.OfferAd, int64) {
	if b == nil || b.warmSellers == nil || b.engine == nil || b.engine.signer == nil {
		return nil, 0
	}
	nowUnix := time.Now().Unix()
	targets := make([]warmSellerEntry, 0, maxWarmSellersPerDomain)
	seenURL := make(map[string]bool, maxWarmSellersPerDomain)
	for _, rawDom := range want.Domains {
		dom := strings.ToLower(strings.TrimSpace(rawDom))
		entries, ok := b.warmSellers.Get(dom)
		if !ok {
			continue
		}
		for _, e := range entries {
			if nowUnix-e.UpdatedAt <= warmSellerTTLSeconds && !seenURL[e.SellerURL] {
				seenURL[e.SellerURL] = true
				targets = append(targets, e)
			}
		}
	}
	if len(targets) == 0 {
		return nil, 0
	}
	sig, err := bstack.SignArtifactWithSigner(b.engine.signer, want)
	if err != nil {
		return nil, 0
	}
	reqBytes, err := json.Marshal(DirectQuoteRequest{
		SignedWant: bstack.SignedWant{Want: want, Sig: sig},
	})
	if err != nil {
		return nil, 0
	}

	start := time.Now()
	var (
		wg           sync.WaitGroup
		mu           sync.Mutex
		seenOffers   = make(map[string]bstack.OfferAd, len(targets))
		firstOfferMs int64
	)
	for _, target := range targets {
		wg.Add(1)
		go func(t warmSellerEntry) {
			defer wg.Done()
			off, qErr := b.fetchSingleDirectQuote(ctx, t, want.WantID, reqBytes)
			if qErr != nil || off == nil {
				b.evictWarmSeller(want.Domains, t.SellerURL)
				return
			}
			mu.Lock()
			if b.isValidOfferForWant(*off, want.WantID, seenOffers) {
				if firstOfferMs == 0 {
					firstOfferMs = max(time.Since(start).Milliseconds(), 1)
				}
				seenOffers[off.OfferID] = *off
			}
			mu.Unlock()
		}(target)
	}
	wg.Wait()
	if len(seenOffers) == 0 {
		return nil, 0
	}
	offers := make([]bstack.OfferAd, 0, len(seenOffers))
	sellerPubs := make([]string, 0, len(seenOffers))
	for _, o := range seenOffers {
		offers = append(offers, o)
		b.RecordWarmSeller(o)
		if o.Pub != "" {
			sellerPubs = append(sellerPubs, o.Pub)
		}
	}
	if len(sellerPubs) > 0 && b.disc != nil {
		b.SyncAttestationsForSubjects(ctx, b.disc.ActiveHosts(), sellerPubs)
	}
	return offers, firstOfferMs
}

func (b *Broker) fetchSingleDirectQuote(
	ctx context.Context,
	target warmSellerEntry,
	wantID string,
	reqBytes []byte,
) (*bstack.OfferAd, error) {
	qCtx, cancel := context.WithTimeout(ctx, 1800*time.Millisecond)
	defer cancel()
	httpReq, err := http.NewRequestWithContext(qCtx, http.MethodPost, target.SellerURL+"/v1/market/direct-quote", bytes.NewReader(reqBytes))
	if err != nil {
		return nil, err
	}
	httpReq.Header.Set("Content-Type", "application/json")
	resp, err := b.httpClient.Do(httpReq)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("direct-quote HTTP %d", resp.StatusCode)
	}
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 512<<10))
	var dq DirectQuoteResponse
	if err := json.Unmarshal(body, &dq); err != nil || !dq.OK || dq.SignedOffer == nil {
		return nil, errors.New("no direct quote")
	}
	off := dq.SignedOffer.Offer
	if off.WantID != wantID || !strings.EqualFold(off.Pub, target.SellerPub) {
		return nil, errors.New("direct quote identity mismatch")
	}
	if err := bstack.VerifyArtifact(off.Pub, dq.SignedOffer.Sig, off); err != nil {
		return nil, err
	}
	return &off, nil
}
