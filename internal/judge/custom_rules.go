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
	if !target.Paused {
		if err := s.deactivateCustomRuleClauses(ctx, target, toRemove); err != nil {
			return nil, err
		}
	}
	target.Revoked, target.RevokedAt = true, time.Now().Unix()
	if err := s.saveOwnerCustomRuleEvent(ctx, *target); err != nil {
		return nil, err
	}
	return target, nil
}

// ToggleOwnerCustomRule non-destructively pauses or re-enables a reversible Context custom rule.
func (s *Service) ToggleOwnerCustomRule(ctx context.Context, ruleID string, enabled bool) (*OwnerCustomRule, error) {
	if s == nil {
		return nil, errors.New("judge: service unavailable")
	}
	target, toRemove, err := ilangpack.SplitCustomRuleForRevoke(s.loadAllOwnerCustomRules(), ruleID)
	if err != nil {
		return nil, err
	}
	if target.Revoked {
		return nil, fmt.Errorf("custom rule %q has been deleted", ruleID)
	}
	if !enabled && ilangpack.IsCustomRulePublicLock(*target) {
		return nil, ilangpack.ErrPublicLockImmutable
	}
	if enabled == !target.Paused {
		return target, nil
	}
	if !enabled {
		if err := s.deactivateCustomRuleClauses(ctx, target, toRemove); err != nil {
			return nil, err
		}
		target.Paused, target.PausedAt = true, time.Now().Unix()
		target.LawRules, target.PolicyRules = nil, nil
		return target, s.saveOwnerCustomRuleEvent(ctx, *target)
	}
	sh := strings.TrimSpace(target.Shard)
	if sh == "" {
		sh = "safety"
	}
	unit, _, err := ilangpack.CompileDraftPreviewForScope(sh, target.Scope, target.ILangSource, "en")
	if err != nil {
		return nil, err
	}
	tShard := strings.TrimSpace(target.TargetShard)
	if tShard == "" {
		tShard = "safety"
	}
	newGen := ilangpack.NewRandomID("cgen_")
	cc, err := s.commitCompiledCustomClauses(ctx, tShard, target.Scope, newGen, target.ILangSource, unit)
	if err != nil {
		return nil, err
	}
	target.Paused, target.PausedAt, target.ActiveGenID = false, 0, newGen
	target.PolicyRules, target.LawRules = cc.policyRules, cc.lawRules
	return target, s.saveOwnerCustomRuleEvent(ctx, *target)
}

func (s *Service) deactivateCustomRuleClauses(ctx context.Context, target *OwnerCustomRule, toRemove []string) error {
	targetShard := strings.TrimSpace(target.TargetShard)
	if targetShard == "" {
		targetShard = "safety"
	}
	genID := strings.TrimSpace(target.ActiveGenID)
	if genID == "" {
		genID = target.RuleID
	}
	if len(target.LawRules) > 0 {
		revAtom := fmt.Sprintf("revoked_custom_rule(%s)", strconv.Quote(genID))
		shards := []string{targetShard}
		if target.Scope == "system" && targetShard != DefaultGovernanceImmuneShard {
			shards = append(shards, DefaultGovernanceImmuneShard)
		}
		for _, sh := range shards {
			if _, err := s.AssertFact(ctx, AssertFactInput{Shard: sh, Tier: 0, Domain: "general", Atoms: []string{revAtom}}); err != nil {
				return fmt.Errorf("assert custom rule revocation fact (%s): %w", sh, err)
			}
		}
	}
	if len(toRemove) > 0 {
		if _, err := s.CommitPolicy(ctx, CommitPolicyInput{Merge: true, RemoveRules: toRemove}); err != nil {
			return fmt.Errorf("remove deactivated custom rule from PolicyDAG: %w", err)
		}
	}
	return nil
}
