package memory

import (
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"log"
	"maps"
	"sort"
	"strings"
	"time"

	"github.com/kryptokrates/nektar-core/core"
	"github.com/kryptokrates/nektar-core/ilangcore"
	"github.com/kryptokrates/nektar-core/lattice"
	"github.com/kryptokrates/nektar-core/store"
	"github.com/kryptokrates/nektar/internal/policy"
	"github.com/kryptokrates/nektar/internal/reasoning"
	"github.com/kryptokrates/nektar/internal/render"
)

const ownerKeyRingCacheTTL = 5 * time.Minute

type cachedOwnerKeyRing struct {
	kr           *lattice.KeyRing
	issuerPubHex string
	expiresAt    time.Time
}

// tiersUpTo returns the sorted CLKA clearance tiers <= maxTier (always including L0 for
// prohibition monotonicity). When maxTier is nil, nil is returned so IssueOwnerKeyRing
// defaults to all standard tiers [0, 25, 50, 80, 100].
func tiersUpTo(maxTier *int) ([]int, error) {
	if maxTier == nil {
		return nil, nil
	}
	mt := *maxTier
	if mt < 0 || mt > 100 {
		return nil, fmt.Errorf("memory: maxTier must be between 0 and 100 (got %d)", mt)
	}
	base := []int{0, 25, 50, 80, 100}
	seen := map[int]bool{0: true}
	out := []int{0}
	for _, t := range base {
		if t <= mt && !seen[t] {
			seen[t] = true
			out = append(out, t)
		}
	}
	if !seen[mt] {
		out = append(out, mt)
	}
	sort.Ints(out)
	return out, nil
}

// collectOwnerShardDomains gathers the sorted active domains for shard using an O(1) in-memory
// cache (invalidated on shard writes and epoch/domain changes) so repeated adjudications never
// perform a full SQLite ListFragments scan + KeyedMeta JSON unmarshal on every call.
func (s *Service) collectOwnerShardDomains(shard string) []string {
	s.ownerKRMu.Lock()
	if cached, ok := s.shardDomainsCache[shard]; ok && len(cached) > 0 {
		out := append([]string(nil), cached...)
		s.ownerKRMu.Unlock()
		return out
	}
	s.ownerKRMu.Unlock()

	domSet := map[string]bool{lattice.DefaultDomain: true}
	if s.lattice != nil {
		for _, d := range s.lattice.ShardDomains(shard) {
			if clean := strings.TrimSpace(d); clean != "" {
				domSet[clean] = true
			}
		}
	}
	if s.db != nil {
		if recs, err := s.db.ListFragments(shard); err == nil {
			for _, r := range recs {
				if r.Forgotten {
					continue
				}
				if env, ok := unmarshalSealedLatticeEnvelope(r.KeyedMeta); ok && strings.TrimSpace(env.Domain) != "" {
					domSet[strings.TrimSpace(env.Domain)] = true
				}
			}
		}
	}
	domains := make([]string, 0, len(domSet))
	for d := range domSet {
		domains = append(domains, d)
	}
	sort.Strings(domains)

	s.ownerKRMu.Lock()
	if s.shardDomainsCache == nil {
		s.shardDomainsCache = make(map[string][]string, 16)
	}
	if len(s.shardDomainsCache) > 256 {
		clear(s.shardDomainsCache)
	}
	s.shardDomainsCache[shard] = append([]string(nil), domains...)
	s.ownerKRMu.Unlock()
	return domains
}

// InvalidateOwnerKeyRingCache clears cached local operator KeyRings and compiled shard snapshots (all shards when shard == "").
func (s *Service) InvalidateOwnerKeyRingCache(shard string) {
	if s == nil {
		return
	}
	s.InvalidateCompiledShardCache(shard)
	s.ownerKRMu.Lock()
	defer s.ownerKRMu.Unlock()
	if shard == "" {
		clear(s.ownerKRCache)
		clear(s.shardDomainsCache)
		return
	}
	delete(s.shardDomainsCache, shard)
	if s.ownerKRCache == nil {
		return
	}
	prefix := shard + "|"
	for k := range s.ownerKRCache {
		if strings.HasPrefix(k, prefix) {
			delete(s.ownerKRCache, k)
		}
	}
}

// getOrIssueOwnerKeyRing returns a cryptographically genuine GGM KeyRing for local operator
// adjudication bounded to tiers <= maxTier (or all standard tiers when maxTier == nil).
// Cached in-process keyed by (shard, maxTier, currentEpoch, revocationSMTRoot, activeDomains)
// with a short TTL so repeated adjudications avoid redundant wallet signing IPC roundtrips
// (especially important under --wallet client / BSV Desktop) while never serving stale epochs
// or revoked keys.
// cloneKeyRing returns a deep copy of kr so concurrent AdjudicateBatch goroutines
// never share mutable slice or map backing arrays from ownerKRCache.
func cloneKeyRing(kr *lattice.KeyRing) *lattice.KeyRing {
	if kr == nil {
		return nil
	}
	cp := *kr
	if len(kr.Scope.Grants) > 0 {
		cp.Scope.Grants = make([]lattice.ClearanceGrantScope, len(kr.Scope.Grants))
		for i, g := range kr.Scope.Grants {
			cg := g
			if len(g.AllowedTiers) > 0 {
				cg.AllowedTiers = append([]int(nil), g.AllowedTiers...)
			}
			if len(g.AllowedDomains) > 0 {
				cg.AllowedDomains = append([]string(nil), g.AllowedDomains...)
			}
			cp.Scope.Grants[i] = cg
		}
	}
	if len(kr.Grants) > 0 {
		cp.Grants = make([]lattice.ClearanceGrant, len(kr.Grants))
		for i, g := range kr.Grants {
			cg := g
			if len(g.Scope.AllowedTiers) > 0 {
				cg.Scope.AllowedTiers = append([]int(nil), g.Scope.AllowedTiers...)
			}
			if len(g.Scope.AllowedDomains) > 0 {
				cg.Scope.AllowedDomains = append([]string(nil), g.Scope.AllowedDomains...)
			}
			if len(g.TierEpochSeeds) > 0 {
				cg.TierEpochSeeds = make(map[int][]lattice.GGMSubtreeSeed, len(g.TierEpochSeeds))
				for k, seeds := range g.TierEpochSeeds {
					cg.TierEpochSeeds[k] = append([]lattice.GGMSubtreeSeed(nil), seeds...)
				}
			}
			if len(g.DomainEpochSeeds) > 0 {
				cg.DomainEpochSeeds = make(map[string][]lattice.GGMSubtreeSeed, len(g.DomainEpochSeeds))
				for k, seeds := range g.DomainEpochSeeds {
					cg.DomainEpochSeeds[k] = append([]lattice.GGMSubtreeSeed(nil), seeds...)
				}
			}
			cp.Grants[i] = cg
		}
	}
	return &cp
}

func (s *Service) getOrIssueOwnerKeyRing(ctx context.Context, shard string, maxTier *int) (*lattice.KeyRing, string, error) {
	tiers, err := tiersUpTo(maxTier)
	if err != nil {
		return nil, "", err
	}
	maxTierKey := -1
	if maxTier != nil {
		maxTierKey = *maxTier
	}
	var curEpoch uint64 = 1
	if s.lattice != nil {
		if ep := s.lattice.CurrentEpoch(shard); ep > 0 {
			curEpoch = ep
		}
	}
	revRoot := s.RevocationSMTRoot()
	domains := s.collectOwnerShardDomains(shard)
	cacheKey := fmt.Sprintf("%s|%d|%d|%s|%s", shard, maxTierKey, curEpoch, revRoot, strings.Join(domains, ","))

	now := time.Now()
	s.ownerKRMu.Lock()
	if entry, ok := s.ownerKRCache[cacheKey]; ok && entry.kr != nil && now.Before(entry.expiresAt) {
		cloned := cloneKeyRing(entry.kr)
		pub := entry.issuerPubHex
		s.ownerKRMu.Unlock()
		return cloned, pub, nil
	}
	s.ownerKRMu.Unlock()

	signPub, err := s.port.SigningPubKey(ctx)
	if err != nil {
		return nil, "", fmt.Errorf("memory: signing pubkey unavailable: %w", err)
	}
	issuerPubHex := hex.EncodeToString(signPub.Compressed())
	kr, err := s.IssueOwnerKeyRing(ctx, shard, 1, curEpoch, tiers, domains)
	if err != nil {
		return nil, "", err
	}

	s.ownerKRMu.Lock()
	if s.ownerKRCache == nil {
		s.ownerKRCache = make(map[string]cachedOwnerKeyRing, 8)
	}
	// Cap cache size defensively to prevent unbounded growth across many ephemeral test shards.
	if len(s.ownerKRCache) > 128 {
		clear(s.ownerKRCache)
	}
	s.ownerKRCache[cacheKey] = cachedOwnerKeyRing{
		kr:           cloneKeyRing(kr),
		issuerPubHex: issuerPubHex,
		expiresAt:    now.Add(ownerKeyRingCacheTTL),
	}
	s.ownerKRMu.Unlock()
	return kr, issuerPubHex, nil
}

// AdjudicateBatchQuery is one query entry inside AdjudicateBatchInput.
type AdjudicateBatchQuery struct {
	QueryAtom            string                   `json:"queryAtom"`
	ProhibitionQueryAtom string                   `json:"prohibitionQueryAtom,omitempty"`
	QueryFacts           []string                 `json:"queryFacts,omitempty"`
	PolicyAction         string                   `json:"policyAction,omitempty"`
	PolicyResource       *policy.Resource         `json:"policyResource,omitempty"`
	ContextAttrs         map[string]string        `json:"contextAttrs,omitempty"`
	ILangJudgeBlock      string                   `json:"ilangJudgeBlock,omitempty"`
	ILangVectorBPS       map[string]int64         `json:"ilangVectorBps,omitempty"`
	PresentationPlan     *render.PresentationPlan `json:"presentationPlan,omitempty"`
}

// AdjudicateBatchInput evaluates multiple ground queries against one shared Law Book snapshot
// and one resolved CLKA/GGM KeyRing in a single MCP/service roundtrip.
type AdjudicateBatchInput struct {
	Shard                     string                 `json:"shard"`
	Queries                   []AdjudicateBatchQuery `json:"queries"`
	KeyRing                   *lattice.KeyRing       `json:"keyRing,omitempty"`
	MaxTier                   *int                   `json:"maxTier,omitempty"`
	SimulatePassID            string                 `json:"simulatePassId,omitempty"`
	AtAnchor                  *int64                 `json:"atAnchor,omitempty"`
	PolicyPrincipal           *policy.Principal      `json:"policyPrincipal,omitempty"`
	ContextAttrs              map[string]string      `json:"contextAttrs,omitempty"`
	Delegations               []reasoning.Delegation `json:"delegations,omitempty"`
	ConsensusTimeMS           int64                  `json:"consensusTimeMs,omitempty"`
	MaxDisclosedTier          *int                   `json:"maxDisclosedTier,omitempty"`
	ExportBundle              *bool                  `json:"exportBundle,omitempty"`
	Anchor                    bool                   `json:"anchor,omitempty"`
	RequireExplicitKeyRing    bool                   `json:"-"`
	AuthenticatedCallerPubHex string                 `json:"-"`
	ZeroRetention             bool                   `json:"-"`
	PaidTxID                  string                 `json:"-"`
	PaidSats                  uint64                 `json:"-"`
}

// AdjudicateBatchResult is the compact multi-verdict output of AdjudicateBatch.
type AdjudicateBatchResult struct {
	Ledger        string              `json:"ledger"`
	Shard         string              `json:"shard"`
	Count         int                 `json:"count"`
	MaxTier       *int                `json:"maxTier,omitempty"`
	ClearanceRoot string              `json:"clearanceRoot"`
	AnchorTxID    string              `json:"anchorTxid,omitempty"`
	Results       []*AdjudicateResult `json:"results"`
	TruthNote     string              `json:"truthNote"`
}

// AdjudicateBatch evaluates len(in.Queries) ground queries in one pass, loading the encrypted
// Law Book snapshot and resolving the KeyRing once while still recording an individual signed
// AdjudicationTransition and nektarr1.* receipt per query.
func (s *Service) AdjudicateBatch(ctx context.Context, in AdjudicateBatchInput) (*AdjudicateBatchResult, error) {
	if len(in.Queries) == 0 {
		return nil, errors.New("memory: adjudicate batch requires at least one query")
	}
	if len(in.Queries) > 32 {
		return nil, fmt.Errorf("memory: adjudicate batch supports at most 32 queries per call (got %d)", len(in.Queries))
	}
	shard := strings.TrimSpace(in.Shard)
	if shard == "" {
		shard = "default"
	}
	if err := ValidateShardName(shard, false); err != nil {
		return nil, err
	}

	// Resolve KeyRing, anchor window, encrypted Law Book records, and consensus clock ONCE.
	seedIn := AdjudicateInput{
		Shard:                     shard,
		KeyRing:                   in.KeyRing,
		MaxTier:                   in.MaxTier,
		SimulatePassID:            in.SimulatePassID,
		AtAnchor:                  in.AtAnchor,
		RequireExplicitKeyRing:    in.RequireExplicitKeyRing,
		AuthenticatedCallerPubHex: in.AuthenticatedCallerPubHex,
	}
	kr, issuerPubHex, err := s.resolveAdjudicationKeyRing(ctx, shard, seedIn)
	if err != nil {
		return nil, err
	}
	atAnchor, maxSeq, pinnedSMTRoot, err := s.resolveAdjudicationAnchorWindow(shard, in.AtAnchor)
	if err != nil {
		return nil, err
	}
	clk := s.resolveAdjudicationConsensusClock(shard, atAnchor, in.ConsensusTimeMS)
	nowUnix := time.Now().Unix()
	if atAnchor >= 0 && clk.timeMS > 0 {
		nowUnix = clk.timeMS / 1000
	}
	validSignerFn := func(pubHex string, signedAtUnix int64) bool {
		return s.IsKeyValidAtUnderRoot(pubHex, signedAtUnix, pinnedSMTRoot)
	}
	snap, err := s.getOrCompileShardSnapshot(ctx, shard, maxSeq, pinnedSMTRoot, kr, issuerPubHex, nowUnix, validSignerFn)
	if err != nil {
		return nil, err
	}
	factRecs := snap.FactRecords
	evalRuleRecs := snap.EvalRuleRecords
	manifests := snap.Manifests

	results := make([]*AdjudicateResult, 0, len(in.Queries))
	for idx, q := range in.Queries {
		qAtom, okQuery := reasoning.ParseGroundFact(q.QueryAtom)
		if !okQuery {
			return nil, fmt.Errorf("memory: adjudicate batch query[%d] requires a strict ground Mangle query atom (got %q)", idx, q.QueryAtom)
		}
		normQuery := qAtom.String()
		validatedQueryFacts, err := s.ValidateCallerQueryFactsForShard(shard, q.QueryFacts)
		if err != nil {
			return nil, fmt.Errorf("memory: adjudicate batch query[%d]: %w", idx, err)
		}

		mergedCtx := make(map[string]string, len(in.ContextAttrs)+len(q.ContextAttrs))
		maps.Copy(mergedCtx, in.ContextAttrs)
		maps.Copy(mergedCtx, q.ContextAttrs)

		qIn := AdjudicateInput{
			Shard:                     shard,
			QueryAtom:                 normQuery,
			ProhibitionQueryAtom:      q.ProhibitionQueryAtom,
			QueryFacts:                validatedQueryFacts,
			KeyRing:                   in.KeyRing,
			MaxTier:                   in.MaxTier,
			SimulatePassID:            in.SimulatePassID,
			AtAnchor:                  in.AtAnchor,
			PolicyPrincipal:           in.PolicyPrincipal,
			PolicyAction:              q.PolicyAction,
			PolicyResource:            q.PolicyResource,
			ContextAttrs:              mergedCtx,
			ILangJudgeBlock:           q.ILangJudgeBlock,
			ILangVectorBPS:            q.ILangVectorBPS,
			PresentationPlan:          q.PresentationPlan,
			Delegations:               in.Delegations,
			ConsensusTimeMS:           in.ConsensusTimeMS,
			MaxDisclosedTier:          in.MaxDisclosedTier,
			ExportBundle:              in.ExportBundle,
			Anchor:                    false, // batch anchors once at end if requested
			RequireExplicitKeyRing:    in.RequireExplicitKeyRing,
			AuthenticatedCallerPubHex: in.AuthenticatedCallerPubHex,
			ZeroRetention:             in.ZeroRetention,
			PaidTxID:                  in.PaidTxID,
			PaidSats:                  in.PaidSats,
		}

		// Step 0: Zero-trust server-side iLang v5.0 recomputation.
		clampCtx := ilangcore.ActionClampContext{
			PolicyAction:   qIn.PolicyAction,
			QueryPredicate: qAtom.Predicate.Symbol,
		}
		if len(qIn.ContextAttrs) > 0 {
			clampCtx.Verb = qIn.ContextAttrs["ilang_verb"]
			clampCtx.ToolClass = qIn.ContextAttrs["gate_tool_class"]
			clampCtx.Target = qIn.ContextAttrs["gate_target"]
			clampCtx.DoorKind = qIn.ContextAttrs["door_kind"]
			clampCtx.TopDoor = strings.EqualFold(qIn.ContextAttrs["top_door"], "true")
		}
		var ilangVerdict *ilangcore.FV5Verdict
		var ilangForged bool
		qIn.ContextAttrs, ilangVerdict, ilangForged = ilangcore.AttachZeroTrustJudgeAttrsWithAction(
			qIn.ContextAttrs, qIn.ILangJudgeBlock, qIn.ILangVectorBPS, clampCtx,
		)
		effectiveILangMode := ""
		if len(qIn.ContextAttrs) > 0 {
			effectiveILangMode = ilangcore.NormalizeMode(qIn.ContextAttrs["ilang_mode"])
		}

		polPrinc, polAction, polRes, polDenied, polProof, polRoot, err := s.evaluateAdjudicationPolicy(qIn, shard, kr)
		if err != nil {
			return nil, err
		}
		extraFacts := append(append([]string(nil), clk.facts...), validatedQueryFacts...)
		spOut, err := EvaluateCompiledSnapshotSinglePass(snap, extraFacts, normQuery, qIn.ProhibitionQueryAtom, polDenied)
		if err != nil {
			return nil, err
		}
		evalRes := spOut.EvalRes
		verdict := spOut.Verdict
		finalStep := spOut.FinalStep
		derivDigest := spOut.DerivationDigest
		if verdict == core.VerdictProven {
			if citeDenied := s.checkCitedFragmentsPolicyDenied(shard, finalStep, polPrinc, qIn.ContextAttrs); citeDenied {
				verdict = core.VerdictDenied
				finalStep = nil
				derivDigest = strings.Repeat("0", 64)
				polDenied = true
				polProof = nil
			}
		}

		var ilangEscalated bool
		var ilangEscID string
		var ilangFailure *core.FailurePresentation
		if ilangcore.RequiresHardStop(effectiveILangMode) {
			verdict = core.VerdictDenied
			finalStep = nil
			derivDigest = strings.Repeat("0", 64)
			polDenied = true
			polProof = nil
			reason := fmt.Sprintf("iLang v5.0 mode %s enforced immediate L0 Hard Stop.", effectiveILangMode)
			if ilangForged {
				reason = "Forged or mismatched iLang ::JUDGE{v5.0} block detected — clamped fail-closed to M8 Hard Stop."
			}
			fail := core.NewPolicyBlockedFailure("ERR_ILANG_HARD_STOP", "ilang-fv5-l0", "Blocked by iLang Survival Gate ("+effectiveILangMode+")", reason)
			ilangFailure = &fail
		} else if verdict == core.VerdictProven && ilangcore.RequiresAttendedEscalation(effectiveILangMode) {
			actorPub := strings.ToLower(strings.TrimSpace(kr.Scope.PrincipalPubHex))
			effSMTRoot := pinnedSMTRoot
			if effSMTRoot == "" {
				effSMTRoot = s.RevocationSMTRoot()
			}
			rulesRootHex := evalRes.RulesDAG.RootHex()
			if _, approved := s.consumeApprovedILangJudgeGrant(shard, actorPub, normQuery, polRoot, rulesRootHex, effSMTRoot, nowUnix); !approved {
				verdict = core.VerdictDenied
				finalStep = nil
				derivDigest = strings.Repeat("0", 64)
				polDenied = true
				polProof = nil
				reason := fmt.Sprintf("iLang v5.0 mode %s requires human confirmation before issuing a PROVEN receipt.", effectiveILangMode)
				if s.unattendedMode {
					fail := core.NewPolicyBlockedFailure("ERR_ILANG_UNATTENDED_DENIED", "ilang-fv5-escalate", "Blocked — Unattended Mode Rejects "+effectiveILangMode, reason)
					ilangFailure = &fail
				} else {
					escRec, escErr := s.holdOrReuseILangJudgeEscalation(ilangJudgeEscalationPayload{
						Shard:                shard,
						QueryAtom:            normQuery,
						ProhibitionQueryAtom: qIn.ProhibitionQueryAtom,
						ActorPubHex:          actorPub,
						ClearanceRoot:        kr.ClearanceRoot,
						RulesRoot:            rulesRootHex,
						PolicyRoot:           polRoot,
						RevocationSMTRoot:    effSMTRoot,
						Mode:                 effectiveILangMode,
						Reason:               reason,
						ContextAttrs:         qIn.ContextAttrs,
					})
					fail := core.NewPolicyBlockedFailure("ERR_ILANG_ESCALATE_HOLD", "ilang-fv5-escalate", "Held for Operator Confirmation ("+effectiveILangMode+")", reason)
					if escErr == nil && escRec != nil {
						ilangEscalated = true
						ilangEscID = escRec.ID
						fail.EscalationID = escRec.ID
					}
					ilangFailure = &fail
				}
			}
		}

		derivedTier := computeAdjudicationDerivedTier(factRecs, evalRuleRecs, finalStep)
		authzRcpt := s.mintSignedAuthzDecisionReceipt(ctx, polPrinc, polAction, polRes, !polDenied)
		s.logAccessEvent(ctx, "adjudicate", shard, 0, polPrinc, verdict != core.VerdictDenied)

		res, err := s.finalizeAdjudicationResult(ctx, adjFinalizeInput{
			in:            qIn,
			shard:         shard,
			normQuery:     normQuery,
			atAnchor:      atAnchor,
			pinnedSMTRoot: pinnedSMTRoot,
			clk:           clk,
			issuerPubHex:  issuerPubHex,
			kr:            kr,
			manifests:     manifests,
			factRecs:      factRecs,
			evalRes:       evalRes,
			verdict:       verdict,
			derivedTier:   derivedTier,
			finalStep:     finalStep,
			derivDigest:   derivDigest,
			polPrinc:      polPrinc,
			polProof:      polProof,
			polRoot:       polRoot,
			authzRcpt:     authzRcpt,
		})
		if err != nil {
			return nil, err
		}
		res.ILangVerdict = ilangVerdict
		res.ILangForged = ilangForged
		res.ILangEscalated = ilangEscalated
		res.EscalationID = ilangEscID
		res.Failure = ilangFailure
		results = append(results, res)
	}

	anchorTxID := ""
	if in.Anchor && !in.ZeroRetention {
		if batch, aErr := s.AnchorShardDedup(ctx, shard); aErr == nil && batch != nil {
			anchorTxID = batch.TxID
		}
	}

	return &AdjudicateBatchResult{
		Ledger:        shard,
		Shard:         shard,
		Count:         len(results),
		MaxTier:       in.MaxTier,
		ClearanceRoot: kr.ClearanceRoot,
		AnchorTxID:    anchorTxID,
		Results:       results,
		TruthNote:     reasoning.TruthNote,
	}, nil
}

// AnchorShardDedup wraps AnchorShard with per-shard in-flight deduplication so a quick retry
// after an MCP client timeout waits on or reuses the already-running anchor instead of
// broadcasting a duplicate transaction.
func (s *Service) AnchorShardDedup(ctx context.Context, shard string) (*store.BatchAnchor, error) {
	sh := strings.TrimSpace(shard)
	if sh == "" {
		sh = "default"
	}
	s.anchorFlightMu.Lock()
	if s.anchorInFlight == nil {
		s.anchorInFlight = make(map[string]chan struct{})
	}
	if ch, running := s.anchorInFlight[sh]; running {
		s.anchorFlightMu.Unlock()
		select {
		case <-ch:
			if anchors, err := s.db.ListAnchors(sh); err == nil && len(anchors) > 0 {
				last := anchors[len(anchors)-1]
				return &last, nil
			}
			return s.AnchorShard(ctx, sh)
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	done := make(chan struct{})
	s.anchorInFlight[sh] = done
	s.anchorFlightMu.Unlock()

	defer func() {
		s.anchorFlightMu.Lock()
		delete(s.anchorInFlight, sh)
		close(done)
		s.anchorFlightMu.Unlock()
	}()
	batch, err := s.AnchorShard(ctx, sh)
	if err != nil {
		return nil, err
	}
	// Track 7: When anchoring a user Law Book shard, also flush pending __receipts__ cleanly
	// ONLY when >=2 parallel spendable UTXOs exist (or wallet is unfunded/sponsored), so receipt
	// anchoring never consumes the last UTXO and blocks subsequent operations.
	if sh != ReceiptsShard && s.port != nil {
		if unanc, uErr := s.db.ListUnanchored(ReceiptsShard); uErr == nil && len(unanc) > 0 {
			bal, bErr := s.port.Balance(ctx)
			if bErr == nil && (bal.SpendableCount >= 2 || (bal.SpendableSats == 0 && bal.TotalSats == 0)) {
				if _, aErr := s.AnchorShard(ctx, ReceiptsShard); aErr != nil {
					log.Printf("nektar: opportunistic receipts anchor after %q: %v", sh, aErr)
				}
			}
		}
	}
	return batch, nil
}
