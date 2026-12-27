package marketsvc

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	authhttp "github.com/bsv-blockchain/go-sdk/auth/clients/authhttp"

	"github.com/kryptokrates/nektar-core/bstack"
	"github.com/kryptokrates/nektar-core/lattice"
	"github.com/kryptokrates/nektar-core/sysutil"
)

// fulfillAndAdoptPurchase executes buyer-side delivery (via seller BRC-104/105 fulfillment or free public CHIRP),
// decrypts any BRC-169 boxrec envelope, verifies integrity/Zero-Vault leakage, and adopts into targetSpace.
func (e *Engine) fulfillAndAdoptPurchase(
	ctx context.Context,
	target *MarketListingRecord,
	targetSpace, sellerURLOverride string,
	payProof *MarketBRC29Payment,
) (adopted, originOK, sellerCredited bool, err error) {
	// Fast path for 0-sat public drops already present in CHIRP or local PacketBase64.
	if target.PriceSats == 0 && target.ProductKind != bstack.MarketProductKeyRingPass &&
		(target.PacketBase64 != "" || strings.HasPrefix(target.ChirpURL, "chirp://")) {
		ok, orig := e.deliverAndAdoptListing(ctx, target, targetSpace)
		if ok {
			return true, orig, false, nil
		}
		if sellerURLOverride == "" && target.SellerEndpoint == "" && !e.hasLocalListing(target.OfferID) {
			return false, orig, false, errors.New("CHIRP fetch or quarantine adoption failed")
		}
	}

	selfPub, selfHandle, _ := e.selfIdentity()
	req := FulfillRequest{
		OfferID:     target.OfferID,
		BuyerPubHex: selfPub,
		BuyerHandle: selfHandle,
		Payment:     payProof,
	}

	var fResp *FulfillResponse
	sellerURL := firstNonEmpty(strings.TrimRight(strings.TrimSpace(sellerURLOverride), "/"), target.SellerEndpoint, e.resolvePeerHostURL(target.SellerPubHex))
	switch {
	case sellerURL != "":
		var rErr error
		fResp, rErr = e.requestRemoteFulfillment(ctx, sellerURL, req)
		if rErr != nil {
			return false, false, false, rErr
		}
	case e.hasLocalListing(target.OfferID):
		var code int
		var fErr error
		fResp, code, fErr = e.FulfillOrder(ctx, req, selfPub)
		if fErr != nil {
			return false, false, false, fmt.Errorf("local fulfill (%d): %w", code, fErr)
		}
		sellerCredited = true
	default:
		return false, false, false, errors.New("seller fulfillment endpoint unavailable for paid or private E2E listing")
	}

	pktBytes, krJSON, err := e.unwrapFulfillmentPayload(ctx, target, fResp)
	if err != nil {
		return false, false, sellerCredited, err
	}
	if target.ProductKind == bstack.MarketProductKeyRingPass {
		if err := e.adoptPurchasedKeyRing(target, krJSON, targetSpace); err != nil {
			return false, false, sellerCredited, err
		}
		return true, true, sellerCredited, nil
	}
	if len(pktBytes) == 0 {
		return false, false, sellerCredited, errors.New("seller returned empty MemoryPacket payload")
	}
	var adoptOut map[string]any
	if err := e.callCompanionJSON(ctx, http.MethodPost, "/v1/adopt", map[string]any{
		"source": "base64:" + base64.StdEncoding.EncodeToString(pktBytes),
		"space":  targetSpace,
	}, &adoptOut); err != nil {
		return false, false, sellerCredited, fmt.Errorf("quarantine adoption rejected packet: %w", err)
	}
	return true, true, sellerCredited, nil
}

func (e *Engine) requestRemoteFulfillment(ctx context.Context, sellerURL string, req FulfillRequest) (*FulfillResponse, error) {
	_, _, netName := e.selfIdentity()
	opts := sysutil.SafeHTTPOptsForNetwork(netName, 10*time.Second)
	if _, err := sysutil.ValidateOutboundURL(sellerURL, opts); err != nil {
		return nil, fmt.Errorf("invalid seller fulfillment endpoint %q: %w", sellerURL, err)
	}
	endpoint := strings.TrimRight(sellerURL, "/") + "/v1/market/fulfill"
	body, err := json.Marshal(req)
	if err != nil {
		return nil, err
	}
	var payHdr string
	if req.Payment != nil {
		if rawPay, mErr := json.Marshal(req.Payment); mErr == nil {
			payHdr = string(rawPay)
		}
	}

	// Prefer mutual BRC-104 authentication via authhttp whenever the node wallet is available.
	if e.mem != nil && e.mem.Chain() != nil && e.mem.Chain().WalletInterface() != nil {
		af := authhttp.New(e.mem.Chain().WalletInterface(), authhttp.WithHttpClient(e.httpClient), authhttp.WithoutLogging())
		hdrs := map[string]string{"Content-Type": "application/json"}
		if payHdr != "" {
			hdrs["X-BSV-Payment"] = payHdr
		}
		resp, fErr := af.Fetch(ctx, endpoint, &authhttp.SimplifiedFetchRequestOptions{
			Method:  http.MethodPost,
			Headers: hdrs,
			Body:    body,
		})
		if fErr == nil && resp != nil {
			defer func() { _ = resp.Body.Close() }()
			return parseFulfillHTTPResponse(resp)
		}
		if netName != "memory" && !sysutil.IsLoopbackEndpointURL(sellerURL) {
			return nil, fmt.Errorf("BRC-104 fulfillment request failed: %w", fErr)
		}
	}

	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(body)) //nolint:gosec // G704: validated via sysutil.ValidateOutboundURL above
	if err != nil {
		return nil, err
	}
	httpReq.Header.Set("Content-Type", "application/json")
	if payHdr != "" {
		httpReq.Header.Set("X-BSV-Payment", payHdr)
	}
	resp, err := e.httpClient.Do(httpReq) //nolint:gosec // G704: validated via sysutil.ValidateOutboundURL above
	if err != nil {
		return nil, err
	}
	defer func() { _ = resp.Body.Close() }()
	return parseFulfillHTTPResponse(resp)
}

func parseFulfillHTTPResponse(resp *http.Response) (*FulfillResponse, error) {
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 12<<20))
	if err != nil {
		return nil, err
	}
	if resp.StatusCode >= 300 {
		return nil, fmt.Errorf("seller fulfillment HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(raw)))
	}
	var out FulfillResponse
	if err := json.Unmarshal(raw, &out); err != nil {
		return nil, fmt.Errorf("decode fulfillment response: %w", err)
	}
	if !out.OK {
		return nil, errors.New("seller fulfillment returned ok=false")
	}
	return &out, nil
}

func (e *Engine) unwrapFulfillmentPayload(ctx context.Context, target *MarketListingRecord, fResp *FulfillResponse) ([]byte, string, error) {
	if fResp == nil {
		return nil, "", errors.New("empty seller fulfillment response")
	}
	if fResp.SealedEnvelopeB64 != "" {
		if e.mem == nil || e.mem.Chain() == nil || e.mem.Chain().WalletInterface() == nil {
			return nil, "", errors.New("buyer wallet unavailable to open E2E boxrec envelope")
		}
		envCBOR, err := base64.StdEncoding.DecodeString(fResp.SealedEnvelopeB64)
		if err != nil {
			return nil, "", fmt.Errorf("decode sealedEnvelopeB64: %w", err)
		}
		opened, err := bstack.OpenBboxHandoffEnvelope(ctx, e.mem.Chain().WalletInterface(), envCBOR)
		if err != nil {
			return nil, "", fmt.Errorf("open BRC-169 E2E fulfillment envelope: %w", err)
		}
		if target.SellerPubHex != "" && !strings.EqualFold(opened.FromPubHex, target.SellerPubHex) {
			return nil, "", fmt.Errorf("E2E envelope sender %s does not match OfferAd seller %s", opened.FromPubHex, target.SellerPubHex)
		}
		var krJSON string
		if opened.Payload != nil && len(opened.Payload.KeyRingEnvelope) > 0 {
			krJSON = string(opened.Payload.KeyRingEnvelope)
		}
		return opened.PacketBytes, krJSON, nil
	}
	if target.AccessTier == "context_e2e" || target.AccessTier == "vault_e2e" {
		return nil, "", errors.New("private E2E listing requires BRC-169 sealedEnvelopeB64 (plaintext rejected)")
	}
	var pktBytes []byte
	if fResp.PacketBase64 != "" {
		var err error
		pktBytes, err = base64.StdEncoding.DecodeString(fResp.PacketBase64)
		if err != nil {
			return nil, "", fmt.Errorf("decode fulfillment packetBase64: %w", err)
		}
	}
	return pktBytes, fResp.KeyRingJSON, nil
}

func validatePublicOnlyKeyRingJSON(krJSON, expectedSpace string, minE, maxE uint64, expectedIssuerPub string) error {
	if strings.TrimSpace(krJSON) == "" {
		return errors.New("empty KeyRing JSON")
	}
	var kr lattice.KeyRing
	if err := json.Unmarshal([]byte(krJSON), &kr); err != nil {
		return fmt.Errorf("invalid KeyRing JSON: %w", err)
	}
	if len(kr.Grants) == 0 {
		return errors.New("KeyRing has zero grants")
	}
	if err := lattice.VerifyKeyRingSignatureAt(&kr, expectedIssuerPub, time.Now().Unix()); err != nil {
		return fmt.Errorf("KeyRing signature verification failed: %w", err)
	}
	matchedSpace := expectedSpace == ""
	for _, gr := range kr.Grants {
		for _, tier := range gr.Scope.AllowedTiers {
			if tier >= 25 {
				return fmt.Errorf("KeyRing contains non-Public tier %d (only Public level 0 permitted)", tier)
			}
		}
		for tier := range gr.TierEpochSeeds {
			if tier >= 25 {
				return fmt.Errorf("KeyRing seed map contains non-Public tier %d", tier)
			}
		}
		if expectedSpace != "" && strings.EqualFold(gr.Scope.Shard, expectedSpace) {
			matchedSpace = true
			if minE > 0 && gr.Scope.MinEpoch > minE {
				return fmt.Errorf("KeyRing minEpoch %d does not cover requested %d", gr.Scope.MinEpoch, minE)
			}
			if maxE > 0 && gr.Scope.MaxEpoch < maxE {
				return fmt.Errorf("KeyRing maxEpoch %d does not cover requested %d", gr.Scope.MaxEpoch, maxE)
			}
		}
	}
	if !matchedSpace {
		return fmt.Errorf("KeyRing contains no grant for space %q", expectedSpace)
	}
	return nil
}

func (e *Engine) adoptPurchasedKeyRing(target *MarketListingRecord, krJSON, targetSpace string) error {
	if err := validatePublicOnlyKeyRingJSON(krJSON, target.Space, target.MinEpoch, target.MaxEpoch, ""); err != nil {
		return err
	}
	var kr lattice.KeyRing
	_ = json.Unmarshal([]byte(krJSON), &kr)
	if target.SellerPubHex != "" && kr.IssuerPubHex != "" && !strings.EqualFold(kr.IssuerPubHex, target.SellerPubHex) {
		if err := lattice.VerifyKeyRingSignatureAt(&kr, kr.IssuerPubHex, time.Now().Unix()); err != nil {
			return err
		}
	}
	if e.mem == nil || e.mem.DB() == nil {
		return nil
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	var rings map[string]PurchasedKeyRingRecord
	_, _ = e.mem.DB().GetJSON(kvMarketKeyRingsV1, &rings)
	if rings == nil {
		rings = make(map[string]PurchasedKeyRingRecord)
	}
	rings[target.OfferID] = PurchasedKeyRingRecord{
		OfferID:      target.OfferID,
		Space:        target.Space,
		TargetSpace:  targetSpace,
		SellerPubHex: target.SellerPubHex,
		MinEpoch:     target.MinEpoch,
		MaxEpoch:     target.MaxEpoch,
		KeyRingJSON:  krJSON,
		AdoptedAt:    time.Now().Unix(),
	}
	return e.mem.DB().SetJSON(kvMarketKeyRingsV1, rings)
}

// GetPurchasedKeyRing returns a previously acquired & verified KeyRing pass by OfferID.
func (e *Engine) GetPurchasedKeyRing(offerID string) (*PurchasedKeyRingRecord, bool) {
	if e == nil || e.mem == nil || e.mem.DB() == nil {
		return nil, false
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	var rings map[string]PurchasedKeyRingRecord
	if ok, _ := e.mem.DB().GetJSON(kvMarketKeyRingsV1, &rings); !ok || rings == nil {
		return nil, false
	}
	rec, ok := rings[strings.TrimSpace(offerID)]
	if !ok {
		return nil, false
	}
	return &rec, true
}
