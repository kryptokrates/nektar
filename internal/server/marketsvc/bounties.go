package marketsvc

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/csv"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/lightwebinc/bcommon/boxrec"

	"github.com/kryptokrates/nektar-core/bstack"
	"github.com/kryptokrates/nektar-core/marketpolicy"
	"github.com/kryptokrates/nektar-core/protocol"
)

// Bounty posts a new demand-side Wanted Memory Bounty (`WantAd` + `bcommon/race` rank split)
// or fulfills an existing Wanted Bounty using a local verified non-Vault fragment (`space#seq`).
func (e *Engine) Bounty(ctx context.Context, in BountyInput) (*MarketBountyRecord, error) {
	op := strings.ToLower(strings.TrimSpace(in.Op))
	if op == "" {
		op = "post"
	}
	switch op {
	case "post":
		return e.postBounty(ctx, in)
	case "fulfill":
		return e.fulfillBounty(ctx, in)
	default:
		return nil, fmt.Errorf("market bounty: unknown op %q (expected post or fulfill)", in.Op)
	}
}

func (e *Engine) postBounty(ctx context.Context, in BountyInput) (*MarketBountyRecord, error) {
	q := strings.TrimSpace(in.Query)
	if q == "" {
		return nil, errors.New("market bounty: query description is required")
	}
	actor := "human"
	if in.IsAgentCaller {
		actor = "agent"
	}
	if _, err := e.enforcePolicyFirst(ctx, marketpolicy.ActionRequest{
		Actor:                  actor,
		Action:                 "bounty_post",
		Space:                  in.Space,
		Domains:                in.Domains,
		PriceSats:              in.Sats,
		HubURLs:                e.activeHubs(nil),
		HumanOverrideConfirmed: in.HumanOverrideConfirmed,
	}, "bounty "+q); err != nil {
		return nil, err
	}
	selfPub, selfHandle, netName := e.selfIdentity()
	if selfPub == "" {
		return nil, errors.New("market bounty: signing identity unavailable")
	}
	now := time.Now()
	ttlHours := in.TTLHours
	if ttlHours <= 0 || ttlHours > 168 {
		ttlHours = 72
	}
	exp := now.Add(time.Duration(ttlHours) * time.Hour)
	doms := cleanDomainList(in.Domains, in.Space)
	commit := sha256.Sum256(fmt.Appendf(nil, "%s|%s|%d", selfPub, q, now.UnixNano()))
	wantID := "want-" + hex.EncodeToString(commit[:8])
	maxRanks := max(1, min(in.MaxRanks, 5))
	payouts, prefix, _ := bstack.BountyRankPayouts(commit, in.Sats, maxRanks)

	rec := &MarketBountyRecord{
		WantID:           wantID,
		Query:            q,
		Domains:          doms,
		RewardSats:       in.Sats,
		MaxRanks:         maxRanks,
		RankPayouts:      payouts,
		DerivationPrefix: prefix,
		PosterPubHex:     selfPub,
		PosterHandle:     selfHandle,
		IsMine:           true,
		CommitmentHex:    hex.EncodeToString(commit[:]),
		Status:           "open",
		CreatedAt:        now.Unix(),
		ExpiresAt:        exp.Unix(),
	}

	wantAd := bstack.WantAd{
		WantID:   wantID,
		Pub:      selfPub,
		Net:      protocol.NormalizeNetworkDefault(netName),
		Domains:  doms,
		Query:    q,
		MaxSats:  in.Sats,
		Revision: 1,
		Exp:      exp.UnixMilli(),
	}
	if sig, sErr := e.signMarketArtifact(ctx, wantAd); sErr == nil && e.disc != nil {
		if payload, pErr := bstack.NewWantPayload(bstack.SignedWant{Want: wantAd, Sig: sig}); pErr == nil {
			hosts := e.activeHubs(nil)
			tree := e.disc.CarrierTree(nil)
			if beef, outpoint, _, mErr := tree.MintCarrier(ctx, payload); mErr == nil {
				rec.FundingTreeTxID, rec.FundingVout = splitOutpoint(outpoint)
				topics := bstack.TopicsForMarketAd(wantAd.Net, wantAd.Domains, "")
				if taken, subErr := e.disc.SubmitTopicBEEF(ctx, "submit:want", hosts, beef, topics); subErr == nil && taken > 0 {
					rec.ConfirmedHubs = hosts
				}
			}
		}
	}

	e.mu.Lock()
	st := e.loadStateLocked()
	st.Bounties = append([]MarketBountyRecord{*rec}, st.Bounties...)
	st.History = prependHistory(st.History, MarketLedgerEntry{
		ID:        fmt.Sprintf("led-bounty-%s", wantID),
		AtUnix:    now.Unix(),
		Direction: "out",
		EventKind: "bounty_post",
		Headline:  fmt.Sprintf("Posted Wanted bounty: %s", truncateHeadline(q, 56)),
		Space:     in.Space,
		WantID:    wantID,
		HubURL:    firstSliceItem(rec.ConfirmedHubs),
		GrossSats: in.Sats,
		NetSats:   in.Sats,
		Status:    "held",
		ExpiresAt: exp.Unix(),
	})
	_ = e.saveStateLocked(st)
	e.mu.Unlock()

	e.emitEvent("bounty_posted", map[string]any{
		"wantId":     rec.WantID,
		"query":      rec.Query,
		"rewardSats": rec.RewardSats,
		"hubs":       rec.ConfirmedHubs,
	})
	return rec, nil
}

func (e *Engine) fulfillBounty(ctx context.Context, in BountyInput) (*MarketBountyRecord, error) {
	wantID := strings.TrimSpace(in.WantID)
	if wantID == "" || in.Seq <= 0 {
		return nil, errors.New("market bounty fulfill: wantId and fragment seq > 0 are required")
	}
	sp := firstNonEmpty(strings.TrimSpace(in.Space), "personal")
	actor := "human"
	if in.IsAgentCaller {
		actor = "agent"
	}
	if _, err := e.enforcePolicyFirst(ctx, marketpolicy.ActionRequest{
		Actor:                  actor,
		Action:                 "bounty_fulfill",
		Space:                  sp,
		Domains:                in.Domains,
		HumanOverrideConfirmed: in.HumanOverrideConfirmed,
	}, "fulfill "+wantID); err != nil {
		return nil, err
	}

	bounty, err := e.findBounty(ctx, wantID)
	if err != nil {
		return nil, err
	}
	published, err := e.Publish(ctx, PublishInput{
		Space:     sp,
		Seq:       in.Seq,
		PriceSats: bounty.RewardSats,
		Domains:   bounty.Domains,
	})
	if err != nil {
		return nil, err
	}
	_, selfHandle, _ := e.selfIdentity()
	ref := fmt.Sprintf("%s#%d", sp, in.Seq)
	bounty.Status = "fulfilled"
	bounty.FulfilledByRef = ref
	bounty.FulfilledByHandle = selfHandle
	bounty.FulfilledOfferID = published.OfferID

	now := time.Now().Unix()
	e.mu.Lock()
	st := e.loadStateLocked()
	updated := false
	for i := range st.Bounties {
		if st.Bounties[i].WantID == wantID {
			st.Bounties[i] = *bounty
			updated = true
			break
		}
	}
	if !updated {
		st.Bounties = append([]MarketBountyRecord{*bounty}, st.Bounties...)
	}
	st.History = prependHistory(st.History, MarketLedgerEntry{
		ID:                 fmt.Sprintf("led-fulfill-%s-%d", wantID, now),
		AtUnix:             now,
		Direction:          "in",
		EventKind:          "bounty_won",
		Headline:           fmt.Sprintf("Fulfilled Wanted bounty with %s", ref),
		Space:              sp,
		FragmentRefs:       []string{ref},
		OfferID:            published.OfferID,
		WantID:             wantID,
		CounterpartyHandle: firstNonEmpty(bounty.PosterHandle, e.resolvePeerHandle(bounty.PosterPubHex)),
		CounterpartyPubHex: bounty.PosterPubHex,
		HubURL:             firstSliceItem(published.ConfirmedHubs),
		GrossSats:          bounty.RewardSats,
		NetSats:            bounty.RewardSats,
		Status:             "held",
	})
	_ = e.saveStateLocked(st)
	e.mu.Unlock()

	e.emitEvent("bounty_fulfilled", map[string]any{
		"wantId":     wantID,
		"offerId":    published.OfferID,
		"fragment":   ref,
		"rewardSats": bounty.RewardSats,
	})
	return bounty, nil
}

// Reclaim recovers held satoshis from an expired unfulfilled Wanted bounty or bbox order envelope
// after the `boxrec.PaymentMargin` safety window (or immediately for local unfulfilled bounties past expiry).
func (e *Engine) Reclaim(ctx context.Context, in ReclaimInput) (map[string]any, error) {
	id := strings.TrimSpace(in.ID)
	if id == "" {
		return nil, errors.New("market reclaim: id is required")
	}
	now := time.Now().Unix()
	e.mu.Lock()
	st := e.loadStateLocked()
	defer e.mu.Unlock()

	for i := range st.Bounties {
		b := &st.Bounties[i]
		if b.WantID != id {
			continue
		}
		if b.Status == "reclaimed" {
			return map[string]any{"ok": true, "wantId": id, "status": "reclaimed", "reclaimedSats": b.RewardSats}, nil
		}
		if b.Status == "fulfilled" {
			return nil, errors.New("market reclaim: bounty already fulfilled")
		}
		if b.ExpiresAt > 0 && now < b.ExpiresAt {
			return nil, fmt.Errorf("market reclaim: bounty expires in %ds", b.ExpiresAt-now)
		}
		var sweepTxID string
		if b.FundingTreeTxID != "" && e.disc != nil {
			sweepTxID, _, _ = e.disc.CarrierTree(nil).RetractCarrier(ctx, b.FundingTreeTxID, b.FundingVout)
		}
		b.Status = "reclaimed"
		for j := range st.History {
			if st.History[j].WantID == id && st.History[j].Status == "held" {
				st.History[j].Status = "reclaimed"
			}
		}
		entry := MarketLedgerEntry{
			ID:        fmt.Sprintf("led-reclaim-%s-%d", id, now),
			AtUnix:    now,
			Direction: "in",
			EventKind: "reclaimed",
			Headline:  fmt.Sprintf("Reclaimed expired bounty (%s)", truncateHeadline(b.Query, 44)),
			WantID:    id,
			GrossSats: b.RewardSats,
			NetSats:   b.RewardSats,
			Status:    "reclaimed",
			TxID:      sweepTxID,
		}
		st.History = prependHistory(st.History, entry)
		_ = e.saveStateLocked(st)
		e.emitEvent("reclaimed", map[string]any{"id": id, "sats": b.RewardSats, "txid": sweepTxID})
		return map[string]any{"ok": true, "wantId": id, "status": "reclaimed", "reclaimedSats": b.RewardSats, "ledgerEntry": entry}, nil
	}

	for i := range st.History {
		h := &st.History[i]
		if h.ID != id && h.OfferID != id {
			continue
		}
		if h.Status != "held" {
			return nil, fmt.Errorf("market reclaim: entry %q is already %s", id, h.Status)
		}
		reclaimAt := h.ExpiresAt + int64(boxrec.PaymentMargin)
		if h.ExpiresAt > 0 && now < reclaimAt {
			return nil, fmt.Errorf("market reclaim: 2-view bbox reclaim window opens in %ds", reclaimAt-now)
		}
		h.Status = "reclaimed"
		entry := MarketLedgerEntry{
			ID:           fmt.Sprintf("led-reclaim-%s-%d", id, now),
			AtUnix:       now,
			Direction:    "in",
			EventKind:    "reclaimed",
			Headline:     fmt.Sprintf("Reclaimed unfulfilled payment for %s", firstNonEmpty(strings.Join(h.FragmentRefs, ", "), h.OfferID)),
			Space:        h.Space,
			FragmentRefs: h.FragmentRefs,
			OfferID:      h.OfferID,
			GrossSats:    h.NetSats,
			NetSats:      h.NetSats,
			Status:       "reclaimed",
		}
		st.History = prependHistory(st.History, entry)
		_ = e.saveStateLocked(st)
		e.emitEvent("reclaimed", map[string]any{"id": id, "sats": entry.NetSats})
		return map[string]any{"ok": true, "id": id, "status": "reclaimed", "reclaimedSats": entry.NetSats, "ledgerEntry": entry}, nil
	}
	return nil, fmt.Errorf("market reclaim: no reclaimable bounty or held order %q", id)
}

// History returns filtered "Where the money went" commercial ledger rows.
func (e *Engine) History(f HistoryFilter) []MarketLedgerEntry {
	e.mu.Lock()
	st := e.loadStateLocked()
	e.mu.Unlock()
	return filterHistoryEntries(st.History, f)
}

// ExportHistoryCSV serializes commercial ledger entries to RFC-4180 CSV for accounting & tax export.
func ExportHistoryCSV(entries []MarketLedgerEntry) string {
	var buf bytes.Buffer
	w := csv.NewWriter(&buf)
	_ = w.Write([]string{"timestamp_unix", "direction", "event", "headline", "space", "fragments", "counterparty", "hub", "gross_sats", "fee_sats", "net_sats", "status", "txid"})
	for _, r := range entries {
		_ = w.Write([]string{
			strconv.FormatInt(r.AtUnix, 10),
			r.Direction,
			r.EventKind,
			r.Headline,
			r.Space,
			strings.Join(r.FragmentRefs, ";"),
			r.CounterpartyHandle,
			r.HubURL,
			strconv.FormatUint(r.GrossSats, 10),
			strconv.FormatUint(r.FeeSats, 10),
			strconv.FormatUint(r.NetSats, 10),
			r.Status,
			r.TxID,
		})
	}
	w.Flush()
	return buf.String()
}

func (e *Engine) buildUnifiedBounties(
	ctx context.Context,
	rep *bstack.MarketReplicaReport,
	local []MarketBountyRecord,
	selfPub, spaceFilter string,
) []MarketBountyRecord {
	seen := make(map[string]bool, len(local))
	out := make([]MarketBountyRecord, 0, len(local)+len(rep.Wants))
	for _, b := range local {
		seen[b.WantID] = true
		if hubs, ok := rep.WantHubs[b.WantID]; ok && len(hubs) > 0 {
			b.ConfirmedHubs = hubs
		}
		if b.Status == "open" && !b.IsMine {
			b.MatchedLocal = e.matchLocalFragmentsForQuery(ctx, b.Query, spaceFilter)
		}
		out = append(out, b)
	}
	for _, sw := range rep.Wants {
		w := sw.Want
		if seen[w.WantID] {
			continue
		}
		isMine := strings.EqualFold(w.Pub, selfPub)
		b := MarketBountyRecord{
			WantID:        w.WantID,
			Query:         w.Query,
			Domains:       w.Domains,
			RewardSats:    w.MaxSats,
			MaxRanks:      1,
			PosterPubHex:  strings.ToLower(w.Pub),
			PosterHandle:  e.resolvePeerHandle(w.Pub),
			IsMine:        isMine,
			ConfirmedHubs: rep.WantHubs[w.WantID],
			Status:        "open",
			ExpiresAt:     w.Exp / 1000,
		}
		if !isMine {
			b.MatchedLocal = e.matchLocalFragmentsForQuery(ctx, w.Query, spaceFilter)
		}
		out = append(out, b)
	}
	sort.Slice(out, func(i, j int) bool {
		if len(out[i].MatchedLocal) != len(out[j].MatchedLocal) {
			return len(out[i].MatchedLocal) > len(out[j].MatchedLocal)
		}
		return out[i].RewardSats > out[j].RewardSats
	})
	return out
}

func (e *Engine) matchLocalFragmentsForQuery(ctx context.Context, query, space string) []bstack.ListedFragmentRef {
	q := strings.TrimSpace(query)
	if q == "" {
		return nil
	}
	var recallOut struct {
		Results []struct {
			Space string `json:"space"`
			Seq   int64  `json:"seq"`
			Title string `json:"title"`
			Class string `json:"class"`
			Level int    `json:"level"`
			Zone  string `json:"zone"`
		} `json:"results"`
	}
	if err := e.callCompanionJSON(ctx, http.MethodPost, "/v1/recall", map[string]any{
		"query": q,
		"space": space,
		"limit": 3,
	}, &recallOut); err != nil {
		return nil
	}
	var matched []bstack.ListedFragmentRef
	for _, r := range recallOut.Results {
		if r.Seq <= 0 || r.Level >= 80 || strings.EqualFold(r.Zone, "vault") {
			continue
		}
		uSeq := uint64(r.Seq)
		matched = append(matched, bstack.ListedFragmentRef{
			Ref:         fmt.Sprintf("%s#%d", r.Space, uSeq),
			Space:       r.Space,
			Seq:         uSeq,
			Title:       firstNonEmpty(r.Title, fmt.Sprintf("%s#%d", r.Space, uSeq)),
			Kind:        r.Class,
			AccessLevel: r.Level,
		})
	}
	return matched
}

func (e *Engine) fetchPublishableFragments(spaceFilter string) []bstack.ListedFragmentRef {
	sp := firstNonEmpty(strings.TrimSpace(spaceFilter), "personal")
	e.cacheMu.Lock()
	var cached []bstack.ListedFragmentRef
	hasCached := false
	fresh := false
	if e.fragsCachedAt != nil {
		if ts, ok := e.fragsCachedAt[sp]; ok {
			hasCached = true
			fresh = time.Since(ts) < 20*time.Second
			cached = append([]bstack.ListedFragmentRef(nil), e.cachedFrags[sp]...)
		}
	}
	refreshing := e.fragsRefreshing != nil && e.fragsRefreshing[sp]
	if fresh || refreshing {
		e.cacheMu.Unlock()
		return cached
	}
	if e.fragsRefreshing == nil {
		e.fragsRefreshing = make(map[string]bool, 4)
	}
	e.fragsRefreshing[sp] = true
	e.cacheMu.Unlock()

	done := make(chan []bstack.ListedFragmentRef, 1)
	go func() {
		bgCtx, cancel := context.WithTimeout(context.Background(), 1200*time.Millisecond)
		defer cancel()
		var notesOut struct {
			Notes []struct {
				Space string `json:"space"`
				Seq   int64  `json:"seq"`
				Title string `json:"title"`
				Class string `json:"class"`
				Level int    `json:"level"`
				Zone  string `json:"zone"`
			} `json:"notes"`
		}
		var out []bstack.ListedFragmentRef
		if err := e.callCompanionJSON(bgCtx, http.MethodGet, "/v1/spaces/"+url.PathEscape(sp)+"/notes?limit=25", nil, &notesOut); err == nil {
			for _, n := range notesOut.Notes {
				if n.Seq <= 0 || n.Level >= 80 || strings.EqualFold(n.Zone, "vault") {
					continue
				}
				spName := firstNonEmpty(n.Space, sp)
				uSeq := uint64(n.Seq)
				out = append(out, bstack.ListedFragmentRef{
					Ref: fmt.Sprintf("%s#%d", spName, uSeq), Space: spName, Seq: uSeq,
					Title: firstNonEmpty(n.Title, fmt.Sprintf("%s#%d", spName, uSeq)), Kind: n.Class, AccessLevel: n.Level,
				})
			}
		}
		e.cacheMu.Lock()
		if e.cachedFrags == nil {
			e.cachedFrags = make(map[string][]bstack.ListedFragmentRef, 4)
			e.fragsCachedAt = make(map[string]time.Time, 4)
		}
		e.cachedFrags[sp] = out
		e.fragsCachedAt[sp] = time.Now()
		e.fragsRefreshing[sp] = false
		e.cacheMu.Unlock()
		done <- out
	}()

	if hasCached {
		return cached
	}
	select {
	case out := <-done:
		return out
	case <-time.After(150 * time.Millisecond):
		return nil
	}
}

func (e *Engine) deliverAndAdoptListing(ctx context.Context, target *MarketListingRecord, targetSpace string) (bool, bool) {
	pktB64 := target.PacketBase64
	if pktB64 == "" && strings.HasPrefix(target.ChirpURL, "chirp://") {
		if e.mem != nil && e.mem.Objects() != nil {
			if raw, err := bstack.ResolveChirp(e.mem.Objects(), target.ChirpURL); err == nil && len(raw) > 0 {
				pktB64 = base64.StdEncoding.EncodeToString(raw)
			}
		}
		if pktB64 == "" {
			for _, h := range target.ConfirmedHubs {
				if raw := e.fetchRemoteChirp(ctx, h, target.ChirpURL); len(raw) > 0 {
					pktB64 = base64.StdEncoding.EncodeToString(raw)
					break
				}
			}
		}
	}
	if pktB64 == "" {
		return false, len(target.Fragments) > 0
	}
	var adoptOut map[string]any
	if err := e.callCompanionJSON(ctx, http.MethodPost, "/v1/adopt", map[string]any{
		"source": "base64:" + pktB64,
		"space":  targetSpace,
	}, &adoptOut); err == nil {
		return true, true
	}
	return false, true
}

func (e *Engine) fetchRemoteChirp(ctx context.Context, hubURL, chirpURL string) []byte {
	hashHex := strings.TrimPrefix(strings.TrimSpace(chirpURL), "chirp://")
	if len(hashHex) != 64 {
		return nil
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, strings.TrimRight(hubURL, "/")+"/chirp/v1/objects/"+hashHex, nil)
	if err != nil {
		return nil
	}
	resp, err := e.httpClient.Do(req) //nolint:gosec // G704: user-configured Hub URL
	if err != nil {
		return nil
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return nil
	}
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	return raw
}
