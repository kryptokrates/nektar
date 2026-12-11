package market

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"sort"
	"strings"
	"time"

	"github.com/kryptokrates/nektar/internal/bstack"
	"github.com/kryptokrates/nektar/internal/contracts"
	"github.com/kryptokrates/nektar/internal/store"
)

func (a *workflowActivities) BuyerEvalPolicy(_ context.Context, dealID string, want bstack.WantAd, approvedOverrideID string) (buyerPolicyEval, error) {
	return a.eng.buyerEvalPolicy(dealID, want, approvedOverrideID) //nolint:contextcheck // external non-ctx dependency
}

func (a *workflowActivities) BuyerCollectOffers(ctx context.Context, dealID string, want bstack.WantAd, in BuyerDealInput) (buyerCollectResult, error) {
	return a.eng.buyerCollectOffers(ctx, dealID, want, in)
}

func (a *workflowActivities) BuyerRankAndMatch(ctx context.Context, dealID string, want bstack.WantAd, collectRes buyerCollectResult, bypassPolicy bool, approvedCapSats uint64) (buyerRankResult, error) {
	return a.eng.buyerRankAndMatch(ctx, dealID, want, collectRes, bypassPolicy, approvedCapSats)
}

func (e *Engine) buyerEvalPolicy(dealID string, want bstack.WantAd, approvedOverrideID string) (buyerPolicyEval, error) {
	now := time.Now().Unix()
	if e.policy != nil {
		if err := e.policy.Refresh(); err != nil {
			return buyerPolicyEval{}, err
		}
	}
	kill, maxDeal, maxDay, _, spent, buyerOK, _ := e.policy.Snapshot()
	if kill {
		wantJSON, _ := json.Marshal(want)
		if err := e.persistDealRecordChecked(store.DealRecord{
			DealID:   dealID,
			Role:     "buyer",
			Status:   "failed",
			WantJSON: wantJSON,
			Error:    "market: operator kill switch is engaged",
		}); err != nil {
			return buyerPolicyEval{}, err
		}
		return buyerPolicyEval{NowUnix: now, KillSwitch: true}, nil
	}
	bypass, approvedCap, err := e.consumeBuyerApprovalOverride(dealID, want.MaxSats, approvedOverrideID)
	if err != nil {
		return buyerPolicyEval{}, err
	}

	needsApproval, reason := e.checkBuyerPolicyNeedApproval(bypass, buyerOK, maxDeal, maxDay, spent, want)
	return buyerPolicyEval{
		NowUnix:         now,
		NeedsApproval:   needsApproval,
		ApprovalReason:  reason,
		BypassPolicy:    bypass,
		ApprovedCapSats: approvedCap,
	}, nil
}

func (e *Engine) consumeBuyerApprovalOverride(dealID string, maxSats uint64, approvedOverrideID string) (bool, uint64, error) {
	if approvedOverrideID == "" {
		return false, 0, nil
	}
	if e.mem == nil || e.mem.DB() == nil {
		return true, maxSats, nil
	}
	// STATE-7 fix: bind override consumption strictly to (dealID, MaxExtraSats) instead of infinite cap!
	appr, err := e.mem.DB().GetApproval(approvedOverrideID)
	if err != nil {
		return false, 0, fmt.Errorf("market: invalid approval override %q: %w", approvedOverrideID, err)
	}
	boundDealID := appr.DealID
	if boundDealID == "" {
		boundDealID = dealID
	}
	if cErr := e.mem.DB().ConsumeApprovalOverrideBounded(approvedOverrideID, boundDealID, maxSats, 0); cErr != nil {
		return false, 0, fmt.Errorf("market: invalid or already consumed approval override %q: %w", approvedOverrideID, cErr)
	}
	approvedCap := appr.MaxExtraSats
	if approvedCap == 0 {
		approvedCap = maxSats
	}
	return true, approvedCap, nil
}

func (e *Engine) checkBuyerPolicyNeedApproval(bypass, buyerOK bool, maxDeal, maxDay, spent uint64, want bstack.WantAd) (bool, string) {
	if bypass {
		return false, ""
	}
	domainErr := e.policy.CanSpendForDomains("", want.Domains, 0)
	switch {
	case !buyerOK:
		return true, "no active buyer policy approved (run `nektar policy approve --preset buyer` or approve in Dashboard)"
	case domainErr != nil:
		return true, domainErr.Error()
	case maxDeal == 0 || want.MaxSats > maxDeal:
		return true, fmt.Sprintf("requested maxSats (%d) exceeds buyer policy maxPerDeal (%d)", want.MaxSats, maxDeal)
	case maxDay == 0 || spent+want.MaxSats > maxDay:
		var rem uint64
		if maxDay > spent {
			rem = maxDay - spent
		}
		return true, fmt.Sprintf("requested maxSats (%d) exceeds remaining daily cap (%d)", want.MaxSats, rem)
	default:
		return false, ""
	}
}

func (e *Engine) buyerCollectOffers(rctx context.Context, dealID string, want bstack.WantAd, in BuyerDealInput) (buyerCollectResult, error) {
	now := time.Now().Unix()
	wantJSON, _ := json.Marshal(want)
	offers := e.filterVerifiedPresetOffers(rctx, want, in.Offers)
	if len(offers) > 0 {
		return buyerCollectResult{NowUnix: now, Offers: offers}, nil
	}
	return e.collectLiveBuyerOffers(rctx, dealID, want, wantJSON, in.CollectTimeout, now)
}

func (e *Engine) filterVerifiedPresetOffers(rctx context.Context, want bstack.WantAd, raw []bstack.OfferAd) []bstack.OfferAd {
	if len(raw) == 0 {
		return nil
	}
	verified := make([]bstack.OfferAd, 0, len(raw))
	for _, off := range raw {
		if e.isPresetOfferValid(rctx, want, off) {
			verified = append(verified, off)
		}
	}
	return verified
}

func (e *Engine) isPresetOfferValid(rctx context.Context, want bstack.WantAd, off bstack.OfferAd) bool {
	if len(off.SaleOffer) == 0 {
		return false
	}
	var so contracts.KeyedSaleOffer
	if json.Unmarshal(off.SaleOffer, &so) != nil {
		return false
	}
	buyerPub := want.Pub
	if buyerPub == "" {
		buyerPub = off.BuyerPub
	}
	if contracts.VerifySaleOffer(&so, buyerPub, off.Leaf) != nil {
		return false
	}
	if off.Pub != "" && !strings.EqualFold(so.SellerPub, off.Pub) {
		return false
	}
	if so.Config.Price != off.PriceSats {
		return false
	}
	if off.KeyCommitHex != "" && !strings.EqualFold(so.KeyCommitment, off.KeyCommitHex) {
		return false
	}
	return true
}

func (e *Engine) collectLiveBuyerOffers(rctx context.Context, dealID string, want bstack.WantAd, wantJSON []byte, collectTimeout time.Duration, now int64) (buyerCollectResult, error) {
	br := e.getBroker()
	if br == nil {
		if err := e.persistDealRecordChecked(store.DealRecord{ //nolint:contextcheck // external non-ctx dependency
			DealID:   dealID,
			Role:     "buyer",
			Status:   "failed",
			WantJSON: wantJSON,
			Error:    "no eligible offers under policy",
		}); err != nil {
			return buyerCollectResult{}, err
		}
		return buyerCollectResult{NowUnix: now, PolicyRejected: true, Error: "no eligible offers under policy"}, nil
	}
	var activeHosts []string
	if br.Discovery() != nil {
		activeHosts = append([]string(nil), br.Discovery().ActiveHosts()...) //nolint:contextcheck // external non-ctx dependency
		sort.Strings(activeHosts)
	}
	if err := e.persistDealRecordChecked(store.DealRecord{ //nolint:contextcheck // external non-ctx dependency
		DealID:   dealID,
		Role:     "buyer",
		Status:   "collecting",
		WantJSON: wantJSON,
	}); err != nil {
		return buyerCollectResult{}, err
	}
	offers, firstOfferMs, cErr := br.CollectOffersForWant(rctx, want, collectTimeout)
	if cErr != nil {
		if pErr := e.persistDealRecordChecked(store.DealRecord{ //nolint:contextcheck // external non-ctx dependency
			DealID:   dealID,
			Role:     "buyer",
			Status:   "failed",
			WantJSON: wantJSON,
			Error:    cErr.Error(),
		}); pErr != nil {
			return buyerCollectResult{}, pErr
		}
		return buyerCollectResult{NowUnix: now, PolicyRejected: true, Error: cErr.Error()}, nil
	}
	if len(offers) == 0 {
		return e.recordNoOffersResult(dealID, want, wantJSON, activeHosts, now) //nolint:contextcheck // external non-ctx dependency
	}
	return buyerCollectResult{
		NowUnix:      now,
		Offers:       offers,
		ActiveHosts:  activeHosts,
		FirstOfferMs: firstOfferMs,
	}, nil
}

func (e *Engine) recordNoOffersResult(dealID string, want bstack.WantAd, wantJSON []byte, activeHosts []string, now int64) (buyerCollectResult, error) {
	dom := "ops"
	if len(want.Domains) > 0 {
		dom = want.Domains[0]
	}
	if e.mem != nil && e.mem.DB() != nil {
		if err := e.mem.DB().RecordUnmatchedWant(store.UnmatchedWantRecord{
			WantID:  dealID,
			Domain:  dom,
			Query:   want.Query,
			MaxSats: want.MaxSats,
		}); err != nil {
			log.Printf("market: record unmatched want %s: %v", dealID, err)
		}
	}
	msg := fmt.Sprintf("no valid offers received for domain %q", dom)
	if err := e.persistDealRecordChecked(store.DealRecord{
		DealID:   dealID,
		Role:     "buyer",
		Status:   "expired",
		WantJSON: wantJSON,
		Error:    msg,
	}); err != nil {
		return buyerCollectResult{}, err
	}
	return buyerCollectResult{NowUnix: now, NoOffers: true, ActiveHosts: activeHosts, Error: msg}, nil
}

func (e *Engine) buyerRankAndMatch(_ context.Context, dealID string, want bstack.WantAd, collectRes buyerCollectResult, bypassPolicy bool, approvedCapSats uint64) (buyerRankResult, error) {
	now := time.Now().Unix()
	wantJSON, _ := json.Marshal(want)
	if e.policy != nil {
		if err := e.policy.Refresh(); err != nil {
			return buyerRankResult{}, err
		}
	}
	var rankPol *Policy
	if !bypassPolicy {
		rankPol = e.policy
	}
	eligibleOffers := filterOffersByApprovedCap(collectRes.Offers, bypassPolicy, approvedCapSats)
	if len(eligibleOffers) == 0 {
		return e.persistPolicyRejectedRank(dealID, wantJSON, now)
	}
	ranked := RankOffers(want, eligibleOffers, rankPol)
	if len(ranked) == 0 {
		return e.persistPolicyRejectedRank(dealID, wantJSON, now)
	}

	chosen := ranked[0].Offer
	candidates := buildTopKCandidates(chosen, ranked, 3)
	chosenJSON, _ := json.Marshal(chosen)
	if err := e.persistDealRecordChecked(store.DealRecord{
		DealID:          dealID,
		Role:            "buyer",
		Status:          "offered",
		WantJSON:        wantJSON,
		ChosenOfferJSON: chosenJSON,
		CounterpartyPub: chosen.Pub,
		PriceSats:       chosen.PriceSats,
		ChirpURL:        chosen.ChirpURL,
		IsHubSeller:     chosen.IsHub,
		FirstOfferMs:    collectRes.FirstOfferMs,
	}); err != nil {
		return buyerRankResult{}, err
	}
	return buyerRankResult{
		NowUnix:      now,
		Chosen:       &chosen,
		Candidates:   candidates,
		FirstOfferMs: collectRes.FirstOfferMs,
	}, nil
}

func filterOffersByApprovedCap(offers []bstack.OfferAd, bypassPolicy bool, approvedCapSats uint64) []bstack.OfferAd {
	if !bypassPolicy || approvedCapSats == 0 {
		return offers
	}
	filtered := make([]bstack.OfferAd, 0, len(offers))
	for _, off := range offers {
		if off.PriceSats <= approvedCapSats {
			filtered = append(filtered, off)
		}
	}
	return filtered
}

func (e *Engine) persistPolicyRejectedRank(dealID string, wantJSON []byte, now int64) (buyerRankResult, error) {
	msg := "no eligible offers under policy"
	if err := e.persistDealRecordChecked(store.DealRecord{
		DealID:   dealID,
		Role:     "buyer",
		Status:   "failed",
		WantJSON: wantJSON,
		Error:    msg,
	}); err != nil {
		return buyerRankResult{}, err
	}
	return buyerRankResult{NowUnix: now, PolicyRejected: true, Error: msg}, nil
}

func buildTopKCandidates(chosen bstack.OfferAd, ranked []ScoredOffer, k int) []bstack.OfferAd {
	if k <= 0 {
		k = 3
	}
	out := make([]bstack.OfferAd, 0, k)
	seen := make(map[string]bool, k)
	out = append(out, chosen)
	if chosen.OfferID != "" {
		seen[chosen.OfferID] = true
	}
	for _, ro := range ranked {
		if len(out) >= k {
			break
		}
		if ro.Offer.OfferID != "" && seen[ro.Offer.OfferID] {
			continue
		}
		if ro.Offer.OfferID == chosen.OfferID && ro.Offer.Pub == chosen.Pub {
			continue
		}
		if ro.Offer.OfferID != "" {
			seen[ro.Offer.OfferID] = true
		}
		out = append(out, ro.Offer)
	}
	return out
}
