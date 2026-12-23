package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/kryptokrates/nektar-tui/tui"
	"github.com/kryptokrates/nektar/internal/cli"
)

func TestInteractiveHomeRefusesNonTTYWithoutHanging(t *testing.T) {
	t.Setenv("NEKTAR_NO_TTY", "1")
	t.Setenv("NEKTAR_FORCE_TTY", "")
	err := runInteractiveHome([]string{"--no-anim"})
	if err == nil {
		t.Fatal("expected runInteractiveHome to return actionable error when stdout is not a TTY")
	}
	if !strings.Contains(err.Error(), "TTY") {
		t.Fatalf("expected TTY hint in interactive error, got: %v", err)
	}
}

func TestEmbeddedTUIConfigEnablesSilentAutoBootAndRequiresZeroExternalBinary(t *testing.T) {
	t.Setenv("NEKTAR_TUI_BIN", "none")
	cfg := buildTUIConfig(cli.RootOptions{Network: "memory", DataDir: t.TempDir(), Tab: "rules"}, true)
	if !cfg.AutoStartEngines {
		t.Fatal("expected bare nektar cockpit config to enable silent AutoStartEngines")
	}
	if cfg.InitialTab != tui.TabRules {
		t.Fatalf("expected InitialTab=TabRules, got %v", cfg.InitialTab)
	}
	if cfg.StartEngines == nil || cfg.ConnectAgent == nil || cfg.SetMode == nil || cfg.TestRule == nil ||
		cfg.OpenProofCard == nil || cfg.ApplyPack == nil || cfg.CopyPRProof == nil || cfg.CopyHandoffSpace == nil || cfg.ExportMarkdown == nil {
		t.Fatal("expected embedded cockpit host callbacks wired")
	}
	if strings.TrimSpace(cfg.CWD) == "" {
		t.Fatal("expected embedded cockpit CWD populated for active-repo Space pinning")
	}
}

func TestApplyTUIRuleModeTransitions(t *testing.T) {
	tmp := t.TempDir()
	fakeHome := filepath.Join(tmp, "home")
	dataDir := filepath.Join(tmp, "data")
	if err := os.MkdirAll(fakeHome, 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", fakeHome)
	t.Setenv("USERPROFILE", fakeHome)

	if _, err := applyTUIRuleMode(dataDir, tui.ModeStrict, ""); err != nil {
		t.Fatalf("ModeStrict failed: %v", err)
	}
	if d := loadLocalDisciplineConfig(fakeHome); !d.RequireVerify || !d.TDD {
		t.Fatalf("expected Strict to enable RequireVerify & TDD, got %+v", d)
	}

	if _, err := applyTUIRuleMode(dataDir, tui.ModeFreeze, "cmd/nektar"); err != nil {
		t.Fatalf("ModeFreeze failed: %v", err)
	}
	if d := loadLocalDisciplineConfig(fakeHome); len(d.FreezePaths) != 1 || d.FreezePaths[0] != "cmd/nektar" {
		t.Fatalf("expected FreezePaths=[cmd/nektar], got %+v", d)
	}

	if _, err := applyTUIRuleMode(dataDir, tui.ModeOffline, ""); err != nil {
		t.Fatalf("ModeOffline failed: %v", err)
	}
	if !isOfflineMode(dataDir) {
		t.Fatal("expected OFFLINE sentinel set")
	}

	if _, err := applyTUIRuleMode(dataDir, tui.ModeOffline, "off"); err != nil {
		t.Fatalf("ModeOffline off failed: %v", err)
	}
	if isOfflineMode(dataDir) {
		t.Fatal("expected `:online` (`ModeOffline` arg='off') to clear OFFLINE sentinel")
	}

	if _, err := applyTUIRuleMode(dataDir, tui.ModeOffline, "on"); err != nil {
		t.Fatalf("ModeOffline on failed: %v", err)
	}
	if _, err := applyTUIRuleMode(dataDir, tui.ModeGuardrail, ""); err != nil {
		t.Fatalf("ModeGuardrail failed: %v", err)
	}
	if isOfflineMode(dataDir) {
		t.Fatal("expected OFFLINE sentinel removed when returning to Guardrail")
	}
}

func TestCmdStoreStatusAnswersCreatorC1ToC3(t *testing.T) {
	t.Setenv("NEKTAR_ISOLATED_DAEMON", "1")
	dir := t.TempDir()
	out := captureOutput(t, func() {
		if err := cmdStore([]string{"status", "-data-dir", dir, "-network", "memory"}); err != nil {
			t.Fatalf("cmdStore status failed: %v", err)
		}
	})
	for _, want := range []string{"(C1)", "(C2)", "(C3)", "Selective-disclosure"} {
		if !strings.Contains(out, want) {
			t.Fatalf("expected `nektar store status` output to contain %q, got:\n%s", want, out)
		}
	}
}

func TestCmdStatusInteractiveAndLineFlags(t *testing.T) {
	t.Setenv("NEKTAR_NO_TTY", "1")
	t.Setenv("NEKTAR_FORCE_TTY", "")
	t.Setenv("NEKTAR_ISOLATED_DAEMON", "1")

	if err := cmdStatus([]string{"-i", "--json"}); err == nil || !strings.Contains(err.Error(), "cannot combine") {
		t.Fatalf("expected incompatible flag error for `status -i --json`, got: %v", err)
	}
	if err := cmdStatus([]string{"--line", "--json"}); err == nil || !strings.Contains(err.Error(), "cannot combine") {
		t.Fatalf("expected incompatible flag error for `status --line --json`, got: %v", err)
	}
	if err := cmdStatus([]string{"-i", "--no-anim"}); err == nil || !strings.Contains(err.Error(), "TTY") {
		t.Fatalf("expected `status -i` to fail fast on non-TTY, got: %v", err)
	}

	out := captureOutput(t, func() {
		if err := cmdStatus([]string{"--line", "-data-dir", t.TempDir(), "-network", "memory"}); err != nil {
			t.Fatalf("cmdStatus --line failed: %v", err)
		}
	})
	if !strings.Contains(out, "nektar") || !strings.Contains(out, "Brain") || !strings.Contains(out, "Rules") {
		t.Fatalf("expected compact 1-line status output, got: %q", out)
	}
	if strings.Count(strings.TrimSpace(out), "\n") != 0 {
		t.Fatalf("expected single-line output from --line, got multi-line:\n%s", out)
	}
}
