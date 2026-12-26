package judge

import (
	"context"
	"strings"

	"github.com/kryptokrates/nektar-core/lattice"
	"github.com/kryptokrates/nektar/internal/judge/gatectx"
)

const DefaultGovernanceImmuneShard = "governance"

var (
	baselineGovernancePublicFacts = gatectx.BaselineGovernancePublicFacts
	baselineGovernancePublicRules = gatectx.BaselineGovernancePublicRules
)

// EnsureBaselineGovernanceImmuneShard seeds default Public-zone (0) governance rules on first boot.
func (s *Service) EnsureBaselineGovernanceImmuneShard(ctx context.Context) error {
	if s == nil || s.HasAllShardRulesAtTier(ctx, DefaultGovernanceImmuneShard, 0, baselineGovernancePublicRules) {
		return nil
	}
	if _, err := s.AssertFact(ctx, AssertFactInput{Shard: DefaultGovernanceImmuneShard, Tier: 0, Atoms: baselineGovernancePublicFacts}); err != nil {
		return err
	}
	_, err := s.CommitRules(ctx, CommitRulesInput{Shard: DefaultGovernanceImmuneShard, Tier: 0, Rules: baselineGovernancePublicRules})
	return err
}

func (s *Service) buildRuntimeEnvForAdjudicate(in AdjudicateInput, shard string, kr *lattice.KeyRing, issuerPub string, nowUnix int64) []string {
	var issuedFallback int64
	pub := strings.ToLower(strings.TrimSpace(in.AuthenticatedCallerPubHex))
	if pub == "" && kr != nil {
		pub = strings.ToLower(strings.TrimSpace(kr.Scope.PrincipalPubHex))
	}
	if pub != "" && s != nil && s.db != nil {
		for _, rec := range s.replayAccessPasses("") {
			if rec.Status != "revoked" && strings.EqualFold(strings.TrimSpace(rec.RecipientPubHex), pub) && rec.IssuedAt > 0 {
				issuedFallback = rec.IssuedAt
			}
		}
	}
	return gatectx.BuildServerRuntimeFacts(gatectx.RuntimeEnvInput{
		Shard: shard, IssuerPubHex: issuerPub, AuthenticatedCallerPubHex: in.AuthenticatedCallerPubHex,
		AuthenticatedDockClient: in.AuthenticatedDockClient, RequireExplicitKeyRing: in.RequireExplicitKeyRing,
		HasExplicitKeyRing: in.KeyRing != nil, BoundHarness: s.resolveBoundCallerHarness(in, kr),
		IssuedAtFallback: issuedFallback, NowUnix: nowUnix, KeyRing: kr,
	})
}
