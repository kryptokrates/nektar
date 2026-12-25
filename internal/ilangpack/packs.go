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
// together with its deterministically compiled Mangle PolicyDAG and L0 Rules clauses.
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
		label:                "Notes Only",
		region:               "Default-Deny · .md",
		summary:              "Denies everything by default. Lets AI read and edit your .md notes and search — blocks commands, deletes, and secret files.",
		requireSettledSPV:    false,
		minKeyEpoch:          1,
		requireQuorum:        false,
		maxExternalClearance: 50,
	},
	{
		id:                   "web_chat_shield",
		file:                 "packs/web_chat_shield.ilang",
		label:                "Read-Only Research",
		region:               "Default-Deny · Read only",
		jurisdiction:         "WEB_CHAT_SHIELD",
		summary:              "Denies all edits, deletes, and commands. Lets AI read Public and Working Memory .md notes while browsing the web or chatting.",
		requireSettledSPV:    false,
		minKeyEpoch:          1,
		requireQuorum:        false,
		maxExternalClearance: 25,
	},
	{
		id:                   "overnight_autopilot",
		file:                 "packs/overnight_autopilot.ilang",
		label:                "Safe Drafts",
		region:               "Default-Deny · Drafts only",
		jurisdiction:         "OVERNIGHT_AUTOPILOT",
		summary:              "For unattended runs. Denies everything except saving new .md draft notes — never deletes files, runs scripts, or changes settings.",
		requireSettledSPV:    true,
		minKeyEpoch:          2,
		requireQuorum:        false,
		maxExternalClearance: 25,
	},
	{
		id:                   "wallet_spend_guard",
		file:                 "packs/wallet_spend_guard.ilang",
		label:                "Keys & Vault Locked",
		region:               "Default-Deny · Ask first",
		jurisdiction:         "WALLET_SPEND_GUARD",
		summary:              "Denies all access to API keys, recovery phrases, and wallet files. Any sensitive action stops and asks you first.",
		requireSettledSPV:    true,
		minKeyEpoch:          2,
		requireQuorum:        true,
		maxExternalClearance: 25,
	},
}

// CompileAndValidate lowers an iLang v5.0 source document into Mangle atoms, Rules, and PolicyDAG clauses,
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
			return nil, fmt.Errorf("ilangpack: compiled Rules failed stratification: %w", err)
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

// GetPack returns a single compiled canonical .ilang rule pack by ID
// ("soul_baseline", "overnight_autopilot", "web_chat_shield", "wallet_spend_guard").
func GetPack(id string) (*PackSpec, error) {
	normID := strings.ToLower(strings.ReplaceAll(strings.TrimSpace(id), "-", "_"))
	for _, desc := range canonicalPackOrder {
		if desc.id == normID {
			return loadPackDescriptor(desc)
		}
	}
	return nil, fmt.Errorf("ilangpack: unknown rule pack %q (expected soul_baseline, overnight_autopilot, web_chat_shield, or wallet_spend_guard)", id)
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
