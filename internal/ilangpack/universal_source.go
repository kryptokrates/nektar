package ilangpack

import (
	"encoding/json"
	"fmt"
	"strconv"
	"strings"

	"codeberg.org/TauCeti/mangle-go/parse"

	"github.com/kryptokrates/nektar/internal/reasoning"
)

// UniversalSourceMeta captures header directives persisted inside compiled universal rule source.
type UniversalSourceMeta struct {
	Version          string
	Effect           string
	Zone             string
	RequiresApproval bool
	Spec             *UniversalRuleSpec
}

// ParseUniversalRuleSource extracts # @universal_rule:v2 metadata and LawBook Mangle clauses.
func ParseUniversalRuleSource(src string) (UniversalSourceMeta, []string, bool) {
	meta, lawClauses, _, ok := ParseUniversalRuleSourceWithPolicy(src)
	return meta, lawClauses, ok
}

// ParseUniversalRuleSourceWithPolicy splits # @universal_rule:v2 source into LawBook clauses and optional PolicyDAG clauses.
func ParseUniversalRuleSourceWithPolicy(src string) (UniversalSourceMeta, []string, []string, bool) {
	var meta UniversalSourceMeta
	var clauses, polClauses []string
	for line := range strings.SplitSeq(src, "\n") {
		trim := strings.TrimSpace(line)
		if trim == "" {
			continue
		}
		if after, ok := strings.CutPrefix(trim, "# @universal_rule:"); ok {
			meta.Version = UniversalRuleVersion
			for seg := range strings.SplitSeq(after, "|") {
				k, v, has := strings.Cut(strings.TrimSpace(seg), ":")
				if !has {
					meta.Version = strings.TrimSpace(seg)
					continue
				}
				switch strings.ToLower(strings.TrimSpace(k)) {
				case "effect":
					meta.Effect = strings.ToLower(strings.TrimSpace(v))
				case "zone":
					meta.Zone = UniversalRuleZoneName(v)
				}
			}
			continue
		}
		if after, ok := strings.CutPrefix(trim, "# @policy_dag:"); ok {
			if p := strings.TrimSpace(after); p != "" {
				polClauses = append(polClauses, p)
			}
			continue
		}
		if after, ok := strings.CutPrefix(trim, "# @universal_spec_json:"); ok {
			var parsed UniversalRuleSpec
			if json.Unmarshal([]byte(strings.TrimSpace(after)), &parsed) == nil {
				if norm, _, vErr := ValidateUniversalRuleSpec(parsed); vErr == nil && norm.IsRule {
					meta.Spec = &norm
				}
			}
			continue
		}
		if strings.HasPrefix(trim, "# @requires_approval:") {
			meta.RequiresApproval = strings.EqualFold(strings.TrimSpace(strings.TrimPrefix(trim, "# @requires_approval:")), "true")
			continue
		}
		if strings.HasPrefix(trim, "#") || strings.HasPrefix(trim, "%") || strings.HasPrefix(trim, "::ILANG::") {
			continue
		}
		clauses = append(clauses, trim)
	}
	if meta.Version == "" {
		return UniversalSourceMeta{}, nil, nil, false
	}
	if meta.Zone == "" {
		meta.Zone = "context"
	}
	if meta.Effect == "" {
		meta.Effect = "deny"
	}
	return meta, clauses, polClauses, true
}

// ValidateUniversalMangleClauses parses, checks determinism, monotonicity closure (R2/R-02), and stratification via mangle-go.
// Per Nektar's strict lattice monotonicity closure invariant, ALL forbid_* rules AND any context_allow_* predicates
// referenced inside a negated premise (!context_allow_*) must be anchored at Tier 0 ("Public" owner-signed rules):
//   - "context" (reversible) rules carry !revoked_custom_rule(id) + !context_allow_* so owner exceptions compose cleanly.
//   - "public" (locked base bans) omit !context_allow_* so no exception rule can ever override them.
func ValidateUniversalMangleClauses(tier int, clauses []string) error {
	_ = tier
	if len(clauses) == 0 {
		return fmt.Errorf("ilangpack: universal rule compiled to 0 Mangle clauses")
	}
	for _, r := range clauses {
		u, pErr := parse.Unit(strings.NewReader(r + "\n"))
		if pErr != nil || (len(u.Clauses) == 0 && len(u.Decls) == 0) {
			return fmt.Errorf("ilangpack: invalid Mangle clause %q: %w", r, pErr)
		}
		if dErr := reasoning.ValidateDeterministicMangleUnit(u); dErr != nil {
			return fmt.Errorf("ilangpack: %w", dErr)
		}
	}
	rulesByTier := map[int][]string{0: clauses}
	if err := reasoning.ValidateTieredMonotonicityClosure(nil, rulesByTier, nil); err != nil {
		return fmt.Errorf("ilangpack: universal rule violated monotonicity closure: %w", err)
	}
	if _, err := reasoning.CompileTieredRulesDAG(rulesByTier); err != nil {
		return fmt.Errorf("ilangpack: universal rule failed stratification or cycle check: %w", err)
	}
	return nil
}

func maybeBuildUniversalPolicyDAGRules(spec UniversalRuleSpec) []string {
	if spec.Effect != "deny" || spec.ActionScope != "tool_classes" {
		return nil
	}
	for _, g := range spec.ConditionGroups {
		for _, c := range g.All {
			if c.Kind != "runtime_state" || (c.Field != "quorum_signed" && c.Field != "no_funds" && c.Field != "unattended" && c.Field != "git_branch") {
				return nil
			}
		}
	}
	agents := []string{""}
	if spec.SubjectScope == "agent" && len(spec.Agents) > 0 {
		agents = spec.Agents
	} else if spec.SubjectScope != "all_agents" {
		return nil
	}
	condBranches := [][]string{nil}
	if len(spec.ConditionGroups) > 0 {
		condBranches = nil
		for _, g := range spec.ConditionGroups {
			var atoms []string
			for _, c := range g.All {
				switch c.Field {
				case "quorum_signed":
					want := "true"
					if strings.EqualFold(c.Value, "false") || c.Negated || c.Op == "neq" {
						want = "false"
					}
					atoms = append(atoms, fmt.Sprintf(`context_attr("quorum_signed", %s)`, strconv.Quote(want)))
				case "no_funds":
					atoms = append(atoms, `context_attr("no_funds", "true")`)
				case "unattended":
					atoms = append(atoms, `context_attr("unattended", "true")`)
				case "git_branch":
					atoms = append(atoms, fmt.Sprintf(`context_attr("gate_git_branch", %s)`, strconv.Quote(c.Value)))
				}
			}
			condBranches = append(condBranches, atoms)
		}
	}
	var out []string
	for _, ag := range agents {
		for _, cls := range spec.Classes {
			if _, isMem := memoryOpName(cls); isMem || cls == "door_unlock" {
				continue
			}
			for _, tgt := range spec.Targets {
				for _, cb := range condBranches {
					body := []string{"requested_action(P, A, R)", fmt.Sprintf(`context_attr("gate_tool_class", %s)`, strconv.Quote(cls))}
					if ag != "" {
						body = append(body, fmt.Sprintf(`context_attr("gate_harness", %s)`, strconv.Quote(ag)))
					}
					switch tgt.Match {
					case "exact":
						body = append(body, fmt.Sprintf(`context_attr("gate_target", %s)`, strconv.Quote(tgt.Pattern)))
					case "prefix":
						body = append(body, `context_attr("gate_target", Tgt)`, fmt.Sprintf(`:string:starts_with(Tgt, %s)`, strconv.Quote(tgt.Pattern)))
					case "contains":
						body = append(body, `context_attr("gate_target", Tgt)`, fmt.Sprintf(`:string:contains(Tgt, %s)`, strconv.Quote(tgt.Pattern)))
					}
					if len(tgt.Exclusions) > 0 {
						if tgt.Match == "wildcard" {
							body = append(body, `context_attr("gate_target", Tgt)`)
						}
						for i, ex := range tgt.Exclusions {
							pred := fmt.Sprintf("pol_excl_%d", i+1)
							out = append(out, fmt.Sprintf(`%s(T) :- context_attr("gate_target", T), :string:contains(T, %s).`, pred, strconv.Quote(ex)))
							body = append(body, fmt.Sprintf("!%s(Tgt)", pred))
						}
					}
					body = append(body, cb...)
					out = append(out, fmt.Sprintf("forbid(P, A, R) :- %s.", strings.Join(body, ", ")))
				}
			}
		}
	}
	return out
}
