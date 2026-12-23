package judge

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/kryptokrates/nektar-core/core"
	"github.com/kryptokrates/nektar-core/hub"
	"github.com/kryptokrates/nektar/internal/ilangpack"
	"github.com/kryptokrates/nektar/internal/render"
	"github.com/kryptokrates/nektar/internal/verifycore"
)

// ApplyPackInput installs one of the 5 canonical verified default Rulebook packs with optional
// simple user parameters (e.g. spending limit, currency, agent ID) and runs its built-in golden self-tests.
type ApplyPackInput struct {
	Shard            string            `json:"shard,omitempty"`
	PackID           string            `json:"packId"`
	Params           map[string]string `json:"params,omitempty"`
	Lang             string            `json:"lang,omitempty"`
	SeedStarterRules bool              `json:"seedStarterRules,omitempty"`
	RunSelfTests     bool              `json:"runSelfTests,omitempty"`
}

// PackSelfTestOutcome records one executed golden verification scenario on the newly installed Rulebook.
type PackSelfTestOutcome struct {
	Label        string                   `json:"label"`
	QueryAtom    string                   `json:"queryAtom"`
	Expected     core.AdjudicationVerdict `json:"expected"`
	Actual       core.AdjudicationVerdict `json:"actual"`
	Passed       bool                     `json:"passed"`
	ReceiptToken string                   `json:"receiptToken,omitempty"`
	VerifyURL    string                   `json:"verifyUrl,omitempty"`
	Error        string                   `json:"error,omitempty"`
}

// ApplyPackResult summarizes a parameterized pack installation, deterministic plain-language
// explanations, and built-in golden self-test verification outcomes.
type ApplyPackResult struct {
	Shard          string                   `json:"shard"`
	Pack           ilangpack.PackSpec       `json:"pack"`
	ResolvedParams map[string]string        `json:"resolvedParams"`
	PolicyRoot     string                   `json:"policyRoot"`
	RuleCount      int                      `json:"ruleCount"`
	Rules          []string                 `json:"rules"`
	ExplainedRules []render.RuleExplanation `json:"explainedRules"`
	SelfTests      []PackSelfTestOutcome    `json:"selfTests,omitempty"`
	AllTestsPassed bool                     `json:"allTestsPassed"`
}

// CatalogPackItem unifies Hub-hosted signed Rulebook packs with Nektar's 5 canonical verified defaults.
type CatalogPackItem struct {
	ilangpack.PackSpec
	Installed       bool              `json:"installed"`
	Source          string            `json:"source"` // "hub" | "builtin-verified"
	HubURL          string            `json:"hubUrl,omitempty"`
	PublisherPubHex string            `json:"publisherPubHex,omitempty"`
	ZipSHA256       string            `json:"zipSha256,omitempty"`
	PriceSats       uint64            `json:"priceSats,omitempty"`
	DefaultParams   map[string]string `json:"defaultParams,omitempty"`
	PublishedAt     int64             `json:"publishedAt,omitempty"`
}

// PublishPackHubResult records a signed default Rulebook pack published to a Nektar Hub.
type PublishPackHubResult struct {
	Pack       hub.HubRulebookPack `json:"pack"`
	HubURL     string              `json:"hubUrl"`
	ZipBytes   int                 `json:"zipBytes"`
	Verified   bool                `json:"verified"`
	SelfTests  int                 `json:"selfTestsPassed"`
}

// ApplyParameterizedPack installs a canonical pack with validated user parameters, commits its L0/L25
// starter facts & rules into shard, runs its golden verification suite, and returns deterministic
// 1:1 plain-language translations for every compiled rule.
func (s *Service) ApplyParameterizedPack(ctx context.Context, in ApplyPackInput) (*ApplyPackResult, error) {
	plan, err := ilangpack.RenderParameterizedPack(in.PackID, in.Params, in.Lang)
	if err != nil {
		return nil, err
	}
	sh := strings.TrimSpace(in.Shard)
	if sh == "" {
		sh = "default"
	}

	pack, dag, err := s.ApplyILangPack(ctx, sh, plan.Pack.ID)
	if err != nil {
		return nil, err
	}

	seedStarter := in.SeedStarterRules || len(in.Params) > 0 || in.RunSelfTests
	if seedStarter {
		if len(plan.StarterFacts) > 0 && !s.HasAllShardAtomsAtTier(ctx, sh, 25, plan.StarterFacts) {
			if _, fErr := s.AssertFact(ctx, AssertFactInput{
				Shard:      sh,
				Tier:       25,
				Domain:     "general",
				Path:       fmt.Sprintf("facts/pack_%s.mg", pack.ID),
				Atoms:      plan.StarterFacts,
				Annotation: fmt.Sprintf("%s verified default parameters", pack.Label),
			}); fErr != nil {
				return nil, fErr
			}
		}
		if len(plan.StarterRulesL0) > 0 && !s.HasAllShardRulesAtTier(ctx, sh, 0, plan.StarterRulesL0) {
			if _, r0Err := s.CommitRules(ctx, CommitRulesInput{
				Shard:  sh,
				Tier:   0,
				Domain: "general",
				Path:   fmt.Sprintf("rules/pack_%s_l0.mg", pack.ID),
				Rules:  plan.StarterRulesL0,
			}); r0Err != nil {
				return nil, r0Err
			}
		}
		if len(plan.StarterRulesL25) > 0 && !s.HasAllShardRulesAtTier(ctx, sh, 25, plan.StarterRulesL25) {
			if _, r25Err := s.CommitRules(ctx, CommitRulesInput{
				Shard:  sh,
				Tier:   25,
				Domain: "general",
				Path:   fmt.Sprintf("rules/pack_%s_l25.mg", pack.ID),
				Rules:  plan.StarterRulesL25,
			}); r25Err != nil {
				return nil, r25Err
			}
		}
	}

	allExplained := make([]render.RuleExplanation, 0, len(plan.ExplainedL0)+len(plan.ExplainedL25))
	allExplained = append(allExplained, plan.ExplainedL0...)
	allExplained = append(allExplained, plan.ExplainedL25...)

	out := &ApplyPackResult{
		Shard:          sh,
		Pack:           *pack,
		ResolvedParams: plan.ResolvedParams,
		PolicyRoot:     dag.RootHex(),
		RuleCount:      len(dag.Rules()),
		Rules:          dag.Rules(),
		ExplainedRules: allExplained,
		AllTestsPassed: true,
	}

	if in.RunSelfTests && seedStarter && len(plan.SelfTests) > 0 {
		outcomes := make([]PackSelfTestOutcome, 0, len(plan.SelfTests))
		for _, tc := range plan.SelfTests {
			adj, aErr := s.Adjudicate(ctx, AdjudicateInput{
				Shard:                sh,
				QueryAtom:            tc.QueryAtom,
				ProhibitionQueryAtom: tc.ProhibitionQueryAtom,
				selfTestNoRecord:     true,
			})
			oc := PackSelfTestOutcome{
				Label:     tc.Label,
				QueryAtom: tc.QueryAtom,
				Expected:  tc.ExpectedVerdict,
			}
			if aErr != nil {
				oc.Error = aErr.Error()
				oc.Passed = false
				out.AllTestsPassed = false
			} else {
				oc.Actual = adj.Verdict
				oc.Passed = adj.Verdict == tc.ExpectedVerdict
				oc.ReceiptToken = adj.ReceiptToken
				oc.VerifyURL = adj.VerifyURL
				if !oc.Passed {
					out.AllTestsPassed = false
				}
			}
			outcomes = append(outcomes, oc)
		}
		out.SelfTests = outcomes
	}

	return out, nil
}

// PublishDefaultPackToHub materializes one of the 5 verified default rulebooks with params,
// verifies its golden self-tests + offline .zip integrity, and publishes it to hubURL (/v1/packs).
func (s *Service) PublishDefaultPackToHub(
	ctx context.Context,
	packID string,
	params map[string]string,
	hubURL string,
) (*PublishPackHubResult, error) {
	hubURL = strings.TrimRight(strings.TrimSpace(hubURL), "/")
	if hubURL == "" {
		return nil, errors.New("memory: hubURL is required")
	}
	normID := strings.ToLower(strings.ReplaceAll(strings.TrimSpace(packID), "-", "_"))
	packShard := "pack/" + normID
	applied, err := s.ApplyParameterizedPack(ctx, ApplyPackInput{
		Shard:            packShard,
		PackID:           normID,
		Params:           params,
		Lang:             "en",
		SeedStarterRules: true,
		RunSelfTests:     true,
	})
	if err != nil {
		return nil, err
	}
	if !applied.AllTestsPassed {
		return nil, fmt.Errorf("memory: refusing to publish pack %q because built-in golden self-tests failed", normID)
	}

	packKR, krErr := s.IssueOwnerKeyRing(ctx, packShard, 1, 0, []int{0, 25}, nil)
	if krErr != nil {
		return nil, fmt.Errorf("memory: issue scoped pack KeyRing: %w", krErr)
	}
	zipBytes, man, err := s.ExportLawBookZip(ctx, packShard, packKR)
	if err != nil {
		return nil, fmt.Errorf("memory: export pack zip: %w", err)
	}
	vRes, vErr := verifycore.VerifyLawBookZip(zipBytes, "")
	if vErr != nil || vRes == nil || !vRes.OK {
		return nil, fmt.Errorf("memory: exported pack zip failed offline verification: err=%w res=%+v", vErr, vRes)
	}

	bstoreHash := ""
	if s.objects != nil {
		if h, sErr := s.StoreArtifactInBstore(zipBytes); sErr == nil {
			bstoreHash = h
		}
	}
	pubHex := strings.ToLower(strings.TrimSpace(man.IssuerPub))
	if pubHex == "" && s.port != nil {
		pubHex = strings.ToLower(strings.TrimSpace(s.port.IdentityPubHex()))
	}
	zSum := sha256.Sum256(zipBytes)
	plainLines := make([]string, 0, len(applied.ExplainedRules))
	for _, ex := range applied.ExplainedRules {
		plainLines = append(plainLines, ex.PlainSentence)
	}
	meta := hub.HubRulebookPack{
		ID:              applied.Pack.ID,
		Title:           applied.Pack.Label,
		Summary:         applied.Pack.Summary,
		Category:        applied.Pack.Region,
		Shard:           packShard,
		PublisherPubHex: pubHex,
		SourceSHA256:    applied.Pack.SourceSHA256,
		ABoxRoot:        man.ABoxRoot,
		RulesRoot:       man.RulesRoot,
		PolicyRoot:      man.PolicyRoot,
		BstoreHash:      bstoreHash,
		ZipSHA256:       hex.EncodeToString(zSum[:]),
		PriceSats:       0,
		DefaultParams:   applied.ResolvedParams,
		ExplainedRules:  plainLines,
		PublishedAt:     time.Now().Unix(),
	}
	payload, err := json.Marshal(map[string]any{
		"pack":      meta,
		"zipBase64": base64.StdEncoding.EncodeToString(zipBytes),
	})
	if err != nil {
		return nil, err
	}

	client := s.hubPackHTTPClient(10 * time.Second)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, hubURL+"/v1/packs", bytes.NewReader(payload))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("memory: publish pack to %s: %w", hubURL, err)
	}
	defer resp.Body.Close()
	rawResp, _ := io.ReadAll(io.LimitReader(resp.Body, 256<<10))
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("memory: hub %s rejected pack %q (HTTP %d): %s", hubURL, normID, resp.StatusCode, strings.TrimSpace(string(rawResp)))
	}

	return &PublishPackHubResult{
		Pack:      meta,
		HubURL:    hubURL,
		ZipBytes:  len(zipBytes),
		Verified:  true,
		SelfTests: len(applied.SelfTests),
	}, nil
}

// FetchHubPackCatalog queries configured Hubs (GET /v1/packs) with short fail-soft timeouts.
// Clients never trust Hub metadata blindly: InstallPackFromHub verifies the signed .zip offline.
func (s *Service) FetchHubPackCatalog(ctx context.Context, hubURLs []string) []CatalogPackItem {
	client := s.hubPackHTTPClient(4 * time.Second)
	seen := make(map[string]bool)
	var out []CatalogPackItem
	for _, rawHub := range hubURLs {
		u := strings.TrimRight(strings.TrimSpace(rawHub), "/")
		if u == "" {
			continue
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, u+"/v1/packs", nil)
		if err != nil {
			continue
		}
		resp, err := client.Do(req)
		if err != nil {
			continue
		}
		var body struct {
			OK    bool                  `json:"ok"`
			Packs []hub.HubRulebookPack `json:"packs"`
		}
		decErr := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&body)
		_ = resp.Body.Close()
		if resp.StatusCode != http.StatusOK || decErr != nil {
			continue
		}
		for _, hp := range body.Packs {
			if hp.ID == "" || seen[hp.ID] {
				continue
			}
			seen[hp.ID] = true
			spec, _ := ilangpack.GetPack(hp.ID)
			var base ilangpack.PackSpec
			if spec != nil {
				base = *spec
			} else {
				base = ilangpack.PackSpec{
					ID:           hp.ID,
					Label:        hp.Title,
					Region:       hp.Category,
					Summary:      hp.Summary,
					SourceSHA256: hp.SourceSHA256,
				}
			}
			out = append(out, CatalogPackItem{
				PackSpec:        base,
				Source:          "hub",
				HubURL:          u,
				PublisherPubHex: hp.PublisherPubHex,
				ZipSHA256:       hp.ZipSHA256,
				PriceSats:       hp.PriceSats,
				DefaultParams:   hp.DefaultParams,
				PublishedAt:     hp.PublishedAt,
			})
		}
	}
	return out
}

// InstallPackFromHub downloads a signed Rulebook pack .zip from hubURL, checks its SHA-256
// and full offline cryptographic proofs (fail-closed via ImportLawBookZip), and imports it into targetShard.
func (s *Service) InstallPackFromHub(ctx context.Context, hubURL, packID, targetShard string) (*LawBookImportResult, error) {
	u := strings.TrimRight(strings.TrimSpace(hubURL), "/")
	id := strings.ToLower(strings.TrimSpace(packID))
	if u == "" || id == "" {
		return nil, errors.New("memory: hubUrl and packId are required")
	}
	client := s.hubPackHTTPClient(10 * time.Second)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u+"/v1/packs/"+id, nil)
	if err != nil {
		return nil, err
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("memory: fetch pack %q from %s: %w", id, u, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		raw, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		return nil, fmt.Errorf("memory: hub %s returned HTTP %d for pack %q: %s", u, resp.StatusCode, id, strings.TrimSpace(string(raw)))
	}
	var body struct {
		OK        bool                `json:"ok"`
		Pack      hub.HubRulebookPack `json:"pack"`
		ZipBase64 string              `json:"zipBase64"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 8<<20)).Decode(&body); err != nil {
		return nil, fmt.Errorf("memory: decode hub pack response: %w", err)
	}
	if strings.TrimSpace(body.ZipBase64) == "" {
		return nil, fmt.Errorf("memory: hub pack %q requires paid unlock or has no downloadable zip", id)
	}
	zipBytes, err := base64.StdEncoding.DecodeString(strings.TrimSpace(body.ZipBase64))
	if err != nil {
		return nil, fmt.Errorf("memory: decode hub pack zipBase64: %w", err)
	}
	sum := sha256.Sum256(zipBytes)
	gotHex := hex.EncodeToString(sum[:])
	if body.Pack.ZipSHA256 != "" && !strings.EqualFold(body.Pack.ZipSHA256, gotHex) {
		return nil, fmt.Errorf("memory: hub pack %q zipSha256 mismatch (tampered hub payload)", id)
	}
	sh := strings.TrimSpace(targetShard)
	if sh == "" {
		sh = body.Pack.Shard
	}
	if sh == "" {
		sh = "pack/" + id
	}
	return s.ImportLawBookZip(ctx, sh, zipBytes, body.Pack.PublisherPubHex)
}

func (s *Service) hubPackHTTPClient(timeout time.Duration) *http.Client {
	netName := "main"
	if s != nil && s.port != nil && strings.TrimSpace(s.port.Network()) != "" {
		netName = s.port.Network()
	}
	if strings.TrimSpace(os.Getenv("NEKTAR_ALLOW_LOCAL_OFFER_TEST")) == "1" {
		netName = "memory"
	}
	return core.SafeHTTPClientForNetwork(netName, timeout)
}
