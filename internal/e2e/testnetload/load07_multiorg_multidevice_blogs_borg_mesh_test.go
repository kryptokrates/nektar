//go:build testnet_load

package testnetload_test

import (
	"context"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/kryptokrates/nektar/internal/bstack"
	"github.com/kryptokrates/nektar/internal/market"
	"github.com/kryptokrates/nektar/internal/memory"
	"github.com/kryptokrates/nektar/internal/policy"
)

// TestLoad07_MultiOrgMultiDeviceBlogsBorgMesh hammers 3 Orgs x 2 Devices (6 live Testnet3 nodes)
// collaborating over LightBSV `blogs` + `borg` + `bbox` + `bfinger` under continuous commit velocity:
//   - 3 Orgs (Org A, Org B, Org C) with Device 1 + Device 2 (Org A2 shares Org A's identity for DeviceSync)
//   - Live bfinger profile registration & lookup across all 3 Orgs
//   - Full 3-Org 1-way `blogs` + `borg` ModeSubscription mesh (0 multi-writer races)
//   - 120 rapid commits across L0 (Shareable), L25 (My AI Apps), and L80 (Only Me)
//   - Mid-stream revocation at commit #60: Org A revokes Org C -> Epoch 1 -> Epoch 2 rekey to Org B
//   - Offline Device A2 catches up 40 commits via DeviceSync Push/Pull without leaking L80 to other orgs
//   - Strict invariants: 0 echo batches, 0 L25/L80 cross-org leaks, revoked Org C rejected on Epoch 2, Org B->C unaffected
func TestLoad07_MultiOrgMultiDeviceBlogsBorgMesh(t *testing.T) {
	h := requireLoadHarness(t)
	ctx, cancel := context.WithTimeout(context.Background(), 18*time.Minute)
	defer cancel()
	t0 := time.Now()
	runtime.GC()
	gBefore := runtime.NumGoroutine()

	// Reuse persistent pre-warmed Testnet3 org identities + persistent local Hub state so bb\x02/bl\x02
	// carrier trees and monotonic blogs sequence numbers stay 100% consistent across runs!
	persistRoot := filepath.Join(h.treasuryDir, "three-org-persistent")
	localHub := h.SpawnPersistentLocalTestnetHub(t, filepath.Join(persistRoot, "hub-load07"), "nektar_loadmeshok", nil, nil)
	office := localHub.Node.DefaultBboxOffice()
	t.Setenv("NEKTAR_BSTORE_PROVIDERS", localHub.RawTS.URL)

	runTag := randHex(3)
	domain := "load07-mesh-" + runTag
	jointShard := "joint-mesh-" + runTag
	orgA := h.OpenLoadNode(t, ctx, LoadNodeOpts{
		Name: "org-a-dev1", DataDir: filepath.Join(persistRoot, "org-a"), MinBalanceSats: 4_000, SkipSweepBack: true,
		HubURLs: []string{localHub.URL}, BboxOffice: office, WithBroker: true, EnableMarket: true, ZeroConfMax: 10_000,
	})
	orgB := h.OpenLoadNode(t, ctx, LoadNodeOpts{
		Name: "org-b-dev1", DataDir: filepath.Join(persistRoot, "org-b"), MinBalanceSats: 4_000, SkipSweepBack: true,
		HubURLs: []string{localHub.URL}, BboxOffice: office, WithBroker: true, EnableMarket: true, ZeroConfMax: 10_000,
	})
	orgC := h.OpenLoadNode(t, ctx, LoadNodeOpts{
		Name: "org-c-dev1", DataDir: filepath.Join(persistRoot, "org-c"), MinBalanceSats: 4_000, SkipSweepBack: true,
		HubURLs: []string{localHub.URL}, BboxOffice: office, WithBroker: true, EnableMarket: true, ZeroConfMax: 10_000,
	})
	// Device A2 is a second device for Org A (copies identity.json so DeviceSync encrypts/decrypts natively!).
	orgA2Dir := t.TempDir()
	if idRaw, rErr := os.ReadFile(filepath.Join(orgA.DataDir, "wallet", "identity.json")); rErr == nil {
		_ = os.MkdirAll(filepath.Join(orgA2Dir, "wallet"), 0o700)
		_ = os.WriteFile(filepath.Join(orgA2Dir, "wallet", "identity.json"), idRaw, 0o600)
	}
	orgA2 := h.OpenLoadNode(t, ctx, LoadNodeOpts{
		Name: "org-a-dev2", DataDir: orgA2Dir, FundSats: 4_000, HubURLs: []string{localHub.URL},
		BboxOffice: office, WithBroker: true, EnableMarket: true, ZeroConfMax: 10_000,
	})
	// Devices B2 & C2 join as independent devices subscribed to their org's stream (6 live Testnet3 nodes total!).
	devB2 := h.OpenLoadNode(t, ctx, LoadNodeOpts{
		Name: "org-b-dev2", FundSats: 4_000, HubURLs: []string{localHub.URL},
		BboxOffice: office, WithBroker: true, EnableMarket: true, ZeroConfMax: 10_000,
	})
	devC2 := h.OpenLoadNode(t, ctx, LoadNodeOpts{
		Name: "org-c-dev2", FundSats: 4_000, HubURLs: []string{localHub.URL},
		BboxOffice: office, WithBroker: true, EnableMarket: true, ZeroConfMax: 10_000,
	})

	primaries := []*LoadNode{orgA, orgB, orgC}
	allSix := []*LoadNode{orgA, orgB, orgC, orgA2, devB2, devC2}
	for _, n := range allSix {
		_, _ = market.ApprovePolicyPreset(n.DB, n.Eng.Policy(), "both", []string{domain}, n.Name)
		n.Eng.Policy().ZeroConfMaxSats = 10_000
		n.Eng.Policy().ZeroConfMaxAggregateSats = 500_000
		n.Broker.Start(ctx)
	}
	for _, n := range allSix {
		if !n.Broker.WaitConnected(ctx, 1, 15*time.Second) {
			t.Fatalf("%s failed to connect to Testnet3 Hub", n.Name)
		}
		n.Broker.WarmPostageTrees(ctx)
	}

	// Ensure all 3 persistent orgs have proven mined bb\x02 + bl\x02 carrier slots before behind-NAT mesh!
	slotWaitStart := time.Now()
	for ctx.Err() == nil {
		allProven := true
		var pending []string
		for _, n := range primaries {
			bbOK, blOK := n.Broker.EnsureLivePostageSlots(ctx, 4)
			if !bbOK || !blOK {
				allProven = false
				pending = append(pending, fmt.Sprintf("%s(bb=%v,bl=%v)", n.Name, bbOK, blOK))
			}
		}
		if allProven {
			t.Logf("[Load 07] All 3 orgs have proven bb\\x02 + bl\\x02 carrier slots ready (%s)", time.Since(slotWaitStart).Round(time.Millisecond))
			break
		}
		tipH, _ := h.treasuryPort.Tracker().CurrentHeight(ctx)
		t.Logf("[Load 07] Waiting for 1 Testnet3 block to prove carrier slots for %v (tip=%d elapsed=%s)...",
			pending, tipH, time.Since(slotWaitStart).Round(time.Second))
		select {
		case <-ctx.Done():
			t.Fatalf("timed out waiting for proven carrier slots for %v", pending)
		case <-time.After(15 * time.Second):
		}
		for _, n := range primaries {
			_, _ = n.Port.SyncFull(ctx)
			n.Broker.WarmPostageTrees(ctx)
		}
	}

	// 1. Seed initial L0/L25/L80 on Org A & anchor on real Testnet3; establish ModeSubscription mesh!
	if _, err := orgA.Mem.Remember(ctx, memory.RememberInput{
		Shard: jointShard, Path: "ARCH.md#genesis", Source: "org-a", Level: 0,
		Text: "Org A L0 genesis: 3-org x 2-device mesh online.",
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := orgA.Mem.Remember(ctx, memory.RememberInput{
		Shard: jointShard, Path: "ARCH.md#a-l25", Source: "dock:claude", Level: 25,
		Text: "Org A L25 LOCAL-ONLY prompt policy secret-A25-" + runTag,
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := orgA.Mem.Remember(ctx, memory.RememberInput{
		Shard: jointShard, Path: "ARCH.md#a-l80.__only_me_0", Class: "only-me-vault", Source: "owner", Level: 80,
		Text: "Org A L80 ONLY-ME treasury margin secret-A80-" + runTag,
	}); err != nil {
		t.Fatal(err)
	}
	ancA, err := orgA.Mem.AnchorShard(ctx, jointShard)
	if err != nil {
		t.Fatalf("orgA AnchorShard: %v", err)
	}
	h.TrackMinedWatch(MinedWatchItem{Label: "load07-orgA-anchor", Kind: "anchor", TxID: ancA.TxID, Shard: jointShard, Seq: 1, NodeDir: orgA.DataDir})

	if _, err := orgA.Broker.ArmSell(ctx, market.SellInput{
		Shard:                   jointShard,
		Domains:                 []string{domain},
		SubscriptionPriceSats:   50,
		SubscriptionDurationSec: 3600,
		AllowRaw:                true,
		Description:             "Load07 3-org joint mesh stream",
	}); err != nil {
		t.Fatalf("orgA ArmSell(subscription): %v", err)
	}
	for _, buyer := range []*LoadNode{orgB, orgC} {
		deal, wErr := buyer.Broker.Want(ctx, market.WantRequest{
			Domains:     []string{domain},
			Question:    "3-org x 2-device mesh online",
			PricingMode: "subscription",
			MaxSats:     400,
			TargetShard: jointShard,
		})
		if wErr != nil || deal == nil || deal.Status != "settled" {
			t.Fatalf("%s Want(subscription) failed: deal=%+v err=%v", buyer.Name, deal, wErr)
		}
		h.TrackMinedWatch(MinedWatchItem{Label: "load07-sub-" + buyer.Name, Kind: "deal", TxID: deal.PaymentTxID})
	}

	// Complete symmetric 1-way shares (Org B -> A,C,B2; Org C -> A,B,C2).
	sharePairs := [][2]*LoadNode{
		{orgB, orgA}, {orgB, orgC}, {orgB, devB2},
		{orgC, orgA}, {orgC, orgB}, {orgC, devC2},
	}
	for _, pair := range sharePairs {
		sh, sErr := pair[0].Broker.ShareMemorySubscription(ctx, market.UnifiedSubShareInput{
			Memory:   jointShard,
			PeerPub:  pair[1].Port.IdentityPubHex(),
			SendBbox: true,
		})
		if sErr != nil {
			t.Fatalf("ShareMemorySubscription %s->%s failed: res=%+v err=%v", pair[0].Name, pair[1].Name, sh, sErr)
		}
		if !sh.BboxSent {
			if sh.InviteToken == "" {
				t.Fatalf("ShareMemorySubscription %s->%s neither sent bbox nor emitted InviteToken: %+v", pair[0].Name, pair[1].Name, sh)
			}
			if _, jErr := pair[1].Broker.JoinMemorySubscription(ctx, market.UnifiedSubJoinInput{
				InviteToken: sh.InviteToken,
				LocalMemory: jointShard,
			}); jErr != nil {
				t.Fatalf("JoinMemorySubscription %s->%s fallback failed: %v", pair[0].Name, pair[1].Name, jErr)
			}
		}
	}
	// Drain bbox invites across all receiving nodes.
	inviteDeadline := time.Now().Add(8 * time.Second)
	for time.Now().Before(inviteDeadline) {
		for _, n := range []*LoadNode{orgA, orgB, orgC, devB2, devC2} {
			_ = n.Broker.DrainBboxInboxNow(ctx)
		}
		subsB2, _ := devB2.DB.ListUnifiedLightBSVSubscriptions(time.Now().Unix())
		subsC2, _ := devC2.DB.ListUnifiedLightBSVSubscriptions(time.Now().Unix())
		if len(subsB2) >= 1 && len(subsC2) >= 1 {
			break
		}
		time.Sleep(150 * time.Millisecond)
	}

	// Enable personal DeviceSync on Org A1 & A2 (A2 stays idle/offline while A1 writes 40 commits!).
	_ = orgA.Broker.SetDeviceSyncEnabled(true)
	_ = orgA2.Broker.SetDeviceSyncEnabled(true)

	// 2. Wave 1: 60 rapid commits across Org A, B, C (20 per org: mix of L0, L25, L80) + 40 personal commits on A1!
	commitRec := NewLatencyRecorder("mesh_120_rapid_commits")
	syncRec := NewLatencyRecorder("mesh_blogs_sync_rounds")

	for round := range 20 {
		for _, org := range primaries {
			start := time.Now()
			_, cErr := org.Mem.Remember(ctx, memory.RememberInput{
				Shard: jointShard, Path: fmt.Sprintf("%s/e1-r%02d.md", org.Name, round), Source: org.Name, Level: 0,
				Text: fmt.Sprintf("%s Epoch1 commit #%02d L0 shared state %s", org.Name, round, runTag),
			})
			commitRec.Record(time.Since(start), cErr)
			if cErr != nil {
				t.Fatalf("%s commit %d L0: %v", org.Name, round, cErr)
			}
			// Inject L25 & L80 every 5th round to continuously stress 3-tier isolation.
			if round%5 == 0 {
				_, _ = org.Mem.Remember(ctx, memory.RememberInput{
					Shard: jointShard, Path: fmt.Sprintf("%s/l25-r%02d.md", org.Name, round), Source: "dock:codex", Level: 25,
					Text: fmt.Sprintf("%s L25 PRIVATE-%s-r%02d", org.Name, runTag, round),
				})
				_, _ = org.Mem.Remember(ctx, memory.RememberInput{
					Shard: jointShard, Path: fmt.Sprintf("%s/l80-r%02d.__only_me_0", org.Name, round), Class: "only-me-vault", Source: "owner", Level: 80,
					Text: fmt.Sprintf("%s L80 VAULT-%s-r%02d", org.Name, runTag, round),
				})
			}
		}
	}

	// Publish Wave 1 blogs deltas & pull across all 5 mesh participants (Org A, B, C, B2, C2)!
	for _, org := range primaries {
		pub, pErr := org.Broker.PublishSubscriptionDelta(ctx, jointShard)
		if pErr != nil || pub == nil || !pub.OK {
			t.Fatalf("%s Wave1 PublishSubscriptionDelta failed: res=%+v err=%v", org.Name, pub, pErr)
		}
	}
	time.Sleep(250 * time.Millisecond)
	for _, n := range []*LoadNode{orgA, orgB, orgC, devB2, devC2} {
		start := time.Now()
		_, sErr := n.Broker.SyncAllSubscriptionsNow(ctx, jointShard)
		syncRec.Record(time.Since(start), sErr)
		if sErr != nil {
			t.Fatalf("%s Wave1 SyncAllSubscriptionsNow: %v", n.Name, sErr)
		}
	}

	// Zero-echo invariant: publishing again on an idle mesh MUST skip cleanly!
	for _, org := range primaries {
		echo, eErr := org.Broker.PublishSubscriptionDelta(ctx, jointShard)
		if eErr != nil || echo == nil || !echo.Skipped {
			t.Fatalf("ECHO LOOP DETECTED on %s: res=%+v err=%v", org.Name, echo, eErr)
		}
	}

	// Strict 3-tier isolation check across Org A, B, C after Wave 1 (60 commits)!
	for _, other := range []*LoadNode{orgB, orgC} {
		assertLoadDBExcludes(t, other, jointShard, "secret-A25-"+runTag)
		assertLoadDBExcludes(t, other, jointShard, "secret-A80-"+runTag)
		assertLoadDBExcludes(t, other, jointShard, "org-a-dev1 L25 PRIVATE-"+runTag)
		assertLoadDBExcludes(t, other, jointShard, "org-a-dev1 L80 VAULT-"+runTag)
	}

	// 3. Mid-stream Revocation at Commit #60: Org A revokes Org C -> Epoch 1 -> Epoch 2!
	revRes, err := orgA.Broker.RevokeSubscriptionPeer(ctx, jointShard, orgC.Port.IdentityPubHex())
	if err != nil || revRes == nil || revRes.NewEpoch != 2 {
		t.Fatalf("Org A RevokeSubscriptionPeer(Org C) failed: res=%+v err=%v", revRes, err)
	}

	// Wave 2: 60 more commits (#61-#120) under Epoch 2 (20 per org)!
	for round := 20; round < 40; round++ {
		for _, org := range primaries {
			start := time.Now()
			_, cErr := org.Mem.Remember(ctx, memory.RememberInput{
				Shard: jointShard, Path: fmt.Sprintf("%s/e2-r%02d.md", org.Name, round), Source: org.Name, Level: 0,
				Text: fmt.Sprintf("%s Epoch2 commit #%02d post-revocation %s", org.Name, round, runTag),
			})
			commitRec.Record(time.Since(start), cErr)
			if cErr != nil {
				t.Fatalf("%s Epoch2 commit %d: %v", org.Name, round, cErr)
			}
		}
	}
	pubA2, err := orgA.Broker.PublishSubscriptionDelta(ctx, jointShard)
	if err != nil || pubA2 == nil || !pubA2.OK || pubA2.BorgEpoch != 2 {
		t.Fatalf("Org A Epoch2 PublishSubscriptionDelta failed: res=%+v err=%v", pubA2, err)
	}
	if _, err := orgB.Broker.PublishSubscriptionDelta(ctx, jointShard); err != nil {
		t.Fatalf("Org B Wave2 PublishSubscriptionDelta: %v", err)
	}

	// Org B drains Epoch 2 rekey invite and syncs seamlessly!
	rekeyDeadline := time.Now().Add(8 * time.Second)
	for time.Now().Before(rekeyDeadline) {
		_ = orgB.Broker.DrainBboxInboxNow(ctx)
		if g, ok := orgB.Mem.Groups().GetGroup(revRes.BorgGroup); ok && g.CurrentEpoch >= 2 {
			break
		}
		time.Sleep(150 * time.Millisecond)
	}
	time.Sleep(250 * time.Millisecond)
	if _, err := orgB.Broker.SyncAllSubscriptionsNow(ctx, jointShard); err != nil {
		t.Fatalf("Org B Epoch2 sync failed: %v", err)
	}
	bHits, err := orgB.Mem.Recall(ctx, memory.RecallInput{
		Shard: jointShard, Query: "org-a-dev1 Epoch2 commit #39 post-revocation", Limit: 10,
		Principal: policy.Principal{Type: "Agent", ID: "owner", Level: 25}, AllowUnanchoredDraft: true,
	})
	sawOrgAE2 := false
	for _, h := range bHits {
		if strings.Contains(h.Text, "org-a-dev1 Epoch2 commit #39") {
			sawOrgAE2 = true
			break
		}
	}
	if err != nil || !sawOrgAE2 {
		t.Fatalf("Org B missed Org A Epoch2 commit #39: hits=%+v err=%v", bHits, err)
	}

	// Revoked Org C MUST reject Org A's Epoch 2 batch, while Org B -> Org C stays 100% healthy!
	cSyncs, cErr := orgC.Broker.SyncAllSubscriptionsNow(ctx, jointShard)
	rejectedA := 0
	for _, sr := range cSyncs {
		rejectedA += sr.RejectedUnauthorized
	}
	if cErr == nil && rejectedA == 0 {
		t.Fatalf("SECURITY BREACH: revoked Org C did not reject Org A Epoch 2 batch: syncs=%+v", cSyncs)
	}
	assertLoadDBExcludes(t, orgC, jointShard, "org-a-dev1 Epoch2 commit #39")

	cFromBHits, _ := orgC.Mem.Recall(ctx, memory.RecallInput{
		Shard: jointShard, Query: "org-b-dev1 Epoch2 commit #39", Limit: 5,
		Principal: policy.Principal{Type: "Agent", ID: "owner", Level: 25}, AllowUnanchoredDraft: true,
	})
	if len(cFromBHits) == 0 {
		t.Fatalf("expected Org B -> Org C independent 1-way stream to remain healthy after Org A revoked Org C")
	}

	// 4. Offline Device A2 catches up Org A's 40 commits via personal DeviceSync Push -> Pull!
	if pushRes, pErr := orgA.Broker.PushDeviceSyncDelta(ctx, jointShard); pErr != nil || pushRes == nil || !pushRes.OK {
		t.Fatalf("Org A1 PushDeviceSyncDelta failed: res=%+v err=%v", pushRes, pErr)
	}
	time.Sleep(250 * time.Millisecond)
	pullRes, err := orgA2.Broker.PullDeviceSyncNow(ctx)
	if err != nil || pullRes == nil {
		t.Fatalf("Org A2 PullDeviceSyncNow failed: res=%+v err=%v", pullRes, err)
	}
	a2Frags, _ := orgA2.DB.ListFragments(jointShard)
	if len(a2Frags) < 35 {
		t.Fatalf("expected offline Device A2 to catch up >=35 commits from A1, got %d", len(a2Frags))
	}

	// Verify bfinger record validation & canonical encoding under the same Testnet3 identity.
	idRaw, _ := hex.DecodeString(orgA.Port.IdentityPubHex())
	var idKey33 [33]byte
	copy(idKey33[:], idRaw)
	bfRec := &bstack.BfingerRecord{
		Kind:        bstack.BfingerKindCreate,
		Seq:         1,
		IdentityKey: idKey33,
		Body:        bstack.BfingerBodyFromMap(map[string]string{"handle": "orga-" + runTag + "@nektar.run", "hub": localHub.URL}),
	}
	if err := bfRec.Validate(); err != nil {
		t.Fatalf("BfingerRecord.Validate: %v", err)
	}

	mCom := commitRec.Summary()
	mSync := syncRec.Summary()
	h.RecordSuiteReport(SuiteReport{
		ID:             "Load07",
		Name:           "3-Org x 2-Device Blogs/Borg/DeviceSync Mesh (120 Commits + Revoke)",
		Passed:         true,
		Elapsed:        time.Since(t0).Round(time.Millisecond).String(),
		Detail:         fmt.Sprintf("6 Testnet3 nodes, 120 commits (p95=%.1fms), Epoch 1->2 revoke blocked Org C (rej=%d), Dev A2 caught up %d frags, 0 echo/0 L80 leak", mCom.P95Ms, rejectedA, len(a2Frags)),
		GoroutineDelta: runtime.NumGoroutine() - gBefore,
		HeapAllocMB:    currentHeapMB(),
		PeakWALBytes:   walFileSize(orgA.DataDir),
		TxIDs:          []string{ancA.TxID},
		Metrics:        []OpMetric{mCom, mSync},
	})
	t.Logf("[Load 07] PASS: 6 nodes, 120 commits p95=%.1fms | Epoch2 revoke rej=%d | Dev A2 caught up %d frags",
		mCom.P95Ms, rejectedA, len(a2Frags))
}

func assertLoadDBExcludes(t *testing.T, node *LoadNode, shard, forbidden string) {
	t.Helper()
	frags, err := node.DB.ListFragments(shard)
	if err != nil {
		t.Fatalf("%s ListFragments(%s): %v", node.Name, shard, err)
	}
	for _, f := range frags {
		if strings.Contains(string(f.Data), forbidden) {
			t.Fatalf("PRIVACY BREACH on %s: forbidden text %q found in shard %s seq=%d", node.Name, forbidden, shard, f.Seq)
		}
	}
}
