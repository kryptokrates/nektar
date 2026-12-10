package server

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/kryptokrates/nektar/internal/market"
	"github.com/kryptokrates/nektar/internal/memory"
)

func TestDashboardCascadeInboxAndBboxAckFlow(t *testing.T) {
	tb := newMECETestToolbox(t, "agent")
	app, err := NewApp(tb.mem, market.NewEngine(tb.mem, market.DefaultPolicy()), Config{})
	if err != nil {
		t.Fatalf("NewApp: %v", err)
	}
	t.Cleanup(app.Close)
	h := app.Handler()

	// 1. Save premise note via POST /v1/remember.
	rem1 := httptest.NewRequest(http.MethodPost, "/v1/remember", strings.NewReader(`{"shard":"fitness","text":"Pushups are best for building chest"}`))
	rem1.Header.Set("Content-Type", "application/json")
	rec1 := httptest.NewRecorder()
	h.ServeHTTP(rec1, rem1)
	if rec1.Code != http.StatusOK {
		t.Fatalf("POST /v1/remember P1 status=%d body=%s", rec1.Code, rec1.Body.String())
	}

	// 2. Save dependent note via POST /v1/remember (implicit role linker attaches derives_from).
	rem2 := httptest.NewRequest(http.MethodPost, "/v1/remember", strings.NewReader(`{"shard":"fitness","text":"Preparations for bodybuilding using best chest workouts"}`))
	rem2.Header.Set("Content-Type", "application/json")
	rec2 := httptest.NewRecorder()
	h.ServeHTTP(rec2, rem2)
	if rec2.Code != http.StatusOK {
		t.Fatalf("POST /v1/remember D1 status=%d body=%s", rec2.Code, rec2.Body.String())
	}

	// 3. Edit premise note via PUT /v1/memories/fitness/fragment/1 -> replaces Pushups with Benchpress.
	editReq := httptest.NewRequest(http.MethodPut, "/v1/memories/fitness/fragment/1", strings.NewReader(`{"text":"Benchpress is best for building chest"}`))
	editReq.Header.Set("Content-Type", "application/json")
	editRec := httptest.NewRecorder()
	h.ServeHTTP(editRec, editReq)
	if editRec.Code != http.StatusOK {
		t.Fatalf("PUT /v1/memories/fitness/fragment/1 status=%d body=%s", editRec.Code, editRec.Body.String())
	}
	var editResp struct {
		OK                  bool                  `json:"ok"`
		CascadedDerivations []memory.CascadeEvent `json:"cascadedDerivations"`
	}
	if err := json.Unmarshal(editRec.Body.Bytes(), &editResp); err != nil || !editResp.OK {
		t.Fatalf("decode PUT response: err=%v body=%s", err, editRec.Body.String())
	}
	if len(editResp.CascadedDerivations) != 1 || editResp.CascadedDerivations[0].Status != "updated" {
		t.Fatalf("expected 1 updated CascadedDerivation on PUT, got %+v", editResp.CascadedDerivations)
	}

	// 4. Verify GET /state decrypts & signature-verifies the LightBSV bbox `cascadeInbox` item.
	stateReq := httptest.NewRequest(http.MethodGet, "/state", nil)
	stateRec := httptest.NewRecorder()
	h.ServeHTTP(stateRec, stateReq)
	if stateRec.Code != http.StatusOK {
		t.Fatalf("GET /state status=%d", stateRec.Code)
	}
	var stateResp struct {
		CascadeInbox []memory.CascadeEvent `json:"cascadeInbox"`
	}
	if err := json.Unmarshal(stateRec.Body.Bytes(), &stateResp); err != nil {
		t.Fatalf("decode /state: %v", err)
	}
	if len(stateResp.CascadeInbox) != 1 {
		t.Fatalf("expected 1 item in /state cascadeInbox, got %+v", stateResp.CascadeInbox)
	}
	notice := stateResp.CascadeInbox[0]
	if notice.Box != "cascade" || !strings.Contains(strings.ToLower(notice.Summary), "benchpress") {
		t.Fatalf("unexpected /state cascadeInbox notice: %+v", notice)
	}

	// 5. Acknowledge via POST /v1/inbox/cascade/ack (issues canonical LightBSV `bbr\x01` boxrec.Receipt).
	ackReq := httptest.NewRequest(http.MethodPost, "/v1/inbox/cascade/ack", strings.NewReader(`{"ids":["`+notice.ID+`"]}`))
	ackReq.Header.Set("Content-Type", "application/json")
	ackRec := httptest.NewRecorder()
	h.ServeHTTP(ackRec, ackReq)
	if ackRec.Code != http.StatusOK {
		t.Fatalf("POST /v1/inbox/cascade/ack status=%d body=%s", ackRec.Code, ackRec.Body.String())
	}
	var ackResp struct {
		OK          bool   `json:"ok"`
		ReceiptHash string `json:"receiptHash"`
		Acked       int    `json:"acked"`
	}
	if err := json.Unmarshal(ackRec.Body.Bytes(), &ackResp); err != nil || !ackResp.OK || ackResp.Acked != 1 || len(ackResp.ReceiptHash) != 64 {
		t.Fatalf("unexpected ack response: err=%v resp=%+v", err, ackResp)
	}

	// 6. Subsequent GET /state returns empty cascadeInbox.
	stateReq2 := httptest.NewRequest(http.MethodGet, "/state", nil)
	stateRec2 := httptest.NewRecorder()
	h.ServeHTTP(stateRec2, stateReq2)
	var stateResp2 struct {
		CascadeInbox []memory.CascadeEvent `json:"cascadeInbox"`
	}
	_ = json.Unmarshal(stateRec2.Body.Bytes(), &stateResp2)
	if len(stateResp2.CascadeInbox) != 0 {
		t.Fatalf("expected empty cascadeInbox after receipt ack, got %+v", stateResp2.CascadeInbox)
	}
}
