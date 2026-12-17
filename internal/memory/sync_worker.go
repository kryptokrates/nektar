package memory

import (
	"bufio"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	authhttp "github.com/bsv-blockchain/go-sdk/auth/clients/authhttp"

	"github.com/kryptokrates/nektar-core/bstack"
	"github.com/kryptokrates/nektar-core/core"
	"github.com/kryptokrates/nektar-core/hub"
	"github.com/kryptokrates/nektar-core/memengine"
	"github.com/kryptokrates/nektar-core/p2pgasp"
)

const (
	syncGroupDBKey         = "sync:personal_group"
	syncPushDebounce       = 250 * time.Millisecond
	syncPollFallbackPeriod = 60 * time.Second
	syncMaxBackoff         = 30 * time.Second
	syncPullPageLimit      = 32
)

// SyncConflict records an offline concurrent edit conflict quarantined cleanly on a separate branch.
type SyncConflict struct {
	Shard            string `json:"shard"`
	QuarantineBranch string `json:"quarantineBranch,omitempty"`
	Reason           string `json:"reason"`
	OccurredAt       int64  `json:"occurredAt"`
}

// SyncStatus summarizes the live state of multi-device sync for CLI, Console, and Hermes `/nektar sync`.
type SyncStatus struct {
	Paired         bool                `json:"paired"`
	Running        bool                `json:"running"`
	SSEConnected   bool                `json:"sseConnected"`
	ActiveHub      string              `json:"activeHub,omitempty"`
	GroupID        string              `json:"groupId,omitempty"`
	GroupTag       string              `json:"groupTag,omitempty"`
	LocalDeviceID  string              `json:"localDeviceId,omitempty"`
	LocalLabel     string              `json:"localLabel,omitempty"`
	LocalPubHex    string              `json:"localPubHex,omitempty"`
	Epoch          uint64              `json:"epoch,omitempty"`
	Transport      string              `json:"transport,omitempty"`
	HubURLs        []string            `json:"hubUrls,omitempty"`
	Devices        []bstack.SyncDevice `json:"devices,omitempty"`
	ExcludedShards []string            `json:"excludedShards,omitempty"`
	SyncedShards   int                 `json:"syncedShards"`
	LastPushAt     int64               `json:"lastPushAt,omitempty"`
	LastPullAt     int64               `json:"lastPullAt,omitempty"`
	LastError      string              `json:"lastError,omitempty"`
	Conflicts      []SyncConflict      `json:"conflicts,omitempty"`
	HubBytesSent   uint64              `json:"hubBytesSent"`
	P2P            *p2pgasp.MeshStatus `json:"p2p,omitempty"`
}

// SyncNowResult reports one explicit push + pull catch-up cycle.
type SyncNowResult struct {
	PushedShards  int            `json:"pushedShards"`
	PulledFrames  int            `json:"pulledFrames"`
	AppliedShards []string       `json:"appliedShards,omitempty"`
	Conflicts     []SyncConflict `json:"conflicts,omitempty"`
	ActiveHub     string         `json:"activeHub,omitempty"`
}

// SyncWorker manages real-time E2E-encrypted multi-device sync over Hub scoped SSE wakeups
// and the durable 0-sat BRC-104 sync ring (with optional upgrade to funded on-chain `blogs`).
type SyncWorker struct {
	svc        *Service
	defaultHub func() []string
	onEvent    func(kind string)

	mu            sync.RWMutex
	cfg           *bstack.SyncGroupConfig
	running       bool
	sseConnected  bool
	activeHub     string
	lastPushAt    int64
	lastPullAt    int64
	lastError       string
	conflicts       []SyncConflict
	rejectedCommits map[string]string // "shard|headCommit" -> reason (prevents repeated conflict spam on permanently invalid legacy shards)
	syncingShards   map[string]int    // per-shard echo guard so importing shard X NEVER suppresses local edits to shard Y!
	syncingPolicy   atomic.Int32      // policy-only echo guard so applying policy NEVER suppresses local shard edits!
	parentCtx     context.Context
	loopCancel    context.CancelFunc
	loopWG        sync.WaitGroup
	dirtyCh       chan string
	policyDirtyCh chan struct{}
	httpClient    *http.Client
	sseClient     *http.Client
	p2pConfig     *p2pgasp.MeshConfig
	p2pMesh       *p2pgasp.Mesh
	hubBytesSent  atomic.Uint64
	chunkAsm      *bstack.SyncChunkAssembler
	pullMu        sync.Mutex
	applyMu       sync.Mutex
	persistMu     sync.Mutex
	persistLatest atomic.Pointer[[]byte]
	persistCh     chan struct{}
}

// NewSyncWorker constructs a multi-device SyncWorker attached to svc.
// defaultHubs returns fallback Hub URLs when pairing (e.g. discovery.ActiveHosts()).
func NewSyncWorker(svc *Service, defaultHubs func() []string, onEvent func(kind string)) *SyncWorker {
	netName := "main"
	if svc != nil && svc.Chain() != nil {
		netName = svc.Chain().Network()
	}
	httpCli := core.SafeHTTPClientForNetwork(netName, 20*time.Second)
	sseCli := core.SafeHTTPClientForNetwork(netName, 0)
	if tr, ok := sseCli.Transport.(*http.Transport); ok && tr != nil {
		cp := tr.Clone()
		cp.ResponseHeaderTimeout = 15 * time.Second
		sseCli = &http.Client{Transport: cp, Timeout: 0}
	}
	stagingDir := ""
	if svc != nil && svc.DB() != nil {
		if dbPath := strings.TrimSpace(svc.DB().FilePath()); dbPath != "" && dbPath != ":memory:" {
			stagingDir = filepath.Join(filepath.Dir(dbPath), "sync-staging")
		}
	}
	chunkAsm := bstack.NewSyncChunkAssembler(stagingDir)
	chunkAsm.PruneStale(24 * time.Hour)

	w := &SyncWorker{
		svc:             svc,
		defaultHub:      defaultHubs,
		onEvent:         onEvent,
		rejectedCommits: make(map[string]string),
		syncingShards:   make(map[string]int),
		dirtyCh:         make(chan string, 128),
		policyDirtyCh:   make(chan struct{}, 8),
		persistCh:       make(chan struct{}, 1),
		httpClient:      httpCli,
		sseClient:       sseCli,
		chunkAsm:        chunkAsm,
	}
	w.loadConfig()
	return w
}

func (w *SyncWorker) loadConfig() {
	if w == nil || w.svc == nil || w.svc.DB() == nil {
		return
	}
	var cfg bstack.SyncGroupConfig
	if ok, err := w.svc.DB().GetJSON(syncGroupDBKey, &cfg); err == nil && ok && cfg.GroupID != "" {
		if cfg.LastPushedCommit == nil {
			cfg.LastPushedCommit = make(map[string]string)
		}
		if cfg.LastPulledSeq == nil {
			cfg.LastPulledSeq = make(map[string]uint64)
		}
		if cfg.AppliedFrames == nil {
			cfg.AppliedFrames = make(map[string]int64)
		}
		w.mu.Lock()
		w.cfg = &cfg
		w.mu.Unlock()
	}
}

func (w *SyncWorker) snapshotConfigLocked() ([]byte, error) {
	if w.cfg == nil {
		return json.Marshal(bstack.SyncGroupConfig{})
	}
	return json.Marshal(w.cfg)
}

func (w *SyncWorker) persistConfigBytes(raw []byte) error {
	if w == nil || w.svc == nil || w.svc.DB() == nil || len(raw) == 0 {
		return nil
	}
	w.persistMu.Lock()
	defer w.persistMu.Unlock()
	return w.svc.DB().SetJSON(syncGroupDBKey, json.RawMessage(raw))
}

// queueConfigPersistLocked snapshots w.cfg in memory (~5 µs) and schedules an out-of-lock SQLite write
// so w.mu is NEVER held across a blocking SQLite transaction!
func (w *SyncWorker) queueConfigPersistLocked() {
	raw, err := w.snapshotConfigLocked()
	if err != nil {
		return
	}
	cp := raw
	w.persistLatest.Store(&cp)
	select {
	case w.persistCh <- struct{}{}:
	default:
	}
}

func (w *SyncWorker) flushQueuedPersist() {
	if p := w.persistLatest.Swap(nil); p != nil {
		_ = w.persistConfigBytes(*p)
	}
}

func (w *SyncWorker) runPersistLoop(ctx context.Context) {
	for {
		select {
		case <-ctx.Done():
			w.flushQueuedPersist()
			return
		case <-w.persistCh:
			w.flushQueuedPersist()
		}
	}
}

func (w *SyncWorker) saveConfigLocked() error {
	if w.running {
		w.queueConfigPersistLocked()
		return nil
	}
	raw, err := w.snapshotConfigLocked()
	if err != nil {
		return err
	}
	return w.persistConfigBytes(raw)
}

func (w *SyncWorker) resolveHubs(explicit []string) []string {
	var out []string
	seen := make(map[string]bool)
	add := func(list []string) {
		for _, h := range list {
			u := strings.TrimRight(strings.TrimSpace(h), "/")
			if u == "" || seen[u] {
				continue
			}
			seen[u] = true
			out = append(out, u)
		}
	}
	add(explicit)
	if len(out) == 0 && w.defaultHub != nil {
		add(w.defaultHub())
	}
	if len(out) == 0 && w.svc != nil && w.svc.Chain() != nil {
		switch core.NormalizeNetwork(w.svc.Chain().Network()) {
		case "main":
			add([]string{"https://overlay.nektar.run", "https://overlay2.nektar.run"})
		case "testnet":
			add([]string{"https://testnet.nektar.run"})
		}
	}
	return out
}

func (w *SyncWorker) defaultDeviceLabel() string {
	if hn, err := os.Hostname(); err == nil && strings.TrimSpace(hn) != "" {
		return strings.TrimSpace(hn)
	}
	return "nektar-device"
}

// Start activates background SSE listening and debounced EventBus pushing whenever a SyncGroup is paired.
func (w *SyncWorker) Start(ctx context.Context) {
	if w == nil {
		return
	}
	w.mu.Lock()
	w.parentCtx = ctx
	paired := w.cfg != nil && w.cfg.GroupID != ""
	w.mu.Unlock()
	if paired {
		w.ensureLoopsRunning()
	}
}

// Stop gracefully shuts down all sync goroutines and SSE connections.
func (w *SyncWorker) Stop() {
	if w == nil {
		return
	}
	w.mu.Lock()
	cancel := w.loopCancel
	w.loopCancel = nil
	w.running = false
	w.sseConnected = false
	w.mu.Unlock()
	if cancel != nil {
		cancel()
		w.loopWG.Wait()
	}
	w.stopP2PMesh()
}

func (w *SyncWorker) ensureLoopsRunning() {
	w.mu.Lock()
	if w.running || w.cfg == nil || w.cfg.GroupID == "" {
		w.mu.Unlock()
		return
	}
	baseCtx := w.parentCtx
	if baseCtx == nil {
		baseCtx = context.Background()
	}
	loopCtx, cancel := context.WithCancel(baseCtx)
	w.loopCancel = cancel
	w.running = true
	w.startP2PMeshLocked(loopCtx)
	w.mu.Unlock()

	w.loopWG.Go(func() { w.runPersistLoop(loopCtx) })
	w.loopWG.Go(func() { w.runEventPushLoop(loopCtx) })
	w.loopWG.Go(func() { w.runSSELoop(loopCtx) })
}

func (w *SyncWorker) restartLoops() {
	w.Stop()
	w.ensureLoopsRunning()
}

// Status returns a thread-safe snapshot of current multi-device sync health.
func (w *SyncWorker) Status() SyncStatus {
	st := SyncStatus{}
	if w == nil {
		return st
	}
	if w.svc != nil && w.svc.Chain() != nil {
		st.LocalPubHex = w.svc.Chain().IdentityPubHex()
	}
	w.mu.RLock()
	st.Running = w.running
	st.SSEConnected = w.sseConnected
	st.ActiveHub = w.activeHub
	st.LastPushAt = w.lastPushAt
	st.LastPullAt = w.lastPullAt
	st.LastError = w.lastError
	st.Conflicts = append([]SyncConflict(nil), w.conflicts...)
	st.HubBytesSent = w.hubBytesSent.Load()
	mesh := w.p2pMesh
	if w.cfg != nil && w.cfg.GroupID != "" {
		st.Paired = true
		st.GroupID = w.cfg.GroupID
		st.GroupTag = w.cfg.GroupTag
		st.LocalDeviceID = w.cfg.LocalDeviceID
		st.LocalLabel = w.cfg.LocalLabel
		st.Epoch = w.cfg.Epoch
		st.Transport = w.cfg.Transport
		st.HubURLs = append([]string(nil), w.cfg.HubURLs...)
		st.Devices = append([]bstack.SyncDevice(nil), w.cfg.Devices...)
		st.ExcludedShards = append([]string(nil), w.cfg.ExcludedShards...)
		st.SyncedShards = len(w.cfg.LastPushedCommit)
	}
	w.mu.RUnlock()
	// Call mesh.Status() strictly AFTER releasing w.mu.RUnlock() because Mesh.Status()
	// reads host.GroupConfig() (which acquires w.mu.RLock() and would deadlock under a pending writer!).
	if mesh != nil {
		ms := mesh.Status()
		st.P2P = &ms
	}
	return st
}

func (w *SyncWorker) ensureGroupForPairLocked(pubHex, label string, hubURLs []string, transport string) error {
	if w.cfg != nil && w.cfg.GroupID != "" {
		if len(hubURLs) > 0 {
			w.cfg.HubURLs = w.resolveHubs(hubURLs)
		}
		if strings.TrimSpace(transport) != "" {
			w.cfg.Transport = bstack.NormalizeSyncTransport(transport)
		}
		return nil
	}
	hubs := w.resolveHubs(hubURLs)
	normTransport := bstack.NormalizeSyncTransport(transport)
	if len(hubs) == 0 && normTransport != bstack.SyncTransportP2P {
		return errors.New("sync: no Hub URL configured (pass --hub, use --mode p2p for LAN-only, or configure discovery hosts)")
	}
	grp, err := bstack.NewPersonalSyncGroup(pubHex, label, hubs, normTransport)
	if err != nil {
		return err
	}
	w.cfg = grp
	return nil
}

// Pair initializes (or reuses) the local personal sync group, pushes existing Law Books,
// starts live SSE sync, and returns a 10-minute `nektarsync1.*` pairing token for a second laptop.
func (w *SyncWorker) Pair(ctx context.Context, label string, hubURLs []string, transport string, ttl time.Duration) (string, bstack.SyncPairingPayload, error) {
	if w == nil || w.svc == nil || w.svc.Chain() == nil {
		return "", bstack.SyncPairingPayload{}, errors.New("sync: service unavailable")
	}
	pubHex := w.svc.Chain().IdentityPubHex()
	if strings.TrimSpace(label) == "" {
		label = w.defaultDeviceLabel()
	}
	w.mu.Lock()
	if err := w.ensureGroupForPairLocked(pubHex, label, hubURLs, transport); err != nil {
		w.mu.Unlock()
		return "", bstack.SyncPairingPayload{}, err
	}
	tok, payload, err := w.cfg.EncodePairingToken(pubHex, ttl, time.Now())
	if err != nil {
		w.mu.Unlock()
		return "", bstack.SyncPairingPayload{}, err
	}
	rawCfg, err := w.snapshotConfigLocked()
	w.mu.Unlock()
	if err != nil {
		return "", bstack.SyncPairingPayload{}, err
	}
	if err := w.persistConfigBytes(rawCfg); err != nil {
		return "", bstack.SyncPairingPayload{}, err
	}

	w.ensureLoopsRunning()
	// Immediately seed all existing local Law Books onto the Hub so Laptop #2 pulls them instantly upon join!
	_, _ = w.SyncNow(ctx)
	return tok, payload, nil
}

// Join pairs this laptop to an existing personal sync group using a `nektarsync1.*` token,
// immediately pulls all synced Law Books & policies, announces this device, and starts live SSE sync.
func (w *SyncWorker) Join(ctx context.Context, token, label string) (*SyncNowResult, error) {
	if w == nil || w.svc == nil || w.svc.Chain() == nil {
		return nil, errors.New("sync: service unavailable")
	}
	payload, err := bstack.DecodePairingToken(token, time.Now())
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(label) == "" {
		label = w.defaultDeviceLabel()
	}
	pubHex := w.svc.Chain().IdentityPubHex()
	grp, err := bstack.JoinPersonalSyncGroup(payload, pubHex, label)
	if err != nil {
		return nil, err
	}
	if len(grp.HubURLs) == 0 && grp.Transport != bstack.SyncTransportP2P {
		grp.HubURLs = w.resolveHubs(nil)
	}

	w.Stop()
	w.mu.Lock()
	w.cfg = grp
	w.conflicts = nil
	clear(w.rejectedCommits)
	w.lastError = ""
	rawCfg, err := w.snapshotConfigLocked()
	w.mu.Unlock()
	if err != nil {
		return nil, err
	}
	if err := w.persistConfigBytes(rawCfg); err != nil {
		return nil, err
	}

	if grp.Transport == bstack.SyncTransportP2P {
		w.ensureLoopsRunning()
		return &SyncNowResult{}, nil
	}
	// Pull all existing Law Books from the Hub FIRST, then announce device_hello so Peer #1 adds us to its roster.
	res, syncErr := w.SyncNow(ctx)
	_ = w.pushDeviceHello(ctx)
	w.ensureLoopsRunning()
	return res, syncErr
}

// RevokeDevice removes a lost/stolen device by deviceID or pubkey prefix and rotates the group epoch key.
func (w *SyncWorker) RevokeDevice(ctx context.Context, target string) (*bstack.SyncEpochRotation, error) {
	w.mu.Lock()
	if w.cfg == nil || w.cfg.GroupID == "" {
		w.mu.Unlock()
		return nil, errors.New("sync: device is not paired")
	}
	rot, err := w.cfg.RevokeDevice(target, time.Now())
	if err != nil {
		w.mu.Unlock()
		return nil, err
	}
	rawCfg, err := w.snapshotConfigLocked()
	w.mu.Unlock()
	if err != nil {
		return nil, err
	}
	if err := w.persistConfigBytes(rawCfg); err != nil {
		return nil, err
	}
	if mesh := w.P2PMesh(); mesh != nil {
		mesh.DisconnectRevoked()
	}
	// Push fresh epoch marker; revoked device cannot decrypt epoch+1 frames.
	_ = w.pushDeviceHello(ctx)
	return rot, nil
}

// ExcludeShard opts a shard out of automatic multi-device sync.
func (w *SyncWorker) ExcludeShard(shard string) error {
	s := strings.TrimSpace(shard)
	if s == "" {
		return errors.New("sync: shard name required")
	}
	w.mu.Lock()
	if w.cfg == nil || w.cfg.GroupID == "" {
		w.mu.Unlock()
		return errors.New("sync: device is not paired")
	}
	if slices.Contains(w.cfg.ExcludedShards, s) {
		w.mu.Unlock()
		return nil
	}
	w.cfg.ExcludedShards = append(w.cfg.ExcludedShards, s)
	rawCfg, err := w.snapshotConfigLocked()
	w.mu.Unlock()
	if err != nil {
		return err
	}
	return w.persistConfigBytes(rawCfg)
}

// IncludeShard re-enables sync for a previously excluded shard.
func (w *SyncWorker) IncludeShard(shard string) error {
	s := strings.TrimSpace(shard)
	w.mu.Lock()
	if w.cfg == nil || w.cfg.GroupID == "" {
		w.mu.Unlock()
		return errors.New("sync: device is not paired")
	}
	out := w.cfg.ExcludedShards[:0]
	for _, x := range w.cfg.ExcludedShards {
		if x != s {
			out = append(out, x)
		}
	}
	w.cfg.ExcludedShards = out
	delete(w.cfg.LastPushedCommit, s)
	rawCfg, err := w.snapshotConfigLocked()
	w.mu.Unlock()
	if err != nil {
		return err
	}
	return w.persistConfigBytes(rawCfg)
}

// SetTransport switches sync transport mode ("auto" | "p2p" | "ring" | "blogs")
// without tearing down already-connected direct P2P GASP sessions.
func (w *SyncWorker) SetTransport(mode string) error {
	norm := bstack.NormalizeSyncTransport(mode)
	w.mu.Lock()
	if w.cfg == nil || w.cfg.GroupID == "" {
		w.mu.Unlock()
		return errors.New("sync: device is not paired")
	}
	w.cfg.Transport = norm
	w.queueConfigPersistLocked()
	w.mu.Unlock()
	return nil
}

// SyncNow executes an immediate bidirectional catch-up: pull missed remote frames, then push local dirty shards & policy.
func (w *SyncWorker) SyncNow(ctx context.Context) (*SyncNowResult, error) {
	w.mu.RLock()
	paired := w.cfg != nil && w.cfg.GroupID != ""
	transport := ""
	hasHubs := false
	if w.cfg != nil {
		transport = bstack.NormalizeSyncTransport(w.cfg.Transport)
		hasHubs = len(w.cfg.HubURLs) > 0
	}
	mesh := w.p2pMesh
	w.mu.RUnlock()
	if !paired {
		return nil, errors.New("sync: device is not paired (run 'nektar sync pair' or 'nektar sync join <token>')")
	}

	out := &SyncNowResult{}
	if mesh != nil {
		mesh.NotifyLocalChange(ctx)
		mesh.TriggerRendezvous()
	}
	var pullErr error
	if transport != bstack.SyncTransportP2P && hasHubs {
		pullSum, err := w.pullCatchUp(ctx)
		pullErr = err
		out.PulledFrames = pullSum.pulled
		out.AppliedShards = pullSum.appliedShards
		out.Conflicts = pullSum.conflicts
		out.ActiveHub = pullSum.activeHub
	}

	pushed, pushErr := w.pushAllDirty(ctx)
	out.PushedShards = pushed
	if out.ActiveHub == "" {
		w.mu.RLock()
		out.ActiveHub = w.activeHub
		w.mu.RUnlock()
	}
	if pullErr != nil {
		return out, pullErr
	}
	return out, pushErr
}

func resetDebounceTimer(timer **time.Timer, timerC *<-chan time.Time) {
	if *timer == nil {
		*timer = time.NewTimer(syncPushDebounce)
		*timerC = (*timer).C
		return
	}
	if !(*timer).Stop() {
		select {
		case <-(*timer).C:
		default:
		}
	}
	(*timer).Reset(syncPushDebounce)
}

func (w *SyncWorker) flushPendingPush(ctx context.Context, pendingShards map[string]struct{}, policyDirty bool) bool {
	deferred := false
	for sh := range pendingShards {
		if w.isShardSyncing(sh) {
			deferred = true
			continue
		}
		delete(pendingShards, sh)
		pushCtx, cancel := context.WithTimeout(ctx, 25*time.Second)
		if _, err := w.pushShardDelta(pushCtx, sh); err != nil {
			w.setLastError(err.Error())
		}
		cancel()
	}
	if policyDirty {
		pushCtx, cancel := context.WithTimeout(ctx, 20*time.Second)
		if err := w.pushPolicySync(pushCtx); err != nil {
			w.setLastError(err.Error())
		}
		cancel()
	}
	return deferred
}

func (w *SyncWorker) runEventPushLoop(ctx context.Context) {
	if w.svc == nil || w.svc.EventBus() == nil {
		return
	}
	sub := w.svc.EventBus().Subscribe([]string{"shard:*", "policy:*"}, 128)
	defer sub.Close()

	pendingShards := make(map[string]struct{})
	policyDirty := false
	var timer *time.Timer
	var timerC <-chan time.Time
	defer func() {
		if timer != nil {
			timer.Stop()
		}
	}()

	for {
		select {
		case <-ctx.Done():
			return
		case ev, ok := <-sub.Events():
			if !ok {
				return
			}
			if strings.HasPrefix(ev.Topic, "policy:") && ev.Kind == "policy_committed" {
				if w.syncingPolicy.Load() > 0 {
					continue
				}
				policyDirty = true
				resetDebounceTimer(&timer, &timerC)
				continue
			}
			if sh, okSh := strings.CutPrefix(ev.Topic, "shard:"); okSh && ev.Kind == "fragment_committed" && sh != "" && !memengine.IsSystemShard(sh) {
				// Never drop shard events even while an inbound sync is in flight!
				// flushPendingPush defers any currently-syncing shard, and pushShardDelta's
				// `br.HeadCommit == lastPushed` check eliminates pure echoes losslessly.
				pendingShards[sh] = struct{}{}
				resetDebounceTimer(&timer, &timerC)
			}
		case sh := <-w.dirtyCh:
			if sh != "" && !memengine.IsSystemShard(sh) {
				pendingShards[sh] = struct{}{}
				resetDebounceTimer(&timer, &timerC)
			}
		case <-w.policyDirtyCh:
			policyDirty = true
			resetDebounceTimer(&timer, &timerC)
		case <-timerC:
			timerC = nil
			timer = nil
			deferred := w.flushPendingPush(ctx, pendingShards, policyDirty)
			policyDirty = false
			if deferred {
				resetDebounceTimer(&timer, &timerC)
			}
		}
	}
}

func (w *SyncWorker) isShardSyncing(shard string) bool {
	w.mu.RLock()
	defer w.mu.RUnlock()
	return w.syncingShards[shard] > 0
}

func (w *SyncWorker) beginShardSync(shard string) func() {
	w.mu.Lock()
	w.syncingShards[shard]++
	w.mu.Unlock()
	return func() {
		w.mu.Lock()
		if w.syncingShards[shard] <= 1 {
			delete(w.syncingShards, shard)
		} else {
			w.syncingShards[shard]--
		}
		w.mu.Unlock()
	}
}

func (w *SyncWorker) runSSELoop(ctx context.Context) {
	backoff := time.Second
	hubIdx := 0

	for {
		if ctx.Err() != nil {
			return
		}
		w.mu.RLock()
		if w.cfg == nil || w.cfg.GroupID == "" || len(w.cfg.HubURLs) == 0 {
			w.mu.RUnlock()
			return
		}
		hubs := append([]string(nil), w.cfg.HubURLs...)
		groupTag := w.cfg.GroupTag
		w.mu.RUnlock()

		hubURL := hubs[hubIdx%len(hubs)]
		hubIdx++

		// Always pull catch-up before/on every SSE connect (unless strictly zero-Hub p2p mode).
		w.mu.RLock()
		isP2POnly := w.cfg != nil && bstack.NormalizeSyncTransport(w.cfg.Transport) == bstack.SyncTransportP2P
		w.mu.RUnlock()
		if !isP2POnly {
			pullCtx, pullCancel := context.WithTimeout(ctx, 25*time.Second)
			if _, pullErr := w.pullCatchUpFromHub(pullCtx, hubURL); pullErr != nil && ctx.Err() == nil && !errors.Is(pullErr, context.Canceled) {
				w.setLastError(pullErr.Error())
			}
			pullCancel()
		}

		err := w.consumeSSEHub(ctx, hubURL, groupTag)
		w.mu.Lock()
		w.sseConnected = false
		if err != nil && ctx.Err() == nil {
			w.lastError = err.Error()
		}
		w.mu.Unlock()
		if ctx.Err() != nil {
			return
		}

		select {
		case <-ctx.Done():
			return
		case <-time.After(backoff):
		}
		backoff = min(backoff*2, syncMaxBackoff)
	}
}

func (w *SyncWorker) handleSSEWakeup(ctx context.Context, hubURL, localPub, evData string) {
	var wk hub.SSEWakeupEvent
	if json.Unmarshal([]byte(evData), &wk) != nil {
		return
	}
	if wk.Writer != "" && strings.EqualFold(wk.Writer, localPub) {
		w.mu.RLock()
		hasSamePubSibling := w.hasSamePubSiblingLocked(localPub)
		w.mu.RUnlock()
		if !hasSamePubSibling {
			if wk.Seq == 0 {
				return
			}
			w.mu.Lock()
			if w.cfg != nil && wk.Seq == w.cfg.LastPulledSeq[hubURL]+1 {
				w.cfg.LastPulledSeq[hubURL] = wk.Seq
				_ = w.saveConfigLocked()
			}
			w.mu.Unlock()
			return
		}
	}
	// Instant Hub first-contact ICE signaling knock ("rdv:<writerPub>") -> punch direct QUIC!
	if strings.HasPrefix(wk.Hash, "rdv:") {
		if mesh := w.P2PMesh(); mesh != nil {
			mesh.TriggerRendezvous()
		}
		return
	}
	w.mu.RLock()
	isP2POnly := w.cfg != nil && bstack.NormalizeSyncTransport(w.cfg.Transport) == bstack.SyncTransportP2P
	w.mu.RUnlock()
	if isP2POnly {
		return
	}
	pCtx, pCancel := context.WithTimeout(ctx, 25*time.Second)
	if _, pErr := w.pullCatchUpFromHub(pCtx, hubURL); pErr != nil && ctx.Err() == nil && !errors.Is(pErr, context.Canceled) {
		w.setLastError(pErr.Error())
	}
	pCancel()
}

func (w *SyncWorker) startSSEFallbackPoller(ctx context.Context, hubURL string) context.CancelFunc {
	pollCtx, pollCancel := context.WithCancel(ctx)
	go func() {
		t := time.NewTicker(syncPollFallbackPeriod)
		defer t.Stop()
		for {
			select {
			case <-pollCtx.Done():
				return
			case <-t.C:
				cCtx, cCancel := context.WithTimeout(pollCtx, 20*time.Second)
				_, _ = w.pullCatchUpFromHub(cCtx, hubURL)
				cCancel()
			}
		}
	}()
	return pollCancel
}

func (w *SyncWorker) consumeSSEHub(ctx context.Context, hubURL, groupTag string) error {
	keys := []string{"sync:" + groupTag}
	if w.svc != nil && w.svc.Chain() != nil {
		keys = append(keys, "bbox:"+w.svc.Chain().IdentityPubHex())
	}
	u := strings.TrimRight(hubURL, "/") + "/v1/events/topics?keys=" + url.QueryEscape(strings.Join(keys, ","))
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return err
	}
	req.Header.Set("Accept", "text/event-stream")
	resp, err := w.sseClient.Do(req)
	if err != nil {
		return fmt.Errorf("sync SSE %s: %w", hubURL, err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("sync SSE %s: HTTP %d", hubURL, resp.StatusCode)
	}

	w.mu.Lock()
	w.sseConnected = true
	w.activeHub = hubURL
	w.lastError = ""
	w.mu.Unlock()

	localPub := ""
	if w.svc != nil && w.svc.Chain() != nil {
		localPub = strings.ToLower(w.svc.Chain().IdentityPubHex())
	}

	stopPoller := w.startSSEFallbackPoller(ctx, hubURL)
	defer stopPoller()

	reader := bufio.NewReaderSize(resp.Body, 16<<10)
	var evName, evData string
	for {
		line, rErr := reader.ReadString('\n')
		if rErr != nil {
			if ctx.Err() != nil {
				return nil
			}
			return fmt.Errorf("sync SSE read %s: %w", hubURL, rErr)
		}
		line = strings.TrimRight(line, "\r\n")
		if line == "" {
			if evName == "wakeup" && evData != "" {
				w.handleSSEWakeup(ctx, hubURL, localPub, evData)
			}
			evName, evData = "", ""
			continue
		}
		if strings.HasPrefix(line, ":") {
			continue
		}
		if v, ok := strings.CutPrefix(line, "event:"); ok {
			evName = strings.TrimSpace(v)
		} else if v, ok := strings.CutPrefix(line, "data:"); ok {
			evData = strings.TrimSpace(v)
		}
	}
}

func (w *SyncWorker) authFetch() *authhttp.AuthFetch {
	if w == nil || w.svc == nil || w.svc.Chain() == nil || w.svc.Chain().WalletInterface() == nil {
		return nil
	}
	capped := cappedSyncPaymentWallet{
		Interface: w.svc.Chain().WalletInterface(),
		maxSats:   resolveMaxSyncMailboxSats(),
	}
	return authhttp.New(capped, authhttp.WithHttpClient(w.httpClient))
}

func (w *SyncWorker) pushAllDirty(ctx context.Context) (int, error) {
	if w.svc == nil || w.svc.DB() == nil {
		return 0, nil
	}
	shards, err := w.svc.DB().ListShards()
	if err != nil {
		return 0, err
	}
	pushed := 0
	var lastErr error
	for _, sh := range shards {
		if memengine.IsSystemShard(sh) {
			continue
		}
		didPush, pErr := w.pushShardDelta(ctx, sh)
		if pErr != nil {
			lastErr = pErr
			continue
		}
		if didPush {
			pushed++
		}
	}
	if pErr := w.pushPolicySync(ctx); pErr != nil && lastErr == nil {
		lastErr = pErr
	}
	return pushed, lastErr
}

func (w *SyncWorker) pushShardDelta(ctx context.Context, shard string) (bool, error) {
	w.mu.RLock()
	if w.cfg == nil || w.cfg.GroupID == "" || w.cfg.IsShardExcluded(shard) {
		w.mu.RUnlock()
		return false, nil
	}
	lastPushed := w.cfg.LastPushedCommit[shard]
	devID := w.cfg.LocalDeviceID
	devLabel := w.cfg.LocalLabel
	w.mu.RUnlock()

	br, _ := w.svc.DB().GetMemBranch(shard, "main")
	if br.HeadCommit == "" || br.HeadCommit == lastPushed {
		return false, nil
	}

	expRes, domains, rawCap, err := w.svc.ExportOwnerSyncCapsule(ctx, shard, "main", lastPushed)
	if err != nil {
		// If lastPushed commit no longer found (e.g. compaction), fall back to full export.
		expRes, domains, rawCap, err = w.svc.ExportOwnerSyncCapsule(ctx, shard, "main", "")
		if err != nil {
			return false, fmt.Errorf("sync export %s: %w", shard, err)
		}
	}
	if expRes.CommitCount == 0 || len(rawCap) == 0 {
		return false, nil
	}

	// Single unified chunked streaming path for every size (500 B -> 1 chunk; 32 MiB -> N chunks):
	// zero 180 KiB cliff, zero CHIRP overflow, identical wire format over Direct P2P QUIC and Hub Mailboxes.
	chunks, transferID, totalBytes, err := bstack.EncodeSyncShardChunks(bstack.SyncDeltaEnvelope{
		Kind:        "shard_delta",
		WriterPub:   w.svc.Chain().IdentityPubHex(),
		DeviceID:    devID,
		DeviceLabel: devLabel,
		Shard:       shard,
		Branch:      "main",
		BaseCommit:  expRes.BaseCommit,
		HeadCommit:  expRes.HeadCommit,
		SentAt:      time.Now().Unix(),
	}, domains, rawCap)
	if err != nil {
		return false, fmt.Errorf("sync chunk %s: %w", shard, err)
	}

	if err := w.pushEnvelopeBatch(ctx, chunks, transferID, totalBytes); err != nil {
		return false, err
	}
	w.mu.Lock()
	if w.cfg != nil {
		w.cfg.LastPushedCommit[shard] = expRes.HeadCommit
		_ = w.saveConfigLocked()
	}
	w.lastPushAt = time.Now().Unix()
	w.mu.Unlock()
	return true, nil
}

func (w *SyncWorker) pushPolicySync(ctx context.Context) error {
	dag := w.svc.PolicyDAG()
	if dag == nil {
		return nil
	}
	root := dag.RootHex()
	w.mu.RLock()
	if w.cfg == nil || w.cfg.GroupID == "" || w.cfg.PolicyHash == root {
		w.mu.RUnlock()
		return nil
	}
	devID := w.cfg.LocalDeviceID
	devLabel := w.cfg.LocalLabel
	w.mu.RUnlock()

	env := bstack.SyncDeltaEnvelope{
		Kind:        "policy_sync",
		WriterPub:   w.svc.Chain().IdentityPubHex(),
		DeviceID:    devID,
		DeviceLabel: devLabel,
		PolicyName:  "default",
		PolicyRules: dag.Rules(),
		SentAt:      time.Now().Unix(),
	}
	if err := w.pushEnvelope(ctx, env); err != nil {
		return err
	}
	w.mu.Lock()
	if w.cfg != nil {
		w.cfg.PolicyHash = root
		_ = w.saveConfigLocked()
	}
	w.lastPushAt = time.Now().Unix()
	w.mu.Unlock()
	return nil
}

func (w *SyncWorker) pushDeviceHello(ctx context.Context) error {
	w.mu.RLock()
	if w.cfg == nil || w.cfg.GroupID == "" {
		w.mu.RUnlock()
		return nil
	}
	devID := w.cfg.LocalDeviceID
	devLabel := w.cfg.LocalLabel
	w.mu.RUnlock()

	return w.pushEnvelope(ctx, bstack.SyncDeltaEnvelope{
		Kind:        "device_hello",
		WriterPub:   w.svc.Chain().IdentityPubHex(),
		DeviceID:    devID,
		DeviceLabel: devLabel,
		SentAt:      time.Now().Unix(),
	})
}

func (w *SyncWorker) pushEnvelope(ctx context.Context, env bstack.SyncDeltaEnvelope) error {
	return w.pushEnvelopeBatch(ctx, []bstack.SyncDeltaEnvelope{env}, "", 0)
}

func (w *SyncWorker) pushEnvelopeBatch(ctx context.Context, envs []bstack.SyncDeltaEnvelope, transferID string, totalBytes int) error {
	if len(envs) == 0 {
		return nil
	}
	w.mu.RLock()
	if w.cfg == nil || w.cfg.GroupID == "" {
		w.mu.RUnlock()
		return errors.New("sync: device is not paired")
	}
	transport := bstack.NormalizeSyncTransport(w.cfg.Transport)
	groupTag := w.cfg.GroupTag
	hubs := append([]string(nil), w.cfg.HubURLs...)
	mesh := w.p2pMesh
	w.mu.RUnlock()

	// Step 1: Direct-first Device-to-Device P2P GASP over QUIC (0 sats, 0 bytes on Hub!).
	if mesh != nil {
		delivered, allReached, _ := mesh.BroadcastEnvelopes(ctx, envs)
		if transport == bstack.SyncTransportP2P {
			// Strictly zero-Hub mode: never push data frames to Hub mailbox; sleeping peers converge
			// asynchronously via GASP_DIGEST as soon as they reconnect.
			if len(delivered) == 0 {
				mesh.NotifyLocalChange(ctx)
			}
			return nil
		}
		if transport == bstack.SyncTransportAuto && allReached {
			return nil
		}
	}
	if transport == bstack.SyncTransportP2P {
		return nil
	}
	if len(hubs) == 0 {
		return errors.New("sync: no Hub configured")
	}

	wires := make([][]byte, len(envs))
	w.mu.RLock()
	for i, env := range envs {
		wire, err := w.cfg.SealSyncEnvelope(env)
		if err != nil {
			w.mu.RUnlock()
			return err
		}
		wires[i] = wire
	}
	w.mu.RUnlock()

	af := w.authFetch()
	if af == nil {
		return errors.New("sync: BRC-104 wallet unavailable")
	}

	var lastErr error
	for _, hURL := range hubs {
		if pErr := w.pushChunksToHub(ctx, af, hURL, groupTag, transferID, totalBytes, wires); pErr == nil {
			return nil
		} else {
			lastErr = pErr
		}
	}
	return lastErr
}

func (w *SyncWorker) pushChunksToHub(
	ctx context.Context,
	af *authhttp.AuthFetch,
	hubURL, groupTag, transferID string,
	totalBytes int,
	wires [][]byte,
) error {
	ticket := ""
	if len(wires) > 1 && transferID != "" && totalBytes > 0 {
		t, err := w.requestHubTransferTicket(ctx, af, hubURL, groupTag, transferID, len(wires), totalBytes)
		if err != nil {
			return err
		}
		ticket = t
	}
	writerPub := w.svc.Chain().IdentityPubHex()
	for i, wire := range wires {
		reqBody := hub.SyncRingPushRequest{
			GroupTag:       groupTag,
			WriterPub:      writerPub,
			TransferID:     transferID,
			TransferTicket: ticket,
			SuppressWakeup: i < len(wires)-1,
			CiphertextB64:  base64.StdEncoding.EncodeToString(wire),
		}
		pRes, pErr := w.postSyncPush(ctx, af, hubURL, reqBody)
		if pErr != nil {
			return pErr
		}
		w.hubBytesSent.Add(uint64(len(wire)))
		w.mu.Lock()
		w.activeHub = hubURL
		if w.cfg != nil {
			if pRes.Seq == w.cfg.LastPulledSeq[hubURL]+1 {
				w.cfg.LastPulledSeq[hubURL] = pRes.Seq
			}
			w.cfg.MarkFrameApplied(pRes.FrameHash, time.Now().Unix())
			if i == len(wires)-1 {
				_ = w.saveConfigLocked()
			}
		}
		w.mu.Unlock()
	}
	return nil
}

func (w *SyncWorker) requestHubTransferTicket(
	ctx context.Context,
	af *authhttp.AuthFetch,
	hubURL, groupTag, transferID string,
	chunkCount, totalBytes int,
) (string, error) {
	u := strings.TrimRight(hubURL, "/") + "/v1/sync/transfer"
	reqObj := hub.SyncTransferRequest{
		GroupTag:   groupTag,
		TransferID: transferID,
		ChunkCount: chunkCount,
		TotalBytes: totalBytes,
	}
	for attempt := range 2 {
		body, err := json.Marshal(reqObj)
		if err != nil {
			return "", err
		}
		resp, err := af.Fetch(ctx, u, &authhttp.SimplifiedFetchRequestOptions{
			Method:  http.MethodPost,
			Headers: map[string]string{"Content-Type": "application/json"},
			Body:    body,
		})
		if err != nil {
			return "", fmt.Errorf("sync transfer %s: %w", hubURL, err)
		}
		raw, _ := io.ReadAll(io.LimitReader(resp.Body, 16<<10))
		_ = resp.Body.Close()

		// Backward compatibility: older Hubs without /v1/sync/transfer gracefully fall back to per-chunk push.
		if resp.StatusCode == http.StatusNotFound {
			return "", nil
		}
		if resp.StatusCode == http.StatusCreated || resp.StatusCode == http.StatusOK {
			var out hub.SyncTransferResponse
			if err := json.Unmarshal(raw, &out); err != nil {
				return "", err
			}
			return out.TransferTicket, nil
		}
		if resp.StatusCode == http.StatusTooManyRequests && attempt == 0 {
			var powResp struct {
				PowChallenge string `json:"powChallenge"`
			}
			if json.Unmarshal(raw, &powResp) == nil && powResp.PowChallenge != "" {
				if sol, sErr := core.SolvePoW(powResp.PowChallenge); sErr == nil && sol != "" {
					reqObj.PoW = sol
					continue
				}
			}
		}
		return "", fmt.Errorf("sync transfer %s: HTTP %d: %s", hubURL, resp.StatusCode, strings.TrimSpace(string(raw)))
	}
	return "", fmt.Errorf("sync transfer %s: retries exhausted", hubURL)
}

func (w *SyncWorker) postSyncPush(ctx context.Context, af *authhttp.AuthFetch, hubURL string, reqBody hub.SyncRingPushRequest) (hub.SyncRingPushResponse, error) {
	u := strings.TrimRight(hubURL, "/") + "/v1/sync/push"
	for attempt := range 2 {
		body, err := json.Marshal(reqBody)
		if err != nil {
			return hub.SyncRingPushResponse{}, err
		}
		resp, err := af.Fetch(ctx, u, &authhttp.SimplifiedFetchRequestOptions{
			Method:  http.MethodPost,
			Headers: map[string]string{"Content-Type": "application/json"},
			Body:    body,
		})
		if err != nil {
			return hub.SyncRingPushResponse{}, fmt.Errorf("sync push %s: %w", hubURL, err)
		}
		raw, _ := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
		_ = resp.Body.Close()

		if resp.StatusCode == http.StatusCreated || resp.StatusCode == http.StatusOK {
			var out hub.SyncRingPushResponse
			if err := json.Unmarshal(raw, &out); err != nil {
				return hub.SyncRingPushResponse{}, err
			}
			return out, nil
		}
		if resp.StatusCode == http.StatusTooManyRequests && attempt == 0 {
			var powResp struct {
				PowChallenge string `json:"powChallenge"`
			}
			if json.Unmarshal(raw, &powResp) == nil && powResp.PowChallenge != "" {
				if sol, sErr := core.SolvePoW(powResp.PowChallenge); sErr == nil && sol != "" {
					reqBody.PoW = sol
					continue
				}
			}
		}
		return hub.SyncRingPushResponse{}, fmt.Errorf("sync push %s: HTTP %d: %s", hubURL, resp.StatusCode, strings.TrimSpace(string(raw)))
	}
	return hub.SyncRingPushResponse{}, fmt.Errorf("sync push %s: retries exhausted", hubURL)
}

type pullBatchSummary struct {
	pulled        int
	appliedShards []string
	conflicts     []SyncConflict
	activeHub     string
}

func (w *SyncWorker) pullCatchUp(ctx context.Context) (pullBatchSummary, error) {
	w.mu.RLock()
	if w.cfg == nil || len(w.cfg.HubURLs) == 0 {
		w.mu.RUnlock()
		return pullBatchSummary{}, errors.New("sync: no Hub configured")
	}
	hubs := append([]string(nil), w.cfg.HubURLs...)
	w.mu.RUnlock()

	var lastErr error
	for _, hURL := range hubs {
		sum, pErr := w.pullCatchUpFromHub(ctx, hURL)
		if pErr == nil {
			sum.activeHub = hURL
			return sum, nil
		}
		lastErr = pErr
	}
	return pullBatchSummary{}, lastErr
}

func (w *SyncWorker) fetchSyncPullPage(ctx context.Context, af *authhttp.AuthFetch, hubURL, groupTag string, since uint64) (hub.SyncRingPullResponse, error) {
	u := fmt.Sprintf("%s/v1/sync/pull?tag=%s&since=%d&limit=%d", strings.TrimRight(hubURL, "/"), url.QueryEscape(groupTag), since, syncPullPageLimit)
	resp, fErr := af.Fetch(ctx, u, &authhttp.SimplifiedFetchRequestOptions{Method: http.MethodGet})
	if fErr != nil {
		return hub.SyncRingPullResponse{}, fmt.Errorf("sync pull %s: %w", hubURL, fErr)
	}
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 24<<20))
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return hub.SyncRingPullResponse{}, fmt.Errorf("sync pull %s: HTTP %d: %s", hubURL, resp.StatusCode, strings.TrimSpace(string(raw)))
	}
	var pRes hub.SyncRingPullResponse
	if jErr := json.Unmarshal(raw, &pRes); jErr != nil {
		return hub.SyncRingPullResponse{}, jErr
	}
	return pRes, nil
}

func (w *SyncWorker) hasSamePubSiblingLocked(localPub string) bool {
	if w.cfg == nil {
		return false
	}
	for _, d := range w.cfg.Devices {
		if d.RevokedAt == 0 && d.DeviceID != "" && !strings.EqualFold(d.DeviceID, w.cfg.LocalDeviceID) && strings.EqualFold(d.PubHex, localPub) {
			return true
		}
	}
	return false
}

func (w *SyncWorker) processPulledFrame(ctx context.Context, localPub string, frame hub.SyncRingFrame) (appliedShard string, conflict *SyncConflict, hello bool) {
	w.mu.RLock()
	alreadyApplied := w.cfg != nil && w.cfg.AppliedFrames[frame.FrameHash] > 0
	localDevID := ""
	if w.cfg != nil {
		localDevID = w.cfg.LocalDeviceID
	}
	w.mu.RUnlock()
	if alreadyApplied {
		return "", nil, false
	}
	wireBytes, dErr := base64.StdEncoding.DecodeString(frame.CiphertextB64)
	if dErr != nil {
		return "", nil, false
	}
	w.mu.RLock()
	env, oErr := w.cfg.OpenSyncEnvelope(wireBytes, frame.WriterPub)
	w.mu.RUnlock()
	if oErr != nil {
		log.Printf("sync: skipped frame seq=%d from %s: %v", frame.Seq, frame.WriterPub, oErr)
		return "", nil, false
	}
	if (env.DeviceID != "" && localDevID != "" && strings.EqualFold(env.DeviceID, localDevID)) ||
		(env.DeviceID == "" && strings.EqualFold(frame.WriterPub, localPub)) {
		w.markApplied(frame.FrameHash)
		return "", nil, false
	}
	w.mu.Lock()
	if w.cfg != nil {
		w.cfg.UpsertDevice(env.DeviceID, env.DeviceLabel, frame.WriterPub, time.Now().Unix())
	}
	w.mu.Unlock()

	switch env.Kind {
	case "device_hello":
		hello = true
	case "policy_sync":
		if len(env.PolicyRules) > 0 {
			w.applySyncedPolicy(ctx, env.PolicyName, env.PolicyRules)
		}
	case "shard_delta":
		appliedShard, conflict = w.applySyncedShardDelta(ctx, env)
	}
	w.markApplied(frame.FrameHash)
	return appliedShard, conflict, hello
}

func (w *SyncWorker) pullCatchUpFromHub(ctx context.Context, hubURL string) (pullBatchSummary, error) {
	sum, helloReceived, err := w.pullCatchUpFromHubSerialized(ctx, hubURL)
	if err != nil {
		return sum, err
	}
	if helloReceived {
		_, _ = w.pushAllDirty(ctx)
	}
	return sum, nil
}

func (w *SyncWorker) pullCatchUpFromHubSerialized(ctx context.Context, hubURL string) (pullBatchSummary, bool, error) {
	w.pullMu.Lock()
	defer w.pullMu.Unlock()

	var sum pullBatchSummary
	af := w.authFetch()
	if af == nil {
		return sum, false, errors.New("sync: BRC-104 wallet unavailable")
	}
	localPub := strings.ToLower(w.svc.Chain().IdentityPubHex())
	helloReceived := false

	for {
		w.mu.RLock()
		if w.cfg == nil || w.cfg.GroupID == "" {
			w.mu.RUnlock()
			return sum, helloReceived, nil
		}
		groupTag := w.cfg.GroupTag
		since := w.cfg.LastPulledSeq[hubURL]
		w.mu.RUnlock()

		pRes, pErr := w.fetchSyncPullPage(ctx, af, hubURL, groupTag, since)
		if pErr != nil {
			return sum, helloReceived, pErr
		}
		if len(pRes.Frames) == 0 {
			w.recordPullSuccess(hubURL, since)
			return sum, helloReceived, nil
		}

		maxSeq := since
		for _, frame := range pRes.Frames {
			if frame.Seq > maxSeq {
				maxSeq = frame.Seq
			}
			sum.pulled++
			sh, conf, isHello := w.processPulledFrame(ctx, localPub, frame)
			if isHello {
				helloReceived = true
			}
			if conf != nil {
				sum.conflicts = append(sum.conflicts, *conf)
			} else if sh != "" {
				sum.appliedShards = append(sum.appliedShards, sh)
			}
		}

		w.recordPullSuccess(hubURL, maxSeq)
		if len(pRes.Frames) < syncPullPageLimit {
			return sum, helloReceived, nil
		}
	}
}

func (w *SyncWorker) recordPullSuccess(hubURL string, maxSeq uint64) {
	w.mu.Lock()
	if w.cfg != nil && maxSeq > w.cfg.LastPulledSeq[hubURL] {
		w.cfg.LastPulledSeq[hubURL] = maxSeq
		_ = w.saveConfigLocked()
	}
	w.lastPullAt = time.Now().Unix()
	w.activeHub = hubURL
	if len(w.conflicts) == 0 {
		w.lastError = ""
	}
	w.mu.Unlock()
}

func (w *SyncWorker) markApplied(frameHash string) {
	if frameHash == "" {
		return
	}
	w.mu.Lock()
	if w.cfg != nil {
		w.cfg.MarkFrameApplied(frameHash, time.Now().Unix())
		_ = w.saveConfigLocked()
	}
	w.mu.Unlock()
}

func (w *SyncWorker) applySyncedPolicy(ctx context.Context, name string, rules []string) {
	w.syncingPolicy.Add(1)
	defer w.syncingPolicy.Add(-1)

	dag, err := w.svc.CommitPolicy(ctx, CommitPolicyInput{Name: name, Rules: rules})
	if err != nil {
		w.setLastError("sync policy: " + err.Error())
		return
	}
	w.mu.Lock()
	if w.cfg != nil && dag != nil {
		w.cfg.PolicyHash = dag.RootHex()
		_ = w.saveConfigLocked()
	}
	w.mu.Unlock()
	if w.onEvent != nil {
		w.onEvent("sync_applied")
	}
}

func (w *SyncWorker) applySyncedShardDelta(ctx context.Context, env bstack.SyncDeltaEnvelope) (appliedShard string, conflict *SyncConflict) {
	w.applyMu.Lock()
	defer w.applyMu.Unlock()

	shard := strings.TrimSpace(env.Shard)
	if shard == "" || memengine.IsSystemShard(shard) {
		return "", nil
	}
	w.mu.RLock()
	excluded := w.cfg != nil && w.cfg.IsShardExcluded(shard)
	w.mu.RUnlock()
	if excluded {
		return "", nil
	}

	// Skip if our local Git DAG already contains env.HeadCommit (including as an ancestor of a newer main!).
	if env.HeadCommit != "" {
		if br, bErr := w.svc.DB().GetMemBranch(shard, "main"); bErr == nil && br.HeadCommit == env.HeadCommit {
			return "", nil
		}
		if c, cErr := w.svc.DB().GetMemCommit(env.HeadCommit); cErr == nil && c.Repo == shard {
			return "", nil
		}
		rejKey := shard + "|" + env.HeadCommit
		w.mu.RLock()
		_, alreadyRejected := w.rejectedCommits[rejKey]
		w.mu.RUnlock()
		if alreadyRejected {
			return "", nil
		}
	}

	// Suppress EventBus echo strictly for this shard while applying its remote capsule so we never
	// ping-pong imported commits back AND never drop concurrent local edits to other shards or policies!
	endSync := w.beginShardSync(shard)
	defer endSync()

	domains, capRaw, complete, err := w.chunkAsm.Accept(env)
	if err != nil {
		w.setLastError(fmt.Sprintf("sync assemble %s: %v", shard, err))
		return "", nil
	}
	if !complete {
		// Multi-chunk transfer still arriving; chunk persisted cleanly in sync-staging.
		return "", nil
	}

	impRes, err := w.svc.ImportOwnerSyncCapsule(ctx, capRaw, shard, domains)
	if err != nil {
		c := SyncConflict{Shard: shard, Reason: err.Error(), OccurredAt: time.Now().Unix()}
		w.rememberRejectedCommit(shard, env.HeadCommit, c.Reason)
		w.recordConflict(c)
		return "", &c
	}
	if impRes.QuarantineBranch != "" {
		c := SyncConflict{
			Shard:            shard,
			QuarantineBranch: impRes.QuarantineBranch,
			Reason:           fmt.Sprintf("concurrent edit conflict quarantined on branch %s", impRes.QuarantineBranch),
			OccurredAt:       time.Now().Unix(),
		}
		w.recordConflict(c)
		return "", &c
	}

	if _, rbErr := w.svc.RebuildLawBookIndex(ctx, shard); rbErr != nil {
		c := SyncConflict{
			Shard:      shard,
			Reason:     rbErr.Error(),
			OccurredAt: time.Now().Unix(),
		}
		w.rememberRejectedCommit(shard, env.HeadCommit, c.Reason)
		w.recordConflict(c)
		return "", &c
	}

	// Only advance LastPushedCommit to env.HeadCommit when local main sits EXACTLY at
	// env.HeadCommit (pure fast-forward). Never mark a newer local descendant or fresh
	// 3-way merge commit as already pushed — remote peers have not received it yet!
	if env.HeadCommit != "" {
		if br, bErr := w.svc.DB().GetMemBranch(shard, "main"); bErr == nil && br.HeadCommit == env.HeadCommit {
			w.mu.Lock()
			if w.cfg != nil {
				w.cfg.LastPushedCommit[shard] = env.HeadCommit
				_ = w.saveConfigLocked()
			}
			w.mu.Unlock()
		}
	}
	if w.onEvent != nil {
		w.onEvent("sync_applied")
	}
	return shard, nil
}

func (w *SyncWorker) rememberRejectedCommit(shard, headCommit, reason string) {
	if shard == "" || headCommit == "" {
		return
	}
	w.mu.Lock()
	if len(w.rejectedCommits) >= 256 {
		clear(w.rejectedCommits)
	}
	w.rejectedCommits[shard+"|"+headCommit] = reason
	w.mu.Unlock()
}

func (w *SyncWorker) recordConflict(c SyncConflict) {
	w.mu.Lock()
	updated := false
	for i := range w.conflicts {
		if w.conflicts[i].Shard == c.Shard && w.conflicts[i].Reason == c.Reason {
			w.conflicts[i].OccurredAt = c.OccurredAt
			w.conflicts[i].QuarantineBranch = c.QuarantineBranch
			updated = true
			break
		}
	}
	if !updated {
		w.conflicts = append(w.conflicts, c)
		if len(w.conflicts) > 32 {
			w.conflicts = w.conflicts[len(w.conflicts)-32:]
		}
	}
	w.lastError = c.Reason
	w.mu.Unlock()
	if w.onEvent != nil {
		w.onEvent("sync_conflict")
	}
}

func (w *SyncWorker) setLastError(msg string) {
	w.mu.Lock()
	w.lastError = msg
	w.mu.Unlock()
}
