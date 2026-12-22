package verdictstore

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/bsv-blockchain/go-sdk/script"
	"github.com/bsv-blockchain/go-sdk/transaction"
	"github.com/kryptokrates/nektar-core/chain"
	"github.com/kryptokrates/nektar-core/core"
	"github.com/lightwebinc/bcommon/guard"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"
)

type checkoutAuthorizedCtxKey struct{}

// CheckoutAuthorizedFromContext reports whether MeteredAdjudicateMiddleware verified an X-Nektar-Checkout-Token.
func CheckoutAuthorizedFromContext(ctx context.Context) bool {
	ok, _ := ctx.Value(checkoutAuthorizedCtxKey{}).(bool)
	return ok
}

// ComputeCheckoutToken computes a deterministic HMAC-SHA256 enterprise checkout token binding `subject`
// (e.g. orderID, principalPubHex, or "adjudicate:<queryHash>") to the operator's fiat billing webhook secret.
func ComputeCheckoutToken(secret, subject string) string {
	mac := hmac.New(sha256.New, []byte(secret))
	_, _ = mac.Write([]byte("nektar:checkout:v1:"))
	_, _ = mac.Write([]byte(strings.TrimSpace(subject)))
	return hex.EncodeToString(mac.Sum(nil))
}

// ComputeCheckoutTokenForRequest binds a fiat/enterprise checkout token strictly to the canonicalized
// request payload (queryHash) so a token issued for one shard/query cannot be replayed against another.
func ComputeCheckoutTokenForRequest(secret, subject string, reqBody []byte) string {
	qHash := computeBRC105RequestQueryHash(reqBody)
	return ComputeCheckoutToken(secret, strings.TrimSpace(subject)+":"+qHash)
}

// ComputeCheckoutTokenForOrder binds a single-use enterprise checkout token to both an explicit orderID
// and the canonicalized request payload (queryHash).
func ComputeCheckoutTokenForOrder(secret, orderID string, reqBody []byte) string {
	qHash := computeBRC105RequestQueryHash(reqBody)
	return ComputeCheckoutToken(secret, "order:"+strings.TrimSpace(orderID)+":"+qHash)
}

// VerifyCheckoutToken checks a fiat/enterprise checkout token in constant time.
func (s *Store) VerifyCheckoutToken(token, subject string) bool {
	s.mu.RLock()
	secret := strings.TrimSpace(s.cfg.CheckoutHMACSecret)
	s.mu.RUnlock()
	if secret == "" || strings.TrimSpace(token) == "" {
		return false
	}
	want := ComputeCheckoutToken(secret, subject)
	return hmac.Equal([]byte(strings.ToLower(strings.TrimSpace(token))), []byte(want))
}

// verifyAndConsumeCheckoutRequest checks X-Nektar-Checkout-Token bound to the request's canonical queryHash
// (and optional single-use X-Nektar-Checkout-Order-Id with durable anti-replay).
func (s *Store) verifyAndConsumeCheckoutRequest(token, orderID, qHash string) (allowed bool, replayed bool) {
	tok := strings.TrimSpace(token)
	if tok == "" {
		return false, false
	}
	ord := strings.TrimSpace(orderID)
	if ord != "" {
		if !s.VerifyCheckoutToken(tok, "order:"+ord+":"+qHash) {
			return false, false
		}
		s.mu.Lock()
		defer s.mu.Unlock()
		var used map[string]int64
		_, _ = s.mem.DB().GetJSON(kvUsedCheckoutOrders, &used)
		if used == nil {
			used = make(map[string]int64)
		}
		if _, seen := used[ord]; seen {
			return false, true
		}
		used[ord] = time.Now().Unix()
		_ = s.mem.DB().SetJSON(kvUsedCheckoutOrders, used)
		return true, false
	}
	return s.VerifyCheckoutToken(tok, "adjudicate:"+qHash), false
}

type brc105PaymentEnvelope struct {
	DerivationPrefix string `json:"derivationPrefix,omitempty"`
	DerivationSuffix string `json:"derivationSuffix,omitempty"`
	Transaction      string `json:"transaction,omitempty"` // base64 AtomicBEEF
	BeefHex          string `json:"beefHex,omitempty"`     // optional hex AtomicBEEF
}

// BuildBRC105PaymentHeader builds, SpendGuard-checks, and broadcasts a real funded AtomicBEEF BSV
// payment transaction paying `sats` to `sellerPubHex`'s P2PKH locking script and returns the JSON
// `x-bsv-payment` header value accepted by `MeteredAdjudicateMiddleware`.
func BuildBRC105PaymentHeader(ctx context.Context, buyerChain *chain.Port, sellerPubHex string, sats uint64) (string, error) {
	return BuildBRC105PaymentHeaderWithMemo(ctx, buyerChain, sellerPubHex, sats, "")
}

// BuildBRC105PaymentHeaderWithMemo builds a real SPV AtomicBEEF BRC-105 payment header, optionally
// binding a request-specific memo (e.g. "offerId|rulesRoot|queryHash") into the derivation suffix.
func BuildBRC105PaymentHeaderWithMemo(ctx context.Context, buyerChain *chain.Port, sellerPubHex string, sats uint64, memo string) (string, error) {
	if buyerChain == nil {
		return "", errors.New("verdictstore: buyerChain is required")
	}
	if sats == 0 {
		return "", errors.New("verdictstore: sats must be > 0")
	}
	_, sellerBytes, err := core.ParseStrictCompressedPubKey(strings.TrimSpace(sellerPubHex))
	if err != nil {
		return "", fmt.Errorf("verdictstore: invalid sellerPubHex: %w", err)
	}
	lockBytes := core.P2PKHLockScript(core.Hash160(sellerBytes))
	lockScript := script.Script(lockBytes)
	tx, beef, feeSats, spendSats, err := buyerChain.BuildFundedTxWithMeta(
		ctx,
		[]*transaction.TransactionOutput{{Satoshis: sats, LockingScript: &lockScript}},
		fmt.Sprintf("nektar BRC-105 verdict payment (%d sats)", sats),
		[]string{"brc105", "adjudicate"},
	)
	if err != nil {
		return "", err
	}
	if _, err := buyerChain.Broadcast(ctx, tx, feeSats, spendSats); err != nil {
		return "", err
	}
	if tx.MerklePath != nil || len(beef) == 0 {
		if fresh, bErr := chain.SafeAtomicBEEF(tx); bErr == nil && len(fresh) > 0 {
			beef = fresh
		}
	}
	suffixRaw := tx.TxID().String()[:16]
	if cleanMemo := strings.TrimSpace(memo); cleanMemo != "" {
		sum := sha256.Sum256([]byte(cleanMemo))
		suffixRaw = suffixRaw + ":" + hex.EncodeToString(sum[:8])
	}
	rawJSON, err := json.Marshal(brc105PaymentEnvelope{
		DerivationPrefix: base64.StdEncoding.EncodeToString([]byte("nektar-verdict-v1")),
		DerivationSuffix: base64.StdEncoding.EncodeToString([]byte(suffixRaw)),
		Transaction:      base64.StdEncoding.EncodeToString(beef),
	})
	if err != nil {
		return "", err
	}
	return string(rawJSON), nil
}

func (s *Store) verifyBRC105PaymentHeader(ctx context.Context, rawHeader string, requiredSats uint64, queryHash string) (txID string, paidSats uint64, cached *brc105CachedBody, err error) {
	if len(rawHeader) == 0 || len(rawHeader) > 256<<10 {
		return "", 0, nil, &brc105PaymentError{
			Code:    "ERR_PAYMENT_INVALID",
			Message: "Payment header is missing or too large. Nothing was delivered or charged by this server. Submit a valid x-bsv-payment header to continue.",
			Reason:  "verdictstore: missing or oversized x-bsv-payment header",
		}
	}
	var env brc105PaymentEnvelope
	if err := json.Unmarshal([]byte(rawHeader), &env); err != nil {
		return "", 0, nil, &brc105PaymentError{
			Code:    "ERR_PAYMENT_INVALID",
			Message: "Payment header could not be parsed. Nothing was delivered or charged by this server. Submit a valid x-bsv-payment JSON envelope to continue.",
			Reason:  fmt.Sprintf("verdictstore: malformed x-bsv-payment JSON: %v", err),
		}
	}
	var rawBeef []byte
	switch {
	case strings.TrimSpace(env.Transaction) != "":
		rawBeef, err = base64.StdEncoding.DecodeString(strings.TrimSpace(env.Transaction))
		if err != nil || len(rawBeef) == 0 {
			return "", 0, nil, &brc105PaymentError{
				Code:    "ERR_PAYMENT_INVALID",
				Message: "Payment transaction encoding is invalid. Nothing was delivered or charged by this server. Resend a valid base64 AtomicBEEF transaction.",
				Reason:  "verdictstore: invalid base64 AtomicBEEF in x-bsv-payment.transaction",
			}
		}
	case strings.TrimSpace(env.BeefHex) != "":
		rawBeef, err = hex.DecodeString(strings.TrimSpace(env.BeefHex))
		if err != nil || len(rawBeef) == 0 {
			return "", 0, nil, &brc105PaymentError{
				Code:    "ERR_PAYMENT_INVALID",
				Message: "Payment transaction hex is invalid. Nothing was delivered or charged by this server. Resend a valid hex AtomicBEEF transaction.",
				Reason:  "verdictstore: invalid hex AtomicBEEF in x-bsv-payment.beefHex",
			}
		}
	default:
		return "", 0, nil, &brc105PaymentError{
			Code:    "ERR_PAYMENT_INVALID",
			Message: "Payment header is missing its AtomicBEEF transaction. Nothing was delivered or charged by this server. Attach a signed AtomicBEEF payment and retry.",
			Reason:  "verdictstore: x-bsv-payment missing AtomicBEEF transaction",
		}
	}
	_, parsedTx, _, pErr := guard.ParseBEEF(rawBeef, guard.DefaultBound)
	if pErr != nil || parsedTx == nil {
		return "", 0, nil, &brc105PaymentError{
			Code:    "ERR_PAYMENT_INVALID",
			Message: "Payment AtomicBEEF payload is invalid. Nothing was delivered or charged by this server. Check the wallet output and retry with a valid transaction.",
			Reason:  fmt.Sprintf("verdictstore: invalid AtomicBEEF: %v", pErr),
		}
	}
	parsedTxID := parsedTx.TxID().String()
	if queryHash != "" {
		s.mu.Lock()
		nowFast := time.Now()
		s.pruneIdempotentBodiesLocked(nowFast)
		if prev, seen := s.idempotentBodies[parsedTxID]; seen &&
			prev.QueryHash == queryHash &&
			prev.PaidSats >= requiredSats &&
			len(prev.ResponseBody) > 0 &&
			nowFast.Before(prev.ExpiresAt) {
			cp := prev
			s.mu.Unlock()
			return parsedTxID, prev.PaidSats, &cp, nil
		}
		s.mu.Unlock()
	}
	acceptZeroConf := s.allowZeroConf()
	pv, err := s.mem.Chain().VerifyPaymentBEEF(ctx, rawBeef, chain.PaymentVerifyOpts{
		ExpectedAmountSats:       requiredSats,
		AllowZeroConf:            acceptZeroConf,
		ZeroConfMaxSats:          max(requiredSats, 10_000_000),
		ZeroConfMaxAggregateSats: max(requiredSats*128, 100_000_000),
		MaxUnconfirmedAncestors:  chain.DefaultMaxUnconfirmedAncestors,
		TrackOnZeroConf:          acceptZeroConf,
	})
	if err != nil {
		return "", 0, nil, &brc105PaymentError{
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
		return "", 0, nil, &brc105PaymentError{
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
		return "", 0, nil, &brc105PaymentError{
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
	wantScript := core.P2PKHLockScript(core.Hash160(sellerPub.Compressed()))
	var observedMax uint64
	for _, out := range pv.Tx.Outputs {
		if out != nil && out.LockingScript != nil && bytes.Equal(*out.LockingScript, wantScript) {
			if out.Satoshis > observedMax {
				observedMax = out.Satoshis
			}
			if out.Satoshis >= requiredSats {
				paidSats = out.Satoshis
				break
			}
		}
	}
	if paidSats < requiredSats {
		return "", 0, nil, &brc105PaymentError{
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

	s.mu.Lock()
	defer s.mu.Unlock()
	nowTime := time.Now()
	s.pruneIdempotentBodiesLocked(nowTime)

	// 1. Check strictly bounded in-memory retry cache for identical (txid, queryHash).
	if prev, seen := s.idempotentBodies[pv.TxID]; seen {
		if queryHash != "" && prev.QueryHash == queryHash && len(prev.ResponseBody) > 0 && nowTime.Before(prev.ExpiresAt) {
			cp := prev
			return pv.TxID, prev.PaidSats, &cp, nil
		}
		if prev.QueryHash != "" {
			return "", 0, nil, ErrBRC105PaymentReplayed
		}
		return "", 0, nil, &brc105PaymentError{
			Code:          "ERR_PAYMENT_ALREADY_USED",
			TxID:          pv.TxID,
			DoNotPayAgain: true,
			Message:       fmt.Sprintf("Payment %s was already processed. No second answer was issued against this transaction. Check your saved receipt, or create a new payment for a new request.", pv.TxID),
			Reason:        fmt.Sprintf("verdictstore: BRC-105 payment txid %s already consumed", pv.TxID),
		}
	}

	// 2. Durable SQLite anti-replay check with two-phase claim (`inflight -> fulfilled`)
	// so 5xx/timeout/restart before handler returns HTTP 200 does NOT permanently burn buyer's payment.
	var usedMeta map[string]brc105UsedTxMeta
	_, _ = s.mem.DB().GetJSON(kvUsedBRC105TxMeta, &usedMeta)
	if usedMeta == nil {
		usedMeta = make(map[string]brc105UsedTxMeta)
	}
	if prevMeta, replay := usedMeta[pv.TxID]; replay {
		if prevMeta.QueryHash != "" && queryHash != "" && prevMeta.QueryHash != queryHash {
			return "", 0, nil, ErrBRC105PaymentReplayed
		}
		if prevMeta.Status == "inflight" {
			// Allow safe retry of identical (txid, queryHash) if previous attempt failed/crashed before HTTP 200.
			return pv.TxID, prevMeta.PaidSats, nil, nil
		}
		if prevMeta.QueryHash != "" {
			return "", 0, nil, ErrBRC105PaymentReplayed
		}
		return "", 0, nil, &brc105PaymentError{
			Code:          "ERR_PAYMENT_ALREADY_USED",
			TxID:          pv.TxID,
			DoNotPayAgain: true,
			Message:       fmt.Sprintf("Payment %s was already processed. No second answer was issued against this transaction. Check your saved receipt, or create a new payment for a new request.", pv.TxID),
			Reason:        fmt.Sprintf("verdictstore: BRC-105 payment txid %s already consumed", pv.TxID),
		}
	}
	var usedLegacy map[string]int64
	_, _ = s.mem.DB().GetJSON(kvUsedBRC105TxIDs, &usedLegacy)
	if usedLegacy == nil {
		usedLegacy = make(map[string]int64)
	}
	if _, replay := usedLegacy[pv.TxID]; replay {
		return "", 0, nil, &brc105PaymentError{
			Code:          "ERR_PAYMENT_ALREADY_USED",
			TxID:          pv.TxID,
			DoNotPayAgain: true,
			Message:       fmt.Sprintf("Payment %s was already processed. No second answer was issued against this transaction. Check your saved receipt, or create a new payment for a new request.", pv.TxID),
			Reason:        fmt.Sprintf("verdictstore: BRC-105 payment txid %s already consumed", pv.TxID),
		}
	}

	nowUnix := nowTime.Unix()
	usedMeta[pv.TxID] = brc105UsedTxMeta{
		QueryHash: queryHash,
		PaidSats:  paidSats,
		CreatedAt: nowUnix,
		Status:    "inflight",
	}
	if err := s.mem.DB().SetJSON(kvUsedBRC105TxMeta, usedMeta); err != nil {
		return "", 0, nil, err
	}
	return pv.TxID, paidSats, nil, nil
}

func (s *Store) finalizeBRC105Claim(txID, queryHash string, paidSats uint64, status int) {
	if txID == "" {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	var usedMeta map[string]brc105UsedTxMeta
	_, _ = s.mem.DB().GetJSON(kvUsedBRC105TxMeta, &usedMeta)
	if usedMeta == nil {
		usedMeta = make(map[string]brc105UsedTxMeta)
	}
	if status == http.StatusOK {
		usedMeta[txID] = brc105UsedTxMeta{
			QueryHash: queryHash,
			PaidSats:  paidSats,
			CreatedAt: time.Now().Unix(),
			Status:    "fulfilled",
		}
		_ = s.mem.DB().SetJSON(kvUsedBRC105TxMeta, usedMeta)
		var usedLegacy map[string]int64
		_, _ = s.mem.DB().GetJSON(kvUsedBRC105TxIDs, &usedLegacy)
		if usedLegacy == nil {
			usedLegacy = make(map[string]int64)
		}
		usedLegacy[txID] = time.Now().Unix()
		_ = s.mem.DB().SetJSON(kvUsedBRC105TxIDs, usedLegacy)
	} else if status < 200 || status >= 300 {
		// Release inflight claim on any non-2xx failure so a rejected or failed request never traps a valid payment.
		if cur, ok := usedMeta[txID]; ok && cur.Status == "inflight" {
			delete(usedMeta, txID)
			_ = s.mem.DB().SetJSON(kvUsedBRC105TxMeta, usedMeta)
		}
	}
}

func (s *Store) pruneIdempotentBodiesLocked(now time.Time) {
	if s.idempotentBodies == nil {
		s.idempotentBodies = make(map[string]brc105CachedBody)
		s.idempotentBytes = 0
		return
	}
	for k, v := range s.idempotentBodies {
		if !now.Before(v.ExpiresAt) {
			s.idempotentBytes -= len(v.ResponseBody)
			delete(s.idempotentBodies, k)
		}
	}
	if s.idempotentBytes < 0 {
		s.idempotentBytes = 0
	}
}

func (s *Store) storeBRC105IdempotentResponse(txID, queryHash string, paidSats uint64, status int, body []byte) {
	if txID == "" || queryHash == "" || status != http.StatusOK || len(body) == 0 || len(body) > maxBRC105SingleBodyBytes {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	now := time.Now()
	s.pruneIdempotentBodiesLocked(now)

	// Evict oldest cached bodies until both count and total byte budgets have headroom.
	for len(s.idempotentBodies) >= maxBRC105BodyCount || s.idempotentBytes+len(body) > maxBRC105BodyTotalBytes {
		oldestKey := ""
		var oldestTime time.Time
		for k, v := range s.idempotentBodies {
			if oldestKey == "" || v.StoredAt.Before(oldestTime) {
				oldestKey = k
				oldestTime = v.StoredAt
			}
		}
		if oldestKey == "" {
			break
		}
		s.idempotentBytes -= len(s.idempotentBodies[oldestKey].ResponseBody)
		delete(s.idempotentBodies, oldestKey)
	}
	if s.idempotentBytes < 0 {
		s.idempotentBytes = 0
	}
	cp := make([]byte, len(body))
	copy(cp, body)
	s.idempotentBodies[txID] = brc105CachedBody{
		TxID:         txID,
		QueryHash:    queryHash,
		PaidSats:     paidSats,
		StatusCode:   status,
		ResponseBody: cp,
		ExpiresAt:    now.Add(maxBRC105BodyTTL),
		StoredAt:     now,
	}
	s.idempotentBytes += len(cp)
}

type responseCaptureWriter struct {
	http.ResponseWriter
	status int
	buf    bytes.Buffer
}

func (rw *responseCaptureWriter) WriteHeader(code int) {
	rw.status = code
	rw.ResponseWriter.WriteHeader(code)
}

func (rw *responseCaptureWriter) Write(p []byte) (int, error) {
	if rw.status == 0 {
		rw.status = http.StatusOK
	}
	if rw.buf.Len()+len(p) <= 2<<20 {
		_, _ = rw.buf.Write(p)
	}
	return rw.ResponseWriter.Write(p)
}

func computeBRC105RequestQueryHash(body []byte) string {
	trimmed := bytes.TrimSpace(body)
	if len(trimmed) == 0 {
		return ""
	}
	var m map[string]any
	if json.Unmarshal(trimmed, &m) == nil && len(m) > 0 {
		if canon, err := core.CanonicalJSON(m); err == nil {
			sum := sha256.Sum256(canon)
			return hex.EncodeToString(sum[:])
		}
	}
	sum := sha256.Sum256(trimmed)
	return hex.EncodeToString(sum[:])
}

// MeteredAdjudicateMiddleware enforces BRC-105 HTTP 402 pay-per-verdict metering when VerdictPriceSats > 0.
// Accepts ONLY a cryptographically SPV-verified `x-bsv-payment` AtomicBEEF header (BRC-105) or a constant-time
// HMAC `X-Nektar-Checkout-Token` header. Supports idempotent retries for identical (txid, queryHash).
func (s *Store) MeteredAdjudicateMiddleware(next http.Handler) http.Handler {
	return s.MeteredAdjudicateMiddlewareWithValidator(nil, next)
}

// MeteredBatchAdjudicateMiddleware enforces Validate-Before-Charge atomic BRC-105 HTTP 402 metering for
// multi-query adjudication batches (1..32 queries billed in ONE single BSV transaction).
func (s *Store) MeteredBatchAdjudicateMiddleware(validateFn BRC105RequestValidator, next http.Handler) http.Handler {
	return s.MeteredAdjudicateMiddlewareWithValidator(validateFn, next)
}

// MeteredAdjudicateMiddlewareWithValidator enforces bounded request body reading, Validate-Before-Charge
// pre-flight syntax & allowlist validation, per-txid inflight deduplication, 409 ERR_PAYMENT_REPLAYED
// cross-query replay rejection, and idempotent retry caching for identical (txid, queryHash).
func (s *Store) MeteredAdjudicateMiddlewareWithValidator(validateFn BRC105RequestValidator, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s.mu.RLock()
		price := s.cfg.VerdictPriceSats
		resolver := s.offerPriceResolver
		s.mu.RUnlock()
		if price == 0 && resolver == nil {
			next.ServeHTTP(w, r)
			return
		}
		var reqBody []byte
		if r.Body != nil {
			r.Body = http.MaxBytesReader(w, r.Body, 1<<20)
			var readErr error
			reqBody, readErr = io.ReadAll(r.Body)
			if readErr != nil {
				if _, ok := errors.AsType[*http.MaxBytesError](readErr); ok {
					w.Header().Set("Content-Type", "application/json")
					w.WriteHeader(http.StatusRequestEntityTooLarge)
					_, _ = w.Write([]byte(`{"code":"ERR_BODY_TOO_LARGE","error":"request body exceeds 1 MiB limit"}`))
					return
				}
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(http.StatusBadRequest)
				_, _ = w.Write([]byte(`{"code":"ERR_READ_BODY","error":"failed to read request body"}`))
				return
			}
			r.Body = io.NopCloser(bytes.NewReader(reqBody))
		}
		if price == 0 && resolver != nil {
			price = resolver(r, reqBody)
		}
		if price == 0 {
			next.ServeHTTP(w, r)
			return
		}

		// Validate-Before-Charge: reject malformed queries or disallowed shards BEFORE touching checkout or x-bsv-payment!
		queryCount := 1
		if validateFn != nil {
			qc, errStatus, vErr := validateFn(r, reqBody)
			if vErr != nil {
				if errStatus == 0 {
					errStatus = http.StatusBadRequest
				}
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(errStatus)
				_ = json.NewEncoder(w).Encode(map[string]string{
					"code":  "ERR_PREFLIGHT_VALIDATION_FAILED",
					"error": vErr.Error(),
				})
				return
			}
			if qc > 1 {
				queryCount = qc
			}
		}

		requiredSats := price * uint64(queryCount)
		qHash := computeBRC105RequestQueryHash(reqBody)

		if chkTok := strings.TrimSpace(r.Header.Get("X-Nektar-Checkout-Token")); chkTok != "" {
			okChk, replayedChk := s.verifyAndConsumeCheckoutRequest(chkTok, r.Header.Get("X-Nektar-Checkout-Order-Id"), qHash)
			if replayedChk {
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(http.StatusConflict)
				_ = json.NewEncoder(w).Encode(map[string]any{
					"code":  "ERR_PAYMENT_REPLAYED",
					"error": "checkout order token already consumed",
				})
				return
			}
			if okChk {
				next.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), checkoutAuthorizedCtxKey{}, true)))
				return
			}
		}

		var payErr *brc105PaymentError
		if payHdr := strings.TrimSpace(r.Header.Get("x-bsv-payment")); payHdr != "" {
			peekTx := peekBRC105TxIDFromHeader(payHdr)
			release := s.acquireBRC105TxLock(peekTx)
			defer release()

			txID, paidSats, cached, err := s.verifyBRC105PaymentHeader(r.Context(), payHdr, requiredSats, qHash)
			if errors.Is(err, ErrBRC105PaymentReplayed) {
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(http.StatusConflict)
				_ = json.NewEncoder(w).Encode(map[string]any{
					"code":          "ERR_PAYMENT_REPLAYED",
					"doNotPayAgain": true,
					"txid":          peekTx,
					"message":       "This payment transaction was already used for a different request. No new answer was generated and no extra charge was taken. Check your earlier receipt, or prepare a separate payment for this query.",
					"error":         err.Error(),
				})
				return
			}
			if err == nil {
				w.Header().Set("x-bsv-payment-satoshis-paid", strconv.FormatUint(paidSats, 10))
				w.Header().Set("x-bsv-payment-txid", txID)
				if queryCount > 1 {
					w.Header().Set("x-nektar-batch-count", strconv.Itoa(queryCount))
				}
				if cached != nil {
					w.Header().Set("Content-Type", "application/json")
					w.Header().Set("x-bsv-payment-idempotent-replay", "true")
					w.WriteHeader(cached.StatusCode)
					_, _ = w.Write(cached.ResponseBody)
					return
				}
				paidCtx := context.WithValue(r.Context(), brc105PaidCtxKey{}, BRC105PaymentContext{
					TxID:       txID,
					PaidSats:   paidSats,
					QueryHash:  qHash,
					QueryCount: queryCount,
				})
				rec := &responseCaptureWriter{ResponseWriter: w}
				next.ServeHTTP(rec, r.WithContext(paidCtx))
				s.finalizeBRC105Claim(txID, qHash, paidSats, rec.status)
				s.storeBRC105IdempotentResponse(txID, qHash, paidSats, rec.status, rec.buf.Bytes())
				return
			}
			if pe, ok := errors.AsType[*brc105PaymentError](err); ok {
				payErr = pe
				s.recordPaymentException(pe)
			}
		}
		acceptZeroConf := s.allowZeroConf()
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("x-bsv-payment-version", "1.0")
		w.Header().Set("x-bsv-payment-protocol", "BRC-105")
		w.Header().Set("x-bsv-payment-satoshis-required", strconv.FormatUint(requiredSats, 10))
		w.Header().Set("x-bsv-payment-derivation-prefix", base64.StdEncoding.EncodeToString([]byte("nektar-verdict-v1")))
		w.Header().Set("x-bsv-payment-accept-zero-conf", strconv.FormatBool(acceptZeroConf))
		if queryCount > 1 {
			w.Header().Set("x-nektar-batch-count", strconv.Itoa(queryCount))
		}
		if pub, err := s.mem.Chain().SigningPubKey(r.Context()); err == nil && pub != nil {
			pubHex := hex.EncodeToString(pub.Compressed())
			w.Header().Set("x-bsv-payment-payee", pubHex)
			w.Header().Set("x-nektar-payee-pubkey", pubHex)
		}
		w.WriteHeader(http.StatusPaymentRequired)
		resp := map[string]any{
			"error":            "payment_required",
			"protocol":         "BRC-105",
			"satoshisRequired": requiredSats,
			"queryCount":       queryCount,
			"zeroConfAccepted": acceptZeroConf,
		}
		if payErr != nil {
			resp["code"] = payErr.Code
			resp["doNotPayAgain"] = payErr.DoNotPayAgain
			resp["message"] = payErr.Message
			if payErr.TxID != "" {
				resp["txid"] = payErr.TxID
			}
		}
		_ = json.NewEncoder(w).Encode(resp)
	})
}
