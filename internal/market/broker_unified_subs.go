package market

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/bsv-blockchain/go-sdk/chainhash"
	ec "github.com/bsv-blockchain/go-sdk/primitives/ec"
	"github.com/bsv-blockchain/go-sdk/script"
	"github.com/bsv-blockchain/go-sdk/transaction"
	sdkwallet "github.com/bsv-blockchain/go-sdk/wallet"
	"github.com/lightwebinc/bcommon/bwallet"

	"github.com/kryptokrates/nektar/internal/bstack"
	"github.com/kryptokrates/nektar/internal/core"
	"github.com/kryptokrates/nektar/internal/memory"
	"github.com/kryptokrates/nektar/internal/memrepo"
	"github.com/kryptokrates/nektar/internal/store"
	nwallet "github.com/kryptokrates/nektar/internal/wallet"
)

const (
	subLocalKeyringKVPrefix   = "sub_borg_keyring_v1:"
	subWriterCursorKVPrefix   = "sub_blogs_writer_cursor_v1:"
	subPushedHeadKVPrefix     = "sub_blogs_pushed_head_v1:"
	subPushedEpochKVPrefix    = "sub_blogs_pushed_epoch_v1:"
	selfDeviceBlogsPrivPrefix = "self_device_blogs_priv_v1:"
	blogsSyncStateKVPrefix    = "blogs_sync_state_v1:"
	blogsSyncPostagePrefix    = "blogs_sync_postage_v1:"
)

// UnifiedSubShareInput configures sharing a local Memory via a 1-way LightBSV `blogs`+`borg` subscription.
// When Mutual is true, Nektar ALSO sends a standard 0-sat 1-way `sub_request` asking PeerPub to share its own
// 1-way stream back (zero multi-writer mechanics; reciprocity is always two independent 1-way streams).
type UnifiedSubShareInput struct {
	Memory      string `json:"memory"`
	PeerPub     string `json:"peerPub"`
	Mutual      bool   `json:"mutual,omitempty"`
	PriceSats   uint64 `json:"priceSats,omitempty"`
	DurationSec int64  `json:"durationSec,omitempty"`
	PaymentTxID string `json:"paymentTxid,omitempty"`
	BlogsStream string `json:"blogsStream,omitempty"`
	BorgHall    string `json:"borgHall,omitempty"`
	SendBbox    bool   `json:"sendBbox,omitempty"`
}

// UnifiedSubShareResult summarizes a granted 1-way LightBSV subscription share + BRC-78 invite token.
type UnifiedSubShareResult struct {
	OK              bool   `json:"ok"`
	SubID           string `json:"subId"`
	Mode            string `json:"mode"`
	Memory          string `json:"memory"`
	PeerPub         string `json:"peerPub"`
	Role            string `json:"role"`
	BlogsStream     string `json:"blogsStream"`
	BorgGroup       string `json:"borgGroup"`
	FeedURL         string `json:"feedUrl"`
	Epoch           int64  `json:"epoch"`
	InviteToken     string `json:"inviteToken"`
	BboxSent        bool   `json:"bboxSent"`
	MutualRequested bool   `json:"mutualRequested,omitempty"`
	ExpiresAt       int64  `json:"expiresAt,omitempty"`
}

// UnifiedSubJoinInput configures joining a shared LightBSV subscription from an invite token.
type UnifiedSubJoinInput struct {
	InviteToken string `json:"inviteToken"`
	LocalMemory string `json:"localMemory,omitempty"`
}

// UnifiedSubPublishResult summarizes one encrypted delta published onto LightBSV `blogs` (+ optional `bstore` spill).
type UnifiedSubPublishResult struct {
	OK           bool   `json:"ok"`
	Skipped      bool   `json:"skipped,omitempty"`
	Reason       string `json:"reason,omitempty"`
	SubID        string `json:"subId,omitempty"`
	Mode         string `json:"mode"`
	Memory       string `json:"memory"`
	BlogsStream  string `json:"blogsStream"`
	Seq          uint64 `json:"seq,omitempty"`
	BorgGroup    string `json:"borgGroup,omitempty"`
	BorgEpoch    int64  `json:"borgEpoch,omitempty"`
	CapsuleBytes int    `json:"capsuleBytes"`
	Inline       bool   `json:"inline"`
	ChirpURL     string `json:"chirpUrl,omitempty"`
	HeadCommit   string `json:"headCommit,omitempty"`
}

// BlogsWriterCursor tracks per-(stream, producerPub) `blogs` sequence, commitment, and RFC-6962 anchor coverage.
type BlogsWriterCursor struct {
	LastSeq              uint64 `json:"lastSeq"`
	LastCommitHex        string `json:"lastCommitHex,omitempty"`
	LastVerifiedInterval uint64 `json:"lastVerifiedInterval,omitempty"`
	LastAnchoredSeq      uint64 `json:"lastAnchoredSeq,omitempty"`
	CompletenessState    string `json:"completenessState,omitempty"` // "empty" | "chain_contiguous" | "anchor_verified"
}

// UnifiedSubSyncResult summarizes one 0-sat pull + verify + LCA 3-way merge of a LightBSV subscription.
type UnifiedSubSyncResult struct {
	OK                   bool                         `json:"ok"`
	Error                string                       `json:"error,omitempty"`
	SubID                string                       `json:"subId"`
	Mode                 string                       `json:"mode"`
	Memory               string                       `json:"memory"`
	BlogsStream          string                       `json:"blogsStream"`
	BatchesFetched       int                          `json:"batchesFetched"`
	DeltasApplied        int                          `json:"deltasApplied"`
	ConflictsRecorded    int                          `json:"conflictsRecorded,omitempty"`
	RejectedUnauthorized int                          `json:"rejectedUnauthorized,omitempty"`
	RepairedSeqs         []uint64                     `json:"repairedSeqs,omitempty"`
	WithholdingHosts     []string                     `json:"withholdingHosts,omitempty"`
	LastBlogsSeq         int64                        `json:"lastBlogsSeq"`
	LastVerifiedInterval int64                        `json:"lastVerifiedInterval"`
	LastAnchoredSeq      int64                        `json:"lastAnchoredSeq,omitempty"`
	CompletenessState    string                       `json:"completenessState,omitempty"` // "empty" | "chain_contiguous" | "anchor_verified"
	WriterCursors        map[string]BlogsWriterCursor `json:"writerCursors,omitempty"`
}

// UnifiedSubRevokeResult summarizes revoking a subscriber/peer and rotating the BRC-369 epoch key.
type UnifiedSubRevokeResult struct {
	OK              bool   `json:"ok"`
	Memory          string `json:"memory"`
	BorgGroup       string `json:"borgGroup"`
	RevokedPeerPub  string `json:"revokedPeerPub"`
	NewEpoch        int64  `json:"newEpoch"`
	RekeyInvitesOut int    `json:"rekeyInvitesOut"`
}

func computeCompletenessState(lastSeq, lastAnchoredSeq uint64) string {
	if lastSeq == 0 {
		return "empty"
	}
	if lastAnchoredSeq >= lastSeq {
		return "anchor_verified"
	}
	return "chain_contiguous"
}

// subKeyringFallback stores BRC-42 self-encrypted BRC-369 epoch keys strictly when running an
// ad-hoc peer-to-peer subscription on a live network without a pre-minted on-chain borg hall.
type subKeyringFallback struct {
	GroupID      string            `json:"groupId"`
	Name         string            `json:"name"`
	CurrentEpoch int64             `json:"currentEpoch"`
	Members      map[string]string `json:"members"`
	Revoked      map[string]int64  `json:"revoked"`
	EpochKeysB64 map[int64]string  `json:"epochKeysB64"`
	EpochMembers map[int64][]string `json:"epochMembers"`
}

func safeInt64FromUint64(v uint64) int64 {
	if v > math.MaxInt64 {
		return math.MaxInt64
	}
	return int64(v)
}

func hasShareableDeletionCommit(commits []memrepo.CommitObject) bool {
	for _, c := range commits {
		m := strings.ToLower(strings.TrimSpace(c.Message))
		if strings.HasPrefix(m, "rm ") || strings.HasPrefix(m, "forget ") || strings.HasPrefix(m, "remove ") {
			return true
		}
	}
	return false
}

func (b *Broker) closeAllSyncBlogsProducers(ctx context.Context) {
	if b == nil {
		return
	}
	b.syncBlogsMu.Lock()
	prods := b.syncBlogsProducers
	b.syncBlogsProducers = nil
	b.syncBlogsMu.Unlock()
	for _, p := range prods {
		if p != nil {
			_ = p.Close(ctx)
		}
	}
}

func (b *Broker) resolveBlogsSyncStream(ctx context.Context, preferred string, hosts []string) string {
	if clean := strings.TrimSpace(preferred); clean != "" {
		return bstack.NormalizeBlogsStream(clean)
	}
	if b.disc != nil && len(hosts) > 0 {
		tCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
		topics := b.disc.CarriedTopicsWithPrefix(tCtx, hosts, bstack.BlogsTopicPrefix)
		cancel()
		for _, tp := range topics {
			if st := strings.TrimPrefix(strings.TrimSpace(tp), bstack.BlogsTopicPrefix); bstack.CheckBlogsStream(st) == nil {
				return st
			}
		}
	}
	return bstack.NormalizeBlogsStream("nektar")
}

func (b *Broker) hubSupportsBlogs(ctx context.Context, hosts []string) (string, bool) {
	if b.disc == nil || len(hosts) == 0 {
		return "", false
	}
	tCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
	topics := b.disc.CarriedTopicsWithPrefix(tCtx, hosts, bstack.BlogsTopicPrefix)
	cancel()
	for _, tp := range topics {
		if st := strings.TrimPrefix(strings.TrimSpace(tp), bstack.BlogsTopicPrefix); bstack.CheckBlogsStream(st) == nil {
			return st, true
		}
	}
	return "", false
}

func (b *Broker) submitBlogsTopicBEEF(ctx context.Context, hosts []string, topic string, beef []byte) error {
	if len(hosts) == 0 {
		return errors.New("market: no active LightBSV hub for blogs submit")
	}
	hc := b.httpClient
	if hc == nil {
		hc = &http.Client{Timeout: 10 * time.Second}
	}
	var lastErr error
	admitted := 0
	for _, host := range hosts {
		endpoint := strings.TrimRight(strings.TrimSpace(host), "/") + "/submit"
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(beef))
		if err != nil {
			lastErr = err
			continue
		}
		req.Header.Set("Content-Type", "application/octet-stream")
		req.Header.Set("X-Topics", `["`+topic+`"]`)
		resp, err := hc.Do(req)
		if err != nil {
			lastErr = err
			continue
		}
		rawBody, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		_ = resp.Body.Close()
		if resp.StatusCode >= 200 && resp.StatusCode < 300 {
			admitted++
			continue
		}
		lastErr = fmt.Errorf("hub %s /submit(%s) HTTP %d: %s", host, topic, resp.StatusCode, strings.TrimSpace(string(rawBody)))
	}
	if admitted == 0 {
		if lastErr != nil {
			return lastErr
		}
		return fmt.Errorf("market: no hub admitted %s", topic)
	}
	return nil
}

func (b *Broker) syncBlogsProducer(stream string) (*bstack.BlogsStreamProducer, error) {
	if b == nil || b.mem == nil || b.mem.Chain() == nil || b.mem.DB() == nil {
		return nil, errors.New("market: broker chain and store required for blogs sync")
	}
	port := b.mem.Chain()
	return b.syncBlogsProducerWithIdentity(stream, port.IdentityPubHex(), port.WalletInterface(), true)
}

func (b *Broker) selfDeviceBlogsProducer(ctx context.Context, stream string) (*bstack.BlogsStreamProducer, string, error) {
	devPub, devWal, err := b.selfDeviceBlogsWallet(ctx)
	if err != nil {
		return nil, "", err
	}
	prod, err := b.syncBlogsProducerWithIdentity(stream, devPub, devWal, false)
	if err != nil {
		return nil, "", err
	}
	return prod, devPub, nil
}

func (b *Broker) selfDeviceBlogsWallet(ctx context.Context) (string, sdkwallet.Interface, error) {
	if b == nil || b.mem == nil || b.mem.Chain() == nil || b.mem.Chain().WalletInterface() == nil || b.mem.DB() == nil {
		return "", nil, errors.New("market: broker wallet and store required for per-device blogs producer")
	}
	devID := b.DeviceID()
	kvKey := selfDeviceBlogsPrivPrefix + devID
	mainWal := b.mem.Chain().WalletInterface()
	var privBytes []byte
	var encB64 string
	if ok, err := b.mem.DB().GetJSON(kvKey, &encB64); err == nil && ok && encB64 != "" {
		if ct, dErr := base64.StdEncoding.DecodeString(encB64); dErr == nil {
			if dec, uErr := mainWal.Decrypt(ctx, sdkwallet.DecryptArgs{
				EncryptionArgs: sdkwallet.EncryptionArgs{
					ProtocolID:   bstack.BsecretSelfProtocol,
					KeyID:        "self-device-blogs:" + devID,
					Counterparty: sdkwallet.Counterparty{Type: sdkwallet.CounterpartyTypeSelf},
				},
				Ciphertext: ct,
			}, bstack.Originator); uErr == nil && len(dec.Plaintext) == 32 {
				privBytes = append([]byte(nil), dec.Plaintext...)
			}
		}
	}
	var priv *ec.PrivateKey
	if len(privBytes) == 32 {
		priv, _ = ec.PrivateKeyFromBytes(privBytes)
		core.ZeroBytes(privBytes)
	}
	if priv == nil {
		var err error
		priv, err = ec.NewPrivateKey()
		if err != nil {
			return "", nil, err
		}
		raw := priv.Serialize()
		enc, err := mainWal.Encrypt(ctx, sdkwallet.EncryptArgs{
			EncryptionArgs: sdkwallet.EncryptionArgs{
				ProtocolID:   bstack.BsecretSelfProtocol,
				KeyID:        "self-device-blogs:" + devID,
				Counterparty: sdkwallet.Counterparty{Type: sdkwallet.CounterpartyTypeSelf},
			},
			Plaintext: raw,
		}, bstack.Originator)
		core.ZeroBytes(raw)
		if err != nil {
			return "", nil, fmt.Errorf("market: seal per-device blogs producer key: %w", err)
		}
		_ = b.mem.DB().SetJSON(kvKey, base64.StdEncoding.EncodeToString(enc.Ciphertext))
	}
	pw, err := sdkwallet.NewProtoWallet(sdkwallet.ProtoWalletArgs{
		Type:       sdkwallet.ProtoWalletArgsTypePrivateKey,
		PrivateKey: priv,
	})
	if err != nil {
		return "", nil, err
	}
	return strings.ToLower(hex.EncodeToString(priv.PubKey().Compressed())), &bwallet.Embedded{ProtoWallet: pw}, nil
}

func (b *Broker) syncBlogsProducerWithIdentity(
	stream, producerPubHex string,
	producerWal sdkwallet.Interface,
	tagMainCarriersBasket bool,
) (*bstack.BlogsStreamProducer, error) {
	if b == nil || b.mem == nil || b.mem.Chain() == nil || b.mem.DB() == nil {
		return nil, errors.New("market: broker chain and store required for blogs sync")
	}
	norm := bstack.NormalizeBlogsStream(stream)
	pubLow := strings.ToLower(strings.TrimSpace(producerPubHex))
	cacheKey := norm + ":" + pubLow
	b.syncBlogsMu.Lock()
	defer b.syncBlogsMu.Unlock()
	if b.syncBlogsProducers == nil {
		b.syncBlogsProducers = make(map[string]*bstack.BlogsStreamProducer)
	}
	if existing := b.syncBlogsProducers[cacheKey]; existing != nil {
		return existing, nil
	}
	port := b.mem.Chain()
	db := b.mem.DB()
	stateKey := blogsSyncStateKVPrefix + cacheKey
	postageKey := blogsSyncPostagePrefix + cacheKey

	prod, err := bstack.NewBlogsStreamProducer(bstack.BlogsStreamConfig{
		Stream:         norm,
		IdentityPubHex: pubLow,
		Wallet:         producerWal,
		FundTree:       b.makeBlogsSyncFundTree(norm, tagMainCarriersBasket),
		SettleAnchor:   b.makeBlogsSyncSettleAnchor(),
		VerifyRoot: func(ctx context.Context, root *chainhash.Hash, height uint32) bool {
			if port.Tracker() == nil {
				return true
			}
			ok, vErr := port.Tracker().IsValidRootForHeight(ctx, root, height)
			return vErr == nil && ok
		},
		PublishTopic: func(ctx context.Context, topic string, beef []byte) error {
			return b.submitBlogsTopicBEEF(ctx, b.disc.ActiveHosts(), topic, beef)
		},
		LoadState: func() (bstack.PersistedBlogsStreamState, bool) {
			var st bstack.PersistedBlogsStreamState
			ok, lErr := db.GetJSON(stateKey, &st)
			return st, lErr == nil && ok
		},
		SaveState: func(st bstack.PersistedBlogsStreamState) error {
			return db.SetJSON(stateKey, st)
		},
		LoadPostage: func() (bstack.PersistedCarrierTrees, bool) {
			var p bstack.PersistedCarrierTrees
			ok, lErr := db.GetJSON(postageKey, &p)
			return p, lErr == nil && ok
		},
		SavePostage: func(p bstack.PersistedCarrierTrees) error {
			return db.SetJSON(postageKey, p)
		},
	})
	if err != nil {
		return nil, err
	}
	b.syncBlogsProducers[cacheKey] = prod
	return prod, nil
}

func (b *Broker) makeBlogsSyncFundTree(norm string, tagMainBasket bool) bstack.CarrierFundFunc {
	port := b.mem.Chain()
	return func(ctx context.Context, fundLock *script.Script, count int) (*transaction.Transaction, *transaction.MerklePath, uint32, error) {
		if count <= 0 {
			count = bstack.DefaultBlogsTreeWidth
		}
		outs := bstack.BuildCarrierTreeOutputs(fundLock, count, bstack.DefaultBlogsFundingSats)
		var spec *nwallet.OutputTagSpec
		if tagMainBasket {
			spec = &nwallet.OutputTagSpec{
				Basket:             nwallet.BasketCarriers,
				Tags:               []string{"blogs", "sync"},
				CustomInstructions: fmt.Sprintf(`{"v":1,"kind":"blogs-sync-slot","stream":%q,"width":%d}`, norm, count),
				ApplyToAll:         true,
			}
		}
		tx, _, feeSats, spendSats, fErr := port.BuildFundedTxWithBasket(ctx, outs, "nektar blogs sync funding tree", []string{"blogs", "sync"}, spec)
		if fErr != nil {
			return nil, nil, 0, fErr
		}
		if _, fErr = port.Broadcast(ctx, tx, feeSats, spendSats); fErr != nil {
			return nil, nil, 0, fErr
		}
		var mp *transaction.MerklePath
		var h uint32
		if tx.MerklePath != nil {
			mp = tx.MerklePath
			h = mp.BlockHeight
		}
		return tx, mp, h, nil
	}
}

func (b *Broker) makeBlogsSyncSettleAnchor() func(context.Context, *transaction.Transaction) (*transaction.MerklePath, uint32, error) {
	port := b.mem.Chain()
	return func(ctx context.Context, tx *transaction.Transaction) (*transaction.MerklePath, uint32, error) {
		var inSats, outSats uint64
		for _, in := range tx.Inputs {
			if src := in.SourceTxOutput(); src != nil {
				inSats += src.Satoshis
			}
		}
		for _, out := range tx.Outputs {
			if out != nil {
				outSats += out.Satoshis
			}
		}
		var feeSats uint64
		if inSats > outSats {
			feeSats = inSats - outSats
		}
		if _, bErr := port.Broadcast(ctx, tx, feeSats, inSats); bErr != nil {
			return nil, 0, bErr
		}
		if tx.MerklePath == nil {
			return nil, 0, errors.New("market: blogs interval anchor awaits mined MerklePath")
		}
		return tx.MerklePath, tx.MerklePath.BlockHeight, nil
	}
}

// FlushSubscriptionIntervalAnchor mines a 1-sat RFC 6962 `bla\x01` interval anchor for the node's
// pending `blogs` sync batches (checking both external subscription producer and per-device self producer).
func (b *Broker) FlushSubscriptionIntervalAnchor(ctx context.Context, stream string) (*bstack.BlogsAnchorResult, error) {
	hosts := b.disc.ActiveHosts()
	resolved := b.resolveBlogsSyncStream(ctx, stream, hosts)
	if selfProd, _, err := b.selfDeviceBlogsProducer(ctx, resolved); err == nil && selfProd != nil {
		if res, fErr := selfProd.FlushAnchor(ctx); fErr == nil && res != nil && res.Count > 0 {
			return res, nil
		}
	}
	prod, err := b.syncBlogsProducer(resolved)
	if err != nil {
		return nil, err
	}
	return prod.FlushAnchor(ctx)
}

// PublishSelfBlogsDelta exports an encrypted AEAD vault delta (`L80` included) for `repo`, seals it
// with BRC-42 `bsecret self` (zero plaintext metadata on Hub!), and publishes it as ONE `blb\x01`
// `blogs` batch (`<= 180 KiB` inline, `> 180 KiB` encrypted spill to `bstore` CHIRP).
func (b *Broker) PublishSelfBlogsDelta(ctx context.Context, repo, preferredStream string) (*UnifiedSubPublishResult, error) {
	if b == nil || b.mem == nil || b.disc == nil || b.mem.Chain() == nil || b.mem.Chain().WalletInterface() == nil {
		return nil, errors.New("market: broker, wallet, or discovery unavailable")
	}
	repo = strings.TrimSpace(repo)
	if repo == "" || memory.IsSystemShard(repo) {
		return nil, fmt.Errorf("market: invalid repo %q for self blogs sync", repo)
	}
	hosts := b.disc.ActiveHosts()
	if len(hosts) == 0 {
		return nil, errors.New("market: no active LightBSV hub configured")
	}
	stream := preferredStream
	if stream == "" {
		st, ok := b.hubSupportsBlogs(ctx, hosts)
		if !ok {
			return nil, errors.New("market: active hubs do not advertise a tm_log_* blogs stream")
		}
		stream = st
	}
	stream = bstack.NormalizeBlogsStream(stream)

	br, err := b.mem.DB().GetMemBranch(repo, "main")
	if err != nil || strings.TrimSpace(br.HeadCommit) == "" {
		return &UnifiedSubPublishResult{ //nolint:nilerr // no commits yet: skip cleanly
			OK:          true,
			Skipped:     true,
			Reason:      "no commits yet",
			Mode:        bstack.SyncModeSelf,
			Memory:      repo,
			BlogsStream: stream,
		}, nil
	}

	pushedHeads := map[string]string{}
	_, _ = b.mem.DB().GetJSON(deviceSyncPushedKVKey, &pushedHeads)
	baseCommit := strings.TrimSpace(pushedHeads[repo])
	if baseCommit != "" && strings.EqualFold(baseCommit, br.HeadCommit) {
		return &UnifiedSubPublishResult{
			OK:          true,
			Skipped:     true,
			Reason:      "already pushed head commit",
			Mode:        bstack.SyncModeSelf,
			Memory:      repo,
			BlogsStream: stream,
			HeadCommit:  br.HeadCommit,
		}, nil
	}

	_, vaultBytes, baseCommit, err := b.exportDeviceSyncVaultDelta(ctx, repo, baseCommit)
	if err != nil {
		return nil, err
	}
	sum := sha256.Sum256(vaultBytes)
	shaHex := hex.EncodeToString(sum[:])

	prod, devProducerPub, err := b.selfDeviceBlogsProducer(ctx, stream)
	if err != nil {
		return nil, err
	}
	selfPub := strings.ToLower(strings.TrimSpace(b.mem.Chain().IdentityPubHex()))
	entry := bstack.SyncStreamEntry{
		Mode:           bstack.SyncModeSelf,
		DeviceID:       b.DeviceID(),
		WriterPub:      devProducerPub,
		Repo:           repo,
		GenesisShardID: br.GenesisShardID,
		Branch:         "main",
		BaseCommit:     baseCommit,
		HeadCommit:     br.HeadCommit,
		CapsuleSHA256:  shaHex,
		RelayHosts:     hosts,
		CreatedAt:      time.Now().Unix(),
	}
	var inlinePayload []byte
	inline := len(vaultBytes) <= bstack.MaxInlineBlogsSyncVaultBytes
	if inline {
		inlinePayload = vaultBytes
	} else {
		cURL, cErr := b.uploadSyncChirpBlob(ctx, hosts, vaultBytes)
		if cErr != nil {
			return nil, cErr
		}
		entry.ChirpURL = cURL
	}

	wireLine, err := bstack.SealSyncStreamSelfLine(ctx, b.mem.Chain().WalletInterface(), entry, inlinePayload)
	if err != nil {
		return nil, err
	}
	batchRes, err := prod.AppendJSONLine(ctx, wireLine)
	if err != nil {
		return nil, err
	}
	b.announceSelfDeviceStreamRoster(ctx, hosts, stream, devProducerPub)
	pushedHeads[repo] = br.HeadCommit
	_ = b.mem.DB().SetJSON(deviceSyncPushedKVKey, pushedHeads)
	_ = b.ensureSelfBlogsSubscriptionRow(repo, stream, selfPub, safeInt64FromUint64(batchRes.Seq))

	return &UnifiedSubPublishResult{
		OK:           true,
		Mode:         bstack.SyncModeSelf,
		Memory:       repo,
		BlogsStream:  stream,
		Seq:          batchRes.Seq,
		CapsuleBytes: len(vaultBytes),
		Inline:       inline,
		ChirpURL:     entry.ChirpURL,
		HeadCommit:   br.HeadCommit,
	}, nil
}

func (b *Broker) ensureSelfBlogsSubscriptionRow(repo, stream, selfPub string, seq int64) error {
	subID := "self:" + stream
	return b.mem.DB().UpsertUnifiedSubscription(store.ShardSubscription{
		SubID:        subID,
		Role:         "self",
		Shard:        repo,
		TargetShard:  repo,
		BuyerPub:     selfPub,
		SellerPub:    selfPub,
		Active:       true,
		Mode:         bstack.SyncModeSelf,
		BlogsStream:  stream,
		LastBlogsSeq: seq,
		LastEventAt:  time.Now().Unix(),
	})
}

func (b *Broker) uploadSyncChirpBlob(ctx context.Context, hosts []string, encryptedBytes []byte) (string, error) {
	objs := b.mem.Objects()
	if objs == nil {
		return "", errors.New("market: CHIRP object store unavailable for >180 KiB sync spill")
	}
	cURL, _, hashes, err := bstack.StoreChirpWithHashes(objs, encryptedBytes)
	if err != nil {
		return "", err
	}
	if err := b.disc.UploadChirpObjects(ctx, hosts, objs, hashes); err != nil {
		return "", fmt.Errorf("market: upload encrypted CHIRP sync blob to Hub bstore: %w", err)
	}
	return cURL, nil
}

// PublishSubscriptionDelta publishes an incremental 1-way delta for the local node's owned
// `self` or `subscription` LightBSV stream matching `subIDOrRepo`.
func (b *Broker) PublishSubscriptionDelta(ctx context.Context, subIDOrRepo string) (*UnifiedSubPublishResult, error) {
	if b == nil || b.mem == nil || b.mem.DB() == nil || b.disc == nil {
		return nil, errors.New("market: broker unavailable for PublishSubscriptionDelta")
	}
	key := strings.TrimSpace(subIDOrRepo)
	if key == "" {
		return nil, errors.New("market: subId or memory name required")
	}
	sub, err := b.findWritableSubscription(key)
	if err != nil {
		return nil, err
	}
	if sub == nil {
		return b.PublishSelfBlogsDelta(ctx, key, "")
	}
	if sub.Mode == bstack.SyncModeSelf {
		return b.PublishSelfBlogsDelta(ctx, sub.Shard, sub.BlogsStream)
	}
	return b.publishBorgSubDelta(ctx, *sub)
}

func (b *Broker) findWritableSubscription(subIDOrRepo string) (*store.ShardSubscription, error) {
	selfPub := ""
	if b.mem != nil && b.mem.Chain() != nil {
		selfPub = strings.ToLower(strings.TrimSpace(b.mem.Chain().IdentityPubHex()))
	}
	if sub, err := b.mem.DB().GetShardSubscription(subIDOrRepo); err == nil && sub != nil && sub.Active && sub.BlogsStream != "" {
		if sub.Mode == bstack.SyncModeSelf || (sub.Role == "seller" && strings.EqualFold(sub.SellerPub, selfPub)) {
			return sub, nil
		}
	}
	subs, err := b.mem.DB().ListUnifiedLightBSVSubscriptions(time.Now().Unix())
	if err != nil {
		return nil, err
	}
	for i := range subs {
		s := subs[i]
		if s.Role == "seller" && strings.EqualFold(s.SellerPub, selfPub) &&
			s.Mode == bstack.SyncModeSubscription &&
			(strings.EqualFold(s.Shard, subIDOrRepo) || strings.EqualFold(s.TargetShard, subIDOrRepo)) {
			return &s, nil
		}
	}
	return nil, nil
}

func (b *Broker) publishBorgSubDelta(ctx context.Context, sub store.ShardSubscription) (*UnifiedSubPublishResult, error) {
	hosts := b.disc.ActiveHosts()
	if len(hosts) == 0 {
		return nil, errors.New("market: no active LightBSV hub for subscription publish")
	}
	selfPub := strings.ToLower(strings.TrimSpace(b.mem.Chain().IdentityPubHex()))
	epoch, epochSym, err := b.authorizeSubEpochKey(ctx, sub, selfPub, "write", 0)
	if err != nil {
		return nil, fmt.Errorf("market: unauthorized subscription write: %w", err)
	}
	defer core.Zero32Array(&epochSym)

	localRepo := strings.TrimSpace(sub.TargetShard)
	if localRepo == "" {
		localRepo = sub.Shard
	}
	br, err := b.mem.DB().GetMemBranch(localRepo, "main")
	if err != nil || strings.TrimSpace(br.HeadCommit) == "" {
		return &UnifiedSubPublishResult{ //nolint:nilerr // no commits yet: skip cleanly
			OK:          true,
			Skipped:     true,
			Reason:      "no commits yet",
			SubID:       sub.SubID,
			Mode:        sub.Mode,
			Memory:      localRepo,
			BlogsStream: sub.BlogsStream,
			BorgGroup:   sub.BorgGroup,
			BorgEpoch:   epoch,
		}, nil
	}

	pushKey := subPushedHeadKVPrefix + sub.BorgGroup + ":" + localRepo
	epochKey := subPushedEpochKVPrefix + sub.BorgGroup + ":" + localRepo
	var lastHead string
	var lastEpoch int64
	_, _ = b.mem.DB().GetJSON(pushKey, &lastHead)
	_, _ = b.mem.DB().GetJSON(epochKey, &lastEpoch)
	epochRotated := lastEpoch > 0 && lastEpoch != epoch

	if !epochRotated && lastHead != "" && strings.EqualFold(lastHead, br.HeadCommit) {
		return skippedSubPublishResult(sub, localRepo, br.HeadCommit, epoch, "already pushed head commit"), nil
	}

	// CRITICAL 3-TIER PRIVACY + EPOCH CHECKPOINT RULE:
	//   1. ExportShareableSubscriptionCapsule enforces MaxShareableCapsuleLevel = 19 (ONLY `Shareable` L0..19).
	//   2. Whenever `borg` rotates to a new Epoch E (`epochRotated`), the FIRST batch under Epoch E MUST be
	//      a full shareable checkpoint (`baseCommit = ""`) so late joiners at Epoch E bootstrap cleanly
	//      without needing Epoch E-1 keys!
	baseCommit := lastHead
	if epochRotated {
		baseCommit = ""
	}
	_, capObj, capBytes, err := b.mem.ExportShareableSubscriptionCapsule(ctx, localRepo, "main", baseCommit)
	if err != nil && baseCommit != "" {
		baseCommit = ""
		_, capObj, capBytes, err = b.mem.ExportShareableSubscriptionCapsule(ctx, localRepo, "main", "")
	}
	if err != nil {
		return nil, fmt.Errorf("market: export shareable subscription capsule: %w", err)
	}
	if !epochRotated && capObj != nil && len(capObj.Fragments) == 0 && !hasShareableDeletionCommit(capObj.Commits) {
		_ = b.mem.DB().SetJSON(pushKey, br.HeadCommit)
		_ = b.mem.DB().SetJSON(epochKey, epoch)
		return skippedSubPublishResult(sub, localRepo, br.HeadCommit, epoch, "no new local shareable commits"), nil
	}

	if epoch <= 0 {
		return nil, errors.New("market: invalid non-positive borg epoch")
	}
	entry := bstack.SyncStreamEntry{
		Mode:           sub.Mode,
		DeviceID:       b.DeviceID(),
		WriterPub:      selfPub,
		Repo:           sub.Shard,
		GenesisShardID: br.GenesisShardID,
		Branch:         "main",
		BaseCommit:     baseCommit,
		HeadCommit:     br.HeadCommit,
		BorgGroup:      sub.BorgGroup,
		BorgEpoch:      uint64(epoch),
		RelayHosts:     hosts,
		CreatedAt:      time.Now().Unix(),
	}
	inline, inlinePayload, err := b.attachBorgSubDeltaPayload(ctx, hosts, epoch, epochSym, capBytes, &entry)
	if err != nil {
		return nil, err
	}

	wireLine, err := bstack.SealSyncStreamBorgLine(sub.BorgGroup, epoch, epochSym, entry, inlinePayload)
	if err != nil {
		return nil, err
	}
	prod, err := b.syncBlogsProducer(sub.BlogsStream)
	if err != nil {
		return nil, err
	}
	batchRes, err := prod.AppendJSONLine(ctx, wireLine)
	if err != nil {
		return nil, err
	}
	_ = b.mem.DB().SetJSON(pushKey, br.HeadCommit)
	_ = b.mem.DB().SetJSON(epochKey, epoch)
	_ = b.mem.DB().UpdateSubscriptionSyncState(sub.SubID, safeInt64FromUint64(batchRes.Seq), 0, time.Now().Unix())
	return &UnifiedSubPublishResult{
		OK:           true,
		SubID:        sub.SubID,
		Mode:         sub.Mode,
		Memory:       localRepo,
		BlogsStream:  sub.BlogsStream,
		Seq:          batchRes.Seq,
		BorgGroup:    sub.BorgGroup,
		BorgEpoch:    epoch,
		CapsuleBytes: len(capBytes),
		Inline:       inline,
		ChirpURL:     entry.ChirpURL,
		HeadCommit:   br.HeadCommit,
	}, nil
}

func skippedSubPublishResult(sub store.ShardSubscription, localRepo, headCommit string, epoch int64, reason string) *UnifiedSubPublishResult {
	return &UnifiedSubPublishResult{
		OK:          true,
		Skipped:     true,
		Reason:      reason,
		SubID:       sub.SubID,
		Mode:        sub.Mode,
		Memory:      localRepo,
		BlogsStream: sub.BlogsStream,
		BorgGroup:   sub.BorgGroup,
		BorgEpoch:   epoch,
		HeadCommit:  headCommit,
	}
}

func (b *Broker) attachBorgSubDeltaPayload(
	ctx context.Context,
	hosts []string,
	epoch int64,
	epochSym [32]byte,
	capBytes []byte,
	entry *bstack.SyncStreamEntry,
) (bool, []byte, error) {
	if len(capBytes) <= bstack.MaxInlineBlogsSyncVaultBytes {
		sum := sha256.Sum256(capBytes)
		entry.CapsuleSHA256 = hex.EncodeToString(sum[:])
		return true, capBytes, nil
	}
	sealedChirp, err := bstack.SealChirpBlobForEpoch(epoch, epochSym, capBytes)
	if err != nil {
		return false, nil, err
	}
	sum := sha256.Sum256(sealedChirp)
	entry.CapsuleSHA256 = hex.EncodeToString(sum[:])
	cURL, err := b.uploadSyncChirpBlob(ctx, hosts, sealedChirp)
	if err != nil {
		return false, nil, err
	}
	entry.ChirpURL = cURL
	return false, nil, nil
}

// SyncSubscriptionNow pulls numbered `blogs` batches at 0 sats across all active Hubs, enforces
// sequence continuity / RFC 6962 completeness + `borg` writer authorization, decrypts deltas,
// runs LCA 3-way merge (recording RefinementContradicts on same-line conflicts), and emits EventBus updates.
func (b *Broker) SyncSubscriptionNow(ctx context.Context, subID string) (*UnifiedSubSyncResult, error) {
	if b == nil || b.mem == nil || b.mem.DB() == nil || b.disc == nil {
		return nil, errors.New("market: broker unavailable for SyncSubscriptionNow")
	}
	sub, err := b.mem.DB().GetShardSubscription(strings.TrimSpace(subID))
	if err != nil {
		return nil, err
	}
	if sub == nil || strings.TrimSpace(sub.BlogsStream) == "" {
		return nil, fmt.Errorf("market: LightBSV subscription %q not found", subID)
	}
	return b.syncOneLightBSVSubscription(ctx, *sub)
}

// SyncAllSubscriptionsNow pulls all active `self`, `one_way`, and `reciprocal` LightBSV subscriptions
// (plus any pending `bbox` invites/handshakes) at 0 sats.
func (b *Broker) SyncAllSubscriptionsNow(ctx context.Context, memoryFilter string) ([]UnifiedSubSyncResult, error) {
	if b == nil || b.mem == nil || b.mem.DB() == nil {
		return nil, errors.New("market: broker unavailable")
	}
	// First drain any incoming `sub_invite` / `sub_request` / fallback `device_sync` bbox envelopes!
	_ = b.drainBboxHostsWithMode(ctx, true)

	subs, err := b.mem.DB().ListUnifiedLightBSVSubscriptions(time.Now().Unix())
	if err != nil {
		return nil, err
	}
	filter := strings.TrimSpace(memoryFilter)
	var results []UnifiedSubSyncResult
	seenSelfStream := map[string]bool{}
	for _, sub := range subs {
		if sub.Role == "subscriber" {
			continue // seller-side per-buyer expiry tracking row; synced via seller's own subscription row
		}
		if filter != "" && !strings.EqualFold(sub.Shard, filter) && !strings.EqualFold(sub.TargetShard, filter) {
			continue
		}
		if sub.Mode == bstack.SyncModeSelf {
			seenSelfStream[sub.BlogsStream] = true
		}
		res, sErr := b.syncOneLightBSVSubscription(ctx, sub)
		if res != nil {
			results = append(results, *res)
		}
		if sErr != nil && len(results) == 0 {
			return results, sErr
		}
	}
	// Even on a brand-new Device B with zero local `shard_subscriptions` rows yet, discover the Hub's
	// `tm_log_*` stream and pull same-wallet `self` batches automatically!
	if b.disc != nil && b.mem.Chain() != nil {
		hosts := b.disc.ActiveHosts()
		if st, ok := b.hubSupportsBlogs(ctx, hosts); ok && !seenSelfStream[st] {
			selfPub := strings.ToLower(strings.TrimSpace(b.mem.Chain().IdentityPubHex()))
			autoSub := store.ShardSubscription{
				SubID:       "self:" + st,
				Role:        "self",
				Shard:       filter,
				TargetShard: filter,
				BuyerPub:    selfPub,
				SellerPub:   selfPub,
				Active:      true,
				Mode:        bstack.SyncModeSelf,
				BlogsStream: st,
			}
			if res, sErr := b.syncOneLightBSVSubscription(ctx, autoSub); sErr == nil && res != nil && (res.BatchesFetched > 0 || res.DeltasApplied > 0) {
				results = append(results, *res)
			}
		}
	}
	return results, nil
}

func (b *Broker) syncOneLightBSVSubscription(ctx context.Context, sub store.ShardSubscription) (*UnifiedSubSyncResult, error) {
	hosts := b.disc.ActiveHosts()
	res := &UnifiedSubSyncResult{
		OK:                   true,
		SubID:                sub.SubID,
		Mode:                 sub.Mode,
		Memory:               sub.TargetShard,
		BlogsStream:          sub.BlogsStream,
		LastBlogsSeq:         sub.LastBlogsSeq,
		LastVerifiedInterval: sub.LastVerifiedInterval,
		CompletenessState:    "empty",
		WriterCursors:        map[string]BlogsWriterCursor{},
	}
	if res.Memory == "" {
		res.Memory = sub.Shard
	}
	if len(hosts) == 0 {
		return res, nil
	}
	selfPub := strings.ToLower(strings.TrimSpace(b.mem.Chain().IdentityPubHex()))
	writers := b.resolveSubscriptionWriters(sub, selfPub)
	var firstErr error
	allAnchorVerified := len(writers) > 0
	anyConsumed := false
	for _, writerPub := range writers {
		if err := b.syncWriterStream(ctx, hosts, sub, selfPub, writerPub, res); err != nil && firstErr == nil {
			firstErr = err
		}
		if wc, ok := res.WriterCursors[writerPub]; ok && wc.LastSeq > 0 {
			anyConsumed = true
			if wc.CompletenessState != "anchor_verified" {
				allAnchorVerified = false
			}
		}
	}
	if anyConsumed {
		if allAnchorVerified {
			res.CompletenessState = "anchor_verified"
		} else {
			res.CompletenessState = "chain_contiguous"
		}
	}
	if firstErr != nil {
		res.OK = false
		res.Error = firstErr.Error()
	}
	if sub.SubID != "" && (res.LastBlogsSeq > sub.LastBlogsSeq || res.LastVerifiedInterval > sub.LastVerifiedInterval) {
		_ = b.mem.DB().UpdateSubscriptionSyncState(sub.SubID, res.LastBlogsSeq, res.LastVerifiedInterval, time.Now().Unix())
	}
	return res, firstErr
}

// resolveSubscriptionWriters returns per-device single-writer `blogs` producer pubkeys from the
// encrypted self-device roster for `self` mode, or the sole writer `sub.SellerPub` for 1-way subscriptions.
func (b *Broker) resolveSubscriptionWriters(sub store.ShardSubscription, selfPub string) []string {
	if sub.Mode == bstack.SyncModeSelf {
		roster := map[string]SelfDeviceRosterEntry{}
		if b.mem != nil && b.mem.DB() != nil {
			_, _ = b.mem.DB().GetJSON(selfDeviceRosterKVKey, &roster)
		}
		myDev := b.DeviceID()
		seen := map[string]bool{}
		var out []string
		for devID, entry := range roster {
			if strings.EqualFold(devID, myDev) || len(entry.ProducerPub) != 66 || seen[entry.ProducerPub] {
				continue
			}
			if sub.BlogsStream != "" && entry.BlogsStream != "" && !strings.EqualFold(entry.BlogsStream, sub.BlogsStream) {
				continue
			}
			seen[entry.ProducerPub] = true
			out = append(out, entry.ProducerPub)
		}
		slices.Sort(out)
		return out
	}
	writer := strings.ToLower(strings.TrimSpace(sub.SellerPub))
	if len(writer) != 66 {
		writer = strings.ToLower(strings.TrimSpace(sub.BorgOrgPub))
	}
	if len(writer) != 66 || writer == selfPub {
		return nil
	}
	return []string{writer}
}

func (b *Broker) syncWriterStream(
	ctx context.Context,
	hosts []string,
	sub store.ShardSubscription,
	selfPub, writerPub string,
	res *UnifiedSubSyncResult,
) error {
	cur := b.loadSubWriterCursor(sub.SubID, sub.BlogsStream, writerPub)
	var prev [32]byte
	if dec, err := hex.DecodeString(cur.LastCommitHex); err == nil && len(dec) == 32 {
		copy(prev[:], dec)
	}
	readOpts := bstack.BlogsSyncReadOpts{
		HTTPClient:   b.httpClient,
		Tracker:      b.mem.Chain().Tracker(),
		Hosts:        hosts,
		Stream:       sub.BlogsStream,
		ProducerHex:  writerPub,
		AfterSeq:     cur.LastSeq,
		ExpectedPrev: prev,
		MaxBatches:   64,
	}
	rep, err := bstack.FetchBlogsSyncBatchesMultiHost(ctx, readOpts)
	if rep != nil {
		res.RepairedSeqs = append(res.RepairedSeqs, rep.RepairedSeqs...)
		res.WithholdingHosts = append(res.WithholdingHosts, rep.WithholdingHosts...)
		res.BatchesFetched += len(rep.Batches)
	}
	if err != nil {
		return err
	}
	if rep == nil || len(rep.Batches) == 0 {
		cur.CompletenessState = computeCompletenessState(cur.LastSeq, cur.LastAnchoredSeq)
		res.WriterCursors[writerPub] = cur
		return nil
	}

	applyCtx := syncBatchApplyCtx{
		hosts:     hosts,
		sub:       sub,
		selfPub:   selfPub,
		writerPub: writerPub,
		res:       res,
	}
	var firstApplyErr error
	for _, batch := range rep.Batches {
		if aErr := b.applyVerifiedBlogsBatch(ctx, applyCtx, batch); aErr != nil {
			if firstApplyErr == nil {
				firstApplyErr = aErr
			}
			// Fail closed on decryption/authorization errors without advancing past unapplied batches!
			return firstApplyErr
		}
		cur.LastSeq = batch.Seq
		cur.LastCommitHex = hex.EncodeToString(batch.Commitment[:])
		if s := safeInt64FromUint64(batch.Seq); s > res.LastBlogsSeq {
			res.LastBlogsSeq = s
		}
	}
	// RFC 6962 interval completeness check: marks anchor_verified ONLY up to anc.First+anc.Count-1!
	nextInterval := cur.LastVerifiedInterval + 1
	if anc, _, vErr := bstack.VerifyBlogsIntervalCompleteness(ctx, readOpts, nextInterval, rep.Batches); vErr == nil && anc != nil {
		cur.LastVerifiedInterval = anc.Interval
		if anc.Count > 0 {
			endSeq := anc.First + anc.Count - 1
			if endSeq > cur.LastAnchoredSeq {
				cur.LastAnchoredSeq = endSeq
			}
		}
		if iv := safeInt64FromUint64(anc.Interval); iv > res.LastVerifiedInterval {
			res.LastVerifiedInterval = iv
		}
		if aSeq := safeInt64FromUint64(cur.LastAnchoredSeq); aSeq > res.LastAnchoredSeq {
			res.LastAnchoredSeq = aSeq
		}
	}
	cur.CompletenessState = computeCompletenessState(cur.LastSeq, cur.LastAnchoredSeq)
	res.WriterCursors[writerPub] = cur
	b.saveSubWriterCursor(sub.SubID, sub.BlogsStream, writerPub, cur)
	return nil
}

type syncBatchApplyCtx struct {
	hosts     []string
	sub       store.ShardSubscription
	selfPub   string
	writerPub string
	res       *UnifiedSubSyncResult
}

func (b *Broker) applyVerifiedBlogsBatch(ctx context.Context, ac syncBatchApplyCtx, batch *bstack.VerifiedBlogsBatch) error {
	for _, line := range batch.Lines {
		entry, capBytes, skip, err := b.openSyncWireLine(ctx, ac, line)
		if skip {
			continue
		}
		if err != nil {
			return err
		}
		if err := b.importSyncedDelta(ctx, ac.sub, entry, capBytes, batch.SourceHost, ac.res); err != nil {
			return err
		}
	}
	return nil
}

func (b *Broker) openSyncWireLine(ctx context.Context, ac syncBatchApplyCtx, line *bstack.SyncStreamWireLine) (*bstack.SyncStreamEntry, []byte, bool, error) {
	if ac.sub.Mode == bstack.SyncModeSelf {
		if line.Enc != bstack.SyncEncBsecretSelf {
			return nil, nil, true, nil
		}
		entry, payload, err := bstack.OpenSyncStreamSelfLine(ctx, b.mem.Chain().WalletInterface(), line)
		if err != nil {
			ac.res.RejectedUnauthorized++
			return nil, nil, false, err
		}
		if strings.EqualFold(entry.DeviceID, b.DeviceID()) {
			return nil, nil, true, nil
		}
		capBytes, err := b.resolveSyncedCapsuleBytes(ctx, ac.hosts, entry, payload, [32]byte{}, false)
		return entry, capBytes, false, err
	}

	// 1-way subscription: match borg GroupTag (skip unrelated lines on shared Hub stream).
	if line.Enc != bstack.SyncEncBorgEpoch || !strings.EqualFold(line.GroupTag, bstack.SyncGroupTag(ac.sub.BorgGroup)) {
		return nil, nil, true, nil
	}
	// Late joiners who subscribed at Epoch E > 1 skip pre-join Epoch < E batches cleanly and bootstrap
	// from Epoch E's full shareable checkpoint, while revoked subscribers (who hold Epoch E-1 and hit Epoch E >= minEp) fail closed!
	if minEp := b.minKnownSubEpoch(ctx, ac.sub); minEp > 1 && line.Epoch > 0 && line.Epoch < minEp {
		return nil, nil, true, nil
	}
	// Fail-closed: verify BOTH writerPub holds "write" permission AND local subscriber holds epoch key!
	if _, _, wErr := b.authorizeSubEpochKey(ctx, ac.sub, ac.writerPub, "write", line.Epoch); wErr != nil {
		ac.res.RejectedUnauthorized++
		return nil, nil, false, fmt.Errorf("%w: writer %s rejected for group %s epoch %d: %w", bstack.ErrBlogsSyncUnauthorized, shortPub(ac.writerPub), ac.sub.BorgGroup, line.Epoch, wErr)
	}
	_, epochSym, rErr := b.authorizeSubEpochKey(ctx, ac.sub, ac.selfPub, "read", line.Epoch)
	if rErr != nil {
		ac.res.RejectedUnauthorized++
		return nil, nil, false, fmt.Errorf("%w: subscriber lacks key for group %s epoch %d: %w", bstack.ErrBlogsSyncUnauthorized, ac.sub.BorgGroup, line.Epoch, rErr)
	}
	defer core.Zero32Array(&epochSym)

	entry, payload, err := bstack.OpenSyncStreamBorgLine(line, ac.sub.BorgGroup, epochSym)
	if err != nil {
		ac.res.RejectedUnauthorized++
		return nil, nil, false, err
	}
	if !strings.EqualFold(entry.WriterPub, ac.writerPub) {
		ac.res.RejectedUnauthorized++
		return nil, nil, false, fmt.Errorf("%w: inner writerPub %s != carrier producer %s", bstack.ErrBlogsSyncUnauthorized, entry.WriterPub, ac.writerPub)
	}
	if strings.EqualFold(entry.DeviceID, b.DeviceID()) && strings.EqualFold(entry.WriterPub, ac.selfPub) {
		return nil, nil, true, nil
	}
	capBytes, err := b.resolveSyncedCapsuleBytes(ctx, ac.hosts, entry, payload, epochSym, true)
	return entry, capBytes, false, err
}

func (b *Broker) resolveSyncedCapsuleBytes(
	ctx context.Context,
	hosts []string,
	entry *bstack.SyncStreamEntry,
	inlinePayload []byte,
	epochSym [32]byte,
	borgEncryptedChirp bool,
) ([]byte, error) {
	if len(inlinePayload) > 0 {
		sum := sha256.Sum256(inlinePayload)
		if !strings.EqualFold(hex.EncodeToString(sum[:]), entry.CapsuleSHA256) {
			return nil, errors.New("market: synced inline capsule SHA-256 mismatch")
		}
		return inlinePayload, nil
	}
	if strings.TrimSpace(entry.ChirpURL) == "" {
		return nil, errors.New("market: synced entry has neither inline payload nor chirpUrl")
	}
	allHosts := append([]string(nil), entry.RelayHosts...)
	allHosts = append(allHosts, hosts...)
	raw, err := b.disc.FetchRemoteChirpMulti(ctx, allHosts, entry.ChirpURL)
	if err != nil || len(raw) == 0 {
		if objs := b.mem.Objects(); objs != nil {
			raw, err = bstack.ResolveChirp(objs, entry.ChirpURL)
		}
	}
	if err != nil || len(raw) == 0 {
		return nil, fmt.Errorf("market: fetch synced CHIRP blob %s: %w", entry.ChirpURL, err)
	}
	sum := sha256.Sum256(raw)
	if !strings.EqualFold(hex.EncodeToString(sum[:]), entry.CapsuleSHA256) {
		return nil, errors.New("market: synced CHIRP blob SHA-256 mismatch")
	}
	if borgEncryptedChirp {
		return bstack.OpenChirpBlobWithEpoch(raw, safeInt64FromUint64(entry.BorgEpoch), epochSym)
	}
	return raw, nil
}

func (b *Broker) importSyncedDelta(
	ctx context.Context,
	sub store.ShardSubscription,
	entry *bstack.SyncStreamEntry,
	capBytes []byte,
	sourceHost string,
	res *UnifiedSubSyncResult,
) error {
	targetRepo := strings.TrimSpace(sub.TargetShard)
	if targetRepo == "" || sub.Mode == bstack.SyncModeSelf {
		targetRepo = entry.Repo
	}
	branch := strings.TrimSpace(entry.Branch)
	if branch == "" {
		branch = "main"
	}
	prevHead := ""
	mergeIntoMain := false
	if curBr, bErr := b.mem.DB().GetMemBranch(targetRepo, branch); bErr == nil && strings.TrimSpace(curBr.HeadCommit) != "" {
		prevHead = strings.TrimSpace(curBr.HeadCommit)
		mergeIntoMain = true
	}
	impRes, err := b.mem.ImportCapsuleWithOpts(ctx, capBytes, "", targetRepo, branch, mergeIntoMain, &memory.CapsuleImportOpts{
		MergeStrategy: "auto",
	})
	if err != nil {
		return fmt.Errorf("market: import synced delta %s: %w", targetRepo, err)
	}
	res.DeltasApplied++
	if len(impRes.MergeConflicts) > 0 {
		res.ConflictsRecorded += b.recordSyncMergeConflicts(ctx, targetRepo, entry, impRes)
	}
	if sub.Mode == bstack.SyncModeSelf {
		applied := map[string]string{}
		_, _ = b.mem.DB().GetJSON(deviceSyncAppliedKVKey, &applied)
		applied[targetRepo] = entry.HeadCommit
		_ = b.mem.DB().SetJSON(deviceSyncAppliedKVKey, applied)
		pushed := map[string]string{}
		_, _ = b.mem.DB().GetJSON(deviceSyncPushedKVKey, &pushed)
		if br, bErr := b.mem.DB().GetMemBranch(targetRepo, branch); bErr == nil && br.HeadCommit != "" {
			pushed[targetRepo] = br.HeadCommit
			_ = b.mem.DB().SetJSON(deviceSyncPushedKVKey, pushed)
		}
	} else if len(impRes.MergeConflicts) == 0 && b.mem.Chain() != nil {
		// In symmetric 1-way N-org meshes (`Org A <-> Org B <-> Org C`), if this org has ALREADY pushed all
		// of its own local commits (`lastOwnPush == prevHead`), advance our outbound push watermark past the
		// merge commit so pulling a peer's delta never triggers an echo re-broadcast!
		selfPub := strings.ToLower(strings.TrimSpace(b.mem.Chain().IdentityPubHex()))
		ownKey := subPushedHeadKVPrefix + deterministicSubGroupID(selfPub, targetRepo) + ":" + targetRepo
		var lastOwnPush string
		_, _ = b.mem.DB().GetJSON(ownKey, &lastOwnPush)
		if lastOwnPush != "" && strings.EqualFold(lastOwnPush, prevHead) {
			if br, bErr := b.mem.DB().GetMemBranch(targetRepo, branch); bErr == nil && br.HeadCommit != "" {
				_ = b.mem.DB().SetJSON(ownKey, br.HeadCommit)
			}
		}
	}
	b.notify("subscription_synced", map[string]any{
		"subId":           sub.SubID,
		"mode":            sub.Mode,
		"repo":            targetRepo,
		"writerPub":       entry.WriterPub,
		"headCommit":      entry.HeadCommit,
		"importedFrags":   impRes.ImportedFrags,
		"importedCommits": impRes.ImportedCommits,
		"conflicts":       len(impRes.MergeConflicts),
		"hub":             sourceHost,
	})
	return nil
}

func (b *Broker) recordSyncMergeConflicts(
	ctx context.Context,
	targetRepo string,
	entry *bstack.SyncStreamEntry,
	impRes *memory.CapsuleImportResult,
) int {
	recorded := 0
	for _, c := range impRes.MergeConflicts {
		localSeq, localText, peerText := b.resolveConflictTextsForPath(targetRepo, c.Path)
		oursText := strings.TrimSpace(c.OursText)
		if oursText == "" {
			oursText = localText
		}
		theirsText := strings.TrimSpace(c.TheirsText)
		if theirsText == "" {
			theirsText = peerText
		}
		var refs []core.RefinementEdge
		if localSeq > 0 {
			refs = []core.RefinementEdge{{
				Kind:        core.RefinementContradicts,
				TargetShard: targetRepo,
				TargetSeq:   localSeq,
			}}
		}
		text := fmt.Sprintf("Peer sync conflict on %s (from %s): peer=%q | local=%q", c.Path, shortPub(entry.WriterPub), theirsText, oursText)
		if _, err := b.mem.Remember(ctx, memory.RememberInput{
			Shard:   targetRepo,
			Path:    c.Path + ".__conflict_" + shortPub(entry.WriterPub),
			Class:   "sync-conflict",
			Source:  "device:" + entry.DeviceID,
			Level:   25,
			Text:    text,
			Refines: refs,
			Extra: map[string]string{
				"conflict_path":     c.Path,
				"conflict_peer":     entry.WriterPub,
				"quarantine_branch": impRes.QuarantineBranch,
			},
		}); err == nil {
			recorded++
		}
	}
	return recorded
}

func (b *Broker) resolveConflictTextsForPath(shard, path string) (localSeq int64, localText, peerText string) {
	frags, err := b.mem.DB().ListFragments(shard)
	if err != nil {
		return 0, "", ""
	}
	var bestPeerSeq int64
	for _, f := range frags {
		if f.Forgotten || f.Path != path || strings.HasPrefix(f.Class, "sync-conflict") {
			continue
		}
		txt := strings.TrimSpace(string(f.Data))
		if txt == "" {
			if preview, ok := b.mem.OpenLocalFragmentPreview(context.Background(), f); ok {
				txt = strings.TrimSpace(preview)
			}
		}
		if f.Tainted {
			if f.Seq > bestPeerSeq {
				bestPeerSeq = f.Seq
				peerText = txt
			}
			continue
		}
		if f.Seq > localSeq {
			localSeq = f.Seq
			localText = txt
		}
	}
	return localSeq, localText, peerText
}

func (b *Broker) loadSubWriterCursor(subID, stream, writerPub string) BlogsWriterCursor {
	var cur BlogsWriterCursor
	if b == nil || b.mem == nil || b.mem.DB() == nil {
		return cur
	}
	key := subWriterCursorKVPrefix + subID + ":" + bstack.NormalizeBlogsStream(stream) + ":" + strings.ToLower(strings.TrimSpace(writerPub))
	_, _ = b.mem.DB().GetJSON(key, &cur)
	cur.CompletenessState = computeCompletenessState(cur.LastSeq, cur.LastAnchoredSeq)
	return cur
}

func (b *Broker) saveSubWriterCursor(subID, stream, writerPub string, cur BlogsWriterCursor) {
	if b == nil || b.mem == nil || b.mem.DB() == nil {
		return
	}
	cur.CompletenessState = computeCompletenessState(cur.LastSeq, cur.LastAnchoredSeq)
	key := subWriterCursorKVPrefix + subID + ":" + bstack.NormalizeBlogsStream(stream) + ":" + strings.ToLower(strings.TrimSpace(writerPub))
	_ = b.mem.DB().SetJSON(key, cur)
}

func (b *Broker) minKnownSubEpoch(ctx context.Context, sub store.ShardSubscription) int64 {
	if minEp := minPositiveEpochKey(b.groupEpochMembers(sub.BorgGroup)); minEp > 0 {
		return minEp
	}
	kr, ok, err := b.loadFallbackKeyring(ctx, sub.BorgGroup)
	if err != nil || !ok || kr == nil {
		return 0
	}
	return minPositiveEpochKey(kr.EpochKeysB64)
}

func (b *Broker) groupEpochMembers(groupID string) map[int64][]string {
	if b == nil || b.mem == nil || b.mem.Groups() == nil {
		return nil
	}
	g, ok := b.mem.Groups().GetGroup(groupID)
	if !ok || g == nil {
		return nil
	}
	return g.EpochMembers
}

func minPositiveEpochKey[V any](m map[int64]V) int64 {
	var minEp int64
	for ep := range m {
		if ep > 0 && (minEp == 0 || ep < minEp) {
			minEp = ep
		}
	}
	return minEp
}

func (b *Broker) loadFallbackKeyring(ctx context.Context, groupID string) (*subKeyringFallback, bool, error) {
	var rawB64 string
	ok, err := b.mem.DB().GetJSON(subLocalKeyringKVPrefix+groupID, &rawB64)
	if err != nil || !ok || rawB64 == "" {
		return nil, false, err
	}
	ct, err := base64.StdEncoding.DecodeString(rawB64)
	if err != nil {
		return nil, false, err
	}
	dec, err := b.mem.Chain().WalletInterface().Decrypt(ctx, sdkwallet.DecryptArgs{
		EncryptionArgs: sdkwallet.EncryptionArgs{
			ProtocolID:   bstack.BsecretSelfProtocol,
			KeyID:        "sub-keyring:" + groupID,
			Counterparty: sdkwallet.Counterparty{Type: sdkwallet.CounterpartyTypeSelf},
		},
		Ciphertext: ct,
	}, bstack.Originator)
	if err != nil {
		return nil, false, err
	}
	defer core.ZeroBytes(dec.Plaintext)
	var kr subKeyringFallback
	if err := json.Unmarshal(dec.Plaintext, &kr); err != nil {
		return nil, false, err
	}
	return &kr, true, nil
}

func (b *Broker) saveFallbackKeyring(ctx context.Context, kr *subKeyringFallback) error {
	raw, err := json.Marshal(kr)
	if err != nil {
		return err
	}
	defer core.ZeroBytes(raw)
	enc, err := b.mem.Chain().WalletInterface().Encrypt(ctx, sdkwallet.EncryptArgs{
		EncryptionArgs: sdkwallet.EncryptionArgs{
			ProtocolID:   bstack.BsecretSelfProtocol,
			KeyID:        "sub-keyring:" + kr.GroupID,
			Counterparty: sdkwallet.Counterparty{Type: sdkwallet.CounterpartyTypeSelf},
		},
		Plaintext: raw,
	}, bstack.Originator)
	if err != nil {
		return err
	}
	return b.mem.DB().SetJSON(subLocalKeyringKVPrefix+kr.GroupID, base64.StdEncoding.EncodeToString(enc.Ciphertext))
}

func (b *Broker) tryAuthorizeFromGroupRegistry(ctx context.Context, sub store.ShardSubscription, pubHex, permission string, epoch int64) (int64, [32]byte, bool, error) {
	if b.mem.Groups() == nil {
		return 0, [32]byte{}, false, nil
	}
	sym, _, err := b.mem.Groups().AuthorizeEpochKey(ctx, sub.BorgGroup, pubHex, permission, epoch)
	if err == nil {
		ep := epoch
		if ep <= 0 {
			if g, ok := b.mem.Groups().GetGroup(sub.BorgGroup); ok {
				ep = g.CurrentEpoch
			}
		}
		return ep, sym, true, nil
	}
	if errors.Is(err, bstack.ErrBorgOnChainRequired) && sub.BorgHall == "" {
		return 0, [32]byte{}, false, nil
	}
	return 0, [32]byte{}, true, err
}

func (b *Broker) authorizeSubEpochKey(
	ctx context.Context,
	sub store.ShardSubscription,
	pubHex, permission string,
	epoch int64,
) (int64, [32]byte, error) {
	pubHex = strings.ToLower(strings.TrimSpace(pubHex))
	if sub.BorgHall != "" && sub.BorgOrgPub != "" && b.mem.Groups() != nil {
		_, _ = b.mem.Groups().BindBorgHall(sub.BorgGroup, bstack.BorgHallBinding{
			Hall:       sub.BorgHall,
			OrgPubHex:  sub.BorgOrgPub,
			Hosts:      b.disc.ActiveHosts(),
			Headers:    b.mem.Chain().Tracker(),
			Wallet:     b.mem.Chain().WalletInterface(),
			HTTPClient: b.httpClient,
		})
	}
	if ep, sym, handled, err := b.tryAuthorizeFromGroupRegistry(ctx, sub, pubHex, permission, epoch); handled {
		return ep, sym, err
	}
	kr, ok, err := b.loadFallbackKeyring(ctx, sub.BorgGroup)
	if err != nil || !ok {
		return 0, [32]byte{}, fmt.Errorf("borg: unknown group %q", sub.BorgGroup)
	}
	role, active := kr.Members[pubHex]
	if !active || kr.Revoked[pubHex] > 0 {
		return 0, [32]byte{}, fmt.Errorf("borg: %s is not an active member of %q", pubHex, sub.BorgGroup)
	}
	if permission == "write" && role != "owner" && role != "writer" {
		return 0, [32]byte{}, fmt.Errorf("borg: %s role %q lacks write permission", pubHex, role)
	}
	ep := epoch
	if ep <= 0 {
		ep = kr.CurrentEpoch
	}
	if !slices.Contains(kr.EpochMembers[ep], pubHex) {
		return 0, [32]byte{}, fmt.Errorf("borg: %s not authorized for epoch %d", pubHex, ep)
	}
	rawKey, err := base64.StdEncoding.DecodeString(kr.EpochKeysB64[ep])
	if err != nil || len(rawKey) != 32 {
		return 0, [32]byte{}, fmt.Errorf("borg: missing key for epoch %d", ep)
	}
	var sym [32]byte
	copy(sym[:], rawKey)
	return ep, sym, nil
}
