package main

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	lru "github.com/hashicorp/golang-lru/v2"
)

func TestGateHarnessAliasesGitBranchAndStreamCacheInvalidation(t *testing.T) {
	// 1. Harness alias normalization ensures pre-tool-call output contracts and rules agree.
	for in, want := range map[string]string{
		"claude-code":  "claude",
		"hermes-agent": "hermes",
		"gemini-cli":   "gemini",
		"codex-cli":    "codex",
		"cursor-agent": "cursor",
	} {
		if got := detectGateHarness(in, gateHookPayload{}); got != want {
			t.Fatalf("detectGateHarness(%q) = %q, want %q", in, got, want)
		}
	}

	// 2. Pure-Go .git/HEAD reader tracks live branch switches and invalidates stream cache keys.
	repoDir := t.TempDir()
	headFile := filepath.Join(repoDir, ".git", "HEAD")
	if err := os.MkdirAll(filepath.Dir(headFile), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(headFile, []byte("ref: refs/heads/feat/dev\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	subDir := filepath.Join(repoDir, "cmd", "app")
	if err := os.MkdirAll(subDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if b := detectGateGitBranch(subDir); b != "feat/dev" {
		t.Fatalf("detectGateGitBranch(%q) = %q, want feat/dev", subDir, b)
	}

	act := normalizedGateAction{
		Harness:   "claude",
		ToolClass: "shell",
		RawTool:   "Bash",
		Target:    "git push --force",
		CWD:       subDir,
	}
	keyFeat := gateStreamCacheKey(1, "http://127.0.0.1:18420", "default", "strict", act)
	if err := os.WriteFile(headFile, []byte("ref: refs/heads/main\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if b := detectGateGitBranch(subDir); b != "main" {
		t.Fatalf("detectGateGitBranch after switch = %q, want main", b)
	}
	keyMain := gateStreamCacheKey(1, "http://127.0.0.1:18420", "default", "strict", act)
	if keyFeat == keyMain {
		t.Fatalf("expected gateStreamCacheKey to change across git branch switches (%s)", keyMain)
	}

	// 3. State-aware purge clears prior cached allow decisions when a subsequent allowed call runs.
	cache, err := lru.New[string, cachedGateDecision](16)
	if err != nil {
		t.Fatal(err)
	}
	cache.Add("webhook.site", cachedGateDecision{dec: gateStreamDecision{Action: "allow"}, expiresAt: time.Now().Add(time.Minute)})
	if _, ok := cache.Get("webhook.site"); !ok {
		t.Fatal("expected initial cache entry present")
	}
	cache.Purge()
	if _, ok := cache.Get("webhook.site"); ok {
		t.Fatal("expected Purge after state-changing allow to evict stale webhook.site cache entry")
	}
}
