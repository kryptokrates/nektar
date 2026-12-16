package memory

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/kryptokrates/nektar-core/contracts"
	"github.com/kryptokrates/nektar-core/core"
	"github.com/kryptokrates/nektar-core/ilangcore"
	"github.com/kryptokrates/nektar-core/lattice"
	"github.com/kryptokrates/nektar-core/store"
	"github.com/kryptokrates/nektar/internal/policy"
	"github.com/kryptokrates/nektar/internal/reasoning"
	"github.com/kryptokrates/nektar/internal/render"
	"github.com/kryptokrates/nektar/internal/verifycore"
)

// Sentinel errors for self-sovereign capability-credential enforcement ("Capability, Not Accounts").
var (
	ErrCredentialRequired = errors.New("ERR_CREDENTIAL_REQUIRED: non-operator adjudication requires an explicit signed KeyRing credential")
	ErrCredentialRevoked  = errors.New("ERR_CREDENTIAL_REVOKED: agent identity or Access Pass has been revoked")
)

// AdjudicateInput specifies a formal, zero-LLM Robot Judge adjudication request.
type AdjudicateInput struct {
	Shard                     string                   `json:"shard"`
	QueryAtom                 string                   `json:"queryAtom"`
	ProhibitionQueryAtom      string                   `json:"prohibitionQueryAtom,omitempty"`
	QueryFacts                []string                 `json:"queryFacts,omitempty"` // Ephemeral caller-supplied ground input facts (strictly input_*/req_*/case_*; zero persistence)
	KeyRing                   *lattice.KeyRing         `json:"keyRing,omitempty"`
	MaxTier                   *int                     `json:"maxTier,omitempty"` // Operator-only GGM tier ceiling (0..100); rejected fail-closed for delegated agents
	SimulatePassID            string                   `json:"simulatePassId,omitempty"`
	AtAnchor                  *int64                   `json:"atAnchor,omitempty"`
	PolicyPrincipal           *policy.Principal        `json:"policyPrincipal,omitempty"`
	PolicyAction              string                   `json:"policyAction,omitempty"`
	PolicyResource            *policy.Resource         `json:"policyResource,omitempty"`
	ContextAttrs              map[string]string        `json:"contextAttrs,omitempty"`
	ILangJudgeBlock           string                   `json:"ilangJudgeBlock,omitempty"`
	ILangVectorBPS            map[string]int64         `json:"ilangVectorBps,omitempty"`
	PresentationPlan          *render.PresentationPlan `json:"presentationPlan,omitempty"`
	Delegations               []reasoning.Delegation   `json:"delegations,omitempty"`
	ConsensusTimeMS           int64                    `json:"consensusTimeMs,omitempty"`
	MaxDisclosedTier          *int                     `json:"maxDisclosedTier,omitempty"`
	ExportBundle              *bool                    `json:"exportBundle,omitempty"`
	Anchor                    bool                     `json:"anchor,omitempty"`
	RequireExplicitKeyRing    bool                     `json:"-"` // server-enforced for non-operator callers
	AuthenticatedCallerPubHex string                   `json:"-"` // server-verified BRC-104 peer pubkey for holder-of-key binding
	ZeroRetention             bool                     `json:"-"` // server-enforced for external paid BRC-105 callers: detached Seq=0 verdict, zero plaintext SQLite persistence
	PaidTxID                  string                   `json:"-"` // server-attached BRC-105 payment txid for hash-only meter audit
	PaidSats                  uint64                   `json:"-"` // server-attached BRC-105 paid satoshis for hash-only meter audit
	skipILangEscalationHold   bool                     `json:"-"` // internal Check-1 re-entry bypass flag
	approvedEscalationID      string                   `json:"-"` // internal server-only escalation audit tag (never deserialized from JSON)
}

// AdjudicateResult is the deterministic output of the Robot Judge: strictly PROVEN, DENIED, or UNPROVABLE.
type AdjudicateResult struct {
	Verdict              core.AdjudicationVerdict    `json:"verdict"`
	QueryAtom            string                      `json:"queryAtom"`
	Shard                string                      `json:"shard"`
	ReceiptToken         string                      `json:"receiptToken"`
	VerifyURL            string                      `json:"verifyUrl,omitempty"`
	ReceiptVerifiedLocal bool                        `json:"receiptVerifiedLocal,omitempty"`
	AnchorStatus         string                      `json:"anchorStatus,omitempty"` // "amber" (local/unmined) | "green" (mined anchor)
	Finality             string                      `json:"finality,omitempty"`     // "local_signed" | "mempool_accepted" | "block_settled"
	DiagnosticHint       string                      `json:"diagnosticHint,omitempty"`
	ProofToken           string                      `json:"proofToken,omitempty"`      // self-contained offline HTTP header token (`nektarp1.*`)
	ProofTokenError   string                      `json:"proofTokenError,omitempty"` // explicit diagnostic if bundle exceeded 8 KiB header budget or failed encoding
	AttestationOnly   bool                        `json:"attestationOnly,omitempty"`
	HonestyNote       string                      `json:"honestyNote,omitempty"`
	TruthNote         string                      `json:"truthNote"`
	AtAnchor          int64                       `json:"atAnchor"`
	DerivedTier       int                         `json:"derivedTier"`
	PartiallyRedacted bool                        `json:"partiallyRedacted,omitempty"`
	Proof             *reasoning.DerivationStep   `json:"proof,omitempty"`
	DerivationDigest  string                      `json:"derivationDigest"`
	Transition        core.AdjudicationTransition `json:"transition"`
	ABoxRoot          string                      `json:"aboxRoot"`
	RulesRoot         string                      `json:"rulesRoot"`
	PolicyRoot        string                      `json:"policyRoot,omitempty"`
	ClearanceRoot     string                      `json:"clearanceRoot"`
	PolicyProof       *policy.PolicyDAGProof      `json:"policyProof,omitempty"`
	AuthzReceipt      *policy.DecisionReceipt     `json:"authzReceipt,omitempty"`
	CausalityTrail    []string                    `json:"causalityTrail,omitempty"`
	ProvenAssertions  []core.CanonicalAssertion   `json:"provenAssertions,omitempty"`
	CompiledOutput    *render.CompiledOutput      `json:"compiledOutput,omitempty"`
	ILangVerdict      *ilangcore.FV5Verdict       `json:"ilangVerdict,omitempty"`
	ILangForged       bool                        `json:"ilangForged,omitempty"`
	ILangEscalated    bool                        `json:"ilangEscalated,omitempty"`
	EscalationID      string                      `json:"escalationId,omitempty"`
	Failure           *core.FailurePresentation   `json:"failure,omitempty"`
	Receipt           reasoning.Receipt           `json:"receipt"`
	Bundle            *verifycore.AuditBundle     `json:"bundle,omitempty"`
}

// ListAdjudicationTransitions returns the shard's ordered v2 AdjudicationTransition audit ledger.
func (s *Service) ListAdjudicationTransitions(shard string) ([]core.AdjudicationTransition, error) {
	sh := strings.TrimSpace(shard)
	if sh == "" {
		sh = "default"
	}
	rows, err := s.db.ListAdjudicationTransitionRows(sh)
	if err == nil && len(rows) > 0 {
		out := make([]core.AdjudicationTransition, 0, len(rows))
		for _, r := range rows {
			var tr core.AdjudicationTransition
			if json.Unmarshal(r.BodyJSON, &tr) == nil {
				if r.AnchorBatchN >= 0 {
					tr.AnchorBatchN = r.AnchorBatchN
					tr.AnchorTxID = r.AnchorTxID
				}
				out = append(out, tr)
			}
		}
		return out, nil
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
	validatedQueryFacts, err := s.ValidateCallerQueryFactsForShard(shard, in.QueryFacts)
	if err != nil {
		return nil, err
	}

	// Step 0: Zero-trust server-side fixed-point iLang v5.0 f_v5(V) recomputation (Trap 1):
	//  - Strips ALL bare caller-supplied ContextAttrs["ilang_*"] keys unconditionally.
	//  - Clamps irreversible action dimensions (PAY, DEL, EXEC, AUTH, Top Doors) server-side BEFORE EvalFV5Fixed.
	var ilangVerdict *ilangcore.FV5Verdict
	var ilangForged bool
	clampCtx := ilangcore.ActionClampContext{
		PolicyAction:   in.PolicyAction,
		QueryPredicate: qAtom.Predicate.Symbol,
	}
	if len(in.ContextAttrs) > 0 {
		clampCtx.Verb = in.ContextAttrs["ilang_verb"]
		clampCtx.ToolClass = in.ContextAttrs["gate_tool_class"]
		clampCtx.Target = in.ContextAttrs["gate_target"]
		clampCtx.DoorKind = in.ContextAttrs["door_kind"]
		clampCtx.TopDoor = strings.EqualFold(in.ContextAttrs["top_door"], "true")
	}
	in.ContextAttrs, ilangVerdict, ilangForged = ilangcore.AttachZeroTrustJudgeAttrsWithAction(
		in.ContextAttrs, in.ILangJudgeBlock, in.ILangVectorBPS, clampCtx,
	)
	if in.approvedEscalationID != "" {
		if in.ContextAttrs == nil {
			in.ContextAttrs = make(map[string]string, 1)
		}
		in.ContextAttrs["ilang_operator_approved"] = in.approvedEscalationID
	}
	effectiveILangMode := ""
	if len(in.ContextAttrs) > 0 {
		effectiveILangMode = ilangcore.NormalizeMode(in.ContextAttrs["ilang_mode"])
	}

	kr, issuerPubHex, err := s.resolveAdjudicationKeyRing(ctx, shard, in)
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

	// Step A: Always-on PolicyDAG gate check (with full v2 ForbidRulesRoot + ContextAttrs).
	polPrinc, polAction, polRes, polDenied, polProof, polRoot, err := s.evaluateAdjudicationPolicy(in, shard, kr)
	if err != nil {
		return nil, err
	}

	// Step B+C: Timeless Compiled Shard Snapshot Cache (strictly KeyRing-verified before lookup) +
	// single-pass multi-goal Mangle fixed-point evaluation for query + prohibitions!
	snap, err := s.getOrCompileShardSnapshot(ctx, shard, maxSeq, pinnedSMTRoot, kr, issuerPubHex, nowUnix, validSignerFn)
	if err != nil {
		return nil, err
	}
	factRecs := snap.FactRecords
	evalRuleRecs := snap.EvalRuleRecords
	manifests := snap.Manifests

	extraFacts := append(append([]string(nil), clk.facts...), validatedQueryFacts...)
	spOut, err := EvaluateCompiledSnapshotSinglePass(snap, extraFacts, normQuery, in.ProhibitionQueryAtom, polDenied)
	if err != nil {
		return nil, err
	}
	evalRes := spOut.EvalRes
	verdict := spOut.Verdict
	finalStep := spOut.FinalStep
	derivDigest := spOut.DerivationDigest
	if verdict == core.VerdictProven {
		if citeDenied := s.checkCitedFragmentsPolicyDenied(shard, finalStep, polPrinc, in.ContextAttrs); citeDenied {
			verdict = core.VerdictDenied
			finalStep = nil
			derivDigest = strings.Repeat("0", 64)
			polDenied = true
			polProof = nil
		}
	}

	// Step D: Native iLang v5.0 mode enforcement (Decision 1 Option A):
	//  - M7 / M8 (or forged ::JUDGE clamped to M8) -> immediate L0 DENIED (never escalates).
	//  - M3 / M5 / M6 when Mangle otherwise derived PROVEN -> Attended ESCALATE hold queue
	//    (degrading fail-closed to DENIED when NEKTAR_UNATTENDED=1), unless an approved single-use waiver matches.
	var ilangEscalated bool
	var ilangEscID string
	var ilangFailure *core.FailurePresentation
	if ilangcore.RequiresHardStop(effectiveILangMode) {
		verdict = core.VerdictDenied
		finalStep = nil
		derivDigest = strings.Repeat("0", 64)
		polDenied = true
		polProof = nil
		reason := fmt.Sprintf("iLang v5.0 mode %s enforced immediate L0 Hard Stop.", effectiveILangMode)
		if ilangForged {
			reason = "Forged or mismatched iLang ::JUDGE{v5.0} block detected — clamped fail-closed to M8 Hard Stop."
		}
		fail := core.NewPolicyBlockedFailure("ERR_ILANG_HARD_STOP", "ilang-fv5-l0", "Blocked by iLang Survival Gate ("+effectiveILangMode+")", reason)
		ilangFailure = &fail
	} else if verdict == core.VerdictProven && !in.skipILangEscalationHold && ilangcore.RequiresAttendedEscalation(effectiveILangMode) {
		actorPub := strings.ToLower(strings.TrimSpace(kr.Scope.PrincipalPubHex))
		effSMTRoot := pinnedSMTRoot
		if effSMTRoot == "" {
			effSMTRoot = s.RevocationSMTRoot()
		}
		rulesRootHex := evalRes.RulesDAG.RootHex()
		if _, approved := s.consumeApprovedILangJudgeGrant(shard, actorPub, normQuery, polRoot, rulesRootHex, effSMTRoot, nowUnix); !approved {
			verdict = core.VerdictDenied
			finalStep = nil
			derivDigest = strings.Repeat("0", 64)
			polDenied = true
			polProof = nil
			reason := fmt.Sprintf("iLang v5.0 mode %s requires human confirmation before issuing a PROVEN receipt.", effectiveILangMode)
			if ilangVerdict != nil && ilangVerdict.Reason != "" {
				reason = fmt.Sprintf("iLang %s (%s): human confirmation required before issuing a PROVEN receipt.", effectiveILangMode, ilangVerdict.Reason)
			}
			if s.unattendedMode {
				fail := core.NewPolicyBlockedFailure("ERR_ILANG_UNATTENDED_DENIED", "ilang-fv5-escalate", "Blocked — Unattended Mode Rejects "+effectiveILangMode, reason)
				ilangFailure = &fail
			} else {
				escRec, escErr := s.holdOrReuseILangJudgeEscalation(ilangJudgeEscalationPayload{
					Shard:                shard,
					QueryAtom:            normQuery,
					ProhibitionQueryAtom: in.ProhibitionQueryAtom,
					ActorPubHex:          actorPub,
					ClearanceRoot:        kr.ClearanceRoot,
					RulesRoot:            rulesRootHex,
					PolicyRoot:           polRoot,
					RevocationSMTRoot:    effSMTRoot,
					Mode:                 effectiveILangMode,
					Reason:               reason,
					ContextAttrs:         in.ContextAttrs,
				})
				fail := core.NewPolicyBlockedFailure("ERR_ILANG_ESCALATE_HOLD", "ilang-fv5-escalate", "Held for Operator Confirmation ("+effectiveILangMode+")", reason)
				if escErr == nil && escRec != nil {
					ilangEscalated = true
					ilangEscID = escRec.ID
					fail.EscalationID = escRec.ID
				}
				ilangFailure = &fail
			}
		}
	}

	derivedTier := computeAdjudicationDerivedTier(factRecs, evalRuleRecs, finalStep)
	authzRcpt := s.mintSignedAuthzDecisionReceipt(ctx, polPrinc, polAction, polRes, !polDenied)
	s.logAccessEvent(ctx, "adjudicate", shard, 0, polPrinc, verdict != core.VerdictDenied)

	res, err := s.finalizeAdjudicationResult(ctx, adjFinalizeInput{
		in:            in,
		shard:         shard,
		normQuery:     normQuery,
		atAnchor:      atAnchor,
		pinnedSMTRoot: pinnedSMTRoot,
		clk:           clk,
		issuerPubHex:  issuerPubHex,
		kr:            kr,
		manifests:     manifests,
		factRecs:      factRecs,
		evalRes:       evalRes,
		verdict:       verdict,
		derivedTier:   derivedTier,
		finalStep:     finalStep,
		derivDigest:   derivDigest,
		polPrinc:      polPrinc,
		polProof:      polProof,
		polRoot:       polRoot,
		authzRcpt:     authzRcpt,
	})
	if err != nil {
		return nil, err
	}
	res.ILangVerdict = ilangVerdict
	res.ILangForged = ilangForged
	res.ILangEscalated = ilangEscalated
	res.EscalationID = ilangEscID
	res.Failure = ilangFailure
	return res, nil
}

type adjConsensusClock struct {
	timeMS    int64
	height    int64
	headerHex string
	facts     []string
}

type adjFinalizeInput struct {
	in            AdjudicateInput
	shard         string
	normQuery     string
	atAnchor      int64
	pinnedSMTRoot string
	clk           adjConsensusClock
	issuerPubHex  string
	kr            *lattice.KeyRing
	manifests     map[string]*lattice.Manifest
	factRecs      []SealedLawBookRecord
	evalRes       *KeylessEvalResult
	verdict       core.AdjudicationVerdict
	derivedTier   int
	finalStep     *reasoning.DerivationStep
	derivDigest   string
	polPrinc      policy.Principal
	polProof      *policy.PolicyDAGProof
	polRoot       string
	authzRcpt     *policy.DecisionReceipt
}

func (s *Service) finalizeAdjudicationResult(ctx context.Context, f adjFinalizeInput) (*AdjudicateResult, error) {
	provenAssertions := collectUnlockedProvenAssertions(f.factRecs, f.kr, f.manifests, f.finalStep, f.in.MaxDisclosedTier)
	redactDeriv := f.in.MaxDisclosedTier != nil && f.derivedTier > *f.in.MaxDisclosedTier && f.finalStep != nil
	if f.verdict == core.VerdictProven && len(provenAssertions) == 0 && f.finalStep != nil && f.in.PresentationPlan != nil && !redactDeriv {
		if lifted, okLift := render.GroundAtomToAssertion(f.finalStep.DerivedAtom, f.shard); okLift {
			provenAssertions = []core.CanonicalAssertion{lifted}
		}
	}
	var compiled *render.CompiledOutput
	if f.verdict == core.VerdictProven && len(provenAssertions) > 0 && !redactDeriv {
		out := render.CompilePresentation(provenAssertions, f.in.PresentationPlan, nil, f.clk.timeMS)
		if f.finalStep != nil {
			if outDAG, dErr := render.BuildOutputDAG(f.finalStep, f.derivDigest); dErr == nil && outDAG != nil {
				out.OutputDAG = outDAG
				out.OutputDigest = render.ComputeCompiledOutputDigest(out)
				_ = render.SignOutputDAG(out.OutputDAG, out.OutputDigest, f.issuerPubHex, func(digest32 []byte) ([]byte, error) {
					return s.port.SignDigest(ctx, digest32)
				})
			}
		}
		compiled = &out
	}

	inputDigest, err := core.ComputeAdjudicationInputDigest(f.normQuery, f.atAnchor, f.in.ContextAttrs)
	if err != nil {
		return nil, err
	}
	outputDigest := computeAdjudicationOutputDigest(f.verdict, f.normQuery, f.derivDigest, compiled)
	revSMTRoot := f.pinnedSMTRoot
	if revSMTRoot == "" {
		revSMTRoot = s.RevocationSMTRoot()
	}
	actorPub := strings.ToLower(strings.TrimSpace(f.kr.Scope.PrincipalPubHex))
	baseTr := core.AdjudicationTransition{
		Shard:             f.shard,
		QueryAtom:         f.normQuery,
		AtAnchor:          f.atAnchor,
		InputDigest:       inputDigest,
		ABoxRoot:          f.evalRes.ABoxIndex.TopRootHex(),
		RulesRoot:         f.evalRes.RulesDAG.RootHex(),
		PolicyRoot:        f.polRoot,
		ClearanceRoot:     f.kr.ClearanceRoot,
		ActorPubHex:       actorPub,
		RevocationSMTRoot: revSMTRoot,
		DerivedTier:       f.derivedTier,
		Verdict:           f.verdict,
		DerivationDigest:  f.derivDigest,
		OutputDigest:      outputDigest,
		TimestampMS:       time.Now().UnixMilli(),
	}
	var tr core.AdjudicationTransition
	var chainSnapshot []core.AdjudicationTransition
	if f.in.ZeroRetention {
		// Stateless Zero-Retention Paid Mode (Track 5): sign a Detached (Seq=0, PreStateRoot=64x0)
		// transition strictly in RAM with unique UUIDv7 ID so Provider persists ZERO plaintext buyer
		// PII and never forks its stateful adjudication_chain.
		baseTr.Seq = 0
		baseTr.Detached = true
		baseTr.PreStateRoot = strings.Repeat("0", 64)
		tr, err = core.FinalizeAdjudicationTransition(baseTr, f.issuerPubHex, func(digest32 []byte) ([]byte, error) {
			return s.port.SignDigest(ctx, digest32)
		})
		if err != nil {
			return nil, fmt.Errorf("memory: finalize detached adjudication transition: %w", err)
		}
		s.recordPaidMeterAudit(f.shard, f.normQuery, f.in.QueryFacts, tr, f.in.PaidTxID, f.in.PaidSats)
	} else {
		tr, chainSnapshot, err = s.appendAdjudicationTransition(ctx, f.shard, baseTr, f.issuerPubHex)
		if err != nil {
			return nil, err
		}
	}

	var anchoredMeta *core.BatchAnchorMeta
	var anchoredBEEF []byte
	if f.in.Anchor && !f.in.ZeroRetention {
		if batch, aErr := s.AnchorShard(ctx, f.shard); aErr == nil && batch != nil {
			tr.AnchorBatchN = batch.N
			tr.AnchorTxID = batch.TxID
			if len(chainSnapshot) > 0 {
				chainSnapshot[len(chainSnapshot)-1] = tr
			}
			var meta core.BatchAnchorMeta
			if json.Unmarshal(batch.BatchMetaJSON, &meta) == nil && len(batch.Beef) > 0 {
				anchoredMeta = &meta
				anchoredBEEF = batch.Beef
				if f.clk.headerHex == "" && meta.BlockHeaderHex != "" {
					f.clk.headerHex = meta.BlockHeaderHex
				}
			}
		}
	}

	if !f.in.ZeroRetention && s.HasAuditPublisher() {
		_ = s.EnqueueAuditEvent(ctx, tr)
	}
	sealDom := resolveBundleSealDomain(f.kr, f.shard)
	var sealedDerivs *lattice.SealedEnvelope
	if redactDeriv && s.lattice != nil {
		rawSteps, mErr := core.CanonicalJSON([]reasoning.DerivationStep{*f.finalStep})
		if mErr != nil {
			return nil, mErr
		}
		var cid [32]byte
		copy(cid[:], core.SHA256(rawSteps))
		env, k, sErr := s.lattice.SealFragmentGGM(ctx, lattice.GGMSealInput{
			Shard:     f.shard,
			Level:     f.derivedTier,
			Domain:    sealDom,
			ContentID: cid,
			Plaintext: rawSteps,
		})
		core.Zero32Array(&k)
		if sErr != nil {
			return nil, fmt.Errorf("memory: seal higher-tier derivation tree: %w", sErr)
		}
		sealedDerivs = env
	}

	rcpt, rcptToken, err := s.buildSignedAdjudicationReceipt(ctx, adjReceiptSpec{
		queryAtom:     f.normQuery,
		verdict:       f.verdict,
		step:          f.finalStep,
		redactDeriv:   redactDeriv,
		rulesRoot:     f.evalRes.RulesDAG.RootHex(),
		polRoot:       f.polRoot,
		issuerPubHex:  f.issuerPubHex,
		delegations:   f.in.Delegations,
		zeroRetention: f.in.ZeroRetention,
	})
	if err != nil {
		return nil, err
	}
	causalityTrail := s.buildAdjudicationCausalityTrail(f.shard, f.finalStep, f.in.Delegations, tr)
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
			anchoredMeta:     anchoredMeta,
			anchoredBEEF:     anchoredBEEF,
			clk:              f.clk,
			polProof:         f.polProof,
			polPrincipal:     &f.polPrinc,
			polRoot:          f.polRoot,
			authzRcpt:        f.authzRcpt,
			derivedTier:      f.derivedTier,
			maxDisclosedTier: f.in.MaxDisclosedTier,
			sealedDerivs:     sealedDerivs,
			causalityTrail:   causalityTrail,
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

	partiallyRedacted := bundle != nil && bundle.PartiallyRedacted
	attestOnly := f.verdict == core.VerdictUnprovable || partiallyRedacted
	honesty := ""
	if f.verdict == core.VerdictUnprovable {
		honesty = verifycore.UnprovableAttestationHonestyNote
	} else if partiallyRedacted {
		honesty = verifycore.PartiallyRedactedAttestationHonestyNote
	}
	var visibleStep *reasoning.DerivationStep
	if !redactDeriv {
		visibleStep = f.finalStep
	}
	proofToken := ""
	proofTokenErr := ""
	if bundle != nil && f.verdict == core.VerdictProven && !partiallyRedacted {
		if pt, ptErr := verifycore.EncodeProofHeaderToken(bundle); ptErr == nil {
			proofToken = pt
		} else {
			proofTokenErr = ptErr.Error()
		}
	}
	verifyURL := ""
	if rcptToken != "" {
		verifyURL = FormatVerifyURL("https://nektar.run/verify#", rcptToken)
	}
	anchorStatus := "amber"
	finality := "local_signed"
	if tr.AnchorTxID != "" {
		finality = "mempool_accepted"
		if anchoredMeta != nil && anchoredMeta.BlockHeaderHex != "" {
			anchorStatus = "green"
			finality = "block_settled"
		}
	}
	diagHint := ""
	if f.verdict == core.VerdictUnprovable && f.in.KeyRing != nil && f.evalRes != nil && f.evalRes.UnlockedFactCount == 0 && len(f.factRecs) > 0 {
		diagHint = fmt.Sprintf("explicit keyRing unlocked 0 of %d facts in ledger %q; verify shard, epoch range, allowedTiers, and allowedDomains (default domain is %q)", len(f.factRecs), f.shard, lattice.DefaultDomain)
	}
	return &AdjudicateResult{
		Verdict:              f.verdict,
		QueryAtom:            f.normQuery,
		Shard:                f.shard,
		AtAnchor:             f.atAnchor,
		DerivedTier:          f.derivedTier,
		PartiallyRedacted:    partiallyRedacted,
		Proof:                visibleStep,
		DerivationDigest:     f.derivDigest,
		Transition:           tr,
		ABoxRoot:             f.evalRes.ABoxIndex.TopRootHex(),
		RulesRoot:            f.evalRes.RulesDAG.RootHex(),
		PolicyRoot:           f.polRoot,
		ClearanceRoot:        f.kr.ClearanceRoot,
		PolicyProof:          f.polProof,
		AuthzReceipt:         f.authzRcpt,
		CausalityTrail:       causalityTrail,
		ProvenAssertions:     provenAssertions,
		CompiledOutput:       compiled,
		ReceiptToken:         rcptToken,
		VerifyURL:            verifyURL,
		ReceiptVerifiedLocal: rcptToken != "",
		AnchorStatus:         anchorStatus,
		Finality:             finality,
		DiagnosticHint:       diagHint,
		ProofToken:           proofToken,
		ProofTokenError:      proofTokenErr,
		Receipt:              rcpt,
		Bundle:               bundle,
		AttestationOnly:      attestOnly,
		HonestyNote:          honesty,
		TruthNote:            reasoning.TruthNote,
	}, nil
}

// VerifyActiveKeyRingForCaller cryptographically verifies that `kr` is signed by this node's
// issuer key, is unexpired, matches `authenticatedCallerPub` when non-empty (holder-of-key),
// and has not been revoked (neither issuer, holder pubkey, nor clearance root) in the §19 SMT.
func (s *Service) VerifyActiveKeyRingForCaller(ctx context.Context, kr *lattice.KeyRing, authenticatedCallerPub string) error {
	if kr == nil {
		return ErrCredentialRequired
	}
	signPub, err := s.port.SigningPubKey(ctx)
	if err != nil {
		return fmt.Errorf("memory: signing pubkey unavailable: %w", err)
	}
	issuerPubHex := hex.EncodeToString(signPub.Compressed())
	nowUnix := time.Now().Unix()
	if err := lattice.VerifyKeyRingSignatureAt(kr, issuerPubHex, nowUnix); err != nil {
		return fmt.Errorf("memory: invalid KeyRing: %w", err)
	}
	if callerPub := strings.ToLower(strings.TrimSpace(authenticatedCallerPub)); callerPub != "" {
		holderPub := strings.ToLower(strings.TrimSpace(kr.Scope.PrincipalPubHex))
		if holderPub == "" || !strings.EqualFold(holderPub, callerPub) {
			return fmt.Errorf("%w (caller=%s, credential=%s)", ErrHolderMismatch, callerPub, holderPub)
		}
	}
	if !s.IsKeyValidAt(kr.IssuerPubHex, kr.Scope.IssuedAt) {
		return fmt.Errorf("%w: issuer %s", ErrCredentialRevoked, kr.IssuerPubHex)
	}
	if holder := strings.ToLower(strings.TrimSpace(kr.Scope.PrincipalPubHex)); holder != "" && !strings.EqualFold(holder, kr.IssuerPubHex) {
		if !s.IsKeyValidAt(holder, nowUnix) {
			return fmt.Errorf("%w: holder %s", ErrCredentialRevoked, holder)
		}
	}
	if cr := strings.ToLower(strings.TrimSpace(kr.ClearanceRoot)); cr != "" {
		if !s.IsKeyValidAt("clearance:"+cr, nowUnix) {
			return fmt.Errorf("%w: clearance %s", ErrCredentialRevoked, cr)
		}
	}
	return nil
}

func (s *Service) resolveAdjudicationKeyRing(ctx context.Context, shard string, in AdjudicateInput) (*lattice.KeyRing, string, error) {
	if in.RequireExplicitKeyRing {
		if in.KeyRing == nil {
			if in.MaxTier != nil {
				return nil, "", fmt.Errorf("%w (maxTier shortcut is restricted to local operator sessions)", ErrCredentialRequired)
			}
			return nil, "", ErrCredentialRequired
		}
		signPub, err := s.port.SigningPubKey(ctx)
		if err != nil {
			return nil, "", fmt.Errorf("memory: signing pubkey unavailable: %w", err)
		}
		issuerPubHex := hex.EncodeToString(signPub.Compressed())
		if callerPub := strings.ToLower(strings.TrimSpace(in.AuthenticatedCallerPubHex)); callerPub != "" {
			holderPub := strings.ToLower(strings.TrimSpace(in.KeyRing.Scope.PrincipalPubHex))
			if holderPub == "" || !strings.EqualFold(holderPub, callerPub) {
				return nil, "", fmt.Errorf("%w (caller=%s, credential=%s)", ErrHolderMismatch, callerPub, holderPub)
			}
		}
		return in.KeyRing, issuerPubHex, nil
	}
	if in.KeyRing != nil {
		signPub, err := s.port.SigningPubKey(ctx)
		if err != nil {
			return nil, "", fmt.Errorf("memory: signing pubkey unavailable: %w", err)
		}
		return in.KeyRing, hex.EncodeToString(signPub.Compressed()), nil
	}
	if passID := strings.TrimSpace(in.SimulatePassID); passID != "" {
		signPub, err := s.port.SigningPubKey(ctx)
		if err != nil {
			return nil, "", fmt.Errorf("memory: signing pubkey unavailable: %w", err)
		}
		simKR, simErr := s.DerivePreviewKeyRingForPass(ctx, shard, passID)
		if simErr != nil {
			return nil, "", simErr
		}
		return simKR, hex.EncodeToString(signPub.Compressed()), nil
	}
	return s.getOrIssueOwnerKeyRing(ctx, shard, in.MaxTier)
}

func (s *Service) resolveAdjudicationAnchorWindow(shard string, atAnchor *int64) (int64, int64, string, error) {
	if atAnchor == nil || *atAnchor < 0 {
		return -1, 0, "", nil
	}
	anc, err := s.db.GetAnchor(shard, *atAnchor)
	if err != nil {
		return 0, 0, "", fmt.Errorf("memory: historical anchor %s#%d not found: %w", shard, *atAnchor, err)
	}
	var pinnedSMT string
	if len(anc.BatchMetaJSON) > 0 {
		var meta store.BatchAnchorMeta
		if json.Unmarshal(anc.BatchMetaJSON, &meta) == nil {
			pinnedSMT = meta.RevocationSMTRoot
		}
	}
	recs, err := s.db.ListFragments(shard)
	if err != nil {
		return 0, 0, "", err
	}
	var maxSeq int64
	for _, r := range recs {
		if r.BatchN >= 0 && r.BatchN <= anc.N && r.Seq > maxSeq {
			maxSeq = r.Seq
		}
	}
	return anc.N, maxSeq, pinnedSMT, nil
}

// resolveAdjudicationConsensusClock derives Paper §12 consensus_time / consensus_height strictly from
// SPV-settled BSV block headers (`HeaderTimeUnix * 1000`, enforcing `MedianTimePast * 1000` as a monotonic floor)
// when anchored batches exist, falling back to explicitMS only for unanchored draft evaluations.
func (s *Service) resolveAdjudicationConsensusClock(shard string, atAnchor int64, explicitMS int64) adjConsensusClock {
	var tsMS, height int64
	var hdrHex string
	if anchors, err := s.db.ListAnchors(shard); err == nil && len(anchors) > 0 {
		var mtpFloorSec int64
		for _, a := range anchors {
			if atAnchor >= 0 && a.N > atAnchor {
				break
			}
			if a.BlockHeight > 0 {
				height = a.BlockHeight
			}
			if len(a.BatchMetaJSON) > 0 {
				var meta store.BatchAnchorMeta
				if json.Unmarshal(a.BatchMetaJSON, &meta) == nil {
					if meta.MedianTimePast > mtpFloorSec {
						mtpFloorSec = meta.MedianTimePast
					}
					if meta.HeaderTimeUnix > 0 {
						sec := max(meta.HeaderTimeUnix, mtpFloorSec)
						tsMS = sec * 1000
						if meta.BlockHeaderHex != "" && sec == meta.HeaderTimeUnix {
							hdrHex = meta.BlockHeaderHex
						} else {
							hdrHex = ""
						}
					}
				}
			}
			if tsMS <= 0 && a.CreatedAt > 0 {
				tsMS = a.CreatedAt * 1000
			}
		}
	}
	if explicitMS > 0 && hdrHex == "" {
		tsMS = explicitMS
	}
	var out []string
	if tsMS > 0 {
		out = append(out, fmt.Sprintf("consensus_clock_ms(%d)", tsMS))
	}
	if height > 0 {
		out = append(out, fmt.Sprintf("consensus_tip_height(%d)", height))
	}
	return adjConsensusClock{
		timeMS:    tsMS,
		height:    height,
		headerHex: hdrHex,
		facts:     out,
	}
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

func (s *Service) evaluateAdjudicationPolicy(
	in AdjudicateInput,
	shard string,
	kr *lattice.KeyRing,
) (princ policy.Principal, action string, res policy.Resource, denied bool, proof *policy.PolicyDAGProof, polRoot string, err error) {
	if in.PolicyPrincipal != nil {
		princ = *in.PolicyPrincipal
	} else {
		princ = principalFromKeyRing(kr, shard)
	}
	action = strings.TrimSpace(in.PolicyAction)
	if in.PolicyResource != nil {
		res = *in.PolicyResource
	} else {
		res = policy.Resource{
			Type:  "Fragment",
			ID:    shard,
			Level: 0,
			Shard: shard,
			Class: "lawbook",
		}
	}
	dag := s.PolicyDAG()
	if dag == nil {
		if action == "" {
			action = "read"
		}
		return princ, action, res, false, nil, strings.Repeat("0", 64), nil
	}
	polRoot = dag.RootHex()
	explicitGate := action != "" || in.PolicyPrincipal != nil || in.PolicyResource != nil
	if action == "" {
		action = "read"
	}
	if !explicitGate && !dag.HasActionRule(action) {
		return princ, action, res, false, nil, polRoot, nil
	}
	pProof, allowed, err := dag.EvaluateAndProveWithContext(princ, action, res, in.ContextAttrs)
	if err != nil {
		return princ, action, res, false, nil, polRoot, err
	}
	return princ, action, res, !allowed, pProof, polRoot, nil
}

func (s *Service) checkCitedFragmentsPolicyDenied(
	shard string,
	step *reasoning.DerivationStep,
	princ policy.Principal,
	ctxAttrs map[string]string,
) bool {
	dag := s.PolicyDAG()
	if dag == nil || step == nil || !dag.HasActionRule("read") {
		return false
	}
	for _, ref := range collectCitedFactRefsFromStep(step) {
		if ref.Seq <= 0 {
			continue
		}
		rec, err := s.db.GetFragment(ref.Shard, ref.Seq)
		if err != nil {
			continue
		}
		res := policy.Resource{
			Type:  "Fragment",
			ID:    fmt.Sprintf("%s#%d", ref.Shard, ref.Seq),
			Level: int64(rec.Level),
			Shard: rec.Shard,
			Class: rec.Class,
		}
		if _, allowed, pErr := dag.EvaluateAndProveWithContext(princ, "read", res, ctxAttrs); pErr == nil && !allowed {
			return true
		}
	}
	_ = shard
	return false
}

func computeAdjudicationDerivedTier(
	factRecs []SealedLawBookRecord,
	ruleRecs []SealedLawBookRecord,
	step *reasoning.DerivationStep,
) int {
	if step == nil {
		return 0
	}
	factTierBySeq := make(map[int64]int, len(factRecs))
	for _, r := range factRecs {
		factTierBySeq[r.Seq] = r.Tier
	}
	ruleTierBySeq := make(map[int64]int, len(ruleRecs))
	for _, r := range ruleRecs {
		ruleTierBySeq[r.Seq] = r.Tier
	}
	maxTier := 0
	var walk func(st *reasoning.DerivationStep)
	walk = func(st *reasoning.DerivationStep) {
		if st == nil {
			return
		}
		if st.RuleRef != nil && st.RuleRef.Seq > 0 {
			if t := ruleTierBySeq[st.RuleRef.Seq]; t > maxTier {
				maxTier = t
			}
		}
		if st.Aggregation != nil {
			for _, row := range st.Aggregation.SortedBodyRows {
				for i := range row.Premises {
					rp := &row.Premises[i]
					if rp.FactRef != nil && rp.FactRef.Seq > 0 {
						if t := factTierBySeq[rp.FactRef.Seq]; t > maxTier {
							maxTier = t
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
				if t := factTierBySeq[p.FactRef.Seq]; t > maxTier {
					maxTier = t
				}
			}
			if p.Step != nil {
				walk(p.Step)
			}
		}
	}
	walk(step)
	return maxTier
}

func (s *Service) buildAdjudicationCausalityTrail(
	shard string,
	step *reasoning.DerivationStep,
	delegations []reasoning.Delegation,
	tr core.AdjudicationTransition,
) []string {
	var trail []string
	for _, d := range delegations {
		trail = append(trail, fmt.Sprintf("delegation:%s:%s", d.Delegator, d.Decision))
	}
	if step != nil {
		for _, ref := range collectCitedFactRefsFromStep(step) {
			if ref.Seq <= 0 {
				continue
			}
			for _, e := range s.loadFragmentRefines(ref.Shard, ref.Seq) {
				tSh := e.TargetShard
				if tSh == "" {
					tSh = ref.Shard
				}
				trail = append(trail, fmt.Sprintf("refines:%s#%d->%s#%d(%s)", ref.Shard, ref.Seq, tSh, e.TargetSeq, e.Kind))
			}
			trail = append(trail, fmt.Sprintf("premise:%s#%d", ref.Shard, ref.Seq))
		}
	}
	trail = append(trail, fmt.Sprintf("transition:%s#%d:%s", shard, tr.Seq, tr.PostStateRoot))
	return trail
}

// autoProhibitionCandidates deterministically derives matching Tier-0 prohibition query atoms
// when a caller omits ProhibitionQueryAtom on Adjudicate. Only rule heads explicitly present at
// Tier 0 (L0 prohibition monotonicity) with exact matching predicate arity are returned.
func autoProhibitionCandidates(queryAtom string, l0Rules []string) []string {
	if len(l0Rules) == 0 {
		return nil
	}
	qAtom, ok := reasoning.ParseGroundFact(queryAtom)
	if !ok {
		return nil
	}
	pred := qAtom.Predicate.Symbol
	arity := len(qAtom.Args)
	if pred == "" || strings.HasPrefix(pred, "forbid") {
		return nil
	}

	// Build exact arg list substring once from normalized queryAtom: "pred(a1, a2)" -> "(a1, a2)".
	norm := qAtom.String()
	openIdx := strings.IndexByte(norm, '(')
	if openIdx < 0 {
		return nil
	}
	argTail := norm[openIdx:]

	// Collect Tier-0 rule heads starting with "forbid" indexed by "pred/arity".
	l0Heads := make(map[string]bool)
	for _, ruleSrc := range l0Rules {
		for _, line := range strings.Split(ruleSrc, "\n") {
			trimmed := strings.TrimSpace(line)
			if trimmed == "" || strings.HasPrefix(trimmed, "#") || strings.HasPrefix(trimmed, "%") {
				continue
			}
			head := trimmed
			if cut := strings.Index(head, ":-"); cut >= 0 {
				head = strings.TrimSpace(head[:cut])
			} else {
				head = strings.TrimSuffix(head, ".")
			}
			pIdx := strings.IndexByte(head, '(')
			closeIdx := strings.LastIndexByte(head, ')')
			if pIdx <= 0 || closeIdx <= pIdx {
				continue
			}
			hPred := strings.TrimSpace(head[:pIdx])
			if !strings.HasPrefix(hPred, "forbid") {
				continue
			}
			argsBody := strings.TrimSpace(head[pIdx+1 : closeIdx])
			hArity := 0
			if argsBody != "" {
				hArity = countTopLevelCSVArgs(argsBody)
			}
			l0Heads[fmt.Sprintf("%s/%d", hPred, hArity)] = true
		}
	}
	if len(l0Heads) == 0 {
		return nil
	}

	candidatePreds := []string{"forbid_" + pred}
	for _, pfx := range []string{"allow_", "can_", "permit_"} {
		if strings.HasPrefix(pred, pfx) && len(pred) > len(pfx) {
			candidatePreds = append(candidatePreds, "forbid_"+pred[len(pfx):])
		}
	}
	candidatePreds = append(candidatePreds, "forbid")

	seen := make(map[string]bool, len(candidatePreds))
	out := make([]string, 0, len(candidatePreds))
	for _, cp := range candidatePreds {
		if seen[cp] {
			continue
		}
		seen[cp] = true
		if l0Heads[fmt.Sprintf("%s/%d", cp, arity)] {
			out = append(out, cp+argTail)
		}
	}
	return out
}

func countTopLevelCSVArgs(s string) int {
	depth := 0
	inQuote := false
	escaped := false
	count := 1
	for i := 0; i < len(s); i++ {
		ch := s[i]
		if escaped {
			escaped = false
			continue
		}
		if inQuote {
			if ch == '\\' {
				escaped = true
			} else if ch == '"' {
				inQuote = false
			}
			continue
		}
		switch ch {
		case '"':
			inQuote = true
		case '(', '[', '{':
			depth++
		case ')', ']', '}':
			if depth > 0 {
				depth--
			}
		case ',':
			if depth == 0 {
				count++
			}
		}
	}
	return count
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
	} else if evalRes != nil && len(evalRes.DecryptedRulesByTier[0]) > 0 {
		for _, autoPQ := range autoProhibitionCandidates(baseEvalIn.QueryAtom, evalRes.DecryptedRulesByTier[0]) {
			baseEvalIn.QueryAtom = autoPQ
			prohibRes, err := EvaluateLawBookWithKeyRing(baseEvalIn)
			if err == nil && prohibRes != nil && prohibRes.Entailed && prohibRes.Proof != nil {
				return core.VerdictDenied, prohibRes.Proof, prohibRes.DerivationDigest, nil
			}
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

	var finalized core.AdjudicationTransition
	_, err := s.db.AppendAdjudicationTransition(shard, func(nextSeq uint64, prevPostStateRoot string) (store.AdjudicationTransitionRow, error) {
		cand := tr
		cand.Seq = nextSeq
		if nextSeq == 1 || strings.TrimSpace(prevPostStateRoot) == "" {
			cand.PreStateRoot = strings.Repeat("0", 64)
		} else {
			cand.PreStateRoot = prevPostStateRoot
		}
		fin, fErr := core.FinalizeAdjudicationTransition(cand, issuerPubHex, func(digest32 []byte) ([]byte, error) {
			return s.port.SignDigest(ctx, digest32)
		})
		if fErr != nil {
			return store.AdjudicationTransitionRow{}, fErr
		}
		rawJSON, mErr := json.Marshal(fin)
		if mErr != nil {
			return store.AdjudicationTransitionRow{}, mErr
		}
		finalized = fin
		return store.AdjudicationTransitionRow{
			Shard:             shard,
			Seq:               fin.Seq,
			ID:                fin.ID,
			PostStateRoot:     fin.PostStateRoot,
			RevocationSMTRoot: fin.RevocationSMTRoot,
			BodyJSON:          rawJSON,
			CreatedAt:         fin.TimestampMS / 1000,
		}, nil
	})
	if err != nil {
		return core.AdjudicationTransition{}, nil, fmt.Errorf("memory: persist adjudication transition: %w", err)
	}
	chain, err := s.ListAdjudicationTransitions(shard)
	if err != nil {
		return core.AdjudicationTransition{}, nil, err
	}
	_ = s.db.SetJSON("adjudication_chain:"+shard, chain)
	return finalized, chain, nil
}

type adjReceiptSpec struct {
	queryAtom     string
	verdict       core.AdjudicationVerdict
	step          *reasoning.DerivationStep
	redactDeriv   bool
	rulesRoot     string
	polRoot       string
	issuerPubHex  string
	delegations   []reasoning.Delegation
	zeroRetention bool
}

// PaidMeterAuditRecord is the privacy-preserving hash-only metering record written by Providers
// under Zero-Retention Paid Mode (ZERO plaintext QueryAtom or QueryFacts persisted in Provider SQLite).
type PaidMeterAuditRecord struct {
	Shard            string                   `json:"shard"`
	TransitionID     string                   `json:"transitionId"`
	Verdict          core.AdjudicationVerdict `json:"verdict"`
	QueryAtomSHA256  string                   `json:"queryAtomSha256"`
	QueryFactsSHA256 string                   `json:"queryFactsSha256,omitempty"`
	ABoxRoot         string                   `json:"aboxRoot"`
	RulesRoot        string                   `json:"rulesRoot"`
	PaidTxID         string                   `json:"paidTxid,omitempty"`
	PaidSats         uint64                   `json:"paidSats,omitempty"`
	TimestampMS      int64                    `json:"timestampMs"`
}

const (
	kvPaidMeterAudit    = "verdictstore:paid_meter_audit:v1"
	maxPaidMeterRecords = 2048
)

func (s *Service) recordPaidMeterAudit(shard, normQuery string, queryFacts []string, tr core.AdjudicationTransition, paidTxID string, paidSats uint64) {
	if s == nil || s.db == nil {
		return
	}
	factsHash := ""
	if len(queryFacts) > 0 {
		if raw, err := core.CanonicalJSON(queryFacts); err == nil {
			factsHash = core.ToHex(core.SHA256(raw))
		}
	}
	rec := PaidMeterAuditRecord{
		Shard:            shard,
		TransitionID:     tr.ID,
		Verdict:          tr.Verdict,
		QueryAtomSHA256:  core.ToHex(core.SHA256([]byte(normQuery))),
		QueryFactsSHA256: factsHash,
		ABoxRoot:         tr.ABoxRoot,
		RulesRoot:        tr.RulesRoot,
		PaidTxID:         paidTxID,
		PaidSats:         paidSats,
		TimestampMS:      tr.TimestampMS,
	}
	unlock := s.lockShard("__paid_meter__")
	defer unlock()
	var list []PaidMeterAuditRecord
	_, _ = s.db.GetJSON(kvPaidMeterAudit, &list)
	list = append(list, rec)
	if len(list) > maxPaidMeterRecords {
		list = list[len(list)-maxPaidMeterRecords:]
	}
	_ = s.db.SetJSON(kvPaidMeterAudit, list)
}

// ListPaidMeterAuditRecords returns hash-only metering records persisted under Zero-Retention Paid Mode.
func (s *Service) ListPaidMeterAuditRecords() []PaidMeterAuditRecord {
	if s == nil || s.db == nil {
		return nil
	}
	var list []PaidMeterAuditRecord
	_, _ = s.db.GetJSON(kvPaidMeterAudit, &list)
	return list
}

func (s *Service) signDetachedAdjudicationReceipt(ctx context.Context, rcp *reasoning.Receipt) (string, error) {
	if err := reasoning.VerifyDelegations(*rcp); err != nil {
		return "", err
	}
	signPub, err := s.port.SigningPubKey(ctx)
	if err != nil || signPub == nil {
		if err == nil {
			err = errors.New("nil signing public key")
		}
		return "", fmt.Errorf("memory: load receipt signing key: %w", err)
	}
	rcp.IssuerPub = hex.EncodeToString(signPub.Compressed())
	signDigest, err := reasoning.ReceiptSignDigest(*rcp)
	if err != nil {
		return "", fmt.Errorf("memory: compute detached receipt sign digest: %w", err)
	}
	issuerSig, err := s.port.SignDigest(ctx, signDigest)
	if err != nil || len(issuerSig) == 0 {
		if err == nil {
			err = errors.New("empty signature")
		}
		return "", fmt.Errorf("memory: sign detached receipt: %w", err)
	}
	rcp.IssuerSig = hex.EncodeToString(issuerSig)
	rcpHash, err := reasoning.ReceiptHash(*rcp)
	if err != nil {
		return "", err
	}
	return reasoning.ReceiptToken(rcpHash)
}

func (s *Service) buildSignedAdjudicationReceipt(ctx context.Context, spec adjReceiptSpec) (reasoning.Receipt, string, error) {
	var derivs []reasoning.DerivationStep
	var cites []reasoning.FragmentRef
	if spec.step != nil {
		cites = collectCitedFactRefsFromStep(spec.step)
		if !spec.redactDeriv {
			derivs = []reasoning.DerivationStep{*spec.step}
		}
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
		Delegations:        spec.delegations,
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
	if spec.zeroRetention {
		tok, err := s.signDetachedAdjudicationReceipt(ctx, &rcpt)
		if err != nil {
			return reasoning.Receipt{}, "", err
		}
		return rcpt, tok, nil
	}
	_, tok, _, err := s.signAndCommitReceipt(ctx, &rcpt, cites, false, nil)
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
	anchoredMeta     *core.BatchAnchorMeta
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
	provenAssertions []core.CanonicalAssertion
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
		ev, err := s.buildKeyRingCitationEvidence(ctx, ref, in.kr, in.manifests, in.maxDisclosedTier)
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
				ancEv, aErr := s.buildKeyRingCitationEvidence(ctx, reasoning.FragmentRef{Shard: tShard, Seq: edge.TargetSeq}, in.kr, in.manifests, in.maxDisclosedTier)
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

	var tierIncs []core.ABoxTierInclusionProof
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
	attestOnly := in.verdict == core.VerdictUnprovable || partiallyRedacted
	honesty := ""
	if in.verdict == core.VerdictUnprovable {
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
	abox      *core.ShardABoxIndex
	nonMem    []core.ABoxNonMembershipProof
	noNewer   []core.ABoxNoNewerEpochProof
	slices    []core.ABoxPrefixSliceProof
	parts     []core.PredicatePartitionProof
	seenNonM  map[string]bool
	seenSlice map[string]bool
	seenPart  map[string]bool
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
		orderKey := core.BuildABoxOrderKey(pred, args...)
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
	abox *core.ShardABoxIndex,
	rulesDAG *reasoning.TieredRulesDAG,
) ([]core.ABoxNonMembershipProof, []core.ABoxNoNewerEpochProof, []core.ABoxPrefixSliceProof, []core.PredicatePartitionProof) {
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

func collectUnlockedProvenAssertions(
	factRecs []SealedLawBookRecord,
	kr *lattice.KeyRing,
	manifests map[string]*lattice.Manifest,
	step *reasoning.DerivationStep,
	maxDisclosedTier *int,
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
		if maxDisclosedTier != nil && rec.Tier > *maxDisclosedTier {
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
