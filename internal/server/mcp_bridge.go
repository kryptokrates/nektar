package server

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
	"path/filepath"
	"strings"
	"sync"
	"time"

	authhttp "github.com/bsv-blockchain/go-sdk/auth/clients/authhttp"
	sdkwallet "github.com/bsv-blockchain/go-sdk/wallet"
	"golang.org/x/sync/semaphore"

	"github.com/kryptokrates/nektar-core/buildinfo"
	"github.com/kryptokrates/nektar-core/core"
	"github.com/kryptokrates/nektar-core/lattice"
)

// DaemonInfo is written atomically to <dataDir>/daemon.json while `nektar serve` is running,
// enabling Hermes, `nektar open`, `nektar dock`, `nektar hook`, and `nektar mcp` (stdio->HTTP bridge)
// to share one brain across many AI clients with zero SQLite/wallet contention.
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
	removeDaemonFileIfOwned(DaemonInfoPath(dataDir))
	if p := ActiveDaemonPointerPath(""); p != "" {
		removeDaemonFileIfOwned(p)
	}
}

func removeDaemonFileIfOwned(p string) {
	if b, err := os.ReadFile(p); err == nil {
		var info DaemonInfo
		if json.Unmarshal(b, &info) == nil && info.PID > 0 && info.PID != os.Getpid() {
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
	if !core.IsLoopbackEndpointURL(info.URL) {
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
		Network string `json:"network"`
	}
	if json.NewDecoder(io.LimitReader(resp.Body, 4096)).Decode(&health) == nil && health.Network != "" {
		info.Network = health.Network
	}
	return &info, true
}

// DetectLiveDaemon reads <dataDir>/daemon.json and verifies GET /v1/health responds within 500ms.
func DetectLiveDaemon(dataDir string) (*DaemonInfo, bool) {
	return detectLiveDaemonAtFile(DaemonInfoPath(dataDir))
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
		if prof, ok := core.ReadActiveProfile(filepath.Join(home, ".nektar")); ok && prof.Network != "" {
			add(DaemonInfoPath(core.ProfileDataDir(filepath.Join(home, ".nektar"), prof.Network)))
		}
		add(ActiveDaemonPointerPath(home))
		add(filepath.Join(home, ".nektar", "test", "daemon.json"))
		add(filepath.Join(home, ".nektar", "main", "daemon.json"))
		add(filepath.Join(home, ".nektar", "daemon.json"))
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
		hdr.name = n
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
	want = core.NormalizeNetwork(want)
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
		got := core.NormalizeNetwork(h.Network)
		if got != want {
			return fmt.Errorf("%w: mcp bridge expected network %q, live daemon at %s is on %q", core.ErrCrossNetworkArtifact, want, daemonURL, got)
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
	if name != "adjudicate" && name != "ledger" {
		return line
	}
	args, ok := params["arguments"].(map[string]any)
	if !ok {
		args = map[string]any{}
		params["arguments"] = args
	}
	if name == "ledger" {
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

// StdioBridgeOptions configures RunStdioBridgeWithOptions.
type StdioBridgeOptions struct {
	DaemonURL       string
	BearerToken     string
	ExpectedNetwork string
	// PinnedDataDir strictly pins daemon re-discovery after disconnect to `<PinnedDataDir>/daemon.json`
	// so multi-node setups with explicit `--data-dir` never jump to global `~/.nektar/active-daemon.json`.
	PinnedDataDir string
	// InitialDaemonFingerprint optionally seeds PID|Version|StartedAt|URL for notifications/tools/list_changed detection.
	InitialDaemonFingerprint string
	// ResolveToken re-derives the bearer token after a daemon restart / profile hot-rebind.
	// Docked clients MUST set this so the HMAC-bound per-client dock token (L25/L80 clearance)
	// is re-derived from the new DaemonInfo instead of silently downgrading to the L0 API token.
	ResolveToken func(*DaemonInfo) string
	// BRC104Wallet enables zero-directory BRC-103/104 mutual ephemeral ECDH authentication
	// using the agent's own self-custodied identity wallet (zero static bearer tokens).
	BRC104Wallet sdkwallet.Interface
	// DefaultKeyRing automatically attaches the agent's holder-bound KeyRing to `adjudicate`
	// and `ledger(instance_dag)` MCP tool calls when omitted by the LLM caller.
	DefaultKeyRing *lattice.KeyRing
	// AllowRemote permits connecting to non-loopback HTTPS Judge endpoints when BRC104Wallet is set.
	AllowRemote bool
	// AutoDiscoverCompanion multiplexes a running loopback `nektar-memory` companion daemon's MCP tools
	// (e.g. remember, recall, groundedAnswer, memory, ilang) into the unified `nektar` MCP session
	// without shadowing Robot Judge tools (such as verify). Disabled by default for hermetic tests.
	AutoDiscoverCompanion bool
	// CompanionNetwork overrides network detection ("main" -> :18422, "testnet" -> :18432) for companion discovery.
	CompanionNetwork string
	// CompanionMemoryURL explicitly targets a loopback `nektar-memory` companion base URL (used in tests/overrides).
	CompanionMemoryURL string
	// CompanionMemoryToken explicitly sets the companion HTTP bearer token when CompanionMemoryURL is set.
	CompanionMemoryToken string
}

// DaemonFingerprint computes a stable identity fingerprint over PID, Version, StartedAt, and URL.
func DaemonFingerprint(info *DaemonInfo) string {
	if info == nil {
		return ""
	}
	return fmt.Sprintf("%d|%s|%d|%s", info.PID, strings.TrimSpace(info.Version), info.StartedAt, strings.TrimSpace(info.URL))
}

// reconnectBearerToken picks the bearer token for a re-discovered daemon.
func reconnectBearerToken(info *DaemonInfo, resolve func(*DaemonInfo) string, current string) string {
	if resolve != nil {
		if tok := strings.TrimSpace(resolve(info)); tok != "" {
			return tok
		}
		return current
	}
	if info.AuthToken != "" {
		return info.AuthToken
	}
	if info.Token != "" {
		return info.Token
	}
	return current
}

// errBridgeNetworkMismatch marks a re-discovered daemon that violates the pinned network.
var errBridgeNetworkMismatch = errors.New("mcp bridge: re-discovered daemon network mismatch")

// rebindBridgeDaemon re-discovers the live daemon once after a connection failure (daemon restart).
// When pinnedDataDir is non-empty (explicit --data-dir / NEKTAR_DATA_DIR), discovery is strictly
// confined to `<pinnedDataDir>/daemon.json` and NEVER falls back to global `~/.nektar/active-daemon.json`.
// When expectedNetwork is pinned (--network / NEKTAR_NETWORK) it enforces a strict match; otherwise
// (default `nektar mcp`) it hot-rebinds across `nektar wallet network main|test`.
func rebindBridgeDaemon(hc *http.Client, expectedNetwork string, pinnedDataDir ...string) (*DaemonInfo, error) {
	var pinDir string
	if len(pinnedDataDir) > 0 {
		pinDir = strings.TrimSpace(pinnedDataDir[0])
	}
	var info *DaemonInfo
	var ok bool
	if pinDir != "" {
		info, ok = detectPinnedDaemonFn(pinDir)
	} else {
		info, ok = detectLiveDaemonFn("")
	}
	if !ok || info == nil || strings.TrimSpace(info.URL) == "" {
		return nil, errors.New("mcp bridge: daemon unreachable")
	}
	if strings.TrimSpace(expectedNetwork) != "" {
		if mErr := verifyDaemonNetworkMatch(hc, info.URL, expectedNetwork); mErr != nil {
			return nil, fmt.Errorf("%w: %w", errBridgeNetworkMismatch, mErr)
		}
	}
	return info, nil
}

type lockedBridgeWriter struct {
	mu sync.Mutex
	w  io.Writer
}

func (l *lockedBridgeWriter) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.w.Write(p)
}

func newBridgeHTTPClient(timeout time.Duration) *http.Client {
	return &http.Client{
		Timeout: timeout,
		Transport: &http.Transport{
			MaxIdleConns:        32,
			MaxIdleConnsPerHost: 16,
			MaxConnsPerHost:     16,
			IdleConnTimeout:     90 * time.Second,
			DisableCompression:  true,
		},
	}
}

// classifyBridgeFrame classifies an inbound stdio MCP frame for per-shard causal scheduling:
//   - concurrent=true, shardKey="", isWrite=false: stateless read (runs immediately in parallel with everything)
//   - concurrent=true, shardKey="<k>", isWrite=false: shard-scoped read (waits only for prior writes on <k>, parallel with other reads and other shards)
//   - concurrent=true, shardKey="<k>", isWrite=true: shard-scoped mutation (waits for prior reads/writes on <k>, NEVER blocks unrelated shards!)
//   - concurrent=false: global causal barrier (initialize, tools/list, notifications, global PolicyDAG, unknown tools)
func classifyBridgeFrame(method, toolName, line string) (concurrent bool, shardKey string, isWrite bool) {
	if method == "resources/read" {
		return true, "", false
	}
	if method != "tools/call" {
		return false, "", false
	}
	var env struct {
		Params struct {
			Arguments struct {
				Action  string `json:"action"`
				Ledger  string `json:"ledger"`
				Shard   string `json:"shard"`
				Space   string `json:"space"`
				Memory  string `json:"memory"`
				Kind    string `json:"kind"`
				OfferID string `json:"offerId"`
			} `json:"arguments"`
		} `json:"params"`
	}
	_ = json.Unmarshal([]byte(line), &env)
	args := env.Params.Arguments
	resolveShard := func(prefix string) string {
		for _, cand := range []string{args.Ledger, args.Shard, args.Space, args.Memory} {
			if c := strings.ToLower(strings.TrimSpace(cand)); c != "" {
				return prefix + c
			}
		}
		return prefix + "default"
	}

	switch strings.TrimSpace(toolName) {
	case "verify":
		return true, "", false
	case "adjudicate":
		if strings.TrimSpace(args.OfferID) != "" {
			return true, "", false
		}
		return true, resolveShard("lb:"), false
	case "assert_fact":
		return true, resolveShard("lb:"), true
	case "commit_rule":
		if strings.EqualFold(strings.TrimSpace(args.Kind), "policy") {
			return false, "", true
		}
		return true, resolveShard("lb:"), true
	case "recall", "groundedAnswer":
		return true, resolveShard("mem:"), false
	case "remember":
		return true, resolveShard("mem:"), true
	case "ledger":
		switch strings.ToLower(strings.TrimSpace(args.Action)) {
		case "discover_offers", "offer_manifest":
			return true, "", false
		case "state", "schema", "transitions", "get_domains", "instance_dag":
			return true, resolveShard("lb:"), false
		case "anchor", "deploy_rulebook", "rotate_epoch", "set_domains", "set_counterparty",
			"publish_offer", "revoke_offer", "export_zip", "issue_keyring":
			return true, resolveShard("lb:"), true
		default:
			return false, "", true
		}
	default:
		return false, "", true
	}
}

type bridgeShardLane struct {
	writeDone chan struct{}
	readDones []chan struct{}
}

func (l *bridgeShardLane) pruneClosedReads() {
	if len(l.readDones) == 0 {
		return
	}
	kept := l.readDones[:0]
	for _, ch := range l.readDones {
		select {
		case <-ch:
		default:
			kept = append(kept, ch)
		}
	}
	l.readDones = kept
}

func enqueueBridgeLane(lanes map[string]*bridgeShardLane, shardKey string, isWrite bool) (waitWrite chan struct{}, waitReads []chan struct{}, doneCh chan struct{}) {
	if shardKey == "" {
		return nil, nil, nil
	}
	lane := lanes[shardKey]
	if lane == nil {
		lane = &bridgeShardLane{}
		lanes[shardKey] = lane
	}
	lane.pruneClosedReads()
	doneCh = make(chan struct{})
	if isWrite {
		waitWrite = lane.writeDone
		waitReads = lane.readDones
		lane.writeDone = doneCh
		lane.readDones = nil
		return waitWrite, waitReads, doneCh
	}
	waitWrite = lane.writeDone
	lane.readDones = append(lane.readDones, doneCh)
	return waitWrite, nil, doneCh
}

func waitBridgeDeps(ctx context.Context, wDep chan struct{}, rDeps []chan struct{}) bool {
	if !waitBridgeDep(ctx, wDep) {
		return false
	}
	for _, rd := range rDeps {
		if !waitBridgeDep(ctx, rd) {
			return false
		}
	}
	return true
}

func waitBridgeDep(ctx context.Context, ch <-chan struct{}) bool {
	if ch == nil {
		return true
	}
	select {
	case <-ch:
		return true
	case <-ctx.Done():
		return false
	}
}

type stdioBridgeSession struct {
	opts            StdioBridgeOptions
	hc              *http.Client
	af              *authhttp.AuthFetch
	safeOut         *lockedBridgeWriter
	compMux         *companionMCPMux
	expectedNetwork string
	pinnedDir       string

	stateMu     sync.RWMutex
	endpoint    string
	bearerToken string
	lastFP      string
	clientHdr   bridgeClientHeaders
}

func (s *stdioBridgeSession) snapshotHeaders(line string) bridgeClientHeaders {
	s.stateMu.Lock()
	inspectBridgeInitializeLine(line, &s.clientHdr)
	snap := s.clientHdr
	s.stateMu.Unlock()
	return snap
}

func (s *stdioBridgeSession) postWithRebind(ctx context.Context, wireLine string, hdr bridgeClientHeaders) (*http.Response, error, error) {
	bc := bridgePostClient{hc: s.hc, af: s.af}
	s.stateMu.RLock()
	curEndpoint, curToken := s.endpoint, s.bearerToken
	s.stateMu.RUnlock()

	resp, err := bc.post(ctx, curEndpoint, curToken, wireLine, hdr)
	if err == nil || s.af != nil {
		return resp, err, nil
	}
	s.stateMu.Lock()
	if s.endpoint != curEndpoint || s.bearerToken != curToken {
		curEndpoint, curToken = s.endpoint, s.bearerToken
		s.stateMu.Unlock()
		resp, err = bc.post(ctx, curEndpoint, curToken, wireLine, hdr)
		return resp, err, nil
	}
	info, rbErr := rebindBridgeDaemon(s.hc, s.expectedNetwork, s.pinnedDir)
	if info == nil {
		s.stateMu.Unlock()
		if errors.Is(rbErr, errBridgeNetworkMismatch) {
			return nil, rbErr, rbErr
		}
		return nil, err, nil
	}
	s.endpoint = strings.TrimRight(info.URL, "/") + "/mcp"
	s.bearerToken = reconnectBearerToken(info, s.opts.ResolveToken, s.bearerToken)
	curEndpoint, curToken = s.endpoint, s.bearerToken
	if nextFP := DaemonFingerprint(info); nextFP != "" && nextFP != s.lastFP {
		s.lastFP = nextFP
		_, _ = fmt.Fprintln(s.safeOut, `{"jsonrpc":"2.0","method":"notifications/tools/list_changed"}`)
	}
	s.stateMu.Unlock()
	resp, err = bc.post(ctx, curEndpoint, curToken, wireLine, hdr)
	return resp, err, nil
}

type bridgeFrame struct {
	line     string
	reqID    json.RawMessage
	hasID    bool
	method   string
	toolName string
	hdr      bridgeClientHeaders
}

func (s *stdioBridgeSession) handleFrame(ctx context.Context, fr bridgeFrame) error {
	if fr.method == "tools/call" && s.compMux.handleToolCall(ctx, s.safeOut, companionCallFrame{
		reqID:    fr.reqID,
		hasID:    fr.hasID,
		toolName: fr.toolName,
		line:     fr.line,
		hdr:      fr.hdr,
	}) {
		return nil
	}
	wireLine := injectBridgeDefaultKeyRing(fr.line, s.opts.DefaultKeyRing)
	resp, reqErr, fatalErr := s.postWithRebind(ctx, wireLine, fr.hdr)
	if reqErr != nil {
		if fr.hasID {
			writeJSONRPCBridgeError(s.safeOut, fr.reqID, -32000, reqErr.Error())
		}
		return fatalErr
	}
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	ct := resp.Header.Get("Content-Type")
	status := resp.StatusCode
	_ = resp.Body.Close()
	if fr.method == "tools/list" && status >= 200 && status < 300 && s.compMux != nil {
		if merged, ok := s.compMux.mergeToolsList(ctx, ct, body, fr.hdr); ok {
			_, _ = fmt.Fprintln(s.safeOut, string(merged))
			return nil
		}
	}
	writeBridgeHTTPResponse(s.safeOut, fr.reqID, fr.hasID, status, ct, body)
	return nil
}

// RunStdioBridgeWithOptions proxies stdio MCP JSON-RPC to a live daemon `/mcp` endpoint.
// Concurrent frames use per-shard causal lane scheduling (up to 16 inflight workers with
// mutex-serialized stdout writes): reads on the same shard pipeline in parallel, writes serialize
// strictly with reads/writes on their OWN shard (preserving exact write->read causality), and a slow
// write or BSV anchor on shard A NEVER head-of-line blocks reads or writes on unrelated shard B.
// Global frames (`initialize`, `tools/list`, notifications, global PolicyDAG) remain global barriers.
func RunStdioBridgeWithOptions(ctx context.Context, opts StdioBridgeOptions, in io.Reader, out io.Writer) error {
	daemonURL, bearerToken, expectedNetwork := opts.DaemonURL, opts.BearerToken, opts.ExpectedNetwork
	if !core.IsLoopbackEndpointURL(daemonURL) {
		if !opts.AllowRemote || opts.BRC104Wallet == nil || !strings.HasPrefix(strings.ToLower(strings.TrimSpace(daemonURL)), "https://") {
			return fmt.Errorf("mcp bridge: refusing non-loopback daemon URL %q (remote requires https:// + BRC-104 credential)", daemonURL)
		}
	}
	hc := newBridgeHTTPClient(90 * time.Second)
	var af *authhttp.AuthFetch
	if opts.BRC104Wallet != nil {
		af = authhttp.New(opts.BRC104Wallet, authhttp.WithHttpClient(hc), authhttp.WithoutLogging())
	}
	if err := verifyDaemonNetworkMatch(hc, daemonURL, expectedNetwork); err != nil {
		return err
	}
	sc := bufio.NewScanner(in)
	sc.Buffer(make([]byte, 0, 64*1024), 8*1024*1024)

	sess := &stdioBridgeSession{
		opts:            opts,
		hc:              hc,
		af:              af,
		safeOut:         &lockedBridgeWriter{w: out},
		compMux:         newCompanionMCPMux(opts, hc),
		expectedNetwork: expectedNetwork,
		pinnedDir:       strings.TrimSpace(opts.PinnedDataDir),
		endpoint:        strings.TrimRight(daemonURL, "/") + "/mcp",
		bearerToken:     bearerToken,
		lastFP:          strings.TrimSpace(opts.InitialDaemonFingerprint),
	}

	const maxConcurrentBridgeCalls = 16
	sem := semaphore.NewWeighted(maxConcurrentBridgeCalls)
	lanes := make(map[string]*bridgeShardLane)
	var wg sync.WaitGroup
	var fatalMu sync.Mutex
	var fatalErr error
	getFatal := func() error {
		fatalMu.Lock()
		defer fatalMu.Unlock()
		return fatalErr
	}
	recordFatal := func(err error) {
		if err == nil {
			return
		}
		fatalMu.Lock()
		if fatalErr == nil {
			fatalErr = err
		}
		fatalMu.Unlock()
	}

	for sc.Scan() {
		if ctx.Err() != nil {
			wg.Wait()
			return nil //nolint:nilerr // graceful stdio shutdown on context cancellation
		}
		if fe := getFatal(); fe != nil {
			wg.Wait()
			return fe
		}
		line := strings.TrimSpace(sc.Text())
		if line == "" {
			continue
		}
		hdrSnap := sess.snapshotHeaders(line)
		reqID, hasID := extractJSONRPCID([]byte(line))
		method, toolName := extractJSONRPCMethodAndTool(line)

		fr := bridgeFrame{
			line:     line,
			reqID:    reqID,
			hasID:    hasID,
			method:   method,
			toolName: toolName,
			hdr:      hdrSnap,
		}

		concurrent, shardKey, isWrite := classifyBridgeFrame(method, toolName, line)
		if hasID && concurrent {
			waitWrite, waitReads, doneCh := enqueueBridgeLane(lanes, shardKey, isWrite)
			wg.Add(1)
			go func(f bridgeFrame, wDep chan struct{}, rDeps []chan struct{}, done chan struct{}) {
				defer wg.Done()
				if done != nil {
					defer close(done)
				}
				if !waitBridgeDeps(ctx, wDep, rDeps) || sem.Acquire(ctx, 1) != nil {
					return
				}
				defer sem.Release(1)
				if getFatal() == nil {
					recordFatal(sess.handleFrame(ctx, f))
				}
			}(fr, waitWrite, waitReads, doneCh)
			continue
		}
		wg.Wait()
		clear(lanes)
		if err := sess.handleFrame(ctx, fr); err != nil {
			return err
		}
	}
	wg.Wait()
	if fe := getFatal(); fe != nil {
		return fe
	}
	return sc.Err()
}
