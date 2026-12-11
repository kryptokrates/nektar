//go:build testnet_load

// Package testnetload_test executes 10 radically different high-load end-to-end suites
// against live BSV Testnet3, live https://testnet.nektar.run, and co-spawned local
// Testnet3 replica Hubs fronted by a programmable ChaosProxy.
//
// Run all 10 suites and emit artifacts/testnet-load-report.{json,md}:
//
//	go test -tags testnet_load -v -count=1 -timeout 45m ./internal/e2e/testnetload/...
package testnetload_test

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/bsv-blockchain/go-sdk/script"
	"github.com/bsv-blockchain/go-sdk/transaction"
	"github.com/bsv-blockchain/go-sdk/transaction/template/p2pkh"
	sdkwallet "github.com/bsv-blockchain/go-sdk/wallet"

	"github.com/kryptokrates/nektar/internal/autonomy"
	"github.com/kryptokrates/nektar/internal/backup"
	"github.com/kryptokrates/nektar/internal/bstack"
	"github.com/kryptokrates/nektar/internal/chain"
	"github.com/kryptokrates/nektar/internal/core"
	"github.com/kryptokrates/nektar/internal/discovery"
	"github.com/kryptokrates/nektar/internal/eventbus"
	"github.com/kryptokrates/nektar/internal/hub"
	"github.com/kryptokrates/nektar/internal/market"
	"github.com/kryptokrates/nektar/internal/memory"
	"github.com/kryptokrates/nektar/internal/policy"
	"github.com/kryptokrates/nektar/internal/server"
	"github.com/kryptokrates/nektar/internal/store"
	"github.com/kryptokrates/nektar/internal/vector"
	nwallet "github.com/kryptokrates/nektar/internal/wallet"
)

const (
	defaultLiveTestnetHub = "https://testnet.nektar.run"
	minLoadTreasurySats   = 100_000
	defaultMineWait       = 15 * time.Minute
)

// OpMetric captures latency percentiles and throughput for one load operation.
type OpMetric struct {
	Operation string  `json:"operation"`
	Count     int     `json:"count"`
	Errors    int     `json:"errors"`
	OpsPerSec float64 `json:"opsPerSec"`
	P50Ms     float64 `json:"p50Ms"`
	P95Ms     float64 `json:"p95Ms"`
	P99Ms     float64 `json:"p99Ms"`
	MaxMs     float64 `json:"maxMs"`
}

// SuiteReport records structured pass/fail, timings, metrics, and resource footprints for one suite.
type SuiteReport struct {
	ID             string     `json:"id"`
	Name           string     `json:"name"`
	Passed         bool       `json:"passed"`
	Elapsed        string     `json:"elapsed"`
	Detail         string     `json:"detail"`
	GoroutineDelta int        `json:"goroutineDelta"`
	HeapAllocMB    float64    `json:"heapAllocMb"`
	PeakWALBytes   int64      `json:"peakWalBytes,omitempty"`
	TxIDs          []string   `json:"txids,omitempty"`
	Metrics        []OpMetric `json:"metrics,omitempty"`
}

// LoadBenchmarkReport is persisted to artifacts/testnet-load-report.{json,md}.
type LoadBenchmarkReport struct {
	StartedAt        string        `json:"startedAt"`
	FinishedAt       string        `json:"finishedAt"`
	TotalElapsed     string        `json:"totalElapsed"`
	Network          string        `json:"network"`
	LiveHubURL       string        `json:"liveHubUrl"`
	TreasuryAddress  string        `json:"treasuryAddress"`
	InitialTreasury  uint64        `json:"initialTreasurySats"`
	TotalFundedSats  uint64        `json:"totalFundedSats"`
	TotalSweptBack   uint64        `json:"totalSweptBackSats"`
	TotalTxsTracked  uint64        `json:"totalTxsTracked"`
	SuitesPassed     int           `json:"suitesPassed"`
	SuitesTotal      int           `json:"suitesTotal"`
	AllPassed        bool          `json:"allPassed"`
	Suites           []SuiteReport `json:"suites"`
}

// LatencyRecorder is a thread-safe latency & throughput meter.
type LatencyRecorder struct {
	mu      sync.Mutex
	op      string
	started time.Time
	durs    []time.Duration
	errs    int
}

func NewLatencyRecorder(op string) *LatencyRecorder {
	return &LatencyRecorder{op: op, started: time.Now()}
}

func (r *LatencyRecorder) Record(d time.Duration, err error) {
	r.mu.Lock()
	r.durs = append(r.durs, d)
	if err != nil {
		r.errs++
	}
	r.mu.Unlock()
}

func (r *LatencyRecorder) Summary() OpMetric {
	r.mu.Lock()
	cp := append([]time.Duration(nil), r.durs...)
	errs := r.errs
	elapsed := time.Since(r.started).Seconds()
	r.mu.Unlock()
	if elapsed <= 0 {
		elapsed = 0.001
	}
	slices.Sort(cp)
	pct := func(q float64) float64 {
		if len(cp) == 0 {
			return 0
		}
		idx := int(float64(len(cp)-1) * q)
		if idx < 0 {
			idx = 0
		}
		if idx >= len(cp) {
			idx = len(cp) - 1
		}
		return float64(cp[idx].Microseconds()) / 1000.0
	}
	return OpMetric{
		Operation: r.op,
		Count:     len(cp),
		Errors:    errs,
		OpsPerSec: float64(len(cp)) / elapsed,
		P50Ms:     pct(0.50),
		P95Ms:     pct(0.95),
		P99Ms:     pct(0.99),
		MaxMs:     pct(1.00),
	}
}

// MinedWatchItem tracks a broadcast Testnet3 transaction verified for real block confirmation in Suite 10.
type MinedWatchItem struct {
	Label   string
	Kind    string
	TxID    string
	Shard   string
	Seq     int64
	NodeDir string
	SentAt  time.Time
}

// LoadHarness coordinates the shared Testnet3 treasury, binary, coalesced PoW tracker, and scorecard.
type LoadHarness struct {
	mu              sync.Mutex
	treasuryMu      sync.Mutex
	repoRoot        string
	treasuryDir     string
	treasuryPort    *chain.Port
	treasuryAddr    string
	liveHubURL      string
	liveBboxOffice  string
	liveBlogsStream string
	binaryPath      string
	binaryTempDir   string
	initialTreasury uint64
	totalFundedSats atomic.Uint64
	totalSweptBack  atomic.Uint64
	totalTxsTracked atomic.Uint64
	watchlist       []MinedWatchItem
	reports         []SuiteReport
	startedAt       time.Time
}

var (
	globalLoadOnce sync.Once
	globalLoadH    *LoadHarness
	globalLoadErr  error
)

func TestMain(m *testing.M) {
	code := m.Run()
	if globalLoadH != nil {
		globalLoadH.WriteScorecard()
		globalLoadH.Close()
	}
	os.Exit(code)
}

func requireLoadHarness(t *testing.T) *LoadHarness {
	t.Helper()
	globalLoadOnce.Do(func() {
		globalLoadH, globalLoadErr = initLoadHarness()
	})
	if globalLoadErr != nil {
		t.Fatalf("Testnet3 load harness unavailable: %v", globalLoadErr)
	}
	return globalLoadH
}

func initLoadHarness() (*LoadHarness, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()

	liveHub := strings.TrimRight(strings.TrimSpace(os.Getenv("NEKTAR_TESTNET_HUB_URL")), "/")
	if liveHub == "" {
		liveHub = defaultLiveTestnetHub
	}
	_ = os.Setenv("NEKTAR_ALLOW_LOCAL_PEERS", "1")

	repoRoot, err := findRepoRoot()
	if err != nil {
		return nil, err
	}

	binDir, err := os.MkdirTemp("", "nektar-testnet-load-bin-*")
	if err != nil {
		return nil, fmt.Errorf("mkdir temp bin dir: %w", err)
	}
	binName := "nektar-load"
	if runtime.GOOS == "windows" {
		binName += ".exe"
	}
	binPath := filepath.Join(binDir, binName)
	buildCmd := exec.CommandContext(ctx, "go", "build", "-o", binPath, "./cmd/nektar")
	buildCmd.Dir = repoRoot
	if out, bErr := buildCmd.CombinedOutput(); bErr != nil {
		_ = os.RemoveAll(binDir)
		return nil, fmt.Errorf("build nektar binary failed: %w\n%s", bErr, string(out))
	}

	treasuryDir, err := resolveLoadTreasuryDir()
	if err != nil {
		_ = os.RemoveAll(binDir)
		return nil, err
	}
	port, err := chain.Open(ctx, chain.Config{
		Network:       "testnet",
		DataDir:       treasuryDir,
		WalletProfile: "throughput",
		SpendGuard: core.SpendGuardOpts{
			MaxFeeSatsPerTx: 50_000,
			MaxSpendSatsDay: 10_000_000,
		},
	})
	if err != nil {
		_ = os.RemoveAll(binDir)
		return nil, fmt.Errorf("open Testnet3 treasury (%s): %w", treasuryDir, err)
	}
	_, _ = port.SyncFull(ctx)
	_, _ = port.Tracker().CurrentHeight(ctx)
	addr, err := port.FundAddress()
	if err != nil {
		_ = port.Close()
		_ = os.RemoveAll(binDir)
		return nil, fmt.Errorf("treasury FundAddress: %w", err)
	}
	bal := port.BalanceSats()
	if bal < minLoadTreasurySats {
		_ = port.Close()
		_ = os.RemoveAll(binDir)
		return nil, fmt.Errorf("insufficient Testnet3 treasury balance on %s: have %d sats, need >= %d", addr, bal, minLoadTreasurySats)
	}

	// Probe live Hub manifest to discover active messagebox office & blogs stream names.
	liveOffice := "nektar_vbssaqkmyh"
	liveBlogs := "nektar_hwlaydqgai"
	if req, rErr := http.NewRequestWithContext(ctx, http.MethodGet, liveHub+"/manifest.json", nil); rErr == nil {
		if resp, dErr := (&http.Client{Timeout: 8 * time.Second}).Do(req); dErr == nil && resp != nil {
			var man struct {
				Metanet struct {
					Handles struct {
						Messagebox string `json:"messagebox"`
					} `json:"handles"`
					Overlays map[string]string `json:"overlays"`
				} `json:"metanet"`
			}
			if json.NewDecoder(resp.Body).Decode(&man) == nil {
				if strings.TrimSpace(man.Metanet.Handles.Messagebox) != "" {
					liveOffice = strings.TrimSpace(man.Metanet.Handles.Messagebox)
				}
				for topic := range man.Metanet.Overlays {
					if strings.HasPrefix(topic, "tm_log_") && len(topic) > len("tm_log_") {
						liveBlogs = strings.TrimPrefix(topic, "tm_log_")
						break
					}
				}
			}
			_ = resp.Body.Close()
		}
	}

	prefanoutLoadTreasury(ctx, port, addr)
	return &LoadHarness{
		repoRoot:        repoRoot,
		treasuryDir:     treasuryDir,
		treasuryPort:    port,
		treasuryAddr:    addr,
		liveHubURL:      liveHub,
		liveBboxOffice:  liveOffice,
		liveBlogsStream: liveBlogs,
		binaryPath:      binPath,
		binaryTempDir:   binDir,
		initialTreasury: bal,
		startedAt:       time.Now(),
	}, nil
}

func (h *LoadHarness) Close() {
	if h == nil {
		return
	}
	if h.treasuryPort != nil {
		_ = h.treasuryPort.Close()
	}
	if h.binaryTempDir != "" {
		_ = os.RemoveAll(h.binaryTempDir)
	}
}

func countLargeSpendableUTXOs(ctx context.Context, port *chain.Port, minSats uint64) int {
	if port == nil || port.BRC100Wallet() == nil {
		return 0
	}
	lim := uint32(500)
	seen := make(map[string]bool)
	count := 0
	for _, basket := range []string{nwallet.BasketFuel, nwallet.BasketReserve, nwallet.BasketDefault, nwallet.BasketFunding} {
		res, err := port.BRC100Wallet().ListOutputs(ctx, sdkwallet.ListOutputsArgs{
			Basket: basket,
			Limit:  &lim,
		}, "nektar")
		if err != nil || res == nil {
			continue
		}
		for _, o := range res.Outputs {
			if !o.Spendable || o.Satoshis < minSats {
				continue
			}
			key := o.Outpoint.String()
			if seen[key] {
				continue
			}
			seen[key] = true
			count++
		}
	}
	return count
}

func prefanoutLoadTreasury(ctx context.Context, port *chain.Port, addr string) {
	if port == nil {
		return
	}
	bal, err := port.Balance(ctx)
	if err != nil || bal.ConfirmedSats < 650_000 {
		return
	}
	// Ensure at least 24 parallel UTXOs >= 15,000 sats exist so back-to-back node fundings
	// across all 10 suites never vertically chain a single large change coin past depth 3.
	if largeCnt := countLargeSpendableUTXOs(ctx, port, 15_000); largeCnt >= 24 {
		return
	}
	dst, err := script.NewAddressFromString(addr)
	if err != nil {
		return
	}
	lock, err := p2pkh.Lock(dst)
	if err != nil {
		return
	}
	outs := make([]*transaction.TransactionOutput, 30)
	for i := range outs {
		outs[i] = &transaction.TransactionOutput{Satoshis: 20_000, LockingScript: lock}
	}
	tx, fee, spend, err := port.BuildFundedTx(ctx, outs)
	if err != nil {
		fmt.Fprintf(os.Stderr, "[testnetload] treasury prefanout skipped: %v\n", err)
		return
	}
	txid, err := port.Broadcast(ctx, tx, fee, spend)
	if err != nil {
		fmt.Fprintf(os.Stderr, "[testnetload] treasury prefanout broadcast skipped: %v\n", err)
		return
	}
	_, _ = port.AdoptReceived(ctx, tx)
	fmt.Fprintf(os.Stderr, "[testnetload] Pre-fanned treasury into 30x20,000 sat parallel UTXOs (tx=%s, utxos=%d)\n", txid, port.UTXOCount())
}

func resolveLoadTreasuryDir() (string, error) {
	if custom := strings.TrimSpace(os.Getenv("NEKTAR_TESTNET_TREASURY_DIR")); custom != "" {
		return custom, nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	for _, sub := range []string{"testnet", "test"} {
		cand := filepath.Join(home, ".nektar", sub)
		if _, sErr := os.Stat(filepath.Join(cand, "wallet", "wallet.sqlite")); sErr == nil {
			return cand, nil
		}
	}
	return filepath.Join(home, ".nektar", "test"), nil
}

func findRepoRoot() (string, error) {
	dir, err := os.Getwd()
	if err != nil {
		return "", err
	}
	for {
		if _, statErr := os.Stat(filepath.Join(dir, "go.mod")); statErr == nil {
			return dir, nil
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return "", errors.New("could not locate go.mod repo root")
		}
		dir = parent
	}
}

// FundPort transfers sats from the shared treasury into dstPort with multi-output fan-out (4 outputs when >=4000 sats)
// and registers automatic sweep-back on t.Cleanup.
func (h *LoadHarness) FundPort(t *testing.T, ctx context.Context, dstPort *chain.Port, sats uint64) string {
	t.Helper()
	return h.fundPortWithSweep(t, ctx, dstPort, sats, true)
}

func (h *LoadHarness) fundPortWithSweep(t *testing.T, ctx context.Context, dstPort *chain.Port, sats uint64, sweep bool) string {
	t.Helper()
	dstAddr, err := dstPort.FundAddress()
	if err != nil {
		t.Fatalf("dstPort.FundAddress: %v", err)
	}
	tx, txid := h.FundAddress(t, ctx, dstAddr, sats)
	if ab, aErr := nwallet.SafeAtomicBEEF(tx); aErr == nil && len(ab) > 0 {
		if _, iErr := dstPort.ImportBEEF(ctx, ab); iErr != nil {
			if _, adErr := dstPort.AdoptReceived(ctx, tx); adErr != nil {
				t.Fatalf("ImportBEEF + AdoptReceived failed for %s: import=%v adopt=%v", txid, iErr, adErr)
			}
		}
	} else if _, adErr := dstPort.AdoptReceived(ctx, tx); adErr != nil {
		t.Fatalf("AdoptReceived failed for %s: %v", txid, adErr)
	}
	if sweep {
		h.RegisterSweepBack(t, dstPort)
	}
	return txid
}

func (h *LoadHarness) FundAddress(t *testing.T, ctx context.Context, dstAddr string, sats uint64) (*transaction.Transaction, string) {
	t.Helper()
	h.treasuryMu.Lock()
	defer h.treasuryMu.Unlock()

	splits := 1
	switch {
	case sats >= 8_000:
		splits = 6
	case sats >= 4_000:
		splits = 4
	case sats >= 1_500:
		splits = 2
	}
	if splits > 1 {
		if dst, err := script.NewAddressFromString(dstAddr); err == nil {
			if lock, lErr := p2pkh.Lock(dst); lErr == nil {
				part := sats / uint64(splits)
				outs := make([]*transaction.TransactionOutput, splits)
				var assigned uint64
				for i := range splits {
					amt := part
					if i == splits-1 {
						amt = sats - assigned
					}
					assigned += amt
					outs[i] = &transaction.TransactionOutput{Satoshis: amt, LockingScript: lock}
				}
				if tx, fee, spend, bErr := h.treasuryPort.BuildFundedTx(ctx, outs); bErr == nil {
					if txid, brErr := h.treasuryPort.Broadcast(ctx, tx, fee, spend); brErr == nil {
						h.totalFundedSats.Add(sats)
						h.totalTxsTracked.Add(1)
						return tx, txid
					}
				}
			}
		}
	}
	tx, txid, err := h.treasuryPort.SendToAddress(ctx, dstAddr, sats)
	if err != nil {
		t.Fatalf("treasury SendToAddress(%s, %d sats) failed (bal=%d): %v", dstAddr, sats, h.treasuryPort.BalanceSats(), err)
	}
	h.totalFundedSats.Add(sats)
	h.totalTxsTracked.Add(1)
	return tx, txid
}

func (h *LoadHarness) RegisterSweepBack(t *testing.T, port *chain.Port) {
	t.Helper()
	t.Cleanup(func() {
		if port == nil {
			return
		}
		if port.BalanceSats() <= 600 {
			return
		}
		sCtx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		res, err := port.Sweep(sCtx, nwallet.SweepArgs{
			ToAddress:     h.treasuryAddr,
			OverrideGuard: true,
		})
		if err != nil || res == nil {
			return
		}
		h.totalSweptBack.Add(res.SweptSats)
		h.totalTxsTracked.Add(uint64(max(1, len(res.TxIDs))))
		if len(res.TxIDs) > 0 {
			h.treasuryMu.Lock()
			for _, stx := range res.TxIDs {
				_, _ = h.treasuryPort.ImportTxID(sCtx, stx)
			}
			h.treasuryMu.Unlock()
		}
	})
}

func (h *LoadHarness) TrackMinedWatch(item MinedWatchItem) {
	if strings.TrimSpace(item.TxID) == "" {
		return
	}
	if item.SentAt.IsZero() {
		item.SentAt = time.Now()
	}
	h.mu.Lock()
	h.watchlist = append(h.watchlist, item)
	h.mu.Unlock()
	h.totalTxsTracked.Add(1)
}

func (h *LoadHarness) WatchlistSnapshot() []MinedWatchItem {
	h.mu.Lock()
	defer h.mu.Unlock()
	return append([]MinedWatchItem(nil), h.watchlist...)
}

func (h *LoadHarness) RecordSuiteReport(rep SuiteReport) {
	h.mu.Lock()
	h.reports = append(h.reports, rep)
	h.mu.Unlock()
}

func (h *LoadHarness) WriteScorecard() {
	h.mu.Lock()
	reps := append([]SuiteReport(nil), h.reports...)
	h.mu.Unlock()
	if len(reps) == 0 {
		return
	}
	passed := 0
	for _, r := range reps {
		if r.Passed {
			passed++
		}
	}
	doc := LoadBenchmarkReport{
		StartedAt:       h.startedAt.UTC().Format(time.RFC3339),
		FinishedAt:      time.Now().UTC().Format(time.RFC3339),
		TotalElapsed:    time.Since(h.startedAt).Round(time.Millisecond).String(),
		Network:         "testnet",
		LiveHubURL:      h.liveHubURL,
		TreasuryAddress: h.treasuryAddr,
		InitialTreasury: h.initialTreasury,
		TotalFundedSats: h.totalFundedSats.Load(),
		TotalSweptBack:  h.totalSweptBack.Load(),
		TotalTxsTracked: h.totalTxsTracked.Load(),
		SuitesPassed:    passed,
		SuitesTotal:     len(reps),
		AllPassed:       passed == len(reps),
		Suites:          reps,
	}
	artDir := filepath.Join(h.repoRoot, "artifacts")
	_ = os.MkdirAll(artDir, 0o755)
	if raw, err := json.MarshalIndent(doc, "", "  "); err == nil {
		_ = os.WriteFile(filepath.Join(artDir, "testnet-load-report.json"), raw, 0o644)
	}
	var md strings.Builder
	fmt.Fprintf(&md, "# Nektar v0.1.0 — 10-Suite Live Testnet Load Benchmark & Mainnet Confidence Report\n\n")
	fmt.Fprintf(&md, "- **Network:** `testnet` (live Hub: `%s`)\n", doc.LiveHubURL)
	fmt.Fprintf(&md, "- **Window:** `%s` → `%s` (`%s`)\n", doc.StartedAt, doc.FinishedAt, doc.TotalElapsed)
	fmt.Fprintf(&md, "- **Result:** **%d / %d suites PASSED** (`allPassed=%v`)\n", doc.SuitesPassed, doc.SuitesTotal, doc.AllPassed)
	fmt.Fprintf(&md, "- **Treasury Accounting:** initial=`%d` sats · funded=`%d` sats · sweptBack=`%d` sats · trackedTxs=`%d`\n\n",
		doc.InitialTreasury, doc.TotalFundedSats, doc.TotalSweptBack, doc.TotalTxsTracked)
	md.WriteString("## Suite Scorecard\n\n")
	md.WriteString("| Suite | Status | Elapsed | Goroutine Δ | Heap MB | Peak WAL | Detail |\n")
	md.WriteString("| --- | --- | --- | ---: | ---: | ---: | --- |\n")
	for _, r := range reps {
		st := "PASS"
		if !r.Passed {
			st = "FAIL"
		}
		fmt.Fprintf(&md, "| `%s` %s | **%s** | %s | %+d | %.1f | %d B | %s |\n",
			r.ID, r.Name, st, r.Elapsed, r.GoroutineDelta, r.HeapAllocMB, r.PeakWALBytes, r.Detail)
	}
	md.WriteString("\n## Operation Latency & Throughput Benchmarks\n\n")
	md.WriteString("| Suite | Operation | Count | Errors | Ops/sec | p50 (ms) | p95 (ms) | p99 (ms) | Max (ms) |\n")
	md.WriteString("| --- | --- | ---: | ---: | ---: | ---: | ---: | ---: | ---: |\n")
	for _, r := range reps {
		for _, m := range r.Metrics {
			fmt.Fprintf(&md, "| `%s` | `%s` | %d | %d | %.1f | %.2f | %.2f | %.2f | %.2f |\n",
				r.ID, m.Operation, m.Count, m.Errors, m.OpsPerSec, m.P50Ms, m.P95Ms, m.P99Ms, m.MaxMs)
		}
	}
	_ = os.WriteFile(filepath.Join(artDir, "testnet-load-report.md"), []byte(md.String()), 0o644)
}

// LoadNode bundles a full real Testnet3 Nektar node with throughput wallet profile & seeded PoW tracker.
type LoadNode struct {
	Name    string
	DataDir string
	DB      *store.DB
	Port    *chain.Port
	Mem     *memory.Service
	Eng     *market.Engine
	Disc    *discovery.Service
	Broker  *market.Broker
	App     *server.App
	TS      *httptest.Server
	Bus     *eventbus.Bus
}

type LoadNodeOpts struct {
	Name           string
	DataDir        string
	FundSats       uint64
	MinBalanceSats uint64 // if set, top up only when current balance < MinBalanceSats (for persistent wallets)
	SkipSweepBack  bool   // preserve persistent wallets' UTXOs & proven carrier trees on cleanup
	HubURLs        []string
	BboxOffice     string
	WithHTTP       bool
	WithBroker     bool
	EnableMarket   bool
	ToolProfile    string
	APIToken       string
	DockToken      string
	OperatorToken  string
	OperatorPubHex string
	BackupMgr      *backup.Manager
	BackupDir      string
	Watchdog       *autonomy.Watchdog
	SpendGuard     core.SpendGuardOpts
	Embedder       vector.Embedder
	HubNode        *hub.Node
	OverlayOrigin  string
	ZeroConfMax    uint64
}

func (h *LoadHarness) OpenLoadNode(t *testing.T, ctx context.Context, opts LoadNodeOpts) *LoadNode {
	t.Helper()
	dir := opts.DataDir
	if dir == "" {
		dir = t.TempDir()
	}
	db, err := store.Open(filepath.Join(dir, "nektar.sqlite"))
	if err != nil {
		t.Fatalf("store.Open(%s): %v", opts.Name, err)
	}
	t.Cleanup(func() { _ = db.Close() })

	sg := opts.SpendGuard
	if sg.MaxFeeSatsPerTx == 0 && sg.MaxSpendSatsDay == 0 {
		sg = core.SpendGuardOpts{MaxFeeSatsPerTx: 25_000, MaxSpendSatsDay: 1_000_000}
	}
	zcMax := opts.ZeroConfMax
	if zcMax == 0 {
		zcMax = 5_000
	}
	port, err := chain.Open(ctx, chain.Config{
		Network:         "testnet",
		DataDir:         dir,
		WalletProfile:   "throughput",
		SpendGuard:      sg,
		ZeroConfMaxSats: zcMax,
	})
	if err != nil {
		t.Fatalf("chain.Open(testnet, %s): %v", opts.Name, err)
	}
	if wt := port.WitnessedTracker(); wt != nil && h.treasuryPort != nil && h.treasuryPort.WitnessedTracker() != nil {
		wt.SeedFromTracker(h.treasuryPort.WitnessedTracker())
	}
	t.Cleanup(func() { _ = port.Close() })

	if opts.MinBalanceSats > 0 {
		_, _ = port.SyncFull(ctx)
		if cur := port.BalanceSats(); cur < opts.MinBalanceSats {
			need := opts.MinBalanceSats - cur
			if need < 2_500 {
				need = 2_500
			}
			h.fundPortWithSweep(t, ctx, port, need, !opts.SkipSweepBack)
		}
	} else if opts.FundSats > 0 {
		h.fundPortWithSweep(t, ctx, port, opts.FundSats, !opts.SkipSweepBack)
	}

	objs, err := bstack.OpenNativeBackendStore(filepath.Join(dir, "chirp"), "")
	if err != nil {
		t.Fatalf("OpenNativeBackendStore(%s): %v", opts.Name, err)
	}
	bus := eventbus.New()
	mem, err := memory.New(db, port, bstack.NewGroupRegistry(), objs, memory.Config{
		Embedder: opts.Embedder,
	})
	if err != nil {
		t.Fatalf("memory.New(%s): %v", opts.Name, err)
	}
	mem.SetEventBus(bus)
	t.Cleanup(func() { _ = mem.Close() })

	eng := market.NewEngine(mem, market.DefaultPolicy())
	t.Cleanup(func() { _ = eng.CloseWorkflows() })

	var disc *discovery.Service
	if len(opts.HubURLs) > 0 {
		disc = discovery.New(mem, opts.HubURLs, nil)
	}
	node := &LoadNode{
		Name:    opts.Name,
		DataDir: dir,
		DB:      db,
		Port:    port,
		Mem:     mem,
		Eng:     eng,
		Disc:    disc,
		Bus:     bus,
	}

	if opts.WithBroker {
		office := opts.BboxOffice
		if office == "" {
			office = bstack.NewBboxOffice("nektar")
		}
		br := market.NewBroker(mem, eng, disc, market.BrokerConfig{
			Handle:         opts.Name,
			BboxOffice:     office,
			CollectTimeout: 5 * time.Second,
			GraceTimeout:   150 * time.Millisecond,
		})
		eng.SetBroker(br)
		t.Cleanup(market.AttachTestWorkflows(br))
		t.Cleanup(br.Stop)
		node.Broker = br
	}

	bakMgr := opts.BackupMgr
	if bakMgr == nil && strings.TrimSpace(opts.BackupDir) != "" {
		if sink, sErr := backup.NewLocalDirSink(opts.BackupDir); sErr == nil {
			bakMgr = backup.NewManager(backup.Config{
				DB: db, Port: port, DataDir: dir, Sink: sink, Keep: 3,
			})
			_, _ = bakMgr.BackupNow(ctx)
		}
	}

	if opts.WithHTTP {
		var wfCli *market.WorkflowClient
		if node.Broker != nil {
			wfCli = node.Broker.WorkflowClient()
		}
		app, aErr := server.NewApp(mem, eng, server.Config{
			DataDir:        dir,
			APIToken:       opts.APIToken,
			DockToken:      opts.DockToken,
			OperatorToken:  opts.OperatorToken,
			OperatorPubKey: opts.OperatorPubHex,
			ToolProfile:    opts.ToolProfile,
			OverlayOrigin:  opts.OverlayOrigin,
			Hub:            opts.HubNode,
			Discovery:      disc,
			Broker:         node.Broker,
			WorkflowClient: wfCli,
			Backup:         bakMgr,
			Watchdog:       opts.Watchdog,
			EnableMarket:   opts.EnableMarket || opts.WithBroker,
		})
		if aErr != nil {
			t.Fatalf("server.NewApp(%s): %v", opts.Name, aErr)
		}
		t.Cleanup(app.Close)
		ts := httptest.NewServer(app.Handler())
		t.Cleanup(func() {
			ts.CloseClientConnections()
			ts.Close()
		})
		node.App = app
		node.TS = ts
	}
	return node
}

// LocalLoadHub wraps a co-spawned Testnet3 LightBSV Overlay Hub behind a ChaosProxy.
type LocalLoadHub struct {
	Node  *hub.Node
	RawTS *httptest.Server
	Proxy *ChaosProxy
	URL   string
}

func (h *LoadHarness) SpawnLocalTestnetHub(t *testing.T, gaspPeers []string, denyList *policy.DenyList) *LocalLoadHub {
	t.Helper()
	return h.spawnLocalTestnetHubWithDir(t, t.TempDir(), "", gaspPeers, denyList)
}

func (h *LoadHarness) SpawnPersistentLocalTestnetHub(t *testing.T, dir, blogsStream string, gaspPeers []string, denyList *policy.DenyList) *LocalLoadHub {
	t.Helper()
	return h.spawnLocalTestnetHubWithDir(t, dir, blogsStream, gaspPeers, denyList)
}

func (h *LoadHarness) spawnLocalTestnetHubWithDir(t *testing.T, dir, blogsStream string, gaspPeers []string, denyList *policy.DenyList) *LocalLoadHub {
	t.Helper()
	node, err := hub.NewNode(hub.Config{
		Network:       "testnet",
		DataDir:       filepath.Join(dir, "hub_host"),
		EnableFinger:  true,
		EnableBbox:    true,
		EnableBlogs:   true,
		EnableBorg:    true,
		EnableBsecret: true,
		EnableBstore:  true,
		EnableBdns:    true,
		EnableBweb:    true,
		GASPPeers:     gaspPeers,
		GASPInterval:  2 * time.Second,
		DenyList:      denyList,
		ChainTracker:  h.treasuryPort.Tracker(),
		Getenv: func(k string) string {
			switch k {
			case "BBOX_OFFICES":
				return h.liveBboxOffice
			case "BLOGS_STREAMS":
				if strings.TrimSpace(blogsStream) != "" {
					return strings.TrimSpace(blogsStream) + "=open"
				}
			}
			return os.Getenv(k)
		},
	})
	if err != nil {
		t.Fatalf("hub.NewNode(testnet): %v", err)
	}
	rawTS := httptest.NewServer(node.Handler())
	proxy := NewChaosProxy(t, rawTS.URL)
	t.Cleanup(func() {
		rawTS.CloseClientConnections()
		rawTS.Close()
		_ = node.Close()
	})
	return &LocalLoadHub{Node: node, RawTS: rawTS, Proxy: proxy, URL: proxy.URL()}
}

// ChaosProxy injects HTTP 502s, 429s, latency jitter, blackouts, and abrupt TCP resets.
type ChaosProxy struct {
	ts           *httptest.Server
	blackout     atomic.Bool
	dropEveryN   atomic.Int64
	status502Mod atomic.Int64
	status429Mod atomic.Int64
	latencyMs    atomic.Int64
	requests     atomic.Int64
	faults       atomic.Int64
}

func NewChaosProxy(t *testing.T, targetURL string) *ChaosProxy {
	t.Helper()
	target, err := url.Parse(targetURL)
	if err != nil {
		t.Fatalf("ChaosProxy parse target %q: %v", targetURL, err)
	}
	rp := httputil.NewSingleHostReverseProxy(target)
	cp := &ChaosProxy{}
	cp.ts = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := cp.requests.Add(1)
		if lat := cp.latencyMs.Load(); lat > 0 {
			time.Sleep(time.Duration(lat) * time.Millisecond)
		}
		if cp.blackout.Load() {
			cp.faults.Add(1)
			http.Error(w, "chaos-proxy: hub blackout", http.StatusBadGateway)
			return
		}
		if d := cp.dropEveryN.Load(); d > 0 && n%d == 0 {
			cp.faults.Add(1)
			if hj, ok := w.(http.Hijacker); ok {
				if conn, _, hErr := hj.Hijack(); hErr == nil {
					_ = conn.Close()
					return
				}
			}
		}
		if m := cp.status429Mod.Load(); m > 0 && n%m == 0 {
			cp.faults.Add(1)
			w.Header().Set("Retry-After", "1")
			http.Error(w, "chaos-proxy: rate limited", http.StatusTooManyRequests)
			return
		}
		if m := cp.status502Mod.Load(); m > 0 && n%m == 0 {
			cp.faults.Add(1)
			http.Error(w, "chaos-proxy: injected 502", http.StatusBadGateway)
			return
		}
		r.Host = target.Host
		rp.ServeHTTP(w, r)
	}))
	t.Cleanup(cp.Close)
	return cp
}

func (c *ChaosProxy) URL() string           { return c.ts.URL }
func (c *ChaosProxy) SetBlackout(on bool)   { c.blackout.Store(on) }
func (c *ChaosProxy) SetDropEveryN(n int64) { c.dropEveryN.Store(n) }
func (c *ChaosProxy) Set502EveryN(n int64)  { c.status502Mod.Store(n) }
func (c *ChaosProxy) Set429EveryN(n int64)  { c.status429Mod.Store(n) }
func (c *ChaosProxy) SetLatencyMs(ms int64) { c.latencyMs.Store(ms) }
func (c *ChaosProxy) ResetFaults() {
	c.SetBlackout(false)
	c.SetDropEveryN(0)
	c.Set502EveryN(0)
	c.Set429EveryN(0)
	c.SetLatencyMs(0)
}
func (c *ChaosProxy) Close() {
	if c != nil && c.ts != nil {
		c.ts.CloseClientConnections()
		c.ts.Close()
	}
}

// ChildDaemon manages a real OS `nektar serve` child process on Testnet3.
type ChildDaemon struct {
	Cmd      *exec.Cmd
	BaseURL  string
	DataDir  string
	APIToken string
	OpToken  string
	LogBuf   *syncBuf
	killed   atomic.Bool
}

type syncBuf struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *syncBuf) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *syncBuf) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

func pickFreePort(t *testing.T) int {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("pickFreePort: %v", err)
	}
	port := ln.Addr().(*net.TCPAddr).Port
	_ = ln.Close()
	return port
}

func (h *LoadHarness) SpawnChildDaemon(t *testing.T, ctx context.Context, dataDir string, extraEnv map[string]string) *ChildDaemon {
	t.Helper()
	port := pickFreePort(t)
	apiTok := "load-api-" + randHex(6)
	opTok := "load-op-" + randHex(6)
	listenAddr := fmt.Sprintf("127.0.0.1:%d", port)
	baseURL := "http://" + listenAddr

	cmd := exec.Command(h.binaryPath, "serve",
		"--network", "testnet",
		"--data-dir", dataDir,
		"--listen", listenAddr,
	)
	env := append([]string(nil), os.Environ()...)
	env = append(env,
		"NEKTAR_NETWORK=testnet",
		"NEKTAR_DATA_DIR="+dataDir,
		"NEKTAR_API_TOKEN="+apiTok,
		"NEKTAR_OPERATOR_TOKEN="+opTok,
		"NEKTAR_NO_OPEN=1",
		"NEKTAR_ISOLATED_DAEMON=1",
	)
	for k, v := range extraEnv {
		env = append(env, k+"="+v)
	}
	cmd.Env = env
	logBuf := &syncBuf{}
	cmd.Stdout = logBuf
	cmd.Stderr = logBuf
	if err := cmd.Start(); err != nil {
		t.Fatalf("start child nektar serve: %v", err)
	}
	cd := &ChildDaemon{Cmd: cmd, BaseURL: baseURL, DataDir: dataDir, APIToken: apiTok, OpToken: opTok, LogBuf: logBuf}
	t.Cleanup(cd.HardKill)

	deadline := time.Now().Add(30 * time.Second)
	hc := &http.Client{Timeout: 2 * time.Second}
	var lastStatus int
	var lastBody string
	var lastErr error
	for time.Now().Before(deadline) {
		if ctx.Err() != nil {
			break
		}
		resp, err := hc.Get(baseURL + "/readyz")
		if err == nil {
			raw, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
			_ = resp.Body.Close()
			lastStatus = resp.StatusCode
			lastBody = strings.TrimSpace(string(raw))
			lastErr = nil
			if resp.StatusCode == http.StatusOK {
				return cd
			}
		} else {
			lastErr = err
		}
		time.Sleep(150 * time.Millisecond)
	}
	cd.HardKill()
	t.Fatalf("child daemon %s failed to reach /readyz (lastStatus=%d lastBody=%q lastErr=%v).\nLogs:\n%s",
		baseURL, lastStatus, lastBody, lastErr, logBuf.String())
	return nil
}

func (cd *ChildDaemon) HardKill() {
	if cd == nil || cd.Cmd == nil || cd.Cmd.Process == nil {
		return
	}
	if cd.killed.Swap(true) {
		return
	}
	_ = cd.Cmd.Process.Kill()
	_, _ = cd.Cmd.Process.Wait()
}

func (h *LoadHarness) RunCLI(t *testing.T, ctx context.Context, envOverrides map[string]string, args ...string) (string, error) {
	t.Helper()
	cmd := exec.CommandContext(ctx, h.binaryPath, args...)
	env := append([]string(nil), os.Environ()...)
	for k, v := range envOverrides {
		env = append(env, k+"="+v)
	}
	cmd.Env = env
	out, err := cmd.CombinedOutput()
	return string(out), err
}

func randHex(nBytes int) string {
	b := make([]byte, nBytes)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

func walFileSize(dataDir string) int64 {
	if st, err := os.Stat(filepath.Join(dataDir, "nektar.sqlite-wal")); err == nil {
		return st.Size()
	}
	return 0
}

func currentHeapMB() float64 {
	var ms runtime.MemStats
	runtime.ReadMemStats(&ms)
	return float64(ms.HeapAlloc) / (1024 * 1024)
}

func getLoadMineWaitBudget() time.Duration {
	if raw := strings.TrimSpace(os.Getenv("NEKTAR_TESTNET_MINE_WAIT")); raw != "" {
		if d, err := time.ParseDuration(raw); err == nil && d > 0 {
			return d
		}
		if secs, err := strconv.Atoi(raw); err == nil && secs > 0 {
			return time.Duration(secs) * time.Second
		}
	}
	return defaultMineWait
}

func probeLocalOllamaBGEM3(ctx context.Context) vector.Embedder {
	emb, err := vector.NewOpenAICompatEmbedder(vector.OpenAICompatConfig{
		Provider: "ollama",
		BaseURL:  "http://127.0.0.1:11434",
		Model:    "bge-m3",
	})
	if err != nil {
		return nil
	}
	pCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	if vecs, eErr := emb.Embed(pCtx, []string{"probe"}); eErr != nil || len(vecs) == 0 || len(vecs[0]) == 0 {
		return nil
	}
	return emb
}

func writeTestFile(t *testing.T, root, rel, content string) string {
	t.Helper()
	full := filepath.Join(root, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(full), 0o700); err != nil {
		t.Fatalf("mkdir %s: %v", full, err)
	}
	if err := os.WriteFile(full, []byte(content), 0o600); err != nil {
		t.Fatalf("write %s: %v", full, err)
	}
	return full
}
