package verifycore_test

import (
	"context"
	"testing"

	"github.com/kryptokrates/nektar-core/bstack"
	"github.com/kryptokrates/nektar-core/chain"
	"github.com/kryptokrates/nektar-core/memengine"
	"github.com/kryptokrates/nektar-core/store"
	"github.com/kryptokrates/nektar/internal/verifycore"
)

func buildSeedSpaceArchiveZip(t testing.TB) []byte {
	t.Helper()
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
	eng, err := memengine.New(db, port, bstack.NewGroupRegistry(), bstack.NewMemoryObjectStore(), memengine.Config{})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := eng.Remember(ctx, memengine.RememberInput{
		Shard:  "fuzz-space",
		Path:   "notes/fix.md",
		Text:   "# Verified Fix\n\nPassed `go test ./...`.",
		Public: true,
	}); err != nil {
		t.Fatal(err)
	}
	_, _, zipBytes, err := eng.ExportCapsuleAuthorized(ctx, "fuzz-space", "main", "", memengine.ShareableCapsulePrincipal(), true)
	if err != nil {
		t.Fatal(err)
	}
	return zipBytes
}

func FuzzVerifySpaceArchive(f *testing.F) {
	validZip := buildSeedSpaceArchiveZip(f)
	f.Add(validZip)
	if len(validZip) > 32 {
		corrupted := append([]byte(nil), validZip...)
		corrupted[len(corrupted)/2] ^= 0x55
		f.Add(corrupted)
		f.Add(validZip[:len(validZip)/2])
	}
	f.Add([]byte("PK\x03\x04not-a-real-zip"))
	f.Add([]byte(""))

	f.Fuzz(func(t *testing.T, raw []byte) {
		// Must never panic, exhaust memory, or traverse paths on arbitrary mutated archive bytes.
		rep, err := verifycore.VerifySpaceArchive(context.Background(), raw, verifycore.ArchiveVerifyOptions{
			OfflineStructural: true,
			RequireSignature:  true,
		})
		if err == nil && rep != nil && rep.OK && !rep.ManifestSigned {
			t.Fatalf("RequireSignature=true returned OK=true with ManifestSigned=false: %+v", rep)
		}
	})
}
