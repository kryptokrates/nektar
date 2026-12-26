package server

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	authhttp "github.com/bsv-blockchain/go-sdk/auth/clients/authhttp"

	"github.com/kryptokrates/nektar-core/buildinfo"
	"github.com/kryptokrates/nektar-core/lattice"

	"github.com/kryptokrates/nektar-core/protocol"
	"github.com/kryptokrates/nektar-core/sysutil"
)

// DaemonInfo is written atomically to <dataDir>/daemon.json while `nektar serve` is running,
// enabling Hermes, `nektar open`, `nektar dock`, `nektar hook`, and `nektar mcp` (stdio->HTTP bridge)
// to share one memory across many AI clients with zero SQLite/wallet contention.
type DaemonInfo struct {
	PID             int    `json:"pid"`
	Port            int    `json:"port"`
	URL             string `json:"url"`
	Network         string `json:"network"`
	DataDir         string `json:"dataDir"`
	Version         string `json:"version,omitempty"`
	ProtocolVersion int    `json:"protocolVersion,omitempty"`
	AuthToken       string `json:"authToken,omitempty"`
	DockToken       string `json:"dockToken,omitempty"`
	Token           string `json:"token,omitempty"`
	StartedAt       int64  `json:"startedAt"`
}

// EffectiveDockToken returns the Level-25 DockToken when available, falling back to AuthToken.
func (d *DaemonInfo) EffectiveDockToken() string {
	if d == nil {
		return ""
	}
	if strings.TrimSpace(d.DockToken) != "" {
		return strings.TrimSpace(d.DockToken)
	}
	return strings.TrimSpace(d.AuthToken)
}

func DaemonInfoPath(dataDir string) string {
	return filepath.Join(dataDir, "daemon.json")
}

// ActiveDaemonPointerPath returns the cross-network active-daemon pointer file (~/.nektar/active-daemon.json)
// so zero-flag CLI commands, MCP stdio bridges, hooks, Hermes, and OpenClaw automatically find a running
// Mainnet (~/.nektar/main) or Testnet (~/.nektar) daemon without split-brain DB creation.
func ActiveDaemonPointerPath(home string) string {
	if strings.TrimSpace(home) == "" {
		home, _ = os.UserHomeDir()
	}
	if strings.TrimSpace(home) == "" {
		return ""
	}
	return filepath.Join(home, ".nektar", "active-daemon.json")
}

func writeDaemonFileAtomic(path string, info DaemonInfo) error {
	if info.Version == "" {
		info.Version = buildinfo.CleanVersion()
	}
	if info.ProtocolVersion == 0 {
		info.ProtocolVersion = buildinfo.APIProtocolVersion
	}
	if info.AuthToken != "" && info.Token == "" {
		info.Token = info.AuthToken
	} else if info.Token != "" && info.AuthToken == "" {
		info.AuthToken = info.Token
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	b, err := json.MarshalIndent(info, "", "  ")
	if err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	_ = os.Chmod(tmp, 0o600)
	if err := os.Rename(tmp, path); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return nil
}

// WriteDaemonInfo atomically writes <dataDir>/daemon.json (mode 0600) so sibling tools can discover the running daemon.
func WriteDaemonInfo(dataDir string, info DaemonInfo) error {
	return writeDaemonFileAtomic(DaemonInfoPath(dataDir), info)
}

func isStandardDefaultDataDir(home, dataDir string) bool {
	cleanDir := strings.ToLower(filepath.Clean(strings.TrimSpace(dataDir)))
	if cleanDir == "" {
		return false
	}
	if strings.TrimSpace(home) == "" {
		home, _ = os.UserHomeDir()
	}
	if strings.TrimSpace(home) == "" {
		return true
	}
	base := filepath.Join(home, ".nektar")
	for _, std := range []string{
		base,
		filepath.Join(base, "main"),
		filepath.Join(base, "test"),
		filepath.Join(base, "testnet"),
	} {
		if cleanDir == strings.ToLower(filepath.Clean(std)) {
			return true
		}
	}
	return false
}

// WriteActiveDaemonPointer writes ~/.nektar/active-daemon.json unless dataDir is under os.TempDir(),
// is a non-default secondary profile dir (preventing multi-node split-brain), or NEKTAR_ISOLATED_DAEMON=1.
func WriteActiveDaemonPointer(home, dataDir string, info DaemonInfo) error {
	if os.Getenv("NEKTAR_ISOLATED_DAEMON") == "1" {
		return nil
	}
	if home == "" && (isUnderTempDir(dataDir) || (strings.TrimSpace(dataDir) != "" && !isStandardDefaultDataDir("", dataDir))) {
		return nil
	}
	p := ActiveDaemonPointerPath(home)
	if p == "" {
		return nil
	}
	return writeDaemonFileAtomic(p, info)
}

// RemoveDaemonInfo deletes <dataDir>/daemon.json (and active-daemon.json if owned by this PID) on clean exit.
func RemoveDaemonInfo(dataDir string) {
	RemoveDaemonInfoForPID(dataDir, os.Getpid())
}

// RemoveDaemonInfoForPID deletes <dataDir>/daemon.json and active-daemon.json only if owned by pid,
// preventing a finishing `nektar down` from deleting a newly started daemon's pointer file.
func RemoveDaemonInfoForPID(dataDir string, pid int) {
	removeDaemonFileForPID(DaemonInfoPath(dataDir), pid)
	if p := ActiveDaemonPointerPath(""); p != "" {
		removeDaemonFileForPID(p, pid)
	}
}

func removeDaemonFileForPID(p string, targetPID int) {
	if b, err := os.ReadFile(p); err == nil {
		var info DaemonInfo
		if json.Unmarshal(b, &info) == nil && info.PID > 0 && targetPID > 0 && info.PID != targetPID {
			return
		}
	}
	_ = os.Remove(p)
}

func detectLiveDaemonAtFile(path string) (*DaemonInfo, bool) {
	if strings.TrimSpace(path) == "" {
		return nil, false
	}
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, false
	}
	var info DaemonInfo
	if err := json.Unmarshal(b, &info); err != nil || info.URL == "" {
		return nil, false
	}
	if !sysutil.IsLoopbackEndpointURL(info.URL) {
		return nil, false
	}
	if info.AuthToken == "" && info.Token != "" {
		info.AuthToken = info.Token
	} else if info.Token == "" && info.AuthToken != "" {
		info.Token = info.AuthToken
	}
	hc := &http.Client{Timeout: 1500 * time.Millisecond}
	req, err := http.NewRequestWithContext(context.Background(), http.MethodGet, strings.TrimRight(info.URL, "/")+"/v1/health", nil)
	if err != nil {
		return nil, false
	}
	resp, err := hc.Do(req)
	if err != nil {
		return nil, false
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, false
	}
	var health struct {
		OK      bool   `json:"ok"`
		PID     int    `json:"pid"`
		Network string `json:"network"`
	}
	if json.NewDecoder(io.LimitReader(resp.Body, 4096)).Decode(&health) == nil {
		if info.PID > 0 && health.PID > 0 && health.PID != info.PID {
			return nil, false
		}
		if health.Network != "" {
			info.Network = health.Network
		}
	}
	return &info, true
}

// DetectLiveDaemon reads <dataDir>/daemon.json and verifies GET /v1/health responds,
// self-healing daemon.json from <dataDir>/instance.lock + operator-token if a prior `nektar down` raced.
func DetectLiveDaemon(dataDir string) (*DaemonInfo, bool) {
	if info, ok := detectLiveDaemonAtFile(DaemonInfoPath(dataDir)); ok {
		return info, true
	}
	return recoverLiveDaemonFromInstanceLock(dataDir)
}

func recoverLiveDaemonFromInstanceLock(dataDir string) (*DaemonInfo, bool) {
	cleanDir := strings.TrimSpace(dataDir)
	if cleanDir == "" || cleanDir == ":memory:" {
		return nil, false
	}
	rawLock, err := os.ReadFile(filepath.Join(cleanDir, "instance.lock")) //nolint:gosec // local dataDir instance.lock
	if err != nil {
		return nil, false
	}
	var rec struct {
		PID       int    `json:"pid"`
		StartedAt int64  `json:"startedAt"`
		Listen    string `json:"listen"`
	}
	if json.Unmarshal(rawLock, &rec) != nil || rec.PID <= 0 || strings.TrimSpace(rec.Listen) == "" {
		return nil, false
	}
	baseURL := strings.TrimSpace(rec.Listen)
	if !strings.HasPrefix(baseURL, "http://") && !strings.HasPrefix(baseURL, "https://") {
		baseURL = "http://" + baseURL
	}
	if !sysutil.IsLoopbackEndpointURL(baseURL) {
		return nil, false
	}
	hc := &http.Client{Timeout: 1500 * time.Millisecond}
	req, err := http.NewRequestWithContext(context.Background(), http.MethodGet, strings.TrimRight(baseURL, "/")+"/v1/health", nil)
	if err != nil {
		return nil, false
	}
	resp, err := hc.Do(req) //nolint:gosec // loopback-verified above
	if err != nil {
		return nil, false
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return nil, false
	}
	var health struct {
		OK      bool   `json:"ok"`
		PID     int    `json:"pid"`
		Network string `json:"network"`
	}
	if json.NewDecoder(io.LimitReader(resp.Body, 4096)).Decode(&health) != nil || health.PID != rec.PID {
		return nil, false
	}
	authTok := readTrimmedTokenFile(filepath.Join(cleanDir, "operator-token"))
	dockTok := readTrimmedTokenFile(filepath.Join(cleanDir, "dock-token"))
	if authTok == "" {
		if ptr, ok := detectLiveDaemonAtFile(ActiveDaemonPointerPath("")); ok && ptr.PID == rec.PID {
			authTok = ptr.AuthToken
			if dockTok == "" {
				dockTok = ptr.DockToken
			}
		}
	}
	info := DaemonInfo{
		PID:       health.PID,
		URL:       strings.TrimRight(baseURL, "/"),
		Network:   health.Network,
		DataDir:   filepath.Clean(cleanDir),
		AuthToken: authTok,
		DockToken: dockTok,
		Token:     authTok,
		StartedAt: rec.StartedAt,
	}
	_ = WriteDaemonInfo(cleanDir, info)
	return &info, true
}

func readTrimmedTokenFile(p string) string {
	raw, err := os.ReadFile(p) //nolint:gosec // local operator/dock token under dataDir
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(raw))
}

// DetectAnyLiveDaemon finds the active Nektar daemon across preferredDir, ~/.nektar/active-daemon.json,
// ~/.nektar/main/daemon.json (BSV Mainnet), and ~/.nektar/daemon.json (BSV Testnet).
func DetectAnyLiveDaemon(preferredDir string) (*DaemonInfo, bool) {
	home, _ := os.UserHomeDir()
	return DetectAnyLiveDaemonInHome(home, preferredDir)
}

// DetectAnyLiveDaemonInHome is the hermetic testable core of DetectAnyLiveDaemon.
func DetectAnyLiveDaemonInHome(home, preferredDir string) (*DaemonInfo, bool) {
	var cands []string
	seen := make(map[string]bool)
	add := func(p string) {
		p = strings.TrimSpace(p)
		if p == "" {
			return
		}
		clean := filepath.Clean(p)
		key := strings.ToLower(clean)
		if !seen[key] {
			seen[key] = true
			cands = append(cands, clean)
		}
	}
	if strings.TrimSpace(preferredDir) != "" {
		add(DaemonInfoPath(preferredDir))
	}
	if strings.TrimSpace(home) != "" {
		if prof, ok := protocol.ReadActiveProfile(filepath.Join(home, ".nektar")); ok && prof.Network != "" {
			add(DaemonInfoPath(protocol.ProfileDataDir(filepath.Join(home, ".nektar"), prof.Network)))
		}
		add(ActiveDaemonPointerPath(home))
		add(filepath.Join(home, ".nektar", "test", "daemon.json"))
		add(filepath.Join(home, ".nektar", "main", "daemon.json"))
	}
	for _, p := range cands {
		if info, ok := detectLiveDaemonAtFile(p); ok {
			return info, true
		}
	}
	return nil, false
}

var (
	detectLiveDaemonFn   = DetectAnyLiveDaemon
	detectPinnedDaemonFn = DetectLiveDaemon
)

func extractJSONRPCID(raw []byte) (json.RawMessage, bool) {
	var env struct {
		ID json.RawMessage `json:"id"`
	}
	if json.Unmarshal(raw, &env) != nil || len(bytes.TrimSpace(env.ID)) == 0 {
		return nil, false
	}
	return bytes.TrimSpace(env.ID), true
}

func isValidJSONRPCFrame(raw []byte) bool {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		return false
	}
	if trimmed[0] == '{' {
		var obj map[string]json.RawMessage
		if json.Unmarshal(trimmed, &obj) != nil {
			return false
		}
		_, hasVer := obj["jsonrpc"]
		return hasVer
	}
	if trimmed[0] == '[' {
		var arr []map[string]json.RawMessage
		if json.Unmarshal(trimmed, &arr) != nil || len(arr) == 0 {
			return false
		}
		_, hasVer := arr[0]["jsonrpc"]
		return hasVer
	}
	return false
}

func writeJSONRPCBridgeError(out io.Writer, id json.RawMessage, code int, message string) {
	var idVal any
	if len(id) > 0 {
		idVal = id
	}
	frame, err := json.Marshal(map[string]any{
		"jsonrpc": "2.0",
		"id":      idVal,
		"error": map[string]any{
			"code":    code,
			"message": message,
		},
	})
	if err != nil {
		return
	}
	_, _ = fmt.Fprintln(out, string(frame))
}

func summarizeBridgeHTTPError(status int, body []byte) string {
	trimmed := bytes.TrimSpace(body)
	var j struct {
		Error string `json:"error"`
		Hint  string `json:"hint"`
	}
	if json.Unmarshal(trimmed, &j) == nil && strings.TrimSpace(j.Error) != "" {
		if strings.TrimSpace(j.Hint) != "" {
			return fmt.Sprintf("HTTP %d: %s (%s)", status, j.Error, j.Hint)
		}
		return fmt.Sprintf("HTTP %d: %s", status, j.Error)
	}
	msg := strings.TrimSpace(string(trimmed))
	if len(msg) > 200 {
		msg = msg[:200] + "..."
	}
	if msg == "" {
		return fmt.Sprintf("HTTP %d from nektar daemon", status)
	}
	return fmt.Sprintf("HTTP %d: %s", status, msg)
}

func isUnderTempDir(dataDir string) bool {
	absDir, err := filepath.Abs(dataDir)
	if err != nil {
		return false
	}
	absTmp, err := filepath.Abs(os.TempDir())
	if err != nil {
		return false
	}
	return strings.HasPrefix(strings.ToLower(absDir), strings.ToLower(absTmp))
}

type bridgeClientHeaders struct {
	name    string
	version string
}

func inspectBridgeInitializeLine(line string, hdr *bridgeClientHeaders) {
	if !strings.Contains(line, `"initialize"`) {
		return
	}
	var env struct {
		Method string `json:"method"`
		Params struct {
			ClientInfo struct {
				Name    string `json:"name"`
				Version string `json:"version"`
			} `json:"clientInfo"`
		} `json:"params"`
	}
	if json.Unmarshal([]byte(line), &env) != nil || env.Method != "initialize" {
		return
	}
	if n := strings.TrimSpace(env.Params.ClientInfo.Name); n != "" {
		if strings.TrimSpace(hdr.name) == "" || (hdr.name == "mcp" && !strings.EqualFold(n, "mcp")) {
			hdr.name = n
		}
		hdr.version = strings.TrimSpace(env.Params.ClientInfo.Version)
	}
}

func postBridgeLine(ctx context.Context, hc *http.Client, endpoint, bearerToken, line string, hdr bridgeClientHeaders) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader([]byte(line)))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	if bearerToken != "" {
		req.Header.Set("Authorization", "Bearer "+bearerToken)
	}
	if hdr.name != "" {
		req.Header.Set("X-Nektar-Client", hdr.name)
	}
	if hdr.version != "" {
		req.Header.Set("X-Nektar-Client-Version", hdr.version)
	}
	return hc.Do(req)
}

func writeBridgeHTTPResponse(out io.Writer, reqID json.RawMessage, hasID bool, status int, ct string, body []byte) {
	// Notifications (202 Accepted or empty 2xx body) produce no stdout frame.
	if status == http.StatusAccepted || (status >= 200 && status < 300 && len(bytes.TrimSpace(body)) == 0) {
		return
	}
	if status < 200 || status >= 300 {
		if hasID {
			writeJSONRPCBridgeError(out, reqID, -32000, summarizeBridgeHTTPError(status, body))
		}
		return
	}
	trimmed := bytes.TrimSpace(body)
	if strings.Contains(ct, "text/event-stream") || bytes.HasPrefix(trimmed, []byte("event:")) || bytes.HasPrefix(trimmed, []byte("data:")) {
		for ln := range strings.SplitSeq(string(body), "\n") {
			if after, ok := strings.CutPrefix(ln, "data: "); ok {
				payload := strings.TrimSpace(after)
				if payload != "" && isValidJSONRPCFrame([]byte(payload)) {
					_, _ = fmt.Fprintln(out, payload)
				}
			}
		}
		return
	}
	if !isValidJSONRPCFrame(trimmed) {
		if hasID {
			writeJSONRPCBridgeError(out, reqID, -32000, "non-JSON-RPC response from nektar daemon: "+summarizeBridgeHTTPError(status, trimmed))
		}
		return
	}
	_, _ = fmt.Fprintln(out, string(trimmed))
}

func verifyDaemonNetworkMatch(hc *http.Client, daemonURL, expectedNet string) error {
	want := strings.TrimSpace(expectedNet)
	if want == "" {
		return nil
	}
	want = protocol.NormalizeNetwork(want)
	req, err := http.NewRequestWithContext(context.Background(), http.MethodGet, strings.TrimRight(daemonURL, "/")+"/v1/health", nil)
	if err != nil {
		return err
	}
	resp, err := hc.Do(req)
	if err != nil {
		return nil
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil
	}
	var h struct {
		Network string `json:"network"`
	}
	if json.NewDecoder(io.LimitReader(resp.Body, 4096)).Decode(&h) == nil && strings.TrimSpace(h.Network) != "" {
		got := protocol.NormalizeNetwork(h.Network)
		if got != want {
			return fmt.Errorf("%w: mcp bridge expected network %q, live daemon at %s is on %q", protocol.ErrCrossNetworkArtifact, want, daemonURL, got)
		}
	}
	return nil
}

func injectBridgeDefaultKeyRing(line string, kr *lattice.KeyRing) string {
	if kr == nil || !strings.Contains(line, `"tools/call"`) {
		return line
	}
	var msg map[string]any
	if err := json.Unmarshal([]byte(line), &msg); err != nil {
		return line
	}
	method, _ := msg["method"].(string)
	if method != "tools/call" {
		return line
	}
	params, ok := msg["params"].(map[string]any)
	if !ok {
		return line
	}
	name, _ := params["name"].(string)
	if name != "adjudicate" && name != "rules" {
		return line
	}
	args, ok := params["arguments"].(map[string]any)
	if !ok {
		args = map[string]any{}
		params["arguments"] = args
	}
	if name == "rules" {
		act, _ := args["action"].(string)
		normAct := strings.ToLower(strings.TrimSpace(act))
		if normAct != "instance_dag" && normAct != "schema" {
			return line
		}
	}
	if existing, has := args["keyRing"]; has && existing != nil {
		return line
	}
	args["keyRing"] = kr
	updated, err := json.Marshal(msg)
	if err != nil {
		return line
	}
	return string(updated)
}

type bridgePostClient struct {
	hc *http.Client
	af *authhttp.AuthFetch
}

func (c bridgePostClient) post(ctx context.Context, endpoint, bearerToken, line string, hdr bridgeClientHeaders) (*http.Response, error) {
	if c.af != nil {
		// BRC-104 authhttp strictly signs allowlisted headers (Content-Type, X-BSV-*).
		return c.af.Fetch(ctx, endpoint, &authhttp.SimplifiedFetchRequestOptions{
			Method:  http.MethodPost,
			Headers: map[string]string{"Content-Type": "application/json"},
			Body:    []byte(line),
		})
	}
	return postBridgeLine(ctx, c.hc, endpoint, bearerToken, line, hdr)
}
