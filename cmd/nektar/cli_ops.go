package main

import (
	"bytes"
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/lightwebinc/bcommon/sanitize"
	"github.com/lightwebinc/bcommon/termsafe"

	"github.com/kryptokrates/nektar-core/buildinfo"
	"github.com/kryptokrates/nektar-core/core"
	"github.com/kryptokrates/nektar/internal/server"
)

func callLiveAPI(info *server.DaemonInfo, method, path string, body any) (any, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	return callLiveAPIWithContext(ctx, info, method, path, body)
}

func resolveLiveOperatorToken(info *server.DaemonInfo) string {
	if info == nil {
		return ""
	}
	tok := info.AuthToken
	if tok == "" {
		tok = info.Token
	}
	if opTok := strings.TrimSpace(os.Getenv("NEKTAR_OPERATOR_TOKEN")); opTok != "" {
		tok = opTok
	} else if rawOp, rErr := os.ReadFile(filepath.Join(filepath.Clean(info.DataDir), "operator-token")); rErr == nil { //nolint:gosec // G703: fixed operator-token file under local daemon dataDir
		if s := strings.TrimSpace(string(rawOp)); s != "" {
			tok = s
		}
	}
	return tok
}

func callLiveAPIWithContext(ctx context.Context, info *server.DaemonInfo, method, path string, body any) (any, error) {
	if info == nil || !core.IsLoopbackEndpointURL(info.URL) {
		return nil, fmt.Errorf("refusing non-loopback daemon URL in daemon.json")
	}
	if _, hasDeadline := ctx.Deadline(); !hasDeadline {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, 20*time.Second)
		defer cancel()
	}
	var rdr io.Reader
	if body != nil {
		b, _ := json.Marshal(body)
		rdr = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, strings.TrimRight(info.URL, "/")+path, rdr)
	if err != nil {
		return nil, err
	}
	req.Header.Set("X-Nektar-Client-Version", buildinfo.CleanVersion())
	req.Header.Set("X-Nektar-Protocol-Version", fmt.Sprintf("%d", buildinfo.APIProtocolVersion))
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if tok := resolveLiveOperatorToken(info); tok != "" {
		req.Header.Set("Authorization", "Bearer "+tok)
	}
	resp, err := (&http.Client{}).Do(req) //nolint:gosec // info.URL is verified loopback by core.IsLoopbackEndpointURL above
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if resp.StatusCode >= 300 {
		skewHint := ""
		if info.Version != "" && info.Version != buildinfo.CleanVersion() {
			skewHint = fmt.Sprintf(" (running daemon is v%s while CLI is v%s — run `nektar down && nektar up`)", info.Version, buildinfo.CleanVersion())
		}
		var errBody struct {
			Error string `json:"error"`
		}
		if json.Unmarshal(raw, &errBody) == nil && strings.TrimSpace(errBody.Error) != "" {
			return nil, fmt.Errorf("%s%s", strings.TrimSpace(errBody.Error), skewHint)
		}
		return nil, fmt.Errorf("daemon HTTP %d%s: %s", resp.StatusCode, skewHint, strings.TrimSpace(string(raw)))
	}
	var out any
	_ = json.Unmarshal(raw, &out)
	return out, nil
}

func defaultToolTimeout(tool string) time.Duration {
	switch tool {
	case "anchor", "peers", "handle", "groundedAnswer":
		return 60 * time.Second
	default:
		return 20 * time.Second
	}
}

func callLiveToolWithTimeout(info *server.DaemonInfo, tool string, args any, timeout time.Duration) (any, error) {
	if timeout <= 0 {
		timeout = defaultToolTimeout(tool)
	}
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	return callLiveAPIWithContext(ctx, info, http.MethodPost, "/v1/tools/"+tool, args)
}

func callLiveTool(info *server.DaemonInfo, tool string, args any) (any, error) {
	return callLiveToolWithTimeout(info, tool, args, defaultToolTimeout(tool))
}

func autoFixStoppedDaemon(dataDir, netName string, quiet bool) {
	if _, alive := detectDaemon(dataDir, netName); alive {
		return
	}
	effNet := strings.TrimSpace(netName)
	if effNet == "" {
		effNet = envOr("NEKTAR_NETWORK", "main")
	}
	if !quiet {
		fmt.Fprintf(os.Stderr, "• doctor --fix: daemon not running — starting nektar (%s)…\n", effNet)
	}
	if _, sErr := ensureBackgroundDaemon(context.Background(), backgroundDaemonOpts{
		Network: effNet,
		DataDir: dataDir,
		Quiet:   quiet,
	}); sErr != nil && !quiet {
		fmt.Fprintf(os.Stderr, "• doctor --fix: could not auto-start daemon: %v\n", sErr)
	}
}

func cmdDoctor(args []string) error {
	fs := flag.NewFlagSet("doctor", flag.ContinueOnError)
	dataDir := fs.String("data-dir", "", "Data directory override")
	netName := fs.String("network", "", "Network override (testnet|main|memory)")
	mainnetFlag := fs.Bool("mainnet", false, "Run strict Mainnet pre-flight checks (ACLs, disk, backups, SpendGuard, SPV, ARC)")
	hubFlag := fs.Bool("hub", false, "Include public LightBSV Overlay Hub pre-flight checks (TLS origin, GASP lag, disk)")
	strictFlag := fs.Bool("strict", false, "Fail with exit code 1 on any WARN (amber) in addition to FAIL (red)")
	pruneLegacyFlag := fs.Bool("prune-legacy", false, "Safely back up wallet.sqlite, drop orphaned legacy GORM bsv_* tables, and run VACUUM")
	fixFlag := fs.Bool("fix", false, "Automatically repair common local issues (restart stopped daemon, clear stale daemon metadata) before diagnosing")
	asJSON := fs.Bool("json", false, "Machine-readable JSON output")
	if err := fs.Parse(args); err != nil {
		return err
	}

	if *mainnetFlag && strings.TrimSpace(*netName) == "" {
		*netName = "main"
	}
	toolIn := server.DoctorToolInput{
		Mainnet:     *mainnetFlag,
		Hub:         *hubFlag,
		Strict:      *strictFlag,
		PruneLegacy: *pruneLegacyFlag,
	}
	checkDoctorExit := func(raw any) error {
		m, ok := raw.(map[string]any)
		if !ok {
			return nil
		}
		verdict, _ := m["verdict"].(string)
		if verdict == "red" {
			return fmt.Errorf("doctor pre-flight FAIL (verdict=red)")
		}
		if *strictFlag && verdict != "green" {
			return fmt.Errorf("doctor strict pre-flight WARN (verdict=%s)", verdict)
		}
		return nil
	}

	if *fixFlag {
		autoFixStoppedDaemon(*dataDir, *netName, *asJSON)
	}

	if info, ok := detectDaemon(*dataDir, *netName); ok && info != nil {
		out, err := callLiveAPI(info, http.MethodPost, "/v1/doctor", toolIn)
		if err != nil {
			return fmt.Errorf("live daemon doctor check failed (%s): %w", info.URL, err)
		}
		mergeDoctorAgentCheck(out, info.Network)
		redacted := *info
		redacted.AuthToken = ""
		redacted.Token = ""
		if *asJSON {
			_ = printJSON(map[string]any{"daemon": &redacted, "diagnosis": out})
		} else {
			printDoctorHuman(&redacted, out)
		}
		return checkDoctorExit(out)
	}
	effectiveNet := strings.TrimSpace(*netName)
	if effectiveNet == "" {
		effectiveNet = envOr("NEKTAR_NETWORK", "main")
	}
	dir := strings.TrimSpace(*dataDir)
	if dir == "" {
		dir = defaultDataDirForNetwork(effectiveNet)
	}
	dbPath := filepath.Join(dir, "nektar.sqlite")
	if effectiveNet != "memory" {
		if _, err := os.Stat(dbPath); os.IsNotExist(err) {
			v := "amber"
			tl := "WARN"
			if *mainnetFlag {
				v = "red"
				tl = "FAIL"
			}
			uninit := map[string]any{
				"ok":           false,
				"verdict":      v,
				"trafficLight": tl,
				"running":      false,
				"network":      effectiveNet,
				"dataDir":      dir,
				"checks":       []map[string]string{{"name": "daemon", "status": v, "detail": fmt.Sprintf("no running daemon and no database yet at %s", dir)}},
				"nextSteps":    []string{"Start your node with `nektar up`"},
			}
			if *asJSON {
				_ = printJSON(uninit)
			} else {
				printDoctorHuman(nil, uninit)
			}
			return checkDoctorExit(uninit)
		}
	}
	ctx := context.Background()
	rt, err := openRuntime(ctx, *netName, *dataDir, DefaultLocalPort)
	if err != nil {
		return err
	}
	defer rt.closeFn()
	tb := server.NewToolbox(rt.mem, rt.disc, nil, "operator")
	diag, err := tb.ExecDoctorWithInput(ctx, toolIn)
	if err != nil {
		return err
	}
	mergeDoctorAgentCheck(diag, effectiveNet)
	if *asJSON {
		_ = printJSON(diag)
	} else {
		printDoctorHuman(nil, diag)
	}
	return checkDoctorExit(diag)
}

func doctorStatusLabel(st string) string {
	switch strings.ToLower(strings.TrimSpace(st)) {
	case "green":
		return "PASS"
	case "amber":
		return "WARN"
	case "red":
		return "FAIL"
	default:
		return strings.ToUpper(st)
	}
}

func printDoctorHuman(daemon *server.DaemonInfo, raw any) {
	m, ok := raw.(map[string]any)
	if !ok {
		_ = printJSON(raw)
		return
	}
	verdict, _ := m["verdict"].(string)
	if verdict == "" {
		verdict = "unknown"
	}
	tl := doctorStatusLabel(verdict)
	netName, _ := m["network"].(string)
	var b strings.Builder
	if daemon != nil {
		fmt.Fprintf(&b, "nektar doctor [%s/%s] · daemon UP at %s (%s · pid %d)\n", tl, strings.ToUpper(verdict), daemon.URL, daemon.Network, daemon.PID)
	} else {
		fmt.Fprintf(&b, "nektar doctor [%s/%s] · daemon STOPPED (offline check · %s)\n", tl, strings.ToUpper(verdict), netName)
	}

	var nextList []string
	if steps, ok := m["nextSteps"].([]any); ok {
		for _, s := range steps {
			if txt := strings.TrimSpace(fmt.Sprint(s)); txt != "" {
				nextList = append(nextList, txt)
			}
		}
	} else if steps, ok := m["nextSteps"].([]string); ok {
		for _, s := range steps {
			if txt := strings.TrimSpace(s); txt != "" {
				nextList = append(nextList, txt)
			}
		}
	}
	for i, step := range nextList {
		fmt.Fprintf(&b, "  Action %d: %s\n", i+1, step)
	}

	type docRow struct{ st, name, detail string }
	var urgentRows, passRows []docRow
	strField := func(v any) string {
		if v == nil {
			return ""
		}
		if s, ok := v.(string); ok {
			return s
		}
		return fmt.Sprint(v)
	}
	pushRow := func(rawStatus, name, detail string) {
		if strings.TrimSpace(name) == "" && strings.TrimSpace(detail) == "" {
			return
		}
		if strings.TrimSpace(rawStatus) == "" {
			rawStatus = "amber"
		}
		st := doctorStatusLabel(rawStatus)
		r := docRow{st: st, name: name, detail: detail}
		if st == "PASS" {
			passRows = append(passRows, r)
		} else {
			urgentRows = append(urgentRows, r)
		}
	}
	if checks, ok := m["checks"].([]any); ok {
		for _, c := range checks {
			switch cm := c.(type) {
			case map[string]any:
				pushRow(strField(cm["status"]), strField(cm["name"]), strField(cm["detail"]))
			case map[string]string:
				pushRow(cm["status"], cm["name"], cm["detail"])
			}
		}
	} else if checks, ok := m["checks"].([]server.DoctorCheck); ok {
		for _, c := range checks {
			pushRow(c.Status, c.Name, c.Detail)
		}
	} else if checks, ok := m["checks"].([]map[string]string); ok {
		for _, c := range checks {
			pushRow(c["status"], c["name"], c["detail"])
		}
	}
	for _, r := range urgentRows {
		fmt.Fprintf(&b, "  [%-4s] %-22s %s\n", r.st, r.name, r.detail)
	}
	for _, r := range passRows {
		fmt.Fprintf(&b, "  [%-4s] %-22s %s\n", r.st, r.name, r.detail)
	}
	if verdict != "green" {
		b.WriteString("\nMost problems are one of these 3:\n")
		b.WriteString("  1. Agent not restarted after setup -> restart it once (see \"agents\" above)\n")
		b.WriteString("  2. Engine not running -> `nektar up` (or `nektar doctor --fix`)\n")
		b.WriteString("  3. Wrong network -> mainnet and testnet are separate (`nektar status` shows which is running)\n")
	}
	fmt.Print(formatConsoleText(b.String()))
}

func cmdPeers(args []string) error {
	if len(args) > 0 && (args[0] == "join" || args[0] == "leave") {
		return cmdPeersJoinLeave(args[0], args[1:])
	}

	fs := flag.NewFlagSet("hub list", flag.ContinueOnError)
	dataDir := fs.String("data-dir", "", "Data directory override")
	asJSON := fs.Bool("json", false, "Machine-readable JSON output")
	getNet := registerNetworkFlags(fs, "")
	if _, err := parseMemoryArgs(fs, args); err != nil {
		return err
	}
	effNet := resolveEffectiveNetworkForDir(getNet(), *dataDir)
	var raw any
	if info, ok := detectDaemon(*dataDir, effNet); ok && info != nil {
		out, err := callLiveAPI(info, http.MethodGet, "/v1/hubs", nil)
		if err != nil {
			return err
		}
		raw = out
	}
	if raw == nil {
		ctx := context.Background()
		rt, err := openRuntime(ctx, effNet, *dataDir, DefaultLocalPort)
		if err != nil {
			return err
		}
		defer rt.closeFn()
		tb := server.NewToolbox(rt.mem, rt.disc, nil, "operator")
		raw = tb.ExecPeers(ctx, true)
	}
	if *asJSON {
		return printJSON(raw)
	}
	printPeersHuman(raw)
	return nil
}

func cmdPeersJoinLeave(sub string, args []string) error {
	fs := flag.NewFlagSet("hub "+sub, flag.ContinueOnError)
	dataDir := fs.String("data-dir", "", "Data directory override")
	asJSON := fs.Bool("json", false, "Machine-readable JSON output")
	getNet := registerNetworkFlags(fs, "")
	pos, err := parseMemoryArgs(fs, args)
	if err != nil {
		return err
	}
	if len(pos) == 0 {
		return fmt.Errorf("usage: nektar hub %s <domain-or-hub-url>", sub)
	}
	target := strings.TrimSpace(pos[0])
	effNet := resolveEffectiveNetworkForDir(getNet(), *dataDir)
	if info, ok := detectDaemon(*dataDir, effNet); ok && info != nil {
		return execLivePeersJoinLeave(info, sub, target, *asJSON)
	}
	ctx := context.Background()
	rt, err := openRuntime(ctx, effNet, *dataDir, DefaultLocalPort)
	if err != nil {
		return err
	}
	defer rt.closeFn()
	tb := server.NewToolbox(rt.mem, rt.disc, nil, "operator")
	in := server.PeersToolInput{Refresh: true}
	if sub == "join" {
		in.JoinHub = target
	} else {
		in.LeaveHub = target
	}
	out, err := tb.ExecPeersWithInput(ctx, in)
	if err != nil {
		return err
	}
	if *asJSON {
		return printJSON(out)
	}
	fmt.Printf("✓ Updated Hub list (%s %s)\n", sub, target)
	return nil
}

func execLivePeersJoinLeave(info *server.DaemonInfo, sub, target string, asJSON bool) error {
	method := http.MethodPost
	if sub != "join" {
		method = http.MethodDelete
	}
	out, err := callLiveAPI(info, method, "/v1/hubs", map[string]any{"url": target, "host": target})
	if err != nil {
		return err
	}
	if asJSON {
		return printJSON(out)
	}
	if sub == "join" {
		if m, ok := out.(map[string]any); ok {
			fmt.Printf("✓ Joined LightBSV Hub: %v\n", m["joinedHub"])
		}
		return nil
	}
	fmt.Printf("✓ Disconnected Hub: %s\n", target)
	return nil
}

type peerHubView struct {
	URL       string   `json:"url"`
	Name      string   `json:"name"`
	Source    string   `json:"source"`
	Connected bool     `json:"connected"`
	Reachable bool     `json:"reachable"`
	LatencyMs int64    `json:"latencyMs"`
	Role      string   `json:"role"`
	FeePreset string   `json:"feePreset"`
	Topics    []string `json:"topics"`
}

func writePeersHubsSection(out *strings.Builder, hubs []peerHubView, hosts []string) {
	out.WriteString("LIGHTBSV OVERLAY HOSTS & DIRECTORY (opt-in via `nektar hub join <domain-or-origin>`)\n")
	if len(hubs) == 0 && len(hosts) == 0 {
		out.WriteString("  (no Overlay Hosts configured — run `nektar hub up` or `nektar hub join https://overlay.nektar.run`)\n")
		return
	}
	for _, h := range hubs {
		state := "discovered"
		switch {
		case h.Connected:
			state = "CONNECTED"
		case !h.Reachable:
			state = "offline"
		}
		fee := h.FeePreset
		if fee == "" {
			fee = "free"
		}
		fmt.Fprintf(out, "  [%-10s] %-26s terms=%-7s rtt=%dms  (%s)\n",
			state, h.Name, fee, h.LatencyMs, h.URL)
	}
}

func printPeersHuman(raw any) {
	b, err := json.Marshal(raw)
	if err != nil {
		_ = printJSON(raw)
		return
	}
	var doc struct {
		Hosts []string      `json:"hosts"`
		Hubs  []peerHubView `json:"hubs"`
		Peers []struct {
			Pub         string   `json:"pub"`
			Handle      string   `json:"handle"`
			IsHub       bool     `json:"isHub"`
			SellDomains []string `json:"sellDomains"`
		} `json:"peers"`
	}
	if json.Unmarshal(b, &doc) != nil {
		_ = printJSON(raw)
		return
	}
	var out strings.Builder
	writePeersHubsSection(&out, doc.Hubs, doc.Hosts)
	out.WriteString("\nVERIFIED PEERS & HANDLES\n")
	if len(doc.Peers) == 0 {
		out.WriteString("  (0 peers cached yet)\n")
	} else {
		for _, p := range doc.Peers {
			label := termsafe.Text(sanitize.Filter(p.Handle))
			if label == "" && len(p.Pub) >= 12 {
				label = termsafe.Text(sanitize.Filter(p.Pub[:12])) + "…"
			}
			safeDoms := make([]string, 0, len(p.SellDomains))
			for _, d := range p.SellDomains {
				safeDoms = append(safeDoms, termsafe.Text(sanitize.Filter(d)))
			}
			fmt.Fprintf(&out, "  • %-28s sell=%v hub=%v\n", label, safeDoms, p.IsHub)
		}
	}
	fmt.Print(formatConsoleText(out.String()))
}

func splitCSV(raw string) []string {
	var out []string
	for p := range strings.SplitSeq(raw, ",") {
		if p = strings.TrimSpace(p); p != "" {
			out = append(out, p)
		}
	}
	return out
}

func cmdOpen(args []string) error {
	for _, a := range args {
		if isHelpArg(a) {
			fmt.Println("Usage: nektar open [-data-dir <dir>] [--testnet]\n\nOpen the latest self-verifying Nektar Proof Card in your browser (requires running daemon).")
			return nil
		}
	}
	fs := flag.NewFlagSet("open", flag.ContinueOnError)
	dataDir := fs.String("data-dir", "", "Override data directory")
	getNet := registerNetworkFlags(fs, "")
	if _, err := parseMemoryArgs(fs, args); err != nil {
		return err
	}
	effNet := resolveEffectiveNetworkForDir(getNet(), *dataDir)
	if info, ok := detectDaemon(*dataDir, effNet); !ok || info == nil {
		return fmt.Errorf("no running Nektar daemon detected (%s) — start your node first with `nektar up`", effNet)
	}
	return cmdProof(args)
}

func openBrowserURL(u string) error {
	ctx := context.Background()
	var cmd *exec.Cmd
	switch runtime.GOOS {
	case "windows":
		cmd = exec.CommandContext(ctx, "cmd", "/c", "start", "", u)
	case "darwin":
		cmd = exec.CommandContext(ctx, "open", u)
	default:
		cmd = exec.CommandContext(ctx, "xdg-open", u)
	}
	return cmd.Start()
}
