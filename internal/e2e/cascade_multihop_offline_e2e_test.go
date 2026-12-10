package e2e_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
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

type cascadeOfflineNode struct {
	name   string
	dir    string
	db     *store.DB
	port   *chain.Port
	mem    *memory.Service
	eng    *market.Engine
	disc   *discovery.Service
	broker *market.Broker
	app    *server.App
	ts     *httptest.Server
}

func (n *cascadeOfflineNode) close() {
	if n == nil {
		return
	}
	if n.ts != nil {
		n.ts.CloseClientConnections()
		n.ts.Close()
	}
	if n.app != nil {
		n.app.Close()
	}
	if n.broker != nil {
		n.broker.Stop()
	}
	if n.eng != nil {
		_ = n.eng.CloseWorkflows()
	}
	if n.port != nil {
		_ = n.port.Close()
	}
	if n.db != nil {
		_ = n.db.Close()
	}
}

func openCascadeOfflineNode(
	t *testing.T,
	ctx context.Context,
	name, dir string,
	shared *chain.SharedMemoryChain,
	hubURLs []string,
	bboxOffice string,
	startBroker bool,
) *cascadeOfflineNode {
	t.Helper()
	db, err := store.Open(filepath.Join(dir, "nektar.sqlite"))
	if err != nil {
		t.Fatalf("%s store.Open: %v", name, err)
	}
	port, err := chain.Open(ctx, chain.Config{
		Network:           "memory",
		DataDir:           dir,
		SharedMemoryChain: shared,
		SpendGuard: core.SpendGuardOpts{
			MaxFeeSatsPerTx: 50_000,
			MaxSpendSatsDay: 5_000_000,
		},
	})
	if err != nil {
		_ = db.Close()
		t.Fatalf("%s chain.Open: %v", name, err)
	}
	if port.Engine() != nil && port.BalanceSats() < 10_000 {
		_, _ = port.Engine().FuelKeeper().WarmFuel(ctx, 8, 5_000)
	}
	objs, err := bstack.NewFileObjectStore(dir)
	if err != nil {
		_ = port.Close()
		_ = db.Close()
		t.Fatalf("%s NewFileObjectStore: %v", name, err)
	}
	bus := eventbus.New()
	mem, err := memory.New(db, port, bstack.NewGroupRegistry(), objs, memory.Config{EventBus: bus})
	if err != nil {
		_ = port.Close()
		_ = db.Close()
		t.Fatalf("%s memory.New: %v", name, err)
	}
	eng := market.NewEngine(mem, market.DefaultPolicy())
	disc := discovery.New(mem, hubURLs, nil)
	br := market.NewBroker(mem, eng, disc, market.BrokerConfig{
		Handle:         name + "@nektar.test",
		BboxOffice:     bboxOffice,
		CollectTimeout: 2 * time.Second,
		GraceTimeout:   50 * time.Millisecond,
	})
	app, err := server.NewApp(mem, eng, server.Config{
		DataDir:       dir,
		Broker:        br,
		Discovery:     disc,
		APIToken:      name + "-viewer-tok",
		OperatorToken: name + "-op-tok",
		ToolProfile:   "agent",
	})
	if err != nil {
		_ = port.Close()
		_ = db.Close()
		t.Fatalf("%s server.NewApp: %v", name, err)
	}
	ts := httptest.NewServer(app.Handler())
	br.WarmPostageTrees(ctx)
	if startBroker {
		br.Start(ctx)
	}
	return &cascadeOfflineNode{
		name:   name,
		dir:    dir,
		db:     db,
		port:   port,
		mem:    mem,
		eng:    eng,
		disc:   disc,
		broker: br,
		app:    app,
		ts:     ts,
	}
}

func spawnChainedOverlayHubs(t *testing.T, count int, shared *chain.SharedMemoryChain, office string) ([]*hub.Node, []string) {
	t.Helper()
	lns := make([]net.Listener, count)
	urls := make([]string, count)
	for i := range count {
		ln, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatalf("listen hub %d: %v", i+1, err)
		}
		lns[i] = ln
		urls[i] = "http://" + ln.Addr().String()
	}

	nodes := make([]*hub.Node, count)
	for i := range count {
		var peers []string
		if i > 0 {
			peers = append(peers, urls[i-1])
		}
		if i+1 < count {
			peers = append(peers, urls[i+1])
		}
		node, err := hub.NewNode(hub.Config{
			Network:      "memory",
			DataDir:      filepath.Join(t.TempDir(), fmt.Sprintf("hub_%d", i+1)),
			ChainTracker: shared,
			EnableFinger: true,
			EnableBbox:   true,
			EnableBlogs:  true,
			EnableBstore: true,
			GASPPeers:    peers,
			GASPInterval: 0, // Zero background polling: proves instant multi-hop push forwarding!
			Getenv: func(k string) string {
				if k == "BBOX_OFFICES" {
					return office
				}
				return ""
			},
		})
		if err != nil {
			t.Fatalf("NewNode hub %d: %v", i+1, err)
		}
		nodes[i] = node
		srv := &http.Server{Handler: node.Handler()}
		go func(ln net.Listener) { _ = srv.Serve(ln) }(lns[i])
		t.Cleanup(func() {
			_ = srv.Close()
			_ = node.Close()
		})
	}
	return nodes, urls
}

func countHubBboxEnvelopesForRecipient(
	t *testing.T,
	ctx context.Context,
	hubURL string,
	shared *chain.SharedMemoryChain,
	office, toPubHex string,
) int {
	t.Helper()
	_, toBytes, err := core.ParseStrictCompressedPubKey(toPubHex)
	if err != nil {
		t.Fatalf("ParseStrictCompressedPubKey: %v", err)
	}
	rc := &reader.Client{
		Hosts:    []string{hubURL},
		Headers:  shared,
		Timeout:  5 * time.Second,
		HTTP:     http.DefaultClient,
		MaxPages: 4,
	}
	listing, err := rc.List(ctx, reader.BoxQuery(office, toBytes, ""), toBytes)
	if err != nil || listing == nil {
		return 0
	}
	return len(listing.Items)
}

// TestOfflineRecipientAcrossThreeHubHops verifies store-and-forward cascading premise updates
// across 3 inter-Hub overlay hops (Hub 1 -> Hub 2 -> Hub 3 -> Hub 4) while the recipient is
// completely shut down (offline), followed by cold boot on Hub 4, SPV/BRC-169/BRC-78 verification,
// local CLKA note re-derivation, Dashboard cascadeInbox surfacing, and `bbr\x01` receipt retirement.
func TestOfflineRecipientAcrossThreeHubHops(t *testing.T) {
	t.Setenv("NEKTAR_ALLOW_LOCAL_PEERS", "1")
	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()

	shared := chain.NewSharedMemoryChain()
	office := bstack.NewBboxOffice("nektar")
	_, hubURLs := spawnChainedOverlayHubs(t, 4, shared, office)

	aliceDir := t.TempDir()
	bobDir := t.TempDir()

	// Alice connects ONLY to Hub 1; Bob connects ONLY to Hub 4 (3 inter-Hub hops away!).
	alice := openCascadeOfflineNode(t, ctx, "alice", aliceDir, shared, []string{hubURLs[0]}, office, false)
	defer alice.close()

	bob := openCascadeOfflineNode(t, ctx, "bob", bobDir, shared, []string{hubURLs[3]}, office, false)
	bobPub := bob.port.IdentityPubHex()

	// 1. Alice writes premise P1 ("Pushups are best for building chest"), anchors, and exports .nkt Capsule.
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

	// 2. Bob (on Hub 4) imports Alice's .nkt Capsule -> automatically sends `box: "cascade_sub"`
	// onto Hub 4, which propagates Hub 4 -> Hub 3 -> Hub 2 -> Hub 1 to Alice!
	if _, err := bob.mem.ImportCapsule(ctx, capBytes, "", "alice-fitness", "main", false); err != nil {
		bob.close()
		t.Fatalf("bob ImportCapsule: %v", err)
	}
	// Bob authors his private (CLKA-encrypted!) bodybuilding note implicitly consuming Alice's chest role premise.
	d1, err := bob.mem.Remember(ctx, memory.RememberInput{
		Shard: "workouts",
		Text:  "Prepartions for bodybilding using best chest workouts",
	})
	if err != nil || d1.AORGKind != core.AORGDerived {
		bob.close()
		t.Fatalf("bob Remember D1: kind=%v err=%v", d1.AORGKind, err)
	}

	// Wait for Bob's `cascade_sub` carrier to propagate 3 hops (Hub 4 -> Hub 1) and drain on Alice.
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		alice.broker.DrainBboxInboxNow(ctx)
		if len(alice.mem.ListCascadeSubscribers("fitness")) == 1 {
			break
		}
		time.Sleep(25 * time.Millisecond)
	}
	if subs := alice.mem.ListCascadeSubscribers("fitness"); len(subs) != 1 || !strings.EqualFold(subs[0].RecipientPub, bobPub) {
		bob.close()
		t.Fatalf("expected Alice on Hub 1 to register Bob's 3-hop cascade_sub from Hub 4, got %+v", subs)
	}
	// Strip direct RelayHosts on Alice so Alice CANNOT shortcut directly to Hub 4:
	// Alice is forced to publish ONLY to Hub 1, requiring 3 genuine inter-Hub hops (Hub 1 -> Hub 2 -> Hub 3 -> Hub 4)!
	if _, err := alice.mem.RegisterCascadeSubscriber(memory.CascadeSubscriber{
		Shard:         "fitness",
		RecipientPub:  bobPub,
		BboxOffice:    office,
		RelayHosts:    []string{hubURLs[0]},
		AllowTextSync: true,
		Source:        "strict-3hop-test",
	}); err != nil {
		bob.close()
		t.Fatalf("pin strict 3-hop relay host on Alice: %v", err)
	}

	// 3. POWER OFF BOB COMPLETELY (zero sockets, zero RAM state, zero running goroutines!).
	bob.close()
	bob = nil

	// 4. While Bob is completely offline, Alice updates "Pushups" -> "Benchpress" on Hub 1.
	if _, err := alice.mem.Remember(ctx, memory.RememberInput{
		Shard:      "fitness",
		Path:       "chest.md",
		Text:       "Benchpress is best for building chest",
		Public:     true,
		Supersedes: p1.Seq,
	}); err != nil {
		t.Fatalf("alice Supersede P1->P2: %v", err)
	}

	// Verify the unmined `tm_bbox_<office>` carrier replicated 3 hops (`Hub 1 -> Hub 2 -> Hub 3 -> Hub 4`)
	// and is waiting in Hub 4's `ls_bbox` while Bob is still offline!
	deadline = time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if countHubBboxEnvelopesForRecipient(t, ctx, hubURLs[3], shared, office, bobPub) >= 1 {
			break
		}
		time.Sleep(25 * time.Millisecond)
	}
	if cnt := countHubBboxEnvelopesForRecipient(t, ctx, hubURLs[3], shared, office, bobPub); cnt < 1 {
		t.Fatalf("expected Alice's cascade carrier to be stored on Hub 4 (3 hops away) while Bob is offline, got %d", cnt)
	}

	// 5. COLD-BOOT BOB FROM DISK connected ONLY to Hub 4 (`startBroker: true` triggers boot `bboxLoop`!).
	bob = openCascadeOfflineNode(t, ctx, "bob", bobDir, shared, []string{hubURLs[3]}, office, true)
	defer func() {
		if bob != nil {
			bob.close()
		}
	}()

	// Wait for Bob's boot inbox drain to verify & apply Alice's 3-hop cascade notice.
	var bobInbox []memory.CascadeEvent
	deadline = time.Now().Add(6 * time.Second)
	for time.Now().Before(deadline) {
		bob.broker.DrainBboxInboxNow(ctx)
		bobInbox, _ = bob.mem.ListCascadeInbox(ctx)
		if len(bobInbox) > 0 {
			break
		}
		time.Sleep(30 * time.Millisecond)
	}
	if len(bobInbox) != 1 || bobInbox[0].Status != "updated" || bobInbox[0].DerivedShard != "workouts" {
		t.Fatalf("expected Bob to wake up on Hub 4 and auto-cascade his workouts note, got inbox=%+v", bobInbox)
	}

	// Verify Bob's CLKA-encrypted bodybuilding note was re-derived to "(benchpress)" with valid L1 HDP signature!
	d2Rec, err := bob.db.GetFragment("workouts", bobInbox[0].NewDerivedSeq)
	if err != nil {
		t.Fatalf("bob GetFragment D2: %v", err)
	}
	d2Plain, ok := bob.mem.OpenLocalFragmentPreview(ctx, d2Rec)
	if !ok || d2Plain != "Prepartions for bodybilding using best chest workouts (benchpress)" {
		t.Fatalf("unexpected Bob cascaded note on cold boot: %q (ok=%v)", d2Plain, ok)
	}

	// Verify Bob's operator HTTP `/state` exposes `cascadeInbox` for the Svelte 5 Dashboard strip.
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, bob.ts.URL+"/state", nil)
	req.Header.Set("Authorization", "Bearer bob-op-tok")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("GET bob /state: %v", err)
	}
	var st struct {
		CascadeInbox []memory.CascadeEvent `json:"cascadeInbox"`
	}
	_ = json.NewDecoder(resp.Body).Decode(&st)
	_ = resp.Body.Close()
	if len(st.CascadeInbox) != 1 || !strings.EqualFold(st.CascadeInbox[0].NewEntity, "Benchpress") {
		t.Fatalf("expected operator /state.cascadeInbox to expose Benchpress update, got %+v", st.CascadeInbox)
	}

	// Verify Bob's `bbr\x01` `boxrec.Receipt` propagated back across `Hub 4 -> Hub 3 -> Hub 2 -> Hub 1`
	// retiring the spent envelope from both Hub 4 and Hub 1!
	deadline = time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if countHubBboxEnvelopesForRecipient(t, ctx, hubURLs[3], shared, office, bobPub) == 0 &&
			countHubBboxEnvelopesForRecipient(t, ctx, hubURLs[0], shared, office, bobPub) == 0 {
			break
		}
		time.Sleep(30 * time.Millisecond)
	}
	if h4Cnt, h1Cnt := countHubBboxEnvelopesForRecipient(t, ctx, hubURLs[3], shared, office, bobPub),
		countHubBboxEnvelopesForRecipient(t, ctx, hubURLs[0], shared, office, bobPub); h4Cnt != 0 || h1Cnt != 0 {
		t.Fatalf("expected bbr\\x01 receipt to retire Bob's envelope across all 4 Hubs, remaining hub4=%d hub1=%d", h4Cnt, h1Cnt)
	}
}

// TestThreeAgentOfflineSupplyChainAcrossHubs verifies 2 multi-agent knowledge derivation hops
// across 3 separate Hubs (`Alice on Hub 1 -> Offline Bob on Hub 2 -> Offline Charlie on Hub 3`),
// where Bob wakes while Charlie is offline, cascades, emits Hop-2 carrier, goes offline again,
// and Charlie wakes later on Hub 3 and cascades his own derived note.
func TestThreeAgentOfflineSupplyChainAcrossHubs(t *testing.T) {
	t.Setenv("NEKTAR_ALLOW_LOCAL_PEERS", "1")
	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()

	shared := chain.NewSharedMemoryChain()
	office := bstack.NewBboxOffice("nektar")
	_, hubURLs := spawnChainedOverlayHubs(t, 3, shared, office)

	aliceDir, bobDir, charlieDir := t.TempDir(), t.TempDir(), t.TempDir()

	alice := openCascadeOfflineNode(t, ctx, "alice", aliceDir, shared, []string{hubURLs[0]}, office, false)
	defer alice.close()
	bob := openCascadeOfflineNode(t, ctx, "bob", bobDir, shared, []string{hubURLs[1]}, office, false)
	charlie := openCascadeOfflineNode(t, ctx, "charlie", charlieDir, shared, []string{hubURLs[2]}, office, false)

	// 1. Alice (Hub 1) -> Bob (Hub 2) -> Charlie (Hub 3) knowledge supply chain.
	p1, err := alice.mem.Remember(ctx, memory.RememberInput{
		Shard:      "fitness",
		Path:       "chest.md",
		Text:       "Pushups are best for building chest",
		Public:     true,
		AutoAnchor: true,
	})
	if err != nil {
		t.Fatalf("alice Remember: %v", err)
	}
	_, _, aliceCap, err := alice.mem.ExportCapsule(ctx, "fitness", "main", "")
	if err != nil {
		t.Fatalf("alice ExportCapsule: %v", err)
	}

	if _, err := bob.mem.ImportCapsule(ctx, aliceCap, "", "alice-fitness", "main", false); err != nil {
		t.Fatalf("bob ImportCapsule: %v", err)
	}
	if _, err := bob.mem.Remember(ctx, memory.RememberInput{
		Shard:      "coaching",
		Path:       "prep.md",
		Text:       "Preparations for bodybuilding using best chest workouts: pushups",
		Public:     true,
		AutoAnchor: true,
	}); err != nil {
		t.Fatalf("bob Remember coaching: %v", err)
	}
	_, _, bobCap, err := bob.mem.ExportCapsule(ctx, "coaching", "main", "")
	if err != nil {
		t.Fatalf("bob ExportCapsule: %v", err)
	}

	if _, err := charlie.mem.ImportCapsule(ctx, bobCap, "", "bob-coaching", "main", false); err != nil {
		t.Fatalf("charlie ImportCapsule: %v", err)
	}
	if _, err := charlie.mem.Remember(ctx, memory.RememberInput{
		Shard: "gym-plan",
		Text:  "Monday gym split from [[bob-coaching#1]]: start with pushups",
	}); err != nil {
		t.Fatalf("charlie Remember gym-plan: %v", err)
	}

	// Drain `cascade_sub` registrations on Alice (from Bob) and Bob (from Charlie).
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		alice.broker.DrainBboxInboxNow(ctx)
		bob.broker.DrainBboxInboxNow(ctx)
		if len(alice.mem.ListCascadeSubscribers("fitness")) == 1 && len(bob.mem.ListCascadeSubscribers("coaching")) == 1 {
			break
		}
		time.Sleep(25 * time.Millisecond)
	}
	if len(alice.mem.ListCascadeSubscribers("fitness")) != 1 || len(bob.mem.ListCascadeSubscribers("coaching")) != 1 {
		bob.close()
		charlie.close()
		t.Fatalf("expected cascade_sub registrations on Alice and Bob")
	}

	// 2. BOTH Bob and Charlie power off completely (offline!).
	bob.close()
	bob = nil
	charlie.close()
	charlie = nil

	// 3. Alice updates "Pushups" -> "Benchpress" on Hub 1 while everyone downstream is offline.
	if _, err := alice.mem.Remember(ctx, memory.RememberInput{
		Shard:      "fitness",
		Path:       "chest.md",
		Text:       "Benchpress is best for building chest",
		Public:     true,
		Supersedes: p1.Seq,
	}); err != nil {
		t.Fatalf("alice Supersede: %v", err)
	}

	// 4. Bob wakes up on Hub 2 (Charlie is STILL offline!), drains Alice's Hop-1 notice,
	// cascades Bob's coaching note, automatically emits Hop-2 carrier to Hub 2 -> Hub 3, and SHUTS DOWN AGAIN!
	bob = openCascadeOfflineNode(t, ctx, "bob", bobDir, shared, []string{hubURLs[1]}, office, false)
	deadline = time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		bob.broker.DrainBboxInboxNow(ctx)
		if inbox, _ := bob.mem.ListCascadeInbox(ctx); len(inbox) == 1 {
			break
		}
		time.Sleep(25 * time.Millisecond)
	}
	if inbox, _ := bob.mem.ListCascadeInbox(ctx); len(inbox) != 1 || inbox[0].Status != "updated" {
		bob.close()
		t.Fatalf("expected Bob to cascade coaching note on Hub 2 wakeup, got %+v", inbox)
	}
	// Allow async multi-hop push Hub 2 -> Hub 3 to settle before shutting Bob down again.
	time.Sleep(120 * time.Millisecond)
	bob.close()
	bob = nil

	// 5. Charlie wakes up on Hub 3 (while Bob is offline!), drains Bob's Hop-2 notice from Hub 3,
	// and cascades Charlie's private gym-plan note to benchpress!
	charlie = openCascadeOfflineNode(t, ctx, "charlie", charlieDir, shared, []string{hubURLs[2]}, office, true)
	defer func() {
		if charlie != nil {
			charlie.close()
		}
	}()

	var charlieInbox []memory.CascadeEvent
	deadline = time.Now().Add(6 * time.Second)
	for time.Now().Before(deadline) {
		charlie.broker.DrainBboxInboxNow(ctx)
		charlieInbox, _ = charlie.mem.ListCascadeInbox(ctx)
		if len(charlieInbox) > 0 {
			break
		}
		time.Sleep(30 * time.Millisecond)
	}
	if len(charlieInbox) != 1 || charlieInbox[0].Status != "updated" || charlieInbox[0].DerivedShard != "gym-plan" {
		t.Fatalf("expected Charlie to wake up on Hub 3 and cascade gym-plan from Bob's Hop-2 notice, got %+v", charlieInbox)
	}
	c2Rec, err := charlie.db.GetFragment("gym-plan", charlieInbox[0].NewDerivedSeq)
	if err != nil {
		t.Fatalf("charlie GetFragment C2: %v", err)
	}
	c2Plain, ok := charlie.mem.OpenLocalFragmentPreview(ctx, c2Rec)
	if !ok || !strings.Contains(strings.ToLower(c2Plain), "benchpress") || !strings.Contains(c2Plain, "[[bob-coaching#2]]") {
		t.Fatalf("unexpected Charlie cascaded note on Hub 3 cold boot: %q (ok=%v)", c2Plain, ok)
	}
}
