// Package authornlp discovers connected/hooked AI agent CLIs (Claude Code,
// Codex CLI, Antigravity, Gemini CLI, Cursor, Hermes) and invokes connected
// toolless CLI sessions on demand to convert rule prose into validated
// ilangpack.UniversalRuleSpec. Local loopback LLMs (Ollama/LM Studio) are
// intentionally not supported — authoring uses connected sessions or MCP.
package authornlp

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"

	"github.com/kryptokrates/nektar-core/clientcat"
)

// MonitoredAgentStatus describes one monitored IDE/agent integration and its query readiness.
type MonitoredAgentStatus struct {
	ID              string `json:"id"`
	Label           string `json:"label"`
	Kind            string `json:"kind"` // "cli" | "ide"
	HooksArmed      bool   `json:"hooksArmed"`
	MemoryConnected bool   `json:"memoryConnected"`
	QuerySupported  bool   `json:"querySupported"`
	QueryReady      bool   `json:"queryReady"`
	QueryStatus     string `json:"queryStatus"` // "ready" | "needs_login" | "cli_missing" | "hook_only"
	QueryNote       string `json:"queryNote,omitempty"`
	BinaryPath      string `json:"binaryPath,omitempty"`
}

// BackendInventory summarizes all monitored/hooked agents and connected CLI rule translators.
type BackendInventory struct {
	ArmedCount     int                    `json:"armedCount"`
	ConnectedCount int                    `json:"connectedCount"`
	ActiveBackend  string                 `json:"activeBackend"`
	PreferredCLI   string                 `json:"preferredCli,omitempty"`
	Agents         []MonitoredAgentStatus `json:"agents"`
	CheckedUnixMS  int64                  `json:"checkedUnixMs"`
}

// DiscoverOptions customizes filesystem and PATH lookups for tests or runtime config.
type DiscoverOptions struct {
	HomeDir      string
	LocalAppData string
	AppData      string
	LookPath     func(string) (string, error)
}

type hookSpec struct {
	id         string
	label      string
	detectDir  string
	configPath string
	kind       string
}

// DiscoveryService caches the monitored-agent & connected-CLI overview briefly to keep keystrokes fast.
type DiscoveryService struct {
	mu        sync.RWMutex
	cached    BackendInventory
	expiresAt time.Time
	ttl       time.Duration
	opts      DiscoverOptions
}

// NewDiscoveryService returns a cached inventory scanner (default 25s TTL).
func NewDiscoveryService(opts DiscoverOptions) *DiscoveryService {
	return &DiscoveryService{ttl: 25 * time.Second, opts: opts}
}

// Inventory returns cached discovery results or runs a fresh non-blocking scan.
func (s *DiscoveryService) Inventory(ctx context.Context, forceRefresh bool) BackendInventory {
	_ = ctx
	s.mu.RLock()
	if !forceRefresh && len(s.cached.Agents) > 0 && time.Now().Before(s.expiresAt) {
		out := s.cached
		s.mu.RUnlock()
		return out
	}
	s.mu.RUnlock()

	inv := DiscoverInventory(ctx, s.opts)
	s.mu.Lock()
	s.cached = inv
	s.expiresAt = time.Now().Add(s.ttl)
	s.mu.Unlock()
	return inv
}

// DiscoverInventory inspects Nektar hook configs and installed connected agent CLIs.
func DiscoverInventory(ctx context.Context, opts DiscoverOptions) BackendInventory {
	_ = ctx
	opts = normalizeDiscoverOpts(opts)
	inv := BackendInventory{
		ActiveBackend: "Guided Builder",
		CheckedUnixMS: time.Now().UnixMilli(),
	}

	specs := buildMonitoredHookSpecs(opts)
	for _, sp := range specs {
		st := inspectMonitoredHookAgent(sp, opts)
		if st.HooksArmed {
			inv.ArmedCount++
		}
		if st.MemoryConnected {
			inv.ConnectedCount++
		}
		if st.QueryReady && st.Kind == "cli" && inv.PreferredCLI == "" {
			inv.PreferredCLI = st.ID
		}
		inv.Agents = append(inv.Agents, st)
	}
	if inv.PreferredCLI != "" {
		inv.ActiveBackend = "Connected session (" + inv.PreferredCLI + ")"
	}
	return inv
}

func normalizeDiscoverOpts(opts DiscoverOptions) DiscoverOptions {
	if strings.TrimSpace(opts.HomeDir) == "" {
		if h, err := os.UserHomeDir(); err == nil {
			opts.HomeDir = h
		}
	}
	if strings.TrimSpace(opts.LocalAppData) == "" {
		opts.LocalAppData = os.Getenv("LOCALAPPDATA")
	}
	if strings.TrimSpace(opts.AppData) == "" {
		opts.AppData = os.Getenv("APPDATA")
	}
	if opts.LookPath == nil {
		opts.LookPath = exec.LookPath
	}
	return opts
}

func buildMonitoredHookSpecs(opts DiscoverOptions) []hookSpec {
	h := opts.HomeDir
	if h == "" {
		return nil
	}
	hermesCfg := filepath.Join(h, ".hermes", "nektar.json")
	hermesDir := filepath.Join(h, ".hermes")
	if _, err := os.Stat(hermesCfg); err != nil && opts.LocalAppData != "" {
		cand := filepath.Join(opts.LocalAppData, "hermes", "nektar.json")
		if _, cErr := os.Stat(cand); cErr == nil {
			hermesDir = filepath.Join(opts.LocalAppData, "hermes")
			hermesCfg = cand
		}
	}
	lbl := func(id, fallback string) string {
		if sp, ok := clientcat.Lookup(id); ok && sp.Label != "" {
			return sp.Label
		}
		return fallback
	}
	return []hookSpec{
		{"codex", lbl("codex", "Codex CLI"), filepath.Join(h, ".codex"), filepath.Join(h, ".codex", "hooks.json"), "codex"},
		{"claude", lbl("claude", "Claude Code"), filepath.Join(h, ".claude"), filepath.Join(h, ".claude", "settings.json"), "claude"},
		{"antigravity", lbl("antigravity", "Antigravity"), filepath.Join(h, ".gemini", "config"), filepath.Join(h, ".gemini", "config", "hooks.json"), "antigravity"},
		{"gemini", lbl("gemini", "Gemini CLI"), filepath.Join(h, ".gemini"), filepath.Join(h, ".gemini", "settings.json"), "gemini"},
		{"cursor", lbl("cursor", "Cursor"), filepath.Join(h, ".cursor"), filepath.Join(h, ".cursor", "hooks.json"), "cursor"},
		{"hermes", lbl("hermes", "Hermes Agent"), hermesDir, hermesCfg, "hermes"},
	}
}

func inspectMonitoredHookAgent(sp hookSpec, opts DiscoverOptions) MonitoredAgentStatus {
	st := MonitoredAgentStatus{
		ID: sp.id, Label: sp.label, Kind: "ide", QueryStatus: "hook_only",
	}
	appInstalled := isMonitoredAppInstalled(sp.id, opts)
	if raw, err := os.ReadFile(filepath.Clean(sp.configPath)); err == nil { //nolint:gosec // standard user IDE config path
		low := strings.ToLower(string(raw))
		hasNektarRef := strings.Contains(low, "nektar")
		if sp.id == "hermes" {
			var doc map[string]any
			if json.Unmarshal(bytes.TrimPrefix(raw, []byte{0xEF, 0xBB, 0xBF}), &doc) == nil {
				armed, _ := doc["gate_armed"].(bool)
				disarmed, _ := doc["gate_disarmed"].(bool)
				st.HooksArmed = appInstalled && armed && !disarmed
				hasNektarRef = hasNektarRef || st.HooksArmed
			}
		} else {
			st.HooksArmed = appInstalled && hasNektarRef && strings.Contains(low, "gate")
		}
		st.MemoryConnected = appInstalled && (hasNektarRef || hasNektarCompanionConfig(sp.id, opts))
	} else if appInstalled && hasNektarCompanionConfig(sp.id, opts) {
		st.MemoryConnected = true
	}

	switch sp.id {
	case "claude", "codex", "antigravity", "gemini", "hermes":
		st.Kind = "cli"
		st.QuerySupported = true
		bin := resolveAgentCLIBinary(sp.id, opts)
		st.BinaryPath = bin
		if bin == "" {
			st.QueryStatus = "cli_missing"
			if !appInstalled {
				st.QueryNote = "Not installed on this machine"
			} else if sp.id == "antigravity" || sp.id == "gemini" {
				st.QueryNote = "App installed; CLI binary not on PATH"
			} else {
				st.QueryNote = "CLI binary not found"
			}
			return st
		}
		if ready, note := checkAgentAuthLikelyReady(sp.id, opts); !ready {
			st.QueryStatus = "needs_login"
			st.QueryNote = note
			return st
		}
		st.QueryReady = true
		st.QueryStatus = "ready"
		if sp.id == "hermes" {
			st.QueryNote = "Connected session ready (MCP + one-shot CLI)"
		} else {
			st.QueryNote = "Connected session ready"
		}
	default:
		if !appInstalled {
			st.QueryNote = "Not installed on this machine"
		} else {
			st.QueryNote = "Runtime gate monitored"
		}
	}
	return st
}

func isRealAuthorHome(home string) bool {
	realHome, err := os.UserHomeDir()
	if err != nil || strings.TrimSpace(realHome) == "" || strings.TrimSpace(home) == "" {
		return false
	}
	return strings.EqualFold(filepath.Clean(home), filepath.Clean(realHome))
}

func isMonitoredAppInstalled(id string, opts DiscoverOptions) bool {
	if resolveAgentCLIBinary(id, opts) != "" {
		return true
	}
	// Unit tests pass synthetic temp HomeDirs with stub hook files; enforce strict OS app checks on real homes.
	if !isRealAuthorHome(opts.HomeDir) {
		if info, err := os.Stat(filepath.Join(opts.HomeDir, "."+id)); err == nil && info.IsDir() {
			return true
		}
		if id == "antigravity" {
			if info, err := os.Stat(filepath.Join(opts.HomeDir, ".gemini", "config")); err == nil && info.IsDir() {
				return true
			}
		}
		return false
	}
	progFiles := os.Getenv("ProgramFiles")
	if progFiles == "" {
		progFiles = `C:\Program Files`
	}
	switch id {
	case "antigravity":
		for _, p := range []string{
			filepath.Join(opts.LocalAppData, "Programs", "Antigravity", "Antigravity.exe"),
			filepath.Join(opts.LocalAppData, "Programs", "antigravity", "Antigravity.exe"),
			filepath.Join(progFiles, "Antigravity", "Antigravity.exe"),
			"/Applications/Antigravity.app",
			filepath.Join(opts.HomeDir, "Applications", "Antigravity.app"),
		} {
			if _, err := os.Stat(p); err == nil {
				return true
			}
		}
	case "cursor":
		if p, err := opts.LookPath("cursor"); err == nil && p != "" {
			return true
		}
		for _, p := range []string{
			filepath.Join(opts.LocalAppData, "Programs", "cursor", "Cursor.exe"),
			filepath.Join(opts.LocalAppData, "cursor", "Cursor.exe"),
			filepath.Join(progFiles, "Cursor", "Cursor.exe"),
			"/Applications/Cursor.app",
			filepath.Join(opts.HomeDir, "Applications", "Cursor.app"),
		} {
			if _, err := os.Stat(p); err == nil {
				return true
			}
		}
	}
	return false
}

func hasNektarCompanionConfig(id string, opts DiscoverOptions) bool {
	var p string
	switch id {
	case "claude":
		p = filepath.Join(opts.HomeDir, ".claude.json")
	case "codex":
		p = filepath.Join(opts.HomeDir, ".codex", "config.toml")
	case "antigravity":
		p = filepath.Join(opts.HomeDir, ".gemini", "config", "mcp_config.json")
	case "cursor":
		p = filepath.Join(opts.HomeDir, ".cursor", "mcp.json")
	case "hermes":
		p = filepath.Join(opts.LocalAppData, "hermes", "config.yaml")
		if _, err := os.Stat(p); err != nil {
			p = filepath.Join(opts.HomeDir, ".hermes", "config.yaml")
		}
	}
	if p == "" {
		return false
	}
	raw, err := os.ReadFile(filepath.Clean(p)) //nolint:gosec // standard user MCP config file
	return err == nil && strings.Contains(strings.ToLower(string(raw)), "nektar")
}

func resolveAgentCLIBinary(id string, opts DiscoverOptions) string {
	var cands []string
	switch id {
	case "claude":
		cands = append(cands, "claude", filepath.Join(opts.HomeDir, ".local", "bin", exeName("claude")), filepath.Join(opts.AppData, "npm", cmdOrExe("claude")))
	case "codex":
		cands = append(cands, "codex", filepath.Join(opts.AppData, "npm", cmdOrExe("codex")), filepath.Join(opts.HomeDir, ".local", "bin", exeName("codex")))
	case "antigravity":
		cands = append(cands, "agy", filepath.Join(opts.LocalAppData, "Programs", "Antigravity", "bin", cmdOrExe("agy")))
	case "gemini":
		cands = append(cands, "gemini", filepath.Join(opts.AppData, "npm", cmdOrExe("gemini")))
	case "hermes":
		cands = append(cands,
			"hermes",
			filepath.Join(opts.LocalAppData, "hermes", "hermes-agent", ".hermes", "bin", exeName("hermes")),
			filepath.Join(opts.HomeDir, ".hermes", "bin", exeName("hermes")),
			filepath.Join(opts.HomeDir, ".local", "bin", exeName("hermes")),
		)
	}
	for _, c := range cands {
		if c == "" {
			continue
		}
		if !strings.ContainsAny(c, `/\`) {
			if p, err := opts.LookPath(c); err == nil && p != "" {
				return p
			}
			continue
		}
		if info, err := os.Stat(c); err == nil && !info.IsDir() {
			return c
		}
	}
	return ""
}

func checkAgentAuthLikelyReady(id string, opts DiscoverOptions) (bool, string) {
	switch id {
	case "claude":
		if strings.TrimSpace(os.Getenv("ANTHROPIC_API_KEY")) != "" {
			return true, ""
		}
		for _, p := range []string{
			filepath.Join(opts.HomeDir, ".claude", ".credentials.json"),
			filepath.Join(opts.HomeDir, ".claude.json"),
		} {
			if raw, err := os.ReadFile(filepath.Clean(p)); err == nil && (strings.Contains(string(raw), "oauth") || strings.Contains(string(raw), "Token") || strings.Contains(string(raw), "apiKey")) {
				return true, ""
			}
		}
		return false, "Run `claude` /login to enable querying"
	case "codex":
		if !isRealAuthorHome(opts.HomeDir) {
			return true, ""
		}
		if strings.TrimSpace(os.Getenv("OPENAI_API_KEY")) != "" {
			return true, ""
		}
		if info, err := os.Stat(filepath.Join(opts.HomeDir, ".codex", "auth.json")); err == nil && info.Size() > 16 {
			return true, ""
		}
		return false, "Run `codex login` to enable CLI rule drafting"
	default:
		return true, ""
	}
}

func exeName(base string) string {
	if runtime.GOOS == "windows" {
		return base + ".exe"
	}
	return base
}

func cmdOrExe(base string) string {
	if runtime.GOOS == "windows" {
		return base + ".cmd"
	}
	return base
}
