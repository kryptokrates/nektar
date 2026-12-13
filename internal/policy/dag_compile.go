//go:build !nektar_lite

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

	"github.com/kryptokrates/nektar/internal/core"
	"github.com/kryptokrates/nektar/internal/reasoning"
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
	if len(u.Clauses) == 0 {
		return "", nil, fmt.Errorf("policy: Mangle policy rule %q produced no clauses", trimmed)
	}
	for _, cl := range u.Clauses {
		if len(cl.Premises) == 0 {
			return "", nil, fmt.Errorf("policy: bare EDB fact forbidden in PolicyDAG rule %q", trimmed)
		}
	}
	return trimmed, &u, nil
}

func ensurePolicyDAGDecls(unit *parse.SourceUnit) {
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
		if declUnit, err := parse.Unit(strings.NewReader(extra.String())); err == nil {
			unit.Decls = append(unit.Decls, declUnit.Decls...)
		}
	}
}

// CompilePolicyDAG validates stratification and range-safety of Mangle policy rules and builds
// their canonical Merkle commitment (`PolicyDAG.RootHex`). When rules is empty, DefaultPolicyDAGRules is used.
func CompilePolicyDAG(rules []string) (*PolicyDAG, error) {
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
	ensurePolicyDAGDecls(&combined)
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
	leaves := make([][]byte, len(normRules))
	committed := make([]reasoning.CommittedRule, len(normRules))
	for i, rt := range normRules {
		rh := reasoning.ComputeRuleHash(rt)
		leaves[i] = computePolicyRuleLeaf(i, rh)
		ref := reasoning.FragmentRef{Shard: "__policies__", Seq: int64(i + 1)}
		committed[i] = reasoning.CommittedRule{
			RuleText: rt,
			Ref:      &ref,
			RuleHash: rh,
		}
	}
	tree, err := core.BuildTree(leaves)
	if err != nil {
		return nil, err
	}
	inclusions := make(map[string]PolicyRuleInclusion, len(normRules))
	for i, cr := range committed {
		mp, pErr := core.ComputeMerkleProof(leaves, i)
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
	c, _ := lru.New[string, bool](4096)
	return &PolicyDAG{
		rules:          normRules,
		committedRules: committed,
		inclusions:     inclusions,
		rootBytes:      tree.Root,
		rootHex:        core.ToHex(tree.Root),
		cache:          c,
	}, nil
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
