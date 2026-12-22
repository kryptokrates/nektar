package main

import (
	"bytes"
	"path/filepath"
	"strings"
	"testing"
)

func TestGateTriggerCountersTrackCategoriesWithoutLeakingCommands(t *testing.T) {
	statsFile := filepath.Join(t.TempDir(), "gate-triggers.json")
	t.Setenv("NEKTAR_GATE_TRIGGERS_FILE", statsFile)
	t.Setenv("NEKTAR_NO_GATE_LOG", "")

	var out, errBuf bytes.Buffer
	_ = emitGateDecision("claude", false, `DENIED by Law Book "soul-baseline" for shell("git push -f secret-repo")`, "", &out, &errBuf)
	_ = emitGateDecision("claude", true, `PROVEN (shell on soul-baseline)`, "", &out, &errBuf)
	_ = emitGateDecision("claude", false, `self-protection fence blocked access to .claude/settings.json`, "", &out, &errBuf)

	list := loadGateTriggerSummary()
	if len(list) != 3 {
		t.Fatalf("expected 3 categories, got %+v", list)
	}
	byCat := make(map[string]gateTriggerCounter, len(list))
	for _, c := range list {
		byCat[c.Category] = c
	}
	if byCat["lawbook_denied"].Blocked != 1 || byCat["lawbook_proven"].Allowed != 1 || byCat["self_protection_fence"].Blocked != 1 {
		t.Fatalf("unexpected counter values: %+v", byCat)
	}
	printed := captureOutput(t, func() { printGateTriggerSummary(list) })
	if strings.Contains(printed, "secret-repo") {
		t.Fatalf("trigger summary leaked raw command text: %s", printed)
	}
}
