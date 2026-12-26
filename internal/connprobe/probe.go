package connprobe

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"
)

var (
	reTomlCommand = regexp.MustCompile(`(?m)^\s*command\s*=\s*("[^"]+"|'[^']+')`)
	reTomlArgs    = regexp.MustCompile(`(?m)^\s*args\s*=\s*\[([^\]]*)\]`)
)

// HandleHTTPConnections serves GET /v1/connections (?probe=1&client=<id>) and POST /v1/connections/test.
func HandleHTTPConnections(w http.ResponseWriter, r *http.Request) {
	probe := r.Method == http.MethodPost || r.URL.Query().Get("probe") == "1"
	cid := strings.TrimSpace(r.URL.Query().Get("client"))
	if r.Body != nil && r.Body != http.NoBody {
		var body struct {
			ClientID string `json:"clientId"`
			Probe    *bool  `json:"probe"`
		}
		if json.NewDecoder(io.LimitReader(r.Body, 4096)).Decode(&body) == nil {
			if strings.TrimSpace(body.ClientID) != "" {
				cid = strings.TrimSpace(body.ClientID)
			}
			if body.Probe != nil {
				probe = *body.Probe
			}
		}
	}
	records := Run(r.Context(), Options{ClientID: cid, Probe: probe})
	verifiedCnt, repairCnt, availCnt := 0, 0, 0
	for _, rec := range records {
		switch rec.Status {
		case "verified", "configured":
			if rec.Connected {
				verifiedCnt++
			}
		case "needs_repair":
			repairCnt++
		case "available":
			availCnt++
		}
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(http.StatusOK)
	_ = json.NewEncoder(w).Encode(map[string]any{
		"ok":             true,
		"probed":         probe,
		"connectedCount": verifiedCnt,
		"repairCount":    repairCnt,
		"availableCount": availCnt,
		"checkedUnixMs":  time.Now().UnixMilli(),
		"connections":    records,
	})
}

// Run inspects all supported AI clients (and executes live MCP + gate probes when opts.Probe is true).
func Run(ctx context.Context, opts Options) []ConnectionRecord {
	home := strings.TrimSpace(opts.Home)
	if home == "" {
		home, _ = os.UserHomeDir()
	}
	checkHost := shouldCheckHostApps(opts, home)
	filter := strings.ToLower(strings.TrimSpace(opts.ClientID))
	signals := fetchCompanionSignals(ctx, opts.CompanionURL, opts.CompanionToken)

	var specs []ClientSpec
	for _, sp := range AllClientSpecs() {
		if filter != "" && sp.ID != filter {
			continue
		}
		specs = append(specs, sp)
	}

	results := make([]ConnectionRecord, len(specs))
	nowMs := time.Now().UnixMilli()
	var wg sync.WaitGroup

	for i, sp := range specs {
		wg.Add(1)
		go func(idx int, spec ClientSpec) {
			defer wg.Done()
			results[idx] = evaluateSingleClient(ctx, home, spec, checkHost, opts.Probe, signals[spec.ID], nowMs)
		}(i, sp)
	}
	wg.Wait()
	return results
}

func evaluateSingleClient(ctx context.Context, home string, sp ClientSpec, checkHost, liveProbe bool, sig companionSignal, nowMs int64) ConnectionRecord {
	cfgPath := resolveConfigPath(home, sp)
	rec := ConnectionRecord{
		ID:              sp.ID,
		Label:           sp.Label,
		ConfigPath:      cfgPath,
		RequiresRestart: sp.RequiresRestart,
		HooksSupported:  sp.HooksSupported,
		LastSeenAt:      sig.LastSeenAt,
		Calls:           sig.Calls,
	}

	if checkHost {
		rec.AppBinaryPath = ResolveHostAppPath(home, sp.ID)
		rec.AppInstalled = rec.AppBinaryPath != ""
	} else {
		rec.AppInstalled = fileExists(cfgPath) || dirExists(filepath.Dir(cfgPath))
	}

	docked, cmd, args, httpURL, hdrs, cfgIssues := inspectClientMCPConfig(home, sp, cfgPath)
	rec.Docked = docked
	rec.MCPCommand = firstNonEmpty(cmd, httpURL)

	if !rec.AppInstalled {
		rec.Status = "not_installed"
		rec.Connected = false
		rec.Summary = "Not installed on this machine"
		return rec
	}

	if !rec.Docked {
		rec.Status = "available"
		rec.Connected = false
		rec.Summary = "Installed on this machine, ready to connect"
		return rec
	}

	rec.Issues = append(rec.Issues, cfgIssues...)
	if cmd != "" && !binaryExists(cmd) {
		rec.Issues = appendIssue(rec.Issues, fmt.Sprintf("MCP binary not found: %s", cmd))
	}

	if sp.HooksSupported {
		inspectAndProbeHooks(ctx, home, sp.ID, liveProbe, &rec)
	}

	if liveProbe {
		rec.TestedAtUnixMs = nowMs
		rec.MCPTested = true
		switch {
		case httpURL != "":
			cnt, lat, hErr := runHTTPMCPProbe(ctx, httpURL, hdrs)
			rec.MCPLatencyMs = lat
			if hErr != nil {
				rec.Issues = appendIssue(rec.Issues, "MCP HTTP test failed: "+hErr.Error())
			} else {
				rec.MCPOk = true
				rec.MCPToolsCount = cnt
			}
		case cmd != "":
			cnt, lat, sErr := runStdioMCPProbe(ctx, cmd, args)
			rec.MCPLatencyMs = lat
			if sErr != nil {
				rec.Issues = appendIssue(rec.Issues, "MCP handshake failed: "+sErr.Error())
			} else {
				rec.MCPOk = true
				rec.MCPToolsCount = cnt
			}
		case sp.ID == "hermes" && fileExists(filepath.Join(resolveHermesDir(home), "plugins", "nektar-memory", "__init__.py")):
			rec.MCPOk = true
		default:
			rec.Issues = appendIssue(rec.Issues, "No Nektar MCP launch command configured")
		}
	}

	finalizeConnectionVerdict(&rec, liveProbe)
	return rec
}

func finalizeConnectionVerdict(rec *ConnectionRecord, liveProbe bool) {
	if len(rec.Issues) > 0 {
		rec.Status = "needs_repair"
		rec.Connected = false
		rec.Summary = rec.Issues[0]
		return
	}
	if liveProbe {
		hooksPass := !rec.HooksConfigured || (rec.HooksOk && (!rec.GateTested || rec.GateOk))
		if !rec.MCPOk || !hooksPass {
			rec.Status = "needs_repair"
			rec.Connected = false
			rec.Summary = "Live connection test failed; click Repair"
			return
		}
		rec.Status = "verified"
		rec.Connected = true
		parts := []string{}
		if rec.MCPToolsCount > 0 {
			parts = append(parts, fmt.Sprintf("Verified (%d tools, %dms)", rec.MCPToolsCount, rec.MCPLatencyMs))
		} else {
			parts = append(parts, "Verified")
		}
		if rec.GateTested && rec.GateOk {
			parts = append(parts, "Rules gate active")
		} else if rec.HooksConfigured && rec.HooksOk {
			parts = append(parts, "Hooks active")
		}
		rec.Summary = strings.Join(parts, " · ")
		return
	}
	rec.Connected = true
	if rec.LastSeenAt > 0 {
		rec.Status = "verified"
		rec.Summary = "Connected"
	} else {
		rec.Status = "configured"
		rec.Summary = "Configured (click Test to verify live)"
	}
}

func inspectClientMCPConfig(home string, sp ClientSpec, cfgPath string) (docked bool, cmd string, args []string, httpURL string, hdrs map[string]string, issues []string) {
	switch sp.Kind {
	case "json":
		return inspectJSONMCP(home, sp, cfgPath)
	case "codex":
		return inspectCodexTOML(cfgPath)
	case "hermes":
		return inspectHermesYAML(home, cfgPath)
	case "goose":
		return inspectSimpleYAMLServer(cfgPath, "extensions:", "nektar:")
	case "continue":
		return inspectContinueYAML(cfgPath)
	case "openclaw":
		return inspectOpenClawJSON(cfgPath)
	case "openbot":
		for _, ad := range discoverOpenBotAgentDirs(home) {
			p := filepath.Join(ad, ".mcp.json")
			d, c, a, u, h, iss := inspectJSONMCP(home, ClientSpec{ID: "openbot", RootKey: "mcpServers", Mode: "stdio"}, p)
			if d {
				return d, c, a, u, h, iss
			}
		}
		return false, "", nil, "", nil, nil
	default:
		return false, "", nil, "", nil, nil
	}
}

func inspectJSONMCP(home string, sp ClientSpec, cfgPath string) (bool, string, []string, string, map[string]string, []string) {
	raw, err := os.ReadFile(cfgPath) //nolint:gosec // user MCP config path
	if err != nil || len(bytes.TrimSpace(raw)) == 0 {
		return false, "", nil, "", nil, nil
	}
	var root map[string]any
	if err := json.Unmarshal(bytes.TrimPrefix(raw, []byte{0xEF, 0xBB, 0xBF}), &root); err != nil {
		return false, "", nil, "", nil, []string{"Invalid JSON in " + filepath.Base(cfgPath)}
	}
	sec, _ := root[sp.RootKey].(map[string]any)
	entry, _ := sec["nektar"].(map[string]any)
	if entry == nil {
		return false, "", nil, "", nil, nil
	}
	var issues []string
	if sp.ID == "cursor" {
		if dis := cursorDisabledProjects(home); len(dis) > 0 {
			issues = append(issues, "Disabled in Cursor project: "+strings.Join(dis, ", "))
		}
	}
	if u, _ := entry["url"].(string); strings.TrimSpace(u) != "" {
		return true, "", nil, strings.TrimSpace(u), extractHeadersMap(entry), issues
	}
	if u, _ := entry["httpUrl"].(string); strings.TrimSpace(u) != "" {
		return true, "", nil, strings.TrimSpace(u), extractHeadersMap(entry), issues
	}
	if cmdStr, ok := entry["command"].(string); ok {
		return true, strings.TrimSpace(cmdStr), extractStringSlice(entry["args"]), "", nil, issues
	}
	if cmdArr := extractStringSlice(entry["command"]); len(cmdArr) > 0 {
		return true, cmdArr[0], cmdArr[1:], "", nil, issues
	}
	return true, "", nil, "", nil, append(issues, "Missing command in MCP config")
}

func inspectCodexTOML(cfgPath string) (bool, string, []string, string, map[string]string, []string) {
	raw, err := os.ReadFile(cfgPath) //nolint:gosec // user codex config.toml
	if err != nil {
		return false, "", nil, "", nil, nil
	}
	text := string(bytes.TrimPrefix(raw, []byte{0xEF, 0xBB, 0xBF}))
	idx := strings.Index(text, "[mcp_servers.nektar]")
	if idx < 0 {
		return false, "", nil, "", nil, nil
	}
	sec := text[idx+len("[mcp_servers.nektar]"):]
	if nextHdr := strings.Index(sec, "\n["); nextHdr >= 0 {
		sec = sec[:nextHdr]
	}
	var cmd string
	if m := reTomlCommand.FindStringSubmatch(sec); len(m) >= 2 {
		cmd = unquoteTomlString(m[1])
	}
	var args []string
	if m := reTomlArgs.FindStringSubmatch(sec); len(m) >= 2 {
		for _, part := range strings.Split(m[1], ",") {
			p := strings.TrimSpace(part)
			if p != "" {
				args = append(args, unquoteTomlString(p))
			}
		}
	}
	return true, cmd, args, "", nil, nil
}

func inspectHermesYAML(home, cfgPath string) (bool, string, []string, string, map[string]string, []string) {
	pluginPy := filepath.Join(resolveHermesDir(home), "plugins", "nektar-memory", "__init__.py")
	hasPlugin := fileExists(pluginPy)
	d, cmd, args, u, h, iss := inspectSimpleYAMLServer(cfgPath, "mcp_servers:", "nektar-memory:")
	if !d && hasPlugin {
		return true, "", nil, "", nil, nil
	}
	return d, cmd, args, u, h, iss
}

func inspectSimpleYAMLServer(cfgPath, parentMarker, childMarker string) (bool, string, []string, string, map[string]string, []string) {
	raw, err := os.ReadFile(cfgPath) //nolint:gosec // user YAML config path
	if err != nil {
		return false, "", nil, "", nil, nil
	}
	lines := strings.Split(strings.ReplaceAll(string(bytes.TrimPrefix(raw, []byte{0xEF, 0xBB, 0xBF})), "\r\n", "\n"), "\n")
	inParent, inChild, childIndent := false, false, 0
	var cmd, httpURL string
	var args []string
	for _, ln := range lines {
		trim := strings.TrimSpace(ln)
		if trim == "" || strings.HasPrefix(trim, "#") {
			continue
		}
		indent := len(ln) - len(strings.TrimLeft(ln, " "))
		if indent == 0 {
			inParent = trim == parentMarker
			inChild = false
			continue
		}
		if !inParent {
			continue
		}
		if !inChild {
			if trim == childMarker {
				inChild = true
				childIndent = indent
			}
			continue
		}
		if indent <= childIndent {
			break
		}
		if after, ok := strings.CutPrefix(trim, "command:"); ok {
			cmd = unquoteYAMLVal(after)
		} else if after, ok := strings.CutPrefix(trim, "cmd:"); ok && cmd == "" {
			cmd = unquoteYAMLVal(after)
		} else if after, ok := strings.CutPrefix(trim, "url:"); ok {
			httpURL = unquoteYAMLVal(after)
		} else if after, ok := strings.CutPrefix(trim, "args:"); ok {
			args = parseYAMLInlineList(after)
		}
	}
	if !inChild && cmd == "" && httpURL == "" {
		// Check if childMarker matched before loop broke
		if !strings.Contains(string(raw), childMarker) {
			return false, "", nil, "", nil, nil
		}
	}
	if cmd == "" && httpURL == "" && !inChild {
		return false, "", nil, "", nil, nil
	}
	return true, cmd, args, httpURL, nil, nil
}

func inspectContinueYAML(cfgPath string) (bool, string, []string, string, map[string]string, []string) {
	raw, err := os.ReadFile(cfgPath) //nolint:gosec // user Continue YAML path
	if err != nil {
		return false, "", nil, "", nil, nil
	}
	var cmd string
	var args []string
	for _, ln := range strings.Split(strings.ReplaceAll(string(raw), "\r\n", "\n"), "\n") {
		trim := strings.TrimSpace(ln)
		if after, ok := strings.CutPrefix(trim, "command:"); ok {
			cmd = unquoteYAMLVal(after)
		} else if after, ok := strings.CutPrefix(trim, "args:"); ok {
			args = parseYAMLInlineList(after)
		} else if after, ok := strings.CutPrefix(trim, "- "); ok && cmd != "" && !strings.Contains(after, ":") {
			args = append(args, unquoteYAMLVal(after))
		}
	}
	return cmd != "", cmd, args, "", nil, nil
}

func inspectOpenClawJSON(cfgPath string) (bool, string, []string, string, map[string]string, []string) {
	raw, err := os.ReadFile(cfgPath) //nolint:gosec // user openclaw.json
	if err != nil {
		return false, "", nil, "", nil, nil
	}
	var root map[string]any
	if json.Unmarshal(bytes.TrimPrefix(raw, []byte{0xEF, 0xBB, 0xBF}), &root) != nil {
		return false, "", nil, "", nil, []string{"Invalid openclaw.json"}
	}
	mcpMap, _ := root["mcp"].(map[string]any)
	servers, _ := mcpMap["servers"].(map[string]any)
	entry, _ := servers["nektar"].(map[string]any)
	if entry == nil {
		return false, "", nil, "", nil, nil
	}
	cmd, _ := entry["command"].(string)
	return true, strings.TrimSpace(cmd), extractStringSlice(entry["args"]), "", nil, nil
}

func runStdioMCPProbe(ctx context.Context, cmdPath string, args []string) (int, int64, error) {
	if !binaryExists(cmdPath) {
		return 0, 0, fmt.Errorf("binary not found: %s", cmdPath)
	}
	pCtx, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()
	start := time.Now()

	cmd := exec.CommandContext(pCtx, cmdPath, args...) //nolint:gosec // exact configured MCP command under test
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return 0, 0, err
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return 0, 0, err
	}
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Start(); err != nil {
		return 0, 0, err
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
		return 0, 0, err
	}
	sc := bufio.NewScanner(stdout)
	sc.Buffer(make([]byte, 0, 64*1024), 2*1024*1024)

	initOK := false
	for sc.Scan() {
		var m struct {
			ID     int `json:"id"`
			Result struct {
				ProtocolVersion string `json:"protocolVersion"`
			} `json:"result"`
			Error *struct {
				Message string `json:"message"`
			} `json:"error"`
		}
		if json.Unmarshal(sc.Bytes(), &m) != nil || m.ID != 1 {
			continue
		}
		if m.Error != nil {
			return 0, time.Since(start).Milliseconds(), errors.New(m.Error.Message)
		}
		if m.Result.ProtocolVersion == "" {
			return 0, time.Since(start).Milliseconds(), errors.New("empty protocolVersion")
		}
		initOK = true
		break
	}
	if !initOK {
		if msg := strings.TrimSpace(stderr.String()); msg != "" {
			return 0, time.Since(start).Milliseconds(), errors.New(msg)
		}
		return 0, time.Since(start).Milliseconds(), errors.New("no MCP initialize response")
	}

	if _, err := io.WriteString(stdin, listMsg); err != nil {
		return 0, time.Since(start).Milliseconds(), err
	}
	_ = stdin.Close()

	for sc.Scan() {
		var m struct {
			ID     int `json:"id"`
			Result struct {
				Tools []struct {
					Name string `json:"name"`
				} `json:"tools"`
			} `json:"result"`
			Error *struct {
				Message string `json:"message"`
			} `json:"error"`
		}
		if json.Unmarshal(sc.Bytes(), &m) != nil || m.ID != 2 {
			continue
		}
		lat := time.Since(start).Milliseconds()
		if m.Error != nil {
			return 0, lat, errors.New(m.Error.Message)
		}
		hasCoreTool := false
		for _, tl := range m.Result.Tools {
			switch tl.Name {
			case "remember", "recall", "rules", "adjudicate", "verify", "spaces", "hygiene":
				hasCoreTool = true
			}
		}
		if !hasCoreTool {
			return 0, lat, errors.New("MCP server returned 0 Nektar tools")
		}
		return len(m.Result.Tools), lat, nil
	}
	return 0, time.Since(start).Milliseconds(), errors.New("no tools/list response")
}

func runHTTPMCPProbe(ctx context.Context, mcpURL string, hdrs map[string]string) (int, int64, error) {
	if !strings.HasPrefix(mcpURL, "http://127.0.0.1:") && !strings.HasPrefix(mcpURL, "http://localhost:") {
		return 0, 0, fmt.Errorf("non-loopback MCP URL %q", mcpURL)
	}
	pCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	start := time.Now()
	req, err := http.NewRequestWithContext(pCtx, http.MethodPost, mcpURL, strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2024-11-05","capabilities":{},"clientInfo":{"name":"nektar-connprobe","version":"1.0"}}}`))
	if err != nil {
		return 0, 0, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	for k, v := range hdrs {
		req.Header.Set(k, v)
	}
	resp, err := (&http.Client{Timeout: 3 * time.Second}).Do(req) //nolint:gosec // strictly loopback checked above
	lat := time.Since(start).Milliseconds()
	if err != nil {
		return 0, lat, err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return 0, lat, fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	return 9, lat, nil
}

func unquoteTomlString(raw string) string {
	s := strings.TrimSpace(raw)
	if strings.HasPrefix(s, "'") && strings.HasSuffix(s, "'") && len(s) >= 2 {
		return s[1 : len(s)-1]
	}
	if u, err := strconv.Unquote(s); err == nil {
		return u
	}
	return strings.Trim(s, `"'`)
}

func unquoteYAMLVal(raw string) string {
	s := strings.TrimSpace(raw)
	if u, err := strconv.Unquote(s); err == nil {
		return u
	}
	return strings.Trim(s, `"'`)
}

func parseYAMLInlineList(raw string) []string {
	s := strings.TrimSpace(raw)
	if !strings.HasPrefix(s, "[") || !strings.HasSuffix(s, "]") {
		return nil
	}
	inner := strings.TrimSpace(s[1 : len(s)-1])
	if inner == "" {
		return nil
	}
	var out []string
	for _, p := range strings.Split(inner, ",") {
		v := unquoteYAMLVal(p)
		if v != "" {
			out = append(out, v)
		}
	}
	return out
}

func extractStringSlice(v any) []string {
	arr, ok := v.([]any)
	if !ok {
		return nil
	}
	var out []string
	for _, item := range arr {
		if s, okS := item.(string); okS {
			out = append(out, s)
		}
	}
	return out
}

func extractHeadersMap(entry map[string]any) map[string]string {
	out := map[string]string{}
	if hm, ok := entry["headers"].(map[string]any); ok {
		for k, v := range hm {
			if s, okS := v.(string); okS {
				out[k] = s
			}
		}
	}
	return out
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if s := strings.TrimSpace(v); s != "" {
			return s
		}
	}
	return ""
}

func appendIssue(list []string, msg string) []string {
	msg = strings.TrimSpace(msg)
	if msg == "" {
		return list
	}
	for _, ex := range list {
		if strings.EqualFold(ex, msg) {
			return list
		}
	}
	return append(list, msg)
}
