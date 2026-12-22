package main

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

func TestCompanionLifecycleGuardsAndBinaryDiscovery(t *testing.T) {
	t.Setenv("NEKTAR_NO_MEMORY", "")
	if got := companionAddrForNetwork("main"); got != "127.0.0.1:18422" {
		t.Fatalf("main companion addr = %q", got)
	}
	if got := companionAddrForNetwork("testnet"); got != "127.0.0.1:18432" {
		t.Fatalf("testnet companion addr = %q", got)
	}

	// Custom --data-dir or --network memory must NOT auto-spawn global companion ports.
	if shouldManageCompanion(backgroundDaemonOpts{Network: "memory"}, false) {
		t.Fatal("expected memory network to skip companion autostart")
	}
	if shouldManageCompanion(backgroundDaemonOpts{Network: "main", DataDir: t.TempDir()}, false) {
		t.Fatal("expected custom DataDir to skip global companion autostart")
	}
	if shouldManageCompanion(backgroundDaemonOpts{Network: "main"}, true) {
		t.Fatal("expected --no-memory to skip companion autostart")
	}
	if !shouldManageCompanion(backgroundDaemonOpts{Network: "main"}, false) {
		t.Fatal("expected default main profile to manage companion")
	}

	// Co-located sibling binary discovery.
	binDir := t.TempDir()
	ext := ""
	if runtime.GOOS == "windows" {
		ext = ".exe"
	}
	fakeNektar := filepath.Join(binDir, "nektar"+ext)
	fakeCompanion := filepath.Join(binDir, "nektar-memory"+ext)
	if err := os.WriteFile(fakeCompanion, []byte("stub"), 0o755); err != nil {
		t.Fatal(err)
	}
	if got := findLocalMemoryCompanionBinary(fakeNektar); got != fakeCompanion {
		t.Fatalf("expected co-located companion %q, got %q", fakeCompanion, got)
	}
}
