package server

import (
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"maps"
	"strconv"
	"strings"

	"github.com/kryptokrates/nektar-core/protocol"
	"github.com/kryptokrates/nektar-core/store"
	"github.com/kryptokrates/nektar-core/sysutil"
	nwallet "github.com/kryptokrates/nektar-core/wallet"
	"github.com/kryptokrates/nektar/internal/judge"
)

// BRC29PaymentPacketKind identifies a self-contained peer-to-peer BRC-29 payment remittance JSON packet.
const BRC29PaymentPacketKind = "nektar-brc29-payment/v1"

// BRC29PaymentPacket bundles AtomicBEEF and BRC-29 derivation nonces so recipients can internalize 0-conf.
type BRC29PaymentPacket struct {
	Kind              string `json:"kind"`
	Network           string `json:"network"`
	TxID              string `json:"txid"`
	OutputIndex       uint32 `json:"outputIndex"`
	Satoshis          uint64 `json:"satoshis"`
	DerivationPrefix  string `json:"derivationPrefix"`
	DerivationSuffix  string `json:"derivationSuffix"`
	SenderIdentityKey string `json:"senderIdentityKey"`
	BEEFHex           string `json:"beefHex"`
	Description       string `json:"description,omitempty"`
}

type WalletImportInput struct {
	TxID              string              `json:"txid,omitempty"`
	BEEFHex           string              `json:"beefHex,omitempty"`
	OutputIndex       uint32              `json:"outputIndex,omitempty"`
	DerivationPrefix  string              `json:"derivationPrefix,omitempty"`
	DerivationSuffix  string              `json:"derivationSuffix,omitempty"`
	SenderIdentityKey string              `json:"senderIdentityKey,omitempty"`
	Description       string              `json:"description,omitempty"`
	Packet            *BRC29PaymentPacket `json:"packet,omitempty"`
}

type WalletSendInput struct {
	ToAddress     string `json:"toAddress,omitempty"`
	ToIdentityKey string `json:"toIdentityKey,omitempty"`
	To            string `json:"to,omitempty"`
	Sats          uint64 `json:"sats"`
	Description   string `json:"description,omitempty"`
}

type WalletSweepInput struct {
	ToAddress       string `json:"toAddress,omitempty"`
	ToIdentityKey   string `json:"toIdentityKey,omitempty"`
	To              string `json:"to,omitempty"`
	DryRun          bool   `json:"dryRun,omitempty"`
	IncludeCarriers bool   `json:"includeCarriers,omitempty"`
	RevokeCarriers  bool   `json:"revokeCarriers,omitempty"`
	MaxPerTx        int    `json:"maxPerTx,omitempty"`
}

func (tb *Toolbox) readLowAlertSats() uint64 {
	if tb == nil || tb.mem == nil || tb.mem.DB() == nil {
		return 0
	}
	raw, ok, err := tb.mem.DB().GetKV(kvWalletLowAlertSats) //nolint:contextcheck // store.DB.GetKV has no ctx
	if err != nil || !ok {
		return 0
	}
	v, pErr := strconv.ParseUint(strings.TrimSpace(raw), 10, 64)
	if pErr != nil {
		return 0
	}
	return v
}

// BuildWalletSnapshot constructs the canonical /v1/wallet telemetry map including internalized satoshis.
func (tb *Toolbox) BuildWalletSnapshot(ctx context.Context, includeQR bool) map[string]any {
	ch := tb.mem.Chain()
	addr, _ := ch.FundAddress()
	bal, _ := ch.Balance(ctx)
	spentToday, maxDay, maxFee, txCount := ch.SpendGuard().Stats()
	out := map[string]any{
		"network":                  ch.Network(),
		"custody":                  "embedded",
		"identityPub":              ch.IdentityPubHex(),
		"fundAddress":              addr,
		"balanceSats":              bal.SpendableSats,
		"confirmedSats":            bal.ConfirmedSats,
		"unprovenSats":             bal.UnprovenSats,
		"reservedSats":             bal.ReservedSats,
		"depthCappedSats":          bal.DepthCappedSats,
		"depthCappedCount":         bal.DepthCappedCount,
		"internalizedSats":         bal.InternalizedSats,
		"internalizedCount":        bal.InternalizedCount,
		"internalizedLifetimeSats": bal.InternalizedLifetimeSats,
		"internalizedActionCount":  bal.InternalizedActionCount,
		"importedLifetimeSats":     bal.ImportedLifetimeSats,
		"fundingSats":              bal.FundingSats,
		"fundingCount":             bal.FundingCount,
		"customSats":               bal.CustomSats,
		"totalSats":                bal.TotalSats,
		"utxos":                    bal.SpendableCount,
		"fuelCount":                bal.FuelCount,
		"fuelSats":                 bal.FuelSats,
		"reserveCount":             bal.ReserveCount,
		"reserveSats":              bal.ReserveSats,
		"defaultCount":             bal.DefaultCount,
		"defaultSats":              bal.DefaultSats,
		"customCount":              bal.CustomCount,
		"maxUnprovenDepth":         bal.MaxUnprovenDepth,
		"pendingTxCount":           bal.PendingTxCount,
		"feeRateSatPerKB":          ch.FeeRateSatPerKB(ctx),
		"killSwitch":               killSwitchActive(tb.mem),
		"lowAlertSats":             tb.readLowAlertSats(),
		"spendGuard": map[string]any{
			"spentToday": spentToday,
			"maxPerDay":  maxDay,
			"maxFee":     maxFee,
			"txCount":    txCount,
		},
	}
	if includeQR && addr != "" {
		if svg, err := sysutil.RenderQRSVG("bitcoin:" + addr); err == nil && svg != "" {
			out["qrSvg"] = svg
		}
	}
	return out
}

// CollectAnchorLedgerMeta joins anchored Space batches with wallet txids for accounting exports.
func (tb *Toolbox) CollectAnchorLedgerMeta() map[string]nwallet.LedgerTxContext {
	meta := make(map[string]nwallet.LedgerTxContext)
	if tb == nil || tb.mem == nil || tb.mem.DB() == nil {
		return meta
	}
	if shards, err := tb.mem.DB().ListShards(); err == nil { //nolint:contextcheck // store.DB has no ctx
		for _, sh := range shards {
			if ancs, aErr := tb.mem.DB().ListAnchors(sh); aErr == nil { //nolint:contextcheck // store.DB has no ctx
				for _, anc := range ancs {
					txid := strings.ToLower(strings.TrimSpace(anc.TxID))
					if txid != "" {
						meta[txid] = nwallet.LedgerTxContext{
							Category: "anchor",
							ItemName: anc.Shard + "#" + strconv.FormatInt(anc.N, 10),
						}
					}
				}
			}
		}
	}
	return meta
}

func (tb *Toolbox) ExecWalletBaskets(ctx context.Context) (map[string]any, error) {
	if err := tb.requireOperatorCallerAuth(ctx); err != nil {
		return nil, err
	}
	ch := tb.mem.Chain()
	baskets := ch.ListAssetBaskets(ctx)
	var totalItems int
	var totalLockedSats uint64
	for _, b := range baskets {
		totalItems += b.Count
		totalLockedSats += b.TotalSats
	}
	return map[string]any{
		"custody":         "embedded",
		"network":         ch.Network(),
		"totalItems":      totalItems,
		"totalLockedSats": totalLockedSats,
		"baskets":         baskets,
	}, nil
}

func (tb *Toolbox) ExecWalletUTXOs(ctx context.Context, basket string, limit int) (map[string]any, error) {
	if err := tb.requireOperatorCallerAuth(ctx); err != nil {
		return nil, err
	}
	basket = strings.TrimSpace(basket)
	if basket == "" {
		basket = "all"
	}
	if limit <= 0 || limit > 1000 {
		limit = 100
	}
	eng := tb.mem.Chain().Engine()
	if eng == nil {
		return nil, errEmbeddedWalletUnavailable
	}
	outs, total, err := eng.ListUTXOs(ctx, basket, false, limit, 0)
	if err != nil {
		return nil, err
	}
	return map[string]any{"basket": basket, "total": total, "utxos": outs}, nil
}

func (tb *Toolbox) ExecWalletActions(ctx context.Context, limit int) (map[string]any, error) {
	if err := tb.requireOperatorCallerAuth(ctx); err != nil {
		return nil, err
	}
	if limit <= 0 || limit > 500 {
		limit = 25
	}
	eng := tb.mem.Chain().Engine()
	if eng == nil {
		return nil, errEmbeddedWalletUnavailable
	}
	txs, total, err := eng.ListRecentActions(ctx, limit, 0)
	if err != nil {
		return nil, err
	}
	return map[string]any{"total": total, "actions": txs}, nil
}

func (tb *Toolbox) ExecWalletLedger(ctx context.Context, f nwallet.LedgerFilter) ([]nwallet.LedgerEntry, error) {
	if err := tb.requireOperatorCallerAuth(ctx); err != nil {
		return nil, err
	}
	eng := tb.mem.Chain().Engine()
	if eng == nil {
		return nil, errEmbeddedWalletUnavailable
	}
	if f.Network == "" {
		f.Network = tb.mem.Chain().Network()
	}
	return eng.ExportLedger(ctx, tb.CollectAnchorLedgerMeta(), f)
}

func (tb *Toolbox) ExecWalletPayments(ctx context.Context, limit int) (map[string]any, error) {
	if err := tb.requireOperatorCallerAuth(ctx); err != nil {
		return nil, err
	}
	if tb == nil || tb.mem == nil || tb.mem.DB() == nil {
		return nil, errors.New("store unavailable")
	}
	if limit <= 0 {
		limit = 50
	}
	sum, err := tb.mem.DB().SummarizePayments(0) //nolint:contextcheck // store.DB has no ctx
	if err != nil {
		return nil, err
	}
	list, err := tb.mem.DB().ListPayments(limit) //nolint:contextcheck // store.DB has no ctx
	if err != nil {
		return nil, err
	}
	earnedBySpace := make(map[string]store.SpaceEarnings, len(sum.BySpace))
	for _, se := range sum.BySpace {
		earnedBySpace[se.Space] = se
	}
	selling := make([]SellingSpaceItem, 0)
	for _, pol := range tb.mem.ListPublishedOfferPolicies() {
		se := earnedBySpace[pol.Shard]
		selling = append(selling, SellingSpaceItem{
			OfferID: pol.OfferID, Space: pol.Shard, PriceSats: pol.VerdictPriceSats,
			Answers: se.Answers, Sats: se.Sats, Active: true, HubURL: pol.HubURL,
		})
	}
	var mounts []judge.TrustedOfferMount
	hasPaidMounts := false
	if tb.mem.OfferStore() != nil {
		mounts = tb.mem.OfferStore().ListMounts()
		hasPaidMounts = tb.mem.OfferStore().HasActivePaidMounts()
	}
	bal, _ := tb.mem.Chain().Balance(ctx)
	lowAlert := tb.readLowAlertSats()
	activeWallet := bal.SpendableSats > 0 || bal.TotalSats > 0 || sum.CountIn > 0 || sum.CountOut > 0 || len(selling) > 0 || hasPaidMounts || lowAlert > 0
	return map[string]any{
		"ok": true, "summary": sum, "payments": list, "selling": selling,
		"mounts": mounts, "hasPaidMounts": hasPaidMounts, "lowAlertSats": lowAlert, "activeWallet": activeWallet,
	}, nil
}

func (tb *Toolbox) ExecWalletSetLowAlert(ctx context.Context, sats uint64) (map[string]any, error) {
	if err := tb.requireOperatorCallerAuth(ctx); err != nil {
		return nil, err
	}
	if tb == nil || tb.mem == nil || tb.mem.DB() == nil {
		return nil, errors.New("store unavailable")
	}
	if err := tb.mem.DB().SetKV(kvWalletLowAlertSats, strconv.FormatUint(sats, 10)); err != nil { //nolint:contextcheck // store.DB has no ctx
		return nil, err
	}
	return map[string]any{"ok": true, "lowAlertSats": sats}, nil
}

func (tb *Toolbox) ExecWalletSync(ctx context.Context) (map[string]any, error) {
	if err := tb.requireOperatorCallerAuth(ctx); err != nil {
		return nil, err
	}
	rep, sErr := tb.mem.Chain().SyncFull(ctx)
	upgraded, _ := tb.mem.RefreshAnchorProofs(ctx)
	bal, _ := tb.mem.Chain().Balance(ctx)
	if sErr != nil {
		return map[string]any{
			"ok": false, "error": sErr.Error(), "report": rep,
			"balanceSats": bal.SpendableSats, "utxos": bal.SpendableCount, "upgradedAnchors": upgraded,
		}, sErr
	}
	return map[string]any{
		"ok": true, "added": rep.AddedOutputs, "proved": rep.ProvedTxs,
		"sentWaiting": rep.SentWaiting, "abortedStale": rep.AbortedStale,
		"prunedSpent": rep.PrunedSpent, "pendingExternal": rep.PendingExternal,
		"upgradedAnchors": upgraded, "balanceSats": bal.SpendableSats,
		"confirmedSats": bal.ConfirmedSats, "unprovenSats": bal.UnprovenSats,
		"internalizedSats": bal.InternalizedSats, "utxos": bal.SpendableCount,
	}, nil
}

func (tb *Toolbox) ExecWalletImport(ctx context.Context, in WalletImportInput) (map[string]any, error) {
	if err := tb.requireOperatorCallerAuth(ctx); err != nil {
		return nil, err
	}
	if pkt := in.Packet; pkt != nil {
		if pNet := strings.TrimSpace(pkt.Network); pNet != "" {
			curNet := protocol.NormalizeNetwork(tb.mem.Chain().Network())
			wantNet := protocol.NormalizeNetwork(pNet)
			if curNet != "memory" && wantNet != "memory" && curNet != wantNet {
				return nil, fmt.Errorf("payment packet network %q mismatches active wallet network %q", pkt.Network, tb.mem.Chain().Network())
			}
		}
		if in.BEEFHex == "" {
			in.BEEFHex = pkt.BEEFHex
		}
		if in.OutputIndex == 0 {
			in.OutputIndex = pkt.OutputIndex
		}
		if in.DerivationPrefix == "" {
			in.DerivationPrefix = pkt.DerivationPrefix
		}
		if in.DerivationSuffix == "" {
			in.DerivationSuffix = pkt.DerivationSuffix
		}
		if in.SenderIdentityKey == "" {
			in.SenderIdentityKey = pkt.SenderIdentityKey
		}
		if in.Description == "" {
			in.Description = pkt.Description
		}
	}
	if strings.TrimSpace(in.BEEFHex) != "" {
		raw, err := hex.DecodeString(strings.TrimSpace(in.BEEFHex))
		if err != nil {
			return nil, fmt.Errorf("invalid beefHex: %w", err)
		}
		if in.DerivationPrefix != "" && in.DerivationSuffix != "" && in.SenderIdentityKey != "" {
			desc := firstNonEmpty(strings.TrimSpace(in.Description), "imported BRC-29 payment")
			sats, iErr := tb.mem.Chain().InternalizeBRC29(
				ctx, raw, in.OutputIndex,
				in.DerivationPrefix, in.DerivationSuffix, in.SenderIdentityKey,
				desc, []string{"import", "brc29"},
			)
			if iErr != nil {
				return nil, iErr
			}
			return map[string]any{"ok": true, "sats": sats, "protocol": "brc29"}, nil
		}
		res, iErr := tb.mem.Chain().ImportBEEF(ctx, raw)
		if iErr != nil {
			return nil, iErr
		}
		return map[string]any{"ok": true, "import": res, "protocol": "p2pkh"}, nil
	}
	if strings.TrimSpace(in.TxID) != "" {
		res, err := tb.mem.Chain().ImportTxID(ctx, strings.TrimSpace(in.TxID))
		if err != nil {
			return nil, err
		}
		return map[string]any{"ok": true, "import": res, "protocol": "txid"}, nil
	}
	return nil, errors.New("provide beefHex, packet, or txid")
}

func (tb *Toolbox) resolveDestination(ctx context.Context, to, toAddress, toIdentityKey string) (addr, idKey string, err error) {
	addr, idKey = resolveSendTarget(to, toAddress, toIdentityKey)
	if idKey == "" && strings.Contains(addr, "@") && tb.disc != nil {
		peer, rErr := tb.disc.ResolveAgentCtx(ctx, addr)
		if rErr != nil {
			return "", "", fmt.Errorf("resolve handle %s: %w", addr, rErr)
		}
		return "", peer.Pub, nil
	}
	return addr, idKey, nil
}

func (tb *Toolbox) ExecWalletSend(ctx context.Context, in WalletSendInput) (map[string]any, error) {
	if err := tb.requireOperatorCallerAuth(ctx); err != nil {
		return nil, err
	}
	toAddr, toID, err := tb.resolveDestination(ctx, in.To, in.ToAddress, in.ToIdentityKey)
	if err != nil {
		return nil, err
	}
	res, err := tb.mem.Chain().Send(ctx, nwallet.SendArgs{
		ToAddress:     toAddr,
		ToIdentityKey: toID,
		Satoshis:      in.Sats,
		Description:   in.Description,
	})
	if err != nil {
		return nil, err
	}
	out := map[string]any{
		"txid":       res.TxID,
		"satoshis":   res.Satoshis,
		"feeSats":    res.FeeSats,
		"inputCount": res.InputCount,
		"beefHex":    res.BEEFHex,
		"outputIndex": res.OutputIndex,
	}
	if res.DerivationPrefix != "" && res.DerivationSuffix != "" && res.SenderIdentityKey != "" {
		out["derivationPrefix"] = res.DerivationPrefix
		out["derivationSuffix"] = res.DerivationSuffix
		out["senderIdentityKey"] = res.SenderIdentityKey
		out["paymentPacket"] = BRC29PaymentPacket{
			Kind:              BRC29PaymentPacketKind,
			Network:           tb.mem.Chain().Network(),
			TxID:              res.TxID,
			OutputIndex:       res.OutputIndex,
			Satoshis:          res.Satoshis,
			DerivationPrefix:  res.DerivationPrefix,
			DerivationSuffix:  res.DerivationSuffix,
			SenderIdentityKey: res.SenderIdentityKey,
			BEEFHex:           res.BEEFHex,
			Description:       in.Description,
		}
	}
	return out, nil
}

func (tb *Toolbox) ExecWalletSweep(ctx context.Context, in WalletSweepInput) (*nwallet.SweepResult, error) {
	if err := tb.requireOperatorCallerAuth(ctx); err != nil {
		return nil, err
	}
	toAddr, toID, err := tb.resolveDestination(ctx, in.To, in.ToAddress, in.ToIdentityKey)
	if err != nil {
		return nil, err
	}
	return tb.mem.Chain().Sweep(ctx, nwallet.SweepArgs{
		ToAddress:       toAddr,
		ToIdentityKey:   toID,
		MaxPerTx:        in.MaxPerTx,
		OverrideGuard:   true,
		IncludeCarriers: in.IncludeCarriers,
		RevokeCarriers:  in.RevokeCarriers,
		DryRun:          in.DryRun,
	})
}

func (tb *Toolbox) ExecWalletConsolidate(ctx context.Context, in nwallet.ConsolidateArgs) (*nwallet.ConsolidateResult, error) {
	if err := tb.requireOperatorCallerAuth(ctx); err != nil {
		return nil, err
	}
	return tb.mem.Chain().Consolidate(ctx, in)
}

func (tb *Toolbox) ExecWalletFuel(ctx context.Context, target int, sats uint64) (map[string]any, error) {
	if err := tb.requireOperatorCallerAuth(ctx); err != nil {
		return nil, err
	}
	if target <= 0 {
		target = 24
	}
	if sats == 0 {
		sats = 2000
	}
	eng := tb.mem.Chain().Engine()
	if eng == nil {
		return nil, errors.New("fuel fan-out requires embedded wallet mode")
	}
	minted, err := eng.FuelKeeper().WarmFuel(ctx, target, sats)
	if err != nil {
		return nil, err
	}
	bal, _ := eng.Balance(ctx)
	actualDenom := eng.FuelDenom()
	if actualDenom == 0 {
		actualDenom = sats
	}
	return map[string]any{
		"ok": true, "minted": minted, "fuelSats": actualDenom,
		"fuelCount": bal.FuelCount, "utxos": bal.SpendableCount,
		"detail": fmt.Sprintf("minted %d fuel UTXO(s) of %d sats", minted, actualDenom),
	}, nil
}

var errEmbeddedWalletUnavailable = errors.New("embedded wallet engine unavailable")

func mergeMaps(dst, src map[string]any) map[string]any {
	if dst == nil {
		dst = make(map[string]any, len(src))
	}
	maps.Copy(dst, src)
	return dst
}
