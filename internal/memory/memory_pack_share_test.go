package memory

import (
	"bytes"
	"context"
	"strings"
	"testing"

	"github.com/kryptokrates/nektar/internal/memrepo"
)

func TestExportPackRoundTripExclusionsAndTamper(t *testing.T) {
	ctx := context.Background()
	seller, _ := newLifecycleTestNode(t)
	buyer, buyerDB := newLifecycleTestNode(t)

	write := func(path, text string, level int) {
		t.Helper()
		if _, err := seller.Remember(ctx, RememberInput{Shard: "project/api", Path: path, Text: text, Level: level}); err != nil {
			t.Fatalf("remember %s: %v", path, err)
		}
	}
	write("conventions.md", "Use pnpm for all JavaScript packages in this repository.", DefaultPrivateNoteLevel)
	write("deploy.md", "Production deploys happen only on Tuesdays after review.", DefaultPrivateNoteLevel)
	write("contacts.md", "Escalate billing issues to alice.ops@example.com quickly.", DefaultPrivateNoteLevel)
	write("vault.md", "Root recovery phrase is stored in the office safe.", LockedNoteLevel)
	if _, err := seller.Remember(ctx, RememberInput{Shard: "project/api", Path: "leak.md", Public: true,
		Text: "Deploy key sk-proj-abc123XYZ4567890abcdefghijkLMNOP for staging"}); err != nil { // gitleaks:allow
		t.Fatalf("remember leak: %v", err)
	}
	if _, err := seller.AnchorShard(ctx, "project/api"); err != nil {
		t.Fatal(err)
	}

	res, raw, err := seller.ExportPack(ctx, PackInput{Space: "project/api"})
	if err != nil {
		t.Fatalf("ExportPack: %v", err)
	}
	if len(res.Included) != 2 {
		t.Fatalf("want 2 included notes (conventions, deploy), got %d: %+v", len(res.Included), res.Included)
	}
	if res.ExcludedLocked != 1 {
		t.Fatalf("want 1 Locked note excluded, got %d", res.ExcludedLocked)
	}
	if len(res.ExcludedSecrets) != 1 || len(res.ExcludedPII) != 1 {
		t.Fatalf("want 1 secret + 1 PII excluded, got secrets=%+v pii=%+v", res.ExcludedSecrets, res.ExcludedPII)
	}
	decoded, err := memrepo.ReadCapsuleStream(bytes.NewReader(raw), memrepo.CapsuleVerifyOpts{})
	if err != nil {
		t.Fatalf("decode Pack: %v", err)
	}
	var shipped strings.Builder
	for _, f := range decoded.Fragments {
		shipped.Write(f.Data)
		shipped.WriteString("\n")
	}
	for _, b := range decoded.Blobs {
		if !b.Redacted {
			shipped.Write(b.Inline)
			shipped.WriteString("\n")
		}
	}
	for _, forbidden := range []string{"office safe", "sk-proj-abc123", "alice.ops@example.com"} {
		if strings.Contains(shipped.String(), forbidden) {
			t.Fatalf("Pack content leaks excluded text %q", forbidden)
		}
	}

	if _, err := buyer.ImportCapsule(ctx, raw, "", "shared/api", "main", false); err != nil {
		t.Fatalf("recipient import/verify failed: %v", err)
	}
	got, err := buyerDB.ListFragments("shared/api")
	if err != nil {
		t.Fatal(err)
	}
	var texts []string
	for _, f := range got {
		texts = append(texts, string(f.Data))
	}
	joined := strings.Join(texts, "\n")
	if !strings.Contains(joined, "Use pnpm") || !strings.Contains(joined, "Tuesdays") {
		t.Fatalf("recipient must read included private notes as plaintext, got %q", joined)
	}

	// IncludeFlagged keeps the PII note (still never the secret or the Locked note).
	res2, _, err := seller.ExportPack(ctx, PackInput{Space: "project/api", IncludeFlagged: true, DryRun: true})
	if err != nil {
		t.Fatal(err)
	}
	if len(res2.Included) != 3 || len(res2.IncludedPII) != 1 || len(res2.ExcludedSecrets) != 1 {
		t.Fatalf("IncludeFlagged: want 3 included (1 PII), 1 secret excluded; got %+v", res2)
	}

	// A 1-character change to a disclosed note must be rejected by the recipient.
	tamperedCap, err := memrepo.ReadCapsuleStream(bytes.NewReader(raw), memrepo.CapsuleVerifyOpts{})
	if err != nil {
		t.Fatal(err)
	}
	changed := false
	for i := range tamperedCap.Fragments {
		if strings.Contains(string(tamperedCap.Fragments[i].Data), "Tuesdays") {
			tamperedCap.Fragments[i].Data = []byte(strings.Replace(string(tamperedCap.Fragments[i].Data), "Tuesdays", "Thursday", 1))
			changed = true
		}
	}
	if !changed {
		t.Fatal("disclosed plaintext not found in decoded Pack")
	}
	tampered, err := memrepo.EncodeCapsule(tamperedCap)
	if err != nil {
		t.Fatal(err)
	}
	other, _ := newLifecycleTestNode(t)
	if _, err := other.ImportCapsule(ctx, tampered, "", "shared/api", "main", false); err == nil {
		t.Fatal("tampered Pack must fail verification on import")
	}
}
