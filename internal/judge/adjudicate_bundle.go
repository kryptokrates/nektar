package judge

import (
	"context"
	"encoding/json"
	"fmt"
	"github.com/kryptokrates/nektar-core/contracts"
	"github.com/kryptokrates/nektar-core/core"
	"github.com/kryptokrates/nektar-core/lattice"
	"github.com/kryptokrates/nektar/internal/policy"
	"github.com/kryptokrates/nektar/internal/reasoning"
	"github.com/kryptokrates/nektar/internal/render"
	"github.com/kryptokrates/nektar/internal/verifycore"
	"log"
	"slices"
	"strconv"
	"strings"

	"github.com/kryptokrates/nektar-core/abox"
	"github.com/kryptokrates/nektar-core/protocol"
)

type adjBundleBuildInput struct {
	shard            string
	verdict          protocol.AdjudicationVerdict
	rcpt             reasoning.Receipt
	rcptToken        string
	evalRes          *KeylessEvalResult
	snap             *CompiledShardSnapshot
	finalStep        *reasoning.DerivationStep
	transition       protocol.AdjudicationTransition
	chain            []protocol.AdjudicationTransition
	anchoredMeta     *protocol.BatchAnchorMeta
	anchoredBEEF     []byte
	clk              adjConsensusClock
	polProof         *policy.PolicyDAGProof
	polPrincipal     *policy.Principal
	polRoot          string
	authzRcpt        *policy.DecisionReceipt
	derivedTier      int
	maxDisclosedTier *int
	sealedDerivs     *lattice.SealedEnvelope
	causalityTrail   []string
	ctxAttrs         map[string]string
	provenAssertions []protocol.CanonicalAssertion
	compiled         *render.CompiledOutput
	kr               *lattice.KeyRing
	manifests        map[string]*lattice.Manifest
}

func (s *Service) buildAdjudicationAuditBundle(ctx context.Context, in adjBundleBuildInput) (*verifycore.AuditBundle, error) {
	cites := make(map[string]verifycore.AuditFragmentEvidence)
	ancestors := make(map[string]verifycore.AuditFragmentEvidence)
	partiallyRedacted := in.sealedDerivs != nil
	var queue []verifycore.AuditFragmentEvidence
	for _, ref := range in.rcpt.FragmentRefs {
		if ref.Seq <= 0 {
			continue
		}
		ev, err := s.buildKeyRingCitationEvidence(ctx, ref, in.snap, in.kr, in.manifests, in.maxDisclosedTier)
		if err != nil {
			return nil, err
		}
		if ev.RedactedPlaintext {
			partiallyRedacted = true
		}
		cites[fmt.Sprintf("%s#%d", ref.Shard, ref.Seq)] = ev
		queue = append(queue, ev)
	}
	for depth := 0; len(queue) > 0 && depth < 32; depth++ {
		var next []verifycore.AuditFragmentEvidence
		for _, cur := range queue {
			if len(cur.Provenance) == 0 {
				continue
			}
			prov, pErr := core.ParseProvenance(cur.Provenance)
			if pErr != nil {
				continue
			}
			for _, edge := range prov.Refines {
				if edge.Kind == core.RefinementSupersedes || edge.Kind == core.RefinementContradicts || edge.TargetSeq <= 0 {
					continue
				}
				tShard := strings.TrimSpace(edge.TargetShard)
				if tShard == "" {
					tShard = cur.Shard
				}
				if IsSystemShard(tShard) {
					continue
				}
				tKey := fmt.Sprintf("%s#%d", tShard, edge.TargetSeq)
				if _, inCites := cites[tKey]; inCites {
					continue
				}
				if _, inAnc := ancestors[tKey]; inAnc {
					continue
				}
				ancEv, aErr := s.buildKeyRingCitationEvidence(ctx, reasoning.FragmentRef{Shard: tShard, Seq: edge.TargetSeq}, in.snap, in.kr, in.manifests, in.maxDisclosedTier)
				if aErr != nil {
					return nil, aErr
				}
				if ancEv.RedactedPlaintext {
					partiallyRedacted = true
				}
				ancestors[tKey] = ancEv
				next = append(next, ancEv)
			}
		}
		queue = next
	}
	if len(ancestors) == 0 {
		ancestors = nil
	}

	var tierIncs []abox.ABoxTierInclusionProof
	for _, tier := range in.evalRes.ABoxIndex.TierOrder {
		if inc, err := in.evalRes.ABoxIndex.ProveTierInclusion(tier); err == nil && inc != nil {
			tierIncs = append(tierIncs, *inc)
		}
	}
	sealDom := resolveBundleSealDomain(in.kr, in.shard)
	var tierRuleProofs []reasoning.TierRulesProof
	var sealedTierRules map[int]*lattice.SealedEnvelope
	for _, tier := range in.evalRes.RulesDAG.TierOrder {
		if tp, err := in.evalRes.RulesDAG.ProveTierCompleteness(tier); err == nil && tp != nil {
			if in.maxDisclosedTier != nil && tier > *in.maxDisclosedTier && len(tp.Rules) > 0 {
				if s.lattice != nil {
					rawRules, mErr := core.CanonicalJSON(tp.Rules)
					if mErr != nil {
						return nil, mErr
					}
					var cid [32]byte
					copy(cid[:], core.SHA256(rawRules))
					env, k, sErr := s.lattice.SealFragmentGGM(ctx, lattice.GGMSealInput{
						Shard:     in.shard,
						Level:     tier,
						Domain:    sealDom,
						ContentID: cid,
						Plaintext: rawRules,
					})
					core.Zero32Array(&k)
					if sErr != nil {
						return nil, fmt.Errorf("memory: seal tier %d rules: %w", tier, sErr)
					}
					if sealedTierRules == nil {
						sealedTierRules = make(map[int]*lattice.SealedEnvelope)
					}
					sealedTierRules[tier] = env
				}
				tp.Rules = nil
				partiallyRedacted = true
			}
			tierRuleProofs = append(tierRuleProofs, *tp)
		}
	}
	nonMem, noNewer, prefixSlices, partitions := buildNegationAndAggregationABoxProofs(
		in.finalStep,
		in.evalRes.ABoxIndex,
		in.evalRes.RulesDAG,
	)

	var polPrinc policy.Principal
	if in.polPrincipal != nil {
		polPrinc = *in.polPrincipal
	} else {
		polPrinc = principalFromKeyRing(in.kr, in.shard)
	}
	polProofs := make(map[string]*policy.PolicyDAGProof)
	if in.polProof != nil {
		polProofs["adjudicate"] = in.polProof
	}
	if dag := s.PolicyDAG(); dag != nil && in.polRoot != "" {
		addFragPolProof := func(k string, ev verifycore.AuditFragmentEvidence) {
			res := policy.Resource{
				Type:  "Fragment",
				ID:    k,
				Level: int64(ev.Level),
				Shard: ev.Shard,
				Class: ev.Class,
			}
			if pp, allowed, pErr := dag.EvaluateAndProveWithContext(polPrinc, "read", res, in.ctxAttrs); pErr == nil && allowed && pp != nil {
				polProofs[k] = pp
			}
		}
		for k, ev := range cites {
			addFragPolProof(k, ev)
		}
		for k, ev := range ancestors {
			addFragPolProof(k, ev)
		}
	}
	if len(polProofs) == 0 {
		polProofs = nil
	}
	attestOnly := in.verdict == protocol.VerdictUnprovable || partiallyRedacted
	honesty := ""
	if in.verdict == protocol.VerdictUnprovable {
		honesty = verifycore.UnprovableAttestationHonestyNote
	} else if partiallyRedacted {
		honesty = verifycore.PartiallyRedactedAttestationHonestyNote
	}

	hasAnchoredEvidence := len(in.anchoredBEEF) > 0
	for _, ev := range cites {
		if !ev.UnanchoredDraft {
			hasAnchoredEvidence = true
			break
		}
	}
	var genPub string
	var rotChain []contracts.RotationCert
	var rotProofs []*contracts.ProofBundle
	if g, chain, seqs := s.ResolveGenesisForSigner(in.rcpt.IssuerPub); g != "" && len(chain) > 0 {
		genPub = g
		rotChain = chain
		if hasAnchoredEvidence {
			if _, aErr := s.AnchorShard(ctx, IdentityShard); aErr != nil {
				log.Printf("nektar: warn: best-effort anchor %s before receipt bundle: %v", IdentityShard, aErr)
			}
		}
		for _, idSeq := range seqs {
			if idFrag, fErr := s.db.GetFragment(IdentityShard, idSeq); fErr == nil && idFrag.BatchN >= 0 {
				if pb, vr, _, pErr := s.proveWithMemo(ctx, IdentityShard, idSeq, ownerPrincipal(), nil); pErr == nil && pb != nil && vr != nil && (vr.OK || vr.Reason == "Unsettled") {
					rotProofs = append(rotProofs, pb)
				}
			}
		}
	}
	var revProofs []verifycore.AuditRevocationProof
	if strings.TrimSpace(in.rcpt.IssuerPub) != "" {
		revProof := s.buildAuditNonRevocationProof(in.rcpt.IssuerPub, in.shard, ReceiptsShard, RevocationsShard)
		if hasAnchoredEvidence && len(revProof.AnchorBEEF) == 0 {
			if _, aErr := s.AnchorShard(ctx, RevocationsShard); aErr == nil {
				revProof = s.buildAuditNonRevocationProof(in.rcpt.IssuerPub, in.shard, ReceiptsShard, RevocationsShard)
			}
			if len(revProof.AnchorBEEF) == 0 {
				if _, aErr := s.AnchorShard(ctx, ReceiptsShard); aErr == nil {
					revProof = s.buildAuditNonRevocationProof(in.rcpt.IssuerPub, in.shard, ReceiptsShard, RevocationsShard)
				}
			}
		}
		revProofs = append(revProofs, revProof)
	}

	b := verifycore.AuditBundle{
		Version:                  1,
		Network:                  s.Chain().Network(),
		ReceiptToken:             in.rcptToken,
		Receipt:                  in.rcpt,
		Citations:                cites,
		PremiseAncestors:         ancestors,
		PolicyDAGRoot:            in.polRoot,
		PolicyPrincipal:          polPrinc,
		PolicyDAGProofs:          polProofs,
		AuthzReceipt:             in.authzRcpt,
		GenesisIssuerPub:         genPub,
		RotationChain:            rotChain,
		RotationProofs:           rotProofs,
		RevocationProofs:         revProofs,
		ABoxRoot:                 in.evalRes.ABoxIndex.TopRootHex(),
		ABoxTierInclusions:       tierIncs,
		ABoxNonMembershipProofs:  nonMem,
		ABoxNoNewerEpochProofs:   noNewer,
		ABoxPrefixSliceProofs:    prefixSlices,
		PredicatePartitionProofs: partitions,
		RulesRoot:                in.evalRes.RulesDAG.RootHex(),
		TierRulesProofs:          tierRuleProofs,
		Adjudication:             &in.transition,
		AdjudicationChain:        in.chain,
		ContextAttrs:             in.ctxAttrs,
		AdjudicationAnchorMeta:   in.anchoredMeta,
		AdjudicationAnchorBEEF:   in.anchoredBEEF,
		ConsensusTimeMS:          in.clk.timeMS,
		ConsensusHeight:          in.clk.height,
		ConsensusHeaderHex:       in.clk.headerHex,
		DerivedTier:              in.derivedTier,
		PartiallyRedacted:        partiallyRedacted,
		SealedDerivations:        in.sealedDerivs,
		SealedTierRules:          sealedTierRules,
		CausalityTrail:           in.causalityTrail,
		ProvenAssertions:         in.provenAssertions,
		CompiledOutput:           in.compiled,
		AttestationOnly:          attestOnly,
		HonestyNote:              honesty,
		TruthNote:                reasoning.TruthNote,
	}
	if fp := s.SignerFingerProof(); fp != nil {
		cp := *fp
		b.FingerProof = &cp
		b.SignerHandle = fp.Handle
		b.FingerTxID = fp.TokenTxID
	}
	s.signAuditIdentityBinding(ctx, &b, &in.rcpt)
	bh, err := verifycore.ComputeAuditBundleHash(b)
	if err != nil {
		return nil, err
	}
	b.BundleHash = bh
	return &b, nil
}

func resolveBundleSealDomain(kr *lattice.KeyRing, shard string) string {
	if kr == nil {
		return lattice.DefaultDomain
	}
	var first string
	for _, g := range kr.Grants {
		if g.Scope.Shard != shard {
			continue
		}
		for _, d := range g.Scope.AllowedDomains {
			if d == lattice.DefaultDomain {
				return lattice.DefaultDomain
			}
			if first == "" && strings.TrimSpace(d) != "" {
				first = strings.TrimSpace(d)
			}
		}
	}
	if first != "" {
		return first
	}
	return lattice.DefaultDomain
}

func (s *Service) buildKeyRingCitationEvidence(
	ctx context.Context,
	ref reasoning.FragmentRef,
	snap *CompiledShardSnapshot,
	kr *lattice.KeyRing,
	manifests map[string]*lattice.Manifest,
	maxDisclosedTier *int,
) (verifycore.AuditFragmentEvidence, error) {
	rec, err := s.db.GetFragment(ref.Shard, ref.Seq)
	if err != nil {
		return verifycore.AuditFragmentEvidence{}, fmt.Errorf("memory: load cited fragment %s#%d: %w", ref.Shard, ref.Seq, err)
	}
	sealed, ok := fragmentRecordToSealedLawBook(rec)
	if !ok {
		return verifycore.AuditFragmentEvidence{}, fmt.Errorf("memory: cited fragment %s#%d unreadable", ref.Shard, ref.Seq)
	}
	var plain []byte
	var unlocked bool
	if snap != nil && ref.Shard == snap.Shard && snap.PlainBySeq != nil {
		plain, unlocked = snap.PlainBySeq[ref.Seq]
	}
	if !unlocked {
		plain, unlocked, err = openSealedLawBookRecord(sealed, kr, manifests)
		if err != nil || !unlocked {
			return verifycore.AuditFragmentEvidence{}, fmt.Errorf("memory: KeyRing cannot disclose cited fragment %s#%d", ref.Shard, ref.Seq)
		}
	}
	ev := verifycore.AuditFragmentEvidence{
		Shard:            rec.Shard,
		Seq:              rec.Seq,
		RecordClass:      rec.RecordClass,
		Level:            rec.Level,
		Public:           rec.Public,
		Tainted:          rec.Tainted,
		Class:            rec.Class,
		Distilled:        rec.Distilled,
		DeltaPatchHash:   rec.DeltaPatchHash,
		HDP:              rec.HDP,
		Leaf:             rec.Leaf,
		Data:             plain,
		Provenance:       rec.Provenance,
		CiphertextSHA256: core.ToHex(core.ComputeEH(rec.Ciphertext)),
		ContentSHA256:    rec.ContentSHA256,
		MPERoot:          rec.MPERoot,
		CommitHash:       rec.CommitHash,
		TransitionHash:   rec.TransitionHash,
	}
	if maxDisclosedTier != nil && rec.Level > *maxDisclosedTier && sealed.Envelope != nil {
		ev.RedactedPlaintext = true
		ev.SealedEnvelope = sealed.Envelope
		ev.Data = nil
		ev.AcceptedAtoms = nil
	}
	if rec.BatchN >= 0 {
		pb, sponsoredCNP, spvErr := s.resolveAuditFragmentSPVProofs(ctx, rec, ownerPrincipal(), false, false)
		if spvErr == nil && (pb != nil || sponsoredCNP != nil) {
			ev.Proof = pb
			ev.SponsoredProof = sponsoredCNP
			ev.Authorship = s.resolveFragmentAuthorship(rec.Shard, rec.BatchN, pb)
			return ev, nil
		}
	}
	ev.UnanchoredDraft = true
	return ev, nil
}

type negProofCollector struct {
	abox      *abox.ShardABoxIndex
	nonMem    []abox.ABoxNonMembershipProof
	noNewer   []abox.ABoxNoNewerEpochProof
	slices    []abox.ABoxPrefixSliceProof
	parts     []abox.PredicatePartitionProof
	seenNonM  map[string]bool
	seenSlice map[string]bool
	seenPart  map[string]bool
}

func (c *negProofCollector) addEpochRangeProofs(tIdx *abox.TierABoxIndex, args []string) bool {
	if len(args) != 2 {
		return false
	}
	ep, err := strconv.ParseUint(args[1], 10, 64)
	if err != nil {
		return false
	}
	key := unquoteMangleStr(args[0])
	if p1, err1 := tIdx.ProveNoNewerEpoch("asserted_fact", key, ep, true); err1 == nil && p1 != nil {
		c.noNewer = append(c.noNewer, *p1)
	}
	if p2, err2 := tIdx.ProveNoNewerEpoch("retracted_key", key, ep, false); err2 == nil && p2 != nil {
		c.noNewer = append(c.noNewer, *p2)
	}
	return true
}

func (c *negProofCollector) addCoveredRef(ref reasoning.CoveredPredRef) {
	if ref.Predicate == "" || strings.HasPrefix(ref.Predicate, ":") {
		return
	}
	if len(ref.BoundPrefix) > 0 && strings.TrimSpace(ref.BoundPrefix[0]) != "" {
		arg0 := strings.TrimSpace(ref.BoundPrefix[0])
		subArgs := ref.BoundPrefix[1:]
		sk := ref.Predicate + "\x00" + strings.Join(ref.BoundPrefix, "\x00")
		if c.seenSlice[sk] {
			return
		}
		c.seenSlice[sk] = true
		if spList, err := c.abox.ProveAllTiersPrefixSlice(ref.Predicate, arg0, subArgs...); err == nil {
			c.slices = append(c.slices, spList...)
		}
		return
	}
	for _, tier := range c.abox.TierOrder {
		pk := fmt.Sprintf("%d:%s", tier, ref.Predicate)
		if c.seenPart[pk] {
			continue
		}
		c.seenPart[pk] = true
		if pp, err := c.abox.Tiers[tier].ProvePredicatePartition(ref.Predicate); err == nil && pp != nil {
			c.parts = append(c.parts, *pp)
		}
	}
}

func (c *negProofCollector) addNegatedAtom(atomStr string, rulesDAG *reasoning.TieredRulesDAG) {
	atom, ok := reasoning.ParseGroundFact(atomStr)
	if !ok {
		return
	}
	pred := atom.Predicate.Symbol
	args := make([]string, len(atom.Args))
	for i, a := range atom.Args {
		args[i] = a.String()
	}
	if pred == "has_newer_revision" {
		okAll := true
		for _, tier := range c.abox.TierOrder {
			if !c.addEpochRangeProofs(c.abox.Tiers[tier], args) {
				okAll = false
			}
		}
		if okAll {
			return
		}
	}
	// Pure ground EDB non-membership: exact single-key non-membership across all unlocked tiers.
	if rulesDAG == nil || !rulesDAG.IsIDBPredicate(pred) {
		orderKey := abox.BuildABoxOrderKey(pred, args...)
		nk := string(orderKey)
		if !c.seenNonM[nk] {
			c.seenNonM[nk] = true
			for _, tier := range c.abox.TierOrder {
				if nm, err := c.abox.Tiers[tier].ProveNonMembership(orderKey); err == nil && nm != nil {
					c.nonMem = append(c.nonMem, *nm)
				}
			}
		}
		return
	}
	// Multi-stratum IDB negation: attach bounded zero-leakage ABoxPrefixSliceProofs (or PredicatePartitionProofs
	// when leading arg0 is unbound) for the complete transitive EDB dependency cone!
	deps, _ := rulesDAG.TransitiveEDBDependenciesWithPrefix(pred, args)
	for _, dep := range deps {
		c.addCoveredRef(dep)
	}
}

func buildNegationAndAggregationABoxProofs(
	step *reasoning.DerivationStep,
	abox *abox.ShardABoxIndex,
	rulesDAG *reasoning.TieredRulesDAG,
) ([]abox.ABoxNonMembershipProof, []abox.ABoxNoNewerEpochProof, []abox.ABoxPrefixSliceProof, []abox.PredicatePartitionProof) {
	if step == nil || abox == nil {
		return nil, nil, nil, nil
	}
	var negAtoms []string
	var aggRefs []reasoning.CoveredPredRef
	collectNegatedAndAggFromStep(step, &negAtoms, &aggRefs, rulesDAG)
	if len(negAtoms) == 0 && len(aggRefs) == 0 {
		return nil, nil, nil, nil
	}
	col := &negProofCollector{
		abox:      abox,
		seenNonM:  make(map[string]bool),
		seenSlice: make(map[string]bool),
		seenPart:  make(map[string]bool),
	}
	for _, neg := range negAtoms {
		col.addNegatedAtom(neg, rulesDAG)
	}
	for _, ar := range aggRefs {
		col.addCoveredRef(ar)
	}
	return col.nonMem, col.noNewer, col.slices, col.parts
}

func collectNegatedAndAggFromStep(
	step *reasoning.DerivationStep,
	negOut *[]string,
	aggOut *[]reasoning.CoveredPredRef,
	rulesDAG *reasoning.TieredRulesDAG,
) {
	if step == nil {
		return
	}
	if step.Aggregation != nil {
		for _, cp := range step.Aggregation.CoveredPreds {
			if rulesDAG != nil && rulesDAG.IsIDBPredicate(cp.Predicate) {
				deps, _ := rulesDAG.TransitiveEDBDependenciesWithPrefix(cp.Predicate, cp.BoundPrefix)
				*aggOut = append(*aggOut, deps...)
			} else {
				*aggOut = append(*aggOut, cp)
			}
		}
		for _, row := range step.Aggregation.SortedBodyRows {
			for i := range row.Premises {
				rp := &row.Premises[i]
				if rp.Negated {
					*negOut = append(*negOut, rp.Atom)
				} else if rp.FactRef != nil && rp.FactRef.Seq == 0 {
					if a, ok := reasoning.ParseGroundFact(rp.Atom); ok {
						*aggOut = append(*aggOut, reasoning.CoveredPredRef{Predicate: a.Predicate.Symbol})
						if !isCallerInputPrefixPred(a.Predicate.Symbol) && !strings.HasPrefix(a.Predicate.Symbol, "consensus_") {
							*aggOut = append(*aggOut, reasoning.CoveredPredRef{Predicate: "caller_input_pred"})
						}
					}
				}
				if rp.Step != nil {
					collectNegatedAndAggFromStep(rp.Step, negOut, aggOut, rulesDAG)
				}
			}
		}
	}
	for i := range step.Premises {
		p := &step.Premises[i]
		if p.Negated {
			*negOut = append(*negOut, p.Atom)
		} else if p.FactRef != nil && p.FactRef.Seq == 0 {
			if a, ok := reasoning.ParseGroundFact(p.Atom); ok {
				*aggOut = append(*aggOut, reasoning.CoveredPredRef{Predicate: a.Predicate.Symbol})
				if !isCallerInputPrefixPred(a.Predicate.Symbol) && !strings.HasPrefix(a.Predicate.Symbol, "consensus_") {
					*aggOut = append(*aggOut, reasoning.CoveredPredRef{Predicate: "caller_input_pred"})
				}
			}
		}
		if p.Step != nil {
			collectNegatedAndAggFromStep(p.Step, negOut, aggOut, rulesDAG)
		}
	}
}

func collectCitedFactRefsFromStep(step *reasoning.DerivationStep) []reasoning.FragmentRef {
	seen := make(map[string]bool)
	var out []reasoning.FragmentRef
	var walk func(st *reasoning.DerivationStep)
	walk = func(st *reasoning.DerivationStep) {
		if st == nil {
			return
		}
		if st.Aggregation != nil {
			for _, row := range st.Aggregation.SortedBodyRows {
				for i := range row.Premises {
					rp := &row.Premises[i]
					if rp.FactRef != nil && rp.FactRef.Seq > 0 {
						k := fmt.Sprintf("%s#%d", rp.FactRef.Shard, rp.FactRef.Seq)
						if !seen[k] {
							seen[k] = true
							out = append(out, *rp.FactRef)
						}
					}
					if rp.Step != nil {
						walk(rp.Step)
					}
				}
			}
		}
		for i := range st.Premises {
			p := &st.Premises[i]
			if p.FactRef != nil && p.FactRef.Seq > 0 {
				k := fmt.Sprintf("%s#%d", p.FactRef.Shard, p.FactRef.Seq)
				if !seen[k] {
					seen[k] = true
					out = append(out, *p.FactRef)
				}
			}
			if p.Step != nil {
				walk(p.Step)
			}
		}
	}
	walk(step)
	slices.SortFunc(out, func(a, b reasoning.FragmentRef) int {
		if a.Shard != b.Shard {
			return strings.Compare(a.Shard, b.Shard)
		}
		return int(a.Seq - b.Seq)
	})
	return out
}

func collectUnlockedProvenAssertionsWithSnapshot(
	snap *CompiledShardSnapshot,
	factRecs []SealedLawBookRecord,
	kr *lattice.KeyRing,
	manifests map[string]*lattice.Manifest,
	step *reasoning.DerivationStep,
	maxDisclosedTier *int,
) []protocol.CanonicalAssertion {
	if step == nil {
		return nil
	}
	refs := collectCitedFactRefsFromStep(step)
	if snap != nil && snap.AssertionsBySeq != nil && snap.FactTierBySeq != nil {
		var out []protocol.CanonicalAssertion
		allSameShard := true
		for _, ref := range refs {
			if ref.Shard != snap.Shard {
				allSameShard = false
				break
			}
			if maxDisclosedTier != nil && snap.FactTierBySeq[ref.Seq] > *maxDisclosedTier {
				continue
			}
			if list := snap.AssertionsBySeq[ref.Seq]; len(list) > 0 {
				out = append(out, list...)
			}
		}
		if allSameShard {
			return out
		}
	}
	citedSeqs := make(map[int64]bool, len(refs))
	for _, ref := range refs {
		citedSeqs[ref.Seq] = true
	}
	var out []protocol.CanonicalAssertion
	sess := lattice.NewKeyRingSession(kr, manifests)
	defer sess.Close()
	for _, rec := range factRecs {
		if !citedSeqs[rec.Seq] {
			continue
		}
		if maxDisclosedTier != nil && rec.Tier > *maxDisclosedTier {
			continue
		}
		plain, ok, err := openSealedLawBookRecordWithSession(rec, sess, kr, manifests, nil)
		if err != nil || !ok {
			continue
		}
		var payload LawBookFactPayload
		if err := json.Unmarshal(plain, &payload); err == nil && len(payload.Assertions) > 0 {
			for _, a := range payload.Assertions {
				out = append(out, protocol.NormalizeAssertion(a))
			}
		}
	}
	return out
}
