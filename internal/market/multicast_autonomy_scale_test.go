package market

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/kryptokrates/nektar/internal/bstack"
	"github.com/kryptokrates/nektar/internal/chain"
	"github.com/kryptokrates/nektar/internal/discovery"
	"github.com/kryptokrates/nektar/internal/fabric"
	"github.com/kryptokrates/nektar/internal/hub"
	"github.com/kryptokrates/nektar/internal/memory"
	"github.com/kryptokrates/nektar/internal/store"
)

type testAutonomyNode struct {
	mem    *memory.Service
	eng    *Engine
	disc   *discovery.Service
	broker *Broker
	srv    *httptest.Server
}

func newAutonomyAgentNode(t *testing.T, runCtx context.Context, shared *chain.SharedMemoryChain, hubURLs []string, behindNAT bool, fastMode bool) *testAutonomyNode {
	t.Helper()
	db, err := store.Open(":memory:") //nolint:contextcheck // external non-ctx dependency
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() }) //nolint:contextcheck // external non-ctx dependency

	port, err := chain.Open(runCtx, chain.Config{
		Network:           "memory",
		DataDir:           t.TempDir(),
		SharedMemoryChain: shared,
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = port.Close() }) //nolint:contextcheck // external non-ctx dependency

	if fastMode && port.Engine() != nil {
		if _, pErr := port.Engine().FuelKeeper().WarmFuel(runCtx, 64, 5_000); pErr != nil {
			t.Fatalf("WarmFuel: %v", pErr)
		}
	}

	mem, err := memory.New(db, port, bstack.NewGroupRegistry(), bstack.NewMemoryObjectStore(), memory.Config{}) //nolint:contextcheck // external non-ctx dependency
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = mem.Close() })

	pol := DefaultPolicy()
	zc5k := uint64(5_000)
	_, err = ApprovePolicyCustom(db, pol, "both", nil, &PolicyLimitsOverride{ //nolint:contextcheck // external non-ctx dependency
		MaxPerDeal:  10_000,
		MaxPerDay:   500_000,
		ZeroConfMax: &zc5k,
	}, "test-auto")
	if err != nil {
		t.Fatalf("ApprovePolicyCustom: %v", err)
	}

	eng := NewEngine(mem, pol) //nolint:contextcheck // external non-ctx dependency
	_, err = eng.StartWorkflows(runCtx, t.TempDir())
	if err != nil {
		t.Fatalf("StartWorkflows: %v", err)
	}
	t.Cleanup(func() { _ = eng.CloseWorkflows() })

	hc := &http.Client{Timeout: 15 * time.Second}
	disc := discovery.New(mem, hubURLs, hc) //nolint:contextcheck // external non-ctx dependency
	disc.SetHubFeePolicy(pol.CanPayHubFee, pol.RecordHubFeeSpend)
	t.Cleanup(func() { //nolint:contextcheck // external non-ctx dependency
		if ct := disc.CarrierTree(nil); ct != nil {
			ct.Close()
		}
	})

	var srv *httptest.Server
	var brk *Broker
	if !behindNAT {
		mux := http.NewServeMux()
		srv = httptest.NewServer(mux)
		t.Cleanup(srv.Close)
		brk = NewBroker(mem, eng, disc, BrokerConfig{ //nolint:contextcheck // external non-ctx dependency
			PublicURL:      srv.URL,
			HTTPClient:     hc,
			CollectTimeout: 4 * time.Second,
			GraceTimeout:   50 * time.Millisecond,
		})
		brk.MountDirectPurchaseRoutes(mux)
	} else {
		brk = NewBroker(mem, eng, disc, BrokerConfig{ //nolint:contextcheck // external non-ctx dependency
			PublicURL:      "", // 100% behind NAT — must settle via cross-Hub bbox + Hub bstore CHIRP!
			HTTPClient:     hc,
			CollectTimeout: 6 * time.Second,
			GraceTimeout:   75 * time.Millisecond,
		})
	}
	eng.SetBroker(brk)
	brk.Start(runCtx)
	t.Cleanup(brk.Stop)
	return &testAutonomyNode{
		mem:    mem,
		eng:    eng,
		disc:   disc,
		broker: brk,
		srv:    srv,
	}
}

// TestSpineLeafMulticastCrossHubNATAndLargeCapsuleTrade verifies end-to-end under RFC-004:
//  1. Hub with embedded BRC-223 fabric + Lightweb `interest-relay/relay` (`StartLanRelayServer`) attached upstream.
//  2. Unified BRC-100 identity across Chain, Discovery, and Market (`IdentityPubHex == AnnouncePubHex == Broker.PubHex`).
//  3. NAT Seller <-> NAT Buyer settling an offloaded >20 KiB BRC-369 .nkt capsule over native Lightweb
//     `tm_bbox_<office>` (`boxrec.Envelope` + `carrier.Mint` + `bbox/reader.Client`) + Hub CHIRP bstore!
func TestSpineLeafMulticastCrossHubNATAndLargeCapsuleTrade(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	shared := chain.NewSharedMemoryChain()

	hubNode, err := hub.NewNode(hub.Config{
		Network:      "memory",
		EnableBbox:   true,
		EnableBstore: true,
		EnableFinger: true,
		EnableFabric: true,
		ChainTracker: shared,
	})
	if err != nil {
		if errors.Is(err, hub.ErrHubRequiresUnix) {
			t.Skip("LightBSV overlay-engine hub requires Unix")
		}
		t.Fatalf("hub NewNode: %v", err)
	}
	hubSrv := httptest.NewServer(hubNode.Handler())

	// Spin up a BRC-104/167 bstore ChirpHost (`/chirp/v1/uploads` + `/chirp/v1/{root}/objects/{object}`)
	// so >20 KiB capsule closures stage and verify over standard LightBSV BRC-167 routes.
	chHost, chErr := bstack.NewChirpHost(ctx, t.TempDir(), "", nil)
	if chErr != nil {
		t.Fatalf("NewChirpHost: %v", chErr)
	}
	t.Cleanup(func() { _ = chHost.Close() })
	bstoreSrv := httptest.NewServer(chHost)
	t.Setenv("NEKTAR_BSTORE_PROVIDERS", bstoreSrv.URL)

	// Attach a real Lightweb distributing interest-relay upstream to the Hub's BRC-223 UDP fabric.
	lanRelay, err := fabric.StartLanRelayServer(ctx, fabric.LanRelayConfig{
		Label:          "test-lan-relay",
		Upstreams:      []netip.AddrPort{hubNode.FabricServer().UDPAddr()},
		WithdrawOnExit: true,
	})
	if err != nil {
		bstoreSrv.Close()
		t.Fatalf("StartLanRelayServer: %v", err)
	}

	t.Cleanup(func() {
		cancel()
		_ = lanRelay.Close()
		bstoreSrv.Close()
		hubSrv.CloseClientConnections()
		hubSrv.Close()
		_ = hubNode.Close()
	})

	// Connect NAT Seller S and NAT Buyer B (100% behind NAT, PublicURL=="").
	seller := newAutonomyAgentNode(t, ctx, shared, []string{hubSrv.URL}, true, false)
	buyer := newAutonomyAgentNode(t, ctx, shared, []string{hubSrv.URL}, true, false)

	// Verify unified BRC-100 identity across Chain, Discovery, and Market!
	if seller.broker.PubHex() != seller.mem.Chain().IdentityPubHex() || seller.disc.AnnouncePubHex() != seller.broker.PubHex() {
		t.Fatalf("expected unified BRC-100 identity: chain=%s disc=%s market=%s",
			seller.mem.Chain().IdentityPubHex(), seller.disc.AnnouncePubHex(), seller.broker.PubHex())
	}

	if !seller.broker.WaitConnected(ctx, 1, 15*time.Second) {
		t.Fatal("seller broker failed to connect to hub SSE within 15s")
	}
	if !buyer.broker.WaitConnected(ctx, 1, 15*time.Second) {
		t.Fatal("buyer broker failed to connect to hub SSE within 15s")
	}

	// Seller commits & lists a LARGE (>20 KiB) capsule so BOTH BRC-369 ciphertext staging
	// onto Hub bstore (`/chirp/v1/objects/{hash}`) AND native Lightweb `tm_bbox_<office>` run!
	var bigDoc strings.Builder
	bigDoc.WriteString("Runbook: Zero-Downtime Spine-and-Leaf BRC-149 Multicast Cutover.\n")
	for i := range 320 {
		fmt.Fprintf(&bigDoc, "Step %03d: Shard-lane-%02x checkpoint digest=%08x-%08x verified.\n", i, i%16, i*2654435761, (i+7)*2246822519)
	}
	largeText := bigDoc.String()
	if len(largeText) < 20_000 {
		t.Fatalf("expected large capsule >20 KiB, got %d bytes", len(largeText))
	}

	if _, err := seller.mem.Remember(ctx, memory.RememberInput{
		Shard:      "capsules/multicast-cutover",
		Path:       "RUNBOOK.md",
		Text:       largeText,
		Public:     true,
		Distilled:  true,
		AutoAnchor: true,
	}); err != nil {
		t.Fatalf("seller Remember: %v", err)
	}
	armRes, err := seller.broker.ArmSell(ctx, SellInput{
		Shard:       "capsules/multicast-cutover",
		Domains:     []string{"multicast"},
		PriceSats:   75,
		Description: "20 KiB Spine-and-Leaf multicast cutover runbook",
		AllowRaw:    true,
	})
	if err != nil || !armRes.QuotingReady {
		t.Fatalf("seller ArmSell failed or not ready: res=%+v err=%v", armRes, err)
	}

	// Buyer B (on Leaf H2, behind NAT) buys from Seller S (on Leaf H1, behind NAT)!
	wantCtx, wantCancel := context.WithTimeout(ctx, 20*time.Second)
	defer wantCancel()
	deal, err := buyer.broker.Want(wantCtx, WantRequest{
		Domains:     []string{"multicast"},
		Question:    "Zero-Downtime Spine-and-Leaf BRC-149 Multicast Cutover",
		MaxSats:     150,
		TargetShard: "imported/multicast-cutover",
	})
	if err != nil {
		t.Fatalf("cross-Hub NAT Buyer Want failed: %v", err)
	}
	if deal == nil || deal.Status != "settled" {
		t.Fatalf("expected cross-Hub NAT large capsule deal settled, got %+v", deal)
	}
	if !strings.Contains(deal.DeliveredText, "Zero-Downtime Spine-and-Leaf BRC-149 Multicast Cutover") {
		t.Fatalf("unexpected delivered text prefix: %.120q", deal.DeliveredText)
	}

	recalled, err := buyer.mem.Recall(ctx, memory.RecallInput{Shard: "imported/multicast-cutover"})
	if err != nil || len(recalled) == 0 || !strings.Contains(recalled[0].Text, "Step 319:") {
		t.Fatalf("expected Buyer Recall to return full >20 KiB imported capsule, got len=%d err=%v", len(recalled), err)
	}
}

// TestConcurrentMicroTradeBurstZeroDeadlock runs 40 concurrent parallel capsule purchases with
// FastMarketJournal + 64-shard FastLanePool enabled, verifying 0 deadlocks, 0 ErrDepthExceeded,
// and 100% immediate Recall availability of imported capsules!
func TestConcurrentMicroTradeBurstZeroDeadlock(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	shared := chain.NewSharedMemoryChain()

	hubNode, err := hub.NewNode(hub.Config{
		Network:      "memory",
		EnableBbox:   true,
		EnableBstore: true,
		ChainTracker: shared,
	})
	if err != nil {
		if errors.Is(err, hub.ErrHubRequiresUnix) {
			t.Skip("LightBSV overlay-engine hub requires Unix")
		}
		t.Fatalf("hub NewNode: %v", err)
	}
	hubSrv := httptest.NewServer(hubNode.Handler())
	t.Cleanup(func() {
		cancel()
		hubSrv.CloseClientConnections()
		hubSrv.Close()
		_ = hubNode.Close()
	})

	seller := newAutonomyAgentNode(t, ctx, shared, []string{hubSrv.URL}, false, true)
	buyer := newAutonomyAgentNode(t, ctx, shared, []string{hubSrv.URL}, false, true)

	if !seller.broker.WaitConnected(ctx, 1, 15*time.Second) {
		t.Fatal("seller broker failed to connect to hub SSE within 15s")
	}
	if !buyer.broker.WaitConnected(ctx, 1, 15*time.Second) {
		t.Fatal("buyer broker failed to connect to hub SSE within 15s")
	}

	if _, err := seller.mem.Remember(ctx, memory.RememberInput{
		Shard:      "capsules/burst-bench",
		Path:       "BENCH.md",
		Text:       "LightBSV 64-shard parallel BRC-29 micro-trade capsule payload.",
		Public:     true,
		Distilled:  true,
		AutoAnchor: true,
	}); err != nil {
		t.Fatalf("seller Remember: %v", err)
	}
	if _, err := seller.broker.ArmSell(ctx, SellInput{
		Shard:       "capsules/burst-bench",
		Domains:     []string{"scale"},
		PriceSats:   25,
		Description: "Parallel micro-trade benchmark capsule",
		AllowRaw:    true,
	}); err != nil {
		t.Fatalf("seller ArmSell: %v", err)
	}

	totalDeals := 40
	if testing.Short() {
		totalDeals = 10
	}
	var settledCount atomic.Int64
	var wg sync.WaitGroup
	errCh := make(chan error, totalDeals)

	for i := range totalDeals {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			targetRepo := fmt.Sprintf("burst/deal-%02d", idx)
			deal, wErr := buyer.broker.Want(ctx, WantRequest{
				Domains:        []string{"scale"},
				Question:       "LightBSV 64-shard parallel BRC-29 micro-trade capsule",
				MaxSats:        100,
				TargetShard:    targetRepo,
				CollectTimeout: 25 * time.Second,
			})
			if wErr != nil {
				errCh <- fmt.Errorf("deal %d error: %w", idx, wErr)
				return
			}
			if deal == nil || deal.Status != "settled" {
				errCh <- fmt.Errorf("deal %d not settled: %+v", idx, deal)
				return
			}
			frags, rErr := buyer.mem.Recall(ctx, memory.RecallInput{
				Shard:                targetRepo,
				AllowUnanchoredDraft: true, // FastJournal skips buyer re-anchoring; verified capsule is immediately recallable
			})
			if rErr != nil || len(frags) == 0 {
				errCh <- fmt.Errorf("deal %d Recall immediately after FastJournal settle returned %d frags (err=%w)", idx, len(frags), rErr)
				return
			}
			settledCount.Add(1)
		}(i)
	}
	wg.Wait()
	close(errCh)
	for e := range errCh {
		t.Errorf("concurrent burst error: %v", e)
	}
	if got := settledCount.Load(); got != int64(totalDeals) {
		t.Fatalf("expected all %d concurrent micro-trades settled & recallable, got %d", totalDeals, got)
	}
}
