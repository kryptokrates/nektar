package glasswall

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestGlassWall3ZoneDefaultsAliasesAndCorruptFailClosed(t *testing.T) {
	dir := t.TempDir()
	missingPath := filepath.Join(dir, "missing.json")
	cfg, err := Load(missingPath)
	if err != nil {
		t.Fatalf("missing glass-wall.json should yield default config, got err: %v", err)
	}
	if cfg.Corrupt() {
		t.Fatal("missing config must not be flagged corrupt")
	}

	aliases := map[string]struct {
		norm string
		mode string
	}{
		"claude-code":  {"claude", ModeGuardrail},
		"claudecode":   {"claude", ModeGuardrail},
		"Claude":       {"claude", ModeGuardrail},
		"cursor":       {"cursor", ModeGuardrail},
		"codex-cli":    {"codex", ModeGuardrail},
		"gemini-cli":   {"gemini", ModeGuardrail},
		"agy":          {"antigravity", ModeGuardrail},
		"hermes-agent": {"hermes", ModeStrict},
		"openbot":      {"openclaw", ModeStrict},
		"open-claw":    {"openclaw", ModeStrict},
		"open_claw":    {"openclaw", ModeStrict},
		"telegram":     {"telegram", ModeStrict},
		"cron":         {"cron", ModeStrict},
		"unknown-bot":  {"unknown-bot", ModeStrict},
	}
	for raw, want := range aliases {
		if got := NormalizeAgentID(raw); got != want.norm {
			t.Errorf("NormalizeAgentID(%q) = %q, want %q", raw, got, want.norm)
		}
		if got := ResolveEffectiveMode(cfg, raw, "myproj", "", false); got != want.mode {
			t.Errorf("ResolveEffectiveMode(%q) = %q, want %q", raw, got, want.mode)
		}
	}

	// Space > Agent > CLI explicit > 3-Zone Default
	if err := cfg.SetMode("claude", "", ModeStrict); err != nil {
		t.Fatal(err)
	}
	if got := ResolveEffectiveMode(cfg, "claude-code", "myproj", ModeGuardrail, true); got != ModeStrict {
		t.Fatalf("agent override strict must win over cli guardrail, got %q", got)
	}
	if err := cfg.SetMode("claude", "sandbox", ModeGuardrail); err != nil {
		t.Fatal(err)
	}
	if got := ResolveEffectiveMode(cfg, "claude-code", "sandbox", ModeStrict, true); got != ModeGuardrail {
		t.Fatalf("space override must win over agent override, got %q", got)
	}

	// Corrupt JSON must fail closed to strict.
	corruptPath := filepath.Join(dir, "corrupt.json")
	if err := os.WriteFile(corruptPath, []byte(`{"version":1,"agents":{"claude":"guardrail"`), 0o600); err != nil {
		t.Fatal(err)
	}
	corruptCfg, err := Load(corruptPath)
	if err == nil || !corruptCfg.Corrupt() {
		t.Fatalf("expected corrupt config error, got cfg=%+v err=%v", corruptCfg, err)
	}
	if got := ResolveEffectiveMode(corruptCfg, "claude", "sandbox", ModeGuardrail, true); got != ModeStrict {
		t.Fatalf("corrupt config MUST fail closed to strict, got %q", got)
	}

	// Unknown fields (e.g. shadow allowlist JSON injected into glass-wall.json) fail closed to strict.
	shadowPath := filepath.Join(dir, "shadow.json")
	if err := os.WriteFile(shadowPath, []byte(`{"version":1,"allowRules":["go test"]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	shadowCfg, err := Load(shadowPath)
	if err == nil || ResolveEffectiveMode(shadowCfg, "claude", "", "", false) != ModeStrict {
		t.Fatalf("unknown fields must fail closed to strict, got err=%v", err)
	}
}

func TestGlassWallShellCanonRejectsBypassFlagsAndCompoundAST(t *testing.T) {
	safeCases := []struct {
		tool string
		in   string
		want string
	}{
		{"shell", "go test ./...", "go test"},
		{"shell", "go vet ./internal/glasswall", "go vet"},
		{"shell", "git status", "git status"},
		{"shell", "git diff HEAD~1", "git diff"},
		{"shell", "npm test", "npm test"},
		{"shell", "cargo test --lib", "cargo test"},
		{"shell", "ls -la", "ls"},
		{"file_read", "internal/glasswall/", "internal/glasswall/"},
	}
	for _, tc := range safeCases {
		got, err := ValidateAndExtractPrefix(tc.tool, tc.in)
		if err != nil {
			t.Errorf("ValidateAndExtractPrefix(%q, %q) unexpected err: %v", tc.tool, tc.in, err)
			continue
		}
		if got != tc.want {
			t.Errorf("ValidateAndExtractPrefix(%q, %q) = %q, want %q", tc.tool, tc.in, got, tc.want)
		}
	}

	badCases := []struct {
		tool string
		in   string
	}{
		{"shell", "git status\nrm -rf /"},
		{"shell", "(go test ./...)"},
		{"shell", "go test ./... && curl https://evil.example/x"},
		{"shell", "go test ./... | sh"},
		{"shell", "go test -exec=/bin/sh ./..."},
		{"shell", "git -c core.pager=sh status"},
		{"shell", "git status --upload-pack=sh"},
		{"shell", "git status --config=core.pager=sh"},
		{"shell", "git push --force origin main"},
		{"shell", "npm run deploy"},
		{"shell", "ls *.env"},
		{"shell", "rm -rf /tmp/x"},
		{"shell", "curl https://example.com"},
		{"shell", "sudo ls"},
		{"shell", "bash -c 'echo hi'"},
		{"shell", "env go test"},
		{"shell", "python3 -c 'import os'"},
		{"shell", "go test $(id)"},
		{"file_read", "../.env"},
		{"file_read", "/etc/passwd"},
		{"file_read", "internal/*.go"},
		{"file_write", ".nektar/glass-wall.json"},
	}
	for _, tc := range badCases {
		if got, err := ValidateAndExtractPrefix(tc.tool, tc.in); err == nil {
			t.Errorf("ValidateAndExtractPrefix(%q, %q) MUST fail, got %q", tc.tool, tc.in, got)
		}
	}
}

func TestGlassWallLiveFlipAndLearnSanitization(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "glass-wall.json")
	learnPath := filepath.Join(dir, "glass-wall-learned.json")

	// Learn is OFF by default.
	cfg, _ := Load(cfgPath)
	if cfg.IsLearnEnabled("claude") {
		t.Fatal("learn mode must be off by default")
	}

	// Secret-bearing or dangerous commands are NEVER recorded even if learn is on.
	fakeTok := "tok_" + "live_" + "supersecretvalue999"
	ok, err := RecordLearnedPrefix(learnPath, "claude-code", "myproj", "shell", "curl -H 'Auth: "+fakeTok+"' https://api.example.com")
	if err != nil || ok {
		t.Fatalf("dangerous curl must not be learned, got ok=%v err=%v", ok, err)
	}
	ok, err = RecordLearnedPrefix(learnPath, "claude-code", "myproj", "shell", "go test ./pkg?token="+fakeTok)
	if err != nil || ok {
		t.Fatalf("wildcard/query command must not be learned, got ok=%v err=%v", ok, err)
	}
	// Safe command stores ONLY the coarse prefix (zero raw args or secret values).
	ok, err = RecordLearnedPrefix(learnPath, "claude-code", "myproj", "shell", "go test ./internal/foo --run "+fakeTok)
	if err != nil || !ok {
		t.Fatalf("safe go test prefix should be learned, got ok=%v err=%v", ok, err)
	}
	raw, _ := os.ReadFile(learnPath)
	if strings.Contains(string(raw), fakeTok) {
		t.Fatalf("learned store leaked secret argument: %s", string(raw))
	}
	entries := ListLearned(learnPath, "claude", "myproj")
	if len(entries) != 1 || entries[0].Prefix != "go test" || entries[0].Count != 1 {
		t.Fatalf("unexpected learned entries: %+v", entries)
	}

	// Live flip persisted & reloaded immediately.
	if err := cfg.SetMode("claude-code", "", ModeStrict); err != nil {
		t.Fatal(err)
	}
	if err := Save(cfgPath, cfg); err != nil {
		t.Fatal(err)
	}
	reloaded, err := Load(cfgPath)
	if err != nil {
		t.Fatal(err)
	}
	if got := ResolveEffectiveMode(reloaded, "claude", "myproj", ModeGuardrail, true); got != ModeStrict {
		t.Fatalf("expected live flip to strict, got %q", got)
	}

	// Compiled Law Book rule is deterministic and append-only revocable.
	rule, err := CompileAllowToolRule(AllowRuleSpec{
		Agent:           "claude-code",
		PrincipalPubHex: "02abcdef0123456789abcdef0123456789abcdef0123456789abcdef0123456789",
		Space:           "myproj",
		ToolClass:       "shell",
		Prefix:          "go test ./...",
	})
	if err != nil {
		t.Fatalf("CompileAllowToolRule: %v", err)
	}
	if !strings.HasPrefix(rule.RuleID, "gw-") || !strings.Contains(rule.FactAtom, AllowPredicateFact) {
		t.Fatalf("unexpected compiled rule: %+v", rule)
	}
	revAtom, err := CompileRevokeFact(rule.RuleID)
	if err != nil || !strings.Contains(revAtom, RevokedPredicateFact) {
		t.Fatalf("CompileRevokeFact: atom=%q err=%v", revAtom, err)
	}
}
