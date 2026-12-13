package importer

import (
	"archive/zip"
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/kryptokrates/nektar/internal/bstack"
	"github.com/kryptokrates/nektar/internal/chain"
	"github.com/kryptokrates/nektar/internal/memory"
	"github.com/kryptokrates/nektar/internal/policy"
	"github.com/kryptokrates/nektar/internal/store"
)

func newTestImportMemory(t *testing.T) *memory.Service {
	t.Helper()
	ctx := context.Background()
	db, err := store.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	port, err := chain.Open(ctx, chain.Config{Network: "memory", DataDir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = port.Close() })
	mem, err := memory.New(db, port, bstack.NewGroupRegistry(), bstack.NewMemoryObjectStore(), memory.Config{})
	if err != nil {
		t.Fatal(err)
	}
	return mem
}

func buildInMemoryZIP(t *testing.T, files map[string]string) *zip.Reader {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for name, body := range files {
		w, err := zw.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := w.Write([]byte(body)); err != nil {
			t.Fatal(err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	raw := buf.Bytes()
	zr, err := zip.NewReader(bytes.NewReader(raw), int64(len(raw)))
	if err != nil {
		t.Fatal(err)
	}
	return zr
}

func TestScanLocalAgentConfigsMonorepoScopesLocksAndIdempotentDedup(t *testing.T) {
	mem := newTestImportMemory(t)
	ctx := context.Background()

	homeDir := t.TempDir()
	wsDir := filepath.Join(t.TempDir(), "titan-monorepo")

	mustWrite := func(p, body string) {
		if err := os.MkdirAll(filepath.Dir(p), 0o750); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	mustWrite(filepath.Join(homeDir, ".claude", "CLAUDE.md"), "# Coding Preferences\nAlways use table-driven Go tests.\n")
	mustWrite(filepath.Join(homeDir, ".claude", "rules", "style.md"), "## Formatting\nPrefer zero-CGO pure Go packages.\n")
	mustWrite(filepath.Join(homeDir, ".claude", "projects", "-Users-dev-apollo-api", "memory", "MEMORY.md"),
		"# Architecture\nApollo uses bcommon/cbor deterministic transitions.\n")

	mustWrite(filepath.Join(wsDir, "AGENTS.md"), "# Build\nRun `go vet ./...` before committing.\n\n## Secrets\n> [!LOCK]\nInternal staging endpoint is https://staging-internal.titan.local\n")
	mustWrite(filepath.Join(wsDir, "CLAUDE.local.md"), "Local developer override: use port 19420 for scratch runs.\n")
	mustWrite(filepath.Join(wsDir, "services", "billing", "AGENTS.md"), "# Billing Rules\nAll ledger amounts use integer cents.\n")
	mustWrite(filepath.Join(wsDir, ".cursor", "rules", "api.mdc"), "---\ndescription: API conventions\nglobs: internal/api/*.go\n---\nValidate request bodies with strict size limits.\n")

	notes, sources, err := ScanLocalAgentConfigs(ScanOptions{HomeDir: homeDir, WorkspaceDir: wsDir})
	if err != nil {
		t.Fatalf("ScanLocalAgentConfigs: %v", err)
	}
	if len(notes) < 7 || len(sources) < 7 {
		t.Fatalf("expected >=7 notes and sources, got notes=%d sources=%v", len(notes), sources)
	}

	hasBillingScope := false
	lockedCount := 0
	for _, n := range notes {
		if strings.Contains(n.Text, "[scope:services/billing]") {
			hasBillingScope = true
		}
		if n.Locked && n.Level >= memory.LockedNoteLevel {
			lockedCount++
		}
	}
	if !hasBillingScope {
		t.Fatalf("expected nested monorepo AGENTS.md to receive [scope:services/billing], got %+v", notes)
	}
	if lockedCount < 2 {
		t.Fatalf("expected CLAUDE.local.md and [!LOCK] section to route to Locked L80, got lockedCount=%d", lockedCount)
	}

	// 1. Dry-run commits 0 notes.
	dryRep, err := CommitCandidates(ctx, mem, FormatScan, notes, sources, true)
	if err != nil || !dryRep.DryRun || dryRep.ImportedCount == 0 {
		t.Fatalf("unexpected dry-run report: %+v err=%v", dryRep, err)
	}
	recalledDry, _ := mem.Recall(ctx, memory.RecallInput{
		Memory:               memory.PersonalSpace,
		Principal:            policy.Principal{Type: "User", ID: "owner", Level: 100},
		AllowUnanchoredDraft: true,
		Limit:                50,
	})
	if len(recalledDry) != 0 {
		t.Fatalf("dry-run must not persist notes, found %d", len(recalledDry))
	}

	// 2. Real commit imports all unique candidates.
	rep1, err := CommitCandidates(ctx, mem, FormatScan, notes, sources, false)
	if err != nil || rep1.ImportedCount != dryRep.ImportedCount {
		t.Fatalf("CommitCandidates run 1 mismatch: %+v vs dry %+v (err=%v)", rep1, dryRep, err)
	}

	// 3. Repeat run MUST be 100% idempotent (0 new commits)!
	rep2, err := CommitCandidates(ctx, mem, FormatScan, notes, sources, false)
	if err != nil {
		t.Fatalf("CommitCandidates run 2: %v", err)
	}
	if rep2.ImportedCount != 0 || rep2.SkippedDedupCount != rep1.ImportedCount {
		t.Fatalf("expected repeat import to commit 0 duplicates, got imported=%d skipped=%d", rep2.ImportedCount, rep2.SkippedDedupCount)
	}
}

func TestClaudeZIPSelectiveFastReadAndZIPSlipDefense(t *testing.T) {
	zr := buildInMemoryZIP(t, map[string]string{
		"memories.json":      `[{"conversations_memory":"- Prefer concise Go error wrapping\n- Never use CGO in core binaries"}]`,
		"projects.json":      `[{"name":"Mercury Sync","prompt_template":"# Protocol\nUse LightBSV blogs + bstore CHIRP.","docs":[{"file_name":"spec.md","content":"# Auth\nRequire mutual BRC-104 handshakes."}]}]`,
		"conversations.json": `[{"name":"chat","chat_messages":[{"sender":"human","text":"Remember: CHAT_SKIPPED_BY_DEFAULT"}]}]`,
	})
	fmtKind, err := SniffZIPFormat(zr)
	if err != nil || fmtKind != FormatClaudeZIP {
		t.Fatalf("expected FormatClaudeZIP, got %q err=%v", fmtKind, err)
	}
	notes, _, err := ParseClaudeZIP(zr, false)
	if err != nil || len(notes) < 4 {
		t.Fatalf("ParseClaudeZIP(includeChats=false) failed: count=%d err=%v", len(notes), err)
	}
	for _, n := range notes {
		if strings.Contains(n.Text, "CHAT_SKIPPED_BY_DEFAULT") {
			t.Fatal("conversations.json must be skipped unless --include-chats is set")
		}
	}
	withChats, _, err := ParseClaudeZIP(zr, true)
	if err != nil || len(withChats) <= len(notes) {
		t.Fatalf("expected includeChats=true to extract human chat directive, got %d vs %d (err=%v)", len(withChats), len(notes), err)
	}

	slipZR := buildInMemoryZIP(t, map[string]string{
		"../../etc/memories.json": `[]`,
	})
	if _, err := SniffZIPFormat(slipZR); err == nil {
		t.Fatal("expected ZIP-slip traversal path to fail closed")
	}
}

func TestChatGPTShardedZIPReconstructsActiveCurrentNodeBranchOnly(t *testing.T) {
	secretTok := "sk-proj-" + strings.Repeat("K4m5N6p7", 6)
	shard0 := `[{
		"title": "Architecture Session",
		"current_node": "node-b2",
		"mapping": {
			"root": {"id": "root", "parent": "", "message": {
				"author": {"role": "system"},
				"content": {"content_type": "user_editable_context", "user_profile": "Principal distributed systems engineer", "user_instructions": "Always cite primary specs"}
			}},
			"node-a1": {"id": "node-a1", "parent": "root", "message": {
				"author": {"role": "user"},
				"content": {"content_type": "text", "parts": ["Remember: ABANDONED_REGENERATED_BRANCH_DO_NOT_IMPORT"]}
			}},
			"node-b1": {"id": "node-b1", "parent": "root", "message": {
				"author": {"role": "user"},
				"content": {"content_type": "text", "parts": ["Remember: always verify SPV block headers with dual witnesses"]}
			}},
			"node-b2": {"id": "node-b2", "parent": "node-b1", "message": {
				"author": {"role": "assistant"},
				"recipient": "bio",
				"content": {"content_type": "text", "parts": ["User rotation token is ` + secretTok + `"]}
			}}
		}
	}]`
	shard1 := `[{
		"title": "Shard 2",
		"current_node": "n1",
		"mapping": {
			"n1": {"id": "n1", "parent": "", "message": {
				"author": {"role": "user"},
				"content": {"content_type": "text", "parts": ["DECISION: split multi-device sync into v0.2.1 fast-follow"]}
			}}
		}
	}]`
	zr := buildInMemoryZIP(t, map[string]string{
		"conversations-000.json": shard0,
		"conversations-001.json": shard1,
	})
	fmtKind, err := SniffZIPFormat(zr)
	if err != nil || fmtKind != FormatChatGPTZIP {
		t.Fatalf("expected FormatChatGPTZIP, got %q err=%v", fmtKind, err)
	}
	notes, srcs, err := ParseChatGPTZIP(zr)
	if err != nil || len(srcs) != 2 {
		t.Fatalf("ParseChatGPTZIP failed: srcs=%v err=%v", srcs, err)
	}

	foundActive := false
	foundShard2 := false
	foundLockedSecret := false
	for _, n := range notes {
		if strings.Contains(n.Text, "ABANDONED_REGENERATED_BRANCH") {
			t.Fatalf("abandoned non-current_node branch leaked into import: %+v", n)
		}
		if strings.Contains(n.Text, "verify SPV block headers") {
			foundActive = true
		}
		if strings.Contains(n.Text, "v0.2.1 fast-follow") {
			foundShard2 = true
		}
		if strings.Contains(n.Text, secretTok) {
			if !n.Locked || n.Level < memory.LockedNoteLevel {
				t.Fatalf("secret bio note must auto-upgrade to Locked L80: %+v", n)
			}
			foundLockedSecret = true
		}
	}
	if !foundActive || !foundShard2 || !foundLockedSecret {
		t.Fatalf("missing expected ChatGPT extracted notes (active=%v shard2=%v secretLocked=%v): %+v",
			foundActive, foundShard2, foundLockedSecret, notes)
	}
}
