package verdictstore

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/kryptokrates/nektar-core/bstack"
	"github.com/kryptokrates/nektar-core/chain"
	"github.com/kryptokrates/nektar-core/store"
	"github.com/kryptokrates/nektar/internal/judge"
	"github.com/lightwebinc/bcommon/testchain"
)

func TestBRC105MainnetZeroConfPolicyAndPaymentExceptions(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	db, err := store.Open(filepath.Join(dir, "main-oracle.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	port, err := chain.Open(ctx, chain.Config{
		Network:     "main",
		DataDir:     dir,
		TestTracker: testchain.New(1),
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = port.Close() })
	mem, err := judge.New(db, port, bstack.NewGroupRegistry(), bstack.NewMemoryObjectStore(), judge.Config{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { mem.Close() })

	// 1. On mainnet, nil AllowZeroConf MUST default to false and disclose it in ConfigSnapshot + 402 header/body.
	vsMain, err := New(mem, Config{VerdictPriceSats: 50})
	if err != nil {
		t.Fatal(err)
	}
	if got, _ := vsMain.ConfigSnapshot()["acceptZeroConf"].(bool); got {
		t.Fatal("expected mainnet BRC-105 oracle to default acceptZeroConf=false")
	}
	handler := vsMain.MeteredAdjudicateMiddlewareWithValidator(nil, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"verdict":"PROVEN"}`))
	}))

	reqChallenge := httptest.NewRequest(http.MethodPost, "/v1/adjudicate", strings.NewReader(`{"queryAtom":"ok(1)"}`))
	recChallenge := httptest.NewRecorder()
	handler.ServeHTTP(recChallenge, reqChallenge)
	if recChallenge.Code != http.StatusPaymentRequired {
		t.Fatalf("expected 402 challenge, got %d", recChallenge.Code)
	}
	if got := recChallenge.Header().Get("x-bsv-payment-accept-zero-conf"); got != "false" {
		t.Fatalf("expected x-bsv-payment-accept-zero-conf=false, got %q", got)
	}
	var chalBody map[string]any
	if err := json.Unmarshal(recChallenge.Body.Bytes(), &chalBody); err != nil {
		t.Fatalf("decode 402 body: %v", err)
	}
	if chalBody["zeroConfAccepted"] != false {
		t.Fatalf("expected zeroConfAccepted=false in 402 body, got %+v", chalBody)
	}

	// 2. Malformed/fake header returns ERR_PAYMENT_INVALID with doNotPayAgain=false and does NOT pollute exceptions.
	reqFake := httptest.NewRequest(http.MethodPost, "/v1/adjudicate", strings.NewReader(`{"queryAtom":"ok(1)"}`))
	reqFake.Header.Set("x-bsv-payment", `{"transaction":"deadbeef"}`)
	recFake := httptest.NewRecorder()
	handler.ServeHTTP(recFake, reqFake)
	var fakeBody map[string]any
	if err := json.Unmarshal(recFake.Body.Bytes(), &fakeBody); err != nil {
		t.Fatalf("decode fake 402 body: %v", err)
	}
	if recFake.Code != http.StatusPaymentRequired || fakeBody["code"] != "ERR_PAYMENT_INVALID" || fakeBody["doNotPayAgain"] != false {
		t.Fatalf("expected 402 ERR_PAYMENT_INVALID doNotPayAgain=false, got code=%d body=%+v", recFake.Code, fakeBody)
	}
	if exc := vsMain.ListPaymentExceptions(); len(exc) != 0 {
		t.Fatalf("expected 0 reconciliation exceptions for malformed header, got %+v", exc)
	}

	// 3. Explicit AllowZeroConf=true overrides mainnet default and records underpaid real tx in reconciliation log.
	memDir := t.TempDir()
	memDB, err := store.Open(filepath.Join(memDir, "mem-oracle.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = memDB.Close() })
	memPort, err := chain.Open(ctx, chain.Config{Network: "memory", DataDir: memDir})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = memPort.Close() })
	memSvc, err := judge.New(memDB, memPort, bstack.NewGroupRegistry(), bstack.NewMemoryObjectStore(), judge.Config{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { memSvc.Close() })
	sellerPub, err := memPort.SigningPubKey(ctx)
	if err != nil || sellerPub == nil {
		t.Fatalf("SigningPubKey: %v", err)
	}
	sellerPubHex := hex.EncodeToString(sellerPub.Compressed())

	allowTrue := true
	vsStrictPrice, err := New(memSvc, Config{VerdictPriceSats: 100, AllowZeroConf: &allowTrue})
	if err != nil {
		t.Fatal(err)
	}
	if got, _ := vsStrictPrice.ConfigSnapshot()["acceptZeroConf"].(bool); !got {
		t.Fatal("expected explicit AllowZeroConf=true to report acceptZeroConf=true")
	}
	underpaidHdr, err := BuildBRC105PaymentHeaderWithMemo(ctx, memPort, sellerPubHex, 25, "")
	if err != nil {
		t.Fatalf("BuildBRC105PaymentHeader: %v", err)
	}
	hUnder := vsStrictPrice.MeteredAdjudicateMiddlewareWithValidator(nil, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	reqUnder := httptest.NewRequest(http.MethodPost, "/v1/adjudicate", strings.NewReader(`{"queryAtom":"ok(1)"}`))
	reqUnder.Header.Set("x-bsv-payment", underpaidHdr)
	recUnder := httptest.NewRecorder()
	hUnder.ServeHTTP(recUnder, reqUnder)

	var underBody map[string]any
	if err := json.Unmarshal(recUnder.Body.Bytes(), &underBody); err != nil {
		t.Fatalf("decode underpaid 402 body: %v", err)
	}
	vsStrictPrice.finalizeBRC105Claim("tx-settled-1", "qh-1", 100, http.StatusOK)
	stats := vsStrictPrice.SettlementStats()
	if stats.SettledQueries != 1 || stats.SettledSats != 100 {
		t.Fatalf("expected SettlementStats={1, 100}, got %+v", stats)
	}
	if recUnder.Code != http.StatusPaymentRequired || underBody["doNotPayAgain"] != true || underBody["txid"] == "" {
		t.Fatalf("expected 402 with doNotPayAgain=true and txid, got code=%d body=%+v", recUnder.Code, underBody)
	}
	msg, _ := underBody["message"].(string)
	if !strings.Contains(strings.ToLower(msg), "do not pay again") {
		t.Fatalf("expected plain-English 'do not pay again' message, got %q", msg)
	}
	if exc := vsStrictPrice.ListPaymentExceptions(); len(exc) != 1 || exc[0].TxID == "" {
		t.Fatalf("expected 1 persisted reconciliation exception, got %+v", exc)
	}
}
