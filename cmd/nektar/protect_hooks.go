package main

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/kryptokrates/nektar/internal/cli"
	"github.com/kryptokrates/nektar/internal/cli/hermeswire"
)

type gateHookClientResult struct {
	Client  string `json:"client"`
	Label   string `json:"label"`
	Path    string `json:"path"`
	Armed   bool   `json:"armed"`
	Changed bool   `json:"changed"`
	Error   string `json:"error,omitempty"`
}

type gateHookTarget struct {
	id         string
	label      string
	detectDir  string
	configPath string
	kind       string // "claude" | "cursor" | "gemini"
	clientFlag string
}

func resolveProtectHome(override string) string {
	if h := strings.TrimSpace(override); h != "" {
		return h
	}
	home, _ := os.UserHomeDir()
	return home
}

func isRealProtectHome(home string) bool {
	if strings.TrimSpace(home) == "" || os.Getenv("NEKTAR_ISOLATED_DAEMON") == "1" || isTempDirPath(home) {
		return false
	}
	realHome, err := os.UserHomeDir()
	if err != nil || strings.TrimSpace(realHome) == "" {
		return false
	}
	return strings.EqualFold(filepath.Clean(home), filepath.Clean(realHome))
}

func resolveHermesDirForProtect(home string) string {
	if isRealProtectHome(home) {
		if envHome := strings.TrimSpace(os.Getenv("HERMES_HOME")); envHome != "" {
			return envHome
		}
	}
	if runtime.GOOS == "windows" {
		if winDir := findWindowsHermesDir(home); winDir != "" {
			return winDir
		}
	}
	return filepath.Join(home, ".hermes")
}

func findWindowsHermesDir(home string) string {
	cand := filepath.Join(home, "AppData", "Local", "hermes")
	if st, err := os.Stat(cand); err == nil && st.IsDir() {
		return cand
	}
	if !isRealProtectHome(home) {
		return ""
	}
	localApp := strings.TrimSpace(os.Getenv("LOCALAPPDATA"))
	if localApp == "" {
		return ""
	}
	candApp := filepath.Join(localApp, "hermes")
	if st, err := os.Stat(candApp); err == nil && st.IsDir() { //nolint:gosec // G703: local user %LOCALAPPDATA%\hermes dir
		return candApp
	}
	return ""
}

func gateHookTargetsForHome(home string) []gateHookTarget {
	if strings.TrimSpace(home) == "" {
		return nil
	}
	agyDir := filepath.Join(home, ".gemini", "config")
	hermesDir := resolveHermesDirForProtect(home)
	out := []gateHookTarget{
		{
			id:         "claude",
			label:      "Claude Code",
			detectDir:  filepath.Join(home, ".claude"),
			configPath: filepath.Join(home, ".claude", "settings.json"),
			kind:       "claude",
			clientFlag: "claude",
		},
		{
			id:         "cursor",
			label:      "Cursor",
			detectDir:  filepath.Join(home, ".cursor"),
			configPath: filepath.Join(home, ".cursor", "hooks.json"),
			kind:       "cursor",
			clientFlag: "cursor",
		},
		{
			id:         "codex",
			label:      "Codex CLI",
			detectDir:  filepath.Join(home, ".codex"),
			configPath: filepath.Join(home, ".codex", "hooks.json"),
			kind:       "claude",
			clientFlag: "codex",
		},
		{
			id:         "gemini",
			label:      "Gemini CLI",
			detectDir:  filepath.Join(home, ".gemini"),
			configPath: filepath.Join(home, ".gemini", "settings.json"),
			kind:       "gemini",
			clientFlag: "gemini",
		},
		{
			id:         "antigravity",
			label:      "Antigravity",
			detectDir:  agyDir,
			configPath: filepath.Join(agyDir, "hooks.json"),
			kind:       "antigravity",
			clientFlag: "antigravity",
		},
		{
			id:         "devin",
			label:      "Devin",
			detectDir:  resolveDevinDirForProtect(home),
			configPath: filepath.Join(resolveDevinDirForProtect(home), "hooks.v1.json"),
			kind:       "devin",
			clientFlag: "devin",
		},
		{
			id:         "windsurf",
			label:      "Windsurf",
			detectDir:  filepath.Join(home, ".codeium", "windsurf"),
			configPath: filepath.Join(home, ".codeium", "windsurf", "hooks.json"),
			kind:       "windsurf",
			clientFlag: "windsurf",
		},
		{
			id:         "hermes",
			label:      "Hermes Agent",
			detectDir:  hermesDir,
			configPath: filepath.Join(hermesDir, "config.yaml"),
			kind:       "hermes",
			clientFlag: "hermes",
		},
	}
	// Also discover OpenBot per-agent workspaces (~/OpenBot/Agents/<name>/.claude/settings.json)
	// so `nektar setup` and `nektar protect` guard OpenBot alongside Claude Code, Cursor, and Codex.
	openBotAgentsRoot := filepath.Join(home, "OpenBot", "Agents")
	if entries, err := os.ReadDir(openBotAgentsRoot); err == nil {
		for _, e := range entries {
			if !e.IsDir() || strings.HasPrefix(e.Name(), ".") {
				continue
			}
			agentDir := filepath.Join(openBotAgentsRoot, e.Name())
			out = append(out, gateHookTarget{
				id:         "openbot",
				label:      "OpenBot (" + e.Name() + ")",
				detectDir:  agentDir,
				configPath: filepath.Join(agentDir, ".claude", "settings.json"),
				kind:       "claude",
				clientFlag: "claude",
			})
		}
	}
	return out
}

func resolveNektarGateExecutable() string {
	if p := findRealHomeNektarBinary(); p != "" {
		slashP := filepath.ToSlash(p)
		if strings.ContainsRune(slashP, ' ') {
			return fmt.Sprintf("%q", slashP)
		}
		return slashP
	}
	if exe, err := os.Executable(); err == nil && strings.TrimSpace(exe) != "" {
		base := strings.ToLower(filepath.Base(exe))
		if strings.HasPrefix(base, "nektar") && !strings.Contains(base, ".test") {
			slashExe := filepath.ToSlash(exe)
			if strings.ContainsRune(slashExe, ' ') {
				return fmt.Sprintf("%q", slashExe)
			}
			return slashExe
		}
	}
	if found, err := exec.LookPath("nektar"); err == nil && strings.TrimSpace(found) != "" {
		return "nektar"
	}
	if runtime.GOOS == "windows" {
		return "nektar.exe"
	}
	return "nektar"
}

func buildGateHookCommand(exeCmd, clientFlag, mode, shard, credPath string) string {
	return cli.BuildUnifiedGateHookCommand(exeCmd, clientFlag, mode, shard, defaultProtectShard, credPath)
}

func isNektarGateHookCommand(cmd string) bool {
	return cli.IsNektarGateHookCommand(cmd)
}

func syncGateHooksAcrossClients(home, mode, shard, credPath string, explicitTargets []string, remove bool) []gateHookClientResult {
	targets := gateHookTargetsForHome(home)
	if len(targets) == 0 {
		return nil
	}
	selected := make(map[string]bool)
	for _, t := range explicitTargets {
		clean := strings.ToLower(strings.TrimSpace(t))
		if clean != "" && clean != "auto" {
			selected[clean] = true
		}
	}
	exeCmd := resolveNektarGateExecutable()
	var results []gateHookClientResult

	for _, tgt := range targets {
		if len(selected) > 0 && !selected[tgt.id] {
			continue
		}
		if len(selected) == 0 && !isProtectTargetAppInstalled(home, tgt.id) {
			continue
		}
		dirInfo, dirErr := os.Stat(tgt.detectDir)
		_, fileErr := os.Stat(tgt.configPath)
		detected := (dirErr == nil && dirInfo.IsDir()) || fileErr == nil
		if !detected && len(selected) == 0 {
			continue
		}
		if remove && fileErr != nil {
			continue
		}
		effCredPath := resolveHarnessOrFallbackCredPath(credPath, tgt.clientFlag)
		cmdStr := buildGateHookCommand(exeCmd, tgt.clientFlag, mode, shard, effCredPath)
		var changed bool
		var err error
		switch tgt.kind {
		case "cursor":
			changed, err = cli.MergeCursorGateHookFile(tgt.configPath, cmdStr, remove)
		case "gemini":
			changed, err = cli.MergeMatcherGateHookFile(tgt.configPath, "BeforeTool", cmdStr, remove)
		case "antigravity":
			changed, err = cli.MergeAntigravityGateHookFile(tgt.configPath, cmdStr, remove)
		case "devin":
			changed, err = cli.MergeDevinGateHookFile(tgt.configPath, cmdStr, remove)
		case "windsurf":
			changed, err = cli.MergeWindsurfGateHookFile(tgt.configPath, cmdStr, remove)
		case "hermes":
			changed, err = mergeHermesGateConfigFile(home, tgt.configPath, cmdStr, mode, remove)
		default:
			changed, err = cli.MergeMatcherGateHookFile(tgt.configPath, "PreToolUse", cmdStr, remove)
		}
		if changed && err == nil && tgt.id == "codex" {
			refreshCodexHookTrustViaCompanion(home)
		}
		res := gateHookClientResult{
			Client:  tgt.id,
			Label:   tgt.label,
			Path:    tgt.configPath,
			Armed:   !remove && err == nil,
			Changed: changed,
		}
		if err != nil {
			res.Error = err.Error()
		}
		results = append(results, res)
	}
	return results
}

func detectArmedGateClients(home string) []string {
	if strings.TrimSpace(home) == "" {
		home = resolveProtectHome("")
	}
	var armed []string
	openBotCount := 0
	for _, tgt := range gateHookTargetsForHome(home) {
		if !isProtectTargetAppInstalled(home, tgt.id) {
			continue
		}
		raw, err := os.ReadFile(filepath.Clean(tgt.configPath)) //nolint:gosec // standard user IDE hook config path
		if err != nil {
			continue
		}
		if tgt.kind == "hermes" {
			if hermeswire.IsGateArmedInConfigBytes(raw) {
				armed = append(armed, tgt.label)
			}
			continue
		}
		if cli.IsGateArmedInJSONBytes(raw) {
			if tgt.id == "openbot" {
				openBotCount++
				continue
			}
			armed = append(armed, tgt.label)
		}
	}
	if openBotCount == 1 {
		armed = append(armed, "OpenBot")
	} else if openBotCount > 1 {
		armed = append(armed, fmt.Sprintf("OpenBot (%d agents)", openBotCount))
	}
	return armed
}

func findRealHomeNektarBinary() string {
	if runtime.GOOS == "windows" {
		if localApp := strings.TrimSpace(os.Getenv("LOCALAPPDATA")); localApp != "" {
			cand := filepath.Join(localApp, "nektar", "nektar.exe")
			if st, err := os.Stat(cand); err == nil && !st.IsDir() { //nolint:gosec // G703: standard %LOCALAPPDATA%\nektar binary path
				return cand
			}
		}
	}
	if looked, err := exec.LookPath("nektar"); err == nil && strings.TrimSpace(looked) != "" && !isTempDirPath(looked) {
		return looked
	}
	return ""
}

func resolveHermesNektarBinaryForConfig(home string) string {
	if isRealProtectHome(home) {
		if p := findRealHomeNektarBinary(); p != "" {
			return p
		}
	}
	if exe, err := os.Executable(); err == nil && strings.TrimSpace(exe) != "" {
		base := strings.ToLower(filepath.Base(exe))
		if !strings.Contains(base, ".test") && (!isRealProtectHome(home) || !isTempDirPath(exe)) {
			return exe
		}
	}
	if looked, err := exec.LookPath("nektar"); err == nil && strings.TrimSpace(looked) != "" {
		return looked
	}
	return ""
}

func mergeHermesGateConfigFile(home, cfgPath, cmdStr, mode string, remove bool) (bool, error) {
	failClosed := strings.EqualFold(strings.TrimSpace(mode), "strict")
	exePath := resolveHermesNektarBinaryForConfig(home)
	hermesDir := filepath.Dir(cfgPath)
	changed, err := hermeswire.MergeGateHookYAML(cfgPath, cmdStr, failClosed, remove)
	if err != nil {
		return changed, err
	}
	_ = hermeswire.SyncHooksAllowlistFile(hermesDir, exePath, cmdStr, remove)
	_ = os.Remove(filepath.Join(hermesDir, "nektar.json"))
	// Also keep any existing named Hermes profile config.yaml files (`<hermesDir>/profiles/*/config.yaml`) synchronized.
	profilesDir := filepath.Join(hermesDir, "profiles")
	if entries, rErr := os.ReadDir(profilesDir); rErr == nil {
		for _, ent := range entries {
			if !ent.IsDir() {
				continue
			}
			profDir := filepath.Join(profilesDir, ent.Name())
			_ = os.Remove(filepath.Join(profDir, "nektar.json"))
			profCfg := filepath.Join(profDir, "config.yaml")
			if _, sErr := os.Stat(profCfg); sErr == nil {
				if pCh, pErr := hermeswire.MergeGateHookYAML(profCfg, cmdStr, failClosed, remove); pErr == nil && pCh {
					_ = hermeswire.SyncHooksAllowlistFile(profDir, exePath, cmdStr, remove)
					changed = true
				}
			}
		}
	}
	return changed, nil
}

func refreshCodexHookTrustViaCompanion(home string) {
	selfExe, _ := os.Executable()
	compBin := findLocalMemoryCompanionBinary(selfExe)
	if compBin == "" {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, compBin, "dock", "apply", "-clients", "codex") //nolint:gosec // verified co-installed companion
	env := os.Environ()
	if strings.TrimSpace(home) != "" {
		env = append(env, "HOME="+home, "USERPROFILE="+home)
	}
	if strings.TrimSpace(selfExe) != "" {
		env = append(env, "NEKTAR_MCP_BRIDGE_EXE="+selfExe)
	}
	cmd.Env = env
	_ = cmd.Run()
}
