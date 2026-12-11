package market

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"log"
	"strings"
	"time"
	"unicode"

	"github.com/kryptokrates/nektar/internal/bstack"
	"github.com/kryptokrates/nektar/internal/contracts"
	"github.com/kryptokrates/nektar/internal/core"
	"github.com/kryptokrates/nektar/internal/memory"
	"github.com/kryptokrates/nektar/internal/policy"
	"github.com/kryptokrates/nektar/internal/store"
)

type sellerCandidate struct {
	Listing      store.SellListing
	Fragment     memory.RecalledFragment
	LexicalScore int
}

func extractQueryTokens(query string) []string {
	var out []string
	var cur strings.Builder
	seen := make(map[string]bool)
	flush := func() {
		if cur.Len() >= 2 {
			tok := cur.String()
			if !seen[tok] {
				seen[tok] = true
				out = append(out, tok)
			}
		}
		cur.Reset()
	}
	for _, r := range strings.ToLower(query) {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			cur.WriteRune(r)
		} else {
			flush()
		}
	}
	flush()
	return out
}

func lexicalFragmentScore(text string, tokens []string) int {
	if len(tokens) == 0 {
		return 0
	}
	low := strings.ToLower(text)
	hits := 0
	for _, tk := range tokens {
		if strings.Contains(low, tk) {
			hits++
		}
	}
	return hits
}

// autoQuoteWant inspects an incoming verified WantAd and quotes our best matching anchored fragment.
func (b *Broker) autoQuoteWant(ctx context.Context, want bstack.WantAd) {
	offer, offerPayload, ok := b.buildOfferForWant(ctx, want, false)
	if !ok || offer == nil {
		if b.mem != nil && b.mem.DB() != nil && want.WantID != "" && len(want.Domains) > 0 && b.engine != nil {
			if err := b.mem.DB().RecordUnmatchedWant(store.UnmatchedWantRecord{ //nolint:contextcheck // external non-ctx dependency
				WantID:  want.WantID,
				Domain:  strings.ToLower(strings.TrimSpace(want.Domains[0])),
				Query:   want.Query,
				MaxSats: want.MaxSats,
				SeenAt:  time.Now().Unix(),
			}); err != nil {
				log.Printf("market: record unmatched want %s: %v", want.WantID, err)
			}
		}
		return
	}
	topics := topicsForMarketAd(offer.Net, offer.Domains, offer.OntologyID)
	if subN, subErr := b.disc.BuildAndSubmitMarketAd(ctx, b.engine.signer, offerPayload, b.disc.ActiveHosts(), topics); subN == 0 && subErr != nil { //nolint:contextcheck // external non-ctx dependency
		log.Printf("market: submit OfferAd %s (want=%s) failed: %v", offer.OfferID, want.WantID, subErr)
	}
}

type quoteSellerContext struct {
	want     bstack.WantAd
	wantMode string
	pubURL   string
	office   string
	isHub    bool
	nowCheck int64
}

func (b *Broker) buildOfferForWant(ctx context.Context, want bstack.WantAd, directOnly bool) (*bstack.OfferAd, bstack.MarketPayload, bool) {
	qctx, eligibleListings, ok := b.prepareQuoteContext(want) //nolint:contextcheck // external non-ctx dependency
	if !ok {
		return nil, bstack.MarketPayload{}, false
	}

	sellerCands := b.collectSellerCandidates(ctx, qctx, eligibleListings)
	if len(sellerCands) == 0 {
		return nil, bstack.MarketPayload{}, false
	}

	matched, best := selectBestSellerCandidate(sellerCands)
	if matched == nil || best == nil {
		return nil, bstack.MarketPayload{}, false
	}

	pb, ok := b.ensureFragmentProofBundle(ctx, want.WantID, matched, best)
	if !ok {
		return nil, bstack.MarketPayload{}, false
	}

	pricing, ok := b.computeSellerQuotePricing(ctx, qctx, matched)
	if !ok {
		return nil, bstack.MarketPayload{}, false
	}

	saleOffer, revealKey, chirpURL, err := b.engine.PrepareDirectSaleWithFragment(ctx, *best, matched, pricing.quotePrice, want.Pub)
	if err != nil {
		log.Printf("market: PrepareDirectSale want=%s shard=%s#%d failed: %v", want.WantID, matched.Shard, best.Seq, err)
		return nil, bstack.MarketPayload{}, false
	}

	if qctx.pubURL == "" && len(saleOffer.CiphertextHex) > bstack.InlineOfferMaxHexLen {
		if !b.stageLargeNATCapsuleOnBstore(ctx, want.WantID, chirpURL) {
			core.Zero32Array(&revealKey)
			return nil, bstack.MarketPayload{}, false
		}
	}

	offer, wireSale, aErr := b.assembleOfferAd(qctx, matched, best, pricing, saleOffer, chirpURL)
	if aErr != nil {
		log.Printf("market: assemble offer ad want=%s failed: %v", want.WantID, aErr)
		core.Zero32Array(&revealKey)
		return nil, bstack.MarketPayload{}, false
	}
	var offerPayload bstack.MarketPayload
	inlineCiphertextSent := wireSale.CiphertextHex != ""
	if !directOnly {
		var signed bool
		offer, offerPayload, inlineCiphertextSent, signed = b.signAndFitOfferPayload(offer, wireSale)
		if !signed {
			return nil, bstack.MarketPayload{}, false
		}
	}

	if !b.storeAndTrackPendingSale(ctx, pendingSaleStoreInput{
		want:                 want,
		matched:              matched,
		best:                 best,
		offerID:              offer.OfferID,
		pricingMode:          qctx.wantMode,
		subscriptionSec:      pricing.subSec,
		saleOffer:            saleOffer,
		revealKey:            revealKey,
		chirpURL:             chirpURL,
		pb:                   pb,
		inlineCiphertextSent: inlineCiphertextSent,
	}) {
		return nil, bstack.MarketPayload{}, false
	}
	return &offer, offerPayload, true
}

func (b *Broker) prepareQuoteContext(want bstack.WantAd) (quoteSellerContext, []store.SellListing, bool) {
	if err := SyncPolicyFromDB(b.mem.DB(), b.engine.Policy()); err != nil {
		log.Printf("market: sync policy before quote: %v", err)
		return quoteSellerContext{}, nil, false
	}
	kill, _, _, _, _, _, sellerOK := b.engine.Policy().Snapshot()
	if kill || (!b.cfg.IsHub && !sellerOK) {
		return quoteSellerContext{}, nil, false
	}
	listings, err := b.mem.DB().ListSellListings()
	if err != nil || len(listings) == 0 {
		return quoteSellerContext{}, nil, false
	}

	wantMode := strings.ToLower(strings.TrimSpace(want.PricingMode))
	if wantMode == "" {
		wantMode = "spot"
	}
	eligible := filterEligibleSellListings(listings, want, wantMode)
	if len(eligible) == 0 {
		return quoteSellerContext{}, nil, false
	}

	nowCheck := time.Now().Unix()
	if !b.hasPendingSalesCapacity(want.Pub, nowCheck) {
		return quoteSellerContext{}, nil, false
	}

	b.mu.RLock()
	pubURL, office, isHub := b.cfg.PublicURL, b.cfg.BboxOffice, b.cfg.IsHub
	b.mu.RUnlock()

	return quoteSellerContext{
		want:     want,
		wantMode: wantMode,
		pubURL:   pubURL,
		office:   office,
		isHub:    isHub,
		nowCheck: nowCheck,
	}, eligible, true
}

func filterEligibleSellListings(listings []store.SellListing, want bstack.WantAd, wantMode string) []store.SellListing {
	wantDoms := make(map[string]bool, len(want.Domains))
	for _, d := range want.Domains {
		wantDoms[strings.ToLower(strings.TrimSpace(d))] = true
	}
	var eligible []store.SellListing
	for i := range listings {
		l := listings[i]
		if !l.Active || !l.SupportsMode(wantMode) {
			continue
		}
		if wantMode == "spot" && want.MaxSats > 0 && l.PriceSats > want.MaxSats {
			continue
		}
		for _, ld := range l.Domains {
			if ld == "*" || wantDoms[strings.ToLower(ld)] {
				eligible = append(eligible, l)
				break
			}
		}
	}
	return eligible
}

func (b *Broker) hasPendingSalesCapacity(buyerPub string, nowCheck int64) bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	if len(b.pendingSales) < maxPendingSalesPerBuyer && nowCheck-b.lastPendingSweepUnix < 5 {
		return true
	}
	b.lastPendingSweepUnix = nowCheck
	buyerActive := 0
	for id, old := range b.pendingSales {
		if old.Settled || (old.ExpiresAt > 0 && old.ExpiresAt < nowCheck) {
			core.Zero32Array(&old.RevealKey)
			if old.SaleOffer != nil {
				old.SaleOffer.ClearContentKey()
			}
			delete(b.pendingSales, id)
			continue
		}
		if old.BuyerPub == buyerPub {
			buyerActive++
		}
	}
	return len(b.pendingSales) < maxPendingSalesTotal && buyerActive < maxPendingSalesPerBuyer
}

func (b *Broker) collectSellerCandidates(ctx context.Context, qctx quoteSellerContext, eligible []store.SellListing) []sellerCandidate {
	tokens := extractQueryTokens(qctx.want.Query)
	var sellerCands []sellerCandidate
	for _, listing := range eligible {
		frags, rErr := b.recallListingFragments(ctx, listing.Shard)
		if rErr != nil || len(frags) == 0 {
			continue
		}
		for _, f := range frags {
			eval := b.mem.EvaluateSellableFragment(ctx, f, &listing, false, "", qctx.nowCheck)
			if !eval.Allowed {
				continue
			}
			if b.mem.Chain().Network() != "memory" && f.AnchorTxID == "" {
				continue
			}
			lexScore := lexicalFragmentScore(f.Text, tokens)
			exactOverlap := HasExactUserDomainOverlap(qctx.want.Domains, listing.Domains)
			if len(tokens) > 0 && !exactOverlap {
				minClusterLex := 1
				if len(tokens) >= 2 {
					minClusterLex = 2
				}
				if lexScore < minClusterLex {
					continue
				}
			}
			sellerCands = append(sellerCands, sellerCandidate{Listing: listing, Fragment: f, LexicalScore: lexScore})
		}
	}
	return sellerCands
}

func selectBestSellerCandidate(cands []sellerCandidate) (*store.SellListing, *memory.RecalledFragment) {
	if len(cands) == 0 {
		return nil, nil
	}
	best := cands[0]
	for _, c := range cands[1:] {
		if c.LexicalScore > best.LexicalScore ||
			(c.LexicalScore == best.LexicalScore && c.Fragment.Seq > best.Fragment.Seq) {
			best = c
		}
	}
	lCopy := best.Listing
	fCopy := best.Fragment
	return &lCopy, &fCopy
}

func (b *Broker) recallListingFragments(ctx context.Context, shard string) ([]memory.RecalledFragment, error) {
	return b.mem.Recall(ctx, memory.RecallInput{
		Shard:                shard,
		Principal:            policy.Principal{Type: "Agent", ID: "market-seller", Level: 0},
		Action:               "disclose",
		DisallowBorg:         true,
		VerifySPV:            false,
		AllowUnanchoredDraft: true,
	})
}

func (b *Broker) ensureFragmentProofBundle(
	ctx context.Context,
	wantID string,
	matched *store.SellListing,
	best *memory.RecalledFragment,
) (*contracts.ProofBundle, bool) {
	if best.AnchorTxID == "" && b.mem.Chain().BalanceSats() >= 250 { //nolint:contextcheck // external non-ctx dependency
		if _, aErr := b.mem.AnchorShard(ctx, matched.Shard); aErr != nil {
			log.Printf("market: auto-anchor shard %s before quote: %v", matched.Shard, aErr)
		}
	}
	pb, vr, pErr := b.mem.Prove(ctx, matched.Shard, best.Seq)
	if b.mem.Chain().Network() != "memory" {
		allowZeroConfQuote := b.canQuoteZeroConf(matched.PriceSats, pb, vr, pErr)
		allowZeroSatColdStart := b.canQuoteZeroSatColdStart(matched.PriceSats, best)
		if allowZeroSatColdStart && (pErr != nil || pb == nil || !vr.OK) {
			return nil, true
		}
		if pErr != nil || pb == nil || (!vr.Settled && !allowZeroConfQuote) || (!vr.OK && !allowZeroConfQuote) {
			var reason, detail string
			if vr != nil {
				reason, detail = vr.Reason, vr.Detail
			}
			log.Printf("market: skip quote want=%s shard=%s#%d: prove err=%v ok=%v settled=%v reason=%q detail=%q", wantID, matched.Shard, best.Seq, pErr, vr != nil && vr.OK, vr != nil && vr.Settled, reason, detail)
			return nil, false
		}
	}
	return pb, true
}

func (b *Broker) canQuoteZeroSatColdStart(priceSats uint64, best *memory.RecalledFragment) bool {
	if best == nil || best.AnchorTxID != "" || b.mem == nil || b.mem.Chain() == nil || b.engine == nil || b.engine.Policy() == nil {
		return false
	}
	if b.mem.Chain().BalanceSats() >= 250 {
		return false
	}
	zcMax, _, _ := b.engine.Policy().ZeroConfLimits()
	return zcMax > 0 && priceSats > 0 && priceSats <= zcMax
}

func (b *Broker) canQuoteZeroConf(priceSats uint64, pb *contracts.ProofBundle, vr *contracts.VerifyResult, pErr error) bool {
	if pErr != nil || pb == nil || vr == nil || vr.Settled || !vr.AncestryVerified {
		return false
	}
	if vr.Reason != "" && vr.Reason != "Unsettled" && vr.Reason != "InsufficientDepth" {
		return false
	}
	zcMax, _, _ := b.engine.Policy().ZeroConfLimits()
	return zcMax > 0 && (priceSats == 0 || priceSats <= zcMax)
}

type sellerQuotePricing struct {
	bestFeedURL string
	quotePrice  uint64
	subSec      int64
}

func (b *Broker) resolveListingSubscriptionFeedURL(ctx context.Context, listing store.SellListing, pubURL string) string {
	if !listing.SupportsMode("subscription") {
		return ""
	}
	selfPub := ""
	if b.mem != nil && b.mem.Chain() != nil {
		selfPub = strings.ToLower(strings.TrimSpace(b.mem.Chain().IdentityPubHex()))
	}
	if st, ok := b.hubSupportsBlogs(ctx, b.activeHostsOrNil()); ok && selfPub != "" {
		return bstack.FormatLightBSVFeedURI(st, selfPub, deterministicSubGroupID(selfPub, listing.Shard))
	}
	if strings.TrimSpace(pubURL) != "" {
		return strings.TrimRight(strings.TrimSpace(pubURL), "/") + "/v1/market/feeds/" + listing.Shard
	}
	if selfPub != "" {
		return bstack.FormatLightBSVFeedURI("nektar", selfPub, deterministicSubGroupID(selfPub, listing.Shard))
	}
	return ""
}

func (b *Broker) computeSellerQuotePricing(
	ctx context.Context,
	qctx quoteSellerContext,
	matched *store.SellListing,
) (sellerQuotePricing, bool) {
	bestFeedURL := b.resolveListingSubscriptionFeedURL(ctx, *matched, qctx.pubURL)
	quotePrice := matched.PriceSats
	var subSec int64
	switch qctx.wantMode {
	case "per_query":
		quotePrice = matched.QueryPriceSats
	case "subscription":
		quotePrice = matched.SubscriptionPriceSats
		subSec = matched.EffectiveSubscriptionDurationSec()
	}
	if qctx.want.MaxSats > 0 && quotePrice > qctx.want.MaxSats {
		return sellerQuotePricing{}, false
	}
	return sellerQuotePricing{
		bestFeedURL: bestFeedURL,
		quotePrice:  quotePrice,
		subSec:      subSec,
	}, true
}

func (b *Broker) stageLargeNATCapsuleOnBstore(ctx context.Context, wantID, chirpURL string) bool {
	if b.disc == nil || b.mem == nil || b.mem.Objects() == nil || strings.TrimSpace(chirpURL) == "" {
		log.Printf("market: refusing >12 KiB NAT quote (want=%s): missing bstore discovery or local object store", wantID)
		return false
	}
	hashes, err := bstack.CollectChirpHashes(b.mem.Objects(), chirpURL)
	if err != nil || len(hashes) == 0 {
		log.Printf("market: refusing >12 KiB NAT quote (want=%s): collect chirp closure %s failed: %v", wantID, chirpURL, err)
		return false
	}
	if err := b.disc.UploadChirpObjects(ctx, nil, b.mem.Objects(), hashes); err != nil {
		log.Printf("market: refusing >12 KiB NAT quote (want=%s): stage chirp closure on bstore failed: %v", wantID, err)
		return false
	}
	return true
}

func (b *Broker) assembleOfferAd(
	qctx quoteSellerContext,
	matched *store.SellListing,
	best *memory.RecalledFragment,
	pricing sellerQuotePricing,
	saleOffer *contracts.KeyedSaleOffer,
	chirpURL string,
) (bstack.OfferAd, contracts.KeyedSaleOffer, error) {
	wireSale := *saleOffer
	if len(wireSale.CiphertextHex) > bstack.InlineOfferMaxHexLen {
		wireSale.CiphertextHex = ""
	}
	saleJSON, _ := json.Marshal(wireSale)
	payAddr, _ := b.mem.Chain().FundAddress()
	randSuffix, rErr := randIDHex()
	if rErr != nil {
		return bstack.OfferAd{}, contracts.KeyedSaleOffer{}, rErr
	}
	offerID := fmt.Sprintf("off-%s-%s", shortPub(b.PubHex()), randSuffix)

	var offerTags []string
	if cls := core.SanitizeUntrustedText(best.Class, 32); cls != "" {
		offerTags = append(offerTags, cls)
	}
	if best.AnchorTxID != "" {
		offerTags = append(offerTags, "anchored")
	}
	offerDomains := mergeUniqueOfferDomains(qctx.want.Domains, matched.Domains)
	return bstack.OfferAd{
		OfferID:         offerID,
		WantID:          qctx.want.WantID,
		Pub:             b.PubHex(),
		BuyerPub:        qctx.want.Pub,
		Net:             b.mem.Chain().Network(),
		Domains:         offerDomains,
		PriceSats:       pricing.quotePrice,
		PricingMode:     qctx.wantMode,
		SubscriptionSec: pricing.subSec,
		FeedURL:         pricing.bestFeedURL,
		Shard:           matched.Shard,
		PayloadFormat:   saleOffer.PayloadFormat,
		Leaf:            best.Leaf,
		ChirpURL:        chirpURL,
		KeyCommitHex:    saleOffer.KeyCommitment,
		PayAddress:      payAddr,
		PayIdentityKey:  b.mem.Chain().IdentityPubHex(),
		SellerURL:       qctx.pubURL,
		BboxOffice:      qctx.office,
		SaleOffer:       saleJSON,
		Description:     core.SanitizeUntrustedText(matched.Description, MaxPublicPreviewChars),
		Tags:            offerTags,
		IsHub:           qctx.isHub,
		Direct:          qctx.pubURL != "",
		Revision:        1,
		Exp:             time.Now().Add(30 * time.Minute).UnixMilli(),
	}, wireSale, nil
}

func mergeUniqueOfferDomains(wantDoms, listingDoms []string) []string {
	domSeen := make(map[string]bool)
	out := make([]string, 0, len(wantDoms)+len(listingDoms))
	for _, d := range append(append([]string(nil), wantDoms...), listingDoms...) {
		if d = strings.ToLower(strings.TrimSpace(d)); d != "" && !domSeen[d] {
			domSeen[d] = true
			out = append(out, d)
			if len(out) >= bstack.MaxDomains {
				break
			}
		}
	}
	return out
}

func (b *Broker) signAndFitOfferPayload(offer bstack.OfferAd, wireSale contracts.KeyedSaleOffer) (bstack.OfferAd, bstack.MarketPayload, bool, bool) {
	for range 3 {
		sig, sErr := bstack.SignArtifactWithSigner(b.engine.signer, offer)
		if sErr != nil {
			return offer, bstack.MarketPayload{}, false, false
		}
		payload, mErr := bstack.NewOfferPayload(bstack.SignedOffer{Offer: offer, Sig: sig})
		if mErr != nil {
			return offer, bstack.MarketPayload{}, false, false
		}
		if encoded, eErr := bstack.EncodePayload(payload); eErr == nil && len(encoded) <= bstack.MaxPayload {
			return offer, payload, wireSale.CiphertextHex != "", true
		}
		if wireSale.CiphertextHex != "" {
			wireSale.CiphertextHex = ""
			saleJSON, _ := json.Marshal(wireSale)
			offer.SaleOffer = saleJSON
			continue
		}
		return offer, bstack.MarketPayload{}, false, false
	}
	return offer, bstack.MarketPayload{}, false, false
}

type pendingSaleStoreInput struct {
	want                 bstack.WantAd
	matched              *store.SellListing
	best                 *memory.RecalledFragment
	offerID              string
	pricingMode          string
	subscriptionSec      int64
	saleOffer            *contracts.KeyedSaleOffer
	revealKey            [32]byte
	chirpURL             string
	pb                   *contracts.ProofBundle
	inlineCiphertextSent bool
}

func (b *Broker) storeAndTrackPendingSale(ctx context.Context, in pendingSaleStoreInput) bool {
	expAt := min(in.saleOffer.ExpiresAt, uint64(1<<63-1))
	ps := &pendingSale{
		OfferID:              in.offerID,
		WantID:               in.want.WantID,
		BuyerPub:             in.want.Pub,
		Shard:                in.matched.Shard,
		Seq:                  in.best.Seq,
		SaleOffer:            in.saleOffer,
		PricingMode:          in.pricingMode,
		SubscriptionSec:      in.subscriptionSec,
		RevealKey:            in.revealKey,
		ChirpURL:             in.chirpURL,
		ProofBundle:          in.pb,
		ExpiresAt:            int64(expAt), //nolint:gosec // clamped <= MaxInt64
		InlineCiphertextSent: in.inlineCiphertextSent,
	}
	b.mu.Lock()
	b.pendingSales[in.offerID] = ps
	nowUnix := time.Now().Unix()
	for id, old := range b.pendingSales {
		if id != in.offerID && (old.Settled || (old.ExpiresAt > 0 && old.ExpiresAt < nowUnix)) {
			core.Zero32Array(&old.RevealKey)
			if old.SaleOffer != nil {
				old.SaleOffer.ClearContentKey()
			}
			delete(b.pendingSales, id)
		}
	}
	b.mu.Unlock()

	fullSaleJSON, _ := json.Marshal(in.saleOffer)
	var pbJSON []byte
	if in.pb != nil {
		pbJSON, _ = json.Marshal(in.pb)
	}
	sealedRevealKey, sealErr := b.sealKeyAtRest(ctx, hex.EncodeToString(in.revealKey[:]))
	if sealErr != nil {
		log.Printf("market: seal pending sale key for offer %s failed: %v", in.offerID, sealErr)
		return false
	}
	if err := b.mem.DB().SavePendingSale(store.PendingSaleRecord{ //nolint:contextcheck // external non-ctx dependency
		OfferID:         in.offerID,
		WantID:          in.want.WantID,
		BuyerPub:        in.want.Pub,
		Shard:           in.matched.Shard,
		Seq:             in.best.Seq,
		SaleOfferJSON:   fullSaleJSON,
		RevealKeyHex:    sealedRevealKey,
		ChirpURL:        in.chirpURL,
		ProofBundleJSON: pbJSON,
		ExpiresAt:       int64(in.saleOffer.ExpiresAt),
	}); err != nil {
		log.Printf("market: save pending sale %s: %v", in.offerID, err)
		return false
	}
	if b.PublicURL() == "" {
		b.WakeBbox()
		b.WakeLookup()
	}
	return true
}
