package server

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"time"

	authhttp "github.com/bsv-blockchain/go-sdk/auth/clients/authhttp"
	sdkwallet "github.com/bsv-blockchain/go-sdk/wallet"
	"github.com/kryptokrates/nektar-core/lattice"
	"golang.org/x/sync/semaphore"

	"github.com/kryptokrates/nektar-core/sysutil"
)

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
	// Docked clients MUST set this so the HMAC-bound per-client dock token (Context / Vault Access Level clearance)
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
	// without shadowing Rules tools (such as verify). Disabled by default for hermetic tests.
	AutoDiscoverCompanion bool
	// CompanionNetwork overrides network detection ("main" -> :18422, "testnet" -> :18432) for companion discovery.
	CompanionNetwork string
	// CompanionMemoryURL explicitly targets a loopback `nektar-memory` companion base URL (used in tests/overrides).
	CompanionMemoryURL string
	// CompanionMemoryToken explicitly sets the companion HTTP bearer token when CompanionMemoryURL is set.
	CompanionMemoryToken string
	// ClientLabel seeds X-Nektar-Client when running as `nektar mcp --client <name>` before or if initialize lacks clientInfo.
	ClientLabel string
	// SingleToolMode exposes ONLY the unified MECE `nektar` MCP tool (`< 500` tokens) in both
	// `tools/list` and `tools/call` (rejecting legacy 9-tool names cleanly).
	SingleToolMode bool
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
				Action  string            `json:"action"`
				Ledger  string            `json:"ledger"`
				Shard   string            `json:"shard"`
				Space   string            `json:"space"`
				Memory  string            `json:"memory"`
				Kind    string            `json:"kind"`
				OfferID string            `json:"offerId"`
				Trigger bool              `json:"trigger"`
				Atoms   []json.RawMessage `json:"atoms"`
				Rules   []json.RawMessage `json:"rules"`
				Entries []json.RawMessage `json:"entries"`
			} `json:"arguments"`
		} `json:"params"`
	}
	_ = json.Unmarshal([]byte(line), &env)
	args := env.Params.Arguments
	act := strings.ToLower(strings.TrimSpace(args.Action))
	resolveShard := func(prefix string) string {
		for _, cand := range []string{args.Space, args.Ledger, args.Shard, args.Memory} {
			if c := strings.ToLower(strings.TrimSpace(cand)); c != "" {
				return prefix + c
			}
		}
		return prefix + "default"
	}

	switch strings.TrimSpace(toolName) {
	case "nektar":
		return classifyUnifiedNektarFrame(line)
	case "verify":
		return true, "", false
	case "adjudicate":
		if strings.TrimSpace(args.OfferID) != "" {
			return true, "", false
		}
		return true, resolveShard("lb:"), false
	case "rules":
		if strings.EqualFold(strings.TrimSpace(args.Kind), "policy") {
			return false, "", true
		}
		if act == "" && (len(args.Atoms) > 0 || len(args.Rules) > 0 || len(args.Entries) > 0) {
			return true, resolveShard("lb:"), true
		}
		switch act {
		case "", "list", "status", "discover_offers", "offer_manifest":
			return true, "", false
		case "state", "schema", "transitions", "get_domains", "instance_dag":
			return true, resolveShard("lb:"), false
		case "add_facts", "add_rules", "anchor", "deploy_rulebook", "rotate_epoch",
			"set_domains", "set_counterparty", "publish_offer", "revoke_offer", "export_json", "issue_keyring":
			return true, resolveShard("lb:"), true
		default:
			return false, "", true
		}
	case "recall", "groundedAnswer":
		return true, resolveShard("mem:"), false
	case "remember":
		return true, resolveShard("mem:"), true
	case "spaces":
		switch act {
		case "", "list":
			return true, "", false
		case "read", "log", "branches", "diff", "tags", "graph", "backlinks", "sessions":
			return true, resolveShard("mem:"), false
		default:
			return true, resolveShard("mem:"), true
		}
	case "hygiene":
		if act == "sync" && args.Trigger {
			return false, "", true
		}
		switch act {
		case "", "summary", "status", "hygiene", "verify_workspace", "list_undo", "audit", "doors", "clients", "sync":
			return true, resolveShard("mem:"), false
		default:
			return true, resolveShard("mem:"), true
		}
	case "handoff":
		switch act {
		case "boot_packet", "paste_packet":
			return true, resolveShard("mem:"), false
		default:
			return true, resolveShard("mem:"), true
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

func (s *stdioBridgeSession) currentCompMux() *companionMCPMux {
	s.stateMu.RLock()
	cm := s.compMux
	s.stateMu.RUnlock()
	return cm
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
		reboundOpts := s.opts
		if strings.TrimSpace(info.Network) != "" {
			reboundOpts.CompanionNetwork = info.Network
			reboundOpts.ExpectedNetwork = info.Network
			if strings.TrimSpace(s.opts.CompanionMemoryURL) == "" {
				reboundOpts.CompanionMemoryToken = ""
			}
		}
		s.compMux = newCompanionMCPMux(reboundOpts, s.hc)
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
	compMux := s.currentCompMux()
	if fr.method == "tools/call" && s.opts.SingleToolMode && !strings.EqualFold(fr.toolName, "nektar") {
		if fr.hasID {
			writeJSONRPCBridgeError(s.safeOut, fr.reqID, -32602, fmt.Sprintf("unknown tool %q: call \"nektar\" with do=recall|remember|spaces|hygiene|handoff|rules|check|verify", fr.toolName))
		}
		return nil
	}
	if fr.method == "tools/call" && strings.EqualFold(fr.toolName, "nektar") {
		tr, trErr := TranslateUnifiedToolCallLine(fr.line)
		if trErr != nil {
			if fr.hasID {
				writeJSONRPCBridgeError(s.safeOut, fr.reqID, -32602, trErr.Error())
			}
			return nil
		}
		fr.toolName = tr.TargetTool
		fr.line = tr.RewrittenLine
		if tr.TargetBackend == "companion" {
			if compMux != nil && compMux.handleToolCall(ctx, s.safeOut, companionCallFrame{
				reqID:    fr.reqID,
				hasID:    fr.hasID,
				toolName: fr.toolName,
				line:     fr.line,
				hdr:      fr.hdr,
			}) {
				return nil
			}
			if fr.hasID {
				writeJSONRPCBridgeError(s.safeOut, fr.reqID, -32000, "nektar-memory companion is not running; start it with 'nektar up'")
			}
			return nil
		}
	}
	if fr.method == "tools/call" && compMux.handleToolCall(ctx, s.safeOut, companionCallFrame{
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
	compMux = s.currentCompMux()
	if status >= 200 && status < 300 {
		if fr.method == "tools/list" {
			if s.opts.SingleToolMode {
				if single, ok := RewriteToolsListToSingleTool(ct, body); ok {
					_, _ = fmt.Fprintln(s.safeOut, string(single))
					return nil
				}
			}
			if compMux != nil {
				if merged, ok := compMux.mergeToolsList(ctx, ct, body, fr.hdr); ok {
					_, _ = fmt.Fprintln(s.safeOut, string(merged))
					return nil
				}
			}
		} else if fr.method == "initialize" && s.opts.SingleToolMode {
			if rewritten, ok := RewriteInitializeForSingleTool(ct, body); ok {
				_, _ = fmt.Fprintln(s.safeOut, string(rewritten))
				return nil
			}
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
	if !sysutil.IsLoopbackEndpointURL(daemonURL) {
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
		clientHdr:       bridgeClientHeaders{name: strings.TrimSpace(opts.ClientLabel)},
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
