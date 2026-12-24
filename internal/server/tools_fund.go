package server

import (
	"bytes"
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"

	"github.com/bsv-blockchain/go-sdk/script"
	"github.com/bsv-blockchain/go-sdk/transaction"
	"github.com/bsv-blockchain/go-sdk/transaction/template/p2pkh"
	"github.com/lightwebinc/bcommon/guard"

	"github.com/kryptokrates/nektar-core/chain"
	nwallet "github.com/kryptokrates/nektar-core/wallet"
	"github.com/kryptokrates/nektar/internal/judge"

	"github.com/kryptokrates/nektar-core/sysutil"
)

// FundToolInput drives the `fund` / `node(action=fund)` tool across MCP, REST, and CLI.
type FundToolInput struct {
	Faucet     bool   `json:"faucet,omitempty"`
	Sync       bool   `json:"sync,omitempty"`
	HubURL     string `json:"hubUrl,omitempty"`
	ImportTxID string `json:"importTxid,omitempty"`
	ImportBEEF string `json:"importBeef,omitempty"`
}

func (tb *Toolbox) ExecFund(ctx context.Context, in FundToolInput) (map[string]any, error) {
	if err := requireOperatorForJudgeTool(ctx, "fund"); err != nil {
		return nil, err
	}
	ch := tb.mem.Chain()
	addr, err := ch.FundAddress()
	if err != nil {
		return nil, err
	}
	var importRes any
	if strings.TrimSpace(in.ImportBEEF) != "" {
		raw, dErr := hex.DecodeString(strings.TrimSpace(in.ImportBEEF))
		if dErr != nil {
			return nil, fmt.Errorf("fund: decode importBeef hex: %w", dErr)
		}
		importRes, err = ch.ImportBEEF(ctx, raw)
		if err != nil {
			return nil, err
		}
	} else if strings.TrimSpace(in.ImportTxID) != "" {
		importRes, err = ch.ImportTxID(ctx, in.ImportTxID)
		if err != nil {
			return nil, err
		}
	}

	var syncedAdded, syncedProved, upgradedAnchors int
	var refreshAnchorsErr string
	if in.Sync {
		if rep, sErr := ch.SyncFull(ctx); sErr == nil {
			syncedAdded, syncedProved = rep.AddedOutputs, rep.ProvedTxs
		}
		var rErr error
		upgradedAnchors, rErr = tb.mem.RefreshAnchorProofs(ctx)
		if rErr != nil {
			refreshAnchorsErr = rErr.Error()
		}
	}
	bal, _ := ch.Balance(ctx)
	spentToday, maxDay, maxFee, txCount := ch.SpendGuard().Stats()
	out := map[string]any{
		"network":         ch.Network(),
		"walletMode":      ch.WalletMode(),
		"identityPub":     ch.IdentityPubHex(),
		"address":         addr,
		"balanceSats":     bal.SpendableSats,
		"confirmedSats":   bal.ConfirmedSats,
		"unprovenSats":    bal.UnprovenSats,
		"reservedSats":    bal.ReservedSats,
		"utxos":           bal.SpendableCount,
		"fuelCount":       bal.FuelCount,
		"reserveCount":    bal.ReserveCount,
		"defaultCount":    bal.DefaultCount,
		"feeRateSatPerKB": ch.FeeRateSatPerKB(ctx),
		"syncedAdded":     syncedAdded,
		"syncedProved":    syncedProved,
		"upgradedAnchors": upgradedAnchors,
		"spendGuard": map[string]any{
			"spentToday": spentToday,
			"maxPerDay":  maxDay,
			"maxFee":     maxFee,
			"txCount":    txCount,
		},
	}
	if addr != "" {
		if qrSVG, qErr := sysutil.RenderQRSVG("bitcoin:" + addr); qErr == nil && qrSVG != "" {
			out["qrSvg"] = qrSVG
		}
	}
	if refreshAnchorsErr != "" {
		out["refreshAnchorProofsError"] = refreshAnchorsErr
	}
	if importRes != nil {
		out["imported"] = importRes
	}
	if in.Faucet {
		txid, sats, fErr := tb.requestFaucet(ctx, addr, in.HubURL)
		if fErr != nil {
			out["faucetError"] = fErr.Error()
		} else {
			out["faucetTxid"] = txid
			out["faucetSats"] = sats
			out["balanceSats"] = ch.BalanceSats() //nolint:contextcheck // BalanceSats has no ctx
		}
	}
	return out, nil
}

func (tb *Toolbox) faucetTargets(hubURL string) []string {
	if hubURL != "" {
		return []string{strings.TrimRight(hubURL, "/")}
	}
	if tb.disc == nil {
		return nil
	}
	var targets []string
	for _, h := range tb.disc.ActiveHosts() { //nolint:contextcheck // ActiveHosts has no ctx
		targets = append(targets, strings.TrimSuffix(strings.TrimRight(h, "/"), "/hub"))
	}
	return targets
}

func (tb *Toolbox) verifyFaucetBEEF(ctx context.Context, base, declaredTxID, beefHex string, declaredSats uint64, isLive bool) (uint64, error) {
	if strings.TrimSpace(beefHex) == "" {
		if isLive {
			return 0, fmt.Errorf("faucet %s returned bare txid %s without required AtomicBEEF", base, declaredTxID)
		}
		return declaredSats, nil
	}
	rawBeef, dErr := hex.DecodeString(strings.TrimSpace(beefHex))
	if dErr != nil {
		return 0, fmt.Errorf("faucet %s returned invalid beefHex: %w", base, dErr)
	}
	_, tx, txHash, pErr := guard.ParseBEEF(rawBeef, guard.DefaultBound)
	if pErr != nil {
		return 0, fmt.Errorf("faucet %s returned unparseable AtomicBEEF: %w", base, pErr)
	}
	if tx == nil || txHash == nil {
		return 0, fmt.Errorf("faucet %s returned empty AtomicBEEF transaction", base)
	}
	if !strings.EqualFold(txHash.String(), declaredTxID) {
		return 0, fmt.Errorf("faucet %s txid %s mismatches AtomicBEEF txid %s", base, declaredTxID, txHash.String())
	}
	fundScript, fsErr := tb.mem.Chain().Signer().FundScript()
	if fsErr != nil {
		return 0, fsErr
	}
	var gotSats uint64
	for _, o := range tx.Outputs {
		if o.LockingScript != nil && bytes.Equal(*o.LockingScript, *fundScript) {
			gotSats += o.Satoshis
		}
	}
	if gotSats == 0 || (declaredSats > 0 && gotSats < declaredSats) {
		return 0, fmt.Errorf("faucet %s BEEF pays %d sats to our address (< declared %d sats)", base, gotSats, declaredSats)
	}
	if !isLive {
		return gotSats, nil
	}
	if _, vErr := chain.VerifyCounterpartyPaymentBEEF(ctx, rawBeef, tb.mem.Chain().Tracker(), chain.PaymentVerifyOpts{
		ExpectedAmountSats: gotSats,
		SettleDepth:        tb.mem.Chain().SettleDepth(),
		AllowZeroConf:      true,
	}); vErr != nil {
		return 0, fmt.Errorf("faucet %s SPV verification failed: %w", base, vErr)
	}
	if tb.mem.Chain().WalletMode() == "embedded" {
		if _, impErr := tb.mem.Chain().ImportBEEF(ctx, rawBeef); impErr != nil {
			return 0, fmt.Errorf("faucet %s import verified BEEF failed: %w", base, impErr)
		}
	}
	return gotSats, nil
}

func (tb *Toolbox) handleFaucetHTTPResponse(ctx context.Context, base string, resp *http.Response, isLive bool) (txid string, sats uint64, handled bool, err error) {
	var parsed struct {
		TxID    string `json:"txid"`
		BEEFHex string `json:"beefHex"`
		Sats    uint64 `json:"sats"`
		Error   string `json:"error"`
	}
	_ = json.NewDecoder(io.LimitReader(resp.Body, 4<<20)).Decode(&parsed)
	resp.Body.Close()
	if resp.StatusCode == http.StatusOK && parsed.TxID != "" {
		gotSats, vErr := tb.verifyFaucetBEEF(ctx, base, parsed.TxID, parsed.BEEFHex, parsed.Sats, isLive)
		if vErr != nil {
			return "", 0, true, vErr
		}
		return parsed.TxID, gotSats, true, nil
	}
	if parsed.Error != "" {
		return "", 0, true, errors.New(parsed.Error)
	}
	return "", 0, false, nil
}

func (tb *Toolbox) requestFaucetFromTarget(ctx context.Context, base string, body []byte, isLive bool) (txid string, sats uint64, handled bool, err error) {
	if req, reqErr := http.NewRequestWithContext(ctx, http.MethodPost, base+"/v1/faucet", bytes.NewReader(body)); reqErr == nil {
		req.Header.Set("Content-Type", "application/json")
		if resp, doErr := tb.httpClient.Do(req); doErr == nil {
			return tb.handleFaucetHTTPResponse(ctx, base, resp, isLive)
		}
	}
	return "", 0, false, nil
}

func dripLocalTestnetFaucetBEEF(ctx context.Context, mem *judge.Service, recipientAddr string, dripSats uint64) (string, string, uint64, error) {
	if mem == nil || mem.Chain() == nil {
		return "", "", 0, errors.New("faucet: chain port unavailable")
	}
	if mem.Chain().Mainnet() {
		return "", "", 0, errors.New("faucet is disabled on mainnet")
	}
	addr, err := script.NewAddressFromString(strings.TrimSpace(recipientAddr))
	if err != nil {
		return "", "", 0, fmt.Errorf("faucet: invalid recipient address: %w", err)
	}
	lock, err := p2pkh.Lock(addr)
	if err != nil {
		return "", "", 0, err
	}
	bCtx := nwallet.WithOverrideGuard(ctx)
	tx, fee, spend, err := mem.Chain().BuildFundedTx(bCtx, []*transaction.TransactionOutput{
		{Satoshis: dripSats, LockingScript: lock},
	})
	if err != nil {
		return "", "", 0, err
	}
	txid, err := mem.Chain().Broadcast(bCtx, tx, fee, spend)
	if err != nil {
		return "", "", 0, err
	}
	if beef, bErr := tx.AtomicBEEF(false); bErr == nil {
		return txid, hex.EncodeToString(beef), dripSats, nil
	}
	return txid, "", dripSats, nil
}

func (tb *Toolbox) requestFaucet(ctx context.Context, address, hubURL string) (string, uint64, error) {
	if tb.mem.Chain().Mainnet() {
		return "", 0, errors.New("faucet is disabled on mainnet")
	}
	if tb.hubNode != nil {
		myAddr, _ := tb.mem.Chain().FundAddress()
		if !strings.EqualFold(strings.TrimSpace(address), strings.TrimSpace(myAddr)) {
			if txid, _, sats, err := dripLocalTestnetFaucetBEEF(ctx, tb.mem, address, 2000); err == nil {
				return txid, sats, nil
			}
		}
	}
	body, _ := json.Marshal(map[string]any{"address": address})
	isLive := tb.mem.Chain().Network() != "memory"
	for _, base := range tb.faucetTargets(hubURL) { //nolint:contextcheck // ActiveHosts has no ctx
		txid, sats, handled, err := tb.requestFaucetFromTarget(ctx, base, body, isLive)
		if handled {
			return txid, sats, err
		}
	}
	return "", 0, errors.New("no testnet faucet reachable (join a hub with faucet enabled or send test coins to your fee address)")
}
