package e2e_test

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/bsv-blockchain/go-sdk/script"
	"github.com/bsv-blockchain/go-sdk/transaction"
	"github.com/bsv-blockchain/go-sdk/transaction/template/p2pkh"

	"github.com/kryptokrates/nektar/internal/bstack"
	"github.com/kryptokrates/nektar/internal/chain"
	"github.com/kryptokrates/nektar/internal/core"
	"github.com/kryptokrates/nektar/internal/discovery"
	"github.com/kryptokrates/nektar/internal/eventbus"
	"github.com/kryptokrates/nektar/internal/market"
	"github.com/kryptokrates/nektar/internal/memory"
	"github.com/kryptokrates/nektar/internal/nmu"
	"github.com/kryptokrates/nektar/internal/policy"
	"github.com/kryptokrates/nektar/internal/spendpolicy"
	"github.com/kryptokrates/nektar/internal/store"
	nwallet "github.com/kryptokrates/nektar/internal/wallet"
)

type liveTestnetOrgNode struct {
	name   string
	dir    string
	db     *store.DB
	port   *chain.Port
	mem    *memory.Service
	eng    *market.Engine
	disc   *discovery.Service
	broker *market.Broker
}

func t3RandHex(n int) string {
	b := make([]byte, n)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

func resolveLiveTestnetTreasuryDir(t *testing.T) string {
	t.Helper()
	if d := strings.TrimSpace(os.Getenv("NEKTAR_TESTNET_TREASURY_DIR")); d != "" {
		return d
	}
	home, err := os.UserHomeDir()
	if err != nil {
		t.Fatalf("UserHomeDir: %v", err)
	}
	for _, sub := range []string{"testnet", "test"} {
		cand := filepath.Join(home, ".nektar", sub)
		if _, err := os.Stat(filepath.Join(cand, "wallet", "wallet.sqlite")); err == nil {
			return cand
		}
	}
	return filepath.Join(home, ".nektar", "test")
}

// TestLiveTestnetThreeOrgOneWaySubscriptions verifies 3 distinct organizations (`Org A`, `Org B`, `Org C`)
// end-to-end against the live production Testnet Hub (`https://testnet.nektar.run`):
//  1. Behind-NAT `ModeSubscription` Offer / Want / SpendPolicy discovery & BRC-29 settlement over `ls_nektar` + `tm_bbox_*`.
//  2. Symmetric 1-way `blogs` + `borg` streams forming a 3-org mesh (`Org A <-> Org B <-> Org C`, 0 multi-writer mechanics).
//  3. Strict 3-tier privacy (`Shareable` L0 shared, `My AI Apps` L25 & `Only Me` L80 strictly device-local),
//     commit-based `CatchUp` (`SinceCommit` -> `HeadCommit`), and 0 echo batches on idle mesh sync.
//  4. Independent 1-way revocation (`Org A` revokes `Org C` -> Epoch 2 full checkpoint re-keys `Org B`, rejects `Org C`,
//     while `Org B <-> Org C`'s independent 1-way streams remain healthy).
func TestLiveTestnetThreeOrgOneWaySubscriptions(t *testing.T) {
	if testing.Short() || os.Getenv("NEKTAR_LIVE_TESTNET") != "1" {
		t.Skip("skipping live Testnet3 3-org E2E (set NEKTAR_LIVE_TESTNET=1 to run against https://testnet.nektar.run)")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 22*time.Minute)
	defer cancel()

	liveHubURL := strings.TrimRight(strings.TrimSpace(os.Getenv("NEKTAR_TESTNET_HUB_URL")), "/")
	if liveHubURL == "" {
		liveHubURL = "https://testnet.nektar.run"
	}
	liveOffice := "nektar_vbssaqkmyh"
	if mReq, rErr := http.NewRequestWithContext(ctx, http.MethodGet, liveHubURL+"/manifest.json", nil); rErr == nil {
		if mResp, mErr := (&http.Client{Timeout: 8 * time.Second}).Do(mReq); mErr == nil && mResp != nil {
			var man struct {
				Metanet struct {
					Handles struct {
						Messagebox string `json:"messagebox"`
					} `json:"handles"`
				} `json:"metanet"`
			}
			if json.NewDecoder(mResp.Body).Decode(&man) == nil && strings.TrimSpace(man.Metanet.Handles.Messagebox) != "" {
				liveOffice = strings.TrimSpace(man.Metanet.Handles.Messagebox)
			}
			_ = mResp.Body.Close()
		}
	}

	treasuryDir := resolveLiveTestnetTreasuryDir(t)
	recoveryDir := filepath.Join(treasuryDir, "three-org-recovery", time.Now().UTC().Format("20060102-150405"))
	if err := os.MkdirAll(recoveryDir, 0o700); err != nil {
		t.Fatalf("mkdir recoveryDir: %v", err)
	}

	treasury, err := chain.Open(ctx, chain.Config{
		Network:       "testnet",
		DataDir:       treasuryDir,
		WalletProfile: "throughput",
		SpendGuard: core.SpendGuardOpts{
			MaxFeeSatsPerTx: 50_000,
			MaxSpendSatsDay: 5_000_000,
		},
	})
	if err != nil {
		t.Fatalf("open Testnet3 treasury (%s): %v", treasuryDir, err)
	}
	defer func() { _ = treasury.Close() }()

	_, _ = treasury.SyncFull(ctx)
	_, _ = treasury.Tracker().CurrentHeight(ctx)
	treasuryAddr, err := treasury.FundAddress()
	if err != nil {
		t.Fatalf("treasury.FundAddress: %v", err)
	}
	startBal := treasury.BalanceSats()
	if startBal < 10_000 {
		t.Fatalf("insufficient Testnet3 treasury balance on %s: have %d sats, need >= 10,000", treasuryAddr, startBal)
	}
	t.Logf("[Live Testnet3 3-Org] Hub=%s office=%s treasury=%s balance=%d sats", liveHubURL, liveOffice, treasuryAddr, startBal)

	var (
		treasuryMu  sync.Mutex
		grossFunded atomic.Uint64
		sweptBack   atomic.Uint64
	)
	runTag := t3RandHex(4)
	domain := "t3-org-mesh-" + runTag
	jointShard := "joint-arch-" + runTag
	persistRoot := filepath.Join(treasuryDir, "three-org-persistent")

	openOrg := func(name string, targetBalSats uint64) *liveTestnetOrgNode {
		dir := filepath.Join(persistRoot, name)
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatalf("%s mkdir: %v", name, err)
		}
		db, oErr := store.Open(filepath.Join(dir, "nektar.sqlite"))
		if oErr != nil {
			t.Fatalf("%s store.Open: %v", name, oErr)
		}
		t.Cleanup(func() { _ = db.Close() })

		port, pErr := chain.Open(ctx, chain.Config{
			Network:                  "testnet",
			DataDir:                  dir,
			WalletProfile:            "throughput",
			TestTracker:              treasury.Tracker(),
			ZeroConfMaxSats:          2_000,
			ZeroConfMaxAggregateSats: 200_000,
			SpendGuard: core.SpendGuardOpts{
				StatePath:       filepath.Join(dir, "spend-guard.json"),
				MaxFeeSatsPerTx: 25_000,
				MaxSpendSatsDay: 500_000,
			},
		})
		if pErr != nil {
			t.Fatalf("%s chain.Open: %v", name, pErr)
		}
		t.Cleanup(func() { _ = port.Close() })
		_, _ = port.SyncFull(ctx)

		if idBytes, rErr := os.ReadFile(filepath.Join(dir, "wallet", "identity.json")); rErr == nil {
			_ = os.WriteFile(filepath.Join(recoveryDir, name+"-identity.json"), idBytes, 0o600)
		}

		if curBal := port.BalanceSats(); curBal < 1_800 && targetBalSats > curBal {
			fundSats := targetBalSats - curBal
			if fundSats < 2_500 {
				fundSats = 2_500
			}
			dstAddr, fErr := port.FundAddress()
			if fErr != nil {
				t.Fatalf("%s FundAddress: %v", name, fErr)
			}
			treasuryMu.Lock()
			var fundTx *transaction.Transaction
			if dst, aErr := script.NewAddressFromString(dstAddr); aErr == nil && fundSats >= 2_500 {
				if lock, lErr := p2pkh.Lock(dst); lErr == nil {
					const fanWay = 5
					chunk := fundSats / fanWay
					outs := make([]*transaction.TransactionOutput, fanWay)
					for k := range fanWay - 1 {
						outs[k] = &transaction.TransactionOutput{Satoshis: chunk, LockingScript: lock}
					}
					outs[fanWay-1] = &transaction.TransactionOutput{Satoshis: fundSats - chunk*(fanWay-1), LockingScript: lock}
					if tx, fee, spend, bErr := treasury.BuildFundedTx(ctx, outs); bErr == nil {
						if _, brErr := treasury.Broadcast(ctx, tx, fee, spend); brErr == nil {
							fundTx = tx
						}
					}
				}
			}
			if fundTx == nil {
				var sErr error
				fundTx, _, sErr = treasury.SendToAddress(ctx, dstAddr, fundSats)
				if sErr != nil {
					treasuryMu.Unlock()
					t.Fatalf("fund %s (%d sats): %v", name, fundSats, sErr)
				}
			}
			treasuryMu.Unlock()
			grossFunded.Add(fundSats)

			if ab, aErr := nwallet.SafeAtomicBEEF(fundTx); aErr == nil && len(ab) > 0 {
				if _, iErr := port.ImportBEEF(ctx, ab); iErr != nil {
					_, _ = port.AdoptReceived(ctx, fundTx)
				}
			} else {
				_, _ = port.AdoptReceived(ctx, fundTx)
			}
		}
		_ = sweptBack.Load()

		objs, bErr := bstack.OpenNativeBackendStore(filepath.Join(dir, "chirp"), "")
		if bErr != nil {
			t.Fatalf("%s chirp store: %v", name, bErr)
		}
		bus := eventbus.New()
		mem, mErr := memory.New(db, port, bstack.NewGroupRegistry(), objs, memory.Config{})
		if mErr != nil {
			t.Fatalf("%s memory.New: %v", name, mErr)
		}
		mem.SetEventBus(bus)
		t.Cleanup(func() { _ = mem.Close() })

		pol := market.DefaultPolicy()
		pol.ZeroConfMaxSats = 2_000
		pol.ZeroConfMaxAggregateSats = 200_000
		eng := market.NewEngine(mem, pol)
		t.Cleanup(func() { _ = eng.CloseWorkflows() })
		if _, pErr := spendpolicy.ApprovePolicyPreset(db, pol, "both", []string{domain}, name+"-op"); pErr != nil {
			t.Fatalf("%s ApprovePolicyPreset: %v", name, pErr)
		}
		pol.ZeroConfMaxSats = 2_000
		pol.ZeroConfMaxAggregateSats = 200_000

		disc := discovery.New(mem, []string{liveHubURL}, nil)
		br := market.NewBroker(mem, eng, disc, market.BrokerConfig{
			Handle:         name,
			BboxOffice:     liveOffice,
			CollectTimeout: 10 * time.Second,
			GraceTimeout:   300 * time.Millisecond,
		})
		// Strictly behind NAT: PublicURL == "" on all 3 organizations!
		eng.SetBroker(br)
		t.Cleanup(market.AttachTestWorkflows(br))
		br.Start(ctx)
		t.Cleanup(br.Stop)
		br.WarmPostageTrees(ctx)

		return &liveTestnetOrgNode{
			name: name, dir: dir, db: db, port: port,
			mem: mem, eng: eng, disc: disc, broker: br,
		}
	}

	orgA := openOrg("org-a", 3_000)
	orgB := openOrg("org-b", 3_000)
	orgC := openOrg("org-c", 3_000)
	orgs := []*liveTestnetOrgNode{orgA, orgB, orgC}

	for _, n := range orgs {
		if !n.broker.WaitConnected(ctx, 1, 20*time.Second) {
			t.Fatalf("%s failed to connect SSE to live Testnet3 Hub %s", n.name, liveHubURL)
		}
		t.Logf("[Live Testnet3 3-Org] %s ready behind NAT (pub=%s bal=%d sats)", n.name, n.port.IdentityPubHex()[:14], n.port.BalanceSats())
	}

	// Ensure all 3 orgs have block-confirmed `bb\x02` (`tm_bbox_*`) AND `bl\x02` (`tm_log_*`) carrier slots
	// (instant on repeat runs via `three-org-persistent`; awaits 1 Testnet3 block on cold mint).
	waitStart := time.Now()
	for ctx.Err() == nil {
		allProven := true
		var pending []string
		for _, n := range orgs {
			bbOK, blOK := n.broker.EnsureLivePostageSlots(ctx, 8)
			if !bbOK || !blOK {
				allProven = false
				pending = append(pending, n.name)
			}
		}
		if allProven {
			t.Logf("[Live Testnet3 3-Org] All 3 orgs have proven bb\\x02 + bl\\x02 carrier slots ready (%s)", time.Since(waitStart).Round(time.Millisecond))
			break
		}
		h, _ := treasury.Tracker().CurrentHeight(ctx)
		t.Logf("[Live Testnet3 3-Org] Waiting for 1 Testnet3 block to confirm bb\\x02 + bl\\x02 carrier trees for %v (height=%d elapsed=%s)...",
			pending, h, time.Since(waitStart).Round(time.Second))
		select {
		case <-ctx.Done():
			t.Fatalf("timed out waiting for Testnet3 block confirmation on carrier trees for %v", pending)
		case <-time.After(15 * time.Second):
		}
		for _, n := range orgs {
			_, _ = n.port.SyncFull(ctx)
			n.broker.WarmPostageTrees(ctx)
		}
	}

	// =========================================================================
	// STAGE 1: Behind-NAT Offer / Want / SpendPolicy ModeSubscription on Live Hub
	// =========================================================================
	if _, err := orgA.mem.Remember(ctx, memory.RememberInput{
		Shard: jointShard, Path: "ARCH.md#gateway", Source: "org-a", Level: 0,
		Text: "Org A L0: API gateway v2 ready for joint mesh.",
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := orgA.mem.Remember(ctx, memory.RememberInput{
		Shard: jointShard, Path: "ARCH.md#ai-rule", Source: "dock:claude", Level: 25,
		Text: "Org A L25: internal AI prompt rule stay local.",
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := orgA.mem.Remember(ctx, memory.RememberInput{
		Shard: jointShard, Path: "ARCH.md#margin.__only_me_0", Class: "only-me-vault", Source: "owner", Level: 80,
		Text: "Org A L80: secret margin floor $12.",
	}); err != nil {
		t.Fatal(err)
	}
	ancA, err := orgA.mem.AnchorShard(ctx, jointShard)
	if err != nil {
		t.Fatalf("Org A AnchorShard on Testnet3: %v", err)
	}
	t.Logf("[Stage 1] Org A anchored %s on Testnet3: txid=%s", jointShard, ancA.TxID)

	if _, err := orgA.broker.ArmSell(ctx, market.SellInput{
		Shard:                   jointShard,
		Domains:                 []string{domain},
		SubscriptionPriceSats:   50,
		SubscriptionDurationSec: 3600,
		AllowRaw:                true,
		Description:             "Org A 1-way joint architecture subscription stream",
	}); err != nil {
		t.Fatalf("Org A ArmSell(ModeSubscription): %v", err)
	}

	// Org B and Org C purchase Org A's subscription via Market `Want(PricingMode: "subscription")` + SpendPolicy!
	for _, buyer := range []*liveTestnetOrgNode{orgB, orgC} {
		deal, wErr := buyer.broker.Want(ctx, market.WantRequest{
			Domains:     []string{domain},
			Question:    "API gateway v2 joint mesh",
			PricingMode: string(nmu.ModeSubscription),
			MaxSats:     400,
			TargetShard: jointShard,
		})
		if wErr != nil || deal == nil || deal.Status != "settled" {
			t.Fatalf("[Stage 1] %s Want(ModeSubscription) on live Hub failed: deal=%+v err=%v", buyer.name, deal, wErr)
		}
		var dr market.DealReceipt
		if json.Unmarshal(deal.DealReceiptJSON, &dr) != nil || dr.NMU == nil || !bstack.IsLightBSVFeedURI(dr.NMU.FeedURL) {
			t.Fatalf("[Stage 1] %s expected nektar://blogs/... FeedURL in settled DealReceipt, got %s", buyer.name, string(deal.DealReceiptJSON))
		}
		t.Logf("[Stage 1] %s settled ModeSubscription deal=%s txid=%s feed=%s", buyer.name, deal.DealID, deal.PaymentTxID, dr.NMU.FeedURL)
	}

	// =========================================================================
	// STAGE 2: Symmetric 1-Way Streams Forming 3-Org Mesh (`Org A <-> Org B <-> Org C`)
	// =========================================================================
	for _, src := range []*liveTestnetOrgNode{orgB, orgC} {
		for _, dst := range orgs {
			if src == dst {
				continue
			}
			sh, sErr := src.broker.ShareMemorySubscription(ctx, market.UnifiedSubShareInput{
				Memory:   jointShard,
				PeerPub:  dst.port.IdentityPubHex(),
				SendBbox: true,
			})
			if sErr != nil || !sh.BboxSent {
				t.Fatalf("[Stage 2] %s->%s ShareMemorySubscription over live Hub bbox failed: res=%+v err=%v", src.name, dst.name, sh, sErr)
			}
		}
	}
	// Each org drains incoming `sub_invite` envelopes from live Hub `tm_bbox_*`
	// (accounting for the Hub's 100ms `bbox` `journal_sync` index flush over WAN).
	inviteDeadline := time.Now().Add(8 * time.Second)
	for time.Now().Before(inviteDeadline) {
		allEnrolled := true
		for _, n := range orgs {
			_ = n.broker.DrainBboxInboxNow(ctx)
			subs, _ := n.db.ListUnifiedLightBSVSubscriptions(time.Now().Unix())
			buyerCount := 0
			for _, sub := range subs {
				if sub.Role == "buyer" && sub.TargetShard == jointShard && sub.Active {
					buyerCount++
				}
			}
			if buyerCount < 2 {
				allEnrolled = false
			}
		}
		if allEnrolled {
			break
		}
		time.Sleep(200 * time.Millisecond)
	}

	// =========================================================================
	// STAGE 3: 3-Tier Privacy (`L0` vs `L25` vs `L80`) + Commit-DAG `CatchUp` + 0 Echo
	// =========================================================================
	type orgSpec struct {
		node     *liveTestnetOrgNode
		path     string
		sharedL0 string
		myAIL25  string
		onlyMe80 string
	}
	specs := []orgSpec{
		{orgA, "ARCH.md#gateway", "Org A L0: API gateway v2 ready for joint mesh.", "Org A L25: internal AI prompt rule stay local.", "Org A L80: secret margin floor $12."},
		{orgB, "ARCH.md#eu", "Org B L0: EU compliance signed.", "Org B L25: internal Codex instruction.", "Org B L80: max budget $40."},
		{orgC, "ARCH.md#audit", "Org C L0: Audit checkpoint passed.", "Org C L25: internal Devin note.", "Org C L80: private key custody rule."},
	}
	for _, sp := range specs[1:] {
		if _, err := sp.node.mem.Remember(ctx, memory.RememberInput{
			Shard: jointShard, Path: sp.path, Source: sp.node.name, Level: 0, Text: sp.sharedL0,
		}); err != nil {
			t.Fatal(err)
		}
		if _, err := sp.node.mem.Remember(ctx, memory.RememberInput{
			Shard: jointShard, Path: sp.path + ".ai", Source: "dock:codex", Level: 25, Text: sp.myAIL25,
		}); err != nil {
			t.Fatal(err)
		}
		if _, err := sp.node.mem.Remember(ctx, memory.RememberInput{
			Shard: jointShard, Path: sp.path + ".__only_me_0", Class: "only-me-vault", Source: "owner", Level: 80, Text: sp.onlyMe80,
		}); err != nil {
			t.Fatal(err)
		}
	}

	for _, sp := range specs {
		pubRes, pErr := sp.node.broker.PublishSubscriptionDelta(ctx, jointShard)
		if pErr != nil || pubRes == nil || !pubRes.OK {
			t.Fatalf("[Stage 3] %s PublishSubscriptionDelta on live Hub failed: res=%+v err=%v", sp.node.name, pubRes, pErr)
		}
		t.Logf("[Stage 3] %s published 1-way blogs stream=%s seq=%d skipped=%v head=%s",
			sp.node.name, pubRes.BlogsStream, pubRes.Seq, pubRes.Skipped, pubRes.HeadCommit[:12])
	}

	// Allow the live Hub's 100ms `blogs` `ls_log` journal_sync to index all 3 org streams before pulling.
	time.Sleep(350 * time.Millisecond)
	for _, n := range orgs {
		syncRes, sErr := n.broker.SyncAllSubscriptionsNow(ctx, jointShard)
		if sErr != nil {
			t.Fatalf("[Stage 3] %s SyncAllSubscriptionsNow on live Hub failed: %v (res=%+v)", n.name, sErr, syncRes)
		}
		t.Logf("[Stage 3] %s synced %d 1-way streams on live Hub: %+v", n.name, len(syncRes), syncRes)
	}

	// Verify 0 echo batches when publishing again after 3-org mesh merge!
	for _, n := range orgs {
		echo, eErr := n.broker.PublishSubscriptionDelta(ctx, jointShard)
		if eErr != nil || echo == nil || !echo.Skipped {
			t.Fatalf("[Stage 3] ECHO LOOP on %s: expected Skipped=true, got res=%+v err=%v", n.name, echo, eErr)
		}
	}

	// Verify commit-based CatchUp (`HeadCommit`) + strict 3-tier isolation across all 3 orgs!
	headByOrg := map[string]string{}
	for i, sp := range specs {
		cu, cErr := sp.node.mem.CatchUp(ctx, memory.CatchUpInput{
			Memory:    jointShard,
			SessionID: sp.node.name + "-live-" + runTag,
			Principal: policy.Principal{Type: "Agent", ID: "owner", Level: 80},
		})
		if cErr != nil || len(cu.HeadCommit) != 64 {
			t.Fatalf("[Stage 3] %s CatchUp failed: cu=%+v err=%v", sp.node.name, cu, cErr)
		}
		headByOrg[sp.node.name] = cu.HeadCommit
		for j, other := range specs {
			sawL0 := false
			for _, ev := range cu.Events {
				if strings.Contains(ev.Text, other.sharedL0) {
					sawL0 = true
				}
				if i != j && (strings.Contains(ev.Text, other.myAIL25) || strings.Contains(ev.Text, other.onlyMe80)) {
					t.Fatalf("[Stage 3] 3-TIER PRIVACY BREACH on %s: leaked %s private note: %+v", sp.node.name, other.node.name, ev)
				}
			}
			if !sawL0 {
				t.Fatalf("[Stage 3] %s missed %s L0 fact %q in CatchUp: %+v", sp.node.name, other.node.name, other.sharedL0, cu.Events)
			}
			if i != j {
				assertDBExcludesText(t, sp.node.db, jointShard, other.myAIL25)
				assertDBExcludesText(t, sp.node.db, jointShard, other.onlyMe80)
			}
		}
	}

	// =========================================================================
	// STAGE 4: Independent 1-Way Revocation (`Org A` revokes `Org C` -> Epoch 2)
	// =========================================================================
	revRes, err := orgA.broker.RevokeSubscriptionPeer(ctx, jointShard, orgC.port.IdentityPubHex())
	if err != nil || revRes == nil || revRes.NewEpoch != 2 || revRes.RekeyInvitesOut != 1 {
		t.Fatalf("[Stage 4] Org A RevokeSubscriptionPeer(Org C) failed: res=%+v err=%v", revRes, err)
	}
	t.Logf("[Stage 4] Org A revoked Org C -> rotated to Epoch %d (rekeyInvitesOut=%d)", revRes.NewEpoch, revRes.RekeyInvitesOut)

	if _, err := orgA.mem.Remember(ctx, memory.RememberInput{
		Shard: jointShard, Path: "ARCH.md#phase2", Source: "org-a", Level: 0,
		Text: "Org A L0 Update #2: Phase 2 rollout live (Epoch 2 only).",
	}); err != nil {
		t.Fatal(err)
	}
	pubA2, err := orgA.broker.PublishSubscriptionDelta(ctx, jointShard)
	if err != nil || pubA2 == nil || !pubA2.OK || pubA2.BorgEpoch != 2 {
		t.Fatalf("[Stage 4] Org A Epoch 2 PublishSubscriptionDelta failed: res=%+v err=%v", pubA2, err)
	}

	// Org B drains Epoch 2 re-key from live Hub bbox (accounting for 100ms WAN bbox journal_sync) and decrypts Update #2 cleanly at 0 sats!
	rekeyDeadline := time.Now().Add(8 * time.Second)
	for time.Now().Before(rekeyDeadline) {
		_ = orgB.broker.DrainBboxInboxNow(ctx)
		if g, ok := orgB.mem.Groups().GetGroup(revRes.BorgGroup); ok && g.CurrentEpoch >= 2 {
			break
		}
		time.Sleep(200 * time.Millisecond)
	}
	time.Sleep(350 * time.Millisecond)
	if _, err := orgB.broker.SyncAllSubscriptionsNow(ctx, jointShard); err != nil {
		t.Fatalf("[Stage 4] Org B Epoch 2 sync failed: %v", err)
	}
	cuB2, err := orgB.mem.CatchUp(ctx, memory.CatchUpInput{
		Memory:      jointShard,
		SinceCommit: headByOrg[orgB.name],
		Principal:   policy.Principal{Type: "Agent", ID: "dock:codex", Level: 25},
	})
	if err != nil || cuB2.HeadCommit == headByOrg[orgB.name] {
		t.Fatalf("[Stage 4] Org B commit-DAG CatchUp after Epoch 2 update failed: cu=%+v err=%v", cuB2, err)
	}
	sawPhase2 := false
	for _, ev := range cuB2.Events {
		if strings.Contains(ev.Text, "Phase 2 rollout live") {
			sawPhase2 = true
		}
	}
	if !sawPhase2 {
		t.Fatalf("[Stage 4] Org B missed Org A Epoch 2 update: %+v", cuB2.Events)
	}

	// Org C (revoked from Org A!) MUST fail closed on Org A's Epoch 2 batch, while Org B <-> Org C stays healthy!
	cSyncs, cErr := orgC.broker.SyncAllSubscriptionsNow(ctx, jointShard)
	rejectedA := 0
	for _, sr := range cSyncs {
		rejectedA += sr.RejectedUnauthorized
	}
	if cErr == nil && rejectedA == 0 {
		t.Fatalf("[Stage 4] SECURITY BREACH: revoked Org C did not reject Org A Epoch 2 batch: syncs=%+v", cSyncs)
	}
	assertDBExcludesText(t, orgC.db, jointShard, "Phase 2 rollout live")

	// Meanwhile Org B's independent 1-way stream to Org C remains 100% healthy!
	if _, err := orgB.mem.Remember(ctx, memory.RememberInput{
		Shard: jointShard, Path: "ARCH.md#b-to-c", Source: "org-b", Level: 0,
		Text: "Org B L0 Update #2: B-to-C independent 1-way stream still live.",
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := orgB.broker.PublishSubscriptionDelta(ctx, jointShard); err != nil {
		t.Fatal(err)
	}
	time.Sleep(350 * time.Millisecond)
	_, _ = orgC.broker.SyncAllSubscriptionsNow(ctx, jointShard)
	cuC2, err := orgC.mem.CatchUp(ctx, memory.CatchUpInput{
		Memory:      jointShard,
		SinceCommit: headByOrg[orgC.name],
		Principal:   policy.Principal{Type: "Agent", ID: "dock:devin", Level: 25},
	})
	if err != nil {
		t.Fatal(err)
	}
	sawBtoC := false
	for _, ev := range cuC2.Events {
		if strings.Contains(ev.Text, "B-to-C independent 1-way stream still live") {
			sawBtoC = true
		}
	}
	if !sawBtoC {
		t.Fatalf("[Stage 4] Org C missed Org B independent 1-way stream update: %+v", cuC2.Events)
	}
	t.Logf("[Live Testnet3 3-Org PASS] shard=%s funded=%d sats", jointShard, grossFunded.Load())
}
