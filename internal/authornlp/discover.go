// Package authornlp provides Layer-5 schema-constrained authoring assistants
// (local Ollama/LM Studio/Jev endpoints and toolless hooked-agent CLIs)
// converting unstructured rule prose into validated ilangpack.RuleIntentIR.
package authornlp

import (
	"context"
	"encoding/json"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"
)

// MonitoredAgentStatus describes one monitored IDE/agent integration and its query readiness.
type MonitoredAgentStatus struct {
	ID              string `json:"id"`
	Label           string `json:"label"`
	Kind            string `json:"kind"` // "cli" | "loopback" | "ide" | "endpoint"
	HooksArmed      bool   `json:"hooksArmed"`
	MemoryConnected bool   `json:"memoryConnected"`
	QuerySupported  bool   `json:"querySupported"`
	QueryReady      bool   `json:"queryReady"`
	QueryStatus     string `json:"queryStatus"` // "ready" | "needs_login" | "stopped_cached" | "cli_missing" | "idle" | "hook_only"
	QueryNote       string `json:"queryNote,omitempty"`
	BinaryPath      string `json:"binaryPath,omitempty"`
	Model           string `json:"model,omitempty"`
}

// BackendInventory summarizes all monitored/hooked agents and authoring AI translators.
type BackendInventory struct {
	ArmedCount      int                    `json:"armedCount"`
	ConnectedCount  int                    `json:"connectedCount"`
	ActiveBackend   string                 `json:"activeBackend"`
	FastLoopbackID  string                 `json:"fastLoopbackId,omitempty"`
	PreferredCLI    string                 `json:"preferredCli,omitempty"`
	OllamaModels    []string               `json:"ollamaModels,omitempty"`
	CachedModels    []string               `json:"cachedOllamaModels,omitempty"`
	Agents          []MonitoredAgentStatus `json:"agents"`
	CheckedUnixMS   int64                  `json:"checkedUnixMs"`
}

// DiscoverOptions customizes filesystem and loopback endpoints for tests or runtime config.
type DiscoverOptions struct {
	HomeDir       string
	LocalAppData  string
	AppData       string
	OllamaURL     string
	LMStudioURL   string
	DecisionURL   string
	DecisionModel string
	HTTPClient    *http.Client
	LookPath      func(string) (string, error)
}

type hookSpec struct {
	id         string
	label      string
	detectDir  string
	configPath string
	kind       string
}

// DiscoveryService caches the monitored-agent & query-backend overview briefly to keep keystrokes fast.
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

// DiscoverInventory inspects Nektar hook configs, running local AI servers, cached Ollama models, and installed CLIs.
func DiscoverInventory(ctx context.Context, opts DiscoverOptions) BackendInventory {
	opts = normalizeDiscoverOpts(opts)
	inv := BackendInventory{
		ActiveBackend: "Local Grammar",
		CheckedUnixMS: time.Now().UnixMilli(),
	}

	ollamaLive, ollamaModels := probeOllamaTags(ctx, opts.HTTPClient, opts.OllamaURL)
	cachedOllama := listCachedOllamaModels(opts.HomeDir)
	inv.OllamaModels = ollamaModels
	inv.CachedModels = cachedOllama

	lmLive, lmModel := probeOpenAILoopback(ctx, opts.HTTPClient, opts.LMStudioURL)

	if strings.TrimSpace(opts.DecisionURL) != "" {
		inv.FastLoopbackID = "decision"
		inv.Agents = append(inv.Agents, MonitoredAgentStatus{
			ID: "decision", Label: "Configured Decision Endpoint", Kind: "endpoint",
			QuerySupported: true, QueryReady: true, QueryStatus: "ready",
			Model: opts.DecisionModel, QueryNote: opts.DecisionURL,
		})
	}
	if ollamaLive {
		picked := pickFastOllamaModel(ollamaModels)
		if inv.FastLoopbackID == "" {
			inv.FastLoopbackID = "ollama"
		}
		inv.Agents = append(inv.Agents, MonitoredAgentStatus{
			ID: "ollama", Label: "Ollama (Local)", Kind: "loopback",
			QuerySupported: true, QueryReady: true, QueryStatus: "ready",
			Model: picked, QueryNote: "Auto on pause",
		})
	} else if len(cachedOllama) > 0 {
		inv.Agents = append(inv.Agents, MonitoredAgentStatus{
			ID: "ollama", Label: "Ollama (Local)", Kind: "loopback",
			QuerySupported: true, QueryReady: false, QueryStatus: "stopped_cached",
			Model: pickFastOllamaModel(cachedOllama), QueryNote: "Models cached locally; daemon stopped",
		})
	}
	if lmLive {
		if inv.FastLoopbackID == "" {
			inv.FastLoopbackID = "lmstudio"
		}
		inv.Agents = append(inv.Agents, MonitoredAgentStatus{
			ID: "lmstudio", Label: "LM Studio / Local OpenAI", Kind: "loopback",
			QuerySupported: true, QueryReady: true, QueryStatus: "ready",
			Model: lmModel, QueryNote: "Auto on pause",
		})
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
	switch {
	case inv.FastLoopbackID != "":
		inv.ActiveBackend = "Local Grammar + " + inv.FastLoopbackID
	case inv.PreferredCLI != "":
		inv.ActiveBackend = "Local Grammar + " + inv.PreferredCLI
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
	if strings.TrimSpace(opts.OllamaURL) == "" {
		opts.OllamaURL = "http://127.0.0.1:11434"
	}
	if strings.TrimSpace(opts.LMStudioURL) == "" {
		opts.LMStudioURL = "http://127.0.0.1:1234"
	}
	if opts.DecisionURL == "" {
		opts.DecisionURL = strings.TrimSpace(os.Getenv("NEKTAR_DECISION_URL"))
	}
	if opts.DecisionModel == "" {
		opts.DecisionModel = strings.TrimSpace(os.Getenv("NEKTAR_DECISION_MODEL"))
	}
	if opts.HTTPClient == nil {
		opts.HTTPClient = &http.Client{Timeout: 180 * time.Millisecond}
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
	return []hookSpec{
		{"codex", "Codex CLI", filepath.Join(h, ".codex"), filepath.Join(h, ".codex", "hooks.json"), "codex"},
		{"claude", "Claude Code", filepath.Join(h, ".claude"), filepath.Join(h, ".claude", "settings.json"), "claude"},
		{"antigravity", "Antigravity", filepath.Join(h, ".gemini", "config"), filepath.Join(h, ".gemini", "config", "hooks.json"), "antigravity"},
		{"gemini", "Gemini CLI", filepath.Join(h, ".gemini"), filepath.Join(h, ".gemini", "settings.json"), "gemini"},
		{"cursor", "Cursor", filepath.Join(h, ".cursor"), filepath.Join(h, ".cursor", "hooks.json"), "cursor"},
		{"hermes", "Hermes Agent", hermesDir, hermesCfg, "hermes"},
	}
}

func inspectMonitoredHookAgent(sp hookSpec, opts DiscoverOptions) MonitoredAgentStatus {
	st := MonitoredAgentStatus{
		ID: sp.id, Label: sp.label, Kind: "ide", QueryStatus: "hook_only",
	}
	if info, err := os.Stat(sp.detectDir); err == nil && info.IsDir() {
		st.MemoryConnected = true
	}
	if raw, err := os.ReadFile(filepath.Clean(sp.configPath)); err == nil { //nolint:gosec // standard user IDE config path
		st.MemoryConnected = true
		low := strings.ToLower(string(raw))
		if sp.id == "hermes" {
			var doc map[string]any
			if json.Unmarshal(raw, &doc) == nil {
				armed, _ := doc["gate_armed"].(bool)
				disarmed, _ := doc["gate_disarmed"].(bool)
				st.HooksArmed = armed && !disarmed
			}
		} else {
			st.HooksArmed = strings.Contains(low, "nektar") && strings.Contains(low, "gate")
		}
	}

	switch sp.id {
	case "claude", "codex", "antigravity", "gemini":
		st.Kind = "cli"
		st.QuerySupported = true
		bin := resolveAgentCLIBinary(sp.id, opts)
		st.BinaryPath = bin
		if bin == "" {
			st.QueryStatus = "cli_missing"
			if sp.id == "antigravity" || sp.id == "gemini" {
				st.QueryNote = "Hooks monitored; CLI binary not installed on PATH"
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
		st.QueryNote = "On-demand schema translator"
	default:
		st.QueryNote = "Runtime gate monitored"
	}
	return st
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
		if strings.TrimSpace(os.Getenv("OPENAI_API_KEY")) != "" {
			return true, ""
		}
		if info, err := os.Stat(filepath.Join(opts.HomeDir, ".codex", "auth.json")); err == nil && info.Size() > 16 {
			return true, ""
		}
		return true, ""
	default:
		return true, ""
	}
}

func probeOllamaTags(ctx context.Context, hc *http.Client, baseURL string) (bool, []string) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, strings.TrimRight(baseURL, "/")+"/api/tags", nil)
	if err != nil {
		return false, nil
	}
	resp, err := hc.Do(req) //nolint:gosec // loopback probe
	if err != nil {
		return false, nil
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return false, nil
	}
	var env struct {
		Models []struct {
			Name string `json:"name"`
		} `json:"models"`
	}
	if json.NewDecoder(resp.Body).Decode(&env) != nil {
		return true, nil
	}
	models := make([]string, 0, len(env.Models))
	for _, m := range env.Models {
		if m.Name != "" {
			models = append(models, m.Name)
		}
	}
	return true, models
}

func probeOpenAILoopback(ctx context.Context, hc *http.Client, baseURL string) (bool, string) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, strings.TrimRight(baseURL, "/")+"/v1/models", nil)
	if err != nil {
		return false, ""
	}
	resp, err := hc.Do(req) //nolint:gosec // loopback probe
	if err != nil || resp.StatusCode != http.StatusOK {
		if resp != nil {
			_ = resp.Body.Close()
		}
		return false, ""
	}
	defer func() { _ = resp.Body.Close() }()
	var env struct {
		Data []struct {
			ID string `json:"id"`
		} `json:"data"`
	}
	if json.NewDecoder(resp.Body).Decode(&env) == nil && len(env.Data) > 0 {
		return true, env.Data[0].ID
	}
	return true, ""
}

func listCachedOllamaModels(homeDir string) []string {
	root := filepath.Join(homeDir, ".ollama", "models", "manifests", "registry.ollama.ai", "library")
	entries, err := os.ReadDir(root)
	if err != nil {
		return nil
	}
	var models []string
	for _, dir := range entries {
		if !dir.IsDir() {
			continue
		}
		tags, tErr := os.ReadDir(filepath.Join(root, dir.Name()))
		if tErr != nil {
			continue
		}
		for _, tag := range tags {
			if !tag.IsDir() {
				models = append(models, dir.Name()+":"+tag.Name())
			}
		}
	}
	return models
}

func pickFastOllamaModel(models []string) string {
	for _, m := range models {
		low := strings.ToLower(m)
		if strings.HasPrefix(low, "qwen") && (strings.Contains(low, "0.5b") || strings.Contains(low, "0.6b") || strings.Contains(low, "1.5b")) {
			return m
		}
	}
	for _, m := range models {
		if strings.HasPrefix(strings.ToLower(m), "gemma3:1b") {
			return m
		}
	}
	for _, m := range models {
		low := strings.ToLower(m)
		if !strings.Contains(low, "embed") && !strings.Contains(low, "bge") {
			return m
		}
	}
	if len(models) > 0 {
		return models[0]
	}
	return ""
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
