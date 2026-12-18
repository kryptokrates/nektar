package judge

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"strings"
	"time"

	"github.com/bsv-blockchain/go-sdk/script"
	"github.com/bsv-blockchain/go-sdk/transaction"

	"github.com/kryptokrates/nektar/internal/spendpolicy"
	"github.com/kryptokrates/nektar/internal/vault"
	nwallet "github.com/kryptokrates/nektar-core/wallet"
)

func allowanceCacheKey(accountID int64, origin string) string {
	return fmt.Sprintf("%d:%s", accountID, origin)
}

func (s *Service) judgeIssuerPubHex(ctx context.Context) (string, error) {
	pub, err := s.port.SigningPubKey(ctx)
	if err != nil {
		return "", fmt.Errorf("memory: judge signing pubkey unavailable: %w", err)
	}
	return hex.EncodeToString(pub.Compressed()), nil
}

// BRC181TokenRegistry returns the opt-in constant-time session bearer-token registry (BRC-181 §4).
func (s *Service) BRC181TokenRegistry() *spendpolicy.TokenRegistry {
	s.brc181Mu.Lock()
	defer s.brc181Mu.Unlock()
	if s.brc181Tokens == nil {
		s.brc181Tokens = spendpolicy.NewTokenRegistry()
	}
	return s.brc181Tokens
}

// SignBRC181Policy canonicalizes and signs a BRC-181 PolicyRecord using the Judge node's signing key
// strictly inside internal/wallet (zero raw private keys in internal/memory or internal/spendpolicy).
func (s *Service) SignBRC181Policy(ctx context.Context, p spendpolicy.PolicyRecord) (*spendpolicy.SignedPolicyEnvelope, error) {
	issuerHex, err := s.judgeIssuerPubHex(ctx)
	if err != nil {
		return nil, err
	}
	p.Issuer = issuerHex
	if p.IssuedAt == 0 {
		p.IssuedAt = time.Now().Unix()
	}
	return spendpolicy.SignPolicyPayload(p, func(digest32 []byte) ([]byte, error) {
		return s.port.SignDigest(ctx, digest32)
	})
}

func (s *Service) getOrLoadAllowance(ctx context.Context, accountID int64, origin string, env *spendpolicy.SignedPolicyEnvelope) (*spendpolicy.AgentAllowance, error) {
	issuerHex, err := s.judgeIssuerPubHex(ctx)
	if err != nil {
		return nil, err
	}
	key := allowanceCacheKey(accountID, origin)
	s.brc181Mu.Lock()
	defer s.brc181Mu.Unlock()
	if s.brc181Allowances == nil {
		s.brc181Allowances = make(map[string]*spendpolicy.AgentAllowance)
	}
	if al, ok := s.brc181Allowances[key]; ok {
		if env != nil {
			if _, digErr := spendpolicy.VerifyPolicyEnvelope(env, issuerHex); digErr != nil {
				return nil, digErr
			}
			_, wantDig, _ := env.Payload.PayloadDigest()
			if al.Snapshot(0).PolicyDigestHex != wantDig {
				if err := al.SupersedePolicy(env); err != nil {
					return nil, err
				}
			}
		}
		return al, nil
	}
	opts := spendpolicy.AllowanceOptions{
		Store:               s.db,
		PinnedIssuerPubHex:  issuerHex,
		AccountID:           accountID,
		HasAttendedEscalate: !s.unattendedMode,
	}
	var al *spendpolicy.AgentAllowance
	if env != nil {
		al, err = spendpolicy.OpenAllowance(env, opts)
	} else {
		al, err = spendpolicy.LoadExistingAllowance(accountID, origin, opts)
	}
	if err != nil {
		return nil, err
	}
	s.brc181Allowances[key] = al
	return al, nil
}

// AttachVaultSpendPolicy verifies and attaches (or supersedes under (issued_at, nonce) total order)
// a signed BRC-181 PolicyRecord onto a Gate 2 2-of-2 Spend Vault.
func (s *Service) AttachVaultSpendPolicy(ctx context.Context, vaultID string, env *spendpolicy.SignedPolicyEnvelope) (*SpendVaultRecord, error) {
	vid := strings.TrimSpace(vaultID)
	if vid == "" || env == nil {
		return nil, errors.New("memory: vaultId and signed BRC-181 policy envelope are required")
	}
	unlock := s.lockVault(vid)
	defer unlock()

	vault, err := s.GetSpendVault(vid)
	if err != nil {
		return nil, err
	}
	if !strings.EqualFold(strings.TrimSpace(env.Payload.OriginToken), vault.AgentPubHex) {
		return nil, fmt.Errorf("memory: BRC-181 origin_token %q must match vault agentPubHex %q", env.Payload.OriginToken, vault.AgentPubHex)
	}
	issuerHex, err := s.judgeIssuerPubHex(ctx)
	if err != nil {
		return nil, err
	}
	digHex, err := spendpolicy.VerifyPolicyEnvelope(env, issuerHex)
	if err != nil {
		return nil, err
	}
	if vault.SpendPolicyEnvelope != nil && env.Payload.AccountID != vault.SpendPolicyAccountID {
		return nil, fmt.Errorf("%w: vault already bound to account_id=%d, got %d",
			spendpolicy.ErrAccountMismatch, vault.SpendPolicyAccountID, env.Payload.AccountID)
	}
	al, err := s.getOrLoadAllowance(ctx, env.Payload.AccountID, vault.AgentPubHex, env)
	if err != nil {
		return nil, err
	}
	vault.SpendPolicyAccountID = env.Payload.AccountID
	vault.SpendPolicyDigestHex = digHex
	vault.SpendPolicyEnvelope = env
	vault.UpdatedAt = time.Now().Unix()
	if err := s.vaults.Save(vault); err != nil {
		return nil, err
	}
	_ = al
	return vault, nil
}

// GetVaultSpendPolicyStatus returns the live durable BRC-181 allowance snapshot (including stale
// un-reconciled reservations older than staleAfter per BRC-181 §5.6) for a vault.
func (s *Service) GetVaultSpendPolicyStatus(ctx context.Context, vaultID string, staleAfter time.Duration) (*spendpolicy.AllowanceSnapshot, error) {
	vault, err := s.GetSpendVault(vaultID)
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
	snap := al.Snapshot(staleAfter)
	return &snap, nil
}

// FreezeVaultSpendPolicy immediately latches a durable BRC-181 freeze on the vault's allowance (§9).
func (s *Service) FreezeVaultSpendPolicy(ctx context.Context, vaultID, reason string) (*spendpolicy.AllowanceSnapshot, error) {
	vault, err := s.GetSpendVault(vaultID)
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
	if err := al.Freeze(reason); err != nil {
		return nil, err
	}
	snap := al.Snapshot(5 * time.Minute)
	return &snap, nil
}

// UnfreezeVaultSpendPolicy clears a latched BRC-181 freeze as an attended operator action (§9).
func (s *Service) UnfreezeVaultSpendPolicy(ctx context.Context, vaultID string) (*spendpolicy.AllowanceSnapshot, error) {
	vault, err := s.GetSpendVault(vaultID)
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
	if err := al.Unfreeze(); err != nil {
		return nil, err
	}
	snap := al.Snapshot(5 * time.Minute)
	return &snap, nil
}

func (s *Service) checkAndReserveVaultBRC181(
	ctx context.Context,
	vRec *SpendVaultRecord,
	parsed *vault.ParsedSpendTx,
	waivers *spendpolicy.EscalationWaivers,
) (*spendpolicy.AgentAllowance, spendpolicy.DecisionVerdict, error) {
	al, err := s.getOrLoadAllowance(ctx, vRec.SpendPolicyAccountID, vRec.AgentPubHex, nil)
	if err != nil {
		return nil, spendpolicy.DecisionVerdict{Kind: spendpolicy.VerdictReject, Reason: err.Error()}, fmt.Errorf("%w: %w", ErrVaultSpendPolicyRejected, err)
	}
	sats := int64(parsed.ExternalSats) // #nosec G115 -- validated <= vault.BalanceSats
	fee := int64(parsed.ImpliedFee)    // #nosec G115 -- validated <= maxFeeSats
	outpoint := fmt.Sprintf("%s:%d", vRec.TxID, vRec.Vout)
	verdict := al.CheckAndReserve(spendpolicy.ActionRequest{
		Origin: vRec.AgentPubHex,
		Outputs: []spendpolicy.ActionOutput{{
			Satoshis:      &sats,
			LockingScript: parsed.ExternalScript,
		}},
		Waivers: waivers,
	}, func(reserved map[string]bool) (*spendpolicy.BuildTxResult, error) {
		if reserved[outpoint] {
			return nil, fmt.Errorf("vault outpoint %s already reserved", outpoint)
		}
		return &spendpolicy.BuildTxResult{
			ReservedCoins: []string{outpoint},
			TracksFee:     true,
			FeeKnown:      true,
			FeeSats:       fee,
		}, nil
	})
	if verdict.Kind != spendpolicy.VerdictAllowAuto || verdict.Reservation == nil {
		if verdict.Kind == spendpolicy.VerdictEscalate {
			return al, verdict, fmt.Errorf("%w: %s", ErrVaultSpendEscalated, verdict.Reason)
		}
		return al, verdict, fmt.Errorf("%w: %s", ErrVaultSpendPolicyRejected, verdict.Reason)
	}
	return al, verdict, nil
}

// RegisterAutonomousAgentPolicy initializes an isolated BRC-181 agent account ledger (Option A:
// opt-in headless BRC-100 createAction path) and optionally mints an opt-in constant-time `agt_` token.
func (s *Service) RegisterAutonomousAgentPolicy(ctx context.Context, env *spendpolicy.SignedPolicyEnvelope, mintBearerToken bool) (*spendpolicy.AllowanceSnapshot, string, error) {
	if env == nil {
		return nil, "", errors.New("memory: signed BRC-181 policy envelope is required")
	}
	al, err := s.getOrLoadAllowance(ctx, env.Payload.AccountID, env.Payload.OriginToken, env)
	if err != nil {
		return nil, "", err
	}
	tok := ""
	if mintBearerToken {
		tok, err = s.BRC181TokenRegistry().Mint(env.Payload.OriginToken, al)
		if err != nil {
			return nil, "", err
		}
	}
	snap := al.Snapshot(5 * time.Minute)
	return &snap, tok, nil
}

// AutonomousActionOutput is one output requested by an untrusted autonomous agent on the opt-in
// BRC-181 headless BRC-100 createAction path.
type AutonomousActionOutput struct {
	Satoshis         *int64 `json:"satoshis"`
	LockingScriptHex string `json:"lockingScriptHex"`
}

// AutonomousActionInput submits a BRC-181 policy-gated headless BRC-100 createAction request.
type AutonomousActionInput struct {
	AccountID              int64                    `json:"accountId"`
	OriginToken            string                   `json:"originToken,omitempty"` // resolved from BRC-104 caller or X-Agent-Token
	Description            string                   `json:"description,omitempty"`
	Outputs                []AutonomousActionOutput `json:"outputs"`
	NoSend                 bool                     `json:"noSend,omitempty"`
	SendWith               []string                 `json:"sendWith,omitempty"`
	AcceptDelayedBroadcast bool                     `json:"acceptDelayedBroadcast,omitempty"`
	PerRequestMaxCap       *int64                   `json:"perRequestMaxCap,omitempty"`
}

// AutonomousActionResult returns the settled txid, BEEF, and updated BRC-181 ledger totals.
type AutonomousActionResult struct {
	Verdict             spendpolicy.VerdictKind `json:"verdict"`
	Reason              string                  `json:"reason"`
	TxID                string                  `json:"txid,omitempty"`
	BeefHex             string                  `json:"beefHex,omitempty"`
	FeeSats             int64                   `json:"feeSats,omitempty"`
	SpentTotal          int64                   `json:"spentTotal"`
	ReservationSeq      uint64                  `json:"reservationSeq,omitempty"`
	EscalationID        string                  `json:"escalationId,omitempty"`
	EscalationKind      string                  `json:"escalationKind,omitempty"`
	EscalationExpiresAt int64                   `json:"escalationExpiresAt,omitempty"`
}

// ExecuteAutonomousPolicyAction enforces BRC-181 §§5-7 over an isolated agent allowance on the opt-in
// headless BRC-100 createAction path (denying noSend, sendWith, acceptDelayedBroadcast, non-zero OP_RETURN,
// and failing closed with ERR_BROADCAST_UNCERTAIN on ambiguous broadcast).
func (s *Service) ExecuteAutonomousPolicyAction(ctx context.Context, in AutonomousActionInput) (*AutonomousActionResult, error) {
	return s.executeAutonomousPolicyActionWithWaivers(ctx, in, nil)
}

func prepareAutonomousOutputs(in []AutonomousActionOutput) ([]spendpolicy.ActionOutput, []*transaction.TransactionOutput) {
	reqOuts := make([]spendpolicy.ActionOutput, len(in))
	txOuts := make([]*transaction.TransactionOutput, 0, len(in))
	for i, o := range in {
		reqOuts[i] = spendpolicy.ActionOutput{
			Satoshis:      o.Satoshis,
			LockingScript: o.LockingScriptHex,
		}
		if raw, dErr := spendpolicy.NormalizeScriptBytes(o.LockingScriptHex); dErr == nil && o.Satoshis != nil && *o.Satoshis >= 0 {
			sc := script.Script(raw)
			txOuts = append(txOuts, &transaction.TransactionOutput{
				Satoshis:      uint64(*o.Satoshis), // #nosec G115 -- checked >= 0
				LockingScript: &sc,
			})
		}
	}
	return reqOuts, txOuts
}

func (s *Service) executeAutonomousPolicyActionWithWaivers(
	ctx context.Context,
	in AutonomousActionInput,
	waivers *spendpolicy.EscalationWaivers,
) (*AutonomousActionResult, error) {
	al, err := s.getOrLoadAllowance(ctx, in.AccountID, in.OriginToken, nil)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrVaultSpendPolicyRejected, err)
	}
	reqOuts, txOuts := prepareAutonomousOutputs(in.Outputs)

	type builtAutonomousTx struct {
		tx    *transaction.Transaction
		beef  []byte
		fee   uint64
		spend uint64
	}
	desc := strings.TrimSpace(in.Description)
	if desc == "" {
		desc = fmt.Sprintf("BRC-181 autonomous spend account=%d", in.AccountID)
	}
	verdict := al.CheckAndReserve(spendpolicy.ActionRequest{
		Origin:                 in.OriginToken,
		Outputs:                reqOuts,
		NoSend:                 in.NoSend,
		SendWith:               in.SendWith,
		AcceptDelayedBroadcast: in.AcceptDelayedBroadcast,
		PerRequestMaxCap:       in.PerRequestMaxCap,
		Waivers:                waivers,
	}, func(_ map[string]bool) (*spendpolicy.BuildTxResult, error) {
		spec := &nwallet.OutputTagSpec{
			Basket: fmt.Sprintf("brc181-agent-%d", in.AccountID),
			Tags:   []string{"nektar", "brc181", fmt.Sprintf("account:%d", in.AccountID)},
		}
		tx, beef, fee, spend, bErr := s.port.BuildFundedTxWithBasket(ctx, txOuts, desc, []string{"nektar", "brc181"}, spec)
		if bErr != nil {
			return nil, bErr
		}
		var reserved []string
		for _, inp := range tx.Inputs {
			if inp != nil && inp.SourceTXID != nil {
				reserved = append(reserved, fmt.Sprintf("%s:%d", inp.SourceTXID.String(), inp.SourceTxOutIndex))
			}
		}
		return &spendpolicy.BuildTxResult{
			TxHandle:      &builtAutonomousTx{tx: tx, beef: beef, fee: fee, spend: spend},
			ReservedCoins: reserved,
			TracksFee:     true,
			FeeKnown:      true,
			FeeSats:       int64(fee), // #nosec G115 -- bounded wallet fee
		}, nil
	})
	if verdict.Kind != spendpolicy.VerdictAllowAuto || verdict.Reservation == nil {
		if verdict.Kind == spendpolicy.VerdictEscalate && waivers == nil {
			_, polDig, _ := al.ActivePolicy()
			escRec, holdErr := s.holdAutonomousActionEscalation(in, polDig, verdict)
			if holdErr != nil {
				return nil, fmt.Errorf("%w: persist escalation: %w", ErrVaultSpendPolicyRejected, holdErr)
			}
			return &AutonomousActionResult{
				Verdict:             spendpolicy.VerdictEscalate,
				Reason:              verdict.Reason,
				SpentTotal:          al.Snapshot(0).SpentTotal,
				EscalationID:        escRec.ID,
				EscalationKind:      escRec.EscalationKind,
				EscalationExpiresAt: escRec.ExpiresAt,
			}, fmt.Errorf("%w: %s (escalationId=%s)", ErrVaultSpendEscalated, verdict.Reason, escRec.ID)
		}
		return &AutonomousActionResult{
			Verdict:    verdict.Kind,
			Reason:     verdict.Reason,
			SpentTotal: al.Snapshot(0).SpentTotal,
		}, fmt.Errorf("%w: %s", ErrVaultSpendPolicyRejected, verdict.Reason)
	}
	res := verdict.Reservation
	built, ok := res.TxHandle.(*builtAutonomousTx)
	if !ok || built == nil || built.tx == nil {
		_ = res.Rollback("missing built transaction")
		return nil, errors.New("memory: internal BRC-181 missing built tx")
	}
	// BRC-181 §7: last-safe-point freeze re-check immediately before broadcast!
	if frozen, fReason := al.CheckFrozen(); frozen {
		_ = res.Rollback("frozen pre-broadcast")
		return &AutonomousActionResult{
			Verdict:    spendpolicy.VerdictReject,
			Reason:     "frozen: " + fReason,
			SpentTotal: al.Snapshot(0).SpentTotal,
		}, fmt.Errorf("%w: frozen: %s", ErrVaultSpendPolicyRejected, fReason)
	}
	candidateTxID := built.tx.TxID().String()
	txid, bErr := s.port.Broadcast(ctx, built.tx, built.fee, built.spend)
	if bErr != nil {
		uncErr := res.MarkBroadcastUncertainTx(spendpolicy.UncertainTxMeta{
			TxID:          candidateTxID,
			SignedBeefHex: hex.EncodeToString(built.beef),
		}, bErr)
		return &AutonomousActionResult{
			Verdict:        spendpolicy.VerdictAllowAuto,
			Reason:         "broadcast outcome uncertain",
			TxID:           candidateTxID,
			FeeSats:        res.FeeSats,
			SpentTotal:     al.Snapshot(0).SpentTotal,
			ReservationSeq: res.Seq,
		}, uncErr
	}
	if cErr := res.Commit(txid); cErr != nil {
		log.Printf("nektar: warn: commit BRC-181 autonomous reservation seq=%d txid=%s: %v", res.Seq, txid, cErr)
	}
	if rErr := al.ReconcileReservation(res.Seq, true); rErr != nil {
		log.Printf("nektar: warn: reconcile BRC-181 autonomous reservation seq=%d: %v", res.Seq, rErr)
	}
	return &AutonomousActionResult{
		Verdict:    spendpolicy.VerdictAllowAuto,
		Reason:     "within policy",
		TxID:       txid,
		BeefHex:    hex.EncodeToString(built.beef),
		FeeSats:    res.FeeSats,
		SpentTotal: al.Snapshot(0).SpentTotal,
	}, nil
}

// StaleBRC181ReservationCount scans persisted BRC-181 allowances for un-reconciled reservations
// older than staleAfter so GET /readyz and `nektar doctor` surface stuck reservations (§5.6).
func (s *Service) StaleBRC181ReservationCount(staleAfter time.Duration) int {
	if s == nil || s.db == nil {
		return 0
	}
	blobs, err := s.db.ListBRC181AllowanceStates()
	if err != nil {
		return 0
	}
	nowMS := time.Now().UnixMilli()
	staleCount := 0
	for _, raw := range blobs {
		var st struct {
			HeldReservations map[uint64]spendpolicy.HeldReservation `json:"heldReservations"`
		}
		if json.Unmarshal(raw, &st) == nil {
			for _, hr := range st.HeldReservations {
				if staleAfter <= 0 || (nowMS-hr.CreatedAtMS) >= staleAfter.Milliseconds() {
					staleCount++
				}
			}
		}
	}
	return staleCount
}
