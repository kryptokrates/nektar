package connprobe

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"
)

var (
	reTomlCommand = regexp.MustCompile(`(?m)^\s*command\s*=\s*("[^"]+"|'[^']+')`)
	reTomlArgs    = regexp.MustCompile(`(?m)^\s*args\s*=\s*\[([^\]]*)\]`)
)

type mcpConfigInspection struct {
	docked  bool
	cmd     string
	args    []string
	httpURL string
	hdrs    map[string]string
	issues  []string
}

const defaultMaxConcurrentProbes = 4

type evalContext struct {
	home      string
	checkHost bool
	liveProbe bool
	nowMs     int64
}

// Run inspects all supported AI clients (and executes strict 4-stage live verification when opts.Probe is true).
func Run(ctx context.Context, opts Options) []ConnectionRecord {
	home := strings.TrimSpace(opts.Home)
	if home == "" {
		home, _ = os.UserHomeDir()
	}
	ec := evalContext{
		home:      home,
		checkHost: shouldCheckHostApps(opts, home),
		liveProbe: opts.Probe,
		nowMs:     time.Now().UnixMilli(),
	}
	filter := strings.ToLower(strings.TrimSpace(opts.ClientID))
	signals := fetchCompanionSignals(ctx, home, opts)

	var specs []ClientSpec
	for _, sp := range AllClientSpecs() {
		if filter != "" && sp.ID != filter {
			continue
		}
		specs = append(specs, sp)
	}

	maxConc := opts.MaxConcurrency
	if maxConc <= 0 {
		maxConc = defaultMaxConcurrentProbes
	}
	sem := make(chan struct{}, maxConc)
	results := make([]ConnectionRecord, len(specs))
	var wg sync.WaitGroup

	for i, sp := range specs {
		wg.Add(1)
		go func(idx int, spec ClientSpec) {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()
			results[idx] = evaluateSingleClient(ctx, ec, spec, signals[spec.ID])
		}(i, sp)
	}
	wg.Wait()
	return results
}

func formatDynamicClientLabel(sp ClientSpec, surfaces []string) string {
	switch sp.ID {
	case "codex":
		if len(surfaces) >= 2 {
			return "Codex (Desktop & CLI)"
		}
		if len(surfaces) == 1 {
			return surfaces[0]
		}
		return "Codex Desktop & CLI"
	case "hermes":
		if len(surfaces) >= 2 {
			return "Hermes (Desktop & CLI)"
		}
		if len(surfaces) == 1 {
			return surfaces[0]
		}
		return "Hermes"
	case "devin":
		if len(surfaces) >= 2 {
			return "Devin (Desktop & CLI)"
		}
		if len(surfaces) == 1 {
			return surfaces[0]
		}
		return "Devin"
	default:
		return sp.Label
	}
}

func evaluateSingleClient(ctx context.Context, ec evalContext, sp ClientSpec, sig companionSignal) ConnectionRecord {
	allPaths := resolveAllConfigPaths(ec.home, sp)
	cfgPath := ""
	if len(allPaths) > 0 {
		cfgPath = allPaths[0]
	}
	rec := ConnectionRecord{
		ID:              sp.ID,
		Label:           sp.Label,
		Layer:           sp.Layer,
		TopTier:         sp.TopTier,
		ConfigPath:      cfgPath,
		RequiresRestart: sp.RequiresRestart,
		HooksSupported:  sp.HooksSupported,
		LastSeenAt:      sig.LastSeenAt,
		Calls:           sig.Calls,
		SessionState:    ClassifySessionState(sig.LastSeenAt, sig.Calls, ec.nowMs),
	}

	if ec.checkHost {
		binPath, surfaces := ResolveInstalledSurfaces(ec.home, sp.ID)
		rec.AppBinaryPath = binPath
		rec.Surfaces = surfaces
		rec.AppInstalled = binPath != ""
		rec.Label = formatDynamicClientLabel(sp, surfaces)
	} else {
		rec.AppInstalled = fileExists(cfgPath) || dirExists(filepath.Dir(cfgPath))
	}

	if !rec.AppInstalled {
		markNotInstalled(&rec, ec.liveProbe, ec.nowMs)
		rec.ConfigState = rec.Status
		return rec
	}

	surfDetail := rec.AppBinaryPath
	if len(rec.Surfaces) > 0 {
		surfDetail = strings.Join(rec.Surfaces, " + ")
	}
	rec.Checks = append(rec.Checks, VerificationCheck{ID: "host_app", Label: "Installed surfaces", Ok: true, Detail: surfDetail})

	ins := inspectClientMCPConfig(ec.home, sp, allPaths)
	rec.Docked = ins.docked
	rec.MCPCommand = firstNonEmpty(ins.cmd, ins.httpURL)
	if !rec.Docked {
		rec.Status = "available"
		rec.ConfigState = rec.Status
		rec.Connected = false
		rec.Summary = "Installed on this machine, ready to connect"
		return rec
	}

	rec.Issues = append(rec.Issues, ins.issues...)
	if ins.cmd != "" && !binaryExists(ins.cmd) {
		rec.Issues = appendIssue(rec.Issues, fmt.Sprintf("MCP binary not found: %s", ins.cmd))
	}
	if sp.HooksSupported {
		inspectAndProbeHooks(ctx, ec.home, sp.ID, ec.liveProbe, &rec)
	}
	if rec.BoundRuleSpace == "" {
		rec.BoundRuleSpace = ReadBoundCredentialSpace(ec.home, sp.ID, "")
	}
	if ec.liveProbe {
		executeLiveMCPAndNativeChecks(ctx, ec, sp, ins, &rec)
	}
	finalizeConnectionVerdict(&rec, ec.liveProbe)
	rec.ConfigState = rec.Status
	return rec
}

func markNotInstalled(rec *ConnectionRecord, liveProbe bool, nowMs int64) {
	rec.Status = "not_installed"
	rec.Connected = false
	rec.Summary = "Not installed on this machine"
	if !liveProbe {
		return
	}
	rec.TestedAtUnixMs = nowMs
	rec.Checks = append(rec.Checks, VerificationCheck{
		ID:     "host_app",
		Label:  "Application check",
		Ok:     false,
		Detail: "Application binary or package was not found on this machine",
	})
}

func executeLiveMCPAndNativeChecks(ctx context.Context, ec evalContext, sp ClientSpec, ins mcpConfigInspection, rec *ConnectionRecord) {
	rec.TestedAtUnixMs = ec.nowMs
	rec.MCPTested = true
	switch {
	case ins.httpURL != "":
		cnt, callOK, lat, hErr := runHTTPMCPProbe(ctx, ins.httpURL, ins.hdrs)
		rec.MCPLatencyMs = lat
		if hErr != nil {
			rec.Issues = appendIssue(rec.Issues, "MCP HTTP test failed: "+hErr.Error())
			rec.Checks = append(rec.Checks, VerificationCheck{ID: "mcp_roundtrip", Label: "MCP tool handshake", Ok: false, Detail: hErr.Error()})
		} else {
			rec.MCPOk = true
			rec.MCPToolCallOk = callOK
			rec.MCPToolsCount = cnt
			rec.Checks = append(rec.Checks, VerificationCheck{ID: "mcp_roundtrip", Label: "MCP tool handshake", Ok: true, Detail: fmt.Sprintf("%d tools listed & live tool call verified (%dms)", cnt, lat)})
		}
	case ins.cmd != "":
		cnt, callOK, lat, sErr := runStdioMCPProbe(ctx, ins.cmd, ins.args)
		rec.MCPLatencyMs = lat
		if sErr != nil {
			rec.Issues = appendIssue(rec.Issues, "MCP handshake failed: "+sErr.Error())
			rec.Checks = append(rec.Checks, VerificationCheck{ID: "mcp_roundtrip", Label: "MCP tool handshake", Ok: false, Detail: sErr.Error()})
		} else {
			rec.MCPOk = true
			rec.MCPToolCallOk = callOK
			rec.MCPToolsCount = cnt
			detail := fmt.Sprintf("%d tools listed (%dms)", cnt, lat)
			if callOK {
				detail = fmt.Sprintf("%d tools + live tool call succeeded (%dms)", cnt, lat)
			}
			rec.Checks = append(rec.Checks, VerificationCheck{ID: "mcp_roundtrip", Label: "MCP tool handshake", Ok: true, Detail: detail})
		}
	case sp.ID == "hermes" && hasHermesNektarPlugin(ec.home):
		rec.MCPOk = true
		rec.MCPToolCallOk = true
		rec.Checks = append(rec.Checks, VerificationCheck{ID: "mcp_roundtrip", Label: "Hermes native plugin", Ok: true, Detail: "Native Nektar plugin installed in Hermes"})
	default:
		rec.Issues = appendIssue(rec.Issues, "No Nektar MCP launch command configured")
		rec.Checks = append(rec.Checks, VerificationCheck{ID: "mcp_roundtrip", Label: "MCP tool handshake", Ok: false, Detail: "Missing command in MCP configuration"})
	}

	if ec.checkHost && rec.MCPOk {
		runNativeClientDiagnostic(ctx, ec.home, sp.ID, rec)
	}
}

func finalizeConnectionVerdict(rec *ConnectionRecord, liveProbe bool) {
	if len(rec.Issues) > 0 {
		rec.Status = "needs_repair"
		rec.Connected = false
		rec.Summary = rec.Issues[0]
		return
	}
	if liveProbe {
		finalizeLiveProbeVerdict(rec)
		return
	}
	rec.Connected = true
	if rec.LastSeenAt > 0 {
		rec.Status = "verified"
		rec.Summary = "Connected"
		return
	}
	rec.Status = "configured"
	rec.Summary = "Configured (click Verify connection to run live test)"
}

func finalizeLiveProbeVerdict(rec *ConnectionRecord) {
	hooksPass := !rec.HooksConfigured || (rec.HooksOk && (!rec.GateTested || rec.GateOk))
	nativePass := !rec.NativeCheckTested || rec.NativeCheckOk
	if !rec.MCPOk || !hooksPass || !nativePass {
		rec.Status = "needs_repair"
		rec.Connected = false
		rec.Summary = "Live connection test failed; click Repair & verify"
		return
	}
	rec.Status = "verified"
	rec.Connected = true
	parts := []string{formatVerifiedHeadline(rec)}
	if rec.NativeCheckTested && rec.NativeCheckOk {
		parts = append(parts, "AI CLI confirmed")
	}
	if rec.GateTested && rec.GateOk {
		parts = append(parts, "Rules hook active")
	} else if rec.HooksConfigured && rec.HooksOk {
		parts = append(parts, "Hooks active")
	}
	rec.Summary = strings.Join(parts, " · ")
}

func formatVerifiedHeadline(rec *ConnectionRecord) string {
	if rec.MCPToolsCount <= 0 {
		return "Verified"
	}
	if rec.MCPToolCallOk {
		return fmt.Sprintf("Verified (%d tools + live call, %dms)", rec.MCPToolsCount, rec.MCPLatencyMs)
	}
	return fmt.Sprintf("Verified (%d tools, %dms)", rec.MCPToolsCount, rec.MCPLatencyMs)
}

func inspectClientMCPConfig(home string, sp ClientSpec, cfgPaths []string) mcpConfigInspection {
	if len(cfgPaths) == 0 {
		return mcpConfigInspection{}
	}
	switch sp.Kind {
	case "json":
		return inspectMultiPathJSONMCP(home, sp, cfgPaths)
	case "codex":
		return inspectCodexTOML(cfgPaths[0])
	case "hermes":
		return inspectHermesConfigs(home, cfgPaths)
	case "goose":
		return inspectSimpleYAMLServer(cfgPaths[0], "extensions:", "nektar:")
	case "continue":
		return inspectContinueYAML(cfgPaths[0])
	case "openclaw":
		return inspectOpenClawJSON(cfgPaths[0])
	case "openbot":
		for _, ad := range discoverOpenBotAgentDirs(home) {
			ins := inspectJSONMCP(home, ClientSpec{ID: "openbot", RootKey: "mcpServers", Mode: "stdio"}, filepath.Join(ad, ".mcp.json"))
			if ins.docked {
				return ins
			}
		}
		return mcpConfigInspection{}
	default:
		return mcpConfigInspection{}
	}
}

func inspectMultiPathJSONMCP(home string, sp ClientSpec, cfgPaths []string) mcpConfigInspection {
	var aggIssues []string
	for _, p := range cfgPaths {
		ins := inspectJSONMCP(home, sp, p)
		if !ins.docked {
			aggIssues = append(aggIssues, ins.issues...)
			continue
		}
		for _, other := range cfgPaths {
			if other == p || !fileExists(other) {
				continue
			}
			oins := inspectJSONMCP(home, sp, other)
			aggIssues = append(aggIssues, oins.issues...)
			if oins.docked && oins.cmd != "" && !binaryExists(oins.cmd) {
				aggIssues = appendIssue(aggIssues, fmt.Sprintf("Secondary config %s has unpinned binary %q", filepath.Base(other), oins.cmd))
			}
		}
		ins.issues = append(ins.issues, aggIssues...)
		return ins
	}
	return mcpConfigInspection{issues: aggIssues}
}

func inspectJSONMCP(home string, sp ClientSpec, cfgPath string) mcpConfigInspection {
	raw, err := os.ReadFile(cfgPath) //nolint:gosec // user MCP config path
	if err != nil || len(bytes.TrimSpace(raw)) == 0 {
		return mcpConfigInspection{}
	}
	var root map[string]any
	if json.Unmarshal(bytes.TrimPrefix(raw, []byte{0xEF, 0xBB, 0xBF}), &root) != nil {
		return mcpConfigInspection{issues: []string{"Invalid JSON in " + filepath.Base(cfgPath)}}
	}
	sec, _ := root[sp.RootKey].(map[string]any)
	entry, _ := sec["nektar"].(map[string]any)
	if entry == nil {
		entry, _ = sec["nektar-memory"].(map[string]any)
	}
	if entry == nil {
		return mcpConfigInspection{}
	}
	issues := collectJSONEntryIssues(home, sp.ID, cfgPath, entry)
	for _, urlKey := range []string{"url", "serverUrl", "httpUrl"} {
		if u, _ := entry[urlKey].(string); strings.TrimSpace(u) != "" {
			return mcpConfigInspection{docked: true, httpURL: strings.TrimSpace(u), hdrs: extractHeadersMap(entry), issues: issues}
		}
	}
	if cmdStr, ok := entry["command"].(string); ok {
		return mcpConfigInspection{docked: true, cmd: strings.TrimSpace(cmdStr), args: extractStringSlice(entry["args"]), issues: issues}
	}
	if cmdArr := extractStringSlice(entry["command"]); len(cmdArr) > 0 {
		return mcpConfigInspection{docked: true, cmd: cmdArr[0], args: cmdArr[1:], issues: issues}
	}
	return mcpConfigInspection{docked: true, issues: append(issues, "Missing command in MCP config")}
}

func collectJSONEntryIssues(home, clientID, cfgPath string, entry map[string]any) []string {
	var issues []string
	if dis, ok := entry["disabled"].(bool); ok && dis {
		issues = append(issues, "Nektar MCP entry is marked disabled in "+filepath.Base(cfgPath))
	}
	if en, ok := entry["enabled"].(bool); ok && !en {
		issues = append(issues, "Nektar MCP entry has enabled: false in "+filepath.Base(cfgPath))
	}
	if clientID == "cursor" {
		if dis := cursorDisabledProjects(home); len(dis) > 0 {
			issues = append(issues, "Disabled in Cursor project: "+strings.Join(dis, ", "))
		}
	}
	return issues
}

func inspectCodexTOML(cfgPath string) mcpConfigInspection {
	raw, err := os.ReadFile(cfgPath) //nolint:gosec // user codex config.toml
	if err != nil {
		return mcpConfigInspection{}
	}
	text := string(bytes.TrimPrefix(raw, []byte{0xEF, 0xBB, 0xBF}))
	idx := strings.Index(text, "[mcp_servers.nektar]")
	headerLen := len("[mcp_servers.nektar]")
	if idx < 0 {
		idx = strings.Index(text, "[mcpServers.nektar]")
		headerLen = len("[mcpServers.nektar]")
	}
	if idx < 0 {
		return mcpConfigInspection{}
	}
	sec := text[idx+headerLen:]
	if nextHdr := strings.Index(sec, "\n["); nextHdr >= 0 {
		sec = sec[:nextHdr]
	}
	var ins mcpConfigInspection
	ins.docked = true
	if strings.Contains(sec, "enabled = false") {
		ins.issues = append(ins.issues, "mcp_servers.nektar is disabled in ~/.codex/config.toml")
	}
	if m := reTomlCommand.FindStringSubmatch(sec); len(m) >= 2 {
		ins.cmd = unquoteTomlString(m[1])
	}
	if m := reTomlArgs.FindStringSubmatch(sec); len(m) >= 2 {
		for _, part := range strings.Split(m[1], ",") {
			if p := strings.TrimSpace(part); p != "" {
				ins.args = append(ins.args, unquoteTomlString(p))
			}
		}
	}
	return ins
}

func hasHermesNektarPlugin(home string) bool {
	for _, hd := range resolveHermesDirs(home) {
		if fileExists(filepath.Join(hd, "plugins", "nektar", "__init__.py")) ||
			fileExists(filepath.Join(hd, "plugins", "nektar-memory", "__init__.py")) {
			return true
		}
	}
	return false
}

func inspectHermesConfigs(home string, cfgPaths []string) mcpConfigInspection {
	var best mcpConfigInspection
	var issues []string
	for _, p := range cfgPaths {
		for _, childKey := range []string{"nektar:", "nektar-memory:"} {
			cur := inspectSimpleYAMLServer(p, "mcp_servers:", childKey)
			issues = append(issues, cur.issues...)
			if !cur.docked {
				continue
			}
			if cur.cmd != "" && !binaryExists(cur.cmd) {
				issues = appendIssue(issues, fmt.Sprintf("Hermes MCP binary not found in %s: %s", filepath.Base(p), cur.cmd))
			}
			if !best.docked || (best.cmd != "" && !binaryExists(best.cmd) && binaryExists(cur.cmd)) {
				best = cur
			}
		}
	}
	if !best.docked && hasHermesNektarPlugin(home) {
		best.docked = true
	}
	best.issues = issues
	return best
}

func inspectSimpleYAMLServer(cfgPath, parentMarker, childMarker string) mcpConfigInspection {
	raw, err := os.ReadFile(cfgPath) //nolint:gosec // user YAML config path
	if err != nil {
		return mcpConfigInspection{}
	}
	lines := strings.Split(strings.ReplaceAll(string(bytes.TrimPrefix(raw, []byte{0xEF, 0xBB, 0xBF})), "\r\n", "\n"), "\n")
	inParent, inChild, childIndent := false, false, 0
	var ins mcpConfigInspection
	for _, ln := range lines {
		trim := strings.TrimSpace(ln)
		if trim == "" || strings.HasPrefix(trim, "#") {
			continue
		}
		indent := len(ln) - len(strings.TrimLeft(ln, " "))
		if indent == 0 {
			if inChild {
				break
			}
			inParent = trim == parentMarker
			continue
		}
		if !inParent {
			continue
		}
		if !inChild {
			if trim == childMarker {
				inChild, childIndent, ins.docked = true, indent, true
			}
			continue
		}
		if indent <= childIndent {
			break
		}
		applyYAMLServerField(trim, cfgPath, childMarker, &ins)
	}
	return ins
}

func applyYAMLServerField(trim, cfgPath, childMarker string, ins *mcpConfigInspection) {
	switch {
	case strings.HasPrefix(trim, "command:"):
		ins.cmd = unquoteYAMLVal(strings.TrimPrefix(trim, "command:"))
	case strings.HasPrefix(trim, "cmd:") && ins.cmd == "":
		ins.cmd = unquoteYAMLVal(strings.TrimPrefix(trim, "cmd:"))
	case strings.HasPrefix(trim, "url:"):
		ins.httpURL = unquoteYAMLVal(strings.TrimPrefix(trim, "url:"))
	case strings.HasPrefix(trim, "args:"):
		ins.args = parseYAMLInlineList(strings.TrimPrefix(trim, "args:"))
	case strings.HasPrefix(trim, "enabled:"):
		if strings.EqualFold(unquoteYAMLVal(strings.TrimPrefix(trim, "enabled:")), "false") {
			ins.issues = append(ins.issues, childMarker+" disabled in "+filepath.Base(cfgPath))
		}
	}
}

func inspectContinueYAML(cfgPath string) mcpConfigInspection {
	raw, err := os.ReadFile(cfgPath) //nolint:gosec // user Continue YAML path
	if err != nil {
		return mcpConfigInspection{}
	}
	var ins mcpConfigInspection
	for _, ln := range strings.Split(strings.ReplaceAll(string(raw), "\r\n", "\n"), "\n") {
		trim := strings.TrimSpace(ln)
		if after, ok := strings.CutPrefix(trim, "command:"); ok {
			ins.cmd = unquoteYAMLVal(after)
		} else if after, ok := strings.CutPrefix(trim, "args:"); ok {
			ins.args = parseYAMLInlineList(after)
		} else if after, ok := strings.CutPrefix(trim, "- "); ok && ins.cmd != "" && !strings.Contains(after, ":") {
			ins.args = append(ins.args, unquoteYAMLVal(after))
		}
	}
	ins.docked = ins.cmd != ""
	return ins
}

func inspectOpenClawJSON(cfgPath string) mcpConfigInspection {
	raw, err := os.ReadFile(cfgPath) //nolint:gosec // user openclaw.json
	if err != nil {
		return mcpConfigInspection{}
	}
	var root map[string]any
	if json.Unmarshal(bytes.TrimPrefix(raw, []byte{0xEF, 0xBB, 0xBF}), &root) != nil {
		return mcpConfigInspection{issues: []string{"Invalid openclaw.json"}}
	}
	mcpMap, _ := root["mcp"].(map[string]any)
	servers, _ := mcpMap["servers"].(map[string]any)
	entry, _ := servers["nektar"].(map[string]any)
	if entry == nil {
		return mcpConfigInspection{}
	}
	cmd, _ := entry["command"].(string)
	return mcpConfigInspection{docked: true, cmd: strings.TrimSpace(cmd), args: extractStringSlice(entry["args"])}
}

func runStdioMCPProbe(ctx context.Context, cmdPath string, args []string) (toolCount int, toolCallOK bool, latencyMs int64, err error) {
	if !binaryExists(cmdPath) {
		return 0, false, 0, fmt.Errorf("binary not found: %s", cmdPath)
	}
	pCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	start := time.Now()

	cmd := exec.CommandContext(pCtx, cmdPath, args...) //nolint:gosec // exact configured MCP command under test
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return 0, false, 0, err
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return 0, false, 0, err
	}
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Start(); err != nil {
		return 0, false, 0, err
	}
	defer func() {
		_ = stdin.Close()
		if cmd.Process != nil {
			_ = cmd.Process.Kill()
		}
		_ = cmd.Wait()
	}()

	const initMsg = `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2024-11-05","capabilities":{},"clientInfo":{"name":"nektar-connprobe","version":"1.0"}}}` + "\n"
	const listMsg = `{"jsonrpc":"2.0","method":"notifications/initialized"}` + "\n" + `{"jsonrpc":"2.0","id":2,"method":"tools/list","params":{}}` + "\n"

	if _, err := io.WriteString(stdin, initMsg); err != nil {
		return 0, false, 0, err
	}
	sc := bufio.NewScanner(stdout)
	sc.Buffer(make([]byte, 0, 64*1024), 2*1024*1024)

	if err := awaitMCPInitialize(sc, &stderr); err != nil {
		return 0, false, time.Since(start).Milliseconds(), err
	}
	if _, err := io.WriteString(stdin, listMsg); err != nil {
		return 0, false, time.Since(start).Milliseconds(), err
	}
	toolCount, callName, callArgs, err := awaitMCPToolsList(sc)
	if err != nil {
		return 0, false, time.Since(start).Milliseconds(), err
	}
	if callName == "" {
		_ = stdin.Close()
		return toolCount, false, time.Since(start).Milliseconds(), nil
	}
	callOK, callErr := executeMCPReadOnlyToolCall(stdin, sc, callName, callArgs)
	return toolCount, callOK, time.Since(start).Milliseconds(), callErr
}

type mcpProbeRPCMsg struct {
	ID     int `json:"id"`
	Result struct {
		ProtocolVersion string                   `json:"protocolVersion"`
		IsError         bool                     `json:"isError"`
		Tools           []struct{ Name string `json:"name"` } `json:"tools"`
	} `json:"result"`
	Error *struct{ Message string `json:"message"` } `json:"error"`
}

func awaitMCPInitialize(sc *bufio.Scanner, stderr *bytes.Buffer) error {
	for sc.Scan() {
		var m mcpProbeRPCMsg
		if json.Unmarshal(sc.Bytes(), &m) != nil || m.ID != 1 {
			continue
		}
		if m.Error != nil {
			return errors.New(m.Error.Message)
		}
		if m.Result.ProtocolVersion == "" {
			return errors.New("empty protocolVersion")
		}
		return nil
	}
	if msg := strings.TrimSpace(stderr.String()); msg != "" {
		return errors.New(msg)
	}
	return errors.New("no MCP initialize response")
}

func awaitMCPToolsList(sc *bufio.Scanner) (count int, callName, callArgs string, err error) {
	for sc.Scan() {
		var m mcpProbeRPCMsg
		if json.Unmarshal(sc.Bytes(), &m) != nil || m.ID != 2 {
			continue
		}
		if m.Error != nil {
			return 0, "", "", errors.New(m.Error.Message)
		}
		hasCore := false
		for _, tl := range m.Result.Tools {
			switch tl.Name {
			case "spaces":
				hasCore, callName, callArgs = true, "spaces", `{"action":"list"}`
			case "rules":
				hasCore = true
				if callName == "" {
					callName, callArgs = "rules", `{"action":"status"}`
				}
			case "remember", "recall", "adjudicate", "verify", "hygiene":
				hasCore = true
			}
		}
		if !hasCore {
			return 0, "", "", errors.New("MCP server returned 0 Nektar tools")
		}
		return len(m.Result.Tools), callName, callArgs, nil
	}
	return 0, "", "", errors.New("no tools/list response")
}

func executeMCPReadOnlyToolCall(stdin io.WriteCloser, sc *bufio.Scanner, callName, callArgs string) (bool, error) {
	req := fmt.Sprintf(`{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":%q,"arguments":%s}}`+"\n", callName, callArgs)
	_, wErr := io.WriteString(stdin, req)
	_ = stdin.Close()
	if wErr != nil {
		return false, wErr
	}
	for sc.Scan() {
		var cm mcpProbeRPCMsg
		if json.Unmarshal(sc.Bytes(), &cm) != nil || cm.ID != 3 {
			continue
		}
		if cm.Error != nil {
			return false, fmt.Errorf("MCP tool call %s failed: %s", callName, cm.Error.Message)
		}
		if cm.Result.IsError {
			return false, fmt.Errorf("MCP tool call %s returned error from backend", callName)
		}
		return true, nil
	}
	return false, nil
}
