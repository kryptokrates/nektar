package memory

import (
	"bytes"
	"codeberg.org/TauCeti/mangle-go/ast"
	"codeberg.org/TauCeti/mangle-go/parse"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/kryptokrates/nektar-core/hub"
	"github.com/kryptokrates/nektar/internal/reasoning"
	"github.com/kryptokrates/nektar/internal/render"
	"github.com/kryptokrates/nektar/internal/verifycore"
	"io"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"
)

// QueryPaidHubOffer discovers and verifies an external provider's Capability Manifest on hubURL,
// enforces buyer price cap + SSRF + circuit breaker, executes BRC-105 HTTP 402 pay-per-use adjudication
// directly against the provider, and verifies the returned AuditBundle & RulesRoot offline!
func (s *Service) QueryPaidHubOffer(ctx context.Context, in QueryPaidOfferInput) (*QueryPaidOfferResult, error) {
	if s == nil || s.port == nil {
		return nil, errors.New("memory: chain port required")
	}
	if strings.TrimSpace(in.QueryAtom) == "" {
		return nil, errors.New("memory: queryAtom is required")
	}
	offer, err := s.FetchHubOfferManifest(ctx, in.HubURL, in.OfferID)
	if err != nil {
		return nil, err
	}
	if reason, tripped := s.IsOfferProviderTripped(offer.ProviderPubHex); tripped {
		return nil, fmt.Errorf("%w (%s)", ErrOfferProviderTripped, reason)
	}
	if offer.VerdictPriceSats > in.MaxPriceSats {
		return nil, fmt.Errorf("%w (offer requires %d sats > buyer cap %d sats)", ErrOfferPriceExceedsCap, offer.VerdictPriceSats, in.MaxPriceSats)
	}
	if err := hub.ValidateOfferEndpointURL(offer.AdjudicateURL, s.port.Network()); err != nil {
		return nil, err
	}

	allowedBuyerInputs := make(map[string]bool, len(offer.RequiredInputs))
	for _, ri := range offer.RequiredInputs {
		allowedBuyerInputs[fmt.Sprintf("%s/%d", ri.Predicate, ri.Arity)] = true
	}
	adjPayload := map[string]any{
		"shard":                offer.Shard,
		"queryAtom":            strings.TrimSpace(in.QueryAtom),
		"prohibitionQueryAtom": strings.TrimSpace(in.ProhibitionQueryAtom),
		"exportBundle":         true,
	}
	if len(in.QueryFacts) > 0 {
		validatedFacts, vfErr := validateCallerQueryFactsWithAllowlist(in.QueryFacts, allowedBuyerInputs)
		if vfErr != nil {
			return nil, vfErr
		}
		adjPayload["queryFacts"] = validatedFacts
	}
	reqBytes, err := json.Marshal(adjPayload)
	if err != nil {
		return nil, err
	}
	qSum := sha256.Sum256(reqBytes)
	qHash := hex.EncodeToString(qSum[:])

	client := s.hubPackHTTPClient(30 * time.Second)
	doCall := func(brc105Header string) (*http.Response, []byte, error) {
		req, rErr := http.NewRequestWithContext(ctx, http.MethodPost, offer.AdjudicateURL, bytes.NewReader(reqBytes))
		if rErr != nil {
			return nil, nil, rErr
		}
		req.Header.Set("Content-Type", "application/json")
		if brc105Header != "" {
			req.Header.Set("x-bsv-payment", brc105Header)
		}
		resp, dErr := client.Do(req)
		if dErr != nil {
			return nil, nil, dErr
		}
		defer resp.Body.Close()
		b, _ := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
		return resp, b, nil
	}

	resp, respBody, err := doCall("") //nolint:bodyclose // response body is read and closed inside doCall
	if err != nil {
		return nil, fmt.Errorf("memory: call provider adjudicate: %w", err)
	}
	var paidSats uint64
	if resp.StatusCode == http.StatusPaymentRequired {
		reqSats, _ := strconv.ParseUint(strings.TrimSpace(resp.Header.Get("x-bsv-payment-satoshis-required")), 10, 64)
		if reqSats == 0 {
			reqSats = offer.VerdictPriceSats
		}
		if reqSats > in.MaxPriceSats {
			return nil, fmt.Errorf("%w (provider 402 requested %d sats > buyer cap %d sats)", ErrOfferPriceExceedsCap, reqSats, in.MaxPriceSats)
		}
		payee := strings.ToLower(strings.TrimSpace(resp.Header.Get("x-bsv-payment-payee")))
		if payee != "" && !strings.EqualFold(payee, offer.PayeePubHex) {
			return nil, fmt.Errorf("%w (402 payee=%s, manifest payee=%s)", ErrOfferPayeeMismatch, payee, offer.PayeePubHex)
		}
		if in.PayBRC105 == nil {
			return nil, errors.New("memory: BRC-105 payment builder callback required for paid offer")
		}
		memo := fmt.Sprintf("%s|%s|%s", offer.ID, offer.RulesRoot[:16], qHash[:16])
		payHdr, pErr := in.PayBRC105(ctx, offer.PayeePubHex, reqSats, memo)
		if pErr != nil {
			return nil, fmt.Errorf("memory: build BRC-105 payment: %w", pErr)
		}
		resp, respBody, err = doCall(payHdr) //nolint:bodyclose // response body is read and closed inside doCall
		// If the buyer ALREADY paid and broadcast this BRC-105 TX, automatically retry with the
		// EXACT same payHdr (zero extra sats!) on transient 502/503/504 tunnel timeouts so the
		// provider's idempotent response cache delivers the signed AuditBundle reliably.
		for attempt := 1; attempt <= 2 && (err != nil || (resp != nil && (resp.StatusCode == http.StatusBadGateway || resp.StatusCode == http.StatusServiceUnavailable || resp.StatusCode == http.StatusGatewayTimeout))); attempt++ {
			select {
			case <-ctx.Done():
				return nil, fmt.Errorf("memory: paid provider adjudicate call: %w", ctx.Err())
			case <-time.After(time.Duration(attempt) * time.Second):
			}
			resp, respBody, err = doCall(payHdr) //nolint:bodyclose // response body is read and closed inside doCall
		}
		if err != nil {
			return nil, fmt.Errorf("memory: paid provider adjudicate call: %w", err)
		}
		paidSats = reqSats
		if ps, pErr := strconv.ParseUint(strings.TrimSpace(resp.Header.Get("x-bsv-payment-satoshis-paid")), 10, 64); pErr == nil && ps > 0 {
			paidSats = ps
		}
	}
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("memory: provider returned HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(respBody)))
	}

	var adjRes AdjudicateResult
	if err := json.Unmarshal(respBody, &adjRes); err != nil {
		s.TripOfferProvider(offer.ProviderPubHex, "malformed adjudicate response JSON")
		return nil, fmt.Errorf("memory: decode provider adjudicate response: %w", err)
	}
	if adjRes.Bundle == nil {
		s.TripOfferProvider(offer.ProviderPubHex, "missing AuditBundle in paid adjudicate response")
		return nil, errors.New("memory: provider omitted required AuditBundle for offline verification")
	}

	vRes, vErr := verifycore.VerifyAuditBundle(ctx, adjRes.Bundle, verifycore.AuditVerifyOptions{
		OfflineStructural:    true,
		AllowUnanchored:      true,
		TrustedPolicyDAGRoot: offer.PolicyRoot,
		ExpectedGenesisPub:   offer.ProviderPubHex,
	})
	if vErr != nil || vRes == nil || !vRes.OK {
		detail := auditVerifyFailureDetail(vRes, vErr)
		s.TripOfferProvider(offer.ProviderPubHex, fmt.Sprintf("AuditBundle verification failed: %s", detail))
		return nil, fmt.Errorf("memory: paid AuditBundle failed offline verification: %s", detail)
	}

	// Verify Transition roots against signed Hub Capability Manifest (catches silent rule swapping!).
	tr := adjRes.Bundle.Adjudication
	if tr == nil || !strings.EqualFold(tr.RulesRoot, offer.RulesRoot) {
		gotRoot := ""
		if tr != nil {
			gotRoot = tr.RulesRoot
		}
		s.TripOfferProvider(offer.ProviderPubHex, fmt.Sprintf("rulesRoot mismatch: got %s want %s", gotRoot, offer.RulesRoot))
		return nil, fmt.Errorf("%w (got rulesRoot=%s, hub manifest pinned=%s)", ErrOfferRulesRootMismatch, gotRoot, offer.RulesRoot)
	}
	if offer.ABoxMode == "pinned" && !strings.EqualFold(tr.ABoxRoot, offer.ABoxRoot) {
		s.TripOfferProvider(offer.ProviderPubHex, fmt.Sprintf("pinned aboxRoot mismatch: got %s want %s", tr.ABoxRoot, offer.ABoxRoot))
		return nil, fmt.Errorf("%w (pinned aboxRoot mismatch: got %s, want %s)", ErrOfferRulesRootMismatch, tr.ABoxRoot, offer.ABoxRoot)
	}
	if offer.ABoxMode == "anchored_tip" && tr.SignerPub != "" && !strings.EqualFold(tr.SignerPub, offer.ProviderPubHex) {
		s.TripOfferProvider(offer.ProviderPubHex, "transition signerPub mismatch")
		return nil, fmt.Errorf("%w (transition signerPub mismatch)", ErrOfferRulesRootMismatch)
	}

	paidTxID := strings.TrimSpace(resp.Header.Get("x-bsv-payment-txid"))
	s.cacheVerifiedPaidReceipt(CachedPaidReceipt{
		ReceiptToken:       adjRes.ReceiptToken,
		OfferID:            offer.ID,
		HubURL:             in.HubURL,
		ProviderPubHex:     offer.ProviderPubHex,
		ExpectedRulesRoot:  offer.RulesRoot,
		ExpectedPolicyRoot: offer.PolicyRoot,
		ExpectedABoxMode:   offer.ABoxMode,
		ExpectedABoxRoot:   offer.ABoxRoot,
		PaidSats:           paidSats,
		PaidTxID:           paidTxID,
		Bundle:             adjRes.Bundle,
	})

	return &QueryPaidOfferResult{
		OfferID:            offer.ID,
		HubURL:             in.HubURL,
		ProviderPubHex:     offer.ProviderPubHex,
		Shard:              offer.Shard,
		QueryAtom:          in.QueryAtom,
		Verdict:            adjRes.Verdict,
		ReceiptToken:       adjRes.ReceiptToken,
		VerifyURL:          adjRes.VerifyURL,
		PaidSats:           paidSats,
		PaidTxID:           paidTxID,
		IdempotentReplay:   strings.EqualFold(resp.Header.Get("x-bsv-payment-idempotent-replay"), "true"),
		VerifiedOffline:    true,
		RulesRootMatched:   true,
		ABoxMode:           offer.ABoxMode,
		BundleVerification: vRes,
		AdjudicationResult: &adjRes,
	}, nil
}

// QueryPaidOfferBatchItem is one query in a multi-query Atomic Batch-402 request.
type QueryPaidOfferBatchItem struct {
	QueryAtom            string   `json:"queryAtom"`
	ProhibitionQueryAtom string   `json:"prohibitionQueryAtom,omitempty"`
	QueryFacts           []string `json:"queryFacts,omitempty"`
}

// QueryPaidOfferBatchInput evaluates 1..32 queries against an external Hub offer in ONE HTTP call and ONE BRC-105 BSV TX.
type QueryPaidOfferBatchInput struct {
	HubURL       string                    `json:"hubUrl"`
	OfferID      string                    `json:"offerId"`
	Queries      []QueryPaidOfferBatchItem `json:"queries"`
	MaxPriceSats uint64                    `json:"maxPriceSats"`
	PayBRC105    BRC105PayHeaderFunc       `json:"-"`
}

// QueryPaidOfferBatchResult returns all offline-verified verdicts for an Atomic Batch-402 call.
type QueryPaidOfferBatchResult struct {
	OfferID          string                  `json:"offerId"`
	HubURL           string                  `json:"hubUrl"`
	ProviderPubHex   string                  `json:"providerPubHex"`
	Shard            string                  `json:"shard"`
	Count            int                     `json:"count"`
	TotalPaidSats    uint64                  `json:"totalPaidSats"`
	PaidTxID         string                  `json:"paidTxid,omitempty"`
	IdempotentReplay bool                    `json:"idempotentReplay,omitempty"`
	ABoxMode         string                  `json:"aboxMode"`
	Results          []*QueryPaidOfferResult `json:"results"`
}

// QueryPaidHubOfferBatch executes an atomic multi-query BRC-105 HTTP 402 adjudication against
// `<offer.AdjudicateURL>/batch` using ONE HTTP payment roundtrip and ONE BSV transaction,
// verifying EVERY returned AuditBundle + RulesRoot offline before returning.
func (s *Service) QueryPaidHubOfferBatch(ctx context.Context, in QueryPaidOfferBatchInput) (*QueryPaidOfferBatchResult, error) {
	if s == nil || s.port == nil {
		return nil, errors.New("memory: chain port required")
	}
	if len(in.Queries) == 0 || len(in.Queries) > 32 {
		return nil, fmt.Errorf("memory: paid batch adjudication requires 1..32 queries (got %d)", len(in.Queries))
	}
	offer, err := s.FetchHubOfferManifest(ctx, in.HubURL, in.OfferID)
	if err != nil {
		return nil, err
	}
	if reason, tripped := s.IsOfferProviderTripped(offer.ProviderPubHex); tripped {
		return nil, fmt.Errorf("%w (%s)", ErrOfferProviderTripped, reason)
	}
	expectedTotal := offer.VerdictPriceSats * uint64(len(in.Queries))
	if expectedTotal > in.MaxPriceSats {
		return nil, fmt.Errorf("%w (batch of %d requires %d sats > buyer cap %d sats)", ErrOfferPriceExceedsCap, len(in.Queries), expectedTotal, in.MaxPriceSats)
	}
	batchURL := strings.TrimRight(strings.TrimSpace(offer.AdjudicateURL), "/") + "/batch"
	if err := hub.ValidateOfferEndpointURL(batchURL, s.port.Network()); err != nil {
		return nil, err
	}

	allowedBuyerInputs := make(map[string]bool, len(offer.RequiredInputs))
	for _, ri := range offer.RequiredInputs {
		allowedBuyerInputs[fmt.Sprintf("%s/%d", ri.Predicate, ri.Arity)] = true
	}
	wireQueries := make([]map[string]any, 0, len(in.Queries))
	for i, q := range in.Queries {
		qa := strings.TrimSpace(q.QueryAtom)
		if qa == "" {
			return nil, fmt.Errorf("memory: batch queries[%d] missing queryAtom", i)
		}
		item := map[string]any{
			"queryAtom": qa,
		}
		if pq := strings.TrimSpace(q.ProhibitionQueryAtom); pq != "" {
			item["prohibitionQueryAtom"] = pq
		}
		if len(q.QueryFacts) > 0 {
			vf, vfErr := validateCallerQueryFactsWithAllowlist(q.QueryFacts, allowedBuyerInputs)
			if vfErr != nil {
				return nil, fmt.Errorf("memory: batch queries[%d]: %w", i, vfErr)
			}
			item["queryFacts"] = vf
		}
		wireQueries = append(wireQueries, item)
	}
	reqBytes, err := json.Marshal(map[string]any{
		"shard":        offer.Shard,
		"queries":      wireQueries,
		"exportBundle": true,
	})
	if err != nil {
		return nil, err
	}
	qSum := sha256.Sum256(reqBytes)
	qHash := hex.EncodeToString(qSum[:])

	client := s.hubPackHTTPClient(30 * time.Second)
	doCall := func(brc105Header string) (*http.Response, []byte, error) {
		req, rErr := http.NewRequestWithContext(ctx, http.MethodPost, batchURL, bytes.NewReader(reqBytes))
		if rErr != nil {
			return nil, nil, rErr
		}
		req.Header.Set("Content-Type", "application/json")
		if brc105Header != "" {
			req.Header.Set("x-bsv-payment", brc105Header)
		}
		resp, dErr := client.Do(req)
		if dErr != nil {
			return nil, nil, dErr
		}
		defer resp.Body.Close()
		b, _ := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
		return resp, b, nil
	}

	resp, respBody, err := doCall("") //nolint:bodyclose // response body is read and closed inside doCall
	if err != nil {
		return nil, fmt.Errorf("memory: call provider batch adjudicate: %w", err)
	}
	var paidSats uint64
	if resp.StatusCode == http.StatusPaymentRequired {
		reqSats, _ := strconv.ParseUint(strings.TrimSpace(resp.Header.Get("x-bsv-payment-satoshis-required")), 10, 64)
		if reqSats == 0 {
			reqSats = expectedTotal
		}
		if reqSats > in.MaxPriceSats {
			return nil, fmt.Errorf("%w (provider 402 requested %d sats > buyer cap %d sats)", ErrOfferPriceExceedsCap, reqSats, in.MaxPriceSats)
		}
		payee := strings.ToLower(strings.TrimSpace(resp.Header.Get("x-bsv-payment-payee")))
		if payee == "" {
			payee = strings.ToLower(strings.TrimSpace(resp.Header.Get("x-nektar-payee-pubkey")))
		}
		if payee != "" && !strings.EqualFold(payee, offer.PayeePubHex) {
			return nil, fmt.Errorf("%w (402 payee=%s, manifest payee=%s)", ErrOfferPayeeMismatch, payee, offer.PayeePubHex)
		}
		if in.PayBRC105 == nil {
			return nil, errors.New("memory: BRC-105 payment builder callback required for paid batch offer")
		}
		memo := fmt.Sprintf("batch:%s|%s|%s", offer.ID, offer.RulesRoot[:16], qHash[:16])
		payHdr, pErr := in.PayBRC105(ctx, offer.PayeePubHex, reqSats, memo)
		if pErr != nil {
			return nil, fmt.Errorf("memory: build BRC-105 batch payment: %w", pErr)
		}
		resp, respBody, err = doCall(payHdr) //nolint:bodyclose // response body is read and closed inside doCall
		for attempt := 1; attempt <= 2 && (err != nil || (resp != nil && (resp.StatusCode == http.StatusBadGateway || resp.StatusCode == http.StatusServiceUnavailable || resp.StatusCode == http.StatusGatewayTimeout))); attempt++ {
			select {
			case <-ctx.Done():
				return nil, fmt.Errorf("memory: paid provider batch adjudicate call: %w", ctx.Err())
			case <-time.After(time.Duration(attempt) * time.Second):
			}
			resp, respBody, err = doCall(payHdr) //nolint:bodyclose // response body is read and closed inside doCall
		}
		if err != nil {
			return nil, fmt.Errorf("memory: paid provider batch adjudicate call: %w", err)
		}
		paidSats = reqSats
		if ps, pErr := strconv.ParseUint(strings.TrimSpace(resp.Header.Get("x-bsv-payment-satoshis-paid")), 10, 64); pErr == nil && ps > 0 {
			paidSats = ps
		}
	}
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("memory: provider batch returned HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(respBody)))
	}

	var batchRes AdjudicateBatchResult
	if err := json.Unmarshal(respBody, &batchRes); err != nil {
		s.TripOfferProvider(offer.ProviderPubHex, "malformed batch adjudicate response JSON")
		return nil, fmt.Errorf("memory: decode provider batch adjudicate response: %w", err)
	}
	if len(batchRes.Results) != len(in.Queries) {
		s.TripOfferProvider(offer.ProviderPubHex, fmt.Sprintf("batch count mismatch: got %d want %d", len(batchRes.Results), len(in.Queries)))
		return nil, fmt.Errorf("memory: provider returned %d batch results (expected %d)", len(batchRes.Results), len(in.Queries))
	}

	paidTxID := strings.TrimSpace(resp.Header.Get("x-bsv-payment-txid"))
	idempReplay := strings.EqualFold(resp.Header.Get("x-bsv-payment-idempotent-replay"), "true")
	perQueryPaid := paidSats / uint64(len(in.Queries))
	verifiedItems := make([]*QueryPaidOfferResult, 0, len(batchRes.Results))

	for i, adjRes := range batchRes.Results {
		if adjRes == nil || adjRes.Bundle == nil {
			s.TripOfferProvider(offer.ProviderPubHex, fmt.Sprintf("missing AuditBundle in batch item[%d]", i))
			return nil, fmt.Errorf("memory: provider omitted required AuditBundle for batch item[%d]", i)
		}
		vRes, vErr := verifycore.VerifyAuditBundle(ctx, adjRes.Bundle, verifycore.AuditVerifyOptions{
			OfflineStructural:    true,
			AllowUnanchored:      true,
			TrustedPolicyDAGRoot: offer.PolicyRoot,
			ExpectedGenesisPub:   offer.ProviderPubHex,
		})
		if vErr != nil || vRes == nil || !vRes.OK {
			detail := auditVerifyFailureDetail(vRes, vErr)
			s.TripOfferProvider(offer.ProviderPubHex, fmt.Sprintf("batch[%d] AuditBundle verification failed: %s", i, detail))
			return nil, fmt.Errorf("memory: paid batch[%d] AuditBundle failed offline verification: %s", i, detail)
		}
		tr := adjRes.Bundle.Adjudication
		if tr == nil || !strings.EqualFold(tr.RulesRoot, offer.RulesRoot) {
			gotRoot := ""
			if tr != nil {
				gotRoot = tr.RulesRoot
			}
			s.TripOfferProvider(offer.ProviderPubHex, fmt.Sprintf("batch[%d] rulesRoot mismatch: got %s want %s", i, gotRoot, offer.RulesRoot))
			return nil, fmt.Errorf("%w (batch[%d] got rulesRoot=%s, hub manifest pinned=%s)", ErrOfferRulesRootMismatch, i, gotRoot, offer.RulesRoot)
		}
		if offer.ABoxMode == "pinned" && !strings.EqualFold(tr.ABoxRoot, offer.ABoxRoot) {
			s.TripOfferProvider(offer.ProviderPubHex, fmt.Sprintf("batch[%d] pinned aboxRoot mismatch", i))
			return nil, fmt.Errorf("%w (batch[%d] pinned aboxRoot mismatch)", ErrOfferRulesRootMismatch, i)
		}
		if offer.ABoxMode == "anchored_tip" && tr.SignerPub != "" && !strings.EqualFold(tr.SignerPub, offer.ProviderPubHex) {
			s.TripOfferProvider(offer.ProviderPubHex, fmt.Sprintf("batch[%d] transition signerPub mismatch", i))
			return nil, fmt.Errorf("%w (batch[%d] transition signerPub mismatch)", ErrOfferRulesRootMismatch, i)
		}
		s.cacheVerifiedPaidReceipt(CachedPaidReceipt{
			ReceiptToken:       adjRes.ReceiptToken,
			OfferID:            offer.ID,
			HubURL:             in.HubURL,
			ProviderPubHex:     offer.ProviderPubHex,
			ExpectedRulesRoot:  offer.RulesRoot,
			ExpectedPolicyRoot: offer.PolicyRoot,
			ExpectedABoxMode:   offer.ABoxMode,
			ExpectedABoxRoot:   offer.ABoxRoot,
			PaidSats:           perQueryPaid,
			PaidTxID:           paidTxID,
			Bundle:             adjRes.Bundle,
		})
		verifiedItems = append(verifiedItems, &QueryPaidOfferResult{
			OfferID:            offer.ID,
			HubURL:             in.HubURL,
			ProviderPubHex:     offer.ProviderPubHex,
			Shard:              offer.Shard,
			QueryAtom:          in.Queries[i].QueryAtom,
			Verdict:            adjRes.Verdict,
			ReceiptToken:       adjRes.ReceiptToken,
			VerifyURL:          adjRes.VerifyURL,
			PaidSats:           perQueryPaid,
			PaidTxID:           paidTxID,
			IdempotentReplay:   idempReplay,
			VerifiedOffline:    true,
			RulesRootMatched:   true,
			ABoxMode:           offer.ABoxMode,
			BundleVerification: vRes,
			AdjudicationResult: adjRes,
		})
	}

	return &QueryPaidOfferBatchResult{
		OfferID:          offer.ID,
		HubURL:           in.HubURL,
		ProviderPubHex:   offer.ProviderPubHex,
		Shard:            offer.Shard,
		Count:            len(verifiedItems),
		TotalPaidSats:    paidSats,
		PaidTxID:         paidTxID,
		IdempotentReplay: idempReplay,
		ABoxMode:         offer.ABoxMode,
		Results:          verifiedItems,
	}, nil
}

// extractSecretPredicatesAboveTier collects every fact predicate and rule head committed strictly
// above maxPublicTier so Track 4 AST requiredInputs[] NEVER leaks a secret Tier-80 predicate name
// (while still allowing Tier-80 rules to join against public Tier<=maxPublicTier caller inputs).
func extractSecretPredicatesAboveTier(facts []LawBookFactItem, rules []LawBookRuleItem, maxPublicTier int) map[string]bool {
	secret := make(map[string]bool)
	for _, f := range facts {
		if f.Tier <= maxPublicTier {
			continue
		}
		for _, raw := range f.Atoms {
			if a, ok := reasoning.ParseGroundFact(raw); ok {
				secret[a.Predicate.Symbol] = true
			}
		}
	}
	for _, r := range rules {
		if r.Tier <= maxPublicTier {
			continue
		}
		for _, rawClause := range r.Clauses {
			clean := strings.TrimSpace(rawClause)
			if clean == "" {
				continue
			}
			if !strings.HasSuffix(clean, ".") {
				clean += "."
			}
			u, err := parse.Unit(strings.NewReader(clean + "\n"))
			if err != nil {
				continue
			}
			for _, cl := range u.Clauses {
				secret[cl.Head.Predicate.Symbol] = true
			}
		}
	}
	return secret
}

// extractExplicitCallerInputPredsFromFacts parses committed public `caller_input_pred("<pred>", <arity>)` facts.
func extractExplicitCallerInputPredsFromFacts(facts []LawBookFactItem, maxPublicTier int, secretPreds map[string]bool) map[string]bool {
	declared := make(map[string]bool)
	for _, f := range facts {
		if f.Tier > maxPublicTier {
			continue
		}
		for _, raw := range f.Atoms {
			a, ok := reasoning.ParseGroundFact(raw)
			if !ok || a.Predicate.Symbol != "caller_input_pred" || len(a.Args) != 2 {
				continue
			}
			predName := unquoteMangleStr(a.Args[0].String())
			arityVal, err := strconv.Atoi(strings.TrimSpace(a.Args[1].String()))
			if err != nil || arityVal <= 0 || arityVal > 16 || predName == "" {
				continue
			}
			if isReservedOrProhibitionPred(predName) || secretPreds[predName] {
				continue
			}
			declared[fmt.Sprintf("%s/%d", predName, arityVal)] = true
		}
	}
	return declared
}

// extractPublicRequiredInputs deterministically extracts buyer-injectable queryFact schemas from
// public Rulebook AST clauses (Tier <= maxPublicTier).
// Security invariant: ONLY positive premises (never negated `!p`) matching explicit caller-input
// prefixes (`input_`, `req_`, `case_`) OR explicitly shard-declared `caller_input_pred("<pred>", <arity>)`
// facts are admitted — preventing "empty ABox" privilege escalation on internal predicates like
// `approved_by_cfo/1` or `!sanctioned/1`, and strictly excluding all Tier > maxPublicTier predicates.
func extractPublicRequiredInputs(facts []LawBookFactItem, rules []LawBookRuleItem, maxPublicTier int) ([]hub.InputFactSpec, []string) {
	secretPreds := extractSecretPredicatesAboveTier(facts, rules, maxPublicTier)
	explicitDeclared := extractExplicitCallerInputPredsFromFacts(facts, maxPublicTier, secretPreds)

	publicHeads := make(map[string]bool)
	var publicClauses []ast.Clause
	for _, item := range rules {
		if item.Tier > maxPublicTier {
			continue
		}
		for _, rawClause := range item.Clauses {
			clean := strings.TrimSpace(rawClause)
			if clean == "" {
				continue
			}
			if !strings.HasSuffix(clean, ".") {
				clean += "."
			}
			u, err := parse.Unit(strings.NewReader(clean + "\n"))
			if err != nil {
				continue
			}
			for _, cl := range u.Clauses {
				publicHeads[fmt.Sprintf("%s/%d", cl.Head.Predicate.Symbol, cl.Head.Predicate.Arity)] = true
				publicClauses = append(publicClauses, cl)
			}
		}
	}

	specsByKey := make(map[string]hub.InputFactSpec)
	for _, cl := range publicClauses {
		numericVars := make(map[string]bool)
		for _, prem := range cl.Premises {
			if a, ok := prem.(ast.Atom); ok {
				switch a.Predicate.Symbol {
				case ":lt", ":le", ":gt", ":ge":
					for _, arg := range a.Args {
						if v, okV := arg.(ast.Variable); okV {
							numericVars[v.Symbol] = true
						}
					}
				}
			}
		}
		// Walk ONLY positive ast.Atom premises (NEVER ast.NegAtom!).
		for _, prem := range cl.Premises {
			a, ok := prem.(ast.Atom)
			if !ok {
				continue
			}
			pred := a.Predicate.Symbol
			arity := len(a.Args)
			if arity == 0 || isReservedOrProhibitionPred(pred) || secretPreds[pred] {
				continue
			}
			key := fmt.Sprintf("%s/%d", pred, arity)
			if publicHeads[key] {
				continue
			}
			if !isCallerInputPrefixPred(pred) && !explicitDeclared[key] {
				continue
			}
			spec, exists := specsByKey[key]
			if !exists {
				spec = hub.InputFactSpec{
					Predicate: pred,
					Arity:     arity,
					ArgNames:  make([]string, arity),
					ArgTypes:  make([]string, arity),
				}
				for i := range arity {
					spec.ArgNames[i] = fmt.Sprintf("Arg%d", i+1)
					spec.ArgTypes[i] = "string"
				}
			}
			for i, arg := range a.Args {
				switch v := arg.(type) {
				case ast.Variable:
					if v.Symbol != "_" && (spec.ArgNames[i] == "" || strings.HasPrefix(spec.ArgNames[i], "Arg")) {
						spec.ArgNames[i] = v.Symbol
					}
					if numericVars[v.Symbol] {
						spec.ArgTypes[i] = "int64"
					}
				case ast.Constant:
					if v.Type == ast.NumberType {
						spec.ArgTypes[i] = "int64"
					}
				}
			}
			specsByKey[key] = spec
		}
	}

	// Ensure explicitly declared caller_input_pred facts also appear even if a rule matched constants only.
	for key := range explicitDeclared {
		if _, exists := specsByKey[key]; exists || publicHeads[key] {
			continue
		}
		parts := strings.Split(key, "/")
		if len(parts) != 2 {
			continue
		}
		arity, _ := strconv.Atoi(parts[1])
		if arity <= 0 {
			continue
		}
		argNames := make([]string, arity)
		argTypes := make([]string, arity)
		for i := range arity {
			argNames[i] = fmt.Sprintf("Arg%d", i+1)
			argTypes[i] = "string"
		}
		specsByKey[key] = hub.InputFactSpec{
			Predicate: parts[0],
			Arity:     arity,
			ArgNames:  argNames,
			ArgTypes:  argTypes,
		}
	}

	keys := make([]string, 0, len(specsByKey))
	for k := range specsByKey {
		keys = append(keys, k)
	}
	sort.Strings(keys)

	specs := make([]hub.InputFactSpec, 0, len(keys))
	allowedList := make([]string, 0, len(keys))
	for _, k := range keys {
		sp := specsByKey[k]
		exampleArgs := make([]string, sp.Arity)
		for i := range sp.Arity {
			if sp.ArgTypes[i] == "int64" {
				exampleArgs[i] = "100"
			} else {
				lbl := strings.ToLower(sp.ArgNames[i])
				if lbl == "" {
					lbl = fmt.Sprintf("val_%d", i+1)
				}
				exampleArgs[i] = strconv.Quote(lbl + "_1")
			}
		}
		sp.ExampleAtom = fmt.Sprintf("%s(%s)", sp.Predicate, strings.Join(exampleArgs, ", "))
		specs = append(specs, sp)
		allowedList = append(allowedList, k)
	}
	return specs, allowedList
}

func extractPublicQueryCapabilities(rules []LawBookRuleItem, maxPublicTier int, lang string) ([]hub.QueryCapability, []string) {
	seenCap := make(map[string]bool)
	seenProhib := make(map[string]bool)
	var caps []hub.QueryCapability
	var prohibs []string

	for _, item := range rules {
		if item.Tier > maxPublicTier {
			continue // Never expose higher-tier (e.g. Tier 80) secret predicates in public Capability Manifest!
		}
		for _, rawClause := range item.Clauses {
			clean := strings.TrimSpace(rawClause)
			if clean == "" {
				continue
			}
			if !strings.HasSuffix(clean, ".") {
				clean += "."
			}
			u, err := parse.Unit(strings.NewReader(clean + "\n"))
			if err != nil || len(u.Clauses) == 0 {
				continue
			}
			head := u.Clauses[0].Head
			pred := head.Predicate.Symbol
			arity := head.Predicate.Arity
			key := fmt.Sprintf("%s/%d", pred, arity)
			exp, _ := render.ExplainMangleClause(clean, lang)
			kind := "helper"
			summary := clean
			if exp != nil {
				kind = exp.Kind
				summary = exp.PlainSentence
			}
			if kind == "prohibition" && !seenProhib[key] {
				seenProhib[key] = true
				prohibs = append(prohibs, key)
			}
			if seenCap[key] {
				continue
			}
			seenCap[key] = true
			argNames := make([]string, len(head.Args))
			for i, a := range head.Args {
				if v, ok := a.(ast.Variable); ok {
					argNames[i] = v.Symbol
				} else {
					argNames[i] = a.String()
				}
			}
			caps = append(caps, hub.QueryCapability{
				Predicate:    pred,
				Arity:        arity,
				ArgNames:     argNames,
				Kind:         kind,
				Tier:         item.Tier,
				PlainSummary: summary,
			})
		}
	}
	sort.Slice(caps, func(i, j int) bool {
		if caps[i].Tier != caps[j].Tier {
			return caps[i].Tier < caps[j].Tier
		}
		return caps[i].Predicate < caps[j].Predicate
	})
	sort.Strings(prohibs)
	return caps, prohibs
}
