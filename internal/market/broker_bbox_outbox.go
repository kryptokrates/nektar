package market

import (
	"context"
	"encoding/base64"
	"errors"
	"log"
	"strings"
	"time"

	sdkwallet "github.com/bsv-blockchain/go-sdk/wallet"
	"github.com/lightwebinc/bbox/boxrec"
)

const (
	bboxOutboxStoreKey = "bbox_outbox_v1"
	maxBboxOutboxItems = 256
)

type persistedBboxOutboxItem struct {
	ID               string   `json:"id"`
	Hosts            []string `json:"hosts"`
	Office           string   `json:"office"`
	Box              string   `json:"box"`
	RecipientPub     string   `json:"recipientPub"`
	EnvelopeB64      string   `json:"envelopeB64"`
	RelaySecretHex   string   `json:"relaySecretHex,omitempty"`
	ExpiresUnix      uint64   `json:"expiresUnix"`
	UseWalletPostage bool     `json:"useWalletPostage,omitempty"`
	CreatedAt        int64    `json:"createdAt"`
	Attempts         int      `json:"attempts"`
}

// PreflightNATDelivery verifies that a NAT buyer/caller has at least one reachable Hub host
// AND (on live networks) a proven mined `bb\x02` carrier funding tree BEFORE broadcasting
// BRC-29 payment satoshis (preventing stranded funds or false faults before 1st confirmation).
func (b *Broker) PreflightNATDelivery(hosts []string) error {
	return b.preflightNATDeliveryWithPostage(hosts, false)
}

// PreflightNATBoxDelivery verifies NAT `tm_bbox` reachability and proven wallet `bb\x02` postage
// BEFORE broadcasting a BRC-29 WASM Box payment to a NAT-only Box seller.
func (b *Broker) PreflightNATBoxDelivery(hosts []string) error {
	return b.preflightNATDeliveryWithPostage(hosts, true)
}

func (b *Broker) preflightNATDeliveryWithPostage(hosts []string, useWalletPostage bool) error {
	if b == nil || b.disc == nil {
		return errors.New("market: NAT delivery preflight failed: discovery service unavailable")
	}
	if len(hosts) == 0 {
		hosts = b.disc.ActiveHosts()
	}
	if len(hosts) == 0 {
		return errors.New("market: NAT delivery preflight failed: no reachable overlay hub configured (refusing to broadcast payment)")
	}
	if b.mem == nil || b.mem.Chain() == nil {
		return nil
	}
	netName := b.mem.Chain().Network()
	if netName != "main" && netName != "testnet" {
		return nil
	}
	pCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if cur, _ := b.snapshotBboxPostages(); cur == nil {
		b.WarmPostageTrees(pCtx)
	}
	postage := b.ensureBboxPostage()
	if useWalletPostage {
		if wp := b.ensureWalletBboxPostage(); wp != nil {
			postage = wp
		}
	}
	if !postage.HasProvenSlot(pCtx) {
		return ErrBboxTreeAwaitingBlock
	}
	return nil
}

// WarmPostageTrees eagerly pre-mints BOTH `nk\x02` (market) and `bb\x02` (bbox) carrier funding
// trees as soon as the node's wallet has >= 250 sats so first NAT purchases never hit a cold-tree delay.
func (b *Broker) WarmPostageTrees(ctx context.Context) {
	if b == nil || b.mem == nil || b.mem.Chain() == nil || b.disc == nil {
		return
	}
	if b.mem.Chain().BalanceSats() < 250 {
		return
	}
	wCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	if ct := b.disc.CarrierTree(b.engine.signer); ct != nil {
		if err := ct.WarmStock(wCtx); err != nil && wCtx.Err() == nil {
			log.Printf("market: eager warm nk\\x02 carrier tree: %v", err)
		}
	}
	if b.engine != nil && b.engine.signer != nil {
		if pw, err := b.engine.signer.ProtoWallet(); err == nil && pw != nil {
			if err := b.ensureBboxPostage().WarmStock(wCtx, pw); err != nil && wCtx.Err() == nil {
				log.Printf("market: eager warm bb\\x02 bbox postage tree: %v", err)
			}
		}
	}
	if w := b.mem.Chain().WalletInterface(); w != nil {
		salePostage, _ := b.snapshotBboxPostages()
		if wp := b.ensureWalletBboxPostage(); wp != nil && wp != salePostage {
			if err := wp.WarmStock(wCtx, w); err != nil && wCtx.Err() == nil {
				log.Printf("market: eager warm wallet bb\\x02 bbox postage tree: %v", err)
			}
		}
		if st, ok := b.hubSupportsBlogs(wCtx, b.disc.ActiveHosts()); ok {
			if prod, pErr := b.syncBlogsProducer(st); pErr == nil && prod != nil && prod.Postage() != nil {
				if err := prod.Postage().WarmStock(wCtx, w); err != nil && wCtx.Err() == nil {
					log.Printf("market: eager warm bl\\x02 blogs postage tree: %v", err)
				}
			}
		}
	}
}

// EnsureLivePostageSlots ensures `bb\x02` (both MarketSigner and Wallet postage) and `bl\x02` (`tm_log_*`)
// each hold at least `minSlots` block-confirmed BUMP carrier slots ready for live LightBSV Hub submission.
func (b *Broker) EnsureLivePostageSlots(ctx context.Context, minSlots uint32) (bboxReady, blogsReady bool) {
	if b == nil || b.mem == nil || b.mem.Chain() == nil {
		return false, false
	}
	var pw sdkwallet.Interface
	if b.engine != nil && b.engine.signer != nil {
		pw, _ = b.engine.signer.ProtoWallet()
	}
	_, saleOK := b.ensureBboxPostage().EnsureMinProvenSlots(ctx, pw, minSlots)
	walletOK := true
	w := b.mem.Chain().WalletInterface()
	if w != nil {
		if wp := b.ensureWalletBboxPostage(); wp != nil && wp != b.ensureBboxPostage() {
			_, walletOK = wp.EnsureMinProvenSlots(ctx, w, minSlots)
		}
	}
	bboxReady = saleOK && walletOK
	if b.disc == nil || w == nil {
		return bboxReady, false
	}
	st, ok := b.hubSupportsBlogs(ctx, b.disc.ActiveHosts())
	if !ok {
		return bboxReady, false
	}
	prod, err := b.syncBlogsProducer(st)
	if err != nil || prod == nil || prod.Postage() == nil {
		return bboxReady, false
	}
	if prod.Postage().HasReadySlot(ctx) {
		return bboxReady, true
	}
	// LightBSV `blogs` (logrec.Admit) accepts 0-conf SPV carrier batches natively; warm 1 tree if empty.
	_ = prod.Postage().WarmStock(ctx, w)
	blogsReady = prod.Postage().HasReadySlot(ctx)
	return bboxReady, blogsReady
}

func (b *Broker) enqueueBboxOutboxWithRelay(
	hosts []string,
	office, box, recipientPub string,
	envCBOR []byte,
	relaySecretHex string,
	expiresUnix uint64,
	useWalletPostage bool,
) {
	if b == nil || b.mem == nil || b.mem.DB() == nil || len(envCBOR) == 0 {
		return
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	var items []persistedBboxOutboxItem
	_, _ = b.mem.DB().GetJSON(bboxOutboxStoreKey, &items)
	now := time.Now().Unix()
	kept := make([]persistedBboxOutboxItem, 0, len(items)+1)
	for _, it := range items {
		if it.ExpiresUnix == 0 || int64(it.ExpiresUnix) > now {
			kept = append(kept, it)
		}
	}
	itemID, rErr := randNonceHex()
	if rErr != nil {
		log.Printf("market: bbox_outbox id generation failed: %v", rErr)
		return
	}
	kept = append(kept, persistedBboxOutboxItem{
		ID:               "bo-" + itemID,
		Hosts:            append([]string(nil), hosts...),
		Office:           office,
		Box:              box,
		RecipientPub:     strings.ToLower(strings.TrimSpace(recipientPub)),
		EnvelopeB64:      base64.StdEncoding.EncodeToString(envCBOR),
		RelaySecretHex:   strings.TrimSpace(relaySecretHex),
		ExpiresUnix:      expiresUnix,
		UseWalletPostage: useWalletPostage,
		CreatedAt:        now,
	})
	if len(kept) > maxBboxOutboxItems {
		kept = kept[len(kept)-maxBboxOutboxItems:]
	}
	if err := b.mem.DB().SetJSON(bboxOutboxStoreKey, kept); err != nil {
		log.Printf("market: persist bbox_outbox: %v", err)
	}
}

// DrainBboxOutbox retries any durable undelivered NAT envelopes persisted in SQLite `bbox_outbox_v1`
// over native LightBSV `tm_bbox_<office>` across block confirmations and restarts.
func (b *Broker) DrainBboxOutbox(ctx context.Context) int {
	if b == nil || b.mem == nil || b.mem.DB() == nil || b.disc == nil {
		return 0
	}
	b.mu.Lock()
	var items []persistedBboxOutboxItem
	_, _ = b.mem.DB().GetJSON(bboxOutboxStoreKey, &items)
	b.mu.Unlock()
	if len(items) == 0 {
		return 0
	}
	isLiveNet := false
	if b.mem.Chain() != nil {
		netName := b.mem.Chain().Network()
		isLiveNet = netName == "main" || netName == "testnet"
	}
	var protoWallet, nodeWallet = b.resolveOutboxMintWallets()
	now := time.Now().Unix()
	delivered := 0
	var remaining []persistedBboxOutboxItem
	for _, it := range items {
		if ctx.Err() != nil {
			remaining = append(remaining, it)
			continue
		}
		if it.ExpiresUnix > 0 && int64(it.ExpiresUnix) <= now {
			continue
		}
		envCBOR, dErr := base64.StdEncoding.DecodeString(it.EnvelopeB64)
		if dErr != nil || len(envCBOR) == 0 {
			continue
		}
		if isLiveNet {
			if it.UseWalletPostage {
				if wp := b.ensureWalletBboxPostage(); wp == nil || !wp.HasProvenSlot(ctx) {
					remaining = append(remaining, it)
					continue
				}
			} else if !b.ensureBboxPostage().HasProvenSlot(ctx) {
				remaining = append(remaining, it)
				continue
			}
		}
		hosts := it.Hosts
		if len(hosts) == 0 {
			hosts = b.disc.ActiveHosts()
		}
		sent := false
		outboxStart := time.Now()
		mintW := protoWallet
		if it.UseWalletPostage && nodeWallet != nil {
			mintW = nodeWallet
		}
		if mintW != nil {
			if topic, tErr := boxrec.Topic(it.Office); tErr == nil {
				var beef []byte
				var mErr error
				if it.UseWalletPostage {
					beef, mErr = b.mintWalletBboxCarrierBEEF(ctx, mintW, envCBOR)
				} else {
					beef, mErr = b.mintBboxCarrierBEEF(ctx, mintW, envCBOR)
				}
				if mErr == nil {
					relayHdr, rErr := b.fundRelayBountyHeader(ctx, hosts, beef, it.RelaySecretHex)
					if rErr == nil {
						subCtx := submitCtxWithRelayHeader(ctx, relayHdr)
						if n, sErr := b.disc.SubmitTopicBEEF(subCtx, "bbox:"+it.Box, hosts, beef, []string{topic}); sErr == nil && n > 0 {
							b.Telemetry().ObserveBBoxRelay(time.Since(outboxStart), "ok")
							sent = true
						}
					}
				}
			}
		}
		if sent {
			delivered++
			continue
		}
		b.Telemetry().ObserveBBoxRelay(time.Since(outboxStart), "failed")
		it.Attempts++
		remaining = append(remaining, it)
	}
	b.mu.Lock()
	if err := b.mem.DB().SetJSON(bboxOutboxStoreKey, remaining); err != nil {
		log.Printf("market: update bbox_outbox: %v", err)
	}
	b.mu.Unlock()
	return delivered
}

func (b *Broker) resolveOutboxMintWallets() (protoWallet, nodeWallet sdkwallet.Interface) {
	if b == nil {
		return nil, nil
	}
	if b.engine != nil && b.engine.signer != nil {
		protoWallet, _ = b.engine.signer.ProtoWallet()
	}
	if b.mem != nil && b.mem.Chain() != nil {
		nodeWallet = b.mem.Chain().WalletInterface()
	}
	return protoWallet, nodeWallet
}
