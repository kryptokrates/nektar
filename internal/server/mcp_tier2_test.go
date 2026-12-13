package server

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/kryptokrates/nektar/internal/extract"
	"github.com/kryptokrates/nektar/internal/memory"
)

func TestTier2MCPDynamicInstructionsHookDeduplicationAndListChanged(t *testing.T) {
	tb := newMECETestToolbox(t, "memory")
	ctx := context.Background()

	if _, err := tb.mem.Remember(ctx, memory.RememberInput{
		Shard: memory.PersonalSpace,
		Text:  "Always write concise idiomatic Go with zero CGO dependencies",
		Level: memory.DefaultPrivateNoteLevel,
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := tb.mem.Remember(ctx, memory.RememberInput{
		Shard: memory.PersonalSpace,
		Text:  "LOCKED_PERSONAL_PASSPHRASE_DO_NOT_PRESEED",
		Level: memory.LockedNoteLevel,
	}); err != nil {
		t.Fatal(err)
	}

	// 1. Hook-wired Tier-1 clients (Claude Code, Cursor, Codex, Gemini) get a 1-line tool hint — zero double token burn!
	hookedInst := BuildDynamicMCPInstructions(tb, "claude")
	if strings.Contains(hookedInst, "Always write concise idiomatic Go") {
		t.Fatalf("expected hooked client (claude) NOT to duplicate pre-seeded personal notes in InitializeResult.Instructions:\n%s", hookedInst)
	}
	if !strings.Contains(hookedInst, "recall") {
		t.Fatalf("expected hooked client 1-line hint to mention recall:\n%s", hookedInst)
	}

	// 2. MCP-only Tier-2 clients (Claude Desktop, Windsurf, Zed, Cline) get bounded <=1.5KB personal preferences, never Locked L80!
	mcpOnlyInst := BuildDynamicMCPInstructions(tb, "claude-desktop")
	if !strings.Contains(mcpOnlyInst, "Always write concise idiomatic Go") {
		t.Fatalf("expected MCP-only client (claude-desktop) to receive pre-seeded personal preference:\n%s", mcpOnlyInst)
	}
	if strings.Contains(mcpOnlyInst, "LOCKED_PERSONAL_PASSPHRASE") {
		t.Fatalf("Locked L80 personal note leaked into Tier-2 MCP InitializeResult.Instructions:\n%s", mcpOnlyInst)
	}
	if len(mcpOnlyInst) > MaxMCPHandshakeInstructionsBytes {
		t.Fatalf("Tier-2 MCP instructions exceeded %dB cap: %dB", MaxMCPHandshakeInstructionsBytes, len(mcpOnlyInst))
	}

	// 3. Live MCP client session receives `notifications/tools/list_changed` when DockGrant is updated/paused!
	app, err := NewApp(tb.mem, tb.mkt, Config{
		OperatorToken: "op-secret-token",
		DockToken:     "dock-root-token",
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(app.Close)

	mcpReq := httptest.NewRequest(http.MethodPost, "/mcp", nil)
	mcpReq.Header.Set("X-Nektar-Client", "claude-desktop")
	srv := app.MCPForRequest(mcpReq)
	tSrv, tCli := mcp.NewInMemoryTransports()
	srvSess, err := srv.Connect(ctx, tSrv, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = srvSess.Close() }()

	var listChangedCount atomic.Int32
	cli := mcp.NewClient(&mcp.Implementation{Name: "claude-desktop", Version: "1.0.0"}, &mcp.ClientOptions{
		ToolListChangedHandler: func(_ context.Context, _ *mcp.ToolListChangedRequest) {
			listChangedCount.Add(1)
		},
	})
	cliSess, err := cli.Connect(ctx, tCli, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = cliSess.Close() }()

	if initRes := cliSess.InitializeResult(); initRes == nil || !strings.Contains(initRes.Instructions, "Always write concise idiomatic Go") {
		t.Fatalf("expected live InitializeResult.Instructions to contain personal preference, got %+v", initRes)
	}

	// Update DockGrant via HTTP -> triggers NotifyMCPToolsListChanged()!
	pauseBody := `{"client":"claude-desktop","paused":true,"guardSecrets":true}`
	req := httptest.NewRequest(http.MethodPost, "/v1/dock/grants", strings.NewReader(pauseBody))
	req.Header.Set("Authorization", "Bearer op-secret-token")
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	app.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("POST /v1/dock/grants failed (%d): %s", rec.Code, rec.Body.String())
	}

	deadline := time.Now().Add(2 * time.Second)
	for listChangedCount.Load() == 0 && time.Now().Before(deadline) {
		time.Sleep(15 * time.Millisecond)
	}
	if listChangedCount.Load() == 0 {
		t.Fatalf("expected live MCP client session to receive notifications/tools/list_changed on DockGrant update")
	}
	pausedInst := BuildDynamicMCPInstructions(app.toolbox, "claude-desktop")
	if strings.Contains(pausedInst, "Always write concise idiomatic Go") {
		t.Fatalf("paused client must not receive personal preferences in instructions:\n%s", pausedInst)
	}
}

func TestAutoCaptureAnd5MinuteUndoHTTPFlow(t *testing.T) {
	tb := newMECETestToolbox(t, "memory")
	app, err := NewApp(tb.mem, tb.mkt, Config{
		OperatorToken: "op-secret-token",
		DockToken:     "dock-root-token",
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(app.Close)

	payload, _ := json.Marshal(map[string]any{
		"clientId":  "claude",
		"sessionId": "sess-undo-http",
		"directives": []extract.ExtractedDirective{{
			Text:  "Always run go mod tidy before cutting a release",
			Space: memory.PersonalSpace,
			Class: "preference",
			Level: memory.DefaultPrivateNoteLevel,
		}},
	})
	req := httptest.NewRequest(http.MethodPost, "/v1/notes/autocapture", bytes.NewReader(payload))
	req.Header.Set("Authorization", "Bearer op-secret-token")
	rec := httptest.NewRecorder()
	app.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("POST /v1/notes/autocapture failed (%d): %s", rec.Code, rec.Body.String())
	}

	listReq := httptest.NewRequest(http.MethodGet, "/v1/notes/pending-undo", nil)
	listReq.Header.Set("Authorization", "Bearer op-secret-token")
	listRec := httptest.NewRecorder()
	app.Handler().ServeHTTP(listRec, listReq)
	var listResp struct {
		Count   int                           `json:"count"`
		Entries []extract.PendingCaptureEntry `json:"entries"`
	}
	if err := json.Unmarshal(listRec.Body.Bytes(), &listResp); err != nil || listResp.Count != 1 {
		t.Fatalf("expected 1 pending undo entry, got %d (%s)", listResp.Count, listRec.Body.String())
	}

	// AnchorShard must skip the held note while inside its 5-minute Undo window!
	batch, aErr := tb.mem.AnchorShard(context.Background(), memory.PersonalSpace)
	if aErr != nil || batch != nil {
		t.Fatalf("expected AnchorShard to hold auto-captured note during 5-min Undo window, got batch=%+v err=%v", batch, aErr)
	}

	// Undo removes the note cleanly!
	undoBody, _ := json.Marshal(map[string]string{"id": listResp.Entries[0].ID})
	undoReq := httptest.NewRequest(http.MethodPost, "/v1/notes/undo", bytes.NewReader(undoBody))
	undoReq.Header.Set("Authorization", "Bearer op-secret-token")
	undoRec := httptest.NewRecorder()
	app.Handler().ServeHTTP(undoRec, undoReq)
	if undoRec.Code != http.StatusOK {
		t.Fatalf("POST /v1/notes/undo failed (%d): %s", undoRec.Code, undoRec.Body.String())
	}
}
