package main

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/kryptokrates/nektar-core/sysutil"
)

func TestHomeLeasePreventsSyncedFolderDoubleSpendAndAllowsExplicitTakeover(t *testing.T) {
	dir := t.TempDir()
	origIdentify := identifyCurrentHost
	t.Cleanup(func() {
		identifyCurrentHost = origIdentify
		SetTakeHomeLease(false)
	})

	identifyCurrentHost = func() (sysutil.HomeLeaseIdent, error) {
		return sysutil.HomeLeaseIdent{
			Host:    "laptop-a",
			Machine: sysutil.HomeLeaseDigest("machine", "mach-aaa-111"),
			Boot:    sysutil.HomeLeaseDigest("boot", "boot-1"),
		}, nil
	}
	relA, err := acquireInstanceLock(dir, "127.0.0.1:18420")
	if err != nil {
		t.Fatalf("Laptop-A acquireInstanceLock: %v", err)
	}
	relA()

	lease, err := ReadHomeLease(dir)
	if err != nil || lease.Host != "laptop-a" || lease.Version != 1 {
		t.Fatalf("unexpected lease: %+v err=%v", lease, err)
	}

	relA2, err := acquireInstanceLock(dir, "127.0.0.1:18420")
	if err != nil {
		t.Fatalf("Laptop-A second acquireInstanceLock: %v", err)
	}
	relA2()

	identifyCurrentHost = func() (sysutil.HomeLeaseIdent, error) {
		return sysutil.HomeLeaseIdent{
			Host:    "desktop-b",
			Machine: sysutil.HomeLeaseDigest("machine", "mach-bbb-222"),
			Boot:    sysutil.HomeLeaseDigest("boot", "boot-9"),
		}, nil
	}
	if _, err := acquireInstanceLock(dir, "127.0.0.1:18420"); !errors.Is(err, ErrHomeLeased) {
		t.Fatalf("SECURITY FAILURE: expected ErrHomeLeased on cross-host synced folder, got %v", err)
	} else if !strings.Contains(err.Error(), "laptop-a") || !strings.Contains(err.Error(), "--take-lease") {
		t.Fatalf("expected actionable error naming holder 'laptop-a' and '--take-lease', got: %v", err)
	}

	SetTakeHomeLease(true)
	relB, err := acquireInstanceLock(dir, "127.0.0.1:18420")
	if err != nil {
		t.Fatalf("Desktop-B acquireInstanceLock with --take-lease: %v", err)
	}
	relB()
	SetTakeHomeLease(false)

	leaseAfter, err := ReadHomeLease(dir)
	if err != nil || leaseAfter.Host != "desktop-b" {
		t.Fatalf("expected lease to move to desktop-b, got lease=%+v err=%v", leaseAfter, err)
	}

	if err := os.WriteFile(filepath.Join(dir, HomeLeaseFile), []byte("{corrupt"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := acquireInstanceLock(dir, "127.0.0.1:18420"); !errors.Is(err, ErrHomeLeased) {
		t.Fatalf("expected ErrHomeLeased on corrupt lease file, got %v", err)
	}
}
