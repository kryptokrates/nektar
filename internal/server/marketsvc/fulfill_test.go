package marketsvc

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/kryptokrates/nektar-core/bstack"
	"github.com/kryptokrates/nektar-core/chain"
	"github.com/kryptokrates/nektar-core/marketpolicy"
	"github.com/kryptokrates/nektar-core/store"
	"github.com/kryptokrates/nektar/internal/judge"
)

type testMarketNode struct {
	eng             *Engine
	mem             *judge.Service
	pubHex          string
	server          *httptest.Server
	mu              sync.Mutex
	lastDeliverBbox bool
	shareCalls      int
	adoptedPackets  []string
	adoptedSpaces   []string
	forceAdoptFail  bool
}

func newCrossNodeTestPeer(t *testing.T, funded bool, seqLevels map[int64]int) *testMarketNode {
	t.Helper()
	ctx := context.Background()
	db, err := store.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	port, err := chain.Open(ctx, chain.Config{Network: "memory", DataDir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = port.Close() })
	if funded {
		if err := port.FundTestChainCoins(ctx); err != nil {
			t.Fatalf("FundTestChainCoins: %v", err)
		}
	}
	mem, err := judge.New(db, port, bstack.NewGroupRegistry(), bstack.NewMemoryObjectStore(), judge.Config{})
	if err != nil {
		t.Fatal(err)
	}

	node := &testMarketNode{
		mem:    mem,
		pubHex: strings.ToLower(port.IdentityPubHex()),
	}

	comp := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/share":
			var req struct {
				Space             string `json:"space"`
				Seq               int64  `json:"seq"`
				Title             string `json:"title"`
				DeliveryMode      string `json:"deliveryMode"`
				OwnerVaultRelease bool   `json:"ownerVaultRelease"`
				RecipientPubHex   string `json:"recipientPubHex"`
				PaymentTxID       string `json:"paymentTxid"`
				DryRun            bool   `json:"dryRun"`
				DeliverBbox       bool   `json:"deliverBbox"`
			}
			_ = json.NewDecoder(r.Body).Decode(&req)
			lvl := seqLevels[req.Seq]
			node.mu.Lock()
			node.shareCalls++
			node.lastDeliverBbox = req.DeliverBbox
			node.mu.Unlock()
			if lvl >= 80 && !req.OwnerVaultRelease {
				w.WriteHeader(http.StatusBadRequest)
				_, _ = w.Write([]byte(`{"error":"memory: Vault Access Level fragments cannot be transferred in a foreign MemoryPacket"}`))
				return
			}
			mode := req.DeliveryMode
			if lvl >= 80 {
				mode = "vault_e2e"
			} else if lvl >= 25 && (mode == "" || mode == "public") {
				mode = "context_e2e"
			}
			var pktB64 string
			if !req.DryRun {
				payload, _ := json.Marshal(map[string]any{
					"format":    "nektar-memory-packet",
					"space":     req.Space,
					"seq":       req.Seq,
					"recipient": req.RecipientPubHex,
					"paymentTx": req.PaymentTxID,
					"vault":     req.OwnerVaultRelease,
				})
				pktB64 = base64.StdEncoding.EncodeToString(payload)
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"ok":                   true,
				"sourceSpace":          req.Space,
				"sourceSeq":            max(req.Seq, 1),
				"maxAccessLevel":       lvl,
				"deliveryMode":         mode,
				"title":                firstNonEmpty(req.Title, "Verified Fragment"),
				"qualityTier":          "verify_pass",
				"resolvedRecipientPub": strings.ToLower(strings.TrimSpace(req.RecipientPubHex)),
				"sanitizedMarkdown":    "Verified safe fragment body.",
				"packetBase64":         pktB64,
				"shared":               []map[string]any{{"kind": "fix", "label": "selected fragment"}},
				"keptPrivate":          []map[string]any{{"kind": "clean", "label": "private notes excluded"}},
			})
		case "/v1/adopt":
			var req struct {
				Source string `json:"source"`
				Space  string `json:"space"`
			}
			_ = json.NewDecoder(r.Body).Decode(&req)
			node.mu.Lock()
			fail := node.forceAdoptFail
			if !fail {
				node.adoptedPackets = append(node.adoptedPackets, req.Source)
				node.adoptedSpaces = append(node.adoptedSpaces, req.Space)
			}
			node.mu.Unlock()
			if fail {
				w.WriteHeader(http.StatusBadRequest)
				_, _ = w.Write([]byte(`{"error":"adopt: blocked unsafe content in external MemoryPacket"}`))
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "imported": 1})
		default:
			_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "notes": []any{}})
		}
	}))
	t.Cleanup(comp.Close)

	eng := New(mem, nil, comp.Client(), t.TempDir())
	eng.SetCompanionURL(comp.URL)
	node.eng = eng

	mux := http.NewServeMux()
	passThrough := func(h http.Handler) http.Handler { return h }
	callerInfo := func(ctx context.Context) (bool, bool, string) { return false, true, "" }
	RegisterRoutes(mux, func() *Engine { return eng }, callerInfo, passThrough, passThrough, passThrough)
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	node.server = srv
	eng.SetSellerEndpoint(srv.URL)
	return node
}

func allowSellerOnBuyer(t *testing.T, buyer *testMarketNode, sellerPubHex string) {
	t.Helper()
	ctx := context.Background()
	env, err := buyer.eng.ApplyPreset(ctx, marketpolicy.PresetOpenCreator)
	if err != nil {
		t.Fatal(err)
	}
	pol := env.Policy
	pol.Spend.DestAllowlist = append(pol.Spend.DestAllowlist, sellerPubHex)
	if _, err := buyer.eng.SavePolicy(ctx, pol); err != nil {
		t.Fatal(err)
	}
}

func TestGap1AuthoritativeAccessLevelAndOperatorAuthHardening(t *testing.T) {
	ctx := context.Background()
	seller := newCrossNodeTestPeer(t, false, map[int64]int{42: 25, 99: 80})

	// 1. Policy disables PublishContext; caller tries to lie AccessLevel=0 on a real Context (level 25) fragment.
	env, err := seller.eng.GetPolicyEnvelope(ctx)
	if err != nil {
		t.Fatal(err)
	}
	pol := env.Policy
	pol.Capabilities.Human.PublishContext = false
	if _, err := seller.eng.SavePolicy(ctx, pol); err != nil {
		t.Fatal(err)
	}
	if _, err := seller.eng.Publish(ctx, PublishInput{
		Space:       "nektar",
		Seq:         42,
		AccessLevel: 0, // LIE: actual DB level is 25 (Context)!
		PriceSats:   0,
	}); err == nil || !strings.Contains(err.Error(), marketpolicy.CodeCapabilityDenied) {
		t.Fatalf("SECURITY FAILURE: lying accessLevel=0 bypassed PublishContext policy toggle, got err=%v", err)
	}

	// 2. When PublishContext IS enabled, lying accessLevel=0 on seq 42 MUST still upgrade to context_e2e with empty ChirpURL!
	pol.Capabilities.Human.PublishContext = true
	if _, err := seller.eng.SavePolicy(ctx, pol); err != nil {
		t.Fatal(err)
	}
	rec, err := seller.eng.Publish(ctx, PublishInput{
		Space:       "nektar",
		Seq:         42,
		AccessLevel: 0, // LIE: must be upgraded server-side to 25 (context_e2e)!
		PriceSats:   200,
	})
	if err != nil {
		t.Fatalf("Publish upgraded Context E2E: %v", err)
	}
	if rec.AccessTier != "context_e2e" || rec.ChirpURL != "" {
		t.Fatalf("SECURITY FAILURE: Context fragment was not upgraded to context_e2e without CHIRP, got %+v", rec)
	}

	// 3. Lying accessLevel=0 on a real Vault (level 80) fragment is caught & blocked BEFORE Step 0!
	if _, err := seller.eng.Publish(ctx, PublishInput{
		Space:       "nektar",
		Seq:         99,
		AccessLevel: 0, // LIE: actual DB level is 80 (Vault)!
		PriceSats:   200,
	}); err == nil || !strings.Contains(err.Error(), marketpolicy.CodeVaultDisabled) {
		t.Fatalf("SECURITY FAILURE: lying accessLevel=0 on Vault seq=99 was not blocked, got err=%v", err)
	}

	// 4. Non-operator HTTP caller cannot assert ownerVaultConfirmed or humanOverrideConfirmed!
	nonOpMux := http.NewServeMux()
	pass := func(h http.Handler) http.Handler { return h }
	nonOpCaller := func(ctx context.Context) (bool, bool, string) { return false, false, "" }
	RegisterRoutes(nonOpMux, func() *Engine { return seller.eng }, nonOpCaller, pass, pass, pass)

	pubReq := httptest.NewRequest(http.MethodPost, "/v1/market/publish", bytes.NewBufferString(`{"space":"nektar","seq":99,"accessLevel":80,"ownerVaultConfirmed":true}`))
	pubW := httptest.NewRecorder()
	nonOpMux.ServeHTTP(pubW, pubReq)
	if pubW.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for non-operator ownerVaultConfirmed on /v1/market/publish, got %d (%s)", pubW.Code, pubW.Body.String())
	}

	buyReq := httptest.NewRequest(http.MethodPost, "/v1/market/buy", bytes.NewBufferString(`{"offerId":"off-x","humanOverrideConfirmed":true}`))
	buyW := httptest.NewRecorder()
	nonOpMux.ServeHTTP(buyW, buyReq)
	if buyW.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for non-operator humanOverrideConfirmed on /v1/market/buy, got %d (%s)", buyW.Code, buyW.Body.String())
	}
}

func TestGap4NoPrematureBboxDeliveryAndFailClosedBuyAbort(t *testing.T) {
	ctx := context.Background()
	seller := newCrossNodeTestPeer(t, false, map[int64]int{42: 25})
	buyer := newCrossNodeTestPeer(t, true, nil)
	if _, err := seller.eng.ApplyPreset(ctx, marketpolicy.PresetOpenCreator); err != nil {
		t.Fatal(err)
	}
	allowSellerOnBuyer(t, buyer, seller.pubHex)

	// 1. Publishing a PAID context_e2e listing MUST NOT deliver bbox before payment!
	listing, err := seller.eng.Publish(ctx, PublishInput{
		Space:           "nektar",
		Seq:             42,
		AccessLevel:     25,
		PriceSats:       250,
		RecipientHandle: buyer.pubHex,
		Title:           "Paid Private Context Note",
	})
	if err != nil {
		t.Fatalf("Publish paid context_e2e: %v", err)
	}
	seller.mu.Lock()
	deliveredAtPublish := seller.lastDeliverBbox
	seller.mu.Unlock()
	if deliveredAtPublish {
		t.Fatal("SECURITY FAILURE: paid context_e2e listing triggered deliverBbox at publish time before payment!")
	}

	// 2. If delivery/adoption fails on ANY tier (including context_e2e with ChirpURL==""), Buy MUST abort payment!
	// Seed listing onto buyer without SellerEndpoint so fulfillment cannot deliver bytes.
	noEndpointListing := *listing
	noEndpointListing.IsMine = false
	noEndpointListing.SellerEndpoint = ""
	noEndpointListing.ChirpURL = ""
	noEndpointListing.PacketBase64 = ""
	buyer.eng.mu.Lock()
	st := buyer.eng.loadStateLocked()
	st.Listings = append(st.Listings, noEndpointListing)
	_ = buyer.eng.saveStateLocked(st)
	buyer.eng.mu.Unlock()

	// Note: because listing is in buyer's st.Listings with IsMine=false, simulate remote unreachable seller by passing dead SellerURL.
	deadSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
		_, _ = w.Write([]byte(`{"error":"seller crashed"}`))
	}))
	deadSrv.Close()

	if _, err := buyer.eng.Buy(ctx, BuyInput{
		OfferID:   listing.OfferID,
		SellerURL: deadSrv.URL,
	}); err == nil || !strings.Contains(err.Error(), "zero satoshis broadcast") {
		t.Fatalf("SECURITY FAILURE: Buy did not abort payment on failed context_e2e delivery, got err=%v", err)
	}
	ov, _ := buyer.eng.Overview(ctx, "")
	if len(ov.Purchased) != 0 {
		t.Fatalf("expected 0 completed purchases after aborted delivery, got %d", len(ov.Purchased))
	}
}

func TestGap5And6CrossNodePaidPublicContextAndVaultSalesWithReplayDefense(t *testing.T) {
	ctx := context.Background()
	seller := newCrossNodeTestPeer(t, false, map[int64]int{10: 0, 20: 25, 30: 80})
	buyer := newCrossNodeTestPeer(t, true, nil)
	eve := newCrossNodeTestPeer(t, true, nil)

	if _, err := seller.eng.ApplyPreset(ctx, marketpolicy.PresetOpenCreator); err != nil {
		t.Fatal(err)
	}
	env, _ := seller.eng.GetPolicyEnvelope(ctx)
	pol := env.Policy
	pol.Publish.VaultSaleMode = marketpolicy.VaultSaleAllWithConfirmation
	if _, err := seller.eng.SavePolicy(ctx, pol); err != nil {
		t.Fatal(err)
	}
	allowSellerOnBuyer(t, buyer, seller.pubHex)

	// Publish 3 paid listings on Seller: Public (120 sats), Context E2E (180 sats), Vault E2E restricted to Buyer (240 sats).
	pubListing, err := seller.eng.Publish(ctx, PublishInput{Space: "nektar", Seq: 10, AccessLevel: 0, PriceSats: 120, Title: "Paid Public Runbook"})
	if err != nil {
		t.Fatalf("Publish paid public: %v", err)
	}
	ctxListing, err := seller.eng.Publish(ctx, PublishInput{Space: "nektar", Seq: 20, AccessLevel: 25, PriceSats: 180, Title: "Paid Context Playbook"})
	if err != nil {
		t.Fatalf("Publish paid context: %v", err)
	}
	vaultListing, err := seller.eng.Publish(ctx, PublishInput{
		Space: "nektar", Seq: 30, AccessLevel: 80, PriceSats: 240,
		RecipientHandle: buyer.pubHex, OwnerVaultConfirmed: true, Title: "Paid Vault Key Rotation",
	})
	if err != nil {
		t.Fatalf("Publish paid vault: %v", err)
	}

	// 1. Unpaid request to POST /v1/market/fulfill MUST fail with HTTP 402 Payment Required!
	unpaidBody, _ := json.Marshal(FulfillRequest{OfferID: pubListing.OfferID, BuyerPubHex: buyer.pubHex})
	resp402, err := http.Post(seller.server.URL+"/v1/market/fulfill", "application/json", bytes.NewReader(unpaidBody))
	if err != nil {
		t.Fatal(err)
	}
	_ = resp402.Body.Close()
	if resp402.StatusCode != http.StatusPaymentRequired {
		t.Fatalf("expected HTTP 402 for unpaid fulfillment request, got %d", resp402.StatusCode)
	}

	// 2. Unauthorized third-party Eve trying to buy Buyer-restricted Vault listing MUST fail with HTTP 403!
	eveBody, _ := json.Marshal(FulfillRequest{OfferID: vaultListing.OfferID, BuyerPubHex: eve.pubHex})
	resp403, err := http.Post(seller.server.URL+"/v1/market/fulfill", "application/json", bytes.NewReader(eveBody))
	if err != nil {
		t.Fatal(err)
	}
	_ = resp403.Body.Close()
	if resp403.StatusCode != http.StatusForbidden {
		t.Fatalf("SECURITY FAILURE: unauthorized buyer Eve was not blocked 403 on restricted Vault listing, got %d", resp403.StatusCode)
	}

	// Helper to mirror remote discovered OfferAd onto Buyer's state and buy cross-node over HTTP.
	seedRemote := func(l *MarketListingRecord) {
		cp := *l
		cp.IsMine = false
		cp.PacketBase64 = ""
		cp.KeyRingJSON = ""
		cp.ChirpURL = ""
		buyer.eng.mu.Lock()
		st := buyer.eng.loadStateLocked()
		st.Listings = upsertListingByID(st.Listings, cp)
		_ = buyer.eng.saveStateLocked(st)
		buyer.eng.mu.Unlock()
	}

	// 3. Cross-node paid Public, Context E2E, and Vault E2E sales all succeed via real BRC-29 + BRC-169 boxrec!
	for _, tc := range []struct {
		name    string
		listing *MarketListingRecord
	}{
		{"paid_public", pubListing},
		{"paid_context_e2e", ctxListing},
		{"paid_vault_e2e", vaultListing},
	} {
		seedRemote(tc.listing)
		out, bErr := buyer.eng.Buy(ctx, BuyInput{OfferID: tc.listing.OfferID, SellerURL: seller.server.URL})
		if bErr != nil {
			t.Fatalf("%s cross-node Buy failed: %v", tc.name, bErr)
		}
		if out["adopted"] != true {
			t.Fatalf("%s expected adopted=true, got %+v", tc.name, out)
		}
	}

	// 4. Verify Seller actually tracked all 3 cross-node sales (SoldCount & EarnedSats = 120+180+240 = 540 sats) + "in" ledger!
	sellerOv, err := seller.eng.Overview(ctx, "")
	if err != nil {
		t.Fatal(err)
	}
	if sellerOv.Metrics.EarnedSats != 540 {
		t.Fatalf("expected seller EarnedSats=540 across 3 cross-node sales, got %d", sellerOv.Metrics.EarnedSats)
	}
	inLedger := 0
	for _, h := range sellerOv.History {
		if h.Direction == "in" && h.EventKind == "fragment_sale" && h.TxID != "" {
			inLedger++
		}
	}
	if inLedger != 3 {
		t.Fatalf("expected 3 seller 'in' fragment_sale ledger entries with txids, got %d", inLedger)
	}

	// 5. BRC-29 Payment Replay Defense: build a real BRC-29 tx, fulfill once (200), replay exact same payment -> MUST fail 409!
	_, _, _, built, _, err := buyer.mem.Chain().BuildBRC29Tx(ctx, seller.pubHex, 120, "replay test")
	if err != nil {
		t.Fatalf("BuildBRC29Tx replay test: %v", err)
	}
	payReq := FulfillRequest{
		OfferID:     pubListing.OfferID,
		BuyerPubHex: buyer.pubHex,
		Payment:     buildMarketPaymentProof(built, buyer.pubHex),
	}
	rawPayReq, _ := json.Marshal(payReq)
	r1, err := http.Post(seller.server.URL+"/v1/market/fulfill", "application/json", bytes.NewReader(rawPayReq))
	if err != nil {
		t.Fatal(err)
	}
	_ = r1.Body.Close()
	if r1.StatusCode != http.StatusOK {
		t.Fatalf("expected first fulfillment HTTP 200, got %d", r1.StatusCode)
	}
	r2, err := http.Post(seller.server.URL+"/v1/market/fulfill", "application/json", bytes.NewReader(rawPayReq))
	if err != nil {
		t.Fatal(err)
	}
	_ = r2.Body.Close()
	if r2.StatusCode != http.StatusConflict {
		t.Fatalf("SECURITY FAILURE: replayed BRC-29 payment was not rejected with HTTP 409 Conflict, got %d", r2.StatusCode)
	}
}

func TestGap7PrePaymentOriginSignatureAndFreshnessChecks(t *testing.T) {
	ctx := context.Background()
	buyer := newCrossNodeTestPeer(t, true, nil)

	// 1. Unsigned / unverified listing (OriginVerified: false) is blocked BEFORE payment!
	buyer.eng.mu.Lock()
	st := buyer.eng.loadStateLocked()
	st.Listings = append(st.Listings,
		MarketListingRecord{
			OfferID: "off-unsigned", ProductKind: bstack.MarketProductMemoryPacket, Space: "nektar",
			PriceSats: 100, SellerPubHex: buyer.pubHex, OriginVerified: false, Status: "active",
			ExpiresAt: time.Now().Add(time.Hour).Unix(),
		},
		MarketListingRecord{
			OfferID: "off-expired", ProductKind: bstack.MarketProductMemoryPacket, Space: "nektar",
			PriceSats: 100, SellerPubHex: buyer.pubHex, OriginVerified: true, Status: "active",
			ExpiresAt: 1,
		},
		MarketListingRecord{
			OfferID: "off-retracted", ProductKind: bstack.MarketProductMemoryPacket, Space: "nektar",
			PriceSats: 100, SellerPubHex: buyer.pubHex, OriginVerified: true, Status: "retracted",
			ExpiresAt: time.Now().Add(time.Hour).Unix(),
		},
	)
	_ = buyer.eng.saveStateLocked(st)
	buyer.eng.mu.Unlock()

	if _, err := buyer.eng.Buy(ctx, BuyInput{OfferID: "off-unsigned"}); err == nil || !strings.Contains(err.Error(), marketpolicy.CodeUnsignedOrigin) {
		t.Fatalf("expected UNSIGNED_ORIGIN block before payment, got %v", err)
	}
	if _, err := buyer.eng.Buy(ctx, BuyInput{OfferID: "off-expired"}); err == nil || !strings.Contains(err.Error(), marketpolicy.CodeStaleFragment) {
		t.Fatalf("expected STALE_FRAGMENT block on expired listing before payment, got %v", err)
	}
	if _, err := buyer.eng.Buy(ctx, BuyInput{OfferID: "off-retracted"}); err == nil || !strings.Contains(err.Error(), marketpolicy.CodeStaleFragment) {
		t.Fatalf("expected STALE_FRAGMENT block on retracted listing before payment, got %v", err)
	}

	// 2. Tampered SignedOffer fails bstack.VerifySignedOffer cryptographically.
	offer := bstack.OfferAd{OfferID: "off-sigcheck", WantID: "open", Pub: buyer.pubHex, Net: "main", PriceSats: 50, Shard: "nektar"}
	sig, err := buyer.eng.signMarketArtifact(ctx, offer)
	if err != nil {
		t.Fatalf("signMarketArtifact: %v", err)
	}
	if err := bstack.VerifySignedOffer(bstack.SignedOffer{Offer: offer, Sig: sig}); err != nil {
		t.Fatalf("expected valid SignedOffer to verify: %v", err)
	}
	tampered := offer
	tampered.PriceSats = 999999
	if err := bstack.VerifySignedOffer(bstack.SignedOffer{Offer: tampered, Sig: sig}); err == nil {
		t.Fatal("SECURITY FAILURE: tampered SignedOffer verified cleanly!")
	}
}

func TestGap8CrossNodePaidKeyRingPassDeliveryAndVaultLeakRejection(t *testing.T) {
	ctx := context.Background()
	seller := newCrossNodeTestPeer(t, false, nil)
	buyer := newCrossNodeTestPeer(t, true, nil)
	if _, err := seller.eng.ApplyPreset(ctx, marketpolicy.PresetOpenCreator); err != nil {
		t.Fatal(err)
	}
	allowSellerOnBuyer(t, buyer, seller.pubHex)

	// 1. Seller publishes a paid epoch-bounded Public KeyRing pass [1..5] for 150 sats.
	krListing, err := seller.eng.Publish(ctx, PublishInput{
		Space:       "team-go",
		ProductKind: bstack.MarketProductKeyRingPass,
		MinEpoch:    1,
		MaxEpoch:    5,
		PriceSats:   150,
		Title:       "team-go Epochs 1-5 Pass",
	})
	if err != nil {
		t.Fatalf("Publish keyring_pass: %v", err)
	}

	// Seed onto buyer and purchase cross-node over HTTP -> Seller issues buyer-bound Public-only KeyRing & seals E2E!
	cp := *krListing
	cp.IsMine = false
	cp.KeyRingJSON = ""
	buyer.eng.mu.Lock()
	st := buyer.eng.loadStateLocked()
	st.Listings = upsertListingByID(st.Listings, cp)
	_ = buyer.eng.saveStateLocked(st)
	buyer.eng.mu.Unlock()

	buyOut, err := buyer.eng.Buy(ctx, BuyInput{OfferID: krListing.OfferID, SellerURL: seller.server.URL})
	if err != nil {
		t.Fatalf("cross-node Buy keyring_pass failed: %v", err)
	}
	if buyOut["adopted"] != true {
		t.Fatalf("expected keyring_pass adopted=true, got %+v", buyOut)
	}
	storedKR, ok := buyer.eng.GetPurchasedKeyRing(krListing.OfferID)
	if !ok || storedKR == nil || storedKR.MinEpoch != 1 || storedKR.MaxEpoch != 5 || storedKR.KeyRingJSON == "" {
		t.Fatalf("expected verified purchased KeyRing stored on buyer, got ok=%v rec=%+v", ok, storedKR)
	}

	// Seller recorded real keyring_sale revenue!
	sOv, _ := seller.eng.Overview(ctx, "")
	if sOv.Metrics.EarnedSats != 150 {
		t.Fatalf("expected seller EarnedSats=150 for keyring_pass sale, got %d", sOv.Metrics.EarnedSats)
	}

	// 2. Leaky KeyRing containing Context (25) or Vault (80) tier MUST be hard-rejected!
	leakyKR, err := seller.mem.IssueOwnerKeyRing(ctx, "team-go", 1, 5, []int{0, 25}, nil)
	if err != nil {
		t.Fatalf("IssueOwnerKeyRing: %v", err)
	}
	leakyRaw, _ := json.Marshal(leakyKR)
	if err := validatePublicOnlyKeyRingJSON(string(leakyRaw), "team-go", 1, 5, ""); err == nil || !strings.Contains(err.Error(), "non-Public tier") {
		t.Fatalf("SECURITY FAILURE: KeyRing leaking Context tier 25 was not rejected, got err=%v", err)
	}
}
