package server

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/lightwebinc/bstore/auth104"

	"github.com/kryptokrates/nektar/internal/bstack"
	"github.com/kryptokrates/nektar/internal/contracts"
	"github.com/kryptokrates/nektar/internal/core"
	"github.com/kryptokrates/nektar/internal/eventbus"
	"github.com/kryptokrates/nektar/internal/market"
	"github.com/kryptokrates/nektar/internal/memory"
	"github.com/kryptokrates/nektar/internal/policy"
	"github.com/kryptokrates/nektar/internal/reasoning"
	"github.com/kryptokrates/nektar/internal/store"
)

type shardFeedFrame struct {
	Event string
	Data  []byte
}

// BroadcastShardFeedEvent pushes a real-time SSE event to active authenticated subscribers of shard.
func (a *App) BroadcastShardFeedEvent(shard, eventType string, payload any) {
	if a == nil || strings.TrimSpace(shard) == "" {
		return
	}
	raw, err := json.Marshal(payload)
	if err != nil {
		return
	}
	frame := shardFeedFrame{Event: eventType, Data: raw}
	a.feedMu.Lock()
	subs := a.feedSubs[shard]
	for ch := range subs {
		select {
		case ch <- frame:
		default:
		}
	}
	a.feedMu.Unlock()
}

const maxShardFeedSubscribers = 256

func (a *App) subscribeShardFeed(shard string) (chan shardFeedFrame, func(), bool) {
	ch := make(chan shardFeedFrame, 32)
	a.feedMu.Lock()
	if a.feedSubCount >= maxShardFeedSubscribers {
		a.feedMu.Unlock()
		return nil, nil, false
	}
	if a.feedSubs == nil {
		a.feedSubs = make(map[string]map[chan shardFeedFrame]struct{})
	}
	if a.feedSubs[shard] == nil {
		a.feedSubs[shard] = make(map[chan shardFeedFrame]struct{})
	}
	a.feedSubs[shard][ch] = struct{}{}
	a.feedSubCount++
	a.feedMu.Unlock()
	var once sync.Once
	unsub := func() {
		once.Do(func() {
			a.feedMu.Lock()
			if m := a.feedSubs[shard]; m != nil {
				if _, ok := m[ch]; ok {
					delete(m, ch)
					if a.feedSubCount > 0 {
						a.feedSubCount--
					}
				}
				if len(m) == 0 {
					delete(a.feedSubs, shard)
				}
			}
			a.feedMu.Unlock()
		})
	}
	return ch, unsub, true
}

// MarketQueryItem is one verified fragment item returned by POST /v1/market/query.
type MarketQueryItem struct {
	Shard       string                 `json:"shard"`
	Seq         int64                  `json:"seq"`
	Text        string                 `json:"text"`
	HDP         string                 `json:"hdp"`
	Leaf        string                 `json:"leaf"`
	AnchorTxID  string                 `json:"anchorTxid,omitempty"`
	ProofBundle *contracts.ProofBundle `json:"proofBundle,omitempty"`
	CreatedAt   int64                  `json:"createdAt"`
}

func (a *App) sellerMarketPub() string {
	sellerPub := a.mem.Chain().IdentityPubHex()
	if a.mkt != nil && a.mkt.SalePubHex() != "" { //nolint:contextcheck // SalePubHex has no ctx
		sellerPub = a.mkt.SalePubHex() //nolint:contextcheck // SalePubHex has no ctx
	}
	return sellerPub
}

func preparedPaymentProofMeta(prep *preparedBRC105Payment) (vout uint32, beefHex, derivSuffix string, canSignPayee bool) {
	if prep == nil {
		return 0, "", "", false
	}
	if len(prep.rawBeef) > 0 {
		beefHex = hex.EncodeToString(prep.rawBeef)
	}
	if prep.hasSellerShare {
		return prep.sellerVout, beefHex, prep.sellerSuffix, true
	}
	return prep.pay.OutputIndex, beefHex, prep.pay.DerivationSuffix, !prep.isSplit
}

func (a *App) signMarketDealReceiptWithPayment(ctx context.Context, receipt market.DealReceipt, prep *preparedBRC105Payment) (*market.DealReceipt, string) {
	if a.mkt == nil {
		return nil, ""
	}
	if receipt.Version < market.DealReceiptVersion {
		receipt.Version = market.DealReceiptVersion
	}
	if receipt.Net == "" && a.mem != nil && a.mem.Chain() != nil {
		receipt.Net = a.mem.Chain().Network()
	}
	var derivSuffix string
	var canSignPayee bool
	if prep != nil {
		vout, _, suf, canSign := preparedPaymentProofMeta(prep)
		receipt.PaymentOutputIndex = vout
		if len(prep.rawBeef) > 0 {
			receipt.PaymentBEEF = append([]byte(nil), prep.rawBeef...)
		}
		derivSuffix = suf
		canSignPayee = canSign
	}
	if err := a.mkt.SignSellerDealReceipt(ctx, &receipt); err != nil {
		return nil, ""
	}
	if prep != nil && canSignPayee && a.mem != nil && a.mem.Chain() != nil && prep.pay.DerivationPrefix != "" && derivSuffix != "" {
		senderKey := strings.TrimSpace(prep.pay.SenderIdentityKey)
		if senderKey == "" {
			senderKey = strings.TrimSpace(receipt.BuyerPub)
		}
		if digest, dErr := market.DealReceiptDigest(receipt); dErr == nil && senderKey != "" {
			if pPub, pSig, pErr := a.mem.Chain().SignBRC29PayeeDigest(ctx, senderKey, prep.pay.DerivationPrefix, derivSuffix, digest); pErr == nil && pPub != "" && pSig != "" {
				receipt.PayeePub = pPub
				receipt.PayeeSig = pSig
			}
		}
	}
	tok, _ := market.EncodeDealReceiptToken(receipt)
	return &receipt, tok
}

type marketQueryInput struct {
	Shard    string `json:"shard"`
	Query    string `json:"query"`
	BuyerPub string `json:"buyerPub,omitempty"`
	Limit    int    `json:"limit,omitempty"`
}

// handleMarketQuery serves metered per_query recall over BRC-105 HTTP 402.
func (a *App) handleMarketQuery(w http.ResponseWriter, r *http.Request) {
	var in marketQueryInput
	if err := json.NewDecoder(io.LimitReader(r.Body, 64<<10)).Decode(&in); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	shard := strings.TrimSpace(in.Shard)
	if shard == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "shard is required"})
		return
	}
	if who := brc104CallerFrom(r.Context()); who != nil && strings.TrimSpace(who.Hex) != "" {
		callerPub := strings.ToLower(strings.TrimSpace(who.Hex))
		if in.BuyerPub != "" && !strings.EqualFold(in.BuyerPub, callerPub) {
			writeJSON(w, http.StatusForbidden, map[string]string{"error": "buyerPub does not match BRC-104 authenticated caller"})
			return
		}
		in.BuyerPub = callerPub
	}
	listing, err := a.mem.DB().GetSellListing(shard) //nolint:contextcheck // store.DB has no ctx
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	if listing == nil || !listing.Active || !listing.SupportsMode("per_query") || listing.QueryPriceSats == 0 {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": fmt.Sprintf("shard %q does not have per_query metered recall enabled", shard)})
		return
	}
	rights := firstNonEmpty(strings.TrimSpace(listing.UsageRights), "inference_only")
	prep, ok := a.prepareBRC105PaymentWithSplits(w, r, "market_query:"+shard, listing.QueryPriceSats, nil, map[string]any{
		"shard":       shard,
		"pricingMode": "per_query",
		"usageRights": rights,
		"sellerPub":   a.sellerMarketPub(),
	})
	if !ok {
		return
	}
	txid, paid, senderPub, ok := a.commitPreparedBRC105Payment(w, r, prep)
	if !ok {
		return
	}
	limit := in.Limit
	if limit <= 0 || limit > 25 {
		limit = 10
	}
	now := time.Now().Unix()
	recalled, rErr := a.mem.Recall(r.Context(), memory.RecallInput{
		Shard:                shard,
		Query:                strings.TrimSpace(in.Query),
		Principal:            policy.Principal{Type: "Agent", ID: "market-seller", Level: 0},
		Action:               "disclose",
		DisallowBorg:         true,
		VerifySPV:            false,
		AllowUnanchoredDraft: true,
		Limit:                limit * 3,
	})
	if rErr != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": rErr.Error()})
		return
	}
	items := make([]MarketQueryItem, 0, min(limit, len(recalled)))
	for _, f := range recalled {
		if len(items) >= limit {
			break
		}
		eval := a.mem.EvaluateSellableFragment(r.Context(), f, listing, false, "", now)
		if !eval.Allowed {
			continue
		}
		pb, _, _ := a.mem.Prove(r.Context(), f.Shard, f.Seq)
		items = append(items, MarketQueryItem{
			Shard:       f.Shard,
			Seq:         f.Seq,
			Text:        f.Text,
			HDP:         f.HDP,
			Leaf:        f.Leaf,
			AnchorTxID:  f.AnchorTxID,
			ProofBundle: pb,
			CreatedAt:   f.CreatedAt,
		})
	}
	buyerPub := strings.ToLower(strings.TrimSpace(in.BuyerPub))
	if buyerPub == "" {
		buyerPub = senderPub
	}
	dr, drTok := a.signMarketDealReceiptWithPayment(r.Context(), market.DealReceipt{
		Version:       market.DealReceiptVersion,
		Net:           a.mem.Chain().Network(),
		DealID:        "qry-" + shortRandHex(6),
		OfferID:       "per-query:" + shard,
		BuyerPub:      buyerPub,
		SellerPub:     a.sellerMarketPub(),
		Domains:       listing.Domains,
		PriceSats:     paid,
		PaymentTxID:   txid,
		KeyCommitment: "per_query:" + txid,
		SettledAt:     now,
	}, prep)
	if err := a.mem.DB().RecordEconomicsEvent(store.EconomicsEventRow{ //nolint:contextcheck // store.DB has no ctx
		Kind:      "deal_sell",
		SatsDelta: int64(min(paid, 1<<62)), //nolint:gosec // G115: clamped to <= 2^62 sats
		Shard:     shard,
		DealID:    "qry:" + txid,
		CreatedAt: now,
	}); err != nil {
		log.Printf("server: record per-query economics event qry:%s: %v", txid, err)
	}
	a.BroadcastDashboardEvent("deal_settled")
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":               true,
		"shard":            shard,
		"pricingMode":      "per_query",
		"paidSats":         paid,
		"paymentTxid":      txid,
		"count":            len(items),
		"items":            items,
		"dealReceipt":      dr,
		"dealReceiptToken": drTok,
		"truthNote":        reasoning.TruthNote,
	})
}

const (
	feedStreamTicketTTLSec = 60
	maxActiveFeedTickets   = 8192
)

type feedStreamTicket struct {
	subID     string
	shard     string
	buyerPub  string
	expiresAt int64
}

func (a *App) mintFeedStreamTicket(subID, shard, buyerPub string, nowUnix int64) (string, int64) {
	var raw [24]byte
	_, _ = rand.Read(raw[:])
	tok := hex.EncodeToString(raw[:])
	key := oauthSecretKey(tok)
	exp := nowUnix + feedStreamTicketTTLSec

	a.feedTicketMu.Lock()
	defer a.feedTicketMu.Unlock()
	if a.feedTickets == nil {
		a.feedTickets = make(map[string]feedStreamTicket)
	}
	if len(a.feedTickets) >= maxActiveFeedTickets {
		for k, v := range a.feedTickets {
			if nowUnix > v.expiresAt {
				delete(a.feedTickets, k)
			}
		}
		for len(a.feedTickets) >= maxActiveFeedTickets {
			for k := range a.feedTickets {
				delete(a.feedTickets, k)
				break
			}
		}
	}
	a.feedTickets[key] = feedStreamTicket{
		subID:     subID,
		shard:     shard,
		buyerPub:  strings.ToLower(strings.TrimSpace(buyerPub)),
		expiresAt: exp,
	}
	return tok, exp
}

func (a *App) consumeFeedStreamTicket(rawTok, wantShard string, nowUnix int64) (feedStreamTicket, bool) {
	tok := strings.TrimSpace(rawTok)
	if tok == "" {
		return feedStreamTicket{}, false
	}
	key := oauthSecretKey(tok)
	a.feedTicketMu.Lock()
	tkt, ok := a.feedTickets[key]
	if ok {
		delete(a.feedTickets, key)
	}
	a.feedTicketMu.Unlock()
	if !ok || nowUnix > tkt.expiresAt || tkt.shard != wantShard {
		return feedStreamTicket{}, false
	}
	return tkt, true
}

func resolveSubscribeBuyerPub(r *http.Request, rawBuyerPub string) (string, int, string) {
	buyerPub := strings.ToLower(strings.TrimSpace(rawBuyerPub))
	if who := brc104CallerFrom(r.Context()); who != nil && strings.TrimSpace(who.Hex) != "" {
		callerPub := strings.ToLower(strings.TrimSpace(who.Hex))
		if buyerPub != "" && !strings.EqualFold(buyerPub, callerPub) {
			return "", http.StatusForbidden, "buyerPub does not match BRC-104 authenticated caller"
		}
		buyerPub = callerPub
	}
	if _, _, err := core.ParseStrictCompressedPubKey(buyerPub); err != nil {
		return "", http.StatusBadRequest, "valid 33-byte compressed hex buyerPub (or BRC-104 authentication) is required"
	}
	return buyerPub, 0, ""
}

// handleMarketSubscribe activates a time-windowed Shard Feed subscription over BRC-104 + BRC-105 HTTP 402.
func (a *App) handleMarketSubscribe(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Shard       string `json:"shard"`
		BuyerPub    string `json:"buyerPub"`
		DurationSec int64  `json:"durationSec,omitempty"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 32<<10)).Decode(&in); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	shard := strings.TrimSpace(in.Shard)
	if shard == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "shard is required"})
		return
	}
	buyerPub, errStatus, errMsg := resolveSubscribeBuyerPub(r, in.BuyerPub)
	if errStatus != 0 {
		writeJSON(w, errStatus, map[string]string{"error": errMsg})
		return
	}
	listing, err := a.mem.DB().GetSellListing(shard) //nolint:contextcheck // store.DB has no ctx
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	if listing == nil || !listing.Active || !listing.SupportsMode("subscription") || listing.SubscriptionPriceSats == 0 {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": fmt.Sprintf("shard %q does not have subscription feeds enabled", shard)})
		return
	}

	sellerPub := a.sellerMarketPub()
	durSec := listing.EffectiveSubscriptionDurationSec()
	rights := firstNonEmpty(strings.TrimSpace(listing.UsageRights), "inference_only")
	prep, ok := a.prepareBRC105PaymentWithSplits(w, r, "market_subscription:"+shard, listing.SubscriptionPriceSats, nil, map[string]any{
		"shard":           shard,
		"pricingMode":     "subscription",
		"subscriptionSec": durSec,
		"usageRights":     rights,
		"sellerPub":       sellerPub,
	})
	if !ok {
		return
	}
	txid, paid, _, ok := a.commitPreparedBRC105Payment(w, r, prep)
	if !ok {
		return
	}

	now := time.Now().Unix()
	subID := "sub-" + shortRandHex(8)
	sub := store.ShardSubscription{
		SubID:       subID,
		Shard:       shard,
		BuyerPub:    buyerPub,
		SellerPub:   sellerPub,
		PricingMode: "subscription",
		PriceSats:   paid,
		PaymentTxID: txid,
		UsageRights: rights,
		StartedAt:   now,
		ExpiresAt:   now + durSec,
		LastSeq:     0,
		Active:      true,
	}
	if err := a.mem.DB().CreateShardSubscription(sub); err != nil { //nolint:contextcheck // store.DB has no ctx
		writeJSON(w, http.StatusConflict, map[string]string{"error": "create subscription: " + err.Error()})
		return
	}

	feedURL := strings.TrimRight(requestBaseURL(r), "/") + "/v1/market/feeds/" + shard
	feedTopic := ""
	if a.mem != nil && a.mem.Chain() != nil {
		feedTopic = bstack.FeedTopic(a.mem.Chain().Network(), sellerPub, shard)
	}
	dr, drTok := a.signMarketDealReceiptWithPayment(r.Context(), market.DealReceipt{
		Version:       market.DealReceiptVersion,
		Net:           a.mem.Chain().Network(),
		DealID:        subID,
		OfferID:       "subscription:" + shard,
		BuyerPub:      buyerPub,
		SellerPub:     sellerPub,
		Domains:       listing.Domains,
		PriceSats:     paid,
		PaymentTxID:   txid,
		KeyCommitment: "subscription:" + subID,
		SettledAt:     now,
	}, prep)
	if err := a.mem.DB().RecordEconomicsEvent(store.EconomicsEventRow{ //nolint:contextcheck // store.DB has no ctx
		Kind:      "deal_sell",
		SatsDelta: int64(min(paid, 1<<62)), //nolint:gosec // G115: clamped to <= 2^62 sats
		Shard:     shard,
		DealID:    subID,
		CreatedAt: now,
	}); err != nil {
		log.Printf("server: record subscription economics event %s: %v", subID, err)
	}
	a.BroadcastDashboardEvent("subscription_created")
	respBody := map[string]any{
		"ok":               true,
		"subId":            subID,
		"shard":            shard,
		"feedUrl":          feedURL,
		"feedTopic":        feedTopic,
		"startedAt":        sub.StartedAt,
		"expiresAt":        sub.ExpiresAt,
		"usageRights":      sub.UsageRights,
		"paidSats":         paid,
		"paymentTxid":      txid,
		"dealReceipt":      dr,
		"dealReceiptToken": drTok,
		"truthNote":        reasoning.TruthNote,
	}
	if brc104CallerFrom(r.Context()) != nil {
		tkt, tExp := a.mintFeedStreamTicket(subID, shard, buyerPub, now)
		respBody["streamTicket"] = tkt
		respBody["ticketExpiresAt"] = tExp
	}
	writeJSON(w, http.StatusOK, respBody)
}

func (a *App) handleMarketFeedTicket(w http.ResponseWriter, r *http.Request) {
	if a.auth104 == nil {
		auth104.Write(w, auth104.Error(http.StatusServiceUnavailable, "ERR_AUTH_UNAVAILABLE", "BRC-104 authentication is unavailable on this node"))
		return
	}
	shard := strings.TrimSpace(r.PathValue("shard"))
	a.auth104.Serve(w, r, 4<<10, func(_ context.Context, _ *http.Request, body []byte, who *auth104.Caller) auth104.Reply {
		if who == nil || strings.TrimSpace(who.Hex) == "" {
			return auth104.Error(http.StatusUnauthorized, "ERR_AUTH_REQUIRED", "feed stream tickets require BRC-104 authentication")
		}
		var in struct {
			SubID string `json:"subId"`
		}
		if len(bytes.TrimSpace(body)) > 0 {
			if err := json.Unmarshal(body, &in); err != nil {
				return auth104.Error(http.StatusBadRequest, "ERR_BAD_REQUEST", "invalid JSON body")
			}
		}
		subID := strings.TrimSpace(in.SubID)
		if shard == "" || subID == "" {
			return auth104.Error(http.StatusBadRequest, "ERR_BAD_REQUEST", "shard and subId are required")
		}
		sub, err := a.mem.DB().GetShardSubscription(subID) //nolint:contextcheck // store.DB has no ctx
		if err != nil {
			return auth104.Error(http.StatusInternalServerError, "ERR_INTERNAL", err.Error())
		}
		if sub == nil || !sub.Active || sub.Shard != shard || !strings.EqualFold(sub.BuyerPub, who.Hex) {
			return auth104.Error(http.StatusForbidden, "ERR_FORBIDDEN", "subscription not found or not owned by BRC-104 caller")
		}
		now := time.Now().Unix()
		if now >= sub.ExpiresAt {
			return auth104.Error(http.StatusForbidden, "ERR_EXPIRED", "subscription expired")
		}
		tkt, exp := a.mintFeedStreamTicket(sub.SubID, shard, sub.BuyerPub, now)
		return auth104.JSON(http.StatusOK, map[string]any{
			"ok":        true,
			"ticket":    tkt,
			"expiresAt": exp,
		})
	})
}

func (a *App) authenticateFeedRequest(w http.ResponseWriter, r *http.Request) (*store.ShardSubscription, *store.SellListing, http.Flusher, bool) {
	shard := strings.TrimSpace(r.PathValue("shard"))
	authHdr := strings.TrimSpace(r.Header.Get("Authorization"))
	rawTicket := ""
	if len(authHdr) > 7 && strings.EqualFold(authHdr[:7], "Bearer ") {
		rawTicket = strings.TrimSpace(authHdr[7:])
	}
	now := time.Now().Unix()
	if shard == "" || rawTicket == "" {
		writeJSON(w, http.StatusUnauthorized, map[string]string{
			"error": "missing BRC-104 feed stream ticket (exchange via POST /v1/market/feeds/{shard}/ticket and pass Authorization: Bearer <ticket>)",
		})
		return nil, nil, nil, false
	}
	tkt, ok := a.consumeFeedStreamTicket(rawTicket, shard, now)
	if !ok {
		writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "invalid, expired, or already-used feed stream ticket"})
		return nil, nil, nil, false
	}
	sub, err := a.mem.DB().GetShardSubscription(tkt.subID) //nolint:contextcheck // store.DB has no ctx
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return nil, nil, nil, false
	}
	if sub == nil || !sub.Active || sub.Shard != shard || !strings.EqualFold(sub.BuyerPub, tkt.buyerPub) {
		writeJSON(w, http.StatusForbidden, map[string]string{"error": "subscription not found or unauthorized"})
		return nil, nil, nil, false
	}
	if now >= sub.ExpiresAt {
		writeJSON(w, http.StatusForbidden, map[string]string{"error": "subscription expired"})
		return nil, nil, nil, false
	}
	flusher, ok := w.(http.Flusher)
	if !ok {
		http.Error(w, "streaming unsupported", http.StatusInternalServerError)
		return nil, nil, nil, false
	}
	listing, _ := a.mem.DB().GetSellListing(shard) //nolint:contextcheck // store.DB has no ctx
	if listing == nil {
		listing = &store.SellListing{Shard: shard, AllowRaw: false, Active: true}
	}
	return sub, listing, flusher, true
}

func (a *App) replayFeedFragments(
	ctx context.Context,
	shard string,
	sub *store.ShardSubscription,
	effListing *store.SellListing,
	sinceSeq int64,
	writeSSE func(string, any),
) int64 {
	frags, rErr := a.mem.Recall(ctx, memory.RecallInput{
		Shard:                shard,
		Principal:            policy.Principal{Type: "Agent", ID: "market-seller", Level: 0},
		Action:               "disclose",
		DisallowBorg:         true,
		VerifySPV:            false,
		AllowUnanchoredDraft: true,
	})
	if rErr != nil {
		return sinceSeq
	}
	evalNow := time.Now().Unix()
	for _, f := range frags {
		if f.Seq <= sinceSeq {
			continue
		}
		eval := a.mem.EvaluateSellableFragment(ctx, f, effListing, false, "", evalNow)
		if !eval.Allowed {
			continue
		}
		writeSSE("fragment_distilled", map[string]any{
			"shard":       f.Shard,
			"seq":         f.Seq,
			"text":        f.Text,
			"hdp":         f.HDP,
			"leaf":        f.Leaf,
			"usageRights": sub.UsageRights,
			"createdAt":   f.CreatedAt,
		})
		sinceSeq = f.Seq
		if err := a.mem.DB().UpdateSubscriptionLastSeq(sub.SubID, sinceSeq); err != nil { //nolint:contextcheck // store.DB has no ctx
			log.Printf("server: update subscription %s lastSeq=%d: %v", sub.SubID, sinceSeq, err)
		}
	}
	return sinceSeq
}

func (a *App) handleMarketFeedSSE(w http.ResponseWriter, r *http.Request) {
	sub, effListing, flusher, ok := a.authenticateFeedRequest(w, r) //nolint:contextcheck // store.DB has no ctx
	if !ok {
		return
	}
	shard := sub.Shard
	sinceSeq := sub.LastSeq
	if qSeq := strings.TrimSpace(r.URL.Query().Get("sinceSeq")); qSeq != "" {
		if parsed, pErr := strconv.ParseInt(qSeq, 10, 64); pErr == nil && parsed >= 0 {
			sinceSeq = parsed
		}
	}
	ch, unsub, subOK := a.subscribeShardFeed(shard)
	if !subOK {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "shard feed subscriber limit reached"})
		return
	}
	defer unsub()

	var busSub *eventbus.Subscription
	var busEvents <-chan eventbus.Event
	var busWake <-chan struct{}
	if a.mem != nil && a.mem.EventBus() != nil {
		busSub = a.mem.EventBus().Subscribe([]string{"shard:" + shard}, 32)
		defer busSub.Close()
		busEvents = busSub.Events()
		busWake = busSub.Wake()
	}

	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")
	w.WriteHeader(http.StatusOK)

	writeSSE := func(event string, payload any) {
		raw, mErr := json.Marshal(payload)
		if mErr != nil {
			return
		}
		_, _ = fmt.Fprintf(w, "event: %s\ndata: %s\n\n", event, raw)
		flusher.Flush()
	}
	writeSSE("connected", map[string]any{
		"subId":       sub.SubID,
		"shard":       shard,
		"expiresAt":   sub.ExpiresAt,
		"usageRights": sub.UsageRights,
	})
	replayNew := func() { //nolint:contextcheck // uses r.Context() via closure
		sinceSeq = a.replayFeedFragments(r.Context(), shard, sub, effListing, sinceSeq, writeSSE)
	}
	replayNew()

	remaining := time.Until(time.Unix(sub.ExpiresAt, 0))
	if remaining <= 0 {
		writeSSE("subscription_expired", map[string]any{"subId": sub.SubID, "shard": shard})
		return
	}
	expiryTimer := time.NewTimer(remaining)
	defer expiryTimer.Stop()
	keepalive := time.NewTicker(15 * time.Second)
	defer keepalive.Stop()

	for {
		select {
		case <-r.Context().Done():
			return
		case <-a.stopCh:
			return
		case <-expiryTimer.C:
			writeSSE("subscription_expired", map[string]any{"subId": sub.SubID, "shard": shard})
			return
		case frame := <-ch:
			_, _ = fmt.Fprintf(w, "event: %s\ndata: %s\n\n", frame.Event, frame.Data)
			flusher.Flush()
		case _, ok := <-busEvents:
			if !ok {
				return
			}
			replayNew()
		case _, ok := <-busWake:
			if !ok {
				return
			}
			if busSub != nil && busSub.TakeGap() {
				replayNew()
			}
		case <-keepalive.C:
			_, _ = fmt.Fprint(w, ": keepalive\n\n")
			flusher.Flush()
		}
	}
}

func sortedMapKeys(m map[string]bool) []string {
	out := make([]string, 0, len(m))
	for k, v := range m {
		if v {
			out = append(out, k)
		}
	}
	sort.Strings(out)
	return out
}

func shortRandHex(n int) string {
	b := make([]byte, n)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}
