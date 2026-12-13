package reasoning

import (
	"encoding/hex"
	"errors"
	"fmt"
	"sort"
	"strings"

	"codeberg.org/TauCeti/mangle-go/analysis"
	"codeberg.org/TauCeti/mangle-go/ast"
	"codeberg.org/TauCeti/mangle-go/parse"

	"github.com/kryptokrates/nektar/internal/core"
)

// RuleInclusionProof proves one canonical Horn-clause rule belongs to a tier's Merkle root.
type RuleInclusionProof struct {
	Tier      int               `json:"tier"`
	Index     int               `json:"index"`
	RuleCount int               `json:"ruleCount"`
	RuleText  string            `json:"ruleText"`
	RuleHash  string            `json:"ruleHash"`
	LeafHex   string            `json:"leafHex"`
	Proof     *core.MerkleProof `json:"proof"`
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
	Proof      *core.MerkleProof   `json:"proof"`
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
	if len(u.Clauses) != 1 {
		return "", parse.SourceUnit{}, fmt.Errorf("rulesdag: rule %q must contain exactly 1 clause", rt)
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
	normByTier := make(map[int][]string, len(tierOrder))
	totalRules := 0

	for _, tier := range tierOrder {
		seen := make(map[string]bool)
		var normRules []string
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
			combined.Clauses = append(combined.Clauses, u.Clauses...)
			combined.Decls = append(combined.Decls, u.Decls...)
			totalRules++
		}
		if totalRules > MaxMangleRules {
			return nil, fmt.Errorf("rulesdag: rule count %d exceeds max %d", totalRules, MaxMangleRules)
		}
		sort.Strings(normRules)
		normByTier[tier] = normRules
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
			tree, err := core.BuildTree(leaves)
			if err != nil {
				return nil, fmt.Errorf("rulesdag: build tier %d tree: %w", tier, err)
			}
			rulesRoot = tree.Root
			for i, cr := range committed {
				mp, pErr := core.ComputeMerkleProof(leaves, i)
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
	if len(topLeaves) > 0 {
		tr, err := core.BuildTree(topLeaves)
		if err != nil {
			return nil, fmt.Errorf("rulesdag: build top tree: %w", err)
		}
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
	mp, err := core.ComputeMerkleProof(d.TopLeaves, idx)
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
		tr, tErr := core.BuildTree(leaves)
		if tErr != nil {
			return tErr
		}
		rulesRoot = tr.Root
	}
	tierRoot := computeRulesDAGTierRoot(proof.Commitment.Tier, proof.Commitment.RuleCount, rulesRoot)
	if !strings.EqualFold(core.ToHex(tierRoot), strings.TrimSpace(proof.Commitment.TierRootHex)) {
		return errors.New("rulesdag: tier root mismatch (tampered or omitted rule)")
	}
	if len(proof.Proof.Siblings) != core.HeightForLeafCount(proof.TierCount) {
		return errors.New("rulesdag: invalid top-tree Merkle proof height")
	}
	topLeaf := computeRulesDAGTopLeaf(proof.Index, proof.Commitment.Tier, proof.Commitment.RuleCount, tierRoot)
	if !core.VerifyProof(topLeaf, proof.Proof, topRoot) {
		return errors.New("rulesdag: top-tree inclusion proof failed")
	}
	return nil
}
