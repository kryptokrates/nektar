package server

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/bsv-blockchain/go-sdk/auth/utils"
	"github.com/bsv-blockchain/go-sdk/transaction"
	sdkwallet "github.com/bsv-blockchain/go-sdk/wallet"
	"github.com/kryptokrates/nektar-core/chain"
	"github.com/kryptokrates/nektar-core/store"
	nwallet "github.com/kryptokrates/nektar-core/wallet"
	"github.com/lightwebinc/bcommon/acceptance"
	"github.com/lightwebinc/bcommon/bwallet"
	"github.com/lightwebinc/bcommon/guard"
	"github.com/lightwebinc/bcommon/payee"
	"github.com/lightwebinc/bstore/auth104"
	"log"
	"maps"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/kryptokrates/nektar-core/protocol"
)

// BRC105PaymentHeader is the JSON payload accepted in `x-bsv-payment` / `X-BSV-Payment` for HTTP 402 paid routes.
// Supports official LightBSV BRC-105 `{derivationPrefix, derivationSuffix, transaction}` (standard base64 AtomicBEEF
// over `bstore/auth104`), direct peer `{derivationPrefix, derivationSuffix, senderIdentityKey, beefHex}`, and
// memory-network `{txid, amountSats, inputs}` claims.
type BRC105PaymentHeader struct {
	TxID              string   `json:"txid,omitempty"`
	AmountSats        uint64   `json:"amountSats,omitempty"`
	Inputs            []string `json:"inputs,omitempty"`
	Transaction       string   `json:"transaction,omitempty"`
	BEEFHex           string   `json:"beefHex,omitempty"`
	OutputIndex       uint32   `json:"outputIndex,omitempty"`
	DerivationPrefix  string   `json:"derivationPrefix,omitempty"`
	DerivationSuffix  string   `json:"derivationSuffix,omitempty"`
	SenderIdentityKey string   `json:"senderIdentityKey,omitempty"`
}

func (a *App) withPaywall(toolName string, next http.Handler) http.Handler {
	price := a.cfg.ToolPrices[toolName]
	if price == 0 {
		return next
	}
	gated := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if _, _, _, ok := a.verifyBRC105Payment(w, r, toolName, price, map[string]any{"tool": toolName}); !ok {
			return
		}
		next.ServeHTTP(w, r)
	})
	return a.withBRC104Optional(gated)
}

func (a *App) writeBRC105Challenge(ctx context.Context, w http.ResponseWriter, price uint64, extraChallenge map[string]any) {
	addr, _ := a.mem.Chain().FundAddress()
	idPub := a.mem.Chain().IdentityPubHex()
	prefix := ""
	if wIfc := a.mem.Chain().WalletInterface(); wIfc != nil {
		prefix, _ = utils.CreateNonce(ctx, wIfc, sdkwallet.Counterparty{Type: sdkwallet.CounterpartyTypeSelf})
	}
	if prefix == "" {
		var rnd [16]byte
		_, _ = rand.Read(rnd[:])
		prefix = base64.StdEncoding.EncodeToString(rnd[:])
	}
	w.Header().Set("X-BSV-Payment-Version", "1.0")
	w.Header().Set("X-BSV-Payment-Satoshis-Required", strconv.FormatUint(price, 10))
	w.Header().Set("X-BSV-Payment-Derivation-Prefix", prefix)
	w.Header().Set("X-BSV-Payment-Destination", addr)
	w.Header().Set("X-BSV-Payment-Identity", idPub)
	w.Header().Set("X-BSV-Payment-Protocol", "BRC-105")
	body := map[string]any{
		"status":           "error",
		"code":             "ERR_PAYMENT_REQUIRED",
		"error":            "payment_required",
		"satoshisRequired": price,
		"amountSats":       price,
		"derivationPrefix": prefix,
		"destination":      addr,
		"identityKey":      idPub,
	}
	maps.Copy(body, extraChallenge)
	writeJSON(w, http.StatusPaymentRequired, body)
}

func (a *App) verifyMemoryBRC105Payment(w http.ResponseWriter, pay BRC105PaymentHeader, price uint64) (string, uint64, string, bool) {
	if a.mem.Chain().Network() != "memory" {
		writeJSON(w, http.StatusPaymentRequired, map[string]string{"error": "AtomicBEEF payment transaction is required on live networks"})
		return "", 0, "", false
	}
	if pay.TxID == "" || pay.AmountSats < price {
		writeJSON(w, http.StatusPaymentRequired, map[string]string{"error": "invalid or insufficient X-BSV-Payment"})
		return "", 0, "", false
	}
	a.payMu.Lock()
	if a.payeeClaims != nil {
		switch a.payeeClaims.Refusal(pay.TxID, pay.Inputs) {
		case payee.Replayed, payee.Conflict:
			if len(pay.Inputs) > 0 || a.payeeClaims.Refusal(pay.TxID, []string{"_"}) == payee.Replayed {
				a.payMu.Unlock()
				writeJSON(w, http.StatusConflict, map[string]any{"status": "error", "code": "ERR_PAYMENT_CONFLICT", "error": "payment_rejected"})
				return "", 0, "", false
			}
		}
	}
	a.payMu.Unlock()
	if err := a.mem.DB().ClaimPaymentAtomic(pay.TxID, pay.Inputs); err != nil { //nolint:contextcheck // store.DB.ClaimPaymentAtomic has no context parameter
		writeJSON(w, http.StatusConflict, map[string]any{
			"status": "error",
			"code":   "ERR_PAYMENT_REPLAYED",
			"error":  "payment_rejected",
			"reason": err.Error(),
		})
		return "", 0, "", false
	}
	a.payMu.Lock()
	if a.payeeClaims != nil && len(pay.Inputs) > 0 {
		a.payeeClaims.Take(pay.TxID, pay.Inputs)
	}
	a.payMu.Unlock()
	return strings.ToLower(strings.TrimSpace(pay.TxID)), pay.AmountSats, strings.ToLower(strings.TrimSpace(pay.SenderIdentityKey)), true
}

func (a *App) releasePaymentClaimLogged(txid, reason string) {
	if relErr := a.mem.DB().ReleasePaymentClaim(txid); relErr != nil { //nolint:contextcheck // store.DB.ReleasePaymentClaim has no context parameter
		log.Printf("server: release payment claim %s after %s: %v", txid, reason, relErr)
	}
}

func (a *App) buildAcceptancePolicy() (acceptance.Policy, int) {
	zeroConfMax := a.mem.Chain().ZeroConfMaxSats()
	zeroConfAgg := a.mem.Chain().ZeroConfMaxAggregateSats()
	maxAnc := a.mem.Chain().MaxUnconfirmedAncestors()
	if zeroConfAgg == 0 && zeroConfMax > 0 {
		zeroConfAgg = max(zeroConfMax*1024, 10_000_000)
	}
	if maxAnc <= 0 {
		maxAnc = chain.DefaultMaxUnconfirmedAncestors
	}
	return acceptance.Policy{
		ThresholdSats: zeroConfMax,
		Window:        acceptance.DefaultWindow,
		PayerLimit:    zeroConfAgg,
		TotalLimit:    zeroConfAgg,
	}, maxAnc
}

func (a *App) appendPayeeLedger(rec payee.Payment) {
	if strings.TrimSpace(a.cfg.DataDir) == "" {
		return
	}
	line, err := rec.Line()
	if err != nil {
		return
	}
	p := filepath.Join(a.cfg.DataDir, payee.LedgerFile)
	f, err := os.OpenFile(p, os.O_WRONLY|os.O_CREATE|os.O_APPEND, 0o600) //nolint:gosec // operator dataDir
	if err != nil {
		return
	}
	_, _ = f.Write(line)
	_ = f.Close()
}

func (a *App) decodePaymentHeaderBytes(ctx context.Context, w http.ResponseWriter, pay *BRC105PaymentHeader, who *auth104.Caller) ([]byte, bool) {
	if pay.Transaction != "" {
		if who != nil && pay.SenderIdentityKey == "" {
			pay.SenderIdentityKey = who.Hex
		}
		if who != nil {
			if wIfc := a.mem.Chain().WalletInterface(); wIfc != nil {
				issued, err := utils.VerifyNonce(ctx, pay.DerivationPrefix, wIfc, sdkwallet.Counterparty{Type: sdkwallet.CounterpartyTypeSelf})
				if err != nil || !issued {
					writeJSON(w, http.StatusBadRequest, map[string]string{
						"status":      "error",
						"code":        "ERR_INVALID_DERIVATION_PREFIX",
						"description": "this server did not issue that derivation prefix",
					})
					return nil, false
				}
			}
		}
		rawBeef, err := base64.StdEncoding.DecodeString(strings.TrimSpace(pay.Transaction))
		if err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"status": "error", "code": "ERR_MALFORMED_PAYMENT", "error": "invalid standard base64 transaction"})
			return nil, false
		}
		return rawBeef, true
	}
	if pay.BEEFHex == "" {
		return nil, true
	}
	rawBeef, err := hex.DecodeString(strings.TrimSpace(pay.BEEFHex))
	if err != nil {
		writeJSON(w, http.StatusPaymentRequired, map[string]string{"error": "invalid X-BSV-Payment beefHex"})
		return nil, false
	}
	return rawBeef, true
}

func (a *App) evaluateAcceptanceAndBroadcastOutputs(
	w http.ResponseWriter,
	r *http.Request,
	tx *transaction.Transaction,
	rawBeef []byte,
	txid, senderPub string,
	pays []acceptance.Output,
	totalPrice uint64,
) (settled bool, ok bool) {
	port := a.mem.Chain()
	if port.Network() == "memory" {
		return false, true
	}
	acceptPol, maxAnc := a.buildAcceptancePolicy()
	if tx.MerklePath == nil && nwallet.CountUnminedAncestors(tx, maxAnc+2) > maxAnc {
		writeJSON(w, http.StatusAccepted, map[string]any{
			"status":      "error",
			"code":        "ERR_PAYMENT_HELD",
			"txid":        txid,
			"reason":      "ancestor-depth",
			"description": "the payment exceeds unconfirmed ancestor cap; send it again once it is mined",
		})
		return false, false
	}
	if tx.MerklePath != nil && port.SettleDepth() > 1 {
		ver, vErr := chain.VerifyCounterpartyPaymentBEEF(r.Context(), rawBeef, port.Tracker(), chain.PaymentVerifyOpts{
			ExpectedAmountSats: totalPrice,
			SettleDepth:        port.SettleDepth(),
			Exposure:           port.AcceptanceExposure(),
		})
		if vErr != nil {
			if errors.Is(vErr, chain.ErrTrackerUnavailable) {
				writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "header tracker unavailable: " + vErr.Error()})
			} else {
				writeJSON(w, http.StatusPaymentRequired, map[string]string{"error": "payment SPV verification failed: " + vErr.Error()})
			}
			return false, false
		}
		if ver.NeedsConfirmation {
			writeJSON(w, http.StatusAccepted, map[string]any{
				"status":      "error",
				"code":        "ERR_PAYMENT_HELD",
				"txid":        txid,
				"reason":      "settle-depth",
				"description": ver.EscalationReason,
			})
			return false, false
		}
		return true, true
	}

	verifier := &acceptance.Verifier{
		Policy:   acceptPol,
		Exposure: port.AcceptanceExposure(),
		Headers:  port.Tracker(),
		Settler:  port.AcceptanceSettler(),
		Status:   port.AcceptanceStatusSources(),
	}
	verdict, vErr := verifier.Accept(r.Context(), acceptance.Payment{
		Tx:    tx,
		Payer: senderPub,
		Pays:  pays,
	})
	if vErr != nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "payment acceptance unavailable: " + vErr.Error()})
		return false, false
	}
	switch verdict.Decision {
	case acceptance.Refuse:
		if verdict.Reason == acceptance.ReasonDoubleSpent || verdict.Reason == acceptance.ReasonNetworkRefused {
			writeJSON(w, http.StatusConflict, map[string]any{
				"status": "error",
				"code":   "ERR_PAYMENT_CONFLICT",
				"error":  "payment_conflict",
				"reason": verdict.Detail,
			})
			return false, false
		}
		if verdict.Reason == acceptance.ReasonSPV && strings.Contains(strings.ToLower(verdict.Detail), "unavailable") {
			writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": verdict.Detail})
			return false, false
		}
		writeJSON(w, http.StatusPaymentRequired, map[string]string{"status": "error", "code": "ERR_PAYMENT_REFUSED", "error": verdict.String()})
		return false, false
	case acceptance.Hold:
		if verdict.Reason == acceptance.ReasonBroadcastUnknown {
			low := strings.ToLower(verdict.Detail)
			if strings.Contains(low, "double") || strings.Contains(low, "conflict") ||
				strings.Contains(low, "missing inputs") || strings.Contains(low, "missingorspent") {
				writeJSON(w, http.StatusConflict, map[string]any{
					"status": "error",
					"code":   "ERR_PAYMENT_CONFLICT",
					"error":  "payment_conflict",
					"reason": verdict.Detail,
				})
				return false, false
			}
			writeJSON(w, http.StatusServiceUnavailable, map[string]string{
				"error":  "settlement_unavailable",
				"reason": verdict.Detail,
			})
			return false, false
		}
		writeJSON(w, http.StatusAccepted, map[string]any{
			"status":      "error",
			"code":        "ERR_PAYMENT_HELD",
			"txid":        txid,
			"reason":      string(verdict.Reason),
			"description": fmt.Sprintf("the payment is held for confirmation (%s); send it again once it is mined", verdict.Reason),
		})
		return false, false
	default:
		if mon := port.AcceptanceMonitor(); mon != nil && tx.MerklePath == nil {
			mon.Watch(tx, senderPub, verdict.Sats)
		}
		return tx.MerklePath != nil, true
	}
}

func (a *App) verifyBRC29MultiPayeeOutputs(
	ctx context.Context,
	pay BRC105PaymentHeader,
	rawBeef []byte,
	price uint64,
	splits []protocol.PayeeShare,
) (
	tx *transaction.Transaction,
	txid string,
	pays []acceptance.Output,
	sellerVout uint32,
	sellerSuffix string,
	sellerShare uint64,
	hasSellerShare bool,
	inKeys []string,
	errMsg string,
) {
	_, parsedTx, txHash, err := guard.ParseBEEF(rawBeef, guard.DefaultBound)
	if err != nil || parsedTx == nil || txHash == nil {
		return nil, "", nil, 0, "", 0, false, nil, "unparseable X-BSV-Payment AtomicBEEF"
	}
	tx = parsedTx
	txid = txHash.String()
	inKeys = make([]string, 0, len(tx.Inputs))
	for _, in := range tx.Inputs {
		if in.SourceTXID != nil {
			inKeys = append(inKeys, fmt.Sprintf("%s:%d", in.SourceTXID.String(), in.SourceTxOutIndex))
		}
	}
	if pay.DerivationPrefix == "" || pay.DerivationSuffix == "" || pay.SenderIdentityKey == "" {
		return nil, "", nil, 0, "", 0, false, nil, "BRC-29 payment remittance (derivationPrefix, derivationSuffix, senderIdentityKey) is required"
	}
	selfPub := a.mem.Chain().IdentityPubHex()
	shares, sErr := protocol.ComputePayeeOutputs(price, selfPub, splits)
	if sErr != nil {
		return nil, "", nil, 0, "", 0, false, nil, "invalid royaltySplits: " + sErr.Error()
	}
	usedVout := make(map[int]bool, len(shares))
	pays = make([]acceptance.Output, 0, len(shares))
	for i, sh := range shares {
		rankSuf := pay.DerivationSuffix
		if sh.Rank > 0 {
			rankSuf = protocol.RankDerivationSuffixB64(pay.DerivationSuffix, sh.Rank)
		}
		d := &bwallet.Derivation{
			SecurityLevel:   int(bwallet.PaymentProtocol.SecurityLevel),
			Protocol:        bwallet.PaymentProtocol.Protocol,
			KeyID:           bwallet.PaymentKeyID(pay.DerivationPrefix, rankSuf),
			CounterpartyHex: pay.SenderIdentityKey,
			OwnerHex:        sh.RecipientPubHex,
		}
		derived, dErr := a.mem.Chain().Signer().DerivedScript(ctx, d)
		if dErr != nil || derived == nil {
			return nil, "", nil, 0, "", 0, false, nil, fmt.Sprintf("BRC-29 script derivation failed for payee %d", i)
		}
		matchedIdx := -1
		if len(splits) == 0 && len(shares) == 1 && uint64(pay.OutputIndex) < uint64(len(tx.Outputs)) {
			out := tx.Outputs[pay.OutputIndex]
			if out == nil || out.LockingScript == nil || !bytes.Equal(*out.LockingScript, *derived) {
				return nil, "", nil, 0, "", 0, false, nil, "BRC-29 payment output does not match derived locking script"
			}
			if out.Satoshis < sh.Satoshis {
				return nil, "", nil, 0, "", 0, false, nil, fmt.Sprintf("insufficient payment (%d < %d sats)", out.Satoshis, sh.Satoshis)
			}
			matchedIdx = int(pay.OutputIndex)
		} else {
			for idx, out := range tx.Outputs {
				if usedVout[idx] || out == nil || out.LockingScript == nil {
					continue
				}
				if bytes.Equal(*out.LockingScript, *derived) && out.Satoshis >= sh.Satoshis {
					matchedIdx = idx
					break
				}
			}
		}
		if matchedIdx < 0 {
			return nil, "", nil, 0, "", 0, false, nil, fmt.Sprintf("missing or underfunded BRC-29 split output for payee %s (%d sats)", sh.RecipientPubHex, sh.Satoshis)
		}
		usedVout[matchedIdx] = true
		pays = append(pays, acceptance.Output{
			Vout:   uint32(matchedIdx),
			Script: append([]byte(nil), (*derived)...),
			Sats:   sh.Satoshis,
		})
		if !hasSellerShare && strings.EqualFold(sh.RecipientPubHex, selfPub) {
			hasSellerShare = true
			sellerVout = uint32(matchedIdx)
			sellerSuffix = rankSuf
			sellerShare = sh.Satoshis
		}
	}
	return tx, txid, pays, sellerVout, sellerSuffix, sellerShare, hasSellerShare, inKeys, ""
}

// verifyBRC105Payment enforces LightBSV BRC-104 + BRC-105 + BRC-29 payment verification backed by
// `bstore/auth104`, `bcommon/acceptance.{Policy,Verifier,Monitor}`, and `bcommon/payee.{Claims,Payment}`.
func (a *App) verifyBRC105Payment(
	w http.ResponseWriter,
	r *http.Request,
	label string,
	price uint64,
	extraChallenge map[string]any,
) (txid string, paid uint64, senderPub string, ok bool) {
	return a.verifyBRC105PaymentWithSplits(w, r, label, price, nil, extraChallenge)
}

type preparedBRC105Payment struct {
	label          string
	price          uint64
	pay            BRC105PaymentHeader
	rawBeef        []byte
	tx             *transaction.Transaction
	txid           string
	senderLower    string
	inKeys         []string
	isMemory       bool
	isSplit        bool
	pays           []acceptance.Output
	sellerVout     uint32
	sellerSuffix   string
	sellerShare    uint64
	hasSellerShare bool
}

// prepareBRC105PaymentWithSplits cryptographically validates an X-BSV-Payment header and atomically
// reserves its txid/inputs in payment_claims WITHOUT broadcasting or internalizing on-chain yet.
// Callers MUST follow up with either commitPreparedBRC105Payment (on success) or
// abortPreparedBRC105Payment (on execution error, leaving buyer funds unbroadcast and unspent).
func (a *App) prepareBRC105PaymentWithSplits(
	w http.ResponseWriter,
	r *http.Request,
	label string,
	price uint64,
	splits []protocol.PayeeShare,
	extraChallenge map[string]any,
) (*preparedBRC105Payment, bool) {
	if len(splits) > 0 {
		ch := make(map[string]any, len(extraChallenge)+1)
		maps.Copy(ch, extraChallenge)
		ch["royaltySplits"] = splits
		extraChallenge = ch
	}
	hdr := strings.TrimSpace(r.Header.Get("X-BSV-Payment"))
	if hdr == "" {
		a.writeBRC105Challenge(r.Context(), w, price, extraChallenge)
		return nil, false
	}
	if len(hdr) > 256<<10 {
		writeJSON(w, http.StatusRequestEntityTooLarge, map[string]string{"error": "X-BSV-Payment header exceeds 256 KiB cap"})
		return nil, false
	}
	var pay BRC105PaymentHeader
	if err := json.Unmarshal([]byte(hdr), &pay); err != nil {
		writeJSON(w, http.StatusPaymentRequired, map[string]string{"error": "invalid X-BSV-Payment header"})
		return nil, false
	}
	who := brc104CallerFrom(r.Context())
	rawBeef, decOK := a.decodePaymentHeaderBytes(r.Context(), w, &pay, who)
	if !decOK {
		return nil, false
	}
	if len(rawBeef) == 0 {
		txid, paid, sender, ok := a.verifyMemoryBRC105Payment(w, pay, price) //nolint:contextcheck // ClaimPaymentAtomic has no ctx
		if !ok {
			return nil, false
		}
		return &preparedBRC105Payment{
			label:       label,
			price:       paid,
			pay:         pay,
			txid:        txid,
			senderLower: sender,
			inKeys:      pay.Inputs,
			isMemory:    true,
		}, true
	}

	mTx, mTxid, pays, sVout, sSuf, sShare, hasSeller, mKeys, errMsg := a.verifyBRC29MultiPayeeOutputs(r.Context(), pay, rawBeef, price, splits)
	if errMsg != "" {
		writeJSON(w, http.StatusPaymentRequired, map[string]string{"error": errMsg})
		return nil, false
	}
	a.payMu.Lock()
	if a.payeeClaims != nil && len(mKeys) > 0 {
		switch a.payeeClaims.Refusal(mTxid, mKeys) {
		case payee.Replayed, payee.Conflict:
			a.payMu.Unlock()
			writeJSON(w, http.StatusConflict, map[string]any{"status": "error", "code": "ERR_PAYMENT_CONFLICT", "error": "payment_rejected"})
			return nil, false
		}
	}
	a.payMu.Unlock()
	if err := a.mem.DB().ClaimPaymentAtomic(mTxid, mKeys); err != nil { //nolint:contextcheck // store.DB.ClaimPaymentAtomic has no context parameter
		writeJSON(w, http.StatusConflict, map[string]any{"status": "error", "code": "ERR_PAYMENT_REPLAYED", "error": "payment_rejected", "reason": err.Error()})
		return nil, false
	}
	return &preparedBRC105Payment{
		label:          label,
		price:          price,
		pay:            pay,
		rawBeef:        rawBeef,
		tx:             mTx,
		txid:           mTxid,
		senderLower:    strings.ToLower(strings.TrimSpace(pay.SenderIdentityKey)),
		inKeys:         mKeys,
		isSplit:        len(splits) > 0,
		pays:           pays,
		sellerVout:     sVout,
		sellerSuffix:   sSuf,
		sellerShare:    sShare,
		hasSellerShare: hasSeller,
	}, true
}

func (a *App) commitPreparedBRC105Payment(
	w http.ResponseWriter,
	r *http.Request,
	prep *preparedBRC105Payment,
) (txid string, paid uint64, senderPub string, ok bool) {
	if prep == nil {
		return "", 0, "", false
	}
	if prep.isMemory {
		return prep.txid, prep.price, prep.senderLower, true
	}
	if _, acceptOK := a.evaluateAcceptanceAndBroadcastOutputs(w, r, prep.tx, prep.rawBeef, prep.txid, prep.senderLower, prep.pays, prep.price); !acceptOK {
		a.releasePaymentClaimLogged(prep.txid, "acceptance hold/refuse")
		return "", 0, "", false
	}
	paid = prep.price
	if prep.hasSellerShare && prep.sellerShare > 0 {
		intCtx := nwallet.WithAlreadyRelayed(nwallet.WithPreverifiedTx(r.Context(), prep.tx))
		desc := "BRC-105 payment for " + prep.label
		tags := []string{"brc105", prep.label}
		if prep.isSplit {
			desc = "BRC-105 split payment for " + prep.label
			tags = []string{"brc105", "split", prep.label}
		}
		gotSats, iErr := a.mem.Chain().InternalizeBRC29(
			intCtx, prep.rawBeef, prep.sellerVout,
			prep.pay.DerivationPrefix, prep.sellerSuffix, prep.pay.SenderIdentityKey,
			desc, tags,
		)
		if iErr != nil {
			a.releasePaymentClaimLogged(prep.txid, "BRC-29 verify error")
			a.mem.Chain().ReleaseZeroConfPayment(prep.txid)
			writeJSON(w, http.StatusPaymentRequired, map[string]string{"error": "BRC-29 payment verification failed: " + iErr.Error()})
			return "", 0, "", false
		}
		if gotSats < prep.sellerShare {
			a.releasePaymentClaimLogged(prep.txid, "insufficient payment")
			a.mem.Chain().ReleaseZeroConfPayment(prep.txid)
			writeJSON(w, http.StatusPaymentRequired, map[string]string{"error": fmt.Sprintf("insufficient payment (%d < %d sats)", gotSats, prep.sellerShare)})
			return "", 0, "", false
		}
		if !prep.isSplit {
			paid = gotSats
		}
	} else if a.mem.Chain().Network() != "memory" {
		// Ensure Payee-Broadcasts-Once when host takes 0 bps (100% routed to upstream authors).
		_ = a.mem.Chain().RelayExternalTx(r.Context(), prep.tx)
	}
	a.payMu.Lock()
	if a.payeeClaims != nil && len(prep.inKeys) > 0 {
		a.payeeClaims.Take(prep.txid, prep.inKeys)
	}
	a.payMu.Unlock()
	if !prep.isSplit {
		a.appendPayeeLedger(payee.Payment{
			Txid:              prep.txid,
			Beef:              base64.StdEncoding.EncodeToString(prep.rawBeef),
			OutputIndex:       prep.sellerVout,
			Satoshis:          paid,
			DerivationPrefix:  prep.pay.DerivationPrefix,
			DerivationSuffix:  prep.sellerSuffix,
			SenderIdentityKey: prep.senderLower,
			Class:             prep.label,
			Inputs:            prep.inKeys,
			At:                time.Now().Unix(),
		})
	}
	earnedSats := paid
	if prep.isSplit {
		earnedSats = 0
		if prep.hasSellerShare {
			earnedSats = prep.sellerShare
		}
	}
	if earnedSats > 0 && prep.txid != "" && a.mem != nil && a.mem.DB() != nil {
		if err := a.mem.DB().RecordPayment(store.PaymentRecord{
			Direction: store.PaymentDirIn,
			Sats:      earnedSats,
			Space:     prep.label,
			TxID:      prep.txid,
			Kind:      store.PaymentKindAnswer,
		}); err != nil {
			log.Printf("brc105: record incoming payment %s failed: %v", prep.txid, err)
		}
	}
	w.Header().Set("X-Bsv-Payment-Satoshis-Paid", strconv.FormatUint(paid, 10))
	return prep.txid, paid, prep.senderLower, true
}

func (a *App) verifyBRC105PaymentWithSplits(
	w http.ResponseWriter,
	r *http.Request,
	label string,
	price uint64,
	splits []protocol.PayeeShare,
	extraChallenge map[string]any,
) (txid string, paid uint64, senderPub string, ok bool) {
	prep, ok := a.prepareBRC105PaymentWithSplits(w, r, label, price, splits, extraChallenge)
	if !ok {
		return "", 0, "", false
	}
	return a.commitPreparedBRC105Payment(w, r, prep)
}
