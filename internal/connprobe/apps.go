// Package connprobe verifies real AI client installations, inspects MCP and pre-tool hook
// configurations, pins stable executable paths for GUI/CLI parity, and executes live
// end-to-end MCP JSON-RPC initialize + tools/list and BRC-104 gate self-tests.
package connprobe

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"
)

// ClientSpec declaratively describes one AI client supported by Nektar.
type ClientSpec struct {
	ID              string
	Label           string
	Kind            string // "json" | "codex" | "hermes" | "goose" | "continue" | "openclaw" | "openbot"
	RootKey         string
	Mode            string // "stdio" | "vscode" | "opencode" | "http" | "gemini"
	HooksSupported  bool
	RequiresRestart bool
}

// ConnectionRecord represents the verified connection state of one AI client,
// suitable for reuse across Live, Memory, Rules, and Agents views.
type ConnectionRecord struct {
	ID              string   `json:"id"`
	Label           string   `json:"label"`
	Status          string   `json:"status"` // "verified" | "configured" | "needs_repair" | "available" | "not_installed"
	Connected       bool     `json:"connected"`
	AppInstalled    bool     `json:"appInstalled"`
	AppBinaryPath   string   `json:"appBinaryPath,omitempty"`
	Docked          bool     `json:"docked"`
	ConfigPath      string   `json:"configPath,omitempty"`
	RequiresRestart bool     `json:"requiresRestart,omitempty"`
	MCPTested       bool     `json:"mcpTested"`
	MCPOk           bool     `json:"mcpOk"`
	MCPCommand      string   `json:"mcpCommand,omitempty"`
	MCPToolsCount   int      `json:"mcpToolsCount,omitempty"`
	MCPLatencyMs    int64    `json:"mcpLatencyMs,omitempty"`
	HooksSupported  bool     `json:"hooksSupported"`
	HooksConfigured bool     `json:"hooksConfigured"`
	HooksTested     bool     `json:"hooksTested"`
	HooksOk         bool     `json:"hooksOk"`
	GateTested      bool     `json:"gateTested,omitempty"`
	GateOk          bool     `json:"gateOk,omitempty"`
	LastSeenAt      int64    `json:"lastSeenAt,omitempty"`
	Calls           int64    `json:"calls,omitempty"`
	Summary         string   `json:"summary"`
	Issues          []string `json:"issues,omitempty"`
	TestedAtUnixMs  int64    `json:"testedAtUnixMs,omitempty"`
}

// Options configures Inspect or Probe runs.
type Options struct {
	Home           string
	ClientID       string
	Probe          bool
	CompanionURL   string
	CompanionToken string
	CheckHostApps  *bool // nil => true on real user home, false in isolated temp dirs
}

func AllClientSpecs() []ClientSpec {
	return []ClientSpec{
		{ID: "claude", Label: "Claude Code", Kind: "json", RootKey: "mcpServers", Mode: "stdio", HooksSupported: true},
		{ID: "codex", Label: "Codex", Kind: "codex", Mode: "stdio", HooksSupported: true},
		{ID: "antigravity", Label: "Antigravity", Kind: "json", RootKey: "mcpServers", Mode: "stdio", HooksSupported: true, RequiresRestart: true},
		{ID: "cursor", Label: "Cursor", Kind: "json", RootKey: "mcpServers", Mode: "stdio", HooksSupported: true, RequiresRestart: true},
		{ID: "hermes", Label: "Hermes", Kind: "hermes", Mode: "stdio", HooksSupported: true},
		{ID: "gemini", Label: "Gemini CLI", Kind: "json", RootKey: "mcpServers", Mode: "stdio", HooksSupported: true},
		{ID: "openclaw", Label: "OpenClaw", Kind: "openclaw", Mode: "stdio", RequiresRestart: true},
		{ID: "openbot", Label: "OpenBot", Kind: "openbot", Mode: "stdio", HooksSupported: true, RequiresRestart: true},
		{ID: "claude-desktop", Label: "Claude Desktop", Kind: "json", RootKey: "mcpServers", Mode: "stdio", RequiresRestart: true},
		{ID: "vscode", Label: "VS Code", Kind: "json", RootKey: "servers", Mode: "vscode", RequiresRestart: true},
		{ID: "windsurf", Label: "Windsurf", Kind: "json", RootKey: "mcpServers", Mode: "stdio", RequiresRestart: true},
		{ID: "zed", Label: "Zed", Kind: "json", RootKey: "context_servers", Mode: "stdio", RequiresRestart: true},
		{ID: "opencode", Label: "OpenCode", Kind: "json", RootKey: "mcp", Mode: "opencode"},
		{ID: "goose", Label: "Goose", Kind: "goose", Mode: "stdio", RequiresRestart: true},
		{ID: "copilot", Label: "GitHub Copilot CLI", Kind: "json", RootKey: "mcpServers", Mode: "stdio"},
		{ID: "cline", Label: "Cline", Kind: "json", RootKey: "mcpServers", Mode: "stdio", RequiresRestart: true},
		{ID: "roo-code", Label: "Roo Code", Kind: "json", RootKey: "mcpServers", Mode: "stdio", RequiresRestart: true},
		{ID: "continue", Label: "Continue", Kind: "continue", Mode: "stdio", RequiresRestart: true},
	}
}

func isRealUserHome(home string) bool {
	if strings.TrimSpace(os.Getenv("NEKTAR_ISOLATED_DAEMON")) == "1" {
		return false
	}
	realHome, err := os.UserHomeDir()
	if err != nil || strings.TrimSpace(realHome) == "" || strings.TrimSpace(home) == "" {
		return false
	}
	return strings.EqualFold(filepath.Clean(home), filepath.Clean(realHome))
}

func shouldCheckHostApps(opts Options, home string) bool {
	if opts.CheckHostApps != nil {
		return *opts.CheckHostApps
	}
	return isRealUserHome(home)
}

func resolveAppData(home string) string {
	if isRealUserHome(home) {
		if v := strings.TrimSpace(os.Getenv("APPDATA")); v != "" {
			return v
		}
	}
	return filepath.Join(home, "AppData", "Roaming")
}

func resolveLocalAppData(home string) string {
	if isRealUserHome(home) {
		if v := strings.TrimSpace(os.Getenv("LOCALAPPDATA")); v != "" {
			return v
		}
	}
	return filepath.Join(home, "AppData", "Local")
}

func resolveAntigravityDir(home string) string {
	modern := filepath.Join(home, ".gemini", "config")
	legacy := filepath.Join(home, ".gemini", "antigravity")
	if dirExists(modern) {
		return modern
	}
	if dirExists(legacy) {
		return legacy
	}
	return modern
}

func resolveHermesDir(home string) string {
	if isRealUserHome(home) {
		if envH := strings.TrimSpace(os.Getenv("HERMES_HOME")); envH != "" {
			return envH
		}
	}
	if runtime.GOOS == "windows" {
		cand := filepath.Join(resolveLocalAppData(home), "hermes")
		if dirExists(cand) {
			return cand
		}
	}
	return filepath.Join(home, ".hermes")
}

func resolveConfigPath(home string, sp ClientSpec) string {
	appData := resolveAppData(home)
	switch sp.ID {
	case "claude":
		return filepath.Join(home, ".claude.json")
	case "claude-desktop":
		switch runtime.GOOS {
		case "windows":
			return filepath.Join(appData, "Claude", "claude_desktop_config.json")
		case "darwin":
			return filepath.Join(home, "Library", "Application Support", "Claude", "claude_desktop_config.json")
		default:
			return filepath.Join(home, ".config", "Claude", "claude_desktop_config.json")
		}
	case "cursor":
		return filepath.Join(home, ".cursor", "mcp.json")
	case "vscode":
		switch runtime.GOOS {
		case "windows":
			return filepath.Join(appData, "Code", "User", "mcp.json")
		case "darwin":
			return filepath.Join(home, "Library", "Application Support", "Code", "User", "mcp.json")
		default:
			return filepath.Join(home, ".config", "Code", "User", "mcp.json")
		}
	case "windsurf":
		return filepath.Join(home, ".codeium", "windsurf", "mcp_config.json")
	case "zed":
		if runtime.GOOS == "windows" {
			return filepath.Join(appData, "Zed", "settings.json")
		}
		return filepath.Join(home, ".config", "zed", "settings.json")
	case "cline":
		standalone := filepath.Join(home, ".cline", "data", "settings", "cline_mcp_settings.json")
		if fileExists(standalone) || dirExists(filepath.Dir(standalone)) {
			return standalone
		}
		if runtime.GOOS == "windows" {
			return filepath.Join(appData, "Code", "User", "globalStorage", "saoudrizwan.claude-dev", "settings", "cline_mcp_settings.json")
		}
		if runtime.GOOS == "darwin" {
			return filepath.Join(home, "Library", "Application Support", "Code", "User", "globalStorage", "saoudrizwan.claude-dev", "settings", "cline_mcp_settings.json")
		}
		return filepath.Join(home, ".config", "Code", "User", "globalStorage", "saoudrizwan.claude-dev", "settings", "cline_mcp_settings.json")
	case "roo-code":
		if runtime.GOOS == "windows" {
			return filepath.Join(appData, "Code", "User", "globalStorage", "rooveterinaryinc.roo-cline", "settings", "mcp_settings.json")
		}
		if runtime.GOOS == "darwin" {
			return filepath.Join(home, "Library", "Application Support", "Code", "User", "globalStorage", "rooveterinaryinc.roo-cline", "settings", "mcp_settings.json")
		}
		return filepath.Join(home, ".config", "Code", "User", "globalStorage", "rooveterinaryinc.roo-cline", "settings", "mcp_settings.json")
	case "opencode":
		return filepath.Join(home, ".config", "opencode", "opencode.json")
	case "gemini":
		return filepath.Join(home, ".gemini", "settings.json")
	case "antigravity":
		return filepath.Join(resolveAntigravityDir(home), "mcp_config.json")
	case "copilot":
		return filepath.Join(home, ".copilot", "mcp-config.json")
	case "continue":
		return filepath.Join(home, ".continue", "mcpServers", "nektar.yaml")
	case "codex":
		return filepath.Join(home, ".codex", "config.toml")
	case "hermes":
		return filepath.Join(resolveHermesDir(home), "config.yaml")
	case "openclaw":
		return filepath.Join(home, ".openclaw", "openclaw.json")
	case "goose":
		if runtime.GOOS == "windows" {
			winDir := filepath.Join(appData, "Block", "goose", "config")
			if dirExists(winDir) || !dirExists(filepath.Join(home, ".config", "goose")) {
				return filepath.Join(winDir, "config.yaml")
			}
		}
		return filepath.Join(home, ".config", "goose", "config.yaml")
	case "openbot":
		return filepath.Join(home, ".nektar", "openbot-mcp.json")
	default:
		return ""
	}
}

func exeSuffix() string {
	if runtime.GOOS == "windows" {
		return ".exe"
	}
	return ""
}

func cmdSuffix() string {
	if runtime.GOOS == "windows" {
		return ".cmd"
	}
	return ""
}

func firstHostMatch(bins, diskPaths, globs []string) string {
	for _, b := range bins {
		if b == "" {
			continue
		}
		if p, err := exec.LookPath(b); err == nil && strings.TrimSpace(p) != "" {
			return p
		}
	}
	for _, p := range diskPaths {
		if p == "" {
			continue
		}
		if st, err := os.Stat(p); err == nil {
			if !st.IsDir() || (runtime.GOOS == "darwin" && strings.HasSuffix(strings.ToLower(p), ".app")) {
				return p
			}
		}
	}
	for _, g := range globs {
		if g == "" {
			continue
		}
		matches, _ := filepath.Glob(g)
		for _, m := range matches {
			if st, err := os.Stat(m); err == nil && !st.IsDir() {
				return m
			}
		}
	}
	return ""
}

func findIDEExtension(home, extPrefix string) string {
	hasHost := false
	for _, id := range []string{"vscode", "cursor", "windsurf", "antigravity"} {
		if ResolveHostAppPath(home, id) != "" {
			hasHost = true
			break
		}
	}
	if !hasHost {
		return ""
	}
	for _, dir := range []string{
		filepath.Join(home, ".vscode", "extensions"),
		filepath.Join(home, ".cursor", "extensions"),
		filepath.Join(home, ".windsurf", "extensions"),
	} {
		if m, _ := filepath.Glob(filepath.Join(dir, extPrefix+"*")); len(m) > 0 {
			return m[0]
		}
	}
	return ""
}

// ResolveHostAppPath returns the actual installed application or CLI binary path for clientID,
// or empty string if the client is not installed on this machine.
func ResolveHostAppPath(home, clientID string) string {
	if strings.TrimSpace(home) == "" {
		home, _ = os.UserHomeDir()
	}
	appData := resolveAppData(home)
	localApp := resolveLocalAppData(home)
	progFiles := os.Getenv("ProgramFiles")
	if progFiles == "" {
		progFiles = `C:\Program Files`
	}
	es, cs := exeSuffix(), cmdSuffix()

	switch strings.ToLower(strings.TrimSpace(clientID)) {
	case "claude":
		return firstHostMatch([]string{"claude"}, []string{
			filepath.Join(home, ".local", "bin", "claude"+es),
			filepath.Join(appData, "npm", "claude"+cs),
			filepath.Join(localApp, "Programs", "claude", "claude.exe"),
		}, nil)
	case "claude-desktop":
		return firstHostMatch([]string{"claude-desktop"}, []string{
			filepath.Join(localApp, "AnthropicClaude", "claude.exe"),
			filepath.Join(localApp, "Programs", "Claude", "Claude.exe"),
			filepath.Join(progFiles, "Claude", "Claude.exe"),
			"/Applications/Claude.app",
			filepath.Join(home, "Applications", "Claude.app"),
			"/opt/Claude/claude-desktop",
		}, []string{filepath.Join(progFiles, "WindowsApps", "Claude_*", "app", "Claude.exe")})
	case "codex":
		return firstHostMatch([]string{"codex"}, []string{
			filepath.Join(appData, "npm", "codex"+cs),
			filepath.Join(home, ".local", "bin", "codex"+es),
			filepath.Join(localApp, "Microsoft", "WindowsApps", "codex.exe"),
			"/Applications/Codex.app",
		}, []string{filepath.Join(progFiles, "WindowsApps", "OpenAI.Codex_*", "app", "*.exe")})
	case "antigravity":
		return firstHostMatch([]string{"agy", "antigravity"}, []string{
			filepath.Join(localApp, "Programs", "Antigravity", "Antigravity.exe"),
			filepath.Join(localApp, "Programs", "antigravity", "Antigravity.exe"),
			filepath.Join(localApp, "Programs", "Antigravity", "bin", "agy"+cs),
			filepath.Join(progFiles, "Antigravity", "Antigravity.exe"),
			"/Applications/Antigravity.app",
			filepath.Join(home, "Applications", "Antigravity.app"),
			"/opt/Antigravity/antigravity",
		}, nil)
	case "cursor":
		return firstHostMatch([]string{"cursor"}, []string{
			filepath.Join(localApp, "Programs", "cursor", "Cursor.exe"),
			filepath.Join(localApp, "cursor", "Cursor.exe"),
			filepath.Join(progFiles, "Cursor", "Cursor.exe"),
			"/Applications/Cursor.app",
			filepath.Join(home, "Applications", "Cursor.app"),
			"/opt/Cursor/cursor",
		}, nil)
	case "gemini":
		return firstHostMatch([]string{"gemini"}, []string{
			filepath.Join(appData, "npm", "gemini"+cs),
			filepath.Join(home, ".local", "bin", "gemini"+es),
			filepath.Join(home, ".npm-global", "bin", "gemini"+cs),
		}, nil)
	case "hermes":
		hd := resolveHermesDir(home)
		return firstHostMatch([]string{"hermes"}, []string{
			filepath.Join(hd, "hermes-agent", ".hermes", "bin", "hermes"+es),
			filepath.Join(hd, "bin", "hermes"+es),
			filepath.Join(hd, "hermes"+es),
			filepath.Join(home, ".hermes", "bin", "hermes"+es),
			filepath.Join(home, ".local", "bin", "hermes"+es),
		}, nil)
	case "openclaw":
		return firstHostMatch([]string{"openclaw"}, []string{
			filepath.Join(appData, "npm", "openclaw"+cs),
			filepath.Join(home, ".local", "bin", "openclaw"+es),
			filepath.Join(home, ".openclaw", "bin", "openclaw"+es),
		}, nil)
	case "openbot":
		return firstHostMatch([]string{"openbot"}, []string{
			filepath.Join(localApp, "Programs", "OpenBot", "OpenBot.exe"),
			filepath.Join(localApp, "OpenBot", "OpenBot.exe"),
			filepath.Join(progFiles, "OpenBot", "OpenBot.exe"),
			"/Applications/OpenBot.app",
			filepath.Join(home, "Applications", "OpenBot.app"),
		}, nil)
	case "vscode":
		return firstHostMatch([]string{"code"}, []string{
			filepath.Join(localApp, "Programs", "Microsoft VS Code", "Code.exe"),
			filepath.Join(progFiles, "Microsoft VS Code", "Code.exe"),
			"/Applications/Visual Studio Code.app",
			filepath.Join(home, "Applications", "Visual Studio Code.app"),
			"/usr/bin/code",
		}, nil)
	case "windsurf":
		return firstHostMatch([]string{"windsurf"}, []string{
			filepath.Join(localApp, "Programs", "Windsurf", "Windsurf.exe"),
			filepath.Join(progFiles, "Windsurf", "Windsurf.exe"),
			"/Applications/Windsurf.app",
			filepath.Join(home, "Applications", "Windsurf.app"),
		}, nil)
	case "zed":
		return firstHostMatch([]string{"zed"}, []string{
			filepath.Join(localApp, "Programs", "Zed", "Zed.exe"),
			filepath.Join(progFiles, "Zed", "Zed.exe"),
			"/Applications/Zed.app",
			filepath.Join(home, "Applications", "Zed.app"),
		}, nil)
	case "opencode":
		return firstHostMatch([]string{"opencode"}, []string{
			filepath.Join(home, ".opencode", "bin", "opencode"+es),
			filepath.Join(appData, "npm", "opencode"+cs),
			filepath.Join(home, ".local", "bin", "opencode"+es),
		}, nil)
	case "goose":
		return firstHostMatch([]string{"goose"}, []string{
			filepath.Join(localApp, "Block", "goose", "goose.exe"),
			filepath.Join(localApp, "Programs", "Goose", "Goose.exe"),
			"/Applications/Goose.app",
		}, nil)
	case "copilot":
		return firstHostMatch([]string{"copilot", "github-copilot-cli"}, []string{
			filepath.Join(appData, "npm", "copilot"+cs),
			filepath.Join(appData, "npm", "github-copilot-cli"+cs),
		}, nil)
	case "cline":
		if p := firstHostMatch([]string{"cline"}, nil, nil); p != "" {
			return p
		}
		return findIDEExtension(home, "saoudrizwan.claude-dev-")
	case "roo-code":
		return findIDEExtension(home, "rooveterinaryinc.roo-cline-")
	case "continue":
		return findIDEExtension(home, "continue.continue-")
	default:
		return ""
	}
}

type companionSignal struct {
	LastSeenAt int64
	Calls      int64
}

func fetchCompanionSignals(ctx context.Context, companionURL, token string) map[string]companionSignal {
	out := make(map[string]companionSignal)
	base := strings.TrimRight(strings.TrimSpace(companionURL), "/")
	if base == "" {
		base = "http://127.0.0.1:18422"
	}
	if !strings.HasPrefix(base, "http://127.0.0.1:") && !strings.HasPrefix(base, "http://localhost:") {
		return out
	}
	if strings.TrimSpace(token) == "" {
		if h, err := os.UserHomeDir(); err == nil && h != "" {
			if raw, rErr := os.ReadFile(filepath.Join(h, ".nektar-memory", "main", "http-token")); rErr == nil { //nolint:gosec // local companion token
				token = strings.TrimSpace(string(raw))
			}
		}
	}
	pCtx, cancel := context.WithTimeout(ctx, 700*time.Millisecond)
	defer cancel()
	req, err := http.NewRequestWithContext(pCtx, http.MethodGet, base+"/v1/dock/clients", nil)
	if err != nil {
		return out
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	resp, err := (&http.Client{Timeout: 700 * time.Millisecond}).Do(req) //nolint:gosec // strictly loopback URL checked above
	if err != nil {
		return out
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return out
	}
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 512<<10))
	var doc struct {
		Clients []struct {
			ID         string `json:"id"`
			LastSeenAt int64  `json:"lastSeenAt"`
			Calls      int64  `json:"calls"`
		} `json:"clients"`
	}
	if json.Unmarshal(bytes.TrimPrefix(raw, []byte{0xEF, 0xBB, 0xBF}), &doc) == nil {
		for _, c := range doc.Clients {
			if c.LastSeenAt > 0 || c.Calls > 0 {
				out[c.ID] = companionSignal{LastSeenAt: c.LastSeenAt, Calls: c.Calls}
			}
		}
	}
	return out
}

func dirExists(p string) bool {
	st, err := os.Stat(p)
	return err == nil && st.IsDir()
}

func fileExists(p string) bool {
	st, err := os.Stat(p)
	return err == nil && !st.IsDir()
}

func binaryExists(cmd string) bool {
	cmd = strings.TrimSpace(cmd)
	if cmd == "" {
		return false
	}
	if filepath.IsAbs(cmd) || strings.ContainsAny(cmd, `/\`) {
		return fileExists(cmd)
	}
	_, err := exec.LookPath(cmd)
	return err == nil
}
