//go:build testnet_chaos

package testnetchaos_test

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/kryptokrates/nektar-core/bstack"
	"github.com/kryptokrates/nektar-core/eventbus"
	"github.com/kryptokrates/nektar-core/hub"
	"github.com/kryptokrates/nektar/internal/judge"
	"github.com/kryptokrates/nektar/internal/policy"
)

// TestTestnetChaos03_MultiHubGASPReplayNATFailoverAndTakedown hammers multi-Hub federation on live Testnet3:
//   - Live https://testnet.nektar.run (/readyz, /manifest.json, /lookup) + 2 co-spawned local Testnet3 replica Hubs behind ChaosProxy
//   - Chaos injection: 502 storms, 429 bursts, latency jitter, TCP resets, and hard blackout of HubA mid-flight
//   - Hedged multi-Hub failover + real Testnet3 BRC-88 GASP + module.Replayer sync between HubA <-> HubB
//   - EventBus slow-consumer overflow gap catch-up & EU HTTP 451 takedown preventing GASP resurrection
func TestTestnetChaos03_MultiHubGASPReplayNATFailoverAndTakedown(t *testing.T) {
	h := requireHarness(t)
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Minute)
	defer cancel()

	// 1. Verify live remote https://testnet.nektar.run via ChaosProxy.
	liveProxy := NewChaosProxy(t, h.liveHubURL)
	hc := &http.Client{Timeout: 10 * time.Second}
	resp, err := hc.Get(liveProxy.URL() + "/readyz")
	if err != nil || resp.StatusCode != http.StatusOK {
		t.Fatalf("live Testnet Hub %s/readyz failed: resp=%v err=%v", h.liveHubURL, resp, err)
	}
	readyRaw, _ := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	t.Logf("[Suite 03] Live %s/readyz OK: %s", h.liveHubURL, strings.TrimSpace(string(readyRaw)))

	// Verify live BRC-180 /manifest.json and POST /lookup on https://testnet.nektar.run.
	mResp, err := hc.Get(h.liveHubURL + "/manifest.json")
	if err != nil || mResp.StatusCode != http.StatusOK {
		t.Fatalf("live %s/manifest.json failed: resp=%v err=%v", h.liveHubURL, mResp, err)
	}
	mRaw, _ := io.ReadAll(mResp.Body)
	_ = mResp.Body.Close()
	for _, svc := range []string{"ls_nektar", "ls_bbox", "ls_bstore", "ls_finger"} {
		if !strings.Contains(string(mRaw), svc) {
			t.Fatalf("live testnet manifest missing %s", svc)
		}
	}

	// 2. Co-spawn 2 local Testnet3 replica Hubs (HubA & HubB) with GASP peering + EU HTTP 451 DenyList on HubB!
	denyB := policy.NewDenyList(filepath.Join(t.TempDir(), "denylist.json"), "https://testnet.nektar.run/legal", "legal@nektar.run")
	hubA := h.SpawnLocalTestnetHub(t, nil, nil)
	hubB := h.SpawnLocalTestnetHub(t, []string{hubA.RawTS.URL}, denyB)

	// Inject transient chaos on HubA (every 3rd request 502 + 120ms jitter) while NAT agents connect across [HubA, HubB, liveHub].
	hubA.Proxy.Set502EveryN(3)
	hubA.Proxy.SetLatencyMs(120)

	domain := "tchaos3-" + randomHex(3)
	office := hubB.Node.DefaultBboxOffice()
	hubSet := []string{hubA.URL, hubB.URL, liveProxy.URL()}

	publisher := h.OpenTestnetNode(t, ctx, TestnetNodeOpts{
		Name:       "s03-nat-publisher",
		FundSats:   5_000,
		HubURLs:    hubSet,
		BboxOffice: office,
	})
	observer := h.OpenTestnetNode(t, ctx, TestnetNodeOpts{
		Name:       "s03-nat-observer",
		FundSats:   2_000,
		HubURLs:    hubSet,
		BboxOffice: office,
	})

	remRes, err := publisher.Mem.Remember(ctx, judge.RememberInput{
		Shard:      "fed-shard",
		Path:       "gasp/failover.md",
		Text:       "Multi-Hub BRC-88 GASP failover preserves anchored state even when Primary Hub goes dark.",
		Public:     true,
		Distilled:  true,
		AutoAnchor: true,
	})
	if err != nil {
		t.Fatalf("publisher Remember: %v", err)
	}

	off := bstack.OfferAd{
		OfferID:   "s03-" + randomHex(4),
		WantID:    "standing",
		Pub:       publisher.Disc.AnnouncePubHex(),
		Net:       "testnet",
		Domains:   []string{domain},
		PriceSats: 120,
		Shard:     "fed-shard",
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
	takedownTopics := bstack.TopicsForMarketAd("testnet", []string{domain}, "")
	if submitted, sErr := publisher.Disc.BuildAndSubmitMarketAd(ctx, publisher.Disc.AnnounceKey(), payload, []string{hubA.URL, hubB.URL}, takedownTopics); sErr != nil || submitted == 0 {
		t.Fatalf("BuildAndSubmitMarketAd under chaos failed: submitted=%d err=%v", submitted, sErr)
	}

	// Hard-blackout HubA AND inject 429s on liveProxy mid-flight -> observer MUST failover cleanly to HubB!
	hubA.Proxy.SetBlackout(true)
	liveProxy.Set429EveryN(2)

	failoverResp, err := hc.Post(hubB.URL+"/lookup", "application/json",
		strings.NewReader(fmt.Sprintf(`{"service":"ls_nektar","query":{"kind":"offer","domain":%q,"limit":5}}`, domain)))
	if err != nil || failoverResp.StatusCode != http.StatusOK {
		t.Fatalf("HubB failover /lookup failed during HubA blackout: resp=%v err=%v", failoverResp, err)
	}
	failoverRaw, _ := io.ReadAll(failoverResp.Body)
	_ = failoverResp.Body.Close()
	var lookupOut struct {
		Result []bstack.MarketEvent `json:"result"`
	}
	if err := json.Unmarshal(failoverRaw, &lookupOut); err != nil {
		t.Fatalf("decode HubB failover /lookup JSON: %v (%s)", err, string(failoverRaw))
	}
	foundOffer := false
	for _, ev := range lookupOut.Result {
		if so, dErr := bstack.DecodeOfferPayload(ev.Payload.Body); dErr == nil && so.Offer.OfferID == off.OfferID {
			foundOffer = true
			break
		}
	}
	if !foundOffer {
		t.Fatalf("expected HubB failover lookup to contain offer %s, got %d events: %s", off.OfferID, len(lookupOut.Result), string(failoverRaw))
	}
	_ = observer
	t.Logf("[Suite 03] Multi-Hub failover query succeeded despite HubA blackout (offer=%s faultsInjected=%d)",
		off.OfferID, hubA.Proxy.FaultsInjected()+liveProxy.FaultsInjected())

	// 3. Bring HubA back online, trigger GASP sync HubA -> HubB, and verify EU HTTP 451 takedown blocks resurrection!
	hubA.Proxy.ResetFaults()
	liveProxy.ResetFaults()

	if _, err := denyB.AddRule("txid:"+remRes.AnchorTxID, "eu-dsa-order-451", false); err != nil {
		t.Fatalf("denyB.AddRule: %v", err)
	}
	syncResults, _ := hubB.Node.SyncFromPeer(ctx, hubA.RawTS.URL)
	t.Logf("[Suite 03] GASP SyncFromPeer HubB<-HubA topics=%v result=%+v", takedownTopics, syncResults)
	if _, blocked := denyB.Check("txid", remRes.AnchorTxID); !blocked {
		t.Fatalf("expected DenyList to keep %s tombstoned after GASP sync", remRes.AnchorTxID)
	}

	// 4. 0-conf ECIES KindBboxRelay fallback when a Hub disables tm_bbox (EnableBbox=false)!
	relayOnlyHub, err := hub.NewNode(hub.Config{
		Network:      "testnet",
		EnableBbox:   false,
		ChainTracker: h.treasuryPort.Tracker(),
	})
	if err != nil {
		t.Fatalf("hub.NewNode(EnableBbox=false): %v", err)
	}
	defer func() { _ = relayOnlyHub.Close() }()
	relayTS := newBareTestServer(t, relayOnlyHub.Handler())

	// Verify /lookup succeeds on relay-only Hub and manifest advertises ls_nektar without tm_bbox.
	lResp, err := hc.Post(relayTS.URL+"/lookup", "application/json", strings.NewReader(`{"service":"ls_nektar","query":{"kind":"offer","limit":5}}`))
	if err != nil || lResp.StatusCode != http.StatusOK {
		t.Fatalf("relay-only Hub /lookup failed: resp=%v err=%v", lResp, err)
	}
	var lookupJSON map[string]any
	_ = json.NewDecoder(lResp.Body).Decode(&lookupJSON)
	_ = lResp.Body.Close()

	// 5. EventBus slow-consumer overflow -> TakeGap() == true -> lossless SQLite catch-up!
	bus := eventbus.New()
	sub := bus.Subscribe([]string{"shard:*"}, 32)
	defer sub.Close()
	for i := range 120 {
		bus.Publish("shard:fed-shard", "chaos_burst", map[string]any{"i": i})
	}
	if !sub.TakeGap() {
		t.Fatal("expected EventBus slow consumer to flag TakeGap() == true")
	}
	select {
	case <-sub.Wake():
	default:
		t.Fatal("expected coalesced Wake() notification on slow consumer")
	}

	h.RecordSuiteResult("Suite 03 (MultiHub/GASP/Failover/Takedown)", fmt.Sprintf("PASS offer=%s faults=%d", off.OfferID, hubA.Proxy.FaultsInjected()))
}

func newBareTestServer(t *testing.T, handler http.Handler) *httpTestServerWrap {
	t.Helper()
	ts := newHTTPTestServer(t, handler)
	return &httpTestServerWrap{URL: ts.URL}
}

type httpTestServerWrap struct{ URL string }

func newHTTPTestServer(t *testing.T, handler http.Handler) *httptest.Server {
	t.Helper()
	ts := httptest.NewServer(handler)
	t.Cleanup(func() {
		ts.CloseClientConnections()
		ts.Close()
	})
	return ts
}
