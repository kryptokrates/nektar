package judge

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"codeberg.org/TauCeti/mangle-go/ast"

	"github.com/kryptokrates/nektar-core/core"
	"github.com/kryptokrates/nektar-core/ilangcore"
	"github.com/kryptokrates/nektar-core/lattice"
	"github.com/kryptokrates/nektar/internal/judge/gatectx"
	"github.com/kryptokrates/nektar/internal/offers"
	"github.com/kryptokrates/nektar/internal/policy"
	"github.com/kryptokrates/nektar/internal/reasoning"
	"github.com/kryptokrates/nektar/internal/render"
	"github.com/kryptokrates/nektar/internal/verifycore"

	"github.com/kryptokrates/nektar-core/protocol"
)

// Sentinel errors for self-sovereign capability-credential enforcement ("Capability, Not Accounts").
var (
	ErrCredentialRequired = errors.New("ERR_CREDENTIAL_REQUIRED: non-operator adjudication requires an explicit signed KeyRing credential")
	ErrCredentialRevoked  = errors.New("ERR_CREDENTIAL_REVOKED: agent identity or Access Pass has been revoked")
)

// AdjudicateInput specifies a formal, zero-LLM Rules adjudication request.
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
	CausalParentDecisions     []string                 `json:"causalParentDecisions,omitempty"`
	ConsensusTimeMS           int64                    `json:"consensusTimeMs,omitempty"`
	MaxDisclosedTier          *int                     `json:"maxDisclosedTier,omitempty"`
	ExportBundle              *bool                    `json:"exportBundle,omitempty"`
	PublicQuery               string                   `json:"publicQuery,omitempty"`
	Anchor                    bool                     `json:"anchor,omitempty"`
	RequireExplicitKeyRing    bool                     `json:"-"` // server-enforced for non-operator callers
	AuthenticatedCallerPubHex string                   `json:"-"` // server-verified BRC-104 peer pubkey for holder-of-key binding
	AuthenticatedDockClient   string                   `json:"-"` // server-verified docked client token ID (claude|cursor|codex|gemini|hermes)
	ZeroRetention             bool                     `json:"-"` // server-enforced for external paid BRC-105 callers: detached Seq=0 verdict, zero plaintext SQLite persistence
	ReadOnlyFastGate          bool                     `json:"-"` // loopback read-only PreToolUse fast gate: RAM-signed nektarr1.* + 100ms group-committed __access__ audit
	PaidTxID                  string                   `json:"-"` // server-attached BRC-105 payment txid for hash-only meter audit
	PaidSats                  uint64                   `json:"-"` // server-attached BRC-105 paid satoshis for hash-only meter audit
	skipILangEscalationHold   bool                     `json:"-"` // internal Check-1 re-entry bypass flag
	skipGateEscalationCheck   bool                     `json:"-"` // internal gate_strict re-entry check flag
	forcePolicyDeny           bool                     `json:"-"` // internal fail-closed flag for obfuscated shell or unattributed agent-scoped calls
	selfTestNoRecord          bool                     `json:"-"` // internal pack self-test: formal verdict with zero ledger/audit/transparency writes
	approvedEscalationID      string                   `json:"-"` // internal server-only escalation audit tag (never deserialized from JSON)
}

// AdjudicateResult is the deterministic output of the Rules: strictly PROVEN, DENIED, or UNPROVABLE.
type AdjudicateResult struct {
	Verdict              protocol.AdjudicationVerdict    `json:"verdict"`
	QueryAtom            string                          `json:"queryAtom"`
	Shard                string                          `json:"shard"`
	ReceiptToken         string                          `json:"receiptToken"`
	VerifyURL            string                          `json:"verifyUrl,omitempty"`
	ReceiptVerifiedLocal bool                            `json:"receiptVerifiedLocal,omitempty"`
	AnchorStatus         string                          `json:"anchorStatus,omitempty"` // "amber" (local/unmined) | "green" (mined anchor)
	Finality             string                          `json:"finality,omitempty"`     // "local_signed" | "mempool_accepted" | "block_settled"
	DenialSource         string                          `json:"denialSource,omitempty"` // "policy_dag_query" | "prohibition_entailed" | "policy_dag_citation" | "ilang_hard_stop" | "ilang_escalated"
	DiagnosticHint       string                          `json:"diagnosticHint,omitempty"`
	ProofToken           string                          `json:"proofToken,omitempty"`      // self-contained offline HTTP header token (`nektarp1.*`)
	ProofTokenError      string                          `json:"proofTokenError,omitempty"` // explicit diagnostic if bundle exceeded 8 KiB header budget or failed encoding
	AttestationOnly      bool                            `json:"attestationOnly,omitempty"`
	HonestyNote          string                          `json:"honestyNote,omitempty"`
	TruthNote            string                          `json:"truthNote"`
	AtAnchor             int64                           `json:"atAnchor"`
	DerivedTier          int                             `json:"derivedTier"`
	PartiallyRedacted    bool                            `json:"partiallyRedacted,omitempty"`
	Proof                *reasoning.DerivationStep       `json:"proof,omitempty"`
	DerivationDigest     string                          `json:"derivationDigest"`
	Transition           protocol.AdjudicationTransition `json:"transition"`
	ABoxRoot             string                          `json:"aboxRoot"`
	RulesRoot            string                          `json:"rulesRoot"`
	PolicyRoot           string                          `json:"policyRoot,omitempty"`
	ClearanceRoot        string                          `json:"clearanceRoot"`
	PolicyProof          *policy.PolicyDAGProof          `json:"policyProof,omitempty"`
	AuthzReceipt         *policy.DecisionReceipt         `json:"authzReceipt,omitempty"`
	CausalityTrail       []string                        `json:"causalityTrail,omitempty"`
	CausalLinks          []protocol.CausalLink           `json:"causalLinks,omitempty"`
	ProvenAssertions     []protocol.CanonicalAssertion   `json:"provenAssertions,omitempty"`
	CompiledOutput       *render.CompiledOutput          `json:"compiledOutput,omitempty"`
	ILangVerdict         *ilangcore.FV5Verdict           `json:"ilangVerdict,omitempty"`
	ILangForged          bool                            `json:"ilangForged,omitempty"`
	ILangEscalated       bool                            `json:"ilangEscalated,omitempty"`
	OperatorApprovedOnce bool                            `json:"operatorApprovedOnce,omitempty"`
	ApprovalRequired     bool                            `json:"approvalRequired,omitempty"`
	EscalationID         string                          `json:"escalationId,omitempty"`
	Failure              *protocol.FailurePresentation   `json:"failure,omitempty"`
	Receipt              reasoning.Receipt               `json:"receipt"`
	PublicSnippets       []offers.PublicMemorySnippet    `json:"publicSnippets,omitempty"`
	Bundle               *verifycore.AuditBundle         `json:"bundle,omitempty"`
}

// Adjudicate runs the pure keyless Rules pipeline against `in.Shard`:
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
	qAtom, qErr := reasoning.ParseGroundFactErr(in.QueryAtom)
	if qErr != nil {
		return nil, fmt.Errorf("memory: adjudicate requires a strict ground Mangle query atom (got %q): %w", in.QueryAtom, qErr)
	}
	normQuery := qAtom.String()
	validatedQueryFacts, err := s.ValidateCallerQueryFactsForShard(shard, in.QueryFacts)
	if err != nil {
		return nil, err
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

	snap, err := s.getOrCompileShardSnapshot(ctx, shard, maxSeq, pinnedSMTRoot, kr, issuerPubHex, nowUnix, validSignerFn)
	if err != nil {
		return nil, err
	}
	return s.adjudicateSingleOnSnapshot(ctx, adjSingleSnapshotInput{
		in:                  in,
		shard:               shard,
		qAtom:               qAtom,
		normQuery:           normQuery,
		validatedQueryFacts: validatedQueryFacts,
		kr:                  kr,
		issuerPubHex:        issuerPubHex,
		atAnchor:            atAnchor,
		pinnedSMTRoot:       pinnedSMTRoot,
		clk:                 clk,
		nowUnix:             nowUnix,
		snap:                snap,
	})
}

type adjSingleSnapshotInput struct {
	in                  AdjudicateInput
	shard               string
	qAtom               ast.Atom
	normQuery           string
	validatedQueryFacts []string
	kr                  *lattice.KeyRing
	issuerPubHex        string
	atAnchor            int64
	pinnedSMTRoot       string
	clk                 adjConsensusClock
	nowUnix             int64
	snap                *CompiledShardSnapshot
}

func (s *Service) adjudicateSingleOnSnapshot(ctx context.Context, p adjSingleSnapshotInput) (*AdjudicateResult, error) {
	in := p.in
	in.QueryFacts = p.validatedQueryFacts
	shard := p.shard
	normQuery := p.normQuery
	snap := p.snap
	kr := p.kr

	// Step 0: Zero-trust server-side fixed-point iLang v5.0 f_v5(V) recomputation (Trap 1):
	//  - Strips ALL bare caller-supplied ContextAttrs["ilang_*"] keys unconditionally.
	//  - Clamps irreversible action dimensions (PAY, DEL, EXEC, AUTH, Top Doors) server-side BEFORE EvalFV5Fixed.
	var ilangVerdict *ilangcore.FV5Verdict
	var ilangForged bool
	clampCtx := ilangcore.ActionClampContext{
		PolicyAction:   in.PolicyAction,
		QueryPredicate: p.qAtom.Predicate.Symbol,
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

	var quorumApprovedOnce bool
	var preApprovedEscID string
	if !in.selfTestNoRecord && !in.skipGateEscalationCheck && in.approvedEscalationID == "" {
		if qGr, okQ := s.tryConsumePreAdjudicateQuorumGrant(shard, kr, snap, normQuery, p.pinnedSMTRoot, p.nowUnix); okQ {
			quorumApprovedOnce = true
			preApprovedEscID = qGr.EscalationID
			in.approvedEscalationID = qGr.EscalationID
			if in.ContextAttrs == nil {
				in.ContextAttrs = make(map[string]string, 1)
			}
			in.ContextAttrs["ilang_operator_approved"] = qGr.EscalationID
		}
	}

	usesEnv := snap != nil && gatectx.RulesUseRuntimeEnvelope(snap.RulesByTier)
	baseExtraFacts := append(append([]string(nil), p.clk.facts...), p.validatedQueryFacts...)
	if usesEnv {
		serverEnvFacts := s.buildRuntimeEnvForAdjudicate(in, shard, kr, p.issuerPubHex, p.nowUnix)
		in.QueryFacts = gatectx.AppendUniqueFacts(gatectx.FilterCallerEnvSpoofFacts(p.validatedQueryFacts), serverEnvFacts)
		baseExtraFacts = gatectx.AppendUniqueFacts(baseExtraFacts, serverEnvFacts)
	}
	enr := s.applyRuntimeChainContext(in, kr, snap, normQuery, baseExtraFacts, p.nowUnix)
	in.ContextAttrs = enr.PrimaryCtx
	in.forcePolicyDeny = enr.ObfuscatedDeny || enr.UnattributedDeny
	extraFacts := enr.ExtraFacts

	// Step A: Always-on PolicyDAG gate check (with full v2 ForbidRulesRoot + collision-free ContextAttrs overlays).
	polPrinc, polAction, polRes, polDenied, polProof, polRoot, err := s.evaluateAdjudicationPolicy(
		in, shard, kr, enr.PolicyOverlays...,
	)
	if err != nil {
		return nil, err
	}

	// Step B+C: Single-pass multi-goal Mangle fixed-point evaluation over precompiled snapshot!
	spOut, err := EvaluateCompiledSnapshotSinglePass(snap, extraFacts, normQuery, in.ProhibitionQueryAtom, polDenied, enr.ExtraProhibGoals...)
	if err != nil {
		return nil, err
	}
	evalRes := spOut.EvalRes
	verdict := spOut.Verdict
	finalStep := spOut.FinalStep
	derivDigest := spOut.DerivationDigest
	denialSource := ""
	if polDenied {
		denialSource = DenialSourcePolicyDAGQuery
	} else if verdict == protocol.VerdictDenied {
		denialSource = DenialSourceProhibitionEntailed
	}
	if verdict == protocol.VerdictProven {
		if citeDenied := s.checkCitedFragmentsPolicyDeniedWithSnapshot(shard, snap, finalStep, polPrinc, in.ContextAttrs); citeDenied {
			verdict = protocol.VerdictDenied
			finalStep = nil
			derivDigest = strings.Repeat("0", 64)
			polDenied = true
			polProof = nil
			denialSource = DenialSourcePolicyDAGCitation
		}
	}

	// Step D: Native iLang v5.0 mode enforcement (Decision 1 Option A):
	var ilangEscalated bool
	var ilangEscID string
	var ilangFailure *protocol.FailurePresentation
	if ilangcore.RequiresHardStop(effectiveILangMode) {
		verdict = protocol.VerdictDenied
		finalStep = nil
		derivDigest = strings.Repeat("0", 64)
		polDenied = true
		polProof = nil
		denialSource = DenialSourceILangHardStop
		reason := fmt.Sprintf("iLang v5.0 mode %s enforced immediate L0 Hard Stop.", effectiveILangMode)
		if ilangForged {
			reason = "Forged or mismatched iLang ::JUDGE{v5.0} block detected — clamped fail-closed to M8 Hard Stop."
		}
		fail := protocol.NewPolicyBlockedFailure("ERR_ILANG_HARD_STOP", "ilang-fv5-l0", "Blocked by iLang Survival Gate ("+effectiveILangMode+")", reason)
		ilangFailure = &fail
	} else if !in.selfTestNoRecord && verdict == protocol.VerdictProven && !in.skipILangEscalationHold && ilangcore.RequiresAttendedEscalation(effectiveILangMode) {
		actorPub := strings.ToLower(strings.TrimSpace(kr.Scope.PrincipalPubHex))
		effSMTRoot := p.pinnedSMTRoot
		if effSMTRoot == "" {
			effSMTRoot = s.RevocationSMTRoot()
		}
		rulesRootHex := evalRes.RulesDAG.RootHex()
		if _, approved := s.consumeApprovedILangJudgeGrant(shard, actorPub, normQuery, polRoot, rulesRootHex, effSMTRoot, p.nowUnix); !approved {
			verdict = protocol.VerdictDenied
			finalStep = nil
			derivDigest = strings.Repeat("0", 64)
			polDenied = true
			polProof = nil
			denialSource = DenialSourceILangEscalated
			reason := fmt.Sprintf("iLang v5.0 mode %s requires human confirmation before issuing a PROVEN proof.", effectiveILangMode)
			if ilangVerdict != nil && ilangVerdict.Reason != "" {
				reason = fmt.Sprintf("iLang %s (%s): human confirmation required before issuing a PROVEN proof.", effectiveILangMode, ilangVerdict.Reason)
			}
			if s.unattendedMode {
				fail := protocol.NewPolicyBlockedFailure("ERR_ILANG_UNATTENDED_DENIED", "ilang-fv5-escalate", "Blocked — Unattended Mode Rejects "+effectiveILangMode, reason)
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
				fail := protocol.NewPolicyBlockedFailure("ERR_ILANG_ESCALATE_HOLD", "ilang-fv5-escalate", "Held for Operator Confirmation ("+effectiveILangMode+")", reason)
				if escErr == nil && escRec != nil {
					ilangEscalated = true
					ilangEscID = escRec.ID
					fail.EscalationID = escRec.ID
				}
				ilangFailure = &fail
			}
		}
	}

	var operatorApprovedOnce bool
	if quorumApprovedOnce && verdict != protocol.VerdictDenied {
		operatorApprovedOnce = true
		ilangEscID = preApprovedEscID
	}
	if !operatorApprovedOnce && !in.selfTestNoRecord && !in.skipGateEscalationCheck && !polDenied && verdict == protocol.VerdictUnprovable && !ilangcore.RequiresHardStop(effectiveILangMode) {
		actorPub := strings.ToLower(strings.TrimSpace(kr.Scope.PrincipalPubHex))
		effSMTRoot := p.pinnedSMTRoot
		if effSMTRoot == "" {
			effSMTRoot = s.RevocationSMTRoot()
		}
		if gr, approved := s.consumeApprovedGateEscalation(gateGrantLookup{shard: shard, actorPub: actorPub, normQuery: normQuery, polRoot: polRoot, rulesRoot: evalRes.RulesDAG.RootHex(), revSMTRoot: effSMTRoot, nowUnix: p.nowUnix}); approved {
			// Option A (arXiv:2506.13246v1 §18 honesty): keep formal verdict UNPROVABLE because no
			// Rules Mangle derivation exists; mark explicitly as a single-use operator attestation.
			operatorApprovedOnce = true
			ilangEscID = gr.EscalationID
			if in.ContextAttrs == nil {
				in.ContextAttrs = make(map[string]string, 1)
			}
			in.ContextAttrs["ilang_operator_approved"] = gr.EscalationID
		}
	}

	var approvalRequired bool
	if verdict == protocol.VerdictDenied && !enr.ObfuscatedDeny && !enr.UnattributedDeny && in.ContextAttrs["quorum_signed"] == "false" {
		approvalRequired = s.isQuorumOnlyDenial(in, kr, snap, normQuery, baseExtraFacts, p.clk.timeMS/1000)
	}

	if verdict == protocol.VerdictDenied && (derivDigest == "" || derivDigest == strings.Repeat("0", 64)) {
		sum := sha256.Sum256([]byte("nektar:denial-digest:v1\x00" + shard + "\x00" + denialSource + "\x00" + polRoot + "\x00" + normQuery))
		derivDigest = hex.EncodeToString(sum[:])
	}

	if in.selfTestNoRecord {
		return &AdjudicateResult{
			Verdict:          verdict,
			QueryAtom:        normQuery,
			Shard:            shard,
			DerivationDigest: derivDigest,
			ABoxRoot:         evalRes.ABoxIndex.TopRootHex(),
			RulesRoot:        evalRes.RulesDAG.RootHex(),
			PolicyRoot:       polRoot,
			DenialSource:     denialSource,
			ApprovalRequired: approvalRequired,
			TruthNote:        reasoning.TruthNote,
		}, nil
	}

	derivedTier := computeAdjudicationDerivedTierWithSnapshot(snap, snap.FactRecords, snap.EvalRuleRecords, finalStep)
	if fastRes, okFast, fErr := s.tryFinalizeFastReadOnlyGate(ctx, fastReadOnlyGateSpec{
		in: in, shard: shard, normQuery: normQuery, issuerPubHex: p.issuerPubHex, polRoot: polRoot,
		derivDigest: derivDigest, atAnchor: p.atAnchor, derivedTier: derivedTier, verdict: verdict,
		finalStep: finalStep, evalRes: evalRes, kr: kr, polPrinc: polPrinc, clk: p.clk,
		ilangVerdict: ilangVerdict, ilangForged: ilangForged, ilangEscalated: ilangEscalated,
		opApprovedOnce: operatorApprovedOnce, approvalReq: approvalRequired, usesEnv: usesEnv,
	}); okFast {
		return fastRes, fErr
	}
	authzRcpt := s.mintSignedAuthzDecisionReceipt(ctx, polPrinc, polAction, polRes, !polDenied)
	s.logAccessEvent(ctx, "adjudicate", shard, 0, polPrinc, verdict != protocol.VerdictDenied)
	s.recordRuntimeChainObservation(ctx, verdict != protocol.VerdictDenied, in.ContextAttrs, p.clk.timeMS/1000)

	res, err := s.finalizeAdjudicationResult(ctx, adjFinalizeInput{
		in:            in,
		shard:         shard,
		qAtom:         p.qAtom,
		normQuery:     normQuery,
		extraFacts:    extraFacts,
		denialSource:  denialSource,
		atAnchor:      p.atAnchor,
		pinnedSMTRoot: p.pinnedSMTRoot,
		clk:           p.clk,
		issuerPubHex:  p.issuerPubHex,
		kr:            kr,
		snap:          snap,
		manifests:     snap.Manifests,
		factRecs:      snap.FactRecords,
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
	res.OperatorApprovedOnce = operatorApprovedOnce
	res.ApprovalRequired = approvalRequired
	res.EscalationID = ilangEscID
	if operatorApprovedOnce {
		res.AttestationOnly = true
		res.HonestyNote = fmt.Sprintf("Single-use operator Allow Once override (%s) — action permitted once outside Rules derivation. %s", ilangEscID, verifycore.UnprovableAttestationHonestyNote)
	}
	if usesEnv {
		res.TruthNote += gatectx.NodeClockTruthNoteSuffix
	}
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
	qAtom         ast.Atom
	normQuery     string
	extraFacts    []string
	denialSource  string
	atAnchor      int64
	pinnedSMTRoot string
	clk           adjConsensusClock
	issuerPubHex  string
	kr            *lattice.KeyRing
	snap          *CompiledShardSnapshot
	manifests     map[string]*lattice.Manifest
	factRecs      []SealedLawBookRecord
	evalRes       *KeylessEvalResult
	verdict       protocol.AdjudicationVerdict
	derivedTier   int
	finalStep     *reasoning.DerivationStep
	derivDigest   string
	polPrinc      policy.Principal
	polProof      *policy.PolicyDAGProof
	polRoot       string
	authzRcpt     *policy.DecisionReceipt
}

func (s *Service) finalizeAdjudicationResult(ctx context.Context, f adjFinalizeInput) (*AdjudicateResult, error) {
	nowMS := time.Now().UnixMilli()
	provenAssertions, compiled, redactDeriv, err := s.compileSignedAdjudicationOutput(ctx, f, nowMS)
	if err != nil {
		return nil, err
	}

	inputDigest, err := protocol.ComputeAdjudicationInputDigestWithFacts(f.normQuery, f.atAnchor, f.in.ContextAttrs, f.in.QueryFacts)
	if err != nil {
		return nil, err
	}
	baseCausalLinks, delDigest, err := s.prepareAdjudicationS16Commitments(f)
	if err != nil {
		return nil, err
	}
	outputDigest := computeAdjudicationOutputDigest(f.verdict, f.normQuery, f.derivDigest, compiled)
	revSMTRoot := f.pinnedSMTRoot
	if revSMTRoot == "" {
		revSMTRoot = s.RevocationSMTRoot()
	}
	actorPub := strings.ToLower(strings.TrimSpace(f.kr.Scope.PrincipalPubHex))
	baseTr := protocol.AdjudicationTransition{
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
		TimestampMS:       nowMS,
		DelegationsDigest: delDigest,
	}
	var tr protocol.AdjudicationTransition
	var causalLinks []protocol.CausalLink
	var chainSnapshot []protocol.AdjudicationTransition
	if f.in.ZeroRetention {
		// Stateless Zero-Retention Paid Mode (Track 5): sign a Detached (Seq=0, PreStateRoot=64x0)
		// transition strictly in RAM with unique UUIDv7 ID so Provider persists ZERO plaintext buyer
		// PII and never forks its stateful adjudication_chain.
		causalLinks = baseCausalLinks
		if baseTr.CausalLinksDigest, err = protocol.ComputeCausalLinksDigest(causalLinks); err != nil {
			return nil, err
		}
		baseTr.Seq = 0
		baseTr.Detached = true
		baseTr.PreStateRoot = strings.Repeat("0", 64)
		if err = s.stampIssuerTransparency(&baseTr); err != nil {
			return nil, err
		}
		tr, err = protocol.FinalizeAdjudicationTransition(baseTr, f.issuerPubHex, func(digest32 []byte) ([]byte, error) {
			return s.port.SignDigest(ctx, digest32)
		})
		if err != nil {
			return nil, fmt.Errorf("memory: finalize detached adjudication transition: %w", err)
		}
		s.recordPaidMeterAudit(f.shard, f.normQuery, f.in.QueryFacts, tr, f.in.PaidTxID, f.in.PaidSats)
	} else {
		tr, causalLinks, err = s.appendAdjudicationTransition(ctx, f.shard, baseTr, baseCausalLinks, f.issuerPubHex)
		if err != nil {
			return nil, err
		}
	}

	var anchoredMeta *protocol.BatchAnchorMeta
	var anchoredBEEF []byte
	if f.in.Anchor && !f.in.ZeroRetention {
		if batch, aErr := s.AnchorShard(ctx, f.shard); aErr == nil && batch != nil {
			tr.AnchorBatchN = batch.N
			tr.AnchorTxID = batch.TxID
			var meta protocol.BatchAnchorMeta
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
	causalityTrail := reasoning.FormatCausalityTrail(f.shard, tr, causalLinks)
	wantBundle := f.in.ExportBundle == nil || *f.in.ExportBundle
	var bundle *verifycore.AuditBundle
	if wantBundle {
		if !f.in.ZeroRetention {
			if loadedChain, cErr := s.ListAdjudicationTransitions(f.shard); cErr == nil && len(loadedChain) > 0 {
				chainSnapshot = loadedChain
				if tr.AnchorTxID != "" {
					chainSnapshot[len(chainSnapshot)-1] = tr
				}
			}
		}
		bundle, err = s.buildAdjudicationAuditBundle(ctx, adjBundleBuildInput{
			shard:            f.shard,
			verdict:          f.verdict,
			rcpt:             rcpt,
			rcptToken:        rcptToken,
			evalRes:          f.evalRes,
			snap:             f.snap,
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
			causalLinks:      causalLinks,
			ctxAttrs:         f.in.ContextAttrs,
			queryFacts:       f.in.QueryFacts,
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
	attestOnly := f.verdict == protocol.VerdictUnprovable || partiallyRedacted
	honesty := ""
	if f.verdict == protocol.VerdictUnprovable {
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
	if bundle != nil && f.verdict == protocol.VerdictProven && !partiallyRedacted {
		if pt, ptErr := verifycore.EncodeProofHeaderToken(bundle); ptErr == nil {
			proofToken = pt
		} else {
			proofTokenErr = ptErr.Error()
		}
	}
	verifyURL := ""
	if rcptToken != "" {
		verifyURL = FormatVerifyURL(DefaultUniversalVerifyBaseURL, rcptToken)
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
	diagHint := buildUnprovableDiagnosticHint(f, f.qAtom, f.extraFacts)
	denialSrc := ""
	if f.verdict == protocol.VerdictDenied {
		denialSrc = f.denialSource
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
		CausalLinks:          causalLinks,
		ProvenAssertions:     provenAssertions,
		CompiledOutput:       compiled,
		ReceiptToken:         rcptToken,
		VerifyURL:            verifyURL,
		ReceiptVerifiedLocal: rcptToken != "",
		AnchorStatus:         anchorStatus,
		Finality:             finality,
		DenialSource:         denialSrc,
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
