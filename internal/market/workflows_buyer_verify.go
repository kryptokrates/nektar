package market

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"log"
	"os"
	"strings"
	"time"

	"github.com/kryptokrates/nektar/internal/bstack"
	"github.com/kryptokrates/nektar/internal/contracts"
	"github.com/kryptokrates/nektar/internal/discovery"
	"github.com/kryptokrates/nektar/internal/memory"
	"github.com/kryptokrates/nektar/internal/memrepo"
	"github.com/kryptokrates/nektar/internal/store"
)

type buyerVerifyInput struct {
	DealID      string         `json:"dealId"`
	Want        bstack.WantAd  `json:"want"`
	TargetShard string         `json:"targetShard"`
	Chosen      bstack.OfferAd `json:"chosen"`
	PaymentTxID string         `json:"paymentTxid"`
	Sig         ClaimSignal    `json:"sig"`
}

func (a *workflowActivities) BuyerVerifyAndCommit(ctx context.Context, in buyerVerifyInput) (buyerVerifyResult, error) {
	return a.eng.buyerVerifyAndCommit(ctx, in)
}

// recoverLateBuyerClaim settles an expired-wait buyer deal whose funds are live on-chain (`PaymentTxID != ""`)
// when a late seller `reveal_key` or `EscrowGuardian` on-chain key extraction arrives (STATE-3).
func (e *Engine) recoverLateBuyerClaim(ctx context.Context, existing store.DealRecord, sig ClaimSignal) (bool, error) {
	if existing.Status == "settled" {
		return true, nil
	}
	var want bstack.WantAd
	if len(existing.WantJSON) > 0 {
		_ = json.Unmarshal(existing.WantJSON, &want)
	}
	var chosen bstack.OfferAd
	if len(existing.ChosenOfferJSON) > 0 {
		_ = json.Unmarshal(existing.ChosenOfferJSON, &chosen)
	}
	if chosen.OfferID == "" && len(chosen.SaleOffer) == 0 {
		return false, fmt.Errorf("market: late claim for deal %s missing persisted ChosenOfferJSON", existing.DealID)
	}
	res, err := e.buyerVerifyAndCommit(ctx, buyerVerifyInput{
		DealID:      existing.DealID,
		Want:        want,
		TargetShard: existing.Shard,
		Chosen:      chosen,
		PaymentTxID: existing.PaymentTxID,
		Sig:         sig,
	})
	if err != nil {
		return false, err
	}
	if res.FailedReason != "" {
		return false, fmt.Errorf("market: late claim verification failed for %s: %s", existing.DealID, res.FailedReason)
	}
	return true, nil
}

type verifiedBuyerPayload struct {
	plaintext         []byte
	deliveredText     string
	isCapsuleDelivery bool
	verifiedCap       *memrepo.MemoryCapsule
	verifiedCapRes    *memrepo.CapsuleVerifyReport
}

func (e *Engine) buyerVerifyAndCommit(rctx context.Context, in buyerVerifyInput) (buyerVerifyResult, error) {
	now := time.Now().Unix()
	targetShard := resolveBuyerTargetShard(in.TargetShard, in.Want)

	var disc *discovery.Service
	if br := e.getBroker(); br != nil {
		disc = br.disc
	}
	plaintext, resolvedKeyHex, anchorMemo, failReason := verifySaleDelivery(rctx, saleDeliveryVerifyInput{
		mem:            e.mem,
		disc:           disc,
		pol:            e.policy,
		dealID:         in.DealID,
		chosen:         in.Chosen,
		contentKeyHex:  in.Sig.ContentKeyHex,
		claimTxBEEFHex: in.Sig.ClaimTxBEEFHex,
		ciphertextHex:  in.Sig.CiphertextHex,
		proofBundle:    in.Sig.ProofBundle,
	})
	if failReason != "" {
		return buyerVerifyResult{NowUnix: now, FailedReason: failReason}, nil
	}
	in.Sig.ContentKeyHex = resolvedKeyHex

	payload, capFail := e.decodeDeliveredPayload(rctx, plaintext, in.Chosen, in.Sig, anchorMemo)
	if capFail != "" {
		return buyerVerifyResult{NowUnix: now, FailedReason: capFail}, nil
	}

	if err := e.commitDeliveredKnowledge(rctx, buyerCommitKnowledgeInput{
		dealID:      in.DealID,
		want:        in.Want,
		chosen:      in.Chosen,
		sig:         in.Sig,
		targetShard: targetShard,
		payload:     payload,
		now:         now,
	}); err != nil {
		return buyerVerifyResult{}, err
	}

	dealReceipt, dealReceiptJSON, rcptFail := e.buildAndVerifyBuyerReceipt(rctx, in, now)
	if rcptFail != "" {
		return buyerVerifyResult{NowUnix: now, FailedReason: rcptFail}, nil
	}

	if err := e.persistSettledBuyerDeal(rctx, buyerSettlePersistInput{
		in:              in,
		targetShard:     targetShard,
		payload:         payload,
		dealReceipt:     dealReceipt,
		dealReceiptJSON: dealReceiptJSON,
		now:             now,
	}); err != nil {
		return buyerVerifyResult{}, err
	}
	if br := e.getBroker(); br != nil {
		br.notify("deal_settled", map[string]any{"role": "buyer", "dealId": in.DealID, "txid": in.PaymentTxID, "sats": in.Chosen.PriceSats, "shard": targetShard})
	}
	return buyerVerifyResult{NowUnix: now, DeliveredText: payload.deliveredText, TargetShard: targetShard, DealReceipt: dealReceipt}, nil
}

func resolveBuyerTargetShard(targetShardIn string, want bstack.WantAd) string {
	if s := strings.TrimSpace(targetShardIn); s != "" {
		return s
	}
	dom := "ops"
	if len(want.Domains) > 0 {
		dom = want.Domains[0]
	}
	return "market/" + dom
}

func (e *Engine) decodeDeliveredPayload(
	rctx context.Context,
	plaintext []byte,
	chosen bstack.OfferAd,
	sig ClaimSignal,
	anchorMemo *contracts.AnchorBatchMemo,
) (verifiedBuyerPayload, string) {
	isCapsule := memrepo.IsCapsuleBytes(plaintext) || strings.EqualFold(strings.TrimSpace(chosen.PayloadFormat), "nkt")
	if !isCapsule {
		return verifiedBuyerPayload{plaintext: plaintext, deliveredText: string(plaintext)}, ""
	}
	capOpts := memrepo.CapsuleVerifyOpts{
		Objects:    e.mem.Objects(),
		Tracker:    e.mem.Chain().Tracker(),
		MemoryMode: e.mem.Chain().Network() == "memory",
	}
	if anchorMemo != nil && anchorMemo.State != nil && sig.ProofBundle != nil && len(sig.ProofBundle.AnchorBEEF) > 0 {
		capOpts.PreverifiedAnchor = &memrepo.PreverifiedAnchorHint{
			TxID:        anchorMemo.AnchorTxID,
			BeefSHA256:  sha256.Sum256(sig.ProofBundle.AnchorBEEF),
			State:       anchorMemo.State,
			Settled:     anchorMemo.Result.Settled,
			BlockHeight: anchorMemo.Result.BlockHeight,
		}
	}
	decCap, capVer, cErr := memrepo.VerifyCapsuleStream(rctx, bytes.NewReader(plaintext), capOpts)
	if cErr != nil || capVer == nil || !capVer.OK {
		reason := "invalid .nkt capsule payload"
		if cErr != nil {
			reason = cErr.Error()
		} else if capVer != nil && capVer.Reason != "" {
			reason = capVer.Reason
		}
		return verifiedBuyerPayload{}, "delivered .nkt capsule verification failed: " + reason
	}
	deliveredText := extractCapsulePreviewText(decCap)
	return verifiedBuyerPayload{
		plaintext:         plaintext,
		deliveredText:     deliveredText,
		isCapsuleDelivery: true,
		verifiedCap:       decCap,
		verifiedCapRes:    capVer,
	}, ""
}

func extractCapsulePreviewText(decCap *memrepo.MemoryCapsule) string {
	if len(decCap.Fragments) > 0 {
		return string(decCap.Fragments[0].Data)
	}
	for _, b := range decCap.Blobs {
		if !b.Redacted && !b.Encrypted && len(b.Inline) > 0 {
			return string(b.Inline)
		}
	}
	return ""
}

type buyerCommitKnowledgeInput struct {
	dealID      string
	want        bstack.WantAd
	chosen      bstack.OfferAd
	sig         ClaimSignal
	targetShard string
	payload     verifiedBuyerPayload
	now         int64
}

func (e *Engine) commitDeliveredKnowledge(rctx context.Context, in buyerCommitKnowledgeInput) error {
	autoAnchor := e.mem.Chain().Network() == "memory" && os.Getenv("NEKTAR_FAST_DEALS") != "1" && e.mem.Chain().BalanceSats() >= 250 //nolint:contextcheck // external non-ctx dependency
	if in.payload.isCapsuleDelivery {
		return e.commitDeliveredCapsule(rctx, in, autoAnchor)
	}
	dom := "ops"
	if len(in.want.Domains) > 0 {
		dom = in.want.Domains[0]
	}
	var extraParents []memrepo.ParentRef
	if in.sig.ProofBundle != nil {
		extraParents = append(extraParents, memrepo.ParentRef{
			CommitHash:  in.sig.ProofBundle.Leaf,
			AnchorTxID:  in.sig.ProofBundle.Anchor.TxID,
			AnchorVout:  in.sig.ProofBundle.Anchor.OutputIndex,
			RepoGenesis: in.sig.ProofBundle.Shard,
		})
	}
	dealRef := strings.TrimSpace(in.dealID)
	if dealRef == "" {
		dealRef = strings.TrimSpace(in.want.WantID)
	}
	if dealRef == "" {
		dealRef = shortPub(in.chosen.Pub)
	}
	remRes, rErr := e.mem.Remember(rctx, memory.RememberInput{
		Shard:         in.targetShard,
		Path:          fmt.Sprintf("market/%s-%s-%d.md", dom, shortPub(in.chosen.Pub), in.now),
		MediaType:     "text/markdown",
		Text:          in.payload.deliveredText,
		CommitMessage: fmt.Sprintf("Market import (%s, %d sats from %s)", dom, in.chosen.PriceSats, shortPub(in.chosen.Pub)),
		ExtraParents:  extraParents,
		Source:        "market:" + dealRef,
		Class:         "market:" + dom,
		Tainted:       true, // F10: purchased external knowledge is ALWAYS marked tainted!
		AutoAnchor:    autoAnchor,
		Extra: map[string]string{
			"deal_id":    dealRef,
			"seller_pub": strings.ToLower(strings.TrimSpace(in.chosen.Pub)),
		},
	})
	if rErr == nil && remRes != nil && e.mem.DB() != nil {
		fragKey := fmt.Sprintf("%s:%d", in.targetShard, remRes.Seq)
		if dealRef != "" {
			_ = e.mem.DB().SetKV("frag_deal:"+fragKey, dealRef) //nolint:contextcheck // KV has no ctx
		}
		if sellerPub := strings.ToLower(strings.TrimSpace(in.chosen.Pub)); sellerPub != "" {
			_ = e.mem.DB().SetKV("frag_seller:"+fragKey, sellerPub) //nolint:contextcheck // KV has no ctx
		}
	}
	return rErr
}

func (e *Engine) commitDeliveredCapsule(rctx context.Context, in buyerCommitKnowledgeInput, autoAnchor bool) error {
	var (
		impRes *memory.CapsuleImportResult
		impErr error
	)
	if in.payload.verifiedCap != nil && in.payload.verifiedCapRes != nil && in.payload.verifiedCapRes.OK {
		impRes, impErr = e.mem.ImportVerifiedCapsule(rctx, in.payload.verifiedCap, in.payload.verifiedCapRes, in.targetShard, memrepo.DefaultBranch, true, nil)
	} else {
		impRes, impErr = e.mem.ImportCapsuleStream(rctx, bytes.NewReader(in.payload.plaintext), in.targetShard, memrepo.DefaultBranch, true, nil, nil)
	}
	if impErr != nil {
		return fmt.Errorf("market: import delivered .nkt capsule into %s: %w", in.targetShard, impErr)
	}
	dealRef := strings.TrimSpace(in.dealID)
	if dealRef == "" {
		dealRef = strings.TrimSpace(in.want.WantID)
	}
	sellerPubLower := strings.ToLower(strings.TrimSpace(in.chosen.Pub))
	if e.mem.DB() != nil && dealRef != "" {
		for _, sq := range impRes.ImportedSeqs {
			fragKey := fmt.Sprintf("%s:%d", in.targetShard, sq)
			_ = e.mem.DB().SetKV("frag_deal:"+fragKey, dealRef) //nolint:contextcheck // KV has no ctx
			if sellerPubLower != "" {
				_ = e.mem.DB().SetKV("frag_seller:"+fragKey, sellerPubLower) //nolint:contextcheck // KV has no ctx
			}
		}
	}
	if autoAnchor && impRes.ImportedFrags > 0 {
		if _, aErr := e.mem.AnchorShard(rctx, in.targetShard); aErr != nil {
			return aErr
		}
	}
	return nil
}

func (e *Engine) buildAndVerifyBuyerReceipt(
	rctx context.Context,
	in buyerVerifyInput,
	now int64,
) (*DealReceipt, []byte, string) {
	if e.mem == nil || e.mem.Chain() == nil {
		return nil, nil, ""
	}
	buyerSignPub := e.salePubHex()
	expectedPayTxID := in.PaymentTxID
	if expectedPayTxID == "" {
		expectedPayTxID = in.Sig.ClaimTxID
	}
	hasSellerReceipt := in.Sig.DealReceipt != nil
	var dr DealReceipt
	if hasSellerReceipt {
		dr = *in.Sig.DealReceipt
		if fail := validateSellerDealReceipt(dr, in.DealID, in.Chosen, expectedPayTxID); fail != "" {
			return nil, nil, fail
		}
	} else {
		dr = e.newBuyerOnlyDealReceipt(in, buyerSignPub, expectedPayTxID, now)
	}
	if sErr := SignDealReceiptBuyer(rctx, buyerSignPub, e.signSaleDigest, &dr); sErr != nil {
		if hasSellerReceipt {
			return nil, nil, "countersign bilateral deal receipt failed: " + sErr.Error()
		}
		return nil, nil, ""
	}
	if e.mem.DB() != nil && len(dr.PaymentBEEF) == 0 {
		if prevRec, gErr := e.mem.DB().GetDeal(in.DealID); gErr == nil && len(prevRec.PaymentBEEF) > 0 { //nolint:contextcheck // external non-ctx dependency
			dr.PaymentBEEF = prevRec.PaymentBEEF
		}
	}
	if hasSellerReceipt {
		if bvr := VerifyDealReceiptForNetwork(dr, activeMarketNet(e.mem.Chain()), true); !bvr.OK || !bvr.Bilateral {
			return nil, nil, "bilateral deal receipt verification failed: " + bvr.Error
		}
		if br := e.getBroker(); br != nil && br.isStarted() {
			drCopy := dr
			sellerEP := in.Chosen.SellerURL
			br.spawnTracked(10*time.Second, func(cCtx context.Context) { //nolint:contextcheck // bounded post-settle background delivery drained on Stop()
				e.DeliverBuyerCountersig(cCtx, drCopy, sellerEP)
			})
		} else {
			e.DeliverBuyerCountersig(rctx, dr, in.Chosen.SellerURL)
		}
	}
	dealReceiptJSON, _ := json.Marshal(dr)
	if err := EnqueueDealAudit(rctx, e.mem, dr); err != nil {
		log.Printf("market: commit buyer deal audit %s: %v", in.DealID, err)
	}
	return &dr, dealReceiptJSON, ""
}

func validateSellerDealReceipt(dr DealReceipt, dealID string, chosen bstack.OfferAd, expectedPayTxID string) string {
	if dr.SellerSig == "" {
		return "seller triple-entry deal receipt missing required sellerSig"
	}
	if vr := VerifyDealReceipt(dr, false); !vr.OK || !vr.SellerVerified {
		return "seller triple-entry deal receipt signature invalid: " + vr.Error
	}
	if (dr.DealID != dealID && (chosen.WantID == "" || dr.DealID != chosen.WantID)) ||
		dr.OfferID != chosen.OfferID ||
		!strings.EqualFold(dr.SellerPub, chosen.Pub) ||
		dr.PriceSats != chosen.PriceSats ||
		(expectedPayTxID != "" && !strings.EqualFold(dr.PaymentTxID, expectedPayTxID)) ||
		(chosen.KeyCommitHex != "" && !strings.EqualFold(dr.KeyCommitment, chosen.KeyCommitHex)) ||
		(chosen.Leaf != "" && !strings.EqualFold(dr.FragmentLeaf, chosen.Leaf)) {
		return "seller triple-entry deal receipt commercial fields mismatch agreed deal"
	}
	return ""
}

func (e *Engine) newBuyerOnlyDealReceipt(in buyerVerifyInput, buyerSignPub, expectedPayTxID string, now int64) DealReceipt {
	dr := DealReceipt{
		Version:       DealReceiptVersion,
		Net:           activeMarketNet(e.mem.Chain()),
		DealID:        in.DealID,
		OfferID:       in.Chosen.OfferID,
		BuyerPub:      buyerSignPub,
		SellerPub:     in.Chosen.Pub,
		Domains:       in.Want.Domains,
		PriceSats:     in.Chosen.PriceSats,
		WantHash:      sha256CanonicalHex(in.Want),
		PaymentTxID:   expectedPayTxID,
		KeyCommitment: in.Chosen.KeyCommitHex,
		FragmentLeaf:  in.Chosen.Leaf,
		SettledAt:     now,
	}
	if e.policy != nil {
		dr.BuyerPolicyHash = e.policy.ActivePolicyHash
	}
	return dr
}

type buyerSettlePersistInput struct {
	in              buyerVerifyInput
	targetShard     string
	payload         verifiedBuyerPayload
	dealReceipt     *DealReceipt
	dealReceiptJSON []byte
	now             int64
}

func (e *Engine) persistSettledBuyerDeal(rctx context.Context, p buyerSettlePersistInput) error {
	settledRec := store.DealRecord{
		DealID:          p.in.DealID,
		Role:            "buyer",
		Status:          "settled",
		Shard:           p.targetShard,
		DealReceiptJSON: p.dealReceiptJSON,
		PaymentTxID:     p.in.PaymentTxID,
		ClaimKeyHex:     p.in.Sig.ContentKeyHex,
		DeliveredText:   p.payload.deliveredText,
		CounterpartyPub: p.in.Chosen.Pub,
		PriceSats:       p.in.Chosen.PriceSats,
		Error:           "",
		UpdatedAt:       p.now,
	}
	if e.mem == nil || e.mem.DB() == nil {
		return nil
	}
	db := e.mem.DB()
	if err := db.SettleDealAndFulfillObligations( //nolint:contextcheck // external non-ctx dependency
		mergeDealOrNew(db, settledRec), //nolint:contextcheck // external non-ctx dependency
		[]string{ObligationID(p.in.DealID, ObligationRevealOwed), ObligationID(p.in.DealID, ObligationRefundClaimable)},
		nil,
	); err != nil {
		return err
	}
	e.publishDealEvent(p.in.DealID, "settled")
	e.enrollSettledBuyerSubscription(rctx, p)
	if err := db.RecordEconomicsEvent(store.EconomicsEventRow{ //nolint:contextcheck // external non-ctx dependency
		Kind:      "deal_buy",
		SatsDelta: -int64(min(p.in.Chosen.PriceSats, 1<<62)), //nolint:gosec // G115: clamped to <= 2^62 sats
		Shard:     p.targetShard,
		DealID:    p.in.DealID,
		CreatedAt: p.now,
	}); err != nil {
		log.Printf("market: record buyer economics event %s: %v", p.in.DealID, err)
	}
	return nil
}

func (e *Engine) enrollSettledBuyerSubscription(rctx context.Context, p buyerSettlePersistInput) {
	if !strings.EqualFold(p.in.Chosen.PricingMode, "subscription") {
		return
	}
	e.mu.RLock()
	br := e.broker
	e.mu.RUnlock()
	if br == nil {
		return
	}
	if tok := strings.TrimSpace(p.in.Sig.SubInviteToken); tok != "" {
		sub, err := br.JoinMemorySubscription(rctx, UnifiedSubJoinInput{
			InviteToken: tok,
			LocalMemory: p.targetShard,
		})
		if err == nil && sub != nil && len(p.dealReceiptJSON) > 0 && e.mem != nil && e.mem.DB() != nil {
			sub.DealReceiptJSON = p.dealReceiptJSON
			sub.Domains = append([]string(nil), p.in.Want.Domains...)
			if uerr := e.mem.DB().UpsertUnifiedSubscription(*sub); uerr != nil {
				log.Printf("market: persist buyer unified subscription %s: %v", sub.SubID, uerr)
			}
		}
		return
	}
	feedURL := strings.TrimSpace(p.in.Chosen.FeedURL)
	if bstack.IsLightBSVFeedURI(feedURL) {
		_ = br.DrainBboxInboxNow(rctx)
		return
	}
	if strings.HasPrefix(feedURL, "http") && br.Subscriptions() != nil {
		var expAt int64
		if p.in.Chosen.SubscriptionSec > 0 {
			expAt = p.now + p.in.Chosen.SubscriptionSec
		}
		_ = br.Subscriptions().Ensure(store.ShardSubscription{
			SubID:           "deal:" + p.in.DealID,
			Role:            "buyer",
			Shard:           firstNonEmptyStr(p.in.Chosen.Shard, p.targetShard),
			TargetShard:     p.targetShard,
			BuyerPub:        e.salePubHex(),
			SellerPub:       strings.ToLower(strings.TrimSpace(p.in.Chosen.Pub)),
			PricingMode:     "subscription",
			PriceSats:       p.in.Chosen.PriceSats,
			PaymentTxID:     p.in.PaymentTxID,
			UsageRights:     "inference_only",
			StartedAt:       p.now,
			ExpiresAt:       expAt,
			Active:          true,
			FeedURL:         feedURL,
			Domains:         append([]string(nil), p.in.Want.Domains...),
			DealReceiptJSON: p.dealReceiptJSON,
		})
	}
}
