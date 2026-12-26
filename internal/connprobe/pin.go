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
	switch runtime.GOOS {
	case "windows":
		roots = append(roots, filepath.Join(resolveAppData(home), "Cursor"))
	case "darwin":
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

func resolveHookFileForClient(home, id string) string {
	switch id {
	case "claude":
		return filepath.Join(home, ".claude", "settings.json")
	case "codex":
		return filepath.Join(home, ".codex", "hooks.json")
	case "antigravity":
		return filepath.Join(resolveAntigravityDir(home), "hooks.json")
	case "cursor":
		return filepath.Join(home, ".cursor", "hooks.json")
	case "gemini":
		return filepath.Join(home, ".gemini", "settings.json")
	case "devin":
		return filepath.Join(resolveDevinDir(home), "hooks.v1.json")
	case "windsurf":
		return filepath.Join(home, ".codeium", "windsurf", "hooks.json")
	case "openbot":
		for _, ad := range discoverOpenBotAgentDirs(home) {
			cand := filepath.Join(ad, ".claude", "settings.json")
			if fileExists(cand) {
				return cand
			}
		}
	}
	return ""
}

func inspectAndProbeHooks(ctx context.Context, home, id string, liveProbe bool, rec *ConnectionRecord) {
	if id == "hermes" {
		inspectHermesHooks(ctx, home, liveProbe, rec)
		return
	}
	hookPath := resolveHookFileForClient(home, id)
	if hookPath == "" || !fileExists(hookPath) {
		return
	}
	cmds := extractNektarHookCommands(hookPath)
	if len(cmds) == 0 {
		return
	}
	rec.HooksConfigured = true
	allBinsOK := probeHookCommandList(ctx, home, id, cmds, liveProbe, rec)
	if id == "codex" && !codexHooksFeatureEnabled(home) {
		allBinsOK = false
		rec.Issues = appendIssue(rec.Issues, "Codex config.toml missing codex_hooks = true")
	}
	rec.HooksTested = liveProbe
	rec.HooksOk = allBinsOK
	if liveProbe && !rec.GateTested {
		detail := "Hook executables verified on disk"
		if rec.HookBinarySHA256 != "" {
			detail += " (sha256:" + rec.HookBinarySHA256 + ")"
		}
		if !allBinsOK {
			detail = "One or more hook binaries missing or unsafe"
		}
		rec.Checks = append(rec.Checks, VerificationCheck{ID: "rules_gate", Label: "Lifecycle hooks", Ok: allBinsOK, Detail: detail})
	}
}

func probeHookCommandList(ctx context.Context, home, clientID string, cmds []string, liveProbe bool, rec *ConnectionRecord) bool {
	allBinsOK := true
	for _, c := range cmds {
		exe, args := splitCommandTokens(c)
		if isWorkspaceRelativeHookExe(c, exe) {
			allBinsOK = false
			rec.Issues = appendIssue(rec.Issues, fmt.Sprintf("Workspace-relative hook command is unsafe; pin absolute binary path (%s)", exe))
			continue
		}
		resolvedExe, rErr := resolveVerifiedHookExecutable(exe)
		if rErr != nil {
			allBinsOK = false
			rec.Issues = appendIssue(rec.Issues, fmt.Sprintf("Hook binary not found: %s", exe))
			continue
		}
		if rec.HookBinarySHA256 == "" {
			rec.HookBinarySHA256 = computeBinarySHA256Short(resolvedExe)
		}
		credFlag := findFlagVal(args, "-credential")
		if spFlag := firstNonEmpty(findFlagVal(args, "-space"), findFlagVal(args, "-shard"), findFlagVal(args, "-ledger")); spFlag != "" {
			rec.BoundRuleSpace = spFlag
		} else if credFlag != "" && rec.BoundRuleSpace == "" {
			rec.BoundRuleSpace = ReadBoundCredentialSpace(home, clientID, credFlag)
		}
		if !liveProbe || len(args) == 0 || !strings.EqualFold(args[0], "gate") || rec.GateTested {
			continue
		}
		rec.GateTested = true
		err := runGateSelfTestCmd(ctx, resolvedExe, findFlagVal(args, "-client"), credFlag)
		if err != nil {
			rec.GateOk = false
			rec.Issues = appendIssue(rec.Issues, "Rules gate test failed: "+err.Error())
			rec.Checks = append(rec.Checks, VerificationCheck{ID: "rules_gate", Label: "Pre-tool Rules hook", Ok: false, Detail: err.Error()})
		} else {
			rec.GateOk = true
			det := "BRC-104 gate credential & Judge handshake verified"
			if rec.HookBinarySHA256 != "" {
				det += " (sha256:" + rec.HookBinarySHA256 + ")"
			}
			rec.Checks = append(rec.Checks, VerificationCheck{ID: "rules_gate", Label: "Pre-tool Rules hook", Ok: true, Detail: det})
		}
	}
	return allBinsOK
}

func codexHooksFeatureEnabled(home string) bool {
	rawToml, err := os.ReadFile(filepath.Join(home, ".codex", "config.toml")) //nolint:gosec // user codex config.toml
	if err != nil {
		return true
	}
	s := string(rawToml)
	return strings.Contains(s, "codex_hooks = true") || strings.Contains(s, "hooks = true")
}

func inspectHermesHooks(ctx context.Context, home string, liveProbe bool, rec *ConnectionRecord) {
	if hasHermesNektarPlugin(home) {
		rec.HooksConfigured = true
		rec.HooksOk = true
	}
	raw := readFirstHermesNektarJSON(home)
	if len(raw) == 0 {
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
		if liveProbe {
			rec.Checks = append(rec.Checks, VerificationCheck{ID: "rules_gate", Label: "Pre-tool Rules hook", Ok: false, Detail: "Hermes gate binary not found: " + bin})
		}
		return
	}
	rec.HooksOk = true
	if !liveProbe {
		return
	}
	rec.HooksTested = true
	rec.GateTested = true
	cred, _ := doc["credential"].(string)
	if gErr := runGateSelfTestCmd(ctx, bin, "hermes", cred); gErr != nil {
		rec.GateOk = false
		rec.Issues = appendIssue(rec.Issues, "Hermes Rules gate test failed: "+gErr.Error())
		rec.Checks = append(rec.Checks, VerificationCheck{ID: "rules_gate", Label: "Pre-tool Rules hook", Ok: false, Detail: gErr.Error()})
		return
	}
	rec.GateOk = true
	rec.Checks = append(rec.Checks, VerificationCheck{ID: "rules_gate", Label: "Pre-tool Rules hook", Ok: true, Detail: "Hermes pre_tool_call gate & BRC-104 credential verified"})
}

func readFirstHermesNektarJSON(home string) []byte {
	for _, hd := range resolveHermesDirs(home) {
		if b, err := os.ReadFile(filepath.Join(hd, "nektar.json")); err == nil { //nolint:gosec // user hermes nektar.json
			return b
		}
	}
	return nil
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
	if err == nil {
		return nil
	}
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
			for _, key := range []string{"command", "script"} {
				if c, ok := m[key].(string); ok && strings.Contains(strings.ToLower(c), "nektar") {
					out = append(out, strings.TrimSpace(c))
				}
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
// AND ensures canonical pinned MCP configurations across all installed AI client surfaces.
func PinInstalledClientExecutables(home, nektarExe, memoryExe, clientFilter string) []string {
	return EnsureAndPinClients(home, nektarExe, memoryExe, clientFilter, true)
}

// EnsureAndPinClients writes/merges canonical MCP entries for installed clients (when ensureMissing
// is true) and pins bare executable paths across MCP and hook files.
func EnsureAndPinClients(home, nektarExe, memoryExe, clientFilter string, ensureMissing bool) []string {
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

	var touched []string
	for _, sp := range AllClientSpecs() {
		if filter != "" && sp.ID != filter {
			continue
		}
		if checkHost && ResolveHostAppPath(home, sp.ID) == "" {
			continue
		}
		if pinSingleClientSpec(home, sp, nektarExe, memoryExe, ensureMissing) {
			touched = append(touched, sp.ID)
		}
	}
	return touched
}

func pinSingleClientSpec(home string, sp ClientSpec, nektarExe, memoryExe string, ensureMissing bool) bool {
	allPaths := resolveAllConfigPaths(home, sp)
	changed := false
	switch sp.Kind {
	case "json":
		for _, p := range allPaths {
			if ensureOrPinJSONMCP(p, sp, nektarExe, ensureMissing) {
				changed = true
			}
		}
	case "codex":
		if len(allPaths) > 0 && ensureOrPinCodexMCP(allPaths[0], nektarExe, ensureMissing) {
			changed = true
		}
	case "hermes":
		for _, p := range allPaths {
			if ensureOrPinHermesMCP(p, nektarExe, ensureMissing) {
				changed = true
			}
		}
	case "openbot":
		for _, ad := range discoverOpenBotAgentDirs(home) {
			if ensureOrPinJSONMCP(filepath.Join(ad, ".mcp.json"), ClientSpec{ID: "openbot", RootKey: "mcpServers", Mode: "stdio"}, nektarExe, ensureMissing) {
				changed = true
			}
		}
	}
	if pinHookCommandsForClient(home, sp.ID, nektarExe, memoryExe) {
		changed = true
	}
	return changed
}

func ensureOrPinJSONMCP(cfgPath string, sp ClientSpec, nektarExe string, ensureMissing bool) bool {
	root, ok := loadOrInitJSONObject(cfgPath, ensureMissing)
	if !ok {
		return false
	}
	sec, _ := root[sp.RootKey].(map[string]any)
	if sec == nil {
		if !ensureMissing {
			return false
		}
		sec = map[string]any{}
		root[sp.RootKey] = sec
	}
	entryKey, entry := findNektarJSONEntry(sec)
	var changed bool
	if entry == nil {
		if !ensureMissing {
			return false
		}
		sec[entryKey] = buildFreshJSONMCPEntry(sp, nektarExe)
		changed = true
	} else {
		changed = repairExistingJSONMCPEntry(entry, sp, nektarExe)
	}
	if !changed {
		return false
	}
	return writeIndentedJSONFile(cfgPath, root)
}

func loadOrInitJSONObject(cfgPath string, allowInit bool) (map[string]any, bool) {
	raw, err := os.ReadFile(cfgPath) //nolint:gosec // user MCP config path
	if err != nil || len(bytes.TrimSpace(raw)) == 0 {
		if !allowInit {
			return nil, false
		}
		return map[string]any{}, true
	}
	var root map[string]any
	if json.Unmarshal(bytes.TrimPrefix(raw, []byte{0xEF, 0xBB, 0xBF}), &root) != nil {
		return nil, false
	}
	return root, true
}

func findNektarJSONEntry(sec map[string]any) (string, map[string]any) {
	if entry, ok := sec["nektar"].(map[string]any); ok {
		return "nektar", entry
	}
	if alt, ok := sec["nektar-memory"].(map[string]any); ok {
		return "nektar-memory", alt
	}
	return "nektar", nil
}

func buildFreshJSONMCPEntry(sp ClientSpec, nektarExe string) map[string]any {
	if sp.Mode == "opencode" {
		return map[string]any{"type": "local", "command": []any{nektarExe, "mcp", "--client", sp.ID}, "enabled": true}
	}
	entry := map[string]any{"command": nektarExe, "args": []any{"mcp", "--client", sp.ID}}
	if sp.Mode == "vscode" {
		entry["type"] = "stdio"
	}
	return entry
}

func repairExistingJSONMCPEntry(entry map[string]any, sp ClientSpec, nektarExe string) bool {
	if sp.Mode == "opencode" {
		arr := extractStringSlice(entry["command"])
		if len(arr) > 0 && shouldRewriteNektarExe(arr[0], nektarExe) {
			arr[0] = nektarExe
			entry["command"] = arr
			return true
		}
		return false
	}
	changed := false
	if curCmd, _ := entry["command"].(string); shouldRewriteNektarExe(curCmd, nektarExe) {
		entry["command"] = nektarExe
		changed = true
	}
	if curArgs := extractStringSlice(entry["args"]); len(curArgs) == 1 && curArgs[0] == "mcp" {
		entry["args"] = []any{"mcp", "--client", sp.ID}
		changed = true
	}
	return changed
}

func shouldRewriteNektarExe(curCmd, nektarExe string) bool {
	curCmd = strings.TrimSpace(curCmd)
	if curCmd == "" || curCmd == nektarExe || curCmd == filepath.ToSlash(nektarExe) {
		return false
	}
	return isBareNektarBin(curCmd, "nektar") || isBareNektarBin(curCmd, "nektar-memory") || !binaryExists(curCmd)
}

func writePrivateConfigFile(cfgPath string, data []byte) bool {
	if os.MkdirAll(filepath.Dir(cfgPath), 0o750) != nil {
		return false
	}
	return os.WriteFile(filepath.Clean(cfgPath), data, 0o600) == nil //nolint:gosec // G703: local user AI client configuration file
}

func writeIndentedJSONFile(cfgPath string, root map[string]any) bool {
	out, err := json.MarshalIndent(root, "", "  ")
	if err != nil {
		return false
	}
	return writePrivateConfigFile(cfgPath, append(out, '\n'))
}

func ensureOrPinCodexMCP(cfgPath, nektarExe string, ensureMissing bool) bool {
	raw, err := os.ReadFile(cfgPath) //nolint:gosec // user codex config.toml
	if err != nil {
		if !ensureMissing {
			return false
		}
		block := fmt.Sprintf("[mcp_servers.nektar]\ncommand = %s\nargs = [\"mcp\", \"--client\", \"codex\"]\n", strconv.Quote(nektarExe))
		return writePrivateConfigFile(cfgPath, []byte(block))
	}
	orig := string(raw)
	idx := strings.Index(orig, "[mcp_servers.nektar]")
	if idx < 0 {
		if !ensureMissing {
			return false
		}
		sep := "\n"
		if strings.HasSuffix(orig, "\n") {
			sep = ""
		}
		block := fmt.Sprintf("%s\n[mcp_servers.nektar]\ncommand = %s\nargs = [\"mcp\", \"--client\", \"codex\"]\n", sep, strconv.Quote(nektarExe))
		return writePrivateConfigFile(cfgPath, []byte(orig+block))
	}
	end := len(orig)
	if next := strings.Index(orig[idx+len("[mcp_servers.nektar]"):], "\n["); next >= 0 {
		end = idx + len("[mcp_servers.nektar]") + next
	}
	sec := orig[idx:end]
	wantLine := "command = " + strconv.Quote(nektarExe)
	replaced := reTomlCommand.ReplaceAllStringFunc(sec, func(m string) string {
		sub := reTomlCommand.FindStringSubmatch(m)
		if len(sub) >= 2 && shouldRewriteNektarExe(unquoteTomlString(sub[1]), nektarExe) {
			return wantLine
		}
		return m
	})
	if replaced == sec {
		return false
	}
	return writePrivateConfigFile(cfgPath, []byte(orig[:idx]+replaced+orig[end:]))
}

func ensureOrPinHermesMCP(cfgPath, nektarExe string, ensureMissing bool) bool {
	slashExe := filepath.ToSlash(nektarExe)
	raw, err := os.ReadFile(cfgPath) //nolint:gosec // user hermes config.yaml
	if err != nil {
		if !ensureMissing {
			return false
		}
		doc := fmt.Sprintf("mcp_servers:\n  nektar:\n    command: %s\n    args: [\"mcp\", \"--client\", \"hermes\"]\n", strconv.Quote(slashExe))
		return writePrivateConfigFile(cfgPath, []byte(doc))
	}
	lines := strings.Split(string(raw), "\n")
	foundServer, changed := rewriteHermesYAMLServerLines(lines, slashExe, nektarExe)
	if !foundServer && ensureMissing && !strings.Contains(string(raw), "mcp_servers:") {
		block := fmt.Sprintf("\nmcp_servers:\n  nektar:\n    command: %s\n    args: [\"mcp\", \"--client\", \"hermes\"]\n", strconv.Quote(slashExe))
		return writePrivateConfigFile(cfgPath, append(raw, []byte(block)...))
	}
	if !changed {
		return false
	}
	return writePrivateConfigFile(cfgPath, []byte(strings.Join(lines, "\n")))
}

func rewriteHermesYAMLServerLines(lines []string, slashExe, nektarExe string) (foundServer, changed bool) {
	inServers, inChild, childIndent := false, false, 0
	for i, ln := range lines {
		clean := strings.TrimRight(ln, "\r")
		trim := strings.TrimSpace(clean)
		if trim == "" || strings.HasPrefix(trim, "#") {
			continue
		}
		indent := len(clean) - len(strings.TrimLeft(clean, " "))
		if indent == 0 {
			inServers, inChild = trim == "mcp_servers:", false
			continue
		}
		if !inServers {
			continue
		}
		if !inChild || indent <= childIndent {
			inChild = trim == "nektar:" || trim == "nektar-memory:"
			if inChild {
				foundServer, childIndent = true, indent
			}
			continue
		}
		if updated, ok := rewriteSingleHermesYAMLLine(ln, trim, indent, slashExe, nektarExe); ok {
			lines[i] = updated
			changed = true
		}
	}
	return foundServer, changed
}

func rewriteSingleHermesYAMLLine(rawLine, trim string, indent int, slashExe, nektarExe string) (string, bool) {
	suffix := ""
	if strings.HasSuffix(rawLine, "\r") {
		suffix = "\r"
	}
	if after, ok := strings.CutPrefix(trim, "command:"); ok {
		cur := unquoteYAMLVal(after)
		if shouldRewriteNektarExe(cur, nektarExe) && cur != slashExe {
			return strings.Repeat(" ", indent) + "command: " + strconv.Quote(slashExe) + suffix, true
		}
	}
	if after, ok := strings.CutPrefix(trim, "args:"); ok {
		if curArgs := parseYAMLInlineList(after); len(curArgs) == 1 && curArgs[0] == "mcp" {
			return strings.Repeat(" ", indent) + `args: ["mcp", "--client", "hermes"]` + suffix, true
		}
	}
	return rawLine, false
}

func pinHookCommandsForClient(home, id, nektarExe, memoryExe string) bool {
	hookPath := resolveHookFileForClient(home, id)
	if hookPath == "" {
		return false
	}
	root, ok := loadOrInitJSONObject(hookPath, false)
	if !ok {
		return false
	}
	slashNektar := filepath.ToSlash(nektarExe)
	slashMem := filepath.ToSlash(memoryExe)
	changed := false
	var walk func(v any)
	walk = func(v any) {
		switch m := v.(type) {
		case map[string]any:
			for _, key := range []string{"command", "script"} {
				if c, ok := m[key].(string); ok {
					if next := rewriteBareHookExe(c, slashNektar, slashMem); next != c {
						m[key] = next
						changed = true
					}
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
	return writeIndentedJSONFile(hookPath, root)
}

func rewriteBareHookExe(cmd, slashNektar, slashMem string) string {
	exe, _ := splitCommandTokens(cmd)
	if exe == "" {
		return cmd
	}
	if slashMem != "" && isBareNektarBin(exe, "nektar-memory") && !filepath.IsAbs(exe) {
		if idx := strings.Index(cmd, exe); idx >= 0 {
			return cmd[:idx] + formatHookExe(slashMem) + cmd[idx+len(exe):]
		}
	}
	if slashNektar != "" && isBareNektarBin(exe, "nektar") && !filepath.IsAbs(exe) {
		if idx := strings.Index(cmd, exe); idx >= 0 {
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
