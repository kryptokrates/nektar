package judge

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/kryptokrates/nektar/internal/ilangpack"
)

const kindOwnerCustomRule = "owner-custom-rule"

// OwnerCustomRule aliases ilangpack.OwnerCustomRule for judge and server callers.
type OwnerCustomRule = ilangpack.OwnerCustomRule

func (s *Service) saveOwnerCustomRuleEvent(ctx context.Context, rec OwnerCustomRule) error {
	if s == nil {
		return errors.New("judge: service unavailable")
	}
	return s.appendKeyedStateFrag(ctx, PoliciesShard, kindOwnerCustomRule, rec.RuleID, rec)
}

func (s *Service) loadAllOwnerCustomRules() []OwnerCustomRule {
	if s == nil || s.db == nil {
		return nil
	}
	byID := make(map[string]OwnerCustomRule)
	var order []string
	s.replayStateFrags(PoliciesShard, kindOwnerCustomRule, func(_ string, payload json.RawMessage) {
		var rec OwnerCustomRule
		if json.Unmarshal(payload, &rec) != nil || rec.RuleID == "" {
			return
		}
		if _, seen := byID[rec.RuleID]; !seen {
			order = append(order, rec.RuleID)
		}
		byID[rec.RuleID] = rec
	})
	out := make([]OwnerCustomRule, 0, len(order))
	for _, id := range slices.Backward(order) {
		out = append(out, byID[id])
	}
	return out
}

// ListOwnerCustomRules returns all owner-added custom rules applicable to shard.
func (s *Service) ListOwnerCustomRules(shard string) []OwnerCustomRule {
	return ilangpack.FilterApplicableCustomRules(s.loadAllOwnerCustomRules(), shard)
}

// RevokeOwnerCustomRule performs an append-only revocation of an owner-added custom rule.
func (s *Service) RevokeOwnerCustomRule(ctx context.Context, ruleID string) (*OwnerCustomRule, error) {
	if s == nil {
		return nil, errors.New("judge: service unavailable")
	}
	target, toRemove, err := ilangpack.SplitCustomRuleForRevoke(s.loadAllOwnerCustomRules(), ruleID)
	if err != nil || target.Revoked {
		return target, err
	}
	targetShard := strings.TrimSpace(target.TargetShard)
	if targetShard == "" {
		targetShard = "safety"
	}
	if len(target.LawRules) > 0 {
		revAtom := fmt.Sprintf("revoked_custom_rule(%s)", strconv.Quote(target.RuleID))
		if _, err := s.AssertFact(ctx, AssertFactInput{Shard: targetShard, Tier: 0, Domain: "general", Atoms: []string{revAtom}}); err != nil {
			return nil, fmt.Errorf("assert custom rule revocation fact: %w", err)
		}
	}
	if len(toRemove) > 0 {
		if _, err := s.CommitPolicy(ctx, CommitPolicyInput{Merge: true, RemoveRules: toRemove}); err != nil {
			return nil, fmt.Errorf("remove revoked custom rule from PolicyDAG: %w", err)
		}
	}
	target.Revoked, target.RevokedAt = true, time.Now().Unix()
	if err := s.saveOwnerCustomRuleEvent(ctx, *target); err != nil {
		return nil, err
	}
	return target, nil
}
