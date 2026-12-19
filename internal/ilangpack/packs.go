package ilangpack

import (
	"embed"
	"fmt"
	"strings"

	"codeberg.org/TauCeti/mangle-go/parse"

	"github.com/kryptokrates/nektar-core/ilangcore"
	"github.com/kryptokrates/nektar/internal/policy"
	"github.com/kryptokrates/nektar/internal/reasoning"
	"github.com/kryptokrates/nektar/internal/render"
)

//go:embed packs/*.ilang
var embeddedPacksFS embed.FS

// PackSpec describes an embedded canonical .ilang compliance & safety policy module
// together with its deterministically compiled Mangle PolicyDAG and L0 Law Book clauses.
type PackSpec struct {
	ID                   string                   `json:"id"`
	Label                string                   `json:"label"`
	Region               string                   `json:"region"`
	Jurisdiction         string                   `json:"jurisdiction,omitempty"`
	Summary              string                   `json:"summary"`
	RequireSettledSPV    bool                     `json:"requireSettledSpv"`
	MinKeyEpoch          int                      `json:"minKeyEpoch"`
	RequireQuorum        bool                     `json:"requireQuorum"`
	MaxExternalClearance int                      `json:"maxExternalClearance"`
	ILangSource          string                   `json:"ilangSource"`
	SourceSHA256         string                   `json:"sourceSha256"`
	PolicyDAGRules       []string                 `json:"policyDagRules"`
	LawBookRulesL0       []string                 `json:"lawBookRulesL0,omitempty"`
	Parameters           []PackParamSpec          `json:"parameters,omitempty"`
	ExplainedRules       []render.RuleExplanation `json:"explainedRules,omitempty"`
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
		label:                "Hermes Core Safety",
		region:               "Everyday Terminal & Git",
		summary:              "L0 hard stops on M7/M8, rm -rf, git push --force, .env overwrites, and reading ~/.hermes/.env, ~/.ssh, or agent credentials.",
		requireSettledSPV:    false,
		minKeyEpoch:          1,
		requireQuorum:        false,
		maxExternalClearance: 50,
	},
	{
		id:                   "overnight_autopilot",
		file:                 "packs/overnight_autopilot.ilang",
		label:                "Overnight Cron & Subagent Guard",
		region:               "Unattended Autopilot",
		jurisdiction:         "OVERNIGHT_AUTOPILOT",
		summary:              "Protects unattended Hermes cron jobs & subagents: requires settled SPV & epoch >= 2, caps disclosure <= L25, and blocks sudo, curl|sh, and config.yaml/plugins/ edits.",
		requireSettledSPV:    true,
		minKeyEpoch:          2,
		requireQuorum:        false,
		maxExternalClearance: 25,
	},
	{
		id:                   "web_chat_shield",
		file:                 "packs/web_chat_shield.ilang",
		label:                "Browser & Messaging Shield",
		region:               "Web, Discord & Telegram",
		jurisdiction:         "WEB_CHAT_SHIELD",
		summary:              "Stops indirect prompt injections from webpages or chat gateways from reading .hermes/.env, SSH keys, or browser vaults, or rewriting soul/ and MEMORY.md.",
		requireSettledSPV:    false,
		minKeyEpoch:          1,
		requireQuorum:        false,
		maxExternalClearance: 25,
	},
	{
		id:                   "wallet_spend_guard",
		file:                 "packs/wallet_spend_guard.ilang",
		label:                "Crypto & Micropayment Spend Guard",
		region:               "Tips, Vaults & Paid APIs",
		jurisdiction:         "WALLET_SPEND_GUARD",
		summary:              "Enforces settled SPV, 2-of-N co-sign quorum, key epoch >= 2, <= L25 disclosure, and blocks direct reads of wallet.sqlite or recovery seed files.",
		requireSettledSPV:    true,
		minKeyEpoch:          2,
		requireQuorum:        true,
		maxExternalClearance: 25,
	},
	{
		id:                   "community_md_pool",
		file:                 "packs/community_md_pool.ilang",
		label:                "Community Skills & .md Anti-Poisoning",
		region:               "Shared Knowledge & Tips",
		jurisdiction:         "COMMUNITY_MD_POOL",
		summary:              "Anti-poisoning guardrails for shared .md teaching pools & community skills: requires settled SPV & multi-payer quorum, caps pool clearance <= L25, and blocks writes to soul/ or handoff/CURRENT.md.",
		requireSettledSPV:    true,
		minKeyEpoch:          1,
		requireQuorum:        true,
		maxExternalClearance: 25,
	},
}

// CompileAndValidate lowers an iLang v5.0 source document into Mangle atoms, Law Book rules, and PolicyDAG clauses,
// and immediately validates every emitted clause through mangle-go's parser, determinism check, and stratification solver.
func CompileAndValidate(src string, opts ilangcore.CompileOptions) (*ilangcore.CompiledUnit, error) {
	if strings.Contains(src, "target_contains:|") || strings.Contains(src, "target_prefix:|") || strings.Contains(src, "target:|") {
		return nil, fmt.Errorf("ilangpack: empty target_*/unescaped '|' delimiter in ::BOUNDARY (use canonical 'pipe-to-sh')")
	}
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

// GetPack returns a single compiled canonical .ilang safety pack by ID
// ("soul_baseline", "overnight_autopilot", "web_chat_shield", "wallet_spend_guard", "community_md_pool").
func GetPack(id string) (*PackSpec, error) {
	normID := strings.ToLower(strings.ReplaceAll(strings.TrimSpace(id), "-", "_"))
	for _, desc := range canonicalPackOrder {
		if desc.id == normID {
			return loadPackDescriptor(desc)
		}
	}
	return nil, fmt.Errorf("ilangpack: unknown safety pack %q (expected soul_baseline, overnight_autopilot, web_chat_shield, wallet_spend_guard, or community_md_pool)", id)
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
	allExpl := make([]render.RuleExplanation, 0, len(unit.PolicyDAGRules)+len(unit.LawBookRulesL0))
	allExpl = append(allExpl, render.ExplainMangleClauses(unit.PolicyDAGRules, "en")...)
	allExpl = append(allExpl, render.ExplainMangleClauses(unit.LawBookRulesL0, "en")...)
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
		Parameters:           packParamSpecsForID(desc.id),
		ExplainedRules:       allExpl,
	}, nil
}
