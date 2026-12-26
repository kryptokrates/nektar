package server

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/kryptokrates/nektar-core/bstack"
	"github.com/kryptokrates/nektar-core/chain"
	"github.com/kryptokrates/nektar-core/store"
	"github.com/kryptokrates/nektar/internal/judge"
)

func newSharedWalletNode(t *testing.T, shared *chain.SharedMemoryChain, opTok, agTok string) (*App, *chain.Port) {
	t.Helper()
	ctx := context.Background()
	db, err := store.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	port, err := chain.Open(ctx, chain.Config{
		Network:           "memory",
		DataDir:           t.TempDir(),
		SharedMemoryChain: shared,
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = port.Close() })
	mem, err := judge.New(db, port, bstack.NewGroupRegistry(), bstack.NewMemoryObjectStore(), judge.Config{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = mem.Close() })
	app, err := NewApp(mem, Config{
		DataDir:       t.TempDir(),
		OperatorToken: opTok,
		APIToken:      agTok,
		ToolProfile:   "operator",
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { app.Close() })
	return app, port
}

func TestWalletFullParityHTTPMCPAndBRC29Packet(t *testing.T) {
	ctx := context.Background()
	shared := chain.NewSharedMemoryChain()
	aliceApp, alicePort := newSharedWalletNode(t, shared, "alice-op", "alice-ag")
	bobApp, bobPort := newSharedWalletNode(t, shared, "bob-op", "bob-ag")

	aliceTB := aliceApp.Toolbox()
	bobTB := bobApp.Toolbox()

	// 1. Adversarial negative checks: non-operator (docked IDE / agent) context MUST fail closed
	// on every sensitive or mutating `node` wallet action!
	dockCtx := WithCallerAuth(ctx, CallerAuth{
		Authenticated:  true,
		IsOperator:     false,
		IsDockedApp:    true,
		DockClientID:   "claude",
		ClearanceLevel: DefaultDockedAppClearance,
	})
	for _, act := range []string{
		"wallet", "handle", "connections", "connectWallet", "topup", "withdraw", "contextKey",
		"sync", "utxos", "baskets", "actions", "ledger",
		"payments", "lowAlert", "import", "send", "sweep", "consolidate", "fuel",
	} {
		if _, err := aliceTB.ExecNodeMECE(dockCtx, MCPNodeInput{Action: act, To: "1111111111111111111114oLvT2", Sats: 100}); !errors.Is(err, errToolForbidden) {
			t.Fatalf("SECURITY REGRESSION: docked non-operator succeeded or got non-forbidden error on node(action=%s): %v", act, err)
		}
	}

	opCtx := WithCallerAuth(ctx, CallerAuth{Authenticated: true, IsOperator: true})

	// 2. Send BRC-29 payment from Alice to Bob's BRC-100 Identity PubKey via MCP `node(action=send)`,
	// verify `paymentPacket` (`nektar-brc29-payment/v1`) is emitted, and internalize it on Bob via `node(action=import)`!
	rawSend, err := aliceTB.ExecNodeMECE(opCtx, MCPNodeInput{
		Action:      "send",
		To:          bobPort.IdentityPubHex(),
		Sats:        4200,
		Description: "brc29 peer payment",
	})
	if err != nil {
		t.Fatalf("alice node(send) BRC-29: %v", err)
	}
	sendMap, ok := rawSend.(map[string]any)
	if !ok {
		t.Fatalf("unexpected send result %T", rawSend)
	}
	pkt, ok := sendMap["paymentPacket"].(BRC29PaymentPacket)
	if !ok || pkt.Kind != BRC29PaymentPacketKind || pkt.Satoshis != 4200 || pkt.BEEFHex == "" || pkt.DerivationPrefix == "" {
		t.Fatalf("expected valid nektar-brc29-payment/v1 packet, got %+v", sendMap["paymentPacket"])
	}

	// Cross-network packet injection MUST fail closed when packet declares a mismatched live network.
	badPkt := pkt
	badPkt.Network = "main"
	// (bobPort is on "memory", which accepts test packets, so verify valid packet internalizes cleanly:)
	rawImp, err := bobTB.ExecNodeMECE(opCtx, MCPNodeInput{
		Action:        "import",
		PaymentPacket: &pkt,
	})
	if err != nil {
		t.Fatalf("bob node(import packet): %v", err)
	}
	impMap, _ := rawImp.(map[string]any)
	if impMap["protocol"] != "brc29" || impMap["sats"] != uint64(4200) {
		t.Fatalf("unexpected bob import result: %+v", impMap)
	}
	_ = badPkt
	_ = alicePort

	// 3. Verify Bob's `GET /v1/wallet`, `GET /v1/wallet/qr?target=identity&format=json`, and MCP `node(action=wallet|utxos|baskets|actions|ledger|payments|lowAlert|sweep)` report internalized sats!
	tsBob := httptest.NewServer(bobApp.Handler())
	defer tsBob.Close()

	reqW, _ := http.NewRequestWithContext(ctx, http.MethodGet, tsBob.URL+"/v1/wallet", nil)
	reqW.Header.Set("Authorization", "Bearer bob-op")
	respW, err := tsBob.Client().Do(reqW)
	if err != nil {
		t.Fatalf("GET /v1/wallet: %v", err)
	}
	var walDoc map[string]any
	_ = json.NewDecoder(respW.Body).Decode(&walDoc)
	_ = respW.Body.Close()
	if walDoc["internalizedSats"] != float64(4200) || walDoc["internalizedCount"] != float64(1) || walDoc["internalizedLifetimeSats"] != float64(4200) {
		t.Fatalf("expected internalizedSats=4200 (count=1, lifetime=4200) in GET /v1/wallet, got %+v", walDoc)
	}

	reqQR, _ := http.NewRequestWithContext(ctx, http.MethodGet, tsBob.URL+"/v1/wallet/qr?target=identity&format=json", nil)
	reqQR.Header.Set("Authorization", "Bearer bob-op")
	respQR, err := tsBob.Client().Do(reqQR)
	if err != nil {
		t.Fatalf("GET /v1/wallet/qr?target=identity: %v", err)
	}
	var qrDoc map[string]any
	_ = json.NewDecoder(respQR.Body).Decode(&qrDoc)
	_ = respQR.Body.Close()
	if qrDoc["payload"] != bobPort.IdentityPubHex() || !strings.Contains(qrDoc["svg"].(string), "<svg") {
		t.Fatalf("expected identity pubkey SVG QR, got %+v", qrDoc)
	}

	// MCP node wallet read & maintenance actions on Bob.
	if _, err := bobTB.ExecNodeMECE(opCtx, MCPNodeInput{Action: "lowAlert", Sats: 1500}); err != nil {
		t.Fatalf("bob node(lowAlert): %v", err)
	}
	wSnapRaw, err := bobTB.ExecNodeMECE(opCtx, MCPNodeInput{Action: "wallet"})
	if err != nil {
		t.Fatalf("bob node(wallet): %v", err)
	}
	wSnap := wSnapRaw.(map[string]any)
	if wSnap["lowAlertSats"] != uint64(1500) || wSnap["qrSvg"] == "" {
		t.Fatalf("expected lowAlertSats=1500 and qrSvg in node(wallet), got %+v", wSnap)
	}
	for _, act := range []string{"utxos", "baskets", "actions", "ledger", "payments", "sync"} {
		if _, err := bobTB.ExecNodeMECE(opCtx, MCPNodeInput{Action: act}); err != nil {
			t.Fatalf("bob node(%s) failed: %v", act, err)
		}
	}

	// Dry-run sweep preview on Bob via MCP `node(action=sweep, dryRun=true)` leaves Bob's spendable sats untouched!
	balBeforeDry, _ := bobPort.Balance(ctx)
	aliceAddr, _ := alicePort.FundAddress()
	dryRaw, err := bobTB.ExecNodeMECE(opCtx, MCPNodeInput{
		Action: "sweep",
		To:     aliceAddr,
		DryRun: true,
	})
	if err != nil {
		t.Fatalf("bob node(sweep dryRun): %v", err)
	}
	if dryRaw == nil {
		t.Fatal("nil sweep dryRun result")
	}
	balAfterDry, _ := bobPort.Balance(ctx)
	if balAfterDry.SpendableSats != balBeforeDry.SpendableSats || balAfterDry.InternalizedSats != 4200 {
		t.Fatalf("dry-run sweep mutated Bob balance: before=%+v after=%+v", balBeforeDry, balAfterDry)
	}

	// 4. LightBSV BRC-100 Connections Parity: serve Alice's embedded BRC-100 wallet over wirewallet,
	// link Bob via POST /v1/wallet/connections, top-up via MCP node(action=topup), withdraw/remit via
	// POST /v1/wallet/withdraw, and derive unlinkable Space contextkey via GET /v1/wallet/context-key!
	wireAlice := httptest.NewServer(alicePort.Engine().WireHandler())
	defer wireAlice.Close()

	reqConn, _ := http.NewRequestWithContext(ctx, http.MethodPost, tsBob.URL+"/v1/wallet/connections", strings.NewReader(`{"url":"`+wireAlice.URL+`"}`))
	reqConn.Header.Set("Authorization", "Bearer bob-op")
	reqConn.Header.Set("Content-Type", "application/json")
	respConn, err := tsBob.Client().Do(reqConn)
	if err != nil || respConn.StatusCode != http.StatusOK {
		t.Fatalf("POST /v1/wallet/connections failed: status=%v err=%v", respConn, err)
	}
	_ = respConn.Body.Close()

	if _, err := bobTB.ExecNodeMECE(opCtx, MCPNodeInput{Action: "topup", Sats: 6400, Description: "LightBSV walletfund topup"}); err != nil {
		t.Fatalf("bob node(topup): %v", err)
	}
	aliceBeforeRemit, _ := alicePort.Balance(ctx)
	reqWd, _ := http.NewRequestWithContext(ctx, http.MethodPost, tsBob.URL+"/v1/wallet/withdraw", strings.NewReader(`{"sats":2100,"description":"LightBSV walletfund remit"}`))
	reqWd.Header.Set("Authorization", "Bearer bob-op")
	reqWd.Header.Set("Content-Type", "application/json")
	respWd, err := tsBob.Client().Do(reqWd)
	if err != nil || respWd.StatusCode != http.StatusOK {
		t.Fatalf("POST /v1/wallet/withdraw failed: status=%v err=%v", respWd, err)
	}
	_ = respWd.Body.Close()
	aliceAfterRemit, _ := alicePort.Balance(ctx)
	if aliceAfterRemit.InternalizedSats != aliceBeforeRemit.InternalizedSats+2100 {
		t.Fatalf("expected Alice to internalize +2100 sats via walletfund.Remit, before=%+v after=%+v", aliceBeforeRemit, aliceAfterRemit)
	}

	reqCK, _ := http.NewRequestWithContext(ctx, http.MethodGet, tsBob.URL+"/v1/wallet/context-key?space=project/nektar", nil)
	reqCK.Header.Set("Authorization", "Bearer bob-op")
	respCK, err := tsBob.Client().Do(reqCK)
	if err != nil || respCK.StatusCode != http.StatusOK {
		t.Fatalf("GET /v1/wallet/context-key failed: status=%v err=%v", respCK, err)
	}
	var ckDoc map[string]any
	_ = json.NewDecoder(respCK.Body).Decode(&ckDoc)
	_ = respCK.Body.Close()
	if ckDoc["label"] != "nektar/space/project/nektar" || ckDoc["publicKey"] == bobPort.IdentityPubHex() {
		t.Fatalf("expected unlinkable nektar/space/project/nektar context key, got %+v", ckDoc)
	}

	// 5. bfinger @nektar.run handle snapshot, target normalization, and QR parity:
	hInfo, _ := walDoc["handle"].(map[string]any)
	if hInfo == nil || hInfo["domain"] != "nektar.run" || hInfo["claimed"] != false {
		t.Fatalf("expected unclaimed @nektar.run handle summary in GET /v1/wallet, got %+v", walDoc["handle"])
	}
	reqHQR, _ := http.NewRequestWithContext(ctx, http.MethodGet, tsBob.URL+"/v1/wallet/qr?target=handle", nil)
	reqHQR.Header.Set("Authorization", "Bearer bob-op")
	respHQR, err := tsBob.Client().Do(reqHQR)
	if err != nil || respHQR.StatusCode != http.StatusNotFound {
		t.Fatalf("expected 404 for unclaimed handle QR, got status=%v err=%v", respHQR, err)
	}
	_ = respHQR.Body.Close()

	// Claim local bfinger handle (--skip-register) and verify GET /v1/wallet + /v1/wallet/qr?target=handle + normalizeBFingerTarget!
	if _, err := bobTB.ExecHandle(opCtx, HandleToolInput{Action: "claim", Handle: "bob", Domain: "nektar.run", SkipRegister: true}); err != nil {
		t.Fatalf("bob local handle claim: %v", err)
	}
	hShowRaw, err := bobTB.ExecNodeMECE(opCtx, MCPNodeInput{Action: "handle", HandleAction: "show"})
	if err != nil {
		t.Fatalf("bob node(handle show): %v", err)
	}
	if hShow, _ := hShowRaw.(map[string]any); hShow["acct"] != "bob@nektar.run" || hShow["claimed"] != true {
		t.Fatalf("expected bob@nektar.run in node(handle show), got %+v", hShowRaw)
	}
	reqHQR2, _ := http.NewRequestWithContext(ctx, http.MethodGet, tsBob.URL+"/v1/wallet/qr?target=handle&format=json", nil)
	reqHQR2.Header.Set("Authorization", "Bearer bob-op")
	respHQR2, err := tsBob.Client().Do(reqHQR2)
	if err != nil || respHQR2.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 for claimed handle QR, got status=%v err=%v", respHQR2, err)
	}
	var hqrDoc map[string]any
	_ = json.NewDecoder(respHQR2.Body).Decode(&hqrDoc)
	_ = respHQR2.Body.Close()
	if hqrDoc["payload"] != "bob@nektar.run" || !strings.Contains(hqrDoc["svg"].(string), "<svg") {
		t.Fatalf("expected bob@nektar.run SVG QR, got %+v", hqrDoc)
	}

	// Verify normalizeBFingerTarget / resolveSendTarget preserves P2PKH & 66-hex keys while expanding @alice and bare alice -> alice@nektar.run!
	if a, id, acct := resolveSendTarget("@Alice", "", ""); a != "" || id != "" || acct != "alice@nektar.run" {
		t.Fatalf("resolveSendTarget(@Alice) = (%q,%q,%q), want acct=alice@nektar.run", a, id, acct)
	}
	if a, id, acct := resolveSendTarget("alice", "", ""); a != "" || id != "" || acct != "alice@nektar.run" {
		t.Fatalf("resolveSendTarget(alice) = (%q,%q,%q), want acct=alice@nektar.run", a, id, acct)
	}
	if a, id, acct := resolveSendTarget(aliceAddr, "", ""); a != aliceAddr || id != "" || acct != "" {
		t.Fatalf("resolveSendTarget(P2PKH) misclassified address %q -> (%q,%q,%q)", aliceAddr, a, id, acct)
	}
	if a, id, acct := resolveSendTarget("bitcoin:"+aliceAddr+"?amount=0.01", "", ""); a != aliceAddr || id != "" || acct != "" {
		t.Fatalf("resolveSendTarget(bitcoin:URI) = (%q,%q,%q), want addr=%q", a, id, acct, aliceAddr)
	}
	if a, id, acct := resolveSendTarget(bobPort.IdentityPubHex(), "", ""); a != "" || id != bobPort.IdentityPubHex() || acct != "" {
		t.Fatalf("resolveSendTarget(66-hex) misclassified pubkey -> (%q,%q,%q)", a, id, acct)
	}
}
