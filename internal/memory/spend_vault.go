package memory

import (
	"bytes"
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"log"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/bsv-blockchain/go-sdk/script"
	"github.com/bsv-blockchain/go-sdk/transaction"
	"github.com/lightwebinc/bcommon/guard"

	"github.com/kryptokrates/nektar-core/contracts"
	"github.com/kryptokrates/nektar-core/core"
	"github.com/kryptokrates/nektar-core/lattice"
	nwallet "github.com/kryptokrates/nektar-core/wallet"
	"github.com/kryptokrates/nektar/internal/spendpolicy"
)

// Sentinel errors for 2-of-2 / Covenant Spend Vault enforcement (Gate 2).
var (
	ErrVaultSpendNotProven      = errors.New("ERR_SPEND_NOT_PROVEN: Robot Judge did not derive PROVEN for vault spend")
	ErrVaultSpendPolicyRejected = errors.New("ERR_BRC181_POLICY_REJECTED: BRC-181 spend policy rejected vault spend")
	ErrVaultSpendEscalated      = errors.New("ERR_BRC181_ESCALATED: BRC-181 spend policy requires attended operator approval")
	ErrEscalationNotPending     = errors.New("ERR_ESCALATION_NOT_PENDING: escalation is already decided, expired, or not found")
	ErrEscalationPolicyChanged  = errors.New("ERR_ESCALATION_POLICY_CHANGED: spend policy changed while request was waiting")
	ErrEscalationVaultDrifted   = errors.New("ERR_ESCALATION_VAULT_DRIFTED: vault UTXO balance changed while request was waiting")
	ErrVaultTxTopology          = errors.New("ERR_VAULT_TX_TOPOLOGY: vault spend must have 1 vault input, 1 external P2PKH output, and at most 1 vault change output")
	ErrVaultExcessiveFee        = errors.New("ERR_VAULT_EXCESSIVE_FEE: implied miner fee exceeds vault maxFeeSats ceiling")
	ErrVaultDustChange          = errors.New("ERR_VAULT_DUST_CHANGE: non-zero vault change output is below 546-sat dust threshold")
	ErrVaultAlreadySpent        = errors.New("ERR_VAULT_ALREADY_SPENT: vault UTXO is already spent or has zero balance")
	ErrVaultPartialSigInvalid   = errors.New("ERR_VAULT_PARTIAL_SIG: invalid agent partial signature over vault input")
)

const (
	spendVaultIndexKey     = "spend_vault_ids:v1"
	vaultDustThresholdSats = 546 // dust floor for a 71-byte 2-of-2 multisig change output
	defaultVaultFeeSat     = 250
)

// PendingAutomatonStep records a linked L1 NektarAutomaton transition whose broadcast failed after
// the 2-of-2 vault spend was already broadcast and persisted, preventing vault/covenant split-brain
// and enabling idempotent operator retry via RetryPendingVaultAutomatonSteps.
type PendingAutomatonStep struct {
	AutomatonID string                      `json:"automatonId"`
	Symbol      string                      `json:"symbol"`
	SpendTxID   string                      `json:"spendTxid"`
	Transition  core.AdjudicationTransition `json:"transition"`
	LastError   string                      `json:"lastError"`
	FailedAt    int64                       `json:"failedAt"`
	Attempts    int                         `json:"attempts"`
}

// SpendVaultRecord persists a non-custodial post-Chronicle BSV 2-of-2 Multisig Spend Vault
// (`OP_2 <AgentPub33> <JudgePub33> OP_2 OP_CHECKMULTISIG`) bound to a Law Book shard and optional
// L1 NektarAutomaton state covenant.
type SpendVaultRecord struct {
	ID                    string                            `json:"id"`
	Shard                 string                            `json:"shard"`
	AgentPubHex           string                            `json:"agentPubHex"`
	JudgePubHex           string                            `json:"judgePubHex"`
	LockingScriptHex      string                            `json:"lockingScriptHex"`
	Predicate             string                            `json:"predicate"`
	ProhibitionPredicate  string                            `json:"prohibitionPredicate"`
	MaxFeeSats            uint64                            `json:"maxFeeSats,omitempty"` // 0 => dynamic cap max(500, txBytes*2)
	AutomatonID           string                            `json:"automatonId,omitempty"`
	AutomatonSymbol       string                            `json:"automatonSymbol,omitempty"` // default: "PROVEN:" + Predicate
	BalanceSats           uint64                            `json:"balanceSats"`
	TxID                  string                            `json:"txid,omitempty"`
	Vout                  uint32                            `json:"vout"`
	BeefHex               string                            `json:"beefHex,omitempty"`
	Spent                 bool                              `json:"spent"`
	SpendCount            uint64                            `json:"spendCount"`
	PendingAutomatonSteps []PendingAutomatonStep            `json:"pendingAutomatonSteps,omitempty"`
	SpendPolicyAccountID  int64                             `json:"spendPolicyAccountId,omitempty"`
	SpendPolicyDigestHex  string                            `json:"spendPolicyDigestHex,omitempty"`
	SpendPolicyEnvelope   *spendpolicy.SignedPolicyEnvelope `json:"spendPolicyEnvelope,omitempty"`
	UpdatedAt             int64                             `json:"updatedAt"`
}

// CreateSpendVaultInput creates and optionally funds a 2-of-2 policy-cosigned BSV spend vault.
type CreateSpendVaultInput struct {
	ID                   string                            `json:"id"`
	Shard                string                            `json:"shard"`
	AgentPubHex          string                            `json:"agentPubHex"`
	DepositSats          uint64                            `json:"depositSats,omitempty"`
	DepositBEEFHex       string                            `json:"depositBeefHex,omitempty"` // optional external funding BEEF
	DepositVout          uint32                            `json:"depositVout,omitempty"`
	Predicate            string                            `json:"predicate,omitempty"`            // default: "can_spend_sats"
	ProhibitionPredicate string                            `json:"prohibitionPredicate,omitempty"` // default: "forbid_spend_sats"
	MaxFeeSats           uint64                            `json:"maxFeeSats,omitempty"`
	AutomatonID          string                            `json:"automatonId,omitempty"`
	AutomatonSymbol      string                            `json:"automatonSymbol,omitempty"`
	SpendPolicyEnvelope  *spendpolicy.SignedPolicyEnvelope `json:"spendPolicyEnvelope,omitempty"` // optional signed BRC-181 PolicyRecord
}

// VaultSpendProposal contains a deterministic unsigned 1-input vault spend tx + BIP-143 sighash
// for the agent to sign locally with its own private key inside internal/wallet.
type VaultSpendProposal struct {
	VaultID           string `json:"vaultId"`
	UnsignedTxHex     string `json:"unsignedTxHex"`
	SighashHex        string `json:"sighashHex"`
	DestAddress       string `json:"destAddress"`
	ExternalSpendSats uint64 `json:"externalSpendSats"`
	ChangeSats        uint64 `json:"changeSats"`
	FeeSats           uint64 `json:"feeSats"`
}

// CosignVaultSpendInput submits an agent's partially signed 2-of-2 spend proposal for Mangle
// adjudication and conditional Judge co-signing.
type CosignVaultSpendInput struct {
	VaultID                   string           `json:"vaultId"`
	UnsignedTxHex             string           `json:"unsignedTxHex"`
	AgentSigHex               string           `json:"agentSigHex"` // low-S DER + SIGHASH_ALL|FORKID
	KeyRing                   *lattice.KeyRing `json:"keyRing,omitempty"`
	RequireExplicitKeyRing    bool             `json:"-"`
	AuthenticatedCallerPubHex string           `json:"-"`
}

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

func (s *Service) lockVault(vaultID string) func() {
	s.vaultMu.Lock()
	if s.vaultLocks == nil {
		s.vaultLocks = make(map[string]*sync.Mutex)
	}
	mu, ok := s.vaultLocks[vaultID]
	if !ok {
		mu = &sync.Mutex{}
		s.vaultLocks[vaultID] = mu
	}
	s.vaultMu.Unlock()
	mu.Lock()
	return mu.Unlock
}

func (s *Service) vaultIsMainnet() bool {
	return s != nil && s.port != nil && core.NormalizeNetwork(s.port.Network()) == "main"
}

// CreateSpendVault creates a non-custodial 2-of-2 multisig vault (`OP_2 <AgentPub> <JudgePub> OP_2 OP_CHECKMULTISIG`)
// and funds it from either the node wallet (`DepositSats`) or an externally verified BEEF (`DepositBEEFHex`).
func (s *Service) CreateSpendVault(ctx context.Context, in CreateSpendVaultInput) (*SpendVaultRecord, error) {
	id := strings.TrimSpace(in.ID)
	if id == "" {
		return nil, errors.New("memory: vault id is required")
	}
	sh := strings.TrimSpace(in.Shard)
	if sh == "" {
		sh = "default"
	}
	if err := ValidateShardName(sh, false); err != nil {
		return nil, err
	}
	agentPubHex := strings.ToLower(strings.TrimSpace(in.AgentPubHex))
	_, agentPub33, err := core.ParseStrictCompressedPubKey(agentPubHex)
	if err != nil {
		return nil, fmt.Errorf("memory: invalid agentPubHex: %w", err)
	}
	judgePub, err := s.port.SigningPubKey(ctx)
	if err != nil {
		return nil, fmt.Errorf("memory: judge signing pubkey unavailable: %w", err)
	}
	judgePub33 := judgePub.Compressed()
	judgePubHex := hex.EncodeToString(judgePub33)
	lockScript, err := contracts.Build2of2VaultLockingScript(agentPub33, judgePub33)
	if err != nil {
		return nil, err
	}
	lockHex := hex.EncodeToString(lockScript.Bytes())

	pred := strings.TrimSpace(in.Predicate)
	if pred == "" {
		pred = "can_spend_sats"
	}
	prohibPred := strings.TrimSpace(in.ProhibitionPredicate)
	if prohibPred == "" {
		prohibPred = "forbid_spend_sats"
	}
	autoSym := strings.TrimSpace(in.AutomatonSymbol)
	if autoSym == "" && strings.TrimSpace(in.AutomatonID) != "" {
		autoSym = "PROVEN:" + pred
	}

	funded, err := s.fundOrImportSpendVault(ctx, id, lockScript, in)
	if err != nil {
		return nil, err
	}

	rec := &SpendVaultRecord{
		ID:                   id,
		Shard:                sh,
		AgentPubHex:          agentPubHex,
		JudgePubHex:          judgePubHex,
		LockingScriptHex:     lockHex,
		Predicate:            pred,
		ProhibitionPredicate: prohibPred,
		MaxFeeSats:           in.MaxFeeSats,
		AutomatonID:          strings.TrimSpace(in.AutomatonID),
		AutomatonSymbol:      autoSym,
		BalanceSats:          funded.balance,
		TxID:                 funded.txid,
		Vout:                 funded.vout,
		BeefHex:              funded.beefHex,
		Spent:                funded.balance == 0,
		SpendCount:           0,
		UpdatedAt:            time.Now().Unix(),
	}
	if err := s.db.SetJSON("spend_vault:"+id, rec); err != nil {
		return nil, err
	}
	s.recordSpendVaultID(id)
	if in.SpendPolicyEnvelope != nil {
		updated, pErr := s.AttachVaultSpendPolicy(ctx, id, in.SpendPolicyEnvelope)
		if pErr != nil {
			return nil, pErr
		}
		rec = updated
	}
	return rec, nil
}

type vaultFundingResult struct {
	txid    string
	vout    uint32
	balance uint64
	beefHex string
}

func (s *Service) fundOrImportSpendVault(
	ctx context.Context,
	vaultID string,
	lockScript *script.Script,
	in CreateSpendVaultInput,
) (vaultFundingResult, error) {
	if rawHex := strings.TrimSpace(in.DepositBEEFHex); rawHex != "" {
		rawBeef, dErr := hex.DecodeString(rawHex)
		if dErr != nil {
			return vaultFundingResult{}, fmt.Errorf("memory: invalid depositBeefHex: %w", dErr)
		}
		_, tx, _, pErr := guard.ParseBEEF(rawBeef, guard.DefaultBound)
		if pErr != nil || tx == nil {
			return vaultFundingResult{}, fmt.Errorf("memory: parse deposit BEEF: %w", pErr)
		}
		if int(in.DepositVout) >= len(tx.Outputs) || tx.Outputs[in.DepositVout] == nil {
			return vaultFundingResult{}, fmt.Errorf("memory: deposit vout %d out of range", in.DepositVout)
		}
		out := tx.Outputs[in.DepositVout]
		if !bytes.Equal(out.LockingScript.Bytes(), lockScript.Bytes()) {
			return vaultFundingResult{}, errors.New("memory: deposit output script does not match 2-of-2 vault locking script")
		}
		return vaultFundingResult{
			txid:    tx.TxID().String(),
			vout:    in.DepositVout,
			balance: out.Satoshis,
			beefHex: hex.EncodeToString(rawBeef),
		}, nil
	}
	if in.DepositSats == 0 {
		return vaultFundingResult{}, errors.New("memory: depositSats > 0 or depositBeefHex is required to fund 2-of-2 vault")
	}
	spec := &nwallet.OutputTagSpec{
		Basket: nwallet.BasketVaults,
		Tags:   []string{"nektar", "vault", "id:" + vaultID},
		CustomInstructions: fmt.Sprintf(`{"v":1,"kind":"spend_vault_2of2","id":%q,"agentPub":%q}`,
			vaultID, strings.ToLower(strings.TrimSpace(in.AgentPubHex))),
	}
	out := &transaction.TransactionOutput{
		Satoshis:      in.DepositSats,
		LockingScript: lockScript,
	}
	tx, beef, fee, spend, err := s.port.BuildFundedTxWithBasket(
		ctx,
		[]*transaction.TransactionOutput{out},
		"Fund 2-of-2 Nektar Spend Vault "+vaultID,
		[]string{"nektar", "vault", "fund"},
		spec,
	)
	if err != nil {
		return vaultFundingResult{}, fmt.Errorf("memory: fund 2-of-2 vault %q: %w", vaultID, err)
	}
	txid, err := s.port.Broadcast(ctx, tx, fee, spend)
	if err != nil {
		return vaultFundingResult{}, fmt.Errorf("memory: broadcast 2-of-2 vault %q: %w", vaultID, err)
	}
	beefHex := ""
	settledBeef, _, _, bErr := s.finalizeAnchorBEEF(ctx, txid, beef, tx)
	if bErr == nil && len(settledBeef) > 0 {
		beefHex = hex.EncodeToString(settledBeef)
	} else if len(beef) > 0 {
		beefHex = hex.EncodeToString(beef)
	}
	return vaultFundingResult{
		txid:    txid,
		vout:    0,
		balance: in.DepositSats,
		beefHex: beefHex,
	}, nil
}

func (s *Service) recordSpendVaultID(id string) {
	if s == nil || s.db == nil || id == "" {
		return
	}
	var ids []string
	_, _ = s.db.GetJSON(spendVaultIndexKey, &ids)
	if slices.Contains(ids, id) {
		return
	}
	ids = append(ids, id)
	_ = s.db.SetJSON(spendVaultIndexKey, ids)
}

// GetSpendVault loads a persisted 2-of-2 spend vault record by ID.
func (s *Service) GetSpendVault(id string) (*SpendVaultRecord, error) {
	clean := strings.TrimSpace(id)
	if clean == "" {
		return nil, errors.New("memory: vault id is required")
	}
	var rec SpendVaultRecord
	if ok, err := s.db.GetJSON("spend_vault:"+clean, &rec); err != nil {
		return nil, err
	} else if !ok {
		return nil, fmt.Errorf("memory: spend vault %q not found", clean)
	}
	return &rec, nil
}

// ListSpendVaults returns persisted 2-of-2 spend vaults (optionally filtered by shard), newest first.
func (s *Service) ListSpendVaults(shard string) ([]SpendVaultRecord, error) {
	if s == nil || s.db == nil {
		return []SpendVaultRecord{}, nil
	}
	var ids []string
	if ok, err := s.db.GetJSON(spendVaultIndexKey, &ids); err != nil {
		return nil, err
	} else if !ok {
		return []SpendVaultRecord{}, nil
	}
	sh := strings.TrimSpace(shard)
	out := make([]SpendVaultRecord, 0, len(ids))
	for _, id := range slices.Backward(ids) {
		rec, err := s.GetSpendVault(id)
		if err != nil || rec == nil {
			continue
		}
		if sh != "" && rec.Shard != sh {
			continue
		}
		out = append(out, *rec)
	}
	return out, nil
}

// PrepareVaultSpendProposal builds a deterministic unsigned 1-input spend tx against the vault's
// active 2-of-2 UTXO (Output 0 = external P2PKH destAddress, Output 1 = change locked back to exact
// 2-of-2 vault script) and computes the BIP-143 sighash for the agent to sign locally.
func (s *Service) PrepareVaultSpendProposal(vaultID, destAddress string, amountSats, feeSats uint64) (*VaultSpendProposal, error) {
	unlock := s.lockVault(strings.TrimSpace(vaultID))
	defer unlock()

	vault, err := s.GetSpendVault(vaultID)
	if err != nil {
		return nil, err
	}
	if vault.Spent || vault.BalanceSats == 0 || vault.TxID == "" {
		return nil, ErrVaultAlreadySpent
	}
	if amountSats == 0 {
		return nil, errors.New("memory: spend amountSats must be > 0")
	}
	if feeSats == 0 {
		feeSats = defaultVaultFeeSat
	}
	if amountSats+feeSats > vault.BalanceSats {
		return nil, fmt.Errorf("memory: spend %d + fee %d exceeds vault balance %d", amountSats, feeSats, vault.BalanceSats)
	}
	destAddrObj, err := script.NewAddressFromString(strings.TrimSpace(destAddress))
	if err != nil || destAddrObj == nil || len(destAddrObj.PublicKeyHash) != 20 {
		return nil, fmt.Errorf("memory: invalid destination P2PKH address %q: %w", destAddress, err)
	}
	destLock, err := contracts.P2PKHLockingScript(destAddrObj.PublicKeyHash)
	if err != nil {
		return nil, err
	}
	prevTx, prevOut, err := s.resolveSpendVaultUTXO(vault)
	if err != nil {
		return nil, err
	}
	changeSats := vault.BalanceSats - amountSats - feeSats
	if changeSats > 0 && changeSats < vaultDustThresholdSats {
		return nil, fmt.Errorf("%w: proposed change %d sats is below %d-sat dust threshold (adjust amount or sweep full balance)",
			ErrVaultDustChange, changeSats, vaultDustThresholdSats)
	}
	tx := transaction.NewTransaction()
	if err := tx.AddInputFrom(vault.TxID, vault.Vout, vault.LockingScriptHex, vault.BalanceSats, nil); err != nil {
		return nil, fmt.Errorf("memory: add vault input: %w", err)
	}
	tx.Inputs[0].SourceTransaction = prevTx
	tx.AddOutput(&transaction.TransactionOutput{
		Satoshis:      amountSats,
		LockingScript: destLock,
	})
	if changeSats >= vaultDustThresholdSats {
		vaultLockBytes, _ := hex.DecodeString(vault.LockingScriptHex)
		vaultLock := script.Script(vaultLockBytes)
		tx.AddOutput(&transaction.TransactionOutput{
			Satoshis:      changeSats,
			LockingScript: &vaultLock,
		})
	}
	sh32, err := contracts.CalcVaultInputSighash(tx, 0, prevOut)
	if err != nil {
		return nil, err
	}
	return &VaultSpendProposal{
		VaultID:           vault.ID,
		UnsignedTxHex:     tx.Hex(),
		SighashHex:        hex.EncodeToString(sh32),
		DestAddress:       destAddrObj.AddressString,
		ExternalSpendSats: amountSats,
		ChangeSats:        changeSats,
		FeeSats:           feeSats,
	}, nil
}

type parsedVaultSpendTx struct {
	tx             *transaction.Transaction
	destAddress    string
	canonicalDest  string
	externalScript []byte
	externalSats   uint64
	changeSats     uint64
	changeVout     int
	impliedFee     uint64
}

func (s *Service) parseAndValidateVaultSpendTx(vault *SpendVaultRecord, unsignedTxHex string) (*parsedVaultSpendTx, error) {
	tx, err := transaction.NewTransactionFromHex(strings.TrimSpace(unsignedTxHex))
	if err != nil || tx == nil {
		return nil, fmt.Errorf("%w: invalid unsignedTxHex: %w", ErrVaultTxTopology, err)
	}
	if len(tx.Inputs) != 1 {
		return nil, fmt.Errorf("%w: got %d inputs, require exactly 1", ErrVaultTxTopology, len(tx.Inputs))
	}
	in0 := tx.Inputs[0]
	if in0.SourceTXID == nil || !strings.EqualFold(in0.SourceTXID.String(), vault.TxID) || in0.SourceTxOutIndex != vault.Vout {
		return nil, fmt.Errorf("%w: input 0 does not spend active vault UTXO %s:%d", ErrVaultTxTopology, vault.TxID, vault.Vout)
	}
	if len(tx.Outputs) < 1 || len(tx.Outputs) > 2 {
		return nil, fmt.Errorf("%w: got %d outputs, require 1 external P2PKH + at most 1 vault change", ErrVaultTxTopology, len(tx.Outputs))
	}
	vaultLockBytes, err := hex.DecodeString(vault.LockingScriptHex)
	if err != nil {
		return nil, fmt.Errorf("memory: corrupt vault lockingScriptHex: %w", err)
	}
	isMainnet := s.vaultIsMainnet()
	var (
		extCount       int
		changeCount    int
		destAddr       string
		canonicalDest  string
		externalScript []byte
		externalSats   uint64
		changeSats     uint64
		changeVout     = -1
	)
	for i, out := range tx.Outputs {
		if out == nil || out.LockingScript == nil {
			return nil, fmt.Errorf("%w: output %d missing locking script", ErrVaultTxTopology, i)
		}
		if bytes.Equal(out.LockingScript.Bytes(), vaultLockBytes) {
			if out.Satoshis < vaultDustThresholdSats {
				return nil, fmt.Errorf("%w: vault change output %d has %d sats (< %d dust floor)",
					ErrVaultDustChange, i, out.Satoshis, vaultDustThresholdSats)
			}
			changeCount++
			changeSats = out.Satoshis
			changeVout = i
			continue
		}
		addr, okP2PKH := contracts.ExtractStandardP2PKHAddress(out.LockingScript, isMainnet)
		cDest, isData, cErr := spendpolicy.CanonicalDestination(out.LockingScript.Bytes())
		if !okP2PKH {
			// Non-P2PKH outputs are ONLY admitted when a signed BRC-181 PolicyRecord is attached
			// (where BRC-181's `script:` canonical allowlist + OP_RETURN 0-sat rule governs them).
			if vault.SpendPolicyEnvelope == nil || cErr != nil || isData {
				return nil, fmt.Errorf("%w: output %d is neither byte-exact vault change nor standard P2PKH", ErrVaultTxTopology, i)
			}
			addr = cDest
		}
		if out.Satoshis == 0 {
			return nil, fmt.Errorf("%w: external output %d has 0 satoshis", ErrVaultTxTopology, i)
		}
		extCount++
		destAddr = addr
		canonicalDest = cDest
		externalScript = append([]byte(nil), out.LockingScript.Bytes()...)
		externalSats = out.Satoshis
	}
	if extCount != 1 || changeCount > 1 {
		return nil, fmt.Errorf("%w: require exactly 1 external output and <=1 vault change (got ext=%d change=%d)",
			ErrVaultTxTopology, extCount, changeCount)
	}
	if externalSats+changeSats > vault.BalanceSats {
		return nil, fmt.Errorf("%w: output sum %d exceeds vault balance %d", ErrVaultTxTopology, externalSats+changeSats, vault.BalanceSats)
	}
	impliedFee := vault.BalanceSats - externalSats - changeSats
	// Estimate final signed tx size (+150B for OP_0 <72B agentSig> <72B judgeSig>).
	estTxBytes := uint64(len(tx.Bytes())) + 160
	maxFee := vault.MaxFeeSats
	if maxFee == 0 {
		maxFee = max(uint64(500), estTxBytes*2)
	}
	if impliedFee > maxFee {
		return nil, fmt.Errorf("%w: implied miner fee %d sats exceeds maxFeeSats %d", ErrVaultExcessiveFee, impliedFee, maxFee)
	}
	return &parsedVaultSpendTx{
		tx:             tx,
		destAddress:    destAddr,
		canonicalDest:  canonicalDest,
		externalScript: externalScript,
		externalSats:   externalSats,
		changeSats:     changeSats,
		changeVout:     changeVout,
		impliedFee:     impliedFee,
	}, nil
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

	vault, err := s.GetSpendVault(vid)
	if err != nil {
		return nil, err
	}
	if vault.Spent || vault.BalanceSats == 0 || vault.TxID == "" {
		return nil, ErrVaultAlreadySpent
	}

	// 1. Holder-of-key verification: if a BRC-104 caller is present, it MUST own vault.AgentPubHex.
	if caller := strings.ToLower(strings.TrimSpace(in.AuthenticatedCallerPubHex)); caller != "" && !strings.EqualFold(caller, vault.AgentPubHex) {
		return nil, fmt.Errorf("%w: vault belongs to agent %s, caller is %s", ErrHolderMismatch, vault.AgentPubHex, caller)
	}
	if in.RequireExplicitKeyRing {
		if err := s.VerifyActiveKeyRingForCaller(ctx, in.KeyRing, vault.AgentPubHex); err != nil {
			return nil, err
		}
	}

	// 2. Parse and strictly validate the raw wire transaction (never trusting JSON-claimed amounts!).
	parsed, err := s.parseAndValidateVaultSpendTx(vault, in.UnsignedTxHex)
	if err != nil {
		return nil, err
	}
	prevTx, prevOut, err := s.resolveSpendVaultUTXO(vault)
	if err != nil {
		return nil, err
	}
	parsed.tx.Inputs[0].SourceTransaction = prevTx

	// 3. Verify the agent's partial BIP-143 signature over Input 0 before invoking Mangle.
	agentSigBytes, err := hex.DecodeString(strings.TrimSpace(in.AgentSigHex))
	if err != nil {
		return nil, fmt.Errorf("%w: decode agentSigHex: %w", ErrVaultPartialSigInvalid, err)
	}
	agentPubBytes, _ := hex.DecodeString(vault.AgentPubHex)
	if err := contracts.VerifyVaultPartialSig(parsed.tx, 0, prevOut, agentPubBytes, agentSigBytes); err != nil {
		return nil, fmt.Errorf("%w: %w", ErrVaultPartialSigInvalid, err)
	}

	// 4. Optional signed BRC-181 multi-axis spend policy check + atomic reservation BEFORE Mangle!
	var (
		policyAllowance *spendpolicy.AgentAllowance
		policyRes       *spendpolicy.Reservation
	)
	if vault.SpendPolicyEnvelope != nil {
		al, verdict, pErr := s.checkAndReserveVaultBRC181(ctx, vault, parsed, waivers)
		if pErr != nil {
			return s.handleVaultBRC181GateFailure(vault, in, parsed, waivers, verdict, pErr)
		}
		policyAllowance = al
		policyRes = verdict.Reservation
	}

	// 5. Deterministic Robot Judge adjudication (BRC-181 §5.4 tighten-only formal check)!
	queryAtom := fmt.Sprintf(`%s(%q, %q, %d)`, vault.Predicate, vault.AgentPubHex, parsed.destAddress, parsed.externalSats)
	prohibAtom := fmt.Sprintf(`%s(%q, %q, %d)`, vault.ProhibitionPredicate, vault.AgentPubHex, parsed.destAddress, parsed.externalSats)
	adjRes, err := s.Adjudicate(ctx, AdjudicateInput{
		Shard:                     vault.Shard,
		QueryAtom:                 queryAtom,
		ProhibitionQueryAtom:      prohibAtom,
		KeyRing:                   in.KeyRing,
		RequireExplicitKeyRing:    in.RequireExplicitKeyRing,
		AuthenticatedCallerPubHex: in.AuthenticatedCallerPubHex,
		ContextAttrs: map[string]string{
			"vault_id":       vault.ID,
			"vault_txid":     vault.TxID,
			"dest_address":   parsed.destAddress,
			"canonical_dest": parsed.canonicalDest,
			"external_sats":  fmt.Sprintf("%d", parsed.externalSats),
			"implied_fee":    fmt.Sprintf("%d", parsed.impliedFee),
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
			VaultID:           vault.ID,
			DestAddress:       parsed.destAddress,
			ExternalSpendSats: parsed.externalSats,
			ChangeSats:        parsed.changeSats,
			FeeSats:           parsed.impliedFee,
			RemainingSats:     vault.BalanceSats,
			Adjudication:      adjRes,
		}, fmt.Errorf("%w: verdict=%s for %s", ErrVaultSpendNotProven, adjRes.Verdict, queryAtom)
	}
	return s.finalizeVaultCosignBroadcast(ctx, vault, parsed, prevOut, agentSigBytes, adjRes, policyAllowance, policyRes)
}

func (s *Service) finalizeVaultCosignBroadcast(
	ctx context.Context,
	vault *SpendVaultRecord,
	parsed *parsedVaultSpendTx,
	prevOut *transaction.TransactionOutput,
	agentSigBytes []byte,
	adjRes *AdjudicateResult,
	policyAllowance *spendpolicy.AgentAllowance,
	policyRes *spendpolicy.Reservation,
) (*CosignVaultSpendResult, error) {
	sh32, err := contracts.CalcVaultInputSighash(parsed.tx, 0, prevOut)
	if err != nil {
		if policyRes != nil {
			_ = policyRes.Rollback("sighash error")
		}
		return nil, err
	}
	judgePubBytes, _ := hex.DecodeString(vault.JudgePubHex)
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
	parsed.tx.Inputs[0].UnlockingScript = unlockScript
	if err := contracts.VerifyInputScriptChronicleCtx(ctx, parsed.tx, 0, prevOut); err != nil {
		if policyRes != nil {
			_ = policyRes.Rollback("chronicle vm verification failed")
		}
		return nil, fmt.Errorf("memory: 2-of-2 vault spend rejected by Chronicle Script VM: %w", err)
	}
	// BRC-181 §7: last-safe-point freeze re-check immediately before broadcast!
	if policyAllowance != nil {
		if frozen, fReason := policyAllowance.CheckFrozen(); frozen {
			_ = policyRes.Rollback("frozen pre-broadcast")
			return nil, fmt.Errorf("%w: frozen: %s", ErrVaultSpendPolicyRejected, fReason)
		}
	}
	candidateTxID := parsed.tx.TxID().String()
	candidateBeefHex := parsed.tx.Hex()
	if atomicBeef, bErr := parsed.tx.AtomicBEEF(false); bErr == nil && len(atomicBeef) > 0 {
		candidateBeefHex = hex.EncodeToString(atomicBeef)
	}
	txid, err := s.port.Broadcast(ctx, parsed.tx, parsed.impliedFee, parsed.externalSats)
	if err != nil {
		if policyRes != nil {
			// BRC-181 §7 + BRC-326 §4.7: broadcast failure is ambiguous -> fail CLOSED while durably
			// capturing candidateTxID, change metadata, and ReservationSeq so the UI never offers a blind retry!
			uncErr := policyRes.MarkBroadcastUncertainTx(spendpolicy.UncertainTxMeta{
				TxID:          candidateTxID,
				DestAddress:   parsed.destAddress,
				ChangeVout:    parsed.changeVout,
				ChangeSats:    parsed.changeSats,
				SignedBeefHex: candidateBeefHex,
			}, err)
			return &CosignVaultSpendResult{
				VaultID:           vault.ID,
				TxID:              candidateTxID,
				DestAddress:       parsed.destAddress,
				ExternalSpendSats: parsed.externalSats,
				ChangeSats:        parsed.changeSats,
				FeeSats:           parsed.impliedFee,
				RemainingSats:     vault.BalanceSats,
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
		if policyAllowance != nil {
			if rErr := policyAllowance.ReconcileReservation(policyRes.Seq, true); rErr != nil {
				log.Printf("nektar: warn: reconcile BRC-181 vault spend reservation seq=%d: %v", policyRes.Seq, rErr)
			}
			policySpentTotal = policyAllowance.Snapshot(0).SpentTotal
		}
	}
	beefHex := candidateBeefHex

	// 1. Persist the new vault UTXO IMMEDIATELY under the vault lock right after the 2-of-2 spend
	// broadcasts so a downstream NektarAutomaton failure can never lose track of the change outpoint.
	vault.SpendCount++
	vault.UpdatedAt = time.Now().Unix()
	if parsed.changeVout >= 0 && parsed.changeSats > 0 {
		vault.TxID = txid
		vault.Vout = uint32(parsed.changeVout) // #nosec G115 -- changeVout is 0 or 1
		vault.BalanceSats = parsed.changeSats
		vault.BeefHex = beefHex
		vault.Spent = false
	} else {
		vault.BalanceSats = 0
		vault.Spent = true
	}
	if err := s.db.SetJSON("spend_vault:"+vault.ID, vault); err != nil {
		return nil, fmt.Errorf("memory: persist updated vault %q UTXO: %w", vault.ID, err)
	}

	// 2. Advance optional linked NektarAutomaton; if stepping fails, enqueue a retryable
	// PendingAutomatonStep on the vault record instead of rolling back or hiding the live spend txid.
	autoStepTxID, autoErr := s.maybeStepLinkedVaultAutomaton(ctx, vault, adjRes, txid)
	autoPending := false
	autoErrStr := ""
	if autoErr != nil {
		autoPending = true
		autoErrStr = autoErr.Error()
		sym := vault.AutomatonSymbol
		if sym == "" {
			sym = "PROVEN:" + vault.Predicate
		}
		vault.PendingAutomatonSteps = append(vault.PendingAutomatonSteps, PendingAutomatonStep{
			AutomatonID: vault.AutomatonID,
			Symbol:      sym,
			SpendTxID:   txid,
			Transition:  adjRes.Transition,
			LastError:   autoErrStr,
			FailedAt:    time.Now().Unix(),
			Attempts:    1,
		})
		vault.UpdatedAt = time.Now().Unix()
		_ = s.db.SetJSON("spend_vault:"+vault.ID, vault)
	}

	policyVerdict := ""
	policyReason := ""
	if policyRes != nil {
		policyVerdict = string(spendpolicy.VerdictAllowAuto)
		policyReason = "within policy"
	}
	return &CosignVaultSpendResult{
		VaultID:              vault.ID,
		TxID:                 txid,
		BeefHex:              beefHex,
		DestAddress:          parsed.destAddress,
		ExternalSpendSats:    parsed.externalSats,
		ChangeSats:           parsed.changeSats,
		FeeSats:              parsed.impliedFee,
		RemainingSats:        vault.BalanceSats,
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

	vault, err := s.GetSpendVault(vid)
	if err != nil {
		return nil, nil, err
	}
	if len(vault.PendingAutomatonSteps) == 0 {
		return vault, nil, nil
	}
	var (
		remaining []PendingAutomatonStep
		stepTxIDs []string
		firstErr  error
	)
	for _, p := range vault.PendingAutomatonSteps {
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
	vault.PendingAutomatonSteps = remaining
	vault.UpdatedAt = time.Now().Unix()
	if err := s.db.SetJSON("spend_vault:"+vault.ID, vault); err != nil {
		return vault, stepTxIDs, err
	}
	return vault, stepTxIDs, firstErr
}

func (s *Service) maybeStepLinkedVaultAutomaton(
	ctx context.Context,
	vault *SpendVaultRecord,
	adjRes *AdjudicateResult,
	spendTxID string,
) (string, error) {
	if vault.AutomatonID == "" {
		return "", nil
	}
	sym := vault.AutomatonSymbol
	if sym == "" {
		sym = "PROVEN:" + vault.Predicate
	}
	stepped, err := s.StepAutomatonWithVerdict(ctx, StepAutomatonInput{
		ID:         vault.AutomatonID,
		Symbol:     sym,
		Transition: adjRes.Transition,
	})
	if err != nil {
		return "", fmt.Errorf("memory: vault spend broadcast %s succeeded, linked automaton %q step failed: %w", spendTxID, vault.AutomatonID, err)
	}
	if stepped != nil && len(stepped.Steps) > 0 {
		return stepped.Steps[len(stepped.Steps)-1].TxID, nil
	}
	return "", nil
}

func (s *Service) resolveSpendVaultUTXO(vault *SpendVaultRecord) (*transaction.Transaction, *transaction.TransactionOutput, error) {
	if vault == nil || strings.TrimSpace(vault.BeefHex) == "" {
		return nil, nil, errors.New("memory: vault missing funding BEEF/transaction")
	}
	raw, err := hex.DecodeString(strings.TrimSpace(vault.BeefHex))
	if err != nil {
		return nil, nil, fmt.Errorf("memory: decode vault beefHex: %w", err)
	}
	if _, tx, _, bErr := guard.ParseBEEF(raw, guard.DefaultBound); bErr == nil && tx != nil {
		if int(vault.Vout) < len(tx.Outputs) && tx.Outputs[vault.Vout] != nil {
			return tx, tx.Outputs[vault.Vout], nil
		}
	}
	if tx, tErr := transaction.NewTransactionFromBytes(raw); tErr == nil && tx != nil {
		if int(vault.Vout) < len(tx.Outputs) && tx.Outputs[vault.Vout] != nil {
			return tx, tx.Outputs[vault.Vout], nil
		}
	}
	return nil, nil, fmt.Errorf("memory: vault %q funding output %s:%d unresolvable", vault.ID, vault.TxID, vault.Vout)
}

func (s *Service) handleVaultBRC181GateFailure(
	vault *SpendVaultRecord,
	in CosignVaultSpendInput,
	parsed *parsedVaultSpendTx,
	waivers *spendpolicy.EscalationWaivers,
	verdict spendpolicy.DecisionVerdict,
	pErr error,
) (*CosignVaultSpendResult, error) {
	base := &CosignVaultSpendResult{
		VaultID:           vault.ID,
		DestAddress:       parsed.destAddress,
		ExternalSpendSats: parsed.externalSats,
		ChangeSats:        parsed.changeSats,
		FeeSats:           parsed.impliedFee,
		RemainingSats:     vault.BalanceSats,
	}
	if verdict.Kind != spendpolicy.VerdictEscalate {
		base.PolicyVerdict = string(spendpolicy.VerdictReject)
		base.PolicyReason = pErr.Error()
		return base, pErr
	}
	if waivers != nil {
		// Surprise escalation during Check-1 re-entry fails closed cleanly.
		base.PolicyVerdict = string(spendpolicy.VerdictReject)
		base.PolicyReason = "additional escalation required on re-entry: " + verdict.Reason
		return base, fmt.Errorf("%w: %s", ErrVaultSpendPolicyRejected, verdict.Reason)
	}
	escRec, holdErr := s.holdVaultCosignEscalation(vault, in, parsed, verdict)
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
