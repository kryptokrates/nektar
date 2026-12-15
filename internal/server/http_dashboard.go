package server

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/kryptokrates/nektar-core/buildinfo"
	"github.com/kryptokrates/nektar-core/core"
	"github.com/kryptokrates/nektar-core/discovery"
	"github.com/kryptokrates/nektar/internal/memory"
	"github.com/kryptokrates/nektar-core/store"
)

const (
	maxDashboardSSESubscribers = 64
	dashboardStateCacheTTL     = 2 * time.Second
)

// BuildDashboardState returns the exact typed `State` JSON expected by `ui/App.svelte`.
func (a *App) BuildDashboardState(ctx context.Context, baseURL string) map[string]any {
	if baseURL == "" {
		baseURL = strings.TrimRight(a.cfg.PublicURL, "/")
	}
	if baseURL == "" {
		baseURL = "http://127.0.0.1:18420"
	}
	var busSeq int64
	if a.mem != nil && a.mem.EventBus() != nil {
		busSeq = a.mem.EventBus().Seq()
	}
	cc, hasCaller := CallerAuthFromContext(ctx)
	isOp := !hasCaller || cc.IsOperator || (a.cfg.APIToken == "" && a.cfg.OperatorToken == "")
	sKey := stateCacheKey{
		baseURL:    baseURL,
		busSeq:     busSeq,
		dashGen:    a.dashGen.Load(),
		isOperator: isOp,
	}
	if cached, ok := a.stateCache.Get(sKey); ok {
		return cached
	}
	sfKey := fmt.Sprintf("%s|%d|%d|%t", sKey.baseURL, sKey.busSeq, sKey.dashGen, sKey.isOperator)
	val, _, _ := a.stateSF.Do(sfKey, func() (any, error) { //nolint:contextcheck // singleflight shares state snapshot across concurrent callers
		if cached, ok := a.stateCache.Get(sKey); ok {
			return cached, nil
		}
		sfCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 15*time.Second)
		defer cancel()
		built := a.buildDashboardStateUncached(sfCtx, baseURL, isOp)
		a.stateCache.Set(sKey, built, dashboardStateCacheTTL)
		return built, nil
	})
	if out, ok := val.(map[string]any); ok {
		return out
	}
	return a.buildDashboardStateUncached(ctx, baseURL, isOp)
}

func (a *App) buildDashboardStateUncached(ctx context.Context, baseURL string, isOp bool) map[string]any {
	cutoff24h := time.Now().Add(-24 * time.Hour).Unix()
	shards, _ := a.mem.ListUserShards()                      //nolint:contextcheck // memory.Service.ListUserShards has no context parameter
	totalRecs, anchoredRecs, _ := a.mem.DB().CountFragments() //nolint:contextcheck // store.DB has no context parameter
	draftRecs, dErr := a.mem.DB().CountUnanchoredDrafts()     //nolint:contextcheck // store.DB has no context parameter
	if dErr != nil {
		draftRecs = max(0, totalRecs-anchoredRecs)
	}
	rcps, _ := a.mem.DB().ListReceipts(50)               //nolint:contextcheck // store.DB has no context parameter
	policies, _ := a.mem.DB().ListOperatorPolicies()     //nolint:contextcheck // store.DB has no context parameter
	pendingApprs, _ := a.mem.DB().ListPendingApprovals() //nolint:contextcheck // store.DB has no context parameter

	rcpSec := a.buildDashboardReceipts(ctx, rcps, cutoff24h, anchoredRecs)
	polSec := a.buildDashboardPolicies(policies)
	netSec := a.buildDashboardNet()
	autoSec := a.buildDashboardAutomation(pendingApprs)
	treasury, bal := a.buildDashboardTreasury(ctx, rcpSec, polSec)

	repos, _ := a.mem.ListRepos(ctx)
	if repos == nil {
		repos = []memory.RepoSummary{}
	}
	coverage := 0.0
	if totalRecs > 0 {
		coverage = float64(anchoredRecs) / float64(totalRecs)
	}

	out := map[string]any{
		"network":   a.mem.Chain().Network(),
		"model":     "nektar/v" + buildinfo.CleanVersion() + "-go",
		"pub":       shortStr(a.mem.Chain().IdentityPubHex(), 20),
		"identity":  a.buildBfingerIdentityState(),
		"uptimeSec": int64(time.Since(a.startedAt).Seconds()),
		"hub":       a.buildDashboardHubState(cutoff24h), //nolint:contextcheck // hub.Store has no context parameter
		"loop": buildDashboardLoop(dashboardLoopInput{
			totalRecs:       totalRecs,
			anchoredRecs:    anchoredRecs,
			rcpCount:        len(rcps),
			bal:             bal,
			hasActivePolicy: polSec.hasActivePolicy,
			activeHostCount: len(netSec.activeHostURLs),
		}),
		"treasury": treasury,
		"receipts": map[string]any{
			"count":     len(rcps),
			"earned":    rcpSec.earned,
			"earned24h": rcpSec.earned24h,
			"amounts":   rcpSec.amounts,
			"list":      rcpSec.list,
		},
		"memory": map[string]any{
			"shards":   len(shards),
			"repos":    len(repos),
			"records":  totalRecs,
			"anchored": anchoredRecs,
			"unproven": draftRecs,
			"coverage": coverage,
			"prover":   "SPV + Rúnar + Mangle",
		},
		"repos":    repos,
		"feed":     a.buildDashboardFeedForCaller(ctx, isOp, repos),
		"autonomy": a.buildDashboardAutonomy(),
		"net": map[string]any{
			"hosts": netSec.hostRows, "seeds": discovery.DefaultSeedHosts(a.mem.Chain().Network()),
			"slots": map[string]int{"peers": len(netSec.peers)},
			"boot":  "lightbsv-v1", "peers": netSec.peers,
			"withholdings": netSec.withholdings,
		},
		"automation": map[string]any{
			"pending": autoSec.pendingRows,
		},
		"share":         map[string]any{"enabled": true, "url": baseURL + "/card"},
		"keyLifecycle":  a.buildKeyLifecycleState(),
		"accessAudit":   a.listAccessAudit(60),
		"governance":    a.buildGovernanceConfig(),
		"decisionChain": a.listDecisionChain(40),
		"settings": map[string]any{
			"policies": polSec.policyRows,
			"hosts":    map[string]any{"env": netSec.envHosts, "added": netSec.addedHosts, "blocked": netSec.blockedHosts},
		},
		"anchorPolicy":           a.getAnchorPolicy(),
		"hubs":                   a.buildDashboardHubSnapshot(netSec),
		"spendSafety":            a.buildDashboardSpendSafety(ctx),
		"pendingWalletApprovals": a.mem.Chain().PendingWalletApprovals(),
	}
	return out
}

func (a *App) buildDashboardSpendSafety(ctx context.Context) map[string]any {
	vaults, _ := a.mem.ListSpendVaults("")
	frozenCount := 0
	for _, v := range vaults {
		if v.SpendPolicyEnvelope != nil {
			if snap, err := a.mem.GetVaultSpendPolicyStatus(ctx, v.ID, 5*time.Minute); err == nil && snap != nil && snap.Frozen {
				frozenCount++
			}
		}
	}
	capProfile, capFP, capTotal, capEnabled := a.capabilitySummaryStats()
	return map[string]any{
		"vaultCount":            len(vaults),
		"frozenCount":           frozenCount,
		"uncertainCount":        a.mem.UncertainBRC181ReservationCount(),
		"pendingEscalations":    a.mem.PendingBRC181EscalationCount(),
		"capabilityProfile":     capProfile,
		"capabilityFingerprint": capFP,
		"capabilityCount":       capTotal,
		"enabledCount":          capEnabled,
	}
}

func (a *App) capabilitySummaryStats() (profile, fp string, total, enabled int) {
	profile = "judge"
	if a.toolbox == nil {
		return profile, "", 0, 0
	}
	if p := strings.TrimSpace(a.toolbox.Profile()); p != "" {
		profile = p
	}
	enf := a.toolbox.CapabilityEnforcer()
	if enf == nil {
		return profile, "", 0, 0
	}
	fp = enf.Fingerprint()
	m := enf.Manifest()
	if m == nil {
		return profile, fp, 0, 0
	}
	total = len(m.Capabilities)
	for _, c := range m.Capabilities {
		if c.EffectiveEnabled() {
			enabled++
		}
	}
	return profile, fp, total, enabled
}

func (a *App) buildDashboardTreasury(ctx context.Context, rcpSec dashboardReceiptsSection, polSec dashboardPoliciesSection) (map[string]any, uint64) {
	addr, _ := a.mem.Chain().FundAddress()
	balBreakdown, _ := a.mem.Chain().Balance(ctx)
	bal := balBreakdown.SpendableSats
	feeRate := a.mem.Chain().FeeRateSatPerKB(ctx)
	var spent uint64
	if sg := a.mem.Chain().SpendGuard(); sg != nil {
		spent, _, _, _ = sg.Stats()
	}
	spent = max(rcpSec.spent, spent)
	dailySpent := spent

	custody := "embedded"
	if a.mem.Chain().WalletMode() == "client" {
		custody = "bsv-desktop"
	}
	assetBaskets := a.mem.Chain().ListAssetBaskets(ctx)
	var basketLockedSats uint64
	var basketItems int
	for _, b := range assetBaskets {
		basketLockedSats += b.TotalSats
		basketItems += b.Count
	}
	var spendGuard map[string]any
	if sg := a.mem.Chain().SpendGuard(); sg != nil {
		spentToday, maxDay, maxFee, txCount := sg.Stats()
		spendGuard = map[string]any{
			"spentToday": spentToday,
			"maxPerDay":  maxDay,
			"maxFee":     maxFee,
			"txCount":    txCount,
		}
	}
	a.refreshDesktopBrc100Session(ctx, false)
	brc100State := a.buildBrc100WalletState(bal, balBreakdown.ConfirmedSats)
	return map[string]any{
		"address":          addr,
		"identityPub":      a.mem.Chain().IdentityPubHex(),
		"sats":             bal,
		"confirmedSats":    balBreakdown.ConfirmedSats,
		"unprovenSats":     balBreakdown.UnprovenSats,
		"reservedSats":     balBreakdown.ReservedSats,
		"spent":            spent,
		"spent24h":         rcpSec.spent24h,
		"dailySpent":       dailySpent,
		"dailyCapSats":     polSec.dailyCapSats,
		"perDealCapSats":   polSec.perDealCapSats,
		"limits": map[string]any{
			"maxPerDay":  polSec.dailyCapSats,
			"maxPerDeal": polSec.perDealCapSats,
		},
		"spendGuard":       spendGuard,
		"utxos":            balBreakdown.SpendableCount,
		"fuelUtxos":        balBreakdown.FuelCount,
		"reserveUtxos":     balBreakdown.ReserveCount,
		"defaultUtxos":     balBreakdown.DefaultCount,
		"walletMode":       a.mem.Chain().WalletMode(),
		"custody":          custody,
		"brc100":           brc100State,
		"baskets":          assetBaskets,
		"basketItems":      basketItems,
		"basketLockedSats": basketLockedSats,
		"feeRateSatPerKB":  feeRate,
		"funded":           bal > 0 || custody == "bsv-desktop",
		"payments":         "BRC-100 + BRC-29 + AtomicBEEF",
	}, bal
}

type dashboardLoopInput struct {
	totalRecs       int
	anchoredRecs    int
	rcpCount        int
	bal             uint64
	hasActivePolicy bool
	activeHostCount int
}

func buildDashboardLoop(in dashboardLoopInput) map[string]any {
	nextStep := "verify"
	steps := []map[string]any{
		{"name": "remember", "done": in.totalRecs > 0},
		{"name": "anchor", "done": in.anchoredRecs > 0},
		{"name": "prove", "done": in.rcpCount > 0},
		{"name": "verify", "done": in.rcpCount > 0 && in.anchoredRecs > 0},
	}
	doneCount := 0
	for _, st := range steps {
		if st["done"].(bool) {
			doneCount++
		} else if nextStep == "verify" {
			nextStep = st["name"].(string)
		}
	}
	return map[string]any{
		"steps":    steps,
		"done":     doneCount,
		"frontier": fmt.Sprintf("%d/%d", doneCount, len(steps)),
		"next":     nextStep,
	}
}

func (a *App) buildDashboardHubState(_ int64) map[string]any {
	if a.cfg.Hub == nil {
		return nil
	}
	return map[string]any{
		"ready":               a.cfg.Hub.Ready(),
		"overlayOrigin":       a.resolvedOverlayOrigin(""),
		"topics":              len(a.cfg.Hub.Topics()),
		"lookups":             len(a.cfg.Hub.Lookups()),
		"defaultBboxOffice":   a.cfg.Hub.DefaultBboxOffice(),
		"defaultBstoreBucket": a.cfg.Hub.DefaultBstoreBucket(),
	}
}

// buildDashboardAutonomy exposes live Watchdog (consensus BSV PoW MTP clock-skew + circuit breaker),
// operator kill switch (SpendGuard + KV), and BRC-42 encrypted backups status.
func (a *App) buildDashboardAutonomy() map[string]any {
	out := map[string]any{
		"killSwitch": killSwitchActive(a.mem),
	}
	if a.watchdog != nil {
		out["watchdog"] = a.watchdog.Status()
	}
	if a.backupMgr != nil {
		out["backup"] = a.backupMgr.Status()
	}
	return out
}

// buildDashboardFeedForCaller builds the recent memory audit trail with automatic SPV settlement state,
// opening local CLKA previews for the authenticated local operator while failing closed for non-operator callers.
func (a *App) buildDashboardFeedForCaller(ctx context.Context, isOperator bool, repos []memory.RepoSummary) []map[string]any {
	recentFrags, _ := a.mem.DB().ListRecentFragments(60)
	return a.formatDashboardFeedRows(ctx, isOperator, recentFrags, repos)
}

func (a *App) formatDashboardFeedRows(ctx context.Context, isOperator bool, frags []store.FragmentRecord, repos []memory.RepoSummary) []map[string]any {
	unsettledList, uErr := a.mem.DB().ListUnsettledAnchors()
	unsettledKeys := make(map[string]bool, len(unsettledList))
	for _, ua := range unsettledList {
		unsettledKeys[fmt.Sprintf("%s#%d", ua.Shard, ua.N)] = true
	}
	anchorHeight := make(map[string]int64, len(repos)*2)
	repoBranches := make(map[string][]string, len(repos))
	for _, r := range repos {
		if len(r.Branches) > 0 {
			repoBranches[r.Repo] = append([]string(nil), r.Branches...)
		}
		for _, anc := range r.Anchors {
			if anc.BlockHeight > 0 {
				anchorHeight[fmt.Sprintf("%s#%d", r.Repo, anc.N)] = anc.BlockHeight
			}
		}
	}
	feedRows := make([]map[string]any, 0, len(frags))
	for _, f := range frags {
		if f.RecordClass == core.RecordClassTrace {
			continue
		}
		var prov core.Provenance
		if len(f.Provenance) > 0 {
			_ = json.Unmarshal(f.Provenance, &prov)
		}
		encrypted := f.BorgGroup != "" || f.LatticeEpoch > 0
		restricted := !isOperator && (f.Level > 0 || strings.HasPrefix(f.Shard, "repo-") || strings.HasPrefix(f.Shard, "code-"))
		rawPlain, hasPlain := a.dashboardReadablePlaintext(ctx, isOperator, restricted, f)
		aorgKind, claims, refines, projectedPlain := a.mem.InspectDashboardFragmentClaims(f, rawPlain)
		txt := a.dashboardFeedText(ctx, isOperator, restricted, f)
		if hasPlain && projectedPlain != "" {
			txt = shortStr(projectedPlain, 500)
		}
		batchKey := fmt.Sprintf("%s#%d", f.Shard, f.BatchN)
		// Fail closed if unsettled anchor lookup errored or fragment has no recorded anchor txid.
		settled := uErr == nil && f.BatchN >= 0 && f.AnchorTxID != "" && !unsettledKeys[batchKey]
		activeBranch := "main"
		branches := repoBranches[f.Shard]
		if len(branches) == 0 {
			branches = []string{"main"}
		}
		revs := []any{}
		keyEpoch := f.LatticeEpoch
		if keyEpoch == 0 {
			keyEpoch = 1
		}
		envelopeScheme := "plaintext-spv"
		if encrypted {
			envelopeScheme = "clka-v3-ecdh"
		}
		row := map[string]any{
			"shard":          f.Shard,
			"seq":            f.Seq,
			"hdp":            f.HDP,
			"text":           txt,
			"encrypted":      encrypted,
			"borgGroup":      f.BorgGroup,
			"level":          f.Level,
			"class":          f.Class,
			"batchN":         f.BatchN,
			"anchorTxid":     f.AnchorTxID,
			"blockHeight":    anchorHeight[batchKey],
			"settled":        settled,
			"tainted":        f.Tainted,
			"createdAt":      f.CreatedAt,
			"path":           f.Path,
			"mediaType":      f.MediaType,
			"chirpUrl":       f.ChirpURL,
			"mpeRoot":        f.MPERoot,
			"commitHash":     f.CommitHash,
			"activeBranch":   activeBranch,
			"branches":       branches,
			"origin":         "mine",
			"source":         prov.Source,
			"sessionId":      f.SessionID,
			"derivedFromIds": f.DerivedFromIDs,
			"revisions":      revs,
			"aorgKind":       aorgKind,
			"keyEpoch":       keyEpoch,
			"envelopeScheme": envelopeScheme,
		}
		if len(claims) > 0 {
			row["claims"] = claims
		}
		if len(refines) > 0 {
			row["refines"] = refines
		}
		feedRows = append(feedRows, row)
	}
	return feedRows
}

func (a *App) dashboardReadablePlaintext(ctx context.Context, isOperator, restricted bool, f store.FragmentRecord) (string, bool) {
	if restricted || f.BorgGroup != "" {
		return "", false
	}
	if f.LatticeEpoch > 0 {
		if !isOperator {
			return "", false
		}
		plain, ok := a.mem.OpenLocalFragmentPreview(ctx, f)
		return plain, ok && strings.TrimSpace(plain) != ""
	}
	return string(f.Data), len(f.Data) > 0
}

func (a *App) dashboardFeedText(ctx context.Context, isOperator, restricted bool, f store.FragmentRecord) string {
	switch {
	case f.BorgGroup != "":
		return fmt.Sprintf("[encrypted · borg:%s · epoch %d]", f.BorgGroup, f.BorgEpoch)
	case f.LatticeEpoch > 0:
		if isOperator {
			if plain, ok := a.mem.OpenLocalFragmentPreview(ctx, f); ok && strings.TrimSpace(plain) != "" {
				return shortStr(plain, 500)
			}
		}
		return fmt.Sprintf("[encrypted · clka · L%d · epoch %d]", f.Level, f.LatticeEpoch)
	case restricted:
		return fmt.Sprintf("[redacted · operator clearance required · L%d]", f.Level)
	default:
		return shortStr(string(f.Data), 500)
	}
}

func (a *App) handleDashboardSSE(w http.ResponseWriter, r *http.Request) {
	flusher, ok := w.(http.Flusher)
	if !ok {
		http.Error(w, "streaming unsupported", http.StatusInternalServerError)
		return
	}
	ch := make(chan []byte, 32)
	a.evMu.Lock()
	if len(a.evSubs) >= maxDashboardSSESubscribers {
		a.evMu.Unlock()
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "dashboard SSE subscriber limit reached"})
		return
	}
	a.evSubs[ch] = struct{}{}
	a.evMu.Unlock()
	defer func() {
		a.evMu.Lock()
		delete(a.evSubs, ch)
		close(ch)
		a.evMu.Unlock()
	}()

	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")
	w.WriteHeader(http.StatusOK)
	_, _ = fmt.Fprint(w, "data: {\"event\":\"connected\"}\n\n")
	flusher.Flush()

	keepalive := time.NewTicker(15 * time.Second)
	defer keepalive.Stop()
	for {
		select {
		case <-r.Context().Done():
			return
		case <-a.stopCh:
			return
		case frame, ok := <-ch:
			if !ok {
				return
			}
			_, _ = fmt.Fprintf(w, "data: %s\n\n", frame)
			flusher.Flush()
		case <-keepalive.C:
			_, _ = fmt.Fprint(w, ": ping\n\n")
			flusher.Flush()
		}
	}
}
