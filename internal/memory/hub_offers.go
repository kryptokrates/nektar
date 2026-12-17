package memory

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"

	"codeberg.org/TauCeti/mangle-go/ast"
	"codeberg.org/TauCeti/mangle-go/parse"
	authhttp "github.com/bsv-blockchain/go-sdk/auth/clients/authhttp"

	"github.com/kryptokrates/nektar-core/core"
	"github.com/kryptokrates/nektar-core/hub"
	"github.com/kryptokrates/nektar-core/lattice"
	"github.com/kryptokrates/nektar/internal/capmanifest"
	"github.com/kryptokrates/nektar/internal/reasoning"
	"github.com/kryptokrates/nektar/internal/render"
	"github.com/kryptokrates/nektar/internal/verifycore"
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

// validateCallerQueryFacts enforces that ephemeral caller-supplied query facts are valid ground
// Mangle atoms restricted strictly to caller-input prefixes (`input_`, `req_`, `case_`).
func validateCallerQueryFacts(facts []string) ([]string, error) {
	return validateCallerQueryFactsWithAllowlist(facts, nil)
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
	Tunnel           bool                      `json:"tunnel,omitempty"` // outbound SSE reverse-tunnel via Hub (no public HTTPS server required)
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
	OfferID             string                              `json:"offerId"`
	HubURL              string                              `json:"hubUrl"`
	ProviderPubHex      string                              `json:"providerPubHex"`
	Shard               string                              `json:"shard"`
	QueryAtom           string                              `json:"queryAtom"`
	Verdict             core.AdjudicationVerdict            `json:"verdict"`
	ReceiptToken        string                              `json:"receiptToken,omitempty"`
	VerifyURL           string                              `json:"verifyUrl,omitempty"`
	PaidSats            uint64                              `json:"paidSats"`
	PaidTxID            string                              `json:"paidTxid,omitempty"`
	IdempotentReplay    bool                                `json:"idempotentReplay,omitempty"`
	VerifiedOffline     bool                                `json:"verifiedOffline"`
	RulesRootMatched    bool                                `json:"rulesRootMatched"`
	ABoxMode            string                              `json:"aboxMode"`
	BundleVerification  *verifycore.AuditBundleVerification `json:"bundleVerification,omitempty"`
	AdjudicationResult  *AdjudicateResult                   `json:"adjudicationResult,omitempty"`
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

// BuildAndPublishServiceOffer constructs a signed Pay-Per-Use Capability Manifest for a local shard
// (strictly excluding rules above maxPublicTier and never exporting .zip bytes), persists the local
// shard allowlist policy, and publishes the offer to hubURL (POST /v1/offers).
func (s *Service) BuildAndPublishServiceOffer(ctx context.Context, in PublishServiceOfferInput) (*hub.RulebookServiceOffer, error) {
	if s == nil || s.port == nil {
		return nil, errors.New("memory: chain port required")
	}
	hubURL := strings.TrimRight(strings.TrimSpace(in.HubURL), "/")
	if hubURL == "" {
		return nil, errors.New("memory: hubUrl is required")
	}
	sh := strings.TrimSpace(in.Shard)
	if sh == "" {
		return nil, errors.New("memory: shard is required")
	}
	if in.VerdictPriceSats == 0 {
		return nil, errors.New("memory: verdictPriceSats must be > 0")
	}
	offerID := strings.ToLower(strings.TrimSpace(in.OfferID))
	if offerID == "" {
		offerID = strings.ReplaceAll(strings.ToLower(sh), "/", "_")
	}
	tunnelMode := in.Tunnel || strings.TrimSpace(in.AdjudicateURL) == ""
	adjURL := strings.TrimSpace(in.AdjudicateURL)
	if tunnelMode {
		adjURL = hubURL + "/v1/offers/" + offerID + "/adjudicate"
	}
	if err := hub.ValidateOfferEndpointURL(adjURL, s.port.Network()); err != nil {
		return nil, err
	}
	maxTier := in.MaxPublicTier
	if maxTier <= 0 {
		maxTier = 25
	}
	if maxTier > 100 {
		maxTier = 100
	}
	aboxMode := strings.ToLower(strings.TrimSpace(in.ABoxMode))
	if aboxMode == "" {
		aboxMode = "anchored_tip"
	}
	if aboxMode != "pinned" && aboxMode != "anchored_tip" {
		return nil, fmt.Errorf("memory: invalid aboxMode %q (expected pinned or anchored_tip)", aboxMode)
	}

	contents, err := s.GetLawBookContents(ctx, sh)
	if err != nil {
		return nil, fmt.Errorf("memory: load shard %q for offer manifest: %w", sh, err)
	}
	// Compute the exact maxPublicTier-scoped RulesRoot & ABoxRoot via keyless GGM evaluation
	// so hidden higher-tier (e.g. Tier 80) secrets never leak even a single hash bit into the Hub manifest
	// and paid AuditBundles match offer.RulesRoot identically!
	scopedKR, _, err := s.getOrIssueOwnerKeyRing(ctx, sh, &maxTier)
	if err != nil {
		return nil, fmt.Errorf("memory: derive maxPublicTier KeyRing: %w", err)
	}
	factRecs, ruleRecs, manifests, err := s.LoadEncryptedLawBookRecords(ctx, sh, 0)
	if err != nil {
		return nil, fmt.Errorf("memory: load encrypted shard %q: %w", sh, err)
	}
	evalRuleRecs := append([]SealedLawBookRecord{{
		Shard:     sh,
		Seq:       0,
		Tier:      0,
		Domain:    lattice.DefaultDomain,
		IsRule:    true,
		Plaintext: []byte(strings.Join(reasoning.BuiltinLawBookRules(), "\n")),
	}}, ruleRecs...)
	evalRes, err := EvaluateLawBookWithKeyRing(KeylessEvalInput{
		Shard:         sh,
		FactRecords:   factRecs,
		RuleRecords:   evalRuleRecs,
		Manifests:     manifests,
		KeyRing:       scopedKR,
		QueryAtom:     `offer_root_probe("ok")`,
		ValidSignerAt: s.IsKeyValidAt,
	})
	if err != nil || evalRes == nil || evalRes.RulesDAG == nil {
		return nil, fmt.Errorf("memory: compute scoped RulesRoot for %q: %w", sh, err)
	}
	scopedRulesRoot := evalRes.RulesDAG.RootHex()
	scopedABoxRoot := contents.Summary.ABoxRoot
	if evalRes.ABoxIndex != nil && len(evalRes.ABoxIndex.TopRootHex()) == 64 {
		scopedABoxRoot = evalRes.ABoxIndex.TopRootHex()
	}
	if len(scopedRulesRoot) != 64 {
		return nil, fmt.Errorf("memory: shard %q missing committed scoped RulesRoot", sh)
	}

	caps, prohibs := extractPublicQueryCapabilities(contents.Rules, maxTier, in.Lang)
	reqInputs, allowedInputPreds := extractPublicRequiredInputs(contents.Facts, contents.Rules, maxTier)
	signPub, err := s.port.SigningPubKey(ctx)
	if err != nil || signPub == nil {
		return nil, fmt.Errorf("memory: load signing key: %w", err)
	}
	pubHex := strings.ToLower(hex.EncodeToString(signPub.Compressed()))

	brc179FP := ""
	if _, fp, fErr := capmanifest.BuiltinManifestForProfile("judge"); fErr == nil {
		brc179FP = fp
	}

	title := strings.TrimSpace(in.Title)
	if title == "" {
		title = sh + " Oracle"
	}
	ttl := in.TTLSeconds
	if ttl <= 0 {
		ttl = 7 * 24 * 3600
	}
	now := time.Now().Unix()

	nextVersion := uint64(1)
	if prev, ok := s.GetPublishedOfferPolicy(sh); ok && prev != nil && prev.OfferID == offerID {
		nextVersion = prev.Version + 1
	}

	handle := ""
	if fp := s.SignerFingerProof(); fp != nil {
		handle = fp.Handle
	}

	honesty := fmt.Sprintf(
		"Private Rulebook hosted on provider node (no .zip sold). Tiers > %d are mathematically unreachable via GGM KeyRing isolation. Tiers <= %d use on-demand selective disclosure: cited clauses/facts appear in the paid AuditBundle for offline verifycore verification against RulesRoot. brc179Fingerprint is self-declared (not hardware TEE); cryptographic assurance comes from offline AuditBundle + RulesRoot verification.",
		maxTier, maxTier,
	)

	offer := hub.RulebookServiceOffer{
		Schema:                hub.RulebookCapabilityManifestSchema,
		ID:                    offerID,
		Title:                 title,
		Summary:               strings.TrimSpace(in.Summary),
		Category:              strings.TrimSpace(in.Category),
		Shard:                 sh,
		AdjudicateURL:           adjURL,
		TunnelMode:              tunnelMode,
		ProviderPubHex:          pubHex,
		PublisherIdentityPubHex: strings.ToLower(strings.TrimSpace(s.port.IdentityPubHex())),
		ProviderHandle:          handle,
		PayeePubHex:           pubHex,
		BRC179Fingerprint:     brc179FP,
		MaxPublicTier:         maxTier,
		VerdictPriceSats:      in.VerdictPriceSats,
		PaymentProtocol:       "BRC-105",
		RulesRoot:             scopedRulesRoot,
		PolicyRoot:            contents.Summary.PolicyRoot,
		ABoxMode:              aboxMode,
		ABoxRoot:              scopedABoxRoot,
		Version:               nextVersion,
		Status:                "active",
		SupportedVerdicts:     []string{string(core.VerdictProven), string(core.VerdictDenied), string(core.VerdictUnprovable)},
		QueryCapabilities:     caps,
		RequiredInputs:        reqInputs,
		ProhibitionPredicates: prohibs,
		ExpectedOutcomes:      in.ExpectedOutcomes,
		HonestyBoundary:       honesty,
		IssuedAt:              now,
		ExpiresAt:             now + ttl,
	}

	hashHex, digest, err := hub.ComputeOfferManifestHash(offer)
	if err != nil {
		return nil, err
	}
	sigBytes, err := s.port.SignDigest(ctx, digest)
	if err != nil || len(sigBytes) == 0 {
		return nil, fmt.Errorf("memory: sign offer manifest: %w", err)
	}
	offer.ManifestHash = hashHex
	offer.ManifestSigHex = hex.EncodeToString(sigBytes)

	if err := hub.VerifyOfferSignature(offer); err != nil {
		return nil, fmt.Errorf("memory: self-verify signed offer: %w", err)
	}

	raw, err := json.Marshal(offer)
	if err != nil {
		return nil, err
	}
	client := s.hubPackHTTPClient(10 * time.Second)
	resp, err := s.doHubOfferAuthRequest(ctx, client, http.MethodPost, hubURL+"/v1/offers", "application/json", raw)
	if err != nil {
		return nil, fmt.Errorf("memory: publish offer to %s: %w", hubURL, err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 128<<10))
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("memory: hub %s rejected offer %q (HTTP %d): %s", hubURL, offerID, resp.StatusCode, strings.TrimSpace(string(body)))
	}

	if err := s.savePublishedOfferPolicy(PublishedOfferPolicy{
		OfferID:                offer.ID,
		Shard:                  sh,
		MaxPublicTier:          maxTier,
		VerdictPriceSats:       offer.VerdictPriceSats,
		RulesRoot:              offer.RulesRoot,
		PolicyRoot:             offer.PolicyRoot,
		ABoxMode:               offer.ABoxMode,
		HubURL:                 hubURL,
		TunnelMode:             tunnelMode,
		AllowedInputPredicates: allowedInputPreds,
		Version:                offer.Version,
		PublishedAt:            now,
	}); err != nil {
		return nil, err
	}
	return &offer, nil
}

// RevokeServiceOfferOnHub revokes a previously published offer on hubURL and removes the local shard allowlist entry.
func (s *Service) RevokeServiceOfferOnHub(ctx context.Context, hubURL, offerID, shard string) error {
	u := strings.TrimRight(strings.TrimSpace(hubURL), "/")
	id := strings.ToLower(strings.TrimSpace(offerID))
	if u == "" || id == "" {
		return errors.New("memory: hubUrl and offerId are required")
	}
	client := s.hubPackHTTPClient(10 * time.Second)
	resp, err := s.doHubOfferAuthRequest(ctx, client, http.MethodDelete, u+"/v1/offers/"+id, "", nil)
	if err != nil {
		return fmt.Errorf("memory: revoke offer %q on %s: %w", id, u, err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
	if resp.StatusCode != http.StatusOK && resp.StatusCode != http.StatusNotFound {
		return fmt.Errorf("memory: hub %s failed revoking %q (HTTP %d): %s", u, id, resp.StatusCode, strings.TrimSpace(string(body)))
	}
	_ = s.deletePublishedOfferPolicyForOffer(u, id, shard)
	return nil
}

// doHubOfferAuthRequest executes a Hub offer publish/revoke HTTP request authenticated via
// BRC-104 mutual ECDH using this node's BRC-100 wallet identity (falling back to plain HTTP
// only when no wallet interface is attached, e.g. minimal loopback unit tests).
func (s *Service) doHubOfferAuthRequest(
	ctx context.Context,
	client *http.Client,
	method, targetURL, contentType string,
	body []byte,
) (*http.Response, error) {
	if s != nil && s.port != nil {
		if w := s.port.WalletInterface(); w != nil {
			af := authhttp.New(w, authhttp.WithHttpClient(client), authhttp.WithoutLogging())
			hdrs := map[string]string{}
			if contentType != "" {
				hdrs["Content-Type"] = contentType
			}
			return af.Fetch(ctx, targetURL, &authhttp.SimplifiedFetchRequestOptions{
				Method:  method,
				Headers: hdrs,
				Body:    body,
			})
		}
	}
	var reader io.Reader
	if len(body) > 0 {
		reader = bytes.NewReader(body)
	}
	req, err := http.NewRequestWithContext(ctx, method, targetURL, reader)
	if err != nil {
		return nil, err
	}
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}
	return client.Do(req)
}

func (s *Service) resolveHubOffersEndpoints(ctx context.Context, hubURL string) (catalogURL, manifestTpl string) {
	u := strings.TrimRight(strings.TrimSpace(hubURL), "/")
	catalogURL = u + "/v1/offers"
	manifestTpl = u + "/v1/offers/{id}/manifest"
	client := s.hubPackHTTPClient(4 * time.Second)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u+"/manifest.json", nil)
	if err != nil {
		return catalogURL, manifestTpl
	}
	resp, err := client.Do(req)
	if err != nil {
		return catalogURL, manifestTpl
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return catalogURL, manifestTpl
	}
	var doc struct {
		Metanet struct {
			Nektar struct {
				Offers struct {
					CatalogURL          string `json:"catalogUrl"`
					ManifestURLTemplate string `json:"manifestUrlTemplate"`
				} `json:"offers"`
			} `json:"nektar"`
		} `json:"metanet"`
	}
	if json.NewDecoder(io.LimitReader(resp.Body, 256<<10)).Decode(&doc) == nil {
		if c := strings.TrimRight(strings.TrimSpace(doc.Metanet.Nektar.Offers.CatalogURL), "/"); c != "" {
			catalogURL = c
		}
		if m := strings.TrimSpace(doc.Metanet.Nektar.Offers.ManifestURLTemplate); m != "" {
			manifestTpl = m
		}
	}
	return catalogURL, manifestTpl
}

// DiscoverHubOffers queries configured Hubs via BRC-180 /manifest.json -> /v1/offers and returns ONLY
// offers whose ECDSA signatures verify cleanly offline.
func (s *Service) DiscoverHubOffers(ctx context.Context, hubURLs []string) []HubDiscoveredOffer {
	client := s.hubPackHTTPClient(4 * time.Second)
	seen := make(map[string]bool)
	var out []HubDiscoveredOffer
	now := time.Now().Unix()
	for _, rawHub := range hubURLs {
		u := strings.TrimRight(strings.TrimSpace(rawHub), "/")
		if u == "" {
			continue
		}
		catalogURL, _ := s.resolveHubOffersEndpoints(ctx, u)
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, catalogURL, nil)
		if err != nil {
			continue
		}
		resp, err := client.Do(req)
		if err != nil {
			continue
		}
		var body struct {
			OK     bool                       `json:"ok"`
			Offers []hub.RulebookServiceOffer `json:"offers"`
		}
		decErr := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&body)
		_ = resp.Body.Close()
		if resp.StatusCode != http.StatusOK || decErr != nil {
			continue
		}
		for _, off := range body.Offers {
			if off.Status != "active" || off.ExpiresAt <= now {
				continue
			}
			if hub.VerifyOfferSignature(off) != nil {
				continue
			}
			key := off.ProviderPubHex + ":" + off.ID
			if seen[key] {
				continue
			}
			seen[key] = true
			out = append(out, HubDiscoveredOffer{HubURL: u, Offer: off})
		}
	}
	return out
}

// FetchHubOfferManifest fetches and cryptographically verifies a single signed Capability Manifest from hubURL.
func (s *Service) FetchHubOfferManifest(ctx context.Context, hubURL, offerID string) (*hub.RulebookServiceOffer, error) {
	u := strings.TrimRight(strings.TrimSpace(hubURL), "/")
	id := strings.ToLower(strings.TrimSpace(offerID))
	if u == "" || id == "" {
		return nil, errors.New("memory: hubUrl and offerId are required")
	}
	_, manifestTpl := s.resolveHubOffersEndpoints(ctx, u)
	targetURL := strings.ReplaceAll(manifestTpl, "{id}", id)
	client := s.hubPackHTTPClient(6 * time.Second)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, targetURL, nil)
	if err != nil {
		return nil, err
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("memory: fetch offer manifest %q: %w", id, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		raw, _ := io.ReadAll(io.LimitReader(resp.Body, 8192))
		return nil, fmt.Errorf("memory: hub returned HTTP %d for offer manifest %q: %s", resp.StatusCode, id, strings.TrimSpace(string(raw)))
	}
	var body struct {
		OK       bool                     `json:"ok"`
		Manifest hub.RulebookServiceOffer `json:"manifest"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 256<<10)).Decode(&body); err != nil {
		return nil, fmt.Errorf("memory: decode offer manifest: %w", err)
	}
	if err := hub.VerifyOfferSignature(body.Manifest); err != nil {
		return nil, fmt.Errorf("memory: invalid Hub offer signature: %w", err)
	}
	if body.Manifest.Status != "active" || body.Manifest.ExpiresAt <= time.Now().Unix() {
		return nil, fmt.Errorf("memory: offer %q is no longer active", id)
	}
	return &body.Manifest, nil
}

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

	resp, respBody, err := doCall("")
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
		resp, respBody, err = doCall(payHdr)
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

	resp, respBody, err := doCall("")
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
		resp, respBody, err = doCall(payHdr)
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
