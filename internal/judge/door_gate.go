package judge

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/kryptokrates/nektar-core/core"
	"github.com/kryptokrates/nektar-core/store"

	"github.com/kryptokrates/nektar-core/protocol"
)

const (
	kindDoorOwnerPin       = "door-owner-pin"
	kindDoorHandoffMinSeq  = "door-handoff-min-seq"
	kindDoorSMTRoot        = "door-smt-root"
	kindDoorActiveGrant    = "door-active-grant"
	kindDoorConsumedOTP    = "door-consumed-otp"
	kindDoorRuleSeeded     = "door-rule-seeded"
	defaultDoorGrantTTLSec = 5 * 60 // 5-minute single-use approval window after operator Approve & Re-Check
	doorOTPSigDomainV1     = "nektar:door-otp:v1"
)

var (
	// ErrDoorUnlockDenied signals a hard L0 / scope / next-item / unattended policy refusal (`policy-blocked`).
	ErrDoorUnlockDenied = errors.New("ERR_DOOR_UNLOCK_DENIED: door unlock blocked by Rules (:18420)")
	// ErrDoorUnlockEscalated signals that the door unlock is held pending attended operator approval.
	ErrDoorUnlockEscalated = errors.New("ERR_DOOR_ESCALATED: door unlock held for attended operator approval")
	// ErrDoorOwnerKeyMismatch signals an attempt to pass a conflicting OwnerPubHex against a pinned space.
	ErrDoorOwnerKeyMismatch = errors.New("ERR_DOOR_OWNER_MISMATCH: ownerPubHex does not match Judge-pinned owner key")
)

// DoorAdjudicateInput carries raw evidence (zero trusted booleans!) from nektar-memory to the Rules.
type DoorAdjudicateInput struct {
	Shard                     string   `json:"shard,omitempty"`
	Space                     string   `json:"space"`
	Vault                     string   `json:"vault"`
	CallerPubHex              string   `json:"callerPubHex"`
	OwnerPubHex               string   `json:"ownerPubHex,omitempty"`
	DoorName                  string   `json:"doorName"`
	DoorTarget                string   `json:"doorTarget,omitempty"`
	DoorKind                  string   `json:"doorKind"`
	DoorScope                 []string `json:"doorScope,omitempty"`
	GrantMode                 string   `json:"grantMode,omitempty"`
	Top                       bool     `json:"top,omitempty"`
	RequestedScope            []string `json:"requestedScope,omitempty"`
	RawProgressBlock          string   `json:"rawProgressBlock"`
	RevocationSMTRoot         string   `json:"revocationSmtRoot"`
	ApprovalTicket            string   `json:"approvalTicket,omitempty"`
	EscalationID              string   `json:"escalationId,omitempty"`
	CallerIsOperator          bool     `json:"-"`
	AuthenticatedCallerPubHex string   `json:"-"`
}

// DoorAdjudicateResult reports the Rules' formal Secret Door authorization outcome.
type DoorAdjudicateResult struct {
	Verdict        string                        `json:"verdict"` // PROVEN | DENIED | ESCALATED_PENDING_APPROVAL
	Status         string                        `json:"status,omitempty"`
	Code           string                        `json:"code,omitempty"`
	ReceiptToken   string                        `json:"receiptToken,omitempty"`
	VerifyURL      string                        `json:"verifyUrl,omitempty"`
	Reason         string                        `json:"reason,omitempty"`
	EscalationID   string                        `json:"escalationId,omitempty"`
	EscalationKind string                        `json:"escalationKind,omitempty"`
	ExpiresAt      int64                         `json:"expiresAt,omitempty"`
	HandoffSeq     uint64                        `json:"handoffSeq,omitempty"`
	Adjudication   *AdjudicateResult             `json:"adjudication,omitempty"`
	Failure        *protocol.FailurePresentation `json:"failure,omitempty"`
}

type doorEscalationPayload struct {
	Shard             string   `json:"shard"`
	Space             string   `json:"space"`
	Vault             string   `json:"vault"`
	CallerPubHex      string   `json:"callerPubHex"`
	DoorIdent         string   `json:"doorIdent"`
	DoorKind          string   `json:"doorKind"`
	DoorScope         []string `json:"doorScope,omitempty"`
	RequestedScope    []string `json:"requestedScope,omitempty"`
	EffectiveTop      bool     `json:"effectiveTop"`
	RevocationSMTRoot string   `json:"revocationSmtRoot"`
}

type doorApprovedGrant struct {
	EscalationID      string `json:"escalationId"`
	Space             string `json:"space"`
	Vault             string `json:"vault"`
	CallerPubHex      string `json:"callerPubHex"`
	DoorIdent         string `json:"doorIdent"`
	ScopeKey          string `json:"scopeKey"`
	RevocationSMTRoot string `json:"revocationSmtRoot"`
	ReceiptToken      string `json:"receiptToken"`
	ExpiresAt         int64  `json:"expiresAt"`
	Consumed          bool   `json:"consumed"`
}

var (
	doorGrantMu      sync.Mutex
	doorHandoffSeqMu sync.Mutex
)

func normDoorSpace(space string) string {
	s := strings.ToLower(strings.TrimSpace(space))
	if s == "" {
		return "brain"
	}
	return s
}

func normDoorVault(vault, space string) string {
	v := strings.ToLower(strings.TrimSpace(vault))
	if v == "" {
		return normDoorSpace(space)
	}
	return v
}

func canonicalScopeKey(tags []string) string {
	norm := core.SplitScopeTags(strings.Join(tags, ","))
	return strings.Join(norm, ",")
}

// ResolveOrPinDoorOwnerPub returns the server-pinned BRC-100 provenance OwnerPubHex for space.
// Unprivileged callers can NEVER override an existing pin or inject an unauthenticated key.
func (s *Service) ResolveOrPinDoorOwnerPub(ctx context.Context, space, candidateOwnerPub string, callerIsOperator bool) (string, error) {
	sp := normDoorSpace(space)
	cand := strings.ToLower(strings.TrimSpace(candidateOwnerPub))
	if cand != "" {
		if _, _, err := core.ParseFastStrictPubKey(cand); err != nil {
			return "", fmt.Errorf("%w: invalid ownerPubHex: %w", ErrDoorOwnerKeyMismatch, err)
		}
	}
	var pinned string
	if s.latestKeyedStateFrag(PoliciesShard, kindDoorOwnerPin, sp, &pinned) && strings.TrimSpace(pinned) != "" {
		pinned = strings.ToLower(strings.TrimSpace(pinned))
		if cand != "" && !strings.EqualFold(cand, pinned) {
			return "", fmt.Errorf("%w: space %q is pinned to %s, got %s", ErrDoorOwnerKeyMismatch, sp, pinned, cand)
		}
		return pinned, nil
	}
	if callerIsOperator && cand != "" {
		if err := s.appendKeyedStateFrag(ctx, PoliciesShard, kindDoorOwnerPin, sp, cand); err != nil {
			return "", err
		}
		return cand, nil
	}
	if p := s.port; p != nil {
		if selfPub, err := p.SigningPubKeyHex(ctx); err == nil && selfPub != "" {
			if cand != "" && !strings.EqualFold(cand, selfPub) {
				return "", fmt.Errorf("%w: unauthenticated caller cannot override Judge owner key %s", ErrDoorOwnerKeyMismatch, selfPub)
			}
			return selfPub, nil
		}
	}
	return "", errors.New("memory: no pinned owner provenance key available on Rules (:18420)")
}

// GetDoorHandoffMinSeq returns the Judge's monotonic anti-replay floor for signed ::PROGRESS blocks in space.
func (s *Service) GetDoorHandoffMinSeq(space string) uint64 {
	sp := normDoorSpace(space)
	var floor uint64
	s.replayStateFrags(PoliciesShard, kindDoorHandoffMinSeq, func(key string, payload json.RawMessage) {
		var v uint64
		if key == sp && json.Unmarshal(payload, &v) == nil && v > floor {
			floor = v
		}
	})
	return floor
}

// AdvanceDoorHandoffSeqFloor monotonically ratchets the Judge's `handoff_seq` floor (burning older sequences)
// and pins `ownerPubHex` when called with operator authentication on an unpinned space.
func (s *Service) AdvanceDoorHandoffSeqFloor(ctx context.Context, space string, minSeq uint64, ownerPubHex string, callerIsOperator bool) (uint64, string, error) {
	pinnedPub, err := s.ResolveOrPinDoorOwnerPub(ctx, space, ownerPubHex, callerIsOperator)
	if err != nil {
		return 0, "", err
	}
	sp := normDoorSpace(space)
	doorHandoffSeqMu.Lock()
	defer doorHandoffSeqMu.Unlock()
	cur := s.GetDoorHandoffMinSeq(sp)
	next := max(minSeq, cur)
	if err := s.appendKeyedStateFrag(ctx, PoliciesShard, kindDoorHandoffMinSeq, sp, next); err != nil {
		return cur, pinnedPub, err
	}
	return next, pinnedPub, nil
}

func (s *Service) recordLatestDoorSMTRoot(space, vault, smtRoot string) {
	r := strings.ToLower(strings.TrimSpace(smtRoot))
	if r == "" {
		return
	}
	_ = s.appendKeyedStateFrag(context.Background(), AccessLogShard, kindDoorSMTRoot, normDoorSpace(space)+":"+normDoorVault(vault, space), r)
}

func (s *Service) latestDoorSMTRoot(space, vault string) string {
	var raw string
	if !s.latestKeyedStateFrag(AccessLogShard, kindDoorSMTRoot, normDoorSpace(space)+":"+normDoorVault(vault, space), &raw) {
		return ""
	}
	return strings.ToLower(strings.TrimSpace(raw))
}

func (s *Service) ensureDefaultDoorGovernanceRule(ctx context.Context, shard string) error {
	sh := strings.TrimSpace(shard)
	if sh == "" {
		sh = "governance"
	}
	var seeded bool
	if s.latestKeyedStateFrag(PoliciesShard, kindDoorRuleSeeded, sh, &seeded) && seeded {
		return nil
	}
	// Seed base stratified L0-monotonic rule:
	// `can_unlock_door(Caller, Vault, Door) :- door_request_verified(Caller, Vault, Door), !forbid_door(Caller, Vault, Door), !revoked_device(Caller).`
	_, err := s.CommitRules(ctx, CommitRulesInput{
		Shard: sh,
		Tier:  0,
		Rules: []string{
			`can_unlock_door(Caller, Vault, Door) :- door_request_verified(Caller, Vault, Door), !forbid_door(Caller, Vault, Door), !revoked_device(Caller).`,
		},
	})
	if err != nil && !strings.Contains(strings.ToLower(err.Error()), "already") {
		return err
	}
	_ = s.appendKeyedStateFrag(ctx, PoliciesShard, kindDoorRuleSeeded, sh, true)
	return nil
}

func doorEvalShards(primary, space string) []string {
	out := make([]string, 0, 3)
	for _, raw := range []string{primary, "safety", space} {
		sh := strings.TrimSpace(raw)
		if sh != "" && ValidateShardName(sh, false) == nil && !slices.Contains(out, sh) {
			out = append(out, sh)
		}
	}
	return out
}

func (s *Service) checkDoorQueriesEntailed(ctx context.Context, shards []string, callerPub, vault, doorIdent string, queries ...string) (bool, string) {
	fact := fmt.Sprintf(`req_door_unlock(%q, %q, %q)`, callerPub, vault, doorIdent)
	for _, sh := range shards {
		for _, q := range queries {
			res, err := s.Adjudicate(ctx, AdjudicateInput{Shard: sh, QueryAtom: q, QueryFacts: []string{fact}, AuthenticatedCallerPubHex: callerPub})
			if err == nil && res != nil && res.Verdict == protocol.VerdictProven {
				return true, q
			}
		}
	}
	return false, ""
}

func (s *Service) checkDoorProhibitionEntailed(ctx context.Context, shard, space, callerPub, vault, doorIdent string) (bool, string) {
	return s.checkDoorQueriesEntailed(ctx, doorEvalShards(shard, space), callerPub, vault, doorIdent,
		fmt.Sprintf(`forbid_door(%q, %q, %q)`, callerPub, vault, doorIdent),
		fmt.Sprintf(`revoked_device(%q)`, callerPub),
	)
}

func doorActiveGrantKey(space, vault, callerPub, doorIdent string) string {
	return fmt.Sprintf("%s:%s:%s:%s", normDoorSpace(space), normDoorVault(vault, space), strings.ToLower(callerPub), doorIdent)
}

type doorGrantConsumeQuery struct {
	space             string
	vault             string
	callerPub         string
	doorIdent         string
	requestedScopeKey string
	smtRoot           string
	nowUnix           int64
}

func (s *Service) consumeApprovedDoorGrant(q doorGrantConsumeQuery) (*doorApprovedGrant, bool) {
	doorGrantMu.Lock()
	defer doorGrantMu.Unlock()

	key := doorActiveGrantKey(q.space, q.vault, q.callerPub, q.doorIdent)
	var gr doorApprovedGrant
	if !s.latestKeyedStateFrag(AccessLogShard, kindDoorActiveGrant, key, &gr) {
		return nil, false
	}
	if gr.Consumed || q.nowUnix > gr.ExpiresAt {
		return nil, false
	}
	if gr.ScopeKey != "" && gr.ScopeKey != q.requestedScopeKey {
		return nil, false
	}
	if gr.RevocationSMTRoot != "" && q.smtRoot != "" && !strings.EqualFold(gr.RevocationSMTRoot, q.smtRoot) {
		return nil, false
	}
	gr.Consumed = true
	if err := s.appendKeyedStateFrag(context.Background(), AccessLogShard, kindDoorActiveGrant, key, gr); err != nil {
		return nil, false
	}
	return &gr, true
}

// FormatDoorOTPDigest computes the 32-byte digest signed by the Owner's BRC-100 provenance key for a single-use CLI door OTP.
func FormatDoorOTPDigest(space, vault, doorIdent, nonce string, expiresUnix int64) [32]byte {
	return sha256.Sum256(core.Concat(
		[]byte(doorOTPSigDomainV1),
		core.Field([]byte(normDoorSpace(space))),
		core.Field([]byte(normDoorVault(vault, space))),
		core.Field([]byte(core.NormalizeDoorPath(doorIdent))),
		core.Field([]byte(strings.TrimSpace(nonce))),
		core.U64LE(uint64(expiresUnix)), // #nosec G115 -- positive unix expiry
	))
}

func (s *Service) verifyAndBurnOwnerOTPTicket(pinnedOwnerPubHex, space, vault, doorIdent, ticket string, nowUnix int64) bool {
	// Ticket wire format: `nktotp1.<expiresUnix>.<nonceHex>.<sigDERHex>`
	parts := strings.Split(strings.TrimSpace(ticket), ".")
	if len(parts) != 4 || parts[0] != "nktotp1" {
		return false
	}
	expUnix, err := strconv.ParseInt(parts[1], 10, 64)
	if err != nil || nowUnix > expUnix {
		return false
	}
	nonce := parts[2]
	sigHex := strings.ToLower(parts[3])
	digest := FormatDoorOTPDigest(space, vault, doorIdent, nonce, expUnix)
	if err := core.FastVerifyStrictHex(pinnedOwnerPubHex, sigHex, digest[:]); err != nil {
		return false
	}

	doorGrantMu.Lock()
	defer doorGrantMu.Unlock()
	sum := sha256.Sum256([]byte(ticket))
	burnKey := hex.EncodeToString(sum[:])
	var usedAt int64
	if s.latestKeyedStateFrag(RevocationsShard, kindDoorConsumedOTP, burnKey, &usedAt) && usedAt > 0 {
		return false // Replay blocked!
	}
	if err := s.appendKeyedStateFrag(context.Background(), RevocationsShard, kindDoorConsumedOTP, burnKey, nowUnix); err != nil {
		return false
	}
	return true
}

// AdjudicateDoorUnlock enforces the zero-trusted-boolean Glass Wall Door Gate:
//  1. Resolves server-pinned `OwnerPubHex` (rejecting attacker-supplied key substitution).
//  2. Recomputes `effectiveTop = req.Top || core.IsTopDoorKind(req.DoorKind) || req.GrantMode == "once"`.
//  3. Parses `req.RawProgressBlock` server-side to verify `NextNamesDoor`, `DoorScopeSatisfied`, ECDSA signature,
//     and monotonic `handoff_seq >= min_seq` anti-replay ratchet.
//  4. Checks L0 Mangle prohibitions (`forbid_door`, `revoked_device`).
//  5. Auto-approves ONLY standing non-top doors with a fresh BRC-100 Owner-signed `::PROGRESS` block;
//     routes Top Doors and agent-edited/unsigned/replayed handoffs into Attended `ESCALATE` (or fail-closed `DENIED` if unattended).
func (s *Service) AdjudicateDoorUnlock(ctx context.Context, in DoorAdjudicateInput) (*DoorAdjudicateResult, error) {
	space := normDoorSpace(in.Space)
	vault := normDoorVault(in.Vault, space)
	shard := strings.TrimSpace(in.Shard)
	if shard == "" {
		shard = "governance"
	}
	doorIdent := core.NormalizeDoorPath(in.DoorName)
	if doorIdent == "" {
		fail := protocol.NewInvalidRequestFailure("ERR_INVALID_DOOR_NAME", "Invalid Door Name", "Door identifier is empty.")
		return &DoorAdjudicateResult{Verdict: "DENIED", Code: "ERR_INVALID_DOOR_NAME", Reason: fail.Guidance, Failure: &fail}, ErrDoorUnlockDenied
	}
	callerPub := strings.ToLower(strings.TrimSpace(in.CallerPubHex))
	if _, _, err := core.ParseFastStrictPubKey(callerPub); err != nil {
		fail := protocol.NewInvalidRequestFailure("ERR_INVALID_CALLER_PUBKEY", "Invalid Device Key", "Caller device public key must be 33-byte compressed hex.")
		return &DoorAdjudicateResult{Verdict: "DENIED", Code: "ERR_INVALID_CALLER_PUBKEY", Reason: fail.Guidance, Failure: &fail}, ErrDoorUnlockDenied
	}
	authPub := strings.ToLower(strings.TrimSpace(in.AuthenticatedCallerPubHex))
	if authPub != "" && !in.CallerIsOperator && !strings.EqualFold(authPub, callerPub) {
		fail := protocol.NewInvalidRequestFailure("ERR_HOLDER_MISMATCH", "Device Identity Mismatch", "Authenticated BRC-104 peer key does not match callerPubHex.")
		return &DoorAdjudicateResult{Verdict: "DENIED", Code: "ERR_HOLDER_MISMATCH", Reason: fail.Guidance, Failure: &fail}, ErrHolderMismatch
	}

	pinnedOwnerPub, err := s.ResolveOrPinDoorOwnerPub(ctx, space, in.OwnerPubHex, in.CallerIsOperator)
	if err != nil {
		fail := protocol.NewPolicyBlockedFailure("ERR_DOOR_OWNER_MISMATCH", "door-provenance", "Blocked — Owner Identity Mismatch", err.Error())
		return &DoorAdjudicateResult{Verdict: "DENIED", Code: "ERR_DOOR_OWNER_MISMATCH", Reason: err.Error(), Failure: &fail}, err
	}
	if in.CallerIsOperator || (authPub != "" && strings.EqualFold(authPub, pinnedOwnerPub)) {
		s.recordLatestDoorSMTRoot(space, vault, in.RevocationSMTRoot)
	}

	if err := s.ensureDefaultDoorGovernanceRule(ctx, shard); err != nil {
		return nil, err
	}

	// Step 1: Hard L0 Mangle Prohibition Check (`forbid_door` / `revoked_device`) — NEVER escalates if forbidden!
	if forbidden, matchedAtom := s.checkDoorProhibitionEntailed(ctx, shard, space, callerPub, vault, doorIdent); forbidden {
		fail := protocol.NewPolicyBlockedFailure("ERR_DOOR_FORBIDDEN_L0", "mangle-rulebook", "Blocked by L0 Rule Prohibition",
			fmt.Sprintf("Stopped automatically by formal prohibition %s — no human approval prompt was shown.", matchedAtom))
		return &DoorAdjudicateResult{Verdict: "DENIED", Code: "ERR_DOOR_FORBIDDEN_L0", Reason: fail.Guidance, Failure: &fail}, ErrDoorUnlockDenied
	}

	nowUnix := time.Now().Unix()

	// Step 2: Check if caller holds a single-use Owner OTP (`nktotp1.*`) or a just-approved Attended Escalation grant!
	// Note: Single-use Owner OTP / Operator Escalation approval deliberately overrides `Top` and unsigned-handoff holds
	// while still passing through the full Mangle `can_unlock_door` adjudication below!
	if strings.TrimSpace(in.ApprovalTicket) != "" && s.verifyAndBurnOwnerOTPTicket(pinnedOwnerPub, space, vault, doorIdent, in.ApprovalTicket, nowUnix) {
		return s.proveAndEmitDoorVerdict(ctx, shard, space, vault, callerPub, doorIdent, "owner_otp", 0)
	}
	if gr, ok := s.consumeApprovedDoorGrant(doorGrantConsumeQuery{
		space: space, vault: vault, callerPub: callerPub, doorIdent: doorIdent,
		requestedScopeKey: canonicalScopeKey(in.RequestedScope), smtRoot: in.RevocationSMTRoot, nowUnix: nowUnix,
	}); ok {
		return s.proveAndEmitDoorVerdict(ctx, shard, space, vault, callerPub, doorIdent, "attended_escalation:"+gr.EscalationID, 0)
	}

	// Step 3: Server-side parsing of `RawProgressBlock` for Just-in-Time `next:` + `scope:` checks (Zero Trusted Booleans!).
	if strings.TrimSpace(in.RawProgressBlock) == "" {
		fail := protocol.NewPolicyBlockedFailure(
			"ERR_DOOR_NO_ACTIVE_HANDOFF",
			"jit-door-gate",
			"Blocked — No Active Handoff Task",
			fmt.Sprintf("Door @%s cannot unlock because handoff/CURRENT.md has no active ::PROGRESS block naming it.", doorIdent),
		)
		return &DoorAdjudicateResult{Verdict: "DENIED", Code: "ERR_DOOR_NO_ACTIVE_HANDOFF", Reason: fail.Guidance, Failure: &fail}, ErrDoorUnlockDenied
	}
	prog, pErr := core.ParseHandoffProgressBlock(in.RawProgressBlock)
	if pErr != nil {
		fail := protocol.NewInvalidRequestFailure("ERR_DOOR_INVALID_PROGRESS", "Malformed Handoff Progress", pErr.Error())
		return &DoorAdjudicateResult{Verdict: "DENIED", Code: "ERR_DOOR_INVALID_PROGRESS", Reason: pErr.Error(), Failure: &fail}, ErrDoorUnlockDenied
	}
	if !core.ProgressNextNamesDoor(prog.NextItems, doorIdent) {
		fail := protocol.NewPolicyBlockedFailure(
			"ERR_DOOR_NOT_IN_NEXT",
			"jit-door-gate",
			"Blocked — Door Not Named in Current Step",
			fmt.Sprintf("Door @%s is not named in any active next: item of handoff/CURRENT.md.", doorIdent),
		)
		return &DoorAdjudicateResult{Verdict: "DENIED", Code: "ERR_DOOR_NOT_IN_NEXT", Reason: fail.Guidance, Failure: &fail}, ErrDoorUnlockDenied
	}
	if !core.DoorScopeSatisfied(in.DoorScope, in.RequestedScope, prog.Scope) {
		fail := protocol.NewPolicyBlockedFailure(
			"ERR_DOOR_OUT_OF_SCOPE",
			"jit-door-gate",
			"Blocked — Door Outside Declared Task Scope",
			fmt.Sprintf("Door @%s requires scope %v, which is not authorized by the current task scope.", doorIdent, in.DoorScope),
		)
		return &DoorAdjudicateResult{Verdict: "DENIED", Code: "ERR_DOOR_OUT_OF_SCOPE", Reason: fail.Guidance, Failure: &fail}, ErrDoorUnlockDenied
	}

	// Step 4: Server-side Top-Door / require_door_approval clamping & BRC-100 ECDSA + monotonic `handoff_seq` anti-replay check!
	baseTop := in.Top || core.IsTopDoorKind(in.DoorKind) || strings.EqualFold(strings.TrimSpace(in.GrantMode), "once")
	ruleApproval := false
	if !baseTop {
		ruleApproval, _ = s.checkDoorQueriesEntailed(ctx, doorEvalShards(shard, space), callerPub, vault, doorIdent, fmt.Sprintf(`require_door_approval(%q, %q, %q)`, callerPub, vault, doorIdent))
	}
	effectiveTop := baseTop || ruleApproval
	doorHandoffSeqMu.Lock()
	minSeq := s.GetDoorHandoffMinSeq(space)
	verifiedProg, sigErr := core.VerifyFreshSignedHandoffProgress(pinnedOwnerPub, space, in.RawProgressBlock, minSeq, nowUnix)
	handoffFreshAndSigned := sigErr == nil && verifiedProg != nil
	if handoffFreshAndSigned && verifiedProg.HandoffSeq > minSeq {
		// Monotonic server-side ratchet — fail closed if persistence fails so replays remain blocked.
		if rErr := s.appendKeyedStateFrag(ctx, PoliciesShard, kindDoorHandoffMinSeq, space, verifiedProg.HandoffSeq); rErr != nil {
			doorHandoffSeqMu.Unlock()
			return nil, fmt.Errorf("judge: persist door handoff ratchet: %w", rErr)
		}
	}
	doorHandoffSeqMu.Unlock()

	// Step 5: Standing non-top door with fresh BRC-100 Owner-signed ::PROGRESS -> Automatic PROVEN!
	if !effectiveTop && handoffFreshAndSigned {
		return s.proveAndEmitDoorVerdict(ctx, shard, space, vault, callerPub, doorIdent, "signed_handoff", verifiedProg.HandoffSeq)
	}

	// Step 6: Top Door OR unsigned / agent-edited / replayed ::PROGRESS -> Attended ESCALATE (or fail-closed DENIED if unattended)!
	escKind, escReason := classifyDoorEscalation(doorIdent, in.DoorKind, baseTop, ruleApproval, sigErr)
	if s.unattendedMode || strings.TrimSpace(os.Getenv("NEKTAR_UNATTENDED")) == "1" {
		fail := protocol.NewPolicyBlockedFailure("ERR_DOOR_ESCALATION_UNATTENDED", "jit-door-gate",
			"Blocked — Attended Approval Required (Unattended Node)",
			escReason+" Node is running with NEKTAR_UNATTENDED=1, so escalation degraded fail-closed to DENIED.")
		return &DoorAdjudicateResult{Verdict: "DENIED", Code: "ERR_DOOR_ESCALATION_UNATTENDED", Reason: fail.Guidance, EscalationKind: escKind, Failure: &fail}, ErrDoorUnlockDenied
	}

	escRec, hErr := s.holdDoorUnlockEscalation(doorEscalationPayload{
		Shard: shard, Space: space, Vault: vault, CallerPubHex: callerPub, DoorIdent: doorIdent,
		DoorKind: in.DoorKind, DoorScope: in.DoorScope, RequestedScope: in.RequestedScope,
		EffectiveTop: effectiveTop, RevocationSMTRoot: strings.ToLower(strings.TrimSpace(in.RevocationSMTRoot)),
	}, escKind, escReason)
	if hErr != nil {
		return nil, hErr
	}
	return &DoorAdjudicateResult{
		Verdict: "ESCALATED_PENDING_APPROVAL", Status: "ESCALATED_PENDING_APPROVAL", Code: "ERR_DOOR_ESCALATED",
		Reason: escReason, EscalationID: escRec.ID, EscalationKind: escRec.EscalationKind, ExpiresAt: escRec.ExpiresAt,
	}, ErrDoorUnlockEscalated
}

func classifyDoorEscalation(doorIdent, doorKind string, baseTop, ruleApproval bool, sigErr error) (kind, reason string) {
	isReplay := errors.Is(sigErr, core.ErrHandoffSeqReplay) || errors.Is(sigErr, core.ErrHandoffExpired)
	switch {
	case baseTop && sigErr != nil:
		return "top_door_and_unsigned_handoff", fmt.Sprintf("Crown-jewel door @%s (%s) requires operator approval AND handoff/CURRENT.md lacks a fresh BRC-100 owner signature.", doorIdent, doorKind)
	case baseTop:
		return "top_door", fmt.Sprintf("Crown-jewel Top Door @%s (%s) never unlocks from standing grants and requires attended operator approval.", doorIdent, doorKind)
	case ruleApproval:
		return "rule_door_approval", fmt.Sprintf("Vault policy rule requires attended approval or single-use Owner OTP before unlocking @%s.", doorIdent)
	case isReplay:
		return "replayed_handoff_door", fmt.Sprintf("Handoff ::PROGRESS naming @%s carries a stale or expired handoff_seq signature (anti-replay hold).", doorIdent)
	default:
		return "unsigned_handoff_door", fmt.Sprintf("Handoff next: item naming @%s has not been signed by the Owner (BRC-100) — held to prevent prompt-injection self-authorization.", doorIdent)
	}
}

func (s *Service) holdDoorUnlockEscalation(payload doorEscalationPayload, escKind, escReason string) (*store.BRC181EscalationRecord, error) {
	raw, err := json.Marshal(payload)
	if err != nil {
		return nil, err
	}
	sum := sha256.Sum256(raw)
	now := time.Now().Unix()
	dest := fmt.Sprintf("bsecret://%s/%s", payload.Vault, payload.DoorIdent)
	if len(payload.DoorScope) > 0 {
		dest += fmt.Sprintf(" [scope:%s]", strings.Join(payload.DoorScope, ","))
	}
	var idBytes [8]byte
	_, _ = rand.Read(idBytes[:])
	rec := store.BRC181EscalationRecord{
		ID:               "esc-" + hex.EncodeToString(idBytes[:]),
		Kind:             "door_unlock",
		Status:           "pending",
		VaultID:          payload.Vault,
		AccountID:        0,
		OriginToken:      payload.CallerPubHex,
		Shard:            payload.Shard,
		EscalationKind:   escKind,
		EscalationReason: escReason,
		AmountSats:       0,
		FeeSats:          0,
		DestSummary:      dest,
		PolicyDigestHex:  payload.RevocationSMTRoot,
		RequestSHA256:    hex.EncodeToString(sum[:]),
		RequestJSON:      raw, // Secret-free metadata only; scrubbed to `{}` on decision!
		CreatedAt:        now,
		ExpiresAt:        now + defaultBRC181EscalationTTLSec,
	}
	if err := s.db.CreateBRC181Escalation(rec); err != nil {
		return nil, err
	}
	s.publishWalletEvent("brc181_escalation_created", map[string]any{
		"escalationId": rec.ID,
		"vaultId":      rec.VaultID,
		"kind":         rec.EscalationKind,
		"door":         payload.DoorIdent,
	})
	return &rec, nil
}

func (s *Service) proveAndEmitDoorVerdict(
	ctx context.Context,
	shard, space, vault, callerPub, doorIdent, authBasis string,
	handoffSeq uint64,
) (*DoorAdjudicateResult, error) {
	if _, err := s.AssertFact(ctx, AssertFactInput{
		Shard:      shard,
		Tier:       0,
		Atoms:      []string{fmt.Sprintf(`door_request_verified(%q, %q, %q)`, callerPub, vault, doorIdent)},
		Annotation: fmt.Sprintf("basis=%s space=%s", authBasis, space),
	}); err != nil {
		return nil, err
	}

	qAtom := fmt.Sprintf(`can_unlock_door(%q, %q, %q)`, callerPub, vault, doorIdent)
	pAtom := fmt.Sprintf(`forbid_door(%q, %q, %q)`, callerPub, vault, doorIdent)
	adjRes, err := s.Adjudicate(ctx, AdjudicateInput{
		Shard:                     shard,
		QueryAtom:                 qAtom,
		ProhibitionQueryAtom:      pAtom,
		QueryFacts:                []string{fmt.Sprintf(`req_door_unlock(%q, %q, %q)`, callerPub, vault, doorIdent)},
		AuthenticatedCallerPubHex: callerPub,
		ContextAttrs: map[string]string{
			"door_space": space,
			"door_vault": vault,
			"door_name":  doorIdent,
			"auth_basis": authBasis,
		},
	})
	if err != nil {
		return nil, err
	}
	if adjRes.Verdict != protocol.VerdictProven {
		fail := protocol.NewPolicyBlockedFailure("ERR_DOOR_NOT_PROVEN", "mangle-rulebook", "Blocked by Rules", fmt.Sprintf("Rules (:18420) verdict: %s", adjRes.Verdict))
		return &DoorAdjudicateResult{
			Verdict:      string(adjRes.Verdict),
			Code:         "ERR_DOOR_NOT_PROVEN",
			Reason:       fail.Guidance,
			ReceiptToken: adjRes.ReceiptToken,
			Adjudication: adjRes,
			Failure:      &fail,
		}, ErrDoorUnlockDenied
	}
	return &DoorAdjudicateResult{
		Verdict:      "PROVEN",
		Status:       "PROVEN",
		ReceiptToken: adjRes.ReceiptToken,
		HandoffSeq:   handoffSeq,
		Adjudication: adjRes,
	}, nil
}

func (s *Service) reenterDoorUnlockEscalation(
	ctx context.Context,
	rec *store.BRC181EscalationRecord,
	finalize escalationFinalizer,
) *EscalationDecisionResult {
	var payload doorEscalationPayload
	if err := json.Unmarshal(rec.RequestJSON, &payload); err != nil {
		fail := protocol.NewInvalidRequestFailure("ERR_MALFORMED_REQUEST", "Invalid Held Door Request", "Could not decode held door unlock payload.")
		fail.EscalationID = rec.ID
		return finalize("approved_rejected_on_reentry", "", err.Error(), &fail, nil, nil)
	}

	// Drift guard: if the vault's 256-bit device RevocationSMTRoot changed while waiting (e.g. device revoked!), fail closed!
	if curSMT := s.latestDoorSMTRoot(payload.Space, payload.Vault); rec.PolicyDigestHex != "" && (curSMT == "" || !strings.EqualFold(curSMT, rec.PolicyDigestHex)) {
		fail := protocol.NewPolicyBlockedFailure(
			"ERR_DOOR_SMT_DRIFTED",
			"borg-revocation-smt",
			"Blocked — Device Revocation State Changed While Waiting",
			"The vault's enrolled/revoked device tree rotated while this door request was waiting. The agent must submit a fresh request.",
		)
		fail.EscalationID = rec.ID
		return finalize("approved_rejected_on_reentry", "", "revocation SMT root drifted while pending", &fail, nil, nil)
	}

	if err := s.ensureDefaultDoorGovernanceRule(ctx, payload.Shard); err != nil {
		fail := protocol.NewPolicyBlockedFailure("ERR_DOOR_RECHECK_FAILED", "mangle-rulebook", "Blocked on Re-Check", err.Error())
		fail.EscalationID = rec.ID
		return finalize("approved_rejected_on_reentry", "", err.Error(), &fail, nil, nil)
	}
	if forbidden, matchedAtom := s.checkDoorProhibitionEntailed(ctx, payload.Shard, payload.Space, payload.CallerPubHex, payload.Vault, payload.DoorIdent); forbidden {
		fail := protocol.NewPolicyBlockedFailure(
			"ERR_DOOR_FORBIDDEN_L0",
			"mangle-rulebook",
			"Blocked by Rules on Re-Check",
			fmt.Sprintf("Prohibition %s became active before approval completed.", matchedAtom),
		)
		fail.EscalationID = rec.ID
		return finalize("approved_rejected_on_reentry", "", fail.Guidance, &fail, nil, nil)
	}

	doorRes, dErr := s.proveAndEmitDoorVerdict(ctx, payload.Shard, payload.Space, payload.Vault, payload.CallerPubHex, payload.DoorIdent, "operator_approved:"+rec.ID, 0)
	if dErr != nil || doorRes == nil || doorRes.Verdict != "PROVEN" {
		errStr := "door re-adjudication not PROVEN"
		if dErr != nil {
			errStr = dErr.Error()
		}
		fail := protocol.NewPolicyBlockedFailure("ERR_DOOR_NOT_PROVEN", "mangle-rulebook", "Blocked by Rules on Re-Check", errStr)
		fail.EscalationID = rec.ID
		return finalize("approved_rejected_on_reentry", "", errStr, &fail, nil, nil)
	}

	doorGrantMu.Lock()
	grant := doorApprovedGrant{
		EscalationID:      rec.ID,
		Space:             payload.Space,
		Vault:             payload.Vault,
		CallerPubHex:      payload.CallerPubHex,
		DoorIdent:         payload.DoorIdent,
		ScopeKey:          canonicalScopeKey(payload.RequestedScope),
		RevocationSMTRoot: payload.RevocationSMTRoot,
		ReceiptToken:      doorRes.ReceiptToken,
		ExpiresAt:         time.Now().Unix() + defaultDoorGrantTTLSec,
		Consumed:          false,
	}
	if gErr := s.appendKeyedStateFrag(ctx, AccessLogShard, kindDoorActiveGrant, doorActiveGrantKey(payload.Space, payload.Vault, payload.CallerPubHex, payload.DoorIdent), grant); gErr != nil {
		doorGrantMu.Unlock()
		fail := protocol.NewPolicyBlockedFailure("ERR_DOOR_GRANT_PERSIST_FAILED", "door-grant", "Blocked — Could Not Persist Grant", gErr.Error())
		fail.EscalationID = rec.ID
		return finalize("approved_rejected_on_reentry", "", gErr.Error(), &fail, nil, nil)
	}
	doorGrantMu.Unlock()

	return finalize("approved_executed", doorRes.ReceiptToken, "", nil, nil, nil)
}
