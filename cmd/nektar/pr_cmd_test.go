package main

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/kryptokrates/nektar-core/bstack"
	"github.com/kryptokrates/nektar-core/chain"
	"github.com/kryptokrates/nektar-core/memengine"
	"github.com/kryptokrates/nektar-core/store"
)

func TestPRInitCIAndStandaloneOfflinePRProofVerification(t *testing.T) {
	tmp := t.TempDir()

	// 1. `nektar pr init-ci` writes a valid GitHub Actions workflow (default mixed mode + --strict overwrite).
	wfPath := filepath.Join(tmp, ".github", "workflows", "nektar-proof.yml")
	_ = captureOutput(t, func() {
		if err := cmdPR([]string{"init-ci", "-out", wfPath}); err != nil {
			t.Fatalf("cmdPR init-ci failed: %v", err)
		}
	})
	wfRaw, err := os.ReadFile(wfPath)
	if err != nil {
		t.Fatalf("read generated workflow: %v", err)
	}
	if !strings.Contains(string(wfRaw), "nektar pr verify --allow-missing -") {
		t.Fatalf("expected default workflow to use --allow-missing, got:\n%s", string(wfRaw))
	}
	// Re-running without -force fails safely; with -strict -force switches to required mode.
	if err := cmdPR([]string{"init-ci", "-out", wfPath}); err == nil {
		t.Fatalf("expected init-ci without -force to refuse overwriting existing workflow")
	}
	_ = captureOutput(t, func() {
		if err := cmdPR([]string{"init-ci", "-strict", "-force", "-out", wfPath}); err != nil {
			t.Fatalf("cmdPR init-ci -strict -force failed: %v", err)
		}
	})
	wfStrict, _ := os.ReadFile(wfPath)
	if strings.Contains(string(wfStrict), "--allow-missing") || !strings.Contains(string(wfStrict), "nektar pr verify -") {
		t.Fatalf("expected strict workflow to require proofs without --allow-missing, got:\n%s", string(wfStrict))
	}

	// 2. Human-only PR body without proof block passes under --allow-missing and fails in strict mode.
	humanOnlyPath := filepath.Join(tmp, "human-pr.md")
	if err := os.WriteFile(humanOnlyPath, []byte("## Human PR\n\nMinor typo fix in README.\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	_ = captureOutput(t, func() {
		if err := cmdPR([]string{"verify", "-allow-missing", humanOnlyPath}); err != nil {
			t.Fatalf("expected --allow-missing to pass human-only PR, got: %v", err)
		}
	})
	if err := cmdPR([]string{"verify", humanOnlyPath}); err == nil {
		t.Fatalf("expected strict `nektar pr verify` to fail when PR has no proof block")
	}

	// 3. Mint a real secp256k1-signed Space archive binding a 4-row PR table, verify offline, and test tamper rejection!
	ctx := context.Background()
	db, err := store.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	port, err := chain.Open(ctx, chain.Config{Network: "memory", DataDir: filepath.Join(tmp, "chain")})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = port.Close() }()
	eng, err := memengine.New(db, port, bstack.NewGroupRegistry(), bstack.NewMemoryObjectStore(), memengine.Config{})
	if err != nil {
		t.Fatal(err)
	}

	visibleTable := strings.Join([]string{
		"### Verified Agent Work — Webhook Deduplication",
		"",
		"| Signal | Verified Evidence |",
		"| :--- | :--- |",
		"| **Checks & Outcome** | `go test ./internal/payments/... (pass)` |",
		"| **Files & Sources** | `internal/payments/webhook.go` |",
		"| **Anti-Poisoning** | 1 failed dead-end(s) isolated from memory |",
		"| **Privacy & Seal** | 0 secrets exposed (1 scrubbed · 0 `[!LOCK]` kept local) |",
	}, "\n")
	visHash := computeStandaloneVisiblePRHash(visibleTable)
	noteMD := "# Verified Agent Work — Webhook Deduplication\n\n<!-- nektar-pr-visible-sha256:" + visHash + " -->\n"
	if _, err := eng.Remember(ctx, memengine.RememberInput{
		Shard:  "proof-pr42",
		Path:   "proof-card.md",
		Text:   noteMD,
		Public: true,
	}); err != nil {
		t.Fatal(err)
	}
	_, _, zipBytes, err := eng.ExportCapsuleAuthorized(ctx, "proof-pr42", "main", "", memengine.ShareableCapsulePrincipal(), true)
	if err != nil {
		t.Fatal(err)
	}
	zSum := sha256.Sum256(zipBytes)
	zipSHA := hex.EncodeToString(zSum[:])
	zipB64URL := base64.RawURLEncoding.EncodeToString(zipBytes)

	prBody := fmt.Sprintf(`## Summary

Deduplicates Stripe webhook deliveries in HandleWebhook.

---

%s
%s

<details>
<summary>Verify this agent work proof offline (0 cloud accounts)</summary>

- **Verify PR proof:** `+"`nektar pr verify`"+`
- **Archive SHA-256:** `+"`%s`"+`
</details>
<!-- nektar-proof-archive:%s -->
%s
`, ghPRMarkerStart, visibleTable, zipSHA, zipB64URL, ghPRMarkerEnd)

	validPRFile := filepath.Join(tmp, "valid-pr.md")
	if err := os.WriteFile(validPRFile, []byte(prBody), 0o600); err != nil {
		t.Fatal(err)
	}

	verOut := captureOutput(t, func() {
		if err := cmdPR([]string{"verify", validPRFile}); err != nil {
			t.Fatalf("expected valid PR proof to verify offline via `nektar pr verify`, got: %v", err)
		}
	})
	if !strings.Contains(verOut, "verdict=green") {
		t.Fatalf("expected green verdict output, got:\n%s", verOut)
	}

	// Tamper 1 character in the visible PR table -> MUST fail closed!
	tamperedTableFile := filepath.Join(tmp, "tampered-table-pr.md")
	if err := os.WriteFile(tamperedTableFile, []byte(strings.Replace(prBody, "1 failed dead-end", "0 failed dead-end", 1)), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := cmdPR([]string{"verify", tamperedTableFile}); err == nil || !strings.Contains(err.Error(), "tampered") {
		t.Fatalf("expected visible PR table tamper to fail closed, got: %v", err)
	}

	// Tamper 1 character in the embedded base64url archive -> MUST fail closed!
	tamperedZipFile := filepath.Join(tmp, "tampered-zip-pr.md")
	mut := []byte(prBody)
	idx := strings.Index(prBody, "<!-- nektar-proof-archive:") + len("<!-- nektar-proof-archive:") + 10
	if mut[idx] == 'A' {
		mut[idx] = 'B'
	} else {
		mut[idx] = 'A'
	}
	if err := os.WriteFile(tamperedZipFile, mut, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := cmdPR([]string{"verify", tamperedZipFile}); err == nil {
		t.Fatalf("expected 1-char archive tamper to fail closed")
	}
}
