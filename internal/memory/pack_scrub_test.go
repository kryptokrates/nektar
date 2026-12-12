package memory

import (
	"context"
	"errors"
	"strings"
	"testing"
)

// B6: outbound .nkt exports must fail closed on readable hard secrets and report (never mutate) PII.
func TestExportCapsuleBlocksSecretsAndFlagsPII(t *testing.T) {
	ctx := context.Background()
	svc, _ := newLifecycleTestNode(t)

	// A plaintext public note containing a credential (test fixture, not a real key).
	secret := "Deploy with key sk-proj-abc123XYZ4567890abcdefghijkLMNOP for staging" // gitleaks:allow
	if _, err := svc.Remember(ctx, RememberInput{Shard: "leaky", Path: "deploy.md", Text: secret, Public: true}); err != nil {
		t.Skipf("Remember refused secret at write time (acceptable stronger guard): %v", err)
	}
	_, _, _, err := svc.ExportCapsule(ctx, "leaky", "main", "")
	if !errors.Is(err, ErrPackContainsSecret) {
		t.Fatalf("expected ErrPackContainsSecret, got %v", err)
	}
	if !strings.Contains(err.Error(), "leaky#") {
		t.Fatalf("error must name offending note coordinates, got %v", err)
	}

	// Owner-level self-sync exports stay inside the custody boundary and are not blocked.
	if _, _, _, oErr := svc.ExportCapsuleAuthorized(ctx, "leaky", "main", "", ownerPrincipal(), false); oErr != nil {
		t.Fatalf("owner self-sync export must not be blocked: %v", oErr)
	}

	// PII is reported but plaintext is never rewritten.
	pii := "Escalate refunds to alice.compliance@example.com within 24h"
	if _, err := svc.Remember(ctx, RememberInput{Shard: "contacts", Path: "esc.md", Text: pii, Public: true}); err != nil {
		t.Fatal(err)
	}
	res, capObj, _, err := svc.ExportCapsule(ctx, "contacts", "main", "")
	if err != nil {
		t.Fatalf("PII-only export should succeed with a report: %v", err)
	}
	if len(res.PIIFlagged) == 0 {
		t.Fatal("expected PIIFlagged to report the email note")
	}
	found := false
	for _, f := range capObj.Fragments {
		if strings.Contains(string(f.Data), "alice.compliance@example.com") {
			found = true
		}
	}
	if !found {
		t.Fatal("plaintext must not be mutated in-flight (would break anchored leaf proofs)")
	}
}
