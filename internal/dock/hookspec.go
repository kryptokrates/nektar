package dock

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/speakeasy-api/agenthooks"
	"github.com/speakeasy-api/agenthooks/install"

	"github.com/kryptokrates/nektar/internal/buildinfo"
	"github.com/kryptokrates/nektar/internal/core"
)

// AllHookProviders lists the 10 Tier-1 coding agents supported by Nektar's universal agenthooks runner.
func AllHookProviders() []agenthooks.Provider {
	return []agenthooks.Provider{
		agenthooks.ProviderClaudeCode,
		agenthooks.ProviderCursor,
		agenthooks.ProviderCodex,
		agenthooks.ProviderGemini,
		agenthooks.ProviderOpenCode,
		agenthooks.ProviderKimi,
		agenthooks.ProviderOpenClaw,
		agenthooks.ProviderAntigravity,
		agenthooks.ProviderCopilotCLI,
		agenthooks.ProviderVSCodeCopilot,
	}
}

// ProviderForDockClient maps a Nektar dock client ID to its Tier-1 agenthooks.Provider, if supported.
func ProviderForDockClient(clientID string) (agenthooks.Provider, bool) {
	switch core.NormalizeDockClientID(clientID) {
	case "claude", "claude-code":
		return agenthooks.ProviderClaudeCode, true
	case "cursor":
		return agenthooks.ProviderCursor, true
	case "codex":
		return agenthooks.ProviderCodex, true
	case "gemini", "gemini-cli":
		return agenthooks.ProviderGemini, true
	case "opencode":
		return agenthooks.ProviderOpenCode, true
	case "kimi", "kimi-code":
		return agenthooks.ProviderKimi, true
	case "openclaw":
		return agenthooks.ProviderOpenClaw, true
	case "antigravity", "agy":
		return agenthooks.ProviderAntigravity, true
	case "copilot", "copilot-cli":
		return agenthooks.ProviderCopilotCLI, true
	case "vscode", "vscode-copilot":
		return agenthooks.ProviderVSCodeCopilot, true
	default:
		return "", false
	}
}

// DockClientForProvider maps an agenthooks.Provider back to Nektar's canonical dock client ID.
func DockClientForProvider(p agenthooks.Provider) string {
	switch p {
	case agenthooks.ProviderClaudeCode:
		return "claude"
	case agenthooks.ProviderCursor:
		return "cursor"
	case agenthooks.ProviderCodex:
		return "codex"
	case agenthooks.ProviderGemini:
		return "gemini"
	case agenthooks.ProviderOpenCode:
		return "opencode"
	case agenthooks.ProviderKimi:
		return "kimi"
	case agenthooks.ProviderOpenClaw:
		return "openclaw"
	case agenthooks.ProviderAntigravity:
		return "antigravity"
	case agenthooks.ProviderCopilotCLI:
		return "copilot"
	case agenthooks.ProviderVSCodeCopilot:
		return "vscode"
	default:
		return strings.ToLower(strings.TrimSpace(string(p)))
	}
}

// DeclarativeHookManifest returns the single canonical agenthooks install.Manifest shared across all 10 Tier-1 agents.
func DeclarativeHookManifest(exeCommand string) install.Manifest {
	cmd := strings.TrimSpace(exeCommand)
	if cmd == "" {
		cmd = "nektar"
	}
	return install.Manifest{
		Command: []string{cmd},
		Identity: install.Identity{
			Name:        "nektar",
			Version:     buildinfo.CleanVersion(),
			Description: "Private memory and verifiable execution traces across all your AI apps.",
		},
		Fail: agenthooks.FailOpen,
		Hooks: []install.HookSpec{
			{Kind: agenthooks.KindSessionStart, Blocking: true, Timeout: 5 * time.Second},
			{Kind: agenthooks.KindPromptSubmitted, Blocking: true, Timeout: 5 * time.Second},
			{Kind: agenthooks.KindToolPre, Blocking: true, Timeout: 5 * time.Second},
			{Kind: agenthooks.KindToolPost, Blocking: false, Timeout: 10 * time.Second},
			{Kind: agenthooks.KindCompactPre, Blocking: false, Timeout: 10 * time.Second},
			{Kind: agenthooks.KindStop, Blocking: true, Timeout: 10 * time.Second},
		},
	}
}

// FormatHookRunCommand returns the canonical CLI command string invoking Nektar's unified Tier-1 hook runner.
func FormatHookRunCommand(exePath string, provider agenthooks.Provider) string {
	exe := strings.TrimSpace(exePath)
	if exe == "" || exe == "nektar" {
		return "nektar hook run --provider=" + string(provider)
	}
	return quoteHookCommand(exe, "hook run --provider="+string(provider))
}

func claudeHookEntriesForExe(exePath string) map[string]hookEventEntry {
	cmd := FormatHookRunCommand(exePath, agenthooks.ProviderClaudeCode)
	return map[string]hookEventEntry{
		"SessionStart":     {cmd: cmd, nested: true},
		"UserPromptSubmit": {cmd: cmd, nested: true},
		"PreToolUse":       {cmd: cmd, nested: true},
		"PostToolUse":      {cmd: cmd, nested: true},
		"PreCompact":       {cmd: cmd, nested: true},
		"Stop":             {cmd: cmd, nested: true},
	}
}

func cursorHookEntriesForExe(exePath string) map[string]hookEventEntry {
	cmd := FormatHookRunCommand(exePath, agenthooks.ProviderCursor)
	return map[string]hookEventEntry{
		"sessionStart":       {cmd: cmd},
		"beforeSubmitPrompt": {cmd: cmd},
		"preToolUse":         {cmd: cmd},
		"postToolUse":        {cmd: cmd},
		"preCompact":         {cmd: cmd},
		"stop":               {cmd: cmd},
	}
}

func codexHookEntriesForExe(exePath string) map[string]hookEventEntry {
	cmd := FormatHookRunCommand(exePath, agenthooks.ProviderCodex)
	asyncCmd := cmd + " --async"
	return map[string]hookEventEntry{
		"SessionStart":     {cmd: cmd, nested: true, timeout: 5},
		"UserPromptSubmit": {cmd: cmd, nested: true, timeout: 5},
		"PreToolUse":       {cmd: cmd, nested: true, timeout: 5},
		"PostToolUse":      {cmd: asyncCmd, nested: true, timeout: 10},
		"PreCompact":       {cmd: asyncCmd, nested: true, timeout: 10},
		"Stop":             {cmd: cmd, nested: true, timeout: 10},
	}
}

var codexHookEventLabels = map[string]string{
	"SessionStart":     "session_start",
	"UserPromptSubmit": "user_prompt_submit",
	"PreToolUse":       "pre_tool_use",
	"PostToolUse":      "post_tool_use",
	"PreCompact":       "pre_compact",
	"Stop":             "stop",
}

func antigravityHookHandlerForExe(exePath string) map[string]any {
	base := FormatHookRunCommand(exePath, agenthooks.ProviderAntigravity)
	cmdEntry := func(event string, timeout int) map[string]any {
		return map[string]any{
			"type":    "command",
			"command": base + " --event=" + event,
			"timeout": timeout,
		}
	}
	return map[string]any{
		"enabled":      true,
		"SessionStart": []map[string]any{cmdEntry("SessionStart", 5)},
		"PreToolUse": []map[string]any{{
			"matcher": "*",
			"hooks":   []map[string]any{cmdEntry("PreToolUse", 5)},
		}},
		"PostToolUse": []map[string]any{{
			"matcher": "*",
			"hooks":   []map[string]any{cmdEntry("PostToolUse", 10)},
		}},
		"Stop": []map[string]any{cmdEntry("Stop", 10)},
	}
}

func geminiHookEntriesForExe(exePath string) map[string]hookEventEntry {
	cmd := FormatHookRunCommand(exePath, agenthooks.ProviderGemini)
	return map[string]hookEventEntry{
		"SessionStart": {cmd: cmd, nested: true},
		"BeforeAgent":  {cmd: cmd, nested: true},
		"BeforeTool":   {cmd: cmd, nested: true},
		"AfterTool":    {cmd: cmd, nested: true},
		"PreCompress":  {cmd: cmd, nested: true},
		"AfterAgent":   {cmd: cmd, nested: true},
	}
}

// RenderClaudePluginHooksJSON deterministically renders `.claude-plugin/hooks/hooks.json`.
func RenderClaudePluginHooksJSON() ([]byte, error) {
	cmd := FormatHookRunCommand("nektar", agenthooks.ProviderClaudeCode)
	events := []string{"PreCompact", "PostToolUse", "PreToolUse", "SessionStart", "Stop", "UserPromptSubmit"}
	hooks := make(map[string]any, len(events))
	for _, ev := range events {
		hooks[ev] = []map[string]any{{
			"hooks": []map[string]any{{
				"type":    "command",
				"command": cmd,
			}},
		}}
	}
	b, err := json.MarshalIndent(map[string]any{"hooks": hooks}, "", "  ")
	if err != nil {
		return nil, err
	}
	return append(b, '\n'), nil
}

// RenderCursorPluginHooksJSON deterministically renders `.cursor-plugin/hooks/hooks.json`.
func RenderCursorPluginHooksJSON() ([]byte, error) {
	cmd := FormatHookRunCommand("nektar", agenthooks.ProviderCursor)
	events := []string{"beforeSubmitPrompt", "postToolUse", "preCompact", "preToolUse", "sessionStart", "stop"}
	hooks := make(map[string]any, len(events))
	for _, ev := range events {
		hooks[ev] = []map[string]any{{
			"type":    "command",
			"command": cmd,
		}}
	}
	b, err := json.MarshalIndent(map[string]any{
		"version": 1,
		"hooks":   hooks,
	}, "", "  ")
	if err != nil {
		return nil, err
	}
	return append(b, '\n'), nil
}

// ClientHasHooksWired reports whether clientID currently has Nektar Tier-1 lifecycle hooks configured
// on disk (so Tier-2 MCP handshake instructions avoid double context injection).
func ClientHasHooksWired(home, clientID string) bool {
	home = strings.TrimSpace(home)
	if home == "" {
		home, _ = os.UserHomeDir()
	}
	if home == "" {
		return false
	}
	switch core.NormalizeDockClientID(clientID) {
	case "claude", "claude-code":
		return isClaudePluginInstalled(home) || claudeHooksEnabled(home)
	case "cursor":
		return cursorHooksEnabled(home)
	case "codex":
		return codexHooksEnabled(home)
	case "gemini", "gemini-cli":
		return geminiHooksEnabled(filepath.Join(home, ".gemini", "settings.json"))
	case "antigravity", "agy":
		return antigravityHooksEnabled(home)
	case "copilot", "copilot-cli":
		return fileContainsAnyHook(filepath.Join(home, ".copilot", "hooks.json"))
	case "vscode", "vscode-copilot":
		return fileContainsAnyHook(filepath.Join(home, ".vscode", "hooks.json"))
	default:
		return false
	}
}
