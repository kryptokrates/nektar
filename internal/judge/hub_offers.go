package judge

import (
	"context"
	"github.com/kryptokrates/nektar/internal/offers"
	"github.com/kryptokrates/nektar/internal/verifycore"

	"github.com/kryptokrates/nektar-core/protocol"
)

var (
	ErrOfferPriceExceedsCap   = offers.ErrOfferPriceExceedsCap
	ErrOfferRulesRootMismatch = offers.ErrOfferRulesRootMismatch
	ErrOfferProviderTripped   = offers.ErrOfferProviderTripped
	ErrOfferPayeeMismatch     = offers.ErrOfferPayeeMismatch
	ErrOfferPaymentHeld       = offers.ErrOfferPaymentHeld
	ErrInvalidQueryFact       = offers.ErrInvalidQueryFact
	ErrOfferNotMounted        = offers.ErrOfferNotMounted
)

type (
	PublishedOfferPolicy     = offers.PublishedPolicy
	PublishServiceOfferInput = offers.PublishInput
	HubDiscoveredOffer       = offers.DiscoveredOffer
	BRC105PayHeaderFunc      = offers.BRC105PayHeaderFunc
	BRC105UnbroadcastPayFunc = offers.BRC105UnbroadcastPayFunc
	QueryPaidOfferInput      = offers.QueryInput
	TrustedOfferMount        = offers.TrustedMount
	PublicMemorySnippet      = offers.PublicMemorySnippet
)

// QueryPaidOfferResult returns the offline-verified verdict, receipt, and paid satoshis from an external provider.
type QueryPaidOfferResult struct {
	OfferID            string                              `json:"offerId"`
	HubURL             string                              `json:"hubUrl"`
	ProviderPubHex     string                              `json:"providerPubHex"`
	Shard              string                              `json:"shard"`
	QueryAtom          string                              `json:"queryAtom"`
	Verdict            protocol.AdjudicationVerdict        `json:"verdict"`
	ReceiptToken       string                              `json:"receiptToken,omitempty"`
	VerifyURL          string                              `json:"verifyUrl,omitempty"`
	PaidSats           uint64                              `json:"paidSats"`
	PaidTxID           string                              `json:"paidTxid,omitempty"`
	IdempotentReplay   bool                                `json:"idempotentReplay,omitempty"`
	VerifiedOffline    bool                                `json:"verifiedOffline"`
	RulesRootMatched   bool                                `json:"rulesRootMatched"`
	ABoxMode           string                              `json:"aboxMode"`
	BundleVerification *verifycore.AuditBundleVerification `json:"bundleVerification,omitempty"`
	PublicSnippets     []PublicMemorySnippet               `json:"publicSnippets,omitempty"`
	AdjudicationResult *AdjudicateResult                   `json:"adjudicationResult,omitempty"`
}

func isCallerInputPrefixPred(pred string) bool     { return offers.IsCallerInputPrefixPred(pred) }
func isReservedOrProhibitionPred(pred string) bool { return offers.IsReservedOrProhibitionPred(pred) }
func validateCallerQueryFactsWithAllowlist(facts []string, allowedPredArity map[string]bool) ([]string, error) {
	return offers.ValidateCallerQueryFactsWithAllowlist(facts, allowedPredArity)
}
func auditVerifyFailureDetail(vRes *verifycore.AuditBundleVerification, vErr error) string {
	return offers.AuditVerifyFailureDetail(vRes, vErr)
}

// OfferStore returns the underlying Hub Rules Service Offer policy store.
func (s *Service) OfferStore() *offers.Store {
	if s == nil {
		return nil
	}
	return s.offers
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
	if out, err := offers.ValidateCallerQueryFactsWithAllowlist(facts, allowed); err == nil {
		return out, nil
	}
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
	return offers.ValidateCallerQueryFactsWithAllowlist(facts, allowed)
}

func (s *Service) GetPublishedOfferPolicy(shard string) (*PublishedOfferPolicy, bool) {
	if s == nil {
		return nil, false
	}
	return s.offers.Get(shard)
}

func (s *Service) GetPublishedOfferPolicyForTunnel(hubHost, offerID, shard string) (*PublishedOfferPolicy, bool) {
	if s == nil {
		return nil, false
	}
	return s.offers.GetForTunnel(hubHost, offerID, shard)
}

func (s *Service) ListPublishedOfferPolicies() []PublishedOfferPolicy {
	if s == nil {
		return nil
	}
	return s.offers.List()
}

func (s *Service) savePublishedOfferPolicy(pol PublishedOfferPolicy) error {
	return s.offers.Save(pol)
}

func (s *Service) deletePublishedOfferPolicyForOffer(hubURL, offerID, shard string) error {
	return s.offers.DeleteForOffer(hubURL, offerID, shard)
}

func (s *Service) TripOfferProvider(providerPubHex, reason string) {
	if s != nil {
		s.offers.TripProvider(providerPubHex, reason)
	}
}

func (s *Service) IsOfferProviderTripped(providerPubHex string) (string, bool) {
	if s == nil {
		return "", false
	}
	return s.offers.IsProviderTripped(providerPubHex)
}

func (s *Service) ResetOfferProvider(providerPubHex string) {
	if s != nil {
		s.offers.ResetProvider(providerPubHex)
	}
}

func (s *Service) IsOfferTripped(hubURL, offerID string) (string, bool) {
	if s == nil {
		return "", false
	}
	return s.offers.IsOfferTripped(hubURL, offerID)
}
