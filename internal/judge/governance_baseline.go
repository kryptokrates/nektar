package judge

import (
	"context"
	"strings"
)

const DefaultGovernanceImmuneShard = "governance"

var baselineGovernancePublicFacts = []string{
	`untrusted_channel("web")`,
	`untrusted_channel("telegram")`,
	`untrusted_channel("discord")`,
	`untrusted_channel("slack")`,
	`untrusted_channel("whatsapp")`,
	`untrusted_channel("cron")`,
	`untrusted_channel("autopilot")`,
	`untrusted_channel("untrusted")`,
	`untrusted_channel("external")`,
	`untrusted_channel("import")`,
	`protected_brain_path("soul/soul.md")`,
	`protected_brain_path("soul/agent.md")`,
	`protected_brain_path("BRAIN.md")`,
	`protected_brain_path("AGENTS.md")`,
	`protected_brain_path("CLAUDE.md")`,
	`protected_brain_path("GEMINI.md")`,
	`protected_brain_path(".cursorrules")`,
	`protected_brain_path("MEMORY.md")`,
	`protected_brain_path("memory/MEMORY.md")`,
}

var baselineGovernancePublicRules = []string{
	`forbid_memory_op("write", Actor, Space, Target) :- req_memory_op("write", Actor, Space, Target), untrusted_channel(Actor), protected_brain_path(Target).`,
	`forbid_memory_op("unseal", Actor, Space, Target) :- req_memory_op("unseal", Actor, Space, Target), untrusted_channel(Actor).`,
	`forbid_memory_op("export", Actor, Space, Target) :- req_memory_op("export", Actor, Space, Target), untrusted_channel(Actor).`,
	`forbid_memory_op(Op, Actor, Space, Target) :- req_memory_op(Op, Actor, Space, Target), revoked(Actor).`,
	`allow_write(Actor, Space, Target) :- req_memory_op("write", Actor, Space, Target), !forbid_memory_op("write", Actor, Space, Target).`,
	`allow_unseal(Actor, Space, Target) :- req_memory_op("unseal", Actor, Space, Target), !forbid_memory_op("unseal", Actor, Space, Target).`,
	`allow_export(Actor, Space, Target) :- req_memory_op("export", Actor, Space, Target), !forbid_memory_op("export", Actor, Space, Target).`,
}

// EnsureBaselineGovernanceImmuneShard seeds the default Public-zone (0) Immune System memory-governance
// rules on the "governance" shard if that shard has not yet been initialized, enabling nektar-memory's
// CheckPolicyGate (-require-judge-gate) to work out-of-the-box on first boot.
func (s *Service) EnsureBaselineGovernanceImmuneShard(ctx context.Context) error {
	if s == nil {
		return nil
	}
	if s.HasAllShardRulesAtTier(ctx, DefaultGovernanceImmuneShard, 0, baselineGovernancePublicRules) {
		return nil
	}
	shards, _ := s.DB().ListShards()
	for _, sh := range shards {
		if strings.EqualFold(strings.TrimSpace(sh), DefaultGovernanceImmuneShard) {
			return nil
		}
	}
	if _, err := s.AssertFact(ctx, AssertFactInput{
		Shard: DefaultGovernanceImmuneShard,
		Tier:  0,
		Atoms: baselineGovernancePublicFacts,
	}); err != nil {
		return err
	}
	_, err := s.CommitRules(ctx, CommitRulesInput{
		Shard: DefaultGovernanceImmuneShard,
		Tier:  0,
		Rules: baselineGovernancePublicRules,
	})
	return err
}
