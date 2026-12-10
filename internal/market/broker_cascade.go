package market

import (
	"bytes"
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/lightwebinc/bbox/boxrec"
	"github.com/lightwebinc/bbox/reader"

	"github.com/kryptokrates/nektar/internal/bstack"
	"github.com/kryptokrates/nektar/internal/memory"
)

const (
	cascadeBboxDefaultTTLSeconds = 14 * 24 * 3600
	cascadeSeenBboxTxsKVKey      = "bbox_cascade_seen_txs_v1"
	maxSeenCascadeBboxTxs        = 2048
)

// DispatchCascadeNotice seals a cross-peer AORG `bbox` `"cascade"` notification (`HopDepth >= 1`)
// with the node's BRC-100 identity wallet (`env.From == capObj.OwnerPub`) and delivers it over
// LightBSV `tm_bbox_<office>`, persisting to durable `bbox_outbox_v1` if offline or awaiting block confirmation.
func (b *Broker) DispatchCascadeNotice(ctx context.Context, sub memory.CascadeSubscriber, spec bstack.BboxCascadeNoticeSpec) error {
	start := time.Now()
	if b == nil || b.disc == nil || b.mem == nil || b.mem.Chain() == nil || b.mem.Chain().WalletInterface() == nil {
		return errors.New("market: wallet or discovery unavailable for cascade bbox send")
	}
	w := b.mem.Chain().WalletInterface()
	fromPub := strings.ToLower(strings.TrimSpace(b.mem.Chain().IdentityPubHex()))
	toPub := strings.ToLower(strings.TrimSpace(sub.RecipientPub))
	if fromPub == "" || toPub == "" {
		return errors.New("market: sender or recipient identity pubkey missing for cascade bbox send")
	}

	fallbackHosts := append([]string(nil), sub.RelayHosts...)
	fallbackHosts = append(fallbackHosts, b.disc.ActiveHosts()...)
	hosts := b.peerBboxHosts(ctx, toPub, fallbackHosts)
	officePref := strings.TrimSpace(sub.BboxOffice)
	if officePref == "" {
		officePref = b.PrimaryBboxOffice()
	}
	normOffice := b.resolveSendBboxOffice(ctx, officePref, hosts)
	topic, err := boxrec.Topic(normOffice)
	if err != nil {
		return fmt.Errorf("market: invalid cascade bbox office %q: %w", normOffice, err)
	}

	created := uint64(max(time.Now().Unix(), 1))
	expires := created + cascadeBboxDefaultTTLSeconds
	spec.RelaySecretHex = b.prepareRelaySecret(ctx, hosts)
	_, envCBOR, _, err := bstack.SealNativeBboxCascadeNotice(ctx, w, normOffice, fromPub, toPub, spec, created, expires)
	if err != nil {
		return fmt.Errorf("market: seal cascade bbox notice: %w", err)
	}
	return b.deliverSealedBboxEnvelope(ctx, sealedBboxDelivery{
		Hosts:            hosts,
		Office:           normOffice,
		Box:              bstack.BboxCascadeBox,
		Topic:            topic,
		RecipientPub:     toPub,
		EnvelopeCBOR:     envCBOR,
		RelaySecretHex:   spec.RelaySecretHex,
		ExpiresUnix:      expires,
		MintWallet:       w,
		UseWalletPostage: true,
		RecordMetrics:    true,
		Start:            start,
	})
}

// SendCascadeSubscription sends an authenticated `bbox` `"cascade_sub"` watcher registration
// to upstreamPub over LightBSV `tm_bbox_<office>` when a foreign `.nkt` Capsule is imported.
func (b *Broker) SendCascadeSubscription(ctx context.Context, upstreamPub string, spec bstack.BboxCascadeSubSpec) error {
	start := time.Now()
	if b == nil || b.disc == nil || b.mem == nil || b.mem.Chain() == nil || b.mem.Chain().WalletInterface() == nil {
		return nil
	}
	w := b.mem.Chain().WalletInterface()
	fromPub := strings.ToLower(strings.TrimSpace(b.mem.Chain().IdentityPubHex()))
	toPub := strings.ToLower(strings.TrimSpace(upstreamPub))
	if fromPub == "" || toPub == "" || strings.EqualFold(fromPub, toPub) {
		return nil
	}
	activeHosts := b.disc.ActiveHosts()
	if len(spec.SubscriberHosts) == 0 {
		spec.SubscriberHosts = activeHosts
	}
	if strings.TrimSpace(spec.SubscriberOffice) == "" {
		spec.SubscriberOffice = b.PrimaryBboxOffice()
	}

	hosts := b.peerBboxHosts(ctx, toPub, activeHosts)
	normOffice := b.resolveSendBboxOffice(ctx, spec.SubscriberOffice, hosts)
	topic, err := boxrec.Topic(normOffice)
	if err != nil {
		return fmt.Errorf("market: invalid cascade_sub bbox office %q: %w", normOffice, err)
	}

	created := uint64(max(time.Now().Unix(), 1))
	expires := created + cascadeBboxDefaultTTLSeconds
	spec.RelaySecretHex = b.prepareRelaySecret(ctx, hosts)
	_, envCBOR, _, err := bstack.SealNativeBboxCascadeSub(ctx, w, normOffice, fromPub, toPub, spec, created, expires)
	if err != nil {
		return fmt.Errorf("market: seal cascade_sub bbox envelope: %w", err)
	}
	return b.deliverSealedBboxEnvelope(ctx, sealedBboxDelivery{
		Hosts:            hosts,
		Office:           normOffice,
		Box:              bstack.BboxCascadeSubBox,
		Topic:            topic,
		RecipientPub:     toPub,
		EnvelopeCBOR:     envCBOR,
		RelaySecretHex:   spec.RelaySecretHex,
		ExpiresUnix:      expires,
		MintWallet:       w,
		UseWalletPostage: true,
		RecordMetrics:    true,
		Start:            start,
	})
}

func (b *Broker) hasSeenCascadeBboxTxDurable(txid string) bool {
	txid = strings.ToLower(strings.TrimSpace(txid))
	if txid == "" || b == nil || b.mem == nil || b.mem.DB() == nil {
		return false
	}
	b.mu.RLock()
	defer b.mu.RUnlock()
	var seen map[string]int64
	if ok, err := b.mem.DB().GetJSON(cascadeSeenBboxTxsKVKey, &seen); err == nil && ok {
		_, exists := seen[txid]
		return exists
	}
	return false
}

func (b *Broker) markSeenCascadeBboxTxDurable(txid string, now int64) {
	txid = strings.ToLower(strings.TrimSpace(txid))
	if txid == "" || b == nil || b.mem == nil || b.mem.DB() == nil {
		return
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	var seen map[string]int64
	_, _ = b.mem.DB().GetJSON(cascadeSeenBboxTxsKVKey, &seen)
	if seen == nil {
		seen = make(map[string]int64)
	}
	if len(seen) >= maxSeenCascadeBboxTxs {
		for k := range seen {
			delete(seen, k)
			if len(seen) <= maxSeenCascadeBboxTxs*3/4 {
				break
			}
		}
	}
	seen[txid] = now
	_ = b.mem.DB().SetJSON(cascadeSeenBboxTxsKVKey, seen)
}

func (b *Broker) resolveLocalBboxDecrypter(toBytes []byte) (boxrec.Decrypter, string, bool) {
	if b == nil {
		return nil, "", false
	}
	if b.mem != nil && b.mem.Chain() != nil && b.mem.Chain().WalletInterface() != nil {
		idPub := strings.ToLower(strings.TrimSpace(b.mem.Chain().IdentityPubHex()))
		if raw, err := hex.DecodeString(idPub); err == nil && bytes.Equal(raw, toBytes) {
			return b.mem.Chain().WalletInterface(), idPub, true
		}
	}
	if b.engine != nil && b.engine.signer != nil {
		mPub := strings.ToLower(strings.TrimSpace(b.PubHex()))
		if raw, err := hex.DecodeString(mPub); err == nil && bytes.Equal(raw, toBytes) {
			if pw, pErr := b.engine.signer.ProtoWallet(); pErr == nil && pw != nil {
				return pw, mPub, false
			}
		}
	}
	return nil, "", false
}

func (b *Broker) handleBboxCascadeItem(ctx context.Context, hubURL, normOffice string, it *reader.Item) (bool, string, error) {
	if b == nil || b.mem == nil || it == nil || it.Envelope() == nil {
		return false, "", nil
	}
	if b.hasSeenCascadeBboxTxDurable(it.Txid) {
		return false, "", nil
	}
	env := it.Envelope()
	decW, toPubHex, isWalletKey := b.resolveLocalBboxDecrypter(env.To)
	if decW == nil {
		return isWalletKey, "", nil
	}
	spec, _, err := bstack.OpenNativeBboxCascadeEnvelope(ctx, decW, toPubHex, env)
	if err != nil {
		return isWalletKey, "", nil //nolint:nilerr // malformed or invalid signature: retire without retrying forever
	}
	fromPubHex := strings.ToLower(hex.EncodeToString(env.From))
	evs, applyErr := b.mem.ApplyRemoteCascadeNotice(ctx, fromPubHex, spec)
	if applyErr != nil {
		if errors.Is(applyErr, memory.ErrUnauthorizedCascadeSender) {
			return isWalletKey, "", nil // unpinned spoofer: drop permanently & retire carrier
		}
		return isWalletKey, spec.RelaySecretHex, applyErr
	}
	b.markSeenCascadeBboxTxDurable(it.Txid, time.Now().Unix())
	if len(evs) > 0 {
		b.notify("cascade_applied", map[string]any{
			"from":   fromPubHex,
			"hub":    hubURL,
			"office": normOffice,
			"count":  len(evs),
		})
	}
	return isWalletKey, spec.RelaySecretHex, nil
}

func (b *Broker) handleBboxCascadeSubItem(ctx context.Context, hubURL string, it *reader.Item) (bool, string, error) {
	if b == nil || b.mem == nil || it == nil || it.Envelope() == nil {
		return false, "", nil
	}
	if b.hasSeenCascadeBboxTxDurable(it.Txid) {
		return false, "", nil
	}
	env := it.Envelope()
	decW, toPubHex, isWalletKey := b.resolveLocalBboxDecrypter(env.To)
	if decW == nil {
		return isWalletKey, "", nil
	}
	subSpec, _, err := bstack.OpenNativeBboxCascadeSubEnvelope(ctx, decW, toPubHex, env)
	if err != nil {
		return isWalletKey, "", nil //nolint:nilerr // malformed or invalid subscription envelope: retire without retrying forever
	}
	fromPubHex := strings.ToLower(hex.EncodeToString(env.From))
	hosts := append([]string(nil), subSpec.SubscriberHosts...)
	if hubURL != "" {
		hosts = append(hosts, hubURL)
	}
	_, _ = b.mem.RegisterCascadeSubscriber(memory.CascadeSubscriber{
		Shard:          subSpec.UpstreamRepo,
		GenesisShardID: subSpec.GenesisShardID,
		RecipientPub:   fromPubHex,
		BboxOffice:     subSpec.SubscriberOffice,
		RelayHosts:     hosts,
		AllowTextSync:  subSpec.AllowTextSync,
		Source:         "bbox:cascade_sub",
	})
	b.markSeenCascadeBboxTxDurable(it.Txid, time.Now().Unix())
	return isWalletKey, subSpec.RelaySecretHex, nil
}
