package verifycore

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"

	"github.com/kryptokrates/nektar-core/contracts"
	"github.com/kryptokrates/nektar-core/core"
	"github.com/kryptokrates/nektar/internal/policy"
	"github.com/kryptokrates/nektar/internal/reasoning"
	"github.com/kryptokrates/nektar/internal/render"
	"github.com/lightwebinc/shard-common/pow"

	"github.com/kryptokrates/nektar-core/abox"
	"github.com/kryptokrates/nektar-core/protocol"
)

// UnprovableAttestationHonestyNote explicitly discloses that a partial UNPROVABLE receipt
// is an operator-signed non-derivation attestation rather than an independently replayable proof
// unless paired with a full signed `.zip` Rules snapshot.
const (
	UnprovableAttestationHonestyNote        = "Signed operator non-derivation attestation (requires full Rules .zip snapshot for independent replay)."
	VerdictPartiallyRedactedAttestation     = "PARTIALLY_REDACTED_ATTESTATION"
	PartiallyRedactedAttestationHonestyNote = "Signed selective-disclosure attestation: citations in higher Access Zones above MaxDisclosedTier carry SPV-verified Merkle commitments and encrypted envelopes (supply a broader Handoff Key for full offline derivation replay)."
)

func verifyAuditAdjudicationAndRenderOffline(ctx context.Context, bundle *AuditBundle, opts AuditVerifyOptions, out *AuditBundleVerification) error {
	if bundle == nil {
		return nil
	}
	if bundle.AuthzReceipt != nil {
		if err := policy.VerifyDecisionReceipt(*bundle.AuthzReceipt); err != nil {
			return fmt.Errorf("AuditBundle AuthzReceipt (azr\\x01) verification failed: %w", err)
		}
		out.AuthzReceiptVerified = true
	}
	if bundle.Adjudication != nil {
		if err := verifyAuditAdjudicationTransition(ctx, bundle, opts, out); err != nil {
			return err
		}
	}
	if bundle.CompiledOutput != nil {
		if err := render.VerifyCompiledOutput(*bundle.CompiledOutput, bundle.ProvenAssertions, nil); err != nil {
			return fmt.Errorf("AuditBundle CompiledOutput verification failed: %w", err)
		}
		if bundle.Adjudication != nil && strings.TrimSpace(bundle.Adjudication.OutputDigest) != "" {
			wantOutDig := core.ToHex(core.DSHA256(core.Concat(
				[]byte("nektar:adj-out:v2"),
				core.Field([]byte(bundle.Adjudication.Verdict)),
				core.Field([]byte(bundle.Adjudication.QueryAtom)),
				core.Field([]byte(bundle.Adjudication.DerivationDigest)),
				core.Field([]byte(bundle.CompiledOutput.OutputDigest)),
			)))
			if !strings.EqualFold(bundle.Adjudication.OutputDigest, wantOutDig) {
				return fmt.Errorf("AuditBundle AdjudicationTransition.OutputDigest %s mismatches recomputed digest %s over CompiledOutput.OutputDigest",
					bundle.Adjudication.OutputDigest, wantOutDig)
			}
		}
		if bundle.CompiledOutput.OutputDAG != nil && len(bundle.Receipt.Derivations) > 0 {
			if err := render.VerifyOutputDAG(bundle.CompiledOutput.OutputDAG, &bundle.Receipt.Derivations[0], bundle.CompiledOutput.OutputDigest); err != nil {
				return fmt.Errorf("AuditBundle OutputDAG (§18) verification failed: %w", err)
			}
		}
		out.CompiledOutputVerified = true
	}
	return nil
}

func injectVerifiedConsensusClockFacts(bundle *AuditBundle, factsByRef map[reasoning.FragmentRef]verifiedFactInfo) error {
	if bundle == nil {
		return nil
	}
	if hdrHex := strings.TrimSpace(bundle.ConsensusHeaderHex); hdrHex != "" {
		raw80, err := hex.DecodeString(hdrHex)
		if err != nil || len(raw80) != 80 {
			return errors.New("AuditBundle consensusHeaderHex must be an 80-byte (160-hex) BSV block header")
		}
		if !pow.CheckHeader(raw80, nil) {
			return errors.New("AuditBundle consensusHeaderHex failed 80-byte BSV Proof-of-Work check")
		}
		hdrUnix := int64(binary.LittleEndian.Uint32(raw80[68:72]))
		if bundle.ConsensusTimeMS > 0 && bundle.ConsensusTimeMS != hdrUnix*1000 {
			return fmt.Errorf("AuditBundle consensusTimeMs %d mismatches verified BSV block header time %d", bundle.ConsensusTimeMS, hdrUnix*1000)
		}
	}
	if bundle.ConsensusTimeMS <= 0 && bundle.ConsensusHeight <= 0 {
		return nil
	}
	shard := "default"
	if bundle.Adjudication != nil && strings.TrimSpace(bundle.Adjudication.Shard) != "" {
		shard = strings.TrimSpace(bundle.Adjudication.Shard)
	}
	var lines []string
	if bundle.ConsensusTimeMS > 0 {
		lines = append(lines, fmt.Sprintf("consensus_clock_ms(%d)", bundle.ConsensusTimeMS))
	}
	if bundle.ConsensusHeight > 0 {
		lines = append(lines, fmt.Sprintf("consensus_tip_height(%d)", bundle.ConsensusHeight))
	}
	factsByRef[reasoning.FragmentRef{Shard: shard, Seq: 0}] = verifiedFactInfo{
		text: strings.Join(lines, "\n"),
	}
	return nil
}

func verifyAuditAdjudicationAnchorBinding(ctx context.Context, bundle *AuditBundle, opts AuditVerifyOptions) error {
	if bundle.AdjudicationAnchorMeta == nil && len(bundle.AdjudicationAnchorBEEF) == 0 {
		return nil
	}
	if bundle.AdjudicationAnchorMeta == nil || len(bundle.AdjudicationAnchorBEEF) == 0 {
		return errors.New("AuditBundle incomplete adjudication anchor binding (requires both adjudicationAnchorMeta and adjudicationAnchorBeef)")
	}
	meta := bundle.AdjudicationAnchorMeta
	if !strings.EqualFold(meta.HeadStepStateQ, bundle.Adjudication.PostStateRoot) {
		return fmt.Errorf("AuditBundle AdjudicationAnchorMeta.HeadStepStateQ %s != PostStateRoot %s", meta.HeadStepStateQ, bundle.Adjudication.PostStateRoot)
	}
	gotMetaHash, okM := protocol.RecomputeBatchMetaHashMust(meta)
	prevQ, _ := hex.DecodeString(meta.PrevStateQ)
	rootR, _ := hex.DecodeString(meta.RootHex)
	mmrR, _ := hex.DecodeString(meta.MmrRoot)
	wantQ, _ := hex.DecodeString(meta.StateHash)
	if !okM || len(rootR) != 32 || len(wantQ) != 32 || !core.EqualBytes(core.ChainStateQ(prevQ, rootR, gotMetaHash, mmrR), wantQ) {
		return errors.New("AuditBundle AdjudicationAnchorMeta failed NektarAnchor.StateHash chain recomputation")
	}
	minDepth := opts.MinDepth
	if minDepth <= 0 {
		minDepth = 1
	}
	st, vr := contracts.VerifyAnchorTxBEEF(ctx, bundle.AdjudicationAnchorBEEF, opts.Tracker, !opts.OfflineStructural, minDepth)
	validBroadcast := !opts.RequireMined && vr.Reason == "Unsettled" && vr.AncestryVerified
	if st == nil || (!vr.OK && !validBroadcast) {
		return fmt.Errorf("AuditBundle adjudication NektarAnchor SPV failed: %s", vr.Reason)
	}
	if !strings.EqualFold(core.ToHex(st.StateHash), meta.StateHash) || !strings.EqualFold(core.ToHex(st.R), meta.RootHex) {
		return errors.New("AuditBundle AdjudicationAnchorMeta mismatches on-chain NektarAnchor StateHash/Root")
	}
	return nil
}

func canonicalAtomsEqual(a, b string) bool {
	pa, okA := reasoning.ParseGroundFact(a)
	pb, okB := reasoning.ParseGroundFact(b)
	if okA && okB {
		return pa.String() == pb.String()
	}
	return strings.TrimSpace(a) == strings.TrimSpace(b)
}

func verifyAuditContextAttrsInputDigest(bundle *AuditBundle, adj *protocol.AdjudicationTransition) error {
	// Always recompute InputDigest over bundle.ContextAttrs (never skip on empty ContextAttrs or
	// presence of PolicyDAGProofs, so an attacker cannot strip signed ContextAttrs post-signing).
	wantInDigest, err := protocol.ComputeAdjudicationInputDigest(adj.QueryAtom, adj.AtAnchor, bundle.ContextAttrs)
	if err != nil {
		return fmt.Errorf("AuditBundle compute inputDigest: %w", err)
	}
	if !strings.EqualFold(wantInDigest, adj.InputDigest) {
		return fmt.Errorf("AuditBundle ContextAttrs mismatch signed AdjudicationTransition.InputDigest (%s != %s)", adj.InputDigest, wantInDigest)
	}
	return nil
}

func verifyAuditAdjudicationTransition(ctx context.Context, bundle *AuditBundle, opts AuditVerifyOptions, out *AuditBundleVerification) error {
	adj := bundle.Adjudication
	if err := protocol.VerifyAdjudicationTransition(*adj, bundle.Receipt.IssuerPub); err != nil {
		return fmt.Errorf("AuditBundle AdjudicationTransition invalid: %w", err)
	}
	if err := verifyAuditContextAttrsInputDigest(bundle, adj); err != nil {
		return err
	}
	if bundle.ABoxRoot != "" && !strings.EqualFold(adj.ABoxRoot, bundle.ABoxRoot) {
		return errors.New("AuditBundle AdjudicationTransition.ABoxRoot mismatches bundle ABoxRoot")
	}
	if bundle.RulesRoot != "" && !strings.EqualFold(adj.RulesRoot, bundle.RulesRoot) {
		return errors.New("AuditBundle AdjudicationTransition.RulesRoot mismatches bundle RulesRoot")
	}
	if bundle.PolicyDAGRoot != "" && !strings.EqualFold(adj.PolicyRoot, bundle.PolicyDAGRoot) {
		return errors.New("AuditBundle AdjudicationTransition.PolicyRoot mismatches bundle PolicyDAGRoot")
	}
	if err := verifyTransitionDerivationsBinding(bundle, adj); err != nil {
		return err
	}
	if adj.Detached {
		if len(bundle.AdjudicationChain) > 0 {
			return errors.New("AuditBundle detached zero-retention transition must not carry a stateful AdjudicationChain")
		}
	} else if len(bundle.AdjudicationChain) > 0 {
		headQ, err := protocol.VerifyAdjudicationChain(bundle.AdjudicationChain, bundle.Receipt.IssuerPub)
		if err != nil {
			return fmt.Errorf("AuditBundle AdjudicationChain invalid: %w", err)
		}
		if !strings.EqualFold(headQ, adj.PostStateRoot) {
			return errors.New("AuditBundle AdjudicationChain tip mismatches AdjudicationTransition.PostStateRoot")
		}
	}
	if err := verifyAuditAdjudicationAnchorBinding(ctx, bundle, opts); err != nil {
		return err
	}
	if err := verifyAdjudicationIssuerTransparency(adj, opts, out); err != nil {
		return err
	}
	out.AdjudicationVerdict = string(adj.Verdict)
	out.AdjudicationVerified = true
	if adj.DerivedTier > 0 {
		out.DerivedTier = adj.DerivedTier
	} else if bundle.DerivedTier > 0 {
		out.DerivedTier = bundle.DerivedTier
	}
	if bundle.AttestationOnly || adj.Verdict == protocol.VerdictUnprovable {
		out.AttestationOnly = true
		if strings.TrimSpace(bundle.HonestyNote) != "" {
			out.HonestyNote = bundle.HonestyNote
		} else {
			out.HonestyNote = UnprovableAttestationHonestyNote
		}
	}
	return nil
}

func collectVerifiedTierRules(bundle *AuditBundle) (map[string]bool, []reasoning.CommittedRule) {
	hashes := make(map[string]bool)
	var committed []reasoning.CommittedRule
	if bundle == nil {
		return hashes, nil
	}
	for _, tp := range bundle.TierRulesProofs {
		for _, r := range tp.Rules {
			rh := reasoning.ComputeRuleHash(r)
			hashes[rh] = true
			committed = append(committed, reasoning.CommittedRule{
				RuleText: r,
				RuleHash: rh,
				Level:    tp.Commitment.Tier,
			})
		}
	}
	return hashes, committed
}

func collectVerifiedPartitionFacts(bundle *AuditBundle) []string {
	if bundle == nil {
		return nil
	}
	seen := make(map[string]bool)
	var out []string
	for _, sp := range bundle.ABoxPrefixSliceProofs {
		for _, op := range sp.Entries {
			if a, ok := reasoning.ParseGroundFact(op.Entry.Atom); ok {
				s := a.String()
				if !seen[s] {
					seen[s] = true
					out = append(out, s)
				}
			}
		}
	}
	for _, pp := range bundle.PredicatePartitionProofs {
		for _, e := range pp.Entries {
			if a, ok := reasoning.ParseGroundFact(e.Atom); ok {
				s := a.String()
				if !seen[s] {
					seen[s] = true
					out = append(out, s)
				}
			}
		}
	}
	return out
}

func extractAtomsFromJSONLine(line string) []string {
	var env struct {
		Atoms      []string                      `json:"atoms"`
		Assertions []protocol.CanonicalAssertion `json:"assertions"`
		Assertion  *protocol.CanonicalAssertion  `json:"assertion"`
	}
	if err := json.Unmarshal([]byte(line), &env); err != nil {
		return nil
	}
	var out []string
	for _, a := range env.Atoms {
		if parsed, ok := reasoning.ParseGroundFact(a); ok {
			out = append(out, parsed.String())
		}
	}
	for _, ca := range env.Assertions {
		for _, a := range ca.ToMangleAtoms() {
			if parsed, ok := reasoning.ParseGroundFact(a); ok {
				out = append(out, parsed.String())
			}
		}
	}
	if env.Assertion != nil {
		for _, a := range env.Assertion.ToMangleAtoms() {
			if parsed, ok := reasoning.ParseGroundFact(a); ok {
				out = append(out, parsed.String())
			}
		}
	}
	return out
}

func extractAtomsFromVerifiedFactText(text string) []string {
	trimmed := strings.TrimSpace(text)
	if trimmed == "" {
		return nil
	}
	var out []string
	// Handle pure multi-line JSON payloads first.
	if strings.HasPrefix(trimmed, "{") && strings.HasSuffix(trimmed, "}") {
		if parsed := extractAtomsFromJSONLine(trimmed); len(parsed) > 0 {
			return parsed
		}
	}
	for line := range strings.SplitSeq(trimmed, "\n") {
		s := strings.TrimSpace(line)
		if s == "" {
			continue
		}
		if strings.HasPrefix(s, "{") {
			if parsed := extractAtomsFromJSONLine(s); len(parsed) > 0 {
				out = append(out, parsed...)
				continue
			}
		}
		if a, okA := reasoning.ParseGroundFact(s); okA {
			out = append(out, a.String())
		} else if tr, okT := reasoning.ParseNTripleLine(s); okT {
			if atoms, aErr := tr.ToMangleAtoms(); aErr == nil {
				out = append(out, atoms...)
			}
		}
	}
	return out
}

// verifyAdjudicationNegationCoverage guarantees that whenever an Adjudication AuditBundle's
// derivation tree relies on any negated premise (!p(...) / !has_newer_revision(...)) OR any
// `|> do fn:group_by(...)` aggregation step, the bundle supplies exact per-tier cryptographic
// ABox coverage (non-membership, no-newer-epoch, prefix-slice, or predicate-partition) across
// ALL unlocked tiers committed under ABoxRoot plus complete TierRulesProofs for IDB dependencies,
// AND verifies that re-evaluating every aggregation over the verified slice yields the exact step output.
func verifyAdjudicationNegationCoverage(bundle *AuditBundle) error {
	if bundle == nil || bundle.Adjudication == nil || len(bundle.Receipt.Derivations) == 0 {
		return nil
	}
	var negAtoms []string
	var aggSteps []*reasoning.DerivationStep
	for i := range bundle.Receipt.Derivations {
		collectNegatedAndAggSteps(&bundle.Receipt.Derivations[i], &negAtoms, &aggSteps)
	}
	if len(negAtoms) == 0 && len(aggSteps) == 0 {
		return nil
	}
	if strings.TrimSpace(bundle.ABoxRoot) == "" {
		return errors.New("AuditBundle derivation uses negation or aggregation without ABoxRoot commitment")
	}
	unlockedTiers, err := verifyCompleteABoxTierSet(bundle)
	if err != nil {
		return err
	}
	rulesDAG, verifiedRuleTiers, err := buildVerifiedBundleRulesDAG(bundle)
	if err != nil {
		return err
	}

	idx := indexBundleABoxCoverage(bundle)

	for _, neg := range negAtoms {
		if err := verifySingleNegatedAtomCoverage(neg, unlockedTiers, rulesDAG, verifiedRuleTiers, idx); err != nil {
			return err
		}
	}
	if len(aggSteps) > 0 {
		if err := verifyBundleAggregationCompleteness(bundle, aggSteps, unlockedTiers, rulesDAG, verifiedRuleTiers, idx); err != nil {
			return err
		}
	}
	return nil
}

type bundleABoxCoverageIndex struct {
	nonMemByTierKey map[int][][]byte
	epochByTierPred map[int]map[string]bool
	sliceByTierPred map[int]map[string][][]string
	partByTierPred  map[int]map[string]bool
}

func indexBundleABoxCoverage(bundle *AuditBundle) bundleABoxCoverageIndex {
	idx := bundleABoxCoverageIndex{
		nonMemByTierKey: make(map[int][][]byte),
		epochByTierPred: make(map[int]map[string]bool),
		sliceByTierPred: make(map[int]map[string][][]string),
		partByTierPred:  make(map[int]map[string]bool),
	}
	for _, nm := range bundle.ABoxNonMembershipProofs {
		t := nm.TierCommitment.Tier
		idx.nonMemByTierKey[t] = append(idx.nonMemByTierKey[t], nm.TargetOrderKey)
	}
	for _, ep := range bundle.ABoxNoNewerEpochProofs {
		t := ep.TierCommitment.Tier
		if idx.epochByTierPred[t] == nil {
			idx.epochByTierPred[t] = make(map[string]bool)
		}
		idx.epochByTierPred[t][fmt.Sprintf("%s\x00%s\x00%d", ep.Predicate, ep.Key, ep.Epoch)] = true
	}
	for _, sp := range bundle.ABoxPrefixSliceProofs {
		if idx.sliceByTierPred[sp.Tier] == nil {
			idx.sliceByTierPred[sp.Tier] = make(map[string][][]string)
		}
		fullPref := append([]string{sp.BoundArg0}, sp.SubPrefixArgs...)
		idx.sliceByTierPred[sp.Tier][sp.Predicate] = append(idx.sliceByTierPred[sp.Tier][sp.Predicate], fullPref)
	}
	for _, pp := range bundle.PredicatePartitionProofs {
		t := pp.TierCommitment.Tier
		if idx.partByTierPred[t] == nil {
			idx.partByTierPred[t] = make(map[string]bool)
		}
		idx.partByTierPred[t][pp.Predicate] = true
	}
	return idx
}

func verifyCompleteABoxTierSet(bundle *AuditBundle) ([]int, error) {
	if len(bundle.ABoxTierInclusions) == 0 {
		// Allow empty unlocked ABox only if ABoxRoot is the canonical 32-zero root.
		if bundle.ABoxRoot == strings.Repeat("0", 64) {
			return nil, nil
		}
		return nil, errors.New("AuditBundle missing ABoxTierInclusions required for complete tier negation/aggregation coverage")
	}
	wantCount := bundle.ABoxTierInclusions[0].TierCount
	seenIdx := make(map[int]bool, len(bundle.ABoxTierInclusions))
	tiers := make([]int, 0, len(bundle.ABoxTierInclusions))
	for _, inc := range bundle.ABoxTierInclusions {
		if inc.TierCount != wantCount {
			return nil, errors.New("AuditBundle inconsistent ABoxTierInclusion.TierCount")
		}
		if seenIdx[inc.Index] {
			return nil, errors.New("AuditBundle duplicate ABoxTierInclusion index")
		}
		seenIdx[inc.Index] = true
		tiers = append(tiers, inc.Commitment.Tier)
	}
	if len(seenIdx) != wantCount {
		return nil, fmt.Errorf("AuditBundle omitted ABox tier inclusion proof (got %d of %d committed tiers)", len(seenIdx), wantCount)
	}
	return tiers, nil
}

var (
	verifiedRulesDAGMu    sync.RWMutex
	verifiedRulesDAGCache = make(map[string]*reasoning.TieredRulesDAG, 64)
)

func buildVerifiedBundleRulesDAG(bundle *AuditBundle) (*reasoning.TieredRulesDAG, map[int]bool, error) {
	byTier := make(map[int][]string, len(bundle.TierRulesProofs))
	verifiedTiers := make(map[int]bool, len(bundle.TierRulesProofs))
	var keyBuilder strings.Builder
	keyBuilder.WriteString(strings.ToLower(strings.TrimSpace(bundle.RulesRoot)))
	for _, tp := range bundle.TierRulesProofs {
		byTier[tp.Commitment.Tier] = append([]string(nil), tp.Rules...)
		verifiedTiers[tp.Commitment.Tier] = true
		fmt.Fprintf(&keyBuilder, "|%d:%d:%s", tp.Commitment.Tier, len(tp.Rules), strings.ToLower(strings.TrimSpace(tp.Commitment.TierRootHex)))
	}
	cacheKey := keyBuilder.String()
	if bundle.RulesRoot != "" {
		verifiedRulesDAGMu.RLock()
		cached := verifiedRulesDAGCache[cacheKey]
		verifiedRulesDAGMu.RUnlock()
		if cached != nil {
			return cached, verifiedTiers, nil
		}
	}
	dag, err := reasoning.CompileTieredRulesDAG(byTier)
	if err != nil {
		return nil, nil, fmt.Errorf("AuditBundle compile verified TierRulesProofs: %w", err)
	}
	if bundle.RulesRoot != "" {
		verifiedRulesDAGMu.Lock()
		if len(verifiedRulesDAGCache) >= 128 {
			clear(verifiedRulesDAGCache)
		}
		verifiedRulesDAGCache[cacheKey] = dag
		verifiedRulesDAGMu.Unlock()
	}
	return dag, verifiedTiers, nil
}

func tierCoversPredicateRef(tier int, ref reasoning.CoveredPredRef, idx bundleABoxCoverageIndex) bool {
	if idx.partByTierPred[tier][ref.Predicate] {
		return true
	}
	if len(ref.BoundPrefix) == 0 {
		return false
	}
	for _, spPref := range idx.sliceByTierPred[tier][ref.Predicate] {
		if len(spPref) > len(ref.BoundPrefix) {
			continue
		}
		match := true
		for i := range spPref {
			if spPref[i] != ref.BoundPrefix[i] {
				match = false
				break
			}
		}
		if match {
			return true
		}
	}
	return false
}

func tierHasExactNonMembership(tier int, wantOrderKey []byte, pred string, args []string, idx bundleABoxCoverageIndex) bool {
	for _, k := range idx.nonMemByTierKey[tier] {
		if bytes.Equal(k, wantOrderKey) {
			return true
		}
	}
	var bp []string
	if len(args) > 0 {
		bp = []string{args[0]}
	}
	return tierCoversPredicateRef(tier, reasoning.CoveredPredRef{Predicate: pred, BoundPrefix: bp}, idx)
}

func verifySingleNegatedAtomCoverage(
	neg string,
	unlockedTiers []int,
	rulesDAG *reasoning.TieredRulesDAG,
	verifiedRuleTiers map[int]bool,
	idx bundleABoxCoverageIndex,
) error {
	atom, ok := reasoning.ParseGroundFact(neg)
	if !ok {
		return fmt.Errorf("AuditBundle invalid negated atom %q", neg)
	}
	pred := atom.Predicate.Symbol
	args := make([]string, len(atom.Args))
	for i, a := range atom.Args {
		args[i] = a.String()
	}
	if pred == "has_newer_revision" && len(args) == 2 {
		key := strings.Trim(args[0], `"`)
		allCovered := true
		for _, tier := range unlockedTiers {
			k1 := fmt.Sprintf("asserted_fact\x00%s\x00%s", key, args[1])
			k2 := fmt.Sprintf("retracted_key\x00%s\x00%s", key, args[1])
			hasEpoch := idx.epochByTierPred[tier][k1] && idx.epochByTierPred[tier][k2]
			hasPart := idx.partByTierPred[tier]["asserted_fact"] && idx.partByTierPred[tier]["retracted_key"]
			if !hasEpoch && !hasPart {
				allCovered = false
				break
			}
		}
		if !allCovered {
			return fmt.Errorf("AuditBundle incomplete per-tier epoch-revision proofs for !%s", neg)
		}
		return nil
	}

	if rulesDAG == nil || !rulesDAG.IsIDBPredicate(pred) {
		wantKey := abox.BuildABoxOrderKey(pred, args...)
		for _, tier := range unlockedTiers {
			if !tierHasExactNonMembership(tier, wantKey, pred, args, idx) {
				return fmt.Errorf("AuditBundle missing tier %d non-membership/slice/partition proof for EDB negation !%s", tier, neg)
			}
		}
		return nil
	}

	deps, reqRuleTiers := rulesDAG.TransitiveEDBDependenciesWithPrefix(pred, args)
	for _, rt := range reqRuleTiers {
		if !verifiedRuleTiers[rt] {
			return fmt.Errorf("AuditBundle missing TierRulesProof for tier %d required by IDB negation !%s", rt, neg)
		}
	}
	for _, dep := range deps {
		for _, tier := range unlockedTiers {
			if !tierCoversPredicateRef(tier, dep, idx) {
				return fmt.Errorf("AuditBundle missing tier %d ABox slice/partition coverage for upstream EDB predicate %q required by IDB negation !%s", tier, dep.Predicate, neg)
			}
		}
	}
	return nil
}

func verifyBundleAggregationCompleteness(
	bundle *AuditBundle,
	aggSteps []*reasoning.DerivationStep,
	unlockedTiers []int,
	rulesDAG *reasoning.TieredRulesDAG,
	verifiedRuleTiers map[int]bool,
	idx bundleABoxCoverageIndex,
) error {
	// Collect all cryptographically verified facts & rules in the bundle to confirm zero matching group rows were omitted.
	allFacts := collectVerifiedPartitionFacts(bundle)
	for _, ev := range bundle.Citations {
		if !ev.RedactedPlaintext && len(ev.Data) > 0 {
			allFacts = append(allFacts, extractAtomsFromVerifiedFactText(string(ev.Data))...)
		}
	}
	_, committedRules := collectVerifiedTierRules(bundle)
	allRules := append([]string(nil), reasoning.BuiltinLawBookRules()...)
	for _, cr := range committedRules {
		allRules = append(allRules, cr.RuleText)
	}

	for _, step := range aggSteps {
		if step.Aggregation == nil || len(step.Aggregation.CoveredPreds) == 0 {
			return fmt.Errorf("AuditBundle aggregation step %q missing CoveredPreds completeness specification", step.DerivedAtom)
		}
		for _, cp := range step.Aggregation.CoveredPreds {
			var edbRefs []reasoning.CoveredPredRef
			if rulesDAG != nil && rulesDAG.IsIDBPredicate(cp.Predicate) {
				var rTiers []int
				edbRefs, rTiers = rulesDAG.TransitiveEDBDependenciesWithPrefix(cp.Predicate, cp.BoundPrefix)
				for _, rt := range rTiers {
					if !verifiedRuleTiers[rt] {
						return fmt.Errorf("AuditBundle missing TierRulesProof for tier %d required by aggregation %q", rt, step.DerivedAtom)
					}
				}
			} else {
				edbRefs = []reasoning.CoveredPredRef{cp}
			}
			for _, dep := range edbRefs {
				for _, tier := range unlockedTiers {
					if !tierCoversPredicateRef(tier, dep, idx) {
						return fmt.Errorf("AuditBundle missing tier %d ABox slice/partition coverage for predicate %q in aggregation %q (row-omission attack blocked)", tier, dep.Predicate, step.DerivedAtom)
					}
				}
			}
		}
		evalRules := append([]string(nil), allRules...)
		evalRules = append(evalRules, step.RuleText)
		okEntailed, err := reasoning.Entails(allFacts, evalRules, step.DerivedAtom)
		if err != nil {
			return fmt.Errorf("AuditBundle aggregation replay failed for %q: %w", step.DerivedAtom, err)
		}
		if !okEntailed {
			return fmt.Errorf("AuditBundle aggregation completeness failed for %q (omitted group rows changed aggregate result)", step.DerivedAtom)
		}
	}
	return nil
}

func collectNegatedAndAggSteps(
	step *reasoning.DerivationStep,
	negOut *[]string,
	aggOut *[]*reasoning.DerivationStep,
) {
	if step == nil {
		return
	}
	if step.Aggregation != nil {
		*aggOut = append(*aggOut, step)
		for _, row := range step.Aggregation.SortedBodyRows {
			for i := range row.Premises {
				rp := &row.Premises[i]
				if rp.Negated {
					*negOut = append(*negOut, rp.Atom)
				}
				if rp.Step != nil {
					collectNegatedAndAggSteps(rp.Step, negOut, aggOut)
				}
			}
		}
	}
	for i := range step.Premises {
		p := &step.Premises[i]
		if p.Negated {
			*negOut = append(*negOut, p.Atom)
		}
		if p.Step != nil {
			collectNegatedAndAggSteps(p.Step, negOut, aggOut)
		}
	}
}

func verifyTransitionDerivationsBinding(bundle *AuditBundle, adj *protocol.AdjudicationTransition) error {
	if adj.Verdict == protocol.VerdictUnprovable {
		return nil
	}
	if len(bundle.Receipt.Derivations) == 0 {
		if adj.Verdict == protocol.VerdictProven && !bundle.PartiallyRedacted && bundle.SealedDerivations == nil {
			return errors.New("AuditBundle PROVEN adjudication missing formal derivation proof")
		}
		return nil
	}
	wantDigest, err := reasoning.ComputeDerivationDigest(&bundle.Receipt.Derivations[0])
	if err != nil {
		return fmt.Errorf("AuditBundle compute derivation digest: %w", err)
	}
	if !strings.EqualFold(wantDigest, adj.DerivationDigest) {
		return fmt.Errorf("AuditBundle AdjudicationTransition.DerivationDigest mismatch (%s != %s)", adj.DerivationDigest, wantDigest)
	}
	if adj.Verdict == protocol.VerdictProven && !canonicalAtomsEqual(bundle.Receipt.Derivations[0].DerivedAtom, adj.QueryAtom) {
		return fmt.Errorf("AuditBundle PROVEN derivation atom %q mismatches AdjudicationTransition.QueryAtom %q", bundle.Receipt.Derivations[0].DerivedAtom, adj.QueryAtom)
	}
	return nil
}

func verifyProvenAdjudicationDerivations(adj *protocol.AdjudicationTransition, derivs []reasoning.DerivationStep) error {
	if adj == nil || adj.Verdict != protocol.VerdictProven {
		return nil
	}
	if len(derivs) == 0 {
		return errors.New("AuditBundle PROVEN adjudication missing formal derivation proof")
	}
	if !canonicalAtomsEqual(derivs[0].DerivedAtom, adj.QueryAtom) {
		return fmt.Errorf("AuditBundle PROVEN derivation atom %q mismatches QueryAtom %q", derivs[0].DerivedAtom, adj.QueryAtom)
	}
	return nil
}

func finalizeAuditBundleVerdict(bundle *AuditBundle, out *AuditBundleVerification) {
	out.OK = true
	switch {
	case out.CitationsDraft > 0:
		out.Verdict = "amber"
		out.Finality = "local_signed"
		out.Reason = "signed unanchored draft AuditBundle verified offline (--allow-unanchored)"
	case out.CitationsBroadcast > 0:
		out.Verdict = "amber"
		out.Finality = "mempool_accepted"
		out.Reason = "AuditBundle SPV-verified offline (anchor broadcast on-chain with mined input ancestry; awaiting block confirmation)"
	case bundle.Receipt.GroundingTier == "quote-synthesis":
		out.Verdict = "amber"
		out.Finality = "local_signed"
		out.Reason = "AuditBundle verified offline (lexical quote synthesis without formal derivation or full verbatim span, §18)"
	default:
		out.Verdict = "green"
		if out.CitationsMined > 0 || out.SponsoredProofsVerified > 0 || (bundle.AdjudicationAnchorMeta != nil && bundle.AdjudicationAnchorMeta.BlockHeaderHex != "") {
			out.Finality = "block_settled"
		} else {
			out.Finality = "local_signed"
		}
		out.Reason = "self-contained AuditBundle SPV, PolicyDAG, non-revocation, and grounding proofs verified offline"
	}
	applyAuditBundleFinalityHonesty(out)
}
