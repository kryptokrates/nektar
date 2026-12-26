package authornlp

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/kryptokrates/nektar/internal/ilangpack"
)

func TestDiscoverInventoryConnectedAgentsOnly(t *testing.T) {
	home := t.TempDir()
	for rel, body := range map[string]string{
		".codex/hooks.json":         `{"hooks":{"PreToolUse":[{"command":"nektar gate -client codex"}]}}`,
		".claude/settings.json":     `{"hooks":{"PreToolUse":[{"hooks":[{"command":"nektar gate -client claude"}]}]}}`,
		".gemini/config/hooks.json": `{"hooks":{"PreToolUse":[{"hooks":[{"command":"nektar gate -client claude"}]}]}}`,
		".gemini/settings.json":     `{"hooks":{"BeforeTool":[{"hooks":[{"command":"nektar gate -client gemini"}]}]}}`,
		".cursor/hooks.json":        `{"hooks":{"preToolUse":[{"command":"nektar gate -client cursor"}]}}`,
		".hermes/config.yaml":       "\xef\xbb\xbf" + "hooks:\n  pre_tool_call:\n    - command: \"nektar hook --client hermes\"\n      timeout: 10\n",
	} {
		p := filepath.Join(home, rel)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	fakeCodex := filepath.Join(home, "bin", cmdOrExe("codex"))
	_ = os.MkdirAll(filepath.Dir(fakeCodex), 0o755)
	_ = os.WriteFile(fakeCodex, []byte("stub"), 0o600)

	inv := DiscoverInventory(context.Background(), DiscoverOptions{
		HomeDir: home,
		LookPath: func(bin string) (string, error) {
			if bin == "codex" {
				return fakeCodex, nil
			}
			return "", os.ErrNotExist
		},
	})
	if inv.ArmedCount != 6 || inv.PreferredCLI != "codex" {
		t.Fatalf("unexpected inventory: %+v", inv)
	}
	for _, a := range inv.Agents {
		if a.ID == "ollama" || a.ID == "lmstudio" || a.ID == "decision" {
			t.Fatalf("unexpected legacy local loopback backend in inventory: %+v", a)
		}
	}
}

func TestExtractorRetriesOnceWithPlainEnglishHint(t *testing.T) {
	home := t.TempDir()
	fakeCodex := filepath.Join(home, cmdOrExe("codex"))
	_ = os.WriteFile(fakeCodex, []byte("stub"), 0o600)

	calls := 0
	var retryPrompt string
	ext := NewExtractor(DiscoverOptions{
		HomeDir: home,
		LookPath: func(bin string) (string, error) {
			if bin == "codex" {
				return fakeCodex, nil
			}
			return "", os.ErrNotExist
		},
	})
	ext.RunCLI = func(_ context.Context, _ string, _ string, _ []string, stdin string) ([]byte, error) {
		calls++
		if calls == 1 {
			return []byte(`{"effect":"deny","isRule":true,"zone":"context","space":"","title":"Age block","subjectScope":"all_agents","agents":[],"actionScope":"all_agent_tools","classes":[],"targets":[],"limitAmount":0,"currency":"","conditionGroups":[{"all":[{"kind":"agent_age","negated":false,"op":"ge","field":"","value":"","seconds":0}]}]}`), nil
		}
		retryPrompt = stdin
		return []byte(`{"effect":"deny","isRule":true,"zone":"context","space":"","title":"Age block","subjectScope":"all_agents","agents":[],"actionScope":"all_agent_tools","classes":[],"targets":[],"limitAmount":0,"currency":"","conditionGroups":[{"all":[{"kind":"agent_age","negated":false,"op":"ge","field":"","value":"","seconds":600}]}]}`), nil
	}

	res, err := ext.Extract(context.Background(), "if an agent registered 10 min ago, then block all tool calls", "")
	if err != nil {
		t.Fatalf("Extract failed: %v", err)
	}
	if res.Backend != "Codex CLI (connected)" || calls != 2 || !strings.Contains(retryPrompt, "600") {
		t.Fatalf("expected 1 retry with plain-English 600 hint via Codex CLI, got backend=%q calls=%d prompt=%q", res.Backend, calls, retryPrompt)
	}
	compiled := ilangpack.CompileUniversalSpecToResult("if an agent registered 10 min ago, then block all tool calls", res.Spec, res.Backend, "personal", "en")
	if compiled.Status != "card" || compiled.Card == nil || !compiled.Card.ReadyToSave {
		t.Fatalf("expected ready card, got %+v", compiled)
	}
}

func TestExtractorHookedCLIFlagsAntiRecursion(t *testing.T) {
	home := t.TempDir()
	fakeCodex := filepath.Join(home, cmdOrExe("codex"))
	fakeClaude := filepath.Join(home, exeName("claude"))
	_ = os.WriteFile(fakeCodex, []byte("stub"), 0o600)
	_ = os.WriteFile(fakeClaude, []byte("stub"), 0o600)
	_ = os.MkdirAll(filepath.Join(home, ".claude"), 0o755)
	_ = os.WriteFile(filepath.Join(home, ".claude", ".credentials.json"), []byte(`{"oauthToken":"ok"}`), 0o600)

	var seenCodexArgs, seenClaudeArgs []string
	ext := NewExtractor(DiscoverOptions{
		HomeDir: home,
		LookPath: func(bin string) (string, error) {
			if bin == "codex" {
				return fakeCodex, nil
			}
			if bin == "claude" {
				return fakeClaude, nil
			}
			return "", os.ErrNotExist
		},
	})
	ext.RunCLI = func(_ context.Context, _ string, bin string, args []string, _ string) ([]byte, error) {
		if strings.Contains(bin, "codex") {
			seenCodexArgs = append([]string(nil), args...)
			return []byte("hook header\n{\"effect\":\"deny\",\"isRule\":true,\"zone\":\"context\",\"space\":\"\",\"title\":\"Protect soul.md\",\"subjectScope\":\"agent\",\"agents\":[\"hermes\"],\"actionScope\":\"tool_classes\",\"classes\":[\"file_write\"],\"targets\":[{\"match\":\"contains\",\"pattern\":\"soul.md\",\"exclusions\":[]}],\"limitAmount\":0,\"currency\":\"\",\"conditionGroups\":[]}\ntokens used\n"), nil
		}
		seenClaudeArgs = append([]string(nil), args...)
		return []byte(`{"is_error":true,"api_error":"no_credential","result":"Not logged in"}`), nil
	}

	codexRes, err := ext.Extract(context.Background(), "dont let hermes edit soul.md", "codex")
	if err != nil {
		t.Fatalf("codex Extract failed: %v", err)
	}
	joinedCodex := strings.Join(seenCodexArgs, " ")
	if !strings.Contains(joinedCodex, "features.hooks=false") || !strings.Contains(joinedCodex, "--output-schema") {
		t.Fatalf("expected codex CLI anti-recursion & schema flags, got %q", joinedCodex)
	}
	if len(codexRes.Spec.Agents) != 1 || codexRes.Spec.Agents[0] != "hermes" {
		t.Fatalf("unexpected codex spec: %+v", codexRes.Spec)
	}

	claudeRes, cErr := ext.Extract(context.Background(), "dont let hermes edit soul.md", "claude")
	if cErr == nil || claudeRes.AuthErr != "no_credential" {
		t.Fatalf("expected claude auth error surfaced cleanly, got res=%+v err=%v", claudeRes, cErr)
	}
	joinedClaude := strings.Join(seenClaudeArgs, " ")
	if !strings.Contains(joinedClaude, "--tools") || !strings.Contains(joinedClaude, "--strict-mcp-config") || !strings.Contains(joinedClaude, "--json-schema") {
		t.Fatalf("expected claude toolless anti-recursion & schema flags, got %q", joinedClaude)
	}

	// Verify local loopback backends are rejected outright.
	for _, removed := range []string{"ollama", "lmstudio"} {
		if _, err := ext.Extract(context.Background(), "block rm -rf", removed); err == nil {
			t.Fatalf("expected removed backend %q to be rejected", removed)
		}
	}
}

func TestExtractorHermesUsesValidOneShotFlags(t *testing.T) {
	home := t.TempDir()
	fakeHermes := filepath.Join(home, ".hermes", "bin", exeName("hermes"))
	_ = os.MkdirAll(filepath.Dir(fakeHermes), 0o755)
	_ = os.WriteFile(fakeHermes, []byte("stub"), 0o600)
	_ = os.WriteFile(filepath.Join(home, ".hermes", "nektar.json"), []byte("\xef\xbb\xbf"+`{"gate_armed":true}`), 0o600)

	var seenArgs []string
	ext := NewExtractor(DiscoverOptions{
		HomeDir:  home,
		LookPath: func(string) (string, error) { return "", os.ErrNotExist },
	})
	ext.RunCLI = func(_ context.Context, _ string, _ string, args []string, _ string) ([]byte, error) {
		seenArgs = append([]string(nil), args...)
		return []byte(`{"effect":"deny","isRule":true,"zone":"context","space":"","title":"Time block","subjectScope":"all_agents","agents":[],"actionScope":"all_agent_tools","classes":[],"targets":[],"limitAmount":0,"currency":"","conditionGroups":[{"all":[{"kind":"time_window","negated":false,"op":"eq","field":"local","value":"10:00-14:00","seconds":0}]}]}`), nil
	}
	res, err := ext.Extract(context.Background(), "between 10:00 and 14:00, block all tool calls", "hermes")
	if err != nil {
		t.Fatalf("hermes Extract failed: %v", err)
	}
	joined := strings.Join(seenArgs, " ")
	if !strings.Contains(joined, "-z ") || !strings.Contains(joined, "--ignore-rules") || strings.Contains(joined, " -t") {
		t.Fatalf("unexpected hermes CLI args (must omit -t): %q", joined)
	}
	if res.Backend != "Hermes Agent (connected)" || len(res.Spec.ConditionGroups) != 1 {
		t.Fatalf("unexpected hermes result: %+v", res)
	}
}
