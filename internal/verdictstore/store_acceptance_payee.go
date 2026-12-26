package verdictstore

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/bsv-blockchain/go-sdk/script"
	"github.com/bsv-blockchain/go-sdk/transaction"
	sdkwallet "github.com/bsv-blockchain/go-sdk/wallet"
	"github.com/kryptokrates/nektar-core/chain"
	"github.com/kryptokrates/nektar-core/core"
	"github.com/lightwebinc/bcommon/acceptance"
	"github.com/lightwebinc/bcommon/guard"
	"github.com/lightwebinc/bcommon/payee"
)

const (
	// DefaultValueDiscriminatorThresholdSats clamps LightBSV's fast-path 0-conf acceptance threshold
	// on Mainnet to 10,000 satoshis (matching Nektar's SpendGuard single-tx ceiling).
	DefaultValueDiscriminatorThresholdSats uint64 = 10_000
)

// DefaultValueDiscriminatorPolicy returns Nektar's LightBSV `bcommon/acceptance.Policy` value-discriminator:
// payments <= 10,000 sats within per-payer (10k) and global (100k) 1-hour unmined exposure limits settle
// instantly at 0-conf; larger unmined payments return HTTP 202 `ERR_PAYMENT_HELD` (`bcommon/heldpay` safe).
func DefaultValueDiscriminatorPolicy() acceptance.Policy {
	return acceptance.Policy{
		ThresholdSats: DefaultValueDiscriminatorThresholdSats,
		PayerLimit:    DefaultValueDiscriminatorThresholdSats,
		TotalLimit:    10 * DefaultValueDiscriminatorThresholdSats,
		Window:        time.Hour,
		MaxPriceAge:   time.Hour,
	}
}

// UnbroadcastBRC105Payment holds an unbroadcast (`NoSend`) AtomicBEEF BRC-105 payment header plus
// deterministic `Settle` / `Abort` callbacks so rejected/5xx/timeout calls burn zero buyer satoshis.
type UnbroadcastBRC105Payment struct {
	Header string
	TxID   string
	Settle func(ctx context.Context) error
	Abort  func(ctx context.Context) error
}

// BuildUnbroadcastBRC105PaymentWithMemo constructs a signed, SpendGuard-checked BRC-29 AtomicBEEF
// BRC-105 payment header WITHOUT broadcasting on-chain (payee-broadcasts-once on fulfillment, Fixing F-1).
func BuildUnbroadcastBRC105PaymentWithMemo(
	ctx context.Context,
	buyerChain *chain.Port,
	sellerPubHex string,
	sats uint64,
	memo string,
) (*UnbroadcastBRC105Payment, error) {
	if buyerChain == nil {
		return nil, errors.New("verdictstore: buyerChain is required")
	}
	if sats == 0 {
		return nil, errors.New("verdictstore: sats must be > 0")
	}
	sellerPub, sellerBytes, err := core.ParseStrictCompressedPubKey(strings.TrimSpace(sellerPubHex))
	if err != nil {
		return nil, fmt.Errorf("verdictstore: invalid sellerPubHex: %w", err)
	}
	prefixB64 := base64.StdEncoding.EncodeToString([]byte("nektar-verdict-v1"))
	var nonce [8]byte
	_, _ = rand.Read(nonce[:])
	suffixRaw := hex.EncodeToString(nonce[:])
	if cleanMemo := strings.TrimSpace(memo); cleanMemo != "" {
		sum := sha256.Sum256([]byte(cleanMemo))
		suffixRaw = suffixRaw + ":" + hex.EncodeToString(sum[:8])
	}
	suffixB64 := base64.StdEncoding.EncodeToString([]byte(suffixRaw))

	lockBytes := core.P2PKHLockScript(core.Hash160(sellerBytes))
	var senderPubHex string
	if bw := buyerChain.WalletInterface(); bw != nil {
		if bPub := strings.ToLower(strings.TrimSpace(buyerChain.IdentityPubHex())); bPub != "" {
			if derived, dErr := bw.GetPublicKey(ctx, sdkwallet.GetPublicKeyArgs{
				ProtocolID: brc29PaymentProtocol,
				KeyID:      prefixB64 + " " + suffixB64,
				Counterparty: sdkwallet.Counterparty{
					Type:         sdkwallet.CounterpartyTypeOther,
					Counterparty: sellerPub,
				},
			}, chain.Originator); dErr == nil && derived != nil && derived.PublicKey != nil {
				lockBytes = core.P2PKHLockScript(core.Hash160(derived.PublicKey.Compressed()))
				senderPubHex = bPub
			}
		}
	}

	lockScript := script.Script(lockBytes)
	tx, beef, feeSats, spendSats, err := buyerChain.BuildFundedTxWithMeta(
		ctx,
		[]*transaction.TransactionOutput{{Satoshis: sats, LockingScript: &lockScript}},
		fmt.Sprintf("nektar BRC-105 verdict payment (%d sats)", sats),
		[]string{"brc105", "adjudicate"},
	)
	if err != nil {
		return nil, err
	}
	txid := tx.TxID().String()
	var resID string
	if sg := buyerChain.SpendGuard(); sg != nil {
		var sgErr error
		resID, sgErr = sg.Reserve(feeSats, spendSats)
		if sgErr != nil {
			_ = buyerChain.AbortNoSend(ctx, txid)
			return nil, sgErr
		}
	}
	if tx.MerklePath != nil || len(beef) == 0 {
		if fresh, bErr := chain.SafeAtomicBEEF(tx); bErr == nil && len(fresh) > 0 {
			beef = fresh
		}
	}
	rawJSON, err := json.Marshal(brc105PaymentEnvelope{
		TxID:              txid,
		SenderIdentityKey: senderPubHex,
		DerivationPrefix:  prefixB64,
		DerivationSuffix:  suffixB64,
		Transaction:       base64.StdEncoding.EncodeToString(beef),
	})
	if err != nil {
		if sg := buyerChain.SpendGuard(); sg != nil && resID != "" {
			sg.CancelReservation(resID)
		}
		_ = buyerChain.AbortNoSend(ctx, txid)
		return nil, err
	}
	return &UnbroadcastBRC105Payment{
		Header: string(rawJSON),
		TxID:   txid,
		Settle: func(sCtx context.Context) error {
			if sg := buyerChain.SpendGuard(); sg != nil && resID != "" {
				if cErr := sg.CommitReservation(resID, txid, feeSats, spendSats); cErr != nil {
					return cErr
				}
				resID = ""
			}
			return buyerChain.MarkNoSendSubmitted(sCtx, txid)
		},
		Abort: func(aCtx context.Context) error {
			if sg := buyerChain.SpendGuard(); sg != nil && resID != "" {
				sg.CancelReservation(resID)
				resID = ""
			}
			return buyerChain.AbortNoSend(aCtx, txid)
		},
	}, nil
}

func (s *Store) acceptanceExposure() *acceptance.Exposure {
	if s == nil {
		return nil
	}
	if s.exposure != nil {
		return s.exposure
	}
	if s.mem != nil && s.mem.Chain() != nil && s.mem.Chain().AcceptanceExposure() != nil {
		return s.mem.Chain().AcceptanceExposure()
	}
	return nil
}

func (s *Store) releaseAcceptanceExposure(txid string) {
	if txid == "" {
		return
	}
	if ex := s.acceptanceExposure(); ex != nil {
		ex.Release(txid)
	}
}

func extractTxInputOutpoints(tx *transaction.Transaction) []string {
	if tx == nil {
		return nil
	}
	out := make([]string, 0, len(tx.Inputs))
	for _, in := range tx.Inputs {
		if in != nil && in.SourceTXID != nil {
			out = append(out, in.SourceTXID.String()+"."+strconv.FormatUint(uint64(in.SourceTxOutIndex), 10))
		}
	}
	return out
}

func (s *Store) decideAcceptancePolicy(
	ctx context.Context,
	parsedTx *transaction.Transaction,
	requiredSats uint64,
	queryHash string,
	env *brc105PaymentEnvelope,
) (allowFast bool, heldErr *brc105PaymentError) {
	s.mu.RLock()
	pol := s.cfg.AcceptancePolicy
	explicit := s.cfg.AllowZeroConf
	s.mu.RUnlock()

	if explicit != nil {
		return *explicit, nil
	}
	if pol == nil {
		return s.allowZeroConf(), nil
	}
	if parsedTx != nil && parsedTx.MerklePath != nil {
		return true, nil
	}
	txid := ""
	if parsedTx != nil {
		txid = parsedTx.TxID().String()
	}
	// Check double-spend input conflicts across unbroadcast accepted ledger payments (`bcommon/payee.Claims`).
	if parsedTx != nil {
		inputs := extractTxInputOutpoints(parsedTx)
		s.mu.Lock()
		refusal := payee.Accepted
		if s.payeeClaims != nil {
			refusal = s.payeeClaims.Refusal(txid, inputs)
		}
		s.mu.Unlock()
		if refusal == payee.Conflict {
			return false, &brc105PaymentError{
				Code:          "ERR_PAYMENT_CONFLICT",
				TxID:          txid,
				QueryHash:     queryHash,
				RequiredSats:  requiredSats,
				DoNotPayAgain: false,
				Message:       "Payment spends an input already claimed by another accepted payment. Submit a payment funded by unspent inputs.",
				Reason:        "verdictstore: payee.Claims detected conflicting input spend",
			}
		}
	}

	payer := "anonymous"
	if env != nil && strings.TrimSpace(env.SenderIdentityKey) != "" {
		payer = strings.ToLower(strings.TrimSpace(env.SenderIdentityKey))
	}
	vd := pol.Decide(ctx, s.acceptanceExposure(), acceptance.Request{
		Payer: payer,
		Txid:  txid,
		Sats:  requiredSats,
	})
	switch vd.Decision {
	case acceptance.Fast:
		return true, nil
	case acceptance.Hold:
		return false, &brc105PaymentError{
			HTTPStatus:      http.StatusAccepted,
			Code:            "ERR_PAYMENT_HELD",
			TxID:            txid,
			QueryHash:       queryHash,
			RequiredSats:    requiredSats,
			DoNotPayAgain:   true,
			RecordException: false,
			Message: fmt.Sprintf(
				"Payment %s (%d sats, fast-path threshold %d sats, reason=%s) is held awaiting block confirmation. Do not pay again; retry with the same transaction once mined.",
				txid, requiredSats, vd.Threshold, vd.Reason,
			),
			Reason: fmt.Sprintf("verdictstore: payment held by acceptance.Policy (%s)", vd.Reason),
		}
	default:
		return false, nil
	}
}

func (s *Store) relayHeaderTxBestEffort(ctx context.Context, rawHeader string) {
	if s == nil || s.mem == nil || s.mem.Chain() == nil {
		return
	}
	rawBeef, tx, _ := decodeHeaderBEEF(rawHeader)
	_ = rawBeef
	if tx != nil && tx.MerklePath == nil {
		_ = s.mem.Chain().RelayExternalTx(ctx, tx)
	}
}

func decodeHeaderBEEF(rawHeader string) ([]byte, *transaction.Transaction, *brc105PaymentEnvelope) {
	var env brc105PaymentEnvelope
	if json.Unmarshal([]byte(rawHeader), &env) != nil {
		return nil, nil, nil
	}
	var rawBeef []byte
	var err error
	switch {
	case strings.TrimSpace(env.Transaction) != "":
		rawBeef, err = base64.StdEncoding.DecodeString(strings.TrimSpace(env.Transaction))
	case strings.TrimSpace(env.BeefHex) != "":
		rawBeef, err = hex.DecodeString(strings.TrimSpace(env.BeefHex))
	default:
		return nil, nil, &env
	}
	if err != nil || len(rawBeef) == 0 {
		return nil, nil, &env
	}
	_, tx, _, pErr := guard.ParseBEEF(rawBeef, guard.DefaultBound)
	if pErr != nil || tx == nil {
		return nil, nil, &env
	}
	return rawBeef, tx, &env
}

func (s *Store) settleFulfilledBRC105Header(ctx context.Context, rawHeader, txID string, paidSats uint64, class string) {
	if s == nil || s.mem == nil || s.mem.Chain() == nil {
		return
	}
	rawBeef, tx, env := decodeHeaderBEEF(rawHeader)
	if tx == nil || len(rawBeef) == 0 {
		return
	}
	inputs := extractTxInputOutpoints(tx)
	var vout uint32
	if sellerPub, err := s.mem.Chain().SigningPubKey(ctx); err == nil && sellerPub != nil {
		scripts := s.buildAcceptedSellerScripts(ctx, sellerPub.Compressed(), env)
		for idx, o := range tx.Outputs {
			if o == nil || o.LockingScript == nil {
				continue
			}
			for _, sc := range scripts {
				if string(*o.LockingScript) == string(sc) {
					vout = uint32(idx) // #nosec G115 -- output count bounded by guard.ParseBEEF
					break
				}
			}
		}
	}

	s.mu.Lock()
	ledgerPath := strings.TrimSpace(s.cfg.PayeeLedgerPath)
	if s.payeeClaims != nil && len(inputs) > 0 {
		s.payeeClaims.Claim(txID, inputs)
	}
	s.mu.Unlock()

	if ledgerPath != "" && env != nil {
		rec := payee.Payment{
			Txid:              txID,
			Beef:              base64.StdEncoding.EncodeToString(rawBeef),
			OutputIndex:       vout,
			Satoshis:          paidSats,
			DerivationPrefix:  env.DerivationPrefix,
			DerivationSuffix:  env.DerivationSuffix,
			SenderIdentityKey: env.SenderIdentityKey,
			Class:             firstNonEmptyClass(class, "adjudicate"),
			Inputs:            inputs,
			At:                time.Now().Unix(),
		}
		if line, err := rec.Line(); err == nil {
			_ = appendPayeeLedgerLine(ledgerPath, line)
		}
	}

	if tx.MerklePath == nil {
		_ = s.mem.Chain().RelayExternalTx(ctx, tx)
	}
	if env != nil && env.SenderIdentityKey != "" && env.DerivationPrefix != "" && env.DerivationSuffix != "" {
		_, _ = s.mem.Chain().InternalizeBRC29(
			ctx,
			rawBeef,
			vout,
			env.DerivationPrefix,
			env.DerivationSuffix,
			env.SenderIdentityKey,
			"nektar BRC-105 payment "+txID,
			[]string{"nektar", "brc105"},
		)
	}
}

func firstNonEmptyClass(a, b string) string {
	if strings.TrimSpace(a) != "" {
		return strings.TrimSpace(a)
	}
	return b
}

func appendPayeeLedgerLine(path string, line []byte) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600) //nolint:gosec // operator ledger file
	if err != nil {
		return err
	}
	if _, err := f.Write(line); err != nil {
		_ = f.Close()
		return err
	}
	sErr := f.Sync()
	cErr := f.Close()
	return errors.Join(sErr, cErr)
}

func writeBRC105PaymentHeld(w http.ResponseWriter, requiredSats uint64, pe *brc105PaymentError) {
	w.Header().Set("Content-Type", "application/json")
	if pe.TxID != "" {
		w.Header().Set("x-bsv-payment-txid", pe.TxID)
	}
	w.WriteHeader(http.StatusAccepted)
	_ = json.NewEncoder(w).Encode(map[string]any{
		"status":           "held",
		"code":             "ERR_PAYMENT_HELD",
		"protocol":         "BRC-105",
		"txid":             pe.TxID,
		"doNotPayAgain":    true,
		"satoshisRequired": requiredSats,
		"message":          pe.Message,
	})
}
