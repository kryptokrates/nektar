package main

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/kryptokrates/nektar-core/bstack"
	"github.com/kryptokrates/nektar-core/chain"
	"github.com/kryptokrates/nektar-core/store"
	"github.com/kryptokrates/nektar/internal/judge"
)

func TestDetachedHeadBranchResolutionAndPerHarnessCredentials(t *testing.T) {
	// 1. Detached HEAD resolved via refs/heads/*, packed-refs, and rebase-merge/head-name.
	repoDir := t.TempDir()
	gitDir := filepath.Join(repoDir, ".git")
	if err := os.MkdirAll(filepath.Join(gitDir, "refs", "heads", "release"), 0o755); err != nil {
		t.Fatal(err)
	}
	shaMain := strings.Repeat("a", 40)
	shaPacked := strings.Repeat("b", 40)

	if err := os.WriteFile(filepath.Join(gitDir, "refs", "heads", "main"), []byte(shaMain+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(gitDir, "HEAD"), []byte(shaMain+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if got := detectGateGitBranch(repoDir); got != "main" {
		t.Fatalf("detached HEAD matching refs/heads/main = %q, want main", got)
	}

	// Packed-refs fallback when loose ref is absent:
	packed := "# pack-refs with: peeled fully-peeled sorted\n" + shaPacked + " refs/heads/release/v1\n"
	if err := os.WriteFile(filepath.Join(gitDir, "packed-refs"), []byte(packed), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(gitDir, "HEAD"), []byte(shaPacked+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if got := detectGateGitBranch(repoDir); got != "release/v1" {
		t.Fatalf("detached HEAD matching packed-refs = %q, want release/v1", got)
	}

	// Rebase head-name takes precedence during interactive rebase:
	if err := os.MkdirAll(filepath.Join(gitDir, "rebase-merge"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(gitDir, "rebase-merge", "head-name"), []byte("refs/heads/feat/rebase\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if got := detectGateGitBranch(repoDir); got != "feat/rebase" {
		t.Fatalf("rebase-merge head-name = %q, want feat/rebase", got)
	}

	// 2. Per-harness credential provisioning mints distinct BRC-100 keys & AccessPass harness bindings.
	ctx := context.Background()
	db, err := store.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	port, err := chain.Open(ctx, chain.Config{Network: "memory", DataDir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = port.Close() }()
	svc, err := judge.New(db, port, bstack.NewGroupRegistry(), bstack.NewMemoryObjectStore(), judge.Config{})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = svc.Close() }()

	fakeHome := t.TempDir()
	provisionPerHarnessGateCreds(ctx, harnessCredProvisionSpec{
		inProcMem: svc, homeOverride: fakeHome, effNet: "test", serverURL: "http://127.0.0.1:18430", shard: "safety",
	})

	_, fallbackCred := resolveLocalGateIdentityAndCredPathsForHome(fakeHome)
	seenPubs := make(map[string]string)
	for _, h := range []string{"claude", "cursor", "codex", "gemini", "hermes"} {
		resolved := resolveHarnessOrFallbackCredPath(fallbackCred, h)
		if !strings.HasSuffix(resolved, "local-gate-"+h+".cred.json") {
			t.Fatalf("expected per-harness cred path for %s, got %s", h, resolved)
		}
		b, _, lErr := loadAgentCredential(ctx, resolved, "")
		if lErr != nil || b == nil || b.PrincipalPubHex == "" {
			t.Fatalf("loadAgentCredential(%s) failed: %v", h, lErr)
		}
		if prev, dup := seenPubs[b.PrincipalPubHex]; dup {
			t.Fatalf("expected distinct keypair per harness, but %s shared pubkey with %s", h, prev)
		}
		seenPubs[b.PrincipalPubHex] = h
	}
	passes, err := svc.ListAccessPasses("safety")
	if err != nil || len(passes) < 5 {
		t.Fatalf("expected >=5 harness-pinned AccessPassRecords, got %d (err=%v)", len(passes), err)
	}
}
