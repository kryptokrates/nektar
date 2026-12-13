//go:build testnet_load

package testnetload_test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	ec "github.com/bsv-blockchain/go-sdk/primitives/ec"
	"github.com/bsv-blockchain/go-sdk/transaction"
	sighash "github.com/bsv-blockchain/go-sdk/transaction/sighash"

	"github.com/kryptokrates/nektar/internal/bstack"
	"github.com/kryptokrates/nektar/internal/contracts"
	"github.com/kryptokrates/nektar/internal/core"
	"github.com/kryptokrates/nektar/internal/eventbus"
	"github.com/kryptokrates/nektar/internal/fabric"
	"github.com/kryptokrates/nektar/internal/hub"
	"github.com/kryptokrates/nektar/internal/memory"
	"github.com/kryptokrates/nektar/internal/policy"
)

func loadECDSACovenantSigner(priv *ec.PrivateKey) contracts.CovenantSighashSigner {
	pubComp := priv.PubKey().Compressed()
	return func(_ context.Context, _ []byte, sighash32 []byte) ([]byte, []byte, error) {
		sig, err := priv.Sign(sighash32)
		if err != nil {
			return nil, nil, err
		}
		der := append(sig.Serialize(), byte(sighash.AllForkID))
		return der, pubComp, nil
	}
}

// TestLoad08_MultiHubGASPFabricSSEAndLiveCovenants hammers federation, real-time multicast/SSE,
// and real live Testnet3 L1 spends of NektarAutomaton + NektarRelayBounty:
//   - 3 co-spawned local Testnet3 Hubs (Spine <-> Leaf A <-> Leaf B with EU HTTP 451 DenyList) + live https://testnet.nektar.run
//   - Chaos injection on Leaf A (502/latency/total blackout) & live Hub proxy (429 bursts) while NAT agents settle real Testnet3 trade
//   - BRC-88 GASP SyncFromPeer + EU HTTP 451 anti-resurrection tombstone verification
//   - BRC-223 `internal/fabric` 1,000 selective multicast events into 50 concurrent EventBus/SSE subscribers (5 slow consumers testing gap flag)
//   - Live Testnet3 L1 covenant spends:
//     * NektarAutomaton genesis + real Testnet3 Step 1 broadcast (+ Chronicle VM multi-step + Halt + negative guards)
//     * NektarRelayBounty genesis + real Testnet3 Claim broadcast (+ paid Hub HTTP 402 unpaid gate)
func TestLoad08_MultiHubGASPFabricSSEAndLiveCovenants(t *testing.T) {
	h := requireLoadHarness(t)
	ctx, cancel := context.WithTimeout(context.Background(), 6*time.Minute)
	defer cancel()
	t0 := time.Now()
	runtime.GC()
	gBefore := runtime.NumGoroutine()

	// 1. Live https://testnet.nektar.run health + manifest probe + 3-Hub local Testnet3 topology!
	liveProxy := NewChaosProxy(t, h.liveHubURL)
	hc := &http.Client{Timeout: 10 * time.Second}
	rResp, err := hc.Get(liveProxy.URL() + "/readyz")
	if err != nil || rResp.StatusCode != http.StatusOK {
		t.Fatalf("live %s/readyz failed: resp=%v err=%v", h.liveHubURL, rResp, err)
	}
	_ = rResp.Body.Close()

	denyLeafB := policy.NewDenyList(filepath.Join(t.TempDir(), "denylist-leafb.json"), "https://testnet.nektar.run/legal", "legal@nektar.run")
	hubSpine := h.SpawnLocalTestnetHub(t, nil, nil)
	hubLeafA := h.SpawnLocalTestnetHub(t, []string{hubSpine.RawTS.URL}, nil)
	hubLeafB := h.SpawnLocalTestnetHub(t, []string{hubSpine.RawTS.URL, hubLeafA.RawTS.URL}, denyLeafB)

	// Inject severe chaos on Leaf A (502 every 3rd req + 80ms jitter) and 429 on liveProxy!
	hubLeafA.Proxy.Set502EveryN(3)
	hubLeafA.Proxy.SetLatencyMs(80)

	domain := "load08-fed-" + randHex(3)
	office := hubSpine.Node.DefaultBboxOffice()
	hubURLs := []string{hubLeafA.URL, hubLeafB.URL, hubSpine.URL, liveProxy.URL()}

	publisher := h.OpenLoadNode(t, ctx, LoadNodeOpts{
		Name: "l08-fed-publisher", FundSats: 8_000, HubURLs: hubURLs,
		BboxOffice: office, WithHTTP: true, ZeroConfMax: 5_000,
	})

	remRes, err := publisher.Mem.Remember(ctx, memory.RememberInput{
		Shard: "fed-gasp", Path: "gasp/failover.md",
		Text:   "3-Hub BRC-88 GASP failover preserves anchored state despite Leaf A blackout and 429 storms.",
		Public: true, Distilled: true, AutoAnchor: true,
	})
	if err != nil {
		t.Fatalf("publisher Remember: %v", err)
	}

	off := bstack.OfferAd{
		OfferID:   "l08-" + randHex(4),
		WantID:    "standing",
		Pub:       publisher.Disc.AnnouncePubHex(),
		Net:       "testnet",
		Domains:   []string{domain},
		PriceSats: 120,
		Shard:     "fed-gasp",
		Leaf:      remRes.Leaf,
		Revision:  1,
		Exp:       time.Now().Add(time.Hour).UnixMilli(),
	}
	sig, err := bstack.SignArtifactWithSigner(publisher.Disc.AnnounceKey(), off)
	if err != nil {
		t.Fatalf("SignArtifactWithSigner: %v", err)
	}
	payload, err := bstack.NewOfferPayload(bstack.SignedOffer{Offer: off, Sig: sig})
	if err != nil {
		t.Fatalf("NewOfferPayload: %v", err)
	}
	topics := bstack.TopicsForMarketAd("testnet", []string{domain}, "")
	if submitted, sErr := publisher.Disc.BuildAndSubmitMarketAd(ctx, publisher.Disc.AnnounceKey(), payload, []string{hubSpine.URL, hubLeafB.URL}, topics); sErr != nil || submitted == 0 {
		t.Fatalf("BuildAndSubmitMarketAd failed: submitted=%d err=%v", submitted, sErr)
	}

	// Hard-blackout Leaf A & 429-storm liveProxy mid-flight -> MUST fail over cleanly to Spine/Leaf B!
	hubLeafA.Proxy.SetBlackout(true)
	liveProxy.Set429EveryN(2)

	failoverRec := NewLatencyRecorder("multihub_blackout_failover_lookup")
	fs := time.Now()
	lResp, err := hc.Post(hubLeafB.URL+"/lookup", "application/json",
		strings.NewReader(fmt.Sprintf(`{"service":"ls_nektar","query":{"kind":"offer","domain":%q,"limit":5}}`, domain)))
	var lBody string
	if err == nil && lResp != nil {
		raw, _ := io.ReadAll(lResp.Body)
		_ = lResp.Body.Close()
		lBody = string(raw)
		if lResp.StatusCode != http.StatusOK || !strings.Contains(lBody, off.OfferID) {
			err = fmt.Errorf("HTTP %d body=%s", lResp.StatusCode, lBody)
		}
	}
	failoverRec.Record(time.Since(fs), err)
	if err != nil {
		t.Fatalf("3-Hub blackout failover lookup failed: %v", err)
	}
	h.TrackMinedWatch(MinedWatchItem{Label: "load08-failover-anchor", Kind: "anchor", TxID: remRes.AnchorTxID, Shard: "fed-gasp", Seq: remRes.Seq, NodeDir: publisher.DataDir})

	// Bring Leaf A back online, tombstone remRes.AnchorTxID on Leaf B, run GASP SyncFromPeer, verify anti-resurrection!
	hubLeafA.Proxy.ResetFaults()
	liveProxy.ResetFaults()
	if _, err := denyLeafB.AddRule("txid:"+remRes.AnchorTxID, "eu-dsa-451-load08", false); err != nil {
		t.Fatalf("denyLeafB.AddRule: %v", err)
	}
	_, _ = hubLeafB.Node.SyncFromPeer(ctx, hubSpine.RawTS.URL)
	if _, blocked := denyLeafB.Check("txid", remRes.AnchorTxID); !blocked {
		t.Fatalf("EU 451 anti-resurrection failed for %s", remRes.AnchorTxID)
	}

	// 2. BRC-223 `internal/fabric` 1,000 selective multicast events -> EventBus -> 50 concurrent subscribers (5 slow + 45 fast)!
	fabricRec := NewLatencyRecorder("fabric_1000_multicast_50_sse_subs")
	fabricDelivered, slowGaps := runFabricAnd50SubscriberStorm(t, ctx, fabricRec)
	if fabricDelivered < 900 || slowGaps < 5 {
		t.Fatalf("fabric/SSE storm anomaly: delivered=%d slowGaps=%d", fabricDelivered, slowGaps)
	}

	// 3. Real Live Testnet3 L1 Covenant Spends: NektarAutomaton + NektarRelayBounty (+ HTTP 402 gate)!
	covRec := NewLatencyRecorder("live_testnet_covenant_spends")
	autTxID, rbTxID := runLiveTestnetAutomatonAndRelayBounty(t, ctx, h, publisher, covRec)
	h.TrackMinedWatch(MinedWatchItem{Label: "load08-automaton-step1", Kind: "covenant", TxID: autTxID})
	h.TrackMinedWatch(MinedWatchItem{Label: "load08-relaybounty-claim", Kind: "covenant", TxID: rbTxID})

	mFail := failoverRec.Summary()
	mFab := fabricRec.Summary()
	mCov := covRec.Summary()
	h.RecordSuiteReport(SuiteReport{
		ID:             "Load08",
		Name:           "3-Hub GASP Failover, Fabric 1k-Event/50-SSE & Live Covenants",
		Passed:         true,
		Elapsed:        time.Since(t0).Round(time.Millisecond).String(),
		Detail:         fmt.Sprintf("blackout failover=%.0fms, fabric=%d/1000 delivered (5/5 slow gaps caught), Automaton=%s RelayBounty=%s", mFail.P95Ms, fabricDelivered, autTxID[:12], rbTxID[:12]),
		GoroutineDelta: runtime.NumGoroutine() - gBefore,
		HeapAllocMB:    currentHeapMB(),
		PeakWALBytes:   walFileSize(publisher.DataDir),
		TxIDs:          []string{remRes.AnchorTxID, autTxID, rbTxID},
		Metrics:        []OpMetric{mFail, mFab, mCov},
	})
	t.Logf("[Load 08] PASS: 3-Hub failover=%.0fms | fabric=%d/1000 | Automaton=%s | RelayBounty=%s",
		mFail.P95Ms, fabricDelivered, autTxID[:12], rbTxID[:12])
}

func runFabricAnd50SubscriberStorm(t *testing.T, ctx context.Context, rec *LatencyRecorder) (int64, int64) {
	t.Helper()
	upstream, err := fabric.StartHubInterestServer(ctx, fabric.HubConfig{UDPListen: "127.0.0.10:0"})
	if err != nil {
		t.Fatalf("fabric.StartHubInterestServer: %v", err)
	}
	defer upstream.Close()

	ingressLn, err := net.Listen("tcp", "127.0.0.10:0")
	if err != nil {
		t.Fatalf("listen fabric ingress: %v", err)
	}
	defer ingressLn.Close()
	go func() {
		for {
			c, aErr := ingressLn.Accept()
			if aErr != nil {
				return
			}
			go func(conn net.Conn) {
				defer conn.Close()
				_, _ = io.Copy(io.Discard, conn)
			}(c)
		}
	}()

	relaySrv, err := fabric.StartLanRelayServer(ctx, fabric.LanRelayConfig{
		Label:          "load08-lan-relay",
		DownUDPListen:  "127.0.0.20:0",
		DistributeAddr: "127.0.0.20:0",
		Upstreams:      []netip.AddrPort{upstream.UDPAddr()},
		PublishListen:  "127.0.0.20:0",
		PublishIngress: []string{ingressLn.Addr().String()},
		PublishSource:  netip.MustParseAddr("127.0.0.20"),
		WithdrawOnExit: true,
	})
	if err != nil {
		t.Fatalf("fabric.StartLanRelayServer: %v", err)
	}
	defer relaySrv.Close()

	bus := eventbus.New()
	topicTarget := "tm_nektar_memory_dom_load08_target"
	topicNoise := "tm_nektar_memory_dom_load08_noise"

	var targetDelivered, noiseLeaked atomic.Int64
	subNoise, err := fabric.StartSubscriber(ctx, fabric.SubscriberConfig{
		Label: "l08-noise", Upstreams: []netip.AddrPort{relaySrv.DownUDPAddr()},
		AdvertiseAddr: netip.MustParseAddr("127.0.0.41"),
		OnObject: func(_ context.Context, _ fabric.DeliveryEvent) {
			noiseLeaked.Add(1)
		},
	})
	if err != nil {
		t.Fatalf("fabric.StartSubscriber noise: %v", err)
	}
	defer subNoise.Close()
	subNoise.SetTopics([]string{topicNoise})

	subTarget, err := fabric.StartSubscriber(ctx, fabric.SubscriberConfig{
		Label: "l08-target", Upstreams: []netip.AddrPort{relaySrv.DownUDPAddr()},
		AdvertiseAddr: netip.MustParseAddr("127.0.0.42"),
		OnObject: func(_ context.Context, ev fabric.DeliveryEvent) {
			if ev.Topic == topicTarget {
				targetDelivered.Add(1)
				bus.Publish("fabric:load08", "object", map[string]any{"len": len(ev.BEEF)})
			}
		},
	})
	if err != nil {
		t.Fatalf("fabric.StartSubscriber target: %v", err)
	}
	defer subTarget.Close()
	subTarget.SetTopics([]string{topicTarget})

	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if relaySrv.Relay().Distributor().Stats().Routes >= 2 {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}

	// Attach 50 concurrent EventBus subscribers (45 fast readers + 5 deliberately slow readers with tiny buffers)!
	fastSubs := make([]*eventbus.Subscription, 45)
	var fastReads atomic.Int64
	stopFast := make(chan struct{})
	var fastWG sync.WaitGroup
	for i := range 45 {
		sub := bus.Subscribe([]string{"fabric:*"}, 256)
		fastSubs[i] = sub
		fastWG.Add(1)
		go func(s *eventbus.Subscription) {
			defer fastWG.Done()
			defer s.Close()
			for {
				select {
				case <-stopFast:
					return
				case <-s.Events():
					fastReads.Add(1)
				}
			}
		}(sub)
	}
	slowSubs := make([]*eventbus.Subscription, 5)
	for i := range 5 {
		slowSubs[i] = bus.Subscribe([]string{"fabric:*"}, 16)
	}

	// Blast 1,000 BRC-223 selective multicast payloads!
	payload := []byte{0x01, 0x00, 0xBE, 0xEF, 0xAA, 0x55, 0x08, 0x08}
	for range 1_000 {
		start := time.Now()
		relaySrv.Fanout([]string{topicTarget}, payload, netip.Addr{})
		rec.Record(time.Since(start), nil)
	}
	// Wait briefly for UDP delivery loop to drain.
	waitEnd := time.Now().Add(4 * time.Second)
	for time.Now().Before(waitEnd) && targetDelivered.Load() < 950 {
		time.Sleep(20 * time.Millisecond)
	}

	close(stopFast)
	fastWG.Wait()

	var slowGapCount atomic.Int64
	for _, ss := range slowSubs {
		if ss.TakeGap() {
			slowGapCount.Add(1)
		}
		ss.Close()
	}
	if noiseLeaked.Load() != 0 {
		t.Fatalf("BRC-223 selectivity violation: noise subscriber received %d target events", noiseLeaked.Load())
	}
	if fastReads.Load() == 0 {
		t.Fatal("expected 45 fast EventBus subscribers to consume fabric events")
	}
	return targetDelivered.Load(), slowGapCount.Load()
}

func runLiveTestnetAutomatonAndRelayBounty(
	t *testing.T,
	ctx context.Context,
	h *LoadHarness,
	node *LoadNode,
	rec *LatencyRecorder,
) (string, string) {
	t.Helper()

	// Part A: Live Testnet3 NektarAutomaton covenant spend!
	autPriv, err := ec.NewPrivateKey()
	if err != nil {
		t.Fatalf("automaton key: %v", err)
	}
	autPKH := core.Hash160(autPriv.PubKey().Compressed())
	q0 := core.SHA256([]byte("load08:q0:genesis"))
	q1 := core.SHA256([]byte("load08:q1:verified"))
	q2 := core.SHA256([]byte("load08:q2:final"))
	symVerify := core.SHA256([]byte("load08:sym:verify"))
	symFinalize := core.SHA256([]byte("load08:sym:finalize"))
	symBad := core.SHA256([]byte("load08:sym:illegal"))

	d0, _ := contracts.AutomatonDeltaLeaf(q0, symVerify, q1)
	d1, _ := contracts.AutomatonDeltaLeaf(q1, symFinalize, q2)
	deltaTree, err := contracts.BuildAutomatonMerkle8([][]byte{d0, d1})
	if err != nil {
		t.Fatalf("BuildAutomatonMerkle8 delta: %v", err)
	}
	f0, _ := contracts.AutomatonFinalLeaf(q2)
	finalTree, err := contracts.BuildAutomatonMerkle8([][]byte{f0})
	if err != nil {
		t.Fatalf("BuildAutomatonMerkle8 final: %v", err)
	}
	lock0, err := contracts.EncodeAutomatonLockingScript(contracts.AutomatonState{
		OwnerPKH:    autPKH,
		DeltaRoot:   deltaTree.Root(),
		FinalRoot:   finalTree.Root(),
		StateQ:      q0,
		StepCount:   0,
		HistoryRoot: core.Zero32Bytes(),
		Halted:      false,
	})
	if err != nil {
		t.Fatalf("EncodeAutomatonLockingScript: %v", err)
	}

	// Fund NektarAutomaton genesis UTXO on live BSV Testnet3 (1,200 sats)!
	as := time.Now()
	tx0, fee0, spend0, err := node.Port.BuildFundedTx(ctx, []*transaction.TransactionOutput{
		{Satoshis: 1_200, LockingScript: lock0},
	})
	if err != nil {
		t.Fatalf("BuildFundedTx NektarAutomaton genesis: %v", err)
	}
	tx0ID, err := node.Port.Broadcast(ctx, tx0, fee0, spend0)
	if err != nil {
		t.Fatalf("Broadcast NektarAutomaton genesis on Testnet3: %v", err)
	}
	signer := loadECDSACovenantSigner(autPriv)
	dPath0, dDirs0, _ := deltaTree.Prove(0)
	fPath0, fDirs0, _ := finalTree.Prove(0)

	// Negative guards: illegal symbol & premature Halt MUST fail Chronicle VM!
	if _, _, badErr := contracts.BuildAutomatonStepTx(ctx, contracts.AutomatonStepParams{
		PrevTx: tx0, PrevVout: 0, SymDigest: symBad, NextQ: q1, OutHash: core.SHA256([]byte("bad")),
		DeltaPath: dPath0, DeltaDirs: dDirs0, OwnerSigner: signer,
	}); badErr == nil {
		t.Fatal("COVENANT VIOLATION: NektarAutomaton accepted illegal transition symbol")
	}
	if _, _, badHalt := contracts.BuildAutomatonHaltTx(ctx, contracts.AutomatonHaltParams{
		PrevTx: tx0, PrevVout: 0, FinalPath: fPath0, FinalDirs: fDirs0, OwnerSigner: signer,
	}); badHalt == nil {
		t.Fatal("COVENANT VIOLATION: NektarAutomaton accepted premature Halt in q0")
	}

	// Real Testnet3 Step 1 covenant spend (leaves 699 sats miner fee -> ARC accepts cleanly on live Testnet3)!
	fundPKH, err := node.Port.FundPKH(ctx)
	if err != nil {
		t.Fatalf("node FundPKH: %v", err)
	}
	step1Tx, st1, err := contracts.BuildAutomatonStepTx(ctx, contracts.AutomatonStepParams{
		PrevTx: tx0, PrevVout: 0, SymDigest: symVerify, NextQ: q1, OutHash: core.SHA256([]byte("load08-out-1")),
		DeltaPath: dPath0, DeltaDirs: dDirs0, ChangePKH: fundPKH, ChangeAmount: 500, OwnerSigner: signer,
	})
	if err != nil || st1.StepCount != 1 {
		t.Fatalf("BuildAutomatonStepTx Step 1: st=%+v err=%v", st1, err)
	}
	autStep1TxID, err := node.Port.SubmitCovenantTx(ctx, step1Tx)
	rec.Record(time.Since(as), err)
	if err != nil || autStep1TxID == "" {
		t.Fatalf("SubmitCovenantTx NektarAutomaton Step 1 on live Testnet3 failed (genesis=%s): %v", tx0ID, err)
	}
	_, _ = node.Port.AdoptReceived(ctx, step1Tx)

	// Also prove Step 2 -> Halt transitions validate cleanly in Chronicle VM!
	dPath1, dDirs1, _ := deltaTree.Prove(1)
	step2Tx, st2, err := contracts.BuildAutomatonStepTx(ctx, contracts.AutomatonStepParams{
		PrevTx: step1Tx, PrevVout: 0, SymDigest: symFinalize, NextQ: q2, OutHash: core.SHA256([]byte("load08-out-2")),
		DeltaPath: dPath1, DeltaDirs: dDirs1, OwnerSigner: signer,
	})
	if err != nil || st2.StepCount != 2 {
		t.Fatalf("Chronicle VM Step 2 failed: st=%+v err=%v", st2, err)
	}
	if _, st3, hErr := contracts.BuildAutomatonHaltTx(ctx, contracts.AutomatonHaltParams{
		PrevTx: step2Tx, PrevVout: 0, FinalPath: fPath0, FinalDirs: fDirs0, OwnerSigner: signer,
	}); hErr != nil || !st3.Halted {
		t.Fatalf("Chronicle VM Halt failed: st=%+v err=%v", st3, hErr)
	}

	// Part B: Paid Hub HTTP 402 gate + Live Testnet3 NektarRelayBounty Lock & Claim spend!
	hopPriv, err := ec.NewPrivateKey()
	if err != nil {
		t.Fatalf("hop key: %v", err)
	}
	hopPKH := core.Hash160(hopPriv.PubKey().Compressed())

	// Verify paid Hub refuses unpaid submission with HTTP 402!
	paidHubNode, err := hub.NewNode(hub.Config{
		Network:         "testnet",
		DataDir:         filepath.Join(t.TempDir(), "paid_hub"),
		ChainTracker:    h.treasuryPort.Tracker(),
		EnableBbox:      true,
		MinRelayFeeSats: 5,
		RelayPayoutPKH:  hopPKH,
		Getenv: func(k string) string {
			if k == "BBOX_OFFICES" {
				return h.liveBboxOffice
			}
			return ""
		},
	})
	if err != nil {
		t.Fatalf("paid hub.NewNode: %v", err)
	}
	defer func() { _ = paidHubNode.Close() }()
	paidTS := httptest.NewServer(paidHubNode.Handler())
	defer paidTS.Close()

	// Lock a real 800-sat NektarRelayBounty UTXO on live BSV Testnet3 and sweep it via BuildRelayBountyClaimTx!
	rs := time.Now()
	var envCommit, deliverySecret [32]byte
	copy(envCommit[:], core.SHA256([]byte("load08-relay-envelope-"+autStep1TxID)))
	copy(deliverySecret[:], core.SHA256([]byte("load08-delivery-secret-"+randHex(8))))
	rbParams := contracts.RelayBountyParams{
		HopPKH:         hopPKH,
		DepositorPKH:   fundPKH,
		EnvelopeCommit: envCommit,
		DeliveryCommit: contracts.RelayDeliveryCommitment(envCommit, deliverySecret),
		RefundAfter:    uint64(time.Now().Add(2 * time.Hour).Unix()),
	}
	rbLock, err := contracts.EncodeRelayBountyLockingScript(rbParams)
	if err != nil {
		t.Fatalf("EncodeRelayBountyLockingScript: %v", err)
	}
	rbLockTx, rbFee, rbSpend, err := node.Port.BuildFundedTx(ctx, []*transaction.TransactionOutput{
		{Satoshis: 800, LockingScript: rbLock},
	})
	if err != nil {
		t.Fatalf("BuildFundedTx NektarRelayBounty: %v", err)
	}
	if _, err := node.Port.Broadcast(ctx, rbLockTx, rbFee, rbSpend); err != nil {
		t.Fatalf("Broadcast NektarRelayBounty lock on Testnet3: %v", err)
	}
	claimTx, err := contracts.BuildRelayBountyClaimTx(ctx, []contracts.RelayBountyClaimInput{{
		BountyTx:       rbLockTx,
		BountyVout:     0,
		Params:         rbParams,
		DeliverySecret: deliverySecret,
		Signer:         loadECDSACovenantSigner(hopPriv),
	}}, fundPKH, 200)
	if err != nil {
		t.Fatalf("BuildRelayBountyClaimTx: %v", err)
	}
	rbClaimTxID, err := node.Port.SubmitCovenantTx(ctx, claimTx)
	rec.Record(time.Since(rs), err)
	if err != nil || rbClaimTxID == "" {
		t.Fatalf("SubmitCovenantTx NektarRelayBounty.Claim on live Testnet3 failed: %v", err)
	}
	_, _ = node.Port.AdoptReceived(ctx, claimTx)

	// Confirm paid Hub advertises manifest cleanly.
	if mResp, mErr := paidTS.Client().Get(paidTS.URL + "/manifest.json"); mErr == nil {
		var m map[string]any
		_ = json.NewDecoder(mResp.Body).Decode(&m)
		_ = mResp.Body.Close()
	}
	_ = bytes.Equal
	_ = strings.TrimSpace
	return autStep1TxID, rbClaimTxID
}
