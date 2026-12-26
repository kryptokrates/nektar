package judge

import (
	"context"
	"encoding/json"
	"errors"
	"github.com/kryptokrates/nektar-core/bstack"
	"github.com/kryptokrates/nektar-core/core"
	"github.com/kryptokrates/nektar-core/p2pgasp"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/kryptokrates/nektar-core/protocol"
	"github.com/kryptokrates/nektar-core/sysutil"
	"github.com/kryptokrates/nektar/internal/judge/auditring"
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
	Paired             bool                `json:"paired"`
	Running            bool                `json:"running"`
	SSEConnected       bool                `json:"sseConnected"`
	ActiveHub          string              `json:"activeHub,omitempty"`
	GroupID            string              `json:"groupId,omitempty"`
	GroupTag           string              `json:"groupTag,omitempty"`
	LocalDeviceID      string              `json:"localDeviceId,omitempty"`
	LocalLabel         string              `json:"localLabel,omitempty"`
	LocalPubHex        string              `json:"localPubHex,omitempty"`
	Epoch              uint64              `json:"epoch,omitempty"`
	Transport          string              `json:"transport,omitempty"`
	HubURLs            []string            `json:"hubUrls,omitempty"`
	Devices            []bstack.SyncDevice `json:"devices,omitempty"`
	IncludeLockedVault bool                `json:"includeLockedVault"`
	ExcludedShards     []string            `json:"excludedShards,omitempty"`
	SyncedShards       int                 `json:"syncedShards"`
	SyncedMemorySpaces int                 `json:"syncedMemorySpaces"`
	LastPushAt         int64               `json:"lastPushAt,omitempty"`
	LastPullAt         int64               `json:"lastPullAt,omitempty"`
	LastError          string              `json:"lastError,omitempty"`
	Conflicts          []SyncConflict      `json:"conflicts,omitempty"`
	HubBytesSent       uint64              `json:"hubBytesSent"`
	P2P                *p2pgasp.MeshStatus `json:"p2p,omitempty"`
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

	mu              sync.RWMutex
	cfg             *bstack.SyncGroupConfig
	running         bool
	sseConnected    bool
	activeHub       string
	lastPushAt      int64
	lastPullAt      int64
	lastError       string
	conflicts       []SyncConflict
	rejectedCommits map[string]string       // "shard|headCommit" -> reason (prevents repeated conflict spam on permanently invalid legacy shards)
	poison          auditring.PoisonTracker // consecutive poison-frame strike tracker (quarantined after 5 strikes)
	quietHeadSeq    map[string]uint64       // hubURL -> last observed Hub HeadSeq on quiet-flow polls (Paper 015 §10)
	syncingShards   map[string]int     // per-shard echo guard so importing shard X NEVER suppresses local edits to shard Y!
	syncingPolicy   atomic.Int32      // policy-only echo guard so applying policy NEVER suppresses local shard edits!
	parentCtx       context.Context
	loopCancel      context.CancelFunc
	loopWG          sync.WaitGroup
	dirtyCh         chan string
	policyDirtyCh   chan struct{}
	httpClient      *http.Client
	sseClient       *http.Client
	p2pConfig       *p2pgasp.MeshConfig
	p2pMesh         *p2pgasp.Mesh
	companionURL    string
	companionToken  string
	hubBytesSent    atomic.Uint64
	chunkAsm        *bstack.SyncChunkAssembler
	pullMu          sync.Mutex
	applyMu         sync.Mutex
	persistMu       sync.Mutex
	persistLatest   atomic.Pointer[[]byte]
	persistCh       chan struct{}
}

// NewSyncWorker constructs a multi-device SyncWorker attached to svc.
// defaultHubs returns fallback Hub URLs when pairing (e.g. discovery.ActiveHosts()).
func NewSyncWorker(svc *Service, defaultHubs func() []string, onEvent func(kind string)) *SyncWorker {
	netName := "main"
	if svc != nil && svc.Chain() != nil {
		netName = svc.Chain().Network()
	}
	// NOTE: go-sdk/auth/authpayload.readResponseBody replaces res.Body with io.NopCloser
	// without closing net/http's original *cancelTimerBody. Setting Timeout: 0 on httpCli
	// while enforcing ResponseHeaderTimeout on its cloned Transport avoids leaking one
	// net/http.setRequestCancel timer goroutine per BRC-104 HTTP request.
	httpCli := sysutil.SafeHTTPClientForNetwork(netName, 0)
	if tr, ok := httpCli.Transport.(*http.Transport); ok && tr != nil {
		cp := tr.Clone()
		cp.ResponseHeaderTimeout = 20 * time.Second
		httpCli = &http.Client{Transport: cp, Timeout: 0}
	}
	sseCli := sysutil.SafeHTTPClientForNetwork(netName, 0)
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
		quietHeadSeq:    make(map[string]uint64),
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
		switch protocol.NormalizeNetwork(w.svc.Chain().Network()) {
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

func (w *SyncWorker) isOfflineMode() bool {
	if w == nil {
		return core.IsOfflineMode("")
	}
	dir := ""
	if w.svc != nil && w.svc.DB() != nil {
		if fp := strings.TrimSpace(w.svc.DB().FilePath()); fp != "" && fp != ":memory:" {
			dir = filepath.Dir(fp)
		}
	}
	return core.IsOfflineMode(dir)
}

// Start activates background SSE listening and debounced EventBus pushing whenever a SyncGroup is paired.
func (w *SyncWorker) Start(ctx context.Context) {
	if w == nil || w.isOfflineMode() {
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
	if w.httpClient != nil {
		w.httpClient.CloseIdleConnections()
	}
	if w.sseClient != nil {
		w.sseClient.CloseIdleConnections()
	}
}

func (w *SyncWorker) ensureLoopsRunning() {
	if w.isOfflineMode() {
		return
	}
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
		st.IncludeLockedVault = w.cfg.IncludeLockedVault
		st.ExcludedShards = append([]string(nil), w.cfg.ExcludedShards...)
		for k := range w.cfg.LastPushedCommit {
			if isCompanionSpaceShard(k) {
				st.SyncedMemorySpaces++
			} else {
				st.SyncedShards++
			}
		}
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

// Pair initializes (or reuses) the local personal sync group, pushes existing Rules,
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
	// Immediately seed all existing local Rules onto the Hub so Laptop #2 pulls them instantly upon join!
	_, _ = w.SyncNow(ctx)
	return tok, payload, nil
}

// Join pairs this laptop to an existing personal sync group using a `nektarsync1.*` token,
// immediately pulls all synced Rules & policies, announces this device, and starts live SSE sync.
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
	w.poison.Reset()
	clear(w.quietHeadSeq)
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
	// Pull all existing Rules from the Hub FIRST, then announce device_hello so Peer #1 adds us to its roster.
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

// SetIncludeLockedVault toggles opt-in E2E multi-device syncing of Level-80 `[!LOCK]` Vault fragments.
// Secret Doors (`bsecret://`) always remain strictly device-local regardless of this flag.
func (w *SyncWorker) SetIncludeLockedVault(include bool) error {
	w.mu.Lock()
	if w.cfg == nil || w.cfg.GroupID == "" {
		w.mu.Unlock()
		return errors.New("sync: device is not paired")
	}
	w.cfg.IncludeLockedVault = include
	if include {
		for k := range w.cfg.LastPushedCommit {
			if isCompanionSpaceShard(k) {
				delete(w.cfg.LastPushedCommit, k)
			}
		}
	}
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
	if w.isOfflineMode() {
		return nil, errors.New("sync: disabled in offline mode (NEKTAR_OFFLINE=1 or OFFLINE marker)")
	}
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
