package ilangpack

import (
	"embed"
	"fmt"
	"strings"

	"codeberg.org/TauCeti/mangle-go/parse"

	"github.com/kryptokrates/nektar-core/ilangcore"
	"github.com/kryptokrates/nektar/internal/policy"
	"github.com/kryptokrates/nektar/internal/reasoning"
)

//go:embed packs/*.ilang
var embeddedPacksFS embed.FS

// PackSpec describes an embedded canonical .ilang compliance & safety policy module
// together with its deterministically compiled Mangle PolicyDAG and L0 Law Book clauses.
type PackSpec struct {
	ID                   string   `json:"id"`
	Label                string   `json:"label"`
	Region               string   `json:"region"`
	Jurisdiction         string   `json:"jurisdiction,omitempty"`
	Summary              string   `json:"summary"`
	RequireSettledSPV    bool     `json:"requireSettledSpv"`
	MinKeyEpoch          int      `json:"minKeyEpoch"`
	RequireQuorum        bool     `json:"requireQuorum"`
	MaxExternalClearance int      `json:"maxExternalClearance"`
	ILangSource          string   `json:"ilangSource"`
	SourceSHA256         string   `json:"sourceSha256"`
	PolicyDAGRules       []string `json:"policyDagRules"`
	LawBookRulesL0       []string `json:"lawBookRulesL0,omitempty"`
}

type packDescriptor struct {
	id                   string
	file                 string
	label                string
	region               string
	jurisdiction         string
	summary              string
	requireSettledSPV    bool
	minKeyEpoch          int
	requireQuorum        bool
	maxExternalClearance int
}

var canonicalPackOrder = []packDescriptor{
	{
		id:                   "soul_baseline",
		file:                 "packs/soul_baseline.ilang",
		label:                "SOUL Baseline (iLang v5.0)",
		region:               "Global Glass Wall",
		summary:              "L0 hard stops on M7/M8 survival judgments, destructive rm -rf / force-push verbs, dotenv writes, and credential/hook self-access.",
		requireSettledSPV:    false,
		minKeyEpoch:          1,
		requireQuorum:        false,
		maxExternalClearance: 50,
	},
	{
		id:                   "eu_gdpr",
		file:                 "packs/eu_gdpr.ilang",
		label:                "EU-GDPR",
		region:               "European Union",
		jurisdiction:         "EU_GDPR",
		summary:              "Enforces settled SPV proofs, KeyRing epoch >= 2, and external disclosure ceiling <= L25 under active_jurisdiction(\"EU_GDPR\").",
		requireSettledSPV:    true,
		minKeyEpoch:          2,
		requireQuorum:        false,
		maxExternalClearance: 25,
	},
	{
		id:                   "ch_finma",
		file:                 "packs/ch_finma.ilang",
		label:                "CH-FINMA",
		region:               "Switzerland",
		jurisdiction:         "CH_FINMA",
		summary:              "Enforces settled on-chain SPV, KeyRing epoch >= 3, quorum signature verification, and external disclosure ceiling <= L25.",
		requireSettledSPV:    true,
		minKeyEpoch:          3,
		requireQuorum:        true,
		maxExternalClearance: 25,
	},
	{
		id:                   "us_soc2",
		file:                 "packs/us_soc2.ilang",
		label:                "US-SOC2",
		region:               "United States",
		jurisdiction:         "US_SOC2",
		summary:              "Enforces settled SPV anchors, KeyRing epoch >= 2, and external disclosure ceiling <= L50 under active_jurisdiction(\"US_SOC2\").",
		requireSettledSPV:    true,
		minKeyEpoch:          2,
		requireQuorum:        false,
		maxExternalClearance: 50,
	},
	{
		id:                   "community_md_pool",
		file:                 "packs/community_md_pool.ilang",
		label:                "Community MD Pool (Anti-Poisoning)",
		region:               "Bitcoin Community Pool",
		jurisdiction:         "COMMUNITY_MD_POOL",
		summary:              "Anti-poisoning guardrails for micropayment-scored .md knowledge pools: requires settled SPV & multi-payer quorum, caps pool clearance at <= L25, and blocks writes to soul/ or handoff/CURRENT.md.",
		requireSettledSPV:    true,
		minKeyEpoch:          1,
		requireQuorum:        true,
		maxExternalClearance: 25,
	},
}

// CompileAndValidate lowers an iLang v5.0 source document into Mangle atoms, Law Book rules, and PolicyDAG clauses,
// and immediately validates every emitted clause through mangle-go's parser, determinism check, and stratification solver.
func CompileAndValidate(src string, opts ilangcore.CompileOptions) (*ilangcore.CompiledUnit, error) {
	unit, err := ilangcore.CompileILangUnit(src, opts)
	if err != nil {
		return nil, err
	}

	for _, atom := range unit.AllGroundAtoms() {
		if _, ok := reasoning.ParseGroundFact(atom); !ok {
			return nil, fmt.Errorf("ilangpack: compiled non-ground or invalid Mangle atom %q", atom)
		}
	}

	allLBRules := unit.AllLawBookRules()
	if len(allLBRules) > 0 {
		for _, r := range allLBRules {
			u, pErr := parse.Unit(strings.NewReader(r + "\n"))
			if pErr != nil || (len(u.Clauses) == 0 && len(u.Decls) == 0) {
				return nil, fmt.Errorf("ilangpack: compiled invalid Mangle rule %q: %w", r, pErr)
			}
			if dErr := reasoning.ValidateDeterministicMangleUnit(u); dErr != nil {
				return nil, fmt.Errorf("ilangpack: %w", dErr)
			}
		}
		if err := reasoning.ValidateLatticeMonotonicity(1, nil, unit.LawBookRulesTier); err != nil {
			return nil, fmt.Errorf("ilangpack: tiered rule violated prohibition monotonicity: %w", err)
		}
		if _, err := reasoning.CompileTieredRulesDAG(map[int][]string{
			0: unit.LawBookRulesL0,
			1: unit.LawBookRulesTier,
		}); err != nil {
			return nil, fmt.Errorf("ilangpack: compiled Law Book rules failed stratification: %w", err)
		}
	}

	if len(unit.PolicyDAGRules) > 0 {
		merged := append([]string(nil), policy.DefaultPolicyDAGRules...)
		merged = append(merged, unit.PolicyDAGRules...)
		dag, cErr := policy.CompilePolicyDAG(merged)
		if cErr != nil {
			return nil, fmt.Errorf("ilangpack: compiled PolicyDAG clauses failed Mangle validation: %w", cErr)
		}
		if lErr := policy.ProvePolicyDAGLevelIsolation(dag); lErr != nil {
			return nil, fmt.Errorf("ilangpack: compiled PolicyDAG violated level isolation: %w", lErr)
		}
	}
	return unit, nil
}

// ListPacks compiles and returns all canonical embedded .ilang compliance & safety modules.
func ListPacks() ([]PackSpec, error) {
	out := make([]PackSpec, 0, len(canonicalPackOrder))
	for _, desc := range canonicalPackOrder {
		p, err := loadPackDescriptor(desc)
		if err != nil {
			return nil, err
		}
		out = append(out, *p)
	}
	return out, nil
}

// GetPack returns a single compiled canonical .ilang compliance pack by ID (e.g. "soul_baseline", "eu_gdpr", "ch_finma", "us_soc2", "community_md_pool").
func GetPack(id string) (*PackSpec, error) {
	normID := strings.ToLower(strings.ReplaceAll(strings.TrimSpace(id), "-", "_"))
	for _, desc := range canonicalPackOrder {
		if desc.id == normID {
			return loadPackDescriptor(desc)
		}
	}
	return nil, fmt.Errorf("ilangpack: unknown compliance pack %q (expected soul_baseline, eu_gdpr, ch_finma, us_soc2, or community_md_pool)", id)
}

func loadPackDescriptor(desc packDescriptor) (*PackSpec, error) {
	raw, err := embeddedPacksFS.ReadFile(desc.file)
	if err != nil {
		return nil, fmt.Errorf("ilangpack: read %s: %w", desc.file, err)
	}
	src := string(raw)
	unit, err := CompileAndValidate(src, ilangcore.CompileOptions{
		EmitLegacyToolAliases: true,
	})
	if err != nil {
		return nil, fmt.Errorf("ilangpack: compile %s: %w", desc.file, err)
	}
	return &PackSpec{
		ID:                   desc.id,
		Label:                desc.label,
		Region:               desc.region,
		Jurisdiction:         desc.jurisdiction,
		Summary:              desc.summary,
		RequireSettledSPV:    desc.requireSettledSPV,
		MinKeyEpoch:          desc.minKeyEpoch,
		RequireQuorum:        desc.requireQuorum,
		MaxExternalClearance: desc.maxExternalClearance,
		ILangSource:          src,
		SourceSHA256:         unit.SourceSHA256,
		PolicyDAGRules:       unit.PolicyDAGRules,
		LawBookRulesL0:       unit.LawBookRulesL0,
	}, nil
}
