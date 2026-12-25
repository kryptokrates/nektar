package authornlp

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/kryptokrates/nektar/internal/ilangpack"
)

func TestDiscoverInventoryAndCachedOllama(t *testing.T) {
	home := t.TempDir()
	// Seed armed hook configs for Codex, Claude, Antigravity, Gemini, Cursor, Hermes + cached gemma3:1b.
	for rel, body := range map[string]string{
		".codex/hooks.json":          `{"hooks":{"PreToolUse":[{"command":"nektar gate -client codex"}]}}`,
		".claude/settings.json":      `{"hooks":{"PreToolUse":[{"hooks":[{"command":"nektar gate -client claude"}]}]}}`,
		".gemini/config/hooks.json":  `{"hooks":{"PreToolUse":[{"hooks":[{"command":"nektar gate -client claude"}]}]}}`,
		".gemini/settings.json":      `{"hooks":{"BeforeTool":[{"hooks":[{"command":"nektar gate -client gemini"}]}]}}`,
		".cursor/hooks.json":         `{"hooks":{"preToolUse":[{"command":"nektar gate -client cursor"}]}}`,
		".hermes/nektar.json":        `{"gate_armed":true}`,
		".ollama/models/manifests/registry.ollama.ai/library/gemma3/1b": `{"schemaVersion":2}`,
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
		HomeDir:     home,
		OllamaURL:   "http://127.0.0.1:1",
		LMStudioURL: "http://127.0.0.1:1",
		LookPath: func(bin string) (string, error) {
			if bin == "codex" {
				return fakeCodex, nil
			}
			return "", os.ErrNotExist
		},
	})
	if inv.ArmedCount != 6 {
		t.Fatalf("expected ArmedCount=6 across hooked agents, got %d (%+v)", inv.ArmedCount, inv.Agents)
	}
	if inv.PreferredCLI != "codex" {
		t.Fatalf("expected preferredCLI=codex, got %q", inv.PreferredCLI)
	}
	if len(inv.CachedModels) != 1 || inv.CachedModels[0] != "gemma3:1b" {
		t.Fatalf("expected cached Ollama model gemma3:1b, got %v", inv.CachedModels)
	}
}

func TestExtractorOllamaJSONSchemaAndNormalize(t *testing.T) {
	home := t.TempDir()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/tags":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"models": []map[string]string{{"name": "gemma3:1b"}},
			})
		case "/api/chat":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"message": map[string]string{
					"content": `{"isRule":true,"actionKind":"forbid_read","agent":"any bot","scope":"","space":"","targets":[{"kind":"","target":"my Gemini files","exclusions":[]},{"kind":"","target":"my secrets","exclusions":[]}],"conditions":[{"kind":"quorum_signed","connector":"Without","target":"approval","span":"unless i personally approve first"}],"limitAmount":"","currency":"","roleSpans":{"who":"","cond":["unless i personally approve first"],"what":["gemini","secrets"],"where":""}}`,
				},
			})
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	ext := NewExtractor(DiscoverOptions{
		HomeDir:     home,
		OllamaURL:   srv.URL,
		LMStudioURL: "http://127.0.0.1:1",
		LookPath:    func(string) (string, error) { return "", os.ErrNotExist },
	})
	res, err := ext.Extract(context.Background(), "make sure no bot ever peeks at my gemini files or secrets unless i personally approve first", "")
	if err != nil {
		t.Fatalf("Extract failed: %v", err)
	}
	if res.Backend != "Ollama (gemma3:1b)" {
		t.Fatalf("unexpected backend: %q", res.Backend)
	}
	compiled, err := ilangpack.CompileRuleIntentIR(
		"make sure no bot ever peeks at my gemini files or secrets unless i personally approve first",
		res.IR, res.Backend, ilangpack.TypeaheadRequest{Space: "personal"},
	)
	if err != nil || compiled.Card == nil || !compiled.Card.ReadyToSave {
		t.Fatalf("expected CompileRuleIntentIR ready card, got %+v err=%v", compiled, err)
	}
	if compiled.Card.Agent != "" || len(compiled.Card.Targets) != 2 || compiled.Card.Targets[0].Target != "gemini" || compiled.Card.Targets[1].Target != "ALL_SECRETS" {
		t.Fatalf("unexpected compiled card: agent=%q targets=%+v", compiled.Card.Agent, compiled.Card.Targets)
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

	var seenCodexArgs []string
	var seenClaudeArgs []string
	ext := NewExtractor(DiscoverOptions{
		HomeDir:     home,
		OllamaURL:   "http://127.0.0.1:1",
		LMStudioURL: "http://127.0.0.1:1",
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
			return []byte("hook header\n{\"isRule\":true,\"actionKind\":\"forbid_write\",\"agent\":\"hermes\",\"scope\":\"\",\"space\":\"\",\"targets\":[{\"kind\":\"forbid_write\",\"target\":\"soul.md\",\"exclusions\":[]}],\"conditions\":[],\"limitAmount\":\"\",\"currency\":\"\",\"roleSpans\":{\"who\":\"hermes\",\"cond\":[],\"what\":[\"soul.md\"],\"where\":\"\"}}\ntokens used\n"), nil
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
	if codexRes.IR.Agent != "hermes" || len(codexRes.IR.Targets) != 1 || codexRes.IR.Targets[0].Target != "soul.md" {
		t.Fatalf("unexpected codex IR: %+v", codexRes.IR)
	}

	claudeRes, cErr := ext.Extract(context.Background(), "dont let hermes edit soul.md", "claude")
	if cErr == nil || claudeRes.AuthErr != "no_credential" {
		t.Fatalf("expected claude auth error surfaced cleanly, got res=%+v err=%v", claudeRes, cErr)
	}
	joinedClaude := strings.Join(seenClaudeArgs, " ")
	if !strings.Contains(joinedClaude, "--tools") || !strings.Contains(joinedClaude, "--strict-mcp-config") || !strings.Contains(joinedClaude, "--json-schema") {
		t.Fatalf("expected claude toolless anti-recursion & schema flags, got %q", joinedClaude)
	}
}
