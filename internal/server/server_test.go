package server

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/kryptokrates/nektar-core/bstack"
	"github.com/kryptokrates/nektar-core/chain"
	"github.com/kryptokrates/nektar-core/hub"
	"github.com/kryptokrates/nektar-core/store"
	"github.com/kryptokrates/nektar/internal/judge"
	"github.com/kryptokrates/nektar/internal/verdictstore"
)

func TestUnifiedServerRESTA2AProxyPaywallAndDashboard(t *testing.T) {
	ctx := context.Background()
	db, err := store.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	port, err := chain.Open(ctx, chain.Config{Network: "memory", DataDir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	mem, err := judge.New(db, port, bstack.NewGroupRegistry(), bstack.NewMemoryObjectStore(), judge.Config{})
	if err != nil {
		t.Fatal(err)
	}
	hubNode, err := hub.NewNode(hub.Config{Network: "regtest", EnableFinger: true})
	if err != nil && !errors.Is(err, hub.ErrHubRequiresUnix) {
		t.Fatal(err)
	}
	if hubNode != nil {
		defer func() { _ = hubNode.Close() }()
	}

	app, err := NewApp(mem, Config{
		ToolPrices: map[string]uint64{"adjudicate": 100},
		Hub:        hubNode,
	})
	if err != nil {
		t.Fatal(err)
	}
	ts := httptest.NewServer(app.Handler())
	defer ts.Close()

	// 1. Headless root service descriptor JSON!
	resp, err := http.Get(ts.URL + "/")
	if err != nil || resp.StatusCode != http.StatusOK {
		t.Fatalf("GET / headless root failed: resp=%+v err=%v", resp, err)
	}
	rootBytes, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if !strings.Contains(string(rootBytes), `"mode":"headless"`) || !strings.Contains(string(rootBytes), `"/mcp"`) {
		t.Fatalf("expected headless service descriptor JSON on GET /, got: %.180s", string(rootBytes))
	}

	// 2. Assert Fact + Anchor via Rules HTTP REST.
	factBody := `{"atoms":["binary_kind(\"nektar\", \"static_go\")"],"anchor":true}`
	rResp, err := http.Post(ts.URL+"/v1/lawbook/ops/facts", "application/json", strings.NewReader(factBody))
	if err != nil || rResp.StatusCode != http.StatusOK {
		t.Fatalf("POST /v1/lawbook/ops/facts failed: %+v %v", rResp, err)
	}
	rResp.Body.Close()

	// 3. BRC-105 HTTP 402 Paywall + bcommon/payee.Claims replay protection on /v1/tools/adjudicate!
	adjPayload := []byte(`{"ledger":"ops","queryAtom":"binary_kind(\"nektar\", \"static_go\")"}`)
	// Missing payment -> 402!
	p402, err := http.Post(ts.URL+"/v1/tools/adjudicate", "application/json", bytes.NewReader(adjPayload))
	if err != nil || p402.StatusCode != http.StatusPaymentRequired {
		t.Fatalf("expected 402 Payment Required, got %+v err=%v", p402, err)
	}
	p402.Body.Close()

	// Valid X-BSV-Payment -> 200 OK with nektarr1.* receipt!
	payHdr, _ := json.Marshal(verdictstore.MemoryPaymentClaim{TxID: "aabbcc112233", AmountSats: 100, Inputs: []string{"prevtx:0"}})
	reqPaid, _ := http.NewRequest(http.MethodPost, ts.URL+"/v1/tools/adjudicate", bytes.NewReader(adjPayload))
	reqPaid.Header.Set("Content-Type", "application/json")
	reqPaid.Header.Set("X-BSV-Payment", string(payHdr))
	p200, err := http.DefaultClient.Do(reqPaid)
	if err != nil || p200.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 on paid /v1/tools/adjudicate, got %+v err=%v", p200, err)
	}
	var ga struct {
		Verdict      string `json:"verdict"`
		ReceiptToken string `json:"receiptToken"`
	}
	_ = json.NewDecoder(p200.Body).Decode(&ga)
	p200.Body.Close()
	if ga.Verdict != "PROVEN" || !strings.HasPrefix(ga.ReceiptToken, "nektarr1.") {
		t.Fatalf("expected PROVEN + nektarr1 token, got %+v", ga)
	}

	// Replay of same payment txid or conflicting input -> 409 Conflict via bcommon/payee.Claims!
	reqReplay, _ := http.NewRequest(http.MethodPost, ts.URL+"/v1/tools/adjudicate", bytes.NewReader(adjPayload))
	reqReplay.Header.Set("Content-Type", "application/json")
	reqReplay.Header.Set("X-BSV-Payment", string(payHdr))
	p409, _ := http.DefaultClient.Do(reqReplay)
	if p409.StatusCode != http.StatusConflict {
		t.Fatalf("expected 409 Conflict on payment replay, got %d", p409.StatusCode)
	}
	p409.Body.Close()

	// 4. Receipt verification endpoint (JSON)!
	vResp, err := http.Get(ts.URL + "/v1/verify/" + ga.ReceiptToken)
	if err != nil || vResp.StatusCode != http.StatusOK {
		t.Fatalf("GET /v1/verify failed: %+v %v", vResp, err)
	}
	var ver judge.ReceiptVerification
	_ = json.NewDecoder(vResp.Body).Decode(&ver)
	vResp.Body.Close()
	if !ver.OK {
		t.Fatalf("expected valid receipt verification, got %+v", ver)
	}

	// 5. Wallet REST API: GET /v1/wallet, /v1/wallet/utxos, /v1/wallet/actions, POST /v1/wallet/fuel, /v1/wallet/send, /v1/wallet/sweep!
	wResp, err := http.Get(ts.URL + "/v1/wallet")
	if err != nil || wResp.StatusCode != http.StatusOK {
		t.Fatalf("GET /v1/wallet failed: %+v %v", wResp, err)
	}
	var wInfo map[string]any
	_ = json.NewDecoder(wResp.Body).Decode(&wInfo)
	wResp.Body.Close()
	if wInfo["custody"] != "embedded" || wInfo["balanceSats"].(float64) == 0 {
		t.Fatalf("unexpected /v1/wallet payload: %+v", wInfo)
	}

	// Warm fuel pool via POST /v1/wallet/fuel
	fResp, err := http.Post(ts.URL+"/v1/wallet/fuel", "application/json", strings.NewReader(`{"target":8,"sats":1500}`))
	if err != nil || fResp.StatusCode != http.StatusOK {
		t.Fatalf("POST /v1/wallet/fuel failed: %+v %v", fResp, err)
	}
	fResp.Body.Close()

	// Send via POST /v1/wallet/send to self fundAddress (or fresh peer)
	peerPort, err := chain.Open(ctx, chain.Config{Network: "memory", DataDir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	defer peerPort.Close()
	peerAddr, _ := peerPort.FundAddress()
	sResp, err := http.Post(ts.URL+"/v1/wallet/send", "application/json", strings.NewReader(`{"to":"`+peerAddr+`","sats":1000}`))
	if err != nil || sResp.StatusCode != http.StatusOK {
		t.Fatalf("POST /v1/wallet/send failed: %+v %v", sResp, err)
	}
	sResp.Body.Close()

	// List UTXOs & Actions
	uResp, err := http.Get(ts.URL + "/v1/wallet/utxos?basket=fuel")
	if err != nil || uResp.StatusCode != http.StatusOK {
		t.Fatalf("GET /v1/wallet/utxos failed: %+v %v", uResp, err)
	}
	uResp.Body.Close()
	aResp, err := http.Get(ts.URL + "/v1/wallet/actions?limit=10")
	if err != nil || aResp.StatusCode != http.StatusOK {
		t.Fatalf("GET /v1/wallet/actions failed: %+v %v", aResp, err)
	}
	aResp.Body.Close()

	// Sweep remaining funds via POST /v1/wallet/sweep!
	swResp, err := http.Post(ts.URL+"/v1/wallet/sweep", "application/json", strings.NewReader(`{"to":"`+peerAddr+`"}`))
	if err != nil || swResp.StatusCode != http.StatusOK {
		b, _ := io.ReadAll(swResp.Body)
		t.Fatalf("POST /v1/wallet/sweep failed: status=%d body=%s err=%v", swResp.StatusCode, string(b), err)
	}
	swResp.Body.Close()
	if port.BalanceSats() != 0 {
		t.Fatalf("expected 0 spendable sats after /v1/wallet/sweep, got %d", port.BalanceSats())
	}
	_ = port.Close()
}
