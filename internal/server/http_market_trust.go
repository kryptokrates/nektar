package server

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/kryptokrates/nektar/internal/core"
	"github.com/kryptokrates/nektar/internal/discovery"
	"github.com/kryptokrates/nektar/internal/market"
	"github.com/kryptokrates/nektar/internal/memory"
	"github.com/kryptokrates/nektar/internal/reasoning"
	"github.com/kryptokrates/nektar/internal/store"
)

// OfferReputationSummary holds simple local trust status for a discovered seller.
type OfferReputationSummary struct {
	TrustTier string `json:"trustTier"` // preferred | standard | blocked
}

func (a *App) enrichOffersWithTrustAndFilterMuted(offers []NetworkOffer) []NetworkOffer {
	if len(offers) == 0 {
		return []NetworkOffer{}
	}
	mutedSet := make(map[string]bool)
	if a.mem != nil && a.mem.DB() != nil {
		for _, p := range a.mem.DB().MutedSellers() {
			mutedSet[strings.ToLower(strings.TrimSpace(p))] = true
		}
	}
	var pol *market.Policy
	if a.mkt != nil {
		pol = a.mkt.Policy()
	}
	filtered := make([]NetworkOffer, 0, len(offers))
	for i := range offers {
		pub := strings.ToLower(strings.TrimSpace(offers[i].SellerPub))
		if pub != "" && mutedSet[pub] {
			continue
		}
		tier := "standard"
		if pol != nil {
			if pol.IsBlockedSeller(pub) {
				tier = "blocked"
			} else if pol.IsPreferredSeller(pub) {
				tier = "preferred"
			}
		}
		offers[i].Reputation = OfferReputationSummary{TrustTier: tier}
		filtered = append(filtered, offers[i])
	}
	return filtered
}

// handleSuggestListingPreview builds a local, opt-in PII/secret-scrubbed description & preview draft
// for a Memory shard without broadcasting anything until the seller explicitly reviews and saves.
func (a *App) handleSuggestListingPreview(w http.ResponseWriter, r *http.Request) {
	shard := strings.TrimSpace(r.PathValue("shard"))
	if shard == "" {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "shard is required"})
		return
	}
	if a.mem == nil || a.mem.DB() == nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]any{"ok": false, "error": "memory store unavailable"})
		return
	}
	recalled, err := a.mem.Recall(r.Context(), memory.RecallInput{
		Shard:                shard,
		Limit:                12,
		AllowUnanchoredDraft: true,
	})
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"ok": false, "error": err.Error()})
		return
	}
	desc, sample, skipped := buildSafePreviewSuggestion(shard, recalled)
	var basePrice uint64 = 150
	if cur, gErr := a.mem.DB().GetSellListing(shard); gErr == nil && cur != nil && cur.PriceSats > 0 { //nolint:contextcheck // store.DB has no ctx
		basePrice = cur.PriceSats
	}
	suggestedQuery := max(uint64(5), basePrice/10)
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":                     true,
		"shard":                  shard,
		"description":            desc,
		"previewSample":          sample,
		"suggestedQueryPrice":    suggestedQuery,
		"skippedSecretFragments": skipped,
		"reviewRequired":         true,
	})
}

func buildSafePreviewSuggestion(shard string, frags []memory.RecalledFragment) (description, previewSample string, skippedSecrets int) {
	lines := make([]string, 0, 3)
	for _, f := range frags {
		if strings.TrimSpace(f.Text) == "" {
			continue
		}
		first := firstNonEmptyLine(f.Text)
		if first == "" {
			continue
		}
		clean, err := market.SanitizePublicListingText(first, 120)
		if err != nil {
			skippedSecrets++
			continue
		}
		if clean != "" {
			lines = append(lines, clean)
		}
		if len(lines) >= 3 {
			break
		}
	}
	pretty := strings.ReplaceAll(shard, "-", " ")
	if len(lines) == 0 {
		description = "Verified " + pretty + " memory capsule."
		return description, "", skippedSecrets
	}
	description, _ = market.SanitizePublicListingText(pretty+" — "+lines[0], market.MaxPublicPreviewChars)
	joined := strings.Join(lines, " · ")
	previewSample, _ = market.SanitizePublicListingText(joined, market.MaxPublicPreviewChars)
	return description, previewSample, skippedSecrets
}

func firstNonEmptyLine(text string) string {
	for _, raw := range strings.Split(text, "\n") {
		s := strings.TrimSpace(strings.TrimLeft(raw, "#*-•> "))
		if s != "" {
			return s
		}
	}
	return ""
}

// handleMarketProbeQuery runs a 1-fragment BRC-105 HTTP 402 micro-probe via Broker.QueryPeer402.
func (a *App) handleMarketProbeQuery(w http.ResponseWriter, r *http.Request) {
	if a.broker == nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]any{"ok": false, "error": "market broker not attached"})
		return
	}
	var in struct {
		OfferID  string `json:"offerId"`
		Question string `json:"question"`
		MaxSats  uint64 `json:"maxSats"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 16384)).Decode(&in); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": err.Error()})
		return
	}
	offerID := strings.TrimSpace(in.OfferID)
	question := strings.TrimSpace(in.Question)
	if offerID == "" || question == "" {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "offerId and question are required"})
		return
	}
	target := a.findNetworkOfferByID(r.Context(), offerID)
	if target == nil {
		writeJSON(w, http.StatusNotFound, map[string]any{"ok": false, "error": "offer not found on connected hubs"})
		return
	}
	if strings.TrimSpace(target.QueryEndpoint) == "" || target.QueryPriceSats == 0 {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "offer does not advertise a direct per_query HTTP 402 endpoint (spot only)"})
		return
	}
	netName := ""
	if a.mem != nil && a.mem.Chain() != nil {
		netName = a.mem.Chain().Network()
	}
	if _, uErr := core.ValidateOutboundURL(target.QueryEndpoint, core.SafeHTTPOptsForNetwork(netName, 8*time.Second)); uErr != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "probe endpoint blocked by SSRF policy: " + uErr.Error()})
		return
	}
	maxSats := target.QueryPriceSats
	if in.MaxSats > 0 && in.MaxSats < maxSats {
		maxSats = in.MaxSats
	}
	policies, _ := a.mem.DB().ListOperatorPolicies() //nolint:contextcheck // store.DB has no ctx
	activePolicy := a.buildActiveCedarPolicy(policies)
	spentToday, _ := a.mem.DB().DailySpend("market_daily_spend") //nolint:contextcheck // store.DB has no ctx
	dec := evaluateCedarAction(activePolicy, cedarActionInput{
		Action:        "buy_capsule",
		PriceSats:     maxSats,
		SpentToday:    spentToday,
		Domain:        target.Domain,
		Sealed:        target.Sealed,
		SellerTrusted: offerSellerTrusted(*target),
		SellerBlocked: target.Reputation.TrustTier == "blocked",
	})
	if dec.Decision == "DENY" {
		writeJSON(w, http.StatusForbidden, map[string]any{
			"ok":            false,
			"error":         "POLICY DENY: " + strings.Join(dec.Reasons, "; "),
			"cedarDecision": dec,
		})
		return
	}
	if okSign, signCode, signReason := a.checkBrc100SigningAllowed(r.Context()); !okSign {
		writeJSON(w, http.StatusConflict, map[string]any{
			"ok":    false,
			"code":  signCode,
			"error": signReason,
		})
		return
	}
	probeCtx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
	defer cancel()
	res, err := a.broker.QueryPeer402(probeCtx, market.PeerQueryRequest{
		QueryEndpoint: target.QueryEndpoint,
		SellerPub:     target.SellerPub,
		Shard:         firstNonEmpty(target.Shard, target.Domain),
		Query:         question,
		Domains:       target.Domains,
		TargetShard:   "probe-" + target.Domain,
		MaxSats:       maxSats,
		Limit:         1,
	})
	if err != nil {
		writeJSON(w, http.StatusBadGateway, map[string]any{"ok": false, "error": err.Error()})
		return
	}
	var item map[string]any
	if len(res.Items) > 0 {
		it := res.Items[0]
		item = map[string]any{
			"shard":      it.Shard,
			"seq":        it.Seq,
			"text":       it.Text,
			"anchorTxid": it.AnchorTxID,
			"createdAt":  it.CreatedAt,
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":               true,
		"paidSats":         res.PaidSats,
		"paymentTxid":      res.PaymentTxID,
		"spvVerifiedCount": res.SPVVerifiedCount,
		"item":             item,
		"truthNote":        reasoning.TruthNote,
	})
}

// handleMarketFreePreview returns a zero-sat sample excerpt from a discovered offer's
// advertised preview metadata so users can inspect a pack before connecting a wallet.
func (a *App) handleMarketFreePreview(w http.ResponseWriter, r *http.Request) {
	var in struct {
		OfferID  string `json:"offerId"`
		Question string `json:"question"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 8192)).Decode(&in); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": err.Error()})
		return
	}
	offerID := strings.TrimSpace(in.OfferID)
	if offerID == "" {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "offerId is required"})
		return
	}
	target := a.findNetworkOfferByID(r.Context(), offerID)
	if target == nil {
		writeJSON(w, http.StatusNotFound, map[string]any{"ok": false, "error": "offer not found on connected hubs"})
		return
	}
	sample := firstNonEmpty(strings.TrimSpace(target.PreviewSample), strings.TrimSpace(target.Summary), target.Title)
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":               true,
		"freeSample":       true,
		"paidSats":         0,
		"spvVerifiedCount": 0,
		"item": map[string]any{
			"shard":     firstNonEmpty(target.Shard, target.Domain),
			"seq":       1,
			"text":      sample,
			"createdAt": target.UpdatedAt,
		},
		"truthNote": reasoning.TruthNote,
	})
}

func (a *App) handleMarketMuteSeller(w http.ResponseWriter, r *http.Request) {
	if a.mem == nil || a.mem.DB() == nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]any{"ok": false, "error": "store unavailable"})
		return
	}
	var in struct {
		SellerPub string `json:"sellerPub"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 4096)).Decode(&in); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": err.Error()})
		return
	}
	muted, err := a.mem.DB().MuteSeller(in.SellerPub) //nolint:contextcheck // store.DB has no ctx
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": err.Error()})
		return
	}
	a.BroadcastDashboardEvent("seller_muted")
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "mutedSellers": muted})
}

func (a *App) handleMarketUnmuteSeller(w http.ResponseWriter, r *http.Request) {
	if a.mem == nil || a.mem.DB() == nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]any{"ok": false, "error": "store unavailable"})
		return
	}
	pub := strings.TrimSpace(r.PathValue("pub"))
	if pub == "" {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "seller pub is required"})
		return
	}
	muted, err := a.mem.DB().UnmuteSeller(pub) //nolint:contextcheck // store.DB has no ctx
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"ok": false, "error": err.Error()})
		return
	}
	a.BroadcastDashboardEvent("seller_muted")
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "mutedSellers": muted})
}

func (a *App) findNetworkOfferByID(ctx context.Context, offerID string) *NetworkOffer {
	var peers []discovery.PeerInfo
	if a.disc != nil {
		peers = a.disc.Peers()
	}
	netOffers := a.buildNetworkOffers(ctx, peers, nil)
	for i := range netOffers {
		if netOffers[i].ID == offerID {
			return &netOffers[i]
		}
	}
	return nil
}

func offerSellerTrusted(o NetworkOffer) bool {
	return o.Reputation.TrustTier != "blocked"
}

func buildAcquireAuditFields(db *store.DB, target NetworkOffer, res any) map[string]any {
	out := map[string]any{
		"sellerPub":   target.SellerPub,
		"spvVerified": false,
		"truthNote":   reasoning.TruthNote,
	}
	resMap, ok := res.(map[string]any)
	if !ok {
		return out
	}
	if dealID, _ := resMap["dealId"].(string); dealID != "" {
		out["dealId"] = dealID
		enrichAcquireAuditFromDeal(db, dealID, out)
	}
	if txid, _ := resMap["paymentTxid"].(string); txid != "" && out["paymentTxid"] == nil {
		out["paymentTxid"] = txid
	}
	if txt, _ := resMap["deliveredText"].(string); txt != "" && out["previewText"] == nil {
		out["previewText"] = txt
	}
	return out
}

func enrichAcquireAuditFromDeal(db *store.DB, dealID string, out map[string]any) {
	if db == nil {
		return
	}
	rec, err := db.GetDeal(dealID)
	if err != nil || rec.DealID == "" {
		return
	}
	out["paymentTxid"] = rec.PaymentTxID
	out["spvVerified"] = rec.Status == "settled"
	if rec.CounterpartyPub != "" {
		out["sellerPub"] = rec.CounterpartyPub
	}
	preview := strings.TrimSpace(rec.DeliveredText)
	if preview == "" {
		return
	}
	if runes := []rune(preview); len(runes) > 320 {
		preview = strings.TrimSpace(string(runes[:319])) + "…"
	}
	out["previewText"] = preview
}

func (a *App) handleMarketRateDeal(w http.ResponseWriter, r *http.Request) {
	if a.mem == nil || a.mem.DB() == nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]any{"ok": false, "error": "memory store unavailable"})
		return
	}
	dealID := strings.TrimSpace(r.PathValue("dealId"))
	if dealID == "" {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "dealId is required"})
		return
	}
	var in struct {
		Outcome string `json:"outcome"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 4096)).Decode(&in); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": err.Error()})
		return
	}
	outcome := strings.ToLower(strings.TrimSpace(in.Outcome))
	switch outcome {
	case "useful", "positive", "ok":
		outcome = "useful"
	case "misleading", "negative", "bad":
		outcome = "misleading"
	default:
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "outcome must be 'useful' or 'misleading'"})
		return
	}
	rec, err := a.mem.DB().GetDeal(dealID) //nolint:contextcheck // store.DB has no ctx
	if err != nil || rec.DealID == "" {
		writeJSON(w, http.StatusNotFound, map[string]any{"ok": false, "error": "deal not found"})
		return
	}
	if err := a.mem.DB().SetKV("deal_rating:"+dealID, outcome); err != nil { //nolint:contextcheck // store.DB has no ctx
		writeJSON(w, http.StatusInternalServerError, map[string]any{"ok": false, "error": err.Error()})
		return
	}
	a.BroadcastDashboardEvent("deal_rated")
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "dealId": dealID, "outcome": outcome})
}

func (a *App) triggerAsyncAnnounce() {
	if a.broker == nil {
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
		defer cancel()
		_, _ = a.broker.AnnounceSelf(ctx)
	}()
}
