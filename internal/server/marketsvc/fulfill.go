package marketsvc

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	ec "github.com/bsv-blockchain/go-sdk/primitives/ec"
	"github.com/bsv-blockchain/go-sdk/script"
	"github.com/bsv-blockchain/go-sdk/transaction"
	"github.com/bsv-blockchain/go-sdk/transaction/template/p2pkh"
	sdkwallet "github.com/bsv-blockchain/go-sdk/wallet"
	"github.com/lightwebinc/bcommon/guard"
	"github.com/lightwebinc/bcommon/payee"

	"github.com/kryptokrates/nektar-core/bstack"
	"github.com/kryptokrates/nektar-core/core"
	"github.com/kryptokrates/nektar-core/lattice"
	"github.com/kryptokrates/nektar-core/marketpolicy"
	nwallet "github.com/kryptokrates/nektar-core/wallet"
)

// SetSellerEndpoint configures the seller's advertised BRC-104/105 fulfillment base URL.
func (e *Engine) SetSellerEndpoint(u string) {
	e.mu.Lock()
	e.sellerEndpoint = strings.TrimRight(strings.TrimSpace(u), "/")
	e.mu.Unlock()
}

func (e *Engine) getSellerEndpoint() string {
	e.mu.Lock()
	u := e.sellerEndpoint
	e.mu.Unlock()
	return u
}

func (e *Engine) resolvePeerHostURL(pubHex string) string {
	clean := strings.ToLower(strings.TrimSpace(pubHex))
	if clean == "" || e.disc == nil {
		return ""
	}
	for _, p := range e.safeDiscoveryPeers() {
		if strings.EqualFold(p.Pub, clean) && strings.TrimSpace(p.PublicURL) != "" {
			return strings.TrimRight(strings.TrimSpace(p.PublicURL), "/")
		}
	}
	return ""
}

func (e *Engine) maybeStorePublicListingInChirp(rec *MarketListingRecord) {
	if rec.AccessTier == "context_e2e" || rec.AccessTier == "vault_e2e" {
		return
	}
	if rec.PacketBase64 == "" || e.mem == nil || e.mem.Objects() == nil {
		return
	}
	rawPkt, err := base64.StdEncoding.DecodeString(rec.PacketBase64)
	if err != nil || len(rawPkt) == 0 {
		return
	}
	chirpURL, _, hashes, cErr := bstack.StoreChirpWithHashes(e.mem.Objects(), rawPkt)
	if cErr != nil {
		return
	}
	rec.ChirpURL = chirpURL
	// Only 0-sat free public drops are whitelisted for unauthenticated CHIRP fetch;
	// paid public listings MUST be fetched through payment-gated POST /v1/market/fulfill!
	if rec.PriceSats == 0 && e.mem.DB() != nil {
		hexes := make([]string, len(hashes))
		for i, h := range hashes {
			hexes[i] = hex.EncodeToString(h[:])
		}
		_ = e.mem.DB().AllowPublicChirpHashes(hexes, time.Now().Unix())
	}
}

func inferredLevelFromMode(mode string) int {
	switch strings.ToLower(strings.TrimSpace(mode)) {
	case "vault_e2e":
		return 80
	case "context_e2e":
		return 25
	default:
		return 0
	}
}

// resolveAuthoritativePublishMeta inspects the real stored fragment Access Level from nektar-memory
// BEFORE Step-0 MarketPolicy evaluation so a caller cannot spoof accessLevel: 0 on Context (25) or Vault (80) notes.
func (e *Engine) resolveAuthoritativePublishMeta(ctx context.Context, sp string, in *PublishInput) error {
	if in == nil {
		return nil
	}
	if in.IsAgentCaller {
		// Autonomous agents can never assert human owner Vault release or policy override flags;
		// Step-0 MarketPolicy will emit canonical VAULT_AGENT_FORBIDDEN / CAPABILITY_DENIED.
		in.OwnerVaultConfirmed = false
		in.HumanOverrideConfirmed = false
	} else if in.callerAuthKnown && !in.CallerIsOperator &&
		(in.OwnerVaultConfirmed || in.HumanOverrideConfirmed || in.AccessLevel >= 80) {
		return errors.New("market_operator_required: Vault release and human policy overrides require operator authentication")
	}
	kind := strings.ToLower(strings.TrimSpace(in.ProductKind))
	if kind == bstack.MarketProductKeyRingPass || (in.Seq <= 0 && len(in.Seqs) == 0) {
		return nil
	}
	var out struct {
		MaxAccessLevel int    `json:"maxAccessLevel"`
		DeliveryMode   string `json:"deliveryMode"`
	}
	err := e.callCompanionJSON(ctx, http.MethodPost, "/v1/share", map[string]any{
		"space":             sp,
		"seq":               in.Seq,
		"seqs":              in.Seqs,
		"dryRun":            true,
		"ownerVaultRelease": in.OwnerVaultConfirmed,
	}, &out)
	if err != nil {
		low := strings.ToLower(err.Error())
		if strings.Contains(low, "locked vault") || strings.Contains(low, "vault fragments") || strings.Contains(low, "vault") {
			if in.AccessLevel < 80 {
				in.AccessLevel = 80
			}
			if in.VaultKind == "" {
				in.VaultKind = "lock"
			}
		}
		return nil
	}
	actualLevel := max(out.MaxAccessLevel, inferredLevelFromMode(out.DeliveryMode))
	if actualLevel > in.AccessLevel {
		in.AccessLevel = actualLevel
	}
	if in.AccessLevel >= 80 && in.VaultKind == "" {
		in.VaultKind = "lock"
	}
	if !in.IsAgentCaller && in.callerAuthKnown && !in.CallerIsOperator && in.AccessLevel >= 80 {
		return errors.New("market_operator_required: Vault release requires operator authentication")
	}
	return nil
}

// checkPreBuyFreshness computes a truthful freshness status for Step-0 Buy evaluation
// instead of hardcoding "CURRENT_AT_TIP".
func (e *Engine) checkPreBuyFreshness(_ context.Context, target *MarketListingRecord) string {
	if target == nil {
		return "UNKNOWN"
	}
	if strings.EqualFold(target.Status, "retracted") {
		return "RETRACTED"
	}
	if target.ExpiresAt > 0 && target.ExpiresAt <= time.Now().Unix() {
		return "EXPIRED"
	}
	if len(target.MissingHubs) > 0 && len(target.ConfirmedHubs) == 0 {
		return "STALE_HUB_MISMATCH"
	}
	return "CURRENT_AT_TIP"
}

func buildMarketPaymentProof(res *nwallet.SendResult, fallbackSenderPub string) *MarketBRC29Payment {
	if res == nil || len(res.BEEF) == 0 {
		return nil
	}
	sender := strings.TrimSpace(res.SenderIdentityKey)
	if sender == "" {
		sender = strings.TrimSpace(fallbackSenderPub)
	}
	return &MarketBRC29Payment{
		DerivationPrefix:  res.DerivationPrefix,
		DerivationSuffix:  res.DerivationSuffix,
		SenderIdentityKey: strings.ToLower(sender),
		Transaction:       base64.StdEncoding.EncodeToString(res.BEEF),
	}
}

func (e *Engine) hasLocalListing(offerID string) bool {
	e.mu.Lock()
	defer e.mu.Unlock()
	st := e.loadStateLocked()
	return slices.IndexFunc(st.Listings, func(r MarketListingRecord) bool { return r.OfferID == offerID }) >= 0
}

// FulfillOrder is the seller-side BRC-104/105 payment-gated fulfillment endpoint (`POST /v1/market/fulfill`).
// It verifies buyer identity, listing status, Vault policies, and BRC-29 payment AtomicBEEF (with replay protection),
// records real seller revenue, and dynamically packages & E2E-seals the MemoryPacket or KeyRing bound to the paying buyer.
func (e *Engine) FulfillOrder(ctx context.Context, req FulfillRequest, authedBuyerPubHex string) (*FulfillResponse, int, error) {
	offerID := strings.TrimSpace(req.OfferID)
	if offerID == "" {
		return nil, http.StatusBadRequest, errors.New("market fulfill: offerId is required")
	}
	buyerPub, code, err := resolveFulfillBuyerPub(authedBuyerPubHex, req.BuyerPubHex)
	if err != nil {
		return nil, code, err
	}
	listing, code, err := e.loadActiveListingForFulfill(offerID)
	if err != nil {
		return nil, code, err
	}
	if code, err := e.checkListingBuyerEligibility(ctx, listing, buyerPub, req.BuyerHandle); err != nil {
		return nil, code, err
	}

	var paidSats uint64
	var payTxID string
	if listing.PriceSats > 0 {
		var pErr error
		paidSats, payTxID, code, pErr = e.verifyAndSettleMarketPayment(ctx, listing, buyerPub, req.Payment)
		if pErr != nil {
			return nil, code, pErr
		}
	}

	resp, err := e.packageFulfillmentArtifact(ctx, listing, buyerPub, payTxID, paidSats)
	if err != nil {
		return nil, http.StatusBadGateway, err
	}
	e.recordSellerFulfillment(listing, buyerPub, req.BuyerHandle, payTxID, paidSats, req.Payment)
	return resp, http.StatusOK, nil
}

func resolveFulfillBuyerPub(authedPub, bodyPub string) (string, int, error) {
	a := strings.ToLower(strings.TrimSpace(authedPub))
	b := strings.ToLower(strings.TrimSpace(bodyPub))
	if a != "" && b != "" && a != b {
		return "", http.StatusForbidden, errors.New("market fulfill: body buyerPubHex does not match authenticated BRC-104 caller")
	}
	eff := firstNonEmpty(a, b)
	if eff != "" {
		if _, _, err := core.ParseStrictCompressedPubKey(eff); err != nil {
			return "", http.StatusBadRequest, fmt.Errorf("market fulfill: invalid buyerPubHex: %w", err)
		}
	}
	return eff, http.StatusOK, nil
}

func (e *Engine) loadActiveListingForFulfill(offerID string) (*MarketListingRecord, int, error) {
	e.mu.Lock()
	st := e.loadStateLocked()
	e.mu.Unlock()
	idx := slices.IndexFunc(st.Listings, func(r MarketListingRecord) bool { return r.OfferID == offerID })
	if idx < 0 {
		return nil, http.StatusNotFound, fmt.Errorf("market fulfill: listing %q not found on this seller", offerID)
	}
	cp := st.Listings[idx]
	if cp.Status != "active" {
		return nil, http.StatusGone, fmt.Errorf("market fulfill: listing %q is %s", offerID, cp.Status)
	}
	if cp.ExpiresAt > 0 && cp.ExpiresAt <= time.Now().Unix() {
		return nil, http.StatusGone, fmt.Errorf("market fulfill: listing %q has expired", offerID)
	}
	return &cp, http.StatusOK, nil
}

func (e *Engine) checkListingBuyerEligibility(ctx context.Context, listing *MarketListingRecord, buyerPub, buyerHandle string) (int, error) {
	isPrivate := listing.AccessTier == "context_e2e" || listing.AccessTier == "vault_e2e"
	if isPrivate && buyerPub == "" {
		return http.StatusUnauthorized, errors.New("market fulfill: private E2E listing requires buyer compressed public key")
	}
	if listing.RecipientPubHex != "" && !strings.EqualFold(buyerPub, listing.RecipientPubHex) {
		return http.StatusForbidden, errors.New("market fulfill: listing is restricted to a different authorized recipient")
	}
	if listing.AccessTier == "vault_e2e" {
		if !listing.OwnerVaultConfirmed {
			return http.StatusForbidden, errors.New("market fulfill: Vault listing lacks human owner release confirmation")
		}
		if env, err := e.GetPolicyEnvelope(ctx); err == nil && env != nil {
			if env.Policy.Publish.VaultSaleMode == marketpolicy.VaultSaleDisabled {
				return http.StatusForbidden, errors.New("market fulfill: Vault sales are disabled by seller Market Policy")
			}
			if allowed := env.Policy.Publish.VaultAllowedBuyers; len(allowed) > 0 && !matchesBuyerAllowlist(allowed, buyerHandle, buyerPub) {
				return http.StatusForbidden, errors.New("market fulfill: buyer is not in seller's Vault Allowed Buyers list")
			}
		}
	}
	return http.StatusOK, nil
}

func matchesBuyerAllowlist(list []string, handle, pubHex string) bool {
	h := strings.ToLower(strings.TrimPrefix(strings.TrimSpace(handle), "@"))
	p := strings.ToLower(strings.TrimSpace(pubHex))
	for _, entry := range list {
		clean := strings.ToLower(strings.TrimPrefix(strings.TrimSpace(entry), "@"))
		if clean == "" {
			continue
		}
		if (h != "" && clean == h) || (p != "" && clean == p) {
			return true
		}
	}
	return false
}

func (e *Engine) verifyAndSettleMarketPayment(
	ctx context.Context,
	listing *MarketListingRecord,
	buyerPub string,
	pay *MarketBRC29Payment,
) (uint64, string, int, error) {
	if pay == nil || strings.TrimSpace(pay.DerivationPrefix) == "" || strings.TrimSpace(pay.DerivationSuffix) == "" || strings.TrimSpace(pay.Transaction) == "" {
		return 0, "", http.StatusPaymentRequired, fmt.Errorf("payment required: %d sats BRC-29 payment proof needed for %s", listing.PriceSats, listing.OfferID)
	}
	if e.mem == nil || e.mem.Chain() == nil || e.mem.Chain().WalletInterface() == nil {
		return 0, "", http.StatusServiceUnavailable, errors.New("market fulfill: seller wallet interface unavailable")
	}
	preRaw, err := base64.StdEncoding.DecodeString(strings.TrimSpace(pay.DerivationPrefix))
	if err != nil || len(preRaw) == 0 {
		return 0, "", http.StatusPaymentRequired, errors.New("market fulfill: invalid base64 derivationPrefix")
	}
	sufRaw, err := base64.StdEncoding.DecodeString(strings.TrimSpace(pay.DerivationSuffix))
	if err != nil || len(sufRaw) == 0 {
		return 0, "", http.StatusPaymentRequired, errors.New("market fulfill: invalid base64 derivationSuffix")
	}
	rawBeef, err := base64.StdEncoding.DecodeString(strings.TrimSpace(pay.Transaction))
	if err != nil || len(rawBeef) == 0 {
		return 0, "", http.StatusPaymentRequired, errors.New("market fulfill: invalid base64 AtomicBEEF transaction")
	}
	_, tx, _, err := guard.ParseBEEF(rawBeef, guard.DefaultBound)
	if err != nil || tx == nil {
		return 0, "", http.StatusPaymentRequired, fmt.Errorf("market fulfill: parse AtomicBEEF: %w", err)
	}
	senderHex := firstNonEmpty(buyerPub, strings.ToLower(strings.TrimSpace(pay.SenderIdentityKey)))
	senderPub, err := guard.ParsePubKeyHex(senderHex)
	if err != nil {
		return 0, "", http.StatusPaymentRequired, fmt.Errorf("market fulfill: invalid buyer sender key: %w", err)
	}

	txID := tx.TxID().String()
	inputs := collectTxInputs(tx)
	if e.payClaims != nil {
		switch e.payClaims.Refusal(txID, inputs) {
		case payee.Conflict:
			return 0, "", http.StatusConflict, errors.New("market fulfill: payment spends an input already claimed by another order")
		case payee.Replayed:
			return 0, "", http.StatusConflict, errors.New("market fulfill: duplicate payment transaction replay rejected")
		}
	}

	w := e.mem.Chain().WalletInterface()
	forSelf := true
	pubRes, err := w.GetPublicKey(ctx, sdkwallet.GetPublicKeyArgs{
		ProtocolID: sdkwallet.Protocol{
			SecurityLevel: sdkwallet.SecurityLevelEveryAppAndCounterparty,
			Protocol:      "3241645161d8",
		},
		KeyID:        pay.DerivationPrefix + " " + pay.DerivationSuffix,
		Counterparty: sdkwallet.Counterparty{Type: sdkwallet.CounterpartyTypeOther, Counterparty: senderPub},
		ForSelf:      &forSelf,
	}, "nektar-market")
	if err != nil || pubRes == nil || pubRes.PublicKey == nil {
		return 0, "", http.StatusPaymentRequired, fmt.Errorf("market fulfill: derive BRC-29 receiver key: %w", err)
	}
	_, _, netName := e.selfIdentity()
	addr, err := script.NewAddressFromPublicKey(pubRes.PublicKey, netName == "main")
	if err != nil {
		return 0, "", http.StatusPaymentRequired, fmt.Errorf("market fulfill: derive BRC-29 receiver address: %w", err)
	}
	wantScript, err := p2pkh.Lock(addr)
	if err != nil {
		return 0, "", http.StatusPaymentRequired, fmt.Errorf("market fulfill: derive BRC-29 locking script: %w", err)
	}
	matchedIdx, paidSats := findBRC29Output(tx, wantScript, listing.PriceSats)
	if matchedIdx < 0 {
		return 0, "", http.StatusPaymentRequired, fmt.Errorf("market fulfill: no BRC-29 output matching seller script with >= %d sats", listing.PriceSats)
	}
	if err := e.internalizeSellerPayment(ctx, w, tx, rawBeef, uint32(matchedIdx), paidSats, preRaw, sufRaw, senderPub, listing.OfferID); err != nil { //nolint:gosec // bounded by tx.Outputs
		return 0, "", http.StatusPaymentRequired, err
	}
	if e.payClaims != nil {
		e.payClaims.Claim(txID, inputs)
	}
	return paidSats, txID, http.StatusOK, nil
}

func collectTxInputs(tx *transaction.Transaction) []string {
	inputs := make([]string, 0, len(tx.Inputs))
	for _, in := range tx.Inputs {
		if in != nil && in.SourceTXID != nil {
			inputs = append(inputs, in.SourceTXID.String()+"."+strconv.FormatUint(uint64(in.SourceTxOutIndex), 10))
		}
	}
	return inputs
}

func findBRC29Output(tx *transaction.Transaction, wantScript *script.Script, minSats uint64) (int, uint64) {
	for i, out := range tx.Outputs {
		if out != nil && out.LockingScript != nil && bytes.Equal(*out.LockingScript, *wantScript) && out.Satoshis >= minSats {
			return i, out.Satoshis
		}
	}
	return -1, 0
}

//nolint:revive // internal helper grouping verified BRC-29 remittance fields
func (e *Engine) internalizeSellerPayment(
	ctx context.Context,
	w sdkwallet.Interface,
	tx *transaction.Transaction,
	rawBeef []byte,
	outIdx uint32,
	paidSats uint64,
	preRaw, sufRaw []byte,
	senderPub *ec.PublicKey,
	offerID string,
) error {
	if _, isProto := w.(*sdkwallet.CompletedProtoWallet); isProto {
		return nil
	}
	_, _, netName := e.selfIdentity()
	if netName == "memory" {
		return nil
	}
	intCtx := nwallet.WithIncomingInternalize(nwallet.WithPreverifiedTx(ctx, tx))
	res, err := w.InternalizeAction(intCtx, sdkwallet.InternalizeActionArgs{
		Tx:          rawBeef,
		Description: fmt.Sprintf("Nektar Market sale %s (%d sats)", offerID, paidSats),
		Labels:      []string{"nektar-market", "sale", "brc29"},
		Outputs: []sdkwallet.InternalizeOutput{{
			OutputIndex: outIdx,
			Protocol:    sdkwallet.InternalizeProtocolWalletPayment,
			PaymentRemittance: &sdkwallet.Payment{
				DerivationPrefix:  preRaw,
				DerivationSuffix:  sufRaw,
				SenderIdentityKey: senderPub,
			},
		}},
	}, "nektar-market")
	if err != nil {
		return fmt.Errorf("market fulfill: internalize BRC-29 payment: %w", err)
	}
	if res == nil || !res.Accepted {
		return errors.New("market fulfill: seller wallet rejected BRC-29 payment")
	}
	return nil
}

func (e *Engine) packageFulfillmentArtifact(
	ctx context.Context,
	listing *MarketListingRecord,
	buyerPub, payTxID string,
	paidSats uint64,
) (*FulfillResponse, error) {
	selfPub, selfHandle, _ := e.selfIdentity()
	resp := &FulfillResponse{
		OK:           true,
		OfferID:      listing.OfferID,
		ProductKind:  listing.ProductKind,
		AccessTier:   firstNonEmpty(listing.AccessTier, "public"),
		SellerPubHex: selfPub,
		BuyerPubHex:  buyerPub,
		PaymentTxID:  payTxID,
		PaidSats:     paidSats,
	}
	if listing.ProductKind == bstack.MarketProductKeyRingPass {
		return e.packageKeyRingFulfillment(ctx, listing, resp, selfPub, selfHandle, buyerPub, payTxID)
	}
	return e.packagePacketFulfillment(ctx, listing, resp, selfPub, selfHandle, buyerPub, payTxID)
}

func (e *Engine) packagePacketFulfillment(
	ctx context.Context,
	listing *MarketListingRecord,
	resp *FulfillResponse,
	selfPub, selfHandle, buyerPub, payTxID string,
) (*FulfillResponse, error) {
	var rawPkt []byte
	var seqs []int64
	for _, f := range listing.Fragments {
		if f.Seq > 0 {
			seqs = append(seqs, int64(f.Seq)) // #nosec G115 -- sequence numbers are bounded positive integers
		}
	}
	var seq int64
	if len(seqs) > 0 {
		seq = seqs[0]
	}
	var shareOut struct {
		PacketBase64 string `json:"packetBase64"`
	}
	shareReq := map[string]any{
		"space":             listing.Space,
		"seq":               seq,
		"seqs":              seqs,
		"includeLineage":    true,
		"deliveryMode":      resp.AccessTier,
		"ownerVaultRelease": resp.AccessTier == "vault_e2e" && listing.OwnerVaultConfirmed,
		"fromHandle":        selfHandle,
		"recipientPubHex":   buyerPub,
		"paymentTxid":       payTxID,
		"offerId":           listing.OfferID,
		"title":             listing.Title,
		"dryRun":            false,
		"deliverBbox":       false,
	}
	if err := e.callCompanionJSON(ctx, http.MethodPost, "/v1/share", shareReq, &shareOut); err == nil && shareOut.PacketBase64 != "" {
		rawPkt, _ = base64.StdEncoding.DecodeString(shareOut.PacketBase64)
	}
	if len(rawPkt) == 0 && resp.AccessTier == "public" && listing.PacketBase64 != "" {
		rawPkt, _ = base64.StdEncoding.DecodeString(listing.PacketBase64)
	}
	if len(rawPkt) == 0 {
		return nil, fmt.Errorf("market fulfill: failed to package MemoryPacket for %s", listing.OfferID)
	}
	isPrivate := resp.AccessTier == "context_e2e" || resp.AccessTier == "vault_e2e"
	if buyerPub != "" && e.mem != nil && e.mem.Chain() != nil && e.mem.Chain().WalletInterface() != nil {
		_, envCBOR, _, sErr := bstack.SealBboxHandoffEnvelope(ctx, e.mem.Chain().WalletInterface(), bstack.SealBboxHandoffInput{
			Office:       firstNonEmpty(listing.BboxOffice, "nektar"),
			Box:          bstack.BboxBoxHandoff,
			FromPub:      selfPub,
			ToPub:        buyerPub,
			SenderHandle: selfHandle,
			Kind:         bstack.BboxHandoffKindMemoryPacket,
			Space:        listing.Space,
			Title:        listing.Title,
			PriceSats:    listing.PriceSats,
			PacketBytes:  rawPkt,
			PaymentTxID:  payTxID,
		})
		if sErr == nil && len(envCBOR) > 0 {
			resp.SealedEnvelopeB64 = base64.StdEncoding.EncodeToString(envCBOR)
			return resp, nil
		}
		if isPrivate {
			return nil, fmt.Errorf("market fulfill: E2E boxrec sealing failed for private listing %s: %w", listing.OfferID, sErr)
		}
	}
	if isPrivate {
		return nil, fmt.Errorf("market fulfill: private E2E listing %s refuses unsealed plaintext delivery", listing.OfferID)
	}
	resp.PacketBase64 = base64.StdEncoding.EncodeToString(rawPkt)
	return resp, nil
}

func (e *Engine) packageKeyRingFulfillment(
	ctx context.Context,
	listing *MarketListingRecord,
	resp *FulfillResponse,
	selfPub, selfHandle, buyerPub, payTxID string,
) (*FulfillResponse, error) {
	minE := max(listing.MinEpoch, 1)
	maxE := max(listing.MaxEpoch, minE)
	krJSON, err := e.issueBuyerPublicKeyRing(ctx, listing.Space, minE, maxE, buyerPub, listing.KeyRingJSON)
	if err != nil {
		return nil, err
	}
	if err := validatePublicOnlyKeyRingJSON(krJSON, listing.Space, minE, maxE, ""); err != nil {
		return nil, fmt.Errorf("market fulfill: seller KeyRing safety check failed: %w", err)
	}
	if buyerPub != "" && e.mem != nil && e.mem.Chain() != nil && e.mem.Chain().WalletInterface() != nil {
		_, envCBOR, _, sErr := bstack.SealBboxHandoffEnvelope(ctx, e.mem.Chain().WalletInterface(), bstack.SealBboxHandoffInput{
			Office:          firstNonEmpty(listing.BboxOffice, "nektar"),
			Box:             bstack.BboxBoxKeyRing,
			FromPub:         selfPub,
			ToPub:           buyerPub,
			SenderHandle:    selfHandle,
			Kind:            bstack.BboxHandoffKindKeyRing,
			Space:           listing.Space,
			Title:           listing.Title,
			PriceSats:       listing.PriceSats,
			KeyRingEnvelope: json.RawMessage(krJSON),
			PaymentTxID:     payTxID,
		})
		if sErr == nil && len(envCBOR) > 0 {
			resp.SealedEnvelopeB64 = base64.StdEncoding.EncodeToString(envCBOR)
			return resp, nil
		}
	}
	resp.KeyRingJSON = krJSON
	return resp, nil
}

func (e *Engine) issueBuyerPublicKeyRing(ctx context.Context, space string, minE, maxE uint64, buyerPub, cachedJSON string) (string, error) {
	if e.mem != nil {
		principal := firstNonEmpty(buyerPub, e.mem.Chain().IdentityPubHex())
		kr, err := e.mem.IssueKeyRing(ctx, lattice.KeyRingRequest{
			PrincipalPubHex:         principal,
			IssuedAt:                time.Now().Unix(),
			AllowOwnerVaultInternal: false,
			Grants: []lattice.KeyRingGrantRequest{{
				Shard:          space,
				MinEpoch:       minE,
				MaxEpoch:       maxE,
				AllowedTiers:   []int{0},
				AllowedDomains: []string{lattice.DefaultDomain},
			}},
		})
		if err == nil && kr != nil {
			raw, mErr := json.Marshal(kr)
			if mErr == nil {
				return string(raw), nil
			}
		}
	}
	var krOut map[string]any
	if err := e.callCompanionJSON(ctx, http.MethodPost, "/v1/spaces/"+url.PathEscape(space)+"/keyring", map[string]any{
		"space": space, "publicOnly": true, "minEpoch": minE, "maxEpoch": maxE, "principalPubHex": buyerPub,
	}, &krOut); err == nil {
		if raw, mErr := json.Marshal(krOut["keyRing"]); mErr == nil && len(raw) > 2 {
			return string(raw), nil
		}
	}
	if strings.TrimSpace(cachedJSON) != "" {
		return cachedJSON, nil
	}
	return "", fmt.Errorf("market fulfill: unable to issue Public-only KeyRing for %s [%d..%d]", space, minE, maxE)
}

func (e *Engine) recordSellerFulfillment(
	listing *MarketListingRecord,
	buyerPub, buyerHandle, payTxID string,
	paidSats uint64,
	pay *MarketBRC29Payment,
) {
	now := time.Now().Unix()
	evKind := "fragment_sale"
	if listing.ProductKind == bstack.MarketProductKeyRingPass {
		evKind = "keyring_sale"
	}
	var dPre, dSuf string
	if pay != nil {
		dPre, dSuf = pay.DerivationPrefix, pay.DerivationSuffix
	}
	counterparty := firstNonEmpty(buyerHandle, e.resolvePeerHandle(buyerPub), truncatePub(buyerPub))

	e.mu.Lock()
	st := e.loadStateLocked()
	if idx := slices.IndexFunc(st.Listings, func(r MarketListingRecord) bool { return r.OfferID == listing.OfferID }); idx >= 0 {
		st.Listings[idx].Hits++
		if paidSats > 0 {
			st.Listings[idx].SoldCount++
			st.Listings[idx].EarnedSats += paidSats
		}
	}
	if paidSats > 0 {
		st.History = prependHistory(st.History, MarketLedgerEntry{
			ID:                 fmt.Sprintf("led-sale-%s-%d", listing.OfferID, now),
			AtUnix:             now,
			Direction:          "in",
			EventKind:          evKind,
			Headline:           fmt.Sprintf("Sold %s to %s", summarizeFragmentRefs(listing), counterparty),
			Space:              listing.Space,
			FragmentRefs:       collectRefStrings(listing.Fragments),
			OfferID:            listing.OfferID,
			CounterpartyHandle: counterparty,
			CounterpartyPubHex: buyerPub,
			HubURL:             firstSliceItem(listing.ConfirmedHubs),
			GrossSats:          paidSats,
			NetSats:            paidSats,
			Status:             "settled",
			TxID:               payTxID,
			DerivationPrefix:   dPre,
			DerivationSuffix:   dSuf,
		})
	}
	_ = e.saveStateLocked(st)
	e.mu.Unlock()

	if paidSats > 0 {
		e.emitEvent("sold", map[string]any{
			"offerId":     listing.OfferID,
			"productKind": listing.ProductKind,
			"fragments":   collectRefStrings(listing.Fragments),
			"buyerPub":    buyerPub,
			"buyerHandle": counterparty,
			"sats":        paidSats,
			"txid":        payTxID,
		})
	}
}

func truncatePub(pub string) string {
	if len(pub) > 12 {
		return pub[:12] + "..."
	}
	return pub
}
