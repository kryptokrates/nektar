package server

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/kryptokrates/nektar/internal/autonomy"
	"github.com/kryptokrates/nektar/internal/bstack"
	"github.com/kryptokrates/nektar/internal/chain"
	"github.com/kryptokrates/nektar/internal/discovery"
	"github.com/kryptokrates/nektar/internal/market"
	"github.com/kryptokrates/nektar/internal/memory"
	"github.com/kryptokrates/nektar/internal/store"
)

func TestPerQuery402BuyerRecallFallbackAndFailClosedSafety(t *testing.T) {
	ctx := context.Background()
	sharedChain := chain.NewSharedMemoryChain()

	openTestApp := func(t *testing.T) (*App, *market.Broker, *discovery.Service, func()) {
		t.Helper()
		db, err := store.Open(":memory:") //nolint:contextcheck // test fixture setup
		if err != nil {
			t.Fatalf("store.Open: %v", err)
		}
		port, err := chain.Open(ctx, chain.Config{
			Network:           "memory",
			DataDir:           t.TempDir(),
			SharedMemoryChain: sharedChain,
		})
		if err != nil {
			_ = db.Close() //nolint:contextcheck // test fixture setup
			t.Fatalf("chain.Open: %v", err)
		}
		mem, err := memory.New(db, port, nil, nil, memory.Config{}) //nolint:contextcheck // test fixture setup
		if err != nil {
			_ = port.Close() //nolint:contextcheck // test fixture setup
			_ = db.Close()   //nolint:contextcheck // test fixture setup
			t.Fatalf("memory.New: %v", err)
		}
		mkt := market.NewEngine(mem, market.DefaultPolicy()) //nolint:contextcheck // test fixture setup
		disc := discovery.New(mem, nil, nil)                 //nolint:contextcheck // test fixture setup
		wd := autonomy.NewWatchdog(autonomy.Config{Network: "memory", PeerConsecutiveFailures: 2})
		broker := market.NewBroker(mem, mkt, disc, market.BrokerConfig{Watchdog: wd})                           //nolint:contextcheck // test fixture setup
		app, err := NewApp(mem, mkt, Config{Discovery: disc, Broker: broker, Watchdog: wd, EnableMarket: true}) //nolint:contextcheck // test fixture setup
		if err != nil {
			broker.Stop()    //nolint:contextcheck // test fixture setup
			_ = port.Close() //nolint:contextcheck // test fixture setup
			_ = db.Close()   //nolint:contextcheck // test fixture setup
			t.Fatalf("NewApp: %v", err)
		}
		return app, broker, disc, func() { //nolint:contextcheck // test fixture cleanup
			app.Close()
			broker.Stop()
			_ = port.Close()
			_ = db.Close()
		}
	}

	// 1. Setup Seller with an anchored, distilled fact and an active per_query listing (15 sats).
	sellerApp, sellerBroker, _, closeSeller := openTestApp(t)
	defer closeSeller()
	if _, err := sellerApp.mem.Remember(ctx, memory.RememberInput{
		Shard:      "market-ops",
		Text:       "Kubernetes kubelet eviction hard threshold is memory.available<100Mi on production nodes",
		Distilled:  true,
		AutoAnchor: true,
	}); err != nil {
		t.Fatalf("seller Remember: %v", err)
	}
	if err := sellerApp.mem.DB().SaveSellListing(store.SellListing{
		Shard:          "market-ops",
		Domains:        []string{"ops"},
		PriceSats:      100,
		QueryPriceSats: 15,
		UsageRights:    "inference_only",
		AllowRaw:       true,
		Active:         true,
	}); err != nil {
		t.Fatalf("seller UpsertSellListing: %v", err)
	}
	sellerTS := httptest.NewServer(sellerApp.Handler())
	defer sellerTS.Close()

	// 2. Setup Buyer with empty local memory + Seller discovered in peer directory.
	buyerApp, buyerBroker, buyerDisc, closeBuyer := openTestApp(t)
	defer closeBuyer()
	if _, err := market.ApprovePolicyCustom(buyerApp.mem.DB(), buyerApp.mkt.Policy(), "buyer", []string{"ops"}, nil, "test"); err != nil {
		t.Fatalf("buyer ApprovePolicyCustom: %v", err)
	}
	buyerDisc.UpsertPeer(discovery.PeerInfo{
		Pub:         sellerBroker.PubHex(),
		PublicURL:   sellerTS.URL,
		SellDomains: []string{"ops"},
		Exp:         time.Now().Add(time.Hour).UnixMilli(),
		Packs: []bstack.PackRef{{
			Shard:          "market-ops",
			Domains:        []string{"ops"},
			PricingMode:    "per_query",
			EnabledModes:   []string{"per_query"},
			QueryPriceSats: 15,
			QueryEndpoint:  sellerTS.URL + "/v1/market/query",
		}},
	})

	// 3. ExecRecall stays purely local (no silent autonomous spend): 0 hits, 0 sats spent!
	resOff, err := buyerApp.Toolbox().ExecRecall(ctx, memory.RecallInput{
		Shard: "ops",
		Query: "kubelet eviction hard threshold",
	})
	if err != nil {
		t.Fatalf("ExecRecall local: %v", err)
	}
	if resOff["count"].(int) != 0 {
		t.Fatalf("expected 0 hits on empty local memory, got %v", resOff["count"])
	}

	// 4. Explicit manual QueryPeer402 pays 15 sats, SPV-verifies, and returns verified hits.
	qRes, err := buyerBroker.QueryPeer402(ctx, market.PeerQueryRequest{
		QueryEndpoint: sellerTS.URL + "/v1/market/query",
		SellerPub:     sellerBroker.PubHex(),
		Shard:         "market-ops",
		Query:         "kubelet eviction hard threshold",
		Domains:       []string{"ops"},
		MaxSats:       25,
	})
	if err != nil {
		t.Fatalf("explicit QueryPeer402: %v", err)
	}
	if qRes.PaidSats != 15 || len(qRes.Items) != 1 {
		t.Fatalf("unexpected QueryPeer402 result: %+v", qRes)
	}

	// 5. Anti-MITM spoofed sellerPub in 402 challenge MUST fail closed and trip per-peer breaker!
	spoofSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-BSV-Payment-Satoshis-Required", "5")
		w.Header().Set("X-BSV-Payment-Identity", sellerApp.mem.Chain().IdentityPubHex())
		w.WriteHeader(http.StatusPaymentRequired)
		_ = json.NewEncoder(w).Encode(map[string]any{
			"amountSats":  5,
			"identityKey": sellerApp.mem.Chain().IdentityPubHex(),
			"sellerPub":   "02ffffffffffffffffffffffffffffffffffffffffffffffffffffffffffffffff",
		})
	}))
	defer spoofSrv.Close()

	expectedPub := "021111111111111111111111111111111111111111111111111111111111111111"
	for i := range 2 {
		if _, err := buyerBroker.QueryPeer402(ctx, market.PeerQueryRequest{
			QueryEndpoint: spoofSrv.URL,
			SellerPub:     expectedPub,
			Shard:         "market-ops",
			Query:         "test",
			Domains:       []string{"ops"},
			MaxSats:       25,
		}); err == nil {
			t.Fatalf("expected anti-MITM sellerPub mismatch error on attempt %d", i+1)
		}
	}
	if err := buyerBroker.Watchdog().AllowPeerQuery(expectedPub); err == nil {
		t.Fatalf("expected spoofed peer to be isolated by Watchdog peer circuit breaker")
	}
}
