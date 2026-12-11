//go:build ignore

// Nektar v0.1 — Definitive Single-Command Live BSV Mainnet Holistic Acceptance Test
//
// Exercises EVERY core Nektar subsystem end-to-end on real BSV Mainnet against live
// production infrastructure (https://nektar.run + https://overlay.nektar.run) with ZERO
// mocked chain or Hub components, then sweeps 100% of remaining spendable satoshis back
// to the caller's return address (guaranteed via defer even on partial failure).
//
// Phases:
//   Phase 0: Live Mainnet Preflight (2-of-3 PoW quorum, nektar.run, overlay.nektar.run)
//   Phase 1: Boot Node A (Seller) + Node B (NAT-Only Buyer) & Real Mainnet Funding
//   Phase 2: Memories, Runar NektarAnchor, Green nektarr1.* Receipt & .nkt Capsule Merge
//   Phase 3: Live Mainnet Capsule Trade via overlay.nektar.run (OfferAd -> ls_nektar -> NAT bbox -> BRC-29/369)
//   Phase 4: Standalone Zero-SQLite .receipt.json AuditBundle Offline SPV + Tamper Check
//   Phase 5: Automatic Read-Only Bfinger Identity & Single-Identity Receipt Verification
//   Phase 6: AI Client Surfaces (Stdio MCP + Streamable HTTP /mcp + /.well-known/nektar)
//   Phase 7: LightBSV Native Vault (bsecret KV v2 zero-plaintext) & bweb Check
//   Phase 8: Security (401 Auth + SpendGuard Cap) + BRC-42 Encrypted WAL Backup & Clean-Room Restore
//   Phase 9: Guaranteed Return Sweep (Node B + Node A -> -return-to) + WhatsOnChain Live Verification
//
// Usage:
//   go run ./scripts/mainnet_holistic_e2e.go \
//     -return-to 1N4DevjkraLveKYb4czQgm5nbvdgfT4HAR \
//     -report mainnet-acceptance-report.json
package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/kryptokrates/nektar/internal/backup"
	"github.com/kryptokrates/nektar/internal/bstack"
	"github.com/kryptokrates/nektar/internal/chain"
	"github.com/kryptokrates/nektar/internal/core"
	"github.com/kryptokrates/nektar/internal/discovery"
	"github.com/kryptokrates/nektar/internal/market"
	"github.com/kryptokrates/nektar/internal/memory"
	"github.com/kryptokrates/nektar/internal/reasoning"
	"github.com/kryptokrates/nektar/internal/server"
	"github.com/kryptokrates/nektar/internal/store"
	nwallet "github.com/kryptokrates/nektar/internal/wallet"
)

type phaseResult struct {
	Phase   string   `json:"phase"`
	Passed  bool     `json:"passed"`
	Elapsed string   `json:"elapsed"`
	Detail  string   `json:"detail"`
	TxIDs   []string `json:"txids,omitempty"`
}

type acceptanceReport struct {
	RunID         string        `json:"runId"`
	StartedAt     string        `json:"startedAt"`
	FinishedAt    string        `json:"finishedAt"`
	TotalElapsed  string        `json:"totalElapsed"`
	Network       string        `json:"network"`
	SpineURL      string        `json:"spineUrl"`
	OverlayURL    string        `json:"overlayUrl"`
	ReturnTo      string        `json:"returnTo"`
	PassedCount   int           `json:"passedCount"`
	TotalPhases   int           `json:"totalPhases"`
	AllPassed     bool          `json:"allPassed"`
	StartSats     uint64        `json:"startSats"`
	SweptBackSats uint64        `json:"sweptBackSats"`
	SweepTxIDs    []string      `json:"sweepTxids,omitempty"`
	AllTxIDs      []string      `json:"allTxids,omitempty"`
	Phases        []phaseResult `json:"phases"`
}

type liveNode struct {
	name          string
	dir           string
	apiToken      string
	operatorToken string
	db            *store.DB
	port          *chain.Port
	mem           *memory.Service
	mkt           *market.Engine
	disc          *discovery.Service
	broker        *market.Broker
	app           *server.App
	ts            *httptest.Server
}

func (n *liveNode) closeAll() {
	if n == nil {
		return
	}
	if n.broker != nil {
		n.broker.Stop()
	}
	if n.ts != nil {
		n.ts.Close()
	}
	if n.app != nil {
		n.app.Close()
	}
	if n.mem != nil {
		_ = n.mem.Close()
	}
	if n.port != nil {
		_ = n.port.Close()
	}
	if n.db != nil {
		_ = n.db.Close()
	}
}

func main() {
	home, _ := os.UserHomeDir()
	defaultDirA := filepath.Join(home, ".nektar", "main")

	spineURL := flag.String("spine", "https://nektar.run", "Live Mainnet Spine URL")
	overlayURL := flag.String("overlay", "https://overlay.nektar.run", "Live Mainnet Overlay Hub URL")
	nodeADir := flag.String("node-a-dir", defaultDirA, "Persistent funded Mainnet Node A data directory")
	returnTo := flag.String("return-to", "", "Required BSV Mainnet P2PKH address to sweep remaining sats back to")
	fundNodeBSats := flag.Uint64("fund-b-sats", 2000, "Satoshis transferred from Node A to NAT-only Node B via direct BRC-29 AtomicBEEF")
	reportPath := flag.String("report", "", "Optional path to write JSON acceptance report")
	waitBweb := flag.Bool("wait-bweb", false, "Wait for 1 Mainnet block to publish a live bweb site (adds ~10 min)")
	sweepOnlyOnPass := flag.Bool("sweep-only-on-pass", false, "Only sweep Node A back to -return-to when all prior phases pass (always recovers ephemeral Node B back to Node A on failure)")
	flag.Parse()

	// Allow local loopback httptest.Server for Phase 6 mock OpenAI L0 proxy upstream.
	_ = os.Setenv("NEKTAR_ALLOW_LOCAL_PEERS", "1")
	retAddr := strings.TrimSpace(*returnTo)
	if retAddr == "" || !strings.HasPrefix(retAddr, "1") {
		fmt.Fprintln(os.Stderr, "ERROR: -return-to <BSV-Mainnet-1...-address> is required so remaining funds are always returned")
		os.Exit(2)
	}

	startedAt := time.Now()
	runID := fmt.Sprintf("main%d", startedAt.Unix()%1000000)
	spine := strings.TrimRight(strings.TrimSpace(*spineURL), "/")
	overlay := strings.TrimRight(strings.TrimSpace(*overlayURL), "/")

	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Minute)
	defer cancel()

	rep := acceptanceReport{
		RunID:      runID,
		StartedAt:  startedAt.UTC().Format(time.RFC3339),
		Network:    "main",
		SpineURL:   spine,
		OverlayURL: overlay,
		ReturnTo:   retAddr,
	}

	record := func(phase string, t0 time.Time, err error, detail string, txids ...string) bool {
		ok := err == nil
		if !ok {
			if detail != "" {
				detail = fmt.Sprintf("FAIL: %v (%s)", err, detail)
			} else {
				detail = fmt.Sprintf("FAIL: %v", err)
			}
		}
		var cleanTx []string
		for _, id := range txids {
			if s := strings.TrimSpace(id); s != "" {
				cleanTx = append(cleanTx, s)
				rep.AllTxIDs = append(rep.AllTxIDs, s)
			}
		}
		pr := phaseResult{
			Phase:   phase,
			Passed:  ok,
			Elapsed: time.Since(t0).Round(time.Millisecond).String(),
			Detail:  detail,
			TxIDs:   cleanTx,
		}
		rep.Phases = append(rep.Phases, pr)
		if ok {
			rep.PassedCount++
		}
		mark := "PASS"
		if !ok {
			mark = "FAIL"
		}
		fmt.Printf("[%s] %-42s (%8s) %s\n", mark, phase, pr.Elapsed, pr.Detail)
		return ok
	}

	fmt.Printf("=== NEKTAR v0.1 LIVE BSV MAINNET HOLISTIC ACCEPTANCE SUITE (run=%s) ===\n", runID)
	fmt.Printf("Spine   : %s\nOverlay : %s\nNode A  : %s\nReturn  : %s\n\n", spine, overlay, *nodeADir, retAddr)

	var nodeA, nodeB *liveNode
	tmpRoot, err := os.MkdirTemp("", "nektar-mainnet-holistic-*")
	if err != nil {
		fmt.Fprintf(os.Stderr, "mkdirtemp: %v\n", err)
		os.Exit(1)
	}
	defer os.RemoveAll(tmpRoot)

	// Guaranteed Phase 9 return sweep + report output via defer!
	sweepExecuted := false
	runReturnSweep := func() {
		if sweepExecuted {
			return
		}
		sweepExecuted = true
		t9 := time.Now()
		var sweepMu sync.Mutex
		var sweepErrs []string
		var sweepTxs []string
		var totalSwept uint64

		stopBroker := func(n *liveNode) {
			if n != nil && n.broker != nil {
				n.broker.Stop()
				n.broker = nil
			}
		}
		var stopWG sync.WaitGroup
		stopWG.Add(2)
		go func() { defer stopWG.Done(); stopBroker(nodeB) }()
		go func() { defer stopWG.Done(); stopBroker(nodeA) }()
		stopWG.Wait()

		sweepNode := func(label string, n *liveNode, destAddr string, includeCarriers bool) {
			if n == nil || n.port == nil || destAddr == "" {
				return
			}
			sCtx, sCancel := context.WithTimeout(context.Background(), 90*time.Second)
			defer sCancel()
			bal, bErr := n.port.Balance(sCtx)
			if bErr != nil {
				sweepMu.Lock()
				sweepErrs = append(sweepErrs, fmt.Sprintf("%s balance: %v", label, bErr))
				sweepMu.Unlock()
				return
			}
			if bal.SpendableSats < 25 {
				return
			}
			res, sErr := n.port.Sweep(sCtx, nwallet.SweepArgs{
				ToAddress:       destAddr,
				Description:     fmt.Sprintf("nektar mainnet holistic sweep (%s %s)", runID, label),
				OverrideGuard:   true,
				IncludeCarriers: includeCarriers,
			})
			if sErr != nil {
				sweepMu.Lock()
				sweepErrs = append(sweepErrs, fmt.Sprintf("%s sweep (%d sats): %v", label, bal.SpendableSats, sErr))
				sweepMu.Unlock()
				return
			}
			sweepMu.Lock()
			totalSwept += res.SweptSats
			sweepTxs = append(sweepTxs, res.TxIDs...)
			sweepMu.Unlock()
		}

		priorAllPassed := len(rep.Phases) > 0 && rep.PassedCount == len(rep.Phases)
		sweepTarget := retAddr
		if *sweepOnlyOnPass && !priorAllPassed {
			// Preserve funds on persistent Node A for immediate retry; always recover ephemeral Node B back into Node A.
			nodeAAddr := ""
			if nodeA != nil && nodeA.port != nil {
				nodeAAddr, _ = nodeA.port.FundAddress()
			}
			if nodeAAddr != "" {
				sweepNode("NodeB->NodeA", nodeB, nodeAAddr, true)
				sweepTarget = nodeAAddr
			}
		} else {
			var sweepWG sync.WaitGroup
			sweepWG.Add(2)
			go func() { defer sweepWG.Done(); sweepNode("NodeB", nodeB, retAddr, true) }()
			go func() { defer sweepWG.Done(); sweepNode("NodeA", nodeA, retAddr, false) }()
			sweepWG.Wait()
		}

		// Verify sweep txids live via Arcade BroadcastStatus (~100ms, fast WoC fallback) before closing ports.
		var verifyPort *chain.Port
		if nodeA != nil && nodeA.port != nil {
			verifyPort = nodeA.port
		} else if nodeB != nil && nodeB.port != nil {
			verifyPort = nodeB.port
		}
		if len(sweepTxs) > 0 {
			var vWG sync.WaitGroup
			for _, txid := range sweepTxs {
				vWG.Add(1)
				go func(id string) {
					defer vWG.Done()
					if err := verifyTxLive(context.Background(), verifyPort, id); err != nil {
						sweepMu.Lock()
						sweepErrs = append(sweepErrs, fmt.Sprintf("live sweep check %s: %v", id, err))
						sweepMu.Unlock()
					}
				}(txid)
			}
			vWG.Wait()
		}

		// Close both nodes concurrently after sweep verification.
		var closeWG sync.WaitGroup
		closeWG.Add(2)
		go func() { defer closeWG.Done(); nodeB.closeAll() }()
		go func() { defer closeWG.Done(); nodeA.closeAll() }()
		closeWG.Wait()

		rep.SweptBackSats = totalSwept
		rep.SweepTxIDs = sweepTxs
		var err9 error
		if len(sweepErrs) > 0 {
			err9 = errors.New(strings.Join(sweepErrs, "; "))
		}
		sweepDetail := fmt.Sprintf("swept %d sats across %d tx(s) -> %s", totalSwept, len(sweepTxs), sweepTarget)
		if *sweepOnlyOnPass && !priorAllPassed {
			sweepDetail = fmt.Sprintf("held NodeA funds for retry (recovered %d sats from ephemeral NodeB -> %s)", totalSwept, sweepTarget)
		}
		record("Phase9_GuaranteedReturnSweep", t9, err9, sweepDetail, sweepTxs...)

		rep.TotalPhases = len(rep.Phases)
		rep.AllPassed = rep.TotalPhases > 0 && rep.PassedCount == rep.TotalPhases
		rep.FinishedAt = time.Now().UTC().Format(time.RFC3339)
		rep.TotalElapsed = time.Since(startedAt).Round(time.Millisecond).String()

		if rp := strings.TrimSpace(*reportPath); rp != "" {
			if raw, mErr := json.MarshalIndent(rep, "", "  "); mErr == nil {
				_ = os.WriteFile(rp, raw, 0o600)
			}
		}
		fmt.Printf("\n=== SCORECARD: %d/%d PHASES PASSED (allPassed=%v, elapsed=%s, start=%d sats, sweptBack=%d sats) ===\n",
			rep.PassedCount, rep.TotalPhases, rep.AllPassed, rep.TotalElapsed, rep.StartSats, rep.SweptBackSats)
	}
	defer runReturnSweep()

	hc := &http.Client{Timeout: 20 * time.Second}

	// =========================================================================
	// PHASE 0: LIVE MAINNET INFRASTRUCTURE & CONSENSUS PREFLIGHT
	// =========================================================================
	t0 := time.Now()
	tip, preflightTracker, p0Err := runPhase0Preflight(ctx, hc, spine, overlay)
	if !record("Phase0_MainnetPreflight", t0, p0Err, fmt.Sprintf("2-of-3 PoW tip=%d, spine=%s, overlay=%s ready", tip, spine, overlay)) {
		runReturnSweep()
		os.Exit(1)
	}

	// =========================================================================
	// PHASE 1: BOOT NODE A (SELLER) + NODE B (NAT-ONLY BUYER) & REAL MAINNET FUNDING
	// =========================================================================
	t1 := time.Now()
	var fundTxID string
	var p1Detail string
	var p1Err error
	dirB := filepath.Join(tmpRoot, "nodeB")
	var errA, errB error
	var bootWG sync.WaitGroup
	bootWG.Add(2)
	go func() {
		defer bootWG.Done()
		nodeA, errA = bootLiveNode(ctx, "nodeA", *nodeADir, overlay, false, preflightTracker)
	}()
	go func() {
		defer bootWG.Done()
		nodeB, errB = bootLiveNode(ctx, "nodeB", dirB, overlay, true, preflightTracker)
	}()
	bootWG.Wait()
	if errA != nil {
		p1Err = fmt.Errorf("boot Node A: %w", errA)
	} else if errB != nil {
		p1Err = fmt.Errorf("boot Node B: %w", errB)
	}
	if p1Err == nil {
		minRequired := *fundNodeBSats + 2500
		balA, bErr := nodeA.port.Balance(ctx)
		if bErr != nil || balA.SpendableSats < minRequired {
			_, _ = nodeA.port.SyncFull(ctx)
			balA, bErr = nodeA.port.Balance(ctx)
		} else if eng := nodeA.port.Engine(); eng != nil && eng.Monitor() != nil {
			_, _ = eng.Monitor().CheckForProofs(ctx)
		}
		if bErr != nil {
			p1Err = fmt.Errorf("Node A balance: %w", bErr)
		} else {
			rep.StartSats = balA.SpendableSats
			if balA.SpendableSats < minRequired {
				addrA, _ := nodeA.port.FundAddress()
				p1Err = fmt.Errorf("Node A (%s) has %d spendable sats (need >= %d sats)", addrA, balA.SpendableSats, minRequired)
			}
		}
	}
	if p1Err == nil {
		// LightBSV Paper 006/011: direct BRC-29 payment with immediate local AtomicBEEF SPV handoff
		// into Node B (zero WoC address-index polling!).
		sendRes, sErr := nodeA.port.Send(ctx, nwallet.SendArgs{
			ToIdentityKey: nodeB.port.IdentityPubHex(),
			Satoshis:      *fundNodeBSats,
			Description:   fmt.Sprintf("nektar mainnet holistic fund NodeB (%s)", runID),
		})
		if sErr != nil {
			p1Err = fmt.Errorf("fund Node B (%d sats): %w", *fundNodeBSats, sErr)
		} else {
			fundTxID = sendRes.TxID
			var credited uint64
			var iErr error
			if len(sendRes.BEEF) > 0 {
				credited, iErr = nodeB.port.InternalizeBRC29(
					ctx,
					sendRes.BEEF,
					sendRes.OutputIndex,
					sendRes.DerivationPrefix,
					sendRes.DerivationSuffix,
					sendRes.SenderIdentityKey,
					fmt.Sprintf("nektar mainnet holistic fund (%s)", runID),
					[]string{"fund", "brc29"},
				)
			} else {
				iErr = errors.New("Node A Send returned empty AtomicBEEF")
			}
			balB, _ := nodeB.port.Balance(ctx)
			if iErr != nil || (balB.SpendableSats == 0 && credited == 0) {
				p1Err = fmt.Errorf("Node B BRC-29 InternalizeBRC29 failed for fund tx %s: err=%v bal=%d", fundTxID, iErr, balB.SpendableSats)
			} else {
				p1Detail = fmt.Sprintf("NodeA=%d sats -> BRC-29 AtomicBEEF funded NAT-only NodeB=%d sats (tx=%s)", rep.StartSats, balB.SpendableSats, fundTxID)
			}
		}
	}
	if !record("Phase1_MultiAgentFunding", t1, p1Err, p1Detail, fundTxID) {
		runReturnSweep()
		os.Exit(1)
	}

	// Start both brokers connected to live https://overlay.nektar.run!
	nodeA.broker.Start(ctx)
	nodeB.broker.Start(ctx)

	// =========================================================================
	// PHASE 2: MEMORIES, RUNAR ANCHOR, GREEN nektarr1.* RECEIPT & .nkt CAPSULE MERGE
	// =========================================================================
	t2 := time.Now()
	p2Detail, p2Tx, p2Err := runPhase2MemoryReceiptsAndCapsule(ctx, hc, nodeA, nodeB, runID)
	record("Phase2_MemoryAnchorReceiptsAndCapsuleDAG", t2, p2Err, p2Detail, p2Tx)

	// =========================================================================
	// PHASE 3: LIVE MAINNET CAPSULE TRADE VIA https://overlay.nektar.run
	// =========================================================================
	t3 := time.Now()
	p3Detail, p3Txs, p3Err := runPhase3LiveOverlayCapsuleTrade(ctx, hc, nodeA, nodeB, overlay, runID)
	record("Phase3_LiveOverlayCapsuleTrade", t3, p3Err, p3Detail, p3Txs...)

	// =========================================================================
	// PHASE 4: STANDALONE ZERO-SQLITE .receipt.json AUDIT BUNDLE & TAMPER CHECK
	// =========================================================================
	t4 := time.Now()
	p4Detail, p4Err := runPhase4StandaloneAuditBundle(ctx, hc, nodeA, runID)
	record("Phase4_StandaloneAuditBundleAndTamper", t4, p4Err, p4Detail)

	// =========================================================================
	// PHASE 5: BFINGER IDENTITY & SINGLE-IDENTITY RECEIPT VERIFICATION
	// =========================================================================
	t5 := time.Now()
	p5Detail, p5Err := runPhase5BfingerIdentity(ctx, hc, nodeA)
	record("Phase5_BfingerIdentityCheck", t5, p5Err, p5Detail)

	// =========================================================================
	// PHASE 6: AI CLIENT SURFACES (STDIO MCP + HTTP /mcp + /.well-known/nektar)
	// =========================================================================
	t6 := time.Now()
	p6Detail, p6Err := runPhase6AIClientSurfaces(ctx, hc, nodeA)
	record("Phase6_AIClientSurfaces", t6, p6Err, p6Detail)

	// =========================================================================
	// PHASE 7: LIGHTBSV NATIVE VAULT (bsecret KV v2) & bweb CHECK
	// =========================================================================
	t7 := time.Now()
	p7Detail, p7Err := runPhase7BsecretAndBweb(ctx, hc, nodeA, runID, *waitBweb)
	record("Phase7_BsecretVaultAndBweb", t7, p7Err, p7Detail)

	// =========================================================================
	// PHASE 8: SECURITY (401 AUTH + SPENDGUARD) + BRC-42 BACKUP & CLEAN-ROOM RESTORE
	// =========================================================================
	t8 := time.Now()
	p8Detail, p8Err := runPhase8SecurityAndBackupRestore(ctx, hc, nodeA, tmpRoot)
	record("Phase8_SecurityAndEncryptedBackupRestore", t8, p8Err, p8Detail)

	// Phase 9 runs automatically via runReturnSweep() (and we call it explicitly here so we can exit cleanly).
	runReturnSweep()
	if !rep.AllPassed {
		os.Exit(1)
	}
}

func runPhase0Preflight(ctx context.Context, hc *http.Client, spine, overlay string) (uint32, *chain.WitnessedTracker, error) {
	var (
		tip      uint32
		tracker  *chain.WitnessedTracker
		mu       sync.Mutex
		firstErr error
		wg       sync.WaitGroup
	)
	recordErr := func(err error) {
		if err == nil {
			return
		}
		mu.Lock()
		if firstErr == nil {
			firstErr = err
		}
		mu.Unlock()
	}

	// 1. Live 2-of-3 Mainnet PoW header witness quorum (> 800,000).
	wg.Add(1)
	go func() {
		defer wg.Done()
		hdrSpec := chain.DefaultHeaderSources("main")
		settleSpec := chain.DefaultSettleSpec("main")
		wt, err := chain.NewWitnessedTrackerFromSpec("main", hdrSpec, "woc:main", settleSpec, nil)
		if err != nil {
			recordErr(fmt.Errorf("witnessed tracker: %w", err))
			return
		}
		h, err := wt.CurrentHeight(ctx)
		if err != nil {
			recordErr(fmt.Errorf("CurrentHeight: %w", err))
			return
		}
		if h < 800_000 {
			recordErr(fmt.Errorf("implausible mainnet tip %d", h))
			return
		}
		mu.Lock()
		tip = h
		tracker = wt
		mu.Unlock()
	}()

	// 2. Live Spine https://nektar.run checks in parallel.
	wg.Add(1)
	go func() {
		defer wg.Done()
		resp, err := hc.Get(spine + "/v1/health")
		if err != nil || resp.StatusCode != http.StatusOK {
			recordErr(fmt.Errorf("%s/v1/health err=%v resp=%v", spine, err, resp))
			return
		}
		var h struct {
			OK      bool   `json:"ok"`
			Network string `json:"network"`
		}
		_ = json.NewDecoder(resp.Body).Decode(&h)
		_ = resp.Body.Close()
		if !h.OK || h.Network != "main" {
			recordErr(fmt.Errorf("unexpected spine health: %+v", h))
		}
	}()
	for _, docPath := range []string{"/docs/", "/llm.txt"} {
		wg.Add(1)
		go func(dp string) {
			defer wg.Done()
			r, err := hc.Get(spine + dp)
			if err != nil || r.StatusCode != http.StatusOK {
				recordErr(fmt.Errorf("%s%s failed: err=%v resp=%v", spine, dp, err, r))
				return
			}
			_ = r.Body.Close()
		}(docPath)
	}

	// 3. Live Overlay https://overlay.nektar.run checks in parallel.
	for _, path := range []string{"/healthz", "/readyz"} {
		wg.Add(1)
		go func(p string) {
			defer wg.Done()
			r, err := hc.Get(overlay + p)
			if err != nil || r.StatusCode != http.StatusOK {
				recordErr(fmt.Errorf("%s%s failed: err=%v resp=%v", overlay, p, err, r))
				return
			}
			_ = r.Body.Close()
		}(path)
	}
	wg.Add(1)
	go func() {
		defer wg.Done()
		mResp, err := hc.Get(overlay + "/manifest.json")
		if err != nil || mResp.StatusCode != http.StatusOK {
			recordErr(fmt.Errorf("%s/manifest.json failed: err=%v resp=%v", overlay, err, mResp))
			return
		}
		rawMan, _ := io.ReadAll(io.LimitReader(mResp.Body, 256<<10))
		_ = mResp.Body.Close()
		for _, mod := range []string{"ls_nektar", "ls_bbox", "ls_bstore", "ls_bweb", "ls_finger", "tm_nektar_main_a"} {
			if !strings.Contains(string(rawMan), mod) {
				recordErr(fmt.Errorf("%s/manifest.json missing %q", overlay, mod))
				return
			}
		}
	}()
	wg.Add(1)
	go func() {
		defer wg.Done()
		lResp, err := hc.Post(overlay+"/lookup", "application/json", strings.NewReader(`{"service":"ls_nektar","query":{"kind":"offer","limit":5}}`))
		if err != nil || lResp.StatusCode != http.StatusOK {
			recordErr(fmt.Errorf("POST %s/lookup failed: err=%v resp=%v", overlay, err, lResp))
			return
		}
		_ = lResp.Body.Close()
	}()

	wg.Wait()
	return tip, tracker, firstErr
}

func bootLiveNode(ctx context.Context, name, dir, overlayURL string, natOnly bool, seedTracker *chain.WitnessedTracker) (*liveNode, error) {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	db, err := store.Open(filepath.Join(dir, "nektar.sqlite"))
	if err != nil {
		return nil, err
	}
	port, err := chain.Open(ctx, chain.Config{
		Network:    "main",
		DataDir:    dir,
		WalletMode: "embedded",
		SpendGuard: core.SpendGuardOpts{
			MaxFeeSatsPerTx: 5000,
			MaxSpendSatsDay: 100000,
		},
	})
	if err != nil {
		_ = db.Close()
		return nil, err
	}
	if wt := port.WitnessedTracker(); wt != nil && seedTracker != nil {
		wt.SeedFromTracker(seedTracker)
	}
	objStore, err := bstack.NewFileObjectStore(dir)
	if err != nil {
		_ = port.Close()
		_ = db.Close()
		return nil, err
	}
	mem, err := memory.New(db, port, bstack.NewGroupRegistry(), objStore, memory.Config{})
	if err != nil {
		_ = port.Close()
		_ = db.Close()
		return nil, err
	}
	mkt := market.NewEngine(mem, market.DefaultPolicy())
	if _, err := market.ApprovePolicyPreset(db, mkt.Policy(), "both", nil, "mainnet-holistic"); err != nil {
		_ = mem.Close()
		_ = port.Close()
		_ = db.Close()
		return nil, err
	}
	disc := discovery.New(mem, []string{overlayURL}, nil)
	brokerCfg := market.BrokerConfig{
		Handle:         name + "@nektar.run",
		CollectTimeout: 18 * time.Second,
	}
	if natOnly {
		// Allow local NAT-only Buyer to reach local Seller ts.URL after live overlay OfferAd discovery.
		brokerCfg.HTTPClient = &http.Client{Timeout: 20 * time.Second}
	}
	broker := market.NewBroker(mem, mkt, disc, brokerCfg)
	apiTok := "agent-tok-" + name
	opTok := "op-tok-" + name
	appCfg := server.Config{
		DataDir:       dir,
		APIToken:      apiTok,
		OperatorToken: opTok,
		Discovery:     disc,
		Broker:        broker,
		EnableMarket:  true,
	}
	app, err := server.NewApp(mem, mkt, appCfg)
	if err != nil {
		_ = mem.Close()
		_ = port.Close()
		_ = db.Close()
		return nil, err
	}
	ts := httptest.NewServer(app.Handler())
	if !natOnly {
		// Node A (Seller) advertises its reachable endpoint; Node B stays strictly NAT-only (zero inbound URL).
		broker.SetPublicURL(ts.URL)
	}
	return &liveNode{
		name:          name,
		dir:           dir,
		apiToken:      apiTok,
		operatorToken: opTok,
		db:            db,
		port:          port,
		mem:           mem,
		mkt:           mkt,
		disc:          disc,
		broker:        broker,
		app:           app,
		ts:            ts,
	}, nil
}

func runPhase2MemoryReceiptsAndCapsule(ctx context.Context, hc *http.Client, nodeA, nodeB *liveNode, runID string) (string, string, error) {
	// 1. Commit + anchor a fresh unique fragment on live BSV Mainnet.
	shard := "holistic-" + runID
	fragText := fmt.Sprintf("Nektar v0.1 Mainnet holistic acceptance fact (%s): pure-Go Runar NektarAnchor covenant verified on BSV Mainnet.", runID)
	rem, err := nodeA.mem.Remember(ctx, memory.RememberInput{
		Shard:      shard,
		Path:       "acceptance.md",
		Text:       fragText,
		Public:     true,
		Distilled:  true,
		AutoAnchor: true,
	})
	if err != nil {
		return "", "", fmt.Errorf("Remember+Anchor: %w", err)
	}
	if rem.AnchorTxID == "" {
		return "", "", errors.New("Remember(AutoAnchor=true) returned empty AnchorTxID")
	}
	if err := verifyTxLive(ctx, nodeA.port, rem.AnchorTxID); err != nil {
		return "", rem.AnchorTxID, fmt.Errorf("live check anchor tx %s: %w", rem.AnchorTxID, err)
	}

	// Verify fail-closed Unsettled check before block inclusion.
	_, verUnsettled, err := nodeA.mem.Prove(ctx, shard, rem.Seq)
	if err != nil {
		return "", rem.AnchorTxID, fmt.Errorf("Prove fresh anchor: %w", err)
	}
	if !verUnsettled.AncestryVerified {
		return "", rem.AnchorTxID, fmt.Errorf("expected AncestryVerified=true on fresh anchor, got %+v", verUnsettled)
	}

	// 2. Generate a GREEN nektarr1.* receipt citing an already-mined Mainnet block on Node A.
	minedShard, minedSeq, minedText, err := findMinedMainnetFragment(ctx, nodeA)
	if err != nil {
		return "", rem.AnchorTxID, fmt.Errorf("find mined Mainnet fragment on Node A: %w", err)
	}
	ans, err := nodeA.mem.GroundedAnswer(ctx, memory.GroundedAnswerInput{
		Claims: []reasoning.Claim{{
			Text:  minedText,
			Cites: []reasoning.FragmentRef{{Shard: minedShard, Seq: minedSeq}},
		}},
	})
	if err != nil || ans.ReceiptToken == "" {
		return "", rem.AnchorTxID, fmt.Errorf("GroundedAnswer on mined %s:%d failed: err=%v ans=%+v", minedShard, minedSeq, err, ans)
	}
	vr, err := nodeA.mem.VerifyReceipt(ctx, ans.ReceiptToken)
	if err != nil || !vr.OK || vr.Verdict != "green" || vr.CitationsMined < 1 {
		return "", rem.AnchorTxID, fmt.Errorf("offline VerifyReceipt not green: err=%v vr=%+v", err, vr)
	}

	// Verify via HTTP GET /v1/verify/{token} + adversarial tamper rejection.
	httpVr, err := getJSON(hc, nodeA.ts.URL+"/v1/verify/"+ans.ReceiptToken, nodeA.apiToken)
	if err != nil || httpVr["ok"] != true || httpVr["verdict"] != "green" {
		return "", rem.AnchorTxID, fmt.Errorf("HTTP /v1/verify not green: err=%v got=%+v", err, httpVr)
	}
	tampered := ans.ReceiptToken[:len(ans.ReceiptToken)-4] + "ZZZZ"
	tamperedVr, err := getJSON(hc, nodeA.ts.URL+"/v1/verify/"+tampered, nodeA.apiToken)
	if err != nil || tamperedVr["ok"] != false || tamperedVr["verdict"] != "red" {
		return "", rem.AnchorTxID, fmt.Errorf("tampered nektarr1 MUST fail closed, got err=%v resp=%+v", err, tamperedVr)
	}

	// 3. Export .nkt Capsule from Node A and 3-way merge import into Node B.
	_, _, nktBytes, err := nodeA.mem.ExportCapsule(ctx, shard, "main", "")
	if err != nil || len(nktBytes) == 0 {
		return "", rem.AnchorTxID, fmt.Errorf("ExportCapsule: err=%v len=%d", err, len(nktBytes))
	}
	imp, err := nodeB.mem.ImportCapsule(ctx, nktBytes, "", "imported-"+runID, "main", true)
	if err != nil || imp == nil || !imp.Verification.OK || imp.Verification.AnchorsVerified < 1 || !imp.Verification.TrailerVerified {
		return "", rem.AnchorTxID, fmt.Errorf("ImportCapsule into Node B failed: err=%v imp=%+v", err, imp)
	}

	detail := fmt.Sprintf("anchor=%s, green nektarr1 (%s:%d, tamper=red), .nkt=%dB merged into NodeB",
		shortID(rem.AnchorTxID), minedShard, minedSeq, len(nktBytes))
	return detail, rem.AnchorTxID, nil
}

func findMinedMainnetFragment(ctx context.Context, nodeA *liveNode) (string, int64, string, error) {
	for _, cand := range []string{"mainnet-canary-dec2", "canary"} {
		frags, err := nodeA.mem.Recall(ctx, memory.RecallInput{Shard: cand, VerifySPV: true})
		if err != nil {
			continue
		}
		for _, f := range frags {
			if f.SPV != nil && f.SPV.OK && f.SPV.Settled && strings.TrimSpace(f.Text) != "" {
				return cand, f.Seq, f.Text, nil
			}
		}
	}
	return "", 0, "", errors.New("no mined Mainnet fragment found in mainnet-canary-dec2 or canary")
}

func runPhase3LiveOverlayCapsuleTrade(ctx context.Context, hc *http.Client, nodeA, nodeB *liveNode, overlay, runID string) (string, []string, error) {
	domain := "holistic" + runID
	sellShard := "market-" + runID
	secretFact := fmt.Sprintf("Live Mainnet Capsule secret payload (%s): atomic BRC-29 + BRC-369 delivery via overlay.nektar.run.", runID)

	// Node A remembers + ArmSell (which publishes bfinger once); pure NAT-only Buyer Node B
	// needs zero on-chain bfinger announcement before issuing WantAd.
	rem, err := nodeA.mem.Remember(ctx, memory.RememberInput{
		Shard:      sellShard,
		Path:       "playbook.md",
		Text:       secretFact,
		Public:     true,
		Distilled:  true,
		AutoAnchor: true,
	})
	if err != nil {
		return "", nil, fmt.Errorf("seller Remember: %w", err)
	}
	armRes, err := nodeA.broker.ArmSell(ctx, market.SellInput{
		Shard:       sellShard,
		Domains:     []string{domain},
		PriceSats:   50,
		Description: "Live Mainnet holistic acceptance Capsule (" + runID + ")",
		AllowRaw:    true,
	})
	if err != nil {
		return "", []string{rem.AnchorTxID}, fmt.Errorf("ArmSell onto %s: %w", overlay, err)
	}
	if !armRes.QuotingReady {
		return "", []string{rem.AnchorTxID}, fmt.Errorf("ArmSell not quotingReady: blocked=%v", armRes.BlockedReasons)
	}

	// Verify Node A's LightBSV bfinger profile (tm_finger -> ls_finger) on overlay.nektar.run.
	// Note: LightBSV bfinger enforces chaintoken.MinedCheck on bf\x01 state tokens, so a brand-new 0-conf
	// Mainnet profile update is deferred by tm_finger until the next mined block (~10m); verify either a
	// live mined ls_finger profile OR a locally broadcast recovery kit + healthy HTTP 200 ls_finger endpoint.
	fingerStatus := "0-conf-pending-block"
	for attempt, wait := range []time.Duration{0, 150 * time.Millisecond, 300 * time.Millisecond, 600 * time.Millisecond} {
		if attempt > 0 {
			time.Sleep(wait)
		}
		if prof, _, fErr := nodeB.disc.LookupFingerProfileOnHostsCtx(ctx, []string{overlay}, nodeA.port.IdentityPubHex()); fErr == nil && prof != nil {
			fingerStatus = "mined-verified"
			break
		}
	}
	if fingerStatus != "mined-verified" {
		kit, kErr := nodeA.disc.ExportHandleRecoveryKit()
		if kErr != nil || kit == nil || kit.State.Seq == 0 || kit.State.CommitmentHex == "" {
			return "", []string{rem.AnchorTxID}, fmt.Errorf("Node A bfinger profile (%s) neither verified on %s ls_finger nor persisted locally: err=%v", shortID(nodeA.port.IdentityPubHex()), overlay, kErr)
		}
		// Confirm ls_finger endpoint itself is live and returns HTTP 200 for Node A's identityKey.
		fBody := fmt.Sprintf(`{"service":"ls_finger","query":{"identityKey":%q}}`, nodeA.port.IdentityPubHex())
		fResp, fErr := hc.Post(overlay+"/lookup", "application/json", strings.NewReader(fBody))
		if fErr != nil || fResp.StatusCode != http.StatusOK {
			if fResp != nil && fResp.Body != nil {
				_ = fResp.Body.Close()
			}
			return "", []string{rem.AnchorTxID}, fmt.Errorf("overlay %s ls_finger query failed: err=%v resp=%v", overlay, fErr, fResp)
		}
		_ = fResp.Body.Close()
		fingerStatus = fmt.Sprintf("seq=%d(0-conf)", kit.State.Seq)
	}

	// Wake Node A's overlay listener and let NAT-only Node B buy Node A's Capsule through live overlay.nektar.run!
	// Flow: Node B broadcasts WantAd -> overlay ls_nektar -> Node A auto-quotes OfferAd -> NAT bbox BRC-29 + BRC-369 settlement.
	nodeA.broker.WakeLookup()
	deal, err := nodeB.broker.Want(ctx, market.WantRequest{
		Domains:        []string{domain},
		Question:       "Live Mainnet holistic acceptance Capsule " + runID,
		MaxSats:        100,
		TargetShard:    "bought/" + runID,
		CollectTimeout: 35 * time.Second,
	})
	if err != nil || deal == nil || deal.Status != "settled" {
		if deal != nil {
			return "", []string{rem.AnchorTxID, deal.PaymentTxID}, fmt.Errorf("live Mainnet Capsule trade failed: err=%v dealId=%s status=%s offer=%s payTx=%s dealErr=%q",
				err, deal.DealID, deal.Status, deal.ChosenOfferID, deal.PaymentTxID, deal.Error)
		}
		return "", []string{rem.AnchorTxID}, fmt.Errorf("live Mainnet Capsule trade failed: err=%v deal=<nil>", err)
	}
	if !strings.Contains(deal.DeliveredText, runID) {
		return "", []string{rem.AnchorTxID, deal.PaymentTxID}, fmt.Errorf("unexpected decrypted text: %q", deal.DeliveredText)
	}

	// Confirm the signed OfferAd was indexed live on https://overlay.nektar.run via POST /lookup (ls_nektar).
	offerLookupBody := fmt.Sprintf(`{"service":"ls_nektar","query":{"kind":"offer","domain":%q,"limit":10}}`, domain)
	var foundLiveOffer bool
	for attempt, wait := range []time.Duration{0, 150 * time.Millisecond, 300 * time.Millisecond, 600 * time.Millisecond, 1200 * time.Millisecond} {
		if attempt > 0 {
			time.Sleep(wait)
		}
		lResp, lErr := hc.Post(overlay+"/lookup", "application/json", strings.NewReader(offerLookupBody))
		if lErr == nil && lResp.StatusCode == http.StatusOK {
			raw, _ := io.ReadAll(io.LimitReader(lResp.Body, 512<<10))
			_ = lResp.Body.Close()
			if strings.Contains(string(raw), `"kind":"offer"`) && strings.Contains(string(raw), `"beef"`) {
				foundLiveOffer = true
				break
			}
		} else if lResp != nil && lResp.Body != nil {
			_ = lResp.Body.Close()
		}
	}
	if !foundLiveOffer {
		return "", []string{rem.AnchorTxID, deal.PaymentTxID}, fmt.Errorf("live OfferAd for domain %q not returned by %s/lookup after settlement", domain, overlay)
	}
	if deal.PaymentTxID != "" {
		if err := verifyTxLive(ctx, nodeA.port, deal.PaymentTxID); err != nil {
			return "", []string{rem.AnchorTxID, deal.PaymentTxID}, fmt.Errorf("live check payment tx %s: %w", deal.PaymentTxID, err)
		}
	}

	txs := []string{rem.AnchorTxID, deal.PaymentTxID}
	detail := fmt.Sprintf("domain=%s, ls_finger=%s, OfferAd live on overlay, NAT-only NodeB settled %d sats (tx=%s) & decrypted Capsule",
		domain, fingerStatus, deal.PriceSats, shortID(deal.PaymentTxID))
	return detail, txs, nil
}

func runPhase4StandaloneAuditBundle(ctx context.Context, hc *http.Client, nodeA *liveNode, runID string) (string, error) {
	shard := "holistic-" + runID
	ga, err := nodeA.mem.GroundedAnswer(ctx, memory.GroundedAnswerInput{
		Claims: []reasoning.Claim{{
			Text:  fmt.Sprintf("Nektar v0.1 Mainnet holistic acceptance fact (%s): pure-Go Runar NektarAnchor covenant verified on BSV Mainnet.", runID),
			Cites: []reasoning.FragmentRef{{Shard: shard, Seq: 1}},
		}},
		AllowUnanchoredDraft: true,
	})
	if err != nil {
		return "", fmt.Errorf("GroundedAnswer: %w", err)
	}
	bundle, err := nodeA.mem.ExportAuditBundleWithOpts(ctx, ga.ReceiptToken, memory.ExportAuditOptions{AllowUnanchored: true})
	if err != nil {
		return "", fmt.Errorf("ExportAuditBundleWithOpts: %w", err)
	}
	res, vErr := memory.VerifyAuditBundle(ctx, bundle, memory.AuditVerifyOptions{
		Tracker:         nodeA.port.Tracker(),
		AllowUnanchored: true,
		ExpectedNetwork: "main",
	})
	if vErr != nil || res == nil || !res.OK || res.Verdict == "red" {
		return "", fmt.Errorf("standalone VerifyAuditBundle failed: res=%+v err=%v", res, vErr)
	}
	rawBundle, err := json.Marshal(bundle)
	if err != nil {
		return "", err
	}
	vResp, err := hc.Post(nodeA.ts.URL+"/v1/verify/bundle", "application/json", bytes.NewReader(rawBundle))
	if err != nil {
		return "", fmt.Errorf("POST /v1/verify/bundle: %w", err)
	}
	vBody, _ := io.ReadAll(io.LimitReader(vResp.Body, 256<<10))
	_ = vResp.Body.Close()
	if vResp.StatusCode != http.StatusOK || !strings.Contains(string(vBody), `"ok":true`) {
		return "", fmt.Errorf("POST /v1/verify/bundle failed HTTP %d: %s", vResp.StatusCode, string(vBody))
	}
	tampered := bytes.Replace(rawBundle, []byte("NektarAnchor"), []byte("TamperAnchor"), 1)
	if bytes.Equal(tampered, rawBundle) {
		tampered = bytes.Replace(rawBundle, []byte(runID), []byte("TAMPER"), 1)
	}
	tResp, err := hc.Post(nodeA.ts.URL+"/v1/verify/bundle", "application/json", bytes.NewReader(tampered))
	if err != nil {
		return "", fmt.Errorf("POST tampered /v1/verify/bundle: %w", err)
	}
	tBody, _ := io.ReadAll(io.LimitReader(tResp.Body, 256<<10))
	_ = tResp.Body.Close()
	if strings.Contains(string(tBody), `"ok":true`) {
		return "", fmt.Errorf("tampered AuditBundle MUST fail closed: %s", string(tBody))
	}
	return fmt.Sprintf("bundleHash=%s offline+HTTP verified, tamper=rejected", shortID(bundle.BundleHash)), nil
}

func runPhase5BfingerIdentity(ctx context.Context, hc *http.Client, nodeA *liveNode) (string, error) {
	info, err := getJSON(hc, nodeA.ts.URL+"/v1/identity/bfinger", nodeA.apiToken)
	if err != nil {
		return "", fmt.Errorf("GET /v1/identity/bfinger: %w", err)
	}
	idKey, _ := info["identityKey"].(string)
	if strings.TrimSpace(idKey) == "" {
		return "", fmt.Errorf("GET /v1/identity/bfinger missing identityKey: %+v", info)
	}
	return fmt.Sprintf("identityKey=%s bfinger automatic read-only route OK", shortID(idKey)), nil
}

func runPhase6AIClientSurfaces(ctx context.Context, hc *http.Client, nodeA *liveNode) (string, error) {
	// 1. Stdio MCP bridge (initialize + tools/call recall).
	stdioIn := strings.Join([]string{
		`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-03-26","capabilities":{},"clientInfo":{"name":"mainnet-holistic","version":"0.1.0"}}}`,
		`{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"recall","arguments":{"memory":"canary"}}}`,
	}, "\n") + "\n"
	var stdioOut bytes.Buffer
	if err := server.RunStdioBridge(ctx, nodeA.ts.URL, nodeA.apiToken, strings.NewReader(stdioIn), &stdioOut); err != nil {
		return "", fmt.Errorf("Stdio MCP bridge: %w", err)
	}
	if !strings.Contains(stdioOut.String(), `"jsonrpc"`) {
		return "", fmt.Errorf("Stdio MCP recall missing JSON-RPC response: %s", stdioOut.String())
	}

	// 2. Streamable HTTP MCP (/mcp).
	mcpReq, _ := http.NewRequestWithContext(ctx, http.MethodPost, nodeA.ts.URL+"/mcp",
		strings.NewReader(`{"jsonrpc":"2.0","id":10,"method":"tools/list","params":{}}`))
	mcpReq.Header.Set("Authorization", "Bearer "+nodeA.apiToken)
	mcpReq.Header.Set("Content-Type", "application/json")
	mcpReq.Header.Set("Accept", "application/json, text/event-stream")
	mcpResp, err := hc.Do(mcpReq)
	if err != nil {
		return "", fmt.Errorf("HTTP /mcp: %w", err)
	}
	mcpRaw, _ := io.ReadAll(io.LimitReader(mcpResp.Body, 512<<10))
	_ = mcpResp.Body.Close()
	if mcpResp.StatusCode != http.StatusOK || !strings.Contains(string(mcpRaw), "groundedAnswer") {
		return "", fmt.Errorf("HTTP /mcp unexpected status=%d body=%s", mcpResp.StatusCode, string(mcpRaw))
	}

	// 3. Well-known discovery manifest (/.well-known/nektar).
	wk, err := getJSON(hc, nodeA.ts.URL+"/.well-known/nektar", "")
	if err != nil || wk["identityPub"] == "" || wk["mcp"] != "/mcp" {
		return "", fmt.Errorf("/.well-known/nektar failed: err=%v body=%+v", err, wk)
	}

	return "Stdio MCP OK, HTTP /mcp tools/list OK, /.well-known/nektar OK", nil
}

func runPhase7BsecretAndBweb(ctx context.Context, hc *http.Client, nodeA *liveNode, runID string, waitBweb bool) (string, error) {
	// 1. Store & read secret via bsecret Vault KV v2 API; assert zero plaintext on disk.
	secretVal := "sk-mainnet-vault-secret-" + runID
	putBody, _ := json.Marshal(map[string]string{"value": secretVal})
	putReq, _ := http.NewRequestWithContext(ctx, http.MethodPut, nodeA.ts.URL+"/v1/secrets/holistic/apikey", bytes.NewReader(putBody))
	putReq.Header.Set("Authorization", "Bearer "+nodeA.operatorToken)
	putReq.Header.Set("Content-Type", "application/json")
	putResp, err := hc.Do(putReq)
	if err != nil {
		return "", fmt.Errorf("PUT /v1/secrets: %w", err)
	}
	putRaw, _ := io.ReadAll(io.LimitReader(putResp.Body, 64<<10))
	_ = putResp.Body.Close()
	if putResp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("PUT /v1/secrets HTTP %d: %s", putResp.StatusCode, string(putRaw))
	}

	kvGot, err := getJSON(hc, nodeA.ts.URL+"/v1/vault/holistic/data/apikey", nodeA.operatorToken)
	if err != nil {
		return "", fmt.Errorf("GET /v1/vault: %w", err)
	}
	rawKV, _ := json.Marshal(kvGot)
	if !strings.Contains(string(rawKV), secretVal) {
		return "", fmt.Errorf("Vault KV v2 did not return stored secret: %s", string(rawKV))
	}

	// Assert secret plaintext does NOT appear in raw SQLite bytes.
	rawDB, err := os.ReadFile(filepath.Join(nodeA.dir, "nektar.sqlite"))
	if err == nil && bytes.Contains(rawDB, []byte(secretVal)) {
		return "", errors.New("bsecret plaintext leaked into nektar.sqlite on disk")
	}

	bwebNote := "bweb fast-mode (skip 1-block wait; pass -wait-bweb to publish live)"
	if waitBweb {
		pubBody, _ := json.Marshal(map[string]any{"memory": "holistic-" + runID, "hosts": []string{"holistic.nektar.run"}})
		pubReq, _ := http.NewRequestWithContext(ctx, http.MethodPost, nodeA.ts.URL+"/v1/bweb/publish", bytes.NewReader(pubBody))
		pubReq.Header.Set("Authorization", "Bearer "+nodeA.operatorToken)
		pubReq.Header.Set("Content-Type", "application/json")
		pubResp, pErr := hc.Do(pubReq)
		if pErr != nil {
			return "", fmt.Errorf("POST /v1/bweb/publish: %w", pErr)
		}
		pRaw, _ := io.ReadAll(io.LimitReader(pubResp.Body, 64<<10))
		_ = pubResp.Body.Close()
		if pubResp.StatusCode != http.StatusOK {
			return "", fmt.Errorf("POST /v1/bweb/publish HTTP %d: %s", pubResp.StatusCode, string(pRaw))
		}
		bwebNote = "bweb live Mainnet site published OK"
	}

	return fmt.Sprintf("bsecret Vault KV v2 OK (0 plaintext bytes in nektar.sqlite); %s", bwebNote), nil
}

func runPhase8SecurityAndBackupRestore(ctx context.Context, hc *http.Client, nodeA *liveNode, tmpRoot string) (string, error) {
	// 1. Unauthenticated access to operator-protected /v1/secrets MUST fail closed (401).
	unauthReq, _ := http.NewRequestWithContext(ctx, http.MethodGet, nodeA.ts.URL+"/v1/vault/holistic/data/apikey", nil)
	unauthResp, err := hc.Do(unauthReq)
	if err != nil {
		return "", fmt.Errorf("unauth check: %w", err)
	}
	_ = unauthResp.Body.Close()
	if unauthResp.StatusCode != http.StatusUnauthorized {
		return "", fmt.Errorf("expected HTTP 401 on unauthenticated vault read, got %d", unauthResp.StatusCode)
	}

	// 2. SpendGuard MUST block an over-cap send (999,999 sats > 100,000 daily cap) BEFORE broadcast.
	if _, sgErr := nodeA.port.Send(ctx, nwallet.SendArgs{
		ToAddress:   "1N4DevjkraLveKYb4czQgm5nbvdgfT4HAR",
		Satoshis:    999999,
		Description: "spendguard over-cap test",
	}); sgErr == nil {
		return "", errors.New("SpendGuard failed to block 999,999-sat over-cap spend")
	}

	// 3. BRC-42 encrypted WAL backup -> single-pass cryptographic verification & clean-room restore!
	// RestoreArchiveFile verifies every NKTBAK02 AES-256-GCM chunk, SHA-256 manifest checksum,
	// and SQLite quick_check before atomically writing restored files.
	archivePath := filepath.Join(tmpRoot, "holistic-mainnet.nktbak")
	man, _, _, err := backup.CreateEncryptedArchiveToFile(ctx, nodeA.db, nodeA.port, nodeA.dir, archivePath)
	if err != nil {
		return "", fmt.Errorf("CreateEncryptedArchiveToFile: %w", err)
	}
	restoreDir := filepath.Join(tmpRoot, "clean-restore")
	restMan, err := backup.RestoreArchiveFile(ctx, nodeA.port.WalletInterface(), archivePath, restoreDir)
	if err != nil || restMan == nil || len(restMan.Files) == 0 {
		return "", fmt.Errorf("RestoreArchiveFile: err=%v man=%+v", err, restMan)
	}
	restDB, err := store.Open(filepath.Join(restoreDir, "nektar.sqlite"))
	if err != nil {
		return "", fmt.Errorf("open restored nektar.sqlite: %w", err)
	}
	frags, err := restDB.ListFragments("canary")
	_ = restDB.Close()
	if err != nil || len(frags) == 0 {
		return "", fmt.Errorf("restored SQLite missing canary memory: err=%v count=%d", err, len(frags))
	}
	st, _ := os.Stat(archivePath)
	return fmt.Sprintf("401 auth OK, SpendGuard blocked over-cap OK, BRC-42 backup (%d files, %dB) verified & clean-room restored (%d canary frags)",
		len(man.Files), st.Size(), len(frags)), nil
}

func getJSON(hc *http.Client, url, bearer string) (map[string]any, error) {
	req, err := http.NewRequest(http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	if bearer != "" {
		req.Header.Set("Authorization", "Bearer "+bearer)
	}
	resp, err := hc.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	var out map[string]any
	if err := json.NewDecoder(io.LimitReader(resp.Body, 512<<10)).Decode(&out); err != nil {
		return nil, fmt.Errorf("HTTP %d decode: %w", resp.StatusCode, err)
	}
	return out, nil
}

// verifyTxLive verifies live Mainnet network acceptance via the node's BSV broadcaster (Arcade)
// immediately (~150ms), falling back to fast-backoff WhatsOnChain lookup if Arcade status is unavailable.
func verifyTxLive(ctx context.Context, port *chain.Port, txid string) error {
	if port != nil {
		if ok, _, err := port.BroadcastStatus(ctx, txid); err == nil && ok {
			return nil
		}
	}
	return verifyTxOnWoC(ctx, txid)
}

func verifyTxOnWoC(ctx context.Context, txid string) error {
	hc := &http.Client{Timeout: 12 * time.Second}
	url := "https://api.whatsonchain.com/v1/bsv/main/tx/" + strings.TrimSpace(txid)
	var lastErr error
	for attempt, wait := range []time.Duration{0, 200 * time.Millisecond, 400 * time.Millisecond, 800 * time.Millisecond, 1500 * time.Millisecond, 2000 * time.Millisecond} {
		if attempt > 0 {
			time.Sleep(wait)
		}
		req, _ := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
		resp, err := hc.Do(req)
		if err == nil && resp.StatusCode == http.StatusOK {
			_ = resp.Body.Close()
			return nil
		}
		if resp != nil {
			lastErr = fmt.Errorf("WoC HTTP %d", resp.StatusCode)
			_ = resp.Body.Close()
		} else {
			lastErr = err
		}
	}
	return lastErr
}

func shortID(s string) string {
	if len(s) <= 12 {
		return s
	}
	return s[:12]
}
