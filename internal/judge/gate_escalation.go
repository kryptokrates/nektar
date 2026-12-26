package judge

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/kryptokrates/nektar-core/lattice"
	"github.com/kryptokrates/nektar-core/store"
	"github.com/kryptokrates/nektar/internal/glasswall"
	"github.com/kryptokrates/nektar/internal/judge/gatectx"
	"github.com/kryptokrates/nektar/internal/reasoning"
	"strings"
	"sync"
	"time"

	"github.com/kryptokrates/nektar-core/protocol"
)

const (
	kindGateActiveGrant = "gate-active-grant"
	kindGateQuorumGrant = "gate-quorum-grant"
	defaultGateGrantTTL = 10 * 60 // 10 minutes single-use Allow Once window
)

var gateGrantMu sync.Mutex

// GateStrictEscalationPayload holds the secret-free context of a blocked strict-mode tool call.
// It intentionally holds zero KeyRing GGM seeds and zero credentials.
type GateStrictEscalationPayload struct {
	Shard                string            `json:"shard"`
	Agent                string            `json:"agent"`
	ToolClass            string            `json:"toolClass"`
	Target               string            `json:"target"`
	SafePrefix           string            `json:"safePrefix,omitempty"`
	QueryAtom            string            `json:"queryAtom"`
	ProhibitionQueryAtom string            `json:"prohibitionQueryAtom"`
	QueryFacts           []string          `json:"queryFacts,omitempty"`
	ActorPubHex          string            `json:"actorPubHex"`
	ClearanceRoot        string            `json:"clearanceRoot,omitempty"`
	RulesRoot            string            `json:"rulesRoot,omitempty"`
	PolicyRoot           string            `json:"policyRoot,omitempty"`
	RevocationSMTRoot    string            `json:"revocationSMTRoot,omitempty"`
	ContextAttrs         map[string]string `json:"contextAttrs,omitempty"`
	QuorumApproval       bool              `json:"quorumApproval,omitempty"`
}

type gateApprovedGrant struct {
	EscalationID      string `json:"escalationId"`
	Shard             string `json:"shard"`
	ActorPubHex       string `json:"actorPubHex"`
	QueryAtom         string `json:"queryAtom"`
	RulesRoot         string `json:"rulesRoot"`
	PolicyRoot        string `json:"policyRoot"`
	RevocationSMTRoot string `json:"revocationSMTRoot"`
	ExpiresAt         int64  `json:"expiresAt"`
	Consumed          bool   `json:"consumed"`
}

// GlassWallAllowRuleView aliases gatectx.GlassWallAllowRuleView.
type GlassWallAllowRuleView = gatectx.GlassWallAllowRuleView

// HoldGateStrictEscalation records a secret-free pending `gate_strict` or `gate_quorum` escalation in brc181_escalations
// so the owner can approve Allow Once, Allow Always (Rules commit), or Deny in Needs You / CLI.
func (s *Service) HoldGateStrictEscalation(ctx context.Context, in GateStrictEscalationPayload) (*store.BRC181EscalationRecord, error) {
	if s == nil || s.db == nil {
		return nil, errors.New("judge: database unavailable")
	}
	in.Agent = glasswall.NormalizeAgentID(in.Agent)
	in.Shard = strings.TrimSpace(in.Shard)
	if in.Shard == "" {
		in.Shard = "safety"
	}
	in.Target = gatectx.TruncateGateDisplay(in.Target, 240)
	if in.SafePrefix == "" {
		if pref, err := glasswall.ValidateAndExtractPrefix(in.ToolClass, in.Target); err == nil {
			in.SafePrefix = pref
		}
	}
	if strings.TrimSpace(in.QueryAtom) == "" {
		return nil, errors.New("judge: queryAtom is required for gate_strict escalation")
	}
	qAtom, qErr := reasoning.ParseGroundFactErr(in.QueryAtom)
	if qErr != nil {
		return nil, fmt.Errorf("judge: invalid queryAtom for gate_strict escalation: %w", qErr)
	}
	in.QueryAtom = qAtom.String()
	in.ActorPubHex = strings.ToLower(strings.TrimSpace(in.ActorPubHex))
	if in.PolicyRoot == "" {
		if dag := s.PolicyDAG(); dag != nil {
			in.PolicyRoot = dag.RootHex()
		}
	}
	if in.RevocationSMTRoot == "" {
		in.RevocationSMTRoot = s.RevocationSMTRoot()
	}
	escKind := "gate_strict"
	if res, err := s.Adjudicate(ctx, AdjudicateInput{
		Shard:                   in.Shard,
		QueryAtom:               in.QueryAtom,
		ProhibitionQueryAtom:    in.ProhibitionQueryAtom,
		QueryFacts:              in.QueryFacts,
		ContextAttrs:            in.ContextAttrs,
		selfTestNoRecord:        true,
		skipGateEscalationCheck: true,
		skipILangEscalationHold: true,
	}); err == nil && res != nil {
		if in.RulesRoot == "" {
			in.RulesRoot = res.RulesRoot
		}
		if res.Verdict == protocol.VerdictDenied {
			if !res.ApprovalRequired {
				return nil, errors.New("judge: unconditional prohibition rule cannot be escalated for Allow Once")
			}
			escKind = "gate_quorum"
			in.QuorumApproval = true
		}
	}

	raw, err := json.Marshal(in)
	if err != nil {
		return nil, err
	}
	sum := sha256.Sum256(raw)
	reqHash := hex.EncodeToString(sum[:])
	now := time.Now().Unix()

	if existing, lErr := s.db.ListBRC181Escalations("pending", "", 50); lErr == nil {
		for i := range existing {
			if existing[i].Kind == escKind && strings.EqualFold(existing[i].RequestSHA256, reqHash) && existing[i].ExpiresAt > now {
				return &existing[i], nil
			}
		}
	}

	reason := fmt.Sprintf("Strict Glass Wall blocked %s %s(%q) on %s — needs approval", in.Agent, in.ToolClass, in.Target, in.Shard)
	if escKind == "gate_quorum" {
		reason = fmt.Sprintf("Approval required by rule for %s %s(%q) on %s", in.Agent, in.ToolClass, in.Target, in.Shard)
	} else if in.SafePrefix != "" {
		reason = fmt.Sprintf("Strict Glass Wall blocked %s %s(%q) — suggest prefix %q", in.Agent, in.ToolClass, in.Target, in.SafePrefix)
	}
	rec := store.BRC181EscalationRecord{
		ID:               newEscalationID(),
		Kind:             escKind,
		Status:           "pending",
		OriginToken:      in.ActorPubHex,
		Shard:            in.Shard,
		EscalationKind:   escKind,
		EscalationReason: reason,
		DestSummary:      in.Agent + " · " + in.ToolClass + ": " + gatectx.TruncateGateDisplay(in.Target, 120),
		PolicyDigestHex:  computeILangPolicyCompositeDigest(in.PolicyRoot, in.RulesRoot, in.RevocationSMTRoot),
		RequestSHA256:    reqHash,
		RequestJSON:      raw,
		CreatedAt:        now,
		ExpiresAt:        now + defaultBRC181EscalationTTLSec,
	}
	if err := s.db.CreateBRC181Escalation(rec); err != nil {
		return nil, err
	}
	s.publishWalletEvent("brc181_escalation_created", map[string]any{
		"escalationId": rec.ID,
		"shard":        rec.Shard,
		"kind":         rec.EscalationKind,
		"agent":        in.Agent,
		"prefix":       in.SafePrefix,
	})
	return &rec, nil
}

type gateGrantLookup struct {
	shard      string
	actorPub   string
	normQuery  string
	polRoot    string
	rulesRoot  string
	revSMTRoot string
	nowUnix    int64
}

func (s *Service) consumeApprovedGateGrantByKind(fragKind string, in gateGrantLookup) (*gateApprovedGrant, bool) {
	gateGrantMu.Lock()
	defer gateGrantMu.Unlock()

	key := gatectx.GateGrantKey(in.shard, in.actorPub, in.normQuery)
	var gr gateApprovedGrant
	if !s.latestKeyedStateFrag(AccessLogShard, fragKind, key, &gr) || gr.Consumed || in.nowUnix > gr.ExpiresAt {
		return nil, false
	}
	if !gatectx.RootsMatchGrant(gr.PolicyRoot, gr.RulesRoot, gr.RevocationSMTRoot, in.polRoot, in.rulesRoot, in.revSMTRoot) {
		return nil, false
	}
	gr.Consumed = true
	if err := s.appendKeyedStateFrag(context.Background(), AccessLogShard, fragKind, key, gr); err != nil {
		return nil, false
	}
	return &gr, true
}

func (s *Service) consumeApprovedGateEscalation(in gateGrantLookup) (*gateApprovedGrant, bool) {
	return s.consumeApprovedGateGrantByKind(kindGateActiveGrant, in)
}

func (s *Service) tryConsumePreAdjudicateQuorumGrant(shard string, kr *lattice.KeyRing, snap *CompiledShardSnapshot, normQuery, pinnedSMT string, nowUnix int64) (*gateApprovedGrant, bool) {
	if s == nil || kr == nil {
		return nil, false
	}
	polRoot := ""
	var polRules, lawT0 []string
	if dag := s.PolicyDAG(); dag != nil {
		polRoot = dag.RootHex()
		polRules = dag.Rules()
	}
	if snap != nil {
		lawT0 = snap.RulesByTier[0]
	}
	if !gatectx.RulesContainQuorumSigned(polRules, lawT0) {
		return nil, false
	}
	rulesRoot := ""
	if snap != nil && snap.BaseRulesDAG != nil {
		rulesRoot = snap.BaseRulesDAG.RootHex()
	}
	effSMT := pinnedSMT
	if effSMT == "" {
		effSMT = s.RevocationSMTRoot()
	}
	return s.consumeApprovedGateGrantByKind(kindGateQuorumGrant, gateGrantLookup{
		shard: shard, actorPub: strings.ToLower(strings.TrimSpace(kr.Scope.PrincipalPubHex)),
		normQuery: normQuery, polRoot: polRoot, rulesRoot: rulesRoot, revSMTRoot: effSMT, nowUnix: nowUnix,
	})
}

func (s *Service) isQuorumOnlyDenial(in AdjudicateInput, kr *lattice.KeyRing, snap *CompiledShardSnapshot, normQuery string, baseExtraFacts []string, nowUnix int64) bool {
	var polRules, lawT0 []string
	if dag := s.PolicyDAG(); dag != nil {
		polRules = dag.Rules()
	}
	if snap != nil {
		lawT0 = snap.RulesByTier[0]
	}
	if !gatectx.RulesContainQuorumSigned(polRules, lawT0) {
		return false
	}
	probeIn := in
	probeIn.approvedEscalationID = "quorum-probe"
	enr := s.applyRuntimeChainContext(probeIn, kr, snap, normQuery, baseExtraFacts, nowUnix)
	if enr.ObfuscatedDeny || enr.UnattributedDeny {
		return false
	}
	probeIn.ContextAttrs = enr.PrimaryCtx
	shard := strings.TrimSpace(in.Shard)
	if shard == "" {
		shard = "default"
	}
	_, _, _, polDenied, _, _, err := s.evaluateAdjudicationPolicy(probeIn, shard, kr, enr.PolicyOverlays...)
	if err != nil || polDenied {
		return false
	}
	spOut, err := EvaluateCompiledSnapshotSinglePass(snap, enr.ExtraFacts, normQuery, in.ProhibitionQueryAtom, false, enr.ExtraProhibGoals...)
	return err == nil && spOut != nil && spOut.Verdict != protocol.VerdictDenied
}

func (s *Service) reenterGateStrictEscalation(
	ctx context.Context,
	rec *store.BRC181EscalationRecord,
	finalize escalationFinalizer,
) *EscalationDecisionResult {
	return s.reenterGateEscalationByKind(ctx, rec, kindGateActiveGrant, "", finalize)
}

func (s *Service) reenterGateQuorumEscalation(
	ctx context.Context,
	rec *store.BRC181EscalationRecord,
	finalize escalationFinalizer,
) *EscalationDecisionResult {
	return s.reenterGateEscalationByKind(ctx, rec, kindGateQuorumGrant, rec.ID, finalize)
}

func (s *Service) reenterGateEscalationByKind(
	ctx context.Context,
	rec *store.BRC181EscalationRecord,
	grantFragKind, approvedEscID string,
	finalize escalationFinalizer,
) *EscalationDecisionResult {
	var payload GateStrictEscalationPayload
	if err := json.Unmarshal(rec.RequestJSON, &payload); err != nil {
		fail := protocol.NewInvalidRequestFailure("ERR_MALFORMED_REQUEST", "Invalid Held Glass Wall Escalation", "Could not decode held gate escalation payload.")
		fail.EscalationID = rec.ID
		return finalize("approved_rejected_on_reentry", "", err.Error(), &fail, nil, nil)
	}
	curPolRoot := ""
	if dag := s.PolicyDAG(); dag != nil {
		curPolRoot = dag.RootHex()
	}
	curSMTRoot := s.RevocationSMTRoot()
	if payload.PolicyRoot != "" && curPolRoot != "" && !strings.EqualFold(payload.PolicyRoot, curPolRoot) {
		fail := protocol.NewPolicyBlockedFailure("ERR_ESCALATION_POLICY_CHANGED", "mangle-policy-dag", "Blocked — PolicyDAG Changed While Waiting", "The active PolicyDAG changed while this request waited.")
		fail.EscalationID = rec.ID
		return finalize("approved_rejected_on_reentry", "", "PolicyDAG root drifted while pending", &fail, nil, nil)
	}
	if payload.RevocationSMTRoot != "" && curSMTRoot != "" && !strings.EqualFold(payload.RevocationSMTRoot, curSMTRoot) {
		fail := protocol.NewPolicyBlockedFailure("ERR_ESCALATION_REVOCATION_DRIFTED", "revocation-smt", "Blocked — Revocation State Changed While Waiting", "The Revocation SMT rotated while this request waited.")
		fail.EscalationID = rec.ID
		return finalize("approved_rejected_on_reentry", "", "RevocationSMTRoot drifted while pending", &fail, nil, nil)
	}

	checkRes, checkErr := s.Adjudicate(ctx, AdjudicateInput{
		Shard:                   payload.Shard,
		QueryAtom:               payload.QueryAtom,
		ProhibitionQueryAtom:    payload.ProhibitionQueryAtom,
		QueryFacts:              payload.QueryFacts,
		ContextAttrs:            payload.ContextAttrs,
		approvedEscalationID:    approvedEscID,
		selfTestNoRecord:        true,
		skipGateEscalationCheck: true,
		skipILangEscalationHold: true,
	})
	if checkErr != nil || checkRes == nil || checkRes.Verdict == protocol.VerdictDenied {
		errStr := "action is DENIED by unconditional Rules or PolicyDAG and cannot be allowed once"
		if checkErr != nil {
			errStr = checkErr.Error()
		}
		fail := protocol.NewPolicyBlockedFailure("ERR_GATE_DENIED_ON_REENTRY", "mangle-lawbook", "Blocked by Base Prohibition Rule", errStr)
		fail.EscalationID = rec.ID
		return finalize("approved_rejected_on_reentry", "", errStr, &fail, nil, nil)
	}
	if payload.RulesRoot != "" && checkRes.RulesRoot != "" && !strings.EqualFold(payload.RulesRoot, checkRes.RulesRoot) {
		fail := protocol.NewPolicyBlockedFailure("ERR_ESCALATION_RULES_CHANGED", "mangle-lawbook", "Blocked — Rules Changed While Waiting", "The shard's rules changed while waiting.")
		fail.EscalationID = rec.ID
		return finalize("approved_rejected_on_reentry", "", "RulesRoot drifted while pending", &fail, nil, nil)
	}

	gateGrantMu.Lock()
	grant := gateApprovedGrant{
		EscalationID:      rec.ID,
		Shard:             payload.Shard,
		ActorPubHex:       payload.ActorPubHex,
		QueryAtom:         payload.QueryAtom,
		RulesRoot:         checkRes.RulesRoot,
		PolicyRoot:        curPolRoot,
		RevocationSMTRoot: curSMTRoot,
		ExpiresAt:         time.Now().Unix() + defaultGateGrantTTL,
		Consumed:          false,
	}
	_ = s.appendKeyedStateFrag(ctx, AccessLogShard, grantFragKind, gatectx.GateGrantKey(payload.Shard, payload.ActorPubHex, payload.QueryAtom), grant)
	gateGrantMu.Unlock()

	return finalize("approved_executed", rec.ID, "", nil, nil, nil)
}

// CommitGlassWallAllowRule validates via shellcanon AST rules and commits Tier-0 Rules
// allow_tool rule + glasswall_allow fact into the target shard (or "safety" for AllProjects).
func (s *Service) CommitGlassWallAllowRule(ctx context.Context, spec glasswall.AllowRuleSpec) (*glasswall.CompiledAllowRule, error) {
	compiled, err := glasswall.CompileAllowToolRule(spec)
	if err != nil {
		return nil, err
	}
	if _, err := s.AssertFact(ctx, AssertFactInput{
		Shard:  compiled.Shard,
		Tier:   0,
		Domain: "general",
		Atoms:  []string{compiled.FactAtom},
	}); err != nil {
		return nil, fmt.Errorf("judge: assert glasswall_allow fact: %w", err)
	}
	if _, err := s.CommitRules(ctx, CommitRulesInput{
		Shard:  compiled.Shard,
		Tier:   0,
		Domain: "general",
		Rules:  compiled.RuleClauses,
	}); err != nil {
		return nil, fmt.Errorf("judge: commit glass-wall allow_tool rule: %w", err)
	}
	return compiled, nil
}

// RevokeGlassWallAllowRule performs an append-only Tier-0 retraction of ruleID by asserting
// revoked_glasswall_allow(ruleID). Historical Rules records are never mutated or deleted.
func (s *Service) RevokeGlassWallAllowRule(ctx context.Context, ruleID, space string, allProjects bool) error {
	revAtom, err := glasswall.CompileRevokeFact(ruleID)
	if err != nil {
		return err
	}
	shard := strings.TrimSpace(space)
	if allProjects || shard == "" {
		shard = "safety"
	}
	_, err = s.AssertFact(ctx, AssertFactInput{
		Shard:  shard,
		Tier:   0,
		Domain: "general",
		Atoms:  []string{revAtom},
	})
	return err
}

// ListGlassWallAllowRules reads Rules glasswall_allow and revoked_glasswall_allow facts across
// "safety" and an optional active Space shard.
func (s *Service) ListGlassWallAllowRules(ctx context.Context, space string) ([]GlassWallAllowRuleView, error) {
	shards := []string{"safety"}
	if sp := strings.TrimSpace(space); sp != "" && sp != "safety" {
		shards = append(shards, sp)
	}
	var out []GlassWallAllowRuleView
	for _, sh := range shards {
		contents, err := s.GetLawBookContents(ctx, sh)
		if err != nil || contents == nil {
			continue
		}
		out = append(out, extractShardGlassWallAllows(contents, sh)...)
	}
	return out, nil
}

func extractShardGlassWallAllows(contents *LawBookContents, shard string) []GlassWallAllowRuleView {
	batches := make([]gatectx.FactAtomBatch, 0, len(contents.Facts))
	for _, f := range contents.Facts {
		batches = append(batches, gatectx.FactAtomBatch{Seq: f.Seq, Atoms: f.Atoms})
	}
	return gatectx.ExtractGlassWallAllows(batches, shard)
}
