package main

import (
	"os"
	"path/filepath"
	"testing"
)

// TestMain isolates the user's real ~/.nektar/gate-triggers.json so gate_* tests
// never pollute live agent decision logs or blocked-count telemetry.
func TestMain(m *testing.M) {
	tmpDir, err := os.MkdirTemp("", "nektar-cmd-test-gate-*")
	if err == nil {
		_ = os.Setenv("NEKTAR_GATE_TRIGGERS_FILE", filepath.Join(tmpDir, "gate-triggers.json"))
	}
	code := m.Run()
	if err == nil && tmpDir != "" {
		_ = os.RemoveAll(tmpDir)
	}
	os.Exit(code)
}
