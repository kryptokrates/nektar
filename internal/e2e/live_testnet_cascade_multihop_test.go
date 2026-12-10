//go:build live_testnet_soak

package e2e_test

import (
	"context"
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/lightwebinc/bbox/reader"

	"github.com/kryptokrates/nektar/internal/bstack"
	"github.com/kryptokrates/nektar/internal/chain"
	"github.com/kryptokrates/nektar/internal/core"
	"github.com/kryptokrates/nektar/internal/discovery"
	"github.com/kryptokrates/nektar/internal/eventbus"
	"github.com/kryptokrates/nektar/internal/hub"
	"github.com/kryptokrates/nektar/internal/market"
	"github.com/kryptokrates/nektar/internal/memory"
	"github.com/kryptokrates/nektar/internal/server"
	"github.com/kryptokrates/nektar/internal/store"
)

func probeLiveTestnetHubOffice(ctx context.Context, hubURL string) (office string, ready bool) {
	hc := &http.Client{Timeout: 8 * time.Second}
	rReq, err := http.NewRequestWithContext(ctx, http.MethodGet, strings.TrimRight(hubURL, "/")+"/readyz", nil)
	if err != nil {
		return "", false
	}
	rResp, err := hc.Do(rReq)
	if err != nil || rResp == nil {
		return "", false
	}
	_ = rResp.Body.Close()
	if rResp.StatusCode != http.StatusOK {
		return "", false
	}

	mReq, err := http.NewRequestWithContext(ctx, http.MethodGet, strings.TrimRight(hubURL, "/")+"/manifest.json", nil)
	if err != nil {
		return "", true
	}
	mResp, err := hc.Do(mReq)
	if err != nil || mResp == nil {
		return "", true
	}
	defer func() { _ = mResp.Body.Close() }()
	var man struct {
		Metanet struct {
			Handles struct {
				Messagebox string `json:"messagebox"`
			} `json:"handles"`
		} `json:"metanet"`
	}
	if json.NewDecoder(mResp.Body).Decode(&man) == nil {
		office = strings.TrimSpace(man.Metanet.Handles.Messagebox)
	}
	return office, true
}

func copyPersistedCarrierTreesIfPresent(srcDB, dstDB *store.DB) {
	if srcDB == nil || dstDB == nil {
		return
	}
	for _, key := range []string{"bbox_carrier_trees_v1", "bbox_wallet_carrier_trees_v1"} {
		var raw json.RawMessage
		if ok, err := srcDB.GetJSON(key, &raw); err == nil && ok && len(raw) > 2 {
			_ = dstDB.SetJSON(key, raw)
		}
	}
}

// TestLiveTestnetMultiHopOfflineCascade exercises real BSV Testnet3 SPV carrier propagation across:
//
//	Alice -> https://testnet.nektar.run (Hop 0)
//	      -> Hub 2 (https://testnet2.nektar.run if live, else local Testnet3 GASP Replica A) (Hop 1)
//	      -> Hub 3 (Local Testnet3 Multi-Hop Push Replica B) (Hop 2)
//	      -> Hub 4 (Local Testnet3 Multi-Hop Push Replica C) (Hop 3)
//	      -> Offline Bob (completely shut down during Alice's update, then cold-booted ONLY on Hub 4!)
func TestLiveTestnetMultiHopOfflineCascade(t *testing.T) {
	t.Setenv("NEKTAR_ALLOW_LOCAL_PEERS", "1")
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
	defer cancel()

	hub1URL := strings.TrimRight(strings.TrimSpace(os.Getenv("NEKTAR_TESTNET_HUB_URL")), "/")
	if hub1URL == "" {
		hub1URL = "https://testnet.nektar.run"
	}
	hub2Candidate := strings.TrimRight(strings.TrimSpace(os.Getenv("NEKTAR_TESTNET_HUB2_URL")), "/")
	if hub2Candidate == "" {
		hub2Candidate = "https://testnet2.nektar.run"
	}

	liveOffice, hub1Ready := probeLiveTestnetHubOffice(ctx, hub1URL)
	if !hub1Ready {
		t.Fatalf("primary Testnet3 Hub %s is unreachable", hub1URL)
	}
	if liveOffice == "" {
		liveOffice = "nektar_vbssaqkmyh"
	}
	bboxTopic := "tm_bbox_" + liveOffice

	hub2Office, hub2Live := probeLiveTestnetHubOffice(ctx, hub2Candidate)
	t.Logf("[Live Testnet3 Cascade] Hub1=%s (ready=true, office=%s) | Hub2=%s (ready=%v, office=%s)",
		hub1URL, liveOffice, hub2Candidate, hub2Live, hub2Office)

	// Open the local Testnet3 wallet in ~/.nektar/testnet (using a temporary SQLite metadata DB so we
	// never touch user notes, while reusing any already-confirmed bb\x02 carrier postage slots!).
	treasuryDir := resolveTestnetSoakTreasuryDir(t)
	alicePort, err := chain.Open(ctx, chain.Config{
		Network:       "testnet",
		DataDir:       treasuryDir,
		WalletProfile: "throughput",
		SpendGuard: core.SpendGuardOpts{
			MaxFeeSatsPerTx: 25_000,
			MaxSpendSatsDay: 500_000,
		},
	})
	if err != nil {
		t.Fatalf("open Testnet3 wallet (%s): %v", treasuryDir, err)
	}
	defer func() { _ = alicePort.Close() }()

	_, _ = alicePort.SyncFull(ctx)
	tipH, _ := alicePort.Tracker().CurrentHeight(ctx)
	t.Logf("[Live Testnet3 Cascade] Alice Testnet3 wallet synced: balance=%d sats, tipHeight=%d", alicePort.BalanceSats(), tipH)
	if alicePort.BalanceSats() < 1_000 {
		t.Fatalf("insufficient Testnet3 balance (%d sats < 1,000 sats) in %s", alicePort.BalanceSats(), treasuryDir)
	}

	// Build a 3-hop inter-Hub chain downstream of Hub 1 (`https://testnet.nektar.run`):
	//   - If https://testnet2.nektar.run is live: Hub1 (WAN) -> Hub2 (testnet2 WAN) -> localBridgeA -> localEdgeB (3 hops!)
	//   - If https://testnet2.nektar.run is TLS-offline: Hub1 (WAN) -> localReplica2 -> localReplica3 -> localEdge4 (3 hops!)
	hubEnv := func(k string) string {
		if k == "BBOX_OFFICES" {
			return liveOffice
		}
		return os.Getenv(k)
	}
	localCount := 3
	upstreamGASPOrigin := hub1URL
	if hub2Live && (hub2Office == "" || hub2Office == liveOffice) {
		localCount = 2
		upstreamGASPOrigin = hub2Candidate
	}

	lns := make([]net.Listener, localCount)
	localURLs := make([]string, localCount)
	for i := range localCount {
		ln, lErr := net.Listen("tcp", "127.0.0.1:0")
		if lErr != nil {
			t.Fatalf("listen local Testnet3 Hub %d: %v", i, lErr)
		}
		lns[i] = ln
		localURLs[i] = "http://" + ln.Addr().String()
	}

	localHubs := make([]*hub.Node, localCount)
	for i := range localCount {
		var peers []string
		if i == 0 {
			peers = append(peers, upstreamGASPOrigin)
		} else {
			peers = append(peers, localURLs[i-1])
		}
		if i+1 < localCount {
			peers = append(peers, localURLs[i+1])
		}
		hNode, hErr := hub.NewNode(hub.Config{
			Network:      "testnet",
			DataDir:      filepath.Join(t.TempDir(), "t3_hub_"+string(rune('a'+i))),
			ChainTracker: alicePort.Tracker(),
			EnableFinger: true,
			EnableBbox:   true,
			EnableBlogs:  true,
			EnableBstore: true,
			GASPPeers:    peers,
			GASPInterval: 0,
			Getenv:       hubEnv,
		})
		if hErr != nil {
			t.Fatalf("spawn local Testnet3 Hub %d: %v", i, hErr)
		}
		localHubs[i] = hNode
		srv := &http.Server{Handler: hNode.Handler()}
		go func(ln net.Listener) { _ = srv.Serve(ln) }(lns[i])
		t.Cleanup(func() {
			_ = srv.Close()
			_ = hNode.Close()
		})
	}
	bobEdgeHubURL := localURLs[localCount-1]
	t.Logf("[Live Testnet3 Cascade] 3-hop Hub chain established: %s -> ... -> %s (Bob's isolated edge Hub)", hub1URL, bobEdgeHubURL)

	// Spin up Alice (connected ONLY to live WAN Hub 1 `https://testnet.nektar.run`).
	aliceTempDir := t.TempDir()
	aliceDB, err := store.Open(filepath.Join(aliceTempDir, "alice.sqlite"))
	if err != nil {
		t.Fatalf("open alice temp DB: %v", err)
	}
	defer func() { _ = aliceDB.Close() }()

	var treasuryExistingDB *store.DB
	if existingPath := filepath.Join(treasuryDir, "nektar.sqlite"); fileExists(existingPath) {
		if tdb, oErr := store.Open(existingPath); oErr == nil {
			treasuryExistingDB = tdb
			copyPersistedCarrierTreesIfPresent(treasuryExistingDB, aliceDB)
			defer func() {
				// Persist updated carrier slot cursors back so remaining proven slots are preserved!
				copyPersistedCarrierTreesIfPresent(aliceDB, treasuryExistingDB)
				_ = treasuryExistingDB.Close()
			}()
		}
	}

	aliceObjs, err := bstack.NewFileObjectStore(aliceTempDir)
	if err != nil {
		t.Fatalf("alice objStore: %v", err)
	}
	aliceMem, err := memory.New(aliceDB, alicePort, bstack.NewGroupRegistry(), aliceObjs, memory.Config{
		EventBus: eventbus.New(),
	})
	if err != nil {
		t.Fatalf("alice memory.New: %v", err)
	}
	defer func() { _ = aliceMem.Close() }()

	aliceEng := market.NewEngine(aliceMem, market.DefaultPolicy())
	defer func() { _ = aliceEng.CloseWorkflows() }()
	aliceDisc := discovery.New(aliceMem, []string{hub1URL}, nil)
	aliceBroker := market.NewBroker(aliceMem, aliceEng, aliceDisc, market.BrokerConfig{
		Handle:     "alice-cascade-t3",
		BboxOffice: liveOffice,
	})
	defer aliceBroker.Stop()

	// Warm Alice's bb\x02 wallet postage tree (instant if proven slots exist from prior Testnet3 run;
	// otherwise broadcasts a 16-slot bb\x02 tree on Testnet3 and awaits 1 block confirmation).
	aliceBroker.WarmPostageTrees(ctx)

	// Create Bob's persistent directory (connected ONLY to `bobEdgeHubURL`, 3 hops from `testnet.nektar.run`!).
	bobDir := t.TempDir()
	openBob := func(startBroker bool) *cascadeOfflineNode {
		db, oErr := store.Open(filepath.Join(bobDir, "nektar.sqlite"))
		if oErr != nil {
			t.Fatalf("bob store.Open: %v", oErr)
		}
		port, pErr := chain.Open(ctx, chain.Config{
			Network:     "testnet",
			DataDir:     bobDir,
			TestTracker: alicePort.Tracker(),
			SpendGuard: core.SpendGuardOpts{
				MaxFeeSatsPerTx: 25_000,
				MaxSpendSatsDay: 500_000,
			},
		})
		if pErr != nil {
			_ = db.Close()
			t.Fatalf("bob chain.Open: %v", pErr)
		}
		objs, bErr := bstack.NewFileObjectStore(bobDir)
		if bErr != nil {
			_ = port.Close()
			_ = db.Close()
			t.Fatalf("bob objStore: %v", bErr)
		}
		mem, mErr := memory.New(db, port, bstack.NewGroupRegistry(), objs, memory.Config{EventBus: eventbus.New()})
		if mErr != nil {
			_ = port.Close()
			_ = db.Close()
			t.Fatalf("bob memory.New: %v", mErr)
		}
		eng := market.NewEngine(mem, market.DefaultPolicy())
		disc := discovery.New(mem, []string{bobEdgeHubURL}, nil)
		br := market.NewBroker(mem, eng, disc, market.BrokerConfig{
			Handle:     "bob-cascade-t3",
			BboxOffice: liveOffice,
		})
		app, aErr := server.NewApp(mem, eng, server.Config{
			DataDir:       bobDir,
			Broker:        br,
			Discovery:     disc,
			APIToken:      "bob-t3-view",
			OperatorToken: "bob-t3-op",
		})
		if aErr != nil {
			_ = port.Close()
			_ = db.Close()
			t.Fatalf("bob server.NewApp: %v", aErr)
		}
		ts := httptest.NewServer(app.Handler())
		if startBroker {
			br.Start(ctx)
		}
		return &cascadeOfflineNode{
			name: "bob-t3", dir: bobDir, db: db, port: port, mem: mem, eng: eng, disc: disc, broker: br, app: app, ts: ts,
		}
	}

	bob := openBob(false)
	bobPub := bob.port.IdentityPubHex()
	_, bobPubBytes, _ := core.ParseStrictCompressedPubKey(bobPub)

	// 1. Alice writes premise P1 ("Pushups are best for building chest") and exports a signed .nkt Capsule.
	p1, err := aliceMem.Remember(ctx, memory.RememberInput{
		Shard:      "fitness",
		Path:       "chest.md",
		Text:       "Pushups are best for building chest",
		Public:     true,
		AutoAnchor: true,
	})
	if err != nil {
		bob.close()
		t.Fatalf("alice Remember P1: %v", err)
	}
	_, _, capBytes, err := aliceMem.ExportCapsule(ctx, "fitness", "main", "")
	if err != nil {
		bob.close()
		t.Fatalf("alice ExportCapsule: %v", err)
	}

	// 2. Bob imports Alice's .nkt Capsule (pinning Alice's Testnet3 BRC-100 identity key) and writes
	// his private CLKA-encrypted bodybuilding note, then POWERS OFF COMPLETELY (offline!).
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
	bob.close()
	bob = nil
	t.Logf("[Live Testnet3 Cascade] Bob (pub=%s) powered off completely!", bobPub[:16])

	// Register Bob as downstream watcher on Alice (with RelayHosts pinned strictly to Hub 1 `https://testnet.nektar.run`!).
	if _, err := aliceMem.RegisterCascadeSubscriber(memory.CascadeSubscriber{
		Shard:         "fitness",
		RecipientPub:  bobPub,
		BboxOffice:    liveOffice,
		RelayHosts:    []string{hub1URL},
		AllowTextSync: true,
		Source:        "live-testnet-e2e",
	}); err != nil {
		t.Fatalf("alice RegisterCascadeSubscriber: %v", err)
	}

	syncStartMicro := float64(time.Now().Add(-30 * time.Second).UnixMicro())

	// 3. While Bob is offline, Alice supersedes "Pushups" -> "Benchpress"!
	// If Alice's bb\x02 carrier tree already has a mined slot, this submits immediately to https://testnet.nektar.run;
	// otherwise it persists in durable SQLite `bbox_outbox_v1` and drains automatically once 1 Testnet3 block mines!
	if _, err := aliceMem.Remember(ctx, memory.RememberInput{
		Shard:      "fitness",
		Path:       "chest.md",
		Text:       "Benchpress is best for building chest",
		Public:     true,
		Supersedes: p1.Seq,
	}); err != nil {
		t.Fatalf("alice Supersede P1->P2: %v", err)
	}

	rcHub1 := &reader.Client{
		Hosts:    []string{hub1URL},
		Headers:  alicePort.Tracker(),
		Timeout:  12 * time.Second,
		HTTP:     &http.Client{Timeout: 12 * time.Second},
		MaxPages: 4,
	}
	waitStart := time.Now()
	liveOnHub1 := false
	for ctx.Err() == nil {
		listing, lErr := rcHub1.List(ctx, reader.BoxQuery(liveOffice, bobPubBytes, ""), bobPubBytes)
		if lErr == nil && listing != nil && len(listing.Items) >= 1 {
			liveOnHub1 = true
			t.Logf("[Live Testnet3 Cascade] Verified SPV carrier live on %s (%s) in %s (tx=%s)",
				hub1URL, bboxTopic, time.Since(waitStart).Round(time.Millisecond), listing.Items[0].Txid)
			break
		}
		_, _ = alicePort.SyncFull(ctx)
		aliceBroker.WarmPostageTrees(ctx)
		if drained := aliceBroker.DrainBboxOutbox(ctx); drained > 0 {
			t.Logf("[Live Testnet3 Cascade] Drained %d queued cascade carrier(s) from bbox_outbox_v1 to %s!", drained, hub1URL)
			continue
		}
		t.Logf("[Live Testnet3 Cascade] Waiting for Testnet3 block confirmation on bb\\x02 postage tree (elapsed=%s)...",
			time.Since(waitStart).Round(time.Second))
		select {
		case <-ctx.Done():
		case <-time.After(12 * time.Second):
		}
	}
	if !liveOnHub1 {
		t.Fatalf("timed out waiting for live Testnet3 bb\\x02 carrier on %s", hub1URL)
	}

	// 4. Trigger Hop-1 BRC-88 GASP catch-up from WAN (`testnet.nektar.run` / `testnet2.nektar.run`) onto localHubs[0],
	// which automatically pushes across Hop-2 -> Hop-3 (`localHubs[0] -> ... -> bobEdgeHubURL`) via `X-Nektar-Push-TTL`!
	syncRes, sErr := localHubs[0].SyncTopicFromPeerSince(ctx, upstreamGASPOrigin, bboxTopic, syncStartMicro)
	if sErr != nil {
		t.Fatalf("GASP pull %s from %s: %v", bboxTopic, upstreamGASPOrigin, sErr)
	}
	t.Logf("[Live Testnet3 Cascade] Hop-1 GASP sync from %s: fetched=%d admitted=%d skipped=%d",
		upstreamGASPOrigin, syncRes.Fetched, syncRes.Admitted, syncRes.Skipped)

	// Verify the Testnet3 SPV carrier arrived on Bob's isolated 3rd-hop Hub (`bobEdgeHubURL`) while Bob is STILL offline!
	rcEdge := &reader.Client{
		Hosts:    []string{bobEdgeHubURL},
		Headers:  alicePort.Tracker(),
		Timeout:  8 * time.Second,
		HTTP:     http.DefaultClient,
		MaxPages: 4,
	}
	edgeFound := false
	edgeDeadline := time.Now().Add(6 * time.Second)
	for time.Now().Before(edgeDeadline) {
		listing, lErr := rcEdge.List(ctx, reader.BoxQuery(liveOffice, bobPubBytes, ""), bobPubBytes)
		if lErr == nil && listing != nil && len(listing.Items) >= 1 {
			edgeFound = true
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	if !edgeFound {
		t.Fatalf("expected Testnet3 SPV cascade carrier to propagate across 3 Hub hops to %s while Bob is offline", bobEdgeHubURL)
	}

	// 5. COLD-BOOT BOB FROM DISK connected ONLY to `bobEdgeHubURL` (3 hops from `https://testnet.nektar.run`)!
	bob = openBob(true)
	defer func() {
		if bob != nil {
			bob.close()
		}
	}()

	var bobInbox []memory.CascadeEvent
	wakeDeadline := time.Now().Add(8 * time.Second)
	for time.Now().Before(wakeDeadline) {
		bob.broker.DrainBboxInboxNow(ctx)
		bobInbox, _ = bob.mem.ListCascadeInbox(ctx)
		if len(bobInbox) > 0 {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	if len(bobInbox) != 1 || bobInbox[0].Status != "updated" || bobInbox[0].DerivedShard != "workouts" {
		t.Fatalf("expected Bob to cold-boot on 3rd-hop Testnet3 Hub and auto-cascade workouts note, got %+v", bobInbox)
	}

	d2Rec, err := bob.db.GetFragment("workouts", bobInbox[0].NewDerivedSeq)
	if err != nil {
		t.Fatalf("bob GetFragment D2: %v", err)
	}
	d2Plain, ok := bob.mem.OpenLocalFragmentPreview(ctx, d2Rec)
	if !ok || d2Plain != "Prepartions for bodybilding using best chest workouts (benchpress)" {
		t.Fatalf("unexpected Bob cascaded note after live Testnet3 3-hop delivery: %q (ok=%v)", d2Plain, ok)
	}
	t.Logf("[Live Testnet3 Cascade] SUCCESS! Offline Bob booted on 3rd-hop Hub %s, verified live Testnet3 SPV carrier from %s, and cascaded note -> %q",
		bobEdgeHubURL, hub1URL, d2Plain)
}

func fileExists(p string) bool {
	st, err := os.Stat(p)
	return err == nil && !st.IsDir()
}
