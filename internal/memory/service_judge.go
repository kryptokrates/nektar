package memory

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/bsv-blockchain/go-sdk/transaction"

	"github.com/kryptokrates/nektar-core/bstack"
	"github.com/kryptokrates/nektar-core/chain"
	"github.com/kryptokrates/nektar-core/contracts"
	"github.com/kryptokrates/nektar-core/core"
	"github.com/kryptokrates/nektar-core/eventbus"
	"github.com/kryptokrates/nektar-core/lattice"
	"github.com/kryptokrates/nektar-core/memengine"
	"github.com/kryptokrates/nektar-core/store"

	"github.com/kryptokrates/nektar/internal/policy"
	"github.com/kryptokrates/nektar/internal/reasoning"
	"github.com/kryptokrates/nektar/internal/spendpolicy"
	"github.com/kryptokrates/nektar/internal/verifycore"
)

// Service is the Robot Judge & Agent Safety Governor domain service embedding
// the shared pure-Go verifiable substrate (*memengine.Service) from nektar-core
// and extending it with Google Mangle Datalog PolicyDAG, Law Book adjudication,
// GGM KeyRing evaluation, L1 NektarAutomaton, and BRC-181 spend vaults.
type Service struct {
	*memengine.Service

	mu               sync.RWMutex
	decisionMu       sync.Mutex
	policyText       string
	policyCommit     *policy.PolicyCommitment
	policyRef        *reasoning.FragmentRef
	policyDAG        *policy.PolicyDAG
	policyDAGRef     *reasoning.FragmentRef
	rules            []string
	committedRules   []reasoning.CommittedRule
	ontologyHead     string
	vaultMu          sync.Mutex
	vaultLocks       map[string]*sync.Mutex
	brc181Mu         sync.Mutex
	brc181Allowances map[string]*spendpolicy.AgentAllowance
	brc181Tokens     *spendpolicy.TokenRegistry
	unattendedMode   bool
	optSigMu         sync.Mutex
	optSigCooldown   map[string]time.Time
	ownerKRMu         sync.Mutex
	ownerKRCache      map[string]cachedOwnerKeyRing
	shardDomainsCache map[string][]string
	shardCache        *compiledShardCache
	anchorFlightMu   sync.Mutex
	anchorInFlight   map[string]chan struct{}
	paidCacheMu      sync.Mutex

	// Shorthand handles matching existing internal Robot Judge methods.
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

func resolveInitialPolicyDAG(db *store.DB, cfgPolicy string, cfgRules []string) (*policy.PolicyDAG, error) {
	if len(cfgRules) > 0 {
		return policy.CompilePolicyDAG(cfgRules)
	}
	if strings.TrimSpace(cfgPolicy) != "" {
		return policy.CompilePolicyDAGText(cfgPolicy)
	}
	var saved []string
	if ok, _ := db.GetJSON("mangle_policy_dag_v1", &saved); ok && len(saved) > 0 {
		return policy.CompilePolicyDAG(saved)
	}
	return policy.CompilePolicyDAG(nil)
}

// New constructs a Robot Judge Service backed by nektar-core/memengine.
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
	if len(rules) == 0 {
		var savedRules []string
		if ok, _ := db.GetJSON("mangle_rules_v1", &savedRules); ok && len(savedRules) > 0 {
			rules = savedRules
		}
	}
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
		shardCache:     newCompiledShardCache(compiledShardCacheMaxEntries),
		unattendedMode: base.UnattendedMode(),
		db:             base.DB(),
		port:           base.Chain(),
		groups:         base.Groups(),
		lattice:        base.Lattice(),
		objects:        base.Objects(),
		bus:            base.EventBus(),
	}
	base.SetHooks(svc.buildEngineHooks())
	_ = db.RecoverStaleBRC181Escalations(time.Now().Unix())
	if err := svc.hydrateLawShards(context.Background(), pc, rules); err != nil {
		_ = base.Close()
		return nil, fmt.Errorf("memory: hydrate law shards: %w", err)
	}
	return svc, nil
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
	clearance       *lattice.Clearance
	keyRing         *lattice.KeyRing
	disallowBorg    bool
	disallowPrivate bool
}

func (s *Service) lockShard(shard string) func() { return s.LockShard(shard) }

func (s *Service) openFragmentPlaintext(ctx context.Context, r store.FragmentRecord, opts openPlaintextOpts) ([]byte, bool) {
	return s.OpenFragmentPlaintext(ctx, r, memengine.OpenPlaintextOpts{
		Principal:       opts.principal,
		CallerPub:       opts.callerPub,
		Clearance:       opts.clearance,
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

func (s *Service) resolveAnchorOwnerPKH(ctx context.Context) []byte {
	return s.ResolveAnchorOwnerPKH(ctx)
}

func (s *Service) finalizeAnchorBEEF(ctx context.Context, txid string, beef []byte, tx *transaction.Transaction) ([]byte, bool, int64, error) {
	return s.FinalizeAnchorBEEF(ctx, txid, beef, tx)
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

// --- PolicyDAG, Ontology & Law Shard Management (Robot Judge domain) ---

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
	stored, _, err := s.CommitSystemAuditRecord(ctx, PoliciesShard, "mangle-policy-dag", map[string]any{
		"kind":      "mangle-policy-dag",
		"name":      pc.Name,
		"hash":      wantRoot,
		"rootHex":   wantRoot,
		"canonical": pc.Text,
		"rules":     s.policyDAG.Rules(),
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

// SetPolicy updates the active Mangle Deductive PolicyDAG atomically from newline-delimited Horn clauses.
func (s *Service) SetPolicy(name, text string) (*policy.PolicyCommitment, error) {
	rules, err := policy.ParsePolicyDAGText(text)
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(name) == "" {
		name = "default"
	}
	_, pc, err := s.setPolicyDAGNamed(name, rules)
	if err != nil {
		return nil, err
	}
	return pc, nil
}

// AddRules validates stratification and TBox consistency and commits Mangle rules into __ontology__.
func (s *Service) AddRules(rules ...string) error {
	ctx := context.Background()
	var cleaned []string
	for _, r := range rules {
		if trimmed := strings.TrimSpace(r); trimmed != "" {
			cleaned = append(cleaned, trimmed)
		}
	}
	if len(cleaned) == 0 {
		return nil
	}
	s.mu.RLock()
	cumulative := make([]string, 0, len(s.rules)+len(cleaned))
	cumulative = append(cumulative, s.rules...)
	s.mu.RUnlock()
	cumulative = append(cumulative, cleaned...)

	if _, err := reasoning.CompileTieredRulesDAG(map[int][]string{0: cumulative}); err != nil {
		return fmt.Errorf("memory: rule stratification/syntax validation failed: %w", err)
	}
	if rep, err := reasoning.CheckOntologyConsistency(nil, cumulative); err != nil {
		return fmt.Errorf("memory: rule consistency check failed: %w", err)
	} else if rep != nil && !rep.Consistent {
		return fmt.Errorf("memory: inconsistent rules rejected: %s", strings.Join(rep.Conflicts, "; "))
	}

	var added []reasoning.CommittedRule
	for _, trimmed := range cleaned {
		rh := reasoning.ComputeRuleHash(trimmed)
		stored, _, err := s.CommitSystemAuditRecord(ctx, OntologyShard, "mangle-rule", map[string]any{
			"kind":          string(reasoning.AxiomMangleRule),
			"compiledRule":  trimmed,
			"compiledRules": []string{trimmed},
			"ruleHash":      rh,
		}, false)
		if err != nil {
			return fmt.Errorf("memory: commit rule to %s: %w", OntologyShard, err)
		}
		ref := reasoning.FragmentRef{Shard: OntologyShard, Seq: stored.Seq}
		added = append(added, reasoning.CommittedRule{
			RuleText: trimmed,
			Ref:      &ref,
			RuleHash: rh,
		})
	}
	s.mu.Lock()
	seen := make(map[string]bool, len(s.committedRules))
	for _, cr := range s.committedRules {
		seen[cr.RuleHash] = true
	}
	nextCommitted := append([]reasoning.CommittedRule(nil), s.committedRules...)
	for _, cr := range added {
		if !seen[cr.RuleHash] {
			seen[cr.RuleHash] = true
			nextCommitted = append(nextCommitted, cr)
		}
	}
	nextRules := make([]string, 0, len(nextCommitted))
	for _, cr := range nextCommitted {
		nextRules = append(nextRules, cr.RuleText)
	}
	s.mu.Unlock()

	if err := s.db.SetJSON("mangle_rules_v1", nextRules); err != nil {
		return fmt.Errorf("memory: persist mangle rules: %w", err)
	}
	s.mu.Lock()
	s.committedRules = nextCommitted
	s.syncRulesFromCommittedLocked()
	s.mu.Unlock()
	return nil
}

// CommitOntologyAxioms compiles DL-Lite / OWL 2 RL / deontic axioms into stratified Mangle rules.
func (s *Service) CommitOntologyAxioms(ctx context.Context, axioms []reasoning.OntologyAxiom, autoAnchor bool) (*OntologyCommitResult, error) {
	if len(axioms) == 0 {
		return nil, errors.New("memory: at least one ontology axiom is required")
	}
	type compiledAx struct {
		axiom reasoning.OntologyAxiom
		rules []string
	}
	finalized := make([]reasoning.OntologyAxiom, 0, len(axioms))
	compiledList := make([]compiledAx, 0, len(axioms))
	var allCompiledRules []string
	for i, ax := range axioms {
		f, rules, err := reasoning.FinalizeAxiom(ax)
		if err != nil {
			return nil, fmt.Errorf("memory: axiom %d invalid: %w", i, err)
		}
		finalized = append(finalized, f)
		compiledList = append(compiledList, compiledAx{axiom: f, rules: rules})
		allCompiledRules = append(allCompiledRules, rules...)
	}
	s.mu.RLock()
	cumulativeTBox := make([]string, 0, len(s.rules)+len(allCompiledRules))
	cumulativeTBox = append(cumulativeTBox, s.rules...)
	s.mu.RUnlock()
	cumulativeTBox = append(cumulativeTBox, allCompiledRules...)
	if rep, err := reasoning.CheckOntologyConsistency(nil, cumulativeTBox); err != nil {
		return nil, fmt.Errorf("memory: ontology consistency check failed: %w", err)
	} else if rep != nil && !rep.Consistent {
		return nil, fmt.Errorf("memory: inconsistent ontology (conflicts=%v violations=%v)", rep.Conflicts, rep.DeonticViolations)
	}

	var added []reasoning.CommittedRule
	var refs []reasoning.FragmentRef
	for _, item := range compiledList {
		ax := item.axiom
		primaryRule := ""
		if len(item.rules) > 0 {
			primaryRule = item.rules[0]
		}
		stored, _, err := s.CommitSystemAuditRecordAtLevel(ctx, OntologyShard, "ontology-axiom", ax.Level, map[string]any{
			"id":            ax.ID,
			"kind":          string(ax.Kind),
			"subject":       ax.Subject,
			"object":        ax.Object,
			"ruleText":      ax.RuleText,
			"level":         ax.Level,
			"compiledRule":  primaryRule,
			"compiledRules": item.rules,
			"axiomHash":     ax.Hash,
		}, false)
		if err != nil {
			return nil, fmt.Errorf("memory: commit axiom to %s: %w", OntologyShard, err)
		}
		ref := reasoning.FragmentRef{Shard: OntologyShard, Seq: stored.Seq}
		refs = append(refs, ref)
		for _, rt := range item.rules {
			rc := ref
			added = append(added, reasoning.CommittedRule{
				RuleText: rt,
				Ref:      &rc,
				RuleHash: reasoning.ComputeRuleHash(rt),
				Level:    ax.Level,
			})
		}
	}

	s.mu.Lock()
	seen := make(map[string]bool, len(s.committedRules))
	for _, cr := range s.committedRules {
		seen[cr.RuleHash] = true
	}
	nextCommitted := append([]reasoning.CommittedRule(nil), s.committedRules...)
	for _, cr := range added {
		if !seen[cr.RuleHash] {
			seen[cr.RuleHash] = true
			nextCommitted = append(nextCommitted, cr)
		}
	}
	nextRules := make([]string, 0, len(nextCommitted))
	for _, cr := range nextCommitted {
		nextRules = append(nextRules, cr.RuleText)
	}
	s.mu.Unlock()

	if err := s.db.SetJSON("mangle_rules_v1", nextRules); err != nil {
		return nil, fmt.Errorf("memory: persist ontology rules: %w", err)
	}
	s.mu.Lock()
	s.committedRules = nextCommitted
	s.syncRulesFromCommittedLocked()
	head := s.ontologyHead
	s.mu.Unlock()

	var anchorTxID string
	if autoAnchor && s.port != nil {
		batch, err := s.AnchorShard(ctx, OntologyShard)
		if err != nil {
			return nil, err
		}
		if batch != nil {
			anchorTxID = batch.TxID
		}
	}
	return &OntologyCommitResult{
		OntologyHead: head,
		Axioms:       finalized,
		RuleRefs:     refs,
		AnchorTxID:   anchorTxID,
	}, nil
}

// SetPolicyDAG compiles and commits a new Mangle Deductive Policy DAG (§14).
func (s *Service) SetPolicyDAG(rules []string) (*policy.PolicyDAG, error) {
	dag, _, err := s.setPolicyDAGNamed("mangle-policy-dag", rules)
	return dag, err
}

func (s *Service) setPolicyDAGNamed(name string, rules []string) (*policy.PolicyDAG, *policy.PolicyCommitment, error) {
	dag, err := policy.CompilePolicyDAG(rules)
	if err != nil {
		return nil, nil, err
	}
	if err := policy.ProvePolicyDAGLevelIsolation(dag); err != nil {
		return nil, nil, err
	}
	if conflicts, cErr := policy.DetectPolicyConflicts(dag); cErr != nil {
		return nil, nil, cErr
	} else if len(conflicts) > 0 {
		return nil, nil, fmt.Errorf("memory: PolicyDAG conflict detected (§14): %s", strings.Join(conflicts, "; "))
	}
	s.mu.RLock()
	prevDAG := s.policyDAG
	var prevRef *reasoning.FragmentRef
	if s.policyDAGRef != nil {
		cp := *s.policyDAGRef
		prevRef = &cp
	} else if s.policyRef != nil {
		cp := *s.policyRef
		prevRef = &cp
	}
	s.mu.RUnlock()

	canonical := strings.Join(dag.Rules(), "\n")
	pc := &policy.PolicyCommitment{
		Name: name,
		Text: canonical,
		Hash: dag.RootHex(),
	}
	payload := map[string]any{
		"kind":      "mangle-policy-dag",
		"name":      name,
		"hash":      dag.RootHex(),
		"rootHex":   dag.RootHex(),
		"canonical": canonical,
		"rules":     dag.Rules(),
	}
	if prevRef != nil && prevDAG != nil {
		payload["prevSeq"] = prevRef.Seq
		payload["prevHash"] = prevDAG.RootHex()
		payload["prevRootHex"] = prevDAG.RootHex()
		if edge, eErr := policy.FinalizePolicyEdge(policy.PolicyEdgeCommitment{
			ParentHash: prevDAG.RootHex(),
			ChildHash:  dag.RootHex(),
			Timestamp:  time.Now().Unix(),
		}); eErr == nil {
			payload["inheritanceEdge"] = edge
		}
	}
	stored, _, err := s.CommitSystemAuditRecord(context.Background(), PoliciesShard, "mangle-policy-dag", payload, false)
	if err != nil {
		return nil, nil, fmt.Errorf("memory: commit PolicyDAG to %s: %w", PoliciesShard, err)
	}
	if err := s.db.SetJSON("mangle_policy_dag_v1", dag.Rules()); err != nil {
		return nil, nil, fmt.Errorf("memory: persist PolicyDAG: %w", err)
	}
	s.mu.Lock()
	s.policyDAG = dag
	s.policyText = canonical
	s.policyCommit = pc
	var ref *reasoning.FragmentRef
	if stored != nil {
		ref = &reasoning.FragmentRef{Shard: PoliciesShard, Seq: stored.Seq}
		s.policyRef = ref
		s.policyDAGRef = ref
	}
	s.mu.Unlock()
	s.SetPolicyMetadata(canonical, pc, ref)
	return dag, pc, nil
}

// ProvePolicyAuthorization evaluates the PolicyDAG ∧ DeonticOntology authorizer and returns a PolicyDAGProof.
func (s *Service) ProvePolicyAuthorization(principal policy.Principal, action string, resource policy.Resource) (*policy.PolicyDAGProof, error) {
	dec, err := s.AuthorizeAction(principal, action, resource)
	if err != nil {
		return nil, err
	}
	if !dec.Allow {
		return nil, errors.New("memory: authorization denied by PolicyDAG ∧ DeonticOntology policy")
	}
	s.mu.RLock()
	dag := s.policyDAG
	s.mu.RUnlock()
	if dag == nil {
		return nil, errors.New("memory: PolicyDAG not initialized")
	}
	proof, ok, err := dag.EvaluateAndProve(principal, action, resource)
	if err != nil {
		return nil, err
	}
	if !ok || proof == nil {
		return nil, errors.New("memory: PolicyDAG proof generation failed")
	}
	return proof, nil
}

// AuthorizeAction evaluates PolicyDAG ∧ DeonticOntology for (principal, action, resource).
func (s *Service) AuthorizeAction(principal policy.Principal, action string, resource policy.Resource) (policy.Decision, error) {
	return s.AuthorizeActionWithContext(principal, action, resource, nil)
}

// --- Mangle Consistency & Derivation Hooks for memengine ---

func (s *Service) collectRefinementAncestorAtoms(ctx context.Context, refines []core.RefinementEdge) []string {
	if len(refines) == 0 {
		return nil
	}
	var out []string
	visited := make(map[string]bool)
	queue := append([]core.RefinementEdge(nil), refines...)
	openOpts := openPlaintextOpts{principal: ownerPrincipal(), callerPub: s.port.IdentityPubHex()}
	for steps := 0; len(queue) > 0 && steps < 32; steps++ {
		e := queue[0]
		queue = queue[1:]
		if (e.Kind != core.RefinementRefines && e.Kind != core.RefinementDerivedFrom) || e.TargetSeq <= 0 {
			continue
		}
		key := fmt.Sprintf("%s#%d", e.TargetShard, e.TargetSeq)
		if visited[key] {
			continue
		}
		visited[key] = true
		anc, err := s.db.GetFragment(e.TargetShard, e.TargetSeq)
		if err != nil || anc.Forgotten {
			continue
		}
		if pt, ok := s.openFragmentPlaintext(ctx, anc, openOpts); ok {
			for line := range strings.SplitSeq(string(pt), "\n") {
				if atom, okA := reasoning.ParseGroundFact(line); okA {
					out = append(out, atom.String())
				}
			}
		}
		queue = append(queue, s.loadFragmentRefines(e.TargetShard, e.TargetSeq)...)
	}
	return out
}

func (s *Service) checkRememberOntologyConsistency(ctx context.Context, in RememberInput, resolvedRefines []core.RefinementEdge) error {
	if len(in.Triples) == 0 && len(resolvedRefines) == 0 {
		return nil
	}
	rules := s.CommittedRules()
	if len(rules) == 0 {
		return nil
	}
	var ruleStrs []string
	for _, r := range rules {
		if strings.TrimSpace(r.RuleText) != "" {
			ruleStrs = append(ruleStrs, r.RuleText)
		}
	}
	var factStrs []string
	for _, tr := range in.Triples {
		if fin, err := reasoning.FinalizeTriple(tr); err == nil {
			if atoms, aErr := fin.ToMangleAtoms(); aErr == nil {
				factStrs = append(factStrs, atoms...)
			}
		}
	}
	if len(resolvedRefines) > 0 {
		for line := range strings.SplitSeq(in.Text, "\n") {
			if atom, okA := reasoning.ParseGroundFact(line); okA {
				factStrs = append(factStrs, atom.String())
			}
		}
		factStrs = append(factStrs, s.collectRefinementAncestorAtoms(ctx, resolvedRefines)...)
	}
	if len(factStrs) == 0 {
		return nil
	}
	rep, err := reasoning.CheckOntologyConsistency(factStrs, ruleStrs)
	if err != nil {
		return fmt.Errorf("memory: pre-commit ontology consistency check: %w", err)
	}
	if rep != nil && !rep.Consistent {
		return fmt.Errorf("memory: pre-commit ontology conflict rejected write: %s", strings.Join(rep.Conflicts, "; "))
	}
	return nil
}

func (s *Service) checkJointCitationOntologyConsistency(refs []reasoning.FragmentRef, fetchedTexts map[reasoning.FragmentRef]string, committedRules []reasoning.CommittedRule) error {
	var facts []string
	for _, r := range refs {
		txt := fetchedTexts[r]
		for line := range strings.SplitSeq(txt, "\n") {
			if atom, okA := reasoning.ParseGroundFact(line); okA {
				facts = append(facts, atom.String())
			} else if tr, okT := reasoning.ParseNTripleLine(line); okT {
				if atoms, aErr := tr.ToMangleAtoms(); aErr == nil {
					facts = append(facts, atoms...)
				}
			}
		}
	}
	if len(facts) == 0 {
		return nil
	}
	var rules []string
	for _, cr := range committedRules {
		if cr.RuleText != "" {
			rules = append(rules, cr.RuleText)
		}
	}
	rep, err := reasoning.CheckOntologyConsistency(facts, rules)
	if err == nil && rep != nil && !rep.Consistent {
		return fmt.Errorf("memory: ontology contradiction across cited premises (§15): %s", strings.Join(rep.Conflicts, "; "))
	}
	return nil
}

func (s *Service) verifyDerivationFactAtom(
	factPlaintextByRef map[reasoning.FragmentRef]VerifiedFactInfo,
	ref reasoning.FragmentRef,
	expectedHDP string,
	atom string,
) error {
	wantAtom, okA := reasoning.ParseGroundFact(atom)
	if !okA {
		return fmt.Errorf("invalid ground atom %q", atom)
	}
	sym := wantAtom.Predicate.Symbol
	if ref.Seq == 0 && (sym == "consensus_clock_ms" || sym == "consensus_tip_height" || sym == "consensus_time" || sym == "consensus_height" ||
		strings.HasPrefix(sym, "input_") || strings.HasPrefix(sym, "req_") || strings.HasPrefix(sym, "case_")) {
		return nil
	}
	info, ok := factPlaintextByRef[ref]
	if !ok {
		return fmt.Errorf("cited fact %s#%d not verified", ref.Shard, ref.Seq)
	}
	if expectedHDP != "" && !strings.EqualFold(info.HDP, expectedHDP) {
		return fmt.Errorf("fact %s#%d HDP mismatch", ref.Shard, ref.Seq)
	}
	for _, extracted := range extractStrictGroundAtomsFromPayload([]byte(info.Text)) {
		if extracted == wantAtom.String() {
			return nil
		}
	}
	for line := range strings.SplitSeq(info.Text, "\n") {
		if parsed, okL := reasoning.ParseGroundFact(line); okL && parsed.String() == wantAtom.String() {
			return nil
		}
	}
	return fmt.Errorf("atom %s not found in fragment %s#%d", wantAtom.String(), ref.Shard, ref.Seq)
}

func (s *Service) collectActiveABoxFactsForShards(ctx context.Context, refs []reasoning.FragmentRef, maxBlockHeight int64, principal policy.Principal) []string {
	seenShards := make(map[string]bool)
	openOpts := openPlaintextOpts{principal: principal, callerPub: s.port.IdentityPubHex()}
	isOp := isOperatorPrincipal(principal)
	var facts []string
	for _, ref := range refs {
		if ref.Shard == "" || seenShards[ref.Shard] {
			continue
		}
		seenShards[ref.Shard] = true
		sup := s.CollectSupersededSeqsAtHeight(ref.Shard, maxBlockHeight)
		recs, err := s.db.ListFragments(ref.Shard)
		if err != nil {
			continue
		}
		for _, r := range recs {
			if r.Forgotten || sup[r.Seq] > 0 || !verifyStoredFragmentLeaf(r) {
				continue
			}
			if !isOp && !s.authorizeRecallRecord("", principal, "read", r) {
				continue
			}
			if pt, ok := s.openFragmentPlaintext(ctx, r, openOpts); ok {
				if extracted := extractStrictGroundAtomsFromPayload(pt); len(extracted) > 0 {
					facts = append(facts, extracted...)
				} else {
					for line := range strings.SplitSeq(string(pt), "\n") {
						if atom, okA := reasoning.ParseGroundFact(line); okA {
							facts = append(facts, atom.String())
						} else if tr, okT := reasoning.ParseNTripleLine(line); okT {
							if atoms, aErr := tr.ToMangleAtoms(); aErr == nil {
								facts = append(facts, atoms...)
							}
						}
					}
				}
			}
		}
	}
	return facts
}

func (s *Service) verifyReceiptDerivationsJudge(
	ctx context.Context,
	rcp *reasoning.Receipt,
	factPlaintextByRef map[reasoning.FragmentRef]VerifiedFactInfo,
	ruleHashesByRef map[reasoning.FragmentRef]map[string]bool,
	maxBlockHeight int64,
	principal policy.Principal,
) (int, error) {
	// Augment seq==0 builtin temporal rules for active facts if needed.
	for rr, hset := range ruleHashesByRef {
		if rr.Seq == 0 {
			activeFacts := s.collectActiveABoxFactsForShards(ctx, rcp.FragmentRefs, maxBlockHeight, principal)
			for _, rt := range reasoning.BuiltinTemporalBridgeRulesForFacts(activeFacts) {
				hset[reasoning.ComputeRuleHash(rt)] = true
			}
		}
	}
	factVer := func(ref reasoning.FragmentRef, expectedHDP string, atom string) error {
		return s.verifyDerivationFactAtom(factPlaintextByRef, ref, expectedHDP, atom)
	}
	ruleVer := func(ref *reasoning.FragmentRef, ruleHash string, _ string) error {
		if ref == nil {
			return errors.New("uncommitted rule (missing ruleRef)")
		}
		hset, ok := ruleHashesByRef[*ref]
		if !ok || !hset[ruleHash] {
			return fmt.Errorf("rule hash %s not committed at %s#%d", ruleHash, ref.Shard, ref.Seq)
		}
		return nil
	}
	var negFacts, negRules []string
	negLoaded := false
	negVer := func(positiveAtom string) error {
		if !negLoaded {
			negFacts = s.collectActiveABoxFactsForShards(ctx, rcp.FragmentRefs, maxBlockHeight, principal)
			for _, cr := range s.CommittedRules() {
				if cr.RuleText != "" && int64(cr.Level) <= principal.Level {
					negRules = append(negRules, cr.RuleText)
				}
			}
			negLoaded = true
		}
		return reasoning.CheckNotEntailed(negFacts, negRules, positiveAtom)
	}
	verified := 0
	for i := range rcp.Derivations {
		if dErr := reasoning.VerifyDerivationProofWithNegation(&rcp.Derivations[i], factVer, ruleVer, negVer); dErr != nil {
			return verified, fmt.Errorf("derivation proof %d invalid: %w", i, dErr)
		}
		verified++
	}
	return verified, nil
}

// --- Judge-Specific LightBSV Carriers & Revocation Helpers ---

// RevokeBorgMemberAndRotateEpoch removes memberPubHex from groupID, records SMT revocation,
// rotates the CLKA GGM lattice epoch, and marks affected access passes revoked.
func (s *Service) RevokeBorgMemberAndRotateEpoch(ctx context.Context, groupID, shard, memberPubHex string) (uint64, string, error) {
	if s == nil {
		return 0, "", errors.New("memory: nil service")
	}
	sh := strings.TrimSpace(shard)
	if sh == "" {
		sh = "default"
	}
	if err := ValidateShardName(sh, false); err != nil {
		return 0, "", err
	}
	cleanMember := strings.ToLower(strings.TrimSpace(memberPubHex))
	if _, _, err := core.ParseFastStrictPubKey(cleanMember); err != nil {
		return 0, "", fmt.Errorf("memory: invalid memberPubHex: %w", err)
	}
	if gid := strings.TrimSpace(groupID); gid != "" && s.groups != nil {
		if _, err := s.groups.RevokeMember(gid, cleanMember); err != nil {
			return 0, "", err
		}
	}
	smtRoot, err := s.RevokeKey(ctx, cleanMember, "borg_member_revoked")
	if err != nil {
		return 0, "", err
	}
	newEpoch, err := s.RotateLatticeEpoch(sh)
	if err != nil {
		return 0, "", err
	}
	s.MarkAccessPassesRevokedByMember(sh, cleanMember, "")
	return newEpoch, smtRoot, nil
}

// PublishLawBookReleaseCarrier exports shard as a signed .zip Law Book and publishes an nk\x02 carrier.
func (s *Service) PublishLawBookReleaseCarrier(ctx context.Context, shard string, priceSats uint64) (*bstack.SignedLawBookRelease, string, []byte, error) {
	if s == nil || s.port == nil {
		return nil, "", nil, errors.New("memory: chain port required")
	}
	zipBytes, man, err := s.ExportLawBookZip(ctx, shard, nil)
	if err != nil {
		return nil, "", nil, err
	}
	bstoreHash := ""
	if s.objects != nil {
		if h, sErr := s.StoreArtifactInBstore(zipBytes); sErr == nil {
			bstoreHash = h
		}
	}
	pubHex := strings.ToLower(strings.TrimSpace(s.port.IdentityPubHex()))
	if pubHex == "" {
		return nil, "", nil, errors.New("memory: BRC-100 identity pubkey unavailable")
	}
	relID, err := core.NewTraceUUIDv7()
	if err != nil {
		return nil, "", nil, err
	}
	netTok := bstack.NetTopicToken(s.port.Network())
	ad := bstack.LawBookReleaseAd{
		ReleaseID:     relID,
		Pub:           pubHex,
		Net:           s.port.Network(),
		Shard:         man.Shard,
		ABoxRoot:      man.ABoxRoot,
		RulesRoot:     man.RulesRoot,
		PolicyRoot:    man.PolicyRoot,
		BstoreHashHex: bstoreHash,
		PriceSats:     priceSats,
		Exp:           time.Now().Add(24 * time.Hour).UnixMilli(),
	}
	rawCBOR, err := ad.EncodeCanonicalCBOR()
	if err != nil {
		return nil, "", nil, err
	}
	sigHex, err := bstack.SignArtifactRawWithWallet(ctx, s.port.WalletInterface(), ad.DomainTag(), rawCBOR)
	if err != nil {
		return nil, "", nil, err
	}
	signed := bstack.SignedLawBookRelease{Release: ad, Sig: sigHex, RawCBOR: rawCBOR}
	mp, err := bstack.NewLawBookReleasePayload(signed)
	if err != nil {
		return nil, "", nil, err
	}
	topic := fmt.Sprintf("tm_nektar_%s_%s", netTok, bstack.LaneNibble(man.Shard))
	beef, err := s.MintAndPublishMarketCarrier(ctx, topic, mp)
	if err != nil {
		return nil, "", nil, err
	}
	return &signed, topic, beef, nil
}

// PublishAdjudicationHeadCarrier signs the latest AdjudicationTransition on shard and broadcasts it.
func (s *Service) PublishAdjudicationHeadCarrier(ctx context.Context, shard string) (*bstack.SignedAdjudicationHead, string, []byte, error) {
	if s == nil || s.port == nil {
		return nil, "", nil, errors.New("memory: chain port required")
	}
	sh := strings.TrimSpace(shard)
	if sh == "" {
		sh = "default"
	}
	list, err := s.ListAdjudicationTransitions(sh)
	if err != nil || len(list) == 0 {
		return nil, "", nil, fmt.Errorf("memory: no adjudication transitions on shard %q", sh)
	}
	tip := list[len(list)-1]
	pubHex := strings.ToLower(strings.TrimSpace(s.port.IdentityPubHex()))
	if pubHex == "" {
		return nil, "", nil, errors.New("memory: BRC-100 identity pubkey unavailable")
	}
	ad := bstack.AdjudicationHeadAd{
		Pub:               pubHex,
		Net:               s.port.Network(),
		Shard:             sh,
		Seq:               int64(tip.Seq), // #nosec G115 -- monotonic step counter
		PostStateRoot:     tip.PostStateRoot,
		RulesRoot:         tip.RulesRoot,
		PolicyRoot:        tip.PolicyRoot,
		ClearanceRoot:     tip.ClearanceRoot,
		RevocationSMTRoot: tip.RevocationSMTRoot,
		Verdict:           string(tip.Verdict),
		AnchorTxID:        tip.AnchorTxID,
		Exp:               time.Now().Add(24 * time.Hour).UnixMilli(),
	}
	rawCBOR, err := ad.EncodeCanonicalCBOR()
	if err != nil {
		return nil, "", nil, err
	}
	sigHex, err := bstack.SignArtifactRawWithWallet(ctx, s.port.WalletInterface(), ad.DomainTag(), rawCBOR)
	if err != nil {
		return nil, "", nil, err
	}
	signed := bstack.SignedAdjudicationHead{Head: ad, Sig: sigHex, RawCBOR: rawCBOR}
	mp, err := bstack.NewAdjudicationHeadPayload(signed)
	if err != nil {
		return nil, "", nil, err
	}
	topic := fmt.Sprintf("tm_nektar_%s_%s", bstack.NetTopicToken(s.port.Network()), bstack.LaneNibble(sh))
	beef, err := s.MintAndPublishMarketCarrier(ctx, topic, mp)
	if err != nil {
		return nil, "", nil, err
	}
	return &signed, topic, beef, nil
}

// --- Execution Trace Bundling for Robot Judge AuditBundle ---

type auditTraceAccumulator struct {
	principal       policy.Principal
	allowUnanchored bool
	seenTraceKeys   map[string]bool
	traceEv         map[string]AuditFragmentEvidence
}

func (s *Service) collectCleanAuditSessionSteps(
	ctx context.Context,
	space, sessID string,
	acc *auditTraceAccumulator,
) ([]core.CanonicalTransition, error) {
	sessRecs, sErr := s.db.ListSessionTraces(space, sessID, 256)
	if sErr != nil {
		return nil, sErr
	}
	if len(sessRecs) == 0 {
		return nil, nil
	}
	for _, sr := range sessRecs {
		if sr.Level >= LockedNoteLevel {
			return nil, nil
		}
	}
	steps := make([]core.CanonicalTransition, 0, len(sessRecs))
	for _, sr := range sessRecs {
		evKey := fmt.Sprintf("%s#%d", sr.Shard, sr.Seq)
		if !acc.seenTraceKeys[evKey] {
			ev, eErr := s.buildAuditFragmentEvidence(ctx, reasoning.FragmentRef{Shard: sr.Shard, Seq: sr.Seq}, acc.principal, acc.allowUnanchored)
			if eErr != nil {
				return nil, eErr
			}
			ev.RecordClass = core.RecordClassTrace
			acc.seenTraceKeys[evKey] = true
			acc.traceEv[evKey] = ev
		}
		ct, oErr := s.OpenTraceTransition(ctx, sr, acc.principal)
		if oErr != nil {
			return nil, oErr
		}
		steps = append(steps, ct)
	}
	return steps, nil
}

func (s *Service) populateAuditExecutionTraces(ctx context.Context, bundle *AuditBundle, principal policy.Principal, allowUnanchored bool) error {
	if s == nil || s.db == nil || bundle == nil {
		return nil
	}
	acc := &auditTraceAccumulator{
		principal:       principal,
		allowUnanchored: allowUnanchored,
		seenTraceKeys:   make(map[string]bool),
		traceEv:         make(map[string]AuditFragmentEvidence),
	}
	bySession := make(map[string][]core.CanonicalTransition)
	sessionsToLoad := make(map[string]string)

	for _, citeRef := range bundle.Receipt.FragmentRefs {
		if IsSystemShard(citeRef.Shard) {
			continue
		}
		lineageRecs, err := s.db.GetNoteLineage(citeRef.Shard, citeRef.Seq, 32)
		if err != nil {
			continue
		}
		for _, lr := range lineageRecs {
			if lr.Level < LockedNoteLevel && lr.SessionID != "" {
				sessionsToLoad[lr.Shard+"\x00"+lr.SessionID] = lr.Shard
			}
		}
	}
	for sk, sp := range sessionsToLoad {
		sessID := strings.SplitN(sk, "\x00", 2)[1]
		steps, err := s.collectCleanAuditSessionSteps(ctx, sp, sessID, acc)
		if err != nil {
			return err
		}
		if len(steps) > 0 {
			bySession[sp+":"+sessID] = steps
		}
	}
	if len(bySession) > 0 {
		bundle.ExecutionTraces = bySession
		bundle.TraceEvidence = acc.traceEv
	}
	return nil
}
