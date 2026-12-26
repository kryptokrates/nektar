// Package connprobe verifies real AI client installations across Desktop, IDE, CLI, and 24/7
// assistant layers, inspects and repairs MCP + pre-tool hook configs, and executes strict 4-stage
// live verification (OS surface check, MCP initialize + tools/list + live tools/call, native AI
// CLI diagnostic check, and BRC-104 pre-tool Rules gate check) with zero false positives.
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

	"github.com/kryptokrates/nektar-core/clientcat"
)

// ClientSpec declaratively describes one AI client supported by Nektar.
type ClientSpec struct {
	ID              string
	Label           string
	Layer           string // "Desktop App" | "Desktop & CLI" | "AI IDE" | "Terminal CLI" | "24/7 Assistant"
	TopTier         bool   // Featured in the top most-used connections bar/grid
	Kind            string // "json" | "codex" | "hermes" | "goose" | "continue" | "openclaw" | "openbot"
	RootKey         string
	Mode            string // "stdio" | "vscode" | "opencode" | "http"
	HooksSupported  bool
	RequiresRestart bool
}

// VerificationCheck records one concrete verification step from a live connection test.
type VerificationCheck struct {
	ID     string `json:"id"`     // "host_app" | "mcp_roundtrip" | "client_cli" | "rules_gate"
	Label  string `json:"label"`  // Plain-English check title
	Ok     bool   `json:"ok"`     // Pass/fail
	Detail string `json:"detail"` // Exact evidence (latency, tool count, native CLI output, or error)
}

// ConnectionRecord represents the verified connection state of one AI client,
// suitable for reuse across Live, Memory, Rules, and Agents & Health views.
type ConnectionRecord struct {
	ID                string              `json:"id"`
	Label             string              `json:"label"`
	Layer             string              `json:"layer"`
	TopTier           bool                `json:"topTier"`
	Surfaces          []string            `json:"surfaces,omitempty"`
	Status            string              `json:"status"` // "verified" | "configured" | "needs_repair" | "available" | "not_installed"
	ConfigState       string              `json:"configState,omitempty"`
	SessionState      string              `json:"sessionState,omitempty"` // "active_turn" | "idle_session" | "recent" | "inactive"
	BoundRuleSpace    string              `json:"boundRuleSpace,omitempty"`
	HookBinarySHA256  string              `json:"hookBinarySha256,omitempty"`
	Connected         bool                `json:"connected"`
	AppInstalled      bool                `json:"appInstalled"`
	AppBinaryPath     string              `json:"appBinaryPath,omitempty"`
	Docked            bool                `json:"docked"`
	ConfigPath        string              `json:"configPath,omitempty"`
	RequiresRestart   bool                `json:"requiresRestart,omitempty"`
	MCPTested         bool                `json:"mcpTested"`
	MCPOk             bool                `json:"mcpOk"`
	MCPToolCallOk     bool                `json:"mcpToolCallOk"`
	MCPCommand        string              `json:"mcpCommand,omitempty"`
	MCPToolsCount     int                 `json:"mcpToolsCount,omitempty"`
	MCPLatencyMs      int64               `json:"mcpLatencyMs,omitempty"`
	NativeCheckTested bool                `json:"nativeCheckTested,omitempty"`
	NativeCheckOk     bool                `json:"nativeCheckOk,omitempty"`
	NativeCheckDetail string              `json:"nativeCheckDetail,omitempty"`
	HooksSupported    bool                `json:"hooksSupported"`
	HooksConfigured   bool                `json:"hooksConfigured"`
	HooksTested       bool                `json:"hooksTested"`
	HooksOk           bool                `json:"hooksOk"`
	GateTested        bool                `json:"gateTested,omitempty"`
	GateOk            bool                `json:"gateOk,omitempty"`
	LastSeenAt        int64               `json:"lastSeenAt,omitempty"`
	Calls             int64               `json:"calls,omitempty"`
	Summary           string              `json:"summary"`
	Issues            []string            `json:"issues,omitempty"`
	Checks            []VerificationCheck `json:"checks,omitempty"`
	TestedAtUnixMs    int64               `json:"testedAtUnixMs,omitempty"`
}

// Options configures Inspect or Probe runs.
type Options struct {
	Home           string
	ClientID       string
	Probe          bool
	DataDir        string
	Network        string
	CompanionURL   string
	CompanionToken string
	MaxConcurrency int
	CheckHostApps  *bool // nil => true on real user home, false in isolated temp dirs
}

func AllClientSpecs() []ClientSpec {
	cat := clientcat.All()
	out := make([]ClientSpec, len(cat))
	for i, s := range cat {
		out[i] = ClientSpec{
			ID: s.ID, Label: s.Label, Layer: s.Layer, TopTier: s.TopTier,
			Kind: s.ConfigKind, RootKey: s.RootKey, Mode: s.MCPMode,
			HooksSupported: s.HooksSupported, RequiresRestart: s.RequiresRestart,
		}
	}
	return out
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

func resolveAntigravityDirs(home string) []string {
	modern := filepath.Join(home, ".gemini", "config")
	legacy := filepath.Join(home, ".gemini", "antigravity")
	var out []string
	if dirExists(modern) {
		out = append(out, modern)
	}
	if dirExists(legacy) {
		out = append(out, legacy)
	}
	if len(out) == 0 {
		out = append(out, modern)
	}
	return out
}

func resolveAntigravityDir(home string) string {
	return resolveAntigravityDirs(home)[0]
}

func resolveHermesDirs(home string) []string {
	var out []string
	addUnique := func(p string) {
		if strings.TrimSpace(p) == "" {
			return
		}
		clean := filepath.Clean(p)
		for _, ex := range out {
			if strings.EqualFold(ex, clean) {
				return
			}
		}
		out = append(out, clean)
	}
	if isRealUserHome(home) {
		if envH := strings.TrimSpace(os.Getenv("HERMES_HOME")); envH != "" && dirExists(envH) {
			addUnique(envH)
		}
	}
	if runtime.GOOS == "windows" {
		winH := filepath.Join(resolveLocalAppData(home), "hermes")
		if dirExists(winH) {
			addUnique(winH)
		}
	}
	dotH := filepath.Join(home, ".hermes")
	if dirExists(dotH) || len(out) == 0 {
		addUnique(dotH)
	}
	return out
}

func resolveHermesDir(home string) string {
	return resolveHermesDirs(home)[0]
}

func resolveClaudeDesktopConfigPaths(home string) []string {
	appData := resolveAppData(home)
	localApp := resolveLocalAppData(home)
	switch runtime.GOOS {
	case "windows":
		var out []string
		matches, _ := filepath.Glob(filepath.Join(localApp, "Packages", "Claude_*"))
		for _, pkgDir := range matches {
			if dirExists(pkgDir) {
				out = append(out, filepath.Join(pkgDir, "LocalCache", "Roaming", "Claude", "claude_desktop_config.json"))
			}
		}
		out = append(out, filepath.Join(appData, "Claude", "claude_desktop_config.json"))
		return out
	case "darwin":
		return []string{filepath.Join(home, "Library", "Application Support", "Claude", "claude_desktop_config.json")}
	default:
		return []string{filepath.Join(home, ".config", "Claude", "claude_desktop_config.json")}
	}
}

func resolveDevinDir(home string) string {
	if runtime.GOOS == "windows" {
		return filepath.Join(resolveAppData(home), "devin")
	}
	return filepath.Join(home, ".config", "devin")
}

func resolveAllConfigPaths(home string, sp ClientSpec) []string {
	switch sp.ID {
	case "claude-desktop":
		return resolveClaudeDesktopConfigPaths(home)
	case "antigravity":
		dirs := resolveAntigravityDirs(home)
		out := make([]string, 0, len(dirs))
		for _, d := range dirs {
			out = append(out, filepath.Join(d, "mcp_config.json"))
		}
		return out
	case "hermes":
		dirs := resolveHermesDirs(home)
		out := make([]string, 0, len(dirs))
		for _, d := range dirs {
			out = append(out, filepath.Join(d, "config.yaml"))
		}
		return out
	default:
		p := resolveConfigPath(home, sp)
		if p == "" {
			return nil
		}
		return []string{p}
	}
}

func resolveVSCodeStorageConfig(home, appData string, rel ...string) string {
	switch runtime.GOOS {
	case "windows":
		return filepath.Join(append([]string{appData, "Code", "User"}, rel...)...)
	case "darwin":
		return filepath.Join(append([]string{home, "Library", "Application Support", "Code", "User"}, rel...)...)
	default:
		return filepath.Join(append([]string{home, ".config", "Code", "User"}, rel...)...)
	}
}

func resolveConfigPath(home string, sp ClientSpec) string {
	appData := resolveAppData(home)
	switch sp.ID {
	case "claude":
		return filepath.Join(home, ".claude.json")
	case "claude-desktop":
		return resolveClaudeDesktopConfigPaths(home)[0]
	case "devin":
		return filepath.Join(resolveDevinDir(home), "mcp_config.json")
	case "cursor":
		return filepath.Join(home, ".cursor", "mcp.json")
	case "vscode":
		return resolveVSCodeStorageConfig(home, appData, "mcp.json")
	case "windsurf":
		return filepath.Join(home, ".codeium", "windsurf", "mcp_config.json")
	case "zed":
		if runtime.GOOS == "windows" {
			return filepath.Join(appData, "Zed", "settings.json")
		}
		return filepath.Join(home, ".config", "zed", "settings.json")
	case "kiro":
		return filepath.Join(home, ".kiro", "settings", "mcp.json")
	case "cline":
		standalone := filepath.Join(home, ".cline", "data", "settings", "cline_mcp_settings.json")
		if fileExists(standalone) || dirExists(filepath.Dir(standalone)) {
			return standalone
		}
		return resolveVSCodeStorageConfig(home, appData, "globalStorage", "saoudrizwan.claude-dev", "settings", "cline_mcp_settings.json")
	case "roo-code":
		return resolveVSCodeStorageConfig(home, appData, "globalStorage", "rooveterinaryinc.roo-cline", "settings", "mcp_settings.json")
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
		return resolveGooseConfigPath(home, appData)
	case "openbot":
		return filepath.Join(home, ".nektar", "openbot-mcp.json")
	default:
		return ""
	}
}

func resolveGooseConfigPath(home, appData string) string {
	if runtime.GOOS == "windows" {
		winDir := filepath.Join(appData, "Block", "goose", "config")
		if dirExists(winDir) || !dirExists(filepath.Join(home, ".config", "goose")) {
			return filepath.Join(winDir, "config.yaml")
		}
	}
	return filepath.Join(home, ".config", "goose", "config.yaml")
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
		if st, err := os.Stat(filepath.Clean(p)); err == nil { //nolint:gosec // G703: bounded host application discovery path
			if !st.IsDir() || strings.HasSuffix(strings.ToLower(p), ".app") {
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
			if st, err := os.Stat(filepath.Clean(m)); err == nil { //nolint:gosec // G703: bounded host package glob
				if !st.IsDir() || strings.Contains(m, string(filepath.Separator)+"Packages"+string(filepath.Separator)) || strings.Contains(m, "WindowsApps") {
					return m
				}
			}
		}
	}
	return ""
}

func findIDEExtension(home, extPrefix string) string {
	hasHost := false
	for _, id := range []string{"vscode", "cursor", "windsurf", "antigravity", "devin", "kiro"} {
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
		filepath.Join(home, ".devin", "extensions"),
	} {
		if m, _ := filepath.Glob(filepath.Join(dir, extPrefix+"*")); len(m) > 0 {
			return m[0]
		}
	}
	return ""
}

type hostPathEnv struct {
	home      string
	appData   string
	localApp  string
	progFiles string
	es        string
	cs        string
}

func newHostPathEnv(home string) hostPathEnv {
	if strings.TrimSpace(home) == "" {
		home, _ = os.UserHomeDir()
	}
	pf := os.Getenv("ProgramFiles")
	if pf == "" {
		pf = `C:\Program Files`
	}
	return hostPathEnv{
		home:      home,
		appData:   resolveAppData(home),
		localApp:  resolveLocalAppData(home),
		progFiles: pf,
		es:        exeSuffix(),
		cs:        cmdSuffix(),
	}
}

// ResolveInstalledSurfaces returns the primary binary/package path and human-readable installed
// surface layers (e.g. ["Codex Desktop", "Codex CLI"], ["Hermes Desktop", "Hermes CLI"]).
func ResolveInstalledSurfaces(home, clientID string) (primaryPath string, surfaces []string) {
	env := newHostPathEnv(home)
	id := strings.ToLower(strings.TrimSpace(clientID))
	if p, s, handled := resolveMultiSurfaceApps(env, id); handled {
		return p, s
	}
	return resolveSingleSurfaceApps(env, id)
}

func resolveMultiSurfaceApps(env hostPathEnv, id string) (primaryPath string, surfaces []string, handled bool) {
	add := func(path, label string) {
		if path == "" {
			return
		}
		if primaryPath == "" {
			primaryPath = path
		}
		surfaces = append(surfaces, label)
	}
	switch id {
	case "codex":
		desk := firstHostMatch(nil, []string{
			filepath.Join(env.localApp, "OpenAI", "Codex", "bin", "codex.exe"),
			"/Applications/Codex.app",
			filepath.Join(env.home, "Applications", "Codex.app"),
		}, []string{
			filepath.Join(env.localApp, "Packages", "OpenAI.Codex_*"),
			filepath.Join(env.localApp, "Microsoft", "WindowsApps", "OpenAI.Codex_*"),
		})
		cli := firstHostMatch([]string{"codex"}, []string{
			filepath.Join(env.appData, "npm", "codex"+env.cs),
			filepath.Join(env.home, ".local", "bin", "codex"+env.es),
			filepath.Join(env.localApp, "Microsoft", "WindowsApps", "codex.exe"),
		}, nil)
		add(desk, "Codex Desktop")
		if cli != "" && !strings.EqualFold(cli, desk) {
			add(cli, "Codex CLI")
		}
		return primaryPath, surfaces, true
	case "hermes":
		hd := resolveHermesDir(env.home)
		add(firstHostMatch(nil, []string{
			filepath.Join(hd, "hermes-agent", "apps", "desktop", "release", "win-unpacked", "Hermes.exe"),
			filepath.Join(hd, "Hermes.exe"),
			filepath.Join(env.localApp, "Programs", "Hermes", "Hermes.exe"),
			"/Applications/Hermes.app",
			filepath.Join(env.home, "Applications", "Hermes.app"),
		}, nil), "Hermes Desktop")
		add(firstHostMatch([]string{"hermes"}, []string{
			filepath.Join(hd, "hermes-agent", ".hermes", "bin", "hermes"+env.es),
			filepath.Join(hd, "bin", "hermes"+env.es),
			filepath.Join(hd, "hermes"+env.es),
			filepath.Join(env.home, ".hermes", "bin", "hermes"+env.es),
			filepath.Join(env.home, ".local", "bin", "hermes"+env.es),
		}, nil), "Hermes CLI")
		return primaryPath, surfaces, true
	case "devin":
		add(firstHostMatch(nil, []string{
			filepath.Join(env.localApp, "Programs", "Devin", "Devin.exe"),
			filepath.Join(env.progFiles, "Devin", "Devin.exe"),
			"/Applications/Devin.app",
			filepath.Join(env.home, "Applications", "Devin.app"),
			"/opt/Devin/devin",
		}, nil), "Devin Desktop")
		add(firstHostMatch([]string{"devin"}, []string{
			filepath.Join(env.localApp, "Programs", "Devin", "resources", "app", "extensions", "windsurf", "devin", "bin", "devin"+env.es),
			filepath.Join(env.home, ".local", "bin", "devin"+env.es),
			filepath.Join(env.home, ".devin", "bin", "devin"+env.es),
		}, nil), "Devin CLI")
		return primaryPath, surfaces, true
	case "antigravity":
		desk := firstHostMatch(nil, []string{
			filepath.Join(env.localApp, "Programs", "Antigravity", "Antigravity.exe"),
			filepath.Join(env.localApp, "Programs", "antigravity", "Antigravity.exe"),
			filepath.Join(env.progFiles, "Antigravity", "Antigravity.exe"),
			"/Applications/Antigravity.app",
			filepath.Join(env.home, "Applications", "Antigravity.app"),
			"/opt/Antigravity/antigravity",
		}, nil)
		cli := firstHostMatch([]string{"agy", "antigravity"}, []string{
			filepath.Join(env.localApp, "Programs", "Antigravity", "bin", "agy"+env.cs),
			filepath.Join(env.localApp, "Programs", "antigravity", "bin", "agy"+env.cs),
		}, nil)
		add(desk, "Antigravity IDE")
		if cli != "" && !strings.EqualFold(cli, desk) {
			add(cli, "agy CLI")
		}
		return primaryPath, surfaces, true
	case "goose":
		desk := firstHostMatch(nil, []string{
			filepath.Join(env.localApp, "Block", "goose", "Goose.exe"),
			filepath.Join(env.localApp, "Programs", "Goose", "Goose.exe"),
			"/Applications/Goose.app",
		}, nil)
		cli := firstHostMatch([]string{"goose"}, []string{
			filepath.Join(env.localApp, "Block", "goose", "goose.exe"),
			filepath.Join(env.home, ".local", "bin", "goose"+env.es),
		}, nil)
		add(desk, "Goose Desktop")
		if cli != "" && !strings.EqualFold(cli, desk) {
			add(cli, "Goose CLI")
		}
		return primaryPath, surfaces, true
	default:
		return "", nil, false
	}
}

func resolveSingleSurfaceApps(env hostPathEnv, id string) (string, []string) {
	one := func(p, label string) (string, []string) {
		if p == "" {
			return "", nil
		}
		return p, []string{label}
	}
	switch id {
	case "claude":
		return one(firstHostMatch([]string{"claude"}, []string{
			filepath.Join(env.home, ".local", "bin", "claude"+env.es),
			filepath.Join(env.appData, "npm", "claude"+env.cs),
			filepath.Join(env.localApp, "Programs", "claude", "claude.exe"),
		}, nil), "Claude Code CLI")
	case "claude-desktop":
		return one(firstHostMatch([]string{"claude-desktop"}, []string{
			filepath.Join(env.localApp, "AnthropicClaude", "claude.exe"),
			filepath.Join(env.localApp, "Programs", "Claude", "Claude.exe"),
			filepath.Join(env.progFiles, "Claude", "Claude.exe"),
			"/Applications/Claude.app",
			filepath.Join(env.home, "Applications", "Claude.app"),
			"/opt/Claude/claude-desktop",
		}, []string{
			filepath.Join(env.localApp, "Packages", "Claude_*"),
			filepath.Join(env.localApp, "Microsoft", "WindowsApps", "Claude*.exe"),
		}), "Claude Desktop")
	case "cursor":
		return one(firstHostMatch([]string{"cursor"}, []string{
			filepath.Join(env.localApp, "Programs", "cursor", "Cursor.exe"),
			filepath.Join(env.localApp, "cursor", "Cursor.exe"),
			filepath.Join(env.progFiles, "Cursor", "Cursor.exe"),
			"/Applications/Cursor.app",
			filepath.Join(env.home, "Applications", "Cursor.app"),
			"/opt/Cursor/cursor",
		}, nil), "Cursor IDE")
	case "vscode":
		return one(firstHostMatch([]string{"code"}, []string{
			filepath.Join(env.localApp, "Programs", "Microsoft VS Code", "Code.exe"),
			filepath.Join(env.progFiles, "Microsoft VS Code", "Code.exe"),
			"/Applications/Visual Studio Code.app",
			filepath.Join(env.home, "Applications", "Visual Studio Code.app"),
			"/usr/bin/code",
		}, nil), "VS Code")
	case "windsurf":
		return one(firstHostMatch([]string{"windsurf"}, []string{
			filepath.Join(env.localApp, "Programs", "Windsurf", "Windsurf.exe"),
			filepath.Join(env.progFiles, "Windsurf", "Windsurf.exe"),
			"/Applications/Windsurf.app",
			filepath.Join(env.home, "Applications", "Windsurf.app"),
		}, nil), "Windsurf IDE")
	case "gemini":
		return one(firstHostMatch([]string{"gemini"}, []string{
			filepath.Join(env.appData, "npm", "gemini"+env.cs),
			filepath.Join(env.home, ".local", "bin", "gemini"+env.es),
			filepath.Join(env.home, ".npm-global", "bin", "gemini"+env.cs),
		}, nil), "Gemini CLI")
	case "openclaw":
		return one(firstHostMatch([]string{"openclaw"}, []string{
			filepath.Join(env.appData, "npm", "openclaw"+env.cs),
			filepath.Join(env.home, ".local", "bin", "openclaw"+env.es),
			filepath.Join(env.home, ".openclaw", "bin", "openclaw"+env.es),
		}, nil), "OpenClaw Daemon")
	case "openbot":
		return one(firstHostMatch([]string{"openbot"}, []string{
			filepath.Join(env.localApp, "Programs", "OpenBot", "OpenBot.exe"),
			filepath.Join(env.localApp, "OpenBot", "OpenBot.exe"),
			filepath.Join(env.progFiles, "OpenBot", "OpenBot.exe"),
			"/Applications/OpenBot.app",
			filepath.Join(env.home, "Applications", "OpenBot.app"),
		}, nil), "OpenBot Desktop")
	default:
		return resolveAdditionalSingleApps(env, id, one)
	}
}

func resolveAdditionalSingleApps(env hostPathEnv, id string, one func(string, string) (string, []string)) (string, []string) {
	switch id {
	case "zed":
		return one(firstHostMatch([]string{"zed"}, []string{
			filepath.Join(env.localApp, "Programs", "Zed", "Zed.exe"),
			filepath.Join(env.progFiles, "Zed", "Zed.exe"),
			"/Applications/Zed.app",
			filepath.Join(env.home, "Applications", "Zed.app"),
		}, nil), "Zed IDE")
	case "kiro":
		return one(firstHostMatch([]string{"kiro"}, []string{
			filepath.Join(env.localApp, "Programs", "Kiro", "Kiro.exe"),
			filepath.Join(env.progFiles, "Kiro", "Kiro.exe"),
			"/Applications/Kiro.app",
			filepath.Join(env.home, "Applications", "Kiro.app"),
		}, nil), "Kiro IDE")
	case "opencode":
		return one(firstHostMatch([]string{"opencode"}, []string{
			filepath.Join(env.home, ".opencode", "bin", "opencode"+env.es),
			filepath.Join(env.appData, "npm", "opencode"+env.cs),
			filepath.Join(env.home, ".local", "bin", "opencode"+env.es),
		}, nil), "OpenCode CLI")
	case "copilot":
		return one(firstHostMatch([]string{"copilot", "github-copilot-cli"}, []string{
			filepath.Join(env.appData, "npm", "copilot"+env.cs),
			filepath.Join(env.appData, "npm", "github-copilot-cli"+env.cs),
		}, nil), "Copilot CLI")
	case "cline":
		if p := firstHostMatch([]string{"cline"}, nil, nil); p != "" {
			return p, []string{"Cline CLI"}
		}
		return one(findIDEExtension(env.home, "saoudrizwan.claude-dev-"), "Cline Extension")
	case "roo-code":
		return one(findIDEExtension(env.home, "rooveterinaryinc.roo-cline-"), "Roo Code Extension")
	case "continue":
		return one(findIDEExtension(env.home, "continue.continue-"), "Continue Extension")
	default:
		return "", nil
	}
}

// ResolveHostAppPath returns the primary installed application or CLI binary path for clientID,
// or empty string if the client is not installed on this machine.
func ResolveHostAppPath(home, clientID string) string {
	p, _ := ResolveInstalledSurfaces(home, clientID)
	return p
}

type companionSignal struct {
	LastSeenAt int64
	Calls      int64
}

func fetchCompanionSignals(ctx context.Context, home string, opts Options) map[string]companionSignal {
	out := make(map[string]companionSignal)
	base, token := ResolveCompanionEndpoint(home, opts.DataDir, opts.Network, opts.CompanionURL, opts.CompanionToken)
	if base == "" {
		return out
	}
	pCtx, cancel := context.WithTimeout(ctx, 800*time.Millisecond)
	defer cancel()
	req, err := http.NewRequestWithContext(pCtx, http.MethodGet, base+"/v1/dock/clients", nil)
	if err != nil {
		return out
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	resp, err := (&http.Client{Timeout: 800 * time.Millisecond}).Do(req) //nolint:gosec // strictly loopback URL checked above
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
	st, err := os.Stat(filepath.Clean(p)) //nolint:gosec // G703: local user directory existence check
	return err == nil && st.IsDir()
}

func fileExists(p string) bool {
	st, err := os.Stat(filepath.Clean(p)) //nolint:gosec // G703: local user file existence check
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
	p, err := exec.LookPath(cmd)
	return err == nil && strings.TrimSpace(p) != ""
}
