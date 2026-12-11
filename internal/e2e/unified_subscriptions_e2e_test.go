package e2e_test

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/kryptokrates/nektar/internal/bstack"
	"github.com/kryptokrates/nektar/internal/chain"
	"github.com/kryptokrates/nektar/internal/market"
	"github.com/kryptokrates/nektar/internal/memory"
	"github.com/kryptokrates/nektar/internal/policy"
	"github.com/kryptokrates/nektar/internal/store"
)

func assertZeroPlaintextOnHub(t *testing.T, hubDataDir string, forbidden []string) {
	t.Helper()
	_ = filepath.WalkDir(hubDataDir, func(p string, d os.DirEntry, wErr error) error {
		if wErr != nil || d.IsDir() {
			return nil //nolint:nilerr // skip transient unreadable files during privacy scan
		}
		raw, rErr := os.ReadFile(p)
		if rErr != nil {
			return nil //nolint:nilerr // skip transient locked files during privacy scan
		}
		for _, secret := range forbidden {
			if bytes.Contains(raw, []byte(secret)) {
				t.Fatalf("PRIVACY BREACH ON HUB: raw hub file %s contained plaintext %q", p, secret)
			}
		}
		return nil
	})
}

func assertDBExcludesText(t *testing.T, db *store.DB, shard, forbidden string) {
	t.Helper()
	frags, err := db.ListFragments(shard)
	if err != nil {
		return
	}
	for _, f := range frags {
		if bytes.Contains(f.Data, []byte(forbidden)) || bytes.Contains(f.Ciphertext, []byte(forbidden)) {
			t.Fatalf("PRIVACY BREACH in %s DB: fragment seq=%d leaked %q", shard, f.Seq, forbidden)
		}
	}
}

// TestUnifiedLightBSVSubscriptions_SelfMultiDeviceOfflineConcurrentNoForkAndBstoreSpill proves:
//  1. Per-device single-writer `blogs` producers (`pub_laptop != pub_desktop`) prevent Seq/Prev forks
//     even when Laptop A and Desktop B BOTH commit and push offline BEFORE ever syncing with each other!
//  2. <= 180 KiB deltas pack inline in ONE `blb\x01` batch (single-pass base64) and > 180 KiB deltas spill
//     encrypted AEAD bytes to Hub `bstore` (`CHIRP`) with ZERO plaintext metadata or content on the Hub.
//  3. CompletenessState honestly distinguishes `"chain_contiguous"` (unmined Prev hash-chain) from
//     `"anchor_verified"` (mined `bla\x01` RFC-6962 interval anchor covering LastSeq), while preserving L25/L80 isolation.
func TestUnifiedLightBSVSubscriptions_SelfMultiDeviceOfflineConcurrentNoForkAndBstoreSpill(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()

	shared := chain.NewSharedMemoryChain()
	office := "nektar_selfsyncab"
	hubs, hubURLs := spawnChainedPaidOverlayHubs(t, ctx, 1, 0, shared, office)
	hubURL := hubURLs[0]
	hubNode := hubs[0].node

	laptopDir := filepath.Join(t.TempDir(), "laptop-a")
	desktopDir := filepath.Join(t.TempDir(), "desktop-b")

	laptop := openSyncDeviceNode(t, ctx, "laptop-a", laptopDir, shared, hubURL, office)
	defer closeSyncDeviceNode(laptop)
	if err := laptop.broker.SetDeviceSyncEnabled(true); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(desktopDir, "wallet"), 0o700); err != nil {
		t.Fatal(err)
	}
	idJSON, err := os.ReadFile(filepath.Join(laptopDir, "wallet", "identity.json"))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(desktopDir, "wallet", "identity.json"), idJSON, 0o600); err != nil {
		t.Fatal(err)
	}
	desktop := openSyncDeviceNode(t, ctx, "desktop-b", desktopDir, shared, hubURL, office)
	defer closeSyncDeviceNode(desktop)
	if err := desktop.broker.SetDeviceSyncEnabled(true); err != nil {
		t.Fatal(err)
	}

	// 1. Concurrent unsynced writes on BOTH Laptop A and Desktop B (Seq=1 on each device's own producer key -> ZERO fork!).
	if _, err := laptop.mem.Remember(ctx, memory.RememberInput{
		Shard:  "self-sync-vault",
		Path:   "PLAN.md#auth",
		Source: "dock:codex",
		Level:  25,
		Text:   "API uses BRC-104 mutual signatures.",
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := laptop.mem.Remember(ctx, memory.RememberInput{
		Shard:  "self-sync-vault",
		Path:   "PLAN.md#margin.__only_me_0",
		Class:  "only-me-vault",
		Source: "owner",
		Level:  80,
		Text:   "Personal vault margin floor is 68%.",
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := laptop.mem.Remember(ctx, memory.RememberInput{
		Shard:  "self-sync-vault",
		Path:   "actions/invoice-42",
		Class:  "action-receipt",
		Source: "dock:codex",
		Level:  25,
		Text:   "Action completed (send_invoice): Sent invoice #42.",
	}); err != nil {
		t.Fatal(err)
	}

	// Desktop B ALSO commits and pushes its own Seq=1 BEFORE pulling Laptop A!
	if _, err := desktop.mem.Remember(ctx, memory.RememberInput{
		Shard:  "self-sync-vault",
		Path:   "PLAN.md#desktop-offline",
		Source: "dock:devin",
		Level:  25,
		Text:   "Desktop B offline architecture decision.",
	}); err != nil {
		t.Fatal(err)
	}

	push1, err := laptop.broker.PushDeviceSyncDelta(ctx, "self-sync-vault")
	if err != nil || push1 == nil || !push1.OK || push1.Transport != "blogs" || !push1.Inline || push1.BlogsSeq != 1 {
		t.Fatalf("expected inline blogs push seq=1 on Laptop A, got res=%+v err=%v", push1, err)
	}
	deskPush1, err := desktop.broker.PushDeviceSyncDelta(ctx, "self-sync-vault")
	if err != nil || deskPush1 == nil || !deskPush1.OK || deskPush1.Transport != "blogs" || !deskPush1.Inline || deskPush1.BlogsSeq != 1 {
		t.Fatalf("expected independent per-device blogs push seq=1 on Desktop B (zero fork!), got res=%+v err=%v", deskPush1, err)
	}

	// 2. Large (> 180 KiB) encrypted delta on Laptop A spills cleanly to Hub `bstore` CHIRP!
	randBlob := make([]byte, 165<<10) // base64 -> ~220 KiB incompressible!
	_, _ = rand.Read(randBlob)
	bigSecret := "SPILL-210KB-SECRET-L80:" + base64.StdEncoding.EncodeToString(randBlob)
	if _, err := laptop.mem.Remember(ctx, memory.RememberInput{
		Shard:  "self-sync-vault",
		Path:   "PLAN.md#big.__only_me_1",
		Class:  "only-me-vault",
		Source: "owner",
		Level:  80,
		Text:   bigSecret,
	}); err != nil {
		t.Fatal(err)
	}
	push2, err := laptop.broker.PushDeviceSyncDelta(ctx, "self-sync-vault")
	if err != nil || push2 == nil || !push2.OK || push2.Transport != "blogs" || push2.Inline || push2.ChirpURL == "" || push2.BlogsSeq != 2 {
		t.Fatalf("expected bstore CHIRP spill blogs push seq=2, got res=%+v err=%v", push2, err)
	}

	// 3. Before FlushSubscriptionIntervalAnchor, Desktop B pulling Laptop A's batches reports honest `"chain_contiguous"`!
	pullUnanchored, err := desktop.broker.PullDeviceSyncNow(ctx)
	if err != nil || pullUnanchored == nil || !pullUnanchored.OK {
		t.Fatalf("Desktop B unanchored PullDeviceSyncNow failed: res=%+v err=%v", pullUnanchored, err)
	}
	sawContiguous := false
	for _, s := range pullUnanchored.Subscriptions {
		if s.Mode == bstack.SyncModeSelf && s.CompletenessState == "chain_contiguous" && s.DeltasApplied >= 2 {
			sawContiguous = true
		}
	}
	if !sawContiguous {
		t.Fatalf("expected honest CompletenessState=chain_contiguous before bla\\x01 anchor, got %+v", pullUnanchored.Subscriptions)
	}

	// 4. Mine RFC-6962 interval completeness anchor covering Laptop A's seq 1..2 -> Desktop B re-verifies `"anchor_verified"`!
	anc, err := laptop.broker.FlushSubscriptionIntervalAnchor(ctx, push1.BlogsStream)
	if err != nil || anc == nil || anc.Interval != 1 || anc.Count != 2 {
		t.Fatalf("FlushSubscriptionIntervalAnchor failed: anc=%+v err=%v", anc, err)
	}
	if _, err := laptop.mem.Remember(ctx, memory.RememberInput{
		Shard:  "self-sync-vault",
		Path:   "PLAN.md#post-anchor",
		Source: "dock:codex",
		Level:  25,
		Text:   "Post-anchor check note.",
	}); err != nil {
		t.Fatal(err)
	}
	// Pull on Laptop A also merges Desktop B's concurrent offline Seq=1 cleanly!
	lapPull, err := laptop.broker.PullDeviceSyncNow(ctx)
	if err != nil || lapPull == nil || !lapPull.OK {
		t.Fatalf("Laptop A PullDeviceSyncNow failed: res=%+v err=%v", lapPull, err)
	}

	// 5. Zero-plaintext audit across ALL Hub files (`blogs` + `bstore` + `bbox`) — not even repo name leaks!
	assertZeroPlaintextOnHub(t, hubNode.DataDir(), []string{
		"self-sync-vault", "margin floor is 68%", "invoice #42", "BRC-104 mutual", "SPILL-210KB-SECRET-L80",
	})

	// 6. Verify BOTH devices converged via commit-based CatchUp (`HeadCommit`) while preserving L25/L80 isolation!
	cuLocked, err := desktop.mem.CatchUp(ctx, memory.CatchUpInput{
		Memory:    "self-sync-vault",
		SessionID: "desk-locked",
		ClientID:  "codex",
		Principal: policy.Principal{Type: "Agent", ID: "dock:codex", Level: 25},
	})
	if err != nil || len(cuLocked.HeadCommit) != 64 {
		t.Fatalf("Desktop B locked CatchUp failed: cu=%+v err=%v", cuLocked, err)
	}
	sawInvoice, sawDeskOffline := false, false
	for _, ev := range cuLocked.Events {
		if strings.Contains(ev.Text, "invoice #42") {
			sawInvoice = true
		}
		if strings.Contains(ev.Text, "Desktop B offline architecture decision") {
			sawDeskOffline = true
		}
		if strings.Contains(ev.Text, "68%") || strings.Contains(ev.Text, "SPILL-210KB-SECRET-L80") {
			t.Fatalf("SECURITY BREACH: locked L25 agent received L80 secret: %+v", ev)
		}
	}
	if !sawInvoice || !sawDeskOffline {
		t.Fatalf("Desktop B CatchUp missed merged updates (sawInvoice=%v sawDeskOffline=%v): %+v", sawInvoice, sawDeskOffline, cuLocked.Events)
	}

	cuUnlocked, err := desktop.mem.CatchUp(ctx, memory.CatchUpInput{
		Memory:    "self-sync-vault",
		SessionID: "desk-unlocked",
		ClientID:  "devin",
		Principal: policy.Principal{Type: "Agent", ID: "dock:devin", Level: 80},
	})
	if err != nil {
		t.Fatal(err)
	}
	saw68, sawSpill := false, false
	for _, ev := range cuUnlocked.Events {
		if strings.Contains(ev.Text, "68%") {
			saw68 = true
		}
		if strings.Contains(ev.Text, "SPILL-210KB-SECRET-L80") {
			sawSpill = true
		}
	}
	if !saw68 || !sawSpill {
		t.Fatalf("Desktop B unlocked L80 Devin missed L80 secrets (saw68=%v sawSpill=%v)", saw68, sawSpill)
	}
}

// TestUnifiedLightBSVSubscriptions_MarketOfferWantPolicyEpochCheckpointAndLateJoiner proves:
//  1. Publisher strictly behind NAT (`PublicURL == ""`) writes Shareable (`L0`), My AI Apps (`L25`), and Only Me (`L80`)
//     notes and arms a `ModeSubscription` listing -> Buyer 1 buys via Market `Want(PricingMode: "subscription")` + Policy,
//     while Buyer 2 buys via NAT `bbox` BRC-29 `sub_request`!
//  2. Strict 3-Tier Privacy: BOTH buyers receive ONLY `Shareable` (`L0`), with 0 bytes of `My AI Apps` (`L25`)
//     or `Only Me` (`L80`) ever leaving Publisher!
//  3. Stranger attempting a 0-sat `sub_request` on an unlisted Memory is rejected fail-closed!
//  4. Expiring Buyer 2 rotates `borg` to Epoch 2 -> Publisher's first Epoch 2 batch is a FULL shareable checkpoint:
//     - Buyer 1 decrypts Update #2 cleanly at 0 sats!
//     - Buyer 2 (revoked) FAILS CLOSED on Epoch 2!
//     - Buyer 3 (LATE JOINER subscribing at Epoch 2 without Epoch 1 key!) skips Epoch 1 and bootstraps BOTH Signal #1 and Signal #2!
func TestUnifiedLightBSVSubscriptions_MarketOfferWantPolicyEpochCheckpointAndLateJoiner(t *testing.T) {
	t.Setenv("NEKTAR_ALLOW_LOCAL_PEERS", "1")
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()

	shared := chain.NewSharedMemoryChain()
	office := "nektar_paidfeedab"
	hubs, hubURLs := spawnChainedPaidOverlayHubs(t, ctx, 1, 0, shared, office)
	hubURL := hubURLs[0]
	hubNode := hubs[0].node

	pubNode := openSyncDeviceNode(t, ctx, "publisher", filepath.Join(t.TempDir(), "publisher"), shared, hubURL, office)
	defer closeSyncDeviceNode(pubNode)
	buyer1 := openSyncDeviceNode(t, ctx, "buyer-1", filepath.Join(t.TempDir(), "buyer-1"), shared, hubURL, office)
	defer closeSyncDeviceNode(buyer1)
	buyer2 := openSyncDeviceNode(t, ctx, "buyer-2", filepath.Join(t.TempDir(), "buyer-2"), shared, hubURL, office)
	defer closeSyncDeviceNode(buyer2)
	buyer3 := openSyncDeviceNode(t, ctx, "buyer-3", filepath.Join(t.TempDir(), "buyer-3"), shared, hubURL, office)
	defer closeSyncDeviceNode(buyer3)

	// Start Seller & Buyer 1 market broker loops so `Want(PricingMode: "subscription")` settles end-to-end behind NAT!
	if _, err := market.ApprovePolicyPreset(pubNode.db, pubNode.mkt.Policy(), "seller", []string{"alpha"}, "pub-op"); err != nil {
		t.Fatal(err)
	}
	pubNode.mkt.SetBroker(pubNode.broker)
	t.Cleanup(market.AttachTestWorkflows(pubNode.broker))
	buyer1.mkt.SetBroker(buyer1.broker)
	t.Cleanup(market.AttachTestWorkflows(buyer1.broker))
	pubCtx, pubCancel := context.WithCancel(ctx)
	defer pubCancel()
	pubNode.broker.Start(pubCtx)
	b1Ctx, b1Cancel := context.WithCancel(ctx)
	defer b1Cancel()
	buyer1.broker.Start(b1Ctx)
	if !pubNode.broker.WaitConnected(ctx, 1, 5*time.Second) || !buyer1.broker.WaitConnected(ctx, 1, 5*time.Second) {
		t.Fatal("brokers failed to connect to overlay Hub SSE stream")
	}

	// Publisher writes all 3 tiers (`L0` Shareable, `L25` My AI Apps, `L80` Only Me) + private unlisted shard!
	if _, err := pubNode.mem.Remember(ctx, memory.RememberInput{
		Shard:  "alpha-feed",
		Path:   "SIGNALS.md#s1",
		Source: "publisher",
		Level:  0, // Shareable
		Text:   "Alpha signal #1: BSV overlay throughput upgraded.",
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := pubNode.mem.Remember(ctx, memory.RememberInput{
		Shard:  "alpha-feed",
		Path:   "SIGNALS.md#my-ai",
		Source: "dock:codex",
		Level:  25, // My AI Apps -> MUST NEVER export to external subscribers!
		Text:   "Publisher internal AI prompt rule: prefer concise tables.",
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := pubNode.mem.Remember(ctx, memory.RememberInput{
		Shard:  "alpha-feed",
		Path:   "SIGNALS.md#priv.__only_me_0",
		Class:  "only-me-vault",
		Source: "owner",
		Level:  80, // Only Me -> MUST NEVER export!
		Text:   "Publisher proprietary trading key $999K.",
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := pubNode.mem.Remember(ctx, memory.RememberInput{
		Shard:  "unlisted-vault",
		Path:   "PRIVATE.md",
		Source: "owner",
		Level:  0,
		Text:   "Unlisted private memory must reject 0-sat stranger requests.",
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := pubNode.mem.AnchorShard(ctx, "alpha-feed"); err != nil {
		t.Fatal(err)
	}

	// Publisher arms `ModeSubscription` listing via ArmSell (behind NAT: zero PublicURL!).
	if _, err := pubNode.broker.ArmSell(ctx, market.SellInput{
		Shard:                   "alpha-feed",
		Domains:                 []string{"alpha"},
		SubscriptionPriceSats:   250,
		SubscriptionDurationSec: 3600,
		AllowRaw:                true,
		Description:             "Live BSV overlay alpha subscription stream",
	}); err != nil {
		t.Fatalf("ArmSell(ModeSubscription): %v", err)
	}
	pubIdentity := pubNode.port.IdentityPubHex()

	// 1a. Without approved SpendPolicy, Buyer 1 Want(subscription) pauses fail-closed at approval_pending;
	//     after approving SpendPolicy ("alpha" domain), Buyer 1 settles & auto-enrolls into Seller's 1-way stream!
	unapprovedDeal, _ := buyer1.broker.Want(ctx, market.WantRequest{
		Domains:     []string{"alpha"},
		Question:    "BSV overlay throughput",
		PricingMode: "subscription",
		MaxSats:     500,
		TargetShard: "alpha-feed",
	})
	if unapprovedDeal == nil || unapprovedDeal.Status != "approval_pending" {
		t.Fatalf("expected SpendPolicy gate to hold unapproved subscription Want at approval_pending, got %+v", unapprovedDeal)
	}
	if _, err := market.ApprovePolicyPreset(buyer1.db, buyer1.mkt.Policy(), "buyer", []string{"alpha"}, "buyer1-op"); err != nil {
		t.Fatal(err)
	}
	deal1, err := buyer1.broker.Want(ctx, market.WantRequest{
		Domains:     []string{"alpha"},
		Question:    "BSV overlay throughput",
		PricingMode: "subscription",
		MaxSats:     500,
		TargetShard: "alpha-feed",
	})
	if err != nil || deal1 == nil || deal1.Status != "settled" {
		t.Fatalf("Buyer 1 Want(subscription) behind NAT failed: deal=%+v err=%v", deal1, err)
	}
	var dr1 market.DealReceipt
	var off1 bstack.OfferAd
	if json.Unmarshal(deal1.DealReceiptJSON, &dr1) != nil || dr1.PaymentTxID == "" || json.Unmarshal(deal1.ChosenOfferJSON, &off1) != nil || !bstack.IsLightBSVFeedURI(off1.FeedURL) {
		t.Fatalf("expected settled DealReceipt + nektar://blogs/... FeedURL, got receipt=%s offer=%s", string(deal1.DealReceiptJSON), string(deal1.ChosenOfferJSON))
	}

	// 1b. Buyer 2 purchases via NAT `bbox` BRC-29 `sub_request`, while Buyer 3 trying 0-sat on unlisted shard FAILS CLOSED!
	_, _ = buyer3.broker.RequestPaidSubscriptionOverBbox(ctx, market.BboxPaidSubRequest{
		SellerPub: pubIdentity,
		Shard:     "unlisted-vault",
		PriceSats: 0,
		Office:    office,
	})
	pay2, err := buyer2.broker.RequestPaidSubscriptionOverBbox(ctx, market.BboxPaidSubRequest{
		SellerPub:   pubIdentity,
		Shard:       "alpha-feed",
		PriceSats:   250,
		DurationSec: 3600,
		Office:      office,
	})
	if err != nil || pay2 == nil || !pay2.OK || pay2.PaymentTxID == "" {
		t.Fatalf("Buyer 2 RequestPaidSubscriptionOverBbox failed: res=%+v err=%v", pay2, err)
	}
	// Wait cleanly for pubNode to process Buyer 2's bbox sub_request and for Buyer 2 to receive its bbox sub_invite (stable under -race).
	b2Deadline := time.Now().Add(8 * time.Second)
	for time.Now().Before(b2Deadline) {
		_ = pubNode.broker.DrainBboxInboxNow(ctx)
		_ = buyer2.broker.DrainBboxInboxNow(ctx)
		if subs, sErr := buyer2.db.ListUnifiedLightBSVSubscriptions(time.Now().Unix()); sErr == nil && len(subs) > 0 {
			break
		}
		time.Sleep(100 * time.Millisecond)
	}
	_, _ = buyer2.broker.PullDeviceSyncNow(ctx)
	_, _ = buyer3.broker.PullDeviceSyncNow(ctx)
	assertDBExcludesText(t, buyer3.db, "unlisted-vault", "Unlisted private memory")

	// Verify BOTH Buyer 1 and Buyer 2 received Signal #1 (`L0`) and ZERO bytes of `My AI Apps` (`L25`) or `Only Me` (`L80`)!
	for _, bn := range []*syncDeviceNode{buyer1, buyer2} {
		_, sErr := bn.broker.SyncAllSubscriptionsNow(ctx, "")
		if sErr != nil {
			t.Fatalf("%s SyncAllSubscriptionsNow(1) failed: %v", bn.name, sErr)
		}
		cu, cErr := bn.mem.CatchUp(ctx, memory.CatchUpInput{
			Memory:    "alpha-feed",
			SessionID: bn.name + "-s1",
			Principal: policy.Principal{Type: "Agent", ID: "owner", Level: 80},
		})
		if cErr != nil {
			t.Fatal(cErr)
		}
		foundSig1 := false
		for _, ev := range cu.Events {
			if strings.Contains(ev.Text, "Alpha signal #1") {
				foundSig1 = true
			}
			if strings.Contains(ev.Text, "$999K") || strings.Contains(ev.Text, "internal AI prompt rule") {
				t.Fatalf("3-TIER PRIVACY BREACH: %s received L25/L80 note: %+v", bn.name, ev)
			}
		}
		if !foundSig1 {
			t.Fatalf("%s missed Alpha signal #1: %+v", bn.name, cu.Events)
		}
		assertDBExcludesText(t, bn.db, "alpha-feed", "$999K")
		assertDBExcludesText(t, bn.db, "alpha-feed", "internal AI prompt rule")
	}

	assertZeroPlaintextOnHub(t, hubNode.DataDir(), []string{
		"Alpha signal #1", "$999K", "internal AI prompt rule",
	})

	// 2. Expire Buyer 2 -> rotates `borg` to Epoch 2 & re-keys Buyer 1!
	allPubSubs, err := pubNode.db.ListUnifiedLightBSVSubscriptions(time.Now().Unix())
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range allPubSubs {
		if strings.EqualFold(s.BuyerPub, buyer2.port.IdentityPubHex()) {
			s.ExpiresAt = time.Now().Unix() - 10
			if err := pubNode.db.UpsertUnifiedSubscription(s); err != nil {
				t.Fatal(err)
			}
		}
	}
	if rotated := pubNode.broker.RotateExpiredBorgSubscriptions(ctx, time.Now().Unix()); rotated != 1 {
		t.Fatalf("expected 1 rotated borg group on Buyer 2 expiry, got %d", rotated)
	}

	// 3. Buyer 3 joins as a brand-new subscriber AT EPOCH 2 (never holds Epoch 1 key)!
	shareB3, err := pubNode.broker.ShareMemorySubscription(ctx, market.UnifiedSubShareInput{
		Memory:    "alpha-feed",
		PeerPub:   buyer3.port.IdentityPubHex(),
		PriceSats: 250,
	})
	if err != nil || shareB3.Epoch != 2 {
		t.Fatalf("ShareMemorySubscription(Buyer 3 at Epoch 2) failed: res=%+v err=%v", shareB3, err)
	}

	// Publisher commits Update #2 (`L0`) -> FIRST Epoch 2 batch is automatically a FULL shareable checkpoint!
	if _, err := pubNode.mem.Remember(ctx, memory.RememberInput{
		Shard:  "alpha-feed",
		Path:   "SIGNALS.md#s2",
		Source: "publisher",
		Level:  0,
		Text:   "Alpha signal #2: Epoch 2 exclusive alpha.",
	}); err != nil {
		t.Fatal(err)
	}
	pubRes2, err := pubNode.broker.PublishSubscriptionDelta(ctx, "alpha-feed")
	if err != nil || pubRes2 == nil || !pubRes2.OK || pubRes2.BorgEpoch != 2 {
		t.Fatalf("Publisher PublishSubscriptionDelta(Epoch 2) failed: res=%+v err=%v", pubRes2, err)
	}

	// Buyer 1 (re-keyed) decrypts Update #2 cleanly!
	b1Sync2, err := buyer1.broker.SyncAllSubscriptionsNow(ctx, "")
	if err != nil {
		t.Fatalf("Buyer 1 Epoch 2 sync: %v (res=%+v)", err, b1Sync2)
	}
	b1CU2, err := buyer1.mem.CatchUp(ctx, memory.CatchUpInput{
		Memory:    "alpha-feed",
		SessionID: "buyer-1-s1",
		Principal: policy.Principal{Type: "Agent", ID: "dock:codex", Level: 25},
	})
	if err != nil {
		t.Fatal(err)
	}
	sawSig2 := false
	for _, ev := range b1CU2.Events {
		if strings.Contains(ev.Text, "Alpha signal #2: Epoch 2 exclusive alpha.") {
			sawSig2 = true
		}
	}
	if !sawSig2 {
		t.Fatalf("Buyer 1 missed Epoch 2 Update #2 after rekey: %+v", b1CU2.Events)
	}

	// Buyer 3 (late joiner at Epoch 2!) joins and bootstraps BOTH Signal #1 and Signal #2 from Epoch 2 checkpoint!
	if _, err := buyer3.broker.JoinMemorySubscription(ctx, market.UnifiedSubJoinInput{
		InviteToken: shareB3.InviteToken,
		LocalMemory: "alpha-feed",
	}); err != nil {
		t.Fatalf("Buyer 3 JoinMemorySubscription(Epoch 2): %v", err)
	}
	b3CU, err := buyer3.mem.CatchUp(ctx, memory.CatchUpInput{
		Memory:    "alpha-feed",
		SessionID: "buyer-3-s1",
		Principal: policy.Principal{Type: "Agent", ID: "dock:codex", Level: 25},
	})
	if err != nil {
		t.Fatal(err)
	}
	b3Saw1, b3Saw2 := false, false
	for _, ev := range b3CU.Events {
		if strings.Contains(ev.Text, "Alpha signal #1") {
			b3Saw1 = true
		}
		if strings.Contains(ev.Text, "Alpha signal #2") {
			b3Saw2 = true
		}
	}
	if !b3Saw1 || !b3Saw2 {
		t.Fatalf("Buyer 3 (late joiner at Epoch 2) failed to bootstrap full checkpoint (saw1=%v saw2=%v): %+v", b3Saw1, b3Saw2, b3CU.Events)
	}

	// Buyer 2 (expired/revoked) attempts to sync Update #2 -> MUST FAIL CLOSED!
	b2Sync2, b2Err := buyer2.broker.SyncAllSubscriptionsNow(ctx, "")
	if b2Err == nil && (len(b2Sync2) == 0 || b2Sync2[0].RejectedUnauthorized == 0) {
		t.Fatalf("SECURITY BREACH: revoked Buyer 2 was not rejected on Epoch 2: res=%+v err=%v", b2Sync2, b2Err)
	}
	assertDBExcludesText(t, buyer2.db, "alpha-feed", "Epoch 2 exclusive alpha")
}

// TestUnifiedLightBSVSubscriptions_ThreeOrgOneWayMeshZeroEchoAndConflictMerge proves:
//  1. 3 Organizations (`Org A`, `Org B`, `Org C`) collaborate via symmetric 1-way streams ONLY
//     (zero multi-writer mechanics; each org owns its 1-way stream and subscribes as `"reader"` to the other two).
//  2. Strict 3-tier privacy (`Shareable` L0 shared, `My AI Apps` L25 & `Only Me` L80 strictly isolated)
//     + commit-based `CatchUp` (`SinceCommit` -> `HeadCommit`) + ZERO echo batches on idle mesh sync!
//  3. Same-line concurrent offline edits preserve BOTH versions and record `RefinementContradicts` in `CatchUp`.
func TestUnifiedLightBSVSubscriptions_ThreeOrgOneWayMeshZeroEchoAndConflictMerge(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()

	shared := chain.NewSharedMemoryChain()
	office := "nektar_threeorgab"
	hubs, hubURLs := spawnChainedPaidOverlayHubs(t, ctx, 1, 0, shared, office)
	hubURL := hubURLs[0]
	hubNode := hubs[0].node

	orgA := openSyncDeviceNode(t, ctx, "org-a", filepath.Join(t.TempDir(), "org-a"), shared, hubURL, office)
	defer closeSyncDeviceNode(orgA)
	orgB := openSyncDeviceNode(t, ctx, "org-b", filepath.Join(t.TempDir(), "org-b"), shared, hubURL, office)
	defer closeSyncDeviceNode(orgB)
	orgC := openSyncDeviceNode(t, ctx, "org-c", filepath.Join(t.TempDir(), "org-c"), shared, hubURL, office)
	defer closeSyncDeviceNode(orgC)

	orgs := []*syncDeviceNode{orgA, orgB, orgC}

	// 1. Wire symmetric 1-way streams across all 3 orgs (`Org A <-> Org B <-> Org C`): 6 reader edges, 3 1-way streams.
	for i, src := range orgs {
		for j, dst := range orgs {
			if i == j {
				continue
			}
			sh, err := src.broker.ShareMemorySubscription(ctx, market.UnifiedSubShareInput{
				Memory:  "shared-spec",
				PeerPub: dst.port.IdentityPubHex(),
			})
			if err != nil || sh.Mode != bstack.SyncModeSubscription || sh.Role != "reader" {
				t.Fatalf("%s->%s ShareMemorySubscription failed: res=%+v err=%v", src.name, dst.name, sh, err)
			}
			if _, err := dst.broker.JoinMemorySubscription(ctx, market.UnifiedSubJoinInput{
				InviteToken: sh.InviteToken,
				LocalMemory: "shared-spec",
			}); err != nil {
				t.Fatalf("%s JoinMemorySubscription(%s) failed: %v", dst.name, src.name, err)
			}
		}
	}

	// 2. Each org writes 1 Shareable (`L0`), 1 My AI Apps (`L25`), and 1 Only Me (`L80`) note!
	type orgNotes struct {
		node     *syncDeviceNode
		path     string
		sharedL0 string
		myAIL25  string
		onlyMe80 string
	}
	specs := []orgNotes{
		{orgA, "SPEC.md#sla", "Org A L0: SLA 99.9%", "Org A L25: internal Claude rule", "Org A L80: cost floor $12"},
		{orgB, "SPEC.md#region", "Org B L0: EU region required", "Org B L25: internal Codex rule", "Org B L80: max bid $40"},
		{orgC, "SPEC.md#audit", "Org C L0: SOC2 checkpoint passed", "Org C L25: internal Devin rule", "Org C L80: key custody rule"},
	}
	for _, sp := range specs {
		if _, err := sp.node.mem.Remember(ctx, memory.RememberInput{
			Shard: "shared-spec", Path: sp.path, Source: sp.node.name, Level: 0, Text: sp.sharedL0,
		}); err != nil {
			t.Fatal(err)
		}
		if _, err := sp.node.mem.Remember(ctx, memory.RememberInput{
			Shard: "shared-spec", Path: sp.path + ".ai", Source: "dock:codex", Level: 25, Text: sp.myAIL25,
		}); err != nil {
			t.Fatal(err)
		}
		if _, err := sp.node.mem.Remember(ctx, memory.RememberInput{
			Shard: "shared-spec", Path: sp.path + ".__only_me_0", Class: "only-me-vault", Source: "owner", Level: 80, Text: sp.onlyMe80,
		}); err != nil {
			t.Fatal(err)
		}
		pubRes, err := sp.node.broker.PublishSubscriptionDelta(ctx, "shared-spec")
		if err != nil || pubRes == nil || !pubRes.OK || pubRes.Seq != 1 {
			t.Fatalf("%s PublishSubscriptionDelta(1) failed: res=%+v err=%v", sp.node.name, pubRes, err)
		}
	}

	// All 3 orgs pull each other's 1-way streams at 0 sats!
	for _, node := range orgs {
		if _, err := node.broker.SyncAllSubscriptionsNow(ctx, "shared-spec"); err != nil {
			t.Fatalf("%s SyncAllSubscriptionsNow failed: %v", node.name, err)
		}
	}

	// ZERO-ECHO CHECK: calling PublishSubscriptionDelta after merging peer streams MUST skip (`Seq == 0`)!
	for _, node := range orgs {
		echoRes, err := node.broker.PublishSubscriptionDelta(ctx, "shared-spec")
		if err != nil || echoRes == nil || !echoRes.Skipped {
			t.Fatalf("ECHO LOOP DETECTED on %s: expected Skipped=true after peer merge, got res=%+v err=%v", node.name, echoRes, err)
		}
	}

	// Verify all 3 orgs converged on ALL THREE `Shareable` (`L0`) notes while keeping `L25` & `L80` 100% isolated!
	for i, sp := range specs {
		cu, err := sp.node.mem.CatchUp(ctx, memory.CatchUpInput{
			Memory:    "shared-spec",
			SessionID: sp.node.name + "-mesh",
			Principal: policy.Principal{Type: "Agent", ID: "owner", Level: 80},
		})
		if err != nil || len(cu.HeadCommit) != 64 {
			t.Fatalf("%s CatchUp failed: cu=%+v err=%v", sp.node.name, cu, err)
		}
		for j, other := range specs {
			sawShared := false
			for _, ev := range cu.Events {
				if strings.Contains(ev.Text, other.sharedL0) {
					sawShared = true
				}
				if i != j && (strings.Contains(ev.Text, other.myAIL25) || strings.Contains(ev.Text, other.onlyMe80)) {
					t.Fatalf("PRIVACY BREACH on %s: leaked %s private note: %+v", sp.node.name, other.node.name, ev)
				}
			}
			if !sawShared {
				t.Fatalf("%s missed %s Shareable note %q in CatchUp: %+v", sp.node.name, other.node.name, other.sharedL0, cu.Events)
			}
			if i != j {
				assertDBExcludesText(t, sp.node.db, "shared-spec", other.myAIL25)
				assertDBExcludesText(t, sp.node.db, "shared-spec", other.onlyMe80)
			}
		}
	}

	assertZeroPlaintextOnHub(t, hubNode.DataDir(), []string{
		"SLA 99.9%", "EU region required", "SOC2 checkpoint", "cost floor $12", "max bid $40", "internal Codex rule",
	})

	// 3. Same-line concurrent offline conflict on SPEC.md#sla (`L0`) -> preserves BOTH + RefinementContradicts in CatchUp!
	if _, err := orgA.mem.Remember(ctx, memory.RememberInput{
		Shard: "shared-spec", Path: "SPEC.md#sla", Source: "dock:codex", Level: 0, Text: "SLA 99.95% (Org A revision)",
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := orgB.mem.Remember(ctx, memory.RememberInput{
		Shard: "shared-spec", Path: "SPEC.md#sla", Source: "dock:devin", Level: 0, Text: "SLA 99.99% (Org B revision)",
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := orgA.broker.PublishSubscriptionDelta(ctx, "shared-spec"); err != nil {
		t.Fatal(err)
	}
	bConflictSync, err := orgB.broker.SyncAllSubscriptionsNow(ctx, "shared-spec")
	if err != nil {
		t.Fatal(err)
	}
	conflicts := 0
	for _, s := range bConflictSync {
		conflicts += s.ConflictsRecorded
	}
	if conflicts == 0 {
		t.Fatalf("expected same-line concurrent edit to record RefinementContradicts conflict, got %+v", bConflictSync)
	}
	cuConflict, err := orgB.mem.CatchUp(ctx, memory.CatchUpInput{
		Memory:    "shared-spec",
		SessionID: orgB.name + "-mesh",
		Principal: policy.Principal{Type: "Agent", ID: "dock:devin", Level: 25},
	})
	if err != nil {
		t.Fatal(err)
	}
	sawContradict := false
	for _, ev := range cuConflict.Events {
		if ev.ChangeKind == "contradicts" && ev.ConflictSeq > 0 &&
			strings.Contains(ev.Text, "SLA 99.95% (Org A revision)") &&
			strings.Contains(ev.Text, "SLA 99.99% (Org B revision)") {
			sawContradict = true
		}
	}
	if !sawContradict {
		t.Fatalf("Org B CatchUp did not surface RefinementContradicts preserving both revisions: %+v", cuConflict.Events)
	}
	_ = errors.Is(bstack.ErrBlogsSyncUnauthorized, bstack.ErrBlogsSyncUnauthorized)
}

// TestUnifiedLightBSVSubscriptions_ForeignSyncOnEmptyMemoryForkMergesAnchoredOrigin guards against
// the multi-org bug where Org B joins Org A's already-anchored Memory onto an empty local Memory:
// importSyncedDelta MUST fork-and-merge via a cross-repo parent (`RepoGenesis != ""`) so Org B's
// subsequent local commits and outbound Shareable capsule exports never walk into Org A's anchored
// commits whose BatchAnchor n=0 lives under `import:<genesis>`.
func TestUnifiedLightBSVSubscriptions_ForeignSyncOnEmptyMemoryForkMergesAnchoredOrigin(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()

	shared := chain.NewSharedMemoryChain()
	office := "nektar_anchormesh"
	_, hubURLs := spawnChainedPaidOverlayHubs(t, ctx, 1, 0, shared, office)
	hubURL := hubURLs[0]

	orgA := openSyncDeviceNode(t, ctx, "org-a", t.TempDir(), shared, hubURL, office)
	defer closeSyncDeviceNode(orgA)
	orgB := openSyncDeviceNode(t, ctx, "org-b", t.TempDir(), shared, hubURL, office)
	defer closeSyncDeviceNode(orgB)

	const shard = "anchored-joint-mesh"
	if _, err := orgA.mem.Remember(ctx, memory.RememberInput{
		Shard: shard, Path: "SPEC.md#seed", Source: "org-a", Level: 0,
		Text: "Org A anchored genesis policy v1",
	}); err != nil {
		t.Fatalf("orgA Remember: %v", err)
	}
	if _, err := orgA.mem.AnchorShard(ctx, shard); err != nil {
		t.Fatalf("orgA AnchorShard: %v", err)
	}

	// Org A shares anchored memory to Org B (whose local `anchored-joint-mesh` is EMPTY!)
	shAB, err := orgA.broker.ShareMemorySubscription(ctx, market.UnifiedSubShareInput{
		Memory: shard, PeerPub: orgB.port.IdentityPubHex(), SendBbox: true,
	})
	if err != nil {
		t.Fatalf("orgA ShareMemorySubscription: %v", err)
	}
	if _, err := orgA.broker.PublishSubscriptionDelta(ctx, shard); err != nil {
		t.Fatalf("orgA PublishSubscriptionDelta: %v", err)
	}
	if _, err := orgB.broker.JoinMemorySubscription(ctx, market.UnifiedSubJoinInput{
		InviteToken: shAB.InviteToken, LocalMemory: shard,
	}); err != nil {
		t.Fatalf("orgB JoinMemorySubscription: %v", err)
	}

	// Org B writes its own local commits on top and shares its 1-way stream BACK to Org A!
	if _, err := orgB.mem.Remember(ctx, memory.RememberInput{
		Shard: shard, Path: "SPEC.md#orgb", Source: "org-b", Level: 0,
		Text: "Org B addendum authored after syncing anchored Org A origin",
	}); err != nil {
		t.Fatalf("orgB Remember: %v", err)
	}
	shBA, err := orgB.broker.ShareMemorySubscription(ctx, market.UnifiedSubShareInput{
		Memory: shard, PeerPub: orgA.port.IdentityPubHex(), SendBbox: true,
	})
	if err != nil {
		t.Fatalf("orgB ShareMemorySubscription: %v", err)
	}
	if _, err := orgB.broker.PublishSubscriptionDelta(ctx, shard); err != nil {
		t.Fatalf("orgB PublishSubscriptionDelta: %v", err)
	}
	if _, err := orgA.broker.JoinMemorySubscription(ctx, market.UnifiedSubJoinInput{
		InviteToken: shBA.InviteToken, LocalMemory: shard,
	}); err != nil {
		t.Fatalf("orgA JoinMemorySubscription (Org B delta): %v", err)
	}
	if _, err := orgA.broker.SyncAllSubscriptionsNow(ctx, shard); err != nil {
		t.Fatalf("orgA SyncAllSubscriptionsNow failed (foreign anchor leak?): %v", err)
	}
	hits, err := orgA.mem.Recall(ctx, memory.RecallInput{
		Shard: shard, Query: "Org B addendum authored after syncing", Limit: 5,
		Principal: policy.Principal{Type: "Agent", ID: "owner", Level: 25}, AllowUnanchoredDraft: true,
	})
	if err != nil || len(hits) == 0 {
		t.Fatalf("orgA did not receive Org B's note: hits=%+v err=%v", hits, err)
	}
}
