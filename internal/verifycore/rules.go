package verifycore

import (
	"encoding/json"
	"fmt"
	"strings"

	"github.com/kryptokrates/nektar/internal/reasoning"
)

// ExtractStoredAxiomRules returns the compiled Mangle rule texts stored in an ontology/policy axiom fragment.
func ExtractStoredAxiomRules(data []byte) []string {
	var ax struct {
		CompiledRule  string   `json:"compiledRule"`
		CompiledRules []string `json:"compiledRules"`
		RuleText      string   `json:"ruleText"`
		RuleHash      string   `json:"ruleHash"`
	}
	if json.Unmarshal(data, &ax) != nil {
		return splitPlainMangleClauses(string(data))
	}
	switch {
	case len(ax.CompiledRules) > 0:
		return ax.CompiledRules
	case strings.TrimSpace(ax.CompiledRule) != "":
		return []string{strings.TrimSpace(ax.CompiledRule)}
	case strings.TrimSpace(ax.RuleText) != "":
		return []string{strings.TrimSpace(ax.RuleText)}
	default:
		return nil
	}
}

func splitPlainMangleClauses(text string) []string {
	var out []string
	for line := range strings.SplitSeq(text, "\n") {
		s := strings.TrimSpace(line)
		if s == "" || strings.HasPrefix(s, "#") || strings.HasPrefix(s, "%") {
			continue
		}
		if _, err := reasoning.CompileTieredRulesDAG(map[int][]string{0: {s}}); err == nil {
			out = append(out, s)
		}
	}
	return out
}

// ExtractRuleHashesFromData returns the set of rule hashes committed by a rule fragment's payload.
func ExtractRuleHashesFromData(rr reasoning.FragmentRef, data []byte) (map[string]bool, string) {
	hset := make(map[string]bool)
	addAll := func(rules []string) {
		for _, rt := range rules {
			if strings.TrimSpace(rt) != "" {
				hset[reasoning.ComputeRuleHash(rt)] = true
			}
		}
	}
	var ax struct {
		CompiledRule  string   `json:"compiledRule"`
		CompiledRules []string `json:"compiledRules"`
		RuleText      string   `json:"ruleText"`
	}
	if json.Unmarshal(data, &ax) != nil {
		plain := splitPlainMangleClauses(string(data))
		if len(plain) == 0 {
			return nil, fmt.Sprintf("corrupt ontology rule fragment %s#%d", rr.Shard, rr.Seq)
		}
		addAll(plain)
		return hset, ""
	}
	addAll(ax.CompiledRules)
	addAll([]string{ax.CompiledRule, ax.RuleText})
	return hset, ""
}

func stepHasNegatedPremise(step *reasoning.DerivationStep) bool {
	if step == nil {
		return false
	}
	for i := range step.Premises {
		if step.Premises[i].Negated || stepHasNegatedPremise(step.Premises[i].Step) {
			return true
		}
	}
	return false
}

// ReceiptUsesNegation reports whether any derivation in rcp relies on a negated (closed-world) premise.
func ReceiptUsesNegation(rcp *reasoning.Receipt) bool {
	if rcp == nil {
		return false
	}
	for i := range rcp.Derivations {
		if stepHasNegatedPremise(&rcp.Derivations[i]) {
			return true
		}
	}
	return false
}

// CitedUserShardsForReceipt lists the distinct non-system shards cited by rcp.
func CitedUserShardsForReceipt(rcp *reasoning.Receipt) []string {
	if rcp == nil {
		return nil
	}
	seen := make(map[string]bool)
	var out []string
	for _, ref := range rcp.FragmentRefs {
		if ref.Shard == "" || IsSystemShard(ref.Shard) || seen[ref.Shard] {
			continue
		}
		seen[ref.Shard] = true
		out = append(out, ref.Shard)
	}
	return out
}
