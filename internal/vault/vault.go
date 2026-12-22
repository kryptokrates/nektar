// Package vault implements non-custodial post-Chronicle BSV 2-of-2 Multisig Spend Vault
// storage, UTXO resolution, proposal construction, and strict wire-transaction topology guards.
package vault

import (
	"bytes"
	"context"
	"encoding/hex"
	"errors"
	"fmt"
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
	"github.com/kryptokrates/nektar-core/memengine"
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
	spendVaultIndexKey   = "spend_vault_ids:v1"
	DustThresholdSats    = 546 // dust floor for a 71-byte 2-of-2 multisig change output
	DefaultFeeSats       = 250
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

// Record persists a non-custodial post-Chronicle BSV 2-of-2 Multisig Spend Vault
// (`OP_2 <AgentPub33> <JudgePub33> OP_2 OP_CHECKMULTISIG`) bound to a Law Book shard and optional
// L1 NektarAutomaton state covenant.
type Record struct {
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

// CreateInput creates and optionally funds a 2-of-2 policy-cosigned BSV spend vault.
type CreateInput struct {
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

// SpendProposal contains a deterministic unsigned 1-input vault spend tx + BIP-143 sighash
// for the agent to sign locally with its own private key inside internal/wallet.
type SpendProposal struct {
	VaultID           string `json:"vaultId"`
	UnsignedTxHex     string `json:"unsignedTxHex"`
	SighashHex        string `json:"sighashHex"`
	DestAddress       string `json:"destAddress"`
	ExternalSpendSats uint64 `json:"externalSpendSats"`
	ChangeSats        uint64 `json:"changeSats"`
	FeeSats           uint64 `json:"feeSats"`
}

// CosignInput submits an agent's partially signed 2-of-2 spend proposal for Mangle
// adjudication and conditional Judge co-signing.
type CosignInput struct {
	VaultID                   string           `json:"vaultId"`
	UnsignedTxHex             string           `json:"unsignedTxHex"`
	AgentSigHex               string           `json:"agentSigHex"` // low-S DER + SIGHASH_ALL|FORKID
	KeyRing                   *lattice.KeyRing `json:"keyRing,omitempty"`
	RequireExplicitKeyRing    bool             `json:"-"`
	AuthenticatedCallerPubHex string           `json:"-"`
}

// ParsedSpendTx holds strictly validated raw-wire transaction fields extracted from UnsignedTxHex.
type ParsedSpendTx struct {
	Tx             *transaction.Transaction
	DestAddress    string
	CanonicalDest  string
	ExternalScript []byte
	ExternalSats   uint64
	ChangeSats     uint64
	ChangeVout     int
	ImpliedFee     uint64
}

// Manager handles 2-of-2 Spend Vault persistence, per-vault concurrency locking, funding, and wire-tx validation.
type Manager struct {
	base  *memengine.Service
	mu    sync.Mutex
	locks map[string]*sync.Mutex
}

// New constructs a Spend Vault Manager backed by the shared memengine substrate.
func New(base *memengine.Service) *Manager {
	return &Manager{base: base}
}

// Lock acquires the per-vault concurrency lock for vaultID and returns its unlock function.
func (m *Manager) Lock(vaultID string) func() {
	m.mu.Lock()
	if m.locks == nil {
		m.locks = make(map[string]*sync.Mutex)
	}
	mu, ok := m.locks[vaultID]
	if !ok {
		mu = &sync.Mutex{}
		m.locks[vaultID] = mu
	}
	m.mu.Unlock()
	mu.Lock()
	return mu.Unlock
}

func (m *Manager) isMainnet() bool {
	return m != nil && m.base != nil && m.base.Chain() != nil && core.NormalizeNetwork(m.base.Chain().Network()) == "main"
}

// CreateAndFund builds the 2-of-2 multisig locking script, funds or imports the initial UTXO,
// and persists the vault record in SQLite KV (before optional BRC-181 policy attachment).
func (m *Manager) CreateAndFund(ctx context.Context, in CreateInput) (*Record, error) {
	if m == nil || m.base == nil {
		return nil, errors.New("vault: service unavailable")
	}
	id := strings.TrimSpace(in.ID)
	if id == "" {
		return nil, errors.New("vault: id is required")
	}
	unlock := m.Lock(id)
	defer unlock()
	if existing, gErr := m.Get(id); gErr == nil && existing != nil {
		return nil, fmt.Errorf("vault: %q already exists (refusing to overwrite funded UTXO)", id)
	}
	sh := strings.TrimSpace(in.Shard)
	if sh == "" {
		sh = "default"
	}
	if err := memengine.ValidateShardName(sh, false); err != nil {
		return nil, err
	}
	agentPubHex := strings.ToLower(strings.TrimSpace(in.AgentPubHex))
	_, agentPub33, err := core.ParseStrictCompressedPubKey(agentPubHex)
	if err != nil {
		return nil, fmt.Errorf("vault: invalid agentPubHex: %w", err)
	}
	judgePub, err := m.base.Chain().SigningPubKey(ctx)
	if err != nil {
		return nil, fmt.Errorf("vault: judge signing pubkey unavailable: %w", err)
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

	txid, vout, balance, beefHex, err := m.fundOrImport(ctx, id, lockScript, in)
	if err != nil {
		return nil, err
	}
	rec := &Record{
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
		BalanceSats:          balance,
		TxID:                 txid,
		Vout:                 vout,
		BeefHex:              beefHex,
		Spent:                balance == 0,
		SpendCount:           0,
		UpdatedAt:            time.Now().Unix(),
	}
	if err := m.Save(rec); err != nil {
		return nil, err
	}
	m.recordID(id)
	return rec, nil
}

func (m *Manager) fundOrImport(
	ctx context.Context,
	vaultID string,
	lockScript *script.Script,
	in CreateInput,
) (txid string, vout uint32, balance uint64, beefHex string, err error) {
	if rawHex := strings.TrimSpace(in.DepositBEEFHex); rawHex != "" {
		rawBeef, dErr := hex.DecodeString(rawHex)
		if dErr != nil {
			return "", 0, 0, "", fmt.Errorf("vault: invalid depositBeefHex: %w", dErr)
		}
		_, tx, _, pErr := guard.ParseBEEF(rawBeef, guard.DefaultBound)
		if pErr != nil || tx == nil {
			return "", 0, 0, "", fmt.Errorf("vault: parse deposit BEEF: %w", pErr)
		}
		if int(in.DepositVout) >= len(tx.Outputs) || tx.Outputs[in.DepositVout] == nil {
			return "", 0, 0, "", fmt.Errorf("vault: deposit vout %d out of range", in.DepositVout)
		}
		out := tx.Outputs[in.DepositVout]
		if !bytes.Equal(out.LockingScript.Bytes(), lockScript.Bytes()) {
			return "", 0, 0, "", errors.New("vault: deposit output script does not match 2-of-2 vault locking script")
		}
		return tx.TxID().String(), in.DepositVout, out.Satoshis, hex.EncodeToString(rawBeef), nil
	}
	if in.DepositSats == 0 {
		return "", 0, 0, "", errors.New("vault: depositSats > 0 or depositBeefHex is required to fund 2-of-2 vault")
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
	port := m.base.Chain()
	tx, beef, fee, spend, err := port.BuildFundedTxWithBasket(
		ctx,
		[]*transaction.TransactionOutput{out},
		"Fund 2-of-2 Nektar Spend Vault "+vaultID,
		[]string{"nektar", "vault", "fund"},
		spec,
	)
	if err != nil {
		return "", 0, 0, "", fmt.Errorf("vault: fund 2-of-2 vault %q: %w", vaultID, err)
	}
	txid, err = port.Broadcast(ctx, tx, fee, spend)
	if err != nil {
		return "", 0, 0, "", fmt.Errorf("vault: broadcast 2-of-2 vault %q: %w", vaultID, err)
	}
	settledBeef, _, _, bErr := m.base.FinalizeAnchorBEEF(ctx, txid, beef, tx)
	if bErr == nil && len(settledBeef) > 0 {
		beefHex = hex.EncodeToString(settledBeef)
	} else if len(beef) > 0 {
		beefHex = hex.EncodeToString(beef)
	}
	return txid, 0, in.DepositSats, beefHex, nil
}

// Save persists an updated vault Record in SQLite KV.
func (m *Manager) Save(rec *Record) error {
	if m == nil || m.base == nil || m.base.DB() == nil || rec == nil {
		return errors.New("vault: store unavailable")
	}
	return m.base.DB().SetJSON("spend_vault:"+rec.ID, rec)
}

func (m *Manager) recordID(id string) {
	if m == nil || m.base == nil || m.base.DB() == nil || id == "" {
		return
	}
	var ids []string
	_, _ = m.base.DB().GetJSON(spendVaultIndexKey, &ids)
	if slices.Contains(ids, id) {
		return
	}
	ids = append(ids, id)
	_ = m.base.DB().SetJSON(spendVaultIndexKey, ids)
}

// Get loads a persisted 2-of-2 spend vault record by ID.
func (m *Manager) Get(id string) (*Record, error) {
	if m == nil || m.base == nil || m.base.DB() == nil {
		return nil, errors.New("vault: store unavailable")
	}
	clean := strings.TrimSpace(id)
	if clean == "" {
		return nil, errors.New("vault: id is required")
	}
	var rec Record
	if ok, err := m.base.DB().GetJSON("spend_vault:"+clean, &rec); err != nil {
		return nil, err
	} else if !ok {
		return nil, fmt.Errorf("vault: spend vault %q not found", clean)
	}
	return &rec, nil
}

// List returns persisted 2-of-2 spend vaults (optionally filtered by shard), newest first.
func (m *Manager) List(shard string) ([]Record, error) {
	if m == nil || m.base == nil || m.base.DB() == nil {
		return []Record{}, nil
	}
	var ids []string
	if ok, err := m.base.DB().GetJSON(spendVaultIndexKey, &ids); err != nil {
		return nil, err
	} else if !ok {
		return []Record{}, nil
	}
	sh := strings.TrimSpace(shard)
	out := make([]Record, 0, len(ids))
	for _, id := range slices.Backward(ids) {
		rec, err := m.Get(id)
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

// PrepareProposal builds a deterministic unsigned 1-input spend tx against the vault's active
// 2-of-2 UTXO (Output 0 = external P2PKH destAddress, Output 1 = change locked back to exact
// 2-of-2 vault script) and computes the BIP-143 sighash for the agent to sign locally.
func (m *Manager) PrepareProposal(vaultID, destAddress string, amountSats, feeSats uint64) (*SpendProposal, error) {
	unlock := m.Lock(strings.TrimSpace(vaultID))
	defer unlock()

	vault, err := m.Get(vaultID)
	if err != nil {
		return nil, err
	}
	if vault.Spent || vault.BalanceSats == 0 || vault.TxID == "" {
		return nil, ErrVaultAlreadySpent
	}
	if amountSats == 0 {
		return nil, errors.New("vault: spend amountSats must be > 0")
	}
	if feeSats == 0 {
		feeSats = DefaultFeeSats
	}
	if amountSats+feeSats > vault.BalanceSats {
		return nil, fmt.Errorf("vault: spend %d + fee %d exceeds vault balance %d", amountSats, feeSats, vault.BalanceSats)
	}
	destAddrObj, err := script.NewAddressFromString(strings.TrimSpace(destAddress))
	if err != nil || destAddrObj == nil || len(destAddrObj.PublicKeyHash) != 20 {
		return nil, fmt.Errorf("vault: invalid destination P2PKH address %q: %w", destAddress, err)
	}
	destLock, err := contracts.P2PKHLockingScript(destAddrObj.PublicKeyHash)
	if err != nil {
		return nil, err
	}
	prevTx, prevOut, err := ResolveUTXO(vault)
	if err != nil {
		return nil, err
	}
	changeSats := vault.BalanceSats - amountSats - feeSats
	if changeSats > 0 && changeSats < DustThresholdSats {
		return nil, fmt.Errorf("%w: proposed change %d sats is below %d-sat dust threshold (adjust amount or sweep full balance)",
			ErrVaultDustChange, changeSats, DustThresholdSats)
	}
	tx := transaction.NewTransaction()
	if err := tx.AddInputFrom(vault.TxID, vault.Vout, vault.LockingScriptHex, vault.BalanceSats, nil); err != nil {
		return nil, fmt.Errorf("vault: add vault input: %w", err)
	}
	tx.Inputs[0].SourceTransaction = prevTx
	tx.AddOutput(&transaction.TransactionOutput{
		Satoshis:      amountSats,
		LockingScript: destLock,
	})
	if changeSats >= DustThresholdSats {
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
	return &SpendProposal{
		VaultID:           vault.ID,
		UnsignedTxHex:     tx.Hex(),
		SighashHex:        hex.EncodeToString(sh32),
		DestAddress:       destAddrObj.AddressString,
		ExternalSpendSats: amountSats,
		ChangeSats:        changeSats,
		FeeSats:           feeSats,
	}, nil
}

// ParseAndValidateSpendTx strictly validates the raw wire transaction against active vault state
// (1 vault input, 1 external P2PKH/BRC-181 output, <=1 non-dust vault change output, fee ceiling).
func (m *Manager) ParseAndValidateSpendTx(vault *Record, unsignedTxHex string) (*ParsedSpendTx, error) {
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
		return nil, fmt.Errorf("vault: corrupt vault lockingScriptHex: %w", err)
	}
	isMainnet := m.isMainnet()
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
			if out.Satoshis < DustThresholdSats {
				return nil, fmt.Errorf("%w: vault change output %d has %d sats (< %d dust floor)",
					ErrVaultDustChange, i, out.Satoshis, DustThresholdSats)
			}
			changeCount++
			changeSats = out.Satoshis
			changeVout = i
			continue
		}
		addr, okP2PKH := contracts.ExtractStandardP2PKHAddress(out.LockingScript, isMainnet)
		cDest, isData, cErr := spendpolicy.CanonicalDestination(out.LockingScript.Bytes())
		if !okP2PKH {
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
	estTxBytes := uint64(len(tx.Bytes())) + 160
	maxFee := vault.MaxFeeSats
	if maxFee == 0 {
		maxFee = max(uint64(500), estTxBytes*2)
	}
	if impliedFee > maxFee {
		return nil, fmt.Errorf("%w: implied miner fee %d sats exceeds maxFeeSats %d", ErrVaultExcessiveFee, impliedFee, maxFee)
	}
	return &ParsedSpendTx{
		Tx:             tx,
		DestAddress:    destAddr,
		CanonicalDest:  canonicalDest,
		ExternalScript: externalScript,
		ExternalSats:   externalSats,
		ChangeSats:     changeSats,
		ChangeVout:     changeVout,
		ImpliedFee:     impliedFee,
	}, nil
}

// ResolveUTXO decodes a vault's stored BEEF or raw transaction bytes and returns the active UTXO output.
func ResolveUTXO(vault *Record) (*transaction.Transaction, *transaction.TransactionOutput, error) {
	if vault == nil || strings.TrimSpace(vault.BeefHex) == "" {
		return nil, nil, errors.New("vault: missing funding BEEF/transaction")
	}
	raw, err := hex.DecodeString(strings.TrimSpace(vault.BeefHex))
	if err != nil {
		return nil, nil, fmt.Errorf("vault: decode beefHex: %w", err)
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
	return nil, nil, fmt.Errorf("vault: %q funding output %s:%d unresolvable", vault.ID, vault.TxID, vault.Vout)
}
