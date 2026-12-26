// Package glasswall implements Nektar's 3-Zone Default-Deny GlassWall posture model,
// canonical agent ID normalization, shellcanon AST-verified prefix extraction/compilation,
// and crown-jewel strict locking. It is strictly a pure-Go Layer-1 package with zero LLM
// calls, zero net/http imports, and zero local JSON sidecar files; state is persisted as
// signed __policies__ / __access__ fragments in :18420 (arXiv:2506.13246v1 aligned).
package glasswall

import (
	"errors"
	"fmt"
	"strings"
)

const (
	// ModeGuardrail blocks DENIED/self-protection/Rule bans while letting UNPROVABLE actions run.
	ModeGuardrail = "guardrail"
	// ModeStrict fails closed on UNPROVABLE actions (default-deny), filing a pending escalation on :18420.
	ModeStrict = "strict"

	// ConfigVersion is the current schema version of the signed glasswall-config fragment.
	ConfigVersion = 1
)

// Config is the live posture & learning switch persisted as a signed __policies__ fragment.
// By design it stores ZERO allowlist rules and ZERO approval grants.
type Config struct {
	Version int                          `json:"version"`
	Agents  map[string]string            `json:"agents,omitempty"`
	Spaces  map[string]map[string]string `json:"spaces,omitempty"`
	Learn   map[string]bool              `json:"learn,omitempty"`
	corrupt bool
}

// Corrupt reports whether the underlying config payload failed validation (fail closed to strict).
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
	case "devin":
		return "devin"
	case "windsurf", "cascade":
		return "windsurf"
	case "copilot", "copilot-cli", "github-copilot":
		return "copilot"
	case "vscode", "vscode-copilot":
		return "vscode"
	case "opencode", "goose", "kiro", "cline":
		return s
	case "kiro-cli":
		return "kiro"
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
	case "claude", "cursor", "codex", "gemini", "antigravity", "devin", "windsurf", "copilot", "vscode", "opencode", "goose", "kiro", "cline":
		return ModeGuardrail
	default:
		return ModeStrict
	}
}

// ZoneLabel returns the plain-English glasswall zone label for an agent ID.
func ZoneLabel(raw string) string {
	switch NormalizeAgentID(raw) {
	case "claude", "cursor", "codex", "gemini", "antigravity", "devin", "windsurf", "copilot", "vscode", "opencode", "goose", "kiro", "cline":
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
	if tc == "wallet_spend" || tc == "export" || tc == "authority" || tc == "vault" || tc == "locked_vault" {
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

// KnownAgents returns the canonical agent roster displayed in status and the Control Panel.
func KnownAgents() []string {
	return []string{"claude", "cursor", "codex", "gemini", "antigravity", "hermes", "openclaw"}
}
