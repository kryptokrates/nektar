package verifycore

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/bsv-blockchain/go-sdk/transaction/chaintracker"

	"github.com/kryptokrates/nektar-core/contracts"
	"github.com/kryptokrates/nektar-core/core"
	"github.com/kryptokrates/nektar-core/merkle"
	"github.com/kryptokrates/nektar-core/protocol"
)

// Canonical freshness states reported by VerifyFragmentFreshness.
const (
	FreshnessCurrentAtTip          = "CURRENT_AT_TIP"
	FreshnessLatestBatchUnspent    = "LATEST_BATCH_UNSPENT"
	FreshnessSuperseded            = "SUPERSEDED"
	FreshnessContradicted          = "CONTRADICTED"
	FreshnessForgotten             = "FORGOTTEN"
	FreshnessNewBatchesUnwitnessed = "NEW_BATCHES_UNWITNESSED"
	FreshnessUncheckedSnapshot     = "UNCHECKED_SNAPSHOT"
	FreshnessEquivocationDetected  = "EQUIVOCATION_DETECTED"
)

// AnchorUTXOSnapshot exposes the decoded headers and hash commitments carried directly
// inside a NektarAnchor singleton transaction output (zero plaintext or Space names).
type AnchorUTXOSnapshot struct {
	TxID               string `json:"txid"`
	OutputIndex        uint32 `json:"outputIndex"`
	Unspent            bool   `json:"unspent"`
	Hops               int    `json:"hops,omitempty"`
	ClosedOrReanchored bool   `json:"closedOrReanchored,omitempty"`
	Truncated          bool   `json:"truncated,omitempty"`
	OwnerPub           string `json:"ownerPub,omitempty"`
	N                  uint64 `json:"n"`
	Size               uint64 `json:"size"`
	R                  string `json:"R,omitempty"`
	Rp                 string `json:"Rp,omitempty"`
	StateHash          string `json:"stateHash,omitempty"`
	MmrRoot            string `json:"mmrRoot,omitempty"`
}

// FreshnessTipAnchor holds an SPV-verifiable shard NektarAnchor tip discovered via Overlay Hubs or BSV.
type FreshnessTipAnchor struct {
	ShardTag          string `json:"shardTag,omitempty"`
	BatchN            int64  `json:"batchN"`
	AnchorTxID        string `json:"anchorTxid,omitempty"`
	BlockHeight       int64  `json:"blockHeight,omitempty"`
	StateHash         string `json:"stateHash,omitempty"`
	MmrRoot           string `json:"mmrRoot,omitempty"`
	SupersededSMTRoot string `json:"supersededSmtRoot,omitempty"`
	BatchMetaJSON     []byte `json:"batchMetaJson,omitempty"`
	AnchorBEEF        []byte `json:"anchorBeef,omitempty"`
}

// FreshnessCheckInput supplies the old fragment commitment and optional tip/SMT witness.
type FreshnessCheckInput struct {
	OldBatchN          int64
	OldLeafHex         string
	OldBatchRootHex    string
	OldBatchMMRProof   *merkle.MMRInclusionProof
	Tip                *FreshnessTipAnchor
	ConflictingTipTxID string
	OldOutpointUnspent *bool
	LatestUTXO         *AnchorUTXOSnapshot
	SMTProof           *merkle.SMTProof
	ReplacementSeq     int64
	ReplacementLeafHex string
	Tracker            chaintracker.ChainTracker
	OfflineStructural  bool
	MinDepth           int
}

// FreshnessVerdict reports whether a disclosed fragment is current, outdated, unwitnessed, or forked.
type FreshnessVerdict struct {
	Status             string `json:"status"`
	Badge              string `json:"badge"`
	Summary            string `json:"summary"`
	OldBatchN          int64  `json:"oldBatchN"`
	TipBatchN          int64  `json:"tipBatchN,omitempty"`
	TipBlockHeight     int64  `json:"tipBlockHeight,omitempty"`
	TipAnchorTxID      string `json:"tipAnchorTxid,omitempty"`
	StatusMask         uint8               `json:"statusMask,omitempty"`
	ReplacementSeq     int64               `json:"replacementSeq,omitempty"`
	ReplacementLeafHex string              `json:"replacementLeafHex,omitempty"`
	LatestUTXO         *AnchorUTXOSnapshot `json:"latestUtxo,omitempty"`
}

func verifyTipAnchorSPV(ctx context.Context, tip *FreshnessTipAnchor, tracker chaintracker.ChainTracker, offlineStructural bool, minDepth int) error {
	if len(tip.AnchorBEEF) == 0 {
		return nil
	}
	if minDepth <= 0 {
		minDepth = 1
	}
	st, vr := contracts.VerifyAnchorTxBEEF(ctx, tip.AnchorBEEF, tracker, !offlineStructural, minDepth)
	validBroadcast := !offlineStructural && vr.Reason == "Unsettled" && vr.AncestryVerified
	if st == nil || (!vr.OK && !validBroadcast) {
		return fmt.Errorf("tip anchor SPV failed: %s", vr.Reason)
	}
	if tip.StateHash != "" && !strings.EqualFold(core.ToHex(st.StateHash), strings.TrimSpace(tip.StateHash)) {
		return fmt.Errorf("tip anchor StateHash mismatch")
	}
	if tip.MmrRoot != "" && !strings.EqualFold(core.ToHex(st.MmrRoot), strings.TrimSpace(tip.MmrRoot)) {
		return fmt.Errorf("tip anchor MmrRoot mismatch")
	}
	if len(tip.BatchMetaJSON) > 0 {
		if err := verifyTipBatchMetaBinding(tip, st); err != nil {
			return err
		}
	}
	return nil
}

func verifyTipBatchMetaBinding(tip *FreshnessTipAnchor, st *contracts.AnchorState) error {
	var meta protocol.BatchAnchorMeta
	if err := json.Unmarshal(tip.BatchMetaJSON, &meta); err != nil {
		return fmt.Errorf("invalid tip BatchMetaJSON: %w", err)
	}
	if tip.SupersededSMTRoot != "" && !strings.EqualFold(meta.SupersededSMTRoot, tip.SupersededSMTRoot) {
		return fmt.Errorf("tip SupersededSMTRoot mismatches BatchMetaJSON")
	}
	metaHash, ok := protocol.RecomputeBatchMetaHash(tip.BatchMetaJSON)
	if !ok {
		return fmt.Errorf("invalid tip BatchMetaJSON preimage")
	}
	var prevQ []byte
	switch {
	case strings.TrimSpace(meta.PrevStateQ) != "":
		var dErr error
		prevQ, dErr = hex.DecodeString(strings.TrimSpace(meta.PrevStateQ))
		if dErr != nil || len(prevQ) != 32 {
			return fmt.Errorf("invalid tip BatchMetaJSON prevStateQ")
		}
	case st.N == 0:
		prevQ = core.Zero32Bytes()
	default:
		return fmt.Errorf("tip BatchMetaJSON missing prevStateQ for batch #%d", st.N)
	}
	wantQ := core.ChainStateQ(prevQ, st.R, metaHash, st.MmrRoot)
	if !core.EqualBytes(wantQ, st.StateHash) {
		return fmt.Errorf("tip BatchMetaJSON does not bind to NektarAnchor.StateHash")
	}
	return nil
}

func verifyReplacementCommitment(status uint8, repTag [31]byte, repLeafHex string) bool {
	raw, err := hex.DecodeString(strings.TrimSpace(repLeafHex))
	if err != nil || len(raw) != 32 {
		return false
	}
	want := core.ComputeSupersessionValue(status, raw)
	var got [31]byte
	copy(got[:], want[1:32])
	return got == repTag
}

func evalIncludedFreshnessProof(in FreshnessCheckInput, out FreshnessVerdict) FreshnessVerdict {
	status, repTag, err := merkle.DecodeSupersessionStatus(in.SMTProof)
	if err != nil || status == 0 {
		out.Status = FreshnessNewBatchesUnwitnessed
		out.Badge = "orange"
		out.Summary = fmt.Sprintf("Invalid invalidation SMT status at batch #%d — treat as unverified.", in.Tip.BatchN)
		return out
	}
	out.StatusMask = status
	if in.ReplacementLeafHex != "" && verifyReplacementCommitment(status, repTag, in.ReplacementLeafHex) {
		out.ReplacementSeq = in.ReplacementSeq
		out.ReplacementLeafHex = strings.ToLower(strings.TrimSpace(in.ReplacementLeafHex))
	}
	out.Badge = "red"
	switch {
	case status&merkle.SupersessionStatusForgotten != 0:
		out.Status = FreshnessForgotten
		out.Summary = fmt.Sprintf("Outdated: forgotten/shredded as of batch #%d (block #%d).", in.Tip.BatchN, in.Tip.BlockHeight)
	case status&merkle.SupersessionStatusContradicted != 0:
		out.Status = FreshnessContradicted
		out.Summary = fmt.Sprintf("Outdated: contradicted by a newer fragment as of batch #%d (block #%d).", in.Tip.BatchN, in.Tip.BlockHeight)
	default:
		out.Status = FreshnessSuperseded
		out.Summary = fmt.Sprintf("Outdated: superseded by a newer fragment as of batch #%d (block #%d).", in.Tip.BatchN, in.Tip.BlockHeight)
	}
	return out
}

func evalFreshnessSMT(in FreshnessCheckInput, out FreshnessVerdict) FreshnessVerdict {
	if in.SMTProof == nil {
		out.Status = FreshnessNewBatchesUnwitnessed
		out.Badge = "orange"
		out.Summary = fmt.Sprintf("Tip batch #%d (block #%d) found, but no invalidation SMT proof was supplied.", in.Tip.BatchN, in.Tip.BlockHeight)
		return out
	}
	oldLeafB, err := hex.DecodeString(strings.TrimSpace(in.OldLeafHex))
	if err != nil || len(oldLeafB) != 32 {
		out.Status = FreshnessNewBatchesUnwitnessed
		out.Badge = "orange"
		out.Summary = "Missing or invalid 32-byte fragment leaf for blinded SMT verification."
		return out
	}
	wantKey := core.ComputeSupersessionKey(oldLeafB)
	if !strings.EqualFold(strings.TrimSpace(in.SMTProof.KeyHex), core.ToHex(wantKey[:])) {
		out.Status = FreshnessNewBatchesUnwitnessed
		out.Badge = "orange"
		out.Summary = "SMT proof key does not match blinded hash of this fragment leaf."
		return out
	}
	if err := merkle.VerifySupersessionSMTProof(in.SMTProof, in.Tip.SupersededSMTRoot); err != nil {
		out.Status = FreshnessNewBatchesUnwitnessed
		out.Badge = "orange"
		out.Summary = fmt.Sprintf("Invalid invalidation SMT proof at batch #%d: %v", in.Tip.BatchN, err)
		return out
	}
	if !in.SMTProof.Included {
		out.Status = FreshnessCurrentAtTip
		out.Badge = "green"
		out.Summary = fmt.Sprintf("Current as of batch #%d (block #%d): not superseded, contradicted, or forgotten.", in.Tip.BatchN, in.Tip.BlockHeight)
		return out
	}
	return evalIncludedFreshnessProof(in, out)
}

func checkFreshnessMMRPrefix(in FreshnessCheckInput) bool {
	if in.OldBatchRootHex == "" || in.OldBatchMMRProof == nil || in.Tip.MmrRoot == "" {
		return true
	}
	oldRootB, e1 := hex.DecodeString(strings.TrimSpace(in.OldBatchRootHex))
	tipMMRB, e2 := hex.DecodeString(strings.TrimSpace(in.Tip.MmrRoot))
	return e1 == nil && e2 == nil && len(oldRootB) == 32 && len(tipMMRB) == 32 &&
		merkle.VerifyMMRInclusion(oldRootB, in.OldBatchMMRProof, tipMMRB) == nil
}

func evalNilTipWithUTXO(in FreshnessCheckInput, out FreshnessVerdict) FreshnessVerdict {
	if in.OldOutpointUnspent != nil {
		if !*in.OldOutpointUnspent {
			out.Status, out.Badge = FreshnessNewBatchesUnwitnessed, "orange"
			out.Summary = fmt.Sprintf("Anchor outpoint for batch #%d is spent — newer anchored batch(es) exist on BSV.", in.OldBatchN)
			return out
		}
		out.Status, out.Badge = FreshnessLatestBatchUnspent, "gray"
		out.Summary = fmt.Sprintf("Latest anchored batch on BSV (#%d unspent); fragment-level status inside this batch still requires an SMT proof.", in.OldBatchN)
		return out
	}
	out.Status, out.Badge = FreshnessUncheckedSnapshot, "gray"
	out.Summary = fmt.Sprintf("Verified as of batch #%d only — not checked against latest shard tip.", in.OldBatchN)
	return out
}

// VerifyFragmentFreshness proves strictly offline whether a disclosed fragment anchored at OldBatchN
// is current, superseded/contradicted/forgotten, behind unwitnessed newer batches, or equivocated.
func VerifyFragmentFreshness(ctx context.Context, in FreshnessCheckInput) FreshnessVerdict {
	out := FreshnessVerdict{OldBatchN: in.OldBatchN, LatestUTXO: in.LatestUTXO}
	if strings.TrimSpace(in.ConflictingTipTxID) != "" {
		out.Status, out.Badge = FreshnessEquivocationDetected, "red"
		out.Summary = fmt.Sprintf("Fork conflict detected at shard tip (%s) — do not trust freshness.", in.ConflictingTipTxID)
		return out
	}
	if in.Tip == nil {
		return evalNilTipWithUTXO(in, out)
	}
	out.TipBatchN, out.TipBlockHeight, out.TipAnchorTxID = in.Tip.BatchN, in.Tip.BlockHeight, in.Tip.AnchorTxID
	if in.LatestUTXO != nil && in.LatestUTXO.N > uint64(max(in.Tip.BatchN, int64(0))) { //nolint:gosec // G115: clamped non-negative
		out.Status, out.Badge = FreshnessNewBatchesUnwitnessed, "orange"
		out.Summary = fmt.Sprintf("UTXO chain shows newer batch #%d ahead of Overlay Hub tip #%d — status unverified.", in.LatestUTXO.N, in.Tip.BatchN)
		return out
	}
	if in.Tip.BatchN < in.OldBatchN {
		out.Status, out.Badge = FreshnessNewBatchesUnwitnessed, "orange"
		out.Summary = fmt.Sprintf("Tip batch #%d is older than fragment batch #%d — ignoring stale tip.", in.Tip.BatchN, in.OldBatchN)
		return out
	}
	if err := verifyTipAnchorSPV(ctx, in.Tip, in.Tracker, in.OfflineStructural, in.MinDepth); err != nil {
		out.Status, out.Badge = FreshnessNewBatchesUnwitnessed, "orange"
		out.Summary = fmt.Sprintf("Tip batch #%d failed SPV verification: %v", in.Tip.BatchN, err)
		return out
	}
	if !checkFreshnessMMRPrefix(in) {
		out.Status, out.Badge = FreshnessNewBatchesUnwitnessed, "orange"
		out.Summary = fmt.Sprintf("Fragment batch #%d is not proven inside tip batch #%d MMR.", in.OldBatchN, in.Tip.BatchN)
		return out
	}
	if in.OldOutpointUnspent != nil && !*in.OldOutpointUnspent && in.Tip.BatchN == in.OldBatchN {
		out.Status, out.Badge = FreshnessNewBatchesUnwitnessed, "orange"
		out.Summary = fmt.Sprintf("Anchor outpoint for batch #%d is spent — newer batches exist on BSV.", in.OldBatchN)
		return out
	}
	if in.Tip.SupersededSMTRoot == "" {
		if in.Tip.BatchN > in.OldBatchN {
			out.Status, out.Badge = FreshnessNewBatchesUnwitnessed, "orange"
			out.Summary = fmt.Sprintf("Newer batches exist (#%d > #%d), but anchor lacks SupersededSMTRoot.", in.Tip.BatchN, in.OldBatchN)
			return out
		}
		out.Status, out.Badge = FreshnessUncheckedSnapshot, "gray"
		out.Summary = fmt.Sprintf("Legacy anchor batch #%d lacks SupersededSMTRoot — cannot prove absence of supersession.", in.OldBatchN)
		return out
	}
	return evalFreshnessSMT(in, out)
}
