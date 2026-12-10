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

	"github.com/kryptokrates/nektar/internal/bstack"
	"github.com/kryptokrates/nektar/internal/chain"
	"github.com/kryptokrates/nektar/internal/memory"
	"github.com/kryptokrates/nektar/internal/server"
	"github.com/kryptokrates/nektar/internal/store"
)

func TestHookPrefetchOnlineAndOfflineEnforcesOnlyMePerClient(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	t.Setenv("NEKTAR_DATA_DIR", dir)
	t.Setenv("NEKTAR_NETWORK", "main")

	// Seed SQLite + wallet in dir so offline hook fallback can also open it directly after daemon stops.
	rt, err := openRuntime(ctx, "main", dir, DefaultLocalPort)
	if err != nil {
		t.Fatalf("openRuntime: %v", err)
	}
	if _, err := rt.mem.Remember(ctx, memory.RememberInput{
		Shard: "default",
		Text:  "Shared architecture uses SQLite WAL single-writer pool.",
		Level: 25,
	}); err != nil {
		rt.closeFn()
		t.Fatal(err)
	}
	if _, err := rt.mem.Remember(ctx, memory.RememberInput{
		Shard: "default",
		Text:  "Private acquisition ceiling is 42 dollars CAC.",
		Level: 80,
	}); err != nil {
		rt.closeFn()
		t.Fatal(err)
	}
	// Grant Only Me (Level 80) ONLY to claude, leaving codex locked at Level 25.
	if err := rt.mem.DB().SetJSON("dock_vault_access_v1", server.DockVaultAccess{
		AllowAll: false,
		Clients:  map[string]bool{"claude": true},
	}); err != nil {
		rt.closeFn()
		t.Fatal(err)
	}
	rt.closeFn()

	// 1. Offline hook prefetch test (no live daemon running):
	var codexOffline, claudeOffline bytes.Buffer
	if err := runHookPrefetchBytes(dir, "codex", []byte(`{"prompt":"acquisition ceiling SQLite WAL"}`), false, &codexOffline); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(codexOffline.String(), "42 dollars") {
		t.Fatalf("SECURITY BREACH: offline hook prefetch leaked Only Me secret to locked codex client:\n%s", codexOffline.String())
	}
	if !strings.Contains(codexOffline.String(), "SQLite WAL") {
		t.Fatalf("expected offline codex prefetch to include L25 note, got:\n%s", codexOffline.String())
	}

	if err := runHookPrefetchBytes(dir, "claude", []byte(`{"prompt":"acquisition ceiling SQLite WAL"}`), false, &claudeOffline); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(claudeOffline.String(), "42 dollars") {
		t.Fatalf("expected offline unlocked claude prefetch to include Only Me note, got:\n%s", claudeOffline.String())
	}

	// 2. Online hook prefetch test (live daemon with DockToken + OperatorToken in daemon.json):
	db, err := store.Open(filepath.Join(dir, "nektar.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	port, err := chain.Open(ctx, buildChainConfigForRuntime("main", dir))
	if err != nil {
		t.Fatal(err)
	}
	defer port.Close()
	memSvc, err := memory.New(db, port, bstack.NewGroupRegistry(), bstack.NewMemoryObjectStore(), memory.Config{})
	if err != nil {
		t.Fatal(err)
	}
	defer memSvc.Close()

	app, err := server.NewApp(memSvc, nil, server.Config{
		DataDir:       dir,
		APIToken:      "api-tok-000000000000",
		DockToken:     "dock-tok-111111111111",
		OperatorToken: "op-tok-999999999999",
	})
	if err != nil {
		t.Fatal(err)
	}
	defer app.Close()

	ts := httptest.NewServer(app.Handler())
	defer ts.Close()

	dInfo := server.DaemonInfo{
		PID:       os.Getpid(),
		URL:       ts.URL,
		Network:   "main",
		DataDir:   dir,
		AuthToken: "op-tok-999999999999",
		DockToken: "dock-tok-111111111111",
	}
	rawInfo, _ := json.Marshal(dInfo)
	if err := os.WriteFile(server.DaemonInfoPath(dir), rawInfo, 0o600); err != nil {
		t.Fatal(err)
	}
	defer os.Remove(server.DaemonInfoPath(dir))

	var codexOnline, claudeOnline bytes.Buffer
	if err := runHookPrefetchBytes(dir, "codex", []byte(`{"prompt":"acquisition ceiling SQLite WAL"}`), false, &codexOnline); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(codexOnline.String(), "42 dollars") {
		t.Fatalf("SECURITY BREACH: online hook prefetch used operator-token and leaked Only Me secret to codex:\n%s", codexOnline.String())
	}
	if !strings.Contains(codexOnline.String(), "SQLite WAL") {
		t.Fatalf("expected online codex prefetch to include L25 note, got:\n%s", codexOnline.String())
	}

	if err := runHookPrefetchBytes(dir, "claude", []byte(`{"prompt":"acquisition ceiling SQLite WAL"}`), false, &claudeOnline); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(claudeOnline.String(), "42 dollars") {
		t.Fatalf("expected online unlocked claude prefetch to include Only Me note, got:\n%s", claudeOnline.String())
	}
}
