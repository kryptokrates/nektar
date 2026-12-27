package judge

import (
	"context"
	"strings"

	"github.com/kryptokrates/nektar-core/protocol"
	"github.com/kryptokrates/nektar/internal/ilangpack"
	"github.com/kryptokrates/nektar/internal/render"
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

// CatalogPackItem describes one of Nektar's canonical verified built-in rule packs and its installation status.
type CatalogPackItem struct {
	ilangpack.PackSpec
	Installed bool   `json:"installed"`
	Source    string `json:"source"`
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
