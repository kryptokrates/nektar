package server

import (
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"strings"
	"time"

	"github.com/kryptokrates/nektar/internal/discovery"
	"github.com/kryptokrates/nektar/internal/reasoning"
	"github.com/kryptokrates/nektar/internal/store"
)

type dashboardReceiptsSection struct {
	earned    uint64
	earned24h uint64
	spent     uint64
	spent24h  uint64
	amounts   []uint64
	list      []map[string]any
}

func (a *App) buildDashboardReceipts(
	ctx context.Context,
	rcps []store.ReceiptRecord,
	cutoff24h int64,
	anchoredRecs int,
) dashboardReceiptsSection {
	sec := dashboardReceiptsSection{
		amounts: make([]uint64, 0, len(rcps)),
		list:    make([]map[string]any, 0, len(rcps)),
	}
	for idx, r := range rcps {
		sec.list = append(sec.list, a.buildDashboardReceiptRow(ctx, idx, r, cutoff24h, anchoredRecs, &sec))
	}
	return sec
}

// buildShardReceipts returns dashboard-shaped receipt rows citing the given memory shard, newest first.
func (a *App) buildShardReceipts(ctx context.Context, shard string, limit int) []map[string]any {
	rcps, err := a.mem.DB().ListReceiptsForShard(shard, limit)
	if err != nil || len(rcps) == 0 {
		return []map[string]any{}
	}
	_, anchoredRecs, _ := a.mem.DB().CountFragments() //nolint:contextcheck // store.DB.CountFragments has no context parameter
	cutoff24h := time.Now().Add(-24 * time.Hour).Unix()
	sec := dashboardReceiptsSection{
		list: make([]map[string]any, 0, len(rcps)),
	}
	for idx, r := range rcps {
		sec.list = append(sec.list, a.buildDashboardReceiptRow(ctx, idx, r, cutoff24h, anchoredRecs, &sec))
	}
	return sec.list
}

func (a *App) buildDashboardReceiptRow(
	ctx context.Context,
	idx int,
	r store.ReceiptRecord,
	cutoff24h int64,
	anchoredRecs int,
	sec *dashboardReceiptsSection,
) map[string]any {
	tok, _ := reasoning.ReceiptToken(r.ReceiptHash)
	var parsed reasoning.Receipt
	_ = json.Unmarshal(r.BodyJSON, &parsed)
	shSeen := make(map[string]bool)
	var shList []string
	for _, ref := range parsed.FragmentRefs {
		if !shSeen[ref.Shard] {
			shSeen[ref.Shard] = true
			shList = append(shList, ref.Shard)
		}
	}
	var satsVal any
	if parsed.Payment != nil && parsed.Payment.AmountSats > 0 {
		satsVal = parsed.Payment.AmountSats
		sec.earned += parsed.Payment.AmountSats
		if r.CreatedAt >= cutoff24h {
			sec.earned24h += parsed.Payment.AmountSats
		}
		sec.amounts = append(sec.amounts, parsed.Payment.AmountSats)
	}
	verdict := "amber"
	if idx < 20 && tok != "" {
		verdict = a.cachedVerifyReceiptVerdict(ctx, tok, r.AnchorTxID != "", anchoredRecs)
	}
	row := map[string]any{
		"seq":      r.ShardSeq,
		"tool":     "groundedAnswer",
		"sats":     satsVal,
		"shards":   shList,
		"at":       r.CreatedAt * 1000,
		"url":      "/v1/verify/" + tok,
		"token":    tok,
		"answer":   shortStr(parsed.Answer, 300),
		"anchored": r.AnchorTxID != "",
		"verdict":  verdict,
	}
	return row
}

func (a *App) cachedVerifyReceiptVerdict(ctx context.Context, tok string, hasAnchor bool, anchoredRecs int) string {
	cacheKey := fmt.Sprintf("%s:%t", tok, hasAnchor)
	if entry, ok := a.rcpVerdictCache.Get(cacheKey); ok && entry.anchoredRecs == anchoredRecs {
		return entry.verdict
	}
	verdict := "amber"
	if vr, vErr := a.mem.VerifyReceipt(ctx, tok); vErr == nil && vr != nil && vr.Verdict != "" {
		verdict = vr.Verdict
	}
	ttl := 5 * time.Second
	if verdict == "green" {
		ttl = 300 * time.Second
	}
	a.rcpVerdictCache.Set(cacheKey, cachedReceiptVerdict{
		verdict:      verdict,
		anchoredRecs: anchoredRecs,
	}, ttl)
	return verdict
}

type dashboardPoliciesSection struct {
	policyRows      []map[string]any
	hasActivePolicy bool
	dailyCapSats    uint64
	perDealCapSats  uint64
}

func (a *App) buildDashboardPolicies(policies []store.OperatorPolicyRecord) dashboardPoliciesSection {
	sec := dashboardPoliciesSection{
		policyRows: make([]map[string]any, 0, len(policies)),
	}
	for _, p := range policies {
		if p.Active {
			sec.hasActivePolicy = true
			if p.MaxPerDay > sec.dailyCapSats {
				sec.dailyCapSats = p.MaxPerDay
			}
			if p.MaxPerDeal > sec.perDealCapSats {
				sec.perDealCapSats = p.MaxPerDeal
			}
		}
		policyBody := map[string]any{
			"roles":   p.Roles,
			"domains": p.Domains,
			"limits": map[string]any{
				"maxPerDeal":  p.MaxPerDeal,
				"maxPerDay":   p.MaxPerDay,
				"zeroConfMax": p.ZeroConfMax,
			},
		}
		row := map[string]any{
			"policyHash": p.PolicyHash,
			"policyId":   p.PolicyID,
			"approvedAt": maxI64(0, time.Now().Unix()-p.ApprovedAt),
			"approvedBy": p.ApprovedBy,
			"active":     p.Active,
			"policy":     policyBody,
		}
		if p.RevokedAt > 0 {
			row["revokedAt"] = maxI64(0, time.Now().Unix()-p.RevokedAt)
		}
		sec.policyRows = append(sec.policyRows, row)
	}
	return sec
}

type dashboardNetSection struct {
	withholdings   []discovery.WithholdingWarning
	envHosts       []string
	addedHosts     []string
	blockedHosts   []string
	activeHostURLs []string
	hostRows       []map[string]any
	peers          []discovery.PeerInfo
}

func (a *App) buildDashboardNet() dashboardNetSection {
	withholdings := a.disc.Withholdings()
	if withholdings == nil {
		withholdings = []discovery.WithholdingWarning{}
	}

	envHosts, addedHosts, blockedHosts := a.disc.HostLists()
	if envHosts == nil {
		envHosts = []string{}
	}
	if addedHosts == nil {
		addedHosts = []string{}
	}
	if blockedHosts == nil {
		blockedHosts = []string{}
	}
	addedSet := make(map[string]bool, len(addedHosts))
	for _, u := range addedHosts {
		addedSet[u] = true
	}
	persistedHosts, _ := a.mem.DB().ListHosts()
	hostState := make(map[string]string, len(persistedHosts))
	for _, h := range persistedHosts {
		hostState[h.URL] = h.State
	}
	activeHostURLs := a.disc.ActiveHosts()
	hostRows := make([]map[string]any, 0, len(activeHostURLs))
	for _, u := range activeHostURLs {
		st := hostState[u]
		if st == "" {
			st = "up"
		}
		hostRows = append(hostRows, map[string]any{
			"url":   u,
			"state": st,
			"saved": addedSet[u],
		})
	}
	peers := a.disc.Peers()
	if peers == nil {
		peers = []discovery.PeerInfo{}
	}
	return dashboardNetSection{
		withholdings:   withholdings,
		envHosts:       envHosts,
		addedHosts:     addedHosts,
		blockedHosts:   blockedHosts,
		activeHostURLs: activeHostURLs,
		hostRows:       hostRows,
		peers:          peers,
	}
}

func hostShortName(rawURL string) string {
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err == nil && u.Host != "" {
		return u.Host
	}
	return strings.TrimPrefix(strings.TrimPrefix(strings.TrimSpace(rawURL), "https://"), "http://")
}

func (a *App) buildDashboardHubSnapshot(netSec dashboardNetSection) []discovery.HubCatalogEntry {
	out := make([]discovery.HubCatalogEntry, 0, len(netSec.hostRows))
	seen := make(map[string]bool, len(netSec.hostRows))
	for _, row := range netSec.hostRows {
		u, _ := row["url"].(string)
		if u == "" || seen[u] {
			continue
		}
		seen[u] = true
		st, _ := row["state"].(string)
		src := "seed"
		if saved, _ := row["saved"].(bool); saved {
			src = "joined"
		}
		out = append(out, discovery.HubCatalogEntry{
			URL:        u,
			Name:       hostShortName(u),
			Source:     src,
			Connected:  st != "down",
			Reachable:  st != "down",
			LatencyMs:  0,
			Network:    a.mem.Chain().Network(),
			FeePreset:  "termsroute",
			PeersCount: len(netSec.peers),
		})
	}
	return out
}

type dashboardAutomationSection struct {
	pendingRows []map[string]any
}

func (a *App) buildDashboardAutomation(pendingApprs []store.ApprovalRecord) dashboardAutomationSection {
	pendingRows := make([]map[string]any, 0, len(pendingApprs))
	for _, p := range pendingApprs {
		pendingRows = append(pendingRows, map[string]any{
			"id":           p.ID,
			"reason":       p.Reason,
			"maxExtraSats": p.MaxExtraSats,
			"operationId":  p.DealID,
			"awakeableId":  p.AwakeableID,
			"expiresAt":    time.Unix(p.ExpiresAt, 0).UTC().Format(time.RFC3339),
		})
	}
	return dashboardAutomationSection{pendingRows: pendingRows}
}
