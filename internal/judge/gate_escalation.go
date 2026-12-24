package judge

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/kryptokrates/nektar-core/store"
	"github.com/kryptokrates/nektar/internal/glasswall"
	"github.com/kryptokrates/nektar/internal/reasoning"
	"strings"
	"sync"
	"time"

	"github.com/kryptokrates/nektar-core/protocol"
)

const (
	kindGateActiveGrant = "gate-active-grant"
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

// GlassWallAllowRuleView represents an owner-committed allow_tool rule in Rules.
type GlassWallAllowRuleView struct {
	RuleID    string `json:"ruleId"`
	Agent     string `json:"agent"`
	Shard     string `json:"shard"`
	ToolClass string `json:"toolClass"`
	Prefix    string `json:"prefix"`
	Revoked   bool   `json:"revoked,omitempty"`
	Seq       int64  `json:"seq"`
}

func gateGrantKey(shard, actorPub, normQuery string) string {
	h := sha256.Sum256([]byte(strings.ToLower(strings.TrimSpace(shard)) + "\x00" + strings.ToLower(strings.TrimSpace(actorPub)) + "\x00" + strings.TrimSpace(normQuery)))
	return hex.EncodeToString(h[:16])
}

func truncateGateDisplay(s string, maxLen int) string {
	t := strings.TrimSpace(s)
	if len(t) <= maxLen {
		return t
	}
	return t[:maxLen] + "..."
}

// HoldGateStrictEscalation records a secret-free pending `gate_strict` escalation in brc181_escalations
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
	in.Target = truncateGateDisplay(in.Target, 240)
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
	if in.RulesRoot == "" {
		if res, err := s.Adjudicate(ctx, AdjudicateInput{
			Shard:                   in.Shard,
			QueryAtom:               in.QueryAtom,
			ProhibitionQueryAtom:    in.ProhibitionQueryAtom,
			QueryFacts:              in.QueryFacts,
			selfTestNoRecord:        true,
			skipGateEscalationCheck: true,
			skipILangEscalationHold: true,
		}); err == nil && res != nil {
			in.RulesRoot = res.RulesRoot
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
			if existing[i].Kind == "gate_strict" && strings.EqualFold(existing[i].RequestSHA256, reqHash) && existing[i].ExpiresAt > now {
				return &existing[i], nil
			}
		}
	}

	reason := fmt.Sprintf("Strict Glass Wall blocked %s %s(%q) on %s — needs approval", in.Agent, in.ToolClass, in.Target, in.Shard)
	if in.SafePrefix != "" {
		reason = fmt.Sprintf("Strict Glass Wall blocked %s %s(%q) — suggest prefix %q", in.Agent, in.ToolClass, in.Target, in.SafePrefix)
	}
	rec := store.BRC181EscalationRecord{
		ID:               newEscalationID(),
		Kind:             "gate_strict",
		Status:           "pending",
		OriginToken:      in.ActorPubHex,
		Shard:            in.Shard,
		EscalationKind:   "gate_strict",
		EscalationReason: reason,
		DestSummary:      in.Agent + " · " + in.ToolClass + ": " + truncateGateDisplay(in.Target, 120),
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

func rootsMatchGrant(grPol, grRules, grSMT, polRoot, rulesRoot, revSMTRoot string) bool {
	if grPol != "" && polRoot != "" && !strings.EqualFold(grPol, polRoot) {
		return false
	}
	if grRules != "" && rulesRoot != "" && !strings.EqualFold(grRules, rulesRoot) {
		return false
	}
	return grSMT == "" || revSMTRoot == "" || strings.EqualFold(grSMT, revSMTRoot)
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

func (s *Service) consumeApprovedGateEscalation(in gateGrantLookup) (*gateApprovedGrant, bool) {
	gateGrantMu.Lock()
	defer gateGrantMu.Unlock()

	key := gateGrantKey(in.shard, in.actorPub, in.normQuery)
	var gr gateApprovedGrant
	if !s.latestKeyedStateFrag(AccessLogShard, kindGateActiveGrant, key, &gr) || gr.Consumed || in.nowUnix > gr.ExpiresAt {
		return nil, false
	}
	if !rootsMatchGrant(gr.PolicyRoot, gr.RulesRoot, gr.RevocationSMTRoot, in.polRoot, in.rulesRoot, in.revSMTRoot) {
		return nil, false
	}
	gr.Consumed = true
	if err := s.appendKeyedStateFrag(context.Background(), AccessLogShard, kindGateActiveGrant, key, gr); err != nil {
		return nil, false
	}
	return &gr, true
}

func (s *Service) reenterGateStrictEscalation(
	ctx context.Context,
	rec *store.BRC181EscalationRecord,
	finalize escalationFinalizer,
) *EscalationDecisionResult {
	var payload GateStrictEscalationPayload
	if err := json.Unmarshal(rec.RequestJSON, &payload); err != nil {
		fail := protocol.NewInvalidRequestFailure("ERR_MALFORMED_REQUEST", "Invalid Held Glass Wall Escalation", "Could not decode held gate_strict payload.")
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
		selfTestNoRecord:        true,
		skipGateEscalationCheck: true,
		skipILangEscalationHold: true,
	})
	if checkErr != nil || checkRes == nil || checkRes.Verdict == protocol.VerdictDenied {
		errStr := "action is DENIED by Rules or PolicyDAG and cannot be allowed once"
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
	_ = s.appendKeyedStateFrag(ctx, AccessLogShard, kindGateActiveGrant, gateGrantKey(payload.Shard, payload.ActorPubHex, payload.QueryAtom), grant)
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
	revoked := make(map[string]bool)
	var items []GlassWallAllowRuleView
	for _, f := range contents.Facts {
		for _, raw := range f.Atoms {
			parsed, ok := reasoning.ParseGroundFact(raw)
			if !ok || len(parsed.Args) == 0 {
				continue
			}
			switch parsed.Predicate.Symbol {
			case glasswall.RevokedPredicateFact:
				revoked[strings.Trim(parsed.Args[0].String(), `"`)] = true
			case glasswall.AllowPredicateFact:
				if len(parsed.Args) < 4 {
					continue
				}
				items = append(items, GlassWallAllowRuleView{
					RuleID:    strings.Trim(parsed.Args[0].String(), `"`),
					Agent:     strings.Trim(parsed.Args[1].String(), `"`),
					Shard:     shard,
					ToolClass: strings.Trim(parsed.Args[2].String(), `"`),
					Prefix:    strings.Trim(parsed.Args[3].String(), `"`),
					Seq:       f.Seq,
				})
			}
		}
	}
	for i := range items {
		items[i].Revoked = revoked[items[i].RuleID]
	}
	return items
}
