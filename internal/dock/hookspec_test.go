package dock

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"

	"github.com/speakeasy-api/agenthooks/install"
)

func TestPluginHooksJSONMatchDeclarativeHookSpec(t *testing.T) {
	wantClaude, err := RenderClaudePluginHooksJSON()
	if err != nil {
		t.Fatal(err)
	}
	gotClaude, err := os.ReadFile(filepath.Join("..", "..", ".claude-plugin", "hooks", "hooks.json"))
	if err != nil {
		t.Fatalf("read .claude-plugin/hooks/hooks.json: %v", err)
	}
	gotClaude = bytes.ReplaceAll(gotClaude, []byte("\r\n"), []byte("\n"))
	if !bytes.Equal(wantClaude, gotClaude) {
		t.Fatalf(".claude-plugin/hooks/hooks.json drifted from RenderClaudePluginHooksJSON():\n--- want ---\n%s\n--- got ---\n%s", string(wantClaude), string(gotClaude))
	}

	wantCursor, err := RenderCursorPluginHooksJSON()
	if err != nil {
		t.Fatal(err)
	}
	gotCursor, err := os.ReadFile(filepath.Join("..", "..", ".cursor-plugin", "hooks", "hooks.json"))
	if err != nil {
		t.Fatalf("read .cursor-plugin/hooks/hooks.json: %v", err)
	}
	gotCursor = bytes.ReplaceAll(gotCursor, []byte("\r\n"), []byte("\n"))
	if !bytes.Equal(wantCursor, gotCursor) {
		t.Fatalf(".cursor-plugin/hooks/hooks.json drifted from RenderCursorPluginHooksJSON():\n--- want ---\n%s\n--- got ---\n%s", string(wantCursor), string(gotCursor))
	}
}

func TestDeclarativeHookManifestRendersAll10Providers(t *testing.T) {
	manifest := DeclarativeHookManifest("nektar")
	providers := AllHookProviders()
	if len(providers) != 10 {
		t.Fatalf("expected 10 Tier-1 hook providers, got %d", len(providers))
	}
	for _, p := range providers {
		fsys, err := install.Render(manifest, install.Target{
			Provider: p,
			Scope:    install.ScopeUser,
		})
		if err != nil || fsys == nil {
			t.Fatalf("install.Render(%s) failed: %v", p, err)
		}
		cid := DockClientForProvider(p)
		if back, ok := ProviderForDockClient(cid); !ok || back != p {
			t.Fatalf("round-trip provider mapping failed for %s -> %s -> %s", p, cid, back)
		}
	}
}
