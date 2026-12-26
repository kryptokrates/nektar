package glasswall

import (
	"strings"
	"testing"
)

func TestGlassWall3ZoneDefaultsAliasesAndOverrides(t *testing.T) {
	cfg := NewDefaultConfig()
	if cfg.Corrupt() {
		t.Fatal("default config must not be flagged corrupt")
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
		"devin":        {"devin", ModeGuardrail},
		"windsurf":     {"windsurf", ModeGuardrail},
		"cascade":      {"windsurf", ModeGuardrail},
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

	// Corrupt config flag fails closed to strict.
	corruptCfg := &Config{Version: ConfigVersion, corrupt: true}
	if got := ResolveEffectiveMode(corruptCfg, "claude", "sandbox", ModeGuardrail, true); got != ModeStrict {
		t.Fatalf("corrupt config MUST fail closed to strict, got %q", got)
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

func TestGlassWallRuleCompilationAndRevocation(t *testing.T) {
	cfg := NewDefaultConfig()
	if cfg.IsLearnEnabled("claude") {
		t.Fatal("learn mode must be off by default")
	}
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
