package server

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/kryptokrates/nektar-core/bstack"
	"github.com/kryptokrates/nektar-core/core"
	"github.com/kryptokrates/nektar-core/merkle"
	"github.com/kryptokrates/nektar-core/protocol"
	"github.com/kryptokrates/nektar/internal/verifycore"
)

func TestFreshnessWatcherCacheAndMCPParity(t *testing.T) {
	ctx := WithCallerAuth(context.Background(), CallerAuth{Authenticated: true, IsOperator: true})
	oldLeaf := core.DSHA256([]byte("watched-old"))
	newLeaf := core.DSHA256([]byte("watched-new"))
	oldLeafHex := core.ToHex(oldLeaf)
	shardTag := core.ComputeAnchorShardTag(core.DSHA256([]byte("watched-genesis")))
	key := core.ComputeSupersessionKey(oldLeaf)

	supTree := merkle.NewSupersessionSparseMerkleTree()
	supTree.Update(key, core.ComputeSupersessionValue(merkle.SupersessionStatusSuperseded, newLeaf))
	smtProof := supTree.Prove(key)

	var hits atomic.Int32
	witSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(protocol.FragmentFreshnessWitness{
			ShardTag: shardTag, BatchN: 3, BlockHeight: 890003,
			SupersededSMTRoot: supTree.RootHex(), KeyHex: smtProof.KeyHex,
			SMTProof: smtProof, Status: merkle.SupersessionStatusSuperseded,
			ReplacementSeq: 7, ReplacementLeaf: core.ToHex(newLeaf),
		})
	}))
	defer witSrv.Close()

	hubSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		hits.Add(1)
		_ = json.NewEncoder(w).Encode(map[string]any{
			"anchorHeads": []bstack.AnchorHeadAd{{
				ShardTag: shardTag, Net: "reg", BatchN: 3,
				AnchorTxID: strings.Repeat("3", 64), StateHash: strings.Repeat("4", 64),
				MmrRoot: strings.Repeat("5", 64), SupersededSMTRoot: supTree.RootHex(),
				BlockHeight: 890003, WitnessURL: witSrv.URL,
			}},
		})
	}))
	defer hubSrv.Close()

	app := &App{}
	app.freshness = newFreshnessManager(app)
	tb := NewToolbox(nil, nil, nil, "judge")
	tb.SetFreshness(app.freshness)

	// 1. MCP watch adds item & runs initial check (hits == 1).
	rawWatch, _ := json.Marshal(map[string]any{
		"action": "freshness_watch", "shardTag": shardTag, "oldBatchN": 1,
		"oldLeafHex": oldLeafHex, "label": "card-1", "freshHubs": []string{hubSrv.URL},
	})
	res, err := tb.Call(ctx, "verify", rawWatch)
	if err != nil {
		t.Fatalf("MCP freshness_watch: %v", err)
	}
	watched := res.(FreshnessWatchItem)
	if watched.LastVerdict == nil || watched.LastVerdict.Status != verifycore.FreshnessSuperseded {
		t.Fatalf("expected SUPERSEDED verdict on watch, got %+v", watched.LastVerdict)
	}
	if got := hits.Load(); got != 1 {
		t.Fatalf("expected 1 hub lookup, got %d", got)
	}

	// 2. Repeated MCP freshness_check serves 5m TTL cache without hitting hub again!
	rawCheck, _ := json.Marshal(map[string]any{
		"action": "freshness_check", "shardTag": shardTag, "oldBatchN": 1,
		"oldLeafHex": oldLeafHex, "freshHubs": []string{hubSrv.URL},
	})
	if _, err := tb.Call(ctx, "verify", rawCheck); err != nil {
		t.Fatalf("MCP freshness_check: %v", err)
	}
	if got := hits.Load(); got != 1 {
		t.Fatalf("expected cached check (hits=1), got %d", got)
	}

	// 3. MCP freshness_list returns item; freshness_unwatch removes it.
	listRes, err := tb.Call(ctx, "verify", json.RawMessage(`{"action":"freshness_list"}`))
	if err != nil || len(listRes.(map[string]any)["items"].([]FreshnessWatchItem)) != 1 {
		t.Fatalf("expected 1 watched item, got res=%v err=%v", listRes, err)
	}
	rawDel, _ := json.Marshal(map[string]any{"action": "freshness_unwatch", "shardTag": shardTag, "oldLeafHex": oldLeafHex})
	if _, err := tb.Call(ctx, "verify", rawDel); err != nil {
		t.Fatalf("MCP freshness_unwatch: %v", err)
	}
	listAfter, _ := tb.Call(ctx, "verify", json.RawMessage(`{"action":"freshness_list"}`))
	if got := len(listAfter.(map[string]any)["items"].([]FreshnessWatchItem)); got != 0 {
		t.Fatalf("expected 0 watched items after unwatch, got %d", got)
	}
}
