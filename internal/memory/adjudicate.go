package memory

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/kryptokrates/nektar/internal/core"
	"github.com/kryptokrates/nektar/internal/lattice"
	"github.com/kryptokrates/nektar/internal/policy"
	"github.com/kryptokrates/nektar/internal/reasoning"
	"github.com/kryptokrates/nektar/internal/render"
	"github.com/kryptokrates/nektar/internal/verifycore"
)

// AdjudicateInput specifies a formal, zero-LLM Robot Judge adjudication request.
type AdjudicateInput struct {
	Shard                string                   `json:"shard"`
	QueryAtom            string                   `json:"queryAtom"`
	ProhibitionQueryAtom string                   `json:"prohibitionQueryAtom,omitempty"`
	KeyRing              *lattice.KeyRing         `json:"keyRing,omitempty"`
	AtAnchor             *int64                   `json:"atAnchor,omitempty"`
	PolicyPrincipal      *policy.Principal        `json:"policyPrincipal,omitempty"`
	PolicyAction         string                   `json:"policyAction,omitempty"`
	PolicyResource       *policy.Resource         `json:"policyResource,omitempty"`
	ContextAttrs         map[string]string        `json:"contextAttrs,omitempty"`
	PresentationPlan     *render.PresentationPlan `json:"presentationPlan,omitempty"`
	ConsensusTimeMS      int64                    `json:"consensusTimeMs,omitempty"`
	ExportBundle         *bool                    `json:"exportBundle,omitempty"`
	Anchor               bool                     `json:"anchor,omitempty"`
}

// AdjudicateResult is the deterministic output of the Robot Judge: strictly PROVEN, DENIED, or UNPROVABLE.
type AdjudicateResult struct {
	Verdict          core.AdjudicationVerdict    `json:"verdict"`
	QueryAtom        string                      `json:"queryAtom"`
	Shard            string                      `json:"shard"`
	AtAnchor         int64                       `json:"atAnchor"`
	Proof            *reasoning.DerivationStep   `json:"proof,omitempty"`
	DerivationDigest string                      `json:"derivationDigest"`
	Transition       core.AdjudicationTransition `json:"transition"`
	ABoxRoot         string                      `json:"aboxRoot"`
	RulesRoot        string                      `json:"rulesRoot"`
	PolicyRoot       string                      `json:"policyRoot,omitempty"`
	ClearanceRoot    string                      `json:"clearanceRoot"`
	PolicyProof      *policy.PolicyDAGProof      `json:"policyProof,omitempty"`
	ProvenAssertions []core.CanonicalAssertion   `json:"provenAssertions,omitempty"`
	CompiledOutput   *render.CompiledOutput      `json:"compiledOutput,omitempty"`
	ReceiptToken     string                      `json:"receiptToken"`
	Receipt          reasoning.Receipt           `json:"receipt"`
	Bundle           *verifycore.AuditBundle     `json:"bundle,omitempty"`
	AttestationOnly  bool                        `json:"attestationOnly,omitempty"`
	HonestyNote      string                      `json:"honestyNote,omitempty"`
	TruthNote        string                      `json:"truthNote"`
}

// ListAdjudicationTransitions returns the shard's ordered v2 AdjudicationTransition audit ledger.
func (s *Service) ListAdjudicationTransitions(shard string) ([]core.AdjudicationTransition, error) {
	sh := strings.TrimSpace(shard)
	if sh == "" {
		sh = "default"
	}
	var chain []core.AdjudicationTransition
	if ok, err := s.db.GetJSON("adjudication_chain:"+sh, &chain); err != nil {
		return nil, err
	} else if !ok {
		return nil, nil
	}
	return chain, nil
}

// Adjudicate runs the pure keyless Robot Judge pipeline against `in.Shard`:
//  1. Resolves caller's GGM KeyRing and optional historical anchor checkpoint (`AtAnchor`).
//  2. Loads ONLY encrypted records (`LoadEncryptedLawBookRecords`) and decrypts strictly via
//     `EvaluateLawBookWithKeyRing` (zero master-key fallback inside evaluation!).
//  3. Evaluates PolicyDAG + formal prohibitions (`DENIED`) and query entailment (`PROVEN` vs `UNPROVABLE`).
//  4. Generates cryptographic per-tier ABox negation/epoch-range proofs + TierRulesProofs.
//  5. Compiles optional external LLM PresentationPlan safely via `internal/render` (fail-safe deterministic fallback).
//  6. Appends signed v2 AdjudicationTransition ($q_{i-1} \to q_i$) and emits standalone offline AuditBundle.
func (s *Service) Adjudicate(ctx context.Context, in AdjudicateInput) (*AdjudicateResult, error) {
	shard := strings.TrimSpace(in.Shard)
	if shard == "" {
		shard = "default"
	}
	if err := ValidateShardName(shard, false); err != nil {
		return nil, err
	}
	qAtom, okQuery := reasoning.ParseGroundFact(in.QueryAtom)
	if !okQuery {
		return nil, fmt.Errorf("memory: adjudicate requires a strict ground Mangle query atom (got %q)", in.QueryAtom)
	}
	normQuery := qAtom.String()

	kr, issuerPubHex, err := s.resolveAdjudicationKeyRing(ctx, shard, in.KeyRing)
	if err != nil {
		return nil, err
	}
	atAnchor, maxSeq, err := s.resolveAdjudicationAnchorWindow(shard, in.AtAnchor)
	if err != nil {
		return nil, err
	}

	factRecs, ruleRecs, manifests, err := s.LoadEncryptedLawBookRecords(ctx, shard, maxSeq)
	if err != nil {
		return nil, err
	}
	// Inject canonical built-in schema + monotonic revision rules at L0 so every Law Book supports active_fact/3.
	evalRuleRecs := append([]SealedLawBookRecord{{
		Shard:     shard,
		Seq:       0,
		Tier:      0,
		Domain:    lattice.DefaultDomain,
		IsRule:    true,
		Plaintext: []byte(strings.Join(reasoning.BuiltinLawBookRules(), "\n")),
	}}, ruleRecs...)

	extraPubFacts := s.collectConsensusTimeFacts(shard, in.ConsensusTimeMS)

	// Step A: Optional PolicyDAG gate check (with full v2 ForbidRulesRoot + ContextAttrs).
	polDenied, polProof, polRoot, err := s.evaluateAdjudicationPolicy(in)
	if err != nil {
		return nil, err
	}

	// Step B: Pure keyless evaluation for QueryAtom (zero master key / zero Service reference!).
	evalRes, err := EvaluateLawBookWithKeyRing(KeylessEvalInput{
		Shard:                shard,
		KeyRing:              kr,
		ExpectedIssuerPubHex: issuerPubHex,
		Manifests:            manifests,
		FactRecords:          factRecs,
		RuleRecords:          evalRuleRecs,
		ExtraPublicFacts:     extraPubFacts,
		QueryAtom:            normQuery,
	})
	if err != nil {
		return nil, err
	}

	// Step C: Formal prohibition check (either PolicyDAG forbid OR explicit ProhibitionQueryAtom).
	verdict, finalStep, derivDigest, err := determineAdjudicationVerdict(
		polDenied,
		in.ProhibitionQueryAtom,
		evalRes,
		KeylessEvalInput{
			Shard:                shard,
			KeyRing:              kr,
			ExpectedIssuerPubHex: issuerPubHex,
			Manifests:            manifests,
			FactRecords:          factRecs,
			RuleRecords:          evalRuleRecs,
			ExtraPublicFacts:     extraPubFacts,
		},
	)
	if err != nil {
		return nil, err
	}

	return s.finalizeAdjudicationResult(ctx, adjFinalizeInput{
		in:           in,
		shard:        shard,
		normQuery:    normQuery,
		atAnchor:     atAnchor,
		issuerPubHex: issuerPubHex,
		kr:           kr,
		manifests:    manifests,
		factRecs:     factRecs,
		evalRes:      evalRes,
		verdict:      verdict,
		finalStep:    finalStep,
		derivDigest:  derivDigest,
		polProof:     polProof,
		polRoot:      polRoot,
	})
}

type adjFinalizeInput struct {
	in           AdjudicateInput
	shard        string
	normQuery    string
	atAnchor     int64
	issuerPubHex string
	kr           *lattice.KeyRing
	manifests    map[string]*lattice.Manifest
	factRecs     []SealedLawBookRecord
	evalRes      *KeylessEvalResult
	verdict      core.AdjudicationVerdict
	finalStep    *reasoning.DerivationStep
	derivDigest  string
	polProof     *policy.PolicyDAGProof
	polRoot      string
}

func (s *Service) finalizeAdjudicationResult(ctx context.Context, f adjFinalizeInput) (*AdjudicateResult, error) {
	provenAssertions := collectUnlockedProvenAssertions(f.factRecs, f.kr, f.manifests, f.finalStep)
	var compiled *render.CompiledOutput
	if f.verdict == core.VerdictProven && len(provenAssertions) > 0 {
		out := render.CompilePresentation(provenAssertions, f.in.PresentationPlan, nil, f.in.ConsensusTimeMS)
		compiled = &out
	}

	inputDigest, err := core.ComputeAdjudicationInputDigest(f.normQuery, f.atAnchor, f.in.ContextAttrs)
	if err != nil {
		return nil, err
	}
	outputDigest := computeAdjudicationOutputDigest(f.verdict, f.normQuery, f.derivDigest, compiled)
	tr, chainSnapshot, err := s.appendAdjudicationTransition(ctx, f.shard, core.AdjudicationTransition{
		Shard:            f.shard,
		QueryAtom:        f.normQuery,
		AtAnchor:         f.atAnchor,
		InputDigest:      inputDigest,
		ABoxRoot:         f.evalRes.ABoxIndex.TopRootHex(),
		RulesRoot:        f.evalRes.RulesDAG.RootHex(),
		PolicyRoot:       f.polRoot,
		ClearanceRoot:    f.kr.ClearanceRoot,
		Verdict:          f.verdict,
		DerivationDigest: f.derivDigest,
		OutputDigest:     outputDigest,
		TimestampMS:      time.Now().UnixMilli(),
	}, f.issuerPubHex)
	if err != nil {
		return nil, err
	}

	rcpt, rcptToken, err := s.buildSignedAdjudicationReceipt(ctx, adjReceiptSpec{
		queryAtom:    f.normQuery,
		verdict:      f.verdict,
		step:         f.finalStep,
		rulesRoot:    f.evalRes.RulesDAG.RootHex(),
		polRoot:      f.polRoot,
		issuerPubHex: f.issuerPubHex,
	})
	if err != nil {
		return nil, err
	}
	wantBundle := f.in.ExportBundle == nil || *f.in.ExportBundle
	var bundle *verifycore.AuditBundle
	if wantBundle {
		bundle, err = s.buildAdjudicationAuditBundle(ctx, adjBundleBuildInput{
			shard:            f.shard,
			verdict:          f.verdict,
			rcpt:             rcpt,
			rcptToken:        rcptToken,
			evalRes:          f.evalRes,
			finalStep:        f.finalStep,
			transition:       tr,
			chain:            chainSnapshot,
			polProof:         f.polProof,
			polPrincipal:     f.in.PolicyPrincipal,
			polRoot:          f.polRoot,
			ctxAttrs:         f.in.ContextAttrs,
			provenAssertions: provenAssertions,
			compiled:         compiled,
			kr:               f.kr,
			manifests:        f.manifests,
		})
		if err != nil {
			return nil, err
		}
	}

	attestOnly := f.verdict == core.VerdictUnprovable
	honesty := ""
	if attestOnly {
		honesty = verifycore.UnprovableAttestationHonestyNote
	}
	return &AdjudicateResult{
		Verdict:          f.verdict,
		QueryAtom:        f.normQuery,
		Shard:            f.shard,
		AtAnchor:         f.atAnchor,
		Proof:            f.finalStep,
		DerivationDigest: f.derivDigest,
		Transition:       tr,
		ABoxRoot:         f.evalRes.ABoxIndex.TopRootHex(),
		RulesRoot:        f.evalRes.RulesDAG.RootHex(),
		PolicyRoot:       f.polRoot,
		ClearanceRoot:    f.kr.ClearanceRoot,
		PolicyProof:      f.polProof,
		ProvenAssertions: provenAssertions,
		CompiledOutput:   compiled,
		ReceiptToken:     rcptToken,
		Receipt:          rcpt,
		Bundle:           bundle,
		AttestationOnly:  attestOnly,
		HonestyNote:      honesty,
		TruthNote:        reasoning.TruthNote,
	}, nil
}

func (s *Service) resolveAdjudicationKeyRing(ctx context.Context, shard string, provided *lattice.KeyRing) (*lattice.KeyRing, string, error) {
	signPub, err := s.port.SigningPubKey(ctx)
	if err != nil {
		return nil, "", fmt.Errorf("memory: signing pubkey unavailable: %w", err)
	}
	issuerPubHex := hex.EncodeToString(signPub.Compressed())
	if provided != nil {
		return provided, issuerPubHex, nil
	}
	kr, err := s.IssueOwnerKeyRing(ctx, shard, 1, s.lattice.CurrentEpoch(shard), nil, nil)
	if err != nil {
		return nil, "", err
	}
	return kr, issuerPubHex, nil
}

func (s *Service) resolveAdjudicationAnchorWindow(shard string, atAnchor *int64) (int64, int64, error) {
	if atAnchor == nil || *atAnchor < 0 {
		return -1, 0, nil
	}
	anc, err := s.db.GetAnchor(shard, *atAnchor)
	if err != nil {
		return 0, 0, fmt.Errorf("memory: historical anchor %s#%d not found: %w", shard, *atAnchor, err)
	}
	recs, err := s.db.ListFragments(shard)
	if err != nil {
		return 0, 0, err
	}
	var maxSeq int64
	for _, r := range recs {
		if r.BatchN >= 0 && r.BatchN <= anc.N && r.Seq > maxSeq {
			maxSeq = r.Seq
		}
	}
	return anc.N, maxSeq, nil
}

func (s *Service) collectConsensusTimeFacts(shard string, explicitMS int64) []string {
	tsMS := explicitMS
	var height int64
	if anchors, err := s.db.ListAnchors(shard); err == nil && len(anchors) > 0 {
		last := anchors[len(anchors)-1]
		if last.BlockHeight > 0 {
			height = last.BlockHeight
		}
		if tsMS <= 0 && last.CreatedAt > 0 {
			tsMS = last.CreatedAt * 1000
		}
	}
	var out []string
	if tsMS > 0 {
		out = append(out, fmt.Sprintf("consensus_time(%d)", tsMS))
	}
	if height > 0 {
		out = append(out, fmt.Sprintf("consensus_height(%d)", height))
	}
	return out
}

func principalFromKeyRing(kr *lattice.KeyRing, shard string) policy.Principal {
	maxTier := int64(0)
	id := "keyring-principal"
	if kr != nil {
		if kr.Scope.PrincipalPubHex != "" {
			id = kr.Scope.PrincipalPubHex
		}
		for _, g := range kr.Scope.Grants {
			if g.Shard != shard {
				continue
			}
			for _, t := range g.AllowedTiers {
				if int64(t) > maxTier {
					maxTier = int64(t)
				}
			}
		}
	}
	return policy.Principal{
		Type:  "Agent",
		ID:    id,
		Level: maxTier,
	}
}

func (s *Service) evaluateAdjudicationPolicy(in AdjudicateInput) (denied bool, proof *policy.PolicyDAGProof, polRoot string, err error) {
	dag := s.PolicyDAG()
	if dag == nil {
		return false, nil, strings.Repeat("0", 64), nil
	}
	polRoot = dag.RootHex()
	if strings.TrimSpace(in.PolicyAction) == "" || in.PolicyPrincipal == nil || in.PolicyResource == nil {
		return false, nil, polRoot, nil
	}
	pProof, allowed, err := dag.EvaluateAndProveWithContext(*in.PolicyPrincipal, in.PolicyAction, *in.PolicyResource, in.ContextAttrs)
	if err != nil {
		return false, nil, polRoot, err
	}
	return !allowed, pProof, polRoot, nil
}

func determineAdjudicationVerdict(
	polDenied bool,
	prohibitionQuery string,
	evalRes *KeylessEvalResult,
	baseEvalIn KeylessEvalInput,
) (core.AdjudicationVerdict, *reasoning.DerivationStep, string, error) {
	zero64 := strings.Repeat("0", 64)
	if polDenied {
		return core.VerdictDenied, nil, zero64, nil
	}
	if pq := strings.TrimSpace(prohibitionQuery); pq != "" {
		baseEvalIn.QueryAtom = pq
		prohibRes, err := EvaluateLawBookWithKeyRing(baseEvalIn)
		if err != nil {
			return "", nil, "", fmt.Errorf("memory: evaluate prohibition query %q: %w", pq, err)
		}
		if prohibRes.Entailed && prohibRes.Proof != nil {
			return core.VerdictDenied, prohibRes.Proof, prohibRes.DerivationDigest, nil
		}
	}
	if evalRes.Entailed && evalRes.Proof != nil {
		return core.VerdictProven, evalRes.Proof, evalRes.DerivationDigest, nil
	}
	return core.VerdictUnprovable, nil, zero64, nil
}

func computeAdjudicationOutputDigest(
	verdict core.AdjudicationVerdict,
	queryAtom, derivDigest string,
	compiled *render.CompiledOutput,
) string {
	compiledDigest := ""
	if compiled != nil {
		compiledDigest = compiled.OutputDigest
	}
	return core.ToHex(core.DSHA256(core.Concat(
		[]byte("nektar:adj-out:v2"),
		core.Field([]byte(verdict)),
		core.Field([]byte(queryAtom)),
		core.Field([]byte(derivDigest)),
		core.Field([]byte(compiledDigest)),
	)))
}

func (s *Service) appendAdjudicationTransition(
	ctx context.Context,
	shard string,
	tr core.AdjudicationTransition,
	issuerPubHex string,
) (core.AdjudicationTransition, []core.AdjudicationTransition, error) {
	unlock := s.lockShard(shard)
	defer unlock()

	var chain []core.AdjudicationTransition
	_, _ = s.db.GetJSON("adjudication_chain:"+shard, &chain)
	if len(chain) == 0 {
		tr.Seq = 1
		tr.PreStateRoot = strings.Repeat("0", 64)
	} else {
		prev := chain[len(chain)-1]
		tr.Seq = prev.Seq + 1
		tr.PreStateRoot = prev.PostStateRoot
	}
	fin, err := core.FinalizeAdjudicationTransition(tr, issuerPubHex, func(digest32 []byte) ([]byte, error) {
		return s.port.SignDigest(ctx, digest32)
	})
	if err != nil {
		return core.AdjudicationTransition{}, nil, err
	}
	chain = append(chain, fin)
	if err := s.db.SetJSON("adjudication_chain:"+shard, chain); err != nil {
		return core.AdjudicationTransition{}, nil, fmt.Errorf("memory: persist adjudication chain: %w", err)
	}
	return fin, append([]core.AdjudicationTransition(nil), chain...), nil
}

type adjReceiptSpec struct {
	queryAtom    string
	verdict      core.AdjudicationVerdict
	step         *reasoning.DerivationStep
	rulesRoot    string
	polRoot      string
	issuerPubHex string
}

func (s *Service) buildSignedAdjudicationReceipt(ctx context.Context, spec adjReceiptSpec) (reasoning.Receipt, string, error) {
	var derivs []reasoning.DerivationStep
	var cites []reasoning.FragmentRef
	if spec.step != nil {
		derivs = []reasoning.DerivationStep{*spec.step}
		cites = collectCitedFactRefsFromStep(spec.step)
	}
	checkRes := "verified"
	if spec.verdict == core.VerdictUnprovable {
		checkRes = "unverifiable"
	}
	rcpt := reasoning.Receipt{
		Answer:             fmt.Sprintf("%s: %s", spec.verdict, spec.queryAtom),
		FragmentRefs:       cites,
		CheckResult:        checkRes,
		ModelID:            reasoning.ModelIdentity{Provider: "nektar-robot-judge", Release: "mangle-go-deterministic"},
		Timestamp:          time.Now().Unix(),
		PolicyCommitHash:   spec.polRoot,
		OntologyCommitHash: spec.rulesRoot,
		Derivations:        derivs,
		IssuerPub:          spec.issuerPubHex,
		TruthNote:          reasoning.TruthNote,
	}
	if s.port != nil {
		if n := core.NormalizeNetwork(s.port.Network()); n == "main" || n == "testnet" {
			rcpt.Network = n
		}
	}
	if spec.verdict == core.VerdictProven || (spec.verdict == core.VerdictDenied && spec.step != nil) {
		rcpt.GroundingTier = "formal"
	}
	signDig, err := reasoning.ReceiptSignDigest(rcpt)
	if err != nil {
		return reasoning.Receipt{}, "", err
	}
	sig, err := s.port.SignDigest(ctx, signDig)
	if err != nil {
		return reasoning.Receipt{}, "", fmt.Errorf("memory: sign adjudication receipt: %w", err)
	}
	rcpt.IssuerSig = hex.EncodeToString(sig)
	h, err := reasoning.ReceiptHash(rcpt)
	if err != nil {
		return reasoning.Receipt{}, "", err
	}
	tok, err := reasoning.ReceiptToken(h)
	if err != nil {
		return reasoning.Receipt{}, "", err
	}
	return rcpt, tok, nil
}

type adjBundleBuildInput struct {
	shard            string
	verdict          core.AdjudicationVerdict
	rcpt             reasoning.Receipt
	rcptToken        string
	evalRes          *KeylessEvalResult
	finalStep        *reasoning.DerivationStep
	transition       core.AdjudicationTransition
	chain            []core.AdjudicationTransition
	polProof         *policy.PolicyDAGProof
	polPrincipal     *policy.Principal
	polRoot          string
	ctxAttrs         map[string]string
	provenAssertions []core.CanonicalAssertion
	compiled         *render.CompiledOutput
	kr               *lattice.KeyRing
	manifests        map[string]*lattice.Manifest
}

func (s *Service) buildAdjudicationAuditBundle(ctx context.Context, in adjBundleBuildInput) (*verifycore.AuditBundle, error) {
	cites := make(map[string]verifycore.AuditFragmentEvidence)
	for _, ref := range in.rcpt.FragmentRefs {
		if ref.Seq <= 0 {
			continue
		}
		ev, err := s.buildKeyRingCitationEvidence(ctx, ref, in.kr, in.manifests)
		if err != nil {
			return nil, err
		}
		cites[fmt.Sprintf("%s#%d", ref.Shard, ref.Seq)] = ev
	}

	var tierIncs []core.ABoxTierInclusionProof
	for _, tier := range in.evalRes.ABoxIndex.TierOrder {
		if inc, err := in.evalRes.ABoxIndex.ProveTierInclusion(tier); err == nil && inc != nil {
			tierIncs = append(tierIncs, *inc)
		}
	}
	var tierRuleProofs []reasoning.TierRulesProof
	for _, tier := range in.evalRes.RulesDAG.TierOrder {
		if tp, err := in.evalRes.RulesDAG.ProveTierCompleteness(tier); err == nil && tp != nil {
			tierRuleProofs = append(tierRuleProofs, *tp)
		}
	}
	nonMem, noNewer, partitions := buildNegationABoxProofs(in.finalStep, in.evalRes.ABoxIndex)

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
		for k, ev := range cites {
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
	}
	if len(polProofs) == 0 {
		polProofs = nil
	}
	attestOnly := in.verdict == core.VerdictUnprovable
	honesty := ""
	if attestOnly {
		honesty = verifycore.UnprovableAttestationHonestyNote
	}

	var revProofs []verifycore.AuditRevocationProof
	if strings.TrimSpace(in.rcpt.IssuerPub) != "" {
		revProofs = append(revProofs, s.buildAuditNonRevocationProof(in.rcpt.IssuerPub, in.shard))
	}

	b := verifycore.AuditBundle{
		Version:                  1,
		ReceiptToken:             in.rcptToken,
		Receipt:                  in.rcpt,
		Citations:                cites,
		PolicyDAGRoot:            in.polRoot,
		PolicyPrincipal:          polPrinc,
		PolicyDAGProofs:          polProofs,
		RevocationProofs:         revProofs,
		ABoxRoot:                 in.evalRes.ABoxIndex.TopRootHex(),
		ABoxTierInclusions:       tierIncs,
		ABoxNonMembershipProofs:  nonMem,
		ABoxNoNewerEpochProofs:   noNewer,
		PredicatePartitionProofs: partitions,
		RulesRoot:                in.evalRes.RulesDAG.RootHex(),
		TierRulesProofs:          tierRuleProofs,
		Adjudication:             &in.transition,
		AdjudicationChain:        in.chain,
		ProvenAssertions:         in.provenAssertions,
		CompiledOutput:           in.compiled,
		AttestationOnly:          attestOnly,
		HonestyNote:              honesty,
		TruthNote:                reasoning.TruthNote,
	}
	bh, err := verifycore.ComputeAuditBundleHash(b)
	if err != nil {
		return nil, err
	}
	b.BundleHash = bh
	return &b, nil
}

func (s *Service) buildKeyRingCitationEvidence(
	ctx context.Context,
	ref reasoning.FragmentRef,
	kr *lattice.KeyRing,
	manifests map[string]*lattice.Manifest,
) (verifycore.AuditFragmentEvidence, error) {
	rec, err := s.db.GetFragment(ref.Shard, ref.Seq)
	if err != nil {
		return verifycore.AuditFragmentEvidence{}, fmt.Errorf("memory: load cited fragment %s#%d: %w", ref.Shard, ref.Seq, err)
	}
	sealed, ok := fragmentRecordToSealedLawBook(rec)
	if !ok {
		return verifycore.AuditFragmentEvidence{}, fmt.Errorf("memory: cited fragment %s#%d unreadable", ref.Shard, ref.Seq)
	}
	plain, unlocked, err := openSealedLawBookRecord(sealed, kr, manifests)
	if err != nil || !unlocked {
		return verifycore.AuditFragmentEvidence{}, fmt.Errorf("memory: KeyRing cannot disclose cited fragment %s#%d", ref.Shard, ref.Seq)
	}
	ev := verifycore.AuditFragmentEvidence{
		Shard:            rec.Shard,
		Seq:              rec.Seq,
		RecordClass:      rec.RecordClass,
		Level:            rec.Level,
		Class:            rec.Class,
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
	nonMem   []core.ABoxNonMembershipProof
	noNewer  []core.ABoxNoNewerEpochProof
	parts    []core.PredicatePartitionProof
	seenPart map[string]bool
}

func (c *negProofCollector) addEpochRangeProofs(tIdx *core.TierABoxIndex, args []string) bool {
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

func (c *negProofCollector) addForTier(tier int, tIdx *core.TierABoxIndex, pred string, args []string) {
	if pred == "has_newer_revision" && c.addEpochRangeProofs(tIdx, args) {
		return
	}
	orderKey := core.BuildABoxOrderKey(pred, args...)
	if nm, err := tIdx.ProveNonMembership(orderKey); err == nil && nm != nil {
		c.nonMem = append(c.nonMem, *nm)
	}
	pk := fmt.Sprintf("%d:%s", tier, pred)
	if !c.seenPart[pk] {
		c.seenPart[pk] = true
		if pp, err := tIdx.ProvePredicatePartition(pred); err == nil && pp != nil {
			c.parts = append(c.parts, *pp)
		}
	}
}

func buildNegationABoxProofs(
	step *reasoning.DerivationStep,
	abox *core.ShardABoxIndex,
) ([]core.ABoxNonMembershipProof, []core.ABoxNoNewerEpochProof, []core.PredicatePartitionProof) {
	if step == nil || abox == nil {
		return nil, nil, nil
	}
	var negAtoms []string
	collectNegatedAtomsStep(step, &negAtoms)
	if len(negAtoms) == 0 {
		return nil, nil, nil
	}
	col := &negProofCollector{seenPart: make(map[string]bool)}
	for _, neg := range negAtoms {
		atom, ok := reasoning.ParseGroundFact(neg)
		if !ok {
			continue
		}
		args := make([]string, len(atom.Args))
		for i, a := range atom.Args {
			args[i] = a.String()
		}
		for _, tier := range abox.TierOrder {
			col.addForTier(tier, abox.Tiers[tier], atom.Predicate.Symbol, args)
		}
	}
	return col.nonMem, col.noNewer, col.parts
}

func collectNegatedAtomsStep(step *reasoning.DerivationStep, out *[]string) {
	if step == nil {
		return
	}
	for i := range step.Premises {
		p := &step.Premises[i]
		if p.Negated {
			*out = append(*out, p.Atom)
		}
		if p.Step != nil {
			collectNegatedAtomsStep(p.Step, out)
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

func collectUnlockedProvenAssertions(
	factRecs []SealedLawBookRecord,
	kr *lattice.KeyRing,
	manifests map[string]*lattice.Manifest,
	step *reasoning.DerivationStep,
) []core.CanonicalAssertion {
	if step == nil {
		return nil
	}
	citedSeqs := make(map[int64]bool)
	for _, ref := range collectCitedFactRefsFromStep(step) {
		citedSeqs[ref.Seq] = true
	}
	var out []core.CanonicalAssertion
	for _, rec := range factRecs {
		if !citedSeqs[rec.Seq] {
			continue
		}
		plain, ok, err := openSealedLawBookRecord(rec, kr, manifests)
		if err != nil || !ok {
			continue
		}
		var payload LawBookFactPayload
		if err := json.Unmarshal(plain, &payload); err == nil && len(payload.Assertions) > 0 {
			for _, a := range payload.Assertions {
				out = append(out, core.NormalizeAssertion(a))
			}
		}
	}
	return out
}
