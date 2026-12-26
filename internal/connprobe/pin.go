package connprobe

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"time"
)

func discoverOpenBotAgentDirs(home string) []string {
	entries, err := os.ReadDir(filepath.Join(home, "OpenBot", "Agents"))
	if err != nil {
		return nil
	}
	var out []string
	for _, e := range entries {
		if e.IsDir() && !strings.HasPrefix(e.Name(), ".") {
			out = append(out, filepath.Join(home, "OpenBot", "Agents", e.Name()))
		}
	}
	return out
}

func cursorDisabledProjects(home string) []string {
	roots := []string{filepath.Join(home, ".cursor")}
	if runtime.GOOS == "windows" {
		roots = append(roots, filepath.Join(resolveAppData(home), "Cursor"))
	} else if runtime.GOOS == "darwin" {
		roots = append(roots, filepath.Join(home, "Library", "Application Support", "Cursor"))
	}
	var disabled []string
	seen := map[string]bool{}
	for _, r := range roots {
		matches, _ := filepath.Glob(filepath.Join(r, "projects", "*", "mcp-disabled.json"))
		for _, p := range matches {
			raw, err := os.ReadFile(p) //nolint:gosec // bounded Cursor project config glob
			if err != nil {
				continue
			}
			var list []string
			if json.Unmarshal(bytes.TrimPrefix(raw, []byte{0xEF, 0xBB, 0xBF}), &list) == nil && slices.Contains(list, "nektar") {
				slug := filepath.Base(filepath.Dir(p))
				if !seen[slug] {
					seen[slug] = true
					disabled = append(disabled, slug)
				}
			}
		}
	}
	return disabled
}

func inspectAndProbeHooks(ctx context.Context, home, id string, liveProbe bool, rec *ConnectionRecord) {
	if id == "hermes" {
		inspectHermesHooks(ctx, home, liveProbe, rec)
		return
	}
	var hookPath string
	switch id {
	case "claude":
		hookPath = filepath.Join(home, ".claude", "settings.json")
	case "codex":
		hookPath = filepath.Join(home, ".codex", "hooks.json")
	case "antigravity":
		hookPath = filepath.Join(resolveAntigravityDir(home), "hooks.json")
	case "cursor":
		hookPath = filepath.Join(home, ".cursor", "hooks.json")
	case "gemini":
		hookPath = filepath.Join(home, ".gemini", "settings.json")
	case "openbot":
		for _, ad := range discoverOpenBotAgentDirs(home) {
			cand := filepath.Join(ad, ".claude", "settings.json")
			if fileExists(cand) {
				hookPath = cand
				break
			}
		}
	}
	if hookPath == "" || !fileExists(hookPath) {
		return
	}
	cmds := extractNektarHookCommands(hookPath)
	if len(cmds) == 0 {
		return
	}
	rec.HooksConfigured = true
	allBinsOK := true
	for _, c := range cmds {
		exe, args := splitCommandTokens(c)
		if exe == "" || !binaryExists(exe) {
			allBinsOK = false
			rec.Issues = appendIssue(rec.Issues, fmt.Sprintf("Hook binary not found: %s", exe))
			continue
		}
		if liveProbe && len(args) > 0 && strings.EqualFold(args[0], "gate") && !rec.GateTested {
			rec.GateTested = true
			cred := findFlagVal(args, "-credential")
			clientFlag := findFlagVal(args, "-client")
			if err := runGateSelfTestCmd(ctx, exe, clientFlag, cred); err != nil {
				rec.GateOk = false
				rec.Issues = appendIssue(rec.Issues, "Rules gate test failed: "+err.Error())
			} else {
				rec.GateOk = true
			}
		}
	}
	if id == "codex" {
		if rawToml, err := os.ReadFile(filepath.Join(home, ".codex", "config.toml")); err == nil { //nolint:gosec // codex config.toml
			if !strings.Contains(string(rawToml), "codex_hooks = true") {
				allBinsOK = false
				rec.Issues = appendIssue(rec.Issues, "Codex config.toml missing codex_hooks = true")
			}
		}
	}
	rec.HooksTested = liveProbe
	rec.HooksOk = allBinsOK
}

func inspectHermesHooks(ctx context.Context, home string, liveProbe bool, rec *ConnectionRecord) {
	hd := resolveHermesDir(home)
	if fileExists(filepath.Join(hd, "plugins", "nektar-memory", "__init__.py")) {
		rec.HooksConfigured = true
		rec.HooksOk = true
	}
	raw, err := os.ReadFile(filepath.Join(hd, "nektar.json")) //nolint:gosec // user hermes nektar.json
	if err != nil {
		rec.HooksTested = liveProbe && rec.HooksConfigured
		return
	}
	var doc map[string]any
	if json.Unmarshal(bytes.TrimPrefix(raw, []byte{0xEF, 0xBB, 0xBF}), &doc) != nil {
		return
	}
	armed, _ := doc["gate_armed"].(bool)
	disarmed, _ := doc["gate_disarmed"].(bool)
	if !armed || disarmed {
		rec.HooksTested = liveProbe && rec.HooksConfigured
		return
	}
	rec.HooksConfigured = true
	bin, _ := doc["nektar_bin"].(string)
	if strings.TrimSpace(bin) == "" {
		bin = "nektar"
	}
	if !binaryExists(bin) {
		rec.HooksOk = false
		rec.Issues = appendIssue(rec.Issues, fmt.Sprintf("Hermes gate binary not found: %s", bin))
		return
	}
	rec.HooksOk = true
	if liveProbe {
		rec.HooksTested = true
		rec.GateTested = true
		cred, _ := doc["credential"].(string)
		if gErr := runGateSelfTestCmd(ctx, bin, "hermes", cred); gErr != nil {
			rec.GateOk = false
			rec.Issues = appendIssue(rec.Issues, "Hermes Rules gate test failed: "+gErr.Error())
		} else {
			rec.GateOk = true
		}
	}
}

func runGateSelfTestCmd(ctx context.Context, exe, clientFlag, credPath string) error {
	pCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	args := []string{"gate", "-self-test"}
	if strings.TrimSpace(clientFlag) != "" {
		args = append(args, "-client", strings.TrimSpace(clientFlag))
	}
	if strings.TrimSpace(credPath) != "" {
		args = append(args, "-credential", strings.TrimSpace(credPath))
	}
	out, err := exec.CommandContext(pCtx, exe, args...).CombinedOutput() //nolint:gosec // configured nektar gate binary
	if err != nil {
		msg := strings.TrimSpace(string(out))
		if strings.Contains(msg, "flag provided but not defined: -self-test") {
			if strings.TrimSpace(credPath) != "" && !fileExists(credPath) {
				return fmt.Errorf("missing credential %s", credPath)
			}
			return nil
		}
		if msg != "" {
			return errors.New(msg)
		}
		return err
	}
	return nil
}

func extractNektarHookCommands(path string) []string {
	raw, err := os.ReadFile(path) //nolint:gosec // user hook file
	if err != nil {
		return nil
	}
	var root any
	if json.Unmarshal(bytes.TrimPrefix(raw, []byte{0xEF, 0xBB, 0xBF}), &root) != nil {
		return nil
	}
	var out []string
	var walk func(v any)
	walk = func(v any) {
		switch m := v.(type) {
		case map[string]any:
			if c, ok := m["command"].(string); ok && strings.Contains(strings.ToLower(c), "nektar") {
				out = append(out, strings.TrimSpace(c))
			}
			for _, child := range m {
				walk(child)
			}
		case []any:
			for _, it := range m {
				walk(it)
			}
		}
	}
	walk(root)
	return out
}

func splitCommandTokens(cmd string) (string, []string) {
	var toks []string
	var cur strings.Builder
	quote := rune(0)
	for _, r := range strings.TrimSpace(cmd) {
		switch {
		case quote != 0:
			if r == quote {
				quote = 0
			} else {
				cur.WriteRune(r)
			}
		case r == '"' || r == '\'':
			quote = r
		case r == ' ' || r == '\t':
			if cur.Len() > 0 {
				toks = append(toks, cur.String())
				cur.Reset()
			}
		default:
			cur.WriteRune(r)
		}
	}
	if cur.Len() > 0 {
		toks = append(toks, cur.String())
	}
	if len(toks) == 0 {
		return "", nil
	}
	return toks[0], toks[1:]
}

func findFlagVal(args []string, flagName string) string {
	for i := 0; i < len(args); i++ {
		a := args[i]
		if (a == flagName || a == "-"+flagName) && i+1 < len(args) {
			return args[i+1]
		}
		for _, p := range []string{flagName + "=", "-" + flagName + "="} {
			if after, ok := strings.CutPrefix(a, p); ok {
				return strings.Trim(after, `"'`)
			}
		}
	}
	return ""
}

// PinInstalledClientExecutables repairs bare `"nektar"` / `"nektar-memory"` command references
// inside installed AI clients' MCP and hook configs so GUI apps and tray daemons launch reliably
// even when `%LOCALAPPDATA%\nektar` or `~/.local/bin` is absent from GUI PATH.
func PinInstalledClientExecutables(home, nektarExe, memoryExe, clientFilter string) []string {
	if strings.TrimSpace(home) == "" {
		home, _ = os.UserHomeDir()
	}
	nektarExe = strings.TrimSpace(nektarExe)
	if nektarExe == "" || !fileExists(nektarExe) {
		return nil
	}
	memoryExe = strings.TrimSpace(memoryExe)
	filter := strings.ToLower(strings.TrimSpace(clientFilter))
	checkHost := isRealUserHome(home)

	var pinned []string
	for _, sp := range AllClientSpecs() {
		if filter != "" && sp.ID != filter {
			continue
		}
		if checkHost && ResolveHostAppPath(home, sp.ID) == "" {
			continue
		}
		cfgPath := resolveConfigPath(home, sp)
		changed := false
		switch sp.Kind {
		case "json":
			changed = pinJSONMCPCommand(cfgPath, sp.RootKey, sp.Mode, nektarExe)
		case "codex":
			changed = pinCodexMCPCommand(cfgPath, nektarExe)
		case "hermes":
			changed = pinHermesMCPCommand(cfgPath, nektarExe)
		case "openbot":
			for _, ad := range discoverOpenBotAgentDirs(home) {
				if pinJSONMCPCommand(filepath.Join(ad, ".mcp.json"), "mcpServers", "stdio", nektarExe) {
					changed = true
				}
			}
		}
		if pinHookCommandsForClient(home, sp.ID, nektarExe, memoryExe) {
			changed = true
		}
		if changed {
			pinned = append(pinned, sp.ID)
		}
	}
	return pinned
}

func pinJSONMCPCommand(cfgPath, rootKey, mode, nektarExe string) bool {
	raw, err := os.ReadFile(cfgPath) //nolint:gosec // user MCP config path
	if err != nil || len(bytes.TrimSpace(raw)) == 0 {
		return false
	}
	var root map[string]any
	if json.Unmarshal(bytes.TrimPrefix(raw, []byte{0xEF, 0xBB, 0xBF}), &root) != nil {
		return false
	}
	sec, _ := root[rootKey].(map[string]any)
	entry, _ := sec["nektar"].(map[string]any)
	if entry == nil {
		return false
	}
	changed := false
	if mode == "opencode" {
		if arr := extractStringSlice(entry["command"]); len(arr) > 0 && isBareNektarBin(arr[0], "nektar") && arr[0] != nektarExe {
			arr[0] = nektarExe
			entry["command"] = arr
			changed = true
		}
	} else if cmd, ok := entry["command"].(string); ok && isBareNektarBin(cmd, "nektar") && cmd != nektarExe {
		entry["command"] = nektarExe
		changed = true
	}
	if !changed {
		return false
	}
	out, err := json.MarshalIndent(root, "", "  ")
	if err != nil {
		return false
	}
	return os.WriteFile(cfgPath, append(out, '\n'), 0o600) == nil
}

func pinCodexMCPCommand(cfgPath, nektarExe string) bool {
	raw, err := os.ReadFile(cfgPath) //nolint:gosec // user codex config.toml
	if err != nil {
		return false
	}
	orig := string(raw)
	idx := strings.Index(orig, "[mcp_servers.nektar]")
	if idx < 0 {
		return false
	}
	end := len(orig)
	if next := strings.Index(orig[idx+len("[mcp_servers.nektar]"):], "\n["); next >= 0 {
		end = idx + len("[mcp_servers.nektar]") + next
	}
	sec := orig[idx:end]
	wantLine := "command = " + strconv.Quote(nektarExe)
	replaced := reTomlCommand.ReplaceAllStringFunc(sec, func(m string) string {
		sub := reTomlCommand.FindStringSubmatch(m)
		if len(sub) >= 2 && isBareNektarBin(unquoteTomlString(sub[1]), "nektar") {
			return wantLine
		}
		return m
	})
	if replaced == sec {
		return false
	}
	return os.WriteFile(cfgPath, []byte(orig[:idx]+replaced+orig[end:]), 0o600) == nil
}

func pinHermesMCPCommand(cfgPath, nektarExe string) bool {
	raw, err := os.ReadFile(cfgPath) //nolint:gosec // user hermes config.yaml
	if err != nil {
		return false
	}
	lines := strings.Split(string(raw), "\n")
	inServers, inChild, childIndent, changed := false, false, 0, false
	for i, ln := range lines {
		clean := strings.TrimRight(ln, "\r")
		trim := strings.TrimSpace(clean)
		if trim == "" || strings.HasPrefix(trim, "#") {
			continue
		}
		indent := len(clean) - len(strings.TrimLeft(clean, " "))
		if indent == 0 {
			inServers = trim == "mcp_servers:"
			inChild = false
			continue
		}
		if !inServers {
			continue
		}
		if !inChild {
			if trim == "nektar-memory:" {
				inChild = true
				childIndent = indent
			}
			continue
		}
		if indent <= childIndent {
			break
		}
		if after, ok := strings.CutPrefix(trim, "command:"); ok {
			cur := unquoteYAMLVal(after)
			if (isBareNektarBin(cur, "nektar") || isBareNektarBin(cur, "nektar-memory")) && cur != nektarExe {
				suffix := ""
				if strings.HasSuffix(ln, "\r") {
					suffix = "\r"
				}
				lines[i] = strings.Repeat(" ", indent) + "command: " + strconv.Quote(nektarExe) + suffix
				changed = true
			}
		}
	}
	if !changed {
		return false
	}
	return os.WriteFile(cfgPath, []byte(strings.Join(lines, "\n")), 0o600) == nil
}

func pinHookCommandsForClient(home, id, nektarExe, memoryExe string) bool {
	var hookPath string
	switch id {
	case "claude":
		hookPath = filepath.Join(home, ".claude", "settings.json")
	case "antigravity":
		hookPath = filepath.Join(resolveAntigravityDir(home), "hooks.json")
	case "cursor":
		hookPath = filepath.Join(home, ".cursor", "hooks.json")
	case "gemini":
		hookPath = filepath.Join(home, ".gemini", "settings.json")
	default:
		return false
	}
	raw, err := os.ReadFile(hookPath) //nolint:gosec // user hook file
	if err != nil {
		return false
	}
	var root map[string]any
	if json.Unmarshal(bytes.TrimPrefix(raw, []byte{0xEF, 0xBB, 0xBF}), &root) != nil {
		return false
	}
	slashNektar := filepath.ToSlash(nektarExe)
	slashMem := filepath.ToSlash(memoryExe)
	changed := false
	var walk func(v any)
	walk = func(v any) {
		switch m := v.(type) {
		case map[string]any:
			if c, ok := m["command"].(string); ok {
				if next := rewriteBareHookExe(c, slashNektar, slashMem); next != c {
					m["command"] = next
					changed = true
				}
			}
			for _, ch := range m {
				walk(ch)
			}
		case []any:
			for _, it := range m {
				walk(it)
			}
		}
	}
	walk(root)
	if !changed {
		return false
	}
	out, err := json.MarshalIndent(root, "", "  ")
	if err != nil {
		return false
	}
	return os.WriteFile(hookPath, append(out, '\n'), 0o600) == nil
}

func rewriteBareHookExe(cmd, slashNektar, slashMem string) string {
	exe, _ := splitCommandTokens(cmd)
	if exe == "" {
		return cmd
	}
	if slashMem != "" && isBareNektarBin(exe, "nektar-memory") && !filepath.IsAbs(exe) {
		idx := strings.Index(cmd, exe)
		if idx >= 0 {
			return cmd[:idx] + formatHookExe(slashMem) + cmd[idx+len(exe):]
		}
	}
	if slashNektar != "" && isBareNektarBin(exe, "nektar") && !filepath.IsAbs(exe) {
		idx := strings.Index(cmd, exe)
		if idx >= 0 {
			return cmd[:idx] + formatHookExe(slashNektar) + cmd[idx+len(exe):]
		}
	}
	return cmd
}

func formatHookExe(slashPath string) string {
	if strings.ContainsRune(slashPath, ' ') {
		return `"` + slashPath + `"`
	}
	return slashPath
}

func isBareNektarBin(cmd, wantBase string) bool {
	c := strings.ToLower(strings.TrimSpace(cmd))
	return c == wantBase || c == wantBase+".exe"
}
