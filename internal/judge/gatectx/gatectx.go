package gatectx

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"strings"

	"codeberg.org/TauCeti/mangle-go/ast"

	"github.com/kryptokrates/nektar/internal/glasswall"
	"github.com/kryptokrates/nektar/internal/ilangpack"
	"github.com/kryptokrates/nektar/internal/reasoning"
)

// GlassWallAllowRuleView represents an owner-committed allow_tool rule in Rules.
type GlassWallAllowRuleView struct {
	RuleID    string `json:"ruleId"`
	Agent     string `json:"agent"`
	Shard     string `json:"shard"`
	ToolClass string `json:"toolClass"`
	Prefix    string `json:"prefix"`
	Revoked   bool   `json:"revoked,omitempty"`
	Seq       int64  `json:"seq"`
}

// FactAtomBatch pairs a fragment Seq with its ground Mangle atom strings.
type FactAtomBatch struct {
	Seq   int64
	Atoms []string
}

var knownBoundHarnesses = map[string]string{
	"claude":       "claude",
	"claude-code":  "claude",
	"cursor":       "cursor",
	"cursor-agent": "cursor",
	"codex":        "codex",
	"codex-cli":    "codex",
	"gemini":       "gemini",
	"gemini-cli":   "gemini",
	"hermes":       "hermes",
	"hermes-agent": "hermes",
	"openclaw":     "openclaw",
	"openclaw-bot": "openclaw",
}

// ResolveHarnessFromPassMeta derives a canonical bound harness from explicit AccessPass metadata
// or well-known setup labels ("Hermes Rules" -> "hermes", "Claude Rules" -> "claude").
// Unscoped passes ("Local Rules", "Access Pass") return "".
func ResolveHarnessFromPassMeta(explicitHarness, label, recipientHandle string) string {
	if h := ilangpack.NormalizeAgentName(explicitHarness); h != "" {
		return h
	}
	for _, src := range []string{label, recipientHandle} {
		for _, rawTok := range strings.FieldsFunc(strings.ToLower(src), func(r rune) bool {
			return (r < 'a' || r > 'z') && (r < '0' || r > '9') && r != '-' && r != '_'
		}) {
			if mapped, ok := knownBoundHarnesses[rawTok]; ok {
				return mapped
			}
		}
	}
	return ""
}

// BuildActiveSubRuleDefs converts non-revoked OwnerCustomRules into SubRuleDef entries for live `@sub-rule` resolution.
func BuildActiveSubRuleDefs(custom []ilangpack.OwnerCustomRule) []ilangpack.SubRuleDef {
	if len(custom) == 0 {
		return nil
	}
	out := make([]ilangpack.SubRuleDef, 0, len(custom))
	for _, r := range custom {
		if r.Revoked || strings.TrimSpace(r.RuleID) == "" {
			continue
		}
		out = append(out, ilangpack.SubRuleDef{
			ID:            r.RuleID,
			Slug:          ilangpack.SubRuleTitleSlug(r),
			TemplateKind:  r.TemplateKind,
			TargetPattern: r.TargetPattern,
			ILangSource:   r.ILangSource,
		})
	}
	return out
}

// RulesContainQuorumSigned reports whether any active PolicyDAG or LawBook Tier-0 rule references quorum_signed.
func RulesContainQuorumSigned(polRules, lawT0 []string) bool {
	for _, r := range polRules {
		if strings.Contains(r, "quorum_signed") {
			return true
		}
	}
	for _, r := range lawT0 {
		if strings.Contains(r, "quorum_signed") {
			return true
		}
	}
	return false
}

// GateGrantKey computes the deterministic 128-bit lookup key for a single-use gate or quorum grant.
func GateGrantKey(shard, actorPub, normQuery string) string {
	h := sha256.Sum256([]byte(strings.ToLower(strings.TrimSpace(shard)) + "\x00" + strings.ToLower(strings.TrimSpace(actorPub)) + "\x00" + strings.TrimSpace(normQuery)))
	return hex.EncodeToString(h[:16])
}

// TruncateGateDisplay caps display strings cleanly with an ellipsis.
func TruncateGateDisplay(s string, maxLen int) string {
	t := strings.TrimSpace(s)
	if len(t) <= maxLen {
		return t
	}
	return t[:maxLen] + "..."
}

// RootsMatchGrant verifies that PolicyRoot, RulesRoot, and RevocationSMTRoot have not drifted since approval.
func RootsMatchGrant(grPol, grRules, grSMT, polRoot, rulesRoot, revSMTRoot string) bool {
	if grPol != "" && polRoot != "" && !strings.EqualFold(grPol, polRoot) {
		return false
	}
	if grRules != "" && rulesRoot != "" && !strings.EqualFold(grRules, rulesRoot) {
		return false
	}
	return grSMT == "" || revSMTRoot == "" || strings.EqualFold(grSMT, revSMTRoot)
}

// ExtractGlassWallAllows parses glasswall_allow and revoked_glasswall_allow atoms across fact batches.
func ExtractGlassWallAllows(batches []FactAtomBatch, shard string) []GlassWallAllowRuleView {
	revoked := make(map[string]bool)
	var items []GlassWallAllowRuleView
	for _, b := range batches {
		for _, raw := range b.Atoms {
			parsed, ok := reasoning.ParseGroundFact(raw)
			if !ok || len(parsed.Args) == 0 {
				continue
			}
			switch parsed.Predicate.Symbol {
			case glasswall.RevokedPredicateFact:
				revoked[strings.Trim(parsed.Args[0].String(), `"`)] = true
			case glasswall.AllowPredicateFact:
				if len(parsed.Args) >= 4 {
					items = append(items, GlassWallAllowRuleView{
						RuleID:    strings.Trim(parsed.Args[0].String(), `"`),
						Agent:     strings.Trim(parsed.Args[1].String(), `"`),
						Shard:     shard,
						ToolClass: strings.Trim(parsed.Args[2].String(), `"`),
						Prefix:    strings.Trim(parsed.Args[3].String(), `"`),
						Seq:       b.Seq,
					})
				}
			}
		}
	}
	for i := range items {
		items[i].Revoked = revoked[items[i].RuleID]
	}
	return items
}

// SuggestPredicateMismatch returns a bounded Levenshtein / arity diagnostic suggestion for unknown query predicates.
func SuggestPredicateMismatch(target ast.PredicateSym, known []ast.PredicateSym) string {
	var sameName []string
	bestDist := 3
	bestSym := ""
	for _, cand := range known {
		if cand.Symbol == target.Symbol && cand.Arity != target.Arity {
			sameName = append(sameName, fmt.Sprintf("%s/%d", cand.Symbol, cand.Arity))
			continue
		}
		if strings.EqualFold(cand.Symbol, target.Symbol) {
			return fmt.Sprintf("did you mean %s/%d?", cand.Symbol, cand.Arity)
		}
		if d := levenshteinBounded(target.Symbol, cand.Symbol, 2); d <= 2 && d < bestDist {
			bestDist = d
			bestSym = fmt.Sprintf("%s/%d", cand.Symbol, cand.Arity)
		}
	}
	if len(sameName) > 0 {
		return fmt.Sprintf("found %s — check argument count", strings.Join(sameName, ", "))
	}
	if bestSym != "" {
		return fmt.Sprintf("did you mean %s?", bestSym)
	}
	return ""
}

func levenshteinBounded(a, b string, maxDist int) int {
	la, lb := len(a), len(b)
	diff := la - lb
	if diff < 0 {
		diff = -diff
	}
	if diff > maxDist {
		return maxDist + 1
	}
	prev := make([]int, lb+1)
	curr := make([]int, lb+1)
	for j := 0; j <= lb; j++ {
		prev[j] = j
	}
	for i := 1; i <= la; i++ {
		curr[0] = i
		rowMin := curr[0]
		for j := 1; j <= lb; j++ {
			cost := 0
			if a[i-1] != b[j-1] {
				cost = 1
			}
			v := min(curr[j-1]+1, min(prev[j]+1, prev[j-1]+cost))
			curr[j] = v
			if v < rowMin {
				rowMin = v
			}
		}
		if rowMin > maxDist {
			return maxDist + 1
		}
		prev, curr = curr, prev
	}
	return prev[lb]
}
