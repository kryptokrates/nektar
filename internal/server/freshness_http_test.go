package server

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	ec "github.com/bsv-blockchain/go-sdk/primitives/ec"
	"github.com/bsv-blockchain/go-sdk/transaction"

	"github.com/kryptokrates/nektar-core/bstack"
	"github.com/kryptokrates/nektar-core/chain"
	"github.com/kryptokrates/nektar-core/contracts"
	"github.com/kryptokrates/nektar-core/core"
	"github.com/kryptokrates/nektar-core/merkle"
	"github.com/kryptokrates/nektar-core/protocol"
	"github.com/kryptokrates/nektar/internal/verifycore"
)

func TestCheckFreshnessOverOverlaysDefeatsWithholdingHub(t *testing.T) {
	ctx := context.Background()
	oldLeaf := core.DSHA256([]byte("old-frag"))
	newLeaf := core.DSHA256([]byte("new-frag"))
	oldLeafHex := core.ToHex(oldLeaf)
	newLeafHex := core.ToHex(newLeaf)
	shardTag := core.ComputeAnchorShardTag(core.DSHA256([]byte("genesis-anchor")))
	key := core.ComputeSupersessionKey(oldLeaf)

	supTree := merkle.NewSupersessionSparseMerkleTree()
	supTree.Update(key, core.ComputeSupersessionValue(merkle.SupersessionStatusSuperseded, newLeaf))
	smtProof := supTree.Prove(key)

	// Witness endpoint serving blinded SMT proof at batch #5 (zero plaintext).
	witnessSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasSuffix(r.URL.Path, "/v1/freshness/"+shardTag+"/"+oldLeafHex) {
			http.NotFound(w, r)
			return
		}
		_ = json.NewEncoder(w).Encode(protocol.FragmentFreshnessWitness{
			ShardTag:          shardTag,
			BatchN:            5,
			BlockHeight:       890005,
			SupersededSMTRoot: supTree.RootHex(),
			KeyHex:            smtProof.KeyHex,
			SMTProof:          smtProof,
			Status:            merkle.SupersessionStatusSuperseded,
			ReplacementSeq:    42,
			ReplacementLeaf:   newLeafHex,
		})
	}))
	defer witnessSrv.Close()

	// Dishonest Hub 1 withholds batch #5 and serves stale batch #1!
	lyingHub := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{
			"anchorHeads": []bstack.AnchorHeadAd{{
				ShardTag:          shardTag,
				Net:               "reg",
				BatchN:            1,
				AnchorTxID:        strings.Repeat("1", 64),
				StateHash:         strings.Repeat("2", 64),
				MmrRoot:           strings.Repeat("3", 64),
				SupersededSMTRoot: merkle.DefaultEmptySupersessionSMTRootHex(),
				BlockHeight:       890001,
			}},
		})
	}))
	defer lyingHub.Close()

	// Honest Hub 2 reports batch #5 with WitnessURL.
	honestHub := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{
			"anchorHeads": []bstack.AnchorHeadAd{{
				ShardTag:          shardTag,
				Net:               "reg",
				BatchN:            5,
				AnchorTxID:        strings.Repeat("5", 64),
				StateHash:         strings.Repeat("6", 64),
				MmrRoot:           strings.Repeat("7", 64),
				SupersededSMTRoot: supTree.RootHex(),
				BlockHeight:       890005,
				WitnessURL:        witnessSrv.URL,
			}},
		})
	}))
	defer honestHub.Close()

	verdict := CheckFreshnessWithUTXOBackstop(ctx, FreshnessOverlayOptions{
		HubURLs:           []string{lyingHub.URL, honestHub.URL},
		ShardTag:          shardTag,
		OldBatchN:         1,
		OldLeafHex:        oldLeafHex,
		SkipUTXOBackstop:  true,
		OfflineStructural: true,
	})
	if verdict.Status != verifycore.FreshnessSuperseded || verdict.TipBatchN != 5 || verdict.ReplacementSeq != 42 {
		t.Fatalf("expected honest Hub 2 to defeat lying Hub 1 and prove SUPERSEDED at batch #5, got %+v", verdict)
	}
}

func makeSyntheticAnchorTxServer(t *testing.T, n uint64, size uint64, pubHex string, pkh []byte, nonce byte) (string, string) {
	t.Helper()
	lock, err := contracts.EncodeAnchorLockingScript(contracts.AnchorState{
		OwnerPub:  pubHex,
		OwnerPKH:  pkh,
		N:         n,
		Size:      size,
		R:         core.DSHA256([]byte{nonce, byte(n), 1}),
		Rp:        core.DSHA256([]byte{nonce, byte(n), 2}),
		StateHash: core.DSHA256([]byte{nonce, byte(n), 3}),
		MmrRoot:   core.DSHA256([]byte{nonce, byte(n), 4}),
		Tag:       core.TagRPrime,
		Metanet:   true,
	})
	if err != nil {
		t.Fatal(err)
	}
	tx := transaction.NewTransaction()
	tx.AddOutput(&transaction.TransactionOutput{Satoshis: 1, LockingScript: lock})
	tx.LockTime = uint32(500 + n)
	return strings.ToLower(tx.TxID().String()), hex.EncodeToString(tx.Bytes())
}

func TestCheckFreshnessWithUTXOBackstop_HubOfflineAndWithholding(t *testing.T) {
	ctx := context.Background()
	priv, err := ec.NewPrivateKey()
	if err != nil {
		t.Fatal(err)
	}
	pubHex := hex.EncodeToString(priv.PubKey().Compressed())
	pkh := core.Hash160(priv.PubKey().Compressed())
	tx1, hex1 := makeSyntheticAnchorTxServer(t, 1, 5, pubHex, pkh, 0x41)
	tx2, hex2 := makeSyntheticAnchorTxServer(t, 2, 11, pubHex, pkh, 0x42)
	oldLeafHex := core.ToHex(core.DSHA256([]byte("utxo-frag")))
	shardTag := core.ComputeAnchorShardTag(core.DSHA256([]byte("utxo-shard")))

	indexer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		parts := strings.Split(strings.TrimPrefix(r.URL.Path, "/tx/"), "/")
		if len(parts) == 2 && parts[1] == "hex" {
			if parts[0] == tx1 {
				_, _ = w.Write([]byte(hex1))
				return
			}
			if parts[0] == tx2 {
				_, _ = w.Write([]byte(hex2))
				return
			}
		}
		if len(parts) == 3 && parts[2] == "spent" && parts[0] == tx1 {
			_ = json.NewEncoder(w).Encode(map[string]any{"txid": tx2, "vin": 0})
			return
		}
		http.NotFound(w, r)
	}))
	defer indexer.Close()

	// 1. Hub offline + tx2 unspent -> LATEST_BATCH_UNSPENT with decoded tx2 output.
	vOffline := CheckFreshnessWithUTXOBackstop(ctx, FreshnessOverlayOptions{
		ShardTag:   shardTag,
		OldBatchN:  2,
		OldLeafHex: oldLeafHex,
		AnchorTxID: tx2,
		Network:    "main",
		SpendOpts:  chain.SpendCheckOptions{BaseURLs: []string{indexer.URL}, HTTPClient: indexer.Client()},
	})
	if vOffline.Status != verifycore.FreshnessLatestBatchUnspent || vOffline.LatestUTXO == nil || vOffline.LatestUTXO.N != 2 || vOffline.LatestUTXO.Size != 11 || !vOffline.LatestUTXO.Unspent {
		t.Fatalf("expected LATEST_BATCH_UNSPENT with tx2 decoded, got %+v utxo=%+v", vOffline, vOffline.LatestUTXO)
	}

	// 2. Dishonest Hub claims tip is batch #1, while indexer proves tx1 spent -> tx2 (batch #2) unspent.
	staleHub := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{
			"anchorHeads": []bstack.AnchorHeadAd{{
				ShardTag:          shardTag,
				Net:               "main",
				BatchN:            1,
				AnchorTxID:        tx1,
				StateHash:         strings.Repeat("a", 64),
				MmrRoot:           strings.Repeat("b", 64),
				SupersededSMTRoot: merkle.DefaultEmptySupersessionSMTRootHex(),
			}},
		})
	}))
	defer staleHub.Close()

	vCaught := CheckFreshnessWithUTXOBackstop(ctx, FreshnessOverlayOptions{
		HubURLs:           []string{staleHub.URL},
		ShardTag:          shardTag,
		OldBatchN:         1,
		OldLeafHex:        oldLeafHex,
		AnchorTxID:        tx1,
		Network:           "main",
		SpendOpts:         chain.SpendCheckOptions{BaseURLs: []string{indexer.URL}, HTTPClient: indexer.Client()},
		OfflineStructural: true,
	})
	if vCaught.Status != verifycore.FreshnessNewBatchesUnwitnessed || vCaught.LatestUTXO == nil || vCaught.LatestUTXO.N != 2 || vCaught.LatestUTXO.Hops != 1 {
		t.Fatalf("expected UTXO walk to catch stale Hub tip #1 behind tx2 (#2), got %+v utxo=%+v", vCaught, vCaught.LatestUTXO)
	}

	// 3. Offline memory network must not call indexer.
	hit := false
	guardIdx := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		hit = true
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer guardIdx.Close()
	_ = CheckFreshnessWithUTXOBackstop(ctx, FreshnessOverlayOptions{
		ShardTag:   shardTag,
		OldBatchN:  1,
		OldLeafHex: oldLeafHex,
		AnchorTxID: tx1,
		Network:    "memory",
		SpendOpts:  chain.SpendCheckOptions{BaseURLs: []string{guardIdx.URL}, HTTPClient: guardIdx.Client()},
	})
	if hit {
		t.Fatal("expected network=memory to skip outbound indexer call")
	}
}
