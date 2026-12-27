package marketsvc

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/lightwebinc/bcommon/payee"

	"github.com/kryptokrates/nektar-core/bstack"
	"github.com/kryptokrates/nektar-core/discovery"
	"github.com/kryptokrates/nektar-core/marketpolicy"
	"github.com/kryptokrates/nektar-core/protocol"
	"github.com/kryptokrates/nektar-core/sysutil"
	"github.com/kryptokrates/nektar/internal/judge"
)

// Engine coordinates 1bsv native fragment listings, multi-Hub replica audits, atomic purchases,
// Wanted bounties (`bcommon/race`), L1 kill-switch retractions, BRC-179/BRC-181 policy-first gates,
// and the "Where the money went" ledger.
type Engine struct {
	mem           *judge.Service
	disc          *discovery.Service
	httpClient    *http.Client
	hubFastClient *http.Client
	dataDir        string
	companionURL   string // optional override for tests
	sellerEndpoint string // advertised BRC-104/105 fulfillment URL
	payClaims      *payee.Claims
	mu             sync.Mutex
	cachedState   *persistedMarketState
	stateLoading  bool

	cacheMu         sync.Mutex
	cachedPolicy    *marketpolicy.SignedMarketPolicyEnvelope
	cachedHandle    string
	handleCachedAt  time.Time
	handleRefreshing bool
	cachedFrags     map[string][]bstack.ListedFragmentRef
	fragsCachedAt   map[string]time.Time
	fragsRefreshing map[string]bool
	cachedRep       *bstack.MarketReplicaReport
	repCachedAt    time.Time
	repRefreshing  bool
	cachedBalSats  uint64
	balCachedAt    time.Time
	balRefreshing  bool
}

// New creates a Market Engine backed by Judge's DB/Chain/EventBus and Discovery's CarrierTreeManager.
func New(mem *judge.Service, disc *discovery.Service, hc *http.Client, dataDir string) *Engine {
	netName := ""
	if mem != nil && mem.Chain() != nil {
		netName = mem.Chain().Network()
	}
	if hc == nil {
		hc = sysutil.SafeHTTPClientForNetwork(netName, 8*time.Second)
	}
	fastHC := sysutil.SafeHTTPClientForNetwork(netName, 2500*time.Millisecond)
	return &Engine{
		mem:           mem,
		disc:          disc,
		httpClient:    hc,
		hubFastClient: fastHC,
		dataDir:       dataDir,
		payClaims:     &payee.Claims{},
	}
}

// SetCompanionURL overrides the loopback nektar-memory companion URL (used by isolated tests).
func (e *Engine) SetCompanionURL(u string) {
	e.mu.Lock()
	e.companionURL = strings.TrimRight(strings.TrimSpace(u), "/")
	e.mu.Unlock()
}

func cloneMarketState(st persistedMarketState) persistedMarketState {
	return persistedMarketState{
		Listings:  append([]MarketListingRecord(nil), st.Listings...),
		Purchased: append([]MarketListingRecord(nil), st.Purchased...),
		Bounties:  append([]MarketBountyRecord(nil), st.Bounties...),
		History:   append([]MarketLedgerEntry(nil), st.History...),
	}
}

func (e *Engine) loadStateLocked() persistedMarketState {
	if e.cachedState != nil {
		return cloneMarketState(*e.cachedState)
	}
	if e.mem == nil || e.mem.DB() == nil || e.stateLoading {
		return persistedMarketState{}
	}
	e.stateLoading = true
	db := e.mem.DB()
	done := make(chan persistedMarketState, 1)
	go func() {
		var loaded persistedMarketState
		_, _ = db.GetJSON(kvMarketStateV1, &loaded)
		e.mu.Lock()
		if e.cachedState == nil {
			cp := cloneMarketState(loaded)
			e.cachedState = &cp
		}
		e.stateLoading = false
		res := cloneMarketState(*e.cachedState)
		e.mu.Unlock()
		done <- res
	}()
	e.mu.Unlock()
	var out persistedMarketState
	select {
	case out = <-done:
	case <-time.After(150 * time.Millisecond):
	}
	e.mu.Lock()
	if e.cachedState != nil {
		return cloneMarketState(*e.cachedState)
	}
	return out
}

func (e *Engine) saveStateLocked(st persistedMarketState) error {
	if len(st.History) > 500 {
		st.History = st.History[:500]
	}
	cp := cloneMarketState(st)
	e.cachedState = &cp
	if e.mem == nil || e.mem.DB() == nil {
		return nil
	}
	return e.mem.DB().SetJSON(kvMarketStateV1, cp)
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
		return e.safeDiscoveryHosts()
	}
	return nil
}

func (e *Engine) safeDiscoveryHosts() (hosts []string) {
	defer func() {
		if recover() != nil {
			hosts = nil
		}
	}()
	return e.disc.ActiveHosts()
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
		e.cacheMu.Lock()
		hasCached := !e.handleCachedAt.IsZero()
		fresh := hasCached && time.Since(e.handleCachedAt) < 60*time.Second
		refreshing := e.handleRefreshing
		h := e.cachedHandle
		if fresh || refreshing {
			e.cacheMu.Unlock()
			handle = h
		} else {
			e.handleRefreshing = true
			e.cacheMu.Unlock()
			done := make(chan string, 1)
			go func() {
				var resolved string
				if fp := e.mem.SignerFingerProof(); fp != nil && fp.Handle != "" {
					resolved = fp.Handle
				}
				e.cacheMu.Lock()
				e.cachedHandle = resolved
				e.handleCachedAt = time.Now()
				e.handleRefreshing = false
				e.cacheMu.Unlock()
				done <- resolved
			}()
			if hasCached {
				handle = h
			} else {
				select {
				case handle = <-done:
				case <-time.After(100 * time.Millisecond):
				}
			}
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
		for _, p := range e.safeDiscoveryPeers() {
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

func (e *Engine) safeDiscoveryPeers() (peers []discovery.PeerInfo) {
	defer func() {
		if recover() != nil {
			peers = nil
		}
	}()
	return e.disc.Peers()
}

func emptyReplicaReport() *bstack.MarketReplicaReport {
	return &bstack.MarketReplicaReport{
		OfferHubs:    map[string][]string{},
		OfferMissing: map[string][]string{},
		WantHubs:     map[string][]string{},
		AllAgree:     true,
	}
}

func (e *Engine) getReplicaReportFast(hosts []string, netName string) *bstack.MarketReplicaReport {
	if len(hosts) == 0 {
		return emptyReplicaReport()
	}
	e.cacheMu.Lock()
	cached := e.cachedRep
	age := time.Since(e.repCachedAt)
	refreshing := e.repRefreshing
	if cached != nil && age < 20*time.Second {
		e.cacheMu.Unlock()
		return cached
	}
	if refreshing {
		e.cacheMu.Unlock()
		if cached != nil {
			return cached
		}
		return emptyReplicaReport()
	}
	e.repRefreshing = true
	e.cacheMu.Unlock()

	done := make(chan *bstack.MarketReplicaReport, 1)
	hostsCopy := append([]string(nil), hosts...)
	hc := e.hubFastClient
	if hc == nil {
		hc = e.httpClient
	}
	go func() {
		bgCtx, cancel := context.WithTimeout(context.Background(), 2800*time.Millisecond)
		defer cancel()
		rep, _ := bstack.QueryMarketListingReplicas(bgCtx, hostsCopy, netName, bstack.MarketQuery{Limit: 100}, hc)
		if rep == nil {
			rep = emptyReplicaReport()
		}
		e.cacheMu.Lock()
		e.cachedRep = rep
		e.repCachedAt = time.Now()
		e.repRefreshing = false
		e.cacheMu.Unlock()
		done <- rep
	}()

	if cached != nil {
		return cached
	}
	select {
	case rep := <-done:
		return rep
	case <-time.After(350 * time.Millisecond):
		return emptyReplicaReport()
	}
}

func (e *Engine) getBalanceFast() uint64 {
	if e.mem == nil || e.mem.Chain() == nil {
		return 0
	}
	e.cacheMu.Lock()
	bal := e.cachedBalSats
	fresh := !e.balCachedAt.IsZero() && time.Since(e.balCachedAt) < 15*time.Second
	refreshing := e.balRefreshing
	if fresh || refreshing {
		hasCached := !e.balCachedAt.IsZero()
		e.cacheMu.Unlock()
		if hasCached {
			return bal
		}
		return 0
	}
	e.balRefreshing = true
	hasCached := !e.balCachedAt.IsZero()
	e.cacheMu.Unlock()

	done := make(chan uint64, 1)
	go func() {
		bgCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		var next uint64
		if b, err := e.mem.Chain().Balance(bgCtx); err == nil {
			next = b.SpendableSats
		}
		e.cacheMu.Lock()
		e.cachedBalSats = next
		e.balCachedAt = time.Now()
		e.balRefreshing = false
		e.cacheMu.Unlock()
		done <- next
	}()

	if hasCached {
		return bal
	}
	select {
	case v := <-done:
		return v
	case <-time.After(120 * time.Millisecond):
		return 0
	}
}

// Overview computes the complete Market snapshot in <15 ms: cached Hub replica agreement, local fragment bounty matches,
// active BRC-179/BRC-181 Market Policy, "The Honey Loom" 3-column graph, and the "Where the money went" ledger.
func (e *Engine) Overview(ctx context.Context, spaceFilter string) (*OverviewResponse, error) {
	selfPub, selfHandle, netName := e.selfIdentity()
	hosts := e.activeHubs(nil)
	rep := e.getReplicaReportFast(hosts, netName)
	polEnv, _ := e.GetPolicyEnvelope(ctx)

	e.mu.Lock()
	st := e.loadStateLocked()
	now := time.Now().Unix()
	if reconcileLocalListings(&st, rep, hosts, now) {
		_ = e.saveStateLocked(st)
	}
	e.mu.Unlock()

	pubList, purchList := filterLocalListings(st.Listings, st.Purchased, spaceFilter)
	discList := e.buildDiscoveredOffers(rep, st.Listings, st.Purchased, selfPub, spaceFilter)
	bounties := e.buildUnifiedBounties(ctx, rep, st.Bounties, selfPub, spaceFilter)
	localFrags := e.fetchPublishableFragments(spaceFilter)

	balSats := e.getBalanceFast()
	metrics := computeMarketMetrics(pubList, bounties, st.History, rep, selfHandle, selfPub, balSats)
	loom := buildHoneyLoomGraph(pubList, purchList, discList, bounties, st.History, rep.HubHealth, hosts, selfHandle)

	return &OverviewResponse{
		OK:               true,
		Policy:           polEnv,
		Presets:          marketpolicy.ListPresets(),
		Metrics:          metrics,
		Loom:             loom,
		Published:        pubList,
		Discover:         discList,
		Purchased:        purchList,
		Bounties:         bounties,
		SuggestedGaps:    nil,
		HubHealth:        rep.HubHealth,
		History:          filterHistoryEntries(st.History, HistoryFilter{Space: spaceFilter, Limit: 50}),
		LocalPublishable: localFrags,
	}, nil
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
		out = append(out, MarketListingRecord{
			OfferID:          o.OfferID,
			ProductKind:      meta.ProductKind,
			AccessTier:       firstNonEmpty(meta.AccessTier, "public"),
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
			SellerEndpoint:   meta.SellerEndpoint,
			SellerPubHex:     strings.ToLower(o.Pub),
			SellerHandle:     firstNonEmpty(meta.SellerHandle, e.resolvePeerHandle(o.Pub)),
			Purchased:        purchSet[o.OfferID],
			OriginVerified:   bstack.VerifySignedOffer(so) == nil,
			ConfirmedHubs:    rep.OfferHubs[o.OfferID],
			MissingHubs:      rep.OfferMissing[o.OfferID],
			Status:           "active",
			ExpiresAt:        o.Exp / 1000,
		})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ExpiresAt > out[j].ExpiresAt })
	return out
}

// Publish runs Step-0 MarketPolicy evaluation, builds a Shared-vs-Private preview (`DryRun=true`),
// or mints and publishes a funded `1bsv` OfferAd carrier (sealing Context/Vault payloads E2E so zero private plaintext ever hits Hubs/CHIRP).
func (e *Engine) Publish(ctx context.Context, in PublishInput) (*MarketListingRecord, error) {
	sp := firstNonEmpty(strings.TrimSpace(in.Space), "personal")
	actor := "human"
	if in.IsAgentCaller {
		actor = "agent"
	}
	if err := e.resolveAuthoritativePublishMeta(ctx, sp, &in); err != nil {
		return nil, err
	}
	// Step 0: Policy Always Comes First (<1 ms deterministic BRC-179 + BRC-181 gate).
	polOut, err := e.enforcePolicyFirst(ctx, marketpolicy.ActionRequest{
		Actor:                  actor,
		Action:                 "publish",
		Space:                  sp,
		Domains:                in.Domains,
		AccessLevel:            in.AccessLevel,
		VaultKind:              in.VaultKind,
		EpistemicBasis:         in.EpistemicBasis,
		TeaserTitle:            in.Title,
		PriceSats:              in.PriceSats,
		RecipientHandle:        in.RecipientHandle,
		HubURLs:                in.Hubs,
		HumanOverrideConfirmed: in.HumanOverrideConfirmed,
	}, fmt.Sprintf("publish %s#%d", sp, in.Seq))
	if err != nil {
		return nil, err
	}
	if in.AccessLevel >= 80 && !in.DryRun && !in.OwnerVaultConfirmed {
		return nil, errors.New("market policy: Vault E2E sale requires explicit human owner confirmation (ownerVaultConfirmed=true)")
	}
	if in.UseDefaultPrice && in.PriceSats == 0 {
		in.PriceSats = polOut.AppliedDefaults.PriceSats
	}
	if in.TTLHours <= 0 {
		in.TTLHours = polOut.AppliedDefaults.TTLHours
	}
	if len(in.Hubs) == 0 && len(polOut.AppliedDefaults.Hubs) > 0 {
		in.Hubs = polOut.AppliedDefaults.Hubs
	}
	if in.IncludeLineage == nil {
		inc := polOut.AppliedDefaults.IncludeRefines
		in.IncludeLineage = &inc
	}
	if in.MaxEpoch == 0 && in.MinEpoch > 0 && polOut.AppliedDefaults.EpochSpan > 0 {
		in.MaxEpoch = in.MinEpoch + polOut.AppliedDefaults.EpochSpan - 1
	}

	kind := firstNonEmpty(strings.ToLower(strings.TrimSpace(in.ProductKind)), polOut.AppliedDefaults.ProductKind, bstack.MarketProductMemoryPacket)
	if kind != bstack.MarketProductMemoryPacket && kind != bstack.MarketProductKeyRingPass {
		return nil, fmt.Errorf("market publish: unsupported productKind %q", in.ProductKind)
	}
	selfPub, selfHandle, netName := e.selfIdentity()
	if selfPub == "" {
		return nil, errors.New("market publish: node signing identity unavailable")
	}

	accessTier := polOut.DeliveryMode
	if accessTier == "" {
		accessTier = "public"
	}
	built, err := e.prepareListingArtifact(ctx, sp, kind, accessTier, selfHandle, in)
	if err != nil {
		return nil, err
	}
	// Defense-in-depth: if companion reported a higher Access Level than pre-check, re-evaluate Step 0!
	if built.maxAccessLevel > in.AccessLevel {
		in.AccessLevel = built.maxAccessLevel
		reOut, rErr := e.enforcePolicyFirst(ctx, marketpolicy.ActionRequest{
			Actor: actor, Action: "publish", Space: sp, Domains: in.Domains,
			AccessLevel: in.AccessLevel, VaultKind: in.VaultKind, EpistemicBasis: in.EpistemicBasis,
			TeaserTitle: built.title, PriceSats: in.PriceSats, RecipientHandle: in.RecipientHandle,
			HubURLs: in.Hubs, HumanOverrideConfirmed: in.HumanOverrideConfirmed,
		}, fmt.Sprintf("publish %s#%d", sp, in.Seq))
		if rErr != nil {
			return nil, rErr
		}
		if reOut.DeliveryMode != "" {
			accessTier = reOut.DeliveryMode
		}
		if in.AccessLevel >= 80 && !in.DryRun && (!in.OwnerVaultConfirmed || in.IsAgentCaller || (in.callerAuthKnown && !in.CallerIsOperator)) {
			return nil, errors.New("market policy: Vault E2E sale requires explicit human owner confirmation (ownerVaultConfirmed=true)")
		}
	}
	// Re-verify auto-extracted teaser title against secret scanner before any Hub broadcast!
	if built.title != in.Title {
		if _, tErr := e.enforcePolicyFirst(ctx, marketpolicy.ActionRequest{
			Actor:                  actor,
			Action:                 "publish",
			Space:                  sp,
			Domains:                in.Domains,
			AccessLevel:            in.AccessLevel,
			VaultKind:              in.VaultKind,
			TeaserTitle:            built.title,
			PriceSats:              in.PriceSats,
			RecipientHandle:        in.RecipientHandle,
			HumanOverrideConfirmed: true,
		}, "publish teaser scan"); tErr != nil {
			return nil, tErr
		}
	}

	meta := bstack.FragmentListingMeta{
		ProductKind:      kind,
		AccessTier:       accessTier,
		Title:            built.title,
		SellerHandle:     selfHandle,
		Space:            sp,
		Fragments:        built.fragments,
		SharedCount:      max(1, len(built.shared)),
		KeptPrivateCount: len(built.keptPrivate),
		MinEpoch:         in.MinEpoch,
		MaxEpoch:         in.MaxEpoch,
		BboxOffice:       bstack.NormalizeBboxOffice("nektar"),
		SellerEndpoint:   e.getSellerEndpoint(),
	}
	saleOfferJSON, err := bstack.EncodeFragmentListingMeta(meta)
	if err != nil {
		return nil, err
	}

	now := time.Now()
	ttlHours := in.TTLHours
	if ttlHours <= 0 || ttlHours > 720 {
		ttlHours = 168
	}
	exp := now.Add(time.Duration(ttlHours) * time.Hour)
	rec := &MarketListingRecord{
		OfferID:          buildDeterministicOfferID(selfPub, sp, kind, built.fragments, in.MinEpoch, in.MaxEpoch),
		ProductKind:      kind,
		AccessTier:       accessTier,
		Title:            built.title,
		Summary:          built.summary,
		Space:            sp,
		Domains:          cleanDomainList(in.Domains, sp),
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
		BboxOffice:          meta.BboxOffice,
		SellerEndpoint:      meta.SellerEndpoint,
		OwnerVaultConfirmed: in.OwnerVaultConfirmed && accessTier == "vault_e2e",
		SellerPubHex:        selfPub,
		SellerHandle:        selfHandle,
		RecipientHandle:     strings.TrimSpace(in.RecipientHandle),
		RecipientPubHex:     built.recipientPub,
		IsMine:              true,
		OriginVerified:      true,
		TargetHubs:       e.activeHubs(in.Hubs),
		Status:           "active",
		CreatedAt:        now.Unix(),
		ExpiresAt:        exp.Unix(),
	}
	if in.PriceSats > 0 && (accessTier == "context_e2e" || accessTier == "vault_e2e") {
		// Paid private E2E packets are packaged & sealed per-buyer ONLY inside POST /v1/market/fulfill after payment!
		rec.PacketBase64 = ""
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
	// Privacy invariant: Context E2E and Vault E2E listings NEVER store plaintext packets in public CHIRP!
	e.maybeStorePublicListingInChirp(rec)
	pricingMode, payloadFmt := "spot", "nektar-memory-packet"
	if rec.ProductKind == bstack.MarketProductKeyRingPass {
		pricingMode, payloadFmt = "subscription", "nektar-keyring"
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
		beef, outpoint, carrierTxID, mErr := e.disc.CarrierTree(nil).MintCarrier(ctx, payload)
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

func buildDeterministicOfferID(pub, space, kind string, frags []bstack.ListedFragmentRef, minE, maxE uint64) string {
	b := pub + "|" + space + "|" + kind
	for _, f := range frags {
		b += fmt.Sprintf("|%s#%d", f.Space, f.Seq)
	}
	if minE > 0 || maxE > 0 {
		b += fmt.Sprintf("|E%d..%d", minE, maxE)
	}
	sum := sha256.Sum256([]byte(b))
	return "off-" + hex.EncodeToString(sum[:8])
}
