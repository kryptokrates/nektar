package verdictstore

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/kryptokrates/nektar-core/bstack"
	"github.com/kryptokrates/nektar-core/chain"
	"github.com/kryptokrates/nektar-core/store"
	"github.com/kryptokrates/nektar/internal/judge"
	"github.com/lightwebinc/bcommon/payee"
)

func TestF1UnbroadcastPaymentZeroBurnOnAbortAndPayeeLedgerOnFulfill(t *testing.T) {
	ctx := context.Background()
	buyerDir := t.TempDir()
	buyerDB, err := store.Open(filepath.Join(buyerDir, "buyer.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = buyerDB.Close() })
	buyerPort, err := chain.Open(ctx, chain.Config{Network: "memory", DataDir: buyerDir})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = buyerPort.Close() })

	sellerDir := t.TempDir()
	sellerDB, err := store.Open(filepath.Join(sellerDir, "seller.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = sellerDB.Close() })
	sellerMem, err := judge.New(sellerDB, buyerPort, bstack.NewGroupRegistry(), bstack.NewMemoryObjectStore(), judge.Config{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { sellerMem.Close() })
	sellerPubHex, err := buyerPort.SigningPubKeyHex(ctx)
	if err != nil {
		t.Fatal(err)
	}

	balBefore, err := buyerPort.Balance(ctx)
	if err != nil {
		t.Fatal(err)
	}
	var spentBefore uint64
	if buyerPort.SpendGuard() != nil {
		spentBefore, _, _, _ = buyerPort.SpendGuard().Stats()
	}

	// 1. Build unbroadcast BRC-105 payment -> reject preflight (HTTP 400) -> Abort() restores 100% of buyer's spendable sats & SpendGuard!
	ub1, err := BuildUnbroadcastBRC105PaymentWithMemo(ctx, buyerPort, sellerPubHex, 500, "test-abort")
	if err != nil {
		t.Fatalf("BuildUnbroadcastBRC105PaymentWithMemo: %v", err)
	}
	if err := ub1.Abort(ctx); err != nil {
		t.Fatalf("ub1.Abort: %v", err)
	}
	balAfterAbort, err := buyerPort.Balance(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if balAfterAbort.SpendableSats != balBefore.SpendableSats {
		t.Fatalf("F-1 REGRESSION: expected 100%% of buyer sats restored after Abort (%d), got %d", balBefore.SpendableSats, balAfterAbort.SpendableSats)
	}
	if buyerPort.SpendGuard() != nil {
		spentToday, _, _, _ := buyerPort.SpendGuard().Stats()
		if spentToday != spentBefore || buyerPort.SpendGuard().ReservedToday() != 0 {
			t.Fatalf("expected 0 SpendGuard delta after Abort (was %d), got spent=%d reserved=%d", spentBefore, spentToday, buyerPort.SpendGuard().ReservedToday())
		}
	}

	// 2. Build second unbroadcast payment -> fulfill HTTP 200 -> verify canonical bcommon/payee LedgerV2 line written!
	ledgerPath := filepath.Join(sellerDir, payee.LedgerFile)
	pol := DefaultValueDiscriminatorPolicy()
	vs, err := New(sellerMem, Config{
		VerdictPriceSats: 500,
		AcceptancePolicy: &pol,
		PayeeLedgerPath:  ledgerPath,
	})
	if err != nil {
		t.Fatal(err)
	}
	handler := vs.MeteredAdjudicateMiddlewareWithValidator(nil, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"verdict":"PROVEN"}`))
	}))

	ub2, err := BuildUnbroadcastBRC105PaymentWithMemo(ctx, buyerPort, sellerPubHex, 500, "test-fulfill")
	if err != nil {
		t.Fatalf("BuildUnbroadcastBRC105PaymentWithMemo(2): %v", err)
	}
	req := httptest.NewRequest(http.MethodPost, "/v1/adjudicate", strings.NewReader(`{"queryAtom":"ok(1)"}`))
	req.Header.Set("x-bsv-payment", ub2.Header)
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 OK on unbroadcast BRC-105 payment, got %d: %s", rec.Code, rec.Body.String())
	}
	if err := ub2.Settle(ctx); err != nil {
		t.Fatalf("ub2.Settle: %v", err)
	}

	ledgers, err := payee.ReadLedgers(nil, ledgerPath)
	if err != nil || len(ledgers) != 1 || ledgers[0].Txid != ub2.TxID || ledgers[0].Satoshis < 500 {
		t.Fatalf("expected 1 canonical bcommon/payee.Payment line in %s, got %+v err=%v", ledgerPath, ledgers, err)
	}
}

func TestF2ValueDiscriminatorFastZeroConfAnd202PaymentHeld(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	db, err := store.Open(filepath.Join(dir, "vd.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	port, err := chain.Open(ctx, chain.Config{Network: "memory", DataDir: dir})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = port.Close() })
	mem, err := judge.New(db, port, bstack.NewGroupRegistry(), bstack.NewMemoryObjectStore(), judge.Config{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { mem.Close() })
	sellerPubHex, err := port.SigningPubKeyHex(ctx)
	if err != nil {
		t.Fatal(err)
	}

	// Configure a 1,000-sat fast-path threshold to test both <= threshold (200 Fast) and > threshold (202 Held).
	pol := DefaultValueDiscriminatorPolicy()
	pol.ThresholdSats = 1_000
	pol.PayerLimit = 1_000
	pol.TotalLimit = 10_000

	vs, err := New(mem, Config{
		AcceptancePolicy: &pol,
	})
	if err != nil {
		t.Fatal(err)
	}
	// Dynamic price: 100 sats for normal query, 2,500 sats for high-value query (> 1,000 threshold).
	handler := vs.MeteredHandlerWithPrice(func(_ *http.Request, body []byte) uint64 {
		if strings.Contains(string(body), "high_value") {
			return 2_500
		}
		return 100
	}, func(_ *http.Request, body []byte) (int, int, error) {
		if strings.Contains(string(body), "BAD") {
			return 0, http.StatusBadRequest, errors.New("bad input")
		}
		return 1, 0, nil
	}, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"verdict":"PROVEN"}`))
	}))

	// 1. Small 100-sat unmined payment (<= 1,000 threshold) settles INSTANTLY at 0-conf (HTTP 200)!
	smallHdr, err := BuildBRC105PaymentHeaderWithMemo(ctx, port, sellerPubHex, 100, "fast-path")
	if err != nil {
		t.Fatalf("BuildBRC105PaymentHeaderWithMemo(100): %v", err)
	}
	reqFast := httptest.NewRequest(http.MethodPost, "/v1/adjudicate", strings.NewReader(`{"queryAtom":"normal(1)"}`))
	reqFast.Header.Set("x-bsv-payment", smallHdr)
	recFast := httptest.NewRecorder()
	handler.ServeHTTP(recFast, reqFast)
	if recFast.Code != http.StatusOK {
		t.Fatalf("expected 200 OK fast-path 0-conf for 100 sats <= 1,000 threshold, got %d: %s", recFast.Code, recFast.Body.String())
	}

	// 2. Large 2,500-sat unmined payment (> 1,000 threshold) returns HTTP 202 ERR_PAYMENT_HELD (`doNotPayAgain: true`)!
	largeHdr, err := BuildBRC105PaymentHeaderWithMemo(ctx, port, sellerPubHex, 2_500, "held-path")
	if err != nil {
		t.Fatalf("BuildBRC105PaymentHeaderWithMemo(2500): %v", err)
	}
	reqHeld := httptest.NewRequest(http.MethodPost, "/v1/adjudicate", strings.NewReader(`{"queryAtom":"high_value(1)"}`))
	reqHeld.Header.Set("x-bsv-payment", largeHdr)
	recHeld := httptest.NewRecorder()
	handler.ServeHTTP(recHeld, reqHeld)
	if recHeld.Code != http.StatusAccepted {
		t.Fatalf("expected HTTP 202 Accepted (ERR_PAYMENT_HELD) for 2,500 sats > 1,000 threshold, got %d: %s", recHeld.Code, recHeld.Body.String())
	}
	var heldBody map[string]any
	if err := json.Unmarshal(recHeld.Body.Bytes(), &heldBody); err != nil {
		t.Fatal(err)
	}
	if heldBody["code"] != "ERR_PAYMENT_HELD" || heldBody["doNotPayAgain"] != true || heldBody["txid"] == "" {
		t.Fatalf("unexpected 202 held body: %+v", heldBody)
	}
}
