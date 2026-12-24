// Package glasswall implements Nektar's 3-Zone Default-Deny GlassWall posture switch,
// canonical agent ID normalization, shellcanon AST-verified prefix extraction/compilation,
// and opt-in secret-free prefix learning. It is strictly a pure-Go Layer-1 package with
// zero LLM calls and zero net/http imports; all authorization remains in :18420's Law Book
// and signed brc181_escalations (arXiv:2506.13246v1 aligned).
package glasswall

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/kryptokrates/nektar-core/core"
)

const (
	// ModeGuardrail blocks DENIED/self-protection/Active Law bans while letting UNPROVABLE actions run.
	ModeGuardrail = "guardrail"
	// ModeStrict fails closed on UNPROVABLE actions (default-deny), filing a pending escalation on :18420.
	ModeStrict = "strict"

	// ConfigVersion is the current schema version of ~/.nektar/glass-wall.json.
	ConfigVersion = 1

	// EnvConfigPath overrides ~/.nektar/glass-wall.json (useful for isolated tests).
	EnvConfigPath = "NEKTAR_GLASSWALL_PATH"
	// EnvLearnedPath overrides ~/.nektar/glass-wall-learned.json (useful for isolated tests).
	EnvLearnedPath = "NEKTAR_GLASSWALL_LEARNED_PATH"
)

// Config is the thin live posture & learning switch persisted at ~/.nektar/glass-wall.json.
// By design it stores ZERO allowlist rules and ZERO approval grants.
type Config struct {
	Version int                          `json:"version"`
	Agents  map[string]string            `json:"agents,omitempty"`
	Spaces  map[string]map[string]string `json:"spaces,omitempty"`
	Learn   map[string]bool              `json:"learn,omitempty"`
	corrupt bool
}

// Corrupt reports whether the underlying glass-wall.json existed but failed parse/schema checks.
func (c *Config) Corrupt() bool {
	return c != nil && c.corrupt
}

// NewDefaultConfig returns an empty version-1 Config representing the 3-Zone Smart Default.
func NewDefaultConfig() *Config {
	return &Config{
		Version: ConfigVersion,
		Agents:  make(map[string]string),
		Spaces:  make(map[string]map[string]string),
		Learn:   make(map[string]bool),
	}
}

func isValidMode(m string) bool {
	return m == ModeGuardrail || m == ModeStrict
}

// NormalizeAgentID canonicalizes harness and bot aliases before 3-Zone lookup so daytime IDEs
// never accidentally fall into the unknown -> strict bucket.
func NormalizeAgentID(raw string) string {
	s := strings.ToLower(strings.TrimSpace(raw))
	switch s {
	case "claude", "claude-code", "claudecode":
		return "claude"
	case "cursor":
		return "cursor"
	case "codex", "codex-cli", "codexcli":
		return "codex"
	case "gemini", "gemini-cli", "geminicli":
		return "gemini"
	case "antigravity", "agy":
		return "antigravity"
	case "hermes", "hermes-agent", "hermesagent":
		return "hermes"
	case "openclaw", "open-claw", "open_claw", "openbot", "open-bot", "open_bot":
		return "openclaw"
	case "web", "telegram", "discord", "cron":
		return s
	default:
		return s
	}
}

// DefaultModeForAgent applies the 3-Zone Smart Default after normalizing agent aliases:
// daytime IDEs -> guardrail; 24/7 bots, untrusted channels, and unknown agents -> strict.
func DefaultModeForAgent(raw string) string {
	switch NormalizeAgentID(raw) {
	case "claude", "cursor", "codex", "gemini", "antigravity":
		return ModeGuardrail
	default:
		return ModeStrict
	}
}

// ZoneLabel returns the plain-English glasswall zone label for an agent ID.
func ZoneLabel(raw string) string {
	switch NormalizeAgentID(raw) {
	case "claude", "cursor", "codex", "gemini", "antigravity":
		return "Daytime IDE"
	default:
		return "24/7 Bot / Untrusted"
	}
}

// IsCrownJewelAction returns true when a tool call touches crown-jewel assets that always
// remain strict / fail-closed regardless of agent posture.
func IsCrownJewelAction(toolClass, target string) bool {
	low := strings.ToLower(strings.ReplaceAll(strings.TrimSpace(target), `\`, "/"))
	tc := strings.ToLower(strings.TrimSpace(toolClass))
	if tc == "wallet_spend" || tc == "export" || tc == "authority" || tc == "locked_vault" {
		return true
	}
	for _, marker := range []string{"[!lock]", "locked vault", "/wallet/", "wallet.sqlite", "nektar.sqlite", "nektar-memory.sqlite", "/.nektar-memory/", "identity.json", "bsecret://"} {
		if strings.Contains(low, marker) {
			return true
		}
	}
	return false
}

// ActionModeRequest describes a single tool call evaluated for effective Glass Wall posture.
type ActionModeRequest struct {
	Agent       string
	Space       string
	ToolClass   string
	Target      string
	CLIFallback string
	CLIExplicit bool
}

// ResolveEffectiveModeForAction applies crown-jewel fail-closed locking on top of ResolveEffectiveMode:
// crown-jewel actions always remain strict regardless of agent overrides or explicit -mode guardrail.
func ResolveEffectiveModeForAction(cfg *Config, req ActionModeRequest) string {
	if IsCrownJewelAction(req.ToolClass, req.Target) {
		return ModeStrict
	}
	return ResolveEffectiveMode(cfg, req.Agent, req.Space, req.CLIFallback, req.CLIExplicit)
}

// ResolveEffectiveMode determines the live posture for an UNPROVABLE action.
// Precedence: corrupt -> strict; (space, agent) -> agent -> explicit CLI flag -> 3-Zone Default.
func ResolveEffectiveMode(cfg *Config, agent, space, cliFallback string, cliExplicit bool) string {
	if cfg != nil && cfg.corrupt {
		return ModeStrict
	}
	norm := NormalizeAgentID(agent)
	if m, ok := cfg.lookupOverride(norm, strings.TrimSpace(space)); ok {
		return m
	}
	if cliExplicit {
		if fb := strings.ToLower(strings.TrimSpace(cliFallback)); isValidMode(fb) {
			return fb
		}
	}
	return DefaultModeForAgent(norm)
}

func (c *Config) lookupOverride(normAgent, space string) (string, bool) {
	if c == nil || c.corrupt {
		return "", false
	}
	if space != "" {
		if m, ok := c.Spaces[space][normAgent]; ok && isValidMode(m) {
			return m, true
		}
	}
	if m, ok := c.Agents[normAgent]; ok && isValidMode(m) {
		return m, true
	}
	return "", false
}

// IsLearnEnabled reports whether opt-in coarse prefix learning is enabled for agent.
func (c *Config) IsLearnEnabled(agent string) bool {
	if c == nil || c.corrupt || c.Learn == nil {
		return false
	}
	return c.Learn[NormalizeAgentID(agent)]
}

// SetMode updates the live posture for agent globally (when space == "") or scoped to space.
func (c *Config) SetMode(agent, space, mode string) error {
	if c == nil {
		return errors.New("glasswall: nil config")
	}
	norm := NormalizeAgentID(agent)
	if norm == "" {
		return errors.New("glasswall: agent id is required")
	}
	m := strings.ToLower(strings.TrimSpace(mode))
	if !isValidMode(m) {
		return fmt.Errorf("glasswall: invalid mode %q (expected guardrail or strict)", mode)
	}
	sp := strings.TrimSpace(space)
	if sp == "" {
		if c.Agents == nil {
			c.Agents = make(map[string]string)
		}
		c.Agents[norm] = m
		return nil
	}
	if c.Spaces == nil {
		c.Spaces = make(map[string]map[string]string)
	}
	if c.Spaces[sp] == nil {
		c.Spaces[sp] = make(map[string]string)
	}
	c.Spaces[sp][norm] = m
	return nil
}

// SetLearn toggles opt-in AST-safe prefix learning for agent.
func (c *Config) SetLearn(agent string, enabled bool) error {
	if c == nil {
		return errors.New("glasswall: nil config")
	}
	norm := NormalizeAgentID(agent)
	if norm == "" {
		return errors.New("glasswall: agent id is required")
	}
	if c.Learn == nil {
		c.Learn = make(map[string]bool)
	}
	if enabled {
		c.Learn[norm] = true
	} else {
		delete(c.Learn, norm)
	}
	return nil
}

// DefaultConfigPath returns NEKTAR_GLASSWALL_PATH or ~/.nektar/glass-wall.json.
func DefaultConfigPath() string {
	if ov := strings.TrimSpace(os.Getenv(EnvConfigPath)); ov != "" {
		return filepath.Clean(ov)
	}
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return ""
	}
	return filepath.Join(home, ".nektar", "glass-wall.json")
}

// Load reads glass-wall.json. A missing file yields the clean 3-Zone Default.
// Any read/JSON/schema error returns a Config marked corrupt so callers fail closed to strict.
func Load(path string) (*Config, error) {
	clean := strings.TrimSpace(path)
	if clean == "" {
		return NewDefaultConfig(), nil
	}
	raw, err := os.ReadFile(filepath.Clean(clean)) // #nosec G304 -- operator-controlled local glasswall config path
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return NewDefaultConfig(), nil
		}
		return &Config{Version: ConfigVersion, corrupt: true}, fmt.Errorf("glasswall: read %s: %w", clean, err)
	}
	cfg, err := parseAndValidateConfig(raw)
	if err != nil {
		return &Config{Version: ConfigVersion, corrupt: true}, fmt.Errorf("glasswall: invalid %s (failing closed to strict): %w", clean, err)
	}
	return cfg, nil
}

func parseAndValidateConfig(raw []byte) (*Config, error) {
	var cfg Config
	dec := json.NewDecoder(strings.NewReader(string(raw)))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&cfg); err != nil {
		return nil, err
	}
	if cfg.Version != ConfigVersion {
		return nil, fmt.Errorf("unsupported version %d (expected %d)", cfg.Version, ConfigVersion)
	}
	normAgents := make(map[string]string, len(cfg.Agents))
	for k, v := range cfg.Agents {
		m := strings.ToLower(strings.TrimSpace(v))
		if !isValidMode(m) {
			return nil, fmt.Errorf("invalid agent mode %q for %q", v, k)
		}
		normAgents[NormalizeAgentID(k)] = m
	}
	cfg.Agents = normAgents

	normSpaces := make(map[string]map[string]string, len(cfg.Spaces))
	for sp, byAgent := range cfg.Spaces {
		cleanSp := strings.TrimSpace(sp)
		if cleanSp == "" {
			return nil, errors.New("empty space key")
		}
		dst := make(map[string]string, len(byAgent))
		for k, v := range byAgent {
			m := strings.ToLower(strings.TrimSpace(v))
			if !isValidMode(m) {
				return nil, fmt.Errorf("invalid space mode %q for (%s, %s)", v, cleanSp, k)
			}
			dst[NormalizeAgentID(k)] = m
		}
		normSpaces[cleanSp] = dst
	}
	cfg.Spaces = normSpaces

	normLearn := make(map[string]bool, len(cfg.Learn))
	for k, v := range cfg.Learn {
		if v {
			normLearn[NormalizeAgentID(k)] = true
		}
	}
	cfg.Learn = normLearn
	return &cfg, nil
}

// Save atomically persists cfg with 0600 permissions and OS ACL hardening.
func Save(path string, cfg *Config) error {
	clean := strings.TrimSpace(path)
	if clean == "" {
		return errors.New("glasswall: config path is required")
	}
	if cfg == nil {
		return errors.New("glasswall: nil config")
	}
	if cfg.corrupt {
		return errors.New("glasswall: refusing to overwrite corrupt config without explicit reset")
	}
	out := *cfg
	out.Version = ConfigVersion
	raw, err := json.MarshalIndent(out, "", "  ")
	if err != nil {
		return err
	}
	raw = append(raw, '\n')
	if _, err := parseAndValidateConfig(raw); err != nil {
		return err
	}
	dir := filepath.Dir(clean)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, "glass-wall-*.tmp")
	if err != nil {
		return err
	}
	tmpPath := tmp.Name()
	if _, err := tmp.Write(raw); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmpPath)
		return err
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpPath)
		return err
	}
	if err := os.Chmod(tmpPath, 0o600); err != nil { // #nosec G302 -- private owner config
		_ = os.Remove(tmpPath)
		return err
	}
	if err := os.Rename(tmpPath, clean); err != nil {
		_ = os.Remove(tmpPath)
		return err
	}
	_ = core.HardenSecretFileACL(clean)
	return nil
}

// KnownAgents returns the canonical agent roster displayed in status and the Control Panel.
func KnownAgents() []string {
	return []string{"claude", "cursor", "codex", "gemini", "antigravity", "hermes", "openclaw"}
}
