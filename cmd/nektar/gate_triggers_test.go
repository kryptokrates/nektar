package main

import (
	"bytes"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/kryptokrates/nektar/internal/cli"
)

func TestGateTriggerCountersTrackCategoriesAndAgentsWithoutLeakingCommands(t *testing.T) {
	statsFile := filepath.Join(t.TempDir(), "gate-triggers.json")
	t.Setenv("NEKTAR_GATE_TRIGGERS_FILE", statsFile)
	t.Setenv("NEKTAR_NO_GATE_LOG", "")

	var out, errBuf bytes.Buffer
	_ = emitGateDecision("cursor", false, `DENIED by Law Book "safety" for shell("git push -f secret-repo")`, "nektarr1.abc123", &out, &errBuf)
	_ = emitGateDecision("claude", true, `PROVEN (shell on safety)`, "", &out, &errBuf)
	_ = emitGateDecision("hermes", false, `self-protection fence blocked access to .claude/settings.json`, "", &out, &errBuf)

	data := loadGateTriggerFile()
	if len(data.Counters) != 3 {
		t.Fatalf("expected 3 categories, got %+v", data.Counters)
	}
	if data.Counters["lawbook_denied"].Blocked != 1 || data.Counters["lawbook_proven"].Allowed != 1 || data.Counters["self_protection_fence"].Blocked != 1 {
		t.Fatalf("unexpected counter values: %+v", data.Counters)
	}
	if data.ByAgent["Cursor"].Blocked != 1 || data.ByAgent["Claude Code"].Allowed != 1 || data.ByAgent["Hermes"].Blocked != 1 {
		t.Fatalf("expected per-agent attribution in ByAgent, got %+v", data.ByAgent)
	}
	if len(data.Recent) != 3 {
		t.Fatalf("expected 3 recent decisions, got %d", len(data.Recent))
	}
	if data.Recent[0].Agent != "Cursor" || data.Recent[0].RuleSpace != "safety" || data.Recent[0].ToolClass != "shell" {
		t.Fatalf("unexpected first decision entry: %+v", data.Recent[0])
	}
	if blocked24h, windowed := cli.CountGateBlockedSince(data, time.Now().Add(-time.Hour).Unix()); !windowed || blocked24h != 2 {
		t.Fatalf("expected real windowed blocked=2, got (%d, %v)", blocked24h, windowed)
	}
	printed := captureOutput(t, func() { printGateTriggerSummary(data) })
	for _, secret := range []string{"secret-repo", "git push", ".claude/settings.json"} {
		if strings.Contains(printed, secret) {
			t.Fatalf("trigger summary leaked raw command/path %q:\n%s", secret, printed)
		}
	}
	for _, want := range []string{"By AI agent:", "Cursor", "Hermes", "Blocked by base safety rule in safety (shell)"} {
		if !strings.Contains(printed, want) {
			t.Fatalf("expected trigger report to include %q:\n%s", want, printed)
		}
	}
}
