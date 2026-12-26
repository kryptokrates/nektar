package judge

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

type paidBRC105CallSpec struct {
	offer          *hub.RulebookServiceOffer
	endpointURL    string
	reqBytes       []byte
	maxReadBytes   int64
	expectedPrice  uint64
	maxPriceSats   uint64
	memoPrefix     string
	payBRC105      BRC105PayHeaderFunc
	payUnbroadcast BRC105UnbroadcastPayFunc
}

type paidBRC105CallOutcome struct {
	respBody         []byte
	paidSats         uint64
	paidTxID         string
	idempotentReplay bool
}

func (s *Service) executePaidBRC105OfferCall(ctx context.Context, spec paidBRC105CallSpec) (*paidBRC105CallOutcome, error) {
	qSum := sha256.Sum256(spec.reqBytes)
	qHash := hex.EncodeToString(qSum[:])
	client := s.hubPackHTTPClient(30 * time.Second)
	doCall := func(brc105Header string) (*http.Response, []byte, error) {
		req, rErr := http.NewRequestWithContext(ctx, http.MethodPost, spec.endpointURL, bytes.NewReader(spec.reqBytes))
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
		b, _ := io.ReadAll(io.LimitReader(resp.Body, spec.maxReadBytes))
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
			reqSats = spec.expectedPrice
		}
		if reqSats > spec.maxPriceSats {
			return nil, fmt.Errorf("%w (provider 402 requested %d sats > buyer cap %d sats)", ErrOfferPriceExceedsCap, reqSats, spec.maxPriceSats)
		}
		payee := strings.ToLower(strings.TrimSpace(resp.Header.Get("x-bsv-payment-payee")))
		if payee == "" {
			payee = strings.ToLower(strings.TrimSpace(resp.Header.Get("x-nektar-payee-pubkey")))
		}
		if payee != "" && !strings.EqualFold(payee, spec.offer.PayeePubHex) {
			return nil, fmt.Errorf("%w (402 payee=%s, manifest payee=%s)", ErrOfferPayeeMismatch, payee, spec.offer.PayeePubHex)
		}
		if spec.payUnbroadcast == nil && spec.payBRC105 == nil {
			return nil, errors.New("memory: BRC-105 payment builder callback required for paid offer")
		}
		memo := fmt.Sprintf("%s%s|%s|%s", spec.memoPrefix, spec.offer.ID, spec.offer.RulesRoot[:16], qHash[:16])
		var payHdr string
		var settleFn, abortFn func(context.Context) error
		var pErr error
		if spec.payUnbroadcast != nil {
			payHdr, settleFn, abortFn, pErr = spec.payUnbroadcast(ctx, spec.offer.PayeePubHex, reqSats, memo)
		} else {
			payHdr, pErr = spec.payBRC105(ctx, spec.offer.PayeePubHex, reqSats, memo)
		}
		if pErr != nil {
			return nil, fmt.Errorf("memory: build BRC-105 payment: %w", pErr)
		}
		abortOnFail := func() {
			if abortFn != nil {
				_ = abortFn(context.WithoutCancel(ctx))
			}
		}
		resp, respBody, err = doCall(payHdr) //nolint:bodyclose // response body is read and closed inside doCall
		// Retry with the exact same payHdr (zero extra sats) on transient 502/503/504 tunnel timeouts.
		for attempt := 1; attempt <= 2 && (err != nil || (resp != nil && (resp.StatusCode == http.StatusBadGateway || resp.StatusCode == http.StatusServiceUnavailable || resp.StatusCode == http.StatusGatewayTimeout))); attempt++ {
			select {
			case <-ctx.Done():
				abortOnFail()
				return nil, fmt.Errorf("memory: paid provider adjudicate call: %w", ctx.Err())
			case <-time.After(time.Duration(attempt) * time.Second):
			}
			resp, respBody, err = doCall(payHdr) //nolint:bodyclose // response body is read and closed inside doCall
		}
		if err != nil {
			abortOnFail()
			return nil, fmt.Errorf("memory: paid provider adjudicate call: %w", err)
		}
		if resp.StatusCode == http.StatusAccepted {
			if settleFn != nil {
				_ = settleFn(ctx)
			}
			return nil, fmt.Errorf("%w: txid=%s %s", ErrOfferPaymentHeld, strings.TrimSpace(resp.Header.Get("x-bsv-payment-txid")), strings.TrimSpace(string(respBody)))
		}
		if resp.StatusCode != http.StatusOK {
			abortOnFail()
			return nil, fmt.Errorf("memory: provider returned HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(respBody)))
		}
		if settleFn != nil {
			_ = settleFn(ctx)
		}
		paidSats = reqSats
		if ps, psErr := strconv.ParseUint(strings.TrimSpace(resp.Header.Get("x-bsv-payment-satoshis-paid")), 10, 64); psErr == nil && ps > 0 {
			paidSats = ps
		}
	}
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("memory: provider returned HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(respBody)))
	}
	return &paidBRC105CallOutcome{
		respBody:         respBody,
		paidSats:         paidSats,
		paidTxID:         strings.TrimSpace(resp.Header.Get("x-bsv-payment-txid")),
		idempotentReplay: strings.EqualFold(resp.Header.Get("x-bsv-payment-idempotent-replay"), "true"),
	}, nil
}

func (s *Service) verifyAndCachePaidOfferVerdict(
	ctx context.Context,
	offer *hub.RulebookServiceOffer,
	hubURL, queryAtom, itemLabel string,
	adjRes *AdjudicateResult,
	paidSats uint64,
	paidTxID string,
	idempotentReplay bool,
) (*QueryPaidOfferResult, error) {
	prefix := ""
	if itemLabel != "" {
		prefix = itemLabel + " "
	}
	if adjRes == nil || adjRes.Bundle == nil {
		s.TripOfferProvider(offer.ProviderPubHex, prefix+"missing AuditBundle in paid adjudicate response")
		return nil, fmt.Errorf("memory: provider omitted required AuditBundle for %soffline verification", prefix)
	}
	knownHeadSeq, knownLogRoots := s.GetIssuerCheckpoint(offer.ProviderPubHex)
	vRes, vErr := verifycore.VerifyAuditBundle(ctx, adjRes.Bundle, verifycore.AuditVerifyOptions{
		OfflineStructural:    true,
		AllowUnanchored:      true,
		TrustedPolicyDAGRoot: offer.PolicyRoot,
		ExpectedGenesisPub:   offer.ProviderPubHex,
		KnownIssuerHeadSeq:   knownHeadSeq,
		KnownIssuerLogRoots:  knownLogRoots,
	})
	if vErr != nil || vRes == nil || !vRes.OK {
		detail := auditVerifyFailureDetail(vRes, vErr)
		s.TripOfferProvider(offer.ProviderPubHex, fmt.Sprintf("%sAuditBundle verification failed: %s", prefix, detail))
		return nil, fmt.Errorf("memory: paid %sAuditBundle failed offline verification: %s", prefix, detail)
	}
	tr := adjRes.Bundle.Adjudication
	if tr == nil || !strings.EqualFold(tr.RulesRoot, offer.RulesRoot) {
		gotRoot := ""
		if tr != nil {
			gotRoot = tr.RulesRoot
		}
		s.TripOfferProvider(offer.ProviderPubHex, fmt.Sprintf("%srulesRoot mismatch: got %s want %s", prefix, gotRoot, offer.RulesRoot))
		s.maybeReportOfferRootViolation(ctx, offer, hubURL, tr)
		return nil, fmt.Errorf("%w (%sgot rulesRoot=%s, hub manifest pinned=%s)", ErrOfferRulesRootMismatch, prefix, gotRoot, offer.RulesRoot)
	}
	if offer.ABoxMode == "pinned" && !strings.EqualFold(tr.ABoxRoot, offer.ABoxRoot) {
		s.TripOfferProvider(offer.ProviderPubHex, fmt.Sprintf("%spinned aboxRoot mismatch: got %s want %s", prefix, tr.ABoxRoot, offer.ABoxRoot))
		return nil, fmt.Errorf("%w (%spinned aboxRoot mismatch: got %s, want %s)", ErrOfferRulesRootMismatch, prefix, tr.ABoxRoot, offer.ABoxRoot)
	}
	if offer.ABoxMode == "anchored_tip" && tr.SignerPub != "" && !strings.EqualFold(tr.SignerPub, offer.ProviderPubHex) {
		s.TripOfferProvider(offer.ProviderPubHex, prefix+"transition signerPub mismatch")
		return nil, fmt.Errorf("%w (%stransition signerPub mismatch)", ErrOfferRulesRootMismatch, prefix)
	}
	if cErr := s.RecordObservedIssuerTransition(adjRes.Bundle.Adjudication); cErr != nil {
		s.TripOfferProvider(offer.ProviderPubHex, fmt.Sprintf("%sissuer equivocation detected: %v", prefix, cErr))
		return nil, cErr
	}
	s.cacheVerifiedPaidReceipt(CachedPaidReceipt{
		ReceiptToken:       adjRes.ReceiptToken,
		OfferID:            offer.ID,
		HubURL:             hubURL,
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
		HubURL:             hubURL,
		ProviderPubHex:     offer.ProviderPubHex,
		Shard:              offer.Shard,
		QueryAtom:          queryAtom,
		Verdict:            adjRes.Verdict,
		ReceiptToken:       adjRes.ReceiptToken,
		VerifyURL:          adjRes.VerifyURL,
		PaidSats:           paidSats,
		PaidTxID:           paidTxID,
		IdempotentReplay:   idempotentReplay,
		VerifiedOffline:    true,
		RulesRootMatched:   true,
		ABoxMode:           offer.ABoxMode,
		BundleVerification: vRes,
		PublicSnippets:     adjRes.PublicSnippets,
		AdjudicationResult: adjRes,
	}, nil
}

func buildAllowedBuyerInputSet(offer *hub.RulebookServiceOffer) map[string]bool {
	out := make(map[string]bool, len(offer.RequiredInputs))
	for _, ri := range offer.RequiredInputs {
		out[fmt.Sprintf("%s/%d", ri.Predicate, ri.Arity)] = true
	}
	return out
}

// QueryPaidHubOffer discovers and verifies an external provider's Capability Manifest on hubURL,
// enforces buyer price cap + SSRF + circuit breaker, executes BRC-105 HTTP 402 pay-per-use adjudication
// directly against the provider, and verifies the returned AuditBundle & RulesRoot offline!
func (s *Service) QueryPaidHubOffer(ctx context.Context, in QueryPaidOfferInput) (*QueryPaidOfferResult, error) {
	if s == nil || s.port == nil {
		return nil, errors.New("memory: chain port required")
	}
	if strings.TrimSpace(in.QueryAtom) == "" && strings.TrimSpace(in.PublicQuery) != "" {
		in.QueryAtom = fmt.Sprintf("public_oracle_space(%q)", strings.TrimSpace(in.OfferID))
	}
	if strings.TrimSpace(in.QueryAtom) == "" {
		return nil, errors.New("memory: queryAtom is required")
	}
	if reason, tripped := s.IsOfferTripped(in.HubURL, in.OfferID); tripped {
		return nil, fmt.Errorf("%w (%s)", ErrOfferProviderTripped, reason)
	}
	offer, err := s.FetchHubOfferManifest(ctx, in.HubURL, in.OfferID)
	if err != nil {
		return nil, err
	}
	s.syncHubFraudProofsForProvider(ctx, in.HubURL, offer.ProviderPubHex)
	if reason, tripped := s.IsOfferProviderTripped(offer.ProviderPubHex); tripped {
		return nil, fmt.Errorf("%w (%s)", ErrOfferProviderTripped, reason)
	}
	if offer.VerdictPriceSats > in.MaxPriceSats {
		return nil, fmt.Errorf("%w (offer requires %d sats > buyer cap %d sats)", ErrOfferPriceExceedsCap, offer.VerdictPriceSats, in.MaxPriceSats)
	}
	if err := hub.ValidateOfferEndpointURL(offer.AdjudicateURL, s.port.Network()); err != nil {
		return nil, err
	}

	qa := strings.TrimSpace(in.QueryAtom)
	if strings.HasPrefix(qa, "public_oracle_space(") && strings.TrimSpace(in.PublicQuery) != "" {
		qa = fmt.Sprintf("public_oracle_space(%q)", offer.Shard)
	}
	adjPayload := map[string]any{
		"shard":                offer.Shard,
		"queryAtom":            qa,
		"prohibitionQueryAtom": strings.TrimSpace(in.ProhibitionQueryAtom),
		"exportBundle":         true,
	}
	if pq := strings.TrimSpace(in.PublicQuery); pq != "" {
		adjPayload["publicQuery"] = pq
	}
	if len(in.QueryFacts) > 0 {
		validatedFacts, vfErr := validateCallerQueryFactsWithAllowlist(in.QueryFacts, buildAllowedBuyerInputSet(offer))
		if vfErr != nil {
			return nil, vfErr
		}
		adjPayload["queryFacts"] = validatedFacts
	}
	reqBytes, err := json.Marshal(adjPayload)
	if err != nil {
		return nil, err
	}
	callOut, err := s.executePaidBRC105OfferCall(ctx, paidBRC105CallSpec{
		offer:          offer,
		endpointURL:    offer.AdjudicateURL,
		reqBytes:       reqBytes,
		maxReadBytes:   4 << 20,
		expectedPrice:  offer.VerdictPriceSats,
		maxPriceSats:   in.MaxPriceSats,
		payBRC105:      in.PayBRC105,
		payUnbroadcast: in.PayUnbroadcast,
	})
	if err != nil {
		return nil, err
	}
	var adjRes AdjudicateResult
	if err := json.Unmarshal(callOut.respBody, &adjRes); err != nil {
		s.TripOfferProvider(offer.ProviderPubHex, "malformed adjudicate response JSON")
		return nil, fmt.Errorf("memory: decode provider adjudicate response: %w", err)
	}
	return s.verifyAndCachePaidOfferVerdict(ctx, offer, in.HubURL, in.QueryAtom, "", &adjRes, callOut.paidSats, callOut.paidTxID, callOut.idempotentReplay)
}

// QueryPaidOfferBatchItem is one query in a multi-query Atomic Batch-402 request.
type QueryPaidOfferBatchItem struct {
	QueryAtom            string   `json:"queryAtom"`
	ProhibitionQueryAtom string   `json:"prohibitionQueryAtom,omitempty"`
	QueryFacts           []string `json:"queryFacts,omitempty"`
}

// QueryPaidOfferBatchInput evaluates 1..32 queries against an external Hub offer in ONE HTTP call and ONE BRC-105 BSV TX.
type QueryPaidOfferBatchInput struct {
	HubURL         string                    `json:"hubUrl"`
	OfferID        string                    `json:"offerId"`
	Queries        []QueryPaidOfferBatchItem `json:"queries"`
	MaxPriceSats   uint64                    `json:"maxPriceSats"`
	PayBRC105      BRC105PayHeaderFunc       `json:"-"`
	PayUnbroadcast BRC105UnbroadcastPayFunc  `json:"-"`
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
	if reason, tripped := s.IsOfferTripped(in.HubURL, in.OfferID); tripped {
		return nil, fmt.Errorf("%w (%s)", ErrOfferProviderTripped, reason)
	}
	offer, err := s.FetchHubOfferManifest(ctx, in.HubURL, in.OfferID)
	if err != nil {
		return nil, err
	}
	s.syncHubFraudProofsForProvider(ctx, in.HubURL, offer.ProviderPubHex)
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

	allowedBuyerInputs := buildAllowedBuyerInputSet(offer)
	wireQueries := make([]map[string]any, 0, len(in.Queries))
	for i, q := range in.Queries {
		qa := strings.TrimSpace(q.QueryAtom)
		if qa == "" {
			return nil, fmt.Errorf("memory: batch queries[%d] missing queryAtom", i)
		}
		item := map[string]any{"queryAtom": qa}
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
	callOut, err := s.executePaidBRC105OfferCall(ctx, paidBRC105CallSpec{
		offer:          offer,
		endpointURL:    batchURL,
		reqBytes:       reqBytes,
		maxReadBytes:   8 << 20,
		expectedPrice:  expectedTotal,
		maxPriceSats:   in.MaxPriceSats,
		memoPrefix:     "batch:",
		payBRC105:      in.PayBRC105,
		payUnbroadcast: in.PayUnbroadcast,
	})
	if err != nil {
		return nil, err
	}

	var batchRes AdjudicateBatchResult
	if err := json.Unmarshal(callOut.respBody, &batchRes); err != nil {
		s.TripOfferProvider(offer.ProviderPubHex, "malformed batch adjudicate response JSON")
		return nil, fmt.Errorf("memory: decode provider batch adjudicate response: %w", err)
	}
	if len(batchRes.Results) != len(in.Queries) {
		s.TripOfferProvider(offer.ProviderPubHex, fmt.Sprintf("batch count mismatch: got %d want %d", len(batchRes.Results), len(in.Queries)))
		return nil, fmt.Errorf("memory: provider returned %d batch results (expected %d)", len(batchRes.Results), len(in.Queries))
	}

	perQueryPaid := callOut.paidSats / uint64(len(in.Queries))
	verifiedItems := make([]*QueryPaidOfferResult, 0, len(batchRes.Results))
	for i, adjRes := range batchRes.Results {
		vItem, vErr := s.verifyAndCachePaidOfferVerdict(ctx, offer, in.HubURL, in.Queries[i].QueryAtom, fmt.Sprintf("batch[%d]", i), adjRes, perQueryPaid, callOut.paidTxID, callOut.idempotentReplay)
		if vErr != nil {
			return nil, vErr
		}
		verifiedItems = append(verifiedItems, vItem)
	}
	return &QueryPaidOfferBatchResult{
		OfferID:          offer.ID,
		HubURL:           in.HubURL,
		ProviderPubHex:   offer.ProviderPubHex,
		Shard:            offer.Shard,
		Count:            len(verifiedItems),
		TotalPaidSats:    callOut.paidSats,
		PaidTxID:         callOut.paidTxID,
		IdempotentReplay: callOut.idempotentReplay,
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
// public Rules AST clauses (Tier <= maxPublicTier).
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
