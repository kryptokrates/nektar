package memory

import (
	"os"
	"path/filepath"
	"testing"
)

func TestResolveProjectSpaceAndCWD(t *testing.T) {
	root := filepath.Join(t.TempDir(), "Payments API")
	sub := filepath.Join(root, "internal", "billing")
	if err := os.MkdirAll(sub, 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(root, ".git"), 0o750); err != nil {
		t.Fatal(err)
	}

	if got := FindProjectRoot(sub); got != root {
		t.Fatalf("FindProjectRoot(sub) = %q, want %q", got, root)
	}
	if got := ProjectSlug(root); got != "payments-api" {
		t.Fatalf("ProjectSlug = %q, want payments-api", got)
	}

	none := func(string) bool { return false }
	if got := ResolveProjectSpace(root, none); got != "project/payments-api" {
		t.Fatalf("new repo Space = %q, want project/payments-api", got)
	}
	legacy := func(n string) bool { return n == "payments-api" }
	if got := ResolveProjectSpace(root, legacy); got != "payments-api" {
		t.Fatalf("legacy folder-named Space must be kept for continuity, got %q", got)
	}
	both := func(n string) bool { return n == "payments-api" || n == "project/payments-api" }
	if got := ResolveProjectSpace(root, both); got != "project/payments-api" {
		t.Fatalf("once project/<slug> exists it wins, got %q", got)
	}
	if err := ValidateShardName("project/payments-api", false); err != nil {
		t.Fatalf("project/<slug> must be a valid Space name: %v", err)
	}

	svc, _ := newLifecycleTestNode(t)
	if got := svc.ResolveWorkspaceMemoryForCWD(sub); got != "project/payments-api" {
		t.Fatalf("ResolveWorkspaceMemoryForCWD(repo subdir) = %q, want project/payments-api", got)
	}
	if got := svc.ResolveWorkspaceMemoryForCWD(t.TempDir()); got != "default" {
		t.Fatalf("outside any repo must resolve to default, got %q", got)
	}
}
