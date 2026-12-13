package dock

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"

	"gopkg.in/yaml.v3"

	"github.com/speakeasy-api/agenthooks/install"

	nektar "github.com/kryptokrates/nektar"
)

// SkillMarkdown returns the universal agentskills.io SKILL.md embedded in the binary.
func SkillMarkdown() []byte {
	b, err := fs.ReadFile(nektar.EmbeddedAdaptersFS, "skills/nektar-memory/SKILL.md")
	if err == nil && len(b) > 0 {
		return b
	}
	return []byte("# nektar-memory\nCall recall first, route factual answers through groundedAnswer, and preserve the nektarr1.* receipt footer verbatim.\n")
}

// BundleFiles returns the embedded plugin files for "openclaw".
func BundleFiles(name string) []BundleFile {
	name = strings.ToLower(strings.TrimSpace(name))
	if name != "openclaw" {
		return nil
	}
	root := path.Join("integrations", name)
	var out []BundleFile
	_ = fs.WalkDir(nektar.EmbeddedAdaptersFS, root, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		raw, rErr := fs.ReadFile(nektar.EmbeddedAdaptersFS, p)
		if rErr != nil {
			return rErr
		}
		out = append(out, BundleFile{Path: strings.TrimPrefix(p, root+"/"), Content: string(raw)})
		return nil
	})
	sort.Slice(out, func(i, j int) bool { return out[i].Path < out[j].Path })
	return out
}

// IsJSONEntryDocked checks whether entryKey exists inside rootKey of cfgPath.
func IsJSONEntryDocked(cfgPath, rootKey, entryKey string) bool {
	raw, err := os.ReadFile(cfgPath) //nolint:gosec // user config file path
	if err != nil || len(bytes.TrimSpace(raw)) == 0 {
		return false
	}
	var root map[string]any
	if err := json.Unmarshal(bytes.TrimPrefix(raw, []byte{0xEF, 0xBB, 0xBF}), &root); err != nil {
		return false
	}
	sec, _ := root[rootKey].(map[string]any)
	if sec == nil {
		return false
	}
	_, ok := sec[entryKey]
	return ok
}

// MergeOrRemoveJSONEntry non-destructively sets or removes root[rootKey][entryKey].
func MergeOrRemoveJSONEntry(cfgPath, rootKey, entryKey string, val any, dry, uninstall bool) (bool, error) {
	root := make(map[string]any)
	raw, err := os.ReadFile(cfgPath) //nolint:gosec // user config file path
	raw = bytes.TrimPrefix(raw, []byte{0xEF, 0xBB, 0xBF})
	if err == nil && len(bytes.TrimSpace(raw)) > 0 {
		if jErr := json.Unmarshal(raw, &root); jErr != nil {
			return false, fmt.Errorf("parse %s: %w", filepath.Base(cfgPath), jErr)
		}
	} else if uninstall {
		return false, nil
	}
	sec, _ := root[rootKey].(map[string]any)
	if uninstall {
		if sec == nil {
			return false, nil
		}
		if _, ok := sec[entryKey]; !ok {
			return false, nil
		}
		delete(sec, entryKey)
		root[rootKey] = sec
	} else {
		if sec == nil {
			sec = make(map[string]any)
		}
		sec[entryKey] = val
		root[rootKey] = sec
	}
	return writeJSONIfChanged(cfgPath, raw, root, dry)
}

func writeJSONIfChanged(cfgPath string, prevRaw []byte, root map[string]any, dry bool) (bool, error) {
	out, err := json.MarshalIndent(root, "", "  ")
	if err != nil {
		return false, err
	}
	out = append(out, '\n')
	if bytes.Equal(prevRaw, out) {
		return false, nil
	}
	if dry {
		return true, nil
	}
	return true, writeFileAtomic(cfgPath, out, 0o600)
}

func quoteHookCommand(exePath, subArgs string) string {
	exe := strings.TrimSpace(exePath)
	// Avoid wrapping space-free paths in quotes: Windows PowerShell (used by Codex CLI hooks)
	// treats `"C:\path\nektar.exe" arg` as a string literal syntax error unless unquoted or prefixed with `&`.
	if exe != "" && !strings.ContainsAny(exe, " \t\"'&|<>()%!;$`") {
		return exe + " " + subArgs
	}
	return fmt.Sprintf(`"%s" %s`, strings.ReplaceAll(exe, `"`, `\"`), subArgs)
}

func formatStringArrayLiteral(items []string) string {
	quoted := make([]string, len(items))
	for i, it := range items {
		quoted[i] = strconv.Quote(it)
	}
	return "[" + strings.Join(quoted, ", ") + "]"
}

type hookEventEntry struct {
	matcher string
	cmd     string
	nested  bool // true = {matcher?, hooks: [{type:"command", command, timeout?}]} (Claude/Codex/Gemini); false = {type:"command", command} (Cursor)
	timeout int  // optional timeout in seconds
}

func isNektarHookItem(item any) bool {
	b, _ := json.Marshal(item)
	s := string(b)
	return strings.Contains(s, "hook run --provider=") ||
		strings.Contains(s, "agenthooks run --provider=") ||
		strings.Contains(s, "hook session-start") ||
		strings.Contains(s, "hook prefetch") ||
		strings.Contains(s, "hook pre-compact") ||
		strings.Contains(s, "hook action") ||
		strings.Contains(s, "hook verify-receipt") ||
		strings.Contains(s, "hook outcome")
}

func buildHookEventEntry(spec hookEventEntry) map[string]any {
	cmdObj := map[string]any{"type": "command", "command": spec.cmd}
	if spec.timeout > 0 {
		cmdObj["timeout"] = spec.timeout
	}
	if !spec.nested {
		return cmdObj
	}
	entry := map[string]any{
		"hooks": []map[string]any{cmdObj},
	}
	if spec.matcher != "" {
		entry["matcher"] = spec.matcher
	}
	return entry
}

func updateHookEventList(hooks map[string]any, event string, spec hookEventEntry, uninstall bool) int {
	existing, _ := hooks[event].([]any)
	var filtered []any
	for _, item := range existing {
		if !isNektarHookItem(item) {
			filtered = append(filtered, item)
		}
	}
	insertedIdx := -1
	if !uninstall {
		insertedIdx = len(filtered)
		filtered = append(filtered, buildHookEventEntry(spec))
	}
	if len(filtered) > 0 {
		hooks[event] = filtered
		return insertedIdx
	}
	delete(hooks, event)
	return -1
}

// mergeJSONHooks non-destructively merges or removes Nektar lifecycle hooks inside a JSON file's `hooks` map.
func mergeJSONHooks(cfgPath string, desired map[string]hookEventEntry, setVersion, deleteIfEmpty, dry, uninstall bool) (bool, map[string]int, error) {
	root := make(map[string]any)
	raw, err := os.ReadFile(cfgPath) //nolint:gosec // user config file path
	raw = bytes.TrimPrefix(raw, []byte{0xEF, 0xBB, 0xBF})
	if err == nil && len(bytes.TrimSpace(raw)) > 0 {
		if jErr := json.Unmarshal(raw, &root); jErr != nil {
			return false, nil, jErr
		}
	} else if uninstall {
		return false, nil, nil
	}
	hooks, _ := root["hooks"].(map[string]any)
	if hooks == nil {
		hooks = make(map[string]any)
	}
	if !uninstall && setVersion {
		if _, hasVer := root["version"]; !hasVer {
			root["version"] = 1
		}
	}
	// Sweep legacy Nektar hooks from retired event keys (e.g. v0.1 afterAgentResponse) without touching user hooks.
	for existingEvent := range hooks {
		if _, keep := desired[existingEvent]; !keep {
			updateHookEventList(hooks, existingEvent, hookEventEntry{}, true)
		}
	}
	groupIndices := make(map[string]int, len(desired))
	for event, spec := range desired {
		if idx := updateHookEventList(hooks, event, spec, uninstall); idx >= 0 {
			groupIndices[event] = idx
		}
	}
	setOrDeleteMapKey(root, "hooks", hooks)
	if uninstall && deleteIfEmpty && isOnlyEmptyOrVersion(root) {
		if dry {
			return len(raw) > 0, nil, nil
		}
		if fileExists(cfgPath) {
			return true, nil, os.Remove(cfgPath)
		}
		return false, nil, nil
	}
	changed, wErr := writeJSONIfChanged(cfgPath, raw, root, dry)
	return changed, groupIndices, wErr
}

func isOnlyEmptyOrVersion(root map[string]any) bool {
	if len(root) == 0 {
		return true
	}
	if len(root) == 1 {
		_, onlyVer := root["version"]
		return onlyVer
	}
	return false
}

func wireClaudeHooks(settingsPath, exePath string, dry, uninstall bool) (bool, error) {
	changed, _, err := mergeJSONHooks(settingsPath, claudeHookEntriesForExe(exePath), false, false, dry, uninstall)
	return changed, err
}

func wireCursorHooks(hooksPath, exePath string, dry, uninstall bool) (bool, error) {
	changed, _, err := mergeJSONHooks(hooksPath, cursorHookEntriesForExe(exePath), true, true, dry, uninstall)
	return changed, err
}

func wireCodexHooks(hooksPath, exePath string, dry, uninstall bool) (bool, map[string]int, error) {
	return mergeJSONHooks(hooksPath, codexHookEntriesForExe(exePath), false, true, dry, uninstall)
}

func wireGeminiHooks(settingsPath, exePath string, dry, uninstall bool) (bool, error) {
	changed, _, err := mergeJSONHooks(settingsPath, geminiHookEntriesForExe(exePath), false, false, dry, uninstall)
	return changed, err
}

func wireAntigravityHooks(hooksPath, exePath string, dry, uninstall bool) (bool, error) {
	root := make(map[string]any)
	raw, err := os.ReadFile(hooksPath) //nolint:gosec // user config file path
	raw = bytes.TrimPrefix(raw, []byte{0xEF, 0xBB, 0xBF})
	if err == nil && len(bytes.TrimSpace(raw)) > 0 {
		if jErr := json.Unmarshal(raw, &root); jErr != nil {
			return false, jErr
		}
	} else if uninstall {
		return false, nil
	}
	if !uninstall {
		root["nektar"] = antigravityHookHandlerForExe(exePath)
		return writeJSONIfChanged(hooksPath, raw, root, dry)
	}
	delete(root, "nektar")
	if len(root) > 0 {
		return writeJSONIfChanged(hooksPath, raw, root, dry)
	}
	if dry {
		return len(raw) > 0, nil
	}
	if !fileExists(hooksPath) {
		return false, nil
	}
	return true, os.Remove(hooksPath)
}

// wireContinueYaml writes Continue's official v1 YAML schema into ~/.continue/mcpServers/nektar.yaml
// and removes any legacy ~/.continue/mcpServers/nektar.json.
func wireContinueYaml(cfgPath, legacyJSONPath, exePath string, enableMarket, dry, uninstall bool) (bool, error) {
	changed := false
	if fileExists(legacyJSONPath) {
		changed = true
		if !dry {
			_ = os.Remove(legacyJSONPath)
		}
	}
	if uninstall {
		if !fileExists(cfgPath) {
			return changed, nil
		}
		if dry {
			return true, nil
		}
		return true, os.Remove(cfgPath)
	}
	doc := struct {
		Name       string `yaml:"name"`
		Version    string `yaml:"version"`
		Schema     string `yaml:"schema"`
		MCPServers []struct {
			Name    string   `yaml:"name"`
			Command string   `yaml:"command"`
			Args    []string `yaml:"args"`
		} `yaml:"mcpServers"`
	}{
		Name:    "Nektar Memory",
		Version: "0.1.0",
		Schema:  "v1",
		MCPServers: []struct {
			Name    string   `yaml:"name"`
			Command string   `yaml:"command"`
			Args    []string `yaml:"args"`
		}{
			{Name: "nektar", Command: exePath, Args: mcpCommandArgsForClient(enableMarket, "continue")},
		},
	}
	var buf bytes.Buffer
	enc := yaml.NewEncoder(&buf)
	enc.SetIndent(2)
	if err := enc.Encode(&doc); err != nil {
		return false, err
	}
	_ = enc.Close()
	want := buf.Bytes()
	if old, err := os.ReadFile(cfgPath); err == nil && bytes.Equal(old, want) { //nolint:gosec // user config file path
		return changed, nil
	}
	if dry {
		return true, nil
	}
	return true, writeFileAtomic(cfgPath, want, 0o600)
}

var (
	reCodexMCPBlock        = regexp.MustCompile(`(?s)# BEGIN NEKTAR MCP.*?# END NEKTAR MCP\r?\n?`)
	reCodexNotifyBlock     = regexp.MustCompile(`(?s)# BEGIN NEKTAR NOTIFY.*?# END NEKTAR NOTIFY\r?\n?`)
	reCodexHooksTrustBlock = regexp.MustCompile(`(?s)# BEGIN NEKTAR HOOKS TRUST.*?# END NEKTAR HOOKS TRUST\r?\n?`)
	reExistingNotify       = regexp.MustCompile(`(?m)^\s*notify\s*=`)
)

func buildCodexHooksTrustBlock(hooksPath, exePath string, groupIndices map[string]int) string {
	if len(groupIndices) == 0 {
		return ""
	}
	dir := filepath.Dir(hooksPath)
	if absDir, err := filepath.Abs(dir); err == nil {
		dir = absDir
	}
	if resolved, err := filepath.EvalSymlinks(dir); err == nil {
		dir = resolved
	}
	source := filepath.Join(dir, filepath.Base(hooksPath))
	entries := codexHookEntriesForExe(exePath)
	type trustRow struct {
		key  string
		hash string
	}
	rows := make([]trustRow, 0, len(entries))
	for event, spec := range entries {
		label, ok := codexHookEventLabels[event]
		if !ok {
			continue
		}
		idx, hasIdx := groupIndices[event]
		if !hasIdx || idx < 0 {
			idx = 0
		}
		rows = append(rows, trustRow{
			key:  fmt.Sprintf("%s:%s:%d:0", source, label, idx),
			hash: install.DefinitionHash(event, spec.matcher, spec.cmd, spec.timeout),
		})
	}
	if len(rows) == 0 {
		return ""
	}
	sort.Slice(rows, func(i, j int) bool { return rows[i].key < rows[j].key })
	var sb strings.Builder
	sb.WriteString("# BEGIN NEKTAR HOOKS TRUST\n")
	for _, r := range rows {
		fmt.Fprintf(&sb, "[hooks.state.%s]\ntrusted_hash = %s\n", strconv.Quote(r.key), strconv.Quote(r.hash))
	}
	sb.WriteString("# END NEKTAR HOOKS TRUST\n")
	return sb.String()
}

// stripTomlTable removes any unmanaged TOML table `[tableName]` (and sub-tables `[tableName.*]`)
// up to the next `[...]` header so re-docking never creates a fatal TOML duplicate key error.
func stripTomlTable(content, tableName string) string {
	lines := strings.Split(content, "\n")
	out := make([]string, 0, len(lines))
	skip := false
	exact := "[" + tableName + "]"
	subPrefix := "[" + tableName + "."
	for _, ln := range lines {
		trimmed := strings.TrimSpace(ln)
		if strings.HasPrefix(trimmed, "[") && strings.HasSuffix(trimmed, "]") {
			if trimmed == exact || strings.HasPrefix(trimmed, subPrefix) {
				skip = true
				continue
			}
			skip = false
		}
		if !skip {
			out = append(out, ln)
		}
	}
	return strings.Join(out, "\n")
}

// wireCodexToml merges [mcp_servers.nektar], pre-seeded [hooks.state] trust hashes, and top-level
// `notify` receipt verification into ~/.codex/config.toml while validating output with go-toml/v2.
func wireCodexToml(cfgPath, exePath, trustBlock string, opts Options) (bool, string, error) {
	raw, _ := os.ReadFile(cfgPath) //nolint:gosec // user config file path
	content := strings.TrimPrefix(string(raw), "\uFEFF")
	cleaned := reCodexNotifyBlock.ReplaceAllString(content, "")
	cleaned = reCodexMCPBlock.ReplaceAllString(cleaned, "")
	cleaned = reCodexHooksTrustBlock.ReplaceAllString(cleaned, "")
	cleaned = stripTomlTable(cleaned, "mcp_servers.nektar")
	cleaned = strings.TrimLeft(cleaned, "\r\n")

	next, notifyNote := buildCodexTomlContent(cleaned, exePath, trustBlock, opts)
	if err := validateTOML(next); err != nil {
		return false, "", fmt.Errorf("validate codex config.toml: %w", err)
	}
	if next == content {
		return false, notifyNote, nil
	}
	if opts.Dry {
		return true, notifyNote, nil
	}
	return true, notifyNote, writeFileAtomic(cfgPath, []byte(next), 0o600)
}

func buildCodexTomlContent(cleaned, exePath, trustBlock string, opts Options) (string, string) {
	if opts.Uninstall {
		if strings.TrimSpace(cleaned) == "" {
			return "", ""
		}
		return strings.TrimRight(cleaned, "\r\n") + "\n", ""
	}
	quotedExe := strconv.Quote(exePath)
	argsLit := formatStringArrayLiteral(mcpCommandArgsForClient(opts.EnableMarket, "codex"))
	mcpBlock := fmt.Sprintf("# BEGIN NEKTAR MCP\n[mcp_servers.nektar]\ncommand = %s\nargs = %s\n# END NEKTAR MCP\n", quotedExe, argsLit)
	if !opts.DisableHooks && trustBlock != "" {
		mcpBlock += "\n" + trustBlock
	}
	notifyPrefix := ""
	notifyNote := ""
	if !opts.DisableHooks {
		notifyNote = "kept existing custom `notify` setting in config.toml"
		if !reExistingNotify.MatchString(cleaned) {
			notifyPrefix = fmt.Sprintf("# BEGIN NEKTAR NOTIFY\nnotify = [%s, \"hook\", \"verify-receipt\", \"--codex\"]\n# END NEKTAR NOTIFY\n", quotedExe)
			notifyNote = "notify hook -> verify-receipt (--codex)"
		}
	}
	if strings.TrimSpace(cleaned) == "" {
		return notifyPrefix + mcpBlock, notifyNote
	}
	body := strings.TrimRight(cleaned, "\r\n") + "\n\n" + mcpBlock
	if notifyPrefix != "" {
		return notifyPrefix + "\n" + body, notifyNote
	}
	return body, notifyNote
}

// wireGooseYaml merges or removes extensions.nektar in Goose config.yaml using comment-preserving yaml.v3 AST.
func wireGooseYaml(cfgPath, exePath string, enableMarket, dry, uninstall bool) (bool, error) {
	raw, err := os.ReadFile(cfgPath) //nolint:gosec // user config file path
	if err != nil && !os.IsNotExist(err) {
		return false, err
	}
	if uninstall && len(bytes.TrimSpace(raw)) == 0 {
		return false, nil
	}
	doc, err := parseYAMLDoc(raw)
	if err != nil {
		return false, fmt.Errorf("parse goose config.yaml: %w", err)
	}
	root := doc.Content[0]
	if uninstall {
		idx := yamlMapFind(root, "extensions")
		if idx < 0 {
			return false, nil
		}
		ext := root.Content[idx]
		if !yamlMapDelete(ext, "nektar") {
			return false, nil
		}
		if len(ext.Content) == 0 {
			yamlMapDelete(root, "extensions")
		}
	} else {
		ext := yamlEnsureSubMap(root, "extensions")
		emptyEnvs := &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map", Style: yaml.FlowStyle}
		entry := yamlKVNode(
			"name", yamlStrNode("nektar"),
			"description", yamlStrNode("Provable encrypted agent memory anchored on BSV"),
			"type", yamlStrNode("stdio"),
			"cmd", yamlQuotedStrNode(exePath),
			"args", yamlStrSeqNode(mcpCommandArgsForClient(enableMarket, "goose"), true),
			"envs", emptyEnvs,
			"timeout", yamlIntNode(300),
			"enabled", yamlBoolNode(true),
		)
		yamlMapSet(ext, "nektar", entry)
	}
	out, err := encodeYAMLDoc(doc)
	if err != nil {
		return false, err
	}
	if bytes.Equal(bytes.TrimPrefix(raw, []byte{0xEF, 0xBB, 0xBF}), out) {
		return false, nil
	}
	if dry {
		return true, nil
	}
	return true, writeFileAtomic(cfgPath, out, 0o600)
}

func installEmbeddedSkill(dst string, dry, uninstall bool) (bool, error) {
	changed, _, err := installManagedSkill(dst, dry, uninstall)
	return changed, err
}

func installEmbeddedBundle(name, dstDir string, dry, uninstall bool) (bool, int, error) {
	if uninstall {
		if !dirExists(dstDir) {
			return false, 0, nil
		}
		if dry {
			return true, 0, nil
		}
		return true, 0, os.RemoveAll(dstDir)
	}
	files := BundleFiles(name)
	if len(files) == 0 {
		return false, 0, fmt.Errorf("embedded bundle %q is empty", name)
	}
	changed := false
	for _, f := range files {
		clean := filepath.Clean(filepath.FromSlash(f.Path))
		if strings.HasPrefix(clean, "..") || filepath.IsAbs(clean) {
			continue
		}
		full := filepath.Join(dstDir, clean)
		want := []byte(f.Content)
		if old, err := os.ReadFile(full); err == nil && bytes.Equal(old, want) { //nolint:gosec // bounded path inside dstDir
			continue
		}
		changed = true
		if !dry {
			if err := writeFileAtomic(full, want, 0o644); err != nil {
				return false, 0, err
			}
		}
	}
	return changed, len(files), nil
}
