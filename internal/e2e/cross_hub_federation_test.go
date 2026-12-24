package e2e_test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/kryptokrates/nektar-core/bstack"
	"github.com/kryptokrates/nektar-core/chain"
	"github.com/kryptokrates/nektar-core/discovery"
	"github.com/kryptokrates/nektar-core/fabric"
	"github.com/kryptokrates/nektar-core/hub"
	"github.com/kryptokrates/nektar-core/store"
	"github.com/kryptokrates/nektar/internal/judge"
	"github.com/kryptokrates/nektar/internal/reasoning"
	"github.com/kryptokrates/nektar/internal/server"

	"github.com/kryptokrates/nektar-core/spendguard"
)

type testAgent struct {
	name    string
	dataDir string
	natOnly bool
	mem     *judge.Service
	disc    *discovery.Service
	app     *server.App
	ts      *httptest.Server
	hubNode *hub.Node
	hubTS   *httptest.Server
}

type agentOpts struct {
	name          string
	hubURLs       []string
	isHub         bool
	hubDBPath     string
	natOnly       bool
	apiToken      string
	operatorToken string
	spendGuardCap uint64
	sharedChain   *chain.SharedMemoryChain
}

func spawnAgent(t *testing.T, ctx context.Context, opts agentOpts) *testAgent {
	t.Helper()
	dir := t.TempDir()
	db, err := store.Open(filepath.Join(dir, "nektar.sqlite"))
	if err != nil {
		t.Fatalf("%s store.Open: %v", opts.name, err)
	}
	t.Cleanup(func() { _ = db.Close() })

	sg := spendguard.SpendGuardOpts{MaxFeeSatsPerTx: 50_000, MaxSpendSatsDay: 5_000_000}
	if opts.spendGuardCap > 0 {
		sg.MaxSpendSatsDay = opts.spendGuardCap
	}
	port, err := chain.Open(ctx, chain.Config{Network: "memory", DataDir: dir, SpendGuard: sg, SharedMemoryChain: opts.sharedChain})
	if err != nil {
		t.Fatalf("%s chain.Open: %v", opts.name, err)
	}
	t.Cleanup(func() { _ = port.Close() })
	if port.Engine() != nil {
		_, _ = port.Engine().FuelKeeper().WarmFuel(ctx, 12, 5000)
	}

	objStore, err := bstack.NewFileObjectStore(dir)
	if err != nil {
		t.Fatalf("%s objStore: %v", opts.name, err)
	}
	mem, err := judge.New(db, port, bstack.NewGroupRegistry(), objStore, judge.Config{
		DatalogRules: []string{
			`trusted_host(X) :- owns(X, Y), verified(Y).`,
		},
	})
	if err != nil {
		t.Fatalf("%s judge.New: %v", opts.name, err)
	}
	t.Cleanup(func() { _ = mem.Close() })

	var hubNode *hub.Node
	var hubTS *httptest.Server
	if opts.isHub {
		hCfg := hub.Config{
			Network:      "memory",
			DBPath:       opts.hubDBPath,
			EnableFinger: true,
			EnableBbox:   true,
			EnableBstore: true,
			EnableFabric: true,
		}
		if opts.sharedChain != nil {
			hCfg.ChainTracker = opts.sharedChain
		}
		hubNode, err = hub.NewNode(hCfg)
		if err != nil {
			t.Fatalf("%s hub.NewNode: %v", opts.name, err)
		}
		hubTS = httptest.NewServer(hubNode.Handler())
		t.Cleanup(func() {
			hubTS.CloseClientConnections()
			hubTS.Close()
			_ = hubNode.Close()
		})
	}

	hubURLs := append([]string(nil), opts.hubURLs...)
	if hubTS != nil && len(hubURLs) == 0 {
		hubURLs = []string{hubTS.URL}
	}
	disc := discovery.New(mem.Base(), hubURLs, nil)
	var overlayOrigin string
	if hubTS != nil {
		overlayOrigin = hubTS.URL
	}
	app, err := server.NewApp(mem, server.Config{
		DataDir:       dir,
		APIToken:      opts.apiToken,
		OperatorToken: opts.operatorToken,
		Hub:           hubNode,
		OverlayOrigin: overlayOrigin,
		Discovery:     disc,
	})
	if err != nil {
		t.Fatalf("%s server.NewApp: %v", opts.name, err)
	}
	ts := httptest.NewServer(app.Handler())
	t.Cleanup(func() {
		ts.CloseClientConnections()
		ts.Close()
		app.Close()
	})

	return &testAgent{
		name:    opts.name,
		dataDir: dir,
		natOnly: opts.natOnly,
		mem:     mem,
		disc:    disc,
		app:     app,
		ts:      ts,
		hubNode: hubNode,
		hubTS:   hubTS,
	}
}

// TestCrossHubSixHubFederationE2E validates a full 6-Hub (1 primary + 5 sibling overlay replicas)
// federated topology with 5 distinct agents (1 per sibling replica, including a NAT-only agent on Hub 5):
//   - Cross-hub BRC-223 `tm_finger` overlay replication across Spine + Hub 1..5
//   - Full protocol surface (MCP stdio bridge, REST, online & offline `nektarr1.*` receipt verification)
//   - Adversarial fail-closed checks (tampered receipt, 401 auth gate, SpendGuard cap)
func TestCrossHubSixHubFederationE2E(t *testing.T) {
	t.Setenv("NEKTAR_ALLOW_LOCAL_PEERS", "1")
	ctx, cancel := context.WithCancel(context.Background())
	shared := chain.NewSharedMemoryChain()

	// 1. Spawn primary overlay replica + 5 sibling overlay replicas (hub1..hub5), all on bare origins!
	spine := spawnAgent(t, ctx, agentOpts{
		name:          "spine",
		isHub:         true,
		hubDBPath:     filepath.Join(t.TempDir(), "spine.sqlite"),
		apiToken:      "spine-tok",
		operatorToken: "spine-op",
		sharedChain:   shared,
	})
	spineURL := spine.hubTS.URL

	leaves := make([]*testAgent, 5)
	leafURLs := make([]string, 5)
	for i := range 5 {
		name := fmt.Sprintf("hub%d", i+1)
		leaves[i] = spawnAgent(t, ctx, agentOpts{
			name:          name,
			isHub:         true,
			hubDBPath:     filepath.Join(t.TempDir(), name+".sqlite"),
			apiToken:      name + "-tok",
			operatorToken: name + "-op",
			sharedChain:   shared,
		})
		leafURLs[i] = leaves[i].hubTS.URL
	}

	fedTopics := []string{
		bstack.BfingerTopic,
		"tm_bbox_" + spine.hubNode.DefaultBboxOffice(),
	}
	leafAddrs := make([]netip.AddrPort, 5)
	for i := range 5 {
		leafAddrs[i] = leaves[i].hubNode.FabricServer().UDPAddr()
	}
	spineSub, spErr := fabric.StartSubscriber(ctx, fabric.SubscriberConfig{
		Label:     "cross-hub-spine-up",
		Upstreams: leafAddrs,
		OnObject: func(octx context.Context, ev fabric.DeliveryEvent) {
			topics := ev.Topics
			if len(topics) == 0 && ev.Topic != "" {
				topics = []string{ev.Topic}
			}
			_, _ = spine.hubNode.Submit(octx, ev.BEEF, topics)
		},
	})
	if spErr != nil {
		t.Fatalf("spine StartSubscriber: %v", spErr)
	}
	t.Cleanup(func() { _ = spineSub.Close() })
	spineSub.SetTopics(fedTopics)

	for i := range 5 {
		leaf := leaves[i]
		sub, sErr := fabric.StartSubscriber(ctx, fabric.SubscriberConfig{
			Label:     fmt.Sprintf("cross-hub-leaf-%d", i+1),
			Upstreams: []netip.AddrPort{spine.hubNode.FabricServer().UDPAddr()},
			OnObject: func(octx context.Context, ev fabric.DeliveryEvent) {
				topics := ev.Topics
				if len(topics) == 0 && ev.Topic != "" {
					topics = []string{ev.Topic}
				}
				_, _ = leaf.hubNode.Submit(octx, ev.BEEF, topics)
			},
		})
		if sErr != nil {
			t.Fatalf("leaf %d StartSubscriber: %v", i+1, sErr)
		}
		t.Cleanup(func() { _ = sub.Close() })
		sub.SetTopics(fedTopics)
	}

	// 2. Spawn 5 Agents — each connected to a DIFFERENT Leaf Hub!
	agent1 := spawnAgent(t, ctx, agentOpts{name: "agent1-h1", hubURLs: []string{leafURLs[0]}, sharedChain: shared})
	agent2 := spawnAgent(t, ctx, agentOpts{name: "agent2-h2", hubURLs: []string{leafURLs[1]}, sharedChain: shared})
	agent3 := spawnAgent(t, ctx, agentOpts{name: "agent3-h3", hubURLs: []string{leafURLs[2]}, sharedChain: shared})
	agent4 := spawnAgent(t, ctx, agentOpts{name: "agent4-h4", hubURLs: []string{leafURLs[3]}, sharedChain: shared})
	agent5NAT := spawnAgent(t, ctx, agentOpts{name: "agent5-h5-nat", hubURLs: []string{leafURLs[4]}, natOnly: true, sharedChain: shared})

	// Cancel federation goroutines BEFORE httptest servers tear down (t.Cleanup is LIFO).
	t.Cleanup(func() {
		cancel()
		spine.ts.CloseClientConnections()
		for _, lf := range leaves {
			lf.ts.CloseClientConnections()
		}
	})

	allAgents := []*testAgent{agent1, agent2, agent3, agent4, agent5NAT}

	// Allow BRC-223 UDP interest registrations across spine <-> leaves to settle before publishing profiles.
	time.Sleep(250 * time.Millisecond)

	for _, a := range allAgents {
		fields := map[string]string{"name": a.name}
		if !a.natOnly {
			fields["publicUrl"] = a.ts.URL
		}
		if _, err := a.disc.PublishFingerProfileCtx(ctx, fields); err != nil {
			t.Fatalf("%s PublishFingerProfileCtx: %v", a.name, err)
		}
	}

	// =========================================================================
	// PHASE 1: CROSS-HUB BRC-223 `tm_finger` CONVERGENCE ACROSS ALL 6 HUBS
	// =========================================================================
	t.Run("Phase1_SixHubGossipConvergence", func(t *testing.T) {
		wantPubs := map[string]string{
			agent1.mem.Chain().IdentityPubHex():    "agent1-h1",
			agent2.mem.Chain().IdentityPubHex():    "agent2-h2",
			agent3.mem.Chain().IdentityPubHex():    "agent3-h3",
			agent4.mem.Chain().IdentityPubHex():    "agent4-h4",
			agent5NAT.mem.Chain().IdentityPubHex(): "agent5-h5-nat",
		}
		allHubURLs := append([]string{spineURL}, leafURLs...)
		deadline := time.Now().Add(15 * time.Second)
		for idx, hURL := range allHubURLs {
			seen := map[string]bool{}
			for time.Now().Before(deadline) {
				for pub := range wantPubs {
					if seen[pub] {
						continue
					}
					if ver, _, lErr := agent3.disc.LookupFingerProfileOnHostsCtx(ctx, []string{hURL}, pub); lErr == nil && ver != nil {
						seen[pub] = true
					}
				}
				if len(seen) == len(wantPubs) {
					break
				}
				time.Sleep(100 * time.Millisecond)
			}
			if len(seen) != len(wantPubs) {
				t.Fatalf("hub[%d] (%s) converged only %d/%d cross-hub agents on ls_finger", idx, hURL, len(seen), len(wantPubs))
			}
		}
		// Verify 6 distinct Hub identity pubkeys via /.well-known/nektar.
		hubPubs := map[string]bool{}
		for _, h := range append([]*testAgent{spine}, leaves...) {
			resp, err := http.Get(h.ts.URL + "/.well-known/nektar")
			if err != nil || resp.StatusCode != http.StatusOK {
				t.Fatalf("%s /.well-known/nektar failed: %v", h.name, err)
			}
			var card map[string]any
			_ = json.NewDecoder(resp.Body).Decode(&card)
			resp.Body.Close()
			pub, _ := card["identityPub"].(string)
			if pub == "" || hubPubs[pub] {
				t.Fatalf("%s missing or duplicate identityPub=%q", h.name, pub)
			}
			hubPubs[pub] = true
		}
		if len(hubPubs) != 6 {
			t.Fatalf("expected 6 distinct Hub identityPubs, got %d", len(hubPubs))
		}
	})

	// =========================================================================
	// PHASE 2: ANCHORED MEMORY, GROUNDED RECEIPTS & TAMPER FAIL-CLOSED
	// =========================================================================
	t.Run("Phase2_AnchoredMemoryAndReceiptVerification", func(t *testing.T) {
		_, err := agent3.mem.Remember(ctx, judge.RememberInput{
			Shard:      "travel/rebook",
			Text:       "Verified EU261 flight rebook playbook: invoke Article 8 rerouting desk before accepting voucher.",
			Source:     "agent3",
			AutoAnchor: true,
		})
		if err != nil {
			t.Fatalf("agent3 remember: %v", err)
		}

		ans, err := agent3.mem.GroundedAnswer(ctx, judge.GroundedAnswerInput{
			Claims: []reasoning.Claim{{
				Text:  "Verified EU261 flight rebook playbook: invoke Article 8 rerouting desk before accepting voucher.",
				Cites: []reasoning.FragmentRef{{Shard: "travel/rebook", Seq: 1}},
			}},
		})
		if err != nil || ans.ReceiptToken == "" {
			t.Fatalf("GroundedAnswer failed: err=%v ans=%+v", err, ans)
		}
		vr, err := agent3.mem.VerifyReceipt(ctx, ans.ReceiptToken)
		if err != nil || !vr.OK {
			t.Fatalf("offline VerifyReceipt failed: err=%v vr=%+v", err, vr)
		}
		httpVer, err := http.Get(agent3.ts.URL + "/v1/verify/" + ans.ReceiptToken)
		if err != nil || httpVer.StatusCode != http.StatusOK {
			t.Fatalf("HTTP /v1/verify failed: err=%v resp=%+v", err, httpVer)
		}
		var verJSON map[string]any
		_ = json.NewDecoder(httpVer.Body).Decode(&verJSON)
		httpVer.Body.Close()
		if verJSON["ok"] != true {
			t.Fatalf("expected HTTP /v1/verify ok=true, got %+v", verJSON)
		}

		// Adversarial check: tampered receipt MUST fail closed!
		tampered := ans.ReceiptToken[:len(ans.ReceiptToken)-4] + "ZZZZ"
		if tv, _ := agent3.mem.VerifyReceipt(ctx, tampered); tv != nil && tv.OK {
			t.Fatalf("tampered receipt MUST fail closed, got ok=true")
		}
	})

	// =========================================================================
	// PHASE 3: MCP STDIO + FAIL-CLOSED AUTH & SPENDGUARD
	// =========================================================================
	t.Run("Phase3_MCPAndFailClosedSecurity", func(t *testing.T) {
		in := `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"rules","arguments":{"action":"state","ledger":"travel/rebook"}}}` + "\n"
		var out bytes.Buffer
		if err := server.RunStdioBridgeWithOptions(ctx, server.StdioBridgeOptions{DaemonURL: agent3.ts.URL}, strings.NewReader(in), &out); err != nil {
			t.Fatalf("MCP stdio bridge failed: %v", err)
		}
		if !strings.Contains(out.String(), "travel/rebook") {
			t.Fatalf("MCP stdio ledger state missing anchored shard: %s", out.String())
		}

		// Unauthenticated operator endpoints on all 6 Hubs MUST return 401!
		for _, h := range append([]*testAgent{spine}, leaves...) {
			r401, err := http.Get(h.ts.URL + "/v1/wallet")
			if err != nil {
				t.Fatalf("%s /v1/wallet req err: %v", h.name, err)
			}
			r401.Body.Close()
			if r401.StatusCode != http.StatusUnauthorized {
				t.Fatalf("%s expected 401 on unauthenticated /v1/wallet, got %d", h.name, r401.StatusCode)
			}
		}

		// SpendGuard fail-closed daily cap enforcement!
		capped := spawnAgent(t, ctx, agentOpts{name: "capped", hubURLs: []string{leafURLs[0]}, spendGuardCap: 200})
		if _, err := capped.mem.Chain().SpendGuard().Reserve(500, 10); err == nil {
			t.Fatal("expected SpendGuard daily cap breach to fail closed")
		}
	})
}
