package judge

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"sync"
	"sync/atomic"

	lru "github.com/hashicorp/golang-lru/v2"
	"golang.org/x/sync/singleflight"

	"codeberg.org/TauCeti/mangle-go/ast"

	"github.com/kryptokrates/nektar-core/core"
	"github.com/kryptokrates/nektar-core/lattice"
	"github.com/kryptokrates/nektar/internal/reasoning"

	"github.com/kryptokrates/nektar-core/abox"
	"github.com/kryptokrates/nektar-core/protocol"
)

const compiledShardCacheMaxEntries = 64

type shardSnapshotCacheKey struct {
	Shard             string
	Generation        uint64
	MaxSeq            int64
	LatestSeq         int64
	ActiveCount       int
	LatestLeaf        string
	RevocationSMTRoot string
	ClearanceRoot     string
	ExpectedIssuerPub string
}

// CompiledShardSnapshot is an immutable, timeless GGM-unlocked snapshot of a shard's decrypted facts,
// compiled TieredRulesDAG, and base ABoxIndex keyed strictly to the caller's ClearanceRoot.
// Invariants:
//  1. KeyRing signature + revocation are ALWAYS verified BEFORE any cache lookup.
//  2. Zero temporal filtering is applied at build time (timeless snapshot; consensus clock facts
//     are overlaid per request at evaluation time).
//  3. All slices/maps stored here are strictly read-only; request overlays clone with fresh
//     backing arrays so concurrent queries never alias or mutate cached state.
type CompiledShardSnapshot struct {
	Shard             string
	ClearanceRoot     string
	FactRecords       []SealedLawBookRecord
	EvalRuleRecords   []SealedLawBookRecord
	Manifests         map[string]*lattice.Manifest
	FactsByTier       map[int][]string
	FactEntriesByTier map[int][]abox.ABoxEntry
	CommittedFacts    []reasoning.CommittedFact
	PreparsedFacts    []reasoning.PreparsedFact
	FactSeqs          []int64
	AssertionsBySeq   map[int64][]protocol.CanonicalAssertion
	PlainBySeq        map[int64][]byte
	FactTierBySeq     map[int64]int
	FactClassBySeq    map[int64]string
	RuleTierBySeq     map[int64]int
	RefinesBySeq      map[int64][]core.RefinementEdge
	RulesByTier       map[int][]string
	CommittedRules    []reasoning.CommittedRule
	PrecompiledRules  *reasoning.CompiledProgram
	RuleSeqs          []int64
	BridgeRuleSet     map[string]bool
	L0ForbidHeads     map[string]bool
	BaseABoxIndex     *abox.ShardABoxIndex
	BaseRulesDAG      *reasoning.TieredRulesDAG
	UnlockedTiers     []int
}

type compiledShardCache struct {
	lru    *lru.Cache[shardSnapshotCacheKey, *CompiledShardSnapshot]
	genMu  sync.RWMutex
	gens   map[string]uint64
	sf     singleflight.Group
	hits   atomic.Uint64
	misses atomic.Uint64
}

func newCompiledShardCache(maxSize int) *compiledShardCache {
	if maxSize <= 0 {
		maxSize = compiledShardCacheMaxEntries
	}
	c, _ := lru.New[shardSnapshotCacheKey, *CompiledShardSnapshot](maxSize)
	return &compiledShardCache{
		lru:  c,
		gens: make(map[string]uint64, 16),
	}
}

func (c *compiledShardCache) generation(shard string) uint64 {
	if c == nil {
		return 0
	}
	c.genMu.RLock()
	g := c.gens[shard]
	c.genMu.RUnlock()
	return g
}

func (c *compiledShardCache) get(k shardSnapshotCacheKey) (*CompiledShardSnapshot, bool) {
	if c == nil || c.lru == nil {
		return nil, false
	}
	if snap, ok := c.lru.Get(k); ok && snap != nil {
		c.hits.Add(1)
		return snap, true
	}
	c.misses.Add(1)
	return nil, false
}

func (c *compiledShardCache) put(k shardSnapshotCacheKey, snap *CompiledShardSnapshot) {
	if c == nil || c.lru == nil || snap == nil {
		return
	}
	c.lru.Add(k, snap)
}

func (c *compiledShardCache) invalidate(shard string) {
	if c == nil {
		return
	}
	if shard == "" {
		c.genMu.Lock()
		for k := range c.gens {
			c.gens[k]++
		}
		c.genMu.Unlock()
		if c.lru != nil {
			c.lru.Purge()
		}
		return
	}
	// O(1) generation bump makes any in-flight or resident entries for shard immediately stale
	// without scanning the entire LRU map.
	c.genMu.Lock()
	c.gens[shard]++
	c.genMu.Unlock()
	if c.lru != nil {
		for _, k := range c.lru.Keys() {
			if k.Shard == shard {
				c.lru.Remove(k)
			}
		}
	}
}

func (c *compiledShardCache) stats() (hits, misses uint64, size int) {
	if c == nil {
		return 0, 0, 0
	}
	if c.lru != nil {
		size = c.lru.Len()
	}
	return c.hits.Load(), c.misses.Load(), size
}

// InvalidateCompiledShardCache evicts cached compiled Rules snapshots for shard (all shards when shard == "").
func (s *Service) InvalidateCompiledShardCache(shard string) {
	if s == nil {
		return
	}
	sh := strings.TrimSpace(shard)
	if s.shardCache != nil {
		s.shardCache.invalidate(sh)
	}
	s.invalidateShardAnchorCaches(sh)
	s.ownerKRMu.Lock()
	if sh == "" {
		clear(s.shardDomainsCache)
	} else {
		delete(s.shardDomainsCache, sh)
	}
	s.ownerKRMu.Unlock()
}

// CompiledShardCacheStats returns cache hits, misses, and current resident entries (for tests/metrics).
func (s *Service) CompiledShardCacheStats() (hits, misses uint64, size int) {
	if s == nil || s.shardCache == nil {
		return 0, 0, 0
	}
	return s.shardCache.stats()
}

func (s *Service) computeShardSnapshotKey(
	shard string,
	maxSeq int64,
	revSMTRoot string,
	clearanceRoot string,
	expectedIssuerPub string,
) (shardSnapshotCacheKey, bool) {
	if s == nil || s.db == nil || strings.TrimSpace(clearanceRoot) == "" {
		return shardSnapshotCacheKey{}, false
	}
	activeCount, err := s.db.CountShardFragments(shard)
	if err != nil {
		return shardSnapshotCacheKey{}, false
	}
	var latestSeq int64
	var latestLeaf string
	if recent, rErr := s.db.ListRecentShardFragments(shard, 1); rErr == nil && len(recent) > 0 {
		latestSeq = recent[0].Seq
		latestLeaf = recent[0].Leaf
	}
	return shardSnapshotCacheKey{
		Shard:             shard,
		Generation:        s.shardCache.generation(shard),
		MaxSeq:            maxSeq,
		LatestSeq:         latestSeq,
		ActiveCount:       activeCount,
		LatestLeaf:        latestLeaf,
		RevocationSMTRoot: revSMTRoot,
		ClearanceRoot:     strings.ToLower(strings.TrimSpace(clearanceRoot)),
		ExpectedIssuerPub: strings.ToLower(strings.TrimSpace(expectedIssuerPub)),
	}, true
}

// getOrCompileShardSnapshot verifies kr's signature & revocation FIRST (never skipped on cache hit),
// then returns an immutable timeless CompiledShardSnapshot from the bounded LRU cache or compiles
// one strictly through GGM keyless decryption (deduplicated across concurrent misses via singleflight).
func (s *Service) getOrCompileShardSnapshot(
	ctx context.Context,
	shard string,
	maxSeq int64,
	pinnedSMTRoot string,
	kr *lattice.KeyRing,
	expectedIssuerPub string,
	nowUnix int64,
	validSignerFn func(string, int64) bool,
) (*CompiledShardSnapshot, error) {
	if kr == nil {
		return nil, fmt.Errorf("memory: keyless evaluation requires a non-nil KeyRing")
	}
	// Security invariant: ALWAYS verify KeyRing signature & revocation BEFORE checking cache!
	if err := lattice.VerifyKeyRingSignatureAt(kr, expectedIssuerPub, nowUnix); err != nil {
		return nil, fmt.Errorf("memory: invalid KeyRing: %w", err)
	}
	if err := verifyKeyRingRevocationStatus(kr, nowUnix, validSignerFn); err != nil {
		return nil, err
	}

	effRevRoot := pinnedSMTRoot
	if effRevRoot == "" {
		effRevRoot = s.RevocationSMTRoot()
	}
	cacheKey, canCache := s.computeShardSnapshotKey(shard, maxSeq, effRevRoot, kr.ClearanceRoot, expectedIssuerPub)
	if canCache && s.shardCache != nil {
		if hit, ok := s.shardCache.get(cacheKey); ok && hit != nil {
			return hit, nil
		}
	}

	compileFn := func() (*CompiledShardSnapshot, error) {
		factRecs, ruleRecs, manifests, err := s.LoadEncryptedLawBookRecords(ctx, shard, maxSeq)
		if err != nil {
			return nil, err
		}
		evalRuleRecs := append([]SealedLawBookRecord{{
			Shard:     shard,
			Seq:       0,
			Tier:      0,
			Domain:    lattice.DefaultDomain,
			IsRule:    true,
			Plaintext: []byte(strings.Join(reasoning.BuiltinLawBookRules(), "\n")),
		}}, ruleRecs...)
		snap, err := compileKeylessShardSnapshot(shard, kr, manifests, factRecs, evalRuleRecs, validSignerFn)
		if err != nil {
			return nil, err
		}
		if canCache && s.shardCache != nil {
			s.shardCache.put(cacheKey, snap)
		}
		return snap, nil
	}

	if canCache && s.shardCache != nil {
		sfKey := fmt.Sprintf("%s|%d|%d|%d|%s|%s|%s",
			cacheKey.Shard, cacheKey.Generation, cacheKey.MaxSeq, cacheKey.LatestSeq,
			cacheKey.LatestLeaf, cacheKey.ClearanceRoot, cacheKey.RevocationSMTRoot)
		v, err, _ := s.shardCache.sf.Do(sfKey, func() (any, error) {
			return compileFn()
		})
		if err != nil {
			return nil, err
		}
		return v.(*CompiledShardSnapshot), nil
	}
	return compileFn()
}

// compileKeylessShardSnapshot performs pure keyless GGM decryption and builds the timeless immutable
// base ABoxIndex and TieredRulesDAG (ZERO temporal filtering, ZERO wallet/master-key access).
func compileKeylessShardSnapshot(
	shard string,
	kr *lattice.KeyRing,
	manifests map[string]*lattice.Manifest,
	factRecs []SealedLawBookRecord,
	evalRuleRecs []SealedLawBookRecord,
	validSignerFn func(string, int64) bool,
) (*CompiledShardSnapshot, error) {
	uf, err := unlockLawBookFactsWithSignerGate(factRecs, kr, manifests, validSignerFn)
	if err != nil {
		return nil, err
	}
	rulesByTier, committedRules, ruleSeqs, err := unlockLawBookRulesWithSignerGate(evalRuleRecs, kr, manifests, validSignerFn)
	if err != nil {
		return nil, err
	}
	var allFactAtoms []string
	for _, list := range uf.byTier {
		allFactAtoms = append(allFactAtoms, list...)
	}
	bridgeSet := make(map[string]bool)
	for _, bridgeRule := range reasoning.BuiltinTemporalBridgeRulesForFacts(allFactAtoms) {
		bridgeSet[bridgeRule] = true
		rulesByTier[0] = append(rulesByTier[0], bridgeRule)
		ref := reasoning.FragmentRef{Shard: shard, Seq: 0}
		committedRules = append(committedRules, reasoning.CommittedRule{
			RuleText: bridgeRule,
			Ref:      &ref,
			RuleHash: reasoning.ComputeRuleHash(bridgeRule),
			Level:    0,
		})
	}
	aboxIdx, err := abox.BuildShardABoxIndex(uf.entriesByTier)
	if err != nil {
		return nil, fmt.Errorf("memory: build unlocked ABox index: %w", err)
	}
	rulesDAG, err := reasoning.CompileTieredRulesDAG(rulesByTier)
	if err != nil {
		return nil, fmt.Errorf("memory: compile unlocked TieredRulesDAG: %w", err)
	}
	precompiledProg, err := reasoning.CompileCommittedRules(committedRules)
	if err != nil {
		return nil, fmt.Errorf("memory: precompile unlocked Mangle rules: %w", err)
	}
	ruleTierBySeq := make(map[int64]int, len(evalRuleRecs))
	for _, r := range evalRuleRecs {
		ruleTierBySeq[r.Seq] = r.Tier
	}
	return &CompiledShardSnapshot{
		Shard:             shard,
		ClearanceRoot:     kr.ClearanceRoot,
		FactRecords:       factRecs,
		EvalRuleRecords:   evalRuleRecs,
		Manifests:         manifests,
		FactsByTier:       uf.byTier,
		FactEntriesByTier: uf.entriesByTier,
		CommittedFacts:    uf.committed,
		PreparsedFacts:    reasoning.PreparseCommittedFacts(uf.committed),
		FactSeqs:          uf.seqs,
		AssertionsBySeq:   uf.assertionsBySeq,
		PlainBySeq:        uf.plainBySeq,
		FactTierBySeq:     uf.tierBySeq,
		FactClassBySeq:    uf.classBySeq,
		RuleTierBySeq:     ruleTierBySeq,
		RefinesBySeq:      uf.refinesBySeq,
		RulesByTier:       rulesByTier,
		CommittedRules:    committedRules,
		PrecompiledRules:  precompiledProg,
		RuleSeqs:          ruleSeqs,
		BridgeRuleSet:     bridgeSet,
		L0ForbidHeads:     indexL0ForbidRuleHeads(rulesByTier[0]),
		BaseABoxIndex:     aboxIdx,
		BaseRulesDAG:      rulesDAG,
		UnlockedTiers:     collectUnlockedTiers(uf.byTier, rulesByTier),
	}, nil
}

// SinglePassEvalOutput holds the unified result of evaluating primary query + prohibition goals in ONE
// single Mangle fixed-point pass over an immutable CompiledShardSnapshot + capacity-isolated request overlay.
type SinglePassEvalOutput struct {
	EvalRes          *KeylessEvalResult
	Verdict          protocol.AdjudicationVerdict
	FinalStep        *reasoning.DerivationStep
	DerivationDigest string
	MatchedProhib    string
}

// EvaluateCompiledSnapshotSinglePass overlays ephemeral extraPublicFacts (consensus clock + caller queryFacts)
// onto fresh capacity-isolated clones of snap's Tier-0 slices, then evaluates queryAtom + prohibition goals
// in ONE single Google Mangle fixed-point run (EntailsManyWithProof).
func EvaluateCompiledSnapshotSinglePass(
	snap *CompiledShardSnapshot,
	extraPublicFacts []string,
	queryAtom string,
	explicitProhibition string,
	polDenied bool,
	extraProhibGoals ...string,
) (*SinglePassEvalOutput, error) {
	if snap == nil {
		return nil, fmt.Errorf("memory: nil compiled shard snapshot")
	}
	qAtom, okQuery := reasoning.ParseGroundFact(queryAtom)
	if !okQuery {
		return nil, fmt.Errorf("memory: invalid formal query atom %q", queryAtom)
	}
	normQuery := qAtom.String()

	// Normalize non-empty extra public facts once (retaining parsed ast.Atom to avoid re-parsing).
	type extraParsedFact struct {
		atom ast.Atom
		norm string
	}
	normExtra := make([]extraParsedFact, 0, len(extraPublicFacts))
	normExtraStrs := make([]string, 0, len(extraPublicFacts))
	for _, pubFact := range extraPublicFacts {
		clean := strings.TrimSpace(pubFact)
		if clean == "" {
			continue
		}
		parsed, okFact := reasoning.ParseGroundFact(clean)
		if !okFact {
			return nil, fmt.Errorf("memory: invalid extra public fact %q", clean)
		}
		ns := parsed.String()
		normExtra = append(normExtra, extraParsedFact{atom: parsed, norm: ns})
		normExtraStrs = append(normExtraStrs, ns)
	}

	// Capacity-isolated clones so concurrent requests NEVER alias or mutate cached backing arrays!
	factsByTier := snap.FactsByTier
	factCount := len(snap.CommittedFacts)
	evalPreparsed := snap.PreparsedFacts
	aboxIdx := snap.BaseABoxIndex
	rulesByTier := snap.RulesByTier
	committedRules := snap.CommittedRules
	evalProg := snap.PrecompiledRules
	rulesDAG := snap.BaseRulesDAG
	unlockedTiers := snap.UnlockedTiers
	l0ForbidHeads := snap.L0ForbidHeads

	if len(normExtra) > 0 {
		factsByTier = make(map[int][]string, len(snap.FactsByTier)+1)
		for t, list := range snap.FactsByTier {
			if t == 0 {
				continue
			}
			factsByTier[t] = list
		}
		baseT0 := snap.FactsByTier[0]
		t0Facts := make([]string, len(baseT0), len(baseT0)+len(normExtra))
		copy(t0Facts, baseT0)

		baseE0 := snap.FactEntriesByTier[0]
		t0Entries := make([]abox.ABoxEntry, len(baseE0), len(baseE0)+len(normExtra))
		copy(t0Entries, baseE0)

		pf := make([]reasoning.PreparsedFact, len(snap.PreparsedFacts), len(snap.PreparsedFacts)+len(normExtra))
		copy(pf, snap.PreparsedFacts)
		seenExtra := make(map[string]bool, len(normExtra))

		for _, item := range normExtra {
			t0Facts = append(t0Facts, item.norm)
			t0Entries = append(t0Entries, buildABoxEntryForAtom(0, item.norm, ""))
			factCount++
			if !seenExtra[item.norm] {
				seenExtra[item.norm] = true
				cfMeta := reasoning.CommittedFact{
					Atom: item.norm,
					Ref:  reasoning.FragmentRef{Shard: snap.Shard, Seq: 0},
				}
				pf = append(pf, reasoning.PreparsedFact{
					Atom:      item.atom,
					Canonical: item.norm,
					Meta:      cfMeta,
				})
			}
		}
		factsByTier[0] = t0Facts
		evalPreparsed = pf

		var err error
		aboxIdx, err = abox.OverlayTierABoxIndex(snap.BaseABoxIndex, 0, t0Entries)
		if err != nil {
			return nil, fmt.Errorf("memory: build overlay ABox index: %w", err)
		}

		// Only recompile TieredRulesDAG if ephemeral facts introduced a brand-new temporal bridge rule.
		var newBridges []string
		for _, br := range reasoning.BuiltinTemporalBridgeRulesForFacts(normExtraStrs) {
			if !snap.BridgeRuleSet[br] {
				newBridges = append(newBridges, br)
			}
		}
		if len(newBridges) > 0 {
			rulesByTier = make(map[int][]string, len(snap.RulesByTier)+1)
			for t, list := range snap.RulesByTier {
				if t == 0 {
					continue
				}
				rulesByTier[t] = list
			}
			baseR0 := snap.RulesByTier[0]
			t0Rules := make([]string, len(baseR0), len(baseR0)+len(newBridges))
			copy(t0Rules, baseR0)
			cr := make([]reasoning.CommittedRule, len(snap.CommittedRules), len(snap.CommittedRules)+len(newBridges))
			copy(cr, snap.CommittedRules)
			for _, br := range newBridges {
				t0Rules = append(t0Rules, br)
				ref := reasoning.FragmentRef{Shard: snap.Shard, Seq: 0}
				cr = append(cr, reasoning.CommittedRule{
					RuleText: br,
					Ref:      &ref,
					RuleHash: reasoning.ComputeRuleHash(br),
					Level:    0,
				})
			}
			rulesByTier[0] = t0Rules
			committedRules = cr
			rulesDAG, err = reasoning.CompileTieredRulesDAG(rulesByTier)
			if err != nil {
				return nil, fmt.Errorf("memory: compile overlay TieredRulesDAG: %w", err)
			}
			evalProg, err = reasoning.CompileCommittedRules(committedRules)
			if err != nil {
				return nil, fmt.Errorf("memory: compile overlay Mangle rules: %w", err)
			}
			l0ForbidHeads = indexL0ForbidRuleHeads(t0Rules)
		}
		if len(snap.FactsByTier[0]) == 0 && len(snap.RulesByTier[0]) == 0 {
			unlockedTiers = collectUnlockedTiers(factsByTier, rulesByTier)
		}
	}

	// Build exact ordered goal list: primary query + explicit or auto-matched Tier-0 prohibitions.
	var prohibGoals []string
	if pq := strings.TrimSpace(explicitProhibition); pq != "" {
		pqAtom, okPQ := reasoning.ParseGroundFact(pq)
		if !okPQ {
			return nil, fmt.Errorf("memory: evaluate prohibition query %q: invalid formal query atom", pq)
		}
		prohibGoals = []string{pqAtom.String()}
	} else if len(l0ForbidHeads) > 0 {
		prohibGoals = autoProhibitionCandidatesFromHeads(qAtom, normQuery, l0ForbidHeads)
	}
	for _, ep := range extraProhibGoals {
		if epAtom, okEP := reasoning.ParseGroundFact(strings.TrimSpace(ep)); okEP {
			ns := epAtom.String()
			if !slices.Contains(prohibGoals, ns) {
				prohibGoals = append(prohibGoals, ns)
			}
		}
	}

	allGoals := make([]string, 0, 1+len(prohibGoals))
	allGoals = append(allGoals, normQuery)
	allGoals = append(allGoals, prohibGoals...)

	zero64 := strings.Repeat("0", 64)
	var proofs map[string]*reasoning.DerivationStep
	if !polDenied {
		var err error
		proofs, err = reasoning.EntailsPrecompiledManyWithProof(evalPreparsed, evalProg, allGoals)
		if err != nil {
			return nil, fmt.Errorf("memory: formal evaluation error: %w", err)
		}
	}

	queryStep := proofs[normQuery]
	queryDigest := zero64
	if queryStep != nil {
		d, dErr := reasoning.ComputeDerivationDigest(queryStep)
		if dErr != nil {
			return nil, fmt.Errorf("memory: compute derivation digest: %w", dErr)
		}
		queryDigest = d
	}

	evalRes := &KeylessEvalResult{
		Entailed:             queryStep != nil,
		Proof:                queryStep,
		DerivationDigest:     queryDigest,
		ClearanceRoot:        snap.ClearanceRoot,
		UnlockedTiers:        unlockedTiers,
		UnlockedFactCount:    factCount,
		UnlockedRuleCount:    len(committedRules),
		RulesDAG:             rulesDAG,
		ABoxIndex:            aboxIdx,
		DecryptedFactsByTier: factsByTier,
		DecryptedRulesByTier: rulesByTier,
		MatchedFactSeqs:      snap.FactSeqs,
		MatchedRuleSeqs:      snap.RuleSeqs,
	}

	if polDenied {
		return &SinglePassEvalOutput{
			EvalRes:          evalRes,
			Verdict:          protocol.VerdictDenied,
			FinalStep:        nil,
			DerivationDigest: zero64,
		}, nil
	}

	for _, pg := range prohibGoals {
		if pStep := proofs[pg]; pStep != nil {
			pDig, dErr := reasoning.ComputeDerivationDigest(pStep)
			if dErr != nil {
				return nil, fmt.Errorf("memory: compute prohibition derivation digest: %w", dErr)
			}
			return &SinglePassEvalOutput{
				EvalRes:          evalRes,
				Verdict:          protocol.VerdictDenied,
				FinalStep:        pStep,
				DerivationDigest: pDig,
				MatchedProhib:    pg,
			}, nil
		}
	}

	if queryStep != nil {
		return &SinglePassEvalOutput{
			EvalRes:          evalRes,
			Verdict:          protocol.VerdictProven,
			FinalStep:        queryStep,
			DerivationDigest: queryDigest,
		}, nil
	}

	return &SinglePassEvalOutput{
		EvalRes:          evalRes,
		Verdict:          protocol.VerdictUnprovable,
		FinalStep:        nil,
		DerivationDigest: zero64,
	}, nil
}
