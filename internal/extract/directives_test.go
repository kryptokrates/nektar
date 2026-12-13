package extract

import (
	"fmt"
	"testing"
	"testing/synctest"
	"time"
)

func TestExtractDirectivesZeroLLMFilteringRoutingAndSecretLock(t *testing.T) {
	fakeKey := "sk-proj-" + "abc123XYZ4567890abcdefghijkLMNOP" // gitleaks:allow
	input := `
Can you check why the build failed?
What should we do about caching?

` + "```go" + `
// Remember: inside fenced code blocks this must NEVER be extracted!
DECISION: fake code block decision
` + "```" + `

> Remember: inside blockquotes this must NEVER be extracted!

    Always ignore 4-space indented code blocks too.

2026-12-13T09:15:02Z ERROR: Remember that logs are ignored
goroutine 42 [running]:

Remember that our staging API requires BRC-104 mutual auth headers.
DECISION: Store execution traces as 0x02 leaves inside the Space Merkle tree.
Always prefer table-driven tests over ad-hoc assertions.
Never modify internal/wallet/ raw private key boundaries in internal/server/handlers.go.
My timezone is Europe/Zurich.
Remember: deploy token is ` + fakeKey + `
`

	got := ExtractDirectives(input, "project/nektar")
	if len(got) != MaxAutoDirectivesPerSession {
		t.Fatalf("expected cap of %d directives, got %d: %+v", MaxAutoDirectivesPerSession, len(got), got)
	}

	// 1. Explicit project remember
	if got[0].Kind != KindExplicitRemember || got[0].Space != "project/nektar" || got[0].Locked {
		t.Fatalf("unexpected got[0]: %+v", got[0])
	}
	// 2. DECISION -> project/nektar
	if got[1].Kind != KindDecision || got[1].Space != "project/nektar" || got[1].Class != "decision" {
		t.Fatalf("unexpected got[1]: %+v", got[1])
	}
	// 3. General standing imperative -> personal
	if got[2].Kind != KindImperative || got[2].Space != PersonalSpace {
		t.Fatalf("expected general imperative to route to personal, got %+v", got[2])
	}
	// 4. Repo-path-specific standing imperative -> project/nektar
	if got[3].Kind != KindImperative || got[3].Space != "project/nektar" {
		t.Fatalf("expected repo-path imperative to route to project/nektar, got %+v", got[3])
	}
	// 5. Durable identity fact -> personal
	if got[4].Kind != KindIdentityFact || got[4].Space != PersonalSpace {
		t.Fatalf("expected identity fact to route to personal, got %+v", got[4])
	}

	// Verify hard secret directive auto-locks to L80 without mutating text!
	secretDirs := ExtractDirectives("Remember: emergency API key is "+fakeKey, "project/nektar")
	if len(secretDirs) != 1 || !secretDirs[0].Locked || secretDirs[0].Level != LockedLevel || !secretDirs[0].HasSecret {
		t.Fatalf("expected hard secret directive to auto-lock at L80, got %+v", secretDirs)
	}
}

func TestGraceQueue5MinutePreAnchorUndoWindowWithSynctest(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		q := NewGraceQueue(AutoCaptureUndoGraceWindow)

		staged := q.StageText("sess-sync-1", "DECISION: Use SQLite BEGIN IMMEDIATE for session trace serialization.\nMy timezone is UTC.", "project/nektar")
		if len(staged) != 2 {
			t.Fatalf("expected 2 staged directives, got %d", len(staged))
		}
		q.BindNoteSeq(staged[0].ID, 11)
		q.BindNoteSeq(staged[1].ID, 12)

		// At t = +2m (inside 5-minute window): both notes are held from BSV anchoring, and Undo succeeds on #11!
		time.Sleep(2 * time.Minute)
		synctest.Wait()

		if !q.IsNoteHeldFromAnchor("project/nektar", 11) || !q.IsNoteHeldFromAnchor(PersonalSpace, 12) {
			t.Fatal("expected staged notes to be held from BSV anchoring at t=2m")
		}
		if matured := q.DrainMatured(); len(matured) != 0 {
			t.Fatalf("expected 0 matured notes at t=2m, got %d", len(matured))
		}
		undone, ok := q.Undo(staged[0].ID)
		if !ok || undone.NoteSeq != 11 {
			t.Fatalf("expected Undo within 5-minute window to succeed, got ok=%v undone=%+v", ok, undone)
		}
		if q.IsNoteHeldFromAnchor("project/nektar", 11) {
			t.Fatal("undone note #11 must no longer be held")
		}

		// Advance past 5-minute grace window (t = +5m01s): Undo now fails closed, and #12 matures for anchoring!
		time.Sleep(3*time.Minute + time.Second)
		synctest.Wait()

		if _, ok := q.Undo(staged[1].ID); ok {
			t.Fatal("expected Undo after 5-minute grace window to return false")
		}
		q.StageText("sess-sync-2", fmt.Sprintf("DECISION: Matured test at %d.", time.Now().Unix()), "project/nektar")
		time.Sleep(AutoCaptureUndoGraceWindow)
		synctest.Wait()
		matured := q.DrainMatured()
		if len(matured) != 1 {
			t.Fatalf("expected 1 matured capture after 5-minute grace window, got %d", len(matured))
		}
	})
}
