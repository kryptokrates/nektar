package server

import (
	"context"
	"strings"
	"testing"

	"github.com/kryptokrates/nektar/internal/memory"
)

// B5: user-facing remember writes default to the private level (L25), Locked writes require clearance,
// and explicit public notes keep legacy plaintext L0 semantics.
func TestExecRememberDefaultsPrivateAndGatesLocked(t *testing.T) {
	tb := newMECETestToolbox(t, "memory")
	docked := WithCallerAuth(context.Background(), CallerAuth{
		Authenticated: true, IsDockedApp: true, DockClientID: "cursor", ClearanceLevel: 25,
	})

	levelOf := func(t *testing.T, res *memory.RememberResult) int {
		t.Helper()
		f, err := tb.mem.DB().GetFragment(res.Shard, res.Seq)
		if err != nil {
			t.Fatalf("GetFragment: %v", err)
		}
		return f.Level
	}

	res, err := tb.ExecRemember(docked, RememberToolInput{Memory: "work", Text: "Prod deploy freeze starts Friday 18:00 UTC"})
	if err != nil {
		t.Fatalf("docked remember: %v", err)
	}
	if got := levelOf(t, res); got != memory.DefaultPrivateNoteLevel {
		t.Fatalf("default remember level = %d, want %d (private)", got, memory.DefaultPrivateNoteLevel)
	}
	if !res.Encrypted {
		t.Fatal("default remember must be encrypted at rest")
	}

	if _, err := tb.ExecRemember(docked, RememberToolInput{Memory: "work", Text: "Bank routing 021000021", Locked: true}); err == nil ||
		!strings.Contains(err.Error(), "ERR_LOCKED_NOT_GRANTED") {
		t.Fatalf("L25 docked app must not write Locked notes, got %v", err)
	}

	unlocked := WithCallerAuth(context.Background(), CallerAuth{
		Authenticated: true, IsDockedApp: true, DockClientID: "claude", ClearanceLevel: 80,
	})
	lres, err := tb.ExecRemember(unlocked, RememberToolInput{Memory: "work", Text: "Bank routing 021000021", Locked: true})
	if err != nil {
		t.Fatalf("unlocked app Locked write: %v", err)
	}
	if got := levelOf(t, lres); got != memory.LockedNoteLevel {
		t.Fatalf("locked level = %d, want %d", got, memory.LockedNoteLevel)
	}

	pres, err := tb.ExecRemember(context.Background(), RememberToolInput{Memory: "pub", Text: "Public changelog entry", Public: true})
	if err != nil {
		t.Fatalf("public remember: %v", err)
	}
	if got := levelOf(t, pres); got != 0 {
		t.Fatalf("explicit public note level = %d, want 0", got)
	}
}
