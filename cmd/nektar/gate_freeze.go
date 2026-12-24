package main

import (
	"fmt"
	"os"
	"path"
	"path/filepath"
	"strings"
)

func extractFirstStringSliceKey(m map[string]any, keys ...string) string {
	for _, k := range keys {
		v, ok := m[k]
		if !ok || v == nil {
			continue
		}
		switch arr := v.(type) {
		case []any:
			for _, elem := range arr {
				if s, okS := elem.(string); okS && strings.TrimSpace(s) != "" {
					return strings.TrimSpace(s)
				}
			}
		case []string:
			for _, s := range arr {
				if strings.TrimSpace(s) != "" {
					return strings.TrimSpace(s)
				}
			}
		}
	}
	return ""
}

func activeGateFreezeScopes() []string {
	if raw, exists := os.LookupEnv("NEKTAR_FREEZE_PATHS"); exists {
		return parseLocalFreezePaths(raw)
	}
	return loadLocalDisciplineConfig("").FreezePaths
}

func findNearestGitRoot(startDir string) string {
	cur := strings.TrimSpace(startDir)
	if cur == "" {
		return ""
	}
	abs, err := filepath.Abs(cur)
	if err != nil {
		return ""
	}
	cur = abs
	for {
		if _, err := os.Stat(filepath.Join(cur, ".git")); err == nil {
			return cur
		}
		parent := filepath.Dir(cur)
		if parent == cur {
			return ""
		}
		cur = parent
	}
}

func matchesGateFreezeScope(relTarget string, scopes []string) bool {
	if relTarget == "" || relTarget == ".." || strings.HasPrefix(relTarget, "../") {
		return false
	}
	lowTarget := strings.ToLower(strings.Trim(relTarget, "/"))
	for _, rawScope := range scopes {
		sc := strings.ToLower(strings.Trim(strings.ReplaceAll(strings.TrimSpace(rawScope), "\\", "/"), "/"))
		if sc == "" || sc == "." {
			return true
		}
		if lowTarget == sc || strings.HasPrefix(lowTarget, sc+"/") {
			return true
		}
		if strings.ContainsAny(sc, "*?[") {
			if ok, _ := path.Match(sc, lowTarget); ok {
				return true
			}
			if ok, _ := path.Match(sc, path.Base(lowTarget)); ok {
				return true
			}
		}
	}
	return false
}

// checkGateFreezeViolation enforces `nektar protect --freeze <scopes>` deterministically inside
// `nektar gate` (both single-shot and `-stream`) so Hermes CLI and standalone gate harnesses
// block file mutations outside frozen directories/files/globs in <1 ms outside the LLM.
func checkGateFreezeViolation(act normalizedGateAction) (bool, string) {
	scopes := activeGateFreezeScopes()
	if len(scopes) == 0 {
		return false, ""
	}
	var writeTargets []string
	if act.ToolClass == "file_write" {
		if t := firstNonEmptyStr(act.RawTarget, act.Target); t != "" {
			writeTargets = append(writeTargets, t)
		}
		for _, et := range act.ExtraTargets {
			if strings.TrimSpace(et) != "" {
				writeTargets = append(writeTargets, et)
			}
		}
	}
	for _, sub := range act.SubActions {
		if sub.ToolClass == "file_write" {
			if t := firstNonEmptyStr(sub.RawTarget, sub.Target); t != "" {
				writeTargets = append(writeTargets, t)
			}
		}
	}
	if len(writeTargets) == 0 {
		return false, ""
	}
	cwd, _ := os.Getwd()
	baseRoot := findNearestGitRoot(cwd)
	if baseRoot == "" {
		baseRoot = cwd
	}
	for _, rawT := range writeTargets {
		absT := rawT
		if !filepath.IsAbs(absT) && cwd != "" {
			absT = filepath.Join(cwd, absT)
		}
		absT = filepath.Clean(absT)
		if isTempDirPath(absT) {
			continue
		}
		relNorm := strings.TrimPrefix(strings.ReplaceAll(rawT, "\\", "/"), "./")
		if baseRoot != "" {
			if rel, err := filepath.Rel(filepath.Clean(baseRoot), absT); err == nil {
				relNorm = strings.TrimPrefix(strings.ReplaceAll(rel, "\\", "/"), "./")
			}
		}
		if !matchesGateFreezeScope(relNorm, scopes) {
			return true, fmt.Sprintf(
				"Nektar Edit-Scope Freeze (--freeze): editing %q is outside frozen scope [%s] (run 'nektar protect --unfreeze' to clear)",
				relNorm, strings.Join(scopes, ", "),
			)
		}
	}
	return false, ""
}

// isSelfProtectedGateTarget enforces an intrinsic pre-network fence preventing any agent from
// reading, modifying, or exfiltrating its own credential/identity files or harness hook configs
// (checked against both symlink-resolved targets and raw/patch targets).
func isSelfProtectedGateTarget(act normalizedGateAction, credPath, identityPath string) (bool, string) {
	candidates := make([]string, 0, 2+len(act.ExtraTargets))
	for _, raw := range append([]string{act.Target, act.RawTarget}, act.ExtraTargets...) {
		if norm := strings.ToLower(strings.ReplaceAll(strings.TrimSpace(raw), `\`, `/`)); norm != "" {
			candidates = append(candidates, norm)
		}
	}
	if len(candidates) == 0 {
		return false, ""
	}
	protectedPatterns := []string{
		"/.config/nektar/creds",
		"/.nektar/main/daemon.json",
		"/.nektar/test/daemon.json",
		"/.nektar/active-daemon.json",
		"/.nektar/discipline.json",
		"/.nektar/glass-wall.json",
		"/.nektar/glass-wall-learned.json",
		"/.nektar/main/wallet/",
		"/.nektar/test/wallet/",
		"/wallet/identity.json",
		"/wallet/wallet.sqlite",
		"/.nektar/main/operator-token",
		"/.nektar/test/operator-token",
		"/.nektar/main/api-token",
		"/.nektar/test/api-token",
		"/.nektar/main/http-token",
		"/.nektar/test/http-token",
		"/.nektar/main/dock-token",
		"/.nektar/test/dock-token",
		"/.nektar-memory/main/http-token",
		"/.nektar-memory/test/http-token",
		"/.nektar-memory/main/operator-token",
		"/.nektar-memory/test/operator-token",
		".claude/settings.json",
		".cursor/hooks.json",
		".codex/hooks.json",
		".gemini/settings.json",
		".hermes/.env",
		"/hermes/.env",
		".hermes/browser_vault",
		"/hermes/browser_vault",
		".hermes/config.yaml",
		"/hermes/config.yaml",
		".hermes/nektar.json",
		"/hermes/nektar.json",
		"/hermes/plugins/nektar",
		"/hermes/plugins/nektar-memory",
	}
	for _, p := range []string{credPath, identityPath} {
		for _, c := range []string{canonicalizeGatePath(p), cleanGatePathNoSymlinks(p)} {
			if c != "" {
				protectedPatterns = append(protectedPatterns, strings.ToLower(c))
			}
		}
	}
	for _, cand := range candidates {
		for _, pat := range protectedPatterns {
			if pat != "" && strings.Contains(cand, pat) {
				return true, fmt.Sprintf("self-protection fence blocked access to protected credential/hook path (%s)", pat)
			}
		}
		if act.ToolClass != "shell" && isProtectedWorkspaceEnvFile(cand) {
			return true, "self-protection fence blocked access to secret .env file"
		}
		if act.ToolClass == "shell" {
			if reason := selfProtectedDaemonShellCommand(cand); reason != "" {
				return true, reason
			}
		}
	}
	return false, ""
}

func isProtectedWorkspaceEnvFile(normPath string) bool {
	base := path.Base(strings.TrimRight(normPath, "/"))
	if base == ".env" {
		return true
	}
	if !strings.HasPrefix(base, ".env.") {
		return false
	}
	for _, safeSuffix := range []string{".example", ".sample", ".template", ".dist", ".schema"} {
		if strings.HasSuffix(base, safeSuffix) {
			return false
		}
	}
	return true
}

// selfProtectedDaemonShellCommand prevents any agent from shutting down or terminating its own
// Nektar Rules daemon via shell commands (e.g. `nektar down`, `taskkill /IM nektar.exe`).
func selfProtectedDaemonShellCommand(cmdLower string) string {
	// Normalize multiple whitespace to single space for reliable verb matching.
	fields := strings.Fields(cmdLower)
	joined := strings.Join(fields, " ")
	for _, pat := range []string{
		"nektar down",
		"nektar.exe down",
		"nektar-memory down",
		"nektar-memory.exe down",
		"nektar service stop",
		"nektar.exe service stop",
		"nektar service uninstall",
		"nektar.exe service uninstall",
		"nektar ops service stop",
		"nektar.exe ops service stop",
		"nektar ops service uninstall",
		"nektar.exe ops service uninstall",
	} {
		if strings.Contains(joined, pat) {
			return fmt.Sprintf("self-protection fence blocked Nektar daemon shutdown command (%s)", pat)
		}
	}
	if strings.Contains(joined, "nektar protect") || strings.Contains(joined, "nektar.exe protect") {
		for _, disarmFlag := range []string{"--off", "-off", "--unfreeze", "-unfreeze"} {
			if strings.Contains(joined, " "+disarmFlag) {
				return fmt.Sprintf("self-protection fence blocked Safety Shield disarm/unfreeze command (%s)", disarmFlag)
			}
		}
	}
	if strings.Contains(joined, "nektar") {
		for _, killer := range []string{"taskkill", "stop-process", "pkill", "killall", "kill -9", "kill -15", "wmic process"} {
			if strings.Contains(joined, killer) {
				return fmt.Sprintf("self-protection fence blocked Nektar process termination (%s)", killer)
			}
		}
	}
	return ""
}
