package tee

import (
	"crypto/sha512"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
	"time"
)

const (
	// SchemeAMDSEVSNPV1 identifies the AMD SEV-SNP v1 attestation quote wire scheme.
	SchemeAMDSEVSNPV1 = "amd-sev-snp-v1"
	// MeasurementBytes is the exact byte length of an AMD SEV-SNP SHA-384 launch measurement.
	MeasurementBytes = 48
	// MeasurementHexLen is the hex character length of a 48-byte SHA-384 launch measurement.
	MeasurementHexLen = MeasurementBytes * 2
)

var (
	// ErrTEENotAvailable is returned fail-closed when /dev/sev-guest hardware is absent or built without -tags tee.
	ErrTEENotAvailable = errors.New("tee: AMD SEV-SNP hardware (/dev/sev-guest) is not available; refusing unencrypted execution")
	// ErrAttestationRejected is returned when an SEV-SNP quote fails signature, policy, or measurement checks.
	ErrAttestationRejected = errors.New("tee: AMD SEV-SNP attestation verification failed")
)

// Provider abstracts AMD SEV-SNP hardware quote generation (/dev/sev-guest in production,
// google/go-sev-guest/testing simulator in explicit -tags tee unit/E2E tests).
type Provider interface {
	Scheme() string
	Available() bool
	GetRawQuote(reportData [64]byte) (rawQuote []byte, measurementHex string, err error)
}

// SimulatorConfig configures a deterministic, cryptographically signed AMD SEV-SNP quote simulator
// for cross-OS (Windows, macOS, Linux) unit, E2E, and chaos tests under `-tags tee`.
type SimulatorConfig struct {
	Measurement [MeasurementBytes]byte
	Debug       bool
	MigrateMA   bool
	VMPL        uint32
	Now         time.Time
}

// NormalizeMeasurementHex validates and lowercases a 48-byte (96-hex-char) SHA-384 launch measurement.
func NormalizeMeasurementHex(raw string) (string, error) {
	clean := strings.ToLower(strings.TrimSpace(raw))
	if len(clean) != MeasurementHexLen {
		return "", fmt.Errorf("tee: measurement must be %d hex chars (48-byte SHA-384), got %d", MeasurementHexLen, len(clean))
	}
	if b, err := hex.DecodeString(clean); err != nil || len(b) != MeasurementBytes {
		return "", fmt.Errorf("tee: invalid measurement hex: %w", err)
	}
	return clean, nil
}

// UnsealReportData computes the domain-separated 64-byte SHA-512 ReportData binding an
// EnclaveVault's ephemeral in-RAM ECDH public key, target WASM SHA-256, and anti-replay nonce.
func UnsealReportData(enclavePubHex, wasmSHA256, nonce string) [64]byte {
	msg := fmt.Sprintf("nektar/tee-unseal/v1|%s|%s|%s",
		strings.ToLower(strings.TrimSpace(enclavePubHex)),
		strings.ToLower(strings.TrimSpace(wasmSHA256)),
		strings.ToLower(strings.TrimSpace(nonce)),
	)
	return sha512.Sum512([]byte(msg))
}

// ExecReceiptReportData computes the domain-separated 64-byte SHA-512 ReportData binding an
// SEV-SNP hardware quote to one specific paid WASM execution (skill, wasm, input, output, paymentTxid).
func ExecReceiptReportData(skillName, wasmSHA256, inputSHA256, outputSHA256, paymentTxID string) [64]byte {
	msg := fmt.Sprintf("nektar/tee-exec/v1|%s|%s|%s|%s|%s",
		strings.TrimSpace(skillName),
		strings.ToLower(strings.TrimSpace(wasmSHA256)),
		strings.ToLower(strings.TrimSpace(inputSHA256)),
		strings.ToLower(strings.TrimSpace(outputSHA256)),
		strings.ToLower(strings.TrimSpace(paymentTxID)),
	)
	return sha512.Sum512([]byte(msg))
}
