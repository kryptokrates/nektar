package server

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"
)

func dockedCtx(client string) context.Context {
	return WithCallerAuth(context.Background(), CallerAuth{
		Authenticated: true, IsDockedApp: true, DockClientID: client, ClearanceLevel: DefaultDockedAppClearance,
	})
}

func callJSON(t *testing.T, tb *Toolbox, ctx context.Context, tool string, args map[string]any) (map[string]any, error) {
	t.Helper()
	raw, _ := json.Marshal(args)
	out, err := tb.Call(ctx, tool, raw)
	if err != nil {
		return nil, err
	}
	b, _ := json.Marshal(out)
	m := map[string]any{}
	_ = json.Unmarshal(b, &m)
	return m, nil
}

func recallShards(t *testing.T, tb *Toolbox, ctx context.Context, query string) map[string]int {
	t.Helper()
	m, err := callJSON(t, tb, ctx, "recall", map[string]any{"query": query, "limit": 50})
	if err != nil {
		t.Fatalf("recall: %v", err)
	}
	out := map[string]int{}
	items, _ := m["items"].([]any)
	for _, it := range items {
		if mm, ok := it.(map[string]any); ok {
			out[mm["shard"].(string)]++
		}
	}
	return out
}

func TestDockGrantEnforcementPauseAndAccessLog(t *testing.T) {
	tb := newMECETestToolbox(t, "memory")
	owner := context.Background()
	for _, sp := range []string{"work", "ops", "personal"} {
		if _, err := tb.ExecRemember(owner, RememberToolInput{Memory: sp, Text: "Deploy checklist for " + sp + " lives in the wiki"}); err != nil {
			t.Fatal(err)
		}
	}
	cursor := dockedCtx("cursor")

	// 1. Default open continuity: reads every Space, writes anywhere, provenance + access log recorded.
	if got := recallShards(t, tb, cursor, "deploy checklist"); got["work"] == 0 || got["ops"] == 0 || got["personal"] == 0 {
		t.Fatalf("default grant must read all Spaces, got %v", got)
	}
	if _, err := callJSON(t, tb, cursor, "remember", map[string]any{"memory": "work", "text": "Cursor prefers tabs in Go files"}); err != nil {
		t.Fatalf("default grant write: %v", err)
	}
	log, err := tb.mem.DB().ListAccessLog("work", 0, 50)
	if err != nil {
		t.Fatal(err)
	}
	var sawRead, sawWrite bool
	for _, r := range log {
		if r.Client == "cursor" && r.Op == "read" {
			sawRead = true
		}
		if r.Client == "cursor" && r.Op == "write" && r.Tool == "remember" {
			sawWrite = true
		}
	}
	if !sawRead || !sawWrite {
		t.Fatalf("access log must record cursor read+write in work, got %+v", log)
	}

	// 2. Restricted grant: work read/write, personal read-only, ops invisible.
	if err := tb.SaveDockGrant(DockGrant{ClientID: "cursor", AllowRW: []string{"work"}, AllowRO: []string{"personal"}}); err != nil {
		t.Fatal(err)
	}
	got := recallShards(t, tb, cursor, "deploy checklist")
	if got["ops"] != 0 || got["work"] == 0 || got["personal"] == 0 {
		t.Fatalf("restricted grant: want work+personal only, got %v", got)
	}
	if _, err := callJSON(t, tb, cursor, "recall", map[string]any{"memory": "ops", "query": "deploy"}); !errors.Is(err, ErrSpaceForbidden) {
		t.Fatalf("explicit read of ops must be forbidden, got %v", err)
	}
	if _, err := callJSON(t, tb, cursor, "remember", map[string]any{"memory": "personal", "text": "x note for personal"}); !errors.Is(err, ErrSpaceForbidden) {
		t.Fatalf("write to read-only personal must be forbidden, got %v", err)
	}
	if _, err := callJSON(t, tb, cursor, "remember", map[string]any{"text": "no space given, goes to default"}); !errors.Is(err, ErrSpaceForbidden) {
		t.Fatalf("implicit write to default (outside grant) must be forbidden, got %v", err)
	}
	if got := recallShards(t, tb, owner, "deploy checklist"); got["ops"] == 0 {
		t.Fatalf("owner must still see ops, got %v", got)
	}

	// 3. Space pause hides a Space from apps (not from the owner).
	if err := tb.mem.SetSpaceState("work", "paused"); err != nil {
		t.Fatal(err)
	}
	if got := recallShards(t, tb, cursor, "deploy checklist"); got["work"] != 0 {
		t.Fatalf("paused Space must be hidden from apps, got %v", got)
	}
	if got := recallShards(t, tb, owner, "deploy checklist"); got["work"] == 0 {
		t.Fatalf("owner must still see paused Space, got %v", got)
	}
	_ = tb.mem.SetSpaceState("work", "active")

	// 4. Note pause hides one note from apps.
	if err := tb.mem.SetNotePaused("personal", 1, true); err != nil {
		t.Fatal(err)
	}
	if got := recallShards(t, tb, cursor, "deploy checklist"); got["personal"] != 0 {
		t.Fatalf("paused note must be hidden from apps, got %v", got)
	}
	_ = tb.mem.SetNotePaused("personal", 1, false)

	// 5. Paused app: explicit notice, never a silent empty result; writes are no-ops.
	g := tb.DockGrantFor("cursor")
	g.Paused = true
	if err := tb.SaveDockGrant(g); err != nil {
		t.Fatal(err)
	}
	m, err := callJSON(t, tb, cursor, "recall", map[string]any{"query": "deploy"})
	if err != nil || m["status"] != "paused" || !strings.Contains(m["message"].(string), "Do not assume notes are absent") {
		t.Fatalf("paused app recall must return explicit paused notice, got %v %v", m, err)
	}
	before, _ := tb.mem.DB().ListFragments("work")
	if m, err := callJSON(t, tb, cursor, "remember", map[string]any{"memory": "work", "text": "should not be saved"}); err != nil || m["status"] != "paused" {
		t.Fatalf("paused app remember must return notice, got %v %v", m, err)
	}
	after, _ := tb.mem.DB().ListFragments("work")
	if len(after) != len(before) {
		t.Fatal("paused app must not write")
	}

	// 6. Locked unlock with expiry.
	now := time.Now()
	g, _ = ApplyDockGrantUpdate(DefaultDockGrant("claude"), DockGrantUpdate{LockedFor: strPtr("1h")}, now)
	if g.Clearance(now) != VaultUnlockedClearance || g.Clearance(now.Add(2*time.Hour)) != DefaultDockedAppClearance {
		t.Fatalf("locked TTL must give L80 for 1h then drop to L25, got lockedUntil=%d", g.LockedUntil)
	}
	if _, err := ApplyDockGrantUpdate(g, DockGrantUpdate{LockedFor: strPtr("soon")}, now); err == nil {
		t.Fatal("invalid lockedFor must be rejected")
	}
}

func TestMatchSpaceGlobs(t *testing.T) {
	cases := []struct {
		pat, space string
		want       bool
	}{
		{"*", "project/api", true},
		{"work", "work", true},
		{"work", "work2", false},
		{"bought/*", "bought/kb", true},
		{"bought/*", "bought/kb/x", false},
		{"project/**", "project/api", true},
		{"project/**", "project", true},
		{"project/**", "projectx", false},
	}
	for _, c := range cases {
		if got := matchSpace(c.pat, c.space); got != c.want {
			t.Errorf("matchSpace(%q, %q) = %v, want %v", c.pat, c.space, got, c.want)
		}
	}
}

func strPtr(s string) *string { return &s }
