//go:build !tee

package tee

import (
	"context"
	"fmt"
	"time"
)

// TrustedRoots is an opaque handle for AMD ARK/ASK root overrides (active only in `-tags tee` builds).
type TrustedRoots = any

// VerifyOpts configures AMD SEV-SNP extended quote verification (fail-closed stub in default builds).
type VerifyOpts struct {
	ExpectedReportData     [64]byte
	AllowedMeasurementsHex []string
	TrustedRoots           TrustedRoots
	DisableCertFetching    bool
	CheckRevocations       bool
	Now                    time.Time
}

// VerifiedQuote summarizes a cryptographically verified AMD SEV-SNP attestation report.
type VerifiedQuote struct {
	Scheme         string
	MeasurementHex string
	ReportData     [64]byte
	VMPL           uint32
}

type unavailableSEVProvider struct{}

// NewHardwareProvider returns a fail-closed unavailable provider in default builds (rebuild with `-tags tee` for AMD SEV-SNP).
func NewHardwareProvider() Provider { return unavailableSEVProvider{} }

func (unavailableSEVProvider) Scheme() string  { return SchemeAMDSEVSNPV1 }
func (unavailableSEVProvider) Available() bool { return false }
func (unavailableSEVProvider) GetRawQuote([64]byte) ([]byte, string, error) {
	return nil, "", ErrTEENotAvailable
}

// VerifyQuote fails closed in default builds without `-tags tee`.
func VerifyQuote(_ context.Context, _ []byte, _ VerifyOpts) (*VerifiedQuote, error) {
	return nil, fmt.Errorf("%w: AMD SEV-SNP verification disabled in default build (rebuild with -tags tee)", ErrAttestationRejected)
}

// SimulatorProvider is unavailable in default builds without `-tags tee`.
type SimulatorProvider struct{}

// NewSimulatorProvider fails closed in default builds without `-tags tee`.
func NewSimulatorProvider(_ SimulatorConfig) (*SimulatorProvider, error) {
	return nil, ErrTEENotAvailable
}

func (*SimulatorProvider) Scheme() string              { return SchemeAMDSEVSNPV1 }
func (*SimulatorProvider) Available() bool             { return false }
func (*SimulatorProvider) MeasurementHex() string      { return "" }
func (*SimulatorProvider) TrustedRoots() TrustedRoots  { return nil }
func (*SimulatorProvider) GetRawQuote([64]byte) ([]byte, string, error) {
	return nil, "", ErrTEENotAvailable
}
