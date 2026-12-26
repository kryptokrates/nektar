package verifycore

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/kryptokrates/nektar-core/contracts"
	"github.com/kryptokrates/nektar-core/core"
	"github.com/kryptokrates/nektar-core/lattice"
	"github.com/kryptokrates/nektar/internal/reasoning"
	"strings"
	"sync"

	"github.com/kryptokrates/nektar-core/abox"
	"github.com/kryptokrates/nektar-core/merkle"
	"github.com/kryptokrates/nektar-core/protocol"
)

var cachedBuiltinRuleHashes = sync.OnceValue(func() map[string]bool {
	m := make(map[string]bool, len(reasoning.BuiltinLawBookRules()))
	for _, br := range reasoning.BuiltinLawBookRules() {
		m[reasoning.ComputeRuleHash(br)] = true
	}
	return m
})

func verifyAuditABoxTierInclusions(bundle *AuditBundle, out *AuditBundleVerification) (map[int]string, error) {
	verified := make(map[int]string, len(bundle.ABoxTierInclusions))
	if strings.TrimSpace(bundle.ABoxRoot) == "" {
		return verified, nil
	}
	for i := range bundle.ABoxTierInclusions {
		inc := &bundle.ABoxTierInclusions[i]
		if err := abox.VerifyABoxTierInclusion(inc, bundle.ABoxRoot); err != nil {
			return nil, fmt.Errorf("AuditBundle ABox tier %d inclusion failed: %w", inc.Commitment.Tier, err)
		}
		verified[inc.Commitment.Tier] = inc.Commitment.TierRootHex
		out.ABoxProofsVerified++
	}
	return verified, nil
}

func resolveAuditABoxTierRoot(aboxRoot string, verified map[int]string, tier int, fallback string) (string, error) {
	if strings.TrimSpace(aboxRoot) == "" {
		return fallback, nil
	}
	tr, ok := verified[tier]
	if !ok {
		return "", fmt.Errorf("AuditBundle missing tier inclusion proof for ABox tier %d under ABoxRoot", tier)
	}
	return tr, nil
}

func unlockAuditSealedTierRules(bundle *AuditBundle, opts AuditVerifyOptions) (AuditBundle, bool, error) {
	workBundle := *bundle
	if len(bundle.SealedTierRules) == 0 || len(bundle.TierRulesProofs) == 0 {
		return workBundle, false, nil
	}
	tps := append([]reasoning.TierRulesProof(nil), bundle.TierRulesProofs...)
	redactedRemain := false
	for i := range tps {
		env := bundle.SealedTierRules[tps[i].Commitment.Tier]
		if len(tps[i].Rules) > 0 || tps[i].Commitment.RuleCount == 0 || env == nil {
			continue
		}
		if opts.DisclosureKeyRing == nil {
			redactedRemain = true
			continue
		}
		plainRules, okOpen, oErr := lattice.OpenWithKeyRing(env, opts.DisclosureKeyRing, opts.DisclosureManifests)
		if oErr != nil {
			return workBundle, false, fmt.Errorf("AuditBundle SealedTierRules[%d] OpenWithKeyRing failed: %w", tps[i].Commitment.Tier, oErr)
		}
		if !okOpen {
			redactedRemain = true
			continue
		}
		var openedRules []string
		if err := json.Unmarshal(plainRules, &openedRules); err != nil {
			return workBundle, false, errors.New("AuditBundle SealedTierRules malformed JSON")
		}
		tps[i].Rules = openedRules
	}
	workBundle.TierRulesProofs = tps
	return workBundle, redactedRemain, nil
}

func verifyAuditTierRulesProofs(bundle *AuditBundle, out *AuditBundleVerification) error {
	if len(bundle.TierRulesProofs) == 0 {
		return nil
	}
	if strings.TrimSpace(bundle.RulesRoot) == "" {
		return errors.New("AuditBundle carries TierRulesProofs without RulesRoot")
	}
	for i := range bundle.TierRulesProofs {
		tp := &bundle.TierRulesProofs[i]
		if len(tp.Rules) == 0 && tp.Commitment.RuleCount > 0 && bundle.SealedTierRules != nil && bundle.SealedTierRules[tp.Commitment.Tier] != nil {
			if err := reasoning.VerifyTierRulesCommitmentInclusion(tp, bundle.RulesRoot); err != nil {
				return fmt.Errorf("AuditBundle redacted tier rules commitment %d (tier=%d) failed: %w", i, tp.Commitment.Tier, err)
			}
			out.TierRulesProofsVerified++
			continue
		}
		if err := reasoning.VerifyTierRulesCompleteness(tp, bundle.RulesRoot); err != nil {
			return fmt.Errorf("AuditBundle tier rules proof %d (tier=%d) failed: %w", i, tp.Commitment.Tier, err)
		}
		out.TierRulesProofsVerified++
	}
	return nil
}

// verifyAuditABoxAndTierRulesOffline verifies per-tier ordered ABox non-membership / epoch-range /
// predicate-partition proofs against ABoxRoot and per-tier RulesDAG completeness proofs against RulesRoot.
func verifyAuditABoxAndTierRulesOffline(bundle *AuditBundle, out *AuditBundleVerification) error {
	if bundle == nil {
		return nil
	}
	verifiedTierRoots, err := verifyAuditABoxTierInclusions(bundle, out)
	if err != nil {
		return err
	}
	for i := range bundle.ABoxNonMembershipProofs {
		p := &bundle.ABoxNonMembershipProofs[i]
		tr, tErr := resolveAuditABoxTierRoot(bundle.ABoxRoot, verifiedTierRoots, p.TierCommitment.Tier, p.TierCommitment.TierRootHex)
		if tErr != nil {
			return tErr
		}
		if err := abox.VerifyABoxNonMembershipProof(p, tr); err != nil {
			return fmt.Errorf("AuditBundle ABox non-membership proof %d failed: %w", i, err)
		}
		out.ABoxProofsVerified++
	}
	for i := range bundle.ABoxNoNewerEpochProofs {
		p := &bundle.ABoxNoNewerEpochProofs[i]
		tr, tErr := resolveAuditABoxTierRoot(bundle.ABoxRoot, verifiedTierRoots, p.TierCommitment.Tier, p.TierCommitment.TierRootHex)
		if tErr != nil {
			return tErr
		}
		if err := abox.VerifyNoNewerEpochProof(p, tr); err != nil {
			return fmt.Errorf("AuditBundle ABox no-newer-epoch proof %d failed: %w", i, err)
		}
		out.ABoxProofsVerified++
	}
	for i := range bundle.ABoxPrefixSliceProofs {
		p := &bundle.ABoxPrefixSliceProofs[i]
		if _, tErr := resolveAuditABoxTierRoot(bundle.ABoxRoot, verifiedTierRoots, p.Tier, p.TierProof.Commitment.TierRootHex); tErr != nil {
			return tErr
		}
		if err := abox.VerifyABoxPrefixSliceProof(p, bundle.ABoxRoot); err != nil {
			return fmt.Errorf("AuditBundle ABox prefix-slice proof %d (%s) failed: %w", i, p.Predicate, err)
		}
		out.ABoxProofsVerified++
	}
	for i := range bundle.PredicatePartitionProofs {
		p := &bundle.PredicatePartitionProofs[i]
		tr, tErr := resolveAuditABoxTierRoot(bundle.ABoxRoot, verifiedTierRoots, p.TierCommitment.Tier, p.TierCommitment.TierRootHex)
		if tErr != nil {
			return tErr
		}
		if err := abox.VerifyPredicatePartitionProof(p, tr); err != nil {
			return fmt.Errorf("AuditBundle predicate partition proof %d (%s) failed: %w", i, p.Predicate, err)
		}
		out.ABoxProofsVerified++
	}
	return verifyAuditTierRulesProofs(bundle, out)
}

type auditDerivCtx struct {
	rcp                    *reasoning.Receipt
	factsByRef             map[reasoning.FragmentRef]verifiedFactInfo
	ruleHashesByRef        map[reasoning.FragmentRef]map[string]bool
	verifiedTierRuleHashes map[string]bool
	committedRules         []reasoning.CommittedRule
	extraNegFacts          []string
	out                    *AuditBundleVerification
}

//nolint:gocognit // moved verbatim from internal/memory (crypto verifier; complexity predates the move - refactor separately under crypto-audit)
func verifyAuditDerivationsOffline(dctx auditDerivCtx) error {
	rcp := dctx.rcp
	factsByRef := dctx.factsByRef
	ruleHashesByRef := dctx.ruleHashesByRef
	verifiedTierRuleHashes := dctx.verifiedTierRuleHashes
	committedRules := dctx.committedRules
	extraNegFacts := dctx.extraNegFacts
	out := dctx.out
	builtinRuleHashes := cachedBuiltinRuleHashes()
	atomsByFactText := make(map[string][]string, len(factsByRef))
	extractCachedAtoms := func(txt string) []string {
		if cached, ok := atomsByFactText[txt]; ok {
			return cached
		}
		parsed := extractAtomsFromVerifiedFactText(txt)
		atomsByFactText[txt] = parsed
		return parsed
	}
	verifiedPartitionFacts := make(map[string]bool, len(extraNegFacts))
	declaredCallerInputs := make(map[string]bool)
	for _, ef := range extraNegFacts {
		if a, okA := reasoning.ParseGroundFact(ef); okA {
			verifiedPartitionFacts[a.String()] = true
			if a.Predicate.Symbol == "caller_input_pred" && len(a.Args) == 2 {
				predName := strings.Trim(a.Args[0].String(), `"`)
				arityStr := strings.TrimSpace(a.Args[1].String())
				if predName != "" && arityStr != "" && !strings.HasPrefix(strings.ToLower(predName), "forbid") &&
					predName != "revoked" && predName != "retracted_key" && predName != "caller_input_pred" {
					declaredCallerInputs[predName+"/"+arityStr] = true
				}
			}
		}
	}
	factVer := func(ref reasoning.FragmentRef, expectedHDP string, atom string) error {
		wantAtom, okA := reasoning.ParseGroundFact(atom)
		if !okA {
			return fmt.Errorf("invalid ground atom %q", atom)
		}
		if ref.Seq == 0 && expectedHDP == "" && verifiedPartitionFacts[wantAtom.String()] {
			// Ephemeral caller-input facts (input_*/req_*/case_* or ABox-proved caller_input_pred/2)
			// and consensus clock facts share Seq == 0 and are cryptographically proved under ABoxRoot
			// via verified PredicatePartitionProofs. Check this before factsByRef[ref] so
			// injectVerifiedConsensusClockFacts on {Shard, Seq: 0} never shadows caller queryFacts!
			sym := wantAtom.Predicate.Symbol
			predArity := fmt.Sprintf("%s/%d", sym, len(wantAtom.Args))
			if strings.HasPrefix(sym, "input_") || strings.HasPrefix(sym, "req_") || strings.HasPrefix(sym, "case_") ||
				declaredCallerInputs[predArity] ||
				sym == "consensus_clock_ms" || sym == "consensus_tip_height" || sym == "consensus_time" || sym == "consensus_height" ||
				sym == "request_unix" || sym == "request_local_minute" || sym == "request_utc_minute" || sym == "agent" || sym == "agent_principal_type" || sym == "runtime_ctx" || sym == "prior_call" {
				return nil
			}
		}
		info, ok := factsByRef[ref]
		if !ok {
			return fmt.Errorf("cited fact %s#%d missing", ref.Shard, ref.Seq)
		}
		if expectedHDP != "" && !strings.EqualFold(info.hdp, expectedHDP) {
			return fmt.Errorf("cited fact %s#%d HDP mismatch", ref.Shard, ref.Seq)
		}
		for _, candidate := range extractCachedAtoms(info.text) {
			if candidate == wantAtom.String() {
				return nil
			}
		}
		return fmt.Errorf("atom %s not found in %s#%d", wantAtom.String(), ref.Shard, ref.Seq)
	}
	ruleVer := func(ref *reasoning.FragmentRef, ruleHash string, _ string) error {
		if builtinRuleHashes[ruleHash] || verifiedTierRuleHashes[ruleHash] {
			return nil
		}
		if ref == nil {
			return errors.New("uncommitted rule (missing ruleRef)")
		}
		if hset, ok := ruleHashesByRef[*ref]; !ok || !hset[ruleHash] {
			return fmt.Errorf("rule %s not verified at %s#%d", ruleHash, ref.Shard, ref.Seq)
		}
		return nil
	}
	var allFacts, allRules []string
	for _, info := range factsByRef {
		allFacts = append(allFacts, extractCachedAtoms(info.text)...)
	}
	allFacts = append(allFacts, extraNegFacts...)
	allRules = append(allRules, reasoning.BuiltinLawBookRules()...)
	for _, cr := range committedRules {
		allRules = append(allRules, cr.RuleText)
	}
	negVer := func(posAtom string) error {
		return reasoning.CheckNotEntailed(allFacts, allRules, posAtom)
	}
	for i := range rcp.Derivations {
		if err := reasoning.VerifyDerivationProofWithNegation(&rcp.Derivations[i], factVer, ruleVer, negVer); err != nil {
			return fmt.Errorf("derivation %d invalid: %w", i, err)
		}
		out.DerivationsVerified++
	}
	return nil
}

func extractOfflineAuditClaimText(ev AuditFragmentEvidence, ref reasoning.FragmentRef) (string, bool) {
	if !ref.Claim.HasIndex() {
		if ev.RedactedPlaintext && len(ev.Data) == 0 && len(ev.DisclosedOpenings) > 0 {
			return reconstructDisclosedOpeningsText(ev), true
		}
		return string(ev.Data), true
	}
	idx := ref.Claim.Index()
	for _, op := range ev.DisclosedOpenings {
		if op.Claim.Index == idx {
			if ref.ClaimHash != "" && !strings.EqualFold(ref.ClaimHash, op.Claim.ClaimHash) {
				return "", false
			}
			txt := op.Claim.Text
			if op.Claim.Literal != "" && !strings.Contains(txt, op.Claim.Literal) {
				txt = strings.TrimRight(txt, "\n") + "\n" + op.Claim.Literal
			}
			return txt, true
		}
	}
	claims := protocol.SegmentAtomicClaims(string(ev.Data))
	if idx < 0 || idx >= len(claims) {
		return "", false
	}
	c := claims[idx]
	if ref.ClaimHash != "" && !strings.EqualFold(ref.ClaimHash, c.ClaimHash) {
		return "", false
	}
	return c.Text, true
}

// AuditNegationBatch captures one complete anchored batch (n, R_n, Rp_n, AnchorBEEF, ordered leaves 0..k-1)
// so offline VerifyAuditBundle can cryptographically rule out omitted counter-facts for stratified negation (!atom).
type AuditNegationBatch struct {
	N          int64                   `json:"n"`
	RootHex    string                  `json:"rootHex"`
	ChainedHex string                  `json:"chainedHex"`
	AnchorBEEF []byte                  `json:"anchorBeef,omitempty"`
	Fragments  []AuditFragmentEvidence `json:"fragments"`
}

func verifySingleNegationBatch(
	ctx context.Context,
	shard string,
	expectedN int64,
	prevRp []byte,
	b AuditNegationBatch,
	opts AuditVerifyOptions,
) ([]byte, error) {
	if b.N < 0 || b.N != expectedN {
		return nil, fmt.Errorf("shard %q negation snapshot missing batch %d (got %d)", shard, expectedN, b.N)
	}
	if len(b.Fragments) == 0 || len(b.AnchorBEEF) == 0 {
		return nil, fmt.Errorf("shard %q negation batch %d missing fragments or AnchorBEEF", shard, b.N)
	}
	leaves := make([][]byte, len(b.Fragments))
	for i, ev := range b.Fragments {
		if !strings.EqualFold(ev.Shard, shard) {
			return nil, fmt.Errorf("negation batch %s#%d contains cross-shard fragment %s#%d", shard, b.N, ev.Shard, ev.Seq)
		}
		gotLeaf, lErr := recomputeAuditEvidenceLeafWithPolicy(ev, true)
		if lErr != nil || !strings.EqualFold(gotLeaf, ev.Leaf) {
			return nil, fmt.Errorf("negation batch %s#%d fragment #%d leaf mismatch", shard, b.N, ev.Seq)
		}
		lb, dErr := hex.DecodeString(ev.Leaf)
		if dErr != nil || len(lb) != 32 {
			return nil, fmt.Errorf("negation batch %s#%d fragment #%d invalid leaf hex", shard, b.N, ev.Seq)
		}
		leaves[i] = lb
	}
	root, rErr := merkle.MerkleRoot(leaves)
	if rErr != nil {
		return nil, rErr
	}
	if !strings.EqualFold(core.ToHex(root), b.RootHex) {
		return nil, fmt.Errorf("negation batch %s#%d Merkle root mismatch (omitted or altered fragment)", shard, b.N)
	}
	wantRp := core.ChainRp(prevRp, root, uint64(len(leaves)))
	if !strings.EqualFold(core.ToHex(wantRp), b.ChainedHex) {
		return nil, fmt.Errorf("negation batch %s#%d ChainedRp continuity mismatch", shard, b.N)
	}
	minDepth := max(opts.MinDepth, 1)
	st, vr := contracts.VerifyAnchorTxBEEF(ctx, b.AnchorBEEF, opts.Tracker, !opts.OfflineStructural, minDepth)
	validBroadcast := !opts.RequireMined && vr.Reason == "Unsettled" && vr.AncestryVerified
	if st == nil || (!vr.OK && !validBroadcast) {
		return nil, fmt.Errorf("negation batch %s#%d SPV failed: %s", shard, b.N, vr.Reason)
	}
	if st.N != uint64(b.N) || st.Size != uint64(len(leaves)) || !core.EqualBytes(st.R, root) || !core.EqualBytes(st.Rp, wantRp) { //nolint:gosec // b.N >= 0 checked above
		return nil, fmt.Errorf("negation batch %s#%d mismatches on-chain NektarAnchor state", shard, b.N)
	}
	return wantRp, nil
}

func collectOfflineSupersededSeqs(batches []AuditNegationBatch) map[int64]bool {
	sup := make(map[int64]bool)
	for _, b := range batches {
		for _, ev := range b.Fragments {
			if len(ev.Provenance) == 0 {
				continue
			}
			prov, err := core.ParseProvenance(ev.Provenance)
			if err != nil {
				continue
			}
			for _, e := range prov.Refines {
				if e.Kind == core.RefinementSupersedes && e.TargetSeq > 0 && (e.TargetShard == "" || strings.EqualFold(e.TargetShard, ev.Shard)) {
					sup[e.TargetSeq] = true
				}
			}
		}
	}
	return sup
}

func extractFactsFromSnapshotFragment(ev AuditFragmentEvidence) []string {
	if ev.RedactedPlaintext {
		return nil
	}
	txt := string(ev.Data)
	if len(ev.AcceptedAtoms) > 0 {
		txt = strings.TrimRight(txt, "\n") + "\n" + strings.Join(ev.AcceptedAtoms, "\n")
	}
	var out []string
	for line := range strings.SplitSeq(txt, "\n") {
		if a, okA := reasoning.ParseGroundFact(line); okA {
			out = append(out, a.String())
		} else if tr, okT := reasoning.ParseNTripleLine(line); okT {
			if atoms, aErr := tr.ToMangleAtoms(); aErr == nil {
				out = append(out, atoms...)
			}
		}
	}
	return out
}

func verifyAuditNegationSnapshotsOffline(
	ctx context.Context,
	bundle *AuditBundle,
	opts AuditVerifyOptions,
) ([]string, error) {
	if bundle == nil || !ReceiptUsesNegation(&bundle.Receipt) {
		return nil, nil
	}
	// When the bundle carries cryptographic per-tier ABox negation/partition proofs bound to ABoxRoot,
	// negation completeness is verified directly against ABoxRoot (zero legacy prose snapshot required).
	if bundle.ABoxRoot != "" && (len(bundle.ABoxNonMembershipProofs) > 0 || len(bundle.ABoxNoNewerEpochProofs) > 0 || len(bundle.PredicatePartitionProofs) > 0) {
		return nil, nil
	}
	shards := CitedUserShardsForReceipt(&bundle.Receipt)
	if len(shards) == 0 {
		return nil, nil
	}
	var allFacts []string
	for _, sh := range shards {
		batches, ok := bundle.NegationSnapshots[sh]
		if !ok || len(batches) == 0 {
			if opts.AllowUnanchored {
				continue
			}
			return nil, errors.New("stratified negation derivation requires SPV-complete NegationSnapshots for cited shard " + sh)
		}
		prevRp := core.Zero32Bytes()
		for idx, b := range batches {
			nextRp, err := verifySingleNegationBatch(ctx, sh, int64(idx), prevRp, b, opts)
			if err != nil {
				return nil, err
			}
			prevRp = nextRp
		}
		sup := collectOfflineSupersededSeqs(batches)
		for _, b := range batches {
			for _, ev := range b.Fragments {
				if !sup[ev.Seq] {
					allFacts = append(allFacts, extractFactsFromSnapshotFragment(ev)...)
				}
			}
		}
	}
	return allFacts, nil
}
