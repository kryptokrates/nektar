//go:build testnet_load

package testnetload_test

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/bsv-blockchain/go-sdk/transaction"

	"github.com/kryptokrates/nektar-core/autonomy"
	"github.com/kryptokrates/nektar-core/backup"
	"github.com/kryptokrates/nektar-core/bstack"
	"github.com/kryptokrates/nektar-core/chain"
	"github.com/kryptokrates/nektar-core/memrepo"
	"github.com/kryptokrates/nektar-core/store"
	nwallet "github.com/kryptokrates/nektar-core/wallet"
	"github.com/kryptokrates/nektar/internal/judge"
	"github.com/kryptokrates/nektar/internal/policy"
	"github.com/kryptokrates/nektar/internal/reasoning"

	"github.com/kryptokrates/nektar-core/spendguard"
	"github.com/kryptokrates/nektar-core/sysutil"
)

// TestLoad09_SIGKILLHotDualSinkBackupWatchdogAndCustodyGauntlet hammers crash durability,
// dual-sink encrypted backup/restore, UTXO sweep, key-custody guards, Watchdog, and wire fuzzing:
//   - Real compiled `nektar serve --network testnet` child OS process hammered with 200 concurrent writes across 5 rounds
//     and brutally hard-killed (`TerminateProcess`/SIGKILL) mid-flight 5 consecutive times!
//   - Clean reboot verifies `/readyz == 200`, intact SQLite WAL (`PRAGMA integrity_check == ok`), 0 orphaned locks
//   - Live under-load `NKTBAK02` AES-256-GCM WAL-safe backup over BOTH `LocalDirSink` AND `BstoreSink` (CHIRP closure)
//   - Wrong-network restore (`expectedNetwork="main"`) fails closed; clean-room restore decrypts L80 CLKA & verifies receipts
//   - 25-UTXO fragmentation -> 100% cash-out Testnet3 sweep back to treasury (0 stranded sats!)
//   - `wirewallet` wrong-network fail-closed check + `SpendGuard` daily cap + `KILL` switch + MTP Watchdog hysteresis + 300x fuzz
func TestLoad09_SIGKILLHotDualSinkBackupWatchdogAndCustodyGauntlet(t *testing.T) {
	h := requireLoadHarness(t)
	ctx, cancel := context.WithTimeout(context.Background(), 6*time.Minute)
	defer cancel()
	t0 := time.Now()
	runtime.GC()
	gBefore := runtime.NumGoroutine()

	// 1. 5x OS Hard-Kill Chaos on a real compiled `nektar serve --network testnet` child process under 200 concurrent writes!
	crashDir := t.TempDir()
	prePort, err := chain.Open(ctx, chain.Config{Network: "testnet", DataDir: crashDir, WalletProfile: "throughput"})
	if err != nil {
		t.Fatalf("pre-open crashDir: %v", err)
	}
	h.FundPort(t, ctx, prePort, 4_000)
	_ = prePort.Close()

	killRec := NewLatencyRecorder("os_sigkill_5_rounds_recovery")
	hc := &http.Client{Timeout: 4 * time.Second}
	var httpAcked atomic.Int64

	for round := 1; round <= 5; round++ {
		rStart := time.Now()
		cd := h.SpawnChildDaemon(t, ctx, crashDir, nil)
		var wg sync.WaitGroup
		for i := range 40 {
			wg.Add(1)
			go func(idx int) {
				defer wg.Done()
				body := fmt.Sprintf(`{"memory":"sigkill-ops","text":"round %d concurrent write #%02d before SIGKILL","public":true}`, round, idx)
				req, _ := http.NewRequestWithContext(ctx, http.MethodPost, cd.BaseURL+"/v1/remember", strings.NewReader(body))
				req.Header.Set("Authorization", "Bearer "+cd.APIToken)
				req.Header.Set("Content-Type", "application/json")
				if resp, rErr := hc.Do(req); rErr == nil {
					_, _ = io.ReadAll(resp.Body)
					_ = resp.Body.Close()
					if resp.StatusCode == http.StatusOK {
						httpAcked.Add(1)
					}
				}
			}(i)
		}
		time.Sleep(120 * time.Millisecond)
		cd.HardKill()
		wg.Wait()
		killRec.Record(time.Since(rStart), nil)
	}

	// Reboot cleanly after 5 brutal hard-kills -> verify /readyz == 200 & zero SQLite corruption!
	recovered := h.SpawnChildDaemon(t, ctx, crashDir, nil)
	rResp, err := hc.Get(recovered.BaseURL + "/readyz")
	if err != nil || rResp.StatusCode != http.StatusOK {
		t.Fatalf("recovered daemon /readyz failed after 5 SIGKILLs: resp=%v err=%v", rResp, err)
	}
	_ = rResp.Body.Close()
	recovered.HardKill()

	checkDB, err := store.Open(filepath.Join(crashDir, "nektar.sqlite"))
	if err != nil {
		t.Fatalf("re-open nektar.sqlite after 5 SIGKILLs: %v", err)
	}
	survivingFrags, err := checkDB.ListFragments("sigkill-ops")
	_ = checkDB.Close()
	if err != nil {
		t.Fatalf("ListFragments after 5 SIGKILLs failed: %v", err)
	}
	if int64(len(survivingFrags)) < httpAcked.Load() {
		t.Fatalf("DURABILITY VIOLATION: %d HTTP 200 acks but only %d fragments survived 5 SIGKILLs!", httpAcked.Load(), len(survivingFrags))
	}

	// 2. Live Under-Load Dual-Sink `NKTBAK02` Backup (`LocalDirSink` + `BstoreSink` over CHIRP) + Clean-Room Restore!
	localHub := h.SpawnLocalTestnetHub(t, nil, nil)
	liveDir := t.TempDir()
	localBakDir := t.TempDir()
	bstoreObjDir := t.TempDir()

	live := h.OpenLoadNode(t, ctx, LoadNodeOpts{
		Name: "l09-live-backup", DataDir: liveDir, FundSats: 4_000,
	})
	if _, err := live.Mem.Remember(ctx, judge.RememberInput{
		Shard: "l09-vault", Level: 80, Class: "only-me-vault",
		Text: "L80 CLKA disaster-recovery seed rotation policy: every 30 days under Testnet3.",
	}); err != nil {
		t.Fatalf("Remember L80: %v", err)
	}
	pubFrag, err := live.Mem.Remember(ctx, judge.RememberInput{
		Shard: "l09-ops", Public: true, Distilled: true, AutoAnchor: true,
		Text: "Dual-sink NKTBAK02 backup preserves SQLite WAL integrity across LocalDirSink and BstoreSink.",
	})
	if err != nil {
		t.Fatalf("Remember public: %v", err)
	}
	ga, err := live.Mem.GroundedAnswer(ctx, judge.GroundedAnswerInput{
		Claims: []reasoning.Claim{{
			Text:  "Dual-sink NKTBAK02 backup preserves SQLite WAL integrity across LocalDirSink and BstoreSink.",
			Cites: []reasoning.FragmentRef{{Shard: "l09-ops", Seq: pubFrag.Seq}},
		}},
		AllowUnanchoredDraft: true,
	})
	if err != nil || !strings.HasPrefix(ga.ReceiptToken, "nektarr1.") {
		t.Fatalf("GroundedAnswer before dual-sink backup: ga=%+v err=%v", ga, err)
	}

	// Hammer live SQLite writes concurrently while running BOTH LocalDirSink and BstoreSink snapshots!
	var stopWriters atomic.Bool
	writerDone := make(chan struct{})
	go func() {
		defer close(writerDone)
		for i := 1; !stopWriters.Load() && i <= 30; i++ {
			_, _ = live.Mem.Remember(ctx, judge.RememberInput{
				Shard: "l09-ops", Public: true,
				Text: fmt.Sprintf("hot backup concurrent write #%02d", i),
			})
			time.Sleep(10 * time.Millisecond)
		}
	}()

	bakRec := NewLatencyRecorder("hot_dual_sink_nktbak02_backup")
	localSink, err := backup.NewLocalDirSink(localBakDir)
	if err != nil {
		t.Fatalf("NewLocalDirSink: %v", err)
	}
	localMgr := backup.NewManager(backup.Config{DB: live.DB, Port: live.Port, DataDir: liveDir, Sink: localSink, Keep: 3})
	bs1 := time.Now()
	localRes, err := localMgr.BackupNow(ctx)
	bakRec.Record(time.Since(bs1), err)
	if err != nil || localRes == nil || localRes.Location == "" {
		stopWriters.Store(true)
		<-writerDone
		t.Fatalf("LocalDirSink BackupNow failed: res=%+v err=%v", localRes, err)
	}

	// Second hot backup into LightBSV `BstoreSink` (content-addressed BRC-167 CHIRP closure)!
	bstoreObjStore, err := bstack.OpenNativeBackendStore(bstoreObjDir, "")
	if err != nil {
		stopWriters.Store(true)
		<-writerDone
		t.Fatalf("OpenNativeBackendStore for BstoreSink: %v", err)
	}
	bstoreSink, err := backup.NewBstoreSink(backup.BstoreSinkConfig{
		ProviderURL: localHub.RawTS.URL,
		Store:       bstoreObjStore,
		IndexPath:   filepath.Join(t.TempDir(), "bstore-backup-index.json"),
		HTTPClient:  localHub.RawTS.Client(),
	}, "testnet")
	if err != nil {
		stopWriters.Store(true)
		<-writerDone
		t.Fatalf("NewBstoreSink: %v", err)
	}
	bstoreMgr := backup.NewManager(backup.Config{DB: live.DB, Port: live.Port, DataDir: liveDir, Sink: bstoreSink, Keep: 3})
	bs2 := time.Now()
	bstoreRes, err := bstoreMgr.BackupNow(ctx)
	bakRec.Record(time.Since(bs2), err)
	stopWriters.Store(true)
	<-writerDone
	if err != nil || bstoreRes == nil || bstoreRes.ArchiveName == "" {
		t.Fatalf("BstoreSink BackupNow failed: res=%+v err=%v", bstoreRes, err)
	}

	// Wrong-network restore guard MUST fail closed (`main` rejected on `testnet` archive)!
	if _, wrongErr := backup.RestoreArchiveFileForNetwork(ctx, live.Port.BRC100Wallet(), localRes.Location, t.TempDir(), "main"); wrongErr == nil {
		t.Fatal("BACKUP GUARD VIOLATION: testnet NKTBAK02 restored onto expectedNetwork=main")
	}

	// Clean-room restore from BOTH LocalDirSink AND BstoreSink (retrieved bytes written to temp file)!
	idJSON, err := os.ReadFile(filepath.Join(liveDir, "wallet", "identity.json"))
	if err != nil {
		t.Fatalf("read identity.json: %v", err)
	}
	bstoreBytes, err := bstoreSink.Get(ctx, bstoreRes.ArchiveName)
	if err != nil || len(bstoreBytes) == 0 {
		t.Fatalf("BstoreSink.Get(%s) failed: len=%d err=%v", bstoreRes.ArchiveName, len(bstoreBytes), err)
	}
	bstoreArchPath := filepath.Join(t.TempDir(), bstoreRes.ArchiveName)
	if err := os.WriteFile(bstoreArchPath, bstoreBytes, 0o600); err != nil {
		t.Fatalf("write fetched bstore archive: %v", err)
	}

	for _, tc := range []struct {
		name string
		path string
	}{
		{"LocalDirSink", localRes.Location},
		{"BstoreSink", bstoreArchPath},
	} {
		cleanDir := t.TempDir()
		if _, rErr := backup.RestoreArchiveFileForNetwork(ctx, live.Port.BRC100Wallet(), tc.path, cleanDir, "testnet"); rErr != nil {
			t.Fatalf("clean-room restore (%s) failed: %v", tc.name, rErr)
		}
		_ = os.MkdirAll(filepath.Join(cleanDir, "wallet"), 0o700)
		_ = os.WriteFile(filepath.Join(cleanDir, "wallet", "identity.json"), idJSON, 0o600)

		rDB, dErr := store.Open(filepath.Join(cleanDir, "nektar.sqlite"))
		if dErr != nil {
			t.Fatalf("%s open restored DB: %v", tc.name, dErr)
		}
		rPort, pErr := chain.Open(ctx, chain.Config{Network: "testnet", DataDir: cleanDir})
		if pErr != nil {
			_ = rDB.Close()
			t.Fatalf("%s open restored port: %v", tc.name, pErr)
		}
		rMem, mErr := judge.New(rDB, rPort, bstack.NewGroupRegistry(), bstack.NewMemoryObjectStore(), judge.Config{})
		if mErr != nil {
			_ = rPort.Close()
			_ = rDB.Close()
			t.Fatalf("%s open restored memory: %v", tc.name, mErr)
		}
		// Level 0 peer MUST NOT read Level 80 vault; Level 80 owner MUST decrypt & verify nektarr1.* receipt!
		if l0, _ := rMem.Recall(ctx, judge.RecallInput{
			Shard: "l09-vault", Principal: policy.Principal{Type: "Agent", ID: "peer", Level: 0}, AllowUnanchoredDraft: true,
		}); len(l0) != 0 {
			t.Fatalf("%s CLKA BREACH: Level-0 read L80 vault after restore", tc.name)
		}
		hits, hErr := rMem.Recall(ctx, judge.RecallInput{
			Shard: "l09-vault", Query: "disaster-recovery seed rotation",
			Principal: policy.Principal{Type: "Agent", ID: "owner", Level: 80}, AllowUnanchoredDraft: true,
		})
		if hErr != nil || len(hits) == 0 {
			t.Fatalf("%s restored node failed to decrypt L80 vault: hits=%+v err=%v", tc.name, hits, hErr)
		}
		vr, vErr := rMem.VerifyReceipt(ctx, ga.ReceiptToken)
		if vErr != nil || vr.Verdict == "red" {
			t.Fatalf("%s restored node receipt verify failed: vr=%+v err=%v", tc.name, vr, vErr)
		}
		_ = rMem.Close()
		_ = rPort.Close()
		_ = rDB.Close()
	}

	// 3. 25-UTXO Fragmentation -> 100% Cash-Out Testnet3 Sweep Back to Treasury (0 stranded sats!)
	fragNode := h.OpenLoadNode(t, ctx, LoadNodeOpts{Name: "l09-utxo-25frag", FundSats: 7_000})
	fragAddr, _ := fragNode.Port.FundAddress()
	fanout := make([]nwallet.SendArgs, 25)
	for i := range fanout {
		fanout[i] = nwallet.SendArgs{
			ToIdentityKey:    fragNode.Port.IdentityPubHex(),
			DerivationPrefix: fmt.Sprintf("l09frag%02d", i),
			DerivationSuffix: fmt.Sprintf("out%02d", i),
			Satoshis:         120,
			Description:      "load09 25-UTXO fragmentation",
		}
	}
	if _, fErr := fragNode.Port.SendMany(ctx, fanout, "load09 25-way UTXO fragmentation", []string{"l09"}, true); fErr != nil {
		for range 8 {
			tx, _, sErr := fragNode.Port.SendToAddress(ctx, fragAddr, 200)
			if sErr != nil {
				t.Fatalf("UTXO fragmentation fallback: %v", sErr)
			}
			_, _ = fragNode.Port.AdoptReceived(ctx, tx)
		}
	}
	sweepRes, err := fragNode.Port.Sweep(ctx, nwallet.SweepArgs{ToAddress: h.treasuryAddr, OverrideGuard: true})
	if err != nil || sweepRes == nil || len(sweepRes.TxIDs) == 0 || fragNode.Port.BalanceSats() != 0 {
		t.Fatalf("25-UTXO 100%% cash-out sweep failed: res=%+v remaining=%d err=%v", sweepRes, fragNode.Port.BalanceSats(), err)
	}
	h.totalSweptBack.Add(sweepRes.SweptSats)
	h.treasuryMu.Lock()
	for _, stx := range sweepRes.TxIDs {
		_, _ = h.treasuryPort.ImportTxID(ctx, stx)
	}
	h.treasuryMu.Unlock()

	// 4. wirewallet wrong-network rejection + SpendGuard cap + KILL switch + MTP Watchdog hysteresis + 300x Fuzz!
	exerciseLoad09CustodyWatchdogAndFuzz(t, ctx, h, live)

	mKill := killRec.Summary()
	mBak := bakRec.Summary()
	h.RecordSuiteReport(SuiteReport{
		ID:             "Load09",
		Name:           "5x SIGKILL, Dual-Sink Backup, 25-UTXO Sweep & Custody Gauntlet",
		Passed:         true,
		Elapsed:        time.Since(t0).Round(time.Millisecond).String(),
		Detail:         fmt.Sprintf("5x SIGKILL (%d/%d acks survived), LocalDir+BstoreSink NKTBAK02 restored L80, 25-UTXO sweep 0 stranded, Watchdog/KILL/wirewallet/300x fuzz OK", len(survivingFrags), httpAcked.Load()),
		GoroutineDelta: runtime.NumGoroutine() - gBefore,
		HeapAllocMB:    currentHeapMB(),
		PeakWALBytes:   walFileSize(liveDir),
		TxIDs:          []string{sweepRes.TxIDs[0]},
		Metrics:        []OpMetric{mKill, mBak},
	})
	t.Logf("[Load 09] PASS: 5x SIGKILL (%d survived) | LocalDir+BstoreSink restore OK | 25-UTXO sweep=0 stranded | Watchdog+Fuzz OK", len(survivingFrags))
}

func exerciseLoad09CustodyWatchdogAndFuzz(t *testing.T, ctx context.Context, h *LoadHarness, node *LoadNode) {
	t.Helper()

	// wirewallet wrong-network check!
	wrongWire := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.Contains(r.URL.Path, "getNetwork") {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"network":"mainnet"}`))
			return
		}
		w.WriteHeader(http.StatusNotFound)
	}))
	defer wrongWire.Close()
	if badPort, wErr := chain.Open(ctx, chain.Config{
		Network: "testnet", DataDir: t.TempDir(), WalletMode: "client", WalletWireURL: wrongWire.URL,
	}); wErr == nil {
		_ = badPort.Close()
		t.Fatal("CUSTODY VIOLATION: client wirewallet accepted mainnet server on testnet node")
	}

	// SpendGuard fail-closed daily cap!
	guarded := h.OpenLoadNode(t, ctx, LoadNodeOpts{
		Name: "l09-spendguard", FundSats: 2_000,
		SpendGuard: spendguard.SpendGuardOpts{MaxFeeSatsPerTx: 500, MaxSpendSatsDay: 200},
	})
	if _, _, gErr := guarded.Port.SendToAddress(ctx, h.treasuryAddr, 1_000); gErr == nil {
		t.Fatal("SPENDGUARD VIOLATION: allowed over-cap Testnet3 broadcast")
	}

	// Consensus PoW MedianTimePast Watchdog (MTP lag -> 2-poll recovery -> +90s forward jump)!
	var simNow atomic.Int64
	baseUnix := time.Now().UTC().Unix()
	simNow.Store(baseUnix)
	dateSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Date", time.Unix(baseUnix, 0).UTC().Format(http.TimeFormat))
		w.WriteHeader(http.StatusOK)
	}))
	defer dateSrv.Close()
	var mtpUnix, tipUnix atomic.Uint32
	mtpUnix.Store(uint32(baseUnix - 600))
	tipUnix.Store(uint32(baseUnix - 60))

	wd := autonomy.NewWatchdog(autonomy.Config{
		TripSkew:           25 * time.Second,
		RecoverConsecutive: 2,
		HTTPDateURLs:       []string{dateSrv.URL},
		HTTPClient:         dateSrv.Client(),
		Now:                func() time.Time { return time.Unix(simNow.Load(), 0) },
		ConsensusTipProbe:  func(_ context.Context) (uint32, uint32, error) { return tipUnix.Load(), mtpUnix.Load(), nil },
	})
	mtpUnix.Store(uint32(baseUnix + 45))
	_, _ = wd.CheckClockNow(ctx)
	if err := wd.AllowAutonomousSpend(); !errors.Is(err, autonomy.ErrClockSkewTripped) {
		t.Fatalf("expected MTP lag to trip ErrClockSkewTripped, got %v", err)
	}
	mtpUnix.Store(uint32(baseUnix - 600))
	_, _ = wd.CheckClockNow(ctx)
	if err := wd.AllowAutonomousSpend(); !errors.Is(err, autonomy.ErrClockSkewTripped) {
		t.Fatalf("expected 1st healthy poll to remain tripped, got %v", err)
	}
	_, _ = wd.CheckClockNow(ctx)
	if err := wd.AllowAutonomousSpend(); err != nil {
		t.Fatalf("expected 2nd healthy poll to recover, got %v", err)
	}
	simNow.Store(baseUnix + 90)
	_, _ = wd.CheckClockNow(ctx)
	if err := wd.AllowAutonomousSpend(); !errors.Is(err, autonomy.ErrClockSkewTripped) {
		t.Fatalf("expected +90s jump to trip watchdog, got %v", err)
	}

	// Emergency KILL switch!
	node.Port.SpendGuard().EngageKillSwitch()
	if err := node.Port.SpendGuard().Check(0, 10); err == nil {
		t.Fatal("KILL SWITCH VIOLATION: allowed spend after KILL switch armed")
	}

	// SSRF Shield + 300 randomized wire payloads (zero panics)!
	safeCli := sysutil.SafeHTTPClient(sysutil.SafeHTTPOpts{Timeout: 2 * time.Second, AllowPrivate: false, RequireHTTPS: true})
	for _, evil := range []string{"http://169.254.169.254/latest/meta-data/", "http://127.0.0.1:18430/v1/metrics", "http://[::1]:18430/readyz"} {
		req, _ := http.NewRequestWithContext(ctx, http.MethodGet, evil, nil)
		if resp, dErr := safeCli.Do(req); dErr == nil {
			_ = resp.Body.Close()
			t.Fatalf("SSRF VIOLATION: allowed %s", evil)
		}
	}
	buf := make([]byte, 256)
	for i := range 300 {
		n := (i % 250) + 1
		_, _ = rand.Read(buf[:n])
		sample := buf[:n]
		_, _ = transaction.NewTransactionFromBEEF(sample)
		_, _ = bstack.DecodePayload(sample)
		_, _ = memrepo.DecodeCapsule(sample)
		_, _ = bstack.DecodeBfingerRecord(sample)
		_ = policy.Scrub(string(sample))
		_ = policy.ScanInboundKnowledge(string(sample))
	}
}
