package memory

import (
	"context"
	"errors"
	"fmt"
	"github.com/kryptokrates/nektar-core/bstack"
	"github.com/kryptokrates/nektar-core/core"
	"github.com/kryptokrates/nektar/internal/policy"
	"github.com/kryptokrates/nektar/internal/reasoning"
	"strings"
	"time"
)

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
