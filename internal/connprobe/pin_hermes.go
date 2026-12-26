package connprobe

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

func inspectHermesHooks(ctx context.Context, home string, liveProbe bool, rec *ConnectionRecord) {
	var cmds []string
	for _, hd := range resolveHermesDirs(home) {
		cmds = append(cmds, extractHermesYAMLHookCommands(filepath.Join(hd, "config.yaml"))...)
	}
	if len(cmds) == 0 {
		return
	}
	rec.HooksConfigured = true
	allBinsOK := probeHookCommandList(ctx, home, "hermes", cmds, liveProbe, rec)
	rec.HooksTested = liveProbe
	rec.HooksOk = allBinsOK
	if liveProbe && !rec.GateTested {
		detail := "Hermes native shell hooks verified"
		if !allBinsOK {
			detail = "One or more Hermes hook binaries missing or unsafe"
		}
		rec.Checks = append(rec.Checks, VerificationCheck{ID: "rules_gate", Label: "Lifecycle hooks", Ok: allBinsOK, Detail: detail})
	}
}

func extractHermesYAMLHookCommands(cfgPath string) []string {
	raw, err := os.ReadFile(cfgPath) //nolint:gosec // user hermes config.yaml
	if err != nil {
		return nil
	}
	var cmds []string
	inHooks := false
	for _, ln := range strings.Split(strings.ReplaceAll(string(bytes.TrimPrefix(raw, []byte{0xEF, 0xBB, 0xBF})), "\r\n", "\n"), "\n") {
		trim := strings.TrimSpace(ln)
		if trim == "" || strings.HasPrefix(trim, "#") {
			continue
		}
		indent := len(ln) - len(strings.TrimLeft(ln, " "))
		if indent == 0 {
			inHooks = trim == "hooks:"
			continue
		}
		if !inHooks {
			continue
		}
		if after, ok := strings.CutPrefix(strings.TrimPrefix(trim, "- "), "command:"); ok {
			if c := unquoteYAMLVal(after); strings.Contains(strings.ToLower(c), "nektar") {
				cmds = append(cmds, c)
			}
		}
	}
	return cmds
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

func pinHermesYAMLHookCommands(home, nektarExe, memoryExe string) bool {
	slashNektar := filepath.ToSlash(nektarExe)
	slashMem := filepath.ToSlash(memoryExe)
	anyChanged := false
	for _, hd := range resolveHermesDirs(home) {
		cfgPath := filepath.Join(hd, "config.yaml")
		raw, err := os.ReadFile(cfgPath) //nolint:gosec // user hermes config.yaml
		if err != nil {
			continue
		}
		lines := strings.Split(string(raw), "\n")
		inHooks, changed := false, false
		for i, ln := range lines {
			clean := strings.TrimRight(ln, "\r")
			trim := strings.TrimSpace(clean)
			if trim == "" || strings.HasPrefix(trim, "#") {
				continue
			}
			indent := len(clean) - len(strings.TrimLeft(clean, " "))
			if indent == 0 {
				inHooks = trim == "hooks:"
				continue
			}
			if !inHooks {
				continue
			}
			prefix := ""
			after, ok := strings.CutPrefix(trim, "command:")
			if !ok {
				after, ok = strings.CutPrefix(trim, "- command:")
				prefix = "- "
			}
			if !ok {
				continue
			}
			cur := unquoteYAMLVal(after)
			if next := rewriteBareHookExe(cur, slashNektar, slashMem); next != cur {
				suffix := ""
				if strings.HasSuffix(ln, "\r") {
					suffix = "\r"
				}
				lines[i] = strings.Repeat(" ", indent) + prefix + "command: " + strconv.Quote(next) + suffix
				changed = true
			}
		}
		if changed && writePrivateConfigFile(cfgPath, []byte(strings.Join(lines, "\n"))) {
			anyChanged = true
		}
	}
	return anyChanged
}
