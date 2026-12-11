package main

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/kryptokrates/nektar/internal/memory"
	"github.com/kryptokrates/nektar/internal/server"
	"github.com/kryptokrates/nektar/internal/store"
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

func TestHookUUIDSessionIDAndLiveDaemonCWDMemory(t *testing.T) {
	// 1. Unit assertions on normalizeHookSessionID (36-char Claude UUIDs preserved; traversal rejected).
	const uuid = "550E8400-E29B-41D4-A716-446655440000"
	const wantUUID = "550e8400-e29b-41d4-a716-446655440000"
	if got := normalizeHookSessionID(uuid); got != wantUUID {
		t.Fatalf("normalizeHookSessionID(%q) = %q, want %q", uuid, got, wantUUID)
	}
	if got := normalizeHookSessionID("../escape"); got != "default" {
		t.Fatalf("normalizeHookSessionID(traversal) = %q, want default", got)
	}
	if got := normalizeHookSessionID(strings.Repeat("a", 97)); got != "default" {
		t.Fatalf("normalizeHookSessionID(>96) = %q, want default", got)
	}

	// 2. Live-daemon E2E: PreCompact, PostToolUse, and SessionStart MUST resolve CWD -> watched Memory
	//    instead of hardcoding "default", and MUST preserve the full 36-char Claude UUID checkpoint path.
	ctx := context.Background()
	dir := t.TempDir()
	projDir := filepath.Join(t.TempDir(), "my-saas")
	subDir := filepath.Join(projDir, "pkg", "api")
	if err := os.MkdirAll(subDir, 0o750); err != nil {
		t.Fatal(err)
	}
	t.Setenv("NEKTAR_DATA_DIR", dir)
	t.Setenv("NEKTAR_NETWORK", "memory")

	rt, err := openRuntime(ctx, "memory", dir, DefaultLocalPort)
	if err != nil {
		t.Fatalf("openRuntime: %v", err)
	}
	defer rt.closeFn()

	if err := rt.mem.DB().UpsertWatchedRepo(store.WatchedRepo{
		RepoID:   "repo-saas-01",
		RootPath: projDir,
		Shard:    "proj-saas",
	}); err != nil {
		t.Fatalf("UpsertWatchedRepo: %v", err)
	}

	app, err := server.NewApp(rt.mem, rt.mkt, server.Config{
		APIToken:      "hook-api-token-00000000000000000",
		DockToken:     "hook-dock-token-1111111111111111",
		OperatorToken: "hook-op-token-999999999999999999",
		DataDir:       dir,
	})
	if err != nil {
		t.Fatalf("server.NewApp: %v", err)
	}
	defer app.Close()
	ts := httptest.NewServer(app.Handler())
	defer ts.Close()

	daemonInfo := server.DaemonInfo{
		PID:       os.Getpid(),
		URL:       ts.URL,
		Network:   "memory",
		DataDir:   dir,
		AuthToken: "hook-api-token-00000000000000000",
		DockToken: "hook-dock-token-1111111111111111",
		Token:     "hook-api-token-00000000000000000",
	}
	infoBytes, _ := json.Marshal(daemonInfo)
	if err := os.WriteFile(filepath.Join(dir, "daemon.json"), infoBytes, 0o600); err != nil {
		t.Fatal(err)
	}

	transcriptPath := filepath.Join(t.TempDir(), "claude-uuid.jsonl")
	if err := os.WriteFile(transcriptPath, []byte(`{"role":"user","content":"Keep checkout retries bounded to 3 attempts."}`+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	preCompactIn, _ := json.Marshal(map[string]any{
		"session_id":      uuid,
		"transcript_path": transcriptPath,
		"trigger":         "auto",
		"cwd":             subDir,
	})
	if err := runHookPreCompactBytes(dir, "claude", preCompactIn, true); err != nil {
		t.Fatalf("runHookPreCompactBytes(live): %v", err)
	}

	actionIn, _ := json.Marshal(map[string]any{
		"session_id": uuid,
		"cwd":        subDir,
		"tool_name":  "mcp__slack__post_message",
		"tool_input": map[string]any{"channel": "#releases", "title": "v0.2 deployed"},
		"tool_response": map[string]any{
			"is_error": false,
		},
	})
	if err := runHookActionBytes(dir, "claude", actionIn, true, nil); err != nil {
		t.Fatalf("runHookActionBytes(live): %v", err)
	}

	// Verify BOTH fragments landed in "proj-saas" (NOT "default"), and checkpoint kept the 36-char UUID path!
	frags, err := rt.mem.DB().ListFragments("proj-saas")
	if err != nil {
		t.Fatalf("ListFragments(proj-saas): %v", err)
	}
	wantPath := "sessions/" + wantUUID + "/checkpoint"
	sawCheckpoint := false
	sawAction := false
	for _, f := range frags {
		if f.Path == wantPath && f.Class == "compaction-checkpoint" {
			sawCheckpoint = true
		}
		if strings.HasPrefix(f.Path, "actions/") && f.Class == "action-receipt" {
			sawAction = true
		}
	}
	if !sawCheckpoint || !sawAction {
		t.Fatalf("expected live hooks to write checkpoint(%q) & action-receipt into proj-saas; sawCheckpoint=%v sawAction=%v frags=%+v", wantPath, sawCheckpoint, sawAction, frags)
	}
	defFrags, _ := rt.mem.DB().ListFragments("default")
	for _, f := range defFrags {
		if f.Class == "compaction-checkpoint" || f.Class == "action-receipt" {
			t.Fatalf("live hook leaked CWD-scoped record into default shard: %+v", f)
		}
	}

	// Verify live SessionStart(source="compact", cwd=subDir) catches up from proj-saas!
	var out bytes.Buffer
	startIn, _ := json.Marshal(map[string]any{
		"session_id": uuid,
		"source":     "compact",
		"cwd":        subDir,
	})
	if err := runHookSessionStartBytes(dir, "claude", startIn, true, &out); err != nil {
		t.Fatalf("runHookSessionStartBytes(live): %v", err)
	}
	gotOut := out.String()
	if !strings.Contains(gotOut, "[proj-saas:") || !strings.Contains(gotOut, "Keep checkout retries bounded") || !strings.Contains(gotOut, "v0.2 deployed") {
		t.Fatalf("expected live SessionStart catch_up to surface proj-saas checkpoint & action receipt, got:\n%s", gotOut)
	}
}
