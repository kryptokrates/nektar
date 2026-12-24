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

func TestDoctorWalletCheck_ClientModeGreenWhenDesktopAvailable(t *testing.T) {
	// 1. Client mode + BSV Desktop reachable -> wallet MUST be green with ZERO misleading "0 sats" warning!
	chk, step := doctorWalletCheck(doctorWalletSummary{
		network:    "main",
		walletMode: "client",
		desktopProbe: nwallet.DesktopProbeStatus{
			Available: true,
			WireURL:   "https://127.0.0.1:2121",
			Network:   "mainnet",
		},
		addr:      "15fdvtJcH1zifMUbgyevougbg3nuqkuiXL",
		spendable: 0,
	}, nil)
	if chk.Status != "green" {
		t.Fatalf("expected wallet status green in client mode when Desktop is available, got %q (%s)", chk.Status, chk.Detail)
	}
	if strings.Contains(chk.Detail, "0 sats") || step != "" {
		t.Fatalf("client mode must not emit local 0-sats warning or fund step: detail=%q step=%q", chk.Detail, step)
	}

	// 2. Client mode + BSV Desktop unreachable -> wallet MUST be red with actionable step.
	chkDown, stepDown := doctorWalletCheck(doctorWalletSummary{
		network:    "main",
		walletMode: "client",
		desktopProbe: nwallet.DesktopProbeStatus{
			Available: false,
			WireURL:   "https://127.0.0.1:2121",
		},
	}, nil)
	if chkDown.Status != "red" || stepDown == "" {
		t.Fatalf("expected wallet status red + nextStep when Desktop unreachable, got status=%q step=%q", chkDown.Status, stepDown)
	}

	// 3. Startup banner in client mode omits "(0 sats)".
	banner := FormatStartupBanner(StartupBannerOpts{
		Version:    "0.1.0",
		Network:    "main",
		URL:        "http://127.0.0.1:18420",
		FeeAddress: "15fdvtJcH1zifMUbgyevougbg3nuqkuiXL",
		WalletMode: "client",
	})
	if strings.Contains(banner, "(0 sats)") || !strings.Contains(banner, "BSV Desktop BRC-100 custody") {
		t.Fatalf("unexpected client-mode startup banner:\n%s", banner)
	}

	// 4. Startup banner in embedded 0-sat mainnet mode omits terminal QR onboarding (BSV Desktop is primary).
	embBanner := FormatStartupBanner(StartupBannerOpts{
		Version:    "0.1.0",
		Network:    "main",
		URL:        "http://127.0.0.1:18424",
		FeeAddress: "12Wjq95bKBHtjNyTG1Ycor9dp7VYZxAQn1",
		WalletMode: "embedded",
	})
	if strings.Contains(embBanner, "Scan to fund") || strings.Contains(embBanner, "█") || strings.Contains(embBanner, "Fee Key") || strings.Contains(embBanner, "local Memories") {
		t.Fatalf("startup banner must not print terminal QR or legacy wording:\n%s", embBanner)
	}
	if strings.Count(embBanner, "/mcp") != 1 || !strings.Contains(embBanner, "free timestamping") {
		t.Fatalf("startup banner must print MCP once and quiet optional-wallet free timestamping hint:\n%s", embBanner)
	}
}

func TestWriteErr_BRC326DesktopDeclinedAndUncertain(t *testing.T) {
	// 1. User decline in BSV Desktop -> HTTP 403 + BRC-326 permission-denied (source=bsv-desktop, retry=unsafe).
	rec := httptest.NewRecorder()
	writeErr(rec, http.StatusBadRequest, fmt.Errorf("anchor: %w", nwallet.ErrWalletUserDeclined))
	if rec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for ErrWalletUserDeclined, got %d", rec.Code)
	}
	var body struct {
		Code    string                       `json:"code"`
		Failure protocol.FailurePresentation `json:"failure"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("unmarshal decline response: %v", err)
	}
	if body.Failure.Class != protocol.FailurePermissionDenied || body.Failure.Source != "bsv-desktop" || body.Failure.Retry != protocol.RetryUnsafe {
		t.Fatalf("unexpected decline failure presentation: %+v", body.Failure)
	}

	// 2. Uncertain broadcast / BSV Desktop timeout -> HTTP 502 + BRC-326 uncertain-delivery (retry=check-first).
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
