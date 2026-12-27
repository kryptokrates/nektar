package judge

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
	s.invalidateWriteStateCache(shard)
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
// while never serving stale epochs or revoked keys.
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
	QueryAtom             string                   `json:"queryAtom"`
	ProhibitionQueryAtom  string                   `json:"prohibitionQueryAtom,omitempty"`
	QueryFacts            []string                 `json:"queryFacts,omitempty"`
	PolicyAction          string                   `json:"policyAction,omitempty"`
	PolicyResource        *policy.Resource         `json:"policyResource,omitempty"`
	ContextAttrs          map[string]string        `json:"contextAttrs,omitempty"`
	ILangJudgeBlock       string                   `json:"ilangJudgeBlock,omitempty"`
	ILangVectorBPS        map[string]int64         `json:"ilangVectorBps,omitempty"`
	PresentationPlan      *render.PresentationPlan `json:"presentationPlan,omitempty"`
	CausalParentDecisions []string                 `json:"causalParentDecisions,omitempty"`
}

// AdjudicateBatchInput evaluates multiple ground queries against one shared Rules snapshot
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
	CausalParentDecisions     []string               `json:"causalParentDecisions,omitempty"`
	ConsensusTimeMS           int64                  `json:"consensusTimeMs,omitempty"`
	MaxDisclosedTier          *int                   `json:"maxDisclosedTier,omitempty"`
	ExportBundle              *bool                  `json:"exportBundle,omitempty"`
	Anchor                    bool                   `json:"anchor,omitempty"`
	RequireExplicitKeyRing    bool                   `json:"-"`
	AuthenticatedCallerPubHex string                 `json:"-"`
	AuthenticatedDockClient   string                 `json:"-"`
	ZeroRetention             bool                   `json:"-"`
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
// Rules snapshot and resolving the KeyRing once while still recording an individual signed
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

	// Resolve KeyRing, anchor window, encrypted Rules records, and consensus clock ONCE.
	seedIn := AdjudicateInput{
		Shard:                     shard,
		KeyRing:                   in.KeyRing,
		MaxTier:                   in.MaxTier,
		SimulatePassID:            in.SimulatePassID,
		AtAnchor:                  in.AtAnchor,
		RequireExplicitKeyRing:    in.RequireExplicitKeyRing,
		AuthenticatedCallerPubHex: in.AuthenticatedCallerPubHex,
		AuthenticatedDockClient:   in.AuthenticatedDockClient,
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

	results := make([]*AdjudicateResult, 0, len(in.Queries))
	for idx, q := range in.Queries {
		qAtom, qErr := reasoning.ParseGroundFactErr(q.QueryAtom)
		if qErr != nil {
			return nil, fmt.Errorf("memory: adjudicate batch query[%d] requires a strict ground Mangle query atom (got %q): %w", idx, q.QueryAtom, qErr)
		}
		normQuery := qAtom.String()
		validatedQueryFacts, err := s.ValidateCallerQueryFactsForShard(shard, q.QueryFacts)
		if err != nil {
			return nil, fmt.Errorf("memory: adjudicate batch query[%d]: %w", idx, err)
		}

		mergedCtx := make(map[string]string, len(in.ContextAttrs)+len(q.ContextAttrs))
		maps.Copy(mergedCtx, in.ContextAttrs)
		maps.Copy(mergedCtx, q.ContextAttrs)

		mergedParents := make([]string, 0, len(in.CausalParentDecisions)+len(q.CausalParentDecisions))
		mergedParents = append(mergedParents, in.CausalParentDecisions...)
		mergedParents = append(mergedParents, q.CausalParentDecisions...)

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
			CausalParentDecisions:     mergedParents,
			ConsensusTimeMS:           in.ConsensusTimeMS,
			MaxDisclosedTier:          in.MaxDisclosedTier,
			ExportBundle:              in.ExportBundle,
			Anchor:                    false, // batch anchors once at end if requested
			RequireExplicitKeyRing:    in.RequireExplicitKeyRing,
			AuthenticatedCallerPubHex: in.AuthenticatedCallerPubHex,
			AuthenticatedDockClient:   in.AuthenticatedDockClient,
			ZeroRetention:             in.ZeroRetention,
		}

		res, err := s.adjudicateSingleOnSnapshot(ctx, adjSingleSnapshotInput{
			in:                  qIn,
			shard:               shard,
			qAtom:               qAtom,
			normQuery:           normQuery,
			validatedQueryFacts: validatedQueryFacts,
			kr:                  kr,
			issuerPubHex:        issuerPubHex,
			atAnchor:            atAnchor,
			pinnedSMTRoot:       pinnedSMTRoot,
			clk:                 clk,
			nowUnix:             nowUnix,
			snap:                snap,
		})
		if err != nil {
			return nil, err
		}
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
	// Track 7: When anchoring a user Rules shard, also flush pending __receipts__ cleanly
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

func isCallerInputPrefixPred(pred string) bool {
	p := strings.ToLower(strings.TrimSpace(pred))
	return strings.HasPrefix(p, "input_") || strings.HasPrefix(p, "req_") || strings.HasPrefix(p, "case_")
}

// ValidateCallerQueryFactsForShard validates ephemeral caller-supplied ground facts (`QueryFacts`)
// so callers can only pass strict ground Mangle atoms whose predicate begins with `input_`, `req_`,
// or `case_` (or is explicitly declared via `caller_input_pred("<pred>", <arity>)` in Public/Context ABox),
// never spoofing `consensus_*`, `caller_input_pred`, or internal/Vault predicates.
func (s *Service) ValidateCallerQueryFactsForShard(shard string, rawFacts []string) ([]string, error) {
	if len(rawFacts) == 0 {
		return nil, nil
	}
	if len(rawFacts) > 64 {
		return nil, fmt.Errorf("memory: queryFacts exceeds maximum 64 ephemeral facts (got %d)", len(rawFacts))
	}
	sh := strings.TrimSpace(shard)
	if sh == "" {
		sh = "default"
	}
	out := make([]string, 0, len(rawFacts))
	for i, raw := range rawFacts {
		clean := strings.TrimSpace(raw)
		if clean == "" {
			continue
		}
		atom, err := reasoning.ParseGroundFactErr(clean)
		if err != nil {
			return nil, fmt.Errorf("memory: queryFacts[%d] must be a strict ground Mangle atom (got %q): %w", i, clean, err)
		}
		sym := atom.Predicate.Symbol
		low := strings.ToLower(sym)
		if strings.HasPrefix(low, "consensus_") || low == "caller_input_pred" {
			return nil, fmt.Errorf("memory: queryFacts[%d] predicate %q is reserved and cannot be supplied by caller", i, sym)
		}
		if !isCallerInputPrefixPred(sym) {
			decl := []string{fmt.Sprintf("caller_input_pred(%q, %d)", sym, atom.Predicate.Arity)}
			if s == nil || (!s.HasAllShardAtomsAtTier(context.Background(), sh, 0, decl) && !s.HasAllShardAtomsAtTier(context.Background(), sh, 25, decl)) {
				return nil, fmt.Errorf("memory: queryFacts[%d] predicate %s/%d is not declared as a caller input (use input_*/req_*/case_* or declare caller_input_pred(%q, %d))", i, sym, atom.Predicate.Arity, sym, atom.Predicate.Arity)
			}
		}
		out = append(out, atom.String())
	}
	return out, nil
}
