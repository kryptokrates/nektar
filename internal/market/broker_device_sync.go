package market

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"sort"
	"strings"
	"time"

	"github.com/lightwebinc/bbox/boxrec"
	"github.com/lightwebinc/bbox/reader"

	"github.com/kryptokrates/nektar/internal/bstack"
	"github.com/kryptokrates/nektar/internal/memory"
	"github.com/kryptokrates/nektar/internal/store"
)

const (
	deviceSyncIDKVKey        = "device_sync_id_v1"
	deviceSyncEnabledKVKey   = "device_sync_enabled_v1"
	deviceSyncPushedKVKey    = "device_sync_pushed_heads_v1"
	deviceSyncAppliedKVKey   = "device_sync_applied_heads_v1"
	deviceSyncSeenTxsKVKey   = "device_sync_seen_txs_v1"
	selfDeviceRosterKVKey    = "self_device_roster_v1"
	selfDeviceAnnouncedKVKey = "self_device_roster_announced_v1"
	deviceSyncDefaultTTLSecs = 14 * 24 * 3600
	maxSeenDeviceSyncTxs     = 2048
)

// SelfDeviceRosterEntry records one sibling device's dedicated single-writer `blogs` producer pubkey.
type SelfDeviceRosterEntry struct {
	DeviceID    string `json:"deviceId"`
	ProducerPub string `json:"producerPub"`
	BlogsStream string `json:"blogsStream"`
	UpdatedAt   int64  `json:"updatedAt"`
}

// DeviceSyncStatus reports the local node's cross-machine personal sync configuration, HEAD commits, and active 1-way subscriptions.
type DeviceSyncStatus struct {
	Enabled       bool                      `json:"enabled"`
	DeviceID      string                    `json:"deviceId"`
	IdentityPub   string                    `json:"identityPub,omitempty"`
	ActiveHubs    []string                  `json:"activeHubs,omitempty"`
	HeadCommits   map[string]string         `json:"headCommits,omitempty"`
	PushedHeads   map[string]string         `json:"pushedHeads,omitempty"`
	AppliedHeads  map[string]string         `json:"appliedHeads,omitempty"`
	Subscriptions []store.ShardSubscription `json:"subscriptions,omitempty"`
}

// DeviceSyncPushResult summarizes one zero-plaintext encrypted delta push to configured LightBSV Hubs.
type DeviceSyncPushResult struct {
	OK            bool   `json:"ok"`
	Skipped       bool   `json:"skipped,omitempty"`
	Reason        string `json:"reason,omitempty"`
	Transport     string `json:"transport,omitempty"` // "blogs" | "bbox"
	BlogsStream   string `json:"blogsStream,omitempty"`
	BlogsSeq      uint64 `json:"blogsSeq,omitempty"`
	DeviceID      string `json:"deviceId"`
	Repo          string `json:"repo"`
	Branch        string `json:"branch"`
	BaseCommit    string `json:"baseCommit,omitempty"`
	HeadCommit    string `json:"headCommit"`
	CapsuleBytes  int    `json:"capsuleBytes"`
	CapsuleSHA256 string `json:"capsuleSha256"`
	Inline        bool   `json:"inline"`
	ChirpURL      string `json:"chirpUrl,omitempty"`
}

// DeviceSyncPullResult summarizes an on-demand cross-device catch-up pull from configured LightBSV Hubs.
type DeviceSyncPullResult struct {
	OK            bool                   `json:"ok"`
	DeviceID      string                 `json:"deviceId"`
	Polled        bool                   `json:"polled"`
	AppliedHeads  map[string]string      `json:"appliedHeads,omitempty"`
	Subscriptions []UnifiedSubSyncResult `json:"subscriptions,omitempty"`
}

// DeviceID returns the stable per-data-dir device identifier (auto-generated once and stored in KV).
func (b *Broker) DeviceID() string {
	if b == nil || b.mem == nil || b.mem.DB() == nil {
		return ""
	}
	var id string
	if ok, err := b.mem.DB().GetJSON(deviceSyncIDKVKey, &id); err == nil && ok && strings.TrimSpace(id) != "" {
		return strings.TrimSpace(id)
	}
	var rnd [12]byte
	_, _ = rand.Read(rnd[:])
	id = "dev-" + hex.EncodeToString(rnd[:])
	_ = b.mem.DB().SetJSON(deviceSyncIDKVKey, id)
	return id
}

// DeviceSyncEnabled reports whether opt-in cross-machine personal sync is active.
func (b *Broker) DeviceSyncEnabled() bool {
	if v := strings.TrimSpace(os.Getenv("NEKTAR_DEVICE_SYNC")); v != "" {
		return v == "1" || strings.EqualFold(v, "true") || strings.EqualFold(v, "yes")
	}
	if b == nil || b.mem == nil || b.mem.DB() == nil {
		return false
	}
	var enabled bool
	if ok, err := b.mem.DB().GetJSON(deviceSyncEnabledKVKey, &enabled); err == nil && ok {
		return enabled
	}
	return false
}

// SetDeviceSyncEnabled toggles opt-in cross-machine personal sync durably in SQLite KV.
func (b *Broker) SetDeviceSyncEnabled(enabled bool) error {
	if b == nil || b.mem == nil || b.mem.DB() == nil {
		return errors.New("market: broker store unavailable")
	}
	return b.mem.DB().SetJSON(deviceSyncEnabledKVKey, enabled)
}

// DeviceSyncStatus returns the node's current device-sync configuration, per-Memory HEAD commits, and active subscriptions.
func (b *Broker) DeviceSyncStatus() DeviceSyncStatus {
	st := DeviceSyncStatus{
		Enabled:      b.DeviceSyncEnabled(),
		DeviceID:     b.DeviceID(),
		HeadCommits:  map[string]string{},
		PushedHeads:  map[string]string{},
		AppliedHeads: map[string]string{},
	}
	if b == nil {
		return st
	}
	if b.mem != nil && b.mem.Chain() != nil {
		st.IdentityPub = b.mem.Chain().IdentityPubHex()
	}
	if b.disc != nil {
		st.ActiveHubs = b.disc.ActiveHosts()
	}
	if b.mem != nil && b.mem.DB() != nil {
		db := b.mem.DB()
		_, _ = db.GetJSON(deviceSyncPushedKVKey, &st.PushedHeads)
		_, _ = db.GetJSON(deviceSyncAppliedKVKey, &st.AppliedHeads)
		if subs, err := db.ListUnifiedLightBSVSubscriptions(time.Now().Unix()); err == nil {
			st.Subscriptions = subs
		}
		if shards, err := db.ListShards(); err == nil {
			for _, sh := range shards {
				if memory.IsSystemShard(sh) || strings.HasPrefix(sh, "import:") {
					continue
				}
				if br, bErr := db.GetMemBranch(sh, "main"); bErr == nil && br.HeadCommit != "" {
					st.HeadCommits[sh] = br.HeadCommit
				}
			}
		}
	}
	return st
}

// PushDeviceSyncDelta exports an encrypted incremental `--vault` AEAD delta capsule for repo
// (`sinceCommit = lastPushedHead`) and publishes it via LightBSV `blogs` (`tm_log_*`, <= 180 KiB
// inline with RFC-6962 completeness proofs), automatically falling back to Hub-relayed `bbox`
// `device_sync` on 0-sat cold starts or Hubs without `blogs`. Zero plaintext ever leaves the node.
func (b *Broker) PushDeviceSyncDelta(ctx context.Context, repo string) (*DeviceSyncPushResult, error) {
	start := time.Now()
	if b == nil || b.mem == nil || b.disc == nil || b.mem.Chain() == nil || b.mem.Chain().WalletInterface() == nil {
		return nil, errors.New("market: broker, wallet, or discovery unavailable for device_sync push")
	}
	repo = strings.TrimSpace(repo)
	if repo == "" || memory.IsSystemShard(repo) {
		return nil, fmt.Errorf("market: invalid repo %q for device_sync push", repo)
	}

	// Primary transport: LightBSV `blogs` (256 KiB batch capacity + RFC-6962 completeness proofs).
	// Falls back automatically to Hub-relayed `bbox` on 0-sat cold starts or Hubs without `tm_log_*`.
	if bRes, bErr := b.PublishSelfBlogsDelta(ctx, repo, ""); bErr == nil && bRes != nil {
		return &DeviceSyncPushResult{
			OK:           bRes.OK,
			Skipped:      bRes.Skipped,
			Reason:       bRes.Reason,
			Transport:    "blogs",
			BlogsStream:  bRes.BlogsStream,
			BlogsSeq:     bRes.Seq,
			DeviceID:     b.DeviceID(),
			Repo:         repo,
			Branch:       "main",
			HeadCommit:   bRes.HeadCommit,
			CapsuleBytes: bRes.CapsuleBytes,
			Inline:       bRes.Inline,
			ChirpURL:     bRes.ChirpURL,
		}, nil
	}
	return b.pushDeviceSyncViaBbox(ctx, repo, start)
}

func (b *Broker) pushDeviceSyncViaBbox(ctx context.Context, repo string, start time.Time) (*DeviceSyncPushResult, error) {
	br, err := b.mem.DB().GetMemBranch(repo, "main")
	if err != nil || strings.TrimSpace(br.HeadCommit) == "" {
		return &DeviceSyncPushResult{ //nolint:nilerr // repo has no branch commits yet: skip push cleanly
			OK:       true,
			Skipped:  true,
			Reason:   "no commits yet",
			DeviceID: b.DeviceID(),
			Repo:     repo,
			Branch:   "main",
		}, nil
	}

	pushedHeads := map[string]string{}
	_, _ = b.mem.DB().GetJSON(deviceSyncPushedKVKey, &pushedHeads)
	baseCommit := strings.TrimSpace(pushedHeads[repo])
	if baseCommit != "" && strings.EqualFold(baseCommit, br.HeadCommit) {
		return &DeviceSyncPushResult{
			OK:         true,
			Skipped:    true,
			Reason:     "already pushed head commit",
			DeviceID:   b.DeviceID(),
			Repo:       repo,
			Branch:     "main",
			BaseCommit: baseCommit,
			HeadCommit: br.HeadCommit,
		}, nil
	}

	capRes, vaultBytes, baseCommit, err := b.exportDeviceSyncVaultDelta(ctx, repo, baseCommit)
	if err != nil {
		return nil, err
	}
	sum := sha256.Sum256(vaultBytes)
	shaHex := hex.EncodeToString(sum[:])

	w := b.mem.Chain().WalletInterface()
	selfPub := strings.ToLower(strings.TrimSpace(b.mem.Chain().IdentityPubHex()))
	hosts := b.disc.ActiveHosts()
	if len(hosts) == 0 {
		return nil, errors.New("market: no active LightBSV hub configured for device_sync")
	}
	normOffice := b.resolveSendBboxOffice(ctx, b.PrimaryBboxOffice(), hosts)
	topic, err := boxrec.Topic(normOffice)
	if err != nil {
		return nil, fmt.Errorf("market: invalid device_sync bbox office %q: %w", normOffice, err)
	}

	spec := bstack.BboxDeviceSyncSpec{
		DeviceID:       b.DeviceID(),
		Repo:           repo,
		GenesisShardID: br.GenesisShardID,
		Branch:         "main",
		BaseCommit:     baseCommit,
		HeadCommit:     br.HeadCommit,
		CapsuleSHA256:  shaHex,
		RelayHosts:     hosts,
		SeqCount:       capRes.CommitCount,
		RelaySecretHex: b.prepareRelaySecret(ctx, hosts),
	}
	inline, err := b.attachDeviceSyncPayload(ctx, hosts, vaultBytes, &spec)
	if err != nil {
		return nil, err
	}

	created := uint64(max(time.Now().Unix(), 1))
	expires := created + deviceSyncDefaultTTLSecs
	_, envCBOR, _, err := bstack.SealNativeBboxDeviceSync(ctx, w, normOffice, selfPub, spec, created, expires)
	if err != nil {
		return nil, fmt.Errorf("market: seal device_sync bbox envelope: %w", err)
	}
	if err := b.deliverSealedBboxEnvelope(ctx, sealedBboxDelivery{
		Hosts:            hosts,
		Office:           normOffice,
		Box:              bstack.BboxDeviceSyncBox,
		Topic:            topic,
		RecipientPub:     selfPub,
		EnvelopeCBOR:     envCBOR,
		RelaySecretHex:   spec.RelaySecretHex,
		ExpiresUnix:      expires,
		MintWallet:       w,
		UseWalletPostage: true,
		RecordMetrics:    true,
		Start:            start,
	}); err != nil {
		return nil, err
	}

	pushedHeads[repo] = br.HeadCommit
	_ = b.mem.DB().SetJSON(deviceSyncPushedKVKey, pushedHeads)
	return &DeviceSyncPushResult{
		OK:            true,
		Transport:     "bbox",
		DeviceID:      spec.DeviceID,
		Repo:          repo,
		Branch:        "main",
		BaseCommit:    baseCommit,
		HeadCommit:    br.HeadCommit,
		CapsuleBytes:  len(vaultBytes),
		CapsuleSHA256: shaHex,
		Inline:        inline,
		ChirpURL:      spec.CapsuleChirpURL,
	}, nil
}

func (b *Broker) exportDeviceSyncVaultDelta(ctx context.Context, repo, baseCommit string) (*memory.CapsuleExportResult, []byte, string, error) {
	capRes, _, vaultBytes, err := b.mem.ExportVaultCapsule(ctx, repo, "main", baseCommit)
	if err != nil && baseCommit != "" {
		baseCommit = ""
		capRes, _, vaultBytes, err = b.mem.ExportVaultCapsule(ctx, repo, "main", "")
	}
	if err != nil {
		return nil, nil, "", fmt.Errorf("market: export encrypted vault capsule for device_sync: %w", err)
	}
	return capRes, vaultBytes, baseCommit, nil
}

func (b *Broker) attachDeviceSyncPayload(ctx context.Context, hosts []string, vaultBytes []byte, spec *bstack.BboxDeviceSyncSpec) (bool, error) {
	if len(vaultBytes) <= bstack.MaxInlineDeviceSyncVaultBytes {
		spec.InlineVaultB64 = base64.StdEncoding.EncodeToString(vaultBytes)
		return true, nil
	}
	objs := b.mem.Objects()
	if objs == nil {
		return false, fmt.Errorf("market: encrypted vault delta (%d bytes) exceeds inline limit (%d bytes) and CHIRP store is unavailable", len(vaultBytes), bstack.MaxInlineDeviceSyncVaultBytes)
	}
	cURL, _, hashes, err := bstack.StoreChirpWithHashes(objs, vaultBytes)
	if err != nil {
		return false, err
	}
	if err := b.disc.UploadChirpObjects(ctx, hosts, objs, hashes); err != nil {
		return false, fmt.Errorf("market: upload encrypted device_sync CHIRP blob to Hub bstore: %w", err)
	}
	spec.CapsuleChirpURL = cURL
	return false, nil
}

func (b *Broker) recordSelfDeviceRosterEntry(deviceID, producerPub, stream string) {
	if b == nil || b.mem == nil || b.mem.DB() == nil || deviceID == "" || len(producerPub) != 66 {
		return
	}
	roster := map[string]SelfDeviceRosterEntry{}
	_, _ = b.mem.DB().GetJSON(selfDeviceRosterKVKey, &roster)
	roster[deviceID] = SelfDeviceRosterEntry{
		DeviceID:    deviceID,
		ProducerPub: strings.ToLower(strings.TrimSpace(producerPub)),
		BlogsStream: bstack.NormalizeBlogsStream(stream),
		UpdatedAt:   time.Now().Unix(),
	}
	_ = b.mem.DB().SetJSON(selfDeviceRosterKVKey, roster)
}

func (b *Broker) announceSelfDeviceStreamRoster(ctx context.Context, hosts []string, stream, producerPub string) {
	if b == nil || b.mem == nil || b.mem.DB() == nil || b.mem.Chain() == nil || len(hosts) == 0 {
		return
	}
	devID := b.DeviceID()
	annKey := devID + ":" + stream + ":" + producerPub
	announced := map[string]bool{}
	_, _ = b.mem.DB().GetJSON(selfDeviceAnnouncedKVKey, &announced)
	b.recordSelfDeviceRosterEntry(devID, producerPub, stream)
	if announced[annKey] {
		return
	}
	port := b.mem.Chain()
	w := port.WalletInterface()
	if w == nil {
		return
	}
	selfPub := strings.ToLower(strings.TrimSpace(port.IdentityPubHex()))
	normOffice := b.resolveSendBboxOffice(ctx, b.PrimaryBboxOffice(), hosts)
	topic, err := boxrec.Topic(normOffice)
	if err != nil {
		return
	}
	relaySecretHex := b.prepareRelaySecret(ctx, hosts)
	created := uint64(max(time.Now().Unix(), 1))
	expires := created + deviceSyncDefaultTTLSecs
	_, envCBOR, _, err := bstack.SealNativeBboxDeviceSync(ctx, w, normOffice, selfPub, bstack.BboxDeviceSyncSpec{
		DeviceID:       devID,
		ProducerPub:    producerPub,
		BlogsStream:    stream,
		RelayHosts:     hosts,
		RelaySecretHex: relaySecretHex,
	}, created, expires)
	if err != nil {
		return
	}
	if err := b.deliverSealedBboxEnvelope(ctx, sealedBboxDelivery{
		Hosts:            hosts,
		Office:           normOffice,
		Box:              bstack.BboxDeviceSyncBox,
		Topic:            topic,
		RecipientPub:     selfPub,
		EnvelopeCBOR:     envCBOR,
		RelaySecretHex:   relaySecretHex,
		ExpiresUnix:      expires,
		MintWallet:       w,
		UseWalletPostage: true,
		RecordMetrics:    true,
		Start:            time.Now(),
	}); err == nil {
		announced[annKey] = true
		_ = b.mem.DB().SetJSON(selfDeviceAnnouncedKVKey, announced)
	}
}

// PullDeviceSyncNow triggers an immediate synchronous catch-up pull across all active Hubs
// (draining both `bbox` envelopes/invites and LightBSV `blogs` subscriptions at 0 sats).
func (b *Broker) PullDeviceSyncNow(ctx context.Context) (*DeviceSyncPullResult, error) {
	if b == nil {
		return nil, errors.New("market: broker unavailable")
	}
	subResults, _ := b.SyncAllSubscriptionsNow(ctx, "")
	applied := map[string]string{}
	if b.mem != nil && b.mem.DB() != nil {
		_, _ = b.mem.DB().GetJSON(deviceSyncAppliedKVKey, &applied)
	}
	return &DeviceSyncPullResult{
		OK:            true,
		DeviceID:      b.DeviceID(),
		Polled:        true,
		AppliedHeads:  applied,
		Subscriptions: subResults,
	}, nil
}

func (b *Broker) hasSeenDeviceSyncTx(txid string) bool {
	if b == nil || b.mem == nil || b.mem.DB() == nil || txid == "" {
		return false
	}
	var seen map[string]int64
	_, _ = b.mem.DB().GetJSON(deviceSyncSeenTxsKVKey, &seen)
	return seen[txid] > 0
}

func (b *Broker) markSeenDeviceSyncTx(txid string, now int64) {
	if b == nil || b.mem == nil || b.mem.DB() == nil || txid == "" {
		return
	}
	var seen map[string]int64
	_, _ = b.mem.DB().GetJSON(deviceSyncSeenTxsKVKey, &seen)
	if seen == nil {
		seen = make(map[string]int64)
	}
	seen[txid] = now
	if len(seen) > maxSeenDeviceSyncTxs {
		trimSeenDeviceSyncTxs(seen, maxSeenDeviceSyncTxs/2)
	}
	_ = b.mem.DB().SetJSON(deviceSyncSeenTxsKVKey, seen)
}

func trimSeenDeviceSyncTxs(seen map[string]int64, keep int) {
	if len(seen) <= keep {
		return
	}
	type entry struct {
		txid string
		ts   int64
	}
	entries := make([]entry, 0, len(seen))
	for k, ts := range seen {
		entries = append(entries, entry{txid: k, ts: ts})
	}
	sort.Slice(entries, func(i, j int) bool {
		if entries[i].ts != entries[j].ts {
			return entries[i].ts < entries[j].ts
		}
		return entries[i].txid < entries[j].txid
	})
	evict := len(entries) - keep
	for i := 0; i < evict; i++ {
		delete(seen, entries[i].txid)
	}
}

// handleBboxDeviceSyncItem processes an incoming `device_sync` LightBSV `bbox` envelope:
//   - Strictly verifies `env.From == selfPub && env.To == selfPub` (rejecting any foreign sender!)
//   - Ignores self-echoes (`spec.DeviceID == b.DeviceID()`)
//   - Verifies SHA-256 and imports the CapsuleModeAEAD delta with LCA 3-way merge (`MergeStrategy: "auto"`)
//   - Leaves the envelope intact on the Hub (no destructive delete receipt) so N devices can all catch up.
func (b *Broker) handleBboxDeviceSyncItem(ctx context.Context, hubURL, normOffice string, it *reader.Item) error {
	if b == nil || b.mem == nil || it == nil || it.Envelope() == nil {
		return nil
	}
	if b.hasSeenDeviceSyncTx(it.Txid) {
		return nil
	}
	env := it.Envelope()
	decW, selfPubHex, _ := b.resolveLocalBboxDecrypter(env.To)
	if decW == nil {
		return nil
	}
	spec, _, err := bstack.OpenNativeBboxDeviceSyncEnvelope(ctx, decW, selfPubHex, env)
	if err != nil {
		// Malformed or unauthorized foreign sender (ErrUnauthorizedDeviceSyncSender): mark seen locally and drop.
		b.markSeenDeviceSyncTx(it.Txid, time.Now().Unix())
		return nil //nolint:nilerr // fail-closed drop of invalid/forged sync envelope
	}
	if spec.ProducerPub != "" && spec.BlogsStream != "" {
		b.recordSelfDeviceRosterEntry(spec.DeviceID, spec.ProducerPub, spec.BlogsStream)
	}
	if strings.EqualFold(spec.DeviceID, b.DeviceID()) || spec.IsRosterBeacon() {
		b.markSeenDeviceSyncTx(it.Txid, time.Now().Unix())
		return nil
	}

	vaultBytes, drop, err := b.resolveDeviceSyncPayload(ctx, hubURL, spec)
	if drop {
		b.markSeenDeviceSyncTx(it.Txid, time.Now().Unix())
		return nil
	}
	if err != nil {
		return err
	}

	// Bootstrap empty local repo directly (mergeIntoMain=false) so same-owner anchor batch numbers
	// (n=0, n=1, ...) stay unified across devices; use LCA 3-way merge (mergeIntoMain=true) when
	// local commits already exist on this device.
	mergeIntoMain := false
	if curBr, bErr := b.mem.DB().GetMemBranch(spec.Repo, spec.Branch); bErr == nil && strings.TrimSpace(curBr.HeadCommit) != "" {
		mergeIntoMain = true
	}
	impRes, err := b.mem.ImportCapsuleWithOpts(ctx, vaultBytes, "", spec.Repo, spec.Branch, mergeIntoMain, &memory.CapsuleImportOpts{
		MergeStrategy: "auto",
	})
	if err != nil {
		return fmt.Errorf("market: device_sync import %s: %w", spec.Repo, err)
	}

	b.recordDeviceSyncApplied(it.Txid, spec, hubURL, normOffice, impRes)
	return nil
}

func (b *Broker) resolveDeviceSyncPayload(ctx context.Context, hubURL string, spec bstack.BboxDeviceSyncSpec) ([]byte, bool, error) {
	var vaultBytes []byte
	switch {
	case spec.InlineVaultB64 != "":
		raw, dErr := base64.StdEncoding.DecodeString(spec.InlineVaultB64)
		if dErr != nil {
			return nil, true, nil //nolint:nilerr // malformed base64 inline capsule: drop permanently
		}
		vaultBytes = raw
	case spec.CapsuleChirpURL != "":
		if objs := b.mem.Objects(); objs != nil {
			if raw, rErr := bstack.ResolveChirp(objs, spec.CapsuleChirpURL); rErr == nil {
				vaultBytes = raw
			}
		}
		if len(vaultBytes) == 0 && b.disc != nil {
			hosts := append([]string(nil), spec.RelayHosts...)
			if hubURL != "" {
				hosts = append(hosts, hubURL)
			}
			if raw, fErr := b.disc.FetchRemoteChirpMulti(ctx, hosts, spec.CapsuleChirpURL); fErr == nil && len(raw) > 0 {
				vaultBytes = raw
			}
		}
	}
	if len(vaultBytes) == 0 {
		return nil, false, fmt.Errorf("market: device_sync %s#%s payload unavailable", spec.Repo, spec.HeadCommit)
	}
	gotSum := sha256.Sum256(vaultBytes)
	if !strings.EqualFold(hex.EncodeToString(gotSum[:]), spec.CapsuleSHA256) {
		return nil, true, nil
	}
	return vaultBytes, false, nil
}

func (b *Broker) recordDeviceSyncApplied(txid string, spec bstack.BboxDeviceSyncSpec, hubURL, normOffice string, impRes *memory.CapsuleImportResult) {
	b.markSeenDeviceSyncTx(txid, time.Now().Unix())
	applied := map[string]string{}
	_, _ = b.mem.DB().GetJSON(deviceSyncAppliedKVKey, &applied)
	applied[spec.Repo] = spec.HeadCommit
	_ = b.mem.DB().SetJSON(deviceSyncAppliedKVKey, applied)

	pushed := map[string]string{}
	_, _ = b.mem.DB().GetJSON(deviceSyncPushedKVKey, &pushed)
	if br, bErr := b.mem.DB().GetMemBranch(spec.Repo, spec.Branch); bErr == nil && br.HeadCommit != "" {
		pushed[spec.Repo] = br.HeadCommit
		_ = b.mem.DB().SetJSON(deviceSyncPushedKVKey, pushed)
	}
	b.notify("device_sync_applied", map[string]any{
		"deviceId":        spec.DeviceID,
		"repo":            spec.Repo,
		"headCommit":      spec.HeadCommit,
		"importedFrags":   impRes.ImportedFrags,
		"importedCommits": impRes.ImportedCommits,
		"hub":             hubURL,
		"office":          normOffice,
	})
}

func (b *Broker) shouldAutoPushShard(sh string) bool {
	if sh == "" || memory.IsSystemShard(sh) || strings.HasPrefix(sh, "code-") || strings.HasPrefix(sh, "repo-") {
		return false
	}
	if b.DeviceSyncEnabled() {
		return true
	}
	wSub, err := b.findWritableSubscription(sh)
	return err == nil && wSub != nil
}

func (b *Broker) flushAutoPushShards(ctx context.Context, pending map[string]struct{}) {
	for sh := range pending {
		if b.DeviceSyncEnabled() {
			_, _ = b.PushDeviceSyncDelta(ctx, sh)
		}
		if sub, sErr := b.findWritableSubscription(sh); sErr == nil && sub != nil {
			_, _ = b.PublishSubscriptionDelta(ctx, sub.SubID)
		}
	}
	clear(pending)
}

// runDeviceSyncAutoPushLoop listens on EventBus `shard:*` commits (0% idle CPU) and pushes
// encrypted incremental delta capsules when opt-in cross-machine sync (`NEKTAR_DEVICE_SYNC=1`
// or `nektar ops sync enable`) or a writable LightBSV subscription is active.
func (b *Broker) runDeviceSyncAutoPushLoop(ctx context.Context) {
	if b == nil || b.mem == nil || b.mem.EventBus() == nil {
		return
	}
	sub := b.mem.EventBus().Subscribe([]string{"shard:*"}, 64)
	if sub == nil {
		return
	}
	defer sub.Close()

	pending := map[string]struct{}{}
	timer := time.NewTimer(time.Hour)
	timer.Stop()
	defer timer.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case ev, ok := <-sub.Events():
			if !ok {
				return
			}
			sh := strings.TrimPrefix(ev.Topic, "shard:")
			if !b.shouldAutoPushShard(sh) {
				continue
			}
			pending[sh] = struct{}{}
			timer.Reset(5 * time.Second)
		case <-timer.C:
			if len(pending) > 0 {
				b.flushAutoPushShards(ctx, pending)
			}
		}
	}
}
