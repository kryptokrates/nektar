package judge

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/kryptokrates/nektar-core/core"
	"github.com/kryptokrates/nektar-core/hub"
)

const communityPoolRevocationShard = "community-md-pool"

// RecordOracleFraudProof verifies fp offline, trips the local circuit breaker, bans the slashed wallet
// in the Community Pool Law Book, and best-effort broadcasts fp to hubURL so all other buyers are protected.
func (s *Service) RecordOracleFraudProof(ctx context.Context, fp core.OracleFraudProof, hubURL string) (core.OracleFraudProof, error) {
	if s == nil || s.offers == nil {
		return core.OracleFraudProof{}, fmt.Errorf("memory: offers store unavailable")
	}
	verified, err := s.offers.RecordAndVerifyFraudProof(fp)
	if err != nil {
		return core.OracleFraudProof{}, err
	}
	// Also assert Public-zone wallet revocation in community-md-pool so a slashed oracle cannot promote pool notes.
	if _, aErr := s.AssertFact(ctx, AssertFactInput{
		Shard: communityPoolRevocationShard,
		Tier:  0,
		Atoms: []string{fmt.Sprintf("revoked_wallet(%q)", verified.ProviderPubHex)},
	}); aErr != nil {
		log.Printf("judge: assert revoked_wallet for slashed oracle %s: %v", verified.ProviderPubHex, aErr)
	}
	if base := strings.TrimRight(strings.TrimSpace(hubURL), "/"); base != "" {
		s.bestEffortBroadcastFraudProof(ctx, base, verified)
	}
	return verified, nil
}

// ListOracleFraudProofs returns verified OracleFraudProofs stored on this node.
func (s *Service) ListOracleFraudProofs(providerPubHex string) []core.OracleFraudProof {
	if s == nil || s.offers == nil {
		return nil
	}
	return s.offers.ListFraudProofs(providerPubHex)
}

func (s *Service) maybeReportOfferRootViolation(
	ctx context.Context,
	offer *hub.RulebookServiceOffer,
	hubURL string,
	tr *core.AdjudicationTransition,
) {
	if s == nil || offer == nil || tr == nil || strings.TrimSpace(tr.SignatureHex) == "" {
		return
	}
	rawOffer, err := json.Marshal(offer)
	if err != nil {
		return
	}
	if _, rErr := s.RecordOracleFraudProof(ctx, core.OracleFraudProof{
		Kind:           core.FraudKindOfferRootViolation,
		ProviderPubHex: offer.ProviderPubHex,
		OfferID:        offer.ID,
		OfferRawJSON:   rawOffer,
		TransitionA:    *tr,
	}, hubURL); rErr != nil {
		log.Printf("judge: record offer root violation fraud proof (%s): %v", offer.ID, rErr)
	}
}

func (s *Service) bestEffortBroadcastFraudProof(ctx context.Context, baseHubURL string, fp core.OracleFraudProof) {
	raw, err := json.Marshal(fp)
	if err != nil {
		return
	}
	bCtx, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(bCtx, http.MethodPost, baseHubURL+"/v1/offers/fraud-proofs", bytes.NewReader(raw))
	if err != nil {
		return
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := s.hubPackHTTPClient(4 * time.Second).Do(req)
	if err == nil && resp != nil {
		_ = resp.Body.Close()
	}
}

func (s *Service) syncHubFraudProofsForProvider(ctx context.Context, hubURL, providerPubHex string) {
	base := strings.TrimRight(strings.TrimSpace(hubURL), "/")
	pub := strings.ToLower(strings.TrimSpace(providerPubHex))
	if s == nil || s.offers == nil || base == "" || pub == "" {
		return
	}
	fCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	u := base + "/v1/offers/fraud-proofs?providerPubHex=" + url.QueryEscape(pub)
	req, err := http.NewRequestWithContext(fCtx, http.MethodGet, u, nil)
	if err != nil {
		return
	}
	resp, err := s.hubPackHTTPClient(3 * time.Second).Do(req)
	if err != nil || resp == nil {
		return
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return
	}
	var body struct {
		FraudProofs []core.OracleFraudProof `json:"fraudProofs"`
	}
	if json.NewDecoder(io.LimitReader(resp.Body, 256<<10)).Decode(&body) != nil {
		return
	}
	for _, fp := range body.FraudProofs {
		if _, vErr := s.offers.RecordAndVerifyFraudProof(fp); vErr != nil {
			continue
		}
	}
}
