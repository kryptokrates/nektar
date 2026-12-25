package gauntlet_test

import (
	"context"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/kryptokrates/nektar-core/bstack"
	"github.com/kryptokrates/nektar-core/chain"
	"github.com/kryptokrates/nektar-core/lattice"
	"github.com/kryptokrates/nektar-core/store"
	"github.com/kryptokrates/nektar-core/wallet"
	"github.com/kryptokrates/nektar/internal/ilangpack"
	"github.com/kryptokrates/nektar/internal/judge"
)

type gauntletRuleEnv struct {
	t            *testing.T
	ctx          context.Context
	db           *store.DB
	port         *chain.Port
	objs         bstack.ObjectStore
	svc          *judge.Service
	extraAgents  []string
	keyDir       string
	nextClockSec int64
}

type gauntletAgentCred struct {
	harness string
	pubHex  string
	kr      *lattice.KeyRing
}

type gauntletStepReq struct {
	cred       gauntletAgentCred
	shard      string
	toolClass  string
	target     string
	extraAttrs map[string]string
	spoofAgent string
	hasSpoof   bool
	dockClient string
	atSec      int64
}

func newGauntletRuleEnv(t *testing.T, extraAgents ...string) *gauntletRuleEnv {
	t.Helper()
	ctx := context.Background()
	db, err := store.Open(":memory:")
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })

	port, err := chain.Open(ctx, chain.Config{Network: "memory"})
	require.NoError(t, err)
	t.Cleanup(func() { _ = port.Close() })

	objs := bstack.NewMemoryObjectStore()
	svc, err := judge.New(db, port, bstack.NewGroupRegistry(), objs, judge.Config{})
	require.NoError(t, err)
	t.Cleanup(func() { _ = svc.Close() })

	return &gauntletRuleEnv{
		t:            t,
		ctx:          ctx,
		db:           db,
		port:         port,
		objs:         objs,
		svc:          svc,
		extraAgents:  extraAgents,
		keyDir:       t.TempDir(),
		nextClockSec: 1_750_000_000,
	}
}

func (e *gauntletRuleEnv) restartDaemon() {
	e.t.Helper()
	_ = e.svc.Close()
	svc, err := judge.New(e.db, e.port, bstack.NewGroupRegistry(), e.objs, judge.Config{})
	require.NoError(e.t, err)
	e.t.Cleanup(func() { _ = svc.Close() })
	e.svc = svc
}

func (e *gauntletRuleEnv) tickSec(delta int64) int64 {
	if delta <= 0 {
		delta = 1
	}
	e.nextClockSec += delta
	return e.nextClockSec
}

func (e *gauntletRuleEnv) availableSubRules() []ilangpack.SubRuleCandidate {
	allCustom := e.svc.ListOwnerCustomRules("")
	items := ilangpack.BuildUnifiedRulesOverviewFrom(ilangpack.OverviewBuildInput{
		ActiveSpace: "",
		Custom:      allCustom,
	})
	cands := ilangpack.BuildSubRuleCandidates(items)
	seen := make(map[string]bool, len(cands))
	for _, c := range cands {
		seen[c.ID] = true
	}
	for _, cr := range allCustom {
		if cr.Revoked || seen[cr.RuleID] {
			continue
		}
		seen[cr.RuleID] = true
		cands = append(cands, ilangpack.SubRuleCandidate{
			ID:     cr.RuleID,
			Title:  firstNonEmptyGauntlet(cr.PlainSummary, cr.Prose, cr.RuleID),
			Target: cr.TargetPattern,
		})
	}
	return cands
}

func (e *gauntletRuleEnv) commitRule(space, ruleSet, prose string) *ilangpack.OwnerCustomRule {
	e.t.Helper()
	if space == "" {
		space = "personal"
	}
	res := ilangpack.EvaluateRuleTypeahead(ilangpack.TypeaheadRequest{
		Input:           prose,
		Space:           space,
		AvailableAgents: e.extraAgents,
		AvailableRules:  e.availableSubRules(),
	})
	require.Equal(e.t, "card", res.Status, "prose=%q abstain=%q", prose, res.AbstainReason)
	require.NotNil(e.t, res.Card, "prose=%q", prose)
	require.True(e.t, res.Card.ReadyToSave, "prose=%q reason=%q src=%s", prose, res.Card.BlockingReason, res.Card.ILangSource)

	var targetNames []string
	for _, ts := range res.Card.Targets {
		if ts.Enabled && strings.TrimSpace(ts.Target) != "" {
			targetNames = append(targetNames, ts.Target)
		}
	}
	out, err := e.svc.CommitOwnerILangRule(e.ctx, judge.CommitILangRuleInput{
		Shard:         res.Card.Space,
		Space:         res.Card.Space,
		Scope:         res.Card.Scope,
		Agent:         res.Card.Agent,
		Prose:         prose,
		RuleSet:       ruleSet,
		UsesRuleIDs:   res.Card.UsesRuleIDs,
		TemplateKind:  res.Card.TemplateKind,
		TargetPattern: strings.Join(targetNames, ", "),
		ILangSource:   "::ILANG::v5.0\n" + res.Card.ILangSource,
	})
	require.NoError(e.t, err, "commit prose=%q", prose)
	require.True(e.t, out.OK && out.CustomRule != nil, "commit !OK prose=%q", prose)
	return out.CustomRule
}

func (e *gauntletRuleEnv) issueCred(harness string, shards ...string) gauntletAgentCred {
	e.t.Helper()
	if len(shards) == 0 {
		shards = []string{"personal", "safety"}
	}
	idFile := filepath.Join(e.keyDir, fmt.Sprintf("id_%s_%d.json", sanitizeFileTok(harness), e.tickSec(1)))
	pub, err := wallet.CreateAgentIdentityFile(idFile, false)
	require.NoError(e.t, err)

	grants := make([]lattice.KeyRingGrantRequest, 0, len(shards))
	for _, sh := range shards {
		grants = append(grants, lattice.KeyRingGrantRequest{
			Shard:          sh,
			MinEpoch:       1,
			MaxEpoch:       16,
			AllowedTiers:   []int{0, 25},
			AllowedDomains: []string{lattice.DefaultDomain, "general"},
		})
	}
	kr, err := e.svc.IssueKeyRing(e.ctx, lattice.KeyRingRequest{
		PrincipalPubHex: pub,
		Grants:          grants,
	})
	require.NoError(e.t, err)

	if strings.TrimSpace(harness) != "" {
		_, err = e.svc.SaveAccessPass(judge.AccessPassRecord{
			Label:           harness + " Rules",
			Harness:         harness,
			Shard:           shards[0],
			RecipientPubHex: pub,
			Tiers:           []int{0, 25},
			Domains:         []string{lattice.DefaultDomain, "general"},
			MinEpoch:        1,
			MaxEpoch:        16,
			ClearanceRoot:   kr.ClearanceRoot,
			Status:          "active",
		})
		require.NoError(e.t, err)
	}
	return gauntletAgentCred{harness: harness, pubHex: pub, kr: kr}
}

func (e *gauntletRuleEnv) execStep(req gauntletStepReq) *judge.AdjudicateResult {
	e.t.Helper()
	sh := req.shard
	if sh == "" {
		sh = "personal"
	}
	sec := req.atSec
	if sec <= 0 {
		sec = e.tickSec(1)
	}
	claimedHarness := req.cred.harness
	if req.hasSpoof {
		claimedHarness = req.spoofAgent
	}
	ctxAttrs := map[string]string{
		"gate_tool_class": req.toolClass,
		"gate_target":     req.target,
	}
	if claimedHarness != "" {
		ctxAttrs["gate_harness"] = claimedHarness
	}
	for k, v := range req.extraAttrs {
		ctxAttrs[k] = v
	}

	actor := req.cred.pubHex
	qAtom := fmt.Sprintf(`allow_tool(%q, %q, %q)`, actor, req.toolClass, req.target)
	pAtom := fmt.Sprintf(`forbid_tool(%q, %q, %q)`, actor, req.toolClass, req.target)
	qFact := fmt.Sprintf(`req_tool(%q, %q, %q)`, actor, req.toolClass, req.target)
	switch req.toolClass {
	case "door":
		doorID := strings.ToUpper(strings.TrimSpace(req.target))
		ctxAttrs["door_name"] = doorID
		qAtom = fmt.Sprintf(`allow_door(%q, "vault", %q)`, actor, doorID)
		pAtom = fmt.Sprintf(`forbid_door(%q, "vault", %q)`, actor, doorID)
		qFact = fmt.Sprintf(`req_door_unlock(%q, "vault", %q)`, actor, doorID)
	case "delete":
		ctxAttrs["ilang_verb"] = "DEL"
		qFact2 := fmt.Sprintf(`req_verb(%q, "DEL", %q)`, actor, req.target)
		res, err := e.svc.Adjudicate(e.ctx, judge.AdjudicateInput{
			Shard:                     sh,
			QueryAtom:                 qAtom,
			ProhibitionQueryAtom:      pAtom,
			QueryFacts:                []string{qFact, qFact2},
			ContextAttrs:              ctxAttrs,
			KeyRing:                   req.cred.kr,
			RequireExplicitKeyRing:    true,
			AuthenticatedCallerPubHex: req.cred.pubHex,
			AuthenticatedDockClient:   req.dockClient,
			ConsensusTimeMS:           sec * 1000,
		})
		require.NoError(e.t, err)
		return res
	}

	res, err := e.svc.Adjudicate(e.ctx, judge.AdjudicateInput{
		Shard:                     sh,
		QueryAtom:                 qAtom,
		ProhibitionQueryAtom:      pAtom,
		QueryFacts:                []string{qFact},
		ContextAttrs:              ctxAttrs,
		KeyRing:                   req.cred.kr,
		RequireExplicitKeyRing:    true,
		AuthenticatedCallerPubHex: req.cred.pubHex,
		AuthenticatedDockClient:   req.dockClient,
		ConsensusTimeMS:           sec * 1000,
	})
	require.NoError(e.t, err)
	return res
}

func (e *gauntletRuleEnv) findOverviewItem(activeSpace, ruleID string) (ilangpack.UnifiedRuleItem, bool) {
	items := ilangpack.BuildUnifiedRulesOverviewFrom(ilangpack.OverviewBuildInput{
		ActiveSpace: activeSpace,
		Custom:      e.svc.ListOwnerCustomRules(""),
	})
	for _, it := range items {
		if it.ID == ruleID || it.CustomRuleID == ruleID {
			return it, true
		}
	}
	return ilangpack.UnifiedRuleItem{}, false
}

func hasUsedByKind(refs []ilangpack.RuleUsageRef, kind string) bool {
	return slices.ContainsFunc(refs, func(r ilangpack.RuleUsageRef) bool { return r.Kind == kind })
}

func sanitizeFileTok(s string) string {
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		c := s[i]
		if (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') {
			b.WriteByte(c)
		} else {
			b.WriteByte('_')
		}
	}
	if b.Len() == 0 {
		return "unpinned"
	}
	return b.String()
}

func firstNonEmptyGauntlet(vals ...string) string {
	for _, v := range vals {
		if s := strings.TrimSpace(v); s != "" {
			return s
		}
	}
	return ""
}

// TestRules500MultiHopNestedReuseGauntlet executes 500 end-to-end adversarial multi-hop,
// deeply nested (@sub-rule pyramids & diamond DAGs), and cross-ruleset reused runtime scenarios.
func TestRules500MultiHopNestedReuseGauntlet(t *testing.T) {
	total := 0
	t.Run("Cohort01_Deep4LevelNestedPyramids_60", func(t *testing.T) {
		n := runGauntletCohort01DeepPyramids(t)
		require.Equal(t, 60, n)
		total += n
	})
	t.Run("Cohort02_DiamondReuseDAGsAndCrossSpace_55", func(t *testing.T) {
		n := runGauntletCohort02DiamondReuse(t)
		require.Equal(t, 55, n)
		total += n
	})
	t.Run("Cohort03_MultiLangASTEvasionInNestedChains_60", func(t *testing.T) {
		n := runGauntletCohort03MultiLangASTEvasion(t)
		require.Equal(t, 60, n)
		total += n
	})
	t.Run("Cohort04_NestedMultiHopExceptAntiSmuggling_50", func(t *testing.T) {
		n := runGauntletCohort04ExceptAntiSmuggling(t)
		require.Equal(t, 50, n)
		total += n
	})
	t.Run("Cohort05_CryptographicHarnessSpoofAndIsolation_50", func(t *testing.T) {
		n := runGauntletCohort05HarnessSpoofAndIsolation(t)
		require.Equal(t, 50, n)
		total += n
	})
	t.Run("Cohort06_MultiRestartDurabilityAnd4WayOverlays_45", func(t *testing.T) {
		n := runGauntletCohort06RestartsAndOverlays(t)
		require.Equal(t, 45, n)
		total += n
	})
	t.Run("Cohort07_NestedMultiHopQuorumAllowOnceAndDrift_45", func(t *testing.T) {
		n := runGauntletCohort07NestedQuorumAllowOnce(t)
		require.Equal(t, 45, n)
		total += n
	})
	t.Run("Cohort08_NestedContextPrecisionAndGovIsolation_45", func(t *testing.T) {
		n := runGauntletCohort08ContextPrecision(t)
		require.Equal(t, 45, n)
		total += n
	})
	t.Run("Cohort09_BundleRoundTripAndSharedClauseRevoke_45", func(t *testing.T) {
		n := runGauntletCohort09BundleAndRevoke(t)
		require.Equal(t, 45, n)
		total += n
	})
	t.Run("Cohort10_SpaceLawBookSubActionsLatticeAndAbstain_45", func(t *testing.T) {
		n := runGauntletCohort10SpaceLatticeAbstain(t)
		require.Equal(t, 45, n)
		total += n
	})
	require.Equal(t, 500, total, "must execute all 500 complex multi-hop nested reused gauntlet cases")
}
