package glasswall

import (
	"slices"
	"strings"
	"testing"
)

func TestGlassWallCrownJewelForcesStrict(t *testing.T) {
	cfg := NewDefaultConfig()
	if err := cfg.SetMode("claude", "myproj", ModeGuardrail); err != nil {
		t.Fatal(err)
	}

	crownJewels := []struct {
		tool   string
		target string
	}{
		{"wallet_spend", "send 500 sats"},
		{"export", "space-backup.zip"},
		{"authority", "owner-policy"},
		{"locked_vault", "secret-note"},
		{"file_read", "notes/max.md [!LOCK]"},
		{"file_read", "/home/alice/.nektar/main/wallet/wallet.sqlite"},
		{"file_read", "/home/alice/.nektar/main/nektar.sqlite"},
		{"file_read", "/home/alice/.nektar-memory/main/nektar-memory.sqlite"},
		{"file_read", "bsecret://STRIPE_KEY"},
		{"file_read", "identity.json"},
	}
	for _, tc := range crownJewels {
		if !IsCrownJewelAction(tc.tool, tc.target) {
			t.Errorf("IsCrownJewelAction(%q, %q) = false, want true", tc.tool, tc.target)
		}
		got := ResolveEffectiveModeForAction(cfg, ActionModeRequest{
			Agent:       "claude-code",
			Space:       "myproj",
			ToolClass:   tc.tool,
			Target:      tc.target,
			CLIFallback: ModeGuardrail,
			CLIExplicit: true,
		})
		if got != ModeStrict {
			t.Errorf("ResolveEffectiveModeForAction(%q, %q) = %q, want %q even under explicit guardrail", tc.tool, tc.target, got, ModeStrict)
		}
	}

	// Normal dev command under claude guardrail stays guardrail.
	if got := ResolveEffectiveModeForAction(cfg, ActionModeRequest{
		Agent:       "claude-code",
		Space:       "myproj",
		ToolClass:   "shell",
		Target:      "go test ./...",
		CLIFallback: ModeGuardrail,
		CLIExplicit: true,
	}); got != ModeGuardrail {
		t.Fatalf("normal dev shell under claude guardrail = %q, want %q", got, ModeGuardrail)
	}
}

func TestProtectedStatePatternsIncludeMainSQLiteDBs(t *testing.T) {
	pats := ProtectedStatePatterns()
	for _, must := range []string{
		"/.nektar/main/nektar.sqlite",
		"/.nektar/test/nektar.sqlite",
		"/.nektar-memory/main/nektar-memory.sqlite",
		"/.nektar-memory/test/nektar-memory.sqlite",
		"/.nektar/glass-wall.json",
		"/.nektar/glass-wall-learned.json",
	} {
		if !slices.Contains(pats, must) {
			t.Errorf("ProtectedStatePatterns() missing %q", must)
		}
	}
}

func TestCompileAllowToolRuleEmbedsAllBypassGuards(t *testing.T) {
	compiled, err := CompileAllowToolRule(AllowRuleSpec{
		Agent:     "claude-code",
		Space:     "myproj",
		ToolClass: "shell",
		Prefix:    "git status",
	})
	if err != nil {
		t.Fatalf("CompileAllowToolRule: %v", err)
	}
	if len(compiled.RuleClauses) < 2 {
		t.Fatalf("expected 2 compiled clauses, got %d", len(compiled.RuleClauses))
	}
	prefixClause := compiled.RuleClauses[1]
	for _, must := range []string{
		`!:string:contains(T, "\n")`,
		`!:string:contains(T, "\x0d")`,
		`!:string:contains(T, "(")`,
		`!:string:contains(T, ")")`,
		`!:string:contains(T, "<")`,
		`!:string:contains(T, ">")`,
		`!:string:contains(T, "core.pager=")`,
		`!:string:contains(T, "core.sshcommand=")`,
		`!:string:contains(T, "core.fsmonitor=")`,
		`!:string:contains(T, "core.hookspath=")`,
		`!:string:contains(T, "--ext-diff")`,
		`!:string:contains(T, "--receive-pack")`,
		`!:string:contains(T, "--git-dir")`,
		`!:string:contains(T, "--work-tree")`,
		`!:string:contains(T, "--force")`,
		`!:string:contains(T, " -c=")`,
		`!:string:contains(T, " -e=")`,
	} {
		if !strings.Contains(prefixClause, must) {
			t.Errorf("compiled allow_tool clause missing guard %s\nclause=%s", must, prefixClause)
		}
	}
}
