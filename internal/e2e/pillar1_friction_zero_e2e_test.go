package e2e

import (
	"context"
	"net/http/httptest"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/kryptokrates/nektar/internal/bstack"
	"github.com/kryptokrates/nektar/internal/chain"
	"github.com/kryptokrates/nektar/internal/discovery"
	"github.com/kryptokrates/nektar/internal/hub"
	"github.com/kryptokrates/nektar/internal/market"
	"github.com/kryptokrates/nektar/internal/memory"
	"github.com/kryptokrates/nektar/internal/server"
	"github.com/kryptokrates/nektar/internal/store"
	nwallet "github.com/kryptokrates/nektar/internal/wallet"
)

type frictionTestNode struct {
	db     *store.DB
	port   *chain.Port
	mem    *memory.Service
	eng    *market.Engine
	disc   *discovery.Service
	broker *market.Broker
}

func openFrictionTestNode(
	t *testing.T,
	ctx context.Context,
	shared *chain.SharedMemoryChain,
	hubURLs []string,
	handle string,
	bboxOffice string,
) *frictionTestNode {
	t.Helper()
	dir := t.TempDir()
	db, err := store.Open(filepath.Join(dir, "nektar.sqlite"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })

	port, err := chain.Open(ctx, chain.Config{
		Network:           "memory",
		DataDir:           dir,
		SharedMemoryChain: shared,
	})
	require.NoError(t, err)
	t.Cleanup(func() { _ = port.Close() })

	mem, err := memory.New(db, port, bstack.NewGroupRegistry(), bstack.NewMemoryObjectStore(), memory.Config{})
	require.NoError(t, err)
	t.Cleanup(func() { _ = mem.Close() })

	eng := market.NewEngine(mem, market.DefaultPolicy())
	t.Cleanup(func() { _ = eng.CloseWorkflows() })

	disc := discovery.New(mem, hubURLs, nil)
	br := market.NewBroker(mem, eng, disc, market.BrokerConfig{
		Handle:         handle,
		BboxOffice:     bboxOffice,
		CollectTimeout: 2500 * time.Millisecond,
		GraceTimeout:   80 * time.Millisecond,
	})
	eng.SetBroker(br)
	t.Cleanup(market.AttachTestWorkflows(br))
	t.Cleanup(br.Stop)

	return &frictionTestNode{
		db:     db,
		port:   port,
		mem:    mem,
		eng:    eng,
		disc:   disc,
		broker: br,
	}
}

func TestZeroSatMainnetSellerEarnsFirstSats(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	// Exercise real Hashcash PoW + /v1/postage/sponsor circuit breaker fast in unit tests.
	t.Setenv("NEKTAR_SPONSOR_ENABLED", "1")
	t.Setenv("NEKTAR_SPONSOR_POW_BITS", "8")
	t.Setenv("NEKTAR_SPONSOR_RESERVE_FLOOR_SATS", "0")

	shared := chain.NewSharedMemoryChain()
	hNode, err := hub.NewNode(hub.Config{
		Network:      "memory",
		DBPath:       filepath.Join(t.TempDir(), "hub.sqlite"),
		ChainTracker: shared,
		EnableBbox:   true,
	})
	require.NoError(t, err)
	t.Cleanup(func() { _ = hNode.Close() })
	hubTS := httptest.NewServer(hNode.Handler())
	t.Cleanup(func() {
		hubTS.CloseClientConnections()
		hubTS.Close()
	})
	office := hNode.DefaultBboxOffice()

	// Sponsor treasury node serving POST /v1/postage/sponsor (with PoW + reserve floor + 4-slot nk\x02 tree).
	sponsorNode := openFrictionTestNode(t, ctx, shared, []string{hubTS.URL}, "sponsor", office)
	sponsorApp, err := server.NewApp(sponsorNode.mem, sponsorNode.eng, server.Config{
		DataDir:   t.TempDir(),
		Broker:    sponsorNode.broker,
		Discovery: sponsorNode.disc,
		Hub:       hNode,
	})
	require.NoError(t, err)
	defer sponsorApp.Close()
	sponsorTS := httptest.NewServer(sponsorApp.Handler())
	defer sponsorTS.Close()
	t.Setenv("NEKTAR_SPONSOR_URL", sponsorTS.URL)

	// Brand-new NAT Seller with an anchored Memory, swept to EXACT 0 sats before listing!
	seller := openFrictionTestNode(t, ctx, shared, []string{hubTS.URL}, "zero-sat-seller", office)
	_, err = seller.mem.Remember(ctx, memory.RememberInput{
		Shard:      "zero-sat-cap",
		Path:       "CAPSULE.md",
		Text:       "Zero-sat cold-start seller verified runbook: starter postage unlocks first BRC-29 revenue.",
		Public:     true,
		Distilled:  true,
		AutoAnchor: true,
	})
	require.NoError(t, err)
	burn := openFrictionTestNode(t, ctx, shared, nil, "burn", office)
	burnAddr, err := burn.mem.Chain().FundAddress()
	require.NoError(t, err)
	_, err = seller.mem.Chain().Sweep(ctx, nwallet.SweepArgs{ToAddress: burnAddr, OverrideGuard: true})
	require.NoError(t, err)
	require.Equal(t, uint64(0), seller.mem.Chain().BalanceSats(), "seller MUST start at exact 0 sats")
	seller.broker.Start(ctx)
	require.True(t, seller.broker.WaitConnected(ctx, 1, 3*time.Second))

	// 1. 0-Sat NAT Seller lists a .nkt Capsule @ 1,000 sats -> automatically claims starter nk\x02
	// postage from POST /v1/postage/sponsor (solving Hashcash PoW) and publishes OfferAd to ls_nektar!
	sellerTB := server.NewToolbox(seller.mem, seller.eng, seller.broker, seller.disc, nil, "operator")
	sellRaw, err := sellerTB.ExecSellCapsule(ctx, server.SellCapsuleInput{
		Shard:       "zero-sat-cap",
		Domains:     []string{"zero-sat-cap"},
		PriceSats:   1000,
		Description: "Zero-sat cold-start capsule",
	})
	require.NoError(t, err)
	sellMap, _ := sellRaw.(map[string]any)
	require.Equal(t, true, sellMap["ok"])
	require.Equal(t, uint64(0), seller.mem.Chain().BalanceSats(), "postage sponsorship must spend 0 seller sats")

	// 2. Funded NAT Buyer buys the Capsule with ZERO SellerURL over stock tm_bbox_<office>!
	buyer := openFrictionTestNode(t, ctx, shared, []string{hubTS.URL}, "funded-buyer", office)
	_, err = market.ApprovePolicyPreset(buyer.mem.DB(), buyer.eng.Policy(), "buyer", nil, "test")
	require.NoError(t, err)
	buyer.broker.Start(ctx)
	require.True(t, buyer.broker.WaitConnected(ctx, 1, 3*time.Second))

	buyerTB := server.NewToolbox(buyer.mem, buyer.eng, buyer.broker, buyer.disc, nil, "operator")
	buyRaw, err := buyerTB.ExecBuyCapsule(ctx, server.BuyCapsuleInput{
		Question:    "starter postage unlocks first BRC-29 revenue",
		Domains:     []string{"zero-sat-cap"},
		MaxSats:     1200,
		TargetShard: "bought/zero-sat-cap",
	})
	require.NoError(t, err)
	buyMap, _ := buyRaw.(map[string]any)
	require.Equal(t, "instant_fill", buyMap["mode"])

	// 3. Prove 0-sat Seller now owns genuinely spendable BRC-29 sats and can spend them on-chain!
	require.Greater(t, seller.mem.Chain().BalanceSats(), uint64(0), "0-sat seller must earn positive spendable sats on Deal #1")
	_, spendTxID, err := seller.mem.Chain().SendToAddress(ctx, burnAddr, 50)
	require.NoError(t, err)
	require.NotEmpty(t, spendTxID)
}

func TestNATFirstBuyZeroStrandedSatsBeforeFirstBlock(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	shared := chain.NewSharedMemoryChain()
	hNode, err := hub.NewNode(hub.Config{
		Network:      "memory",
		DBPath:       filepath.Join(t.TempDir(), "hub-bbox.sqlite"),
		ChainTracker: shared,
		EnableBbox:   true,
	})
	require.NoError(t, err)
	t.Cleanup(func() { _ = hNode.Close() })
	hubTS := httptest.NewServer(hNode.Handler())
	t.Cleanup(func() {
		hubTS.CloseClientConnections()
		hubTS.Close()
	})
	office := hNode.DefaultBboxOffice()

	// 1. Offline preflight guard MUST refuse broadcasting BRC-29 sats when 0 Hubs are reachable!
	offlineBuyer := openFrictionTestNode(t, ctx, shared, nil, "offline-buyer", office)
	require.Error(t, offlineBuyer.broker.PreflightNATDelivery(nil), "NAT preflight must refuse when 0 hubs are reachable")

	// 2. NAT Seller & NAT Buyer complete a paid .nkt Capsule trade over stock LightBSV tm_bbox_<office> with 0 stranded sats!
	seller := openFrictionTestNode(t, ctx, shared, []string{hubTS.URL}, "relay-seller", office)
	buyer := openFrictionTestNode(t, ctx, shared, []string{hubTS.URL}, "relay-buyer", office)
	_, err = market.ApprovePolicyPreset(buyer.mem.DB(), buyer.eng.Policy(), "buyer", nil, "test")
	require.NoError(t, err)
	seller.broker.Start(ctx)
	buyer.broker.Start(ctx)
	require.True(t, seller.broker.WaitConnected(ctx, 1, 3*time.Second))
	require.True(t, buyer.broker.WaitConnected(ctx, 1, 3*time.Second))

	sellerTB := server.NewToolbox(seller.mem, seller.eng, seller.broker, seller.disc, nil, "operator")
	buyerTB := server.NewToolbox(buyer.mem, buyer.eng, buyer.broker, buyer.disc, nil, "operator")

	_, err = sellerTB.ExecSellCapsule(ctx, server.SellCapsuleInput{
		Text:        "NAT bbox relay capsule: zero stranded sats before first block confirmation.",
		Domains:     []string{"nat-bbox-cap"},
		PriceSats:   250,
		Description: "NAT bbox relay capsule",
	})
	require.NoError(t, err)

	// Ensure one-time postage tree minting completes before snapshotting sellerBalBefore (deterministic under -race).
	seller.broker.WarmPostageTrees(ctx)
	sellerBalBefore := seller.mem.Chain().BalanceSats()
	buyRaw, err := buyerTB.ExecBuyCapsule(ctx, server.BuyCapsuleInput{
		Question:    "zero stranded sats before first block confirmation",
		Domains:     []string{"nat-bbox-cap"},
		MaxSats:     500,
		TargetShard: "bought/nat-bbox-cap",
	})
	require.NoError(t, err)
	buyMap, _ := buyRaw.(map[string]any)
	require.Equal(t, "instant_fill", buyMap["mode"])
	require.Greater(t, seller.mem.Chain().BalanceSats(), sellerBalBefore, "NAT seller must net sats via stock tm_bbox_<office>")

	// Verify PreflightNATDelivery passes when a Hub is active.
	require.NoError(t, buyer.broker.PreflightNATDelivery([]string{hubTS.URL}))
	_ = market.ErrBboxTreeAwaitingBlock
	_ = bstack.LookupService
}
