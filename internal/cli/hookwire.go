package cli

import (
	"bytes"
	"encoding/json"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"strings"

	"github.com/kryptokrates/nektar-core/sysutil"
)

// BuildUnifiedGateHookCommand formats Nektar's single workspace-aware hook command (`<exe> hook --client <id>`).
func BuildUnifiedGateHookCommand(exeCmd, clientFlag, mode, shard, defaultSafetyShard, credPath string) string {
	var b strings.Builder
	fmt.Fprintf(&b, "%s hook --client %s", exeCmd, clientFlag)
	if strings.EqualFold(strings.TrimSpace(mode), "strict") {
		b.WriteString(" -mode strict")
	}
	if sp := strings.TrimSpace(shard); sp != "" && !strings.EqualFold(sp, defaultSafetyShard) {
		fmt.Fprintf(&b, " -space %s", sp)
	}
	if cp := strings.TrimSpace(credPath); cp != "" {
		fmt.Fprintf(&b, " -credential %q", filepath.ToSlash(cp))
	}
	return b.String()
}

// IsNektarGateHookCommand reports whether cmd is a Nektar Rules gate or unified hook command.
func IsNektarGateHookCommand(cmd string) bool {
	norm := strings.ToLower(strings.TrimSpace(cmd))
	if norm == "" || strings.Contains(norm, "nektar-memory") {
		return false
	}
	for _, verb := range []string{"gate", "hook"} {
		if strings.Contains(norm, "nektar "+verb+" ") ||
			strings.HasSuffix(norm, "nektar "+verb) ||
			strings.Contains(norm, "nektar.exe "+verb+" ") ||
			strings.HasSuffix(norm, "nektar.exe "+verb) ||
			strings.Contains(norm, `nektar" `+verb+" ") ||
			strings.Contains(norm, `nektar.exe" `+verb+" ") {
			return true
		}
	}
	return false
}

func isRedundantCompanionHookRunCommand(cmd string) bool {
	norm := strings.ToLower(strings.TrimSpace(cmd))
	return strings.Contains(norm, "nektar-memory") && strings.Contains(norm, "hook run --provider=")
}

// ShouldReplacePreToolHookCommand reports whether cmd should be replaced/removed during hook sync.
func ShouldReplacePreToolHookCommand(cmd string, remove bool) bool {
	if IsNektarGateHookCommand(cmd) {
		return true
	}
	return !remove && isRedundantCompanionHookRunCommand(cmd)
}

// IsGateArmedInJSONBytes checks whether an IDE hook JSON/JSONC file has an active Nektar pre-tool hook.
func IsGateArmedInJSONBytes(raw []byte) bool {
	var doc map[string]any
	if json.Unmarshal(sysutil.StripJSONC(raw), &doc) != nil {
		return false
	}
	hooksMap, ok := doc["hooks"].(map[string]any)
	if !ok {
		hooksMap, ok = doc["nektar"].(map[string]any)
		if !ok {
			hooksMap = doc
		}
	}
	for _, evKey := range []string{"PreToolUse", "BeforeTool", "preToolUse", "beforeShellExecution", "beforeMCPExecution", "pre_run_command", "pre_write_code", "pre_mcp_tool_use"} {
		arr, ok := hooksMap[evKey].([]any)
		if !ok {
			continue
		}
		for _, item := range arr {
			m, ok := item.(map[string]any)
			if !ok {
				continue
			}
			if cmd, ok := m["command"].(string); ok && IsNektarGateHookCommand(cmd) {
				return true
			}
			if sc, ok := m["script"].(string); ok && IsNektarGateHookCommand(sc) {
				return true
			}
			if inner, ok := m["hooks"].([]any); ok {
				for _, h := range inner {
					if hm, ok := h.(map[string]any); ok {
						if cmd, ok := hm["command"].(string); ok && IsNektarGateHookCommand(cmd) {
							return true
						}
					}
				}
			}
		}
	}
	return false
}

// WriteJSONConfigIfChanged atomically writes formatted JSON when modified.
func WriteJSONConfigIfChanged(path string, doc map[string]any, origBytes []byte) (bool, error) {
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

// MergeMatcherGateHookFile merges or removes Nektar's unified pre-tool hook in Claude/Codex/Gemini JSONC files.
func MergeMatcherGateHookFile(path, eventKey, cmdStr string, remove bool) (bool, error) {
	doc := make(map[string]any)
	var origBytes []byte
	if raw, err := os.ReadFile(filepath.Clean(path)); err == nil && len(bytes.TrimSpace(raw)) > 0 { //nolint:gosec // user IDE config path
		origBytes = raw
		if err := json.Unmarshal(sysutil.StripJSONC(raw), &doc); err != nil {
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
				if cmd, okC := m["command"].(string); okC && ShouldReplacePreToolHookCommand(cmd, remove) {
					hadExisting = true
					continue
				}
				kept = append(kept, item)
				continue
			}
			var keptInner []any
			for _, h := range inner {
				if hm, okH := h.(map[string]any); okH {
					if cmd, okC := hm["command"].(string); okC && ShouldReplacePreToolHookCommand(cmd, remove) {
						hadExisting = true
						continue
					}
				}
				keptInner = append(keptInner, h)
			}
			if len(keptInner) > 0 {
				cp := maps.Clone(m)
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
			"hooks":   []any{map[string]any{"type": "command", "command": cmdStr}},
		}
		hooksMap[eventKey] = append([]any{gateEntry}, kept...)
	}
	if len(hooksMap) == 0 {
		delete(doc, "hooks")
	} else {
		doc["hooks"] = hooksMap
	}
	return WriteJSONConfigIfChanged(path, doc, origBytes)
}

// MergeCursorGateHookFile merges or removes Nektar's unified pre-tool hook in Cursor hooks.json.
func MergeCursorGateHookFile(path, cmdStr string, remove bool) (bool, error) {
	doc := make(map[string]any)
	var origBytes []byte
	if raw, err := os.ReadFile(filepath.Clean(path)); err == nil && len(bytes.TrimSpace(raw)) > 0 { //nolint:gosec // user Cursor hooks.json
		origBytes = raw
		if err := json.Unmarshal(sysutil.StripJSONC(raw), &doc); err != nil {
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
	for _, evKey := range []string{"preToolUse", "beforeShellExecution", "beforeMCPExecution"} {
		var kept []any
		if existing, ok := hooksMap[evKey].([]any); ok {
			for _, item := range existing {
				if m, okM := item.(map[string]any); okM {
					if cmd, okC := m["command"].(string); okC && ShouldReplacePreToolHookCommand(cmd, remove) {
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
			hooksMap[evKey] = append([]any{map[string]any{"command": cmdStr, "failClosed": true}}, kept...)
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
	return WriteJSONConfigIfChanged(path, doc, origBytes)
}

func filterNestedHookGroup(item any, remove bool) (cleaned any, keepItem, removedGate bool) {
	m, okM := item.(map[string]any)
	if !okM {
		return item, true, false
	}
	inner, okI := m["hooks"].([]any)
	if !okI {
		if cmd, okC := m["command"].(string); okC && ShouldReplacePreToolHookCommand(cmd, remove) {
			return nil, false, true
		}
		return item, true, false
	}
	var keptInner []any
	removed := false
	for _, h := range inner {
		if hm, okH := h.(map[string]any); okH {
			if cmd, okC := hm["command"].(string); okC && ShouldReplacePreToolHookCommand(cmd, remove) {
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

// MergeAntigravityGateHookFile merges or removes Nektar's unified pre-tool hook in Antigravity hooks.json.
func MergeAntigravityGateHookFile(path, cmdStr string, remove bool) (bool, error) {
	doc := make(map[string]any)
	var origBytes []byte
	if raw, err := os.ReadFile(filepath.Clean(path)); err == nil && len(bytes.TrimSpace(raw)) > 0 { //nolint:gosec // user Antigravity hooks.json
		origBytes = raw
		if err := json.Unmarshal(sysutil.StripJSONC(raw), &doc); err != nil {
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
			cleaned, keepItem, removed := filterNestedHookGroup(item, remove)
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
		agyCmd := cmdStr
		if !strings.Contains(agyCmd, "--event=") && !strings.Contains(agyCmd, "-event ") {
			agyCmd += " --event=PreToolUse"
		}
		gateEntry := map[string]any{
			"matcher": "*",
			"hooks":   []any{map[string]any{"type": "command", "command": agyCmd, "timeout": 10}},
		}
		nektarMap["PreToolUse"] = append([]any{gateEntry}, kept...)
	}
	doc["nektar"] = nektarMap
	return WriteJSONConfigIfChanged(path, doc, origBytes)
}

// MergeDevinGateHookFile writes Devin's hooks.v1.json schema (top-level PreToolUse array).
func MergeDevinGateHookFile(path, cmdStr string, remove bool) (bool, error) {
	doc := make(map[string]any)
	var origBytes []byte
	if raw, err := os.ReadFile(filepath.Clean(path)); err == nil && len(bytes.TrimSpace(raw)) > 0 { //nolint:gosec // user Devin hooks.v1.json
		origBytes = raw
		if err := json.Unmarshal(sysutil.StripJSONC(raw), &doc); err != nil {
			return false, fmt.Errorf("parse %s: %w", path, err)
		}
	} else if remove {
		return false, nil
	}
	var kept []any
	hadExisting := false
	if existing, ok := doc["PreToolUse"].([]any); ok {
		for _, item := range existing {
			cleaned, keepItem, removed := filterNestedHookGroup(item, remove)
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
			delete(doc, "PreToolUse")
		} else {
			doc["PreToolUse"] = kept
		}
	} else {
		gateEntry := map[string]any{
			"matcher": ".*",
			"hooks":   []any{map[string]any{"type": "command", "command": cmdStr}},
		}
		doc["PreToolUse"] = append([]any{gateEntry}, kept...)
	}
	return WriteJSONConfigIfChanged(path, doc, origBytes)
}

func filterWindsurfHookEntries(raw any) (kept []any, hadGate bool) {
	existing, ok := raw.([]any)
	if !ok {
		return nil, false
	}
	for _, item := range existing {
		if m, okM := item.(map[string]any); okM {
			sc, _ := m["script"].(string)
			cm, _ := m["command"].(string)
			if IsNektarGateHookCommand(sc) || IsNektarGateHookCommand(cm) {
				hadGate = true
				continue
			}
		}
		kept = append(kept, item)
	}
	return kept, hadGate
}

// MergeWindsurfGateHookFile writes Windsurf Cascade Hooks (`pre_run_command`, `pre_write_code`, `pre_mcp_tool_use`).
func MergeWindsurfGateHookFile(path, cmdStr string, remove bool) (bool, error) {
	doc := make(map[string]any)
	var origBytes []byte
	if raw, err := os.ReadFile(filepath.Clean(path)); err == nil && len(bytes.TrimSpace(raw)) > 0 { //nolint:gosec // user Windsurf hooks.json
		origBytes = raw
		if err := json.Unmarshal(sysutil.StripJSONC(raw), &doc); err != nil {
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
	hadAny := false
	for _, evKey := range []string{"pre_run_command", "pre_write_code", "pre_mcp_tool_use"} {
		kept, hadGate := filterWindsurfHookEntries(hooksMap[evKey])
		hadAny = hadAny || hadGate
		switch {
		case remove && len(kept) == 0:
			delete(hooksMap, evKey)
		case remove:
			hooksMap[evKey] = kept
		default:
			entry := map[string]any{"name": "nektar-gate", "command": cmdStr, "script": cmdStr, "enabled": true}
			hooksMap[evKey] = append([]any{entry}, kept...)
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
	return WriteJSONConfigIfChanged(path, doc, origBytes)
}
