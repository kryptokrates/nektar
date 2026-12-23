package server

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/kryptokrates/nektar-core/store"
)

func TestWalletPaymentsLedgerAndLowAlert(t *testing.T) {
	const opTok = "op-wallet-payments-test-token"
	app, _ := newTestAuthApp(t, Config{OperatorToken: opTok})
	ts := httptest.NewServer(app.Handler())
	defer ts.Close()

	req0, _ := http.NewRequest(http.MethodGet, ts.URL+"/v1/wallet/payments", nil)
	req0.Header.Set("Authorization", "Bearer "+opTok)
	resp0, err := ts.Client().Do(req0)
	if err != nil {
		t.Fatalf("GET /v1/wallet/payments: %v", err)
	}
	defer func() { _ = resp0.Body.Close() }()
	if resp0.StatusCode != http.StatusOK {
		t.Fatalf("expected 200, got %d", resp0.StatusCode)
	}
	var body0 struct {
		OK           bool                  `json:"ok"`
		ActiveWallet bool                  `json:"activeWallet"`
		LowAlertSats uint64                `json:"lowAlertSats"`
		Summary      store.PaymentSummary  `json:"summary"`
		Payments     []store.PaymentRecord `json:"payments"`
	}
	if err := json.NewDecoder(resp0.Body).Decode(&body0); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if !body0.OK || body0.LowAlertSats != 0 || body0.Summary.CountIn != 0 || body0.Summary.CountOut != 0 || len(body0.Payments) != 0 {
		t.Fatalf("expected empty wallet payments ledger, got %+v", body0)
	}

	// Record real payment + set explicit low-alert threshold.
	if err := app.mem.DB().RecordPayment(store.PaymentRecord{
		Direction: store.PaymentDirIn,
		Sats:      300,
		Space:     "faq",
		OfferID:   "offer-1",
		TxID:      "tx-test-1",
		Kind:      store.PaymentKindAnswer,
	}); err != nil {
		t.Fatalf("RecordPayment: %v", err)
	}
	reqSet, _ := http.NewRequest(http.MethodPost, ts.URL+"/v1/wallet/low-alert", bytes.NewReader([]byte(`{"sats":5000}`)))
	reqSet.Header.Set("Authorization", "Bearer "+opTok)
	reqSet.Header.Set("Content-Type", "application/json")
	respSet, err := ts.Client().Do(reqSet)
	if err != nil {
		t.Fatalf("POST /v1/wallet/low-alert: %v", err)
	}
	_ = respSet.Body.Close()
	if respSet.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 from low-alert, got %d", respSet.StatusCode)
	}

	rec := httptest.NewRecorder()
	r := httptest.NewRequest(http.MethodGet, "/v1/wallet/payments", nil)
	r.Header.Set("Authorization", "Bearer "+opTok)
	app.Handler().ServeHTTP(rec, r)
	var body1 struct {
		ActiveWallet bool                  `json:"activeWallet"`
		LowAlertSats uint64                `json:"lowAlertSats"`
		Summary      store.PaymentSummary  `json:"summary"`
		Payments     []store.PaymentRecord `json:"payments"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &body1); err != nil {
		t.Fatalf("decode body1: %v (%s)", err, rec.Body.String())
	}
	if !body1.ActiveWallet || body1.LowAlertSats != 5000 || body1.Summary.TotalIn != 300 || body1.Summary.TodayIn != 300 || len(body1.Payments) != 1 {
		t.Fatalf("unexpected body1: %+v", body1)
	}
}
