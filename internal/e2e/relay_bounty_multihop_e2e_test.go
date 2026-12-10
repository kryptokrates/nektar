package e2e_test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/bsv-blockchain/go-sdk/transaction"
	"github.com/lightwebinc/bbox/boxrec"
	"github.com/lightwebinc/bcommon/carrier"

	"github.com/kryptokrates/nektar/internal/bstack"
	"github.com/kryptokrates/nektar/internal/chain"
	"github.com/kryptokrates/nektar/internal/core"
	"github.com/kryptokrates/nektar/internal/hub"
	"github.com/kryptokrates/nektar/internal/memory"
)

type paidOverlayHub struct {
	name string
	url  string
	port *chain.Port
	node *hub.Node
}

func spawnChainedPaidOverlayHubs(
	t *testing.T,
	ctx context.Context,
	count int,
	minRelayFeeSats uint64,
	shared *chain.SharedMemoryChain,
	office string,
) ([]*paidOverlayHub, []string) {
	t.Helper()
	lns := make([]net.Listener, count)
	urls := make([]string, count)
	for i := range count {
		ln, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatalf("listen paid hub %d: %v", i+1, err)
		}
		lns[i] = ln
		urls[i] = "http://" + ln.Addr().String()
	}

	out := make([]*paidOverlayHub, count)
	for i := range count {
		dir := filepath.Join(t.TempDir(), fmt.Sprintf("paid_hub_%d", i+1))
		port, pErr := chain.Open(ctx, chain.Config{
			Network:           "memory",
			DataDir:           filepath.Join(dir, "wallet"),
			SharedMemoryChain: shared,
			SpendGuard: core.SpendGuardOpts{
				StatePath:       filepath.Join(dir, "spend-guard.json"),
				MaxFeeSatsPerTx: 50_000,
				MaxSpendSatsDay: 5_000_000,
			},
		})
		if pErr != nil {
			t.Fatalf("paid hub %d chain.Open: %v", i+1, pErr)
		}
		payoutPKH, fErr := port.FundPKH(ctx)
		if fErr != nil {
			_ = port.Close()
			t.Fatalf("paid hub %d FundPKH: %v", i+1, fErr)
		}

		var peers []string
		if i > 0 {
			peers = append(peers, urls[i-1])
		}
		if i+1 < count {
			peers = append(peers, urls[i+1])
		}
		node, nErr := hub.NewNode(hub.Config{
			Network:         "memory",
			DataDir:         filepath.Join(dir, "overlay_host"),
			ChainTracker:    shared,
			Wallet:          port.WalletInterface(),
			EnableFinger:    true,
			EnableBbox:      true,
			EnableBlogs:     true,
			EnableBstore:    true,
			GASPPeers:       peers,
			GASPInterval:    0,
			MinRelayFeeSats: minRelayFeeSats,
			RelayPayoutPKH:  payoutPKH,
			RelayBroadcaster: func(bCtx context.Context, claimTx *transaction.Transaction, _ uint64) error {
				if _, err := port.SubmitCovenantTx(bCtx, claimTx); err != nil {
					return err
				}
				_, _ = port.AdoptReceived(bCtx, claimTx)
				return nil
			},
			Getenv: func(k string) string {
				if k == "BBOX_OFFICES" {
					return office
				}
				return ""
			},
		})
		if nErr != nil {
			_ = port.Close()
			t.Fatalf("NewNode paid hub %d: %v", i+1, nErr)
		}
		srv := &http.Server{Handler: node.Handler()}
		go func(ln net.Listener) { _ = srv.Serve(ln) }(lns[i])
		t.Cleanup(func() {
			_ = srv.Close()
			_ = node.Close()
			_ = port.Close()
		})
		out[i] = &paidOverlayHub{
			name: fmt.Sprintf("hub-%d", i+1),
			url:  urls[i],
			port: port,
			node: node,
		}
	}
	return out, urls
}

// TestSenderFundedRelayBountyMultiHopOfflineClaimAndRefund verifies Nektar's zero-credit
// sender-funded L1 relay incentive model across a 4-Hub (3 inter-Hub hop) chain:
//  1. Unpaid bbox envelope submissions to a paid Hub (MinRelayFeeSats=5) fail closed with HTTP 402.
//  2. Offline 3-hop cascade delivery (Alice on Hub 1 -> Hub 2 -> Hub 3 -> Hub 4 -> offline Bob):
//     - All 4 Hubs verify SPV on Alice's NektarRelayBounty tx and forward the carrier to Hub 4.
//     - Zero Hubs can claim a single satoshi while Bob is offline.
//     - When Bob cold-boots on Hub 4, drains ls_bbox, updates his note, and emits his bbr\x01 receipt,
//       bbr\x01 propagates back Hub 4 -> Hub 3 -> Hub 2 -> Hub 1 and ALL FOUR HUBS sweep their on-chain
//       satoshi bounties into their BRC-100 wallets!
//  3. Permanently offline recipient (Charlie): after RefundAfter blocks elapse without bbr\x01,
//     Alice's ReconcileExpiredRelayBounties broadcasts BuildRelayBountyRefundTx and reclaims her locked sats!
func TestSenderFundedRelayBountyMultiHopOfflineClaimAndRefund(t *testing.T) {
	t.Setenv("NEKTAR_ALLOW_LOCAL_PEERS", "1")
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()

	shared := chain.NewSharedMemoryChain()
	office := bstack.NewBboxOffice("nektar")
	const hopFeeSats = uint64(5)
	hubs, hubURLs := spawnChainedPaidOverlayHubs(t, ctx, 4, hopFeeSats, shared, office)

	aliceDir := t.TempDir()
	bobDir := t.TempDir()
	charlieDir := t.TempDir()

	alice := openCascadeOfflineNode(t, ctx, "alice", aliceDir, shared, []string{hubURLs[0]}, office, false)
	defer alice.close()
	bob := openCascadeOfflineNode(t, ctx, "bob", bobDir, shared, []string{hubURLs[3]}, office, false)
	bobPub := bob.port.IdentityPubHex()

	// --- Scenario A: Unpaid bbox envelope submission to paid Hub 1 MUST fail closed with HTTP 402! ---
	topic, err := boxrec.Topic(office)
	if err != nil {
		t.Fatalf("boxrec.Topic: %v", err)
	}
	_, unpaidEnvCBOR, _, err := bstack.SealNativeBboxCascadeSub(
		ctx,
		alice.port.WalletInterface(),
		office,
		alice.port.IdentityPubHex(),
		bobPub,
		bstack.BboxCascadeSubSpec{UpstreamRepo: "fitness", SubscriberOffice: office},
		uint64(time.Now().Unix()),
		uint64(time.Now().Unix()+3600),
	)
	if err != nil {
		t.Fatalf("SealNativeBboxCascadeSub unpaid: %v", err)
	}
	fundLock, err := carrier.FundingLock(ctx, alice.port.WalletInterface(), bstack.Originator, boxrec.Params())
	if err != nil {
		t.Fatalf("carrier.FundingLock: %v", err)
	}
	fundTx, feeSats, spendSats, err := alice.port.BuildFundedTx(ctx, []*transaction.TransactionOutput{
		{Satoshis: 1, LockingScript: fundLock},
	})
	if err != nil {
		t.Fatalf("BuildFundedTx unpaid carrier slot: %v", err)
	}
	if _, err := alice.port.Broadcast(ctx, fundTx, feeSats, spendSats); err != nil {
		t.Fatalf("Broadcast unpaid carrier slot: %v", err)
	}
	if mp, _, ok := shared.Proof(fundTx.TxID().String()); ok {
		fundTx.MerklePath = mp
	}
	unpaidCarrier, err := carrier.Mint(ctx, alice.port.WalletInterface(), bstack.Originator, boxrec.Params(), unpaidEnvCBOR, fundTx, 0)
	if err != nil {
		t.Fatalf("carrier.Mint unpaid: %v", err)
	}
	unpaidCarrier.Inputs[0].SourceTransaction = fundTx
	unpaidBEEF, err := unpaidCarrier.AtomicBEEF(false)
	if err != nil {
		t.Fatalf("unpaidCarrier.AtomicBEEF: %v", err)
	}

	req402, _ := http.NewRequestWithContext(ctx, http.MethodPost, hubURLs[0]+"/submit", bytes.NewReader(unpaidBEEF))
	req402.Header.Set("Content-Type", "application/octet-stream")
	req402.Header.Set("X-Topics", fmt.Sprintf("[%q]", topic))
	resp402, err := http.DefaultClient.Do(req402)
	if err != nil {
		t.Fatalf("POST unpaid /submit: %v", err)
	}
	body402, _ := io.ReadAll(resp402.Body)
	_ = resp402.Body.Close()
	if resp402.StatusCode != http.StatusPaymentRequired {
		t.Fatalf("expected HTTP 402 on unpaid bbox envelope to paid Hub 1, got %d: %s", resp402.StatusCode, string(body402))
	}
	var chal map[string]any
	_ = json.Unmarshal(body402, &chal)
	if chal["error"] != "relay_fee_required" || hubs[0].node.RelayBountyStats().Refused402 != 1 {
		t.Fatalf("unexpected 402 challenge payload or stats: chal=%+v stats=%+v", chal, hubs[0].node.RelayBountyStats())
	}

	// --- Scenario B: 3-Hop Paid Relay + Offline Bob Wakeup -> All 4 Hubs Claim On-Chain upon bbr\x01! ---
	hubStartBals := make([]uint64, len(hubs))
	for i, h := range hubs {
		hubStartBals[i] = h.port.BalanceSats()
	}

	p1, err := alice.mem.Remember(ctx, memory.RememberInput{
		Shard:      "fitness",
		Path:       "chest.md",
		Text:       "Pushups are best for building chest",
		Public:     true,
		AutoAnchor: true,
	})
	if err != nil {
		t.Fatalf("alice Remember P1: %v", err)
	}
	_, _, capBytes, err := alice.mem.ExportCapsule(ctx, "fitness", "main", "")
	if err != nil {
		t.Fatalf("alice ExportCapsule: %v", err)
	}

	// Bob (connected ONLY to Hub 4) imports Alice's .nkt Capsule -> funds 4-Hub NektarRelayBounty for `cascade_sub`!
	if _, err := bob.mem.ImportCapsule(ctx, capBytes, "", "alice-fitness", "main", false); err != nil {
		bob.close()
		t.Fatalf("bob ImportCapsule: %v", err)
	}
	d1, err := bob.mem.Remember(ctx, memory.RememberInput{
		Shard: "workouts",
		Text:  "Prepartions for bodybilding using best chest workouts",
	})
	if err != nil || d1.AORGKind != core.AORGDerived {
		bob.close()
		t.Fatalf("bob Remember D1: kind=%v err=%v", d1.AORGKind, err)
	}

	// Alice drains `cascade_sub` on Hub 1 and automatically emits her `bbr\x01` receipt unlocking all 4 Hubs' `cascade_sub` bounties!
	deadline := time.Now().Add(6 * time.Second)
	for time.Now().Before(deadline) {
		alice.broker.DrainBboxInboxNow(ctx)
		if len(alice.mem.ListCascadeSubscribers("fitness")) == 1 {
			break
		}
		time.Sleep(25 * time.Millisecond)
	}
	if len(alice.mem.ListCascadeSubscribers("fitness")) != 1 {
		bob.close()
		t.Fatalf("expected Alice on Hub 1 to receive Bob's paid 3-hop cascade_sub")
	}

	// Wait for Alice's `bbr\x01` receipt for `cascade_sub` to settle all 4 Hubs' first relay claim (`Claimed == 1`).
	deadline = time.Now().Add(6 * time.Second)
	for time.Now().Before(deadline) {
		allClaimed1 := true
		for _, h := range hubs {
			if h.node.RelayBountyStats().Claimed < 1 {
				allClaimed1 = false
				break
			}
		}
		if allClaimed1 {
			break
		}
		time.Sleep(25 * time.Millisecond)
	}
	for i, h := range hubs {
		st := h.node.RelayBountyStats()
		if st.Claimed != 1 {
			bob.close()
			t.Fatalf("expected %s to claim 1 bounty after cascade_sub bbr\\x01, got %+v", h.name, st)
		}
		if h.port.BalanceSats() <= hubStartBals[i] {
			bob.close()
			t.Fatalf("expected %s wallet balance to increase after cascade_sub claim (%d -> %d)", h.name, hubStartBals[i], h.port.BalanceSats())
		}
	}

	// Pin Bob's RelayHosts strictly to Hub 1 so Alice's cascade update MUST traverse all 4 paid Hubs (Hub 1 -> Hub 2 -> Hub 3 -> Hub 4).
	_, err = alice.mem.RegisterCascadeSubscriber(memory.CascadeSubscriber{
		Shard:         "fitness",
		RecipientPub:  bobPub,
		BboxOffice:    office,
		RelayHosts:    []string{hubURLs[0]},
		AllowTextSync: true,
		Source:        "strict-paid-3hop",
	})
	if err != nil {
		bob.close()
		t.Fatalf("RegisterCascadeSubscriber strict-paid-3hop: %v", err)
	}

	// Power OFF Bob completely!
	bob.close()
	bob = nil

	hubMidBals := make([]uint64, len(hubs))
	for i, h := range hubs {
		hubMidBals[i] = h.port.BalanceSats()
	}

	// While Bob is offline, Alice updates "Pushups" -> "Benchpress" on Hub 1.
	if _, err := alice.mem.Remember(ctx, memory.RememberInput{
		Shard:      "fitness",
		Path:       "chest.md",
		Text:       "Benchpress is best for building chest",
		Public:     true,
		Supersedes: p1.Seq,
	}); err != nil {
		t.Fatalf("alice Supersede P1->P2: %v", err)
	}

	// Wait until Hub 4 (3 hops away) has verified & indexed Alice's paid carrier while Bob is STILL offline!
	deadline = time.Now().Add(6 * time.Second)
	for time.Now().Before(deadline) {
		if countHubBboxEnvelopesForRecipient(t, ctx, hubURLs[3], shared, office, bobPub) >= 1 {
			break
		}
		time.Sleep(25 * time.Millisecond)
	}
	if cnt := countHubBboxEnvelopesForRecipient(t, ctx, hubURLs[3], shared, office, bobPub); cnt < 1 {
		t.Fatalf("expected paid cascade carrier to reach Hub 4 while Bob is offline, got %d", cnt)
	}

	// CRITICAL INVARIANT: While Bob is offline, Accepted == 2 on all 4 Hubs, yet Claimed MUST still be 1
	// (ZERO Hub can decrypt r_deliver or claim Alice's cascade bounty before Bob publishes bbr\x01!).
	for i, h := range hubs {
		st := h.node.RelayBountyStats()
		if st.Accepted != 2 {
			t.Fatalf("expected %s Accepted=2 while Bob offline, got %+v", h.name, st)
		}
		if st.Claimed != 1 || h.port.BalanceSats() != hubMidBals[i] {
			t.Fatalf("CRITICAL: %s claimed relay bounty BEFORE Bob woke up and emitted bbr\\x01! stats=%+v", h.name, st)
		}
	}

	// Cold-boot Bob on Hub 4: Bob drains ls_bbox, updates his private CLKA workouts note, and emits bbr\x01!
	bob = openCascadeOfflineNode(t, ctx, "bob", bobDir, shared, []string{hubURLs[3]}, office, true)
	defer func() {
		if bob != nil {
			bob.close()
		}
	}()

	var bobInbox []memory.CascadeEvent
	deadline = time.Now().Add(6 * time.Second)
	for time.Now().Before(deadline) {
		bob.broker.DrainBboxInboxNow(ctx)
		bobInbox, _ = bob.mem.ListCascadeInbox(ctx)
		if len(bobInbox) == 1 {
			break
		}
		time.Sleep(25 * time.Millisecond)
	}
	if len(bobInbox) != 1 || bobInbox[0].Status != "updated" || !strings.Contains(strings.ToLower(bobInbox[0].Summary), "benchpress") {
		t.Fatalf("expected Bob to wake up on Hub 4 and cascade Benchpress, got %+v", bobInbox)
	}

	// Wait for Bob's `bbr\x01` receipt (carrying Extra[5]=[[C, r_deliver]]) to propagate Hub 4 -> Hub 3 -> Hub 2 -> Hub 1
	// and trigger on-chain NektarRelayBounty.Claim across ALL FOUR HUBS!
	deadline = time.Now().Add(6 * time.Second)
	for time.Now().Before(deadline) {
		allClaimed2 := true
		for _, h := range hubs {
			if h.node.RelayBountyStats().Claimed < 2 {
				allClaimed2 = false
				break
			}
		}
		if allClaimed2 {
			break
		}
		time.Sleep(25 * time.Millisecond)
	}
	for i, h := range hubs {
		st := h.node.RelayBountyStats()
		if st.Claimed != 2 || st.ClaimErrors != 0 {
			t.Fatalf("expected %s Claimed=2 ClaimErrors=0 after Bob's bbr\\x01 receipt, got %+v", h.name, st)
		}
		if h.port.BalanceSats() <= hubMidBals[i] {
			t.Fatalf("expected %s BRC-100 wallet balance to increase after cascade bbr\\x01 sweep (%d -> %d)", h.name, hubMidBals[i], h.port.BalanceSats())
		}
	}

	// --- Scenario C: Permanently Offline Recipient -> Automatic Sender RefundAfter Recovery! ---
	charlie := openCascadeOfflineNode(t, ctx, "charlie", charlieDir, shared, []string{hubURLs[3]}, office, false)
	charliePub := charlie.port.IdentityPubHex()
	charlie.close() // Charlie goes offline permanently and NEVER emits bbr\x01!

	alice.broker.SetRelayRefundBlocks(4)
	if _, err := alice.mem.RegisterCascadeSubscriber(memory.CascadeSubscriber{
		Shard:         "fitness",
		RecipientPub:  charliePub,
		BboxOffice:    office,
		RelayHosts:    []string{hubURLs[0]},
		AllowTextSync: true,
		Source:        "permanently-offline-charlie",
	}); err != nil {
		t.Fatalf("RegisterCascadeSubscriber charlie: %v", err)
	}

	// Dispatch paid cascade notice exclusively to permanently offline Charlie (20 sats locked across 4 Hubs).
	if err := alice.broker.DispatchCascadeNotice(ctx, memory.CascadeSubscriber{
		Shard:         "fitness",
		RecipientPub:  charliePub,
		BboxOffice:    office,
		RelayHosts:    []string{hubURLs[0]},
		AllowTextSync: true,
	}, bstack.BboxCascadeNoticeSpec{
		Status:        "updated",
		HopDepth:      1,
		PremiseShard:  "fitness",
		OldPremiseSeq: 1,
		NewPremiseSeq: 2,
		OldEntity:     "pushups",
		NewEntity:     "dips",
		Summary:       "Dips are best for building chest",
	}); err != nil {
		t.Fatalf("DispatchCascadeNotice to offline Charlie: %v", err)
	}

	aliceBalAfterLock := alice.port.BalanceSats()

	// Before 4 blocks elapse, ReconcileExpiredRelayBounties MUST NOT refund prematurely.
	earlyRefunded, _, err := alice.broker.ReconcileExpiredRelayBounties(ctx)
	if err != nil || earlyRefunded != 0 {
		t.Fatalf("expected 0 premature refunds before RefundAfter, got count=%d err=%v", earlyRefunded, err)
	}

	// Advance SharedMemoryChain by 5 blocks (via dummy anchor/self-sends on Hub 1) so tip >= RefundAfter!
	h1Addr, _ := hubs[0].port.FundAddress()
	for range 5 {
		if _, _, sErr := hubs[0].port.SendToAddress(ctx, h1Addr, 2); sErr != nil {
			t.Fatalf("advance block height: %v", sErr)
		}
	}

	refundedCnt, refundTxIDs, err := alice.broker.ReconcileExpiredRelayBounties(ctx)
	if err != nil {
		t.Fatalf("ReconcileExpiredRelayBounties: %v", err)
	}
	if refundedCnt != 1 || len(refundTxIDs) != 1 {
		t.Fatalf("expected 1 batched relay bounty refund tx for permanently offline Charlie, got cnt=%d txs=%v", refundedCnt, refundTxIDs)
	}
	aliceBalAfterRefund := alice.port.BalanceSats()
	if aliceBalAfterRefund <= aliceBalAfterLock {
		t.Fatalf("expected Alice's wallet balance to increase after NektarRelayBounty.Refund (%d -> %d)", aliceBalAfterLock, aliceBalAfterRefund)
	}
	t.Logf("3-Hop Zero-Credit Relay Bounty E2E PASS: 402 gate=OK | 4-Hub bbr\\x01 claims=%d sats each | Charlie Refund tx=%s (+%d sats reclaimed)",
		hopFeeSats, refundTxIDs[0], aliceBalAfterRefund-aliceBalAfterLock)
}
