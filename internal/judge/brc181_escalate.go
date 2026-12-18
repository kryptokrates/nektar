package judge

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/bsv-blockchain/go-sdk/script"

	"github.com/kryptokrates/nektar-core/contracts"
	"github.com/kryptokrates/nektar-core/core"
	"github.com/kryptokrates/nektar-core/store"
	"github.com/kryptokrates/nektar/internal/spendpolicy"
	"github.com/kryptokrates/nektar/internal/vault"
)

const defaultBRC181EscalationTTLSec = 15 * 60 // 15 minutes fail-closed hold

type vaultCosignEscalationPayload struct {
	Input             CosignVaultSpendInput `json:"input"`
	ExpectedInputTxID string                `json:"expectedInputTxid"`
	ExpectedInputVout uint32                `json:"expectedInputVout"`
}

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

func (s *Service) holdVaultCosignEscalation(
	vRec *SpendVaultRecord,
	in CosignVaultSpendInput,
	parsed *vault.ParsedSpendTx,
	verdict spendpolicy.DecisionVerdict,
) (*store.BRC181EscalationRecord, error) {
	raw, err := json.Marshal(vaultCosignEscalationPayload{
		Input:             in,
		ExpectedInputTxID: vRec.TxID,
		ExpectedInputVout: vRec.Vout,
	})
	if err != nil {
		return nil, err
	}
	sum := sha256.Sum256(raw)
	now := time.Now().Unix()
	escKind := string(verdict.EscalationKind)
	if escKind == "" {
		escKind = string(spendpolicy.EscalateOverPerTx)
	}
	rec := store.BRC181EscalationRecord{
		ID:               newEscalationID(),
		Kind:             "vault_cosign",
		Status:           "pending",
		VaultID:          vRec.ID,
		AccountID:        vRec.SpendPolicyAccountID,
		OriginToken:      vRec.AgentPubHex,
		Shard:            vRec.Shard,
		EscalationKind:   escKind,
		EscalationReason: verdict.Reason,
		AmountSats:       int64(parsed.ExternalSats), // #nosec G115 -- validated <= vault.BalanceSats
		FeeSats:          int64(parsed.ImpliedFee),   // #nosec G115 -- validated <= maxFeeSats
		DestSummary:      parsed.DestAddress,
		PolicyDigestHex:  vRec.SpendPolicyDigestHex,
		RequestSHA256:    hex.EncodeToString(sum[:]),
		RequestJSON:      raw,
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
	})
	return &rec, nil
}

func (s *Service) holdAutonomousActionEscalation(
	in AutonomousActionInput,
	policyDigestHex string,
	verdict spendpolicy.DecisionVerdict,
) (*store.BRC181EscalationRecord, error) {
	raw, err := json.Marshal(in)
	if err != nil {
		return nil, err
	}
	sum := sha256.Sum256(raw)
	now := time.Now().Unix()
	escKind := string(verdict.EscalationKind)
	if escKind == "" {
		escKind = string(spendpolicy.EscalateOverPerTx)
	}
	destSummary := strings.Join(verdict.CanonicalDests, ", ")
	if len(verdict.OffAllowlistDests) > 0 {
		destSummary = strings.Join(verdict.OffAllowlistDests, ", ")
	}
	rec := store.BRC181EscalationRecord{
		ID:               newEscalationID(),
		Kind:             "autonomous_action",
		Status:           "pending",
		AccountID:        in.AccountID,
		OriginToken:      in.OriginToken,
		EscalationKind:   escKind,
		EscalationReason: verdict.Reason,
		AmountSats:       verdict.TotalPayout,
		FeeSats:          verdict.FeeSats,
		DestSummary:      destSummary,
		PolicyDigestHex:  policyDigestHex,
		RequestSHA256:    hex.EncodeToString(sum[:]),
		RequestJSON:      raw,
		CreatedAt:        now,
		ExpiresAt:        now + defaultBRC181EscalationTTLSec,
	}
	if err := s.db.CreateBRC181Escalation(rec); err != nil {
		return nil, err
	}
	s.publishWalletEvent("brc181_escalation_created", map[string]any{
		"escalationId": rec.ID,
		"accountId":    rec.AccountID,
		"kind":         rec.EscalationKind,
	})
	return &rec, nil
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

// UncertainBRC181ReservationCount counts held reservations flagged Uncertain across all BRC-181 allowances.
func (s *Service) UncertainBRC181ReservationCount() int {
	if s == nil || s.db == nil {
		return 0
	}
	blobs, err := s.db.ListBRC181AllowanceStates()
	if err != nil {
		return 0
	}
	count := 0
	for _, raw := range blobs {
		var st struct {
			HeldReservations map[uint64]spendpolicy.HeldReservation `json:"heldReservations"`
		}
		if json.Unmarshal(raw, &st) == nil {
			for _, hr := range st.HeldReservations {
				if hr.Uncertain {
					count++
				}
			}
		}
	}
	return count
}

// EscalationDecisionResult summarizes the attended operator's decision and Check-1 re-entry outcome.
type EscalationDecisionResult struct {
	Status           string                    `json:"status"` // approved_executed | approved_rejected_on_reentry | denied | uncertain
	Escalation       store.BRC181EscalationRecord `json:"escalation"`
	VaultResult      *CosignVaultSpendResult   `json:"vaultResult,omitempty"`
	AutonomousResult *AutonomousActionResult   `json:"autonomousResult,omitempty"`
	Failure          *core.FailurePresentation `json:"failure,omitempty"`
}

// DecideBRC181Escalation atomically claims a pending escalation (`status='deciding'`), scrubs raw
// KeyRing seeds on every terminal transition, and on approval re-enters the full BRC-181 pipeline
// at Check 1 after enforcing policy-digest and vault-UTXO drift guards.
func (s *Service) DecideBRC181Escalation(ctx context.Context, id string, approve bool, note string) (*EscalationDecisionResult, error) {
	cleanID := strings.TrimSpace(id)
	if cleanID == "" {
		return nil, errors.New("memory: escalation id is required")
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

	finalize := func(status, txid, errMsg string, failure *core.FailurePresentation, vr *CosignVaultSpendResult, ar *AutonomousActionResult) *EscalationDecisionResult {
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
		return &EscalationDecisionResult{
			Status:           status,
			Escalation:       *rec,
			VaultResult:      vr,
			AutonomousResult: ar,
			Failure:          failure,
		}
	}

	if !approve {
		title := "Declined by Operator"
		detail := "An operator explicitly declined this escalated spend request. No funds were moved and it will not retry automatically."
		switch rec.Kind {
		case "door_unlock":
			detail = "An operator explicitly declined this escalated door unlock request. The secret remained sealed in bsecret://."
		case "ilang_judge":
			detail = "An operator explicitly declined this escalated iLang judgment referral. No PROVEN receipt was issued."
		}
		fail := core.NewPermissionDeniedFailure(
			"ERR_OPERATOR_DECLINED",
			title,
			detail,
		)
		fail.EscalationID = rec.ID
		fail.VaultID = rec.VaultID
		return finalize("denied", "", "operator declined", &fail, nil, nil), nil
	}

	// Verify integrity of stored request payload before Check-1 re-entry.
	sum := sha256.Sum256(rec.RequestJSON)
	if !strings.EqualFold(hex.EncodeToString(sum[:]), rec.RequestSHA256) {
		fail := core.NewInvalidRequestFailure("ERR_ESCALATION_INTEGRITY", "Held Request Integrity Mismatch", "The held payload failed integrity validation and was discarded.")
		fail.EscalationID = rec.ID
		return finalize("approved_rejected_on_reentry", "", "held payload sha256 mismatch", &fail, nil, nil), nil
	}

	if rec.Kind == "door_unlock" {
		return s.reenterDoorUnlockEscalation(ctx, rec, finalize), nil
	}
	if rec.Kind == "ilang_judge" {
		return s.reenterILangJudgeEscalation(ctx, rec, finalize), nil
	}

	// Drift guard #1: verify the active BRC-181 policy digest has NOT changed since the request was held.
	al, alErr := s.getOrLoadAllowance(ctx, rec.AccountID, rec.OriginToken, nil)
	if alErr != nil {
		fail := core.NewPolicyBlockedFailure("ERR_BRC181_POLICY_REJECTED", "brc181-spend-policy", "Blocked by Spend Policy", "Could not load active spend policy for re-check: "+alErr.Error())
		fail.EscalationID = rec.ID
		return finalize("approved_rejected_on_reentry", "", alErr.Error(), &fail, nil, nil), nil
	}
	if curDigest := al.Snapshot(0).PolicyDigestHex; !strings.EqualFold(curDigest, rec.PolicyDigestHex) {
		fail := core.NewPolicyBlockedFailure(
			"ERR_ESCALATION_POLICY_CHANGED",
			"brc181-spend-policy",
			"Blocked — Spend Policy Changed While Waiting",
			"The vault's signed spend policy changed while this request was waiting. The agent must submit a fresh request under the active policy.",
		)
		fail.EscalationID = rec.ID
		fail.VaultID = rec.VaultID
		return finalize("approved_rejected_on_reentry", "", ErrEscalationPolicyChanged.Error(), &fail, nil, nil), nil
	}

	waivers := &spendpolicy.EscalationWaivers{
		ApprovalID:        rec.ID,
		AllowOverPerTx:    rec.EscalationKind == string(spendpolicy.EscalateOverPerTx) || rec.EscalationKind == string(spendpolicy.EscalateBoth),
		AllowOffAllowlist: rec.EscalationKind == string(spendpolicy.EscalateOffAllowlist) || rec.EscalationKind == string(spendpolicy.EscalateBoth),
	}

	if rec.Kind == "vault_cosign" {
		return s.reenterVaultCosignEscalation(ctx, rec, waivers, finalize), nil
	}
	return s.reenterAutonomousEscalation(ctx, rec, waivers, finalize), nil
}

type escalationFinalizer func(status, txid, errMsg string, failure *core.FailurePresentation, vr *CosignVaultSpendResult, ar *AutonomousActionResult) *EscalationDecisionResult

func (s *Service) reenterVaultCosignEscalation(
	ctx context.Context,
	rec *store.BRC181EscalationRecord,
	waivers *spendpolicy.EscalationWaivers,
	finalize escalationFinalizer,
) *EscalationDecisionResult {
	var payload vaultCosignEscalationPayload
	if err := json.Unmarshal(rec.RequestJSON, &payload); err != nil {
		fail := core.NewInvalidRequestFailure("ERR_MALFORMED_REQUEST", "Invalid Held Transaction", "Could not decode held vault spend payload.")
		fail.EscalationID = rec.ID
		return finalize("approved_rejected_on_reentry", "", err.Error(), &fail, nil, nil)
	}
	// Drift guard #2: verify vault UTXO outpoint has NOT moved while pending.
	vault, vErr := s.GetSpendVault(rec.VaultID)
	if vErr != nil || vault.Spent || !strings.EqualFold(vault.TxID, payload.ExpectedInputTxID) || vault.Vout != payload.ExpectedInputVout {
		fail := core.NewInvalidRequestFailure(
			"ERR_ESCALATION_VAULT_DRIFTED",
			"Vault Balance Changed While Waiting",
			"Another spend updated this vault's UTXO while this approval was pending. The agent must rebuild and re-sign a fresh transaction against the current balance.",
		)
		fail.EscalationID = rec.ID
		fail.VaultID = rec.VaultID
		if vault != nil {
			bal := vault.BalanceSats
			fail.BalanceSats = &bal
		}
		return finalize("approved_rejected_on_reentry", "", ErrEscalationVaultDrifted.Error(), &fail, nil, nil)
	}

	// Normative BRC-181 §5.2 Check-1 re-entry (Checks 1..10 + §5.3 fee + Mangle §5.4 + Chronicle VM + broadcast)!
	vr, cosignErr := s.cosignVaultSpendWithWaivers(ctx, payload.Input, waivers)
	if cosignErr == nil {
		txid := ""
		if vr != nil {
			txid = vr.TxID
		}
		return finalize("approved_executed", txid, "", nil, vr, nil)
	}
	if errors.Is(cosignErr, spendpolicy.ErrBroadcastUncertain) {
		txid := ""
		var balPtr *uint64
		var resSeq uint64
		if vr != nil {
			txid = vr.TxID
			bal := vr.RemainingSats
			balPtr = &bal
			resSeq = vr.ReservationSeq
		}
		fail := core.NewUncertainDeliveryFailure(txid, rec.VaultID, balPtr, resSeq)
		fail.EscalationID = rec.ID
		return finalize("uncertain", txid, cosignErr.Error(), &fail, vr, nil)
	}
	source, title, code := "brc181-spend-policy", "Blocked by Spend Policy on Re-Check", "ERR_BRC181_POLICY_REJECTED"
	if errors.Is(cosignErr, ErrVaultSpendNotProven) {
		source, title, code = "mangle-rulebook", "Blocked by Rulebook on Re-Check", "ERR_SPEND_NOT_PROVEN"
	}
	fail := core.NewPolicyBlockedFailure(
		code,
		source,
		title,
		"Your approval cleared the escalated threshold, but a remaining safety check blocked the spend when re-evaluating against current limits.",
	)
	fail.EscalationID = rec.ID
	fail.VaultID = rec.VaultID
	return finalize("approved_rejected_on_reentry", "", cosignErr.Error(), &fail, vr, nil)
}

func (s *Service) reenterAutonomousEscalation(
	ctx context.Context,
	rec *store.BRC181EscalationRecord,
	waivers *spendpolicy.EscalationWaivers,
	finalize escalationFinalizer,
) *EscalationDecisionResult {
	var actIn AutonomousActionInput
	if err := json.Unmarshal(rec.RequestJSON, &actIn); err != nil {
		fail := core.NewInvalidRequestFailure("ERR_MALFORMED_REQUEST", "Invalid Held Action", "Could not decode held autonomous spend payload.")
		fail.EscalationID = rec.ID
		return finalize("approved_rejected_on_reentry", "", err.Error(), &fail, nil, nil)
	}
	ar, actErr := s.executeAutonomousPolicyActionWithWaivers(ctx, actIn, waivers)
	if actErr == nil {
		txid := ""
		if ar != nil {
			txid = ar.TxID
		}
		return finalize("approved_executed", txid, "", nil, nil, ar)
	}
	if errors.Is(actErr, spendpolicy.ErrBroadcastUncertain) {
		txid := ""
		var resSeq uint64
		if ar != nil {
			txid = ar.TxID
			resSeq = ar.ReservationSeq
		}
		fail := core.NewUncertainDeliveryFailure(txid, "", nil, resSeq)
		fail.EscalationID = rec.ID
		return finalize("uncertain", txid, actErr.Error(), &fail, nil, ar)
	}
	fail := core.NewPolicyBlockedFailure(
		"ERR_BRC181_POLICY_REJECTED",
		"brc181-spend-policy",
		"Blocked by Spend Policy on Re-Check",
		"Your approval cleared the escalated threshold, but another limit blocked the spend on Check-1 re-entry.",
	)
	fail.EscalationID = rec.ID
	return finalize("approved_rejected_on_reentry", "", actErr.Error(), &fail, nil, ar)
}

// VaultReconcileResult reports the safe chain-checked outcome of reconciling an uncertain BRC-181 reservation.
type VaultReconcileResult struct {
	VaultID     string                         `json:"vaultId"`
	Seq         uint64                         `json:"seq"`
	TxID        string                         `json:"txid,omitempty"`
	Outcome     string                         `json:"outcome"` // confirmed_on_chain | not_found_rolled_back | still_uncertain | already_reconciled
	ChainStatus string                         `json:"chainStatus,omitempty"`
	Manual      bool                           `json:"manual,omitempty"`
	Vault       *SpendVaultRecord              `json:"vault,omitempty"`
	Allowance   *spendpolicy.AllowanceSnapshot `json:"allowance,omitempty"`
	Failure     *core.FailurePresentation      `json:"failure,omitempty"`
}

// ReconcileVaultReservation checks chain/broadcaster state for an uncertain BRC-181 reservation
// before releasing coins or rolling back debits. When manualConfirm is nil (default), reconciliation
// strictly fails closed (`still_uncertain`) unless the network confirms or definitively rejects txid.
func (s *Service) ReconcileVaultReservation(ctx context.Context, vaultID string, seq uint64, manualConfirm *bool) (*VaultReconcileResult, error) {
	vid := strings.TrimSpace(vaultID)
	if vid == "" {
		return nil, errors.New("memory: vaultId is required")
	}
	unlock := s.lockVault(vid)
	defer unlock()

	vault, err := s.GetSpendVault(vid)
	if err != nil {
		return nil, err
	}
	if vault.SpendPolicyEnvelope == nil {
		return nil, fmt.Errorf("memory: vault %q has no attached BRC-181 spend policy", vault.ID)
	}
	al, err := s.getOrLoadAllowance(ctx, vault.SpendPolicyAccountID, vault.AgentPubHex, nil)
	if err != nil {
		return nil, err
	}
	hr, ok := al.GetHeldReservation(seq)
	if !ok {
		snap := al.Snapshot(5 * time.Minute)
		return &VaultReconcileResult{
			VaultID:   vault.ID,
			Seq:       seq,
			Outcome:   "already_reconciled",
			Vault:     vault,
			Allowance: &snap,
		}, nil
	}

	known, confirmed, chainStatus := s.resolveReservationChainState(ctx, hr.TxID, manualConfirm)
	if !known {
		bal := vault.BalanceSats
		fail := core.NewUncertainDeliveryFailure(hr.TxID, vault.ID, &bal, seq)
		snap := al.Snapshot(5 * time.Minute)
		return &VaultReconcileResult{
			VaultID:     vault.ID,
			Seq:         seq,
			TxID:        hr.TxID,
			Outcome:     "still_uncertain",
			ChainStatus: chainStatus,
			Vault:       vault,
			Allowance:   &snap,
			Failure:     &fail,
		}, nil
	}

	if err := al.ReconcileReservation(seq, confirmed); err != nil {
		return nil, err
	}
	outcome := "not_found_rolled_back"
	if confirmed {
		outcome = "confirmed_on_chain"
		if err := s.applyConfirmedVaultRollforward(vault, hr); err != nil {
			return nil, fmt.Errorf("memory: persist confirmed vault rollforward: %w", err)
		}
	}
	snap := al.Snapshot(5 * time.Minute)
	s.publishWalletEvent("vault_reconciled", map[string]any{
		"vaultId": vault.ID,
		"seq":     seq,
		"outcome": outcome,
	})
	return &VaultReconcileResult{
		VaultID:     vault.ID,
		Seq:         seq,
		TxID:        hr.TxID,
		Outcome:     outcome,
		ChainStatus: chainStatus,
		Manual:      manualConfirm != nil,
		Vault:       vault,
		Allowance:   &snap,
	}, nil
}

func (s *Service) resolveReservationChainState(ctx context.Context, txid string, manualConfirm *bool) (known, confirmed bool, chainStatus string) {
	if manualConfirm != nil {
		if *manualConfirm {
			return true, true, "MANUAL_CONFIRMED"
		}
		return true, false, "MANUAL_ROLLBACK"
	}
	if strings.TrimSpace(txid) == "" {
		return false, false, ""
	}
	if mp, _, mined, pErr := s.port.ProofChecked(ctx, txid); pErr == nil && mined && mp != nil {
		return true, true, "MINED"
	}
	for _, src := range s.port.AcceptanceStatusSources() {
		st, sErr := src.Status(ctx, txid)
		if sErr != nil || st == nil {
			continue
		}
		up := strings.ToUpper(strings.TrimSpace(st.TxStatus))
		chainStatus = up
		switch up {
		case "MINED", "SEEN_ON_NETWORK", "SEEN_IN_ORPHAN_MEMPOOL", "ACCEPTED_BY_NETWORK", "STORED", "CONFIRMED":
			return true, true, up
		case "REJECTED", "DOUBLE_SPEND_ATTEMPTED", "NOT_FOUND", "INVALID":
			return true, false, up
		}
	}
	return false, false, chainStatus
}

func (s *Service) applyConfirmedVaultRollforward(vault *SpendVaultRecord, hr spendpolicy.HeldReservation) error {
	if hr.TxID == "" || strings.EqualFold(vault.TxID, hr.TxID) {
		return nil
	}
	vault.SpendCount++
	vault.UpdatedAt = time.Now().Unix()
	if hr.ChangeSats > 0 {
		vault.TxID = hr.TxID
		vault.Vout = uint32(hr.ChangeVout) // #nosec G115 -- changeVout is 0 or 1
		vault.BalanceSats = hr.ChangeSats
		if hr.SignedBeefHex != "" {
			vault.BeefHex = hr.SignedBeefHex
		}
		vault.Spent = false
	} else {
		vault.BalanceSats = 0
		vault.Spent = true
	}
	return s.vaults.Save(vault)
}

// SignVaultPolicyInput is the operator-friendly payload used by the Console/API to preview
// BRC-181 §8 widened-bounds diffs and sign+attach a PolicyRecord inside internal/wallet.
type SignVaultPolicyInput struct {
	AccountID            int64    `json:"accountId,omitempty"`
	PerTxCap             int64    `json:"perTxCap"`
	PeriodCap            int64    `json:"periodCap"`
	PeriodWindowS        int64    `json:"periodWindowS,omitempty"`
	TotalBudget          int64    `json:"totalBudget"`
	MaxFee               int64    `json:"maxFee"`
	RateLimit            int64    `json:"rateLimit,omitempty"`
	RateWindowS          int64    `json:"rateWindowS,omitempty"`
	ExpiryEpoch          int64    `json:"expiryEpoch,omitempty"`
	CBBurstPerS          int64    `json:"cbBurstPerS,omitempty"`
	CBMaxNewDests        int64    `json:"cbMaxNewDests,omitempty"`
	EscalateOverPerTx    bool     `json:"escalateOverPerTx,omitempty"`
	EscalateOffAllowlist bool     `json:"escalateOffAllowlist,omitempty"`
	AllowDestinations    []string `json:"allowDestinations"` // BSV P2PKH addresses or canonical p2pkh:/script:
	Purpose              string   `json:"purpose,omitempty"`
	DryRun               bool     `json:"dryRun,omitempty"`
}

// SignAndAttachPolicyResult returns the signed envelope (unless DryRun), updated vault, allowance snapshot,
// and BRC-181 §8 PolicyChangeSummary diff against any previously attached policy.
type SignAndAttachPolicyResult struct {
	DryRun    bool                              `json:"dryRun"`
	Diff      *spendpolicy.PolicyChangeSummary  `json:"diff,omitempty"`
	Envelope  *spendpolicy.SignedPolicyEnvelope `json:"envelope,omitempty"`
	Vault     *SpendVaultRecord                 `json:"vault,omitempty"`
	Allowance *spendpolicy.AllowanceSnapshot    `json:"allowance,omitempty"`
}

func normalizePolicyAllowDestination(raw string) (string, error) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return "", nil
	}
	if strings.HasPrefix(s, "p2pkh:") || strings.HasPrefix(s, "script:") {
		if err := spendpolicy.ValidateCanonicalDestString(s); err != nil {
			return "", err
		}
		return s, nil
	}
	addr, err := script.NewAddressFromString(s)
	if err != nil || addr == nil || len(addr.PublicKeyHash) != 20 {
		return "", fmt.Errorf("destination %q must be a BSV address, p2pkh:<40hex>, or script:<64hex>", s)
	}
	lock, err := contracts.P2PKHLockingScript(addr.PublicKeyHash)
	if err != nil {
		return "", err
	}
	dest, _, err := spendpolicy.CanonicalDestination(lock.Bytes())
	return dest, err
}

// SignAndAttachVaultPolicy builds, diffs (BRC-181 §8), signs inside internal/wallet, and attaches
// or supersedes a BRC-181 PolicyRecord on an existing Gate 2 2-of-2 Spend Vault.
func (s *Service) SignAndAttachVaultPolicy(ctx context.Context, vaultID string, in SignVaultPolicyInput) (*SignAndAttachPolicyResult, error) {
	vault, err := s.GetSpendVault(vaultID)
	if err != nil {
		return nil, err
	}
	acctID := in.AccountID
	if vault.SpendPolicyEnvelope != nil {
		acctID = vault.SpendPolicyAccountID
	} else if acctID <= 0 {
		acctID = 1
	}
	periodWin := in.PeriodWindowS
	if periodWin <= 0 {
		periodWin = 3600
	}
	rateLimit := in.RateLimit
	if rateLimit <= 0 {
		rateLimit = 60
	}
	rateWin := in.RateWindowS
	if rateWin <= 0 {
		rateWin = 60
	}
	purpose := strings.TrimSpace(in.Purpose)
	if purpose == "" {
		purpose = fmt.Sprintf("Spend policy for vault %s", vault.ID)
	}
	allow := make([]string, 0, len(in.AllowDestinations))
	for _, raw := range in.AllowDestinations {
		d, dErr := normalizePolicyAllowDestination(raw)
		if dErr != nil {
			return nil, dErr
		}
		if d != "" {
			allow = append(allow, d)
		}
	}

	var nonceBytes [8]byte
	_, _ = rand.Read(nonceBytes[:])
	now := time.Now().Unix()
	if vault.SpendPolicyEnvelope != nil && now <= vault.SpendPolicyEnvelope.Payload.IssuedAt {
		// Ensure strict (issued_at, nonce) supersession monotonicity even within the same second.
		now = vault.SpendPolicyEnvelope.Payload.IssuedAt + 1
	}
	issuerHex, err := s.judgeIssuerPubHex(ctx)
	if err != nil {
		return nil, err
	}
	rec := spendpolicy.PolicyRecord{
		Type:                 spendpolicy.PolicyType,
		OriginToken:          vault.AgentPubHex,
		AccountID:            acctID,
		Issuer:               issuerHex,
		IssuedAt:             now,
		Nonce:                hex.EncodeToString(nonceBytes[:]),
		PerTxCap:             in.PerTxCap,
		PeriodCap:            in.PeriodCap,
		MaxFee:               in.MaxFee,
		PeriodWindowS:        periodWin,
		TotalBudget:          in.TotalBudget,
		DestAllowlist:        allow,
		RateLimit:            rateLimit,
		RateWindowS:          rateWin,
		ExpiryEpoch:          in.ExpiryEpoch,
		Purpose:              purpose,
		CBBurstPerS:          in.CBBurstPerS,
		CBMaxNewDests:        in.CBMaxNewDests,
		EscalateOverPerTx:    in.EscalateOverPerTx,
		EscalateOffAllowlist: in.EscalateOffAllowlist,
	}
	rec.NormalizeForSigning()
	if err := rec.Validate(); err != nil {
		return nil, err
	}

	var diff *spendpolicy.PolicyChangeSummary
	if vault.SpendPolicyEnvelope != nil {
		d := spendpolicy.DiffPolicyChanges(vault.SpendPolicyEnvelope.Payload, rec)
		diff = &d
	}
	if in.DryRun {
		return &SignAndAttachPolicyResult{
			DryRun: true,
			Diff:   diff,
			Vault:  vault,
		}, nil
	}
	env, err := s.SignBRC181Policy(ctx, rec)
	if err != nil {
		return nil, err
	}
	updatedVault, err := s.AttachVaultSpendPolicy(ctx, vault.ID, env)
	if err != nil {
		return nil, err
	}
	snap, _ := s.GetVaultSpendPolicyStatus(ctx, vault.ID, 5*time.Minute)
	s.publishWalletEvent("vault_updated", map[string]any{"vaultId": vault.ID, "action": "policy_attached"})
	return &SignAndAttachPolicyResult{
		DryRun:    false,
		Diff:      diff,
		Envelope:  env,
		Vault:     updatedVault,
		Allowance: snap,
	}, nil
}
