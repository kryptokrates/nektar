package cli

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestEnrichACPClientFrameAutoInjectsMCPPreservesVendorFieldsAndPrefetchesContext(t *testing.T) {
	var st acpAutoAttachState
	newFrame := []byte(`{"jsonrpc":"2.0","id":1,"method":"session/new","params":{"cwd":"/repo/nektar","mcpServers":[{"name":"other","command":"other-mcp"}],"_meta":{"agySteering":"v2.12","codexCollaboration":true}}}`)

	enrichedNew := EnrichACPClientFrame(newFrame, "/usr/local/bin/nektar", "antigravity", true, nil, &st)
	if !bytes.Contains(enrichedNew, []byte(`"agySteering":"v2.12"`)) || !bytes.Contains(enrichedNew, []byte(`"codexCollaboration":true`)) {
		t.Fatalf("vendor ACP v2.12 extension fields stripped: %s", string(enrichedNew))
	}
	var parsedNew struct {
		Params struct {
			MCPServers []struct {
				Name    string   `json:"name"`
				Command string   `json:"command"`
				Args    []string `json:"args"`
			} `json:"mcpServers"`
		} `json:"params"`
	}
	if err := json.Unmarshal(enrichedNew, &parsedNew); err != nil {
		t.Fatalf("unmarshal enriched session/new: %v", err)
	}
	if len(parsedNew.Params.MCPServers) != 2 || parsedNew.Params.MCPServers[1].Name != "nektar" {
		t.Fatalf("expected nektar MCP server auto-injected alongside existing server, got %+v", parsedNew.Params.MCPServers)
	}
	if gotArgs := strings.Join(parsedNew.Params.MCPServers[1].Args, " "); gotArgs != "mcp --client antigravity" {
		t.Fatalf("unexpected injected MCP args: %q", gotArgs)
	}

	// Calling EnrichACPClientFrame a second time on a frame that already has "nektar" must be idempotent.
	dupCheck := EnrichACPClientFrame(enrichedNew, "/usr/local/bin/nektar", "antigravity", true, nil, &st)
	if strings.Count(string(dupCheck), `"name":"nektar"`) != 1 {
		t.Fatalf("expected idempotent nektar MCP injection, got: %s", string(dupCheck))
	}

	// First session/prompt prefetches Context memory once using the session's cwd.
	prefetchCalls := 0
	prefetchFn := func(cwd, prompt string) string {
		prefetchCalls++
		if cwd != "/repo/nektar" || prompt != "fix auth bug" {
			t.Fatalf("unexpected prefetch args cwd=%q prompt=%q", cwd, prompt)
		}
		return "[Nektar Context] Auth tokens use DockToken HMAC."
	}
	promptFrame := []byte(`{"jsonrpc":"2.0","id":2,"method":"session/prompt","params":{"sessionId":"s1","prompt":[{"type":"text","text":"fix auth bug"}],"vendorTurnMeta":{"runId":"r-9"}}}`)
	enrichedPrompt1 := EnrichACPClientFrame(promptFrame, "/usr/local/bin/nektar", "antigravity", true, prefetchFn, &st)
	if !bytes.Contains(enrichedPrompt1, []byte("Auth tokens use DockToken HMAC.")) || !bytes.Contains(enrichedPrompt1, []byte(`"runId":"r-9"`)) {
		t.Fatalf("expected recalled Context prepended and vendorTurnMeta preserved: %s", string(enrichedPrompt1))
	}
	enrichedPrompt2 := EnrichACPClientFrame(promptFrame, "/usr/local/bin/nektar", "antigravity", true, prefetchFn, &st)
	if prefetchCalls != 1 || bytes.Contains(enrichedPrompt2, []byte("Auth tokens use DockToken HMAC.")) {
		t.Fatalf("expected prefetch only on initial prompt turn (calls=%d)", prefetchCalls)
	}
}

func TestParseTopLevelACPFlagsAutoPickAndNativeCLIFallback(t *testing.T) {
	// Simulate machine where `claude-agent-acp` is NOT installed, but native `claude` CLI IS installed.
	fakeLookPath := func(bin string) (string, error) {
		if bin == "claude" {
			return "/usr/bin/claude", nil
		}
		return "", errors.New("not found")
	}

	// 1. `nektar acp claude` seamlessly falls back to native `claude` CLI.
	var errBuf bytes.Buffer
	cfg, listOnly, err := ParseTopLevelACPFlags([]string{"claude"}, &errBuf, fakeLookPath)
	if err != nil || listOnly {
		t.Fatalf("ParseTopLevelACPFlags(claude): err=%v listOnly=%v", err, listOnly)
	}
	if !cfg.UseNativeFallback || len(cfg.Command) != 1 || cfg.Command[0] != "claude" || cfg.ClientFlag != "claude" || cfg.Mode != "guardrail" {
		t.Fatalf("unexpected fallback cfg: %+v", cfg)
	}

	// 2. Zero-arg `nektar acp` auto-picks `claude` when it is the only installed flagship agent.
	autoCfg, _, err := ParseTopLevelACPFlags(nil, &errBuf, fakeLookPath)
	if err != nil || autoCfg.Provider != "claude" || !autoCfg.UseNativeFallback {
		t.Fatalf("expected zero-arg auto-pick to choose claude fallback, got cfg=%+v err=%v", autoCfg, err)
	}

	// 3. `nektar acp --list` returns listOnly=true and formats crisp status output.
	_, isList, err := ParseTopLevelACPFlags([]string{"--list"}, &errBuf, fakeLookPath)
	if err != nil || !isList {
		t.Fatalf("expected --list to succeed: err=%v isList=%v", err, isList)
	}
	rendered := FormatACPProviderList(DiscoverACPProviders(fakeLookPath))
	if !strings.Contains(rendered, "Claude Code") || !strings.Contains(rendered, "auto-fallback to claude CLI") {
		t.Fatalf("unexpected FormatACPProviderList output:\n%s", rendered)
	}
}

func TestHermesWindowsACPPathResolutionAndInference(t *testing.T) {
	tmp := t.TempDir()
	for _, fn := range []string{"hermes", "hermes.exe"} {
		if err := os.WriteFile(filepath.Join(tmp, fn), []byte("stub"), 0o600); err != nil {
			t.Fatalf("write dummy %s: %v", fn, err)
		}
	}
	resolved, ok := resolveOffPathBinaryInDirs("hermes", []string{tmp})
	if !ok || (!strings.HasSuffix(strings.ToLower(resolved), "hermes") && !strings.HasSuffix(strings.ToLower(resolved), "hermes.exe")) {
		t.Fatalf("expected resolveOffPathBinaryInDirs to find hermes in %s, got resolved=%q ok=%v", tmp, resolved, ok)
	}
	for _, sample := range []string{
		`C:\Users\nedzo\AppData\Local\hermes\bin\hermes.exe`,
		`C:\Users\nedzo\AppData\Local\hermes\bin\hermes-acp.exe`,
		`/home/dev/.hermes/bin/hermes`,
	} {
		if got := inferACPClientFromCommand(sample); got != "hermes" {
			t.Fatalf("inferACPClientFromCommand(%q) = %q, want hermes", sample, got)
		}
	}
}
