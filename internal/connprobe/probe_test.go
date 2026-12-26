package connprobe

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

func writeMockMCPExecutable(t *testing.T, dir string, failToolCall bool) string {
	t.Helper()
	errFlag := "false"
	if failToolCall {
		errFlag = "true"
	}
	if runtime.GOOS == "windows" {
		psScript := filepath.Join(dir, "mock_mcp_"+errFlag+".ps1")
		psBody := `$in1 = [Console]::In.ReadLine()
if ($in1 -match '"initialize"') {
  [Console]::Out.WriteLine('{"jsonrpc":"2.0","id":1,"result":{"protocolVersion":"2024-11-05","serverInfo":{"name":"nektar","version":"1.0"}}}')
  [Console]::Out.Flush()
}
while (($ln = [Console]::In.ReadLine()) -ne $null) {
  if ($ln -match '"tools/list"') {
    [Console]::Out.WriteLine('{"jsonrpc":"2.0","id":2,"result":{"tools":[{"name":"remember"},{"name":"recall"},{"name":"spaces"},{"name":"rules"}]}}')
    [Console]::Out.Flush()
  } elseif ($ln -match '"tools/call"') {
    [Console]::Out.WriteLine('{"jsonrpc":"2.0","id":3,"result":{"isError":` + errFlag + `,"content":[{"type":"text","text":"ok"}]}}')
    [Console]::Out.Flush()
    break
  }
}
`
		if err := os.WriteFile(psScript, []byte(psBody), 0o600); err != nil {
			t.Fatal(err)
		}
		mockBin := filepath.Join(dir, "mock_nektar_"+errFlag+".cmd")
		if err := os.WriteFile(mockBin, []byte("@echo off\r\npowershell -NoProfile -ExecutionPolicy Bypass -File \""+psScript+"\" %*\r\n"), 0o700); err != nil {
			t.Fatal(err)
		}
		return mockBin
	}
	mockBin := filepath.Join(dir, "mock_nektar_"+errFlag+".sh")
	shBody := "#!/bin/sh\nread -r _\nprintf '%s\\n' '{\"jsonrpc\":\"2.0\",\"id\":1,\"result\":{\"protocolVersion\":\"2024-11-05\",\"serverInfo\":{\"name\":\"nektar\",\"version\":\"1.0\"}}}'\nwhile read -r ln; do\n  case \"$ln\" in\n    *tools/list*) printf '%s\\n' '{\"jsonrpc\":\"2.0\",\"id\":2,\"result\":{\"tools\":[{\"name\":\"remember\"},{\"name\":\"recall\"},{\"name\":\"spaces\"},{\"name\":\"rules\"}]}}' ;;\n    *tools/call*) printf '%s\\n' '{\"jsonrpc\":\"2.0\",\"id\":3,\"result\":{\"isError\":" + errFlag + ",\"content\":[{\"type\":\"text\",\"text\":\"ok\"}]}}'; break ;;\n  esac\ndone\n"
	if err := os.WriteFile(mockBin, []byte(shBody), 0o700); err != nil {
		t.Fatal(err)
	}
	return mockBin
}

func TestRunRejectsUninstalledGhostConfigsAndVerifiesMultiLayerLiveMCP(t *testing.T) {
	home := t.TempDir()
	checkFalse := false

	// 1. Missing MCP binary MUST fail closed as needs_repair (never connected).
	claudeCfg := filepath.Join(home, ".claude.json")
	if err := os.WriteFile(claudeCfg, []byte(`{"mcpServers":{"nektar":{"command":"nektar-definitely-missing","args":["mcp","--client","claude"]}}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	broken := Run(context.Background(), Options{Home: home, ClientID: "claude", Probe: true, CheckHostApps: &checkFalse})
	if len(broken) != 1 || broken[0].Connected || broken[0].Status != "needs_repair" || broken[0].MCPOk {
		t.Fatalf("expected missing MCP binary to fail closed as needs_repair, got %+v", broken)
	}

	// 2. Failing live tools/call MUST fail closed as needs_repair even if initialize + tools/list succeed!
	badCallBin := writeMockMCPExecutable(t, home, true)
	if err := os.WriteFile(claudeCfg, []byte(`{"mcpServers":{"nektar":{"command":"nektar","args":["mcp"]}}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	PinInstalledClientExecutables(home, badCallBin, "", "claude")
	failedCall := Run(context.Background(), Options{Home: home, ClientID: "claude", Probe: true, CheckHostApps: &checkFalse})
	if len(failedCall) != 1 || failedCall[0].Connected || failedCall[0].Status != "needs_repair" || failedCall[0].MCPToolCallOk {
		t.Fatalf("expected failing tools/call to fail closed as needs_repair (zero false positives), got %+v", failedCall)
	}

	// 3. Multi-layer repair + live tools/call verification across Claude Code, Hermes (Desktop + CLI dual dirs),
	// Devin, Antigravity (dual config dirs), Codex, and Claude Desktop (Windows MSIX LocalCache path).
	goodBin := writeMockMCPExecutable(t, home, false)
	if err := os.WriteFile(claudeCfg, []byte(`{"mcpServers":{"nektar":{"command":"nektar","args":["mcp"]}}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS == "windows" {
		msixPkg := filepath.Join(home, "AppData", "Local", "Packages", "Claude_pzs8sxrjxfjjc")
		if err := os.MkdirAll(msixPkg, 0o750); err != nil {
			t.Fatal(err)
		}
		codexPkg := filepath.Join(home, "AppData", "Local", "Packages", "OpenAI.Codex_2p2nqsd0c76g0")
		if err := os.MkdirAll(codexPkg, 0o750); err != nil {
			t.Fatal(err)
		}
		// Verify Windows MSIX surface detection works without touching unreadable Program Files\WindowsApps.
		if p, surfs := ResolveInstalledSurfaces(home, "claude-desktop"); p == "" || len(surfs) == 0 {
			t.Fatalf("expected MSIX Claude Desktop to be detected in Packages\\Claude_*, got path=%q surfs=%v", p, surfs)
		}
		if p, surfs := ResolveInstalledSurfaces(home, "codex"); p == "" || len(surfs) == 0 {
			t.Fatalf("expected MSIX Codex Desktop to be detected in Packages\\OpenAI.Codex_*, got path=%q surfs=%v", p, surfs)
		}
	}

	// Seed Antigravity legacy + modern dirs and Hermes Desktop + CLI dirs with unpinned commands.
	for _, agyDir := range []string{filepath.Join(home, ".gemini", "config"), filepath.Join(home, ".gemini", "antigravity")} {
		if err := os.MkdirAll(agyDir, 0o750); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(agyDir, "mcp_config.json"), []byte(`{"mcpServers":{"nektar":{"command":"nektar","args":["mcp"]}}}`), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	for _, hDir := range []string{filepath.Join(home, "AppData", "Local", "hermes"), filepath.Join(home, ".hermes")} {
		if err := os.MkdirAll(filepath.Join(hDir, "plugins", "nektar"), 0o750); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(hDir, "plugins", "nektar", "__init__.py"), []byte("# plugin\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(hDir, "config.yaml"), []byte("mcp_servers:\n  nektar-memory:\n    command: \"nektar\"\n    args: [\"mcp\"]\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	// EnsureAndPinClients writes missing configs (Devin, Codex, Claude Desktop MSIX + Roaming) and pins bare commands.
	for _, cid := range []string{"claude", "claude-desktop", "codex", "hermes", "devin", "antigravity"} {
		EnsureAndPinClients(home, goodBin, "", cid, true)
		res := Run(context.Background(), Options{Home: home, ClientID: cid, Probe: true, CheckHostApps: &checkFalse})
		if len(res) != 1 || !res[0].Connected || res[0].Status != "verified" || !res[0].MCPOk || !res[0].MCPToolCallOk || res[0].MCPToolsCount != 4 || !strings.Contains(res[0].Summary, "live call") {
			t.Fatalf("expected %s to pass full 4-tool + live tools/call verification, got %+v", cid, res)
		}
	}
}

func TestConnProbeBoundedConcurrencyAndTestnetCompanionSignals(t *testing.T) {
	home := t.TempDir()
	dataDir := filepath.Join(home, "custom-testnet-judge")
	if err := os.MkdirAll(filepath.Join(dataDir, "memory"), 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dataDir, "memory", "http-token"), []byte("testnet-companion-tok\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	credsDir := filepath.Join(home, ".config", "nektar", "creds")
	if err := os.MkdirAll(credsDir, 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(credsDir, "antigravity.cred.json"), []byte(`{"shard":"safety"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	agyDir := filepath.Join(home, ".gemini", "config")
	if err := os.MkdirAll(agyDir, 0o750); err != nil {
		t.Fatal(err)
	}
	goodBin := writeMockMCPExecutable(t, home, false)
	EnsureAndPinClients(home, goodBin, "", "antigravity", true)

	nowSec := time.Now().Unix() - 2
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer testnet-companion-tok" {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"clients": []map[string]any{
				{"id": "antigravity", "lastSeenAt": nowSec, "calls": 7},
			},
		})
	}))
	defer ts.Close()

	// Verify ResolveCompanionEndpoint defaults to :18432 on testnet and reads <dataDir>/memory/http-token.
	defURL, defTok := ResolveCompanionEndpoint(home, dataDir, "testnet", "", "")
	if defURL != "http://127.0.0.1:18432" || defTok != "testnet-companion-tok" {
		t.Fatalf("expected testnet :18432 + dataDir token, got url=%q tok=%q", defURL, defTok)
	}

	checkFalse := false
	records := Run(context.Background(), Options{
		Home:           home,
		DataDir:        dataDir,
		Network:        "testnet",
		CompanionURL:   ts.URL,
		MaxConcurrency: 2,
		CheckHostApps:  &checkFalse,
	})
	if len(records) != len(AllClientSpecs()) {
		t.Fatalf("expected %d records, got %d", len(AllClientSpecs()), len(records))
	}
	var agy *ConnectionRecord
	for i := range records {
		if records[i].ID == "antigravity" {
			agy = &records[i]
			break
		}
	}
	if agy == nil {
		t.Fatal("missing antigravity record")
	}
	if agy.SessionState != "active_turn" || agy.Calls != 7 {
		t.Fatalf("expected active_turn with 7 calls, got session=%q calls=%d", agy.SessionState, agy.Calls)
	}
	if agy.ConfigState != "verified" || agy.BoundRuleSpace != "safety" {
		t.Fatalf("expected configState=verified boundRuleSpace=safety, got config=%q bound=%q", agy.ConfigState, agy.BoundRuleSpace)
	}
}

func TestRunHTTPMCPProbeRealJSONRPCRoundTripAndErrorHandling(t *testing.T) {
	// 1. Plain HTTP 200 non-JSON-RPC endpoint must fail closed (never return hardcoded 9 tools).
	fake200 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"ok":true}`))
	}))
	defer fake200.Close()

	if cnt, ok, _, err := runHTTPMCPProbe(context.Background(), fake200.URL, nil); err == nil || ok || cnt != 0 {
		t.Fatalf("expected non-JSON-RPC HTTP 200 to fail closed, got cnt=%d ok=%v err=%v", cnt, ok, err)
	}

	// 2. Real Streamable-HTTP JSON-RPC initialize -> tools/list -> tools/call round-trip.
	realMCP := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		var req struct {
			ID     int    `json:"id"`
			Method string `json:"method"`
		}
		_ = json.Unmarshal(raw, &req)
		switch req.Method {
		case "initialize":
			w.Header().Set("Mcp-Session-Id", "sess-123")
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"jsonrpc":"2.0","id":1,"result":{"protocolVersion":"2024-11-05"}}`))
		case "tools/list":
			if r.Header.Get("Mcp-Session-Id") != "sess-123" {
				http.Error(w, "missing session id", http.StatusBadRequest)
				return
			}
			w.Header().Set("Content-Type", "text/event-stream")
			_, _ = w.Write([]byte("event: message\ndata: {\"jsonrpc\":\"2.0\",\"id\":2,\"result\":{\"tools\":[{\"name\":\"rules\"},{\"name\":\"adjudicate\"},{\"name\":\"verify\"}]}}\n\n"))
		case "tools/call":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"jsonrpc":"2.0","id":3,"result":{"isError":false,"content":[{"type":"text","text":"{}"}]}}`))
		default:
			http.Error(w, "unknown method", http.StatusBadRequest)
		}
	}))
	defer realMCP.Close()

	cnt, callOK, _, err := runHTTPMCPProbe(context.Background(), realMCP.URL, map[string]string{"X-Test": "1"})
	if err != nil || !callOK || cnt != 3 {
		t.Fatalf("expected 3 tools + verified tool call, got cnt=%d callOK=%v err=%v", cnt, callOK, err)
	}
}

func TestConnProbeFlagsRelativeWorkspaceHooksAndPinsBinarySHA256(t *testing.T) {
	home := t.TempDir()
	checkFalse := false
	goodBin := writeMockMCPExecutable(t, home, false)

	EnsureAndPinClients(home, goodBin, "", "claude", true)
	if err := os.MkdirAll(filepath.Join(home, ".claude"), 0o750); err != nil {
		t.Fatal(err)
	}

	// 1. Workspace-relative hook path (`./scripts/nektar`) must fail closed as needs_repair.
	relHook := `{"hooks":{"PreToolUse":[{"matcher":".*","hooks":[{"type":"command","command":"./scripts/nektar gate -client claude"}]}]}}`
	if err := os.WriteFile(filepath.Join(home, ".claude", "settings.json"), []byte(relHook), 0o600); err != nil {
		t.Fatal(err)
	}
	relRes := Run(context.Background(), Options{Home: home, ClientID: "claude", CheckHostApps: &checkFalse})
	if len(relRes) != 1 || relRes[0].Connected || relRes[0].Status != "needs_repair" || !strings.Contains(strings.Join(relRes[0].Issues, " "), "Workspace-relative hook command") {
		t.Fatalf("expected workspace-relative hook to be flagged needs_repair, got %+v", relRes)
	}

	// 2. Absolute verified hook executable records 16-hex SHA-256 fingerprint.
	absHook := `{"hooks":{"PreToolUse":[{"matcher":".*","hooks":[{"type":"command","command":"` + filepath.ToSlash(goodBin) + ` hook -client claude"}]}]}}`
	if err := os.WriteFile(filepath.Join(home, ".claude", "settings.json"), []byte(absHook), 0o600); err != nil {
		t.Fatal(err)
	}
	okRes := Run(context.Background(), Options{Home: home, ClientID: "claude", Probe: true, CheckHostApps: &checkFalse})
	if len(okRes) != 1 || !okRes[0].Connected || len(okRes[0].HookBinarySHA256) != 16 {
		t.Fatalf("expected verified connection with 16-hex HookBinarySHA256, got %+v", okRes)
	}
}
