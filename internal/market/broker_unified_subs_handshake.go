package market

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"log"
	"slices"
	"strings"
	"time"

	"github.com/lightwebinc/bbox/boxrec"
	"github.com/lightwebinc/bbox/reader"

	"github.com/kryptokrates/nektar/internal/bstack"
	"github.com/kryptokrates/nektar/internal/core"
	"github.com/kryptokrates/nektar/internal/memory"
	"github.com/kryptokrates/nektar/internal/store"
	nwallet "github.com/kryptokrates/nektar/internal/wallet"
)

// BboxPaidSubRequest configures a Buyer-side NAT-proof 1-way subscription request over LightBSV `bbox`
// (works 100% behind NAT with zero Seller public URL; packs BRC-29 payment when PriceSats > 0).
type BboxPaidSubRequest struct {
	SellerPub   string
	Shard       string
	LocalMemory string
	PriceSats   uint64
	DurationSec int64
	Office      string
	WaitTimeout time.Duration
}

// BboxPaidSubResult summarizes a completed NAT-proof `bbox` subscription purchase/request.
type BboxPaidSubResult struct {
	OK          bool                     `json:"ok"`
	RequestID   string                   `json:"requestId"`
	PaymentTxID string                   `json:"paymentTxid,omitempty"`
	PaidSats    uint64                   `json:"paidSats,omitempty"`
	Subscription *store.ShardSubscription `json:"subscription,omitempty"`
}

func deterministicSubGroupID(ownerPub, shard string) string {
	h := sha256.Sum256([]byte("nektar:sub:group:v1:" + strings.ToLower(strings.TrimSpace(ownerPub)) + ":" + strings.TrimSpace(shard)))
	return "subgrp-" + hex.EncodeToString(h[:12])
}

func deterministicSubID(ownerPub, shard, peerPub string) string {
	h := sha256.Sum256([]byte("nektar:sub:id:v1:" + strings.ToLower(strings.TrimSpace(ownerPub)) + ":" + strings.TrimSpace(shard) + ":" + strings.ToLower(strings.TrimSpace(peerPub))))
	return "sub-" + hex.EncodeToString(h[:12])
}

// ShareMemorySubscription creates/updates the Memory's 1-way `borg` group, enrolls `PeerPub` as `"reader"`,
// persists the unified 1-way LightBSV subscription rows, seals a BRC-78 `sub_invite` token strictly for
// `PeerPub`, delivers it over Hub `bbox` when available, and optionally sends a reverse 1-way `sub_request` when `Mutual == true`.
func (b *Broker) ShareMemorySubscription(ctx context.Context, in UnifiedSubShareInput) (*UnifiedSubShareResult, error) {
	if b == nil || b.mem == nil || b.mem.DB() == nil || b.mem.Chain() == nil || b.mem.Chain().WalletInterface() == nil {
		return nil, errors.New("market: broker, wallet, and store required for subscription share")
	}
	shard := strings.TrimSpace(in.Memory)
	if shard == "" || memory.IsSystemShard(shard) {
		return nil, fmt.Errorf("market: invalid memory %q to share", shard)
	}
	peerPub := strings.ToLower(strings.TrimSpace(in.PeerPub))
	if _, _, err := core.ParseStrictCompressedPubKey(peerPub); err != nil {
		return nil, fmt.Errorf("market: invalid peerPub: %w", err)
	}
	selfPub := strings.ToLower(strings.TrimSpace(b.mem.Chain().IdentityPubHex()))
	mode := bstack.SyncModeSubscription
	role := "reader"
	hosts := b.activeHostsOrNil()
	stream := b.resolveBlogsSyncStream(ctx, in.BlogsStream, hosts)
	groupID := deterministicSubGroupID(selfPub, shard)
	feedURI := bstack.FormatLightBSVFeedURI(stream, selfPub, groupID)

	epoch, epochSym, err := b.enrollSubBorgMember(ctx, subBorgEnrollSpec{
		groupID:  groupID,
		shard:    shard,
		ownerPub: selfPub,
		peerPub:  peerPub,
		role:     role,
		borgHall: in.BorgHall,
	})
	if err != nil {
		return nil, err
	}
	defer core.Zero32Array(&epochSym)

	var expiresAt int64
	if in.DurationSec > 0 {
		expiresAt = time.Now().Unix() + in.DurationSec
	}
	peerSubID := deterministicSubID(selfPub, shard, peerPub)
	ownerSubID := deterministicSubID(selfPub, shard, selfPub)
	now := time.Now().Unix()
	if err := b.persistSharedSubscriptionRows(subPersistRowsArgs{
		ownerSubID:  ownerSubID,
		peerSubID:   peerSubID,
		shard:       shard,
		selfPub:     selfPub,
		peerPub:     peerPub,
		feedURI:     feedURI,
		mode:        mode,
		stream:      stream,
		borgHall:    strings.TrimSpace(in.BorgHall),
		groupID:     groupID,
		priceSats:   in.PriceSats,
		paymentTxID: strings.TrimSpace(in.PaymentTxID),
		now:         now,
		expiresAt:   expiresAt,
	}); err != nil {
		return nil, err
	}

	inv := bstack.BboxSubInviteSpec{
		SubID:       peerSubID,
		Mode:        mode,
		Shard:       shard,
		OwnerPub:    selfPub,
		BlogsStream: stream,
		BorgHall:    strings.TrimSpace(in.BorgHall),
		BorgGroup:   groupID,
		BorgOrgPub:  selfPub,
		Role:        role,
		Epoch:       epoch,
		EpochKeyB64: base64.StdEncoding.EncodeToString(epochSym[:]),
		RelayHosts:  hosts,
		PriceSats:   in.PriceSats,
		PaymentTxID: strings.TrimSpace(in.PaymentTxID),
		ExpiresAt:   expiresAt,
	}
	tokenB64, bboxSent, err := b.sealAndMaybeSendSubInvite(ctx, hosts, peerPub, inv, in.SendBbox)
	if err != nil {
		return nil, err
	}
	mutualSent := false
	if in.Mutual && len(hosts) > 0 && peerPub != selfPub {
		if _, mErr := b.RequestPaidSubscriptionOverBbox(ctx, BboxPaidSubRequest{
			SellerPub:   peerPub,
			Shard:       shard,
			LocalMemory: shard,
			PriceSats:   0,
		}); mErr == nil {
			mutualSent = true
		}
	}
	return &UnifiedSubShareResult{
		OK:              true,
		SubID:           peerSubID,
		Mode:            mode,
		Memory:          shard,
		PeerPub:         peerPub,
		Role:            role,
		BlogsStream:     stream,
		BorgGroup:       groupID,
		FeedURL:         feedURI,
		Epoch:           epoch,
		InviteToken:     tokenB64,
		BboxSent:        bboxSent,
		MutualRequested: mutualSent,
		ExpiresAt:       expiresAt,
	}, nil
}

type subPersistRowsArgs struct {
	ownerSubID  string
	peerSubID   string
	shard       string
	selfPub     string
	peerPub     string
	feedURI     string
	mode        string
	stream      string
	borgHall    string
	groupID     string
	priceSats   uint64
	paymentTxID string
	now         int64
	expiresAt   int64
}

func (b *Broker) persistSharedSubscriptionRows(a subPersistRowsArgs) error {
	// 1. Persist owner's 1-way seller stream row so PublishSubscriptionDelta works automatically.
	if err := b.mem.DB().UpsertUnifiedSubscription(store.ShardSubscription{
		SubID:       a.ownerSubID,
		Role:        "seller",
		Shard:       a.shard,
		TargetShard: a.shard,
		BuyerPub:    a.selfPub,
		SellerPub:   a.selfPub,
		PriceSats:   a.priceSats,
		StartedAt:   a.now,
		ExpiresAt:   0,
		Active:      true,
		FeedURL:     a.feedURI,
		Mode:        a.mode,
		BlogsStream: a.stream,
		BorgHall:    a.borgHall,
		BorgGroup:   a.groupID,
		BorgOrgPub:  a.selfPub,
	}); err != nil {
		return err
	}
	// 2. Persist per-subscriber tracking row so ExpirySweep & RevokeSubscriptionPeer track every subscriber individually.
	return b.mem.DB().UpsertUnifiedSubscription(store.ShardSubscription{
		SubID:       a.peerSubID,
		Role:        "subscriber",
		Shard:       a.shard,
		TargetShard: a.shard,
		BuyerPub:    a.peerPub,
		SellerPub:   a.selfPub,
		PriceSats:   a.priceSats,
		PaymentTxID: a.paymentTxID,
		StartedAt:   a.now,
		ExpiresAt:   a.expiresAt,
		Active:      true,
		FeedURL:     a.feedURI,
		Mode:        a.mode,
		BlogsStream: a.stream,
		BorgHall:    a.borgHall,
		BorgGroup:   a.groupID,
		BorgOrgPub:  a.selfPub,
	})
}

// JoinMemorySubscription opens a sealed `sub_invite` token, installs the BRC-369 `borg` epoch key &
// member roles, persists the unified LightBSV subscription, and performs an immediate 0-sat catch-up pull.
func (b *Broker) JoinMemorySubscription(ctx context.Context, in UnifiedSubJoinInput) (*store.ShardSubscription, error) {
	if b == nil || b.mem == nil || b.mem.Chain() == nil || b.mem.Chain().WalletInterface() == nil {
		return nil, errors.New("market: broker and wallet required to join subscription")
	}
	rawCBOR, err := base64.StdEncoding.DecodeString(strings.TrimSpace(in.InviteToken))
	if err != nil {
		return nil, fmt.Errorf("market: decode subscription invite base64: %w", err)
	}
	env, err := boxrec.DecodeEnvelope(rawCBOR)
	if err != nil {
		return nil, fmt.Errorf("market: decode subscription invite envelope: %w", err)
	}
	decW, expectedToPub, _ := b.resolveLocalBboxDecrypter(env.To)
	if decW == nil {
		decW = b.mem.Chain().WalletInterface()
		expectedToPub = strings.ToLower(strings.TrimSpace(b.mem.Chain().IdentityPubHex()))
	}
	inv, err := bstack.OpenNativeBboxSubInviteEnvelope(ctx, decW, expectedToPub, env)
	if err != nil {
		return nil, err
	}
	return b.applySubInviteSpec(ctx, inv, in.LocalMemory)
}

func (b *Broker) applySubInviteSpec(ctx context.Context, inv bstack.BboxSubInviteSpec, localMemory string) (*store.ShardSubscription, error) {
	rawKey, err := base64.StdEncoding.DecodeString(strings.TrimSpace(inv.EpochKeyB64))
	if err != nil || len(rawKey) != 32 {
		return nil, errors.New("market: invalid 32-byte epochKeyB64 in subscription invite")
	}
	var epochSym [32]byte
	copy(epochSym[:], rawKey)
	defer core.Zero32Array(&epochSym)

	selfPub := strings.ToLower(strings.TrimSpace(b.mem.Chain().IdentityPubHex()))
	ownerPub := strings.ToLower(strings.TrimSpace(inv.OwnerPub))
	members := map[string]string{
		ownerPub: "owner",
		selfPub:  "reader",
	}
	if err := b.installSubBorgGrant(ctx, subBorgGrantSpec{
		groupID:    inv.BorgGroup,
		shard:      inv.Shard,
		borgHall:   inv.BorgHall,
		borgOrgPub: inv.BorgOrgPub,
		epoch:      inv.Epoch,
		epochSym:   epochSym,
		members:    members,
	}); err != nil {
		return nil, err
	}

	targetShard := strings.TrimSpace(localMemory)
	if targetShard == "" {
		if existing, gErr := b.mem.DB().GetShardSubscription(inv.SubID); gErr == nil && existing != nil && existing.TargetShard != "" {
			targetShard = existing.TargetShard
		} else {
			targetShard = inv.Shard
		}
	}
	normStream := bstack.NormalizeBlogsStream(inv.BlogsStream)
	sub := store.ShardSubscription{
		SubID:       inv.SubID,
		Role:        "buyer",
		Shard:       inv.Shard,
		TargetShard: targetShard,
		BuyerPub:    selfPub,
		SellerPub:   ownerPub,
		PriceSats:   inv.PriceSats,
		PaymentTxID: inv.PaymentTxID,
		StartedAt:   time.Now().Unix(),
		ExpiresAt:   inv.ExpiresAt,
		Active:      true,
		FeedURL:     bstack.FormatLightBSVFeedURI(normStream, ownerPub, inv.BorgGroup),
		Mode:        bstack.SyncModeSubscription,
		BlogsStream: normStream,
		BorgHall:    inv.BorgHall,
		BorgGroup:   inv.BorgGroup,
		BorgOrgPub:  strings.ToLower(inv.BorgOrgPub),
	}
	if err := b.mem.DB().UpsertUnifiedSubscription(sub); err != nil {
		return nil, err
	}
	if b.subSup != nil {
		_ = b.subSup.Reload(ctx)
	}
	if b.disc != nil && len(b.disc.ActiveHosts()) > 0 {
		_, _ = b.SyncSubscriptionNow(ctx, sub.SubID)
	}
	return &sub, nil
}

// RevokeSubscriptionPeer removes `peerPub` from the Memory's `borg` group, rotates to a fresh
// BRC-369 epoch key (`newEpoch`), marks `peerPub`'s subscription inactive, and sends encrypted
// `sub_invite` re-keys ONLY to remaining active members over Hub `bbox`.
func (b *Broker) RevokeSubscriptionPeer(ctx context.Context, memoryOrGroup, peerPub string) (*UnifiedSubRevokeResult, error) {
	if b == nil || b.mem == nil || b.mem.DB() == nil || b.mem.Chain() == nil {
		return nil, errors.New("market: broker unavailable for revocation")
	}
	peerPub = strings.ToLower(strings.TrimSpace(peerPub))
	if _, _, err := core.ParseStrictCompressedPubKey(peerPub); err != nil {
		return nil, fmt.Errorf("market: invalid peerPub to revoke: %w", err)
	}
	selfPub := strings.ToLower(strings.TrimSpace(b.mem.Chain().IdentityPubHex()))
	groupID, ownerSub, err := b.resolveOwnedSubGroup(memoryOrGroup, selfPub)
	if err != nil {
		return nil, err
	}

	newEpoch, newSym, remainingMembers, err := b.revokeSubBorgMember(ctx, groupID, ownerSub.BorgHall, peerPub)
	if err != nil {
		return nil, err
	}
	defer core.Zero32Array(&newSym)

	// Mark revoked subscriber row inactive.
	peerSubID := deterministicSubID(selfPub, ownerSub.Shard, peerPub)
	_ = b.mem.DB().RevokeShardSubscription(peerSubID)

	// Re-distribute the new BRC-369 epoch key ONLY to remaining active, non-revoked members!
	hosts := b.activeHostsOrNil()
	rekeyCount := 0
	for memberPub := range remainingMembers {
		mp := strings.ToLower(strings.TrimSpace(memberPub))
		if mp == "" || mp == selfPub || mp == peerPub {
			continue
		}
		memberSubID := deterministicSubID(selfPub, ownerSub.Shard, mp)
		var expiresAt int64
		if ms, mErr := b.mem.DB().GetShardSubscription(memberSubID); mErr == nil && ms != nil {
			if !ms.Active {
				continue
			}
			expiresAt = ms.ExpiresAt
		}
		inv := bstack.BboxSubInviteSpec{
			SubID:       memberSubID,
			Mode:        bstack.SyncModeSubscription,
			Shard:       ownerSub.Shard,
			OwnerPub:    selfPub,
			BlogsStream: ownerSub.BlogsStream,
			BorgHall:    ownerSub.BorgHall,
			BorgGroup:   groupID,
			BorgOrgPub:  selfPub,
			Role:        "reader",
			Epoch:       newEpoch,
			EpochKeyB64: base64.StdEncoding.EncodeToString(newSym[:]),
			RelayHosts:  hosts,
			ExpiresAt:   expiresAt,
		}
		if _, sent, sErr := b.sealAndMaybeSendSubInvite(ctx, hosts, mp, inv, true); sErr == nil && sent {
			rekeyCount++
		}
	}
	return &UnifiedSubRevokeResult{
		OK:              true,
		Memory:          ownerSub.Shard,
		BorgGroup:       groupID,
		RevokedPeerPub:  peerPub,
		NewEpoch:        newEpoch,
		RekeyInvitesOut: rekeyCount,
	}, nil
}

// RotateExpiredBorgSubscriptions sweeps expired active seller-side subscriptions, revokes each
// expired buyer from their `borg` group (rotating BRC-369 epoch keys + re-keying active subscribers),
// and deactivates the expired rows. Called on `SubscriptionSupervisor`'s 60s ExpirySweep timer.
func (b *Broker) RotateExpiredBorgSubscriptions(ctx context.Context, nowUnix int64) int {
	if b == nil || b.mem == nil || b.mem.DB() == nil || b.mem.Chain() == nil {
		return 0
	}
	expired, err := b.mem.DB().ListExpiredActiveSubscriptions(nowUnix)
	if err != nil || len(expired) == 0 {
		return 0
	}
	selfPub := strings.ToLower(strings.TrimSpace(b.mem.Chain().IdentityPubHex()))
	rotated := 0
	for _, sub := range expired {
		if sub.BorgGroup != "" && strings.EqualFold(sub.SellerPub, selfPub) &&
			sub.BuyerPub != "" && !strings.EqualFold(sub.BuyerPub, selfPub) {
			if _, rErr := b.RevokeSubscriptionPeer(ctx, sub.BorgGroup, sub.BuyerPub); rErr == nil {
				rotated++
			}
		}
		_ = b.mem.DB().RevokeShardSubscription(sub.SubID)
	}
	return rotated
}

// RequestPaidSubscriptionOverBbox lets a Buyer behind NAT purchase (or request) a subscription from a
// Seller who is ALSO behind NAT (`PublicURL == ""`), packing a BRC-29 payment inside `boxrec.PlainPayment`
// over `tm_bbox_<office>` and optionally awaiting Seller's encrypted `sub_invite` reply!
func (b *Broker) RequestPaidSubscriptionOverBbox(ctx context.Context, req BboxPaidSubRequest) (*BboxPaidSubResult, error) {
	if b == nil || b.mem == nil || b.disc == nil || b.mem.Chain() == nil || b.mem.Chain().WalletInterface() == nil {
		return nil, errors.New("market: broker, wallet, and discovery required for bbox subscription request")
	}
	sellerPub := strings.ToLower(strings.TrimSpace(req.SellerPub))
	if _, _, err := core.ParseStrictCompressedPubKey(sellerPub); err != nil {
		return nil, fmt.Errorf("market: invalid sellerPub: %w", err)
	}
	shard := strings.TrimSpace(req.Shard)
	if shard == "" {
		return nil, errors.New("market: shard required for bbox subscription request")
	}
	hosts := b.disc.ActiveHosts()
	if len(hosts) == 0 {
		return nil, errors.New("market: no active LightBSV hub for bbox subscription request")
	}
	port := b.mem.Chain()
	w := port.WalletInterface()
	selfPub := strings.ToLower(strings.TrimSpace(port.IdentityPubHex()))
	reqID, err := randNonceHex()
	if err != nil {
		return nil, err
	}

	paySpec, payTxID, err := b.buildBboxSubPaymentSpec(ctx, sellerPub, shard, req.PriceSats)
	if err != nil {
		return nil, err
	}

	normOffice := b.resolveSendBboxOffice(ctx, req.Office, hosts)
	topic, err := boxrec.Topic(normOffice)
	if err != nil {
		return nil, err
	}
	replyCh := make(chan bstack.BboxSubInviteSpec, 1)
	b.registerSubInviteWaiter(reqID, replyCh)
	defer b.unregisterSubInviteWaiter(reqID)

	relaySecretHex := b.prepareRelaySecret(ctx, hosts)
	spec := bstack.BboxSubRequestSpec{
		RequestID:      reqID,
		Shard:          shard,
		Mode:           bstack.SyncModeSubscription,
		DurationSec:    req.DurationSec,
		ReplyOffice:    normOffice,
		ReplyToPub:     selfPub,
		RelaySecretHex: relaySecretHex,
	}
	created := uint64(max(time.Now().Unix(), 1))
	expires := created + bstack.BboxPaymentMinTTLSeconds + 3600
	_, envCBOR, err := bstack.SealNativeBboxSubRequest(ctx, w, normOffice, selfPub, sellerPub, spec, paySpec, created, expires)
	if err != nil {
		return nil, err
	}
	if err := b.deliverSealedBboxEnvelope(ctx, sealedBboxDelivery{
		Hosts:            hosts,
		Office:           normOffice,
		Box:              bstack.BboxSubRequestBox,
		Topic:            topic,
		RecipientPub:     sellerPub,
		EnvelopeCBOR:     envCBOR,
		RelaySecretHex:   relaySecretHex,
		ExpiresUnix:      expires,
		MintWallet:       w,
		UseWalletPostage: true,
		RecordMetrics:    true,
		Start:            time.Now(),
	}); err != nil {
		return nil, err
	}

	res := &BboxPaidSubResult{
		OK:          true,
		RequestID:   reqID,
		PaymentTxID: payTxID,
		PaidSats:    req.PriceSats,
	}
	if req.WaitTimeout > 0 {
		waitCtx, cancel := context.WithTimeout(ctx, req.WaitTimeout)
		defer cancel()
		select {
		case inv := <-replyCh:
			if sub, aErr := b.applySubInviteSpec(ctx, inv, req.LocalMemory); aErr == nil {
				res.Subscription = sub
			}
		case <-waitCtx.Done():
		}
	}
	return res, nil
}

func (b *Broker) buildBboxSubPaymentSpec(ctx context.Context, sellerPub, shard string, priceSats uint64) (*bstack.BboxPaymentSpec, string, error) {
	if priceSats == 0 {
		return nil, "", nil
	}
	port := b.mem.Chain()
	prefixB64, suffixB64, err := randomBRC29PairB64()
	if err != nil {
		return nil, "", err
	}
	b.skillPayMu.Lock()
	sendRes, sErr := port.Send(ctx, nwallet.SendArgs{
		ToIdentityKey:    sellerPub,
		DerivationPrefix: prefixB64,
		DerivationSuffix: suffixB64,
		Satoshis:         priceSats,
		Description:      "LightBSV subscription: " + shard,
		Labels:           []string{"subscription", "bbox", shard},
	})
	b.skillPayMu.Unlock()
	if sErr != nil {
		return nil, "", fmt.Errorf("market: build bbox subscription BRC-29 payment: %w", sErr)
	}
	if port.Network() != "memory" && sendRes.Tx != nil {
		if rErr := port.RelayExternalTx(ctx, sendRes.Tx); rErr != nil {
			return nil, "", fmt.Errorf("market: relay bbox subscription payment: %w", rErr)
		}
	}
	atomicBEEF, err := sendRes.Tx.AtomicBEEF(false)
	if err != nil {
		return nil, "", fmt.Errorf("market: encode subscription payment AtomicBEEF: %w", err)
	}
	return &bstack.BboxPaymentSpec{
		AtomicBEEF:       atomicBEEF,
		DerivationPrefix: prefixB64,
		OutputIndex:      sendRes.OutputIndex,
		DerivationSuffix: suffixB64,
		Satoshis:         priceSats,
	}, sendRes.TxID, nil
}

// handleBboxSubRequestItem handles an incoming NAT-proof `sub_request` envelope on the Seller node:
// verifies & internalizes any BRC-29 payment, enrolls the Buyer into the shard's `borg` group, and
// replies over Hub `bbox` with an encrypted `sub_invite` carrying the BRC-369 epoch key + `blogs` stream!
func (b *Broker) handleBboxSubRequestItem(ctx context.Context, hubURL, _ string, it *reader.Item) (bool, string, error) {
	if b == nil || b.mem == nil || b.mem.Chain() == nil || it == nil || it.Envelope() == nil {
		return false, "", nil
	}
	env := it.Envelope()
	w := b.mem.Chain().WalletInterface()
	if w == nil {
		return false, "", nil
	}
	_, selfPub, useWalletRcpt := b.resolveLocalBboxDecrypter(env.To)
	msg := reader.Open(ctx, w, bstack.Originator, it, b.bboxChainTracker(), time.Now())
	if msg == nil || msg.Err != nil || msg.Plain == nil {
		return useWalletRcpt, "", nil //nolint:nilerr // malformed/unreadable envelope: drop fail-closed
	}
	spec, err := bstack.ParseBboxSubRequestPlaintext(msg.Plain)
	if err != nil {
		return useWalletRcpt, "", nil //nolint:nilerr // invalid sub_request extension: drop fail-closed
	}
	buyerPub := resolveSubRequestBuyerPub(env.From, spec.ReplyToPub)
	paidSats, payTxID, err := b.internalizeSubRequestPayment(ctx, msg, spec.Shard)
	if err != nil {
		return useWalletRcpt, spec.RelaySecretHex, fmt.Errorf("market: sub_request payment failed: %w", err)
	}
	if err := b.enforceSubListingPrice(selfPub, buyerPub, &spec, paidSats); err != nil {
		return useWalletRcpt, spec.RelaySecretHex, err
	}
	shareRes, err := b.ShareMemorySubscription(ctx, UnifiedSubShareInput{
		Memory:      spec.Shard,
		PeerPub:     buyerPub,
		PriceSats:   paidSats,
		DurationSec: spec.DurationSec,
		PaymentTxID: payTxID,
		SendBbox:    false,
	})
	if err != nil {
		return useWalletRcpt, spec.RelaySecretHex, err
	}
	b.sendSubRequestInviteReply(ctx, subRequestReplyArgs{
		hubURL:   hubURL,
		selfPub:  selfPub,
		buyerPub: buyerPub,
		spec:     spec,
		shareRes: shareRes,
		paidSats: paidSats,
		payTxID:  payTxID,
	})
	return useWalletRcpt, spec.RelaySecretHex, nil
}

func resolveSubRequestBuyerPub(fromBytes []byte, replyToPub string) string {
	if replyToPub != "" {
		if _, _, err := core.ParseStrictCompressedPubKey(replyToPub); err == nil {
			return replyToPub
		}
	}
	return strings.ToLower(hex.EncodeToString(fromBytes))
}

func (b *Broker) enforceSubListingPrice(selfPub, buyerPub string, spec *bstack.BboxSubRequestSpec, paidSats uint64) error {
	if matched, err := b.checkActiveSubListingPrice(spec, paidSats); matched || err != nil {
		return err
	}
	// Fail closed for unlisted Memories UNLESS `buyerPub` is already an active mutual peer on `spec.Shard`
	// (either we already granted `buyerPub` access or we already follow `buyerPub`'s 1-way stream into `spec.Shard`).
	if existing, gErr := b.mem.DB().GetShardSubscription(deterministicSubID(selfPub, spec.Shard, buyerPub)); gErr == nil && existing != nil && existing.Active {
		return nil
	}
	if reverse, gErr := b.mem.DB().GetShardSubscription(deterministicSubID(buyerPub, spec.Shard, selfPub)); gErr == nil && reverse != nil && reverse.Active {
		return nil
	}
	return fmt.Errorf("%w: memory %q is not listed for public subscription", bstack.ErrBlogsSyncUnauthorized, spec.Shard)
}

func (b *Broker) checkActiveSubListingPrice(spec *bstack.BboxSubRequestSpec, paidSats uint64) (bool, error) {
	listing, err := b.mem.DB().GetSellListing(spec.Shard)
	if err != nil || listing == nil || !listing.Active {
		return false, nil //nolint:nilerr // unlisted memory falls through to mutual-peer check
	}
	if listing.SubscriptionPriceSats > 0 {
		if paidSats < listing.SubscriptionPriceSats {
			return true, fmt.Errorf("market: sub_request underpaid (%d < %d sats)", paidSats, listing.SubscriptionPriceSats)
		}
		if spec.DurationSec <= 0 && listing.SubscriptionDurationSec > 0 {
			spec.DurationSec = listing.SubscriptionDurationSec
		}
		return true, nil
	}
	if listing.PriceSats == 0 {
		return true, nil
	}
	return false, nil
}

type subRequestReplyArgs struct {
	hubURL   string
	selfPub  string
	buyerPub string
	spec     bstack.BboxSubRequestSpec
	shareRes *UnifiedSubShareResult
	paidSats uint64
	payTxID  string
}

func (b *Broker) sendSubRequestInviteReply(ctx context.Context, a subRequestReplyArgs) {
	ownerSub, _ := b.mem.DB().GetShardSubscription(deterministicSubID(a.selfPub, a.spec.Shard, a.selfPub))
	if ownerSub == nil {
		return
	}
	ep, sym, err := b.authorizeSubEpochKey(ctx, *ownerSub, a.selfPub, "read", 0)
	if err != nil {
		return
	}
	defer core.Zero32Array(&sym)
	hosts := b.activeHostsOrNil()
	if a.hubURL != "" && !slices.Contains(hosts, a.hubURL) {
		hosts = append([]string{a.hubURL}, hosts...)
	}
	replyInv := bstack.BboxSubInviteSpec{
		SubID:       a.shareRes.SubID,
		RequestID:   a.spec.RequestID,
		Mode:        a.shareRes.Mode,
		Shard:       a.spec.Shard,
		OwnerPub:    a.selfPub,
		BlogsStream: a.shareRes.BlogsStream,
		BorgHall:    ownerSub.BorgHall,
		BorgGroup:   a.shareRes.BorgGroup,
		BorgOrgPub:  a.selfPub,
		Role:        "reader",
		Epoch:       ep,
		EpochKeyB64: base64.StdEncoding.EncodeToString(sym[:]),
		RelayHosts:  hosts,
		PriceSats:   a.paidSats,
		PaymentTxID: a.payTxID,
		ExpiresAt:   a.shareRes.ExpiresAt,
	}
	_, _, _ = b.sealAndMaybeSendSubInvite(ctx, hosts, a.buyerPub, replyInv, true)
}

func (b *Broker) internalizeSubRequestPayment(
	ctx context.Context,
	msg *reader.Message,
	shard string,
) (uint64, string, error) {
	if msg == nil || (msg.Payment == nil && msg.PayErr == nil) {
		return 0, "", nil
	}
	if msg.PayErr != nil {
		return 0, "", msg.PayErr
	}
	payTxID := strings.ToLower(msg.Payment.TxID().String())
	totalSats := msg.Paid()
	inKeys := make([]string, 0, len(msg.Payment.Inputs))
	for _, in := range msg.Payment.Inputs {
		if in.SourceTXID != nil {
			inKeys = append(inKeys, fmt.Sprintf("%s:%d", in.SourceTXID.String(), in.SourceTxOutIndex))
		}
	}
	if b.mem.DB() != nil {
		if cErr := b.mem.DB().ClaimPaymentAtomic(payTxID, inKeys); cErr != nil {
			return 0, "", cErr
		}
	}
	if b.mem.Chain().Network() != "memory" && msg.Payment.MerklePath == nil {
		if rErr := b.mem.Chain().RelayExternalTx(ctx, msg.Payment); rErr != nil {
			if b.mem.DB() != nil {
				_ = b.mem.DB().ReleasePaymentClaim(payTxID)
			}
			return 0, "", rErr
		}
	}
	intArgs, err := msg.Internalize("LightBSV subscription: "+shard, []string{"subscription", "bbox", shard})
	if err != nil {
		if b.mem.DB() != nil {
			_ = b.mem.DB().ReleasePaymentClaim(payTxID)
		}
		return 0, "", err
	}
	intCtx := nwallet.WithAlreadyRelayed(nwallet.WithPreverifiedTx(ctx, msg.Payment))
	if wal := b.mem.Chain().WalletInterface(); wal != nil {
		if _, err := wal.InternalizeAction(intCtx, intArgs, bstack.Originator); err != nil {
			if b.mem.DB() != nil {
				_ = b.mem.DB().ReleasePaymentClaim(payTxID)
			}
			return 0, "", err
		}
	}
	return totalSats, payTxID, nil
}

func (b *Broker) dispatchBboxSubscriptionItem(ctx context.Context, hubURL, normOffice, normBox string, it *reader.Item, now int64) error {
	var (
		useWalletRcpt  bool
		relaySecretHex string
		err            error
	)
	if normBox == bstack.BboxSubRequestBox {
		useWalletRcpt, relaySecretHex, err = b.handleBboxSubRequestItem(ctx, hubURL, normOffice, it)
	} else {
		useWalletRcpt, relaySecretHex, err = b.handleBboxSubInviteItem(ctx, hubURL, normOffice, it)
	}
	if err != nil {
		return err
	}
	b.markSeenBboxTx(it.Txid, now)
	if strings.HasPrefix(it.Txid, "br-") {
		return nil
	}
	ts := uint64(max(now, 1))
	if useWalletRcpt {
		b.publishWalletBboxReceiptWithSecretAsync(hubURL, normOffice, it.Txid, relaySecretHex, ts)
	} else {
		b.publishBboxReceiptWithSecretAsync(hubURL, normOffice, it.Txid, relaySecretHex, ts)
	}
	return nil
}

// handleBboxSubInviteItem receives an encrypted `sub_invite` (either initial enrollment or BRC-369
// epoch re-key rotation after another subscriber expired!), installs the epoch key, and syncs!
func (b *Broker) handleBboxSubInviteItem(ctx context.Context, _ string, _ string, it *reader.Item) (bool, string, error) {
	if b == nil || b.mem == nil || it == nil || it.Envelope() == nil {
		return false, "", nil
	}
	env := it.Envelope()
	decW, selfPub, useWalletRcpt := b.resolveLocalBboxDecrypter(env.To)
	if decW == nil {
		return false, "", nil
	}
	inv, err := bstack.OpenNativeBboxSubInviteEnvelope(ctx, decW, selfPub, env)
	if err != nil {
		return useWalletRcpt, "", nil //nolint:nilerr // invalid or unauthorized sub_invite: drop fail-closed
	}
	if _, err := b.applySubInviteSpec(ctx, inv, ""); err != nil {
		return useWalletRcpt, inv.RelaySecretHex, err
	}
	b.deliverSubInviteToWaiter(inv)
	return useWalletRcpt, inv.RelaySecretHex, nil
}

func (b *Broker) sealAndMaybeSendSubInvite(
	ctx context.Context,
	hosts []string,
	peerPub string,
	inv bstack.BboxSubInviteSpec,
	sendBbox bool,
) (string, bool, error) {
	w := b.mem.Chain().WalletInterface()
	selfPub := strings.ToLower(strings.TrimSpace(b.mem.Chain().IdentityPubHex()))
	normOffice := b.PrimaryBboxOffice()
	if len(hosts) > 0 {
		normOffice = b.resolveSendBboxOffice(ctx, normOffice, hosts)
		inv.RelaySecretHex = b.prepareRelaySecret(ctx, hosts)
	}
	created := uint64(max(time.Now().Unix(), 1))
	expires := created + 14*24*3600
	_, envCBOR, tokenB64, err := bstack.SealNativeBboxSubInvite(ctx, w, normOffice, selfPub, peerPub, inv, created, expires)
	if err != nil {
		return "", false, err
	}
	if !sendBbox || len(hosts) == 0 {
		return tokenB64, false, nil
	}
	topic, err := boxrec.Topic(normOffice)
	if err != nil {
		return tokenB64, false, nil //nolint:nilerr // invalid office only skips bbox relay; token still valid
	}
	if dErr := b.deliverSealedBboxEnvelope(ctx, sealedBboxDelivery{
		Hosts:            hosts,
		Office:           normOffice,
		Box:              bstack.BboxSubInviteBox,
		Topic:            topic,
		RecipientPub:     peerPub,
		EnvelopeCBOR:     envCBOR,
		RelaySecretHex:   inv.RelaySecretHex,
		ExpiresUnix:      expires,
		MintWallet:       w,
		UseWalletPostage: true,
		RecordMetrics:    true,
		Start:            time.Now(),
	}); dErr != nil {
		log.Printf("market: bbox sub_invite delivery to %s queued in bbox_outbox: %v", shortPub(peerPub), dErr)
		return tokenB64, false, nil //nolint:nilerr // fallback to out-of-band invite token when hub relay unavailable
	}
	return tokenB64, true, nil
}

type subBorgEnrollSpec struct {
	groupID  string
	shard    string
	ownerPub string
	peerPub  string
	role     string
	borgHall string
}

type subBorgGrantSpec struct {
	groupID    string
	shard      string
	borgHall   string
	borgOrgPub string
	epoch      int64
	epochSym   [32]byte
	members    map[string]string
}

type subBorgEnrollRes struct {
	epoch int64
	sym   [32]byte
}

func (b *Broker) tryEnrollInGroupRegistry(in subBorgEnrollSpec) (subBorgEnrollRes, bool, error) {
	if b.mem.Groups() == nil {
		return subBorgEnrollRes{}, false, nil
	}
	if _, exists := b.mem.Groups().GetGroup(in.groupID); !exists {
		if _, err := b.mem.Groups().CreateGroup(in.groupID, in.shard, in.ownerPub); err != nil {
			if errors.Is(err, bstack.ErrBorgOnChainRequired) && in.borgHall == "" {
				return subBorgEnrollRes{}, false, nil
			}
			return subBorgEnrollRes{}, true, err
		}
	}
	if err := b.mem.Groups().AddMember(in.groupID, in.peerPub, in.role); err != nil {
		if errors.Is(err, bstack.ErrBorgOnChainRequired) && in.borgHall == "" {
			return subBorgEnrollRes{}, false, nil
		}
		return subBorgEnrollRes{}, true, err
	}
	g, _ := b.mem.Groups().GetGroup(in.groupID)
	sym, err := b.mem.Groups().EpochKey(in.groupID, in.ownerPub, g.CurrentEpoch)
	if err != nil {
		return subBorgEnrollRes{}, true, err
	}
	return subBorgEnrollRes{
		epoch: g.CurrentEpoch,
		sym:   sym,
	}, true, nil
}

func (b *Broker) enrollSubBorgMember(ctx context.Context, in subBorgEnrollSpec) (int64, [32]byte, error) {
	if res, handled, err := b.tryEnrollInGroupRegistry(in); handled {
		return res.epoch, res.sym, err
	}
	return b.enrollSubFallbackKeyring(ctx, in.groupID, in.shard, in.ownerPub, in.peerPub, in.role)
}

func (b *Broker) enrollSubFallbackKeyring(ctx context.Context, groupID, shard, ownerPub, peerPub, role string) (int64, [32]byte, error) {
	kr, ok, err := b.loadFallbackKeyring(ctx, groupID)
	if err != nil {
		return 0, [32]byte{}, err
	}
	if !ok || kr == nil {
		var sym [32]byte
		if _, rErr := rand.Read(sym[:]); rErr != nil {
			return 0, [32]byte{}, rErr
		}
		kr = &subKeyringFallback{
			GroupID:      groupID,
			Name:         shard,
			CurrentEpoch: 1,
			Members:      map[string]string{ownerPub: "owner"},
			Revoked:      map[string]int64{},
			EpochKeysB64: map[int64]string{1: base64.StdEncoding.EncodeToString(sym[:])},
			EpochMembers: map[int64][]string{1: {ownerPub}},
		}
	}
	kr.Members[peerPub] = role
	delete(kr.Revoked, peerPub)
	if !slices.Contains(kr.EpochMembers[kr.CurrentEpoch], peerPub) {
		kr.EpochMembers[kr.CurrentEpoch] = append(kr.EpochMembers[kr.CurrentEpoch], peerPub)
	}
	if err := b.saveFallbackKeyring(ctx, kr); err != nil {
		return 0, [32]byte{}, err
	}
	raw, _ := base64.StdEncoding.DecodeString(kr.EpochKeysB64[kr.CurrentEpoch])
	var sym [32]byte
	copy(sym[:], raw)
	return kr.CurrentEpoch, sym, nil
}

func (b *Broker) installSubBorgGrant(ctx context.Context, in subBorgGrantSpec) error {
	if in.borgHall != "" && in.borgOrgPub != "" && b.mem.Groups() != nil {
		_, _ = b.mem.Groups().BindBorgHall(in.groupID, bstack.BorgHallBinding{
			Hall:       in.borgHall,
			OrgPubHex:  in.borgOrgPub,
			Hosts:      b.activeHostsOrNil(),
			Headers:    b.mem.Chain().Tracker(),
			Wallet:     b.mem.Chain().WalletInterface(),
			HTTPClient: b.httpClient,
		})
	}
	if b.mem.Groups() != nil {
		err := b.mem.Groups().InstallEpochGrant(in.groupID, in.shard, in.epoch, in.epochSym, in.members)
		if err == nil {
			return nil
		}
		if !errors.Is(err, bstack.ErrBorgOnChainRequired) || in.borgHall != "" {
			return err
		}
	}
	kr, ok, err := b.loadFallbackKeyring(ctx, in.groupID)
	if err != nil {
		return err
	}
	if !ok || kr == nil {
		kr = &subKeyringFallback{
			GroupID:      in.groupID,
			Name:         in.shard,
			CurrentEpoch: in.epoch,
			Members:      map[string]string{},
			Revoked:      map[string]int64{},
			EpochKeysB64: map[int64]string{},
			EpochMembers: map[int64][]string{},
		}
	}
	if in.epoch > kr.CurrentEpoch {
		kr.CurrentEpoch = in.epoch
	}
	kr.EpochKeysB64[in.epoch] = base64.StdEncoding.EncodeToString(in.epochSym[:])
	for pub, role := range in.members {
		kr.Members[pub] = role
		delete(kr.Revoked, pub)
		if !slices.Contains(kr.EpochMembers[in.epoch], pub) {
			kr.EpochMembers[in.epoch] = append(kr.EpochMembers[in.epoch], pub)
		}
	}
	return b.saveFallbackKeyring(ctx, kr)
}

func (b *Broker) revokeSubBorgMember(
	ctx context.Context,
	groupID, borgHall, peerPub string,
) (int64, [32]byte, map[string]string, error) {
	selfPub := strings.ToLower(strings.TrimSpace(b.mem.Chain().IdentityPubHex()))
	if b.mem.Groups() != nil {
		newEpoch, err := b.mem.Groups().RevokeMember(groupID, peerPub)
		if err == nil {
			sym, kErr := b.mem.Groups().EpochKey(groupID, selfPub, newEpoch)
			if kErr != nil {
				return 0, [32]byte{}, nil, kErr
			}
			g, _ := b.mem.Groups().GetGroup(groupID)
			return newEpoch, sym, g.Members, nil
		}
		if !errors.Is(err, bstack.ErrBorgOnChainRequired) || borgHall != "" {
			return 0, [32]byte{}, nil, err
		}
	}
	kr, ok, err := b.loadFallbackKeyring(ctx, groupID)
	if err != nil || !ok {
		return 0, [32]byte{}, nil, fmt.Errorf("borg: unknown group %q", groupID)
	}
	if _, member := kr.Members[peerPub]; !member {
		return 0, [32]byte{}, nil, fmt.Errorf("borg: %s is not a member of %q", peerPub, groupID)
	}
	var nextSym [32]byte
	if _, rErr := rand.Read(nextSym[:]); rErr != nil {
		return 0, [32]byte{}, nil, rErr
	}
	delete(kr.Members, peerPub)
	kr.Revoked[peerPub] = time.Now().Unix()
	kr.CurrentEpoch++
	kr.EpochKeysB64[kr.CurrentEpoch] = base64.StdEncoding.EncodeToString(nextSym[:])
	remaining := make([]string, 0, len(kr.Members))
	for m := range kr.Members {
		remaining = append(remaining, m)
	}
	kr.EpochMembers[kr.CurrentEpoch] = remaining
	if err := b.saveFallbackKeyring(ctx, kr); err != nil {
		core.Zero32Array(&nextSym)
		return 0, [32]byte{}, nil, err
	}
	return kr.CurrentEpoch, nextSym, kr.Members, nil
}

func (b *Broker) resolveOwnedSubGroup(memoryOrGroup, selfPub string) (string, store.ShardSubscription, error) {
	key := strings.TrimSpace(memoryOrGroup)
	subs, err := b.mem.DB().ListUnifiedLightBSVSubscriptions(time.Now().Unix())
	if err != nil {
		return "", store.ShardSubscription{}, err
	}
	for _, s := range subs {
		if strings.EqualFold(s.SellerPub, selfPub) && s.Role == "seller" &&
			(strings.EqualFold(s.BorgGroup, key) || strings.EqualFold(s.Shard, key) || strings.EqualFold(s.TargetShard, key)) {
			return s.BorgGroup, s, nil
		}
	}
	return "", store.ShardSubscription{}, fmt.Errorf("market: no owned LightBSV subscription found for %q", key)
}

func (b *Broker) activeHostsOrNil() []string {
	if b == nil || b.disc == nil {
		return nil
	}
	return b.disc.ActiveHosts()
}

func (b *Broker) registerSubInviteWaiter(reqID string, ch chan bstack.BboxSubInviteSpec) {
	if b == nil || reqID == "" || ch == nil {
		return
	}
	b.subInviteWaitMu.Lock()
	if b.subInviteWaiters == nil {
		b.subInviteWaiters = make(map[string]chan bstack.BboxSubInviteSpec)
	}
	b.subInviteWaiters[reqID] = ch
	b.subInviteWaitMu.Unlock()
}

func (b *Broker) unregisterSubInviteWaiter(reqID string) {
	if b == nil || reqID == "" {
		return
	}
	b.subInviteWaitMu.Lock()
	delete(b.subInviteWaiters, reqID)
	b.subInviteWaitMu.Unlock()
}

func (b *Broker) deliverSubInviteToWaiter(inv bstack.BboxSubInviteSpec) {
	if b == nil || inv.RequestID == "" {
		return
	}
	b.subInviteWaitMu.Lock()
	ch := b.subInviteWaiters[inv.RequestID]
	b.subInviteWaitMu.Unlock()
	if ch != nil {
		select {
		case ch <- inv:
		default:
		}
	}
}
