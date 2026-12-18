package memory

import (
	"context"
	"errors"
	"fmt"
	"github.com/kryptokrates/nektar-core/core"
	"github.com/kryptokrates/nektar-core/hub"
	"github.com/kryptokrates/nektar/internal/reasoning"
	"github.com/kryptokrates/nektar/internal/verifycore"
	"net/url"
	"sort"
	"strings"
)

const (
	kvPublishedOffers        = "lawbook:published_offers:v1"
	kvPublishedOffersByOffer = "lawbook:published_offers_by_offer:v1"
	kvTrippedOfferProviders  = "lawbook:tripped_offer_providers:v1"
)

var (
	// ErrOfferPriceExceedsCap is returned fail-closed when a Hub offer or HTTP 402 challenge exceeds buyer's MaxPriceSats.
	ErrOfferPriceExceedsCap = errors.New("ERR_OFFER_PRICE_EXCEEDS_CAP: requested satoshis exceed buyer maxPriceSats")
	// ErrOfferRulesRootMismatch is returned fail-closed when a provider's paid AuditBundle diverges from the Hub manifest roots.
	ErrOfferRulesRootMismatch = errors.New("ERR_OFFER_RULES_ROOT_MISMATCH: provider verdict roots do not match signed Hub capability manifest")
	// ErrOfferProviderTripped is returned when the buyer's local circuit breaker has blocked a dishonest/misbehaving provider.
	ErrOfferProviderTripped = errors.New("ERR_OFFER_PROVIDER_TRIPPED: provider locally circuit-broken after prior verification mismatch")
	// ErrOfferPayeeMismatch is returned fail-closed when an HTTP 402 payee diverges from the signed Hub offer's payeePubHex.
	ErrOfferPayeeMismatch = errors.New("ERR_OFFER_PAYEE_MISMATCH: HTTP 402 payee pubkey does not match signed Hub offer")
	// ErrInvalidQueryFact is returned fail-closed when a caller passes malformed or non-input queryFacts.
	ErrInvalidQueryFact = errors.New("ERR_INVALID_QUERY_FACT: caller queryFacts must be strict ground Mangle atoms prefixed with input_, req_, case_ or explicitly declared via caller_input_pred/2")
)

const maxCallerQueryFacts = 32

func isCallerInputPrefixPred(pred string) bool {
	return strings.HasPrefix(pred, "input_") || strings.HasPrefix(pred, "req_") || strings.HasPrefix(pred, "case_")
}

func isReservedOrProhibitionPred(pred string) bool {
	p := strings.ToLower(strings.TrimSpace(pred))
	if p == "" || strings.HasPrefix(p, ":") || strings.HasPrefix(p, "forbid") {
		return true
	}
	switch p {
	case "revoked", "retracted_key", "deontic_violation", "caller_input_pred",
		"active_fact", "asserted_fact", "has_newer_revision", "predicate_schema",
		"consensus_clock_ms", "consensus_tip_height", "consensus_time", "consensus_height",
		"allow", "permit":
		return true
	}
	return false
}

// validateCallerQueryFactsWithAllowlist permits input_*/req_*/case_* atoms plus explicitly
// shard-declared `pred/arity` predicates (never allowing reserved/prohibition predicates).
func validateCallerQueryFactsWithAllowlist(facts []string, allowedPredArity map[string]bool) ([]string, error) {
	if len(facts) == 0 {
		return nil, nil
	}
	if len(facts) > maxCallerQueryFacts {
		return nil, fmt.Errorf("%w (max %d atoms, got %d)", ErrInvalidQueryFact, maxCallerQueryFacts, len(facts))
	}
	out := make([]string, 0, len(facts))
	for i, raw := range facts {
		clean := strings.TrimSpace(raw)
		if clean == "" {
			continue
		}
		atom, ok := reasoning.ParseGroundFact(clean)
		if !ok {
			return nil, fmt.Errorf("%w: queryFacts[%d] is not a strict ground atom (%q)", ErrInvalidQueryFact, i, clean)
		}
		pred := atom.Predicate.Symbol
		if isReservedOrProhibitionPred(pred) {
			return nil, fmt.Errorf("%w: predicate %q is reserved and cannot be supplied by caller", ErrInvalidQueryFact, pred)
		}
		key := fmt.Sprintf("%s/%d", pred, len(atom.Args))
		if !isCallerInputPrefixPred(pred) && !allowedPredArity[key] {
			return nil, fmt.Errorf("%w: predicate %q must start with input_, req_, or case_ or be declared via caller_input_pred(%q, %d)", ErrInvalidQueryFact, pred, pred, len(atom.Args))
		}
		out = append(out, atom.String())
	}
	return out, nil
}

// ValidateCallerQueryFactsForShard validates caller-supplied queryFacts against both built-in
// caller-input prefixes and any explicitly declared `caller_input_pred("<pred>", <arity>)` facts
// in shard's published offer policy (or live public shard facts).
func (s *Service) ValidateCallerQueryFactsForShard(shard string, facts []string) ([]string, error) {
	if len(facts) == 0 {
		return nil, nil
	}
	allowed := make(map[string]bool)
	if pol, ok := s.GetPublishedOfferPolicy(shard); ok && pol != nil {
		for _, k := range pol.AllowedInputPredicates {
			allowed[k] = true
		}
	}
	// Fast path: if all facts are already satisfied by prefix or PublishedOfferPolicy, avoid scanning shard contents.
	if out, err := validateCallerQueryFactsWithAllowlist(facts, allowed); err == nil {
		return out, nil
	}
	// Check live committed public `caller_input_pred/2` facts in shard (supports local/pre-publish calls).
	if s != nil && s.db != nil {
		if contents, cErr := s.GetLawBookContents(context.Background(), shard); cErr == nil && contents != nil {
			maxT := 100
			if pol, ok := s.GetPublishedOfferPolicy(shard); ok && pol != nil {
				maxT = pol.MaxPublicTier
			}
			secrets := extractSecretPredicatesAboveTier(contents.Facts, contents.Rules, maxT)
			for k := range extractExplicitCallerInputPredsFromFacts(contents.Facts, maxT, secrets) {
				allowed[k] = true
			}
		}
	}
	return validateCallerQueryFactsWithAllowlist(facts, allowed)
}

// PublishedOfferPolicy is the provider's local fail-closed allowlist entry controlling which shards
// external BRC-105 paid callers may adjudicate and at what maximum clearance tier.
type PublishedOfferPolicy struct {
	OfferID                string   `json:"offerId"`
	Shard                  string   `json:"shard"`
	MaxPublicTier          int      `json:"maxPublicTier"`
	VerdictPriceSats       uint64   `json:"verdictPriceSats"`
	RulesRoot              string   `json:"rulesRoot"`
	PolicyRoot             string   `json:"policyRoot,omitempty"`
	ABoxMode               string   `json:"aboxMode"`
	HubURL                 string   `json:"hubUrl,omitempty"`
	TunnelMode             bool     `json:"tunnelMode,omitempty"`
	AllowedInputPredicates []string `json:"allowedInputPredicates,omitempty"`
	Version                uint64   `json:"version"`
	PublishedAt            int64    `json:"publishedAt"`
}

// PublishServiceOfferInput configures publishing a pay-per-use Rulebook Service Offer + Capability Manifest on a Hub.
// Zero .zip bytes are exported or uploaded; the proprietary Rulebook stays on the provider's node.
type PublishServiceOfferInput struct {
	HubURL           string                    `json:"hubUrl"`
	OfferID          string                    `json:"offerId"`
	Shard            string                    `json:"shard"`
	Title            string                    `json:"title"`
	Summary          string                    `json:"summary"`
	Category         string                    `json:"category,omitempty"`
	AdjudicateURL    string                    `json:"adjudicateUrl,omitempty"`
	Tunnel           bool                      `json:"tunnel,omitempty"`        // outbound SSE reverse-tunnel via Hub (no public HTTPS server required)
	MaxPublicTier    int                       `json:"maxPublicTier,omitempty"` // default 25; tiers above remain mathematically unreachable
	VerdictPriceSats uint64                    `json:"verdictPriceSats"`
	ABoxMode         string                    `json:"aboxMode,omitempty"` // "pinned" | "anchored_tip" (default "anchored_tip")
	TTLSeconds       int64                     `json:"ttlSeconds,omitempty"`
	ExpectedOutcomes []hub.ExpectedVerdictSpec `json:"expectedOutcomes,omitempty"`
	Lang             string                    `json:"lang,omitempty"`
}

// HubDiscoveredOffer pairs a signature-verified RulebookServiceOffer with the Hub that served it.
type HubDiscoveredOffer struct {
	HubURL string                   `json:"hubUrl"`
	Offer  hub.RulebookServiceOffer `json:"offer"`
}

// BRC105PayHeaderFunc builds a funded, SpendGuard-checked BRC-105 x-bsv-payment header.
type BRC105PayHeaderFunc func(ctx context.Context, payeePubHex string, sats uint64, memo string) (string, error)

// QueryPaidOfferInput executes one pay-per-use adjudication against an external provider discovered via a Hub.
type QueryPaidOfferInput struct {
	HubURL               string              `json:"hubUrl"`
	OfferID              string              `json:"offerId"`
	QueryAtom            string              `json:"queryAtom"`
	ProhibitionQueryAtom string              `json:"prohibitionQueryAtom,omitempty"`
	QueryFacts           []string            `json:"queryFacts,omitempty"` // Ephemeral caller input facts (strictly input_*/req_*/case_*)
	MaxPriceSats         uint64              `json:"maxPriceSats"`
	PayBRC105            BRC105PayHeaderFunc `json:"-"`
}

// QueryPaidOfferResult returns the offline-verified verdict, receipt, and paid satoshis from an external provider.
type QueryPaidOfferResult struct {
	OfferID            string                              `json:"offerId"`
	HubURL             string                              `json:"hubUrl"`
	ProviderPubHex     string                              `json:"providerPubHex"`
	Shard              string                              `json:"shard"`
	QueryAtom          string                              `json:"queryAtom"`
	Verdict            core.AdjudicationVerdict            `json:"verdict"`
	ReceiptToken       string                              `json:"receiptToken,omitempty"`
	VerifyURL          string                              `json:"verifyUrl,omitempty"`
	PaidSats           uint64                              `json:"paidSats"`
	PaidTxID           string                              `json:"paidTxid,omitempty"`
	IdempotentReplay   bool                                `json:"idempotentReplay,omitempty"`
	VerifiedOffline    bool                                `json:"verifiedOffline"`
	RulesRootMatched   bool                                `json:"rulesRootMatched"`
	ABoxMode           string                              `json:"aboxMode"`
	BundleVerification *verifycore.AuditBundleVerification `json:"bundleVerification,omitempty"`
	AdjudicationResult *AdjudicateResult                   `json:"adjudicationResult,omitempty"`
}

func publishedOfferHubHost(rawHub string) string {
	s := strings.TrimSpace(rawHub)
	if s == "" {
		return ""
	}
	if u, err := url.Parse(s); err == nil && u.Host != "" {
		return strings.ToLower(strings.TrimSpace(u.Host))
	}
	return strings.ToLower(strings.TrimRight(s, "/"))
}

func publishedOfferCompositeKey(hubURLOrHost, offerID string) string {
	h := publishedOfferHubHost(hubURLOrHost)
	id := strings.ToLower(strings.TrimSpace(offerID))
	if h == "" || id == "" {
		return ""
	}
	return h + "|" + id
}

// GetPublishedOfferPolicy returns the local provider's allowlist policy for shard if it is published for external paid queries.
func (s *Service) GetPublishedOfferPolicy(shard string) (*PublishedOfferPolicy, bool) {
	return s.GetPublishedOfferPolicyForTunnel("", "", shard)
}

// GetPublishedOfferPolicyForTunnel resolves the exact per-(hubHost, offerID) published offer policy
// when serving a reverse-tunneled request so the same shard can carry distinct prices or tiers across
// multiple Hubs without overwriting each other, falling back to shard lookup for direct HTTP calls.
func (s *Service) GetPublishedOfferPolicyForTunnel(hubHost, offerID, shard string) (*PublishedOfferPolicy, bool) {
	if s == nil || s.db == nil {
		return nil, false
	}
	sh := strings.TrimSpace(shard)
	if byOfferKey := publishedOfferCompositeKey(hubHost, offerID); byOfferKey != "" {
		var byOffer map[string]PublishedOfferPolicy
		_, _ = s.db.GetJSON(kvPublishedOffersByOffer, &byOffer)
		if pol, ok := byOffer[byOfferKey]; ok && (sh == "" || pol.Shard == sh) {
			return &pol, true
		}
	}
	if h := publishedOfferHubHost(hubHost); h != "" && sh != "" {
		var byOffer map[string]PublishedOfferPolicy
		_, _ = s.db.GetJSON(kvPublishedOffersByOffer, &byOffer)
		for _, pol := range byOffer {
			if pol.Shard == sh && publishedOfferHubHost(pol.HubURL) == h {
				p := pol
				return &p, true
			}
		}
	}
	if sh == "" {
		return nil, false
	}
	var m map[string]PublishedOfferPolicy
	_, _ = s.db.GetJSON(kvPublishedOffers, &m)
	if m == nil {
		return nil, false
	}
	pol, ok := m[sh]
	if !ok {
		return nil, false
	}
	return &pol, true
}

// ListPublishedOfferPolicies returns all locally persisted published offer allowlist policies.
func (s *Service) ListPublishedOfferPolicies() []PublishedOfferPolicy {
	if s == nil || s.db == nil {
		return nil
	}
	var m map[string]PublishedOfferPolicy
	_, _ = s.db.GetJSON(kvPublishedOffers, &m)
	if len(m) == 0 {
		return nil
	}
	out := make([]PublishedOfferPolicy, 0, len(m))
	for _, pol := range m {
		out = append(out, pol)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Shard < out[j].Shard })
	return out
}

func (s *Service) savePublishedOfferPolicy(pol PublishedOfferPolicy) error {
	if key := publishedOfferCompositeKey(pol.HubURL, pol.OfferID); key != "" {
		var byOffer map[string]PublishedOfferPolicy
		_, _ = s.db.GetJSON(kvPublishedOffersByOffer, &byOffer)
		if byOffer == nil {
			byOffer = make(map[string]PublishedOfferPolicy)
		}
		byOffer[key] = pol
		if err := s.db.SetJSON(kvPublishedOffersByOffer, byOffer); err != nil {
			return err
		}
	}
	var m map[string]PublishedOfferPolicy
	_, _ = s.db.GetJSON(kvPublishedOffers, &m)
	if m == nil {
		m = make(map[string]PublishedOfferPolicy)
	}
	m[pol.Shard] = pol
	return s.db.SetJSON(kvPublishedOffers, m)
}

func (s *Service) deletePublishedOfferPolicyForOffer(hubURL, offerID, shard string) error {
	sh := strings.TrimSpace(shard)
	var remaining *PublishedOfferPolicy
	if key := publishedOfferCompositeKey(hubURL, offerID); key != "" {
		var byOffer map[string]PublishedOfferPolicy
		_, _ = s.db.GetJSON(kvPublishedOffersByOffer, &byOffer)
		if byOffer != nil {
			delete(byOffer, key)
			_ = s.db.SetJSON(kvPublishedOffersByOffer, byOffer)
			for _, pol := range byOffer {
				if sh != "" && pol.Shard == sh {
					p := pol
					remaining = &p
					break
				}
			}
		}
	}
	if sh == "" {
		return nil
	}
	var m map[string]PublishedOfferPolicy
	_, _ = s.db.GetJSON(kvPublishedOffers, &m)
	if m == nil {
		return nil
	}
	if remaining != nil {
		m[sh] = *remaining
	} else {
		delete(m, sh)
	}
	return s.db.SetJSON(kvPublishedOffers, m)
}

func auditVerifyFailureDetail(vRes *verifycore.AuditBundleVerification, vErr error) string {
	if vErr != nil {
		return vErr.Error()
	}
	if vRes == nil {
		return "nil verification result"
	}
	if r := strings.TrimSpace(vRes.Reason); r != "" {
		return r
	}
	return fmt.Sprintf("verdict=%s ok=false", vRes.Verdict)
}

// TripOfferProvider locally circuit-breaks a provider pubkey after a rulesRoot mismatch or tampered proof.
func (s *Service) TripOfferProvider(providerPubHex, reason string) {
	if s == nil || s.db == nil {
		return
	}
	k := strings.ToLower(strings.TrimSpace(providerPubHex))
	if k == "" {
		return
	}
	var m map[string]string
	_, _ = s.db.GetJSON(kvTrippedOfferProviders, &m)
	if m == nil {
		m = make(map[string]string)
	}
	m[k] = strings.TrimSpace(reason)
	_ = s.db.SetJSON(kvTrippedOfferProviders, m)
}

// IsOfferProviderTripped reports whether providerPubHex has been circuit-broken locally.
func (s *Service) IsOfferProviderTripped(providerPubHex string) (string, bool) {
	if s == nil || s.db == nil {
		return "", false
	}
	k := strings.ToLower(strings.TrimSpace(providerPubHex))
	if k == "" {
		return "", false
	}
	var m map[string]string
	_, _ = s.db.GetJSON(kvTrippedOfferProviders, &m)
	if m == nil {
		return "", false
	}
	reason, ok := m[k]
	return reason, ok
}

// ResetOfferProvider clears a previously tripped circuit breaker entry for providerPubHex.
func (s *Service) ResetOfferProvider(providerPubHex string) {
	if s == nil || s.db == nil {
		return
	}
	k := strings.ToLower(strings.TrimSpace(providerPubHex))
	if k == "" {
		return
	}
	var m map[string]string
	_, _ = s.db.GetJSON(kvTrippedOfferProviders, &m)
	if m == nil {
		return
	}
	delete(m, k)
	_ = s.db.SetJSON(kvTrippedOfferProviders, m)
}
