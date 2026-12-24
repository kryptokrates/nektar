package server

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/bsv-blockchain/go-sdk/transaction/chaintracker"
	"github.com/kryptokrates/nektar-core/bstack"
	"github.com/kryptokrates/nektar-core/chain"
	"github.com/kryptokrates/nektar-core/protocol"
	"github.com/kryptokrates/nektar/internal/judge"
	"github.com/kryptokrates/nektar/internal/verifycore"
)

const (
	freshnessCacheTTL      = 5 * time.Minute
	freshnessPollInterval  = 5 * time.Minute
	freshnessWatchFragKind = "freshness-watch"
	freshnessMaxCacheItems = 1024
)

// FreshnessWatchItem represents an external or adopted fragment monitored automatically against
// independent Overlay Hubs. Persisted strictly as signed __policies__ fragments (zero JSON sidecars).
type FreshnessWatchItem struct {
	ShardTag    string                       `json:"shardTag"`
	OldLeafHex  string                       `json:"oldLeafHex"`
	OldBatchN   int64                        `json:"oldBatchN"`
	AnchorTxID  string                       `json:"anchorTxid,omitempty"`
	AnchorVout  uint32                       `json:"anchorVout,omitempty"`
	Label       string                       `json:"label,omitempty"`
	Hubs        []string                     `json:"hubs,omitempty"`
	Removed     bool                         `json:"removed,omitempty"`
	UpdatedUnix int64                        `json:"updatedUnix,omitempty"`
	LastVerdict *verifycore.FreshnessVerdict `json:"lastVerdict,omitempty"`
}

// FreshnessCheckRequest is accepted by POST /v1/freshness/check and MCP verify(action="freshness_check").
type FreshnessCheckRequest struct {
	Shard             string   `json:"shard,omitempty"` // optional local Space name; server resolves ShardTag
	ShardTag          string   `json:"shardTag,omitempty"`
	OldBatchN         int64    `json:"oldBatchN"`
	OldLeafHex        string   `json:"oldLeafHex"`
	AnchorTxID        string   `json:"anchorTxid,omitempty"`
	AnchorVout        uint32   `json:"anchorVout,omitempty"`
	IncludeLatestUTXO bool     `json:"includeLatestUtxo,omitempty"`
	Hubs              []string `json:"hubs,omitempty"`
	Offline           bool     `json:"offline,omitempty"`
	Force             bool     `json:"force,omitempty"`
}

type cachedFreshnessEntry struct {
	verdict   verifycore.FreshnessVerdict
	checkedAt time.Time
}

type freshnessManager struct {
	app           *App
	mu            sync.RWMutex
	cache         map[string]cachedFreshnessEntry
	watches       map[string]FreshnessWatchItem
	lastAlertSent map[string]string
	lastPublished map[string]int64
	replayed      bool
	nowFn         func() time.Time
}

func newFreshnessManager(app *App) *freshnessManager {
	return &freshnessManager{
		app:           app,
		cache:         make(map[string]cachedFreshnessEntry),
		watches:       make(map[string]FreshnessWatchItem),
		lastAlertSent: make(map[string]string),
		lastPublished: make(map[string]int64),
		nowFn:         time.Now,
	}
}

func (m *freshnessManager) now() time.Time {
	if m != nil && m.nowFn != nil {
		return m.nowFn()
	}
	return time.Now()
}

func isOfflineFreshnessEnv(app *App) bool {
	if strings.TrimSpace(os.Getenv("NEKTAR_OFFLINE")) == "1" {
		return true
	}
	if app != nil && app.mem != nil && app.mem.Chain() != nil {
		if strings.EqualFold(app.mem.Chain().Network(), "memory") {
			return true
		}
	}
	return false
}

func freshnessKey(shardTag, leafHex string) string {
	return strings.ToLower(strings.TrimSpace(shardTag)) + "|" + strings.ToLower(strings.TrimSpace(leafHex))
}

func (m *freshnessManager) ensureReplayed() {
	m.mu.Lock()
	if m.replayed {
		m.mu.Unlock()
		return
	}
	m.replayed = true
	m.mu.Unlock()
	if m.app == nil || m.app.mem == nil {
		return
	}
	loaded := make(map[string]FreshnessWatchItem)
	m.app.mem.ReplayStateFrags(judge.PoliciesShard, freshnessWatchFragKind, func(key string, payload json.RawMessage) {
		var item FreshnessWatchItem
		if json.Unmarshal(payload, &item) != nil {
			return
		}
		if item.Removed {
			delete(loaded, key)
			return
		}
		loaded[key] = item
	})
	m.mu.Lock()
	for k, v := range loaded {
		if _, exists := m.watches[k]; !exists {
			m.watches[k] = v
		}
	}
	m.mu.Unlock()
}

func (m *freshnessManager) resolveHubs(explicit []string) []string {
	if len(explicit) > 0 {
		return explicit
	}
	if m.app != nil && m.app.disc != nil {
		if hosts := m.app.disc.ActiveHosts(); len(hosts) > 0 {
			return hosts
		}
	}
	return DefaultFreshnessHubs()
}

func (m *freshnessManager) resolveShardTag(shard, shardTag string) string {
	st := strings.ToLower(strings.TrimSpace(shardTag))
	if len(st) == 64 {
		return st
	}
	if sp := strings.TrimSpace(shard); sp != "" && m.app != nil {
		return m.app.shardAnchorTag(sp)
	}
	return ""
}

func (m *freshnessManager) resolveAnchorOutpoint(shard string, batchN int64, explicitTxID string, explicitVout uint32) (string, uint32) {
	if txid := strings.TrimSpace(explicitTxID); len(txid) == 64 {
		return txid, explicitVout
	}
	if strings.TrimSpace(shard) == "" || m.app == nil || m.app.mem == nil || m.app.mem.DB() == nil {
		return "", 0
	}
	anchors, err := m.app.mem.DB().ListAnchors(strings.TrimSpace(shard))
	if err != nil {
		return "", 0
	}
	for _, a := range anchors {
		if a.N == batchN && len(strings.TrimSpace(a.TxID)) == 64 {
			return strings.TrimSpace(a.TxID), 0
		}
	}
	return "", 0
}

func (m *freshnessManager) spendCheckOpts() (string, chain.SpendCheckOptions) {
	netName := "main"
	if m.app != nil && m.app.mem != nil && m.app.mem.Chain() != nil && m.app.mem.Chain().Network() != "" {
		netName = m.app.mem.Chain().Network()
	}
	var urls []string
	if raw := strings.TrimSpace(os.Getenv("NEKTAR_SPEND_CHECK_URLS")); raw != "" {
		for part := range strings.SplitSeq(raw, ",") {
			if t := strings.TrimSpace(part); t != "" {
				urls = append(urls, t)
			}
		}
	}
	return netName, chain.SpendCheckOptions{BaseURLs: urls}
}

func (m *freshnessManager) check(ctx context.Context, req FreshnessCheckRequest) (verifycore.FreshnessVerdict, error) {
	leafHex := strings.ToLower(strings.TrimSpace(req.OldLeafHex))
	if len(leafHex) != 64 {
		return verifycore.FreshnessVerdict{}, errors.New("freshness: oldLeafHex must be 64-char hex")
	}
	shardTag := m.resolveShardTag(req.Shard, req.ShardTag)
	anchorTxID, anchorVout := m.resolveAnchorOutpoint(req.Shard, req.OldBatchN, req.AnchorTxID, req.AnchorVout)
	if (shardTag == "" && anchorTxID == "") || req.Offline || isOfflineFreshnessEnv(m.app) {
		return verifycore.VerifyFragmentFreshness(ctx, verifycore.FreshnessCheckInput{
			OldBatchN:  req.OldBatchN,
			OldLeafHex: leafHex,
		}), nil
	}
	ck := freshnessKey(shardTag, leafHex)
	if !req.Force && !req.IncludeLatestUTXO {
		m.mu.RLock()
		hit, ok := m.cache[ck]
		m.mu.RUnlock()
		if ok && m.now().Sub(hit.checkedAt) < freshnessCacheTTL {
			return hit.verdict, nil
		}
	}
	hubs := m.resolveHubs(req.Hubs)
	tracker := m.appTracker()
	netName, spendOpts := m.spendCheckOpts()
	v := CheckFreshnessWithUTXOBackstop(ctx, FreshnessOverlayOptions{
		HubURLs:           hubs,
		ShardTag:          shardTag,
		OldBatchN:         req.OldBatchN,
		OldLeafHex:        leafHex,
		AnchorTxID:        anchorTxID,
		AnchorVout:        anchorVout,
		Network:           netName,
		SpendOpts:         spendOpts,
		IncludeLatestUTXO: req.IncludeLatestUTXO,
		Tracker:           tracker,
		OfflineStructural: tracker == nil,
	})
	m.recordVerdict(ck, v)
	return v, nil
}

func (m *freshnessManager) appTracker() chaintracker.ChainTracker {
	if m.app == nil || m.app.mem == nil || m.app.mem.Chain() == nil {
		return nil
	}
	return m.app.mem.Chain().Tracker()
}

func (m *freshnessManager) recordVerdict(ck string, v verifycore.FreshnessVerdict) {
	m.mu.Lock()
	if len(m.cache) >= freshnessMaxCacheItems {
		clear(m.cache)
	}
	m.cache[ck] = cachedFreshnessEntry{verdict: v, checkedAt: m.now()}
	item, watched := m.watches[ck]
	if watched {
		vc := v
		item.LastVerdict = &vc
		m.watches[ck] = item
	}
	isAlert := v.Status == verifycore.FreshnessSuperseded ||
		v.Status == verifycore.FreshnessContradicted ||
		v.Status == verifycore.FreshnessForgotten ||
		v.Status == verifycore.FreshnessEquivocationDetected
	shouldPublish := watched && isAlert && m.lastAlertSent[ck] != v.Status
	if shouldPublish {
		m.lastAlertSent[ck] = v.Status
	}
	m.mu.Unlock()
	if shouldPublish && m.app != nil && m.app.mem != nil && m.app.mem.EventBus() != nil {
		m.app.mem.EventBus().Publish("freshness", "freshness_alert", map[string]any{
			"shardTag": item.ShardTag,
			"leafHex":  item.OldLeafHex,
			"label":    item.Label,
			"status":   v.Status,
			"summary":  v.Summary,
			"tipN":     v.TipBatchN,
		})
	}
}

func (m *freshnessManager) watch(ctx context.Context, item FreshnessWatchItem) (FreshnessWatchItem, error) {
	m.ensureReplayed()
	item.ShardTag = strings.ToLower(strings.TrimSpace(item.ShardTag))
	item.OldLeafHex = strings.ToLower(strings.TrimSpace(item.OldLeafHex))
	if len(item.ShardTag) != 64 || len(item.OldLeafHex) != 64 {
		return FreshnessWatchItem{}, errors.New("freshness: shardTag and oldLeafHex must be 64-char hex")
	}
	item.Removed = false
	item.UpdatedUnix = m.now().Unix()
	key := freshnessKey(item.ShardTag, item.OldLeafHex)
	if m.app != nil && m.app.mem != nil {
		if err := m.app.mem.AppendKeyedStateFrag(ctx, judge.PoliciesShard, freshnessWatchFragKind, key, item); err != nil {
			return FreshnessWatchItem{}, err
		}
	}
	m.mu.Lock()
	m.watches[key] = item
	m.mu.Unlock()
	if !isOfflineFreshnessEnv(m.app) {
		if v, err := m.check(ctx, FreshnessCheckRequest{
			ShardTag: item.ShardTag, OldBatchN: item.OldBatchN, OldLeafHex: item.OldLeafHex,
			AnchorTxID: item.AnchorTxID, AnchorVout: item.AnchorVout, Hubs: item.Hubs, Force: true,
		}); err == nil {
			item.LastVerdict = &v
		}
	}
	return item, nil
}

func (m *freshnessManager) unwatch(ctx context.Context, shardTag, leafHex string) error {
	m.ensureReplayed()
	shardTag = strings.ToLower(strings.TrimSpace(shardTag))
	leafHex = strings.ToLower(strings.TrimSpace(leafHex))
	if len(shardTag) != 64 || len(leafHex) != 64 {
		return errors.New("freshness: shardTag and oldLeafHex must be 64-char hex")
	}
	key := freshnessKey(shardTag, leafHex)
	tomb := FreshnessWatchItem{ShardTag: shardTag, OldLeafHex: leafHex, Removed: true, UpdatedUnix: m.now().Unix()}
	if m.app != nil && m.app.mem != nil {
		if err := m.app.mem.AppendKeyedStateFrag(ctx, judge.PoliciesShard, freshnessWatchFragKind, key, tomb); err != nil {
			return err
		}
	}
	m.mu.Lock()
	delete(m.watches, key)
	delete(m.lastAlertSent, key)
	m.mu.Unlock()
	return nil
}

func (m *freshnessManager) list() []FreshnessWatchItem {
	m.ensureReplayed()
	m.mu.RLock()
	out := make([]FreshnessWatchItem, 0, len(m.watches))
	for _, it := range m.watches {
		out = append(out, it)
	}
	m.mu.RUnlock()
	sort.Slice(out, func(i, j int) bool {
		if out[i].ShardTag != out[j].ShardTag {
			return out[i].ShardTag < out[j].ShardTag
		}
		return out[i].OldLeafHex < out[j].OldLeafHex
	})
	return out
}

func (m *freshnessManager) buildLocalAnchorHeadAds() []bstack.AnchorHeadAd {
	if m.app == nil || m.app.mem == nil || m.app.mem.DB() == nil {
		return nil
	}
	net := "main"
	if m.app.mem.Chain() != nil && m.app.mem.Chain().Network() != "" {
		net = m.app.mem.Chain().Network()
	}
	shards, err := m.app.mem.DB().ListShards()
	if err != nil {
		return nil
	}
	var ads []bstack.AnchorHeadAd
	for _, sh := range shards {
		tag := m.app.shardAnchorTag(sh)
		if tag == "" {
			continue
		}
		anchors, aErr := m.app.mem.DB().ListAnchors(sh)
		if aErr != nil || len(anchors) == 0 {
			continue
		}
		tip := anchors[len(anchors)-1]
		m.mu.RLock()
		prev := m.lastPublished[tag]
		m.mu.RUnlock()
		if tip.N <= prev && prev > 0 {
			continue
		}
		var meta protocol.BatchAnchorMeta
		if len(tip.BatchMetaJSON) > 0 {
			_ = json.Unmarshal(tip.BatchMetaJSON, &meta)
		}
		if meta.StateHash == "" || meta.MmrRoot == "" {
			continue
		}
		ads = append(ads, bstack.AnchorHeadAd{
			ShardTag:          tag,
			Net:               net,
			BatchN:            uint64(max(tip.N, int64(0))), //nolint:gosec // G115: non-negative anchor batch seq
			AnchorTxID:        tip.TxID,
			StateHash:         meta.StateHash,
			MmrRoot:           meta.MmrRoot,
			SupersededSMTRoot: meta.SupersededSMTRoot,
			BlockHeight:       uint64(max(tip.BlockHeight, int64(0))), //nolint:gosec // G115: non-negative block height
			WitnessURL:        strings.TrimSpace(os.Getenv("NEKTAR_PUBLIC_ORIGIN")),
		})
	}
	return ads
}

func (m *freshnessManager) runLoop(ctx context.Context) {
	if isOfflineFreshnessEnv(m.app) {
		return
	}
	m.ensureReplayed()
	ticker := time.NewTicker(freshnessPollInterval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			for _, it := range m.list() {
				if ctx.Err() != nil {
					return
				}
				_, _ = m.check(ctx, FreshnessCheckRequest{
					ShardTag: it.ShardTag, OldBatchN: it.OldBatchN, OldLeafHex: it.OldLeafHex,
					AnchorTxID: it.AnchorTxID, AnchorVout: it.AnchorVout, Hubs: it.Hubs, Force: true,
				})
			}
		}
	}
}

func (a *App) handleFreshnessCheck(w http.ResponseWriter, r *http.Request) {
	var req FreshnessCheckRequest
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16*1024)).Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	v, err := a.freshness.check(r.Context(), req)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	writeJSON(w, http.StatusOK, v)
}

func (a *App) handleFreshnessWatchList(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{"items": a.freshness.list()})
}

func (a *App) handleFreshnessWatchAdd(w http.ResponseWriter, r *http.Request) {
	var item FreshnessWatchItem
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16*1024)).Decode(&item); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	saved, err := a.freshness.watch(r.Context(), item)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	writeJSON(w, http.StatusOK, saved)
}

func (a *App) handleFreshnessWatchDel(w http.ResponseWriter, r *http.Request) {
	var req struct {
		ShardTag   string `json:"shardTag"`
		OldLeafHex string `json:"oldLeafHex"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 8*1024)).Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	if err := a.freshness.unwatch(r.Context(), req.ShardTag, req.OldLeafHex); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (a *App) handleFreshnessLocalHeads(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{"anchorHeads": a.freshness.buildLocalAnchorHeadAds()})
}
