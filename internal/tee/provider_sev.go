//go:build tee

package tee

import (
	"encoding/hex"
	"fmt"
	"strings"

	"github.com/google/go-sev-guest/abi"
	sevclient "github.com/google/go-sev-guest/client"
)

type hardwareSEVProvider struct {
	qp sevclient.QuoteProvider
}

// NewHardwareProvider constructs a production AMD SEV-SNP Provider backed by
// github.com/google/go-sev-guest/client (/dev/sev-guest). Returns an unavailable
// fail-closed provider on machines without SEV-SNP hardware.
func NewHardwareProvider() Provider {
	qp, err := sevclient.GetQuoteProvider()
	if err != nil || qp == nil || !qp.IsSupported() {
		return &hardwareSEVProvider{qp: nil}
	}
	return &hardwareSEVProvider{qp: qp}
}

func (h *hardwareSEVProvider) Scheme() string {
	return SchemeAMDSEVSNPV1
}

func (h *hardwareSEVProvider) Available() bool {
	return h != nil && h.qp != nil && h.qp.IsSupported()
}

func (h *hardwareSEVProvider) GetRawQuote(reportData [64]byte) ([]byte, string, error) {
	if !h.Available() {
		return nil, "", ErrTEENotAvailable
	}
	raw, err := h.qp.GetRawQuote(reportData)
	if err != nil {
		return nil, "", fmt.Errorf("tee: get /dev/sev-guest raw quote: %w", err)
	}
	att, err := abi.ReportCertsToProto(raw)
	if err != nil || att.GetReport() == nil {
		return nil, "", fmt.Errorf("tee: parse raw quote report: %w", err)
	}
	measHex := strings.ToLower(hex.EncodeToString(att.GetReport().GetMeasurement()))
	return raw, measHex, nil
}
