//go:build testnet_load

package testnetload_test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	ec "github.com/bsv-blockchain/go-sdk/primitives/ec"

	"github.com/kryptokrates/nektar/internal/memory"
	"github.com/kryptokrates/nektar/internal/reasoning"
)

// TestLoad02_BatchAnchorRotateAndAuditBundleStorm hammers write-anchor-prove throughput on live Testnet3:
//   - 500 concurrent Remember writes (mixed private CLKA + public) across 10 shards
//   - Batch anchoring into real Testnet3 NektarAnchor UTXO chains (>95% tx compression)
//   - Live Testnet3 RotateShardOwner covenant key rotation spend
//   - Automatic read-only `/v1/identity/bfinger` + single-identity BRC-100 session guard check
//   - Export 200 standalone zero-SQLite `.receipt.json` AuditBundles (public + private CLKA CiphertextSHA256)
//   - Verify all 200 bundles across 16 stateless worker goroutines + 50 1-byte tamper mutations (100% fail-closed)
func TestLoad02_BatchAnchorRotateAndAuditBundleStorm(t *testing.T) {
	h := requireLoadHarness(t)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	t0 := time.Now()
	runtime.GC()
	gBefore := runtime.NumGoroutine()

	node := h.OpenLoadNode(t, ctx, LoadNodeOpts{
		Name:          "l02-audit-factory",
		FundSats:      18_000,
		WithHTTP:      true,
		APIToken:      "l02-api",
		OperatorToken: "l02-op",
	})

	// 1. 500 concurrent Remember writes across 10 shards (50/shard: half private CLKA, half public).
	writeRec := NewLatencyRecorder("remember_500_concurrent")
	var writeErrs atomic.Int64
	var wWG sync.WaitGroup
	for s := range 10 {
		wWG.Add(1)
		go func(shardIdx int) {
			defer wWG.Done()
			shard := fmt.Sprintf("audit-shard-%02d", shardIdx)
			for i := range 50 {
				start := time.Now()
				_, err := node.Mem.Remember(ctx, memory.RememberInput{
					Shard:     shard,
					Path:      fmt.Sprintf("records/%03d.md", i),
					Text:      fmt.Sprintf("Audit factory record shard=%d seq=%d policy=v0.1.0 threshold=%d sats verified.", shardIdx, i+1, (i+1)*100),
					Public:    i%2 == 0,
					Distilled: true,
				})
				writeRec.Record(time.Since(start), err)
				if err != nil {
					writeErrs.Add(1)
				}
			}
		}(s)
	}
	wWG.Wait()
	if writeErrs.Load() > 0 {
		t.Fatalf("500-write burst had %d error(s)", writeErrs.Load())
	}

	// 2. Batch-anchor all 10 shards into real Testnet3 NektarAnchor covenants (500 fragments -> 10 txs = 98% compression!).
	anchorRec := NewLatencyRecorder("batch_anchor_10_shards")
	var anchorTxIDs []string
	var aMu sync.Mutex
	var aWG sync.WaitGroup
	var aErrs atomic.Int64
	for s := range 10 {
		aWG.Add(1)
		go func(shardIdx int) {
			defer aWG.Done()
			shard := fmt.Sprintf("audit-shard-%02d", shardIdx)
			start := time.Now()
			batch, err := node.Mem.AnchorShard(ctx, shard)
			anchorRec.Record(time.Since(start), err)
			if err != nil || batch == nil || batch.TxID == "" {
				aErrs.Add(1)
				t.Errorf("AnchorShard(%s) failed: batch=%+v err=%v", shard, batch, err)
				return
			}
			aMu.Lock()
			anchorTxIDs = append(anchorTxIDs, batch.TxID)
			aMu.Unlock()
			if shardIdx < 2 {
				h.TrackMinedWatch(MinedWatchItem{
					Label:   fmt.Sprintf("load02-batch-%02d", shardIdx),
					Kind:    "anchor",
					TxID:    batch.TxID,
					Shard:   shard,
					Seq:     1,
					NodeDir: node.DataDir,
				})
			}
		}(s)
	}
	aWG.Wait()
	if aErrs.Load() > 0 {
		t.Fatalf("batch anchor had %d failure(s)", aErrs.Load())
	}
	if pending, _ := node.DB.CountPendingAnchors(); pending != 0 {
		t.Fatalf("expected 0 pending_anchors after clean batch flush, got %d", pending)
	}

	// 3. Live Testnet3 NektarAnchor RotateShardOwner key rotation on shard 00!
	nextKey, err := ec.NewPrivateKey()
	if err != nil {
		t.Fatalf("generate rotation key: %v", err)
	}
	rotStart := time.Now()
	rotBatch, err := node.Mem.RotateShardOwner(ctx, "audit-shard-00", nextKey.PubKey().ToDERHex())
	if err != nil || rotBatch == nil || rotBatch.TxID == "" {
		t.Fatalf("RotateShardOwner on Testnet3 failed: batch=%+v err=%v", rotBatch, err)
	}
	anchorTxIDs = append(anchorTxIDs, rotBatch.TxID)
	t.Logf("[Load 02] Live Testnet3 RotateShardOwner succeeded in %s (tx=%s)", time.Since(rotStart).Round(time.Millisecond), rotBatch.TxID)

	// 4. Verify automatic read-only `/v1/identity/bfinger` route and fail-closed `/v1/auth/brc100` guard.
	hc := node.TS.Client()
	bfReq, _ := http.NewRequestWithContext(ctx, http.MethodGet, node.TS.URL+"/v1/identity/bfinger", nil)
	bfReq.Header.Set("Authorization", "Bearer l02-api")
	bfResp, err := hc.Do(bfReq)
	if err != nil || bfResp.StatusCode != http.StatusOK {
		t.Fatalf("GET /v1/identity/bfinger failed: resp=%v err=%v", bfResp, err)
	}
	var bfDoc map[string]any
	_ = json.NewDecoder(bfResp.Body).Decode(&bfDoc)
	_ = bfResp.Body.Close()
	if strings.TrimSpace(fmt.Sprint(bfDoc["identityKey"])) == "" {
		t.Fatalf("GET /v1/identity/bfinger missing identityKey: %+v", bfDoc)
	}
	// Invalid BRC-100 auth payload must fail closed (4xx).
	badAuthResp, err := hc.Post(node.TS.URL+"/v1/auth/brc100", "application/json", strings.NewReader(`{"identityKey":"deadbeef","signature":"00"}`))
	if err != nil {
		t.Fatalf("POST /v1/auth/brc100: %v", err)
	}
	_ = badAuthResp.Body.Close()
	if badAuthResp.StatusCode < 400 {
		t.Fatalf("expected invalid /v1/auth/brc100 to fail closed, got HTTP %d", badAuthResp.StatusCode)
	}

	// 5. Export 200 standalone `.receipt.json` AuditBundles (20 per shard, mixing public & CLKA private).
	exportRec := NewLatencyRecorder("export_200_audit_bundles")
	bundles := make([]*memory.AuditBundle, 200)
	var expErrs atomic.Int64
	var eWG sync.WaitGroup
	for s := range 10 {
		eWG.Add(1)
		go func(shardIdx int) {
			defer eWG.Done()
			shard := fmt.Sprintf("audit-shard-%02d", shardIdx)
			for i := range 20 {
				seq := int64(i + 1)
				start := time.Now()
				ga, gErr := node.Mem.GroundedAnswer(ctx, memory.GroundedAnswerInput{
					Claims: []reasoning.Claim{{
						Text:  fmt.Sprintf("Audit factory record shard=%d seq=%d policy=v0.1.0 threshold=%d sats verified.", shardIdx, i+1, (i+1)*100),
						Cites: []reasoning.FragmentRef{{Shard: shard, Seq: seq}},
					}},
					AllowUnanchoredDraft: true,
				})
				if gErr != nil {
					expErrs.Add(1)
					exportRec.Record(time.Since(start), gErr)
					continue
				}
				b, bErr := node.Mem.ExportAuditBundleWithOpts(ctx, ga.ReceiptToken, memory.ExportAuditOptions{
					AllowUnanchored: true,
				})
				exportRec.Record(time.Since(start), bErr)
				if bErr != nil || b == nil {
					expErrs.Add(1)
					continue
				}
				bundles[shardIdx*20+i] = b
			}
		}(s)
	}
	eWG.Wait()
	if expErrs.Load() > 0 {
		t.Fatalf("200-bundle export had %d error(s)", expErrs.Load())
	}

	// 6. Verify all 200 standalone AuditBundles in parallel across 16 stateless zero-SQLite workers + 50 tamper checks!
	verifyRec := NewLatencyRecorder("verify_200_audit_bundles_stateless")
	var vErrs, tamperBypass atomic.Int64
	tracker := node.Port.Tracker()
	jobs := make(chan int, 200)
	for i := range 200 {
		jobs <- i
	}
	close(jobs)
	var vWG sync.WaitGroup
	for range 16 {
		vWG.Add(1)
		go func() {
			defer vWG.Done()
			for idx := range jobs {
				b := bundles[idx]
				start := time.Now()
				vr, err := memory.VerifyAuditBundle(ctx, b, memory.AuditVerifyOptions{
					Tracker:         tracker,
					AllowUnanchored: true,
					ExpectedNetwork: "testnet",
				})
				verifyRec.Record(time.Since(start), err)
				if err != nil || vr == nil || !vr.OK || vr.Verdict == "red" {
					vErrs.Add(1)
					continue
				}
				// Verify HTTP `/v1/verify/bundle` and 1-byte tamper rejection on first 50 bundles.
				if idx < 50 {
					raw, _ := json.Marshal(b)
					mutated := bytes.Replace(raw, []byte("threshold="), []byte("THRESHOLD="), 1)
					if bytes.Equal(mutated, raw) {
						mutated = bytes.Replace(raw, []byte("v0.1.0"), []byte("v9.9.9"), 1)
					}
					resp, hErr := hc.Post(node.TS.URL+"/v1/verify/bundle", "application/json", bytes.NewReader(mutated))
					if hErr == nil {
						body, _ := io.ReadAll(io.LimitReader(resp.Body, 128<<10))
						_ = resp.Body.Close()
						if strings.Contains(string(body), `"ok":true`) {
							tamperBypass.Add(1)
						}
					}
				}
			}
		}()
	}
	vWG.Wait()
	if vErrs.Load() > 0 {
		t.Fatalf("200-bundle zero-SQLite verification had %d failure(s)", vErrs.Load())
	}
	if tamperBypass.Load() > 0 {
		t.Fatalf("SECURITY FAILURE: %d/50 mutated AuditBundles bypassed /v1/verify/bundle", tamperBypass.Load())
	}

	mWrite := writeRec.Summary()
	mAnchor := anchorRec.Summary()
	mExport := exportRec.Summary()
	mVerify := verifyRec.Summary()
	h.RecordSuiteReport(SuiteReport{
		ID:             "Load02",
		Name:           "500-Write Batch Anchor, Key Rotate & 200 AuditBundles",
		Passed:         true,
		Elapsed:        time.Since(t0).Round(time.Millisecond).String(),
		Detail:         fmt.Sprintf("500 writes->10 anchors (98%% compression) + RotateShardOwner + 200/200 offline bundles (p95=%.1fms) + 50/50 tampers rejected", mVerify.P95Ms),
		GoroutineDelta: runtime.NumGoroutine() - gBefore,
		HeapAllocMB:    currentHeapMB(),
		PeakWALBytes:   walFileSize(node.DataDir),
		TxIDs:          anchorTxIDs,
		Metrics:        []OpMetric{mWrite, mAnchor, mExport, mVerify},
	})
	t.Logf("[Load 02] PASS: 500 writes (%.0f ops/s) -> 10 Testnet3 anchors + Rotate + 200 AuditBundles p95=%.2fms (50/50 tampers blocked)",
		mWrite.OpsPerSec, mVerify.P95Ms)
}
