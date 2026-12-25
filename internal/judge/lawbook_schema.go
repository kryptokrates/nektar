package judge

import (
	"context"
	"encoding/hex"
	"fmt"
	"strings"
	"time"

	"github.com/kryptokrates/nektar-core/lattice"
	"github.com/kryptokrates/nektar/internal/judge/gatectx"
)

// LawBookSchema is a compact, GGM-bounded structural view of a Rules shard designed for fast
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
	return explicitKR, hex.EncodeToString(signPub.Compressed()), gatectx.MaxGrantedTierForShard(explicitKR, shard), nil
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
	stats := gatectx.SummarizeShardSchema(snap.RulesByTier, snap.BridgeRuleSet, snap.FactsByTier)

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
		FactCount:      stats.FactCount,
		RuleCount:      stats.RuleCount,
		Predicates:     stats.Predicates,
		Prohibitions:   stats.Prohibitions,
		RequiredInputs: stats.RequiredInputs,
		RulesByTier:    stats.RulesByTier,
		SampleFacts:    stats.SampleFacts,
	}, nil
}
