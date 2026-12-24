package judge

import (
	"bytes"
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	authhttp "github.com/bsv-blockchain/go-sdk/auth/clients/authhttp"
	"github.com/kryptokrates/nektar-core/core"
	"github.com/kryptokrates/nektar-core/hub"
	"github.com/kryptokrates/nektar-core/lattice"
	"github.com/kryptokrates/nektar/internal/reasoning"
	"io"
	"net/http"
	"strings"
	"time"
)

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
	maxTier := 0
	if in.MaxPublicTier != nil {
		maxTier = *in.MaxPublicTier
	}
	if maxTier < 0 || maxTier >= 80 {
		return nil, fmt.Errorf("memory: invalid maxPublicTier %d (must be 0..79; Locked Vault secrets >= 80 can never be published)", maxTier)
	}
	aboxMode := strings.ToLower(strings.TrimSpace(in.ABoxMode))
	if aboxMode == "" {
		aboxMode = "anchored_tip"
	}
	if aboxMode != "pinned" && aboxMode != "anchored_tip" {
		return nil, fmt.Errorf("memory: invalid aboxMode %q (expected pinned or anchored_tip)", aboxMode)
	}

	allowPubMem := in.AllowPublicMemory || strings.TrimSpace(in.MemorySpace) != ""
	memSpace := strings.TrimSpace(in.MemorySpace)
	if allowPubMem && memSpace == "" {
		memSpace = sh
	}
	seedAtom := fmt.Sprintf("public_oracle_space(%q)", sh)
	if allowPubMem && !s.HasAllShardAtomsAtTier(ctx, sh, 0, []string{seedAtom}) {
		_, _ = s.AssertFact(ctx, AssertFactInput{
			Shard:      sh,
			Tier:       0,
			Domain:     lattice.DefaultDomain,
			Path:       "facts/public_oracle.mg",
			Atoms:      []string{seedAtom},
			Annotation: "Public-zone Live Oracle anchor atom",
		})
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
		"Private Law Book hosted on provider node (no .zip sold). Higher Access Zones above %d are mathematically unreachable via Handoff Key isolation. Allowed zones use on-demand selective disclosure: cited clauses/facts appear in the paid AuditBundle for offline verification against RulesRoot. brc179Fingerprint is self-declared (not hardware TEE); cryptographic assurance comes from offline AuditBundle + RulesRoot verification.",
		maxTier,
	)

	offer := hub.RulebookServiceOffer{
		Schema:                  hub.RulebookCapabilityManifestSchema,
		ID:                      offerID,
		Title:                   title,
		Summary:                 strings.TrimSpace(in.Summary),
		Category:                strings.TrimSpace(in.Category),
		Shard:                   sh,
		AdjudicateURL:           adjURL,
		TunnelMode:              tunnelMode,
		ProviderPubHex:          pubHex,
		PublisherIdentityPubHex: strings.ToLower(strings.TrimSpace(s.port.IdentityPubHex())),
		ProviderHandle:          handle,
		PayeePubHex:             pubHex,
		BRC179Fingerprint:       brc179FP,
		MaxPublicTier:           maxTier,
		VerdictPriceSats:        in.VerdictPriceSats,
		PaymentProtocol:         "BRC-105",
		RulesRoot:               scopedRulesRoot,
		PolicyRoot:              "",
		ABoxMode:                aboxMode,
		ABoxRoot:                scopedABoxRoot,
		Version:                 nextVersion,
		Status:                  "active",
		SupportedVerdicts:       []string{string(core.VerdictProven), string(core.VerdictDenied), string(core.VerdictUnprovable)},
		QueryCapabilities:       caps,
		RequiredInputs:          reqInputs,
		ProhibitionPredicates:   prohibs,
		ExpectedOutcomes:        in.ExpectedOutcomes,
		HonestyBoundary:         honesty,
		IssuedAt:                now,
		ExpiresAt:               now + ttl,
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
		AllowPublicMemory:      allowPubMem,
		MemorySpace:            memSpace,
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
	if s != nil && s.offers != nil {
		s.offers.RememberOfferProvider(u, id, body.Manifest.ProviderPubHex)
	}
	return &body.Manifest, nil
}
