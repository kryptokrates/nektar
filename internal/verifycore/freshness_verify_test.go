package verifycore

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"strings"
	"testing"

	"github.com/kryptokrates/nektar-core/contracts"
	"github.com/kryptokrates/nektar-core/core"
	"github.com/kryptokrates/nektar-core/merkle"
	"github.com/kryptokrates/nektar-core/protocol"
)

func TestVerifyFragmentFreshnessStatesAndTamper(t *testing.T) {
	ctx := context.Background()
	oldLeaf := core.DSHA256([]byte("k-old"))
	newLeaf := core.DSHA256([]byte("k-new"))
	oldLeafHex := hex.EncodeToString(oldLeaf)
	newLeafHex := hex.EncodeToString(newLeaf)
	key := core.ComputeSupersessionKey(oldLeaf)

	// 1. Offline / nil tip -> UNCHECKED_SNAPSHOT (never falsely green!).
	vUnchecked := VerifyFragmentFreshness(ctx, FreshnessCheckInput{OldBatchN: 1, OldLeafHex: oldLeafHex})
	if vUnchecked.Status != FreshnessUncheckedSnapshot || vUnchecked.Badge != "gray" {
		t.Fatalf("expected UNCHECKED_SNAPSHOT/gray, got %+v", vUnchecked)
	}

	// 2. Equivocation detected -> EQUIVOCATION_DETECTED.
	vEq := VerifyFragmentFreshness(ctx, FreshnessCheckInput{OldBatchN: 1, ConflictingTipTxID: strings.Repeat("e", 64)})
	if vEq.Status != FreshnessEquivocationDetected {
		t.Fatalf("expected EQUIVOCATION_DETECTED, got %+v", vEq)
	}

	// 3. Current at tip (empty invalidation SMT, valid non-inclusion proof).
	tree := merkle.NewSupersessionSparseMerkleTree()
	tip := &FreshnessTipAnchor{BatchN: 3, BlockHeight: 890000, SupersededSMTRoot: tree.RootHex()}
	vCur := VerifyFragmentFreshness(ctx, FreshnessCheckInput{
		OldBatchN: 1, OldLeafHex: oldLeafHex, Tip: tip, SMTProof: tree.Prove(key),
	})
	if vCur.Status != FreshnessCurrentAtTip || vCur.Badge != "green" {
		t.Fatalf("expected CURRENT_AT_TIP/green, got %+v", vCur)
	}

	// 4. Higher tip found but witness omitted -> NEW_BATCHES_UNWITNESSED (orange, never green!).
	vMissing := VerifyFragmentFreshness(ctx, FreshnessCheckInput{OldBatchN: 1, OldLeafHex: oldLeafHex, Tip: tip})
	if vMissing.Status != FreshnessNewBatchesUnwitnessed || vMissing.Badge != "orange" {
		t.Fatalf("expected NEW_BATCHES_UNWITNESSED/orange, got %+v", vMissing)
	}

	// 5. Superseded with valid replacement leaf commitment -> SUPERSEDED with verified ReplacementLeafHex.
	tree.Update(key, core.ComputeSupersessionValue(merkle.SupersessionStatusSuperseded, newLeaf))
	tipSup := &FreshnessTipAnchor{BatchN: 4, BlockHeight: 890010, SupersededSMTRoot: tree.RootHex()}
	vSup := VerifyFragmentFreshness(ctx, FreshnessCheckInput{
		OldBatchN: 1, OldLeafHex: oldLeafHex, Tip: tipSup, SMTProof: tree.Prove(key),
		ReplacementSeq: 9, ReplacementLeafHex: newLeafHex,
	})
	if vSup.Status != FreshnessSuperseded || vSup.ReplacementSeq != 9 || vSup.ReplacementLeafHex != newLeafHex {
		t.Fatalf("expected SUPERSEDED with verified replacement leaf, got %+v", vSup)
	}

	// 6. Forged replacement leaf must be stripped even when SMT proof itself is valid.
	vSpoof := VerifyFragmentFreshness(ctx, FreshnessCheckInput{
		OldBatchN: 1, OldLeafHex: oldLeafHex, Tip: tipSup, SMTProof: tree.Prove(key),
		ReplacementSeq: 99, ReplacementLeafHex: hex.EncodeToString(core.DSHA256([]byte("fake"))),
	})
	if vSpoof.Status != FreshnessSuperseded || vSpoof.ReplacementLeafHex != "" || vSpoof.ReplacementSeq != 0 {
		t.Fatalf("expected forged replacement leaf to be cleared, got %+v", vSpoof)
	}

	// 7. Old outpoint spent while tip claims same BatchN -> NEW_BATCHES_UNWITNESSED.
	spent := false
	vSpent := VerifyFragmentFreshness(ctx, FreshnessCheckInput{
		OldBatchN: 4, OldLeafHex: oldLeafHex, Tip: tipSup, SMTProof: tree.Prove(key), OldOutpointUnspent: &spent,
	})
	if vSpent.Status != FreshnessNewBatchesUnwitnessed {
		t.Fatalf("expected spent outpoint at same BatchN to fail closed to NEW_BATCHES_UNWITNESSED, got %+v", vSpent)
	}

	// 8. Tip == nil + unspent old outpoint -> LATEST_BATCH_UNSPENT (batch-level, never false CURRENT_AT_TIP).
	unspent := true
	utxoSnap := &AnchorUTXOSnapshot{TxID: strings.Repeat("a", 64), OutputIndex: 0, Unspent: true, N: 1, Size: 3}
	vLatestUnspent := VerifyFragmentFreshness(ctx, FreshnessCheckInput{
		OldBatchN: 1, OldLeafHex: oldLeafHex, OldOutpointUnspent: &unspent, LatestUTXO: utxoSnap,
	})
	if vLatestUnspent.Status != FreshnessLatestBatchUnspent || vLatestUnspent.Badge != "gray" || vLatestUnspent.LatestUTXO == nil || vLatestUnspent.LatestUTXO.N != 1 {
		t.Fatalf("expected LATEST_BATCH_UNSPENT with LatestUTXO snapshot, got %+v", vLatestUnspent)
	}

	// 9. Tip == nil + spent old outpoint -> NEW_BATCHES_UNWITNESSED (orange).
	vNilSpent := VerifyFragmentFreshness(ctx, FreshnessCheckInput{
		OldBatchN: 1, OldLeafHex: oldLeafHex, OldOutpointUnspent: &spent,
	})
	if vNilSpent.Status != FreshnessNewBatchesUnwitnessed || vNilSpent.Badge != "orange" {
		t.Fatalf("expected nil-tip spent outpoint to return NEW_BATCHES_UNWITNESSED, got %+v", vNilSpent)
	}

	// 10. Hub tip behind LatestUTXO.N -> downgrade stale Hub tip to NEW_BATCHES_UNWITNESSED.
	aheadUTXO := &AnchorUTXOSnapshot{TxID: strings.Repeat("b", 64), OutputIndex: 0, Unspent: true, N: 9, Size: 20}
	vHubBehind := VerifyFragmentFreshness(ctx, FreshnessCheckInput{
		OldBatchN: 1, OldLeafHex: oldLeafHex, Tip: tip, SMTProof: tree.Prove(key), LatestUTXO: aheadUTXO,
	})
	if vHubBehind.Status != FreshnessNewBatchesUnwitnessed || vHubBehind.Badge != "orange" || vHubBehind.LatestUTXO == nil || vHubBehind.LatestUTXO.N != 9 {
		t.Fatalf("expected stale Hub tip behind LatestUTXO to fail closed to NEW_BATCHES_UNWITNESSED, got %+v", vHubBehind)
	}

	// 11. Tampered BatchMetaJSON failing ChainStateQ binding must be rejected.
	rBytes := core.DSHA256([]byte("batch-r"))
	mmrBytes := core.DSHA256([]byte("batch-mmr"))
	prevQ := core.DSHA256([]byte("prev-q"))
	meta := protocol.BatchAnchorMeta{
		Version:           5,
		TreeHash:          core.ToHex(rBytes),
		PrevStateQ:        core.ToHex(prevQ),
		SupersededSMTRoot: tree.RootHex(),
	}
	metaRaw, _ := json.Marshal(meta)
	metaHash, ok := protocol.RecomputeBatchMetaHash(metaRaw)
	if !ok {
		t.Fatal("RecomputeBatchMetaHash failed")
	}
	goodQ := core.ChainStateQ(prevQ, rBytes, metaHash, mmrBytes)
	st := &contracts.AnchorState{N: 4, R: rBytes, MmrRoot: mmrBytes, StateHash: goodQ}
	if err := verifyTipBatchMetaBinding(&FreshnessTipAnchor{SupersededSMTRoot: tree.RootHex(), BatchMetaJSON: metaRaw}, st); err != nil {
		t.Fatalf("expected valid BatchMetaJSON binding to pass, got %v", err)
	}
	badSt := &contracts.AnchorState{N: 4, R: rBytes, MmrRoot: mmrBytes, StateHash: core.DSHA256([]byte("different-q"))}
	if err := verifyTipBatchMetaBinding(&FreshnessTipAnchor{SupersededSMTRoot: tree.RootHex(), BatchMetaJSON: metaRaw}, badSt); err == nil {
		t.Fatal("expected mismatched ChainStateQ binding to fail")
	}
	metaNoPrev := meta
	metaNoPrev.PrevStateQ = ""
	noPrevRaw, _ := json.Marshal(metaNoPrev)
	if err := verifyTipBatchMetaBinding(&FreshnessTipAnchor{SupersededSMTRoot: tree.RootHex(), BatchMetaJSON: noPrevRaw}, st); err == nil {
		t.Fatal("expected missing PrevStateQ on batch N>0 to fail")
	}
}
