package server

import (
	"encoding/json"
	"fmt"
	nwallet "github.com/kryptokrates/nektar-core/wallet"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/kryptokrates/nektar-core/protocol"
)

func TestStartupBannerEmbeddedAndUncertainDelivery(t *testing.T) {
	// 1. Startup banner in embedded 0-sat mainnet mode omits terminal QR onboarding.
	embBanner := FormatStartupBanner(StartupBannerOpts{
		Version:    "0.1.0",
		Network:    "main",
		URL:        "http://127.0.0.1:18424",
		FeeAddress: "12Wjq95bKBHtjNyTG1Ycor9dp7VYZxAQn1",
	})
	if strings.Contains(embBanner, "Scan to fund") || strings.Contains(embBanner, "█") || strings.Contains(embBanner, "Fee Key") || strings.Contains(embBanner, "local Memories") {
		t.Fatalf("startup banner must not print terminal QR or legacy wording:\n%s", embBanner)
	}
	if strings.Count(embBanner, "/mcp") != 1 || !strings.Contains(embBanner, "free Clock Anchoring") {
		t.Fatalf("startup banner must print MCP once and quiet optional-wallet free Clock Anchoring hint:\n%s", embBanner)
	}

	// 2. Uncertain broadcast -> HTTP 502 + BRC-326 uncertain-delivery (retry=check-first).
	rec2 := httptest.NewRecorder()
	writeErr(rec2, http.StatusBadRequest, fmt.Errorf("anchor: %w", nwallet.ErrBroadcastUnknown))
	if rec2.Code != http.StatusBadGateway {
		t.Fatalf("expected 502 for ErrBroadcastUnknown, got %d", rec2.Code)
	}
	var body2 struct {
		Code    string                       `json:"code"`
		Failure protocol.FailurePresentation `json:"failure"`
	}
	if err := json.Unmarshal(rec2.Body.Bytes(), &body2); err != nil {
		t.Fatalf("unmarshal uncertain response: %v", err)
	}
	if body2.Failure.Class != protocol.FailureUncertainDelivery || body2.Failure.Retry != protocol.RetryCheckFirst {
		t.Fatalf("unexpected uncertain failure presentation: %+v", body2.Failure)
	}
}
