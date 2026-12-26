package verdictstore

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/bsv-blockchain/go-sdk/transaction"
	sdkwallet "github.com/bsv-blockchain/go-sdk/wallet"
	"github.com/kryptokrates/nektar-core/chain"
	"github.com/kryptokrates/nektar-core/core"
	"github.com/kryptokrates/nektar-core/store"
	"github.com/kryptokrates/nektar/internal/judge"
	"github.com/lightwebinc/bcommon/guard"
)

const (
	kindBRC105ChannelState = "brc105-channel-state"
	channelBuyerDomainV1   = "nektar:channel:buyer:v1"
	channelSellerDomainV1  = "nektar:channel:seller:v1"
)

// MemoryPaymentClaim is accepted ONLY on Network=="memory" unit tests in place of live AtomicBEEF.
type MemoryPaymentClaim struct {
	TxID       string   `json:"txid,omitempty"`
	AmountSats uint64   `json:"amountSats,omitempty"`
	Inputs     []string `json:"inputs,omitempty"`
}

// ChannelVoucher implements Paper §5 streaming payment channels with dual-sided signed metering:
// both buyer and seller sign cumulative unit counters, and settlement uses min(BuyerUnits, SellerUnits).
type ChannelVoucher struct {
	ChannelID      string `json:"channelId"`
	FundingTxID    string `json:"fundingTxId,omitempty"`
	FundingBEEF    string `json:"fundingBeef,omitempty"`
	BuyerPubHex    string `json:"buyerPubHex"`
	SellerPubHex   string `json:"sellerPubHex"`
	MaxDepositSats uint64 `json:"maxDepositSats"`
	Seq            uint64 `json:"seq"`
	BuyerUnits     uint64 `json:"buyerUnits"`
	BuyerSats      uint64 `json:"buyerSats"`
	SellerUnits    uint64 `json:"sellerUnits,omitempty"`
	SellerSats     uint64 `json:"sellerSats,omitempty"`
	AgreedUnits    uint64 `json:"agreedUnits,omitempty"`
	QueryHash      string `json:"queryHash,omitempty"`
	BuyerSigHex    string `json:"buyerSigHex"`
	SellerSigHex   string `json:"sellerSigHex,omitempty"`
}

type channelLedgerState struct {
	ChannelID      string `json:"channelId"`
	FundingTxID    string `json:"fundingTxId"`
	BuyerPubHex    string `json:"buyerPubHex"`
	SellerPubHex   string `json:"sellerPubHex"`
	MaxDepositSats uint64 `json:"maxDepositSats"`
	Seq            uint64 `json:"seq"`
	BuyerUnits     uint64 `json:"buyerUnits"`
	SellerUnits    uint64 `json:"sellerUnits"`
	AgreedUnits    uint64 `json:"agreedUnits"`
	SettledSats    uint64 `json:"settledSats"`
	UpdatedAtUnix  int64  `json:"updatedAtUnix"`
}

// ChannelBuyerDigest computes the canonical 32-byte digest signed by the buyer on each voucher update.
func ChannelBuyerDigest(v ChannelVoucher) []byte {
	sum := sha256.Sum256(core.Concat(
		[]byte(channelBuyerDomainV1),
		core.Field([]byte(strings.TrimSpace(v.ChannelID))),
		core.Field([]byte(strings.ToLower(strings.TrimSpace(v.BuyerPubHex)))),
		core.Field([]byte(strings.ToLower(strings.TrimSpace(v.SellerPubHex)))),
		core.U64LE(v.MaxDepositSats),
		core.U64LE(v.Seq),
		core.U64LE(v.BuyerUnits),
		core.U64LE(v.BuyerSats),
		core.Field([]byte(strings.TrimSpace(v.QueryHash))),
	))
	return sum[:]
}

// ChannelSellerDigest computes the canonical 32-byte dual-metered countersignature digest over min(buyer, seller).
func ChannelSellerDigest(v ChannelVoucher) []byte {
	sum := sha256.Sum256(core.Concat(
		[]byte(channelSellerDomainV1),
		core.Field([]byte(strings.TrimSpace(v.ChannelID))),
		core.Field([]byte(strings.ToLower(strings.TrimSpace(v.SellerPubHex)))),
		core.U64LE(v.Seq),
		core.U64LE(v.BuyerUnits),
		core.U64LE(v.SellerUnits),
		core.U64LE(v.AgreedUnits),
		core.U64LE(v.SellerSats),
		core.Field([]byte(strings.TrimSpace(v.QueryHash))),
	))
	return sum[:]
}

// SignChannelVoucherBuyer signs a buyer-side streaming ChannelVoucher update with buyerChain.
func SignChannelVoucherBuyer(ctx context.Context, buyerChain *chain.Port, v ChannelVoucher) (ChannelVoucher, error) {
	if buyerChain == nil {
		return ChannelVoucher{}, errors.New("verdictstore: buyerChain required")
	}
	if v.BuyerPubHex == "" {
		pubHex, err := buyerChain.SigningPubKeyHex(ctx)
		if err != nil {
			return ChannelVoucher{}, err
		}
		v.BuyerPubHex = strings.ToLower(strings.TrimSpace(pubHex))
	}
	sig, err := buyerChain.SignDigest(ctx, ChannelBuyerDigest(v))
	if err != nil {
		return ChannelVoucher{}, err
	}
	v.BuyerSigHex = strings.ToLower(hex.EncodeToString(sig))
	return v, nil
}

// VerifyChannelMeterVoucher verifies the server countersignature and dual-sided min(buyer, seller) rule.
func VerifyChannelMeterVoucher(v ChannelVoucher) error {
	wantAgreed := min(v.BuyerUnits, v.SellerUnits)
	if v.AgreedUnits != wantAgreed {
		return fmt.Errorf("verdictstore: agreedUnits %d != min(buyer=%d, seller=%d)", v.AgreedUnits, v.BuyerUnits, v.SellerUnits)
	}
	sigBytes, err := hex.DecodeString(strings.TrimSpace(v.SellerSigHex))
	if err != nil || len(sigBytes) == 0 {
		return errors.New("verdictstore: invalid sellerSigHex on meter voucher")
	}
	return core.FastVerifyStrictBytes(strings.ToLower(strings.TrimSpace(v.SellerPubHex)), sigBytes, ChannelSellerDigest(v))
}

func (s *Store) replayChannelStates() map[string]channelLedgerState {
	if s == nil {
		return nil
	}
	s.ensureStateHydratedLocked()
	return s.channelCache
}

func peekChannelID(rawHeader string) string {
	var hdr struct {
		ChannelID string `json:"channelId"`
	}
	_ = json.Unmarshal([]byte(rawHeader), &hdr)
	return strings.TrimSpace(hdr.ChannelID)
}

func (s *Store) verifyChannelVoucherHeader(ctx context.Context, rawHeader string, requiredSats uint64, unitsRequested uint64, qHash string) (*ChannelVoucher, error) {
	unitsRequested = max(unitsRequested, 1)
	var v ChannelVoucher
	if err := json.Unmarshal([]byte(rawHeader), &v); err != nil {
		return nil, &brc105PaymentError{Code: "ERR_CHANNEL_INVALID", Message: "Malformed payment channel voucher.", Reason: err.Error()}
	}
	v.ChannelID = strings.TrimSpace(v.ChannelID)
	v.BuyerPubHex = strings.ToLower(strings.TrimSpace(v.BuyerPubHex))
	v.SellerPubHex = strings.ToLower(strings.TrimSpace(v.SellerPubHex))
	if v.ChannelID == "" || v.Seq == 0 || v.MaxDepositSats == 0 {
		return nil, &brc105PaymentError{Code: "ERR_CHANNEL_INVALID", Message: "Channel voucher requires channelId, seq > 0, and maxDepositSats > 0.", Reason: "missing channel fields"}
	}
	sellerPub, err := s.mem.Chain().SigningPubKeyHex(ctx)
	if err != nil || !strings.EqualFold(strings.TrimSpace(sellerPub), v.SellerPubHex) {
		return nil, &brc105PaymentError{Code: "ERR_CHANNEL_WRONG_SELLER", Message: "Channel voucher sellerPubHex mismatches this server.", Reason: "wrong channel seller"}
	}
	v.QueryHash = strings.TrimSpace(v.QueryHash)
	if v.QueryHash != "" && !strings.EqualFold(v.QueryHash, qHash) {
		return nil, &brc105PaymentError{Code: "ERR_CHANNEL_QUERY_MISMATCH", Message: "Channel voucher queryHash mismatches this request.", Reason: "channel queryHash mismatch"}
	}
	if v.QueryHash == "" && qHash != "" {
		v.QueryHash = qHash
	}
	sigBytes, dErr := hex.DecodeString(strings.TrimSpace(v.BuyerSigHex))
	if dErr != nil || core.FastVerifyStrictBytes(v.BuyerPubHex, sigBytes, ChannelBuyerDigest(v)) != nil {
		return nil, &brc105PaymentError{Code: "ERR_CHANNEL_BAD_SIG", Message: "Channel voucher buyer signature invalid.", Reason: "invalid channel buyer sig"}
	}
	if err := s.validateChannelVoucherState(ctx, &v, requiredSats, unitsRequested); err != nil {
		return nil, err
	}
	return &v, nil
}

func (s *Store) validateChannelVoucherState(ctx context.Context, v *ChannelVoucher, requiredSats uint64, unitsRequested uint64) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	states := s.replayChannelStates()
	prev, exists := states[v.ChannelID]
	if !exists {
		if err := s.validateNewChannelOpening(ctx, v, requiredSats, states); err != nil {
			return err
		}
	} else {
		if err := validateChannelContinuation(prev, v); err != nil {
			return err
		}
	}
	if v.BuyerSats > v.MaxDepositSats {
		return &brc105PaymentError{Code: "ERR_CHANNEL_DEPLETED", Message: "Channel cumulative charge exceeds funded deposit; open a new channel.", Reason: "buyerSats > maxDepositSats"}
	}
	if v.BuyerSats < prev.SettledSats+requiredSats || v.BuyerUnits < prev.AgreedUnits+unitsRequested {
		return &brc105PaymentError{Code: "ERR_CHANNEL_UNDERPAID", Message: "Channel voucher increment below required units/sats.", Reason: "channel increment insufficient"}
	}
	return nil
}

func (s *Store) validateNewChannelOpening(ctx context.Context, v *ChannelVoucher, requiredSats uint64, states map[string]channelLedgerState) error {
	if v.MaxDepositSats < requiredSats {
		return &brc105PaymentError{Code: "ERR_CHANNEL_UNDERFUNDED", Message: "Channel deposit below required satoshis.", Reason: "maxDepositSats < requiredSats"}
	}
	txID, err := s.resolveChannelFundingTxID(ctx, v)
	if err != nil {
		return err
	}
	v.FundingTxID = txID
	if s.isTxAlreadyUsedForPaymentLocked(v.FundingTxID, states) {
		return ErrBRC105PaymentReplayed
	}
	return nil
}

func (s *Store) resolveChannelFundingTxID(ctx context.Context, v *ChannelVoucher) (string, error) {
	if s.mem.Chain().Network() == "memory" {
		txID := strings.TrimSpace(v.FundingTxID)
		if txID == "" {
			return "", &brc105PaymentError{Code: "ERR_CHANNEL_MISSING_FUNDING", Message: "Channel fundingTxId required.", Reason: "missing fundingTxId"}
		}
		return txID, nil
	}
	rawBeef, bErr := hex.DecodeString(strings.TrimSpace(v.FundingBEEF))
	if bErr != nil || len(rawBeef) == 0 {
		return "", &brc105PaymentError{Code: "ERR_CHANNEL_MISSING_FUNDING", Message: "Channel opening requires fundingBeef on live networks.", Reason: "missing fundingBeef"}
	}
	_, parsedTx, _, pErr := guard.ParseBEEF(rawBeef, guard.DefaultBound)
	if pErr != nil || parsedTx == nil {
		return "", &brc105PaymentError{Code: "ERR_CHANNEL_FUNDING_INVALID", Message: "Channel opening fundingBeef could not be parsed.", Reason: fmt.Sprintf("parse BEEF: %v", pErr)}
	}
	txID, _, spvErr := s.verifyLiveSPVToSeller(ctx, rawBeef, parsedTx, v.MaxDepositSats, v.QueryHash, s.allowZeroConfLocked())
	if spvErr != nil {
		return "", spvErr
	}
	return txID, nil
}

func (s *Store) verifyLiveSPVToSeller(
	ctx context.Context,
	rawBeef []byte,
	parsedTx *transaction.Transaction,
	requiredSats uint64,
	queryHash string,
	acceptZeroConf bool,
) (string, uint64, *brc105PaymentError) {
	return s.verifyLiveSPVToSellerWithEnv(ctx, brc105SPVInput{
		rawBeef: rawBeef, parsedTx: parsedTx, requiredSats: requiredSats, queryHash: queryHash, acceptZeroConf: acceptZeroConf,
	})
}

type brc105SPVInput struct {
	rawBeef        []byte
	parsedTx       *transaction.Transaction
	requiredSats   uint64
	queryHash      string
	acceptZeroConf bool
	env            *brc105PaymentEnvelope
}

func (s *Store) verifyLiveSPVToSellerWithEnv(ctx context.Context, in brc105SPVInput) (string, uint64, *brc105PaymentError) {
	rawBeef, parsedTx, requiredSats, queryHash, acceptZeroConf, env := in.rawBeef, in.parsedTx, in.requiredSats, in.queryHash, in.acceptZeroConf, in.env
	parsedTxID := parsedTx.TxID().String()
	pv, err := s.mem.Chain().VerifyPaymentBEEF(ctx, rawBeef, chain.PaymentVerifyOpts{
		ExpectedAmountSats:       requiredSats,
		AllowZeroConf:            acceptZeroConf,
		ZeroConfMaxSats:          max(requiredSats, 10_000_000),
		ZeroConfMaxAggregateSats: max(requiredSats*128, 100_000_000),
		MaxUnconfirmedAncestors:  chain.DefaultMaxUnconfirmedAncestors,
		TrackOnZeroConf:          acceptZeroConf,
	})
	if err != nil {
		return "", 0, &brc105PaymentError{
			Code:            "ERR_PAYMENT_PENDING",
			TxID:            parsedTxID,
			QueryHash:       queryHash,
			RequiredSats:    requiredSats,
			DoNotPayAgain:   true,
			RecordException: true,
			Message:         fmt.Sprintf("We could not verify payment %s yet. Your request is on hold and nothing was delivered. Do not pay again until this payment is checked or confirmed.", parsedTxID),
			Reason:          fmt.Sprintf("verdictstore: BRC-105 payment SPV verification failed: %v", err),
		}
	}
	if pv == nil || pv.Tx == nil || (!pv.SettledAtDepth && !pv.ZeroConfEligible) {
		return "", 0, &brc105PaymentError{
			Code:            "ERR_PAYMENT_PENDING",
			TxID:            parsedTxID,
			QueryHash:       queryHash,
			RequiredSats:    requiredSats,
			DoNotPayAgain:   true,
			RecordException: true,
			Message:         fmt.Sprintf("Payment %s is still awaiting required confirmation. Your request is on hold and nothing was delivered. Please do not pay again; retry this same transaction once confirmed.", parsedTxID),
			Reason:          "verdictstore: BRC-105 payment SPV verification failed: transaction not settled or zero-conf eligible",
		}
	}
	sellerPub, err := s.mem.Chain().SigningPubKey(ctx)
	if err != nil || sellerPub == nil {
		return "", 0, &brc105PaymentError{
			Code:            "ERR_PAYMENT_PENDING",
			TxID:            pv.TxID,
			QueryHash:       queryHash,
			RequiredSats:    requiredSats,
			DoNotPayAgain:   true,
			RecordException: true,
			Message:         "Payment payee key is temporarily unavailable. Nothing was delivered and your transaction was recorded. Please do not pay again; retry shortly.",
			Reason:          "verdictstore: seller signing pubkey unavailable",
		}
	}
	acceptedScripts := s.buildAcceptedSellerScripts(ctx, sellerPub.Compressed(), env)
	observedMax, paidSats := matchSellerOutputs(pv.Tx.Outputs, acceptedScripts, requiredSats)
	if paidSats < requiredSats {
		return "", 0, &brc105PaymentError{
			Code:            "ERR_PAYMENT_UNDERPAID",
			TxID:            pv.TxID,
			QueryHash:       queryHash,
			RequiredSats:    requiredSats,
			ObservedSats:    observedMax,
			DoNotPayAgain:   true,
			RecordException: true,
			Message:         fmt.Sprintf("Payment %s paid %d sats to this node, below the %d sats required. Nothing was delivered and the mismatch was logged for reconciliation. Do not pay again until you verify the recipient and quoted amount.", pv.TxID, observedMax, requiredSats),
			Reason:          fmt.Sprintf("verdictstore: BRC-105 payment outputs do not pay >= %d sats to judge P2PKH", requiredSats),
		}
	}
	return pv.TxID, paidSats, nil
}

func (s *Store) isTxAlreadyUsedForPaymentLocked(txID string, states map[string]channelLedgerState) bool {
	if txID == "" {
		return false
	}
	if _, seen := s.replayBRC105TxMeta()[txID]; seen {
		return true
	}
	for _, st := range states {
		if strings.EqualFold(strings.TrimSpace(st.FundingTxID), txID) {
			return true
		}
	}
	return false
}

func validateChannelContinuation(prev channelLedgerState, v *ChannelVoucher) error {
	if !strings.EqualFold(prev.BuyerPubHex, v.BuyerPubHex) {
		return &brc105PaymentError{Code: "ERR_CHANNEL_WRONG_BUYER", Message: "Channel buyerPubHex mismatch.", Reason: "channel buyer mismatch"}
	}
	if v.Seq <= prev.Seq {
		return ErrBRC105PaymentReplayed
	}
	if v.MaxDepositSats != prev.MaxDepositSats {
		return &brc105PaymentError{Code: "ERR_CHANNEL_INVALID", Message: "Channel maxDepositSats cannot change after opening.", Reason: "maxDepositSats changed"}
	}
	return nil
}

func (s *Store) tryServeChannelPayment(
	w http.ResponseWriter,
	r *http.Request,
	next http.Handler,
	charge brc105MeterCharge,
) (bool, *brc105PaymentError) {
	if chID := peekChannelID(charge.Header); chID != "" {
		release := s.acquireBRC105TxLock("chan:" + chID)
		defer release()
	}
	chVoucher, cErr := s.verifyChannelVoucherHeader(r.Context(), charge.Header, charge.RequiredSats, uint64(max(charge.QueryCount, 1)), charge.QueryHash) // #nosec G115 -- guarded >= 1
	if errors.Is(cErr, ErrBRC105PaymentReplayed) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusConflict)
		_ = json.NewEncoder(w).Encode(map[string]any{
			"code":          "ERR_PAYMENT_REPLAYED",
			"doNotPayAgain": true,
			"error":         cErr.Error(),
		})
		return true, nil
	}
	if cErr != nil || chVoucher == nil {
		if pe, ok := errors.AsType[*brc105PaymentError](cErr); ok {
			return false, pe
		}
		return false, nil
	}
	bw := &bufferedChannelResponseWriter{hdr: make(http.Header)}
	paidCtx := context.WithValue(r.Context(), brc105PaidCtxKey{}, BRC105PaymentContext{
		TxID:       chVoucher.FundingTxID,
		PaidSats:   charge.RequiredSats,
		QueryHash:  charge.QueryHash,
		QueryCount: charge.QueryCount,
	})
	next.ServeHTTP(bw, r.WithContext(paidCtx))
	if bw.status == 0 {
		bw.status = http.StatusOK
	}
	if settled, fErr := s.finalizeChannelVoucher(r.Context(), chVoucher, uint64(max(charge.QueryCount, 1)), charge.RequiredSats, bw.status); fErr == nil && settled != nil { // #nosec G115 -- guarded >= 1
		writeChannelResponseHeader(w, settled)
	}
	for k, vals := range bw.hdr {
		for _, val := range vals {
			w.Header().Add(k, val)
		}
	}
	w.WriteHeader(bw.status)
	_, _ = w.Write(bw.buf.Bytes())
	return true, nil
}

func (s *Store) finalizeChannelVoucher(ctx context.Context, v *ChannelVoucher, unitsServed uint64, requiredSats uint64, status int) (*ChannelVoucher, error) {
	if v == nil || status < 200 || status >= 300 {
		return nil, nil
	}
	if unitsServed == 0 {
		unitsServed = 1
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	prev := s.replayChannelStates()[v.ChannelID]
	newSellerUnits := prev.SellerUnits + unitsServed
	agreed := min(v.BuyerUnits, newSellerUnits)
	settled := prev.SettledSats + requiredSats
	if settled > v.BuyerSats {
		settled = v.BuyerSats
	}
	v.SellerUnits = newSellerUnits
	v.AgreedUnits = agreed
	v.SellerSats = settled
	sig, err := s.mem.Chain().SignDigest(ctx, ChannelSellerDigest(*v))
	if err != nil {
		return nil, err
	}
	v.SellerSigHex = strings.ToLower(hex.EncodeToString(sig))
	st := channelLedgerState{
		ChannelID:      v.ChannelID,
		FundingTxID:    v.FundingTxID,
		BuyerPubHex:    v.BuyerPubHex,
		SellerPubHex:   v.SellerPubHex,
		MaxDepositSats: v.MaxDepositSats,
		Seq:            v.Seq,
		BuyerUnits:     v.BuyerUnits,
		SellerUnits:    newSellerUnits,
		AgreedUnits:    agreed,
		SettledSats:    settled,
		UpdatedAtUnix:  time.Now().Unix(),
	}
	if st.FundingTxID == "" {
		st.FundingTxID = prev.FundingTxID
	}
	if err := s.mem.AppendKeyedStateFrag(ctx, judge.AccessLogShard, kindBRC105ChannelState, v.ChannelID, st); err != nil {
		return nil, err
	}
	s.channelCache[v.ChannelID] = st
	return v, nil
}

func (s *Store) verifyMemoryClaimHeader(rawHeader string, requiredSats uint64) (string, uint64, error) {
	if s.mem == nil || s.mem.Chain() == nil || !strings.EqualFold(s.mem.Chain().Network(), "memory") {
		return "", 0, &brc105PaymentError{
			Code:    "ERR_PAYMENT_INVALID",
			Message: "AtomicBEEF transaction is required on live networks.",
			Reason:  "verdictstore: non-BEEF claim rejected on live network",
		}
	}
	var mc MemoryPaymentClaim
	if err := json.Unmarshal([]byte(rawHeader), &mc); err != nil || strings.TrimSpace(mc.TxID) == "" {
		return "", 0, &brc105PaymentError{
			Code:    "ERR_PAYMENT_INVALID",
			Message: "Malformed payment claim JSON.",
			Reason:  "verdictstore: invalid memory payment claim",
		}
	}
	if mc.AmountSats < requiredSats {
		return "", 0, &brc105PaymentError{
			Code:         "ERR_PAYMENT_UNDERPAID",
			TxID:         mc.TxID,
			RequiredSats: requiredSats,
			ObservedSats: mc.AmountSats,
			Message:      fmt.Sprintf("Payment paid %d sats below %d required.", mc.AmountSats, requiredSats),
			Reason:       fmt.Sprintf("verdictstore: payment %d < required %d", mc.AmountSats, requiredSats),
		}
	}
	if err := s.mem.DB().ClaimPaymentAtomic(strings.TrimSpace(mc.TxID), mc.Inputs); err != nil {
		if errors.Is(err, store.ErrPaymentClaimReplay) || errors.Is(err, store.ErrPaymentClaimConflict) {
			return "", 0, ErrBRC105PaymentReplayed
		}
		return "", 0, err
	}
	return strings.TrimSpace(mc.TxID), mc.AmountSats, nil
}

func writeChannelResponseHeader(w http.ResponseWriter, v *ChannelVoucher) {
	if w == nil || v == nil {
		return
	}
	if raw, err := json.Marshal(v); err == nil {
		w.Header().Set("X-Nektar-Meter-Voucher", string(raw))
		w.Header().Set("x-nektar-meter-agreed-units", strconv.FormatUint(v.AgreedUnits, 10))
		w.Header().Set("x-bsv-payment-satoshis-paid", strconv.FormatUint(v.SellerSats, 10))
	}
}

type bufferedChannelResponseWriter struct {
	hdr    http.Header
	status int
	buf    bytes.Buffer
}

func (bw *bufferedChannelResponseWriter) Header() http.Header { return bw.hdr }
func (bw *bufferedChannelResponseWriter) WriteHeader(code int) {
	bw.status = code
}
func (bw *bufferedChannelResponseWriter) Write(p []byte) (int, error) {
	if bw.status == 0 {
		bw.status = http.StatusOK
	}
	return bw.buf.Write(p)
}

func (s *Store) buildAcceptedSellerScripts(ctx context.Context, sellerPubBytes []byte, env *brc105PaymentEnvelope) [][]byte {
	accepted := [][]byte{core.P2PKHLockScript(core.Hash160(sellerPubBytes))}
	if idPubHex := strings.TrimSpace(s.mem.Chain().IdentityPubHex()); idPubHex != "" {
		if _, idBytes, idErr := core.ParseStrictCompressedPubKey(idPubHex); idErr == nil {
			accepted = append(accepted, core.P2PKHLockScript(core.Hash160(idBytes)))
		}
	}
	if env == nil || strings.TrimSpace(env.SenderIdentityKey) == "" ||
		strings.TrimSpace(env.DerivationPrefix) == "" || strings.TrimSpace(env.DerivationSuffix) == "" {
		return accepted
	}
	keyID := strings.TrimSpace(env.DerivationPrefix) + " " + strings.TrimSpace(env.DerivationSuffix)
	senderPub, _, pErr := core.ParseStrictCompressedPubKey(strings.TrimSpace(env.SenderIdentityKey))
	if pErr != nil {
		return accepted
	}
	if w := s.mem.Chain().WalletInterface(); w != nil {
		forSelf := true
		if derived, dErr := w.GetPublicKey(ctx, sdkwallet.GetPublicKeyArgs{
			ProtocolID:   brc29PaymentProtocol,
			KeyID:        keyID,
			Counterparty: sdkwallet.Counterparty{Type: sdkwallet.CounterpartyTypeOther, Counterparty: senderPub},
			ForSelf:      &forSelf,
		}, chain.Originator); dErr == nil && derived != nil && derived.PublicKey != nil {
			accepted = append([][]byte{core.P2PKHLockScript(core.Hash160(derived.PublicKey.Compressed()))}, accepted...)
		}
	}
	if sigDerived, sErr := s.mem.Chain().DeriveSigningBRC29PayeePubKey(env.SenderIdentityKey, keyID); sErr == nil && sigDerived != nil {
		accepted = append([][]byte{core.P2PKHLockScript(core.Hash160(sigDerived.Compressed()))}, accepted...)
	}
	return accepted
}

func matchSellerOutputs(outputs []*transaction.TransactionOutput, acceptedScripts [][]byte, requiredSats uint64) (observedMax, paidSats uint64) {
	for _, out := range outputs {
		if out == nil || out.LockingScript == nil || !outputMatchesAnyScript(*out.LockingScript, acceptedScripts) {
			continue
		}
		if out.Satoshis > observedMax {
			observedMax = out.Satoshis
		}
		if out.Satoshis >= requiredSats {
			return observedMax, out.Satoshis
		}
	}
	return observedMax, 0
}

func outputMatchesAnyScript(lockScript []byte, acceptedScripts [][]byte) bool {
	for _, want := range acceptedScripts {
		if bytes.Equal(lockScript, want) {
			return true
		}
	}
	return false
}
