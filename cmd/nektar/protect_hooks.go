package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"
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
			clientFlag: "claude",
		},
		{
			id:         "hermes",
			label:      "Hermes Agent",
			detectDir:  hermesDir,
			configPath: filepath.Join(hermesDir, "nektar.json"),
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
	return fmt.Sprintf("%s gate -client %s -mode %s -space %s -credential %q",
		exeCmd, clientFlag, mode, shard, filepath.ToSlash(credPath))
}

func isNektarGateHookCommand(cmd string) bool {
	norm := strings.ToLower(strings.TrimSpace(cmd))
	if norm == "" || strings.Contains(norm, "nektar-memory") {
		return false
	}
	return strings.Contains(norm, "nektar gate ") ||
		strings.HasSuffix(norm, "nektar gate") ||
		strings.Contains(norm, "nektar.exe gate ") ||
		strings.Contains(norm, `nektar" gate `) ||
		strings.Contains(norm, `nektar.exe" gate `)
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
			changed, err = mergeCursorGateHookFile(tgt.configPath, cmdStr, remove)
		case "gemini":
			changed, err = mergeMatcherGateHookFile(tgt.configPath, "BeforeTool", cmdStr, remove)
		case "antigravity":
			changed, err = mergeAntigravityGateHookFile(tgt.configPath, cmdStr, remove)
		case "hermes":
			changed, err = mergeHermesGateConfigFile(home, tgt.configPath, mode, shard, effCredPath, remove)
		default:
			changed, err = mergeMatcherGateHookFile(tgt.configPath, "PreToolUse", cmdStr, remove)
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
			if isHermesGateArmedInJSONBytes(raw) {
				armed = append(armed, tgt.label)
			}
			continue
		}
		if isGateArmedInJSONBytes(raw) {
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

func isHermesGateArmedInJSONBytes(raw []byte) bool {
	var doc map[string]any
	if json.Unmarshal(bytes.TrimPrefix(raw, []byte{0xEF, 0xBB, 0xBF}), &doc) != nil {
		return false
	}
	if disarmed, ok := doc["gate_disarmed"].(bool); ok && disarmed {
		return false
	}
	switch v := doc["gate_armed"].(type) {
	case bool:
		return v
	case string:
		s := strings.ToLower(strings.TrimSpace(v))
		return s == "true" || s == "1" || s == "yes"
	default:
		return false
	}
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

func mergeHermesGateConfigFile(home, cfgPath, mode, shard, credPath string, remove bool) (bool, error) {
	changed, err := mergeSingleHermesNektarJSON(home, cfgPath, mode, shard, credPath, remove)
	if err != nil {
		return changed, err
	}
	// Also keep any existing named Hermes profile nektar.json files (`<hermesDir>/profiles/*/nektar.json`) synchronized.
	profilesDir := filepath.Join(filepath.Dir(cfgPath), "profiles")
	if entries, rErr := os.ReadDir(profilesDir); rErr == nil {
		for _, ent := range entries {
			if !ent.IsDir() {
				continue
			}
			profCfg := filepath.Join(profilesDir, ent.Name(), "nektar.json")
			if _, sErr := os.Stat(profCfg); sErr == nil {
				if pCh, pErr := mergeSingleHermesNektarJSON(home, profCfg, mode, shard, credPath, remove); pErr == nil && pCh {
					changed = true
				}
			}
		}
	}
	return changed, nil
}

func mergeSingleHermesNektarJSON(home, path, mode, shard, credPath string, remove bool) (bool, error) {
	doc := make(map[string]any)
	var origBytes []byte
	if raw, err := os.ReadFile(filepath.Clean(path)); err == nil && len(strings.TrimSpace(string(raw))) > 0 { //nolint:gosec // user Hermes nektar.json path
		origBytes = raw
		if err := json.Unmarshal(raw, &doc); err != nil {
			return false, fmt.Errorf("parse %s: %w", path, err)
		}
	} else if remove {
		return false, nil
	}

	if remove {
		armed, hasArmed := doc["gate_armed"].(bool)
		disarmed, hasDisarmed := doc["gate_disarmed"].(bool)
		if hasArmed && !armed && hasDisarmed && disarmed {
			return false, nil
		}
		doc["gate_armed"] = false
		doc["gate_disarmed"] = true
		return writeJSONConfigIfChanged(path, doc, origBytes)
	}
	delete(doc, "gate_disarmed")

	if binPath := resolveHermesNektarBinaryForConfig(home); binPath != "" {
		doc["nektar_bin"] = binPath
	}
	targetCred := credPath
	if hermesCred := filepath.Join(filepath.Dir(credPath), "hermes.cred.json"); hermesCred != "" {
		if _, err := os.Stat(hermesCred); err == nil {
			targetCred = hermesCred
		}
	}
	if strings.TrimSpace(targetCred) != "" {
		doc["credential"] = targetCred
	}
	if _, hasURL := doc["server_url"]; !hasURL {
		doc["server_url"] = "http://127.0.0.1:18420"
	}
	doc["ledger"] = shard
	doc["mode"] = mode
	if curTimeout, ok := doc["timeout_s"].(float64); !ok || curTimeout < 18 {
		doc["timeout_s"] = 18
	}
	doc["gate_armed"] = true
	return writeJSONConfigIfChanged(path, doc, origBytes)
}

func isGateArmedInJSONBytes(raw []byte) bool {
	var doc map[string]any
	if json.Unmarshal(raw, &doc) != nil {
		return false
	}
	hooksMap, ok := doc["hooks"].(map[string]any)
	if !ok {
		hooksMap, ok = doc["nektar"].(map[string]any)
		if !ok {
			return false
		}
	}
	for _, evKey := range []string{"PreToolUse", "BeforeTool", "preToolUse", "beforeShellExecution"} {
		arr, ok := hooksMap[evKey].([]any)
		if !ok {
			continue
		}
		for _, item := range arr {
			m, ok := item.(map[string]any)
			if !ok {
				continue
			}
			if cmd, ok := m["command"].(string); ok && isNektarGateHookCommand(cmd) {
				return true
			}
			if inner, ok := m["hooks"].([]any); ok {
				for _, h := range inner {
					if hm, ok := h.(map[string]any); ok {
						if cmd, ok := hm["command"].(string); ok && isNektarGateHookCommand(cmd) {
							return true
						}
					}
				}
			}
		}
	}
	return false
}

func mergeMatcherGateHookFile(path, eventKey, cmdStr string, remove bool) (bool, error) {
	doc := make(map[string]any)
	var origBytes []byte
	if raw, err := os.ReadFile(filepath.Clean(path)); err == nil && len(strings.TrimSpace(string(raw))) > 0 { //nolint:gosec // user IDE config path
		origBytes = raw
		if err := json.Unmarshal(raw, &doc); err != nil {
			return false, fmt.Errorf("parse %s: %w", path, err)
		}
	} else if remove {
		return false, nil
	}

	hooksMap, _ := doc["hooks"].(map[string]any)
	if hooksMap == nil {
		if remove {
			return false, nil
		}
		hooksMap = make(map[string]any)
	}

	var kept []any
	hadExisting := false
	if existing, ok := hooksMap[eventKey].([]any); ok {
		for _, item := range existing {
			m, ok := item.(map[string]any)
			if !ok {
				kept = append(kept, item)
				continue
			}
			inner, ok := m["hooks"].([]any)
			if !ok {
				if cmd, okC := m["command"].(string); okC && isNektarGateHookCommand(cmd) {
					hadExisting = true
					continue
				}
				kept = append(kept, item)
				continue
			}
			var keptInner []any
			for _, h := range inner {
				hm, okH := h.(map[string]any)
				if okH {
					if cmd, okC := hm["command"].(string); okC && isNektarGateHookCommand(cmd) {
						hadExisting = true
						continue
					}
				}
				keptInner = append(keptInner, h)
			}
			if len(keptInner) > 0 {
				cp := make(map[string]any, len(m))
				for k, v := range m {
					cp[k] = v
				}
				cp["hooks"] = keptInner
				kept = append(kept, cp)
			}
		}
	}

	if remove {
		if !hadExisting {
			return false, nil
		}
		if len(kept) == 0 {
			delete(hooksMap, eventKey)
		} else {
			hooksMap[eventKey] = kept
		}
	} else {
		gateEntry := map[string]any{
			"matcher": ".*",
			"hooks": []any{
				map[string]any{
					"type":    "command",
					"command": cmdStr,
				},
			},
		}
		hooksMap[eventKey] = append([]any{gateEntry}, kept...)
	}
	if len(hooksMap) == 0 {
		delete(doc, "hooks")
	} else {
		doc["hooks"] = hooksMap
	}
	return writeJSONConfigIfChanged(path, doc, origBytes)
}

func mergeCursorGateHookFile(path, cmdStr string, remove bool) (bool, error) {
	doc := make(map[string]any)
	var origBytes []byte
	if raw, err := os.ReadFile(filepath.Clean(path)); err == nil && len(strings.TrimSpace(string(raw))) > 0 { //nolint:gosec // user Cursor hooks.json
		origBytes = raw
		if err := json.Unmarshal(raw, &doc); err != nil {
			return false, fmt.Errorf("parse %s: %w", path, err)
		}
	} else if remove {
		return false, nil
	}
	if _, ok := doc["version"]; !ok && !remove {
		doc["version"] = 1
	}
	hooksMap, _ := doc["hooks"].(map[string]any)
	if hooksMap == nil {
		if remove {
			return false, nil
		}
		hooksMap = make(map[string]any)
	}

	hadAny := false
	for _, evKey := range []string{"preToolUse", "beforeShellExecution"} {
		var kept []any
		if existing, ok := hooksMap[evKey].([]any); ok {
			for _, item := range existing {
				if m, okM := item.(map[string]any); okM {
					if cmd, okC := m["command"].(string); okC && isNektarGateHookCommand(cmd) {
						hadAny = true
						continue
					}
				}
				kept = append(kept, item)
			}
		}
		if remove {
			if len(kept) == 0 {
				delete(hooksMap, evKey)
			} else {
				hooksMap[evKey] = kept
			}
		} else {
			hooksMap[evKey] = append([]any{map[string]any{"command": cmdStr}}, kept...)
		}
	}
	if remove && !hadAny {
		return false, nil
	}
	if len(hooksMap) == 0 {
		delete(doc, "hooks")
	} else {
		doc["hooks"] = hooksMap
	}
	return writeJSONConfigIfChanged(path, doc, origBytes)
}

func filterAntigravityHookGroup(item any) (cleaned any, keepItem, removedGate bool) {
	m, okM := item.(map[string]any)
	if !okM {
		return item, true, false
	}
	inner, okI := m["hooks"].([]any)
	if !okI {
		if cmd, okC := m["command"].(string); okC && isNektarGateHookCommand(cmd) {
			return nil, false, true
		}
		return item, true, false
	}
	var keptInner []any
	removed := false
	for _, h := range inner {
		if hm, okH := h.(map[string]any); okH {
			if cmd, okC := hm["command"].(string); okC && isNektarGateHookCommand(cmd) {
				removed = true
				continue
			}
		}
		keptInner = append(keptInner, h)
	}
	if len(keptInner) == 0 {
		return nil, false, removed
	}
	cp := maps.Clone(m)
	cp["hooks"] = keptInner
	return cp, true, removed
}

func mergeAntigravityGateHookFile(path, cmdStr string, remove bool) (bool, error) {
	doc := make(map[string]any)
	var origBytes []byte
	if raw, err := os.ReadFile(filepath.Clean(path)); err == nil && len(strings.TrimSpace(string(raw))) > 0 { //nolint:gosec // user Antigravity hooks.json
		origBytes = raw
		if err := json.Unmarshal(raw, &doc); err != nil {
			return false, fmt.Errorf("parse %s: %w", path, err)
		}
	} else if remove {
		return false, nil
	}
	nektarMap, _ := doc["nektar"].(map[string]any)
	if nektarMap == nil {
		if remove {
			return false, nil
		}
		nektarMap = map[string]any{"enabled": true}
	}
	var kept []any
	hadExisting := false
	if existing, ok := nektarMap["PreToolUse"].([]any); ok {
		for _, item := range existing {
			cleaned, keepItem, removed := filterAntigravityHookGroup(item)
			if removed {
				hadExisting = true
			}
			if keepItem {
				kept = append(kept, cleaned)
			}
		}
	}
	if remove {
		if !hadExisting {
			return false, nil
		}
		if len(kept) == 0 {
			delete(nektarMap, "PreToolUse")
		} else {
			nektarMap["PreToolUse"] = kept
		}
	} else {
		gateEntry := map[string]any{
			"matcher": "*",
			"hooks":   []any{map[string]any{"type": "command", "command": cmdStr, "timeout": 5}},
		}
		nektarMap["PreToolUse"] = append([]any{gateEntry}, kept...)
	}
	doc["nektar"] = nektarMap
	return writeJSONConfigIfChanged(path, doc, origBytes)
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

func writeJSONConfigIfChanged(path string, doc map[string]any, origBytes []byte) (bool, error) {
	encoded, err := json.MarshalIndent(doc, "", "  ")
	if err != nil {
		return false, err
	}
	encoded = append(encoded, '\n')
	if string(origBytes) == string(encoded) {
		return false, nil
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o750); err != nil {
		return false, err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, encoded, 0o600); err != nil {
		_ = os.Remove(tmp)
		return false, err
	}
	if err := os.Rename(tmp, path); err != nil {
		_ = os.Remove(tmp)
		return false, err
	}
	return true, nil
}
