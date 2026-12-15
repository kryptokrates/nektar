package main

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/kryptokrates/nektar/internal/memory"
	"github.com/kryptokrates/nektar/internal/reasoning"
)

func captureCLIStdout(t *testing.T, fn func() error) (string, error) {
	t.Helper()
	orig := os.Stdout
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatalf("os.Pipe: %v", err)
	}
	os.Stdout = w
	var buf bytes.Buffer
	done := make(chan struct{})
	go func() {
		_, _ = io.Copy(&buf, r)
		close(done)
	}()
	runErr := fn()
	_ = w.Close()
	os.Stdout = orig
	<-done
	_ = r.Close()
	return buf.String(), runErr
}

func TestStandaloneVerifyReceiptJSONOffline(t *testing.T) {
	t.Setenv("NEKTAR_ISOLATED_DAEMON", "1")
	authorDir := t.TempDir()

	// 1. Mint a grounded nektarr1.* receipt and export a standalone receipt.json file.
	ctx := context.Background()
	rt, err := openRuntime(ctx, "memory", authorDir, DefaultLocalPort)
	if err != nil {
		t.Fatalf("openRuntime: %v", err)
	}
	if _, err := rt.mem.Remember(ctx, memory.RememberInput{
		Shard:      "default",
		Text:       "Customer #4821 approved for $500 refund under policy v2.3",
		AutoAnchor: true,
	}); err != nil {
		rt.closeFn()
		t.Fatalf("Remember: %v", err)
	}
	ga, err := rt.mem.GroundedAnswer(ctx, memory.GroundedAnswerInput{
		Claims: []reasoning.Claim{{
			Text:  "Customer #4821 approved for $500 refund under policy v2.3",
			Cites: []reasoning.FragmentRef{{Shard: "default", Seq: 1}},
			Quotes: []reasoning.QuoteCite{{
				Quote: "Customer #4821 approved for $500 refund under policy v2.3",
				Shard: "default",
				Seq:   1,
			}},
		}},
	})
	if err != nil || ga == nil || ga.ReceiptToken == "" {
		rt.closeFn()
		t.Fatalf("GroundedAnswer: ga=%+v err=%v", ga, err)
	}
	bundle, err := rt.mem.ExportAuditBundle(ctx, ga.ReceiptToken, "", true)
	rt.closeFn()
	if err != nil {
		t.Fatalf("ExportAuditBundle: %v", err)
	}

	thirdPartyDir := t.TempDir()
	receiptPath := filepath.Join(thirdPartyDir, "customer-4821.receipt.json")
	rawBundle, err := json.MarshalIndent(bundle, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(receiptPath, rawBundle, 0o600); err != nil {
		t.Fatal(err)
	}

	// 2. Third party verifies `nektar verify customer-4821.receipt.json` with ZERO SQLite DB.
	blockingDataDir := filepath.Join(thirdPartyDir, "no-sqlite-here")
	if err := os.WriteFile(blockingDataDir, []byte("block"), 0o600); err != nil {
		t.Fatal(err)
	}
	verOut, err := captureCLIStdout(t, func() error {
		return cmdVerify([]string{"-data-dir", blockingDataDir, receiptPath})
	})
	if err != nil {
		t.Fatalf("standalone `nektar verify receipt.json` failed: %v\nout=%s", err, verOut)
	}
	if !strings.Contains(verOut, "VERIFIED") || !strings.Contains(verOut, "Customer #4821 approved for $500 refund") {
		t.Fatalf("unexpected human verify output:\n%s", verOut)
	}

	// 3. `--json` flag returns structured AuditBundleVerification JSON.
	jsonOut, err := captureCLIStdout(t, func() error {
		return cmdVerify([]string{"-data-dir", blockingDataDir, "--json", receiptPath})
	})
	if err != nil {
		t.Fatalf("standalone `nektar verify --json receipt.json` failed: %v", err)
	}
	var parsedVer memory.AuditBundleVerification
	if err := json.Unmarshal([]byte(jsonOut), &parsedVer); err != nil || !parsedVer.OK || parsedVer.CitationsVerified != 1 {
		t.Fatalf("unexpected --json verdict: err=%v ver=%+v raw=%s", err, parsedVer, jsonOut)
	}

	// 4. Tampering with the answer inside receipt.json MUST fail closed!
	tampered := *bundle
	tampered.Receipt.Answer = "Customer #4821 approved for $50,000 refund"
	tamperedPath := filepath.Join(thirdPartyDir, "tampered.receipt.json")
	badRaw, _ := json.MarshalIndent(tampered, "", "  ")
	_ = os.WriteFile(tamperedPath, badRaw, 0o600)
	if _, err := captureCLIStdout(t, func() error {
		return cmdVerify([]string{"-data-dir", blockingDataDir, tamperedPath})
	}); err == nil {
		t.Fatal("expected tampered receipt.json to fail closed with non-zero error")
	}
}
