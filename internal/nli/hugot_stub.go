//go:build !nli_hugot

package nli

import "context"

// HugotVerifier stub for default builds without `-tags nli_hugot`.
type HugotVerifier struct{}

// NewHugotVerifier returns ErrHugotBuildDisabled in default builds so Manager falls back to
// lightweight HTTP Ollama NLI or Tier-1 deterministic verification without linking ONNX/GoMLX/XLA.
func NewHugotVerifier(_ context.Context, _ HugotConfig) (*HugotVerifier, error) {
	return nil, ErrHugotBuildDisabled
}

func (*HugotVerifier) ModelID() string  { return "" }
func (*HugotVerifier) Provider() string { return "hugot" }
func (*HugotVerifier) VerifyEntailment(_ context.Context, _, _ string) (Verdict, error) {
	return Verdict{}, ErrHugotBuildDisabled
}
func (*HugotVerifier) Close() error { return nil }
