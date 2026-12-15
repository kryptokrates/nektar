package main

import (
	"context"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/kryptokrates/nektar/internal/memory"
)

func TestVerifyMissingJSONFailsClosed(t *testing.T) {
	missing := filepath.Join(t.TempDir(), "does-not-exist.json")
	err := cmdVerify([]string{missing})
	if err == nil {
		t.Fatalf("expected cmdVerify(%q) to fail closed on missing .json file, got nil", missing)
	}
	if !strings.Contains(strings.ToLower(err.Error()), "file not found") {
		t.Fatalf("expected 'file not found' error, got: %v", err)
	}

	missingNkt := filepath.Join(t.TempDir(), "missing.nkt")
	if err := cmdVerify([]string{missingNkt}); err == nil {
		t.Fatalf("expected cmdVerify(%q) to fail closed on missing .nkt file, got nil", missingNkt)
	}
}

func TestResolveEffectiveNetworkForDirIsolatesCustomDataDir(t *testing.T) {
	t.Setenv("NEKTAR_NETWORK", "")
	customDir := t.TempDir()
	t.Setenv("NEKTAR_DATA_DIR", customDir)

	if got := resolveEffectiveNetworkForDir("", customDir); got != "main" {
		t.Fatalf("expected fresh isolated NEKTAR_DATA_DIR to default to main, got %q", got)
	}

	// If the isolated data dir has its own NETWORK=testnet sentinel, respect it!
	if err := os.WriteFile(filepath.Join(customDir, "NETWORK"), []byte("testnet\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := resolveEffectiveNetworkForDir("", customDir); got != "testnet" {
		t.Fatalf("expected isolated data dir sentinel 'testnet' to be respected, got %q", got)
	}
	if got := resolveEffectiveNetworkForDir("main", customDir); got != "main" {
		t.Fatalf("expected explicit flag override 'main', got %q", got)
	}
}

func TestVerifyAuditBundleNetworkFieldAndCrossNetworkRejection(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("NEKTAR_DATA_DIR", dir)
	t.Setenv("NEKTAR_ISOLATED_DAEMON", "1")

	if err := cmdAssert([]string{"-network", "memory", "-data-dir", dir, "-ledger", "finance", `tx_limit("eur", 5000)`, `tx_req("eur", 4500)`}); err != nil {
		t.Fatalf("assert: %v", err)
	}
	if err := cmdRule([]string{"-network", "memory", "-data-dir", dir, "-ledger", "finance", `ok_tx(C, Amt) :- tx_req(C, Amt), tx_limit(C, Max), :le(Amt, Max).`}); err != nil {
		t.Fatalf("rule: %v", err)
	}
	outPath := filepath.Join(dir, "receipt.json")
	if err := cmdAdjudicate([]string{"-network", "memory", "-data-dir", dir, "-ledger", "finance", "-anchor", "-o", outPath, `ok_tx("eur", 4500)`}); err != nil {
		t.Fatalf("adjudicate: %v", err)
	}

	raw, err := os.ReadFile(outPath)
	if err != nil {
		t.Fatal(err)
	}
	var bundle memory.AuditBundle
	if err := json.Unmarshal(raw, &bundle); err != nil {
		t.Fatal(err)
	}

	// 1. Valid memory verification must populate Network == "memory" in JSON output.
	verOK, err := memory.VerifyAuditBundle(context.Background(), &bundle, memory.AuditVerifyOptions{
		OfflineStructural: true,
		AllowUnanchored:   true,
	})
	if err != nil {
		t.Fatalf("VerifyAuditBundle: %v", err)
	}
	if !verOK.OK || verOK.Network != "memory" {
		t.Fatalf("expected ok=true network=memory, got ok=%v network=%q reason=%q", verOK.OK, verOK.Network, verOK.Reason)
	}

	// 2. Cross-network verification (memory bundle against testnet verifier) must fail with clear network mismatch.
	verCross, err := memory.VerifyAuditBundle(context.Background(), &bundle, memory.AuditVerifyOptions{
		ExpectedNetwork: "testnet",
	})
	if err != nil {
		t.Fatalf("VerifyAuditBundle cross-network: %v", err)
	}
	if verCross.OK {
		t.Fatalf("expected cross-network memory->testnet verification to fail closed")
	}
	if !strings.Contains(verCross.Reason, "does not match verifier network") {
		t.Fatalf("expected clear network mismatch reason, got: %q", verCross.Reason)
	}
	if verCross.RevocationsVerified != 0 {
		t.Fatalf("expected revocationsVerified=0 on early network mismatch rejection, got %d", verCross.RevocationsVerified)
	}
}

func TestDefaultToolTimeout(t *testing.T) {
	if got := defaultToolTimeout("anchor"); got != 60*time.Second {
		t.Fatalf("expected defaultToolTimeout(anchor)=60s, got %v", got)
	}
	if got := defaultToolTimeout("status"); got != 20*time.Second {
		t.Fatalf("expected defaultToolTimeout(status)=20s, got %v", got)
	}
}

func TestUpOfflineAcceptsNoOpenFlag(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("NEKTAR_DATA_DIR", dir)
	t.Setenv("NEKTAR_ISOLATED_DAEMON", "1")
	t.Setenv("NEKTAR_SPONSOR_URL", "off")

	origStdout := os.Stdout
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	os.Stdout = w
	initErr := cmdInit([]string{"--no-open", "--json", "--network", "memory", "--data-dir", dir})
	_ = w.Close()
	os.Stdout = origStdout
	outBytes, _ := io.ReadAll(r)
	if initErr != nil {
		t.Fatalf("cmdInit --no-open --json failed: %v\noutput:\n%s", initErr, string(outBytes))
	}
	var parsed map[string]any
	if err := json.Unmarshal(outBytes, &parsed); err != nil {
		t.Fatalf("expected valid JSON output from cmdInit --no-open --json: %v\nraw:\n%s", err, string(outBytes))
	}
	if ok, _ := parsed["ok"].(bool); !ok {
		t.Fatalf("expected ok=true in cmdInit output, got: %v", parsed)
	}
}
