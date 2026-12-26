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

	"github.com/kryptokrates/nektar-core/hub"
	"github.com/kryptokrates/nektar-core/protocol"
	"github.com/kryptokrates/nektar-core/sysutil"
	"github.com/kryptokrates/nektar/internal/ilangpack"
	"github.com/kryptokrates/nektar/internal/render"
	"github.com/kryptokrates/nektar/internal/verifycore"
)

// ApplyPackInput installs one of the 5 canonical verified default rule packs with optional
// simple user parameters (e.g. spending limit, currency, agent ID) and runs its built-in golden self-tests.
type ApplyPackInput struct {
	Shard            string            `json:"shard,omitempty"`
	PackID           string            `json:"packId"`
	Params           map[string]string `json:"params,omitempty"`
	Lang             string            `json:"lang,omitempty"`
	SeedStarterRules bool              `json:"seedStarterRules,omitempty"`
	RunSelfTests     bool              `json:"runSelfTests,omitempty"`
}

// PackSelfTestOutcome records one executed golden verification scenario on the newly installed Rules.
type PackSelfTestOutcome struct {
	Label        string                       `json:"label"`
	QueryAtom    string                       `json:"queryAtom"`
	Expected     protocol.AdjudicationVerdict `json:"expected"`
	Actual       protocol.AdjudicationVerdict `json:"actual"`
	Passed       bool                         `json:"passed"`
	ReceiptToken string                       `json:"receiptToken,omitempty"`
	VerifyURL    string                       `json:"verifyUrl,omitempty"`
	Error        string                       `json:"error,omitempty"`
}

// ApplyPackResult summarizes a parameterized pack installation, explanations, and golden self-tests.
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

// CatalogPackItem unifies Hub-hosted signed rule packs with Nektar's 5 canonical verified defaults.
type CatalogPackItem struct {
	ilangpack.PackSpec
	Installed       bool              `json:"installed"`
	Source          string            `json:"source"`
	HubURL          string            `json:"hubUrl,omitempty"`
	PublisherPubHex string            `json:"publisherPubHex,omitempty"`
	BstoreHash      string            `json:"bstoreHash,omitempty"`
	ZipSHA256       string            `json:"zipSha256,omitempty"`
	PriceSats       uint64            `json:"priceSats,omitempty"`
	DefaultParams   map[string]string `json:"defaultParams,omitempty"`
	PublishedAt     int64             `json:"publishedAt,omitempty"`
}

// PublishPackHubResult records a signed default rule pack published to a Nektar Hub.
type PublishPackHubResult struct {
	Pack      hub.HubRulebookPack `json:"pack"`
	HubURL    string              `json:"hubUrl"`
	ZipBytes  int                 `json:"zipBytes"`
	Verified  bool                `json:"verified"`
	SelfTests int                 `json:"selfTestsPassed"`
}

// ApplyParameterizedPack installs a canonical pack with validated user parameters, commits its L0/L25
// starter facts & rules into shard, runs its golden verification suite, and returns plain-language explanations.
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
			if _, err = s.AssertFact(ctx, AssertFactInput{Shard: sh, Tier: 25, Domain: "general", Atoms: plan.StarterFacts, Annotation: pack.Label + " verified default parameters"}); err != nil {
				return nil, err
			}
		}
		for _, pair := range []struct {
			tier  int
			rules []string
		}{{0, plan.StarterRulesL0}, {25, plan.StarterRulesL25}} {
			if len(pair.rules) > 0 && !s.HasAllShardRulesAtTier(ctx, sh, pair.tier, pair.rules) {
				if _, err = s.CommitRules(ctx, CommitRulesInput{Shard: sh, Tier: pair.tier, Domain: "general", Rules: pair.rules}); err != nil {
					return nil, err
				}
			}
		}
	}

	allExplained := append(append([]render.RuleExplanation(nil), plan.ExplainedL0...), plan.ExplainedL25...)
	out := &ApplyPackResult{
		Shard: sh, Pack: *pack, ResolvedParams: plan.ResolvedParams,
		PolicyRoot: dag.RootHex(), RuleCount: len(dag.Rules()), Rules: dag.Rules(),
		ExplainedRules: allExplained, AllTestsPassed: true,
	}
	if in.RunSelfTests && seedStarter && len(plan.SelfTests) > 0 {
		for _, tc := range plan.SelfTests {
			adj, aErr := s.Adjudicate(ctx, AdjudicateInput{Shard: sh, QueryAtom: tc.QueryAtom, ProhibitionQueryAtom: tc.ProhibitionQueryAtom, selfTestNoRecord: true})
			oc := PackSelfTestOutcome{Label: tc.Label, QueryAtom: tc.QueryAtom, Expected: tc.ExpectedVerdict}
			if aErr != nil {
				oc.Error = aErr.Error()
				out.AllTestsPassed = false
			} else {
				oc.Actual, oc.Passed, oc.ReceiptToken, oc.VerifyURL = adj.Verdict, adj.Verdict == tc.ExpectedVerdict, adj.ReceiptToken, adj.VerifyURL
				if !oc.Passed {
					out.AllTestsPassed = false
				}
			}
			out.SelfTests = append(out.SelfTests, oc)
		}
	}
	return out, nil
}

// PublishDefaultPackToHub materializes one of the 5 verified default rule packs, runs golden self-tests,
// stores the `nektar-lawbook/json` artifact in `bstore`, and publishes it to `hubURL` (`/v1/packs`).
func (s *Service) PublishDefaultPackToHub(ctx context.Context, packID string, params map[string]string, hubURL string) (*PublishPackHubResult, error) {
	hubURL = strings.TrimRight(strings.TrimSpace(hubURL), "/")
	if hubURL == "" {
		return nil, errors.New("memory: hubURL is required")
	}
	normID := strings.ToLower(strings.ReplaceAll(strings.TrimSpace(packID), "-", "_"))
	packShard := "pack/" + normID
	applied, err := s.ApplyParameterizedPack(ctx, ApplyPackInput{Shard: packShard, PackID: normID, Params: params, Lang: "en", SeedStarterRules: true, RunSelfTests: true})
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
	packBytes, man, err := s.ExportLawBookJSON(ctx, packShard, packKR)
	if err != nil {
		return nil, fmt.Errorf("memory: export pack json: %w", err)
	}
	if vRes, vErr := verifycore.VerifyLawBookJSON(packBytes, ""); vErr != nil || vRes == nil || !vRes.OK {
		return nil, fmt.Errorf("memory: exported pack json failed offline verification: err=%w res=%+v", vErr, vRes)
	}
	var bstoreHash string
	if s.objects != nil {
		bstoreHash, _ = s.StoreArtifactInBstore(packBytes)
	}
	pubHex := strings.ToLower(strings.TrimSpace(man.IssuerPub))
	if pubHex == "" && s.port != nil {
		pubHex = strings.ToLower(strings.TrimSpace(s.port.IdentityPubHex()))
	}
	pSum := sha256.Sum256(packBytes)
	plainLines := make([]string, 0, len(applied.ExplainedRules))
	for _, ex := range applied.ExplainedRules {
		plainLines = append(plainLines, ex.PlainSentence)
	}
	shaHex := hex.EncodeToString(pSum[:])
	if bstoreHash == "" {
		bstoreHash = shaHex
	}
	meta := hub.HubRulebookPack{
		ID: applied.Pack.ID, Title: applied.Pack.Label, Summary: applied.Pack.Summary,
		Category: applied.Pack.Region, Shard: packShard, PublisherPubHex: pubHex,
		SourceSHA256: applied.Pack.SourceSHA256, ABoxRoot: man.ABoxRoot, RulesRoot: man.RulesRoot,
		PolicyRoot: man.PolicyRoot, BstoreHash: bstoreHash, ZipSHA256: shaHex,
		DefaultParams: applied.ResolvedParams, ExplainedRules: plainLines, PublishedAt: time.Now().Unix(),
	}
	encB64 := base64.StdEncoding.EncodeToString(packBytes)
	payload, err := json.Marshal(map[string]any{"pack": meta, "snapshotBase64": encB64, "zipBase64": encB64})
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, hubURL+"/v1/packs", bytes.NewReader(payload))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := s.hubPackHTTPClient(10 * time.Second).Do(req)
	if err != nil {
		return nil, fmt.Errorf("memory: publish pack to %s: %w", hubURL, err)
	}
	defer resp.Body.Close()
	rawResp, _ := io.ReadAll(io.LimitReader(resp.Body, 256<<10))
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("memory: hub %s rejected pack %q (HTTP %d): %s", hubURL, normID, resp.StatusCode, strings.TrimSpace(string(rawResp)))
	}
	return &PublishPackHubResult{Pack: meta, HubURL: hubURL, ZipBytes: len(packBytes), Verified: true, SelfTests: len(applied.SelfTests)}, nil
}

// FetchHubPackCatalog queries configured Hubs (GET /v1/packs) with short fail-soft timeouts.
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
			base := ilangpack.PackSpec{ID: hp.ID, Label: hp.Title, Region: hp.Category, Summary: hp.Summary, SourceSHA256: hp.SourceSHA256}
			if spec, _ := ilangpack.GetPack(hp.ID); spec != nil {
				base = *spec
			}
			out = append(out, CatalogPackItem{
				PackSpec: base, Source: "hub", HubURL: u, PublisherPubHex: hp.PublisherPubHex,
				BstoreHash: hp.BstoreHash, ZipSHA256: hp.ZipSHA256, PriceSats: hp.PriceSats,
				DefaultParams: hp.DefaultParams, PublishedAt: hp.PublishedAt,
			})
		}
	}
	return out
}

// InstallPackFromHub downloads a signed `nektar-lawbook/json` pack from `hubURL` (preferring `snapshotBase64` /
// `bstore` manifest hash over legacy `zipBase64`), checks SHA-256 + offline proofs, and imports it into `targetShard`.
func (s *Service) InstallPackFromHub(ctx context.Context, hubURL, packID, targetShard string) (*LawBookImportResult, error) {
	u, id := strings.TrimRight(strings.TrimSpace(hubURL), "/"), strings.ToLower(strings.TrimSpace(packID))
	if u == "" || id == "" {
		return nil, errors.New("memory: hubUrl and packId are required")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u+"/v1/packs/"+id, nil)
	if err != nil {
		return nil, err
	}
	resp, err := s.hubPackHTTPClient(10 * time.Second).Do(req)
	if err != nil {
		return nil, fmt.Errorf("memory: fetch pack %q from %s: %w", id, u, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		raw, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		return nil, fmt.Errorf("memory: hub %s returned HTTP %d for pack %q: %s", u, resp.StatusCode, id, strings.TrimSpace(string(rawRespStr(raw))))
	}
	var body struct {
		Pack           hub.HubRulebookPack `json:"pack"`
		SnapshotBase64 string              `json:"snapshotBase64"`
		ZipBase64      string              `json:"zipBase64"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 8<<20)).Decode(&body); err != nil {
		return nil, fmt.Errorf("memory: decode hub pack response: %w", err)
	}
	rawB64 := strings.TrimSpace(body.SnapshotBase64)
	if rawB64 == "" {
		rawB64 = strings.TrimSpace(body.ZipBase64)
	}
	if rawB64 == "" {
		return nil, fmt.Errorf("memory: hub pack %q has no downloadable snapshot", id)
	}
	snapBytes, err := base64.StdEncoding.DecodeString(rawB64)
	if err != nil {
		return nil, fmt.Errorf("memory: decode hub pack snapshot: %w", err)
	}
	sum := sha256.Sum256(snapBytes)
	gotHex := hex.EncodeToString(sum[:])
	if body.Pack.ZipSHA256 != "" && !strings.EqualFold(body.Pack.ZipSHA256, gotHex) {
		return nil, fmt.Errorf("memory: hub pack %q sha256 mismatch (tampered hub payload)", id)
	}
	sh := strings.TrimSpace(targetShard)
	if sh == "" {
		sh = body.Pack.Shard
	}
	if sh == "" {
		sh = "pack/" + id
	}
	return s.ImportLawBookJSON(ctx, sh, snapBytes, body.Pack.PublisherPubHex)
}

func rawRespStr(b []byte) string { return string(b) }

func (s *Service) hubPackHTTPClient(timeout time.Duration) *http.Client {
	netName := "main"
	if s != nil && s.port != nil && strings.TrimSpace(s.port.Network()) != "" {
		netName = s.port.Network()
	}
	if strings.TrimSpace(os.Getenv("NEKTAR_ALLOW_LOCAL_OFFER_TEST")) == "1" {
		netName = "memory"
	}
	return sysutil.SafeHTTPClientForNetwork(netName, timeout)
}
