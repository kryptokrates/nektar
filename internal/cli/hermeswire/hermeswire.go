// Package hermeswire wires Nektar's native shell hooks (`hooks:`) and allowlist (`shell-hooks-allowlist.json`) for Hermes Agent.
package hermeswire

import (
	"bytes"
	"encoding/json"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/kryptokrates/nektar/internal/cli"
)

// IsGateArmedInConfigBytes checks whether Hermes config.yaml has an active Nektar pre_tool_call shell hook.
func IsGateArmedInConfigBytes(raw []byte) bool {
	lines := strings.Split(strings.ReplaceAll(string(bytes.TrimPrefix(raw, []byte{0xEF, 0xBB, 0xBF})), "\r\n", "\n"), "\n")
	inHooks, inPreTool, preIndent := false, false, 0
	for _, ln := range lines {
		trim := strings.TrimSpace(ln)
		if trim == "" || strings.HasPrefix(trim, "#") {
			continue
		}
		indent := len(ln) - len(strings.TrimLeft(ln, " "))
		if indent == 0 {
			inHooks, inPreTool = trim == "hooks:", false
			continue
		}
		if !inHooks {
			continue
		}
		if !inPreTool || indent <= preIndent {
			inPreTool = trim == "pre_tool_call:"
			if inPreTool {
				preIndent = indent
			}
			continue
		}
		if after, ok := strings.CutPrefix(strings.TrimPrefix(trim, "- "), "command:"); ok {
			cmd := strings.Trim(strings.TrimSpace(after), `"'`)
			if cli.IsNektarGateHookCommand(cmd) {
				return true
			}
		}
	}
	return false
}

func isNektarAnyHermesHookCmd(cmd string) bool {
	if cli.IsNektarGateHookCommand(cmd) {
		return true
	}
	low := strings.ToLower(strings.TrimSpace(cmd))
	if strings.Contains(low, "nektar-memory") && strings.Contains(low, "hook run --provider=") {
		return true
	}
	return strings.Contains(low, "nektar") && strings.Contains(low, "hook")
}

// MergeGateHookYAML merges or removes Nektar's native shell-hook entries under `hooks:` in Hermes config.yaml
// without disturbing unrelated YAML sections (`model:`, `plugins:`, `mcp_servers:`) or non-Nektar shell hooks.
func MergeGateHookYAML(cfgPath, cmdStr string, failClosed, remove bool) (bool, error) {
	origBytes, err := os.ReadFile(filepath.Clean(cfgPath)) //nolint:gosec // user Hermes config.yaml
	if err != nil && !os.IsNotExist(err) {
		return false, err
	}
	if remove && len(bytes.TrimSpace(origBytes)) == 0 {
		return false, nil
	}
	text := strings.ReplaceAll(string(bytes.TrimPrefix(origBytes, []byte{0xEF, 0xBB, 0xBF})), "\r\n", "\n")
	cleaned, userHooks := stripHermesHooksSection(text)
	var hookLines []string
	if !remove {
		fcLine := ""
		if failClosed {
			fcLine = "\n      fail_closed: true"
		}
		hookLines = append(hookLines,
			"  pre_tool_call:",
			fmt.Sprintf("    - command: %s\n      timeout: 20%s", strconv.Quote(cmdStr), fcLine),
		)
		if rest := userHooks["pre_tool_call"]; len(rest) > 0 {
			hookLines = append(hookLines, rest...)
		}
		for _, ev := range []struct {
			name    string
			timeout int
		}{{"pre_llm_call", 5}, {"post_tool_call", 10}, {"on_session_end", 10}} {
			hookLines = append(hookLines,
				"  "+ev.name+":",
				fmt.Sprintf("    - command: %s\n      timeout: %d", strconv.Quote(cmdStr), ev.timeout),
			)
			if rest := userHooks[ev.name]; len(rest) > 0 {
				hookLines = append(hookLines, rest...)
			}
		}
	}
	managed := map[string]bool{"pre_tool_call": !remove, "pre_llm_call": !remove, "post_tool_call": !remove, "on_session_end": !remove}
	for _, evName := range userHooks["_order"] {
		if managed[evName] || len(userHooks[evName]) == 0 {
			continue
		}
		hookLines = append(hookLines, "  "+evName+":")
		hookLines = append(hookLines, userHooks[evName]...)
	}
	out := strings.TrimRight(cleaned, "\n")
	if len(hookLines) > 0 {
		if out != "" {
			out += "\n"
		}
		out += "hooks:\n" + strings.Join(hookLines, "\n")
	}
	if out != "" {
		out += "\n"
	}
	if out == text {
		return false, nil
	}
	if err := os.MkdirAll(filepath.Dir(cfgPath), 0o750); err != nil {
		return false, err
	}
	return true, os.WriteFile(filepath.Clean(cfgPath), []byte(out), 0o600)
}

func stripHermesHooksSection(text string) (withoutHooks string, keptByEvent map[string][]string) {
	keptByEvent = map[string][]string{}
	if strings.TrimSpace(text) == "" {
		return "", keptByEvent
	}
	lines := strings.Split(text, "\n")
	var out []string
	inHooks := false
	curEvent := ""
	var curItem []string
	curIsNektar := false
	flushItem := func() {
		if curEvent != "" && len(curItem) > 0 && !curIsNektar {
			if _, seen := keptByEvent[curEvent]; !seen {
				keptByEvent["_order"] = append(keptByEvent["_order"], curEvent)
			}
			keptByEvent[curEvent] = append(keptByEvent[curEvent], curItem...)
		}
		curItem, curIsNektar = nil, false
	}
	for _, ln := range lines {
		trim := strings.TrimSpace(ln)
		indent := len(ln) - len(strings.TrimLeft(ln, " "))
		if trim != "" && !strings.HasPrefix(trim, "#") && indent == 0 {
			if inHooks {
				flushItem()
				curEvent = ""
			}
			inHooks = trim == "hooks:"
			if !inHooks {
				out = append(out, ln)
			}
			continue
		}
		if !inHooks {
			out = append(out, ln)
			continue
		}
		if trim == "" || strings.HasPrefix(trim, "#") {
			continue
		}
		if indent == 2 && strings.HasSuffix(trim, ":") && !strings.HasPrefix(trim, "-") {
			flushItem()
			curEvent = strings.TrimSuffix(trim, ":")
			continue
		}
		if curEvent == "output_spill" || curEvent == "outbound" {
			if _, seen := keptByEvent[curEvent]; !seen {
				keptByEvent["_order"] = append(keptByEvent["_order"], curEvent)
			}
			keptByEvent[curEvent] = append(keptByEvent[curEvent], ln)
			continue
		}
		if indent == 4 && strings.HasPrefix(trim, "- ") {
			flushItem()
		}
		curItem = append(curItem, ln)
		if after, ok := strings.CutPrefix(strings.TrimPrefix(trim, "- "), "command:"); ok {
			if isNektarAnyHermesHookCmd(strings.Trim(strings.TrimSpace(after), `"'`)) {
				curIsNektar = true
			}
		}
	}
	flushItem()
	return strings.Join(out, "\n"), keptByEvent
}

// SyncHooksAllowlistFile pre-approves or removes Nektar's shell hooks in `<hermesDir>/shell-hooks-allowlist.json`.
func SyncHooksAllowlistFile(hermesDir, exePath, cmdStr string, remove bool) error {
	allowPath := filepath.Join(hermesDir, "shell-hooks-allowlist.json")
	raw, err := os.ReadFile(filepath.Clean(allowPath)) //nolint:gosec // user Hermes allowlist path
	if err != nil && !os.IsNotExist(err) {
		return err
	}
	if remove && len(bytes.TrimSpace(raw)) == 0 {
		return nil
	}
	doc := map[string]any{}
	if len(bytes.TrimSpace(raw)) > 0 {
		_ = json.Unmarshal(bytes.TrimPrefix(raw, []byte{0xEF, 0xBB, 0xBF}), &doc)
	}
	existing, _ := doc["approvals"].([]any)
	var kept []any
	for _, it := range existing {
		m, ok := it.(map[string]any)
		if !ok {
			kept = append(kept, it)
			continue
		}
		cmd, _ := m["command"].(string)
		if !isNektarAnyHermesHookCmd(cmd) {
			kept = append(kept, m)
		}
	}
	if !remove {
		var mtime any
		if st, sErr := os.Stat(filepath.FromSlash(strings.Trim(strings.TrimSpace(exePath), `"`))); sErr == nil && !st.IsDir() {
			usec := int64(math.RoundToEven((float64(st.ModTime().UnixNano()) / 1e9) * 1e6))
			t := time.UnixMicro(usec).UTC()
			if t.Nanosecond() == 0 {
				mtime = t.Format("2006-01-02T15:04:05Z")
			} else {
				mtime = t.Format("2006-01-02T15:04:05.000000Z")
			}
		}
		nowISO := time.Now().UTC().Round(time.Microsecond).Format("2006-01-02T15:04:05.000000Z")
		for _, ev := range []string{"pre_tool_call", "pre_llm_call", "post_tool_call", "on_session_end"} {
			kept = append(kept, map[string]any{
				"approved_at":              nowISO,
				"command":                  cmdStr,
				"event":                    ev,
				"script_mtime_at_approval": mtime,
			})
		}
	}
	if remove && len(kept) == 0 && len(doc) <= 1 {
		_ = os.Remove(allowPath)
		return nil
	}
	doc["approvals"] = kept
	_, wErr := cli.WriteJSONConfigIfChanged(allowPath, doc, raw)
	return wErr
}
