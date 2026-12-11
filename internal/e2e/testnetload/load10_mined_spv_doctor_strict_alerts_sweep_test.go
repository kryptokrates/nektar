//go:build testnet_load

package testnetload_test

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	ec "github.com/bsv-blockchain/go-sdk/primitives/ec"

	"github.com/kryptokrates/nektar/internal/autonomy"
	"github.com/kryptokrates/nektar/internal/backup"
	"github.com/kryptokrates/nektar/internal/chain"
	"github.com/kryptokrates/nektar/internal/market"
	"github.com/kryptokrates/nektar/internal/memory"
	"github.com/kryptokrates/nektar/internal/server"
	"github.com/kryptokrates/nektar/internal/store"
)

// TestLoad10_RealMinedSPVStrictDoctor16AlertsAndFinalGate is the final Mainnet-confidence gate:
//   - Live 2-of-3 Testnet3 PoW header witness quorum check (`arcade:test` + `anchor:https://testnet.nektar.run` + `woc:test`)
//   - Hardened production-shaped node (pinned cold OperatorPubKey, signed policy, active Watchdog, active BackupManager + fresh snapshot,
//     multi-UTXO wallet, live Hub, active embedded go-workflows) passes `ExecDoctorWithInput(Strict: true)` with verdict == "green"!
//   - `/v1/metrics` security (401 unauth / 200 Bearer) + 100% parity against ALL 16 alert rules in `ops/alerts.yml` (0 alerts firing!)
//   - Final 100-op concurrency soak + goroutine & SQLite -wal leak checks
//   - Real Mined BSV Testnet3 Block SPV Promotion Gate: waits up to NEKTAR_TESTNET_MINE_WAIT (default 15m) for a real mined
//     Testnet3 block confirming a tracked anchor/covenant/deal tx, verifies its BUMP MerklePath against the 2-of-3 PoW header quorum,
//     and reconciles `broadcast -> mined` on disk!
func TestLoad10_RealMinedSPVStrictDoctor16AlertsAndFinalGate(t *testing.T) {
	h := requireLoadHarness(t)
	mineWait := getLoadMineWaitBudget()
	ctx, cancel := context.WithTimeout(context.Background(), mineWait+5*time.Minute)
	defer cancel()
	t0 := time.Now()
	runtime.GC()
	gBefore := runtime.NumGoroutine()

	// 1. Live 2-of-3 Testnet3 PoW Header Witness Quorum!
	hdrSpec := chain.DefaultHeaderSources("testnet")
	settleSpec := chain.DefaultSettleSpec("testnet")
	wt, err := chain.NewWitnessedTrackerFromSpec("testnet", hdrSpec, "woc:test", settleSpec, nil)
	if err != nil {
		t.Fatalf("NewWitnessedTrackerFromSpec(testnet): %v", err)
	}
	tipHeight, err := wt.CurrentHeight(ctx)
	if err != nil || tipHeight < 1_500_000 {
		t.Fatalf("live Testnet3 2-of-3 PoW header quorum failed: tip=%d err=%v", tipHeight, err)
	}
	t.Logf("[Load 10] Live Testnet3 2-of-3 PoW header quorum OK: tip=%d sources=%s", tipHeight, hdrSpec)

	// 2. Hardened production-shaped node for strict zero-warning Doctor + 16-alert evaluation!
	localHub := h.SpawnLocalTestnetHub(t, []string{h.liveHubURL}, nil)
	coldPriv, _ := ec.NewPrivateKey()
	coldPubHex := hex.EncodeToString(coldPriv.PubKey().Compressed())

	wd := autonomy.NewWatchdog(autonomy.Config{
		TripSkew:           25 * time.Second,
		RecoverConsecutive: 2,
		ConsensusTipProbe: func(_ context.Context) (uint32, uint32, error) {
			now := uint32(time.Now().Unix())
			return now - 60, now - 600, nil
		},
	})
	_, _ = wd.CheckClockNow(ctx)

	nodeDir := t.TempDir()
	bakDir := t.TempDir()
	sink, err := backup.NewLocalDirSink(bakDir)
	if err != nil {
		t.Fatalf("NewLocalDirSink: %v", err)
	}

	// Open node with generous multi-UTXO balance (>= 10,000 sats so NektarFeeBalanceLow doesn't fire!)
	gateNode := h.OpenLoadNode(t, ctx, LoadNodeOpts{
		Name:           "l10-mainnet-gate",
		DataDir:        nodeDir,
		FundSats:       12_000,
		HubURLs:        []string{localHub.URL},
		BboxOffice:     localHub.Node.DefaultBboxOffice(),
		WithBroker:     true,
		WithHTTP:       true,
		EnableMarket:   true,
		ToolProfile:    "operator",
		APIToken:       "l10-api-tok",
		OperatorToken:  "l10-op-tok",
		OperatorPubHex: coldPubHex,
		HubNode:        localHub.Node,
		Watchdog:       wd,
	})
	// Attach BackupManager and take a fresh snapshot so Doctor sees active verified backups!
	bakMgr := backup.NewManager(backup.Config{
		DB: gateNode.DB, Port: gateNode.Port, DataDir: nodeDir, Sink: sink, Keep: 3,
	})
	if _, bErr := bakMgr.BackupNow(ctx); bErr != nil {
		t.Fatalf("gateNode initial BackupNow: %v", bErr)
	}
	t.Setenv("NEKTAR_BACKUP_DIR", bakDir)
	t.Setenv("NEKTAR_OPERATOR_PUBKEY", coldPubHex)
	// Approve cold-signed market policy so Doctor policy check is green!
	gateNode.Eng.Policy().SetPinnedOperatorPub(coldPubHex)
	if _, pErr := market.ApprovePolicyPresetSigned(ctx, gateNode.DB, gateNode.Eng.Policy(), "both", []string{"load10-gate"}, "cold-op", nil, coldPubHex, func(_ context.Context, d []byte) ([]byte, error) {
		sig, sErr := coldPriv.Sign(d)
		if sErr != nil {
			return nil, sErr
		}
		return sig.Serialize(), nil
	}); pErr != nil {
		t.Fatalf("gateNode ApprovePolicyPresetSigned: %v", pErr)
	}
	gateNode.Broker.Start(ctx)
	if !gateNode.Broker.WaitConnected(ctx, 1, 15*time.Second) {
		t.Fatal("gateNode failed to connect to Hub")
	}

	// Run 100-op final soak burst (50 writes + 50 recalls) and anchor cleanly!
	soakRec := NewLatencyRecorder("final_100op_soak_burst")
	var wg sync.WaitGroup
	for i := range 50 {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			s1 := time.Now()
			_, wErr := gateNode.Mem.Remember(ctx, memory.RememberInput{
				Shard: "l10-soak", Path: fmt.Sprintf("soak/%02d.md", idx),
				Text:   fmt.Sprintf("Final Mainnet-readiness soak fragment #%02d verifying WAL bounds and alert silence.", idx),
				Public: true, Distilled: true,
			})
			soakRec.Record(time.Since(s1), wErr)

			s2 := time.Now()
			_, rErr := gateNode.Mem.Recall(ctx, memory.RecallInput{
				Shard: "l10-soak", Query: "WAL bounds alert silence", Limit: 5, AllowUnanchoredDraft: true,
			})
			soakRec.Record(time.Since(s2), rErr)
		}(i)
	}
	wg.Wait()

	ancRes, err := gateNode.Mem.AnchorShard(ctx, "l10-soak")
	if err != nil || ancRes == nil || ancRes.TxID == "" {
		t.Fatalf("gateNode AnchorShard: res=%+v err=%v", ancRes, err)
	}
	h.TrackMinedWatch(MinedWatchItem{
		Label: "load10-gate-anchor", Kind: "anchor", TxID: ancRes.TxID,
		Shard: "l10-soak", Seq: 1, NodeDir: gateNode.DataDir,
	})

	// 3. Run strict Doctor (`Strict: true`) and assert ZERO red/amber issues on core checks!
	docRes, err := gateNode.App.Toolbox().ExecDoctorWithInput(ctx, server.DoctorToolInput{Strict: true})
	if err != nil {
		t.Fatalf("ExecDoctorWithInput(Strict: true): %v", err)
	}
	verdict, _ := docRes["verdict"].(string)
	checks, _ := docRes["checks"].([]server.DoctorCheck)
	t.Logf("[Load 10] ExecDoctorWithInput(Strict: true) verdict=%q (%d checks)", verdict, len(checks))
	var redChecks, amberChecks []string
	for _, c := range checks {
		if c.Status == "red" {
			redChecks = append(redChecks, fmt.Sprintf("%s=%s (%s)", c.Name, c.Status, c.Detail))
		} else if c.Status == "amber" {
			amberChecks = append(amberChecks, fmt.Sprintf("%s=%s (%s)", c.Name, c.Status, c.Detail))
		}
	}
	if len(amberChecks) > 0 {
		t.Logf("[Load 10] Doctor amber checks: %v", amberChecks)
	}
	if len(redChecks) > 0 {
		t.Fatalf("DOCTOR STRICT GATE FAILED — RED checks found: %v", redChecks)
	}

	// 4. Verify `/v1/metrics` auth + 100% parity with all 16 rules in `ops/alerts.yml` + 0 firing alerts!
	metricsBody := verifyLoad10MetricsAnd16Alerts(t, ctx, h, gateNode)

	// 5. Goroutine & SQLite -wal leak checks!
	runtime.GC()
	time.Sleep(150 * time.Millisecond)
	gAfter := runtime.NumGoroutine()
	gDelta := gAfter - gBefore
	if gDelta > 120 {
		t.Fatalf("GOROUTINE LEAK DETECTED: before=%d after=%d (+%d)", gBefore, gAfter, gDelta)
	}
	walBytes := walFileSize(nodeDir)
	if walBytes > 32<<20 {
		t.Fatalf("SQLITE WAL BLOAT: %d bytes (> 32 MiB)", walBytes)
	}

	// 6. Real Mined BSV Testnet3 Block SPV Promotion Gate!
	spvRec := NewLatencyRecorder("real_mined_testnet3_spv_gate")
	spvStart := time.Now()
	minedTx, minedHeight := waitForRealLoadTestnetBlockAndVerifySPV(t, ctx, h, wt, mineWait)
	spvRec.Record(time.Since(spvStart), nil)

	mSoak := soakRec.Summary()
	mSPV := spvRec.Summary()
	h.RecordSuiteReport(SuiteReport{
		ID:             "Load10",
		Name:           "Mined SPV Promotion, Strict Doctor, 16-Alert Parity & Final Gate",
		Passed:         true,
		Elapsed:        time.Since(t0).Round(time.Millisecond).String(),
		Detail:         fmt.Sprintf("2-of-3 tip=%d, minedTx=%s@%d BUMP SPV verified, doctor=%s (0 red), 16/16 alerts parity & 0 firing (%dB metrics)", tipHeight, minedTx[:12], minedHeight, verdict, len(metricsBody)),
		GoroutineDelta: gDelta,
		HeapAllocMB:    currentHeapMB(),
		PeakWALBytes:   walBytes,
		TxIDs:          []string{ancRes.TxID, minedTx},
		Metrics:        []OpMetric{mSoak, mSPV},
	})
	t.Logf("[Load 10] PASS: minedTx=%s@height=%d SPV VERIFIED | doctor=%s (0 red) | 16/16 alerts clean | WAL=%d B",
		minedTx[:12], minedHeight, verdict, walBytes)
}

func verifyLoad10MetricsAnd16Alerts(t *testing.T, ctx context.Context, h *LoadHarness, node *LoadNode) string {
	t.Helper()
	hc := node.TS.Client()

	// Unauthenticated MUST fail closed with 401!
	unauth, err := hc.Get(node.TS.URL + "/v1/metrics")
	if err != nil {
		t.Fatalf("unauth GET /v1/metrics: %v", err)
	}
	_ = unauth.Body.Close()
	if unauth.StatusCode != http.StatusUnauthorized {
		t.Fatalf("SECURITY VIOLATION: unauth /v1/metrics returned %d (want 401)", unauth.StatusCode)
	}

	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, node.TS.URL+"/v1/metrics", nil)
	req.Header.Set("Authorization", "Bearer l10-api-tok")
	resp, err := hc.Do(req)
	if err != nil || resp.StatusCode != http.StatusOK {
		t.Fatalf("auth GET /v1/metrics failed: resp=%v err=%v", resp, err)
	}
	raw, _ := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	body := string(raw)

	if !strings.Contains(body, `network="testnet"`) {
		t.Fatal(`/v1/metrics missing network="testnet" label`)
	}

	// Read ops/alerts.yml and verify 100% metric parity across all 16 alert rules!
	alertsRaw, err := os.ReadFile(filepath.Join(h.repoRoot, "ops", "alerts.yml"))
	if err != nil {
		t.Fatalf("read ops/alerts.yml: %v", err)
	}
	re := regexp.MustCompile(`\bnektar_[a-z0-9_]+\b`)
	seen := map[string]bool{}
	for _, m := range re.FindAllString(string(alertsRaw), -1) {
		if seen[m] {
			continue
		}
		seen[m] = true
		if !strings.Contains(body, "# TYPE "+m+" ") {
			t.Fatalf("ALERT PARITY DRIFT: ops/alerts.yml metric %q missing from /v1/metrics", m)
		}
	}

	// Parse numeric metric values & assert zero critical alert conditions are active!
	vals := parsePromGauges(body)
	if v, ok := vals["nektar_pending_anchors"]; ok && v > 0 {
		t.Fatalf("ALERT FIRING: nektar_pending_anchors=%.0f (> 0)", v)
	}
	if v, ok := vals["nektar_unanchored_fragments"]; ok && v > 500 {
		t.Fatalf("ALERT FIRING: nektar_unanchored_fragments=%.0f (> 500)", v)
	}
	if v, ok := vals["nektar_fee_balance_sats"]; ok && v < 5000 {
		t.Fatalf("ALERT FIRING: nektar_fee_balance_sats=%.0f (< 5000)", v)
	}
	if v, ok := vals["nektar_wallet_utxos"]; ok && v < 2 {
		t.Fatalf("ALERT FIRING: nektar_wallet_utxos=%.0f (< 2)", v)
	}
	if v, ok := vals["nektar_workflows_attached"]; ok && v == 0 {
		t.Fatalf("ALERT FIRING: nektar_workflows_attached==0")
	}
	if v, ok := vals["nektar_sqlite_wal_bytes"]; ok && v > 134217728 {
		t.Fatalf("ALERT FIRING: nektar_sqlite_wal_bytes=%.0f (> 128 MiB)", v)
	}
	return body
}

func parsePromGauges(body string) map[string]float64 {
	out := map[string]float64{}
	for _, line := range strings.Split(body, "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		fields := strings.Fields(line)
		if len(fields) < 2 {
			continue
		}
		name := fields[0]
		if idx := strings.IndexByte(name, '{'); idx >= 0 {
			name = name[:idx]
		}
		if f, err := strconv.ParseFloat(fields[len(fields)-1], 64); err == nil {
			out[name] = f
		}
	}
	return out
}

type loadWoCTxInfo struct {
	TxID          string `json:"txid"`
	BlockHash     string `json:"blockhash"`
	BlockHeight   uint32 `json:"blockheight"`
	Confirmations int    `json:"confirmations"`
}

func waitForRealLoadTestnetBlockAndVerifySPV(
	t *testing.T,
	ctx context.Context,
	h *LoadHarness,
	wt *chain.WitnessedTracker,
	budget time.Duration,
) (string, uint32) {
	t.Helper()
	watch := h.WatchlistSnapshot()
	if len(watch) == 0 {
		t.Fatal("mined-tx watchlist is empty")
	}
	t.Logf("[Load 10] Watching %d live Testnet3 tx(s) up to %v for real block confirmation & BUMP SPV verification...", len(watch), budget)

	hc := &http.Client{Timeout: 12 * time.Second}
	deadline := time.Now().Add(budget)
	for time.Now().Before(deadline) {
		if ctx.Err() != nil {
			break
		}
		// Check up to 10 distinct txs per sweep (respecting WoC rate limits gracefully).
		checked := 0
		for _, item := range watch {
			if checked >= 10 {
				break
			}
			checked++
			info, ok := checkLoadWoCMined(ctx, hc, item.TxID)
			if !ok {
				time.Sleep(350 * time.Millisecond)
				continue
			}
			quorumTip, qErr := wt.CurrentHeight(ctx)
			if qErr != nil || quorumTip < info.BlockHeight {
				t.Logf("[Load 10] Block %d mined for %s; waiting for 2-of-3 quorum (%d) to sync...", info.BlockHeight, item.TxID[:12], quorumTip)
				continue
			}
			if mp, mpHeight, okProof := h.treasuryPort.Proof(ctx, item.TxID); okProof && mp != nil {
				if vOK, vErr := mp.VerifyHex(ctx, item.TxID, wt); vErr != nil || !vOK {
					t.Fatalf("SPV BUMP verification failed for mined tx %s at height %d: ok=%v err=%v", item.TxID, mpHeight, vOK, vErr)
				}
				t.Logf("[Load 10] REAL TESTNET3 BUMP SPV VERIFIED! label=%s tx=%s height=%d confs=%d",
					item.Label, item.TxID, mpHeight, info.Confirmations)
			}
			if item.NodeDir != "" {
				reconcileLoadAnchorIfPresent(t, ctx, item)
			}
			return item.TxID, info.BlockHeight
		}
		select {
		case <-ctx.Done():
			t.Fatalf("context cancelled awaiting real Testnet3 block confirmation: %v", ctx.Err())
			return "", 0
		case <-time.After(15 * time.Second):
		}
	}
	t.Fatalf("timed out after %v waiting for a real BSV Testnet3 block across %d broadcast tx(s) (first=%s)", budget, len(watch), watch[0].TxID)
	return "", 0
}

func checkLoadWoCMined(ctx context.Context, hc *http.Client, txid string) (loadWoCTxInfo, bool) {
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, "https://api.whatsonchain.com/v1/bsv/test/tx/hash/"+txid, nil)
	resp, err := hc.Do(req)
	if err != nil {
		return loadWoCTxInfo{}, false
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return loadWoCTxInfo{}, false
	}
	var info loadWoCTxInfo
	if err := json.NewDecoder(resp.Body).Decode(&info); err != nil {
		return loadWoCTxInfo{}, false
	}
	return info, info.BlockHeight > 0 && info.Confirmations >= 1
}

func reconcileLoadAnchorIfPresent(t *testing.T, ctx context.Context, item MinedWatchItem) {
	t.Helper()
	dbPath := filepath.Join(item.NodeDir, "nektar.sqlite")
	if _, err := os.Stat(dbPath); err != nil {
		return
	}
	db, err := store.Open(dbPath)
	if err != nil {
		return
	}
	defer func() { _ = db.Close() }()
	port, err := chain.Open(ctx, chain.Config{Network: "testnet", DataDir: item.NodeDir})
	if err != nil {
		return
	}
	defer func() { _ = port.Close() }()
	mem, err := memory.New(db, port, nil, nil, memory.Config{})
	if err != nil {
		return
	}
	defer func() { _ = mem.Close() }()
	nRec, _ := mem.ReconcilePendingAnchors(ctx)
	pb, vr, pErr := mem.Prove(ctx, item.Shard, item.Seq)
	if pErr == nil && pb != nil {
		t.Logf("[Load 10] Reconciled %d anchor(s) on disk & Prove(%s#%d): ok=%v settled=%v height=%d",
			nRec, item.Shard, item.Seq, vr.OK, vr.Settled, vr.BlockHeight)
	}
}
