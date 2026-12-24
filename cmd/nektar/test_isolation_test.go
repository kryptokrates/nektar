package main

import (
	"os"
	"testing"
)

// TestMain disables live daemon gate-event posting during unit tests so gate_* tests
// never pollute a running node's __access__ decision log.
func TestMain(m *testing.M) {
	_ = os.Setenv("NEKTAR_NO_GATE_LOG", "1")
	os.Exit(m.Run())
}
