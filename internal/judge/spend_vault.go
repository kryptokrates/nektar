package judge

import (
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"log"
	"strings"
	"time"

	"github.com/bsv-blockchain/go-sdk/transaction"

	"github.com/kryptokrates/nektar-core/contracts"
	"github.com/kryptokrates/nektar-core/core"
	"github.com/kryptokrates/nektar/internal/spendpolicy"
	"github.com/kryptokrates/nektar/internal/vault"
)

var (
	ErrVaultSpendNotProven      = vault.ErrVaultSpendNotProven
	ErrVaultSpendPolicyRejected = vault.ErrVaultSpendPolicyRejected
	ErrVaultSpendEscalated      = vault.ErrVaultSpendEscalated
	ErrEscalationNotPending     = vault.ErrEscalationNotPending
	ErrEscalationPolicyChanged  = vault.ErrEscalationPolicyChanged
	ErrEscalationVaultDrifted   = vault.ErrEscalationVaultDrifted
	ErrVaultTxTopology          = vault.ErrVaultTxTopology
	ErrVaultExcessiveFee        = vault.ErrVaultExcessiveFee
	ErrVaultDustChange          = vault.ErrVaultDustChange
	ErrVaultAlreadySpent        = vault.ErrVaultAlreadySpent
	ErrVaultPartialSigInvalid   = vault.ErrVaultPartialSigInvalid
)

type (
	PendingAutomatonStep  = vault.PendingAutomatonStep
	SpendVaultRecord      = vault.Record
	CreateSpendVaultInput = vault.CreateInput
	VaultSpendProposal    = vault.SpendProposal
	CosignVaultSpendInput = vault.CosignInput
)

// CosignVaultSpendResult returns the Chronicle-verified co-signed L1 transaction, rolling vault
// balance, optional NektarAutomaton step txid, and full Robot Judge adjudication proof.
type CosignVaultSpendResult struct {
	VaultID              string            `json:"vaultId"`
	TxID                 string            `json:"txid"`
	BeefHex              string            `json:"beefHex"`
	DestAddress          string            `json:"destAddress"`
	ExternalSpendSats    uint64            `json:"externalSpendSats"`
	ChangeSats           uint64            `json:"changeSats"`
	FeeSats              uint64            `json:"feeSats"`
	RemainingSats        uint64            `json:"remainingSats"`
	ReservationSeq       uint64            `json:"reservationSeq,omitempty"`
	AutomatonStepTxID    string            `json:"automatonStepTxid,omitempty"`
	AutomatonStepPending bool              `json:"automatonStepPending,omitempty"`
	AutomatonStepError   string            `json:"automatonStepError,omitempty"`
	PolicyVerdict        string            `json:"policyVerdict,omitempty"`
	PolicyReason         string            `json:"policyReason,omitempty"`
	PolicySpentTotal     int64             `json:"policySpentTotal,omitempty"`
	EscalationID         string            `json:"escalationId,omitempty"`
	EscalationKind       string            `json:"escalationKind,omitempty"`
	EscalationExpiresAt  int64             `json:"escalationExpiresAt,omitempty"`
	Adjudication         *AdjudicateResult `json:"adjudication"`
}

// VaultManager returns the underlying 2-of-2 Spend Vault manager.
func (s *Service) VaultManager() *vault.Manager {
	if s == nil {
		return nil
	}
	return s.vaults
}

func (s *Service) lockVault(vaultID string) func() {
	return s.vaults.Lock(vaultID)
}

// CreateSpendVault creates a non-custodial 2-of-2 multisig vault (`OP_2 <AgentPub> <JudgePub> OP_2 OP_CHECKMULTISIG`)
// and funds it from either the node wallet (`DepositSats`) or an externally verified BEEF (`DepositBEEFHex`).
func (s *Service) CreateSpendVault(ctx context.Context, in CreateSpendVaultInput) (*SpendVaultRecord, error) {
	// Validate optional BRC-181 spend policy envelope BEFORE broadcasting L1 vault funding
	// so invalid envelopes never strand a policy-free funded 2-of-2 vault on-chain.
	if in.SpendPolicyEnvelope != nil {
		issuerHex, iErr := s.judgeIssuerPubHex(ctx)
		if iErr != nil {
			return nil, iErr
		}
		if _, err := spendpolicy.VerifyPolicyEnvelope(in.SpendPolicyEnvelope, issuerHex); err != nil {
			return nil, fmt.Errorf("memory: invalid spendPolicyEnvelope: %w", err)
		}
	}
	rec, err := s.vaults.CreateAndFund(ctx, in)
	if err != nil {
		return nil, err
	}
	if in.SpendPolicyEnvelope != nil {
		updated, pErr := s.AttachVaultSpendPolicy(ctx, rec.ID, in.SpendPolicyEnvelope)
		if pErr != nil {
			return nil, pErr
		}
		rec = updated
	}
	return rec, nil
}

// GetSpendVault loads a persisted 2-of-2 spend vault record by ID.
func (s *Service) GetSpendVault(id string) (*SpendVaultRecord, error) {
	return s.vaults.Get(id)
}

// ListSpendVaults returns persisted 2-of-2 spend vaults (optionally filtered by shard), newest first.
func (s *Service) ListSpendVaults(shard string) ([]SpendVaultRecord, error) {
	return s.vaults.List(shard)
}

// PrepareVaultSpendProposal builds a deterministic unsigned 1-input spend tx against the vault's active UTXO.
func (s *Service) PrepareVaultSpendProposal(vaultID, destAddress string, amountSats, feeSats uint64) (*VaultSpendProposal, error) {
	return s.vaults.PrepareProposal(vaultID, destAddress, amountSats, feeSats)
}

// CosignVaultSpend enforces per-vault concurrency locking, strict wire-tx topology & maxFeeSats,
// agent partial-signature validity, BRC-104 holder-of-key adjudication, Judge co-signing ONLY on
// PROVEN, post-Chronicle Bitcoin Script VM verification, optional NektarAutomaton stepping, and
// atomic vault UTXO persistence.
func (s *Service) CosignVaultSpend(ctx context.Context, in CosignVaultSpendInput) (*CosignVaultSpendResult, error) {
	return s.cosignVaultSpendWithWaivers(ctx, in, nil)
}

func (s *Service) cosignVaultSpendWithWaivers(
	ctx context.Context,
	in CosignVaultSpendInput,
	waivers *spendpolicy.EscalationWaivers,
) (*CosignVaultSpendResult, error) {
	vid := strings.TrimSpace(in.VaultID)
	if vid == "" {
		return nil, errors.New("memory: vaultId is required")
	}
	unlock := s.lockVault(vid)
	defer unlock()

	vRec, err := s.GetSpendVault(vid)
	if err != nil {
		return nil, err
	}
	if vRec.Spent || vRec.BalanceSats == 0 || vRec.TxID == "" {
		return nil, ErrVaultAlreadySpent
	}

	if caller := strings.ToLower(strings.TrimSpace(in.AuthenticatedCallerPubHex)); caller != "" && !strings.EqualFold(caller, vRec.AgentPubHex) {
		return nil, fmt.Errorf("%w: vault belongs to agent %s, caller is %s", ErrHolderMismatch, vRec.AgentPubHex, caller)
	}
	if in.RequireExplicitKeyRing {
		if err := s.VerifyActiveKeyRingForCaller(ctx, in.KeyRing, vRec.AgentPubHex); err != nil {
			return nil, err
		}
	}

	parsed, err := s.vaults.ParseAndValidateSpendTx(vRec, in.UnsignedTxHex)
	if err != nil {
		return nil, err
	}
	prevTx, prevOut, err := vault.ResolveUTXO(vRec)
	if err != nil {
		return nil, err
	}
	parsed.Tx.Inputs[0].SourceTransaction = prevTx

	agentSigBytes, err := hex.DecodeString(strings.TrimSpace(in.AgentSigHex))
	if err != nil {
		return nil, fmt.Errorf("%w: decode agentSigHex: %w", ErrVaultPartialSigInvalid, err)
	}
	agentPubBytes, _ := hex.DecodeString(vRec.AgentPubHex)
	if err := contracts.VerifyVaultPartialSig(parsed.Tx, 0, prevOut, agentPubBytes, agentSigBytes); err != nil {
		return nil, fmt.Errorf("%w: %w", ErrVaultPartialSigInvalid, err)
	}

	var (
		policyAllowance *spendpolicy.AgentAllowance
		policyRes       *spendpolicy.Reservation
	)
	if vRec.SpendPolicyEnvelope != nil {
		al, verdict, pErr := s.checkAndReserveVaultBRC181(ctx, vRec, parsed, waivers)
		if pErr != nil {
			return s.handleVaultBRC181GateFailure(vRec, in, parsed, waivers, verdict, pErr)
		}
		policyAllowance = al
		policyRes = verdict.Reservation
	}

	queryAtom := fmt.Sprintf(`%s(%q, %q, %d)`, vRec.Predicate, vRec.AgentPubHex, parsed.DestAddress, parsed.ExternalSats)
	prohibAtom := fmt.Sprintf(`%s(%q, %q, %d)`, vRec.ProhibitionPredicate, vRec.AgentPubHex, parsed.DestAddress, parsed.ExternalSats)
	adjRes, err := s.Adjudicate(ctx, AdjudicateInput{
		Shard:                     vRec.Shard,
		QueryAtom:                 queryAtom,
		ProhibitionQueryAtom:      prohibAtom,
		KeyRing:                   in.KeyRing,
		RequireExplicitKeyRing:    in.RequireExplicitKeyRing,
		AuthenticatedCallerPubHex: in.AuthenticatedCallerPubHex,
		ContextAttrs: map[string]string{
			"vault_id":       vRec.ID,
			"vault_txid":     vRec.TxID,
			"dest_address":   parsed.DestAddress,
			"canonical_dest": parsed.CanonicalDest,
			"external_sats":  fmt.Sprintf("%d", parsed.ExternalSats),
			"implied_fee":    fmt.Sprintf("%d", parsed.ImpliedFee),
		},
	})
	if err != nil {
		if policyRes != nil {
			_ = policyRes.Rollback("adjudicate error")
		}
		return nil, err
	}
	if adjRes.Verdict != core.VerdictProven {
		if policyRes != nil {
			_ = policyRes.Rollback("mangle verdict not PROVEN")
		}
		return &CosignVaultSpendResult{
			VaultID:           vRec.ID,
			DestAddress:       parsed.DestAddress,
			ExternalSpendSats: parsed.ExternalSats,
			ChangeSats:        parsed.ChangeSats,
			FeeSats:           parsed.ImpliedFee,
			RemainingSats:     vRec.BalanceSats,
			Adjudication:      adjRes,
		}, fmt.Errorf("%w: verdict=%s for %s", ErrVaultSpendNotProven, adjRes.Verdict, queryAtom)
	}
	return s.finalizeVaultCosignBroadcast(ctx, vRec, parsed, prevOut, agentSigBytes, adjRes, policyAllowance, policyRes)
}

func (s *Service) finalizeVaultCosignBroadcast(
	ctx context.Context,
	vRec *SpendVaultRecord,
	parsed *vault.ParsedSpendTx,
	prevOut *transaction.TransactionOutput,
	agentSigBytes []byte,
	adjRes *AdjudicateResult,
	policyAllowance *spendpolicy.AgentAllowance,
	policyRes *spendpolicy.Reservation,
) (*CosignVaultSpendResult, error) {
	sh32, err := contracts.CalcVaultInputSighash(parsed.Tx, 0, prevOut)
	if err != nil {
		if policyRes != nil {
			_ = policyRes.Rollback("sighash error")
		}
		return nil, err
	}
	judgePubBytes, _ := hex.DecodeString(vRec.JudgePubHex)
	judgeSig, _, err := s.port.SignCovenantSighash(ctx, core.Hash160(judgePubBytes), sh32)
	if err != nil {
		if policyRes != nil {
			_ = policyRes.Rollback("judge co-sign error")
		}
		return nil, fmt.Errorf("memory: judge vault co-sign failed: %w", err)
	}
	unlockScript, err := contracts.Build2of2VaultUnlockingScript(agentSigBytes, judgeSig)
	if err != nil {
		if policyRes != nil {
			_ = policyRes.Rollback("unlock script build error")
		}
		return nil, err
	}
	parsed.Tx.Inputs[0].UnlockingScript = unlockScript
	if err := contracts.VerifyInputScriptChronicleCtx(ctx, parsed.Tx, 0, prevOut); err != nil {
		if policyRes != nil {
			_ = policyRes.Rollback("chronicle vm verification failed")
		}
		return nil, fmt.Errorf("memory: 2-of-2 vault spend rejected by Chronicle Script VM: %w", err)
	}
	if policyAllowance != nil {
		if frozen, fReason := policyAllowance.CheckFrozen(); frozen {
			_ = policyRes.Rollback("frozen pre-broadcast")
			return nil, fmt.Errorf("%w: frozen: %s", ErrVaultSpendPolicyRejected, fReason)
		}
	}
	candidateTxID := parsed.Tx.TxID().String()
	candidateBeefHex := parsed.Tx.Hex()
	if atomicBeef, bErr := parsed.Tx.AtomicBEEF(false); bErr == nil && len(atomicBeef) > 0 {
		candidateBeefHex = hex.EncodeToString(atomicBeef)
	}
	txid, err := s.port.Broadcast(ctx, parsed.Tx, parsed.ImpliedFee, parsed.ExternalSats)
	if err != nil {
		if policyRes != nil {
			uncErr := policyRes.MarkBroadcastUncertainTx(spendpolicy.UncertainTxMeta{
				TxID:          candidateTxID,
				DestAddress:   parsed.DestAddress,
				ChangeVout:    parsed.ChangeVout,
				ChangeSats:    parsed.ChangeSats,
				SignedBeefHex: candidateBeefHex,
			}, err)
			return &CosignVaultSpendResult{
				VaultID:           vRec.ID,
				TxID:              candidateTxID,
				DestAddress:       parsed.DestAddress,
				ExternalSpendSats: parsed.ExternalSats,
				ChangeSats:        parsed.ChangeSats,
				FeeSats:           parsed.ImpliedFee,
				RemainingSats:     vRec.BalanceSats,
				ReservationSeq:    policyRes.Seq,
				Adjudication:      adjRes,
			}, uncErr
		}
		return nil, fmt.Errorf("memory: broadcast co-signed vault spend: %w", err)
	}
	var policySpentTotal int64
	if policyRes != nil {
		if cErr := policyRes.Commit(txid); cErr != nil {
			log.Printf("nektar: warn: commit BRC-181 vault spend reservation seq=%d txid=%s: %v", policyRes.Seq, txid, cErr)
		}
	}
	beefHex := candidateBeefHex

	vRec.SpendCount++
	vRec.UpdatedAt = time.Now().Unix()
	if parsed.ChangeVout >= 0 && parsed.ChangeSats > 0 {
		vRec.TxID = txid
		vRec.Vout = uint32(parsed.ChangeVout) // #nosec G115 -- changeVout is 0 or 1
		vRec.BalanceSats = parsed.ChangeSats
		vRec.BeefHex = beefHex
		vRec.Spent = false
	} else {
		vRec.BalanceSats = 0
		vRec.Spent = true
	}
	// Persist the updated vault UTXO BEFORE deleting HeldReservation so a crash at Save()
	// retains the recovery record needed by applyConfirmedVaultRollforward.
	if err := s.vaults.Save(vRec); err != nil {
		return nil, fmt.Errorf("memory: persist updated vault %q UTXO: %w", vRec.ID, err)
	}
	if policyRes != nil && policyAllowance != nil {
		if rErr := policyAllowance.ReconcileReservation(policyRes.Seq, true); rErr != nil {
			log.Printf("nektar: warn: reconcile BRC-181 vault spend reservation seq=%d: %v", policyRes.Seq, rErr)
		}
		policySpentTotal = policyAllowance.Snapshot(0).SpentTotal
	}

	autoStepTxID, autoErr := s.maybeStepLinkedVaultAutomaton(ctx, vRec, adjRes, txid)
	autoPending := false
	autoErrStr := ""
	if autoErr != nil {
		autoPending = true
		autoErrStr = autoErr.Error()
		sym := vRec.AutomatonSymbol
		if sym == "" {
			sym = "PROVEN:" + vRec.Predicate
		}
		vRec.PendingAutomatonSteps = append(vRec.PendingAutomatonSteps, PendingAutomatonStep{
			AutomatonID: vRec.AutomatonID,
			Symbol:      sym,
			SpendTxID:   txid,
			Transition:  adjRes.Transition,
			LastError:   autoErrStr,
			FailedAt:    time.Now().Unix(),
			Attempts:    1,
		})
		vRec.UpdatedAt = time.Now().Unix()
		if saveErr := s.vaults.Save(vRec); saveErr != nil {
			autoErrStr = fmt.Sprintf("%s (persist pending step: %v)", autoErrStr, saveErr)
		}
	}

	policyVerdict := ""
	policyReason := ""
	if policyRes != nil {
		policyVerdict = string(spendpolicy.VerdictAllowAuto)
		policyReason = "within policy"
	}
	return &CosignVaultSpendResult{
		VaultID:              vRec.ID,
		TxID:                 txid,
		BeefHex:              beefHex,
		DestAddress:          parsed.DestAddress,
		ExternalSpendSats:    parsed.ExternalSats,
		ChangeSats:           parsed.ChangeSats,
		FeeSats:              parsed.ImpliedFee,
		RemainingSats:        vRec.BalanceSats,
		AutomatonStepTxID:    autoStepTxID,
		AutomatonStepPending: autoPending,
		AutomatonStepError:   autoErrStr,
		PolicyVerdict:        policyVerdict,
		PolicyReason:         policyReason,
		PolicySpentTotal:     policySpentTotal,
		Adjudication:         adjRes,
	}, nil
}

// RetryPendingVaultAutomatonSteps replays any queued linked NektarAutomaton steps recorded after
// a successful 2-of-2 vault spend broadcast, draining resolved entries atomically under the vault lock.
func (s *Service) RetryPendingVaultAutomatonSteps(ctx context.Context, vaultID string) (*SpendVaultRecord, []string, error) {
	vid := strings.TrimSpace(vaultID)
	if vid == "" {
		return nil, nil, errors.New("memory: vaultId is required")
	}
	unlock := s.lockVault(vid)
	defer unlock()

	vRec, err := s.GetSpendVault(vid)
	if err != nil {
		return nil, nil, err
	}
	if len(vRec.PendingAutomatonSteps) == 0 {
		return vRec, nil, nil
	}
	var (
		remaining []PendingAutomatonStep
		stepTxIDs []string
		firstErr  error
	)
	for _, p := range vRec.PendingAutomatonSteps {
		stepped, sErr := s.StepAutomatonWithVerdict(ctx, StepAutomatonInput{
			ID:         p.AutomatonID,
			Symbol:     p.Symbol,
			Transition: p.Transition,
		})
		if sErr != nil {
			p.Attempts++
			p.LastError = sErr.Error()
			p.FailedAt = time.Now().Unix()
			remaining = append(remaining, p)
			if firstErr == nil {
				firstErr = sErr
			}
			continue
		}
		if stepped != nil && len(stepped.Steps) > 0 {
			stepTxIDs = append(stepTxIDs, stepped.Steps[len(stepped.Steps)-1].TxID)
		}
	}
	vRec.PendingAutomatonSteps = remaining
	vRec.UpdatedAt = time.Now().Unix()
	if err := s.vaults.Save(vRec); err != nil {
		return vRec, stepTxIDs, err
	}
	return vRec, stepTxIDs, firstErr
}

func (s *Service) maybeStepLinkedVaultAutomaton(
	ctx context.Context,
	vRec *SpendVaultRecord,
	adjRes *AdjudicateResult,
	spendTxID string,
) (string, error) {
	if vRec.AutomatonID == "" {
		return "", nil
	}
	sym := vRec.AutomatonSymbol
	if sym == "" {
		sym = "PROVEN:" + vRec.Predicate
	}
	stepped, err := s.StepAutomatonWithVerdict(ctx, StepAutomatonInput{
		ID:         vRec.AutomatonID,
		Symbol:     sym,
		Transition: adjRes.Transition,
	})
	if err != nil {
		return "", fmt.Errorf("memory: vault spend broadcast %s succeeded, linked automaton %q step failed: %w", spendTxID, vRec.AutomatonID, err)
	}
	if stepped != nil && len(stepped.Steps) > 0 {
		return stepped.Steps[len(stepped.Steps)-1].TxID, nil
	}
	return "", nil
}

func (s *Service) handleVaultBRC181GateFailure(
	vRec *SpendVaultRecord,
	in CosignVaultSpendInput,
	parsed *vault.ParsedSpendTx,
	waivers *spendpolicy.EscalationWaivers,
	verdict spendpolicy.DecisionVerdict,
	pErr error,
) (*CosignVaultSpendResult, error) {
	base := &CosignVaultSpendResult{
		VaultID:           vRec.ID,
		DestAddress:       parsed.DestAddress,
		ExternalSpendSats: parsed.ExternalSats,
		ChangeSats:        parsed.ChangeSats,
		FeeSats:           parsed.ImpliedFee,
		RemainingSats:     vRec.BalanceSats,
	}
	if verdict.Kind != spendpolicy.VerdictEscalate {
		base.PolicyVerdict = string(spendpolicy.VerdictReject)
		base.PolicyReason = pErr.Error()
		return base, pErr
	}
	if waivers != nil {
		base.PolicyVerdict = string(spendpolicy.VerdictReject)
		base.PolicyReason = "additional escalation required on re-entry: " + verdict.Reason
		return base, fmt.Errorf("%w: %s", ErrVaultSpendPolicyRejected, verdict.Reason)
	}
	escRec, holdErr := s.holdVaultCosignEscalation(vRec, in, parsed, verdict)
	if holdErr != nil {
		return nil, fmt.Errorf("%w: persist escalation: %w", ErrVaultSpendPolicyRejected, holdErr)
	}
	base.PolicyVerdict = string(spendpolicy.VerdictEscalate)
	base.PolicyReason = verdict.Reason
	base.EscalationID = escRec.ID
	base.EscalationKind = escRec.EscalationKind
	base.EscalationExpiresAt = escRec.ExpiresAt
	return base, fmt.Errorf("%w: %s (escalationId=%s)", ErrVaultSpendEscalated, verdict.Reason, escRec.ID)
}
