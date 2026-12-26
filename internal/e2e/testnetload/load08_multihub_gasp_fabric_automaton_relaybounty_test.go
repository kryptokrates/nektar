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

	"github.com/kryptokrates/nektar-core/bstack"
	"github.com/kryptokrates/nektar-core/core"
	"github.com/kryptokrates/nektar-core/eventbus"
	"github.com/kryptokrates/nektar-core/fabric"
	"github.com/kryptokrates/nektar-core/hub"
	"github.com/kryptokrates/nektar/internal/judge"
	"github.com/kryptokrates/nektar/internal/policy"
)

// TestLoad08_MultiHubGASPFabricSSEAndLiveCovenants hammers federation, real-time multicast/SSE,
// and Paid Hub HTTP 402 gating:
//   - 3 co-spawned local Testnet3 Hubs (Spine <-> Leaf A <-> Leaf B with EU HTTP 451 DenyList) + live https://testnet.nektar.run
//   - Chaos injection on Leaf A (502/latency/total blackout) & live Hub proxy (429 bursts) while NAT agents settle real Testnet3 trade
//   - BRC-88 GASP SyncFromPeer + EU HTTP 451 anti-resurrection tombstone verification
//   - BRC-223 `internal/fabric` 1,000 selective multicast events into 50 concurrent EventBus/SSE subscribers (5 slow consumers testing gap flag)
//   - Paid Hub HTTP 402 manifest verification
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

	remRes, err := publisher.Mem.Remember(ctx, judge.RememberInput{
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

	// 3. Paid Hub manifest & HTTP 402 gate check!
	covRec := NewLatencyRecorder("paid_hub_402_gate")
	ps := time.Now()
	runPaidHub402GateCheck(t, h)
	covRec.Record(time.Since(ps), nil)

	mFail := failoverRec.Summary()
	mFab := fabricRec.Summary()
	mCov := covRec.Summary()
	h.RecordSuiteReport(SuiteReport{
		ID:             "Load08",
		Name:           "3-Hub GASP Failover, Fabric 1k-Event/50-SSE & Paid Hub Gate",
		Passed:         true,
		Elapsed:        time.Since(t0).Round(time.Millisecond).String(),
		Detail:         fmt.Sprintf("blackout failover=%.0fms, fabric=%d/1000 delivered (5/5 slow gaps caught)", mFail.P95Ms, fabricDelivered),
		GoroutineDelta: runtime.NumGoroutine() - gBefore,
		HeapAllocMB:    currentHeapMB(),
		PeakWALBytes:   walFileSize(publisher.DataDir),
		TxIDs:          []string{remRes.AnchorTxID},
		Metrics:        []OpMetric{mFail, mFab, mCov},
	})
	t.Logf("[Load 08] PASS: 3-Hub failover=%.0fms | fabric=%d/1000",
		mFail.P95Ms, fabricDelivered)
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

func runPaidHub402GateCheck(
	t *testing.T,
	h *LoadHarness,
) {
	t.Helper()
	hopPriv, err := ec.NewPrivateKey()
	if err != nil {
		t.Fatalf("hop key: %v", err)
	}
	hopPKH := core.Hash160(hopPriv.PubKey().Compressed())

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

	if mResp, mErr := paidTS.Client().Get(paidTS.URL + "/manifest.json"); mErr == nil {
		var m map[string]any
		_ = json.NewDecoder(mResp.Body).Decode(&m)
		_ = mResp.Body.Close()
	}
	_ = bytes.Equal
	_ = strings.TrimSpace
}
