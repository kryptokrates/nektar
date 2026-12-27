package judge

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"os"
	"slices"
	"strconv"
	"strings"
	"time"

	sdkwallet "github.com/bsv-blockchain/go-sdk/wallet"

	"github.com/kryptokrates/nektar-core/bstack"
	"github.com/kryptokrates/nektar-core/memengine"
	"github.com/kryptokrates/nektar-core/p2pgasp"
)

const defaultMaxSyncMailboxSatsPerTransfer uint64 = 100

// cappedSyncPaymentWallet wraps a BRC-100 wallet.Interface so automatic BRC-105 HTTP 402
// retries from authhttp.AuthFetch on monetized Hub mailboxes can never exceed maxSats per transfer.
type cappedSyncPaymentWallet struct {
	sdkwallet.Interface
	maxSats uint64
}

func (c cappedSyncPaymentWallet) CreateAction(ctx context.Context, args sdkwallet.CreateActionArgs, originator string) (*sdkwallet.CreateActionResult, error) {
	if c.maxSats == 0 {
		return nil, errors.New("sync: automatic BRC-105 Hub mailbox payment disabled (direct P2P GASP is always 0 sats)")
	}
	var total uint64
	for _, out := range args.Outputs {
		total += out.Satoshis
	}
	if total > c.maxSats {
		return nil, fmt.Errorf("sync: Hub mailbox BRC-105 price %d sats exceeds safety cap %d sats/transfer", total, c.maxSats)
	}
	return c.Interface.CreateAction(ctx, args, originator)
}

func resolveMaxSyncMailboxSats() uint64 {
	for _, envKey := range []string{"NEKTAR_SYNC_MAX_MAILBOX_SATS_PER_TRANSFER", "NEKTAR_SYNC_MAX_MAILBOX_SATS_PER_FRAME"} {
		if raw := strings.TrimSpace(os.Getenv(envKey)); raw != "" {
			if v, err := strconv.ParseUint(raw, 10, 64); err == nil {
				return v
			}
		}
	}
	return defaultMaxSyncMailboxSatsPerTransfer
}

// SetP2PConfig configures optional P2P mesh overrides (such as deterministic loopback LAN addresses in tests).
func (w *SyncWorker) SetP2PConfig(cfg p2pgasp.MeshConfig) {
	if w == nil {
		return
	}
	cp := cfg
	w.mu.Lock()
	w.p2pConfig = &cp
	w.mu.Unlock()
}

// P2PMesh exposes the active direct P2P GASP mesh (nil when unpaired or stopped).
func (w *SyncWorker) P2PMesh() *p2pgasp.Mesh {
	if w == nil {
		return nil
	}
	w.mu.RLock()
	defer w.mu.RUnlock()
	return w.p2pMesh
}

func (w *SyncWorker) startP2PMeshLocked(loopCtx context.Context) {
	if w.isOfflineMode() || strings.TrimSpace(os.Getenv("NEKTAR_SYNC_DISABLE_P2P")) == "1" {
		return
	}
	if w.p2pMesh != nil || w.svc == nil || w.svc.Chain() == nil || w.svc.Chain().WalletInterface() == nil {
		return
	}
	mCfg := p2pgasp.MeshConfig{}
	if w.p2pConfig != nil {
		mCfg = *w.p2pConfig
	}
	if envListen := strings.TrimSpace(os.Getenv("NEKTAR_SYNC_P2P_LISTEN")); envListen != "" && mCfg.ListenAddr == "" {
		mCfg.ListenAddr = envListen
	}
	if mCfg.ListenAddr == "" {
		mCfg.ListenAddr = p2pgasp.DefaultListenAddrForNetwork(w.svc.Chain().Network())
		mCfg.AllowFallbackPort = true
	}
	mesh, err := p2pgasp.StartMesh(loopCtx, &syncP2PAdapter{w: w}, mCfg)
	if err != nil {
		w.lastError = "p2p mesh: " + err.Error()
		return
	}
	w.p2pMesh = mesh
}

func (w *SyncWorker) stopP2PMesh() {
	w.mu.Lock()
	mesh := w.p2pMesh
	w.p2pMesh = nil
	w.mu.Unlock()
	if mesh != nil {
		mesh.Close()
	}
}

// syncP2PAdapter bridges nektar-core/p2pgasp.Mesh directly to SyncWorker's Rules & Hub clients.
type syncP2PAdapter struct {
	w *SyncWorker
}

func cloneSyncGroupConfig(src *bstack.SyncGroupConfig) *bstack.SyncGroupConfig {
	if src == nil {
		return nil
	}
	cp := *src
	cp.PrevEpochKeys = maps.Clone(src.PrevEpochKeys)
	cp.HubURLs = slices.Clone(src.HubURLs)
	cp.Devices = slices.Clone(src.Devices)
	cp.ExcludedShards = slices.Clone(src.ExcludedShards)
	cp.LastPushedCommit = maps.Clone(src.LastPushedCommit)
	cp.LastPulledSeq = maps.Clone(src.LastPulledSeq)
	cp.AppliedFrames = maps.Clone(src.AppliedFrames)
	return &cp
}

func (a *syncP2PAdapter) GroupConfig() *bstack.SyncGroupConfig {
	a.w.mu.RLock()
	defer a.w.mu.RUnlock()
	return cloneSyncGroupConfig(a.w.cfg)
}

func (a *syncP2PAdapter) LocalPubHex() string {
	if a.w.svc == nil || a.w.svc.Chain() == nil {
		return ""
	}
	return strings.ToLower(strings.TrimSpace(a.w.svc.Chain().IdentityPubHex()))
}

func (a *syncP2PAdapter) Wallet() sdkwallet.Interface {
	if a.w.svc == nil || a.w.svc.Chain() == nil {
		return nil
	}
	return a.w.svc.Chain().WalletInterface()
}

func (a *syncP2PAdapter) LocalDigest(ctx context.Context) (p2pgasp.DigestState, error) {
	st := p2pgasp.DigestState{Shards: make(map[string]string)}
	cfg := a.GroupConfig()
	if cfg != nil {
		st.Epoch = cfg.Epoch
	}
	if a.w.svc == nil || a.w.svc.DB() == nil {
		return st, nil
	}
	if dag := a.w.svc.PolicyDAG(); dag != nil {
		st.PolicyHash = dag.RootHex()
	}
	shards, err := a.w.svc.DB().ListShards()
	if err != nil {
		return st, err
	}
	for _, sh := range shards {
		if memengine.IsSystemShard(sh) || (cfg != nil && cfg.IsShardExcluded(sh)) {
			continue
		}
		if br, bErr := a.w.svc.DB().GetMemBranch(sh, "main"); bErr == nil && br.HeadCommit != "" {
			st.Shards[sh] = br.HeadCommit
		}
	}
	for _, sp := range a.w.listCompanionSpaceHeads(ctx) {
		wireShard := companionSpaceShardPrefix + sp.Space
		if cfg != nil && (cfg.IsShardExcluded(wireShard) || cfg.IsShardExcluded(sp.Space)) {
			continue
		}
		if sp.HeadCommit != "" {
			st.Shards[wireShard] = sp.HeadCommit
		}
	}
	return st, nil
}

func (a *syncP2PAdapter) HasCommit(shard, commitHash string) bool {
	if sp, ok := parseCompanionSpaceShard(shard); ok {
		return a.w.companionHasHead(context.Background(), sp, commitHash)
	}
	if a.w.svc == nil || a.w.svc.DB() == nil || strings.TrimSpace(commitHash) == "" {
		return false
	}
	c, err := a.w.svc.DB().GetMemCommit(strings.TrimSpace(commitHash))
	return err == nil && c.Repo == shard
}

func (a *syncP2PAdapter) ExportShardDelta(ctx context.Context, shard, sinceCommit string) ([]bstack.SyncDeltaEnvelope, bool, error) {
	if sp, ok := parseCompanionSpaceShard(shard); ok {
		chunks, _, exported, err := a.w.exportCompanionSpaceChunks(ctx, sp, sinceCommit)
		return chunks, exported, err
	}
	if a.w.svc == nil || memengine.IsSystemShard(shard) {
		return nil, false, nil
	}
	a.w.mu.RLock()
	cfg := a.w.cfg
	if cfg == nil || cfg.IsShardExcluded(shard) {
		a.w.mu.RUnlock()
		return nil, false, nil
	}
	devID, devLabel := cfg.LocalDeviceID, cfg.LocalLabel
	a.w.mu.RUnlock()

	expRes, domains, rawCap, err := a.w.svc.ExportOwnerSyncPacket(ctx, shard, "main", sinceCommit)
	if err != nil && sinceCommit != "" {
		expRes, domains, rawCap, err = a.w.svc.ExportOwnerSyncPacket(ctx, shard, "main", "")
	}
	if err != nil || expRes.CommitCount == 0 || len(rawCap) == 0 {
		return nil, false, err
	}
	// Unified chunked streaming payload (identical across Direct P2P QUIC and Hub Mailboxes):
	// small edits emit 1 chunk (<=160 KiB); multi-megabyte Rules archives emit N chunks streamed
	// sequentially over a single dedicated QUIC uni-stream with <1 MiB peak memory.
	chunks, _, _, err := bstack.EncodeSyncShardChunks(bstack.SyncDeltaEnvelope{
		Kind:        "shard_delta",
		WriterPub:   a.LocalPubHex(),
		DeviceID:    devID,
		DeviceLabel: devLabel,
		Shard:       shard,
		Branch:      "main",
		BaseCommit:  expRes.BaseCommit,
		HeadCommit:  expRes.HeadCommit,
		SentAt:      time.Now().Unix(),
	}, domains, rawCap)
	if err != nil {
		return nil, false, err
	}
	return chunks, true, nil
}

func (a *syncP2PAdapter) ExportPolicy(_ context.Context) (bstack.SyncDeltaEnvelope, bool, error) {
	if a.w.svc == nil {
		return bstack.SyncDeltaEnvelope{}, false, nil
	}
	dag := a.w.svc.PolicyDAG()
	if dag == nil || len(dag.Rules()) == 0 {
		return bstack.SyncDeltaEnvelope{}, false, nil
	}
	a.w.mu.RLock()
	cfg := a.w.cfg
	devID, devLabel := "", ""
	if cfg != nil {
		devID, devLabel = cfg.LocalDeviceID, cfg.LocalLabel
	}
	a.w.mu.RUnlock()
	return bstack.SyncDeltaEnvelope{
		Kind:        "policy_sync",
		WriterPub:   a.LocalPubHex(),
		DeviceID:    devID,
		DeviceLabel: devLabel,
		PolicyName:  "default",
		PolicyRules: dag.Rules(),
		SentAt:      time.Now().Unix(),
	}, true, nil
}

func (a *syncP2PAdapter) ApplyIncomingEnvelope(ctx context.Context, senderPub, frameHash string, env bstack.SyncDeltaEnvelope) error {
	a.w.mu.RLock()
	already := a.w.cfg != nil && frameHash != "" && a.w.cfg.AppliedFrames[frameHash] > 0
	a.w.mu.RUnlock()
	if already {
		return nil
	}
	a.w.mu.Lock()
	if a.w.cfg != nil {
		prevLen := len(a.w.cfg.Devices)
		if a.w.cfg.UpsertDevice(env.DeviceID, env.DeviceLabel, senderPub, time.Now().Unix()) && len(a.w.cfg.Devices) != prevLen {
			_ = a.w.saveConfigLocked()
		}
	}
	a.w.mu.Unlock()

	switch env.Kind {
	case "policy_sync":
		if len(env.PolicyRules) > 0 {
			a.w.applySyncedPolicy(ctx, env.PolicyName, env.PolicyRules)
		}
	case "shard_delta":
		_, conf, rErr := a.w.applySyncedShardDelta(ctx, env)
		if rErr != nil {
			return rErr
		}
		if conf != nil {
			return errors.New(conf.Reason)
		}
	}
	a.w.markApplied(frameHash)
	a.w.mu.Lock()
	a.w.lastPullAt = time.Now().Unix()
	a.w.mu.Unlock()
	return nil
}

func (a *syncP2PAdapter) OnPeerAuthenticated(peer p2pgasp.AuthenticatedPeer, _ string) {
	a.w.mu.Lock()
	if a.w.cfg != nil {
		if a.w.cfg.UpsertDevice(peer.DeviceID, peer.Label, peer.PubHex, time.Now().Unix()) {
			_ = a.w.saveConfigLocked()
		}
	}
	a.w.mu.Unlock()
	if a.w.onEvent != nil {
		a.w.onEvent("sync_peer_connected")
	}
}

func (a *syncP2PAdapter) PublishSignalingCard(ctx context.Context, targetPub string, sealedCard []byte) error {
	a.w.mu.RLock()
	if a.w.cfg == nil || len(a.w.cfg.HubURLs) == 0 {
		a.w.mu.RUnlock()
		return nil
	}
	groupTag := a.w.cfg.GroupTag
	hubs := append([]string(nil), a.w.cfg.HubURLs...)
	a.w.mu.RUnlock()

	af := a.w.authFetch()
	w := a.Wallet()
	if af == nil || w == nil {
		return errors.New("sync signaling: BRC-104 wallet unavailable")
	}
	now := uint64(max(time.Now().Unix(), 1)) // #nosec G115 -- unix seconds > 0
	_, envCBOR, _, err := bstack.SealBboxHandoffEnvelope(ctx, w, bstack.SealBboxHandoffInput{
		Box:         "p2psig",
		FromPub:     a.LocalPubHex(),
		ToPub:       targetPub,
		Kind:        "p2p_signal",
		Space:       groupTag,
		PacketBytes: sealedCard,
		Created:     now,
		Expires:     now + 300,
	})
	if err != nil {
		return err
	}
	var lastErr error
	for _, hURL := range hubs {
		if _, sErr := bstack.SubmitBboxFastlaneEnvelope(ctx, af, hURL, "", envCBOR, nil); sErr == nil {
			return nil
		} else {
			lastErr = sErr
		}
	}
	return lastErr
}

func (a *syncP2PAdapter) FetchSignalingCards(ctx context.Context) ([]p2pgasp.SignalingCardEnvelope, error) {
	a.w.mu.RLock()
	if a.w.cfg == nil || len(a.w.cfg.HubURLs) == 0 {
		a.w.mu.RUnlock()
		return nil, nil
	}
	groupTag := a.w.cfg.GroupTag
	hubs := append([]string(nil), a.w.cfg.HubURLs...)
	a.w.mu.RUnlock()

	af := a.w.authFetch()
	w := a.Wallet()
	if af == nil || w == nil {
		return nil, errors.New("sync signaling: BRC-104 wallet unavailable")
	}
	var out []p2pgasp.SignalingCardEnvelope
	var lastErr error
	for _, hURL := range hubs {
		items, dErr := bstack.DrainBboxFastlaneInbox(ctx, w, af, hURL, "", false)
		if dErr != nil {
			lastErr = dErr
			continue
		}
		for _, it := range items {
			if it == nil || it.Box != "p2psig" || len(it.PacketBytes) == 0 {
				continue
			}
			if groupTag != "" && (it.Payload == nil || it.Payload.Space != groupTag) {
				continue
			}
			out = append(out, p2pgasp.SignalingCardEnvelope{
				WriterPub: it.FromPubHex,
				Sealed:    it.PacketBytes,
				CreatedAt: int64(it.Created), // #nosec G115 -- bounded unix timestamp
			})
		}
		return out, nil
	}
	return out, lastErr
}

// FetchTURNCredentials returns nil (custom Hub TURN server retired in favor of direct LAN/QUIC + bbox signaling).
func (a *syncP2PAdapter) FetchTURNCredentials(_ context.Context) ([]p2pgasp.TURNServerSpec, error) {
	return nil, nil
}
