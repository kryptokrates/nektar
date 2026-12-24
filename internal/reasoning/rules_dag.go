package reasoning

import (
	"encoding/hex"
	"errors"
	"fmt"
	"sort"
	"strings"
	"sync"

	"codeberg.org/TauCeti/mangle-go/analysis"
	"codeberg.org/TauCeti/mangle-go/ast"
	"codeberg.org/TauCeti/mangle-go/parse"

	"github.com/kryptokrates/nektar-core/core"

	"github.com/kryptokrates/nektar-core/merkle"
)

// RuleInclusionProof proves one canonical Horn-clause rule belongs to a tier's Merkle root.
type RuleInclusionProof struct {
	Tier      int                 `json:"tier"`
	Index     int                 `json:"index"`
	RuleCount int                 `json:"ruleCount"`
	RuleText  string              `json:"ruleText"`
	RuleHash  string              `json:"ruleHash"`
	LeafHex   string              `json:"leafHex"`
	Proof     *merkle.MerkleProof `json:"proof"`
}

// TierRulesCommitment commits all Horn clauses at one clearance tier.
type TierRulesCommitment struct {
	Tier        int    `json:"tier"`
	RuleCount   int    `json:"ruleCount"`
	TierRootHex string `json:"tierRootHex"`
}

// TierRulesProof proves a tier's complete ruleset commitment belongs to the top-level RulesRoot (Psi),
// enabling lower-clearance verifiers (e.g. L0 + L25) to audit rule completeness without decrypting L80 rules.
type TierRulesProof struct {
	Index      int                 `json:"index"`
	TierCount  int                 `json:"tierCount"`
	Commitment TierRulesCommitment `json:"commitment"`
	Proof      *merkle.MerkleProof `json:"proof"`
	Rules      []string            `json:"rules,omitempty"`
}

// TieredRulesDAG is an immutable, stratified, per-tier Merkle-committed Horn-clause RulesDAG.
type TieredRulesDAG struct {
	RulesByTier      map[int][]string
	CommittedByTier  map[int][]CommittedRule
	TierOrder        []int
	TierRoots        map[int][]byte
	TierLeaves       map[int][][]byte
	InclusionsByHash map[string]RuleInclusionProof
	TopLeaves        [][]byte
	TopRoot          []byte
	topTree          *merkle.MerkleTree

	parsedEntries []ruleClauseEntry
	depOnce       sync.Once
	clausesByHead map[string][]ruleClauseEntry
	idbPreds      map[string]bool
}

func computeRulesDAGRuleLeaf(tier, idx int, ruleHash string) []byte {
	return core.DSHA256(core.Concat(
		core.TagRulesDAGRuleV1,
		core.U32LE(uint32(tier)),
		core.U32LE(uint32(idx)),
		core.Field([]byte(strings.ToLower(strings.TrimSpace(ruleHash)))),
	))
}

func computeRulesDAGTierRoot(tier, ruleCount int, rulesRoot []byte) []byte {
	r := rulesRoot
	if len(r) != 32 {
		r = make([]byte, 32)
	}
	return core.DSHA256(core.Concat(
		core.TagRulesDAGTierV1,
		core.U32LE(uint32(tier)),
		core.U32LE(uint32(ruleCount)),
		r,
	))
}

func computeRulesDAGTopLeaf(idx, tier, ruleCount int, tierRoot []byte) []byte {
	r := tierRoot
	if len(r) != 32 {
		r = make([]byte, 32)
	}
	return core.DSHA256(core.Concat(
		core.TagRulesDAGTopV1,
		core.U32LE(uint32(idx)),
		core.U32LE(uint32(tier)),
		core.U32LE(uint32(ruleCount)),
		r,
	))
}

func normalizeHornRuleClause(raw string) (string, parse.SourceUnit, error) {
	rt := strings.TrimSpace(raw)
	if rt == "" {
		return "", parse.SourceUnit{}, nil
	}
	if !strings.HasSuffix(rt, ".") {
		rt += "."
	}
	u, err := parse.Unit(strings.NewReader(rt + "\n"))
	if err != nil {
		return "", parse.SourceUnit{}, fmt.Errorf("rulesdag: parse rule %q: %w", rt, err)
	}
	if err := ValidateDeterministicMangleUnit(u); err != nil {
		return "", parse.SourceUnit{}, fmt.Errorf("rulesdag: %w", err)
	}
	if len(u.Clauses) == 0 && len(u.Decls) > 0 {
		// Allow explicit standalone `Decl p(...) bound [...].` declarations in TieredRulesDAG.
		return rt, u, nil
	}
	if len(u.Clauses) != 1 {
		return "", parse.SourceUnit{}, fmt.Errorf("rulesdag: rule %q must contain 1 clause (or Decl)", rt)
	}
	if len(u.Clauses[0].Premises) == 0 {
		return "", parse.SourceUnit{}, fmt.Errorf("rulesdag: bare EDB fact %q forbidden inside RulesDAG", rt)
	}
	return rt, u, nil
}

// CompileTieredRulesDAG parses, stratifies, and Merkle-commits Horn-clause rules partitioned per clearance tier.
func CompileTieredRulesDAG(rulesByTier map[int][]string) (*TieredRulesDAG, error) {
	tierOrder := make([]int, 0, len(rulesByTier))
	for tier := range rulesByTier {
		if tier < 0 {
			return nil, fmt.Errorf("rulesdag: negative tier %d", tier)
		}
		tierOrder = append(tierOrder, tier)
	}
	sort.Ints(tierOrder)

	var combined parse.SourceUnit
	var parsedEntries []ruleClauseEntry
	normByTier := make(map[int][]string, len(tierOrder))
	totalRules := 0

	for _, tier := range tierOrder {
		seen := make(map[string]bool)
		var normRules []string
		clausesByNorm := make(map[string][]ast.Clause, len(rulesByTier[tier]))
		for _, r := range rulesByTier[tier] {
			norm, u, err := normalizeHornRuleClause(r)
			if err != nil {
				return nil, err
			}
			if norm == "" {
				continue
			}
			rh := ComputeRuleHash(norm)
			if seen[rh] {
				continue
			}
			seen[rh] = true
			normRules = append(normRules, norm)
			clausesByNorm[norm] = u.Clauses
			combined.Clauses = append(combined.Clauses, u.Clauses...)
			combined.Decls = append(combined.Decls, u.Decls...)
			totalRules++
		}
		if totalRules > MaxMangleRules {
			return nil, fmt.Errorf("rulesdag: rule count %d exceeds max %d", totalRules, MaxMangleRules)
		}
		sort.Strings(normRules)
		normByTier[tier] = normRules
		for _, nr := range normRules {
			for _, cl := range clausesByNorm[nr] {
				if len(cl.Premises) > 0 {
					parsedEntries = append(parsedEntries, ruleClauseEntry{tier: tier, clause: cl})
				}
			}
		}
	}

	if len(combined.Clauses) > 0 {
		ensurePremisePredDecls(&combined)
		info, err := analysis.AnalyzeOneUnit(combined, nil)
		if err != nil {
			return nil, fmt.Errorf("rulesdag: analyze: %w", err)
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
			return nil, fmt.Errorf("rulesdag: unstratified ruleset: %w", sErr)
		}
	}

	committedByTier := make(map[int][]CommittedRule, len(tierOrder))
	tierRoots := make(map[int][]byte, len(tierOrder))
	tierLeaves := make(map[int][][]byte, len(tierOrder))
	inclusions := make(map[string]RuleInclusionProof, totalRules)
	topLeaves := make([][]byte, 0, len(tierOrder))

	for ti, tier := range tierOrder {
		rList := normByTier[tier]
		leaves := make([][]byte, len(rList))
		committed := make([]CommittedRule, len(rList))
		rulesRoot := make([]byte, 32)
		if len(rList) > 0 {
			for i, rt := range rList {
				rh := ComputeRuleHash(rt)
				leaves[i] = computeRulesDAGRuleLeaf(tier, i, rh)
				ref := FragmentRef{Shard: "__rules__", Seq: int64(i + 1)}
				committed[i] = CommittedRule{
					RuleText: rt,
					Ref:      &ref,
					RuleHash: rh,
					Level:    tier,
				}
			}
			tree, err := merkle.BuildTree(leaves)
			if err != nil {
				return nil, fmt.Errorf("rulesdag: build tier %d tree: %w", tier, err)
			}
			rulesRoot = tree.Root
			for i, cr := range committed {
				mp, pErr := tree.Proof(i)
				if pErr != nil {
					return nil, pErr
				}
				inclusions[cr.RuleHash] = RuleInclusionProof{
					Tier:      tier,
					Index:     i,
					RuleCount: len(rList),
					RuleText:  cr.RuleText,
					RuleHash:  cr.RuleHash,
					LeafHex:   core.ToHex(leaves[i]),
					Proof:     mp,
				}
			}
		}
		tRoot := computeRulesDAGTierRoot(tier, len(rList), rulesRoot)
		committedByTier[tier] = committed
		tierRoots[tier] = tRoot
		tierLeaves[tier] = leaves
		topLeaves = append(topLeaves, computeRulesDAGTopLeaf(ti, tier, len(rList), tRoot))
	}

	topRoot := make([]byte, 32)
	var topTree *merkle.MerkleTree
	if len(topLeaves) > 0 {
		tr, err := merkle.BuildTree(topLeaves)
		if err != nil {
			return nil, fmt.Errorf("rulesdag: build top tree: %w", err)
		}
		topTree = tr
		topRoot = tr.Root
	}

	return &TieredRulesDAG{
		RulesByTier:      normByTier,
		CommittedByTier:  committedByTier,
		TierOrder:        tierOrder,
		TierRoots:        tierRoots,
		TierLeaves:       tierLeaves,
		InclusionsByHash: inclusions,
		TopLeaves:        topLeaves,
		TopRoot:          topRoot,
		topTree:          topTree,
		parsedEntries:    parsedEntries,
	}, nil
}

// RootHex returns the 64-char hex top-level RulesRoot (Psi).
func (d *TieredRulesDAG) RootHex() string {
	if d == nil || len(d.TopRoot) != 32 {
		return core.ToHex(make([]byte, 32))
	}
	return core.ToHex(d.TopRoot)
}

// ProveTierCompleteness produces a complete proof of all rules at `tier` bound to the top-level RulesRoot.
func (d *TieredRulesDAG) ProveTierCompleteness(tier int) (*TierRulesProof, error) {
	if d == nil {
		return nil, errors.New("rulesdag: nil TieredRulesDAG")
	}
	idx := sort.SearchInts(d.TierOrder, tier)
	if idx >= len(d.TierOrder) || d.TierOrder[idx] != tier {
		return nil, fmt.Errorf("rulesdag: tier %d not committed", tier)
	}
	var mp *merkle.MerkleProof
	var err error
	if d.topTree != nil {
		mp, err = d.topTree.Proof(idx)
	} else {
		mp, err = merkle.ComputeMerkleProof(d.TopLeaves, idx)
	}
	if err != nil {
		return nil, err
	}
	rulesCopy := append([]string(nil), d.RulesByTier[tier]...)
	return &TierRulesProof{
		Index:     idx,
		TierCount: len(d.TierOrder),
		Commitment: TierRulesCommitment{
			Tier:        tier,
			RuleCount:   len(rulesCopy),
			TierRootHex: core.ToHex(d.TierRoots[tier]),
		},
		Proof: mp,
		Rules: rulesCopy,
	}, nil
}

// VerifyTierRulesCompleteness verifies offline that `proof.Rules` is the exact, complete, untampered set
// of all rules committed at `proof.Commitment.Tier` under `expectedTopRootHex` (zero omission possible).
func VerifyTierRulesCompleteness(proof *TierRulesProof, expectedTopRootHex string) error {
	if proof == nil || proof.Proof == nil {
		return errors.New("rulesdag: nil TierRulesProof")
	}
	topRoot, err := hex.DecodeString(strings.TrimSpace(expectedTopRootHex))
	if err != nil || len(topRoot) != 32 {
		return errors.New("rulesdag: invalid expected RulesRoot")
	}
	if proof.TierCount <= 0 || proof.Index < 0 || proof.Index >= proof.TierCount {
		return errors.New("rulesdag: invalid tier index bounds")
	}
	if len(proof.Rules) != proof.Commitment.RuleCount {
		return fmt.Errorf("rulesdag: omitted or extra rules (got %d, committed %d)", len(proof.Rules), proof.Commitment.RuleCount)
	}
	rulesRoot := make([]byte, 32)
	if len(proof.Rules) > 0 {
		leaves := make([][]byte, len(proof.Rules))
		for i, rt := range proof.Rules {
			if i > 0 && proof.Rules[i-1] >= rt {
				return errors.New("rulesdag: tier rules must be canonically sorted")
			}
			rh := ComputeRuleHash(rt)
			leaves[i] = computeRulesDAGRuleLeaf(proof.Commitment.Tier, i, rh)
		}
		tr, tErr := merkle.BuildTree(leaves)
		if tErr != nil {
			return tErr
		}
		rulesRoot = tr.Root
	}
	tierRoot := computeRulesDAGTierRoot(proof.Commitment.Tier, proof.Commitment.RuleCount, rulesRoot)
	if !strings.EqualFold(core.ToHex(tierRoot), strings.TrimSpace(proof.Commitment.TierRootHex)) {
		return errors.New("rulesdag: tier root mismatch (tampered or omitted rule)")
	}
	if len(proof.Proof.Siblings) != merkle.HeightForLeafCount(proof.TierCount) {
		return errors.New("rulesdag: invalid top-tree Merkle proof height")
	}
	topLeaf := computeRulesDAGTopLeaf(proof.Index, proof.Commitment.Tier, proof.Commitment.RuleCount, tierRoot)
	if !merkle.VerifyProof(topLeaf, proof.Proof, topRoot) {
		return errors.New("rulesdag: top-tree inclusion proof failed")
	}
	return nil
}

// VerifyTierRulesCommitmentInclusion verifies that a redacted higher-tier `TierRulesCommitment`
// (`Tier`, `RuleCount`, `TierRootHex`) belongs to `expectedTopRootHex` without disclosing the plaintext rules.
func VerifyTierRulesCommitmentInclusion(proof *TierRulesProof, expectedTopRootHex string) error {
	if proof == nil || proof.Proof == nil {
		return errors.New("rulesdag: nil TierRulesProof")
	}
	topRoot, err := hex.DecodeString(strings.TrimSpace(expectedTopRootHex))
	if err != nil || len(topRoot) != 32 {
		return errors.New("rulesdag: invalid expected RulesRoot")
	}
	if proof.TierCount <= 0 || proof.Index < 0 || proof.Index >= proof.TierCount {
		return errors.New("rulesdag: invalid tier index bounds")
	}
	tierRoot, err := hex.DecodeString(strings.TrimSpace(proof.Commitment.TierRootHex))
	if err != nil || len(tierRoot) != 32 {
		return errors.New("rulesdag: invalid TierRootHex")
	}
	if len(proof.Proof.Siblings) != merkle.HeightForLeafCount(proof.TierCount) {
		return errors.New("rulesdag: invalid top-tree Merkle proof height")
	}
	topLeaf := computeRulesDAGTopLeaf(proof.Index, proof.Commitment.Tier, proof.Commitment.RuleCount, tierRoot)
	if !merkle.VerifyProof(topLeaf, proof.Proof, topRoot) {
		return errors.New("rulesdag: top-tree inclusion proof failed")
	}
	return nil
}

type ruleClauseEntry struct {
	tier   int
	clause ast.Clause
}

func (d *TieredRulesDAG) ensureClauseIndex() (map[string][]ruleClauseEntry, map[string]bool) {
	if d == nil {
		return buildClausesWithBuiltins(nil)
	}
	d.depOnce.Do(func() {
		d.clausesByHead, d.idbPreds = buildClausesWithBuiltins(d)
	})
	return d.clausesByHead, d.idbPreds
}

func (d *TieredRulesDAG) collectAllClausesWithBuiltins() (map[string][]ruleClauseEntry, map[string]bool) {
	return d.ensureClauseIndex()
}

var (
	builtinRuleClausesOnce sync.Once
	cachedBuiltinClauses   []ruleClauseEntry
)

func getBuiltinRuleClauses() []ruleClauseEntry {
	builtinRuleClausesOnce.Do(func() {
		for _, br := range BuiltinLawBookRules() {
			s := strings.TrimSpace(br)
			if s == "" {
				continue
			}
			if !strings.HasSuffix(s, ".") {
				s += "."
			}
			u, err := parse.Unit(strings.NewReader(s + "\n"))
			if err != nil {
				continue
			}
			for _, cl := range u.Clauses {
				if len(cl.Premises) > 0 {
					cachedBuiltinClauses = append(cachedBuiltinClauses, ruleClauseEntry{tier: 0, clause: cl})
				}
			}
		}
	})
	return cachedBuiltinClauses
}

func buildClausesWithBuiltins(d *TieredRulesDAG) (map[string][]ruleClauseEntry, map[string]bool) {
	byHead := make(map[string][]ruleClauseEntry, 24)
	idbPreds := make(map[string]bool, 24)
	for _, entry := range getBuiltinRuleClauses() {
		hs := entry.clause.Head.Predicate.Symbol
		idbPreds[hs] = true
		byHead[hs] = append(byHead[hs], entry)
	}
	if d == nil {
		return byHead, idbPreds
	}
	if len(d.parsedEntries) > 0 {
		for _, entry := range d.parsedEntries {
			hs := entry.clause.Head.Predicate.Symbol
			idbPreds[hs] = true
			byHead[hs] = append(byHead[hs], entry)
		}
		return byHead, idbPreds
	}
	for _, tier := range d.TierOrder {
		for _, rt := range d.RulesByTier[tier] {
			s := strings.TrimSpace(rt)
			if s == "" {
				continue
			}
			if !strings.HasSuffix(s, ".") {
				s += "."
			}
			u, err := parse.Unit(strings.NewReader(s + "\n"))
			if err != nil {
				continue
			}
			for _, cl := range u.Clauses {
				if len(cl.Premises) == 0 {
					continue
				}
				hs := cl.Head.Predicate.Symbol
				idbPreds[hs] = true
				byHead[hs] = append(byHead[hs], ruleClauseEntry{tier: tier, clause: cl})
			}
		}
	}
	return byHead, idbPreds
}

// IsIDBPredicate reports whether `pred` is defined by any rule head in TieredRulesDAG or BuiltinLawBookRules.
func (d *TieredRulesDAG) IsIDBPredicate(pred string) bool {
	_, idb := d.collectAllClausesWithBuiltins()
	return idb[strings.TrimSpace(pred)]
}

// TransitiveEDBDependenciesWithPrefix computes the sound, minimal set of EDB predicate slices/partitions
// and defining rule tiers needed to evaluate `pred(groundArgs...)` offline without omitting any upstream fact.
// Whenever the leading argument(s) of a dependent EDB predicate are bound by constants or propagated from
// `groundArgs`, it returns `BoundPrefix` so callers emit O(k + log M) zero-leakage ABoxPrefixSliceProofs
// instead of full-table PredicatePartitionProofs.
func (d *TieredRulesDAG) TransitiveEDBDependenciesWithPrefix(pred string, groundArgs []string) ([]CoveredPredRef, []int) {
	p := strings.TrimSpace(pred)
	if p == "" || strings.HasPrefix(p, ":") {
		return nil, nil
	}
	byHead, idbPreds := d.collectAllClausesWithBuiltins()
	if !idbPreds[p] {
		var bp []string
		if len(groundArgs) > 0 && strings.TrimSpace(groundArgs[0]) != "" {
			bp = []string{strings.TrimSpace(groundArgs[0])}
		}
		return []CoveredPredRef{{Predicate: p, BoundPrefix: bp}}, nil
	}

	type visitKey struct {
		pred string
		args string
	}
	visited := make(map[visitKey]bool)
	tierSet := make(map[int]bool)
	// Map EDB pred -> either unbound (true) or set of bound arg0 strings.
	unboundEDB := make(map[string]bool)
	boundEDB := make(map[string]map[string]bool)

	recordEDB := func(edbPred, boundArg0 string) {
		if edbPred == "" || strings.HasPrefix(edbPred, ":") {
			return
		}
		if unboundEDB[edbPred] {
			return
		}
		if boundArg0 == "" {
			unboundEDB[edbPred] = true
			delete(boundEDB, edbPred)
			return
		}
		m := boundEDB[edbPred]
		if m == nil {
			m = make(map[string]bool)
			boundEDB[edbPred] = m
		}
		m[boundArg0] = true
		if len(m) > 16 {
			// Cap distinct prefix fanout; collapse to single partition proof if >16 distinct prefixes.
			unboundEDB[edbPred] = true
			delete(boundEDB, edbPred)
		}
	}

	var walk func(curPred string, curArgs []string)
	walk = func(curPred string, curArgs []string) {
		vk := visitKey{pred: curPred, args: strings.Join(curArgs, "\x00")}
		if visited[vk] {
			return
		}
		visited[vk] = true

		for _, entry := range byHead[curPred] {
			if entry.tier > 0 || (d != nil && len(d.RulesByTier[0]) > 0) {
				if d != nil {
					if _, ok := d.RulesByTier[entry.tier]; ok {
						tierSet[entry.tier] = true
					}
				}
			}
			cl := entry.clause
			varMap := make(map[string]string)
			impossible := false
			for i := 0; i < len(cl.Head.Args) && i < len(curArgs); i++ {
				if curArgs[i] == "" {
					continue
				}
				switch ha := cl.Head.Args[i].(type) {
				case ast.Variable:
					if ha.Symbol != "_" {
						if prev, exists := varMap[ha.Symbol]; exists && prev != curArgs[i] {
							impossible = true
						}
						varMap[ha.Symbol] = curArgs[i]
					}
				case ast.Constant:
					if ha.String() != curArgs[i] {
						impossible = true
					}
				}
			}
			if impossible {
				continue
			}
			// Propagate simple variable equalities X = Const or X = Y in premises.
			for _, pr := range cl.Premises {
				eq, ok := pr.(ast.Eq)
				if !ok {
					continue
				}
				lv, lVar := eq.Left.(ast.Variable)
				rv, rVar := eq.Right.(ast.Variable)
				lc, lCon := eq.Left.(ast.Constant)
				rc, rCon := eq.Right.(ast.Constant)
				switch {
				case lVar && rCon && lv.Symbol != "_":
					varMap[lv.Symbol] = rc.String()
				case rVar && lCon && rv.Symbol != "_":
					varMap[rv.Symbol] = lc.String()
				case lVar && rVar:
					if v, okV := varMap[lv.Symbol]; okV && rv.Symbol != "_" {
						varMap[rv.Symbol] = v
					} else if v2, okV2 := varMap[rv.Symbol]; okV2 && lv.Symbol != "_" {
						varMap[lv.Symbol] = v2
					}
				}
			}
			resolveArg := func(bt ast.BaseTerm) string {
				switch v := bt.(type) {
				case ast.Constant:
					return v.String()
				case ast.Variable:
					return varMap[v.Symbol]
				default:
					return ""
				}
			}
			processBodyAtom := func(a ast.Atom) {
				sym := a.Predicate.Symbol
				if sym == "" || strings.HasPrefix(sym, ":") {
					return
				}
				subArgs := make([]string, len(a.Args))
				for i, arg := range a.Args {
					subArgs[i] = resolveArg(arg)
				}
				if idbPreds[sym] {
					walk(sym, subArgs)
					return
				}
				arg0 := ""
				if len(subArgs) > 0 {
					arg0 = subArgs[0]
				}
				recordEDB(sym, arg0)
			}
			for _, pr := range cl.Premises {
				switch pt := pr.(type) {
				case ast.Atom:
					processBodyAtom(pt)
				case ast.NegAtom:
					processBodyAtom(pt.Atom)
				}
			}
		}
	}

	walk(p, groundArgs)

	var outRefs []CoveredPredRef
	edbNames := make([]string, 0, len(unboundEDB)+len(boundEDB))
	for k := range unboundEDB {
		edbNames = append(edbNames, k)
	}
	for k := range boundEDB {
		edbNames = append(edbNames, k)
	}
	sort.Strings(edbNames)
	for _, name := range edbNames {
		if unboundEDB[name] {
			outRefs = append(outRefs, CoveredPredRef{Predicate: name})
			continue
		}
		arg0s := make([]string, 0, len(boundEDB[name]))
		for a0 := range boundEDB[name] {
			arg0s = append(arg0s, a0)
		}
		sort.Strings(arg0s)
		for _, a0 := range arg0s {
			outRefs = append(outRefs, CoveredPredRef{Predicate: name, BoundPrefix: []string{a0}})
		}
	}
	tiers := make([]int, 0, len(tierSet))
	for t := range tierSet {
		tiers = append(tiers, t)
	}
	sort.Ints(tiers)
	return outRefs, tiers
}
