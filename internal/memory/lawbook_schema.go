package memory

import (
	"context"
	"encoding/hex"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/kryptokrates/nektar-core/lattice"
	"github.com/kryptokrates/nektar/internal/reasoning"
)

// LawBookSchema is a compact, GGM-bounded structural view of a Law Book shard designed for fast
// LLM/MCP inspection (< 2 ms from CompiledShardCache) without computing full cryptographic
// InstanceDAG Merkle bundles or exposing facts/rules above the caller's clearance ceiling.
type LawBookSchema struct {
	Shard          string           `json:"shard"`
	MaxTier        int              `json:"maxTier"`
	ABoxRoot       string           `json:"aboxRoot"`
	RulesRoot      string           `json:"rulesRoot"`
	PolicyRoot     string           `json:"policyRoot,omitempty"`
	CurrentEpoch   uint64           `json:"currentEpoch"`
	FactCount      int              `json:"factCount"`
	RuleCount      int              `json:"ruleCount"`
	Predicates     []string         `json:"predicates"`
	Prohibitions   []string         `json:"prohibitions,omitempty"`
	RequiredInputs []string         `json:"requiredInputs,omitempty"`
	RulesByTier    map[int][]string `json:"rulesByTier,omitempty"`
	SampleFacts    []string         `json:"sampleFacts,omitempty"`
}

func (s *Service) resolveSchemaKeyRing(ctx context.Context, shard string, maxTier *int, explicitKR *lattice.KeyRing) (*lattice.KeyRing, string, int, error) {
	if explicitKR == nil {
		kr, issuerPubHex, err := s.getOrIssueOwnerKeyRing(ctx, shard, maxTier)
		if err != nil {
			return nil, "", 0, err
		}
		effMaxTier := 100
		if maxTier != nil {
			effMaxTier = *maxTier
		}
		return kr, issuerPubHex, effMaxTier, nil
	}
	signPub, err := s.port.SigningPubKey(ctx)
	if err != nil || signPub == nil {
		return nil, "", 0, fmt.Errorf("memory: signing pubkey unavailable: %w", err)
	}
	return explicitKR, hex.EncodeToString(signPub.Compressed()), maxGrantedTierForShard(explicitKR, shard), nil
}

func maxGrantedTierForShard(kr *lattice.KeyRing, shard string) int {
	effMaxTier := 0
	for _, g := range kr.Scope.Grants {
		if g.Shard != shard && g.Shard != "*" {
			continue
		}
		for _, t := range g.AllowedTiers {
			if t > effMaxTier {
				effMaxTier = t
			}
		}
	}
	return effMaxTier
}

func collectSchemaRules(snap *CompiledShardSnapshot, predSet, prohibSet, reqInputSet map[string]bool) (map[int][]string, int) {
	builtinSet := make(map[string]bool)
	for _, br := range reasoning.BuiltinLawBookRules() {
		builtinSet[strings.TrimSpace(br)] = true
	}
	rulesByTier := make(map[int][]string)
	ruleCount := 0
	for tier, clauses := range snap.RulesByTier {
		for _, cl := range clauses {
			clean := strings.TrimSpace(cl)
			if clean == "" || builtinSet[clean] || snap.BridgeRuleSet[clean] {
				continue
			}
			rulesByTier[tier] = append(rulesByTier[tier], clean)
			ruleCount++
			head, body, _ := strings.Cut(clean, ":-")
			if p, arity, ok := parsePredicateArityFromAtom(strings.TrimSpace(head)); ok {
				sig := fmt.Sprintf("%s/%d", p, arity)
				predSet[sig] = true
				if tier == 0 && isProhibitionHeadName(p) {
					prohibSet[sig] = true
				}
			}
			for _, tok := range extractInputPredicatesFromBody(body) {
				reqInputSet[tok] = true
			}
		}
		if len(rulesByTier[tier]) == 0 {
			delete(rulesByTier, tier)
		}
	}
	return rulesByTier, ruleCount
}

func collectSchemaFacts(snap *CompiledShardSnapshot, predSet map[string]bool) (int, []string) {
	tiers := make([]int, 0, len(snap.FactsByTier))
	for t := range snap.FactsByTier {
		tiers = append(tiers, t)
	}
	sort.Ints(tiers)
	factCount := 0
	var sampleFacts []string
	for _, t := range tiers {
		for _, atom := range snap.FactsByTier[t] {
			factCount++
			if p, arity, ok := parsePredicateArityFromAtom(atom); ok {
				predSet[fmt.Sprintf("%s/%d", p, arity)] = true
			}
			if len(sampleFacts) < 16 {
				sampleFacts = append(sampleFacts, atom)
			}
		}
	}
	return factCount, sampleFacts
}

// GetLawBookSchema returns a fast, GGM-tier-bounded schema summary (predicates, required caller
// input_* predicates, visible Mangle rules, and up to 16 sample ground atoms) backed by
// CompiledShardCache. Higher-tier secrets above maxTier / kr are never decrypted or exposed.
func (s *Service) GetLawBookSchema(ctx context.Context, shard string, maxTier *int, explicitKR *lattice.KeyRing) (*LawBookSchema, error) {
	sh := strings.TrimSpace(shard)
	if sh == "" {
		sh = "default"
	}
	if err := ValidateShardName(sh, false); err != nil {
		return nil, err
	}
	kr, issuerPubHex, effMaxTier, err := s.resolveSchemaKeyRing(ctx, sh, maxTier, explicitKR)
	if err != nil {
		return nil, err
	}
	snap, err := s.getOrCompileShardSnapshot(ctx, sh, 0, "", kr, issuerPubHex, time.Now().Unix(), s.IsKeyValidAt)
	if err != nil {
		return nil, err
	}

	predSet := make(map[string]bool)
	prohibSet := make(map[string]bool)
	reqInputSet := make(map[string]bool)
	rulesByTier, ruleCount := collectSchemaRules(snap, predSet, prohibSet, reqInputSet)
	factCount, sampleFacts := collectSchemaFacts(snap, predSet)

	aboxRoot := ""
	if snap.BaseABoxIndex != nil {
		aboxRoot = snap.BaseABoxIndex.TopRootHex()
	}
	rulesRoot := ""
	if snap.BaseRulesDAG != nil {
		rulesRoot = snap.BaseRulesDAG.RootHex()
	}
	polRoot := ""
	if st, sErr := s.GetLawBookState(sh); sErr == nil && st != nil {
		polRoot = st.PolicyRoot
	}
	var curEpoch uint64 = 1
	if s.lattice != nil {
		if ep := s.lattice.CurrentEpoch(sh); ep > 0 {
			curEpoch = ep
		}
	}

	return &LawBookSchema{
		Shard:          sh,
		MaxTier:        effMaxTier,
		ABoxRoot:       aboxRoot,
		RulesRoot:      rulesRoot,
		PolicyRoot:     polRoot,
		CurrentEpoch:   curEpoch,
		FactCount:      factCount,
		RuleCount:      ruleCount,
		Predicates:     sortedKeys(predSet),
		Prohibitions:   sortedKeys(prohibSet),
		RequiredInputs: sortedKeys(reqInputSet),
		RulesByTier:    rulesByTier,
		SampleFacts:    sampleFacts,
	}, nil
}

func isProhibitionHeadName(pred string) bool {
	p := strings.ToLower(strings.TrimSpace(pred))
	return strings.HasPrefix(p, "forbid") ||
		strings.HasPrefix(p, "prohibit") ||
		strings.HasPrefix(p, "verboten") ||
		strings.HasPrefix(p, "abgelehnt") ||
		strings.HasPrefix(p, "deny") ||
		strings.HasPrefix(p, "block") ||
		strings.HasPrefix(p, "revoked") ||
		strings.HasPrefix(p, "deontic_violation")
}

func parsePredicateArityFromAtom(atom string) (string, int, bool) {
	s := strings.TrimSpace(strings.TrimSuffix(strings.TrimSpace(atom), "."))
	openIdx := strings.IndexByte(s, '(')
	closeIdx := strings.LastIndexByte(s, ')')
	if openIdx <= 0 || closeIdx <= openIdx {
		return "", 0, false
	}
	pred := strings.TrimSpace(s[:openIdx])
	if pred == "" || strings.HasPrefix(pred, ":") || strings.HasPrefix(pred, "!") {
		return "", 0, false
	}
	inner := strings.TrimSpace(s[openIdx+1 : closeIdx])
	if inner == "" {
		return pred, 0, true
	}
	arity := 1
	inQuote := false
	escaped := false
	depth := 0
	for i := 0; i < len(inner); i++ {
		c := inner[i]
		if escaped {
			escaped = false
			continue
		}
		if c == '\\' && inQuote {
			escaped = true
			continue
		}
		if c == '"' {
			inQuote = !inQuote
			continue
		}
		if inQuote {
			continue
		}
		switch c {
		case '(', '[':
			depth++
		case ')', ']':
			if depth > 0 {
				depth--
			}
		case ',':
			if depth == 0 {
				arity++
			}
		}
	}
	return pred, arity, true
}

func isMangleIdentByte(c byte) bool {
	return (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') || c == '_'
}

func findMatchingParenEnd(s string, openIdx int) (int, bool) {
	depth := 1
	inQuote := false
	escaped := false
	for j := openIdx + 1; j < len(s); j++ {
		c := s[j]
		if escaped {
			escaped = false
			continue
		}
		if c == '\\' && inQuote {
			escaped = true
			continue
		}
		if c == '"' {
			inQuote = !inQuote
			continue
		}
		if inQuote {
			continue
		}
		switch c {
		case '(':
			depth++
		case ')':
			depth--
			if depth == 0 {
				return j + 1, true
			}
		}
	}
	return 0, false
}

func extractInputPredicatesFromBody(body string) []string {
	var out []string
	seen := make(map[string]bool)
	for i := 0; i < len(body); i++ {
		if body[i] != '(' {
			continue
		}
		start := i
		for start > 0 && isMangleIdentByte(body[start-1]) {
			start--
		}
		lower := strings.ToLower(body[start:i])
		if !strings.HasPrefix(lower, "input_") && !strings.HasPrefix(lower, "req_") && !strings.HasPrefix(lower, "case_") {
			continue
		}
		endIdx, ok := findMatchingParenEnd(body, i)
		if !ok {
			continue
		}
		if p, arity, parsed := parsePredicateArityFromAtom(body[start:endIdx]); parsed {
			sig := fmt.Sprintf("%s/%d", p, arity)
			if !seen[sig] {
				seen[sig] = true
				out = append(out, sig)
			}
		}
	}
	return out
}

func sortedKeys(m map[string]bool) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}
