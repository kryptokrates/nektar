package main

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/kryptokrates/nektar-core/bstack"
	"github.com/kryptokrates/nektar-core/chain"
	"github.com/kryptokrates/nektar-core/memengine"
	"github.com/kryptokrates/nektar-core/store"

	"github.com/kryptokrates/nektar-core/protocol"
)

func TestUnifiedVerify_HandlesPRMarkdownTrajectoryFaithfulnessAndWorkspaceAudit(t *testing.T) {
	tmp := t.TempDir()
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

	// 1. Build a signed PR Proof Markdown file WITH hash-chained `nektarTrajectoryV1` traces (`Edit` step 1 -> `VerifyPass` step 2)
	// and verify it directly through `nektar verify PR_BODY.md`!
	visibleTable := strings.Join([]string{
		"### Verified Agent Work — Fix Token Expiry",
		"",
		"| Signal | Verified Evidence |",
		"| :--- | :--- |",
		"| **Checks & Outcome** | `go test ./internal/auth/... (pass)` |",
		"| **Files & Sources** | `internal/auth/token.go` |",
		"| **Anti-Poisoning** | 0 failed dead-ends |",
		"| **Privacy & Seal** | 0 secrets exposed |",
	}, "\n")
	visHash := computeStandaloneVisiblePRHash(visibleTable)
	noteMD := "# Verified Agent Work — Fix Token Expiry\n\n" +
		"- **Quality Tier:** Practically Verified (Tests Passed)\n" +
		"- **Files Updated:** `internal/auth/token.go`\n" +
		"- **Verification:** `go test ./internal/auth/... (pass)`\n\n" +
		"<!-- nektar-pr-visible-sha256:" + visHash + " -->\n"

	if _, err := eng.Remember(ctx, memengine.RememberInput{
		Shard:  "proof-u1",
		Path:   "proof-card.md",
		Text:   noteMD,
		Public: true,
	}); err != nil {
		t.Fatal(err)
	}
	step1, _ := json.Marshal(standaloneTrajectoryStepMeta{NektarTrajectoryV1: true, Step: 1, Kind: "file_edit", Tool: "Edit", Target: "internal/auth/token.go"})
	step2, _ := json.Marshal(standaloneTrajectoryStepMeta{NektarTrajectoryV1: true, Step: 2, Kind: "verify_pass", Tool: "Bash", Target: "go test ./internal/auth/... (pass)"})
	_, _ = eng.AppendTrace(ctx, memengine.AppendTraceInput{Space: "proof-u1", SessionID: "s1", EventKind: protocol.TraceEventPostTool, ToolName: "Edit", Summary: string(step1), Public: true})
	_, _ = eng.AppendTrace(ctx, memengine.AppendTraceInput{Space: "proof-u1", SessionID: "s1", EventKind: protocol.TraceEventPostTool, ToolName: "Bash", Summary: string(step2), Public: true})

	_, _, zipBytes, err := eng.ExportCapsuleAuthorized(ctx, "proof-u1", "main", "", memengine.ShareableCapsulePrincipal(), true)
	if err != nil {
		t.Fatal(err)
	}
	zSum := sha256.Sum256(zipBytes)
	zipSHA := hex.EncodeToString(zSum[:])
	zipB64 := base64.RawURLEncoding.EncodeToString(zipBytes)

	prMD := fmt.Sprintf("Human PR prose\n\n%s\n%s\n\n<details>\n- **Archive SHA-256:** `%s`\n</details>\n<!-- nektar-proof-archive:%s -->\n%s\n",
		ghPRMarkerStart, visibleTable, zipSHA, zipB64, ghPRMarkerEnd)
	prFile := filepath.Join(tmp, "PR_BODY.md")
	if err := os.WriteFile(prFile, []byte(prMD), 0o600); err != nil {
		t.Fatal(err)
	}

	out := captureOutput(t, func() {
		if err := cmdVerify([]string{"-json", prFile}); err != nil {
			t.Fatalf("cmdVerify on PR_BODY.md failed: %v", err)
		}
	})
	if !strings.Contains(out, `"verdict": "green"`) {
		t.Fatalf("expected green verdict from `nektar verify PR_BODY.md`, got:\n%s", out)
	}

	// 2. Chronological Faithfulness Violation (`verify_pass` at step 1 -> `file_edit` at step 2 with no re-test)
	// MUST be rejected fail-closed even when properly signed!
	if _, err := eng.Remember(ctx, memengine.RememberInput{
		Shard:  "proof-bad-order",
		Path:   "proof-card.md",
		Text:   noteMD,
		Public: true,
	}); err != nil {
		t.Fatal(err)
	}
	bad1, _ := json.Marshal(standaloneTrajectoryStepMeta{NektarTrajectoryV1: true, Step: 1, Kind: "verify_pass", Tool: "Bash", Target: "go test ./internal/auth/... (pass)"})
	bad2, _ := json.Marshal(standaloneTrajectoryStepMeta{NektarTrajectoryV1: true, Step: 2, Kind: "file_edit", Tool: "Edit", Target: "internal/auth/token.go"})
	_, _ = eng.AppendTrace(ctx, memengine.AppendTraceInput{Space: "proof-bad-order", SessionID: "s2", EventKind: protocol.TraceEventPostTool, ToolName: "Bash", Summary: string(bad1), Public: true})
	_, _ = eng.AppendTrace(ctx, memengine.AppendTraceInput{Space: "proof-bad-order", SessionID: "s2", EventKind: protocol.TraceEventPostTool, ToolName: "Edit", Summary: string(bad2), Public: true})
	_, _, badZip, err := eng.ExportCapsuleAuthorized(ctx, "proof-bad-order", "main", "", memengine.ShareableCapsulePrincipal(), true)
	if err != nil {
		t.Fatal(err)
	}
	badZipPath := filepath.Join(tmp, "post-test-edit.zip")
	_ = os.WriteFile(badZipPath, badZip, 0o600)
	if err := cmdVerify([]string{"-offline-structural", badZipPath}); err == nil {
		t.Fatalf("expected `nektar verify` to reject signed archive where file_edit occurred AFTER last verify_pass")
	}

	// 3. Plain `.md` file without receipts passes cleanly instead of failing as a bogus Rules shard name.
	plainMD := filepath.Join(tmp, "NOTES.md")
	_ = os.WriteFile(plainMD, []byte("# Design Notes\n\nPlain Markdown without tokens.\n"), 0o600)
	_ = captureOutput(t, func() {
		if err := cmdVerify([]string{"-json", plainMD}); err != nil {
			t.Fatalf("cmdVerify on plain NOTES.md failed: %v", err)
		}
	})

	// 4. Bare `nektar verify` (zero positional args, `NEKTAR_MEMORY` unset) runs the 4-pillar Workspace & Safety Audit!
	t.Setenv("NEKTAR_MEMORY", "")
	wsOut := captureOutput(t, func() {
		if err := cmdVerify([]string{"-json", "-network", "memory", "-cwd", tmp}); err != nil {
			t.Fatalf("bare cmdVerify workspace audit failed: %v", err)
		}
	})
	if !strings.Contains(wsOut, `"kind": "workspace_audit"`) || !strings.Contains(wsOut, `"soul_baseline"`) {
		t.Fatalf("expected workspace_audit JSON with soul_baseline self-tests, got:\n%s", wsOut)
	}
}
