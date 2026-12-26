package marketsvc

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/kryptokrates/nektar-core/bstack"
	"github.com/kryptokrates/nektar-core/discovery"
	"github.com/kryptokrates/nektar-core/protocol"
	"github.com/kryptokrates/nektar-core/store"
	"github.com/kryptokrates/nektar-core/sysutil"
	nwallet "github.com/kryptokrates/nektar-core/wallet"
	"github.com/kryptokrates/nektar/internal/judge"
)

// Engine coordinates 1bsv native fragment listings, multi-Hub replica audits, atomic purchases,
// Wanted bounties (`bcommon/race`), L1 kill-switch retractions, and the "Where the money went" ledger.
type Engine struct {
	mem          *judge.Service
	disc         *discovery.Service
	httpClient   *http.Client
	dataDir      string
	companionURL string // optional override for tests
	mu           sync.Mutex
}

// New creates a Market Engine backed by Judge's DB/Chain/EventBus and Discovery's CarrierTreeManager.
func New(mem *judge.Service, disc *discovery.Service, hc *http.Client, dataDir string) *Engine {
	if hc == nil {
		netName := ""
		if mem != nil && mem.Chain() != nil {
			netName = mem.Chain().Network()
		}
		hc = sysutil.SafeHTTPClientForNetwork(netName, 10*time.Second)
	}
	return &Engine{
		mem:        mem,
		disc:       disc,
		httpClient: hc,
		dataDir:    dataDir,
	}
}

// SetCompanionURL overrides the loopback nektar-memory companion URL (used by isolated tests).
func (e *Engine) SetCompanionURL(u string) {
	e.mu.Lock()
	e.companionURL = strings.TrimRight(strings.TrimSpace(u), "/")
	e.mu.Unlock()
}

func (e *Engine) loadStateLocked() persistedMarketState {
	var st persistedMarketState
	if e.mem != nil && e.mem.DB() != nil {
		_, _ = e.mem.DB().GetJSON(kvMarketStateV1, &st)
	}
	return st
}

func (e *Engine) saveStateLocked(st persistedMarketState) error {
	if e.mem == nil || e.mem.DB() == nil {
		return nil
	}
	if len(st.History) > 500 {
		st.History = st.History[:500]
	}
	return e.mem.DB().SetJSON(kvMarketStateV1, st)
}

func (e *Engine) emitEvent(action string, payload map[string]any) {
	if e == nil || e.mem == nil || e.mem.EventBus() == nil {
		return
	}
	if payload == nil {
		payload = map[string]any{}
	}
	payload["topic"] = "market"
	payload["action"] = action
	payload["atUnix"] = time.Now().Unix()
	e.mem.EventBus().Publish("market", action, payload)
}

func (e *Engine) activeHubs(override []string) []string {
	if len(override) > 0 {
		var out []string
		for _, h := range override {
			if u := strings.TrimRight(strings.TrimSpace(h), "/"); u != "" {
				out = append(out, u)
			}
		}
		if len(out) > 0 {
			return out
		}
	}
	if e.disc != nil {
		return e.disc.ActiveHosts()
	}
	return nil
}

func (e *Engine) selfIdentity() (pubHex, handle, netName string) {
	netName = "main"
	if e.mem != nil && e.mem.Chain() != nil {
		pubHex = strings.ToLower(strings.TrimSpace(e.mem.Chain().IdentityPubHex()))
		if n := strings.TrimSpace(e.mem.Chain().Network()); n != "" {
			netName = n
		}
	}
	if e.mem != nil {
		if fp := e.mem.SignerFingerProof(); fp != nil && fp.Handle != "" {
			handle = fp.Handle
		}
	}
	return pubHex, handle, netName
}

func (e *Engine) resolvePeerHandle(pubHex string) string {
	clean := strings.ToLower(strings.TrimSpace(pubHex))
	if clean == "" {
		return ""
	}
	selfPub, selfHandle, _ := e.selfIdentity()
	if clean == selfPub && selfHandle != "" {
		return selfHandle
	}
	if e.disc != nil {
		for _, p := range e.disc.Peers() {
			if strings.EqualFold(p.Pub, clean) && strings.TrimSpace(p.Handle) != "" {
				return p.Handle
			}
		}
	}
	if len(clean) > 14 {
		return clean[:8] + "…" + clean[len(clean)-4:]
	}
	return clean
}

// Overview computes the complete Market snapshot: live Hub replica agreement, local fragment bounty matches,
// "The Honey Loom" 3-column graph, and the "Where the money went" ledger.
func (e *Engine) Overview(ctx context.Context, spaceFilter string) (*OverviewResponse, error) {
	selfPub, selfHandle, netName := e.selfIdentity()
	hosts := e.activeHubs(nil)

	rep, _ := bstack.QueryMarketListingReplicas(ctx, hosts, netName, bstack.MarketQuery{Limit: 100}, e.httpClient)
	if rep == nil {
		rep = &bstack.MarketReplicaReport{
			OfferHubs:    map[string][]string{},
			OfferMissing: map[string][]string{},
			WantHubs:     map[string][]string{},
			AllAgree:     true,
		}
	}

	e.mu.Lock()
	st := e.loadStateLocked()
	now := time.Now().Unix()
	changed := reconcileLocalListings(&st, rep, hosts, now)
	if changed {
		_ = e.saveStateLocked(st)
	}
	e.mu.Unlock()

	pubList, purchList := filterLocalListings(st.Listings, st.Purchased, spaceFilter)
	discList := e.buildDiscoveredOffers(rep, st.Listings, st.Purchased, selfPub, spaceFilter)
	bounties := e.buildUnifiedBounties(ctx, rep, st.Bounties, selfPub, spaceFilter)
	localFrags := e.fetchPublishableFragments(ctx, spaceFilter)

	var balSats uint64
	if e.mem != nil && e.mem.Chain() != nil {
		if b, err := e.mem.Chain().Balance(ctx); err == nil {
			balSats = b.SpendableSats
		}
	}
	metrics := computeMarketMetrics(pubList, bounties, st.History, rep, selfHandle, selfPub, balSats)
	loom := buildHoneyLoomGraph(pubList, purchList, discList, bounties, st.History, rep.HubHealth, hosts, selfHandle)

	return &OverviewResponse{
		OK:               true,
		Metrics:          metrics,
		Loom:             loom,
		Published:        pubList,
		Discover:         discList,
		Purchased:        purchList,
		Bounties:         bounties,
		SuggestedGaps:    e.collectUnprovableGaps(spaceFilter),
		HubHealth:        rep.HubHealth,
		History:          filterHistoryEntries(st.History, HistoryFilter{Space: spaceFilter, Limit: 50}),
		LocalPublishable: localFrags,
	}, nil
}

func reconcileLocalListings(st *persistedMarketState, rep *bstack.MarketReplicaReport, hosts []string, now int64) bool {
	changed := false
	for i := range st.Listings {
		rec := &st.Listings[i]
		if rec.Status == "active" && rec.ExpiresAt > 0 && rec.ExpiresAt < now {
			rec.Status = "expired"
			changed = true
		}
		if rec.Status != "active" {
			continue
		}
		if confirmed, ok := rep.OfferHubs[rec.OfferID]; ok && len(confirmed) > 0 {
			rec.ConfirmedHubs = confirmed
			rec.MissingHubs = rep.OfferMissing[rec.OfferID]
		} else if len(hosts) > 0 && len(rec.ConfirmedHubs) == 0 {
			rec.MissingHubs = hosts
		}
	}
	return changed
}

func filterLocalListings(listings, purchased []MarketListingRecord, spaceFilter string) (pubOut, purchOut []MarketListingRecord) {
	sp := strings.TrimSpace(spaceFilter)
	pubOut = make([]MarketListingRecord, 0, len(listings))
	for _, r := range listings {
		if sp == "" || strings.EqualFold(r.Space, sp) {
			pubOut = append(pubOut, r)
		}
	}
	purchOut = make([]MarketListingRecord, 0, len(purchased))
	for _, r := range purchased {
		if sp == "" || strings.EqualFold(r.Space, sp) || strings.EqualFold(r.AdoptedSpace, sp) {
			purchOut = append(purchOut, r)
		}
	}
	return pubOut, purchOut
}

func (e *Engine) buildDiscoveredOffers(
	rep *bstack.MarketReplicaReport,
	mine, purchased []MarketListingRecord,
	selfPub, spaceFilter string,
) []MarketListingRecord {
	mineSet := make(map[string]bool, len(mine))
	for _, m := range mine {
		mineSet[m.OfferID] = true
	}
	purchSet := make(map[string]bool, len(purchased))
	for _, p := range purchased {
		purchSet[p.OfferID] = true
	}
	sp := strings.TrimSpace(spaceFilter)
	out := make([]MarketListingRecord, 0, len(rep.Offers))
	for _, so := range rep.Offers {
		o := so.Offer
		if mineSet[o.OfferID] || strings.EqualFold(o.Pub, selfPub) {
			continue
		}
		meta := bstack.DecodeFragmentListingMeta(o)
		if sp != "" && !strings.EqualFold(meta.Space, sp) && !slices.ContainsFunc(o.Domains, func(d string) bool { return strings.EqualFold(d, sp) }) {
			continue
		}
		handle := meta.SellerHandle
		if handle == "" {
			handle = e.resolvePeerHandle(o.Pub)
		}
		out = append(out, MarketListingRecord{
			OfferID:          o.OfferID,
			ProductKind:      meta.ProductKind,
			Title:            firstNonEmpty(meta.Title, o.Description, o.OfferID),
			Summary:          o.Description,
			Space:            meta.Space,
			Domains:          o.Domains,
			Tags:             o.Tags,
			PriceSats:        o.PriceSats,
			Fragments:        meta.Fragments,
			SharedCount:      meta.SharedCount,
			KeptPrivateCount: meta.KeptPrivateCount,
			MinEpoch:         meta.MinEpoch,
			MaxEpoch:         meta.MaxEpoch,
			ChirpURL:         o.ChirpURL,
			BboxOffice:       firstNonEmpty(meta.BboxOffice, o.BboxOffice),
			SellerPubHex:     strings.ToLower(o.Pub),
			SellerHandle:     handle,
			IsMine:           false,
			Purchased:        purchSet[o.OfferID],
			ConfirmedHubs:    rep.OfferHubs[o.OfferID],
			MissingHubs:      rep.OfferMissing[o.OfferID],
			Status:           "active",
			ExpiresAt:        o.Exp / 1000,
		})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ExpiresAt > out[j].ExpiresAt })
	return out
}

// Publish runs a zero-Vault Shared-vs-Private preview (`DryRun=true`) or mints and publishes a funded
// `1bsv` OfferAd carrier for exact `space#seq` fragments (`MemoryPacket`) or an epoch `KeyRing` pass.
func (e *Engine) Publish(ctx context.Context, in PublishInput) (*MarketListingRecord, error) {
	sp := strings.TrimSpace(in.Space)
	if sp == "" {
		sp = "personal"
	}
	kind := strings.ToLower(strings.TrimSpace(in.ProductKind))
	if kind == "" {
		kind = bstack.MarketProductMemoryPacket
	}
	if kind != bstack.MarketProductMemoryPacket && kind != bstack.MarketProductKeyRingPass {
		return nil, fmt.Errorf("market publish: unsupported productKind %q (expected memory_packet or keyring_pass)", in.ProductKind)
	}
	selfPub, selfHandle, netName := e.selfIdentity()
	if selfPub == "" {
		return nil, errors.New("market publish: node signing identity unavailable")
	}

	built, err := e.prepareListingArtifact(ctx, sp, kind, in)
	if err != nil {
		return nil, err
	}
	meta := bstack.FragmentListingMeta{
		ProductKind:      kind,
		Title:            built.title,
		SellerHandle:     selfHandle,
		Space:            sp,
		Fragments:        built.fragments,
		SharedCount:      max(1, len(built.shared)),
		KeptPrivateCount: len(built.keptPrivate),
		MinEpoch:         in.MinEpoch,
		MaxEpoch:         in.MaxEpoch,
		BboxOffice:       bstack.NormalizeBboxOffice("nektar"),
	}
	saleOfferJSON, err := bstack.EncodeFragmentListingMeta(meta)
	if err != nil {
		return nil, err
	}

	now := time.Now()
	ttlHours := in.TTLHours
	if ttlHours <= 0 || ttlHours > 168 {
		ttlHours = 168
	}
	exp := now.Add(time.Duration(ttlHours) * time.Hour)
	doms := cleanDomainList(in.Domains, sp)
	offerID := buildDeterministicOfferID(selfPub, sp, kind, built.fragments, in.MinEpoch, in.MaxEpoch)

	rec := &MarketListingRecord{
		OfferID:          offerID,
		ProductKind:      kind,
		Title:            built.title,
		Summary:          built.summary,
		Space:            sp,
		Domains:          doms,
		Tags:             in.Tags,
		PriceSats:        in.PriceSats,
		Fragments:        built.fragments,
		Shared:           built.shared,
		KeptPrivate:      built.keptPrivate,
		SharedCount:      meta.SharedCount,
		KeptPrivateCount: meta.KeptPrivateCount,
		MinEpoch:         in.MinEpoch,
		MaxEpoch:         in.MaxEpoch,
		PacketBase64:     built.packetB64,
		KeyRingJSON:      built.keyRingJSON,
		BboxOffice:       meta.BboxOffice,
		SellerPubHex:     selfPub,
		SellerHandle:     selfHandle,
		IsMine:           true,
		TargetHubs:       e.activeHubs(in.Hubs),
		Status:           "active",
		CreatedAt:        now.Unix(),
		ExpiresAt:        exp.Unix(),
	}
	if in.DryRun {
		rec.PacketBase64 = ""
		rec.KeyRingJSON = ""
		return rec, nil
	}

	if err := e.storeAndBroadcastListing(ctx, rec, meta, saleOfferJSON, netName, exp); err != nil {
		return nil, err
	}

	e.mu.Lock()
	st := e.loadStateLocked()
	st.Listings = upsertListingByID(st.Listings, *rec)
	if rec.PriceSats == 0 {
		st.History = prependHistory(st.History, MarketLedgerEntry{
			ID:           "led-" + rec.OfferID + "-free",
			AtUnix:       now.Unix(),
			Direction:    "self",
			EventKind:    "free_drop",
			Headline:     fmt.Sprintf("Published free Public memory %s", summarizeFragmentRefs(rec)),
			Space:        sp,
			FragmentRefs: collectRefStrings(rec.Fragments),
			OfferID:      rec.OfferID,
			HubURL:       firstSliceItem(rec.ConfirmedHubs),
			Status:       "free",
		})
	}
	_ = e.saveStateLocked(st)
	e.mu.Unlock()

	e.emitEvent("published", map[string]any{
		"offerId":       rec.OfferID,
		"productKind":   rec.ProductKind,
		"title":         rec.Title,
		"space":         rec.Space,
		"fragments":     collectRefStrings(rec.Fragments),
		"priceSats":     rec.PriceSats,
		"confirmedHubs": rec.ConfirmedHubs,
	})
	cp := *rec
	cp.PacketBase64 = ""
	cp.KeyRingJSON = ""
	return &cp, nil
}

func (e *Engine) storeAndBroadcastListing(
	ctx context.Context,
	rec *MarketListingRecord,
	meta bstack.FragmentListingMeta,
	saleOfferJSON json.RawMessage,
	netName string,
	exp time.Time,
) error {
	if rec.PacketBase64 != "" && e.mem != nil && e.mem.Objects() != nil {
		rawPkt, err := base64.StdEncoding.DecodeString(rec.PacketBase64)
		if err == nil && len(rawPkt) > 0 {
			chirpURL, _, hashes, cErr := bstack.StoreChirpWithHashes(e.mem.Objects(), rawPkt)
			if cErr == nil {
				rec.ChirpURL = chirpURL
				// Pattern 10: Paid content stays encrypted/withheld until paid; only 0-sat drops are unauthenticated public CHIRP reads.
				if rec.PriceSats == 0 && e.mem.DB() != nil {
					hexes := make([]string, len(hashes))
					for i, h := range hashes {
						hexes[i] = hex.EncodeToString(h[:])
					}
					_ = e.mem.DB().AllowPublicChirpHashes(hexes, time.Now().Unix())
				}
			}
		}
	}
	pricingMode := "spot"
	payloadFmt := "nektar-memory-packet"
	if rec.ProductKind == bstack.MarketProductKeyRingPass {
		pricingMode = "subscription"
		payloadFmt = "nektar-keyring"
	}
	desc := rec.Title
	if len(desc) > 260 {
		desc = desc[:260]
	}
	offer := bstack.OfferAd{
		OfferID:        rec.OfferID,
		WantID:         "open",
		Pub:            rec.SellerPubHex,
		Net:            protocol.NormalizeNetworkDefault(netName),
		Domains:        rec.Domains,
		PriceSats:      rec.PriceSats,
		UnitCount:      uint32(max(1, min(len(rec.Fragments), 1000))), // #nosec G115 -- clamped 1..1000
		PricingMode:    pricingMode,
		Shard:          rec.Space,
		Leaf:           bstack.DeriveListingLeafHex(meta, saleOfferJSON),
		ChirpURL:       rec.ChirpURL,
		PayIdentityKey: rec.SellerPubHex,
		BboxOffice:     rec.BboxOffice,
		SaleOffer:      saleOfferJSON,
		Description:    desc,
		Tags:           truncateTags(rec.Tags),
		PayloadFormat:  payloadFmt,
		Revision:       1,
		Exp:            exp.UnixMilli(),
	}
	sig, err := e.signMarketArtifact(ctx, offer)
	if err != nil {
		return fmt.Errorf("market publish: sign OfferAd: %w", err)
	}
	payload, err := bstack.NewOfferPayload(bstack.SignedOffer{Offer: offer, Sig: sig})
	if err != nil {
		return err
	}
	if e.disc != nil && e.mem != nil && e.mem.Chain() != nil && e.mem.Chain().WalletInterface() != nil {
		tree := e.disc.CarrierTree(nil)
		beef, outpoint, carrierTxID, mErr := tree.MintCarrier(ctx, payload)
		if mErr == nil {
			rec.CarrierTxID = carrierTxID
			rec.FundingTreeTxID, rec.FundingVout = splitOutpoint(outpoint)
			topics := bstack.TopicsForMarketAd(offer.Net, offer.Domains, "")
			if len(rec.TargetHubs) > 0 {
				if taken, sErr := e.disc.SubmitTopicBEEF(ctx, "submit:offer", rec.TargetHubs, beef, topics); sErr == nil && taken > 0 {
					rec.ConfirmedHubs = append([]string(nil), rec.TargetHubs...)
				} else if sErr != nil {
					rec.MissingHubs = append([]string(nil), rec.TargetHubs...)
				}
			}
		}
	}
	return nil
}

// Retract executes the 1BSV Pattern 7 L1 Kill-Switch (`RetractCarrier` spending the carrier's funding-tree slot)
// and publishes a signed `RetirementAd` so every conforming Hub drops the listing immediately.
func (e *Engine) Retract(ctx context.Context, offerID string) (*MarketListingRecord, error) {
	id := strings.TrimSpace(offerID)
	if id == "" {
		return nil, errors.New("market retract: offerId is required")
	}
	e.mu.Lock()
	st := e.loadStateLocked()
	idx := slices.IndexFunc(st.Listings, func(r MarketListingRecord) bool { return r.OfferID == id })
	if idx < 0 {
		e.mu.Unlock()
		return nil, fmt.Errorf("market retract: listing %q not found", id)
	}
	rec := st.Listings[idx]
	e.mu.Unlock()

	if rec.Status == "retracted" {
		return &rec, nil
	}

	var sweepTxID string
	if rec.FundingTreeTxID != "" && e.disc != nil {
		if txid, _, err := e.disc.CarrierTree(nil).RetractCarrier(ctx, rec.FundingTreeTxID, rec.FundingVout); err == nil {
			sweepTxID = txid
		}
	}
	selfPub, _, netName := e.selfIdentity()
	if selfPub != "" && e.disc != nil {
		ret := bstack.RetirementAd{
			TargetID: rec.OfferID,
			Target:   "offer",
			Pub:      selfPub,
			Net:      protocol.NormalizeNetworkDefault(netName),
			Domains:  rec.Domains,
			Exp:      time.Now().Add(24 * time.Hour).UnixMilli(),
		}
		if sig, sErr := e.signMarketArtifact(ctx, ret); sErr == nil {
			if p, pErr := bstack.NewRetirementPayload(bstack.SignedRetirement{Retirement: ret, Sig: sig}); pErr == nil {
				_, _ = e.disc.BuildAndSubmitMarketAd(ctx, nil, p, e.activeHubs(rec.TargetHubs), bstack.TopicsForMarketAd(ret.Net, ret.Domains, ""))
			}
		}
	}

	now := time.Now().Unix()
	e.mu.Lock()
	st = e.loadStateLocked()
	idx = slices.IndexFunc(st.Listings, func(r MarketListingRecord) bool { return r.OfferID == id })
	if idx >= 0 {
		st.Listings[idx].Status = "retracted"
		st.Listings[idx].RetractedAt = now
		st.Listings[idx].ConfirmedHubs = nil
		rec = st.Listings[idx]
	}
	st.History = prependHistory(st.History, MarketLedgerEntry{
		ID:           fmt.Sprintf("led-retract-%s-%d", id, now),
		AtUnix:       now,
		Direction:    "self",
		EventKind:    "retract_sweep",
		Headline:     fmt.Sprintf("Retracted %s via L1 carrier kill-switch", summarizeFragmentRefs(&rec)),
		Space:        rec.Space,
		FragmentRefs: collectRefStrings(rec.Fragments),
		OfferID:      rec.OfferID,
		Status:       "settled",
		TxID:         sweepTxID,
	})
	_ = e.saveStateLocked(st)
	e.mu.Unlock()

	e.emitEvent("retracted", map[string]any{
		"offerId":   rec.OfferID,
		"fragments": collectRefStrings(rec.Fragments),
		"sweepTxid": sweepTxID,
	})
	cp := rec
	cp.PacketBase64 = ""
	cp.KeyRingJSON = ""
	return &cp, nil
}

// Buy executes an atomic 1bsv purchase (or 0-sat claim), enforcing SpendGuard for AI agents,
// auto-adopting the verified MemoryPacket / KeyRing, and recording exact money-flow provenance.
func (e *Engine) Buy(ctx context.Context, in BuyInput) (map[string]any, error) {
	id := strings.TrimSpace(in.OfferID)
	if id == "" {
		return nil, errors.New("market buy: offerId is required")
	}
	target, err := e.resolveOfferForBuy(ctx, id, in.HubURL)
	if err != nil {
		return nil, err
	}
	if in.MaxPriceSats > 0 && target.PriceSats > in.MaxPriceSats {
		return nil, fmt.Errorf("market buy: listing price %d sats exceeds maxPriceSats %d", target.PriceSats, in.MaxPriceSats)
	}
	if err := e.enforceSpendGuard(target.PriceSats, in.IsAgentCaller, "buy "+id); err != nil {
		return nil, err
	}

	var payRes *nwallet.SendResult
	if target.PriceSats > 0 {
		if e.mem == nil || e.mem.Chain() == nil {
			return nil, errors.New("market buy: wallet chain port required for paid purchase")
		}
		res, sErr := e.mem.Chain().Send(ctx, nwallet.SendArgs{
			ToIdentityKey: target.SellerPubHex,
			Satoshis:      target.PriceSats,
			Description:   fmt.Sprintf("Nektar Market: %s (%s)", summarizeFragmentRefs(target), target.OfferID),
		})
		if sErr != nil {
			return nil, fmt.Errorf("market buy payment failed: %w", sErr)
		}
		payRes = res
		if e.mem.DB() != nil {
			_ = e.mem.DB().RecordPayment(store.PaymentRecord{
				Direction: store.PaymentDirOut,
				Sats:      res.Satoshis,
				Space:     firstNonEmpty(in.TargetSpace, target.Space, "personal"),
				OfferID:   target.OfferID,
				TxID:      res.TxID,
				Kind:      store.PaymentKindPool,
			})
		}
	}

	targetSpace := firstNonEmpty(strings.TrimSpace(in.TargetSpace), target.Space, "adopted")
	adopted, originOK := e.deliverAndAdoptListing(ctx, target, targetSpace)
	now := time.Now().Unix()

	var txid, dPrefix, dSuffix string
	var feeSats uint64
	status := "free"
	evKind := "free_drop"
	if payRes != nil {
		txid = payRes.TxID
		feeSats = payRes.FeeSats
		dPrefix = payRes.DerivationPrefix
		dSuffix = payRes.DerivationSuffix
		status = "settled"
		if target.ProductKind == bstack.MarketProductKeyRingPass {
			evKind = "keyring_buy"
		} else {
			evKind = "fragment_buy"
		}
	}

	purchasedCopy := *target
	purchasedCopy.Purchased = true
	purchasedCopy.AdoptedSpace = targetSpace
	purchasedCopy.OriginVerified = originOK
	purchasedCopy.PacketBase64 = ""
	purchasedCopy.KeyRingJSON = ""

	entry := MarketLedgerEntry{
		ID:                 fmt.Sprintf("led-buy-%s-%d", target.OfferID, now),
		AtUnix:             now,
		Direction:          "out",
		EventKind:          evKind,
		Headline:           fmt.Sprintf("Acquired %s from %s", summarizeFragmentRefs(target), firstNonEmpty(target.SellerHandle, e.resolvePeerHandle(target.SellerPubHex))),
		Space:              targetSpace,
		FragmentRefs:       collectRefStrings(target.Fragments),
		OfferID:            target.OfferID,
		CounterpartyHandle: firstNonEmpty(target.SellerHandle, e.resolvePeerHandle(target.SellerPubHex)),
		CounterpartyPubHex: target.SellerPubHex,
		HubURL:             firstNonEmpty(in.HubURL, firstSliceItem(target.ConfirmedHubs)),
		GrossSats:          target.PriceSats + feeSats,
		FeeSats:            feeSats,
		NetSats:            target.PriceSats,
		Status:             status,
		TxID:               txid,
		DerivationPrefix:   dPrefix,
		DerivationSuffix:   dSuffix,
		ExpiresAt:          now + 7200,
	}
	if target.PriceSats == 0 {
		entry.Direction = "self"
	}

	e.mu.Lock()
	st := e.loadStateLocked()
	st.Purchased = upsertListingByID(st.Purchased, purchasedCopy)
	// Also credit local listing stats when testing self/loopback deals.
	if idx := slices.IndexFunc(st.Listings, func(r MarketListingRecord) bool { return r.OfferID == target.OfferID }); idx >= 0 {
		st.Listings[idx].Hits++
		if target.PriceSats > 0 {
			st.Listings[idx].SoldCount++
			st.Listings[idx].EarnedSats += target.PriceSats
		}
	}
	st.History = prependHistory(st.History, entry)
	_ = e.saveStateLocked(st)
	e.mu.Unlock()

	e.emitEvent("bought", map[string]any{
		"offerId":      target.OfferID,
		"fragments":    collectRefStrings(target.Fragments),
		"sellerHandle": entry.CounterpartyHandle,
		"hubUrl":       entry.HubURL,
		"sats":         target.PriceSats,
		"feeSats":      feeSats,
		"txid":         txid,
		"adopted":      adopted,
	})
	return map[string]any{
		"ok":          true,
		"listing":     purchasedCopy,
		"ledgerEntry": entry,
		"adopted":     adopted,
	}, nil
}

type preparedArtifact struct {
	title       string
	summary     string
	fragments   []bstack.ListedFragmentRef
	shared      []MarketPreviewItem
	keptPrivate []MarketPreviewItem
	packetB64   string
	keyRingJSON string
}

func (e *Engine) prepareListingArtifact(ctx context.Context, space, kind string, in PublishInput) (*preparedArtifact, error) {
	if kind == bstack.MarketProductKeyRingPass {
		return e.prepareKeyRingArtifact(ctx, space, in)
	}
	shareReq := map[string]any{
		"space":      space,
		"seq":        in.Seq,
		"title":      strings.TrimSpace(in.Title),
		"dryRun":     in.DryRun,
		"wholeSpace": in.Seq == 0 && len(in.Seqs) == 0,
	}
	var shareOut struct {
		SourceSpace      string              `json:"sourceSpace"`
		SourceSeq        int64               `json:"sourceSeq"`
		SharedSeq        int64               `json:"sharedSeq"`
		Title            string              `json:"title"`
		QualityTier      string              `json:"qualityTier"`
		Shared           []MarketPreviewItem `json:"shared"`
		KeptPrivate      []MarketPreviewItem `json:"keptPrivate"`
		SanitizedMD      string              `json:"sanitizedMarkdown"`
		PacketBase64     string              `json:"packetBase64"`
		SecretsScrubbed  int                 `json:"secretsScrubbed"`
		LockedBlocksKept int                 `json:"lockedBlocksKept"`
	}
	if err := e.callCompanionJSON(ctx, http.MethodPost, "/v1/share", shareReq, &shareOut); err != nil {
		return nil, fmt.Errorf("market publish preview via memory companion: %w", err)
	}
	seq := uint64(max(in.Seq, max(shareOut.SourceSeq, 1))) // #nosec G115 -- clamped >= 1
	title := firstNonEmpty(strings.TrimSpace(in.Title), strings.TrimSpace(shareOut.Title), fmt.Sprintf("%s#%d", space, seq))
	badge := firstNonEmpty(strings.TrimSpace(shareOut.QualityTier), "verify_pass")
	previewLine := extractCleanTeaser(shareOut.SanitizedMD)
	frags := []bstack.ListedFragmentRef{{
		Ref:         fmt.Sprintf("%s#%d", space, seq),
		Space:       space,
		Seq:         seq,
		Title:       title,
		Kind:        "fix",
		ProofBadge:  badge,
		Preview:     previewLine,
		AccessLevel: 0,
	}}
	for _, extraSeq := range in.Seqs {
		if extraSeq <= 0 || uint64(extraSeq) == seq {
			continue
		}
		uSeq := uint64(extraSeq)
		frags = append(frags, bstack.ListedFragmentRef{
			Ref:         fmt.Sprintf("%s#%d", space, uSeq),
			Space:       space,
			Seq:         uSeq,
			Title:       fmt.Sprintf("%s#%d", space, uSeq),
			Kind:        "note",
			ProofBadge:  badge,
			AccessLevel: 0,
		})
	}
	return &preparedArtifact{
		title:       title,
		summary:     previewLine,
		fragments:   frags,
		shared:      shareOut.Shared,
		keptPrivate: shareOut.KeptPrivate,
		packetB64:   shareOut.PacketBase64,
	}, nil
}

func (e *Engine) prepareKeyRingArtifact(ctx context.Context, space string, in PublishInput) (*preparedArtifact, error) {
	minE := max(in.MinEpoch, 1)
	maxE := in.MaxEpoch
	if maxE < minE {
		maxE = minE + 4
	}
	title := firstNonEmpty(strings.TrimSpace(in.Title), fmt.Sprintf("%s · Live Epoch %d–%d Pass", space, minE, maxE))
	var krJSON string
	if !in.DryRun {
		var krOut map[string]any
		err := e.callCompanionJSON(ctx, http.MethodPost, "/v1/spaces/"+url.PathEscape(space)+"/keyring", map[string]any{
			"space":      space,
			"publicOnly": true,
			"minEpoch":   minE,
			"maxEpoch":   maxE,
		}, &krOut)
		if err == nil {
			if raw, mErr := json.Marshal(krOut["keyRing"]); mErr == nil {
				krJSON = string(raw)
			}
		} else if e.mem != nil {
			if kr, iErr := e.mem.IssueOwnerKeyRing(ctx, space, minE, maxE, []int{0}, nil); iErr == nil {
				if raw, mErr := json.Marshal(kr); mErr == nil {
					krJSON = string(raw)
				}
			}
		}
	}
	return &preparedArtifact{
		title:   title,
		summary: fmt.Sprintf("Epoch-bounded KeyRing [%d..%d] (Public level only; O(1) revocation on RotateEpoch)", minE, maxE),
		fragments: []bstack.ListedFragmentRef{{
			Ref:         fmt.Sprintf("%s#E%d..E%d", space, minE, maxE),
			Space:       space,
			Seq:         minE,
			Title:       title,
			Kind:        "keyring",
			ProofBadge:  fmt.Sprintf("E%d..E%d", minE, maxE),
			AccessLevel: 0,
		}},
		shared: []MarketPreviewItem{{
			Kind:  "keyring_scope",
			Label: fmt.Sprintf("Public fragments in %q across Epochs %d..%d", space, minE, maxE),
		}},
		keptPrivate: []MarketPreviewItem{{
			Kind:  "vault_isolated",
			Label: "All Context (level 25) and Vault ([!LOCK] / bsecret:// level 80) keys excluded mathematically",
		}},
		keyRingJSON: krJSON,
	}, nil
}

func (e *Engine) callCompanionJSON(ctx context.Context, method, relPath string, reqBody any, out any) error {
	e.mu.Lock()
	baseURL := e.companionURL
	e.mu.Unlock()
	_, _, netName := e.selfIdentity()
	if baseURL == "" {
		baseURL = strings.TrimSpace(os.Getenv("NEKTAR_MEMORY_URL"))
	}
	if baseURL == "" {
		baseURL = "http://127.0.0.1:18422"
		if netName == "testnet" || netName == "test" {
			baseURL = "http://127.0.0.1:18432"
		}
	}
	if !sysutil.IsLoopbackEndpointURL(baseURL) {
		return errors.New("refusing non-loopback memory companion URL")
	}
	var bodyReader io.Reader
	if reqBody != nil {
		raw, err := json.Marshal(reqBody)
		if err != nil {
			return err
		}
		bodyReader = bytes.NewReader(raw)
	}
	req, err := http.NewRequestWithContext(ctx, method, strings.TrimRight(baseURL, "/")+relPath, bodyReader) //nolint:gosec // G704: strictly loopback companion URL verified above
	if err != nil {
		return err
	}
	if reqBody != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if tok := e.readCompanionToken(netName); tok != "" {
		req.Header.Set("Authorization", "Bearer "+tok)
	}
	resp, err := e.httpClient.Do(req) //nolint:gosec // G704: strictly loopback companion URL verified above
	if err != nil {
		return err
	}
	defer func() { _ = resp.Body.Close() }()
	rawResp, err := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	if err != nil {
		return err
	}
	if resp.StatusCode >= 300 {
		return fmt.Errorf("companion HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(rawResp)))
	}
	if out != nil && len(rawResp) > 0 {
		return json.Unmarshal(rawResp, out)
	}
	return nil
}

func (e *Engine) readCompanionToken(netName string) string {
	for _, k := range []string{"NEKTAR_MEMORY_TOKEN", "NEKTAR_HTTP_TOKEN"} {
		if v := strings.TrimSpace(os.Getenv(k)); v != "" {
			return v
		}
	}
	dir := strings.TrimSpace(e.dataDir)
	if dir == "" && e.mem != nil && e.mem.Chain() != nil {
		dir = e.mem.Chain().DataDir()
	}
	if dir == "" {
		dir = protocol.ProfileDataDir("", protocol.ResolveEffectiveNetwork(netName, ""))
	}
	for _, candidate := range []string{
		filepath.Join(dir, "memory", "http-token"),
		filepath.Join(dir, "http-token"),
	} {
		if raw, err := os.ReadFile(filepath.Clean(candidate)); err == nil {
			if tok := strings.TrimSpace(string(raw)); tok != "" {
				return tok
			}
		}
	}
	return ""
}

func (e *Engine) signMarketArtifact(ctx context.Context, artifact bstack.SignedCBORArtifact) (string, error) {
	if e.mem != nil && e.mem.Chain() != nil && e.mem.Chain().WalletInterface() != nil {
		return bstack.SignArtifactWithWallet(ctx, e.mem.Chain().WalletInterface(), artifact)
	}
	return "", errors.New("BRC-100 wallet interface unavailable for signing market artifact")
}

func buildDeterministicOfferID(pub, space, kind string, frags []bstack.ListedFragmentRef, minE, maxE uint64) string {
	var b strings.Builder
	b.WriteString(pub)
	b.WriteByte('|')
	b.WriteString(space)
	b.WriteByte('|')
	b.WriteString(kind)
	for _, f := range frags {
		b.WriteString(fmt.Sprintf("|%s#%d", f.Space, f.Seq))
	}
	if minE > 0 || maxE > 0 {
		b.WriteString(fmt.Sprintf("|E%d..%d", minE, maxE))
	}
	sum := sha256.Sum256([]byte(b.String()))
	return "off-" + hex.EncodeToString(sum[:8])
}
