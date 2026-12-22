package judge

import (
	"context"
	"fmt"
	"strings"

	"github.com/kryptokrates/nektar-core/core"
	"github.com/kryptokrates/nektar-core/store"
	"github.com/kryptokrates/nektar/internal/reasoning"
)

// activeShardWriteState memoizes a shard's unlocked owner ABox + TBox state between sequential
// AssertFact / CommitRules writes. Protected strictly by s.lockShard(shard) on reads/updates and
// s.writeStateMu on cross-shard cache clears; always validated against SQLite (activeCount, latestSeq,
// latestLeaf) before reuse so out-of-band Remember/Forget calls automatically fall back to a fresh load.
type activeShardWriteState struct {
	activeCount     int
	latestSeq       int64
	latestLeaf      string
	ontologyHead    string
	factsByTier     map[int][]string
	rulesByTier     map[int][]string
	entriesByTier   map[int][]core.ABoxEntry
	preparsedFacts  []reasoning.PreparsedFact
	seenFactSet     map[string]struct{}
	rulesDAG        *reasoning.TieredRulesDAG
	consistencyProg *reasoning.CompiledProgram
	aboxIdx         *core.ShardABoxIndex
	factCount       int
	ruleCount       int
}

func (s *Service) invalidateWriteStateCache(shard string) {
	if s == nil {
		return
	}
	sh := strings.TrimSpace(shard)
	s.writeStateMu.Lock()
	if sh == "" {
		clear(s.writeStates)
	} else {
		delete(s.writeStates, sh)
	}
	s.writeStateMu.Unlock()
}

func (s *Service) currentShardDBWatermark(shard string) (int, int64, string, bool) {
	if s == nil || s.db == nil {
		return 0, 0, "", false
	}
	activeCount, err := s.db.CountShardFragments(shard)
	if err != nil {
		return 0, 0, "", false
	}
	var latestSeq int64
	var latestLeaf string
	if recent, rErr := s.db.ListRecentShardFragments(shard, 1); rErr == nil && len(recent) > 0 {
		latestSeq = recent[0].Seq
		latestLeaf = recent[0].Leaf
	}
	return activeCount, latestSeq, latestLeaf, true
}

func buildConsistencyCompiledProgram(rulesByTier map[int][]string, globalRules []string) (*reasoning.CompiledProgram, error) {
	all := make([]reasoning.CommittedRule, 0, len(reasoning.BuiltinLawBookRules())+len(globalRules)+16)
	for _, r := range reasoning.BuiltinLawBookRules() {
		all = append(all, reasoning.CommittedRule{RuleText: r, RuleHash: reasoning.ComputeRuleHash(r)})
	}
	for _, r := range globalRules {
		if rt := strings.TrimSpace(r); rt != "" {
			all = append(all, reasoning.CommittedRule{RuleText: rt, RuleHash: reasoning.ComputeRuleHash(rt)})
		}
	}
	for tier, list := range rulesByTier {
		for _, r := range list {
			if rt := strings.TrimSpace(r); rt != "" {
				all = append(all, reasoning.CommittedRule{RuleText: rt, RuleHash: reasoning.ComputeRuleHash(rt), Level: tier})
			}
		}
	}
	return reasoning.CompileCommittedRules(all)
}

func (s *Service) loadOrReuseWriteStateLocked(
	ctx context.Context,
	shard string,
	globalRules []string,
	ontHead string,
) (*activeShardWriteState, error) {
	activeCount, latestSeq, latestLeaf, okWM := s.currentShardDBWatermark(shard)
	if okWM {
		s.writeStateMu.Lock()
		ws := s.writeStates[shard]
		s.writeStateMu.Unlock()
		if ws != nil && ws.activeCount == activeCount && ws.latestSeq == latestSeq && ws.latestLeaf == latestLeaf && ws.ontologyHead == ontHead {
			return ws, nil
		}
	}

	factsByTier, rulesByTier, entriesByTier, err := s.loadActiveShardLawBookOwnerLocked(ctx, shard)
	if err != nil {
		return nil, err
	}
	rulesDAG, err := reasoning.CompileTieredRulesDAG(rulesByTier)
	if err != nil {
		return nil, fmt.Errorf("memory: cumulative rule stratification failed: %w", err)
	}
	consProg, err := buildConsistencyCompiledProgram(rulesByTier, globalRules)
	if err != nil {
		return nil, fmt.Errorf("memory: compile consistency program: %w", err)
	}
	aboxIdx, err := core.BuildShardABoxIndex(entriesByTier)
	if err != nil {
		return nil, err
	}
	var cfacts []reasoning.CommittedFact
	factCount := 0
	for _, list := range factsByTier {
		factCount += len(list)
		for _, a := range list {
			cfacts = append(cfacts, reasoning.CommittedFact{Atom: a})
		}
	}
	preparsed := reasoning.PreparseCommittedFacts(cfacts)
	seen := make(map[string]struct{}, len(preparsed))
	for i := range preparsed {
		seen[preparsed[i].Canonical] = struct{}{}
	}
	ruleCount := 0
	for _, list := range rulesByTier {
		ruleCount += len(list)
	}
	return &activeShardWriteState{
		activeCount:     activeCount,
		latestSeq:       latestSeq,
		latestLeaf:      latestLeaf,
		ontologyHead:    ontHead,
		factsByTier:     factsByTier,
		rulesByTier:     rulesByTier,
		entriesByTier:   entriesByTier,
		preparsedFacts:  preparsed,
		seenFactSet:     seen,
		rulesDAG:        rulesDAG,
		consistencyProg: consProg,
		aboxIdx:         aboxIdx,
		factCount:       factCount,
		ruleCount:       ruleCount,
	}, nil
}

func dedupeRuleSliceByHash(base, extra []string) []string {
	seen := make(map[string]struct{}, len(base)+len(extra))
	out := make([]string, 0, len(base)+len(extra))
	for _, list := range [][]string{base, extra} {
		for _, cl := range list {
			trimmed := strings.TrimSpace(cl)
			if trimmed == "" {
				continue
			}
			rh := reasoning.ComputeRuleHash(trimmed)
			if _, dup := seen[rh]; dup {
				continue
			}
			seen[rh] = struct{}{}
			out = append(out, trimmed)
		}
	}
	return out
}

// HasAllShardRulesAtTier reports whether every rule clause in `rules` is already active in `shard` at `tier`.
func (s *Service) HasAllShardRulesAtTier(ctx context.Context, shard string, tier int, rules []string) bool {
	norm, err := validateLawBookRuleInputs(rules)
	if err != nil || len(norm) == 0 {
		return len(norm) == 0 && err == nil
	}
	sh, _, err := normalizeLawBookTarget(shard, "", tier)
	if err != nil {
		return false
	}
	unlock := s.lockShard(sh)
	defer unlock()
	s.mu.RLock()
	globalRules := append([]string(nil), s.rules...)
	ontHead := s.ontologyHead
	s.mu.RUnlock()
	ws, err := s.loadOrReuseWriteStateLocked(ctx, sh, globalRules, ontHead)
	if err != nil || ws == nil {
		return false
	}
	existing := ws.rulesByTier[tier]
	if len(existing) < len(norm) {
		return false
	}
	have := make(map[string]struct{}, len(existing))
	for _, r := range existing {
		have[reasoning.ComputeRuleHash(r)] = struct{}{}
	}
	for _, r := range norm {
		if _, ok := have[reasoning.ComputeRuleHash(r)]; !ok {
			return false
		}
	}
	return true
}

// HasAllShardAtomsAtTier reports whether every ground atom in `atoms` is already active in `shard` at `tier`.
func (s *Service) HasAllShardAtomsAtTier(ctx context.Context, shard string, tier int, atoms []string) bool {
	normAtoms, _, err := validateLawBookFactInputs(atoms, nil)
	if err != nil || len(normAtoms) == 0 {
		return len(normAtoms) == 0 && err == nil
	}
	sh, _, err := normalizeLawBookTarget(shard, "", tier)
	if err != nil {
		return false
	}
	unlock := s.lockShard(sh)
	defer unlock()
	s.mu.RLock()
	globalRules := append([]string(nil), s.rules...)
	ontHead := s.ontologyHead
	s.mu.RUnlock()
	ws, err := s.loadOrReuseWriteStateLocked(ctx, sh, globalRules, ontHead)
	if err != nil || ws == nil {
		return false
	}
	existing := ws.factsByTier[tier]
	if len(existing) < len(normAtoms) {
		return false
	}
	have := make(map[string]struct{}, len(existing))
	for _, a := range existing {
		have[a] = struct{}{}
	}
	for _, a := range normAtoms {
		if _, ok := have[a]; !ok {
			return false
		}
	}
	return true
}

func (s *Service) saveWriteStateLocked(shard string, ws *activeShardWriteState) {
	s.writeStateMu.Lock()
	if s.writeStates == nil {
		s.writeStates = make(map[string]*activeShardWriteState, 16)
	}
	if len(s.writeStates) >= 64 {
		clear(s.writeStates)
	}
	s.writeStates[shard] = ws
	s.writeStateMu.Unlock()
}

func (s *Service) commitLawBookIncrementalLocked(
	ctx context.Context,
	shard string,
	tier int,
	newAtoms []string,
	newRules []string,
	remIn RememberInput,
) (*RememberResult, *LawBookStateSummary, error) {
	s.mu.RLock()
	globalRules := append([]string(nil), s.rules...)
	ontHead := s.ontologyHead
	s.mu.RUnlock()

	ws, err := s.loadOrReuseWriteStateLocked(ctx, shard, globalRules, ontHead)
	if err != nil {
		return nil, nil, err
	}

	candPreparsed := ws.preparsedFacts
	var addedPreparsed []reasoning.PreparsedFact
	if len(newAtoms) > 0 {
		candPreparsed = make([]reasoning.PreparsedFact, len(ws.preparsedFacts), len(ws.preparsedFacts)+len(newAtoms))
		copy(candPreparsed, ws.preparsedFacts)
		localSeen := make(map[string]struct{}, len(newAtoms))
		for _, raw := range newAtoms {
			atom, ok := reasoning.ParseGroundFact(raw)
			if !ok {
				continue
			}
			canon := atom.String()
			if _, inWS := ws.seenFactSet[canon]; inWS {
				continue
			}
			if _, inLocal := localSeen[canon]; inLocal {
				continue
			}
			localSeen[canon] = struct{}{}
			pf := reasoning.PreparsedFact{
				Atom:      atom,
				Canonical: canon,
				Meta:      reasoning.CommittedFact{Atom: canon},
			}
			candPreparsed = append(candPreparsed, pf)
			addedPreparsed = append(addedPreparsed, pf)
		}
	}

	nextRulesDAG := ws.rulesDAG
	nextConsProg := ws.consistencyProg
	var nextRulesByTier map[int][]string

	nextFactsByTier := ws.factsByTier
	if len(newAtoms) > 0 {
		nextFactsByTier = make(map[int][]string, len(ws.factsByTier)+1)
		for t, list := range ws.factsByTier {
			nextFactsByTier[t] = append([]string(nil), list...)
		}
		nextFactsByTier[tier] = append(nextFactsByTier[tier], newAtoms...)
	}
	var extraSafetyPreds []string
	if s.vaults != nil {
		if vs, vErr := s.vaults.List(shard); vErr == nil {
			for _, vr := range vs {
				if p := strings.TrimSpace(vr.ProhibitionPredicate); p != "" {
					extraSafetyPreds = append(extraSafetyPreds, p)
				}
			}
		}
	}

	if len(newRules) > 0 {
		nextRulesByTier = make(map[int][]string, len(ws.rulesByTier)+1)
		for t, list := range ws.rulesByTier {
			if t == tier {
				continue
			}
			nextRulesByTier[t] = list
		}
		nextRulesByTier[tier] = dedupeRuleSliceByHash(ws.rulesByTier[tier], newRules)

		if mErr := reasoning.ValidateTieredMonotonicityClosure(nextFactsByTier, nextRulesByTier, extraSafetyPreds); mErr != nil {
			return nil, nil, fmt.Errorf("memory: lattice monotonicity violation: %w", mErr)
		}
		nextRulesDAG, err = reasoning.CompileTieredRulesDAG(nextRulesByTier)
		if err != nil {
			return nil, nil, fmt.Errorf("memory: cumulative rule stratification failed: %w", err)
		}
		allFacts, allRules := collectActiveConsistencyProgram(nextFactsByTier, nextRulesByTier, globalRules)
		rep, cErr := reasoning.CheckOntologyConsistency(allFacts, allRules)
		if cErr != nil {
			return nil, nil, fmt.Errorf("memory: transactional consistency check failed: %w", cErr)
		}
		if rep != nil && !rep.Consistent {
			reasons := append(append([]string(nil), rep.Conflicts...), rep.DeonticViolations...)
			return nil, nil, fmt.Errorf("memory: Law Book consistency gate rejected commit: %s", strings.Join(reasons, "; "))
		}
		nextConsProg, err = buildConsistencyCompiledProgram(nextRulesByTier, globalRules)
		if err != nil {
			return nil, nil, fmt.Errorf("memory: compile consistency program: %w", err)
		}
	} else {
		if mErr := reasoning.ValidateTieredMonotonicityClosure(nextFactsByTier, ws.rulesByTier, extraSafetyPreds); mErr != nil {
			return nil, nil, fmt.Errorf("memory: lattice monotonicity violation: %w", mErr)
		}
		// Pure ABox fact assertion: rules did NOT change, so skip TBox class satisfiability and evaluate
		// ONLY the cone-sliced precompiled consistency rules!
		rep, cErr := reasoning.CheckPrecompiledABoxConsistency(candPreparsed, nextConsProg)
		if cErr != nil {
			return nil, nil, fmt.Errorf("memory: transactional consistency check failed: %w", cErr)
		}
		if rep != nil && !rep.Consistent {
			reasons := append(append([]string(nil), rep.Conflicts...), rep.DeonticViolations...)
			return nil, nil, fmt.Errorf("memory: Law Book consistency gate rejected commit: %s", strings.Join(reasons, "; "))
		}
	}

	// Prepare, seal under SchemeV4GGM, and commit atomically inside RunRepoTx while holding shard lock!
	remIn.AutoAnchor = false
	prep, err := s.prepareRememberItem(ctx, remIn)
	if err != nil {
		return nil, nil, err
	}
	var txOut rememberTxOutcome
	if err := s.db.RunRepoTx(func(rtx *store.RepoTx) error {
		var txErr error
		txOut, txErr = s.persistRememberTx(ctx, rtx, prep)
		return txErr
	}); err != nil {
		return nil, nil, err
	}
	res, err := s.finalizeRememberOutcome(ctx, prep, txOut, false, false)
	if err != nil {
		return nil, nil, err
	}

	// Update ABoxIndex incrementally (rebuilding ONLY `tier`'s Merkle trees when newAtoms > 0).
	nextABoxIdx := ws.aboxIdx
	if len(newAtoms) > 0 {
		baseEntries := ws.entriesByTier[tier]
		tierEntries := make([]core.ABoxEntry, len(baseEntries), len(baseEntries)+len(newAtoms))
		copy(tierEntries, baseEntries)
		for _, a := range newAtoms {
			tierEntries = append(tierEntries, buildABoxEntryForAtom(tier, a, res.HDP))
		}
		nextABoxIdx, err = core.OverlayTierABoxIndex(ws.aboxIdx, tier, tierEntries)
		if err != nil {
			return nil, nil, err
		}
		ws.entriesByTier[tier] = tierEntries
		ws.factsByTier[tier] = append(ws.factsByTier[tier], newAtoms...)
		ws.preparsedFacts = candPreparsed
		for _, pf := range addedPreparsed {
			ws.seenFactSet[pf.Canonical] = struct{}{}
		}
		ws.factCount += len(newAtoms)
	}
	if len(newRules) > 0 {
		ws.rulesByTier = nextRulesByTier
		ws.rulesDAG = nextRulesDAG
		ws.consistencyProg = nextConsProg
		totalRules := 0
		for _, list := range nextRulesByTier {
			totalRules += len(list)
		}
		ws.ruleCount = totalRules
	}
	ws.aboxIdx = nextABoxIdx
	ws.activeCount++
	ws.latestSeq = res.Seq
	ws.latestLeaf = res.Leaf
	ws.ontologyHead = ontHead
	s.saveWriteStateLocked(shard, ws)

	polRoot := ""
	if dag := s.PolicyDAG(); dag != nil {
		polRoot = dag.RootHex()
	}
	state := &LawBookStateSummary{
		Shard:        shard,
		ABoxRoot:     nextABoxIdx.TopRootHex(),
		RulesRoot:    ws.rulesDAG.RootHex(),
		PolicyRoot:   polRoot,
		FactCount:    ws.factCount,
		RuleCount:    ws.ruleCount,
		CurrentEpoch: s.lattice.CurrentEpoch(shard),
	}
	_ = s.db.SetJSON("lawbook_state:"+shard, state)
	return res, state, nil
}
