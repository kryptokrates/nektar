package main

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/kryptokrates/nektar/internal/memory"
	"github.com/kryptokrates/nektar/internal/server"
)

func TestHookPreCompactActionReceiptAndPostCompactionSessionStart(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	t.Setenv("NEKTAR_DATA_DIR", dir)
	t.Setenv("NEKTAR_NETWORK", "main")

	// 1. Seed runtime with one Only Me (L80) note and unlock Only Me ONLY for devin (claude stays L25).
	rt, err := openRuntime(ctx, "main", dir, DefaultLocalPort)
	if err != nil {
		t.Fatalf("openRuntime: %v", err)
	}
	if _, err := rt.mem.Remember(ctx, memory.RememberInput{
		Shard: "default",
		Text:  "Confidential Only Me treasury floor is 99000000 satoshis.",
		Level: 80,
	}); err != nil {
		rt.closeFn()
		t.Fatal(err)
	}
	if err := rt.mem.DB().SetJSON("dock_vault_access_v1", server.DockVaultAccess{
		AllowAll: false,
		Clients:  map[string]bool{"devin": true},
	}); err != nil {
		rt.closeFn()
		t.Fatal(err)
	}
	rt.closeFn()

	// 2. Test PostToolUse action hook:
	//    (a) Read-only MCP tool MUST be ignored (no action-receipt created).
	readOnlyHook := `{"session_id":"sess-c1","tool_name":"mcp__github__get_issue","tool_input":{"id":42},"tool_response":{"is_error":false}}`
	if err := runHookActionBytes(dir, "codex", []byte(readOnlyHook), false, nil); err != nil {
		t.Fatalf("runHookActionBytes(readOnly): %v", err)
	}
	//    (b) Mutating side-effect MCP tool MUST create a scrubbed action-receipt!
	sendHook := `{"session_id":"sess-c1","tool_name":"mcp__mail__send_message","tool_input":{"to":"billing@acme.com","subject":"Release #42 shipped","body":"secret body ignored"},"tool_response":{"is_error":false}}`
	if err := runHookActionBytes(dir, "codex", []byte(sendHook), false, nil); err != nil {
		t.Fatalf("runHookActionBytes(send): %v", err)
	}

	// 3. Test PreCompact hook with a synthetic JSONL transcript containing BOTH a secret API key
	//    (which MUST be redacted!) and a real user constraint (which MUST be preserved!).
	transcriptPath := filepath.Join(t.TempDir(), "claude-transcript.jsonl")
	lines := []string{
		`{"role":"user","content":"Never deploy on Fridays and keep BRC-104 mutual auth enabled."}`,
		`{"role":"user","content":"My leaked token is ghp_1234567890abcdefghijklmnopqrstuvwxyz1234 do not keep it"}`,
		`{"role":"assistant","content":[{"type":"tool_use","name":"mcp__mail__send_message"},{"type":"tool_use","name":"mcp__nektar__recall"}]}`,
	}
	if err := os.WriteFile(transcriptPath, []byte(strings.Join(lines, "\n")+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	preCompactIn, _ := json.Marshal(map[string]any{
		"session_id":      "sess-c1",
		"transcript_path": transcriptPath,
		"trigger":         "auto",
	})
	if err := runHookPreCompactBytes(dir, "claude", preCompactIn, false); err != nil {
		t.Fatalf("runHookPreCompactBytes: %v", err)
	}

	// 4. Test SessionStart(source="compact") for locked L25 Claude:
	//    - MUST emit authoritative post-compaction catch_up bullets with ACTION COMPLETED + PRE-COMPACT CHECKPOINT
	//    - MUST scrub raw email PII and MUST NOT leak ghp_ secret OR Only Me 99000000 satoshis!
	var compactOut bytes.Buffer
	sessionStartIn := `{"session_id":"sess-c1","source":"compact"}`
	if err := runHookSessionStartBytes(dir, "claude", []byte(sessionStartIn), false, &compactOut); err != nil {
		t.Fatalf("runHookSessionStartBytes: %v", err)
	}
	txt := compactOut.String()
	t.Logf("Post-compaction SessionStart stdout:\n%s", txt)

	if !strings.Contains(txt, "catch_up after compaction") {
		t.Fatalf("expected post-compaction header, got:\n%s", txt)
	}
	if !strings.Contains(txt, "ACTION COMPLETED") || !strings.Contains(txt, "Release #42 shipped") {
		t.Fatalf("expected send_message action receipt in post-compaction catch_up, got:\n%s", txt)
	}
	if !strings.Contains(txt, "PRE-COMPACT CHECKPOINT") || !strings.Contains(txt, "Never deploy on Fridays") {
		t.Fatalf("expected pre-compact checkpoint constraint in catch_up, got:\n%s", txt)
	}
	if strings.Contains(txt, "ghp_1234567890") {
		t.Fatalf("SECURITY BREACH: leaked ghp_ token in pre-compact checkpoint:\n%s", txt)
	}
	if strings.Contains(txt, "billing@acme.com") {
		t.Fatalf("PII LEAK: raw email was not scrubbed from action receipt:\n%s", txt)
	}
	if strings.Contains(txt, "99000000") {
		t.Fatalf("SECURITY BREACH: locked L25 Claude received Only Me L80 note in SessionStart:\n%s", txt)
	}
	if strings.Contains(txt, "get_issue") {
		t.Fatalf("unexpected read-only tool logged as action receipt:\n%s", txt)
	}
}
