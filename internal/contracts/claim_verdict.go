package contracts

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"strings"

	"github.com/bsv-blockchain/go-sdk/chainhash"
	"github.com/bsv-blockchain/go-sdk/script"
	"github.com/bsv-blockchain/go-sdk/transaction"
	sighash "github.com/bsv-blockchain/go-sdk/transaction/sighash"
)

// ErrMainnetGrothClaimUnavailable is returned fail-closed on BSV mainnet when the ceremony-finalized
// NektarGrothClaimMainnet Rúnar artifact has not yet been compiled and embedded.
var ErrMainnetGrothClaimUnavailable = errors.New("contracts: mainnet Gear 2 NektarGrothClaimMainnet artifact not embedded; finalize >=3-contributor ceremony and recompile with -groth16-mainnet-vk")

func isMainnetNetwork(network string) bool {
	n := strings.ToLower(strings.TrimSpace(network))
	return n == "main" || n == "mainnet"
}

// NektarGrothClaimArtifactName returns the embedded Rúnar artifact name for network
// ("NektarGrothClaimMainnet" on BSV mainnet, "NektarGrothClaim" on testnet/regtest/memory).
func NektarGrothClaimArtifactName(network string) string {
	if isMainnetNetwork(network) {
		return "NektarGrothClaimMainnet"
	}
	return "NektarGrothClaim"
}

// HasMainnetGrothClaimArtifact reports whether a ceremony-finalized NektarGrothClaimMainnet artifact is embedded.
func HasMainnetGrothClaimArtifact() bool {
	_, err := LoadFullArtifact("NektarGrothClaimMainnet")
	return err == nil
}

func loadNektarGrothClaimArtifact(network string) (*FullArtifact, error) {
	name := NektarGrothClaimArtifactName(network)
	art, err := LoadFullArtifact(name)
	if err != nil {
		if isMainnetNetwork(network) {
			return nil, fmt.Errorf("%w: %w", ErrMainnetGrothClaimUnavailable, err)
		}
		return nil, err
	}
	return art, nil
}

// EncodeOutpointBytes returns the canonical 36-byte BIP-143 wire outpoint (32B internal txid || 4B vout LE).
func EncodeOutpointBytes(txid *chainhash.Hash, vout uint32) []byte {
	out := make([]byte, 36)
	if txid != nil {
		copy(out[:32], txid.CloneBytes())
	}
	binary.LittleEndian.PutUint32(out[32:36], vout)
	return out
}

// ClaimVerdictState holds the 4 OP_RETURN state fields of ClaimVerdict.runar.go.
type ClaimVerdictState struct {
	ReceiptHash []byte // 32B
	JournalRoot []byte // 32B
	QueryID     []byte // <= 75B
	PayeePKH    []byte // 20B
}

// Validate checks ClaimVerdict state field invariants fail-closed.
func (s ClaimVerdictState) Validate() error {
	if len(s.ReceiptHash) != 32 {
		return fmt.Errorf("contracts: ClaimVerdict receiptHash must be 32 bytes, got %d", len(s.ReceiptHash))
	}
	if len(s.JournalRoot) != 32 {
		return fmt.Errorf("contracts: ClaimVerdict journalRoot must be 32 bytes, got %d", len(s.JournalRoot))
	}
	if len(s.QueryID) > 75 {
		return fmt.Errorf("contracts: ClaimVerdict queryId must be <= 75 bytes, got %d", len(s.QueryID))
	}
	if len(s.PayeePKH) != 20 {
		return fmt.Errorf("contracts: ClaimVerdict payeePkh must be 20 bytes, got %d", len(s.PayeePKH))
	}
	return nil
}

// ClaimVerdictCodePart returns the exact compiled code bytes of ClaimVerdict.json (for embedding in NektarGrothClaim).
func ClaimVerdictCodePart() ([]byte, error) {
	art, err := LoadFullArtifact("ClaimVerdict")
	if err != nil {
		return nil, err
	}
	return BuildCodePart(art, nil)
}

// EncodeClaimVerdictLockingScript builds <ClaimVerdict code> OP_RETURN <ReceiptHash><JournalRoot><QueryID><PayeePKH>.
func EncodeClaimVerdictLockingScript(st ClaimVerdictState) (*script.Script, error) {
	if err := st.Validate(); err != nil {
		return nil, err
	}
	art, err := LoadFullArtifact("ClaimVerdict")
	if err != nil {
		return nil, err
	}
	return BuildStatefulLockingScript(art, nil, map[string]any{
		"receiptHash": st.ReceiptHash,
		"journalRoot": st.JournalRoot,
		"queryId":     st.QueryID,
		"payeePkh":    st.PayeePKH,
	})
}

// DecodeClaimVerdict verifies that lockScript starts with the exact embedded ClaimVerdict codePart + OP_RETURN
// and decodes its 4 state fields.
func DecodeClaimVerdict(lockScript []byte) (*ClaimVerdictState, error) {
	code, err := ClaimVerdictCodePart()
	if err != nil {
		return nil, err
	}
	if len(lockScript) <= len(code)+1 || !bytes.Equal(lockScript[:len(code)], code) || lockScript[len(code)] != 0x6a {
		return nil, errors.New("contracts: locking script is not a valid ClaimVerdict covenant")
	}
	art, err := LoadFullArtifact("ClaimVerdict")
	if err != nil {
		return nil, err
	}
	stateRaw := lockScript[len(code)+1:]
	vals, err := DeserializeStateFields(art.StateFields, stateRaw)
	if err != nil {
		return nil, fmt.Errorf("contracts: deserialize ClaimVerdict state: %w", err)
	}
	rh, _ := vals["receiptHash"].([]byte)
	jr, _ := vals["journalRoot"].([]byte)
	qid, _ := vals["queryId"].([]byte)
	pkh, _ := vals["payeePkh"].([]byte)
	st := &ClaimVerdictState{
		ReceiptHash: rh,
		JournalRoot: jr,
		QueryID:     qid,
		PayeePKH:    pkh,
	}
	if err := st.Validate(); err != nil {
		return nil, err
	}
	return st, nil
}

// BuildClaimVerdictAuthorizeUnlock constructs the OP_PUSH_TX unlocking script for ClaimVerdict.Authorize(paySats)
// co-spent alongside DisclosureSale.BuyGated (or any consumer contract sharing [payOut, changeOut]).
func BuildClaimVerdictAuthorizeUnlock(
	tx *transaction.Transaction,
	inputIdx int,
	verdictOut *transaction.TransactionOutput,
	paySats uint64,
	changePKH []byte,
	changeAmount uint64,
) (*script.Script, error) {
	if verdictOut == nil || verdictOut.LockingScript == nil {
		return nil, errors.New("contracts: ClaimVerdict.Authorize requires verdictOut locking script")
	}
	if paySats == 0 {
		return nil, errors.New("contracts: ClaimVerdict.Authorize requires paySats >= 1")
	}
	if len(changePKH) == 0 {
		changePKH = make([]byte, 20)
	}
	if len(changePKH) != 20 {
		return nil, fmt.Errorf("contracts: ClaimVerdict.Authorize changePKH must be 20 bytes, got %d", len(changePKH))
	}
	art, err := LoadFullArtifact("ClaimVerdict")
	if err != nil {
		return nil, err
	}
	codePart, err := ClaimVerdictCodePart()
	if err != nil {
		return nil, err
	}
	prevScript := []byte(*verdictOut.LockingScript)
	codeSepIdx := ResolveMethodCodeSepOffset(art, prevScript, 0)
	preimage, err := ComputeOpPushTxPreimage(tx, inputIdx, prevScript, verdictOut.Satoshis, codeSepIdx, sighash.AllForkID)
	if err != nil {
		return nil, fmt.Errorf("contracts: ClaimVerdict.Authorize preimage: %w", err)
	}
	return BuildMethodUnlockingScript(art, "authorize", codePart, []any{
		paySats,
		changePKH,
		changeAmount,
		preimage,
	})
}
