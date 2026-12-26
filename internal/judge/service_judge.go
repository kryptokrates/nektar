package judge

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/kryptokrates/nektar-core/bstack"
	"github.com/kryptokrates/nektar-core/chain"
	"github.com/kryptokrates/nektar-core/contracts"
	"github.com/kryptokrates/nektar-core/core"
	"github.com/kryptokrates/nektar-core/eventbus"
	"github.com/kryptokrates/nektar-core/lattice"
	"github.com/kryptokrates/nektar-core/memengine"
	"github.com/kryptokrates/nektar-core/store"
	"github.com/kryptokrates/nektar/internal/ilangpack"
	"github.com/kryptokrates/nektar/internal/judge/auditring"
	"github.com/kryptokrates/nektar/internal/offers"
	"github.com/kryptokrates/nektar/internal/policy"
	"github.com/kryptokrates/nektar/internal/reasoning"
	"github.com/kryptokrates/nektar/internal/verifycore"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/kryptokrates/nektar-core/protocol"
)

// Service is the deterministic Rules & Agent Safety Governor domain service embedding
// the shared pure-Go verifiable substrate (*memengine.Service) from nektar-core
// and extending it with Google Mangle Datalog PolicyDAG, Rules adjudication,
// and GGM KeyRing evaluation.
type Service struct {
	*memengine.Service

	mu                sync.RWMutex
	policyMu          sync.Mutex
	decisionMu        sync.Mutex
	policyText        string
	policyCommit      *policy.PolicyCommitment
	policyRef         *reasoning.FragmentRef
	policyDAG         *policy.PolicyDAG
	policyDAGRef      *reasoning.FragmentRef
	rules             []string
	committedRules    []reasoning.CommittedRule
	ontologyHead      string
	offers            *offers.Store
	unattendedMode    bool
	ownerKRMu         sync.Mutex
	ownerKRCache      map[string]cachedOwnerKeyRing
	shardDomainsCache map[string][]string
	shardCache        *compiledShardCache
	writeStateMu      sync.Mutex
	writeStates       map[string]*activeShardWriteState
	adjChainMu        sync.RWMutex
	adjChainCache     map[string][]protocol.AdjudicationTransition
	clockCacheMu      sync.RWMutex
	clockCache        map[string]cachedConsensusClock
	anchorFlightMu    sync.Mutex
	anchorInFlight    map[string]chan struct{}
	paidCacheMu       sync.Mutex
	issuerLogMu       sync.Mutex
	issuerHeadLoaded  bool
	issuerHead        IssuerTransparencyHead
	ruleDraftMu       sync.Mutex
	gateHitsMu        sync.Mutex
	gateHits          map[string]int
	chainRuntime      *ilangpack.ChainRuntimeTracker
	gateAudit         *auditring.Ring
	stateFragCacheMu  sync.Mutex
	stateFragCaches   map[string]*shardStateFragCache

	// Shorthand handles matching existing internal Rules methods.
	db      *store.DB
	port    *chain.Port
	groups  *bstack.GroupRegistry
	lattice *lattice.Manager
	objects bstack.ObjectStore
	bus     *eventbus.Bus
}

// Base returns the underlying shared nektar-core *memengine.Service (for discovery, backup, etc.).
func (s *Service) Base() *memengine.Service {
	if s == nil {
		return nil
	}
	return s.Service
}

// RecordGateTriggerHit increments the runtime rule-enforcement counter for canonicalTarget.
func (s *Service) RecordGateTriggerHit(canonicalTarget string) {
	if s == nil {
		return
	}
	t := strings.ToLower(strings.TrimSpace(canonicalTarget))
	if t == "" {
		return
	}
	s.gateHitsMu.Lock()
	defer s.gateHitsMu.Unlock()
	if s.gateHits == nil {
		s.gateHits = make(map[string]int)
	}
	s.gateHits["target:"+t]++
}

// SnapshotGateTriggerHits returns a defensive copy of runtime rule trigger counts.
func (s *Service) SnapshotGateTriggerHits() map[string]int {
	if s == nil {
		return nil
	}
	s.gateHitsMu.Lock()
	defer s.gateHitsMu.Unlock()
	if len(s.gateHits) == 0 {
		return nil
	}
	out := make(map[string]int, len(s.gateHits))
	for k, v := range s.gateHits {
		out[k] = v
	}
	return out
}

func validateInitialPolicyDAG(dag *policy.PolicyDAG, err error) (*policy.PolicyDAG, error) {
	if err != nil {
		return nil, err
	}
	if isoErr := policy.ProvePolicyDAGLevelIsolation(dag); isoErr != nil {
		return nil, isoErr
	}
	if conflicts, cErr := policy.DetectPolicyConflicts(dag); cErr != nil {
		return nil, cErr
	} else if len(conflicts) > 0 {
		return nil, fmt.Errorf("memory: PolicyDAG conflict detected (§14): %s", strings.Join(conflicts, "; "))
	}
	return dag, nil
}

func resolveInitialPolicyDAG(db *store.DB, cfgPolicy string, cfgRules []string) (*policy.PolicyDAG, error) {
	if len(cfgRules) > 0 {
		return validateInitialPolicyDAG(policy.CompilePolicyDAG(cfgRules))
	}
	if strings.TrimSpace(cfgPolicy) != "" {
		return validateInitialPolicyDAG(policy.CompilePolicyDAGText(cfgPolicy))
	}
	// Primary and sole source of truth: replay latest valid PolicyDAG fragment from __policies__.
	if polFrags, err := db.ListFragments(PoliciesShard); err == nil {
		for _, f := range slices.Backward(polFrags) {
			if f.Forgotten || len(f.Data) == 0 || !strictStoredFragmentHDPValid(f) {
				continue
			}
			var rec struct {
				Kind            string                           `json:"kind"`
				Rules           []string                         `json:"rules"`
				RuleRefs        map[string]reasoning.FragmentRef `json:"ruleRefs,omitempty"`
				InheritanceEdge *policy.PolicyEdgeCommitment     `json:"inheritanceEdge,omitempty"`
			}
			if json.Unmarshal(f.Data, &rec) == nil && rec.Kind == "mangle-policy-dag" {
				dag, err := validateInitialPolicyDAG(policy.CompilePolicyDAG(rec.Rules))
				if err != nil {
					return nil, err
				}
				return dag.WithRuleFragmentRefs(rec.RuleRefs).WithInheritanceEdge(rec.InheritanceEdge), nil
			}
		}
	}
	return validateInitialPolicyDAG(policy.CompilePolicyDAG(nil))
}

// New constructs Rules Service backed by nektar-core/memengine.
func New(db *store.DB, port *chain.Port, groups *bstack.GroupRegistry, objects bstack.ObjectStore, cfg Config) (*Service, error) {
	if db == nil || port == nil {
		return nil, errors.New("memory: db and chain port are required")
	}
	polDAG, err := resolveInitialPolicyDAG(db, cfg.PolicyText, cfg.PolicyDAGRules)
	if err != nil {
		return nil, err
	}
	pol := strings.Join(polDAG.Rules(), "\n")
	pc := &policy.PolicyCommitment{
		Name: "default",
		Text: pol,
		Hash: polDAG.RootHex(),
	}
	rules := append([]string(nil), cfg.DatalogRules...)
	baseCfg := cfg
	baseCfg.PolicyText = pol
	base, err := memengine.New(db, port, groups, objects, baseCfg)
	if err != nil {
		return nil, err
	}
	svc := &Service{
		Service:        base,
		policyText:     pol,
		policyCommit:   pc,
		policyDAG:      polDAG,
		rules:          rules,
		offers:         offers.NewStore(base.DB()),
		shardCache:     newCompiledShardCache(compiledShardCacheMaxEntries),
		chainRuntime:   ilangpack.NewChainRuntimeTracker(),
		unattendedMode: base.UnattendedMode(),
		db:             base.DB(),
		port:           base.Chain(),
		groups:         base.Groups(),
		lattice:        base.Lattice(),
		objects:        base.Objects(),
		bus:            base.EventBus(),
	}
	base.SetHooks(svc.buildEngineHooks())
	svc.offers.SetFragHooks(svc.AppendKeyedStateFrag, svc.ReplayStateFrags)
	_ = db.RecoverStaleBRC181Escalations(time.Now().Unix())
	if err := svc.hydrateLawShards(context.Background(), pc, rules); err != nil {
		_ = base.Close()
		return nil, fmt.Errorf("memory: hydrate law shards: %w", err)
	}
	svc.gateAudit = auditring.New(func(fCtx context.Context, batch []auditring.Event) {
		latestObs := make(map[string]any)
		for _, ev := range batch {
			svc.logAccessEvent(fCtx, "adjudicate_fast_gate", ev.Shard, 0, ev.Principal, ev.Allowed)
			if ev.ChainAgentKey != "" && ev.ChainObs != nil {
				latestObs[ev.ChainAgentKey] = ev.ChainObs
			}
		}
		for k, obs := range latestObs {
			_ = svc.appendKeyedStateFrag(fCtx, AccessLogShard, kindGateChainObs, k, obs)
		}
	})
	return svc, nil
}

// Close drains group-committed fast-gate audit events before closing the underlying memengine.Service.
func (s *Service) Close() error {
	if s == nil {
		return nil
	}
	if s.gateAudit != nil {
		s.gateAudit.Close()
	}
	if s.Service != nil {
		return s.Service.Close()
	}
	return nil
}

func (s *Service) buildEngineHooks() memengine.Hooks {
	return memengine.Hooks{
		Authorize: func(principal policy.Principal, action string, resource policy.Resource, contextAttrs map[string]string) (policy.Decision, error) {
			return s.AuthorizeActionWithContext(principal, action, resource, contextAttrs)
		},
		PolicyCommitmentHash: func() string {
			return s.combinedPolicyCommitmentHash()
		},
		PolicyDAGRoot: func() string {
			if dag := s.PolicyDAG(); dag != nil {
				return dag.RootHex()
			}
			return ""
		},
		CommittedRules: func() []reasoning.CommittedRule {
			return s.CommittedRules()
		},
		CheckRememberConsistency: func(ctx context.Context, in RememberInput, resolvedRefines []core.RefinementEdge) error {
			return s.checkRememberOntologyConsistency(ctx, in, resolvedRefines)
		},
		SanitizeForEntailment: reasoning.SanitizeFragmentTextForMangle,
		AppendConsensusTime:   reasoning.AppendConsensusTimeAtoms,
		Entail:                reasoning.TryEntailClaim,
		CheckCitationConsistency: func(refs []reasoning.FragmentRef, fetchedTexts map[reasoning.FragmentRef]string, rules []reasoning.CommittedRule) error {
			return s.checkJointCitationOntologyConsistency(refs, fetchedTexts, rules)
		},
		VerifyDerivations: func(ctx context.Context, rcp *reasoning.Receipt, facts map[reasoning.FragmentRef]VerifiedFactInfo, ruleHashes map[reasoning.FragmentRef]map[string]bool, maxBlockHeight int64, principal policy.Principal) (int, error) {
			return s.verifyReceiptDerivationsJudge(ctx, rcp, facts, ruleHashes, maxBlockHeight, principal)
		},
		ExtractRuleHashes: func(ref reasoning.FragmentRef, data []byte) (map[string]bool, string) {
			if ref.Seq == 0 && len(data) == 0 {
				hset := make(map[string]bool)
				for _, rt := range reasoning.BuiltinLawBookRules() {
					hset[reasoning.ComputeRuleHash(rt)] = true
				}
				return hset, ""
			}
			return verifycore.ExtractRuleHashesFromData(ref, data)
		},
		MatchesCommittedPolicyHash: func(committedHash, candidateHash string) bool {
			return s.matchesCommittedPolicyHash(committedHash, candidateHash)
		},
		RecordGroundedDecision: func(ctx context.Context, rcp *reasoning.Receipt, refs []reasoning.FragmentRef, autoAnchor bool) string {
			if decTuple := s.recordGroundedAnswerDecision(ctx, rcp, refs, autoAnchor); decTuple != nil {
				return decTuple.DecisionHash
			}
			return ""
		},
	}
}

// --- Thin private bridge helpers forwarding cleanly to embedded *memengine.Service ---

type openPlaintextOpts struct {
	principal       policy.Principal
	callerPub       string
	keyRing         *lattice.KeyRing
	disallowBorg    bool
	disallowPrivate bool
}

func (s *Service) lockShard(shard string) func() { return s.LockShard(shard) }

// AnchorShard delegates to the embedded memengine.Service.AnchorShard and invalidates
// cached consensus-clock and adjudication-transition chain state for shard.
func (s *Service) AnchorShard(ctx context.Context, shard string) (*store.BatchAnchor, error) {
	sh := strings.TrimSpace(shard)
	if sh == "" {
		sh = "default"
	}
	batch, err := s.Service.AnchorShard(ctx, sh)
	s.invalidateShardAnchorCaches(sh)
	return batch, err
}

func (s *Service) invalidateShardAnchorCaches(shard string) {
	if s == nil {
		return
	}
	s.clockCacheMu.Lock()
	if shard == "" {
		clear(s.clockCache)
	} else {
		delete(s.clockCache, shard)
	}
	s.clockCacheMu.Unlock()

	s.adjChainMu.Lock()
	if shard == "" {
		clear(s.adjChainCache)
	} else {
		delete(s.adjChainCache, shard)
	}
	s.adjChainMu.Unlock()
}

func (s *Service) openFragmentPlaintext(ctx context.Context, r store.FragmentRecord, opts openPlaintextOpts) ([]byte, bool) {
	return s.OpenFragmentPlaintext(ctx, r, memengine.OpenPlaintextOpts{
		Principal:       opts.principal,
		CallerPub:       opts.callerPub,
		KeyRing:         opts.keyRing,
		DisallowBorg:    opts.disallowBorg,
		DisallowPrivate: opts.disallowPrivate,
	})
}

func (s *Service) loadAndCheckReceiptEnvelope(tokenOrHash string) (*store.ReceiptRecord, *reasoning.Receipt, *ReceiptVerification) {
	return s.LoadAndCheckReceiptEnvelope(tokenOrHash)
}

func collectDerivationRuleRefs(step *reasoning.DerivationStep, seen map[reasoning.FragmentRef]bool, out *[]reasoning.FragmentRef) {
	memengine.CollectDerivationRuleRefs(step, seen, out)
}

func (s *Service) loadFragmentRefines(shard string, seq int64) []core.RefinementEdge {
	return s.LoadFragmentRefines(shard, seq)
}

func (s *Service) authorizeRecallRecord(polText string, principal policy.Principal, action string, r store.FragmentRecord) bool {
	return s.AuthorizeRecallRecord(polText, principal, action, r)
}

func (s *Service) proveWithMemo(ctx context.Context, shard string, seq int64, principal policy.Principal, memo *contracts.AnchorBatchMemo) (*contracts.ProofBundle, *contracts.VerifyResult, *contracts.AnchorBatchMemo, error) {
	return s.ProveWithMemo(ctx, shard, seq, principal, memo)
}

func (s *Service) buildSponsoredCompositeProofForFragment(rec store.FragmentRecord) (*verifycore.CompositeNotarizationProof, bool) {
	return s.BuildSponsoredCompositeProofForFragment(rec)
}

func (s *Service) verifyCompositeProofLocal(ctx context.Context, cnp *verifycore.CompositeNotarizationProof) (string, error) {
	return s.VerifyCompositeProofLocal(ctx, cnp)
}

func (s *Service) resolveFragmentConsensusTime(shard string, batchN int64) (int64, int64) {
	return s.ResolveFragmentConsensusTime(shard, batchN)
}

func (s *Service) signAndCommitReceipt(ctx context.Context, rcp *reasoning.Receipt, refs []reasoning.FragmentRef, autoAnchor bool, quorumSign func(signDigest []byte) (*core.QuorumAttestation, error)) (string, string, string, error) {
	return s.SignAndCommitReceipt(ctx, rcp, refs, autoAnchor, quorumSign)
}

func (s *Service) logAccessEvent(ctx context.Context, op, shard string, seq int64, principal policy.Principal, allowed bool) {
	s.LogAccessEvent(ctx, op, shard, seq, principal, allowed)
}

func (s *Service) prepareRememberItem(ctx context.Context, in RememberInput) (*memengine.PreparedRemember, error) {
	return s.PrepareRememberItem(ctx, in)
}

func (s *Service) persistRememberTx(ctx context.Context, rtx *store.RepoTx, prep *memengine.PreparedRemember) (memengine.RememberTxOutcome, error) {
	return s.PersistRememberTx(ctx, rtx, prep)
}

func (s *Service) finalizeRememberOutcome(ctx context.Context, prep *memengine.PreparedRemember, out memengine.RememberTxOutcome, skipAnchor, _ bool) (*RememberResult, error) {
	return s.FinalizeRememberOutcome(ctx, prep, out, skipAnchor)
}

// --- PolicyDAG, Ontology & Rules Management ---

func (s *Service) PolicyCommit() *policy.PolicyCommitment {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.policyCommit
}

func (s *Service) PolicyRef() *reasoning.FragmentRef {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if s.policyRef == nil {
		return nil
	}
	cp := *s.policyRef
	return &cp
}

func (s *Service) OntologyHead() string {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.ontologyHead
}

func (s *Service) CommittedRules() []reasoning.CommittedRule {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make([]reasoning.CommittedRule, len(s.committedRules))
	copy(out, s.committedRules)
	return out
}

func (s *Service) PolicyDAG() *policy.PolicyDAG {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.policyDAG
}

func (s *Service) PolicyDAGRef() *reasoning.FragmentRef {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if s.policyDAGRef == nil {
		return nil
	}
	cp := *s.policyDAGRef
	return &cp
}

func (s *Service) combinedPolicyCommitmentHash() string {
	cedarHash := ""
	if pc := s.PolicyCommit(); pc != nil && pc.Hash != "" {
		cedarHash = pc.Hash
	} else if defPC, pErr := policy.Canonicalize("default", policy.DefaultPolicySet); pErr == nil && defPC != nil {
		cedarHash = defPC.Hash
	}
	if dag := s.PolicyDAG(); dag != nil && dag.RootHex() != "" && cedarHash != "" {
		return core.ToHex(core.DSHA256(core.Concat(
			[]byte("nektar:policy-joint:v1"),
			decodeHex32(cedarHash),
			decodeHex32(dag.RootHex()),
		)))
	}
	return cedarHash
}

func (s *Service) hydratePolicyShard(ctx context.Context, pc *policy.PolicyCommitment) error {
	if s.policyDAG == nil {
		return nil
	}
	wantRoot := s.policyDAG.RootHex()
	if polFrags, err := s.db.ListFragments(PoliciesShard); err == nil {
		for _, f := range slices.Backward(polFrags) {
			if f.Forgotten || len(f.Data) == 0 || !strictStoredFragmentHDPValid(f) {
				continue
			}
			var rec struct {
				Kind    string `json:"kind"`
				Hash    string `json:"hash"`
				RootHex string `json:"rootHex"`
			}
			if json.Unmarshal(f.Data, &rec) == nil &&
				(strings.EqualFold(rec.RootHex, wantRoot) || strings.EqualFold(rec.Hash, wantRoot)) {
				ref := &reasoning.FragmentRef{Shard: PoliciesShard, Seq: f.Seq}
				s.policyRef = ref
				s.policyDAGRef = ref
				s.SetPolicyMetadata(pc.Text, pc, ref)
				return nil
			}
		}
	}
	ruleRefs, err := s.commitPolicyRuleFragments(ctx, s.policyDAG.Rules())
	if err != nil {
		return err
	}
	s.policyDAG = s.policyDAG.WithRuleFragmentRefs(ruleRefs)
	stored, _, err := s.CommitSystemAuditRecord(ctx, PoliciesShard, "mangle-policy-dag", map[string]any{
		"kind":      "mangle-policy-dag",
		"name":      pc.Name,
		"hash":      wantRoot,
		"rootHex":   wantRoot,
		"canonical": pc.Text,
		"rules":     s.policyDAG.Rules(),
		"ruleRefs":  ruleRefs,
	}, false)
	if err != nil {
		return fmt.Errorf("commit initial PolicyDAG to %s: %w", PoliciesShard, err)
	}
	if stored != nil {
		ref := &reasoning.FragmentRef{Shard: PoliciesShard, Seq: stored.Seq}
		s.policyRef = ref
		s.policyDAGRef = ref
		s.SetPolicyMetadata(pc.Text, pc, ref)
	}
	return nil
}

func appendUniqueCommittedRulesAtLevel(
	out []reasoning.CommittedRule,
	seenHash map[string]bool,
	ref reasoning.FragmentRef,
	rules []string,
	level int,
) []reasoning.CommittedRule {
	for _, rt := range rules {
		trimmed := strings.TrimSpace(rt)
		if trimmed == "" {
			continue
		}
		rh := reasoning.ComputeRuleHash(trimmed)
		if seenHash[rh] {
			continue
		}
		seenHash[rh] = true
		rc := ref
		out = append(out, reasoning.CommittedRule{
			RuleText: trimmed,
			Ref:      &rc,
			RuleHash: rh,
			Level:    level,
		})
	}
	return out
}

func (s *Service) hydrateOntologyShard(ctx context.Context, initRules []string) error {
	seenRuleHash := make(map[string]bool)
	if ontFrags, err := s.db.ListFragments(OntologyShard); err == nil {
		callerPub := ""
		if s.port != nil {
			callerPub = s.port.IdentityPubHex()
		}
		openOpts := openPlaintextOpts{principal: ownerPrincipal(), callerPub: callerPub}
		for _, f := range ontFrags {
			if f.Forgotten {
				continue
			}
			raw := f.Data
			if len(raw) == 0 && len(f.Ciphertext) > 0 {
				if pt, ok := s.openFragmentPlaintext(ctx, f, openOpts); ok {
					raw = pt
				}
			}
			if len(raw) == 0 {
				continue
			}
			s.committedRules = appendUniqueCommittedRulesAtLevel(
				s.committedRules,
				seenRuleHash,
				reasoning.FragmentRef{Shard: OntologyShard, Seq: f.Seq},
				verifycore.ExtractStoredAxiomRules(raw),
				f.Level,
			)
		}
	}
	for _, r := range initRules {
		trimmed := strings.TrimSpace(r)
		if trimmed == "" {
			continue
		}
		rh := reasoning.ComputeRuleHash(trimmed)
		if seenRuleHash[rh] {
			continue
		}
		stored, _, err := s.CommitSystemAuditRecord(ctx, OntologyShard, "mangle-rule", map[string]any{
			"kind":          string(reasoning.AxiomMangleRule),
			"compiledRule":  trimmed,
			"compiledRules": []string{trimmed},
			"ruleHash":      rh,
		}, false)
		if err != nil {
			return fmt.Errorf("commit initial rule to %s: %w", OntologyShard, err)
		}
		seenRuleHash[rh] = true
		ref := reasoning.FragmentRef{Shard: OntologyShard, Seq: stored.Seq}
		s.committedRules = append(s.committedRules, reasoning.CommittedRule{
			RuleText: trimmed,
			Ref:      &ref,
			RuleHash: rh,
		})
	}
	return nil
}

func (s *Service) hydrateLawShards(ctx context.Context, pc *policy.PolicyCommitment, initRules []string) error {
	if err := s.hydratePolicyShard(ctx, pc); err != nil {
		return err
	}
	if err := s.hydrateOntologyShard(ctx, initRules); err != nil {
		return err
	}
	s.syncRulesFromCommittedLocked()
	return nil
}

func (s *Service) syncRulesFromCommittedLocked() {
	rules := make([]string, 0, len(s.committedRules))
	var headBuf []byte
	headBuf = append(headBuf, core.TagOntologyV1...)
	for _, cr := range s.committedRules {
		rules = append(rules, cr.RuleText)
		headBuf = append(headBuf, []byte(cr.RuleHash)...)
	}
	s.rules = rules
	if len(s.committedRules) == 0 {
		s.ontologyHead = ""
	} else {
		s.ontologyHead = core.ToHex(core.SHA256(headBuf))
	}
	s.SetOntologyMetadata(s.committedRules, s.ontologyHead)
}
