package market

import (
	"context"
	crand "crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"log"
	"strings"
	"time"

	"github.com/bsv-blockchain/go-sdk/transaction"
	"github.com/lightwebinc/bcommon/carrier"
	"github.com/lightwebinc/bcommon/guard"

	"github.com/kryptokrates/nektar/internal/bstack"
	"github.com/kryptokrates/nektar/internal/chain"
	"github.com/kryptokrates/nektar/internal/contracts"
	"github.com/kryptokrates/nektar/internal/discovery"
	"github.com/kryptokrates/nektar/internal/hub"
	nwallet "github.com/kryptokrates/nektar/internal/wallet"
)

const (
	relayBountyEscrowsKVKey       = "relay_bounty_escrows_v1"
	defaultRelayRefundBlocks      = 144
	maxStoredSenderRelayEscrows   = 512
	defaultRelayTimestampTTLHours = 24 * 14
)

type persistedRelayHopSlot struct {
	Vout      uint32 `json:"vout"`
	HopPKHHex string `json:"hopPkhHex"`
	Satoshis  uint64 `json:"satoshis"`
}

type persistedRelayBountyEscrow struct {
	EnvelopeCommitHex string                  `json:"envelopeCommitHex"`
	DeliveryCommitHex string                  `json:"deliveryCommitHex"`
	BountyTxID        string                  `json:"bountyTxid"`
	BountyBEEFB64     string                  `json:"bountyBeefB64"`
	DepositorPKHHex   string                  `json:"depositorPkhHex"`
	RefundAfter       uint64                  `json:"refundAfter"`
	Slots             []persistedRelayHopSlot `json:"slots"`
	Status            string                  `json:"status"` // "open" | "settled" | "refunded"
	RefundTxID        string                  `json:"refundTxid,omitempty"`
	CreatedAt         int64                   `json:"createdAt"`
}

// SetRelayRefundBlocks overrides the default block-height refund horizon (144 blocks)
// for sender-funded NektarRelayBounty outputs (useful for deterministic multi-block E2E tests).
func (b *Broker) SetRelayRefundBlocks(blocks uint64) {
	if b != nil {
		b.relayRefundBlocksVal.Store(blocks)
	}
}

func (b *Broker) relayRefundBlocks() uint64 {
	if b != nil {
		if v := b.relayRefundBlocksVal.Load(); v > 0 {
			return v
		}
	}
	return defaultRelayRefundBlocks
}

// prepareRelaySecret checks if any Hub reachable within 4 hops of hosts charges a non-zero
// MinRelayFeeSats; if so, it generates a fresh 32-byte delivery secret (64-hex) to seal inside
// the recipient's BRC-78 encrypted boxrec.Plaintext. On free Hub networks it returns "" (0 overhead).
func (b *Broker) prepareRelaySecret(ctx context.Context, hosts []string) string {
	if b == nil || b.disc == nil || b.mem == nil || b.mem.Chain() == nil {
		return ""
	}
	if len(hosts) == 0 {
		hosts = b.disc.ActiveHosts()
	}
	paidHops := b.disc.ProbeHubRelayRoute(ctx, hosts, 5)
	if len(paidHops) == 0 {
		return ""
	}
	var sec [32]byte
	if _, rErr := crand.Read(sec[:]); rErr != nil {
		return ""
	}
	return hex.EncodeToString(sec[:])
}

func (b *Broker) resolveSenderRefundIdentity(ctx context.Context) (depPKH []byte, signer contracts.CovenantSighashSigner, err error) {
	port := b.mem.Chain()
	if port == nil {
		return nil, nil, errors.New("market: chain port unavailable for relay bounty")
	}
	if port.WalletMode() == "embedded" {
		pkh, fErr := port.FundPKH(ctx)
		if fErr == nil && len(pkh) == 20 {
			return pkh, port.SignCovenantSighash, nil
		}
	}
	if port.WalletInterface() == nil {
		return nil, nil, errors.New("market: BRC-100 wallet unavailable for relay bounty")
	}
	_, pkh, sigFn, dErr := hub.DeriveWalletRelayKey(ctx, port.WalletInterface())
	if dErr != nil {
		return nil, nil, dErr
	}
	return pkh, sigFn, nil
}

// fundRelayBountyHeader builds and broadcasts (or reuses idempotently) one sender-funded
// NektarRelayBounty transaction covering every paid Hub hop along hosts and returns the
// base64url X-Nektar-Relay-Bounty header value.
func (b *Broker) fundRelayBountyHeader(
	ctx context.Context,
	hosts []string,
	carrierBEEF []byte,
	relaySecretHex string,
) (string, error) {
	_, hasSecret := bstack.DecodeRelaySecretHex(relaySecretHex)
	if !hasSecret || b == nil || b.disc == nil || b.mem == nil || b.mem.Chain() == nil {
		return "", nil
	}
	_, carrierTx, _, err := guard.ParseBEEF(carrierBEEF, guard.DefaultBound)
	if err != nil || carrierTx == nil {
		return "", fmt.Errorf("market: parse carrier BEEF for relay bounty: %w", err)
	}
	return b.fundRelayBountyHeaderForCommit(ctx, hosts, carrier.Commitment(carrierTx), relaySecretHex)
}

func (b *Broker) fundRelayBountyHeaderForCommit(
	ctx context.Context,
	hosts []string,
	envCommit [32]byte,
	relaySecretHex string,
) (string, error) {
	secret, hasSecret := bstack.DecodeRelaySecretHex(relaySecretHex)
	if !hasSecret || b == nil || b.disc == nil || b.mem == nil || b.mem.Chain() == nil {
		return "", nil
	}
	if len(hosts) == 0 {
		hosts = b.disc.ActiveHosts()
	}
	paidHops := b.disc.ProbeHubRelayRoute(ctx, hosts, 5)
	if len(paidHops) == 0 {
		return "", nil
	}
	envCommitHex := hex.EncodeToString(envCommit[:])

	if existingHdr := b.lookupExistingRelayBountyHeader(envCommitHex); existingHdr != "" {
		return existingHdr, nil
	}

	depPKH, _, err := b.resolveSenderRefundIdentity(ctx)
	if err != nil {
		return "", err
	}
	port := b.mem.Chain()
	curHeight, _ := port.Height(ctx)
	var refundAfter uint64
	if curHeight > 0 {
		refundAfter = uint64(curHeight) + b.relayRefundBlocks()
	} else {
		refundAfter = uint64(time.Now().Add(defaultRelayTimestampTTLHours * time.Hour).Unix())
	}

	delivCommit := contracts.RelayDeliveryCommitment(envCommit, secret)
	outputs := make([]*transaction.TransactionOutput, 0, len(paidHops))
	slots := make([]persistedRelayHopSlot, 0, len(paidHops))
	var totalBountySats uint64
	for i, hop := range paidHops {
		hopSats := max(hop.MinRelayFeeSats, uint64(2))
		lock, lErr := contracts.EncodeRelayBountyLockingScript(contracts.RelayBountyParams{
			HopPKH:         hop.HubPKH,
			DepositorPKH:   depPKH,
			EnvelopeCommit: envCommit,
			DeliveryCommit: delivCommit,
			RefundAfter:    refundAfter,
		})
		if lErr != nil {
			return "", lErr
		}
		outputs = append(outputs, &transaction.TransactionOutput{
			Satoshis:      hopSats,
			LockingScript: lock,
		})
		slots = append(slots, persistedRelayHopSlot{
			Vout:      uint32(i),
			HopPKHHex: hex.EncodeToString(hop.HubPKH),
			Satoshis:  hopSats,
		})
		totalBountySats += hopSats
	}

	if err := b.disc.ApproveRelayFee("bbox_relay", totalBountySats); err != nil {
		return "", fmt.Errorf("market: relay bounty rejected by operator hub fee policy: %w", err)
	}
	bountyTx, feeSats, spendSats, err := port.BuildFundedTx(ctx, outputs)
	if err != nil {
		return "", fmt.Errorf("market: fund NektarRelayBounty (%d sats across %d hops): %w", totalBountySats, len(paidHops), err)
	}
	bountyTxID, err := port.Broadcast(ctx, bountyTx, feeSats, spendSats)
	if err != nil {
		return "", fmt.Errorf("market: broadcast NektarRelayBounty: %w", err)
	}
	b.disc.RecordRelayFee(totalBountySats)

	bountyBEEF, err := chain.SafeAtomicBEEF(bountyTx)
	if err != nil {
		return "", fmt.Errorf("market: encode NektarRelayBounty AtomicBEEF: %w", err)
	}
	beefB64 := base64.StdEncoding.EncodeToString(bountyBEEF)
	b.persistSenderRelayEscrow(persistedRelayBountyEscrow{
		EnvelopeCommitHex: envCommitHex,
		DeliveryCommitHex: hex.EncodeToString(delivCommit[:]),
		BountyTxID:        strings.ToLower(bountyTxID),
		BountyBEEFB64:     beefB64,
		DepositorPKHHex:   hex.EncodeToString(depPKH),
		RefundAfter:       refundAfter,
		Slots:             slots,
		Status:            "open",
		CreatedAt:         time.Now().Unix(),
	})
	return hub.EncodeRelayBountyHeader(hub.RelayBountyWire{
		BountyBEEFB64: beefB64,
	})
}

func (b *Broker) lookupExistingRelayBountyHeader(envCommitHex string) string {
	if b == nil || b.mem == nil || b.mem.DB() == nil {
		return ""
	}
	b.mu.RLock()
	var list []persistedRelayBountyEscrow
	_, _ = b.mem.DB().GetJSON(relayBountyEscrowsKVKey, &list)
	b.mu.RUnlock()
	for _, esc := range list {
		if esc.EnvelopeCommitHex == envCommitHex && esc.BountyBEEFB64 != "" && esc.Status == "open" {
			hdr, err := hub.EncodeRelayBountyHeader(hub.RelayBountyWire{BountyBEEFB64: esc.BountyBEEFB64})
			if err == nil {
				return hdr
			}
		}
	}
	return ""
}

func (b *Broker) persistSenderRelayEscrow(rec persistedRelayBountyEscrow) {
	if b == nil || b.mem == nil || b.mem.DB() == nil {
		return
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	var list []persistedRelayBountyEscrow
	_, _ = b.mem.DB().GetJSON(relayBountyEscrowsKVKey, &list)
	list = append(list, rec)
	if len(list) > maxStoredSenderRelayEscrows {
		kept := make([]persistedRelayBountyEscrow, 0, maxStoredSenderRelayEscrows)
		for _, item := range list {
			if item.Status == "open" || len(kept) < maxStoredSenderRelayEscrows/2 {
				kept = append(kept, item)
			}
		}
		if len(kept) > maxStoredSenderRelayEscrows {
			kept = kept[len(kept)-maxStoredSenderRelayEscrows:]
		}
		list = kept
	}
	if err := b.mem.DB().SetJSON(relayBountyEscrowsKVKey, list); err != nil {
		log.Printf("market: persist relay_bounty_escrows_v1: %v", err)
	}
}

// ReconcileExpiredRelayBounties sweeps any expired, unacknowledged sender-funded NektarRelayBounty
// outputs back to the sender's wallet once RefundAfter elapses on-chain.
func (b *Broker) ReconcileExpiredRelayBounties(ctx context.Context) (int, []string, error) {
	if b == nil || b.mem == nil || b.mem.DB() == nil || b.mem.Chain() == nil {
		return 0, nil, nil
	}
	port := b.mem.Chain()
	b.mu.Lock()
	var list []persistedRelayBountyEscrow
	_, _ = b.mem.DB().GetJSON(relayBountyEscrowsKVKey, &list)
	b.mu.Unlock()
	if len(list) == 0 {
		return 0, nil, nil
	}

	curHeight, _ := port.Height(ctx)
	nowUnix := time.Now().Unix()
	depPKH, signer, sErr := b.resolveSenderRefundIdentity(ctx)
	if sErr != nil {
		return 0, nil, sErr
	}
	depPKHHex := hex.EncodeToString(depPKH)

	changed := false
	refundedCount := 0
	var refundTxIDs []string
	var errs []error

	for idx := range list {
		esc := &list[idx]
		if esc.Status != "open" {
			continue
		}
		lockTime, ready := escrowRefundLockTime(esc.RefundAfter, curHeight, nowUnix)
		if !ready {
			continue
		}
		if !strings.EqualFold(esc.DepositorPKHHex, depPKHHex) {
			continue
		}
		txID, settledAll, rErr := b.refundSingleExpiredRelayEscrow(ctx, port, *esc, depPKH, lockTime, signer)
		if rErr != nil {
			errs = append(errs, rErr)
			continue
		}
		if settledAll && txID == "" {
			esc.Status = "settled"
			changed = true
			continue
		}
		if txID != "" {
			esc.Status = "refunded"
			esc.RefundTxID = txID
			changed = true
			refundedCount++
			refundTxIDs = append(refundTxIDs, txID)
		}
	}

	if changed {
		b.mu.Lock()
		_ = b.mem.DB().SetJSON(relayBountyEscrowsKVKey, list)
		b.mu.Unlock()
	}
	return refundedCount, refundTxIDs, errors.Join(errs...)
}

func (b *Broker) refundSingleExpiredRelayEscrow(
	ctx context.Context,
	port *chain.Port,
	esc persistedRelayBountyEscrow,
	depPKH []byte,
	lockTime uint32,
	signer contracts.CovenantSighashSigner,
) (refundTxID string, allSpent bool, err error) {
	rawBEEF, err := base64.StdEncoding.DecodeString(esc.BountyBEEFB64)
	if err != nil {
		return "", false, err
	}
	_, bountyTx, _, err := guard.ParseBEEF(rawBEEF, guard.DefaultBound)
	if err != nil || bountyTx == nil {
		return "", false, fmt.Errorf("market: parse relay bounty BEEF %s: %w", esc.BountyTxID, err)
	}
	envBytes, eErr := hex.DecodeString(esc.EnvelopeCommitHex)
	delivBytes, dErr := hex.DecodeString(esc.DeliveryCommitHex)
	if eErr != nil || dErr != nil || len(envBytes) != 32 || len(delivBytes) != 32 {
		return "", false, errors.New("market: invalid relay escrow commitment hex")
	}
	var envCommit, delivCommit [32]byte
	copy(envCommit[:], envBytes)
	copy(delivCommit[:], delivBytes)

	var unspent []contracts.RelayBountyRefundInput
	for _, slot := range esc.Slots {
		_, _, spent, fErr := port.FindSpendingTx(ctx, esc.BountyTxID, slot.Vout)
		if fErr != nil {
			return "", false, fErr
		}
		if spent {
			continue
		}
		hopPKH, hErr := hex.DecodeString(slot.HopPKHHex)
		if hErr != nil || len(hopPKH) != 20 {
			continue
		}
		unspent = append(unspent, contracts.RelayBountyRefundInput{
			BountyTx:   bountyTx,
			BountyVout: slot.Vout,
			Params: contracts.RelayBountyParams{
				HopPKH:         hopPKH,
				DepositorPKH:   depPKH,
				EnvelopeCommit: envCommit,
				DeliveryCommit: delivCommit,
				RefundAfter:    esc.RefundAfter,
			},
		})
	}
	if len(unspent) == 0 {
		return "", true, nil
	}

	refundTx, err := contracts.BuildRelayBountyRefundTx(ctx, unspent, lockTime, 0, signer)
	if err != nil {
		return "", false, err
	}
	txid, err := port.SubmitCovenantTx(ctx, refundTx)
	if err != nil {
		return "", false, err
	}
	if _, aErr := port.AdoptReceived(nwallet.WithPreverifiedTx(ctx, refundTx), refundTx); aErr != nil {
		log.Printf("market: AdoptReceived relay bounty refund tx %s warning: %v", txid, aErr)
	}
	return txid, false, nil
}

func submitCtxWithRelayHeader(ctx context.Context, relayHdr string) context.Context {
	if strings.TrimSpace(relayHdr) == "" {
		return ctx
	}
	return discovery.WithExtraSubmitHeaders(ctx, map[string]string{
		hub.RelayBountyHeader: relayHdr,
	})
}
