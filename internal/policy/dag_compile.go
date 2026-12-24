package policy

import (
	"errors"
	"fmt"
	"sort"
	"strings"

	"codeberg.org/TauCeti/mangle-go/analysis"
	"codeberg.org/TauCeti/mangle-go/ast"
	"codeberg.org/TauCeti/mangle-go/parse"
	lru "github.com/hashicorp/golang-lru/v2"

	"github.com/kryptokrates/nektar-core/core"
	"github.com/kryptokrates/nektar/internal/reasoning"

	"github.com/kryptokrates/nektar-core/merkle"
)

func normalizeAndValidateDAGRule(raw string) (string, *parse.SourceUnit, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", nil, nil
	}
	if !strings.HasSuffix(trimmed, ".") {
		trimmed += "."
	}
	u, err := parse.Unit(strings.NewReader(trimmed + "\n"))
	if err != nil {
		return "", nil, fmt.Errorf("policy: parse Mangle policy rule %q: %w", trimmed, err)
	}
	if len(u.Clauses) != 1 {
		return "", nil, fmt.Errorf("policy: Mangle policy rule %q must contain exactly one clause (got %d)", trimmed, len(u.Clauses))
	}
	for _, cl := range u.Clauses {
		if len(cl.Premises) == 0 {
			return "", nil, fmt.Errorf("policy: bare EDB fact forbidden in PolicyDAG rule %q", trimmed)
		}
	}
	return trimmed, &u, nil
}

func ensurePolicyDAGDecls(unit *parse.SourceUnit) error {
	known := make(map[string]bool)
	for _, d := range unit.Decls {
		known[fmt.Sprintf("%s/%d", d.DeclaredAtom.Predicate.Symbol, d.DeclaredAtom.Predicate.Arity)] = true
	}
	for _, cl := range unit.Clauses {
		known[fmt.Sprintf("%s/%d", cl.Head.Predicate.Symbol, cl.Head.Predicate.Arity)] = true
	}
	var extra strings.Builder
	addPred := func(p ast.PredicateSym) {
		if p.Arity < 0 || strings.HasPrefix(p.Symbol, ":") {
			return
		}
		key := fmt.Sprintf("%s/%d", p.Symbol, p.Arity)
		if known[key] {
			return
		}
		known[key] = true
		args := make([]string, p.Arity)
		for i := range args {
			args[i] = fmt.Sprintf("A%d", i)
		}
		fmt.Fprintf(&extra, "Decl %s(%s).\n", p.Symbol, strings.Join(args, ", "))
	}
	for _, cl := range unit.Clauses {
		for _, pr := range cl.Premises {
			switch v := pr.(type) {
			case ast.Atom:
				addPred(v.Predicate)
			case ast.NegAtom:
				addPred(v.Atom.Predicate)
			}
		}
	}
	if extra.Len() > 0 {
		declUnit, err := parse.Unit(strings.NewReader(extra.String()))
		if err != nil {
			return fmt.Errorf("policy: parse synthesized PolicyDAG declarations: %w", err)
		}
		unit.Decls = append(unit.Decls, declUnit.Decls...)
	}
	return nil
}

// CompilePolicyDAG validates stratification and range-safety of Mangle policy rules and builds
// their canonical Merkle commitment (`PolicyDAG.RootHex`). When rules is empty, DefaultPolicyDAGRules is used.
// Whenever rules reference active_jurisdiction("r"), isolated Merkle-rooted subgraphs G_r are compiled
// and bound into TagPolicyDAGRootV3.
func CompilePolicyDAG(rules []string) (*PolicyDAG, error) {
	return compilePolicyDAGCore(rules, true)
}

func normalizeAndStratifyPolicyDAG(rules []string) ([]string, error) {
	if len(rules) == 0 {
		rules = DefaultPolicyDAGRules
	}
	seen := make(map[string]bool, len(rules))
	var normRules []string
	var combined parse.SourceUnit
	for _, r := range rules {
		norm, u, err := normalizeAndValidateDAGRule(r)
		if err != nil {
			return nil, err
		}
		if norm == "" {
			continue
		}
		rh := reasoning.ComputeRuleHash(norm)
		if seen[rh] {
			continue
		}
		seen[rh] = true
		normRules = append(normRules, norm)
		combined.Clauses = append(combined.Clauses, u.Clauses...)
		combined.Decls = append(combined.Decls, u.Decls...)
	}
	if len(normRules) == 0 {
		return nil, errors.New("policy: PolicyDAG requires at least one rule")
	}
	if err := ensurePolicyDAGDecls(&combined); err != nil {
		return nil, err
	}
	info, err := analysis.AnalyzeOneUnit(combined, nil)
	if err != nil {
		return nil, fmt.Errorf("policy: analyze PolicyDAG: %w", err)
	}
	edbPreds := make(map[ast.PredicateSym]struct{}, len(info.Decls))
	for k := range info.Decls {
		if _, isIDB := info.IdbPredicates[k]; !isIDB {
			edbPreds[k] = struct{}{}
		}
	}
	if _, _, sErr := analysis.Stratify(analysis.Program{
		EdbPredicates: edbPreds,
		IdbPredicates: info.IdbPredicates,
		Rules:         info.Rules,
	}); sErr != nil {
		return nil, fmt.Errorf("policy: unstratified PolicyDAG: %w", sErr)
	}
	sort.Strings(normRules)
	return normRules, nil
}

func compilePolicyDAGCore(rules []string, buildSubgraphs bool) (*PolicyDAG, error) {
	normRules, err := normalizeAndStratifyPolicyDAG(rules)
	if err != nil {
		return nil, err
	}
	leaves := make([][]byte, len(normRules))
	committed := make([]reasoning.CommittedRule, len(normRules))
	for i, rt := range normRules {
		rh := reasoning.ComputeRuleHash(rt)
		leaves[i] = computePolicyRuleLeaf(i, rh)
		committed[i] = reasoning.CommittedRule{
			RuleText: rt,
			Ref:      nil, // populated via WithRuleFragmentRefs once committed to __policies__
			RuleHash: rh,
		}
	}
	tree, err := merkle.BuildTree(leaves)
	if err != nil {
		return nil, err
	}
	inclusions := make(map[string]PolicyRuleInclusion, len(normRules))
	for i, cr := range committed {
		mp, pErr := tree.Proof(i)
		if pErr != nil {
			return nil, pErr
		}
		inclusions[cr.RuleHash] = PolicyRuleInclusion{
			Index:     i,
			BatchSize: len(normRules),
			RuleText:  cr.RuleText,
			RuleHash:  cr.RuleHash,
			LeafHex:   core.ToHex(leaves[i]),
			Proof:     mp,
		}
	}
	forbidRules, forbidRoot, err := buildForbidStratumInclusions(normRules)
	if err != nil {
		return nil, err
	}
	compiledProg, err := reasoning.CompileCommittedRules(committed)
	if err != nil {
		return nil, fmt.Errorf("policy: precompile PolicyDAG: %w", err)
	}
	var jb *jurisdictionBundle
	if buildSubgraphs {
		jb, err = buildJurisdictionSubgraphs(normRules)
		if err != nil {
			return nil, err
		}
	}
	topRoot := computePolicyDAGTopRoot(tree.Root, len(normRules), forbidRoot, len(forbidRules))
	if jb != nil && len(jb.subgraphs) > 0 {
		topRoot = computePolicyDAGTopRootV3(tree.Root, len(normRules), forbidRoot, len(forbidRules), jb.mapRoot, len(jb.subgraphs))
	}
	c, _ := lru.New[string, bool](4096)
	pc, _ := lru.New[string, cachedPolicyOutcome](4096)
	out := &PolicyDAG{
		rules:           normRules,
		committedRules:  committed,
		compiled:        compiledProg,
		inclusions:      inclusions,
		allRulesRoot:    tree.Root,
		allRulesRootHex: core.ToHex(tree.Root),
		forbidRules:     forbidRules,
		forbidRoot:      forbidRoot,
		forbidRootHex:   core.ToHex(forbidRoot),
		rootBytes:       topRoot,
		rootHex:         core.ToHex(topRoot),
		cache:           c,
		proofCache:      pc,
	}
	if jb != nil {
		out.global = jb.global
		out.subgraphs = jb.subgraphs
		out.jurisdictionEntries = jb.entries
		out.jurisdictionMapRoot = jb.mapRoot
		out.jurisdictionMapRootHex = core.ToHex(jb.mapRoot)
	}
	return out, nil
}

type parsedDAGRule struct {
	text   string
	clause ast.Clause
}

func collectNegStratumRuleTexts(normRules []string) []string {
	parsed := make([]parsedDAGRule, 0, len(normRules))
	negPreds := map[string]bool{"forbid": true, "policy_conflict": true}
	for _, rt := range normRules {
		u, err := parse.Unit(strings.NewReader(rt + "\n"))
		if err != nil || len(u.Clauses) != 1 {
			continue
		}
		cl := u.Clauses[0]
		parsed = append(parsed, parsedDAGRule{text: rt, clause: cl})
		for _, pr := range cl.Premises {
			if na, ok := pr.(ast.NegAtom); ok {
				negPreds[na.Atom.Predicate.Symbol] = true
			}
		}
	}
	expandNegStratumPreds(parsed, negPreds)
	var out []string
	for _, pr := range parsed {
		if negPreds[pr.clause.Head.Predicate.Symbol] {
			out = append(out, pr.text)
		}
	}
	sort.Strings(out)
	return out
}

func expandNegStratumPreds(parsed []parsedDAGRule, negPreds map[string]bool) {
	for changed := true; changed; {
		changed = false
		for _, pr := range parsed {
			if !negPreds[pr.clause.Head.Predicate.Symbol] {
				continue
			}
			for _, prem := range pr.clause.Premises {
				sym := premisePredSym(prem)
				if sym != "" && !negPreds[sym] {
					negPreds[sym] = true
					changed = true
				}
			}
		}
	}
}

func premisePredSym(prem ast.Term) string {
	switch v := prem.(type) {
	case ast.Atom:
		return v.Predicate.Symbol
	case ast.NegAtom:
		return v.Atom.Predicate.Symbol
	default:
		return ""
	}
}

// buildForbidStratumInclusions computes the transitive closure of all rules deriving `forbid`,
// `policy_conflict`, or any predicate referenced under negation (`!p(...)`) in the PolicyDAG,
// committing them into a dedicated ForbidRulesRoot so no prover can ever omit a negative-stratum clause.
func buildForbidStratumInclusions(normRules []string) ([]PolicyRuleInclusion, []byte, error) {
	forbidTexts := collectNegStratumRuleTexts(normRules)
	if len(forbidTexts) == 0 {
		return nil, make([]byte, 32), nil
	}
	leaves := make([][]byte, len(forbidTexts))
	for i, rt := range forbidTexts {
		leaves[i] = computePolicyRuleLeaf(i, reasoning.ComputeRuleHash(rt))
	}
	tree, err := merkle.BuildTree(leaves)
	if err != nil {
		return nil, nil, err
	}
	out := make([]PolicyRuleInclusion, len(forbidTexts))
	for i, rt := range forbidTexts {
		mp, pErr := tree.Proof(i)
		if pErr != nil {
			return nil, nil, pErr
		}
		rh := reasoning.ComputeRuleHash(rt)
		out[i] = PolicyRuleInclusion{
			Index:     i,
			BatchSize: len(forbidTexts),
			RuleText:  rt,
			RuleHash:  rh,
			LeafHex:   core.ToHex(leaves[i]),
			Proof:     mp,
		}
	}
	return out, tree.Root, nil
}

// ProvePolicyDAGLevelIsolation structurally verifies that every clause deriving `permit` for read/disclose
// in d positively requires `level_ok` (so no lower-tier principal can derive read/disclose access).
func ProvePolicyDAGLevelIsolation(d *PolicyDAG) error {
	if d == nil {
		return errors.New("policy: nil PolicyDAG")
	}
	for _, rt := range d.rules {
		u, err := parse.Unit(strings.NewReader(rt + "\n"))
		if err != nil {
			return err
		}
		for _, cl := range u.Clauses {
			if cl.Head.Predicate.Symbol != "permit" || cl.Head.Predicate.Arity != 3 {
				continue
			}
			actArg := cl.Head.Args[1]
			if c, isConst := actArg.(ast.Constant); isConst {
				if c.Type == ast.StringType && c.Symbol != "read" && c.Symbol != "disclose" {
					continue
				}
			}
			hasLevelOK := false
			for _, pr := range cl.Premises {
				if at, ok := pr.(ast.Atom); ok && at.Predicate.Symbol == "level_ok" && at.Predicate.Arity == 2 {
					if at.Args[0].Equals(cl.Head.Args[0]) && at.Args[1].Equals(cl.Head.Args[2]) {
						hasLevelOK = true
						break
					}
				}
			}
			if !hasLevelOK {
				return fmt.Errorf("policy: PolicyDAG rule %q derives permit without level_ok(P, R) dominance guard", rt)
			}
		}
	}
	return nil
}
