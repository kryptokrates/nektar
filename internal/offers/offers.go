// Package offers implements Hub Rulebook Service Offer allowlist policies,
// caller queryFacts predicate validation, and provider circuit-breaker persistence.
package offers

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/url"
	"sort"
	"strings"

	"github.com/kryptokrates/nektar-core/hub"
	"github.com/kryptokrates/nektar-core/store"
	"github.com/kryptokrates/nektar/internal/reasoning"
	"github.com/kryptokrates/nektar/internal/verifycore"
)

const (
	MaxCallerQueryFacts = 32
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
	// ErrOfferPaymentHeld is returned when a provider answers HTTP 202 ERR_PAYMENT_HELD awaiting block confirmation.
	ErrOfferPaymentHeld = errors.New("ERR_PAYMENT_HELD: payment accepted and held awaiting block confirmation (do not pay again)")
	// ErrInvalidQueryFact is returned fail-closed when a caller passes malformed or non-input queryFacts.
	ErrInvalidQueryFact = errors.New("ERR_INVALID_QUERY_FACT: caller queryFacts must be strict ground Mangle atoms prefixed with input_, req_, case_ or explicitly declared via caller_input_pred/2")
)

// PublishedPolicy is the provider's local fail-closed allowlist entry controlling which shards
// external BRC-105 paid callers may adjudicate and at what maximum clearance tier.
type PublishedPolicy struct {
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
	AllowPublicMemory      bool     `json:"allowPublicMemory,omitempty"`
	MemorySpace            string   `json:"memorySpace,omitempty"`
	Version                uint64   `json:"version"`
	PublishedAt            int64    `json:"publishedAt"`
}

// PublishInput configures publishing a pay-per-use Rulebook Service Offer + Capability Manifest on a Hub (zero .zip bytes exported).
type PublishInput struct {
	HubURL            string                    `json:"hubUrl"`
	OfferID           string                    `json:"offerId"`
	Shard             string                    `json:"shard"`
	Title             string                    `json:"title"`
	Summary           string                    `json:"summary"`
	Category          string                    `json:"category,omitempty"`
	AdjudicateURL     string                    `json:"adjudicateUrl,omitempty"`
	Tunnel            bool                      `json:"tunnel,omitempty"`
	MaxPublicTier     *int                      `json:"maxPublicTier,omitempty"`
	VerdictPriceSats  uint64                    `json:"verdictPriceSats"`
	ABoxMode          string                    `json:"aboxMode,omitempty"`
	TTLSeconds        int64                     `json:"ttlSeconds,omitempty"`
	ExpectedOutcomes  []hub.ExpectedVerdictSpec `json:"expectedOutcomes,omitempty"`
	Lang              string                    `json:"lang,omitempty"`
	AllowPublicMemory bool                      `json:"allowPublicMemory,omitempty"`
	MemorySpace       string                    `json:"memorySpace,omitempty"`
}

// DiscoveredOffer pairs a signature-verified RulebookServiceOffer with the Hub that served it.
type DiscoveredOffer struct {
	HubURL string                   `json:"hubUrl"`
	Offer  hub.RulebookServiceOffer `json:"offer"`
}

// BRC105PayHeaderFunc builds a funded, SpendGuard-checked BRC-105 x-bsv-payment header.
type BRC105PayHeaderFunc func(ctx context.Context, payeePubHex string, sats uint64, memo string) (string, error)

// BRC105UnbroadcastPayFunc builds an unbroadcast (`NoSend`) BRC-105 payment header with settle/abort lifecycle callbacks.
type BRC105UnbroadcastPayFunc func(ctx context.Context, payeePubHex string, sats uint64, memo string) (
	header string,
	settle func(context.Context) error,
	abort func(context.Context) error,
	err error,
)

// QueryInput executes one pay-per-use adjudication against an external provider discovered via a Hub.
type QueryInput struct {
	HubURL               string                   `json:"hubUrl"`
	OfferID              string                   `json:"offerId"`
	QueryAtom            string                   `json:"queryAtom"`
	ProhibitionQueryAtom string                   `json:"prohibitionQueryAtom,omitempty"`
	QueryFacts           []string                 `json:"queryFacts,omitempty"`
	PublicQuery          string                   `json:"publicQuery,omitempty"`
	MaxPriceSats         uint64                   `json:"maxPriceSats"`
	PayBRC105            BRC105PayHeaderFunc      `json:"-"`
	PayUnbroadcast       BRC105UnbroadcastPayFunc `json:"-"`
}

// IsCallerInputPrefixPred reports whether pred uses a standard caller-input prefix (`input_`, `req_`, `case_`).
func IsCallerInputPrefixPred(pred string) bool {
	return strings.HasPrefix(pred, "input_") || strings.HasPrefix(pred, "req_") || strings.HasPrefix(pred, "case_")
}

// IsReservedOrProhibitionPred reports whether pred is a system, authorization, or prohibition predicate.
func IsReservedOrProhibitionPred(pred string) bool {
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

// ValidateCallerQueryFactsWithAllowlist permits input_*/req_*/case_* atoms plus explicitly
// shard-declared `pred/arity` predicates (never allowing reserved/prohibition predicates).
func ValidateCallerQueryFactsWithAllowlist(facts []string, allowedPredArity map[string]bool) ([]string, error) {
	if len(facts) == 0 {
		return nil, nil
	}
	if len(facts) > MaxCallerQueryFacts {
		return nil, fmt.Errorf("%w (max %d atoms, got %d)", ErrInvalidQueryFact, MaxCallerQueryFacts, len(facts))
	}
	out := make([]string, 0, len(facts))
	for i, raw := range facts {
		clean := strings.TrimSpace(raw)
		if clean == "" {
			continue
		}
		atom, pErr := reasoning.ParseGroundFactErr(clean)
		if pErr != nil {
			return nil, fmt.Errorf("%w: queryFacts[%d] is not a strict ground atom (%q): %w", ErrInvalidQueryFact, i, clean, pErr)
		}
		pred := atom.Predicate.Symbol
		if IsReservedOrProhibitionPred(pred) {
			return nil, fmt.Errorf("%w: predicate %q is reserved and cannot be supplied by caller", ErrInvalidQueryFact, pred)
		}
		key := fmt.Sprintf("%s/%d", pred, len(atom.Args))
		if !IsCallerInputPrefixPred(pred) && !allowedPredArity[key] {
			return nil, fmt.Errorf("%w: predicate %q must start with input_, req_, or case_ or be declared via caller_input_pred(%q, %d)", ErrInvalidQueryFact, pred, pred, len(atom.Args))
		}
		out = append(out, atom.String())
	}
	return out, nil
}

// AuditVerifyFailureDetail summarizes an AuditBundle verification failure concisely.
func AuditVerifyFailureDetail(vRes *verifycore.AuditBundleVerification, vErr error) string {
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

func hubHost(rawHub string) string {
	s := strings.TrimSpace(rawHub)
	if s == "" {
		return ""
	}
	if u, err := url.Parse(s); err == nil && u.Host != "" {
		return strings.ToLower(strings.TrimSpace(u.Host))
	}
	return strings.ToLower(strings.TrimRight(s, "/"))
}

func compositeKey(hubURLOrHost, offerID string) string {
	h := hubHost(hubURLOrHost)
	id := strings.ToLower(strings.TrimSpace(offerID))
	if h == "" || id == "" {
		return ""
	}
	return h + "|" + id
}

// Store persists local published offer allowlist policies and buyer provider circuit breakers
// as append-only fragments in __policies__ and __access__.
type Store struct {
	db          *store.DB
	appendFrag  FragAppendFunc
	replayFrags FragReplayFunc
}

type trippedProviderRecord struct {
	Tripped bool   `json:"tripped"`
	Reason  string `json:"reason,omitempty"`
}

func (s *Store) replayPublishedOffersByOffer() map[string]PublishedPolicy {
	out := make(map[string]PublishedPolicy)
	s.replayStateFrags(policiesShard, kindPublishedOffer, func(key string, payload json.RawMessage) {
		if strings.TrimSpace(key) == "" {
			return
		}
		if string(payload) == "null" {
			delete(out, key)
			return
		}
		var pol PublishedPolicy
		if json.Unmarshal(payload, &pol) == nil {
			out[key] = pol
		}
	})
	return out
}

func (s *Store) replayPublishedOffersByShard() map[string]PublishedPolicy {
	out := make(map[string]PublishedPolicy)
	s.replayStateFrags(policiesShard, kindPublishedOfferByShard, func(key string, payload json.RawMessage) {
		if strings.TrimSpace(key) == "" {
			return
		}
		if string(payload) == "null" {
			delete(out, key)
			return
		}
		var pol PublishedPolicy
		if json.Unmarshal(payload, &pol) == nil {
			out[key] = pol
		}
	})
	return out
}

func (s *Store) replayTrippedProviders() map[string]trippedProviderRecord {
	out := make(map[string]trippedProviderRecord)
	s.replayStateFrags(accessShard, kindTrippedOfferProvider, func(key string, payload json.RawMessage) {
		if strings.TrimSpace(key) == "" {
			return
		}
		var rec trippedProviderRecord
		if json.Unmarshal(payload, &rec) == nil {
			if rec.Tripped {
				out[key] = rec
			} else {
				delete(out, key)
			}
		}
	})
	return out
}

func (s *Store) replayKnownOfferProviders() map[string]string {
	out := make(map[string]string)
	s.replayStateFrags(accessShard, kindKnownOfferProvider, func(key string, payload json.RawMessage) {
		var pub string
		if key != "" && json.Unmarshal(payload, &pub) == nil && pub != "" {
			out[key] = pub
		}
	})
	return out
}

// NewStore wraps a SQLite store.DB for fragment-backed offer policy and circuit-breaker persistence.
func NewStore(db *store.DB) *Store {
	return &Store{db: db}
}

// Get returns the local provider's allowlist policy for shard if published.
func (s *Store) Get(shard string) (*PublishedPolicy, bool) {
	return s.GetForTunnel("", "", shard)
}

// GetForTunnel resolves the exact per-(hubHost, offerID) published offer policy for reverse-tunneled calls.
func (s *Store) GetForTunnel(rawHubHost, offerID, shard string) (*PublishedPolicy, bool) {
	if s == nil || s.db == nil {
		return nil, false
	}
	sh := strings.TrimSpace(shard)
	if byOfferKey := compositeKey(rawHubHost, offerID); byOfferKey != "" {
		byOffer := s.replayPublishedOffersByOffer()
		if pol, ok := byOffer[byOfferKey]; ok && (sh == "" || pol.Shard == sh) {
			return &pol, true
		}
	}
	if h := hubHost(rawHubHost); h != "" && sh != "" {
		byOffer := s.replayPublishedOffersByOffer()
		for _, pol := range byOffer {
			if pol.Shard == sh && hubHost(pol.HubURL) == h {
				p := pol
				return &p, true
			}
		}
	}
	if sh == "" {
		return nil, false
	}
	m := s.replayPublishedOffersByShard()
	pol, ok := m[sh]
	if !ok {
		return nil, false
	}
	return &pol, true
}

// List returns all locally persisted published offer allowlist policies sorted by shard.
func (s *Store) List() []PublishedPolicy {
	if s == nil || s.db == nil {
		return nil
	}
	m := s.replayPublishedOffersByShard()
	if len(m) == 0 {
		return nil
	}
	out := make([]PublishedPolicy, 0, len(m))
	for _, pol := range m {
		out = append(out, pol)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Shard < out[j].Shard })
	return out
}

// Save persists a published offer allowlist policy.
func (s *Store) Save(pol PublishedPolicy) error {
	if s == nil || s.db == nil {
		return errors.New("offers: store unavailable")
	}
	if key := compositeKey(pol.HubURL, pol.OfferID); key != "" {
		if err := s.putStateFrag(policiesShard, kindPublishedOffer, key, pol); err != nil {
			return err
		}
	}
	return s.putStateFrag(policiesShard, kindPublishedOfferByShard, pol.Shard, pol)
}

// DeleteForOffer removes a published offer policy entry and restores any surviving sibling offer on the same shard.
func (s *Store) DeleteForOffer(hubURL, offerID, shard string) error {
	if s == nil || s.db == nil {
		return nil
	}
	sh := strings.TrimSpace(shard)
	var remaining *PublishedPolicy
	if key := compositeKey(hubURL, offerID); key != "" {
		byOffer := s.replayPublishedOffersByOffer()
		if _, existed := byOffer[key]; existed {
			delete(byOffer, key)
			if err := s.putStateFrag(policiesShard, kindPublishedOffer, key, nil); err != nil {
				return err
			}
		}
		for _, pol := range byOffer {
			if sh != "" && pol.Shard == sh {
				p := pol
				remaining = &p
				break
			}
		}
	}
	if sh == "" {
		return nil
	}
	if remaining != nil {
		return s.putStateFrag(policiesShard, kindPublishedOfferByShard, sh, *remaining)
	}
	return s.putStateFrag(policiesShard, kindPublishedOfferByShard, sh, nil)
}

// TripProvider locally circuit-breaks a provider pubkey after a rulesRoot mismatch or tampered proof.
func (s *Store) TripProvider(providerPubHex, reason string) {
	if s == nil || s.db == nil {
		return
	}
	k := strings.ToLower(strings.TrimSpace(providerPubHex))
	if k == "" {
		return
	}
	if err := s.putStateFrag(accessShard, kindTrippedOfferProvider, k, trippedProviderRecord{
		Tripped: true,
		Reason:  strings.TrimSpace(reason),
	}); err != nil {
		log.Printf("offers: persist tripped provider %s: %v", k, err)
	}
}

// IsProviderTripped reports whether providerPubHex has been circuit-broken locally.
func (s *Store) IsProviderTripped(providerPubHex string) (string, bool) {
	if s == nil || s.db == nil {
		return "", false
	}
	k := strings.ToLower(strings.TrimSpace(providerPubHex))
	if k == "" {
		return "", false
	}
	rec, ok := s.replayTrippedProviders()[k]
	if !ok {
		return "", false
	}
	return rec.Reason, true
}

// ResetProvider clears a previously tripped circuit breaker entry for providerPubHex.
func (s *Store) ResetProvider(providerPubHex string) {
	if s == nil || s.db == nil {
		return
	}
	k := strings.ToLower(strings.TrimSpace(providerPubHex))
	if k == "" {
		return
	}
	if err := s.putStateFrag(accessShard, kindTrippedOfferProvider, k, trippedProviderRecord{Tripped: false}); err != nil {
		log.Printf("offers: persist reset provider %s: %v", k, err)
	}
}

// RememberOfferProvider records the verified providerPubHex for (hubURL, offerID) so local
// circuit-breaker checks reject tripped offers offline before making another Hub manifest HTTP call.
func (s *Store) RememberOfferProvider(hubURL, offerID, providerPubHex string) {
	if s == nil || s.db == nil {
		return
	}
	ck := compositeKey(hubURL, offerID)
	pub := strings.ToLower(strings.TrimSpace(providerPubHex))
	if ck == "" || pub == "" {
		return
	}
	if s.replayKnownOfferProviders()[ck] == pub {
		return
	}
	if err := s.putStateFrag(accessShard, kindKnownOfferProvider, ck, pub); err != nil {
		log.Printf("offers: persist known offer provider %s: %v", ck, err)
	}
}

// IsOfferTripped reports whether the known provider for (hubURL, offerID) is locally circuit-broken.
func (s *Store) IsOfferTripped(hubURL, offerID string) (string, bool) {
	if s == nil || s.db == nil {
		return "", false
	}
	ck := compositeKey(hubURL, offerID)
	if ck == "" {
		return "", false
	}
	if pub := strings.TrimSpace(s.replayKnownOfferProviders()[ck]); pub != "" {
		if reason, tripped := s.IsProviderTripped(pub); tripped {
			return reason, true
		}
	}
	return "", false
}
