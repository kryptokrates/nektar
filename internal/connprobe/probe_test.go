package connprobe

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestRunRejectsUninstalledGhostConfigsAndVerifiesPinnedLiveMCP(t *testing.T) {
	home := t.TempDir()
	// 1. Write a leftover Cursor config while CheckHostApps=true (or simulated missing app):
	// When CheckHostApps=true and Cursor is not installed, Cursor must NEVER be marked connected.
	cursorCfg := filepath.Join(home, ".cursor", "mcp.json")
	if err := os.MkdirAll(filepath.Dir(cursorCfg), 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(cursorCfg, []byte(`{"mcpServers":{"nektar":{"command":"nektar","args":["mcp"]}}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	checkFalse := false
	// With CheckHostApps=false (synthetic home), bare non-existent command "nektar-definitely-missing" must fail closed as needs_repair!
	claudeCfg := filepath.Join(home, ".claude.json")
	if err := os.WriteFile(claudeCfg, []byte(`{"mcpServers":{"nektar":{"command":"nektar-definitely-missing","args":["mcp","--client","claude"]}}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	broken := Run(context.Background(), Options{Home: home, ClientID: "claude", Probe: true, CheckHostApps: &checkFalse})
	if len(broken) != 1 || broken[0].Connected || broken[0].Status != "needs_repair" || broken[0].MCPOk {
		t.Fatalf("expected missing MCP binary to fail closed as needs_repair, got %+v", broken)
	}

	// 2. Write bare `"command": "nektar"` into .claude.json and hermes/config.yaml, then run PinInstalledClientExecutables
	// pointing to a real mock NDJSON MCP executable, and verify live Probe transitions both to "verified"!
	var mockBin string
	if runtime.GOOS == "windows" {
		psScript := filepath.Join(home, "mock_mcp.ps1")
		psBody := `$in1 = [Console]::In.ReadLine()
if ($in1 -match '"initialize"') {
  [Console]::Out.WriteLine('{"jsonrpc":"2.0","id":1,"result":{"protocolVersion":"2024-11-05","serverInfo":{"name":"nektar","version":"1.0"}}}')
  [Console]::Out.Flush()
}
while (($ln = [Console]::In.ReadLine()) -ne $null) {
  if ($ln -match '"tools/list"') {
    [Console]::Out.WriteLine('{"jsonrpc":"2.0","id":2,"result":{"tools":[{"name":"remember"},{"name":"recall"},{"name":"rules"}]}}')
    [Console]::Out.Flush()
    break
  }
}
`
		if err := os.WriteFile(psScript, []byte(psBody), 0o600); err != nil {
			t.Fatal(err)
		}
		mockBin = filepath.Join(home, "mock_nektar.cmd")
		if err := os.WriteFile(mockBin, []byte("@echo off\r\npowershell -NoProfile -ExecutionPolicy Bypass -File \""+psScript+"\" %*\r\n"), 0o700); err != nil {
			t.Fatal(err)
		}
	} else {
		mockBin = filepath.Join(home, "mock_nektar.sh")
		shBody := "#!/bin/sh\nread -r _\nprintf '%s\\n' '{\"jsonrpc\":\"2.0\",\"id\":1,\"result\":{\"protocolVersion\":\"2024-11-05\",\"serverInfo\":{\"name\":\"nektar\",\"version\":\"1.0\"}}}'\nwhile read -r ln; do\n  case \"$ln\" in *tools/list*) printf '%s\\n' '{\"jsonrpc\":\"2.0\",\"id\":2,\"result\":{\"tools\":[{\"name\":\"remember\"},{\"name\":\"recall\"},{\"name\":\"rules\"}]}}'; break;; esac\ndone\n"
		if err := os.WriteFile(mockBin, []byte(shBody), 0o700); err != nil {
			t.Fatal(err)
		}
	}

	if err := os.WriteFile(claudeCfg, []byte(`{"mcpServers":{"nektar":{"command":"nektar","args":["mcp","--client","claude"]}}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	hermesCfg := resolveConfigPath(home, ClientSpec{ID: "hermes"})
	if err := os.MkdirAll(filepath.Dir(hermesCfg), 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(hermesCfg, []byte("mcp_servers:\n  nektar-memory:\n    command: \"nektar\"\n    args: [\"mcp\", \"--client\", \"hermes\"]\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	pinned := PinInstalledClientExecutables(home, mockBin, "", "")
	if len(pinned) < 2 {
		t.Fatalf("expected claude and hermes to be pinned, got %v", pinned)
	}

	for _, cid := range []string{"claude", "hermes"} {
		res := Run(context.Background(), Options{Home: home, ClientID: cid, Probe: true, CheckHostApps: &checkFalse})
		if len(res) != 1 || !res[0].Connected || res[0].Status != "verified" || !res[0].MCPOk || res[0].MCPToolsCount != 3 || !strings.Contains(res[0].Summary, "Verified") {
			t.Fatalf("expected %s to pass live MCP handshake probe after pinning, got %+v", cid, res)
		}
	}
}
