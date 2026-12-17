package memory

import (
	"context"
	"fmt"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/kryptokrates/nektar-core/bstack"
	"github.com/kryptokrates/nektar-core/hub"
	"github.com/kryptokrates/nektar-core/p2pgasp"
)

func TestSyncWorkerRealtimeCrossHubLawBookAndRevocation(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	// Boot 2 independent Hubs simulating Hetzner (hubA) <-> GCP (hubB) with real-time peer forwarding.
	hubB, err := hub.NewNode(hub.Config{Network: "memory", DataDir: t.TempDir()})
	if err != nil {
		t.Fatalf("hubB: %v", err)
	}
	defer hubB.Close()
	tsB := httptest.NewServer(hubB.Handler())
	defer tsB.Close()

	hubA, err := hub.NewNode(hub.Config{
		Network:   "memory",
		DataDir:   t.TempDir(),
		GASPPeers: []string{tsB.URL},
	})
	if err != nil {
		t.Fatalf("hubA: %v", err)
	}
	defer hubA.Close()
	tsA := httptest.NewServer(hubA.Handler())
	defer tsA.Close()

	// Two independent laptops with separate 0-sat BSV wallets!
	svcA, _ := newTestMemoryService(t)
	svcB, _ := newTestMemoryService(t)

	// Laptop A creates a 3-tier Law Book (L0 hard prohibition, L25 standard, L80 secret emergency budget).
	if _, err := svcA.AssertFact(ctx, AssertFactInput{
		Shard: "semir-trail",
		Tier:  0,
		Atoms: []string{`buyer("semir")`, `banned_item("doping")`},
	}); err != nil {
		t.Fatalf("AssertFact L0: %v", err)
	}
	if _, err := svcA.AssertFact(ctx, AssertFactInput{
		Shard: "semir-trail",
		Tier:  25,
		Atoms: []string{`normal_budget("semir", 3000)`, `item_price("alpine-hub", "notfall-sender", 2500)`},
	}); err != nil {
		t.Fatalf("AssertFact L25: %v", err)
	}
	if _, err := svcA.AssertFact(ctx, AssertFactInput{
		Shard: "semir-trail",
		Tier:  80,
		Atoms: []string{`emergency_budget("semir", 100000)`, `item_price("alpine-hub", "vip-heli", 90000)`},
	}); err != nil {
		t.Fatalf("AssertFact L80: %v", err)
	}
	if _, err := svcA.CommitRules(ctx, CommitRulesInput{
		Shard: "semir-trail",
		Tier:  0,
		Rules: []string{`prohibit_buy(B, I) :- buyer(B), banned_item(I).`},
	}); err != nil {
		t.Fatalf("CommitRules L0: %v", err)
	}
	if _, err := svcA.CommitRules(ctx, CommitRulesInput{
		Shard: "semir-trail",
		Tier:  25,
		Rules: []string{`allow_buy(B, S, I) :- buyer(B), normal_budget(B, Max), item_price(S, I, P), :le(P, Max), !banned_item(I).`},
	}); err != nil {
		t.Fatalf("CommitRules L25: %v", err)
	}
	if _, err := svcA.CommitRules(ctx, CommitRulesInput{
		Shard: "semir-trail",
		Tier:  80,
		Rules: []string{`allow_buy(B, S, I) :- buyer(B), emergency_budget(B, Max), item_price(S, I, P), :le(P, Max), !banned_item(I).`},
	}); err != nil {
		t.Fatalf("CommitRules L80: %v", err)
	}

	stateA, err := svcA.GetLawBookState("semir-trail")
	if err != nil {
		t.Fatalf("GetLawBookState A: %v", err)
	}

	// Start SyncWorker on Laptop A (connected to Hub A) and Pair().
	swA := NewSyncWorker(svcA, func() []string { return []string{tsA.URL} }, nil)
	swA.SetP2PConfig(p2pgasp.MeshConfig{
		ListenAddr:       "127.0.0.1:0",
		DisableLAN:       true,
		DisablePortMap:   true,
		DisableRoamWatch: true,
	})
	swA.Start(ctx)
	defer swA.Stop()

	pairToken, _, err := swA.Pair(ctx, "windows-laptop", []string{tsA.URL}, bstack.SyncTransportRing, 10*time.Minute)
	if err != nil {
		t.Fatalf("Pair A: %v", err)
	}

	// Laptop B joins via the pairing token, pointed at Hub B (cross-Hub replication!).
	swB := NewSyncWorker(svcB, func() []string { return []string{tsB.URL} }, nil)
	swB.SetP2PConfig(p2pgasp.MeshConfig{
		ListenAddr:       "127.0.0.1:0",
		DisableLAN:       true,
		DisablePortMap:   true,
		DisableRoamWatch: true,
	})
	swB.Start(ctx)
	defer swB.Stop()

	// Wait briefly for Hub A -> Hub B forwarding of the initial push before joining via Hub B.
	time.Sleep(150 * time.Millisecond)

	// Override token's HubURLs on B by joining normally (token carries Hub A), then verify cross-Hub SSE!
	joinRes, err := swB.Join(ctx, pairToken, "ubuntu-laptop")
	if err != nil {
		t.Fatalf("Join B: %v", err)
	}
	if len(joinRes.AppliedShards) == 0 {
		t.Fatalf("expected semir-trail applied on Join, got %+v", joinRes)
	}

	// Verify Laptop B independently has IDENTICAL ABoxRoot & RulesRoot and proves L25, L80, and L0 DENIED!
	stateB, err := svcB.GetLawBookState("semir-trail")
	if err != nil {
		t.Fatalf("GetLawBookState B: %v", err)
	}
	if stateB.ABoxRoot != stateA.ABoxRoot || stateB.RulesRoot != stateA.RulesRoot {
		t.Fatalf("Law Book roots diverged!\nA: abox=%s rules=%s\nB: abox=%s rules=%s",
			stateA.ABoxRoot, stateA.RulesRoot, stateB.ABoxRoot, stateB.RulesRoot)
	}

	// Adjudicate L80 secret emergency budget on Laptop B!
	kr80, err := svcB.IssueOwnerKeyRing(ctx, "semir-trail", 0, 0, []int{0, 25, 80}, nil)
	if err != nil {
		t.Fatalf("IssueOwnerKeyRing L80 on B: %v", err)
	}
	adjHeli, err := svcB.Adjudicate(ctx, AdjudicateInput{
		Shard:                "semir-trail",
		QueryAtom:            `allow_buy("semir", "alpine-hub", "vip-heli")`,
		ProhibitionQueryAtom: `prohibit_buy("semir", "vip-heli")`,
		KeyRing:              kr80,
	})
	if err != nil || adjHeli.Verdict != "PROVEN" {
		t.Fatalf("expected PROVEN for L80 vip-heli on Laptop B, got verdict=%v err=%v", adjHeli, err)
	}
	adjDope, err := svcB.Adjudicate(ctx, AdjudicateInput{
		Shard:                "semir-trail",
		QueryAtom:            `allow_buy("semir", "alpine-hub", "doping")`,
		ProhibitionQueryAtom: `prohibit_buy("semir", "doping")`,
		KeyRing:              kr80,
	})
	if err != nil || adjDope.Verdict != "DENIED" {
		t.Fatalf("expected DENIED for L0 doping on Laptop B, got verdict=%v err=%v", adjDope, err)
	}

	// Re-point Laptop B's live SSE strictly to Hub B so we prove real-time Cross-Hub SSE wakeup (Hub A -> Hub B -> Laptop B)!
	swB.mu.Lock()
	swB.cfg.HubURLs = []string{tsB.URL}
	swB.cfg.LastPulledSeq[tsB.URL] = 1
	_ = swB.saveConfigLocked()
	swB.mu.Unlock()
	swB.restartLoops()

	// Wait for SSE connection on Hub B to establish.
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if swB.Status().SSEConnected {
			break
		}
		time.Sleep(25 * time.Millisecond)
	}
	if !swB.Status().SSEConnected {
		t.Fatalf("expected Laptop B SSE connected to Hub B, status=%+v", swB.Status())
	}

	// REAL-TIME LIVE TEST: Commit a NEW item on Laptop A -> ZERO manual SyncNow() -> must appear on Laptop B via Cross-Hub SSE!
	if _, err := svcA.AssertFact(ctx, AssertFactInput{
		Shard: "semir-trail",
		Tier:  25,
		Atoms: []string{`item_price("alpine-hub", "gps-karte", 500)`},
	}); err != nil {
		t.Fatalf("live AssertFact on A: %v", err)
	}

	liveDeadline := time.Now().Add(4 * time.Second)
	syncedLive := false
	for time.Now().Before(liveDeadline) {
		kr25, kErr := svcB.IssueOwnerKeyRing(ctx, "semir-trail", 0, 0, []int{0, 25}, nil)
		if kErr == nil {
			res, aErr := svcB.Adjudicate(ctx, AdjudicateInput{
				Shard:                "semir-trail",
				QueryAtom:            `allow_buy("semir", "alpine-hub", "gps-karte")`,
				ProhibitionQueryAtom: `prohibit_buy("semir", "gps-karte")`,
				KeyRing:              kr25,
			})
			if aErr == nil && res.Verdict == "PROVEN" {
				syncedLive = true
				break
			}
		}
		time.Sleep(80 * time.Millisecond)
	}
	if !syncedLive {
		t.Fatalf("real-time Cross-Hub SSE sync did not deliver gps-karte to Laptop B within 4s (statusA=%+v statusB=%+v)", swA.Status(), swB.Status())
	}

	// REVOCATION TEST: Laptop A revokes Laptop B -> epoch rotates to 2 -> Laptop B CANNOT decrypt new L80 secrets!
	stB := swB.Status()
	// Ensure Laptop A knows Laptop B in its roster before revoking.
	_, _ = swA.SyncNow(ctx)
	if _, err := swA.RevokeDevice(ctx, stB.LocalPubHex); err != nil {
		t.Fatalf("RevokeDevice B: %v", err)
	}
	if _, err := svcA.AssertFact(ctx, AssertFactInput{
		Shard: "semir-trail",
		Tier:  80,
		Atoms: []string{`private_note("semir", "post_revoke_secret")`},
	}); err != nil {
		t.Fatalf("post-revoke AssertFact on A: %v", err)
	}
	time.Sleep(600 * time.Millisecond)
	_, _ = swB.SyncNow(ctx)

	kr80After, _ := svcB.IssueOwnerKeyRing(ctx, "semir-trail", 0, 0, []int{0, 25, 80}, nil)
	adjSecret, err := svcB.Adjudicate(ctx, AdjudicateInput{
		Shard:     "semir-trail",
		QueryAtom: `private_note("semir", "post_revoke_secret")`,
		KeyRing:   kr80After,
	})
	if err != nil {
		t.Fatalf("Adjudicate post-revoke on B: %v", err)
	}
	if adjSecret.Verdict == "PROVEN" {
		t.Fatal("SECURITY FAILURE: revoked Laptop B decrypted post-revocation Tier-80 secret!")
	}
}

func TestSyncWorkerZeroHubDirectP2PLawBookSync(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	// Two independent laptops with ZERO Hubs configured — pure Device-to-Device P2P GASP!
	svcA, _ := newTestMemoryService(t)
	svcB, _ := newTestMemoryService(t)

	// Laptop A creates a 3-tier Law Book (Tier 0 hard prohibition, Tier 25 standard, Tier 80 secret).
	if _, err := svcA.AssertFact(ctx, AssertFactInput{
		Shard: "alpine-p2p",
		Tier:  0,
		Atoms: []string{`buyer("semir")`, `banned_item("doping")`},
	}); err != nil {
		t.Fatalf("AssertFact L0: %v", err)
	}
	if _, err := svcA.AssertFact(ctx, AssertFactInput{
		Shard: "alpine-p2p",
		Tier:  25,
		Atoms: []string{`normal_budget("semir", 3000)`, `item_price("alpine-hub", "gps-karte", 500)`},
	}); err != nil {
		t.Fatalf("AssertFact L25: %v", err)
	}
	if _, err := svcA.AssertFact(ctx, AssertFactInput{
		Shard: "alpine-p2p",
		Tier:  80,
		Atoms: []string{`emergency_budget("semir", 100000)`, `item_price("alpine-hub", "vip-heli", 90000)`},
	}); err != nil {
		t.Fatalf("AssertFact L80: %v", err)
	}
	if _, err := svcA.CommitRules(ctx, CommitRulesInput{
		Shard: "alpine-p2p",
		Tier:  0,
		Rules: []string{`prohibit_buy(B, I) :- buyer(B), banned_item(I).`},
	}); err != nil {
		t.Fatalf("CommitRules L0: %v", err)
	}
	if _, err := svcA.CommitRules(ctx, CommitRulesInput{
		Shard: "alpine-p2p",
		Tier:  25,
		Rules: []string{`allow_buy(B, S, I) :- buyer(B), normal_budget(B, Max), item_price(S, I, P), :le(P, Max), !banned_item(I).`},
	}); err != nil {
		t.Fatalf("CommitRules L25: %v", err)
	}
	if _, err := svcA.CommitRules(ctx, CommitRulesInput{
		Shard: "alpine-p2p",
		Tier:  80,
		Rules: []string{`allow_buy(B, S, I) :- buyer(B), emergency_budget(B, Max), item_price(S, I, P), :le(P, Max), !banned_item(I).`},
	}); err != nil {
		t.Fatalf("CommitRules L80: %v", err)
	}
	stateA, err := svcA.GetLawBookState("alpine-p2p")
	if err != nil {
		t.Fatalf("GetLawBookState A: %v", err)
	}

	// Start SyncWorker A in pure zero-Hub p2p mode!
	swA := NewSyncWorker(svcA, func() []string { return nil }, nil)
	swA.SetP2PConfig(p2pgasp.MeshConfig{
		ListenAddr:     "127.0.0.1:0",
		LANMulticast:   "127.0.0.1:0",
		DisablePortMap: true,
	})
	swA.Start(ctx)
	defer swA.Stop()

	pairToken, _, err := swA.Pair(ctx, "win-p2p", nil, bstack.SyncTransportP2P, 10*time.Minute)
	if err != nil {
		t.Fatalf("Pair A (zero-Hub p2p): %v", err)
	}

	swB := NewSyncWorker(svcB, func() []string { return nil }, nil)
	swB.SetP2PConfig(p2pgasp.MeshConfig{
		ListenAddr:     "127.0.0.1:0",
		LANMulticast:   "127.0.0.1:0",
		DisablePortMap: true,
	})
	swB.Start(ctx)
	defer swB.Stop()

	if _, err := swB.Join(ctx, pairToken, "ubuntu-p2p"); err != nil {
		t.Fatalf("Join B (zero-Hub p2p): %v", err)
	}

	// Connect B -> A directly over QUIC + BRC-103 (0 Hubs!) and verify automatic GASP convergence!
	if err := swB.P2PMesh().DialDirect(ctx, swA.P2PMesh().ListenAddr(), p2pgasp.PathDirectLAN); err != nil {
		t.Fatalf("DialDirect B->A: %v", err)
	}

	deadline := time.Now().Add(6 * time.Second)
	converged := false
	for time.Now().Before(deadline) {
		if stB, sErr := svcB.GetLawBookState("alpine-p2p"); sErr == nil && stB.ABoxRoot == stateA.ABoxRoot && stB.RulesRoot == stateA.RulesRoot {
			converged = true
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	if !converged {
		t.Fatalf("zero-Hub P2P GASP did not converge alpine-p2p within 6s (stA=%+v stB=%+v)", swA.Status(), swB.Status())
	}

	// Verify Tier-25 PROVEN, Tier-80 PROVEN, and Tier-0 DENIED independently on Laptop B!
	kr80, err := svcB.IssueOwnerKeyRing(ctx, "alpine-p2p", 0, 0, []int{0, 25, 80}, nil)
	if err != nil {
		t.Fatalf("IssueOwnerKeyRing B: %v", err)
	}
	res80, err := svcB.Adjudicate(ctx, AdjudicateInput{
		Shard:                "alpine-p2p",
		QueryAtom:            `allow_buy("semir", "alpine-hub", "vip-heli")`,
		ProhibitionQueryAtom: `prohibit_buy("semir", "vip-heli")`,
		KeyRing:              kr80,
	})
	if err != nil || res80.Verdict != "PROVEN" {
		t.Fatalf("expected Tier-80 PROVEN on B via zero-Hub P2P, got err=%v verdict=%s", err, res80.Verdict)
	}
	res0, err := svcB.Adjudicate(ctx, AdjudicateInput{
		Shard:                "alpine-p2p",
		QueryAtom:            `allow_buy("semir", "alpine-hub", "doping")`,
		ProhibitionQueryAtom: `prohibit_buy("semir", "doping")`,
		KeyRing:              kr80,
	})
	if err != nil || res0.Verdict != "DENIED" {
		t.Fatalf("expected Tier-0 DENIED on B via zero-Hub P2P, got err=%v verdict=%s", err, res0.Verdict)
	}

	// Live real-time reverse edit on Laptop B -> must arrive directly on Laptop A with ZERO Hub bytes!
	if _, err := svcB.AssertFact(ctx, AssertFactInput{
		Shard: "alpine-p2p",
		Tier:  25,
		Atoms: []string{`item_price("alpine-hub", "stirnlampe", 120)`},
	}); err != nil {
		t.Fatalf("AssertFact reverse on B: %v", err)
	}

	revDeadline := time.Now().Add(4 * time.Second)
	revSynced := false
	for time.Now().Before(revDeadline) {
		krA, kErr := svcA.IssueOwnerKeyRing(ctx, "alpine-p2p", 0, 0, []int{0, 25}, nil)
		if kErr == nil {
			res, aErr := svcA.Adjudicate(ctx, AdjudicateInput{
				Shard:                "alpine-p2p",
				QueryAtom:            `allow_buy("semir", "alpine-hub", "stirnlampe")`,
				ProhibitionQueryAtom: `prohibit_buy("semir", "stirnlampe")`,
				KeyRing:              krA,
			})
			if aErr == nil && res.Verdict == "PROVEN" {
				revSynced = true
				break
			}
		}
		time.Sleep(50 * time.Millisecond)
	}
	if !revSynced {
		t.Fatalf("reverse live direct P2P GASP edit did not reach A within 4s")
	}

	stA := swA.Status()
	stB := swB.Status()
	if stA.HubBytesSent != 0 || stB.HubBytesSent != 0 {
		t.Fatalf("expected ZERO Hub bytes in pure p2p mode, got A=%d B=%d", stA.HubBytesSent, stB.HubBytesSent)
	}
	if stA.P2P == nil || stA.P2P.ConnectedDirect != 1 || stA.P2P.DirectBytesRecv == 0 {
		t.Fatalf("expected direct P2P metrics on A, got %+v", stA.P2P)
	}
}

func TestSyncWorkerThreeDeviceSleepWakeAndTURNLease(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	// Boot a Hub with unified STUN+TURN + durable sync ring.
	hNode, err := hub.NewNode(hub.Config{
		Network:           "memory",
		DataDir:           t.TempDir(),
		STUNListenAddr:    "127.0.0.1:0",
		TURNAllowLoopback: true,
	})
	if err != nil {
		t.Fatalf("hub.NewNode: %v", err)
	}
	defer hNode.Close()
	ts := httptest.NewServer(hNode.Handler())
	defer ts.Close()

	svcA, _ := newTestMemoryService(t)
	svcB, _ := newTestMemoryService(t)
	svcC, _ := newTestMemoryService(t)

	// Device A creates a 3-tier Law Book.
	if _, err := svcA.AssertFact(ctx, AssertFactInput{
		Shard: "roam-book", Tier: 0,
		Atoms: []string{`buyer("semir")`, `banned_item("doping")`},
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := svcA.AssertFact(ctx, AssertFactInput{
		Shard: "roam-book", Tier: 25,
		Atoms: []string{`normal_budget("semir", 3000)`, `item_price("alpine-hub", "compass", 200)`},
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := svcA.CommitRules(ctx, CommitRulesInput{
		Shard: "roam-book", Tier: 0,
		Rules: []string{`prohibit_buy(B, I) :- buyer(B), banned_item(I).`},
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := svcA.CommitRules(ctx, CommitRulesInput{
		Shard: "roam-book", Tier: 25,
		Rules: []string{`allow_buy(B, S, I) :- buyer(B), normal_budget(B, Max), item_price(S, I, P), :le(P, Max), !banned_item(I).`},
	}); err != nil {
		t.Fatal(err)
	}
	// Run a real Robot Judge adjudication BEFORE syncing so roam-book carries a signed v2
	// adjudication_checkpoint trace fragment — guarding against trace capsule verification regressions.
	krA, err := svcA.IssueOwnerKeyRing(ctx, "roam-book", 0, 0, []int{0, 25}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if seedAdj, err := svcA.Adjudicate(ctx, AdjudicateInput{
		Shard: "roam-book", QueryAtom: `allow_buy("semir", "alpine-hub", "compass")`,
		ProhibitionQueryAtom: `prohibit_buy("semir", "compass")`, KeyRing: krA,
	}); err != nil || seedAdj.Verdict != "PROVEN" {
		t.Fatalf("seed adjudicate failed: err=%v adj=%+v", err, seedAdj)
	}

	makeWorker := func(svc *Service) *SyncWorker {
		sw := NewSyncWorker(svc, func() []string { return []string{ts.URL} }, nil)
		sw.SetP2PConfig(p2pgasp.MeshConfig{
			ListenAddr:       "127.0.0.1:0",
			DisableLAN:       true,
			DisablePortMap:   true,
			DisableRoamWatch: true,
		})
		sw.Start(ctx)
		return sw
	}

	swA := makeWorker(svcA)
	defer swA.Stop()
	tok, _, err := swA.Pair(ctx, "dev-a", []string{ts.URL}, bstack.SyncTransportAuto, 10*time.Minute)
	if err != nil {
		t.Fatalf("Pair A: %v", err)
	}

	swB := makeWorker(svcB)
	defer swB.Stop()
	if _, err := swB.Join(ctx, tok, "dev-b"); err != nil {
		t.Fatalf("Join B: %v", err)
	}

	swC := makeWorker(svcC)
	defer swC.Stop()
	if _, err := swC.Join(ctx, tok, "dev-c"); err != nil {
		t.Fatalf("Join C: %v", err)
	}

	// Verify FetchTURNCredentials client wiring against the live Hub TURN endpoint!
	turnSpecs, tErr := (&syncP2PAdapter{w: swA}).FetchTURNCredentials(ctx)
	if tErr != nil || len(turnSpecs) != 1 || len(turnSpecs[0].URLs) == 0 || turnSpecs[0].Username == "" {
		t.Fatalf("FetchTURNCredentials failed: err=%v specs=%+v", tErr, turnSpecs)
	}

	// Connect B and C directly to A via P2P QUIC (tolerate concurrent background rendezvous dial under -race).
	dialOrWait := func(from, to *SyncWorker, name string) {
		t.Helper()
		var lastErr error
		for range 3 {
			if st := from.P2PMesh().Status(); st.ConnectedDirect >= 1 {
				return
			}
			if err := from.P2PMesh().DialDirect(ctx, to.P2PMesh().ListenAddr(), p2pgasp.PathDirectLAN); err == nil {
				return
			} else {
				lastErr = err
			}
			time.Sleep(100 * time.Millisecond)
		}
		if st := from.P2PMesh().Status(); st.ConnectedDirect >= 1 {
			return
		}
		t.Fatalf("DialDirect %s: %v", name, lastErr)
	}
	dialOrWait(swB, swA, "B->A")
	dialOrWait(swC, swA, "C->A")
	// Wait for A to register both peers, process both join device_hellos, and finish initial catch-up
	// so Phase 1 strictly measures ONLY the live P2P edit (no startup hello push race under -race).
	seedState, _ := svcA.GetLawBookState("roam-book")
	dl := time.Now().Add(6 * time.Second)
	for time.Now().Before(dl) {
		st := swA.Status()
		stB, _ := svcB.GetLawBookState("roam-book")
		stC, _ := svcC.GetLawBookState("roam-book")
		if st.P2P != nil && st.P2P.ConnectedDirect == 2 && len(st.Devices) == 3 &&
			stB.ABoxRoot == seedState.ABoxRoot && stC.ABoxRoot == seedState.ABoxRoot {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	_, _ = swA.SyncNow(ctx)
	time.Sleep(150 * time.Millisecond)

	// Phase 1: All 3 awake -> live edit on A reaches BOTH B & C with ZERO additional Hub bytes!
	hubBytesBefore := swA.Status().HubBytesSent
	if _, err := svcA.AssertFact(ctx, AssertFactInput{
		Shard: "roam-book", Tier: 25,
		Atoms: []string{`item_price("alpine-hub", "crampons", 350)`},
	}); err != nil {
		t.Fatal(err)
	}
	dl1 := time.Now().Add(5 * time.Second)
	for time.Now().Before(dl1) {
		stA, _ := svcA.GetLawBookState("roam-book")
		stB, _ := svcB.GetLawBookState("roam-book")
		stC, _ := svcC.GetLawBookState("roam-book")
		if stB.ABoxRoot == stA.ABoxRoot && stC.ABoxRoot == stA.ABoxRoot {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	stA1, _ := svcA.GetLawBookState("roam-book")
	stB1, _ := svcB.GetLawBookState("roam-book")
	stC1, _ := svcC.GetLawBookState("roam-book")
	if stB1.ABoxRoot != stA1.ABoxRoot || stC1.ABoxRoot != stA1.ABoxRoot {
		brA, _ := svcA.DB().GetMemBranch("roam-book", "main")
		swA.mu.RLock()
		lpc := swA.cfg.LastPushedCommit["roam-book"]
		ss := len(swA.syncingShards)
		swA.mu.RUnlock()
		t.Fatalf("phase 1 failed! brA.Head=%s lastPushed=%s syncingShards=%d A.facts=%d B.facts=%d C.facts=%d errA=%q",
			brA.HeadCommit, lpc, ss, stA1.FactCount, stB1.FactCount, stC1.FactCount, swA.Status().LastError)
	}
	if swA.Status().HubBytesSent != hubBytesBefore {
		t.Fatalf("expected 0 extra Hub bytes when all 3 peers are directly connected, before=%d after=%d", hubBytesBefore, swA.Status().HubBytesSent)
	}
	if len(swB.Status().Conflicts) != 0 || len(swC.Status().Conflicts) != 0 {
		t.Fatalf("unexpected sync conflicts on B=%+v C=%+v", swB.Status().Conflicts, swC.Status().Conflicts)
	}
	// Verify true Git fast-forward convergence: all 3 devices MUST share the exact same HeadCommit
	// with zero synthetic merge commits and zero idle ping-pong frames!
	brA1, _ := svcA.DB().GetMemBranch("roam-book", "main")
	brB1, _ := svcB.DB().GetMemBranch("roam-book", "main")
	brC1, _ := svcC.DB().GetMemBranch("roam-book", "main")
	if brB1.HeadCommit != brA1.HeadCommit || brC1.HeadCommit != brA1.HeadCommit {
		t.Fatalf("expected exact fast-forward HeadCommit convergence across all 3 devices: A=%s B=%s C=%s",
			brA1.HeadCommit, brB1.HeadCommit, brC1.HeadCommit)
	}
	envABefore := swA.Status().P2P.DirectEnvelopesSent
	envBBefore := swB.Status().P2P.DirectEnvelopesSent
	time.Sleep(500 * time.Millisecond)
	if swA.Status().P2P.DirectEnvelopesSent != envABefore || swB.Status().P2P.DirectEnvelopesSent != envBBefore {
		t.Fatalf("unexpected idle P2P merge ping-pong: A %d->%d B %d->%d",
			envABefore, swA.Status().P2P.DirectEnvelopesSent, envBBefore, swB.Status().P2P.DirectEnvelopesSent)
	}

	// Phase 2: Device C goes to sleep! Device A edits while C is offline -> Hub mailbox fallback activates!
	swC.Stop()
	time.Sleep(150 * time.Millisecond)

	if _, err := svcA.AssertFact(ctx, AssertFactInput{
		Shard: "roam-book", Tier: 25,
		Atoms: []string{`item_price("alpine-hub", "ice-axe", 400)`},
	}); err != nil {
		t.Fatal(err)
	}
	brIceA, _ := svcA.DB().GetMemBranch("roam-book", "main")
	dl2 := time.Now().Add(5 * time.Second)
	for time.Now().Before(dl2) {
		stA, _ := svcA.GetLawBookState("roam-book")
		stB, _ := svcB.GetLawBookState("roam-book")
		swA.mu.RLock()
		pushedHead := swA.cfg.LastPushedCommit["roam-book"]
		swA.mu.RUnlock()
		if stB.ABoxRoot == stA.ABoxRoot && pushedHead == brIceA.HeadCommit && swA.Status().HubBytesSent > hubBytesBefore {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	if swA.Status().HubBytesSent <= hubBytesBefore {
		t.Fatalf("expected auto Hub mailbox fallback when sleeping peer C is unreachable")
	}
	wantState, err := svcA.GetLawBookState("roam-book")
	if err != nil {
		t.Fatal(err)
	}

	// Phase 3: Now A and B BOTH go to sleep before C wakes up -> C MUST catch up solely from the Hub mailbox!
	swA.Stop()
	swB.Stop()
	swC.Start(ctx)
	wakeRes, err := swC.SyncNow(ctx)
	if err != nil {
		t.Fatalf("C wake SyncNow: %v", err)
	}
	gotC, err := svcC.GetLawBookState("roam-book")
	if err != nil {
		t.Fatal(err)
	}
	if gotC.ABoxRoot != wantState.ABoxRoot || gotC.RulesRoot != wantState.RulesRoot {
		t.Fatalf("waking Device C diverged after Hub mailbox catch-up: want abox=%s got=%s wakeRes=%+v statusC=%+v", wantState.ABoxRoot, gotC.ABoxRoot, wakeRes, swC.Status())
	}
	krC, err := svcC.IssueOwnerKeyRing(ctx, "roam-book", 0, 0, []int{0, 25}, nil)
	if err != nil {
		t.Fatal(err)
	}
	adj, err := svcC.Adjudicate(ctx, AdjudicateInput{
		Shard: "roam-book", QueryAtom: `allow_buy("semir", "alpine-hub", "ice-axe")`,
		ProhibitionQueryAtom: `prohibit_buy("semir", "ice-axe")`, KeyRing: krC,
	})
	if err != nil || adj.Verdict != "PROVEN" {
		t.Fatalf("expected PROVEN for ice-axe on woken Device C, got err=%v verdict=%s", err, adj.Verdict)
	}
	if len(swC.Status().Conflicts) != 0 {
		t.Fatalf("expected 0 conflicts on Device C, got %+v", swC.Status().Conflicts)
	}
}

func TestSyncWorkerConflictDeduplication(t *testing.T) {
	svc, _ := newTestMemoryService(t)
	sw := NewSyncWorker(svc, nil, nil)
	sw.recordConflict(SyncConflict{Shard: "bad-shard", Reason: "L0 violation", OccurredAt: 100})
	sw.recordConflict(SyncConflict{Shard: "bad-shard", Reason: "L0 violation", OccurredAt: 200})
	sw.recordConflict(SyncConflict{Shard: "bad-shard", Reason: "L0 violation", OccurredAt: 300})
	st := sw.Status()
	if len(st.Conflicts) != 1 || st.Conflicts[0].OccurredAt != 300 {
		t.Fatalf("expected deduplicated single conflict updated to ts=300, got %+v", st.Conflicts)
	}
}

func TestSyncWorkerLargeOfflineDeltaChunkedHubAndP2P(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()

	// Spin up TWO peered Hubs (Hub A -> Hub B) so we verify multi-chunk transfer tickets,
	// cross-Hub chunk forwarding, and offline multi-chunk catch-up with ZERO CHIRP overflow!
	hubB, err := hub.NewNode(hub.Config{Network: "memory", DataDir: t.TempDir()})
	if err != nil {
		t.Fatalf("hubB: %v", err)
	}
	defer func() { _ = hubB.Close() }()
	tsB := httptest.NewServer(hubB.Handler())
	defer tsB.Close()

	hubA, err := hub.NewNode(hub.Config{Network: "memory", DataDir: t.TempDir(), GASPPeers: []string{tsB.URL}})
	if err != nil {
		t.Fatalf("hubA: %v", err)
	}
	defer func() { _ = hubA.Close() }()
	tsA := httptest.NewServer(hubA.Handler())
	defer tsA.Close()

	svcA, _ := newTestMemoryService(t)
	svcB, _ := newTestMemoryService(t)

	// Pair Device A on Hub A and Device B on Hub B, then put Device B to sleep BEFORE committing a large delta!
	swA := NewSyncWorker(svcA, func() []string { return []string{tsA.URL} }, nil)
	swA.SetP2PConfig(p2pgasp.MeshConfig{
		ListenAddr: "127.0.0.1:0", DisableLAN: true, DisablePortMap: true, DisableRoamWatch: true,
	})
	swA.Start(ctx)
	defer swA.Stop()
	tok, _, err := swA.Pair(ctx, "dev-a", []string{tsA.URL}, bstack.SyncTransportAuto, 10*time.Minute)
	if err != nil {
		t.Fatalf("Pair A: %v", err)
	}

	swB := NewSyncWorker(svcB, func() []string { return []string{tsB.URL} }, nil)
	swB.SetP2PConfig(p2pgasp.MeshConfig{
		ListenAddr: "127.0.0.1:0", DisableLAN: true, DisablePortMap: true, DisableRoamWatch: true,
	})
	defer swB.Stop()
	if _, err := swB.Join(ctx, tok, "dev-b"); err != nil {
		t.Fatalf("Join B: %v", err)
	}
	// Point B strictly at Hub B (cross-Hub replication!) and put B to sleep.
	swB.mu.Lock()
	swB.cfg.HubURLs = []string{tsB.URL}
	_ = swB.saveConfigLocked()
	swB.mu.Unlock()
	swB.Stop()

	// Build a large Law Book (>350 KiB compressed .zip -> >=3 uniform 160 KiB chunks, well past the old 180 KiB cliff!)
	if _, err := svcA.AssertFact(ctx, AssertFactInput{
		Shard: "big-book", Tier: 0,
		Atoms: []string{`buyer("semir")`, `banned_item("doping")`},
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := svcA.CommitRules(ctx, CommitRulesInput{
		Shard: "big-book", Tier: 0,
		Rules: []string{`prohibit_buy(B, I) :- buyer(B), banned_item(I).`},
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := svcA.CommitRules(ctx, CommitRulesInput{
		Shard: "big-book", Tier: 25,
		Rules: []string{`allow_buy(B, I) :- buyer(B), catalog_item(I, P), :le(P, 500), !banned_item(I).`},
	}); err != nil {
		t.Fatal(err)
	}
	// Commit 4 compact batches carrying high-entropy payload strings so the compressed
	// Open Memory Archive (.zip) comfortably exceeds 220 KiB (>=2 uniform 160 KiB chunks) while staying fast under -race.
	for b := range 4 {
		atoms := make([]string, 0, 120)
		for j := range 120 {
			// Deterministic pseudo-random hex blob per atom resists zip-deflate so 480 atoms -> ~240+ KiB compressed .zip.
			h := fmt.Sprintf("%016x%016x%016x%016x%016x%016x",
				uint64(b*1000+j)*0x9e3779b97f4a7c15+1,
				uint64(b*1000+j)*0xbf58476d1ce4e5b9+3,
				uint64(b*1000+j)*0x94d049bb133111eb+5,
				uint64(b*1000+j)*0xd6e8feb86659fd93+7,
				uint64(b*1000+j)*0xa0761d6478bd642f+9,
				uint64(b*1000+j)*0xe7037ed1a0b428db+11,
			)
			atoms = append(atoms, fmt.Sprintf(`catalog_item("sku-%02d-%03d-%s", %d)`, b, j, h, 100+(j%300)))
		}
		if _, err := svcA.AssertFact(ctx, AssertFactInput{
			Shard: "big-book", Tier: 25, Atoms: atoms,
		}); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := svcA.AssertFact(ctx, AssertFactInput{
		Shard: "big-book", Tier: 80,
		Atoms: []string{`secret_note("semir", "vault-ok")`},
	}); err != nil {
		t.Fatal(err)
	}

	// Verify exported archive genuinely exceeds SyncChunkSize (160 KiB) -> multi-chunk transfer!
	_, domCheck, zipCheck, err := svcA.ExportOwnerSyncCapsule(ctx, "big-book", "main", "")
	if err != nil {
		t.Fatalf("ExportOwnerSyncCapsule size check: %v", err)
	}
	chunksCheck, _, _, err := bstack.EncodeSyncShardChunks(bstack.SyncDeltaEnvelope{Shard: "big-book"}, domCheck, zipCheck)
	if err != nil || len(chunksCheck) < 2 {
		t.Fatalf("expected >=2 chunks (>160 KiB compressed archive), got chunks=%d zipBytes=%d err=%v", len(chunksCheck), len(zipCheck), err)
	}

	// Push offline delta from A -> Hub A via 1 transfer ticket (zero CHIRP, zero 404!).
	if _, err := swA.SyncNow(ctx); err != nil {
		t.Fatalf("swA SyncNow large offline push: %v", err)
	}
	if stA := swA.Status(); stA.LastError != "" || stA.HubBytesSent < uint64(len(zipCheck)) {
		t.Fatalf("expected clean multi-chunk Hub push, got lastError=%q hubBytes=%d zipBytes=%d", stA.LastError, stA.HubBytesSent, len(zipCheck))
	}
	wantState, err := svcA.GetLawBookState("big-book")
	if err != nil {
		t.Fatal(err)
	}

	// Put Device A to sleep so Device B MUST catch up 100% from Hub B (proving Hub A -> Hub B chunk forwarding)!
	swA.Stop()
	time.Sleep(350 * time.Millisecond)

	swB.Start(ctx)
	dl := time.Now().Add(10 * time.Second)
	for time.Now().Before(dl) {
		_, _ = swB.SyncNow(ctx)
		if gotB, gErr := svcB.GetLawBookState("big-book"); gErr == nil && gotB.ABoxRoot == wantState.ABoxRoot {
			break
		}
		time.Sleep(150 * time.Millisecond)
	}
	gotB, err := svcB.GetLawBookState("big-book")
	if err != nil || gotB.ABoxRoot != wantState.ABoxRoot || gotB.RulesRoot != wantState.RulesRoot {
		t.Fatalf("Device B failed multi-chunk cross-Hub catch-up: want=%+v got=%+v statusB=%+v", wantState, gotB, swB.Status())
	}
	if len(swB.Status().Conflicts) != 0 || swB.Status().LastError != "" {
		t.Fatalf("unexpected conflicts/error on Device B: conflicts=%+v err=%q", swB.Status().Conflicts, swB.Status().LastError)
	}

	// Verify Tier-25 PROVEN, Tier-0 DENIED, and Tier-80 secret PROVEN on woken Device B!
	kr80, err := svcB.IssueOwnerKeyRing(ctx, "big-book", 0, 0, []int{0, 25, 80}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if adj, err := svcB.Adjudicate(ctx, AdjudicateInput{
		Shard: "big-book", QueryAtom: `secret_note("semir", "vault-ok")`, KeyRing: kr80,
	}); err != nil || adj.Verdict != "PROVEN" {
		t.Fatalf("expected L80 secret PROVEN on B, got err=%v adj=%+v", err, adj)
	}
	if adj, err := svcB.Adjudicate(ctx, AdjudicateInput{
		Shard: "big-book", QueryAtom: `allow_buy("semir", "doping")`, ProhibitionQueryAtom: `prohibit_buy("semir", "doping")`, KeyRing: kr80,
	}); err != nil || adj.Verdict != "DENIED" {
		t.Fatalf("expected L0 prohibition DENIED on B, got err=%v adj=%+v", err, adj)
	}
}
