package judge

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"github.com/kryptokrates/nektar-core/store"
	"strings"
	"time"

	"github.com/kryptokrates/nektar-core/protocol"
)

const defaultBRC181EscalationTTLSec = 15 * 60 // 15 minutes fail-closed hold

// ErrEscalationNotPending is returned when an operator attempts to decide an escalation
// that was already decided, expired, or never existed.
var ErrEscalationNotPending = errors.New("judge: escalation is not pending")

func (s *Service) publishWalletEvent(kind string, payload map[string]any) {
	s.mu.RLock()
	bus := s.bus
	s.mu.RUnlock()
	if bus != nil {
		bus.Publish("wallet:brc181", kind, payload)
	}
}

func newEscalationID() string {
	var b [8]byte
	_, _ = rand.Read(b[:])
	return "esc-" + hex.EncodeToString(b[:])
}

// ListBRC181Escalations expires stale pending referrals and returns sanitized summary rows
// (RequestJSON is never loaded or exposed to HTTP callers).
func (s *Service) ListBRC181Escalations(status, vaultID string, limit int) ([]store.BRC181EscalationRecord, error) {
	if s == nil || s.db == nil {
		return []store.BRC181EscalationRecord{}, nil
	}
	_, _ = s.db.ExpireStaleBRC181Escalations(time.Now().Unix())
	return s.db.ListBRC181Escalations(strings.TrimSpace(status), strings.TrimSpace(vaultID), limit)
}

// PendingBRC181EscalationCount returns the count of active unexpired attended escalations.
func (s *Service) PendingBRC181EscalationCount() int {
	if s == nil || s.db == nil {
		return 0
	}
	now := time.Now().Unix()
	_, _ = s.db.ExpireStaleBRC181Escalations(now)
	return s.db.CountPendingBRC181Escalations(now)
}

// EscalationDecisionResult summarizes the attended operator's decision and re-check outcome
// for held Secret Door (`door_unlock`) and iLang (`ilang_judge`) escalations.
type EscalationDecisionResult struct {
	Status     string                        `json:"status"` // approved_executed | approved_rejected_on_reentry | denied
	Escalation store.BRC181EscalationRecord  `json:"escalation"`
	Failure    *protocol.FailurePresentation `json:"failure,omitempty"`
}

type escalationFinalizer func(status, txid, errMsg string, failure *protocol.FailurePresentation, _ any, _ any) *EscalationDecisionResult

// DecideBRC181Escalation atomically claims a pending escalation (`status='deciding'`), scrubs raw
// payload data on every terminal transition, and on approval re-checks drift guards for
// `door_unlock` and `ilang_judge` referrals.
func (s *Service) DecideBRC181Escalation(ctx context.Context, id string, approve bool, note string) (*EscalationDecisionResult, error) {
	cleanID := strings.TrimSpace(id)
	if cleanID == "" {
		return nil, errors.New("judge: escalation id is required")
	}
	now := time.Now().Unix()
	_, _ = s.db.ExpireStaleBRC181Escalations(now)

	rec, claimed, err := s.db.ClaimBRC181EscalationForDecision(cleanID, now)
	if err != nil {
		return nil, err
	}
	if !claimed || rec == nil {
		return nil, ErrEscalationNotPending
	}
	cleanNote := strings.TrimSpace(note)

	finalize := func(status, txid, errMsg string, failure *protocol.FailurePresentation, _ any, _ any) *EscalationDecisionResult {
		decidedAt := time.Now().Unix()
		_ = s.db.FinalizeBRC181Escalation(rec.ID, status, txid, errMsg, cleanNote, decidedAt)
		rec.Status = status
		rec.ResultTxID = txid
		rec.ResultError = errMsg
		rec.OperatorNote = cleanNote
		rec.DecidedAt = decidedAt
		rec.RequestJSON = nil
		s.publishWalletEvent("brc181_escalation_decided", map[string]any{
			"escalationId": rec.ID,
			"vaultId":      rec.VaultID,
			"status":       status,
			"txid":         txid,
		})
		return &EscalationDecisionResult{Status: status, Escalation: *rec, Failure: failure}
	}

	declineDetails := map[string]string{
		"door_unlock": "An operator explicitly declined this escalated door unlock request. The secret remained sealed in bsecret://.",
		"ilang_judge": "An operator explicitly declined this escalated iLang judgment referral. No PROVEN receipt was issued.",
		"gate_strict": "An operator explicitly declined this strict Glass Wall tool request. No PROVEN receipt was issued.",
		"gate_quorum": "An operator explicitly declined this approval-gated rule request.",
	}
	if !approve {
		detail := declineDetails[rec.Kind]
		if detail == "" {
			detail = "An operator explicitly declined this escalated request."
		}
		fail := protocol.NewPermissionDeniedFailure("ERR_OPERATOR_DECLINED", "Declined by Operator", detail)
		fail.EscalationID = rec.ID
		fail.VaultID = rec.VaultID
		return finalize("denied", "", "operator declined", &fail, nil, nil), nil
	}

	sum := sha256.Sum256(rec.RequestJSON)
	if !strings.EqualFold(hex.EncodeToString(sum[:]), rec.RequestSHA256) {
		fail := protocol.NewInvalidRequestFailure("ERR_ESCALATION_INTEGRITY", "Held Request Integrity Mismatch", "The held payload failed integrity validation and was discarded.")
		fail.EscalationID = rec.ID
		return finalize("approved_rejected_on_reentry", "", "held payload sha256 mismatch", &fail, nil, nil), nil
	}

	switch rec.Kind {
	case "door_unlock":
		return s.reenterDoorUnlockEscalation(ctx, rec, finalize), nil
	case "ilang_judge":
		return s.reenterILangJudgeEscalation(ctx, rec, finalize), nil
	case "gate_strict":
		return s.reenterGateStrictEscalation(ctx, rec, finalize), nil
	case "gate_quorum":
		return s.reenterGateQuorumEscalation(ctx, rec, finalize), nil
	default:
		fail := protocol.NewInvalidRequestFailure("ERR_UNSUPPORTED_ESCALATION_KIND", "Unsupported Escalation Kind", "Only door_unlock, ilang_judge, gate_strict, and gate_quorum operator escalations are supported.")
		fail.EscalationID = rec.ID
		return finalize("approved_rejected_on_reentry", "", "unsupported escalation kind: "+rec.Kind, &fail, nil, nil), nil
	}
}
