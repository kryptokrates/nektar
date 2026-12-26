package verdictstore

import (
	"context"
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
)

func TestStreamingChannelVoucherDualSidedMinMeterAndReplayRejection(t *testing.T) {
	ctx := context.Background()
	sellerDir := t.TempDir()
	db, err := store.Open(filepath.Join(sellerDir, "seller.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	sellerPort, err := chain.Open(ctx, chain.Config{Network: "memory", DataDir: sellerDir})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = sellerPort.Close() })
	mem, err := judge.New(db, sellerPort, bstack.NewGroupRegistry(), bstack.NewMemoryObjectStore(), judge.Config{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { mem.Close() })

	buyerPort, err := chain.Open(ctx, chain.Config{Network: "memory", DataDir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = buyerPort.Close() })

	sellerPub, err := sellerPort.SigningPubKeyHex(ctx)
	if err != nil {
		t.Fatal(err)
	}

	vs, err := New(mem, Config{VerdictPriceSats: 10})
	if err != nil {
		t.Fatal(err)
	}
	mw := vs.MeteredAdjudicateMiddlewareWithValidator(nil, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"verdict":"PROVEN"}`))
	}))

	// Open & advance streaming channel with buyerUnits=2 (> sellerUnits=1) -> AgreedUnits = min(2,1) = 1.
	v1, err := SignChannelVoucherBuyer(ctx, buyerPort, ChannelVoucher{
		ChannelID:      "ch-paper018-1",
		FundingTxID:    "f00d",
		SellerPubHex:   sellerPub,
		MaxDepositSats: 100,
		Seq:            1,
		BuyerUnits:     2,
		BuyerSats:      20,
	})
	if err != nil {
		t.Fatal(err)
	}
	rawV1, _ := json.Marshal(v1)
	req1 := httptest.NewRequest(http.MethodPost, "/v1/adjudicate", nil)
	req1.Header.Set("X-Nektar-Payment-Channel", string(rawV1))
	rec1 := httptest.NewRecorder()
	mw.ServeHTTP(rec1, req1)
	if rec1.Code != http.StatusOK {
		t.Fatalf("expected HTTP 200 on valid channel voucher seq=1, got %d (%s)", rec1.Code, rec1.Body.String())
	}
	var voucherResp ChannelVoucher
	if err := json.Unmarshal([]byte(rec1.Header().Get("X-Nektar-Meter-Voucher")), &voucherResp); err != nil {
		t.Fatalf("missing/invalid X-Nektar-Meter-Voucher: %v", err)
	}
	if err := VerifyChannelMeterVoucher(voucherResp); err != nil {
		t.Fatalf("VerifyChannelMeterVoucher: %v", err)
	}
	if voucherResp.AgreedUnits != 1 || voucherResp.SellerUnits != 1 || voucherResp.BuyerUnits != 2 {
		t.Fatalf("expected min(buyer=2,seller=1)=1, got %+v", voucherResp)
	}

	// Replaying seq=1 MUST fail closed with HTTP 409 Conflict!
	reqReplay := httptest.NewRequest(http.MethodPost, "/v1/adjudicate", nil)
	reqReplay.Header.Set("X-Nektar-Payment-Channel", string(rawV1))
	recReplay := httptest.NewRecorder()
	mw.ServeHTTP(recReplay, reqReplay)
	if recReplay.Code != http.StatusConflict {
		t.Fatalf("expected HTTP 409 Conflict on replayed channel seq=1, got %d", recReplay.Code)
	}

	// Over-claiming deposit (BuyerSats > MaxDepositSats) MUST reject with HTTP 402!
	vOver, err := SignChannelVoucherBuyer(ctx, buyerPort, ChannelVoucher{
		ChannelID:      "ch-paper018-1",
		FundingTxID:    "f00d",
		SellerPubHex:   sellerPub,
		MaxDepositSats: 100,
		Seq:            2,
		BuyerUnits:     20,
		BuyerSats:      200,
	})
	if err != nil {
		t.Fatal(err)
	}
	rawOver, _ := json.Marshal(vOver)
	reqOver := httptest.NewRequest(http.MethodPost, "/v1/adjudicate", nil)
	reqOver.Header.Set("X-Nektar-Payment-Channel", string(rawOver))
	recOver := httptest.NewRecorder()
	mw.ServeHTTP(recOver, reqOver)
	if recOver.Code != http.StatusPaymentRequired {
		t.Fatalf("expected HTTP 402 on depleted channel deposit, got %d", recOver.Code)
	}

	// SettlementStats includes channel charge without losing single-shot accounting!
	if st := vs.SettlementStats(); st.SettledSats < 10 {
		t.Fatalf("expected SettlementStats >= 10 sats from channel seq=1, got %+v", st)
	}

	// Mismatched QueryHash MUST fail closed!
	badQ, err := SignChannelVoucherBuyer(ctx, buyerPort, ChannelVoucher{
		ChannelID:      "ch-paper018-1",
		FundingTxID:    "f00d",
		SellerPubHex:   sellerPub,
		MaxDepositSats: 100,
		Seq:            2,
		BuyerUnits:     2,
		BuyerSats:      20,
		QueryHash:      "wrong-query-hash",
	})
	if err != nil {
		t.Fatal(err)
	}
	rawBadQ, _ := json.Marshal(badQ)
	reqBadQ := httptest.NewRequest(http.MethodPost, "/v1/adjudicate", strings.NewReader(`{"query":"real_query"}`))
	reqBadQ.Header.Set("X-Nektar-Payment-Channel", string(rawBadQ))
	recBadQ := httptest.NewRecorder()
	mw.ServeHTTP(recBadQ, reqBadQ)
	if recBadQ.Code != http.StatusPaymentRequired {
		t.Fatalf("expected HTTP 402 on mismatched channel QueryHash, got %d", recBadQ.Code)
	}

	// Opening a second channel with the same FundingTxID MUST fail closed with 409 Conflict!
	dupChan, err := SignChannelVoucherBuyer(ctx, buyerPort, ChannelVoucher{
		ChannelID:      "ch-paper018-2",
		FundingTxID:    "f00d",
		SellerPubHex:   sellerPub,
		MaxDepositSats: 100,
		Seq:            1,
		BuyerUnits:     1,
		BuyerSats:      10,
	})
	if err != nil {
		t.Fatal(err)
	}
	rawDup, _ := json.Marshal(dupChan)
	reqDup := httptest.NewRequest(http.MethodPost, "/v1/adjudicate", nil)
	reqDup.Header.Set("X-Nektar-Payment-Channel", string(rawDup))
	recDup := httptest.NewRecorder()
	mw.ServeHTTP(recDup, reqDup)
	if recDup.Code != http.StatusConflict {
		t.Fatalf("expected HTTP 409 Conflict on duplicate FundingTxID reuse across channels, got %d (%s)", recDup.Code, recDup.Body.String())
	}

	// allowZeroConfLocked under s.mu MUST not deadlock when ConfigSnapshot runs under RLock!
	if snap := vs.ConfigSnapshot(); snap["channelMetering"] != true {
		t.Fatalf("unexpected ConfigSnapshot: %+v", snap)
	}
}
