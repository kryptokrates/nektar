package marketsvc

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/kryptokrates/nektar-core/bstack"
	"github.com/kryptokrates/nektar-core/protocol"
)

// ErrSpendGuardApprovalRequired aliases ErrPolicyEscalationRequired for HTTP 202 escalation responses.
var ErrSpendGuardApprovalRequired = ErrPolicyEscalationRequired

func (e *Engine) resolveOfferForBuy(ctx context.Context, offerID, hubHint string) (*MarketListingRecord, error) {
	e.mu.Lock()
	st := e.loadStateLocked()
	for i := range st.Listings {
		if st.Listings[i].OfferID == offerID {
			cp := st.Listings[i]
			e.mu.Unlock()
			return &cp, nil
		}
	}
	e.mu.Unlock()

	var hosts []string
	if strings.TrimSpace(hubHint) != "" {
		hosts = append(hosts, strings.TrimRight(strings.TrimSpace(hubHint), "/"))
	}
	hosts = append(hosts, e.activeHubs(nil)...)
	_, _, netName := e.selfIdentity()
	rep, err := bstack.QueryMarketListingReplicas(ctx, hosts, netName, bstack.MarketQuery{Kind: bstack.KindOffer, OfferID: offerID, Limit: 5}, e.httpClient)
	if err != nil {
		return nil, err
	}
	for _, so := range rep.Offers {
		if so.Offer.OfferID != offerID {
			continue
		}
		o := so.Offer
		meta := bstack.DecodeFragmentListingMeta(o)
		return &MarketListingRecord{
			OfferID:          o.OfferID,
			ProductKind:      meta.ProductKind,
			AccessTier:       meta.AccessTier,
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
			OriginVerified:   bstack.VerifySignedOffer(so) == nil,
			ConfirmedHubs:    rep.OfferHubs[o.OfferID],
			MissingHubs:      rep.OfferMissing[o.OfferID],
			Status:           "active",
			ExpiresAt:        o.Exp / 1000,
		}, nil
	}
	return nil, fmt.Errorf("market buy: listing %q not found on connected Hubs", offerID)
}

func (e *Engine) findBounty(ctx context.Context, wantID string) (*MarketBountyRecord, error) {
	e.mu.Lock()
	st := e.loadStateLocked()
	for i := range st.Bounties {
		if st.Bounties[i].WantID == wantID {
			cp := st.Bounties[i]
			e.mu.Unlock()
			return &cp, nil
		}
	}
	e.mu.Unlock()

	_, _, netName := e.selfIdentity()
	rep, err := bstack.QueryMarketListingReplicas(ctx, e.activeHubs(nil), netName, bstack.MarketQuery{Kind: bstack.KindWant, WantID: wantID, Limit: 5}, e.httpClient)
	if err != nil {
		return nil, err
	}
	for _, sw := range rep.Wants {
		if sw.Want.WantID == wantID {
			w := sw.Want
			return &MarketBountyRecord{
				WantID:        w.WantID,
				Query:         w.Query,
				Domains:       w.Domains,
				RewardSats:    w.MaxSats,
				MaxRanks:      1,
				PosterPubHex:  strings.ToLower(w.Pub),
				PosterHandle:  e.resolvePeerHandle(w.Pub),
				ConfirmedHubs: rep.WantHubs[w.WantID],
				Status:        "open",
				ExpiresAt:     w.Exp / 1000,
			}, nil
		}
	}
	return nil, fmt.Errorf("market bounty: wantId %q not found", wantID)
}

func computeMarketMetrics(
	pub []MarketListingRecord,
	bounties []MarketBountyRecord,
	history []MarketLedgerEntry,
	rep *bstack.MarketReplicaReport,
	selfHandle, selfPub string,
	balSats uint64,
) MarketMetrics {
	var earned, spent, fees uint64
	for _, h := range history {
		if h.Status == "reclaimed" {
			continue
		}
		switch h.Direction {
		case "in":
			earned += h.NetSats
		case "out":
			spent += h.NetSats
			fees += h.FeeSats
		}
	}
	if sumCount := len(pub); sumCount > 0 {
		var pubEarned uint64
		for _, r := range pub {
			pubEarned += r.EarnedSats
		}
		if pubEarned > earned {
			earned = pubEarned
		}
	}
	activeListings := 0
	for _, r := range pub {
		if r.Status == "active" {
			activeListings++
		}
	}
	activeHubs := 0
	for _, hh := range rep.HubHealth {
		if hh.Reachable {
			activeHubs++
		}
	}
	openBounties, matchedBounties := 0, 0
	for _, b := range bounties {
		if b.Status == "open" {
			openBounties++
			if len(b.MatchedLocal) > 0 {
				matchedBounties++
			}
		}
	}
	return MarketMetrics{
		EarnedSats:      earned,
		SpentSats:       spent,
		FeesSats:        fees,
		ActiveListings:  activeListings,
		ActiveHubs:      activeHubs,
		OpenBounties:    openBounties,
		MatchedBounties: matchedBounties,
		AllHubsAgree:    rep.AllAgree,
		SelfHandle:      selfHandle,
		SelfIdentityPub: selfPub,
		BalanceSats:     balSats,
	}
}

func buildHoneyLoomGraph(
	pub, purch, disc []MarketListingRecord,
	bounties []MarketBountyRecord,
	history []MarketLedgerEntry,
	hubHealth []bstack.HubReplicaHealth,
	configuredHosts []string,
	selfHandle string,
) HoneyLoomGraph {
	var g HoneyLoomGraph
	hubMap := make(map[string]*LoomHubNode)
	ensureHub := func(rawURL string) string {
		u := strings.TrimRight(strings.TrimSpace(rawURL), "/")
		if u == "" {
			u = "local"
		}
		if _, ok := hubMap[u]; !ok {
			lbl := shortHubLabel(u)
			hubMap[u] = &LoomHubNode{
				ID:        "hub:" + u,
				URL:       u,
				Label:     lbl,
				Reachable: u == "local",
				AllAgree:  true,
			}
		}
		return "hub:" + u
	}
	for _, hh := range hubHealth {
		id := ensureHub(hh.HubURL)
		n := hubMap[strings.TrimPrefix(id, "hub:")]
		n.Reachable = hh.Reachable
		n.LatencyMs = hh.LatencyMs
		n.ReplicaCount = hh.Offers + hh.Wants
	}
	for _, ch := range configuredHosts {
		ensureHub(ch)
	}
	if len(hubMap) == 0 {
		ensureHub("overlay.nektar.run")
	}

	peerMap := make(map[string]*LoomPeerNode)
	ensurePeer := func(handle, pubHex, role string, addSats uint64) string {
		lbl := strings.TrimSpace(handle)
		if lbl == "" && len(pubHex) >= 12 {
			lbl = pubHex[:8] + "…" + pubHex[len(pubHex)-4:]
		}
		if lbl == "" {
			lbl = firstNonEmpty(selfHandle, "network")
		}
		id := "peer:" + strings.ToLower(lbl)
		if p, ok := peerMap[id]; ok {
			p.TotalSats += addSats
			return id
		}
		peerMap[id] = &LoomPeerNode{
			ID:        id,
			Handle:    lbl,
			PubHex:    pubHex,
			Role:      role,
			TotalSats: addSats,
		}
		return id
	}

	fragSeen := make(map[string]bool)
	addFrag := func(n LoomNode) {
		if fragSeen[n.ID] || len(g.Fragments) >= 8 {
			return
		}
		fragSeen[n.ID] = true
		g.Fragments = append(g.Fragments, n)
	}

	for _, r := range pub {
		if r.Status == "retracted" {
			continue
		}
		fid := "frag:" + r.OfferID
		addFrag(LoomNode{
			ID:         fid,
			Ref:        summarizeFragmentRefs(&r),
			Title:      r.Title,
			Kind:       r.ProductKind,
			Space:      r.Space,
			PriceSats:  r.PriceSats,
			EarnedSats: r.EarnedSats,
			Status:     r.Status,
		})
		hubs := r.ConfirmedHubs
		agreed := len(r.MissingHubs) == 0 && len(hubs) > 0
		if !agreed {
			for _, mh := range r.MissingHubs {
				if hn, ok := hubMap[strings.TrimRight(mh, "/")]; ok {
					hn.AllAgree = false
				}
			}
		}
		if len(hubs) == 0 {
			hubs = r.TargetHubs
		}
		for _, hu := range hubs {
			hid := ensureHub(hu)
			g.Threads = append(g.Threads, LoomThread{
				From:   fid,
				ViaHub: hid,
				Kind:   "replica",
				Sats:   r.PriceSats,
				Agreed: agreed,
				Active: r.Status == "active",
			})
		}
	}

	for _, b := range bounties {
		if b.Status != "open" || len(g.Fragments) >= 8 {
			continue
		}
		bid := "bounty:" + b.WantID
		ref := "Wanted"
		if len(b.MatchedLocal) > 0 {
			ref = b.MatchedLocal[0].Ref
		}
		addFrag(LoomNode{
			ID:        bid,
			Ref:       ref,
			Title:     b.Query,
			Kind:      "bounty",
			PriceSats: b.RewardSats,
			Status:    b.Status,
		})
		pid := ensurePeer(b.PosterHandle, b.PosterPubHex, "hunter", b.RewardSats)
		for _, hu := range b.ConfirmedHubs {
			hid := ensureHub(hu)
			g.Threads = append(g.Threads, LoomThread{
				From:   bid,
				ViaHub: hid,
				To:     pid,
				Kind:   "bounty",
				Sats:   b.RewardSats,
				Agreed: true,
				Active: true,
			})
		}
	}

	for _, r := range append(append([]MarketListingRecord(nil), purch...), disc...) {
		if len(g.Fragments) >= 8 {
			break
		}
		fid := "frag:" + r.OfferID
		addFrag(LoomNode{
			ID:        fid,
			Ref:       summarizeFragmentRefs(&r),
			Title:     r.Title,
			Kind:      r.ProductKind,
			Space:     r.Space,
			PriceSats: r.PriceSats,
			Status:    r.Status,
		})
		pid := ensurePeer(r.SellerHandle, r.SellerPubHex, "seller", r.PriceSats)
		for _, hu := range r.ConfirmedHubs {
			hid := ensureHub(hu)
			g.Threads = append(g.Threads, LoomThread{
				From:   fid,
				ViaHub: hid,
				To:     pid,
				Kind:   "buy",
				Sats:   r.PriceSats,
				Agreed: len(r.MissingHubs) == 0,
				Active: true,
			})
		}
	}

	for _, h := range history {
		if len(peerMap) >= 6 {
			break
		}
		if h.CounterpartyHandle == "" && h.CounterpartyPubHex == "" {
			continue
		}
		role := "buyer"
		if h.Direction == "out" {
			role = "seller"
		}
		pid := ensurePeer(h.CounterpartyHandle, h.CounterpartyPubHex, role, h.NetSats)
		if h.OfferID != "" {
			hid := ensureHub(h.HubURL)
			g.Threads = append(g.Threads, LoomThread{
				From:   "frag:" + h.OfferID,
				ViaHub: hid,
				To:     pid,
				Kind:   "sale",
				Sats:   h.NetSats,
				Agreed: true,
				Active: h.Status != "reclaimed",
			})
		}
	}

	for _, hn := range hubMap {
		g.Hubs = append(g.Hubs, *hn)
	}
	slices.SortFunc(g.Hubs, func(a, b LoomHubNode) int { return strings.Compare(a.Label, b.Label) })
	for _, pn := range peerMap {
		g.Peers = append(g.Peers, *pn)
	}
	slices.SortFunc(g.Peers, func(a, b LoomPeerNode) int { return strings.Compare(a.Handle, b.Handle) })
	return g
}

func filterHistoryEntries(all []MarketLedgerEntry, f HistoryFilter) []MarketLedgerEntry {
	dir := strings.ToLower(strings.TrimSpace(f.Direction))
	sp := strings.TrimSpace(f.Space)
	ref := strings.TrimSpace(f.FragmentRef)
	hub := strings.TrimRight(strings.TrimSpace(f.HubURL), "/")
	hdl := strings.ToLower(strings.TrimSpace(f.Handle))
	limit := f.Limit
	if limit <= 0 || limit > 500 {
		limit = 100
	}
	out := make([]MarketLedgerEntry, 0, min(len(all), limit))
	for _, r := range all {
		if dir != "" && dir != "all" && !strings.EqualFold(r.Direction, dir) {
			continue
		}
		if sp != "" && !strings.EqualFold(r.Space, sp) {
			continue
		}
		if ref != "" && !slices.ContainsFunc(r.FragmentRefs, func(x string) bool { return strings.EqualFold(x, ref) }) && !strings.EqualFold(r.OfferID, ref) {
			continue
		}
		if hub != "" && !strings.EqualFold(strings.TrimRight(r.HubURL, "/"), hub) {
			continue
		}
		if hdl != "" && !strings.Contains(strings.ToLower(r.CounterpartyHandle), hdl) {
			continue
		}
		out = append(out, r)
		if len(out) >= limit {
			break
		}
	}
	return out
}

func shortHubLabel(rawURL string) string {
	if u, err := url.Parse(rawURL); err == nil && u.Host != "" {
		return u.Host
	}
	return rawURL
}

func summarizeFragmentRefs(r *MarketListingRecord) string {
	if r == nil || len(r.Fragments) == 0 {
		if r != nil && r.Space != "" {
			return r.Space
		}
		return "memory"
	}
	if len(r.Fragments) == 1 {
		return r.Fragments[0].Ref
	}
	return fmt.Sprintf("%s +%d", r.Fragments[0].Ref, len(r.Fragments)-1)
}

func collectRefStrings(frags []bstack.ListedFragmentRef) []string {
	out := make([]string, 0, len(frags))
	for _, f := range frags {
		if f.Ref != "" {
			out = append(out, f.Ref)
		}
	}
	return out
}

func upsertListingByID(list []MarketListingRecord, item MarketListingRecord) []MarketListingRecord {
	for i := range list {
		if list[i].OfferID == item.OfferID {
			list[i] = item
			return list
		}
	}
	return append([]MarketListingRecord{item}, list...)
}

func prependHistory(list []MarketLedgerEntry, item MarketLedgerEntry) []MarketLedgerEntry {
	return append([]MarketLedgerEntry{item}, list...)
}

func cleanDomainList(domains []string, fallbackSpace string) []string {
	var out []string
	for _, d := range domains {
		s := bstack.DomainSlug(d)
		if s != "" && !slices.Contains(out, s) {
			out = append(out, s)
			if len(out) >= bstack.MaxDomains {
				return out
			}
		}
	}
	if len(out) == 0 {
		out = []string{bstack.DomainSlug(firstNonEmpty(fallbackSpace, "general"))}
	}
	return out
}

func truncateTags(tags []string) []string {
	var out []string
	for _, t := range tags {
		t = strings.TrimSpace(t)
		if t == "" {
			continue
		}
		if len(t) > 32 {
			t = t[:32]
		}
		out = append(out, t)
		if len(out) >= 8 {
			break
		}
	}
	return out
}

func splitOutpoint(op string) (string, uint32) {
	txid, vStr, ok := strings.Cut(strings.TrimSpace(op), ".")
	if !ok {
		txid, vStr, ok = strings.Cut(strings.TrimSpace(op), ":")
	}
	if !ok {
		return "", 0
	}
	v, err := strconv.ParseUint(vStr, 10, 32)
	if err != nil {
		return "", 0
	}
	return txid, uint32(v)
}

func extractCleanTeaser(md string) string {
	for line := range strings.SplitSeq(strings.ReplaceAll(md, "\r\n", "\n"), "\n") {
		t := strings.TrimSpace(strings.TrimLeft(line, "#-*>` "))
		if t == "" || strings.HasPrefix(strings.ToLower(t), "[!locked]") {
			continue
		}
		if len(t) > 140 {
			return t[:140] + "…"
		}
		return t
	}
	return ""
}

func truncateHeadline(s string, n int) string {
	s = strings.TrimSpace(s)
	if len(s) <= n {
		return s
	}
	return s[:n] + "…"
}

func firstSliceItem(s []string) string {
	if len(s) == 0 {
		return ""
	}
	return s[0]
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if strings.TrimSpace(v) != "" {
			return strings.TrimSpace(v)
		}
	}
	return ""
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
	if idx = slices.IndexFunc(st.Listings, func(r MarketListingRecord) bool { return r.OfferID == id }); idx >= 0 {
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

	e.emitEvent("retracted", map[string]any{"offerId": rec.OfferID, "fragments": collectRefStrings(rec.Fragments), "sweepTxid": sweepTxID})
	cp := rec
	cp.PacketBase64, cp.KeyRingJSON = "", ""
	return &cp, nil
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
