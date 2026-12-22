package server

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"maps"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/sony/gobreaker/v2"

	"github.com/kryptokrates/nektar-core/core"
)

// defaultJudgeToolNames prevents a companion server from ever shadowing a Robot Judge tool
// even if a client sends tools/call before tools/list.
var defaultJudgeToolNames = map[string]bool{
	"assert_fact": true,
	"commit_rule": true,
	"adjudicate":  true,
	"verify":      true,
	"ledger":      true,
	"network":     true,
	"node":        true,
	"security":    true,
	"store":       true,
	"publishSite": true,
}

const companionToolsCacheTTL = 30 * time.Second

type companionMCPMux struct {
	endpoint       string
	resolveToken   func() string
	autoDiscovered bool
	probeHC        *http.Client
	callHC         *http.Client
	cb             *gobreaker.CircuitBreaker[[]json.RawMessage]
	mu             sync.RWMutex
	judgeTools     map[string]bool
	companionTools map[string]bool
	cachedTools    []json.RawMessage
	cachedUntil    time.Time
	probed         bool
}

func newCompanionMCPMux(opts StdioBridgeOptions, callHC *http.Client) *companionMCPMux {
	ep, tokFn, autoDisc := resolveCompanionBridgeEndpoint(opts)
	if ep == "" {
		return nil
	}
	judge := make(map[string]bool, len(defaultJudgeToolNames))
	maps.Copy(judge, defaultJudgeToolNames)
	cb := gobreaker.NewCircuitBreaker[[]json.RawMessage](gobreaker.Settings{
		Name:        "nektar-companion-mcp",
		MaxRequests: 1,
		Interval:    30 * time.Second,
		Timeout:     3 * time.Second,
		ReadyToTrip: func(counts gobreaker.Counts) bool {
			return counts.ConsecutiveFailures >= 2
		},
	})
	return &companionMCPMux{
		endpoint:       ep,
		resolveToken:   tokFn,
		autoDiscovered: autoDisc,
		probeHC:        newBridgeHTTPClient(1500 * time.Millisecond),
		callHC:         callHC,
		cb:             cb,
		judgeTools:     judge,
		companionTools: make(map[string]bool),
	}
}

func resolveCompanionBridgeEndpoint(opts StdioBridgeOptions) (string, func() string, bool) {
	rawURL := strings.TrimSpace(opts.CompanionMemoryURL)
	explicitTok := strings.TrimSpace(opts.CompanionMemoryToken)
	autoDisc := false
	if rawURL == "" {
		rawURL = autoDiscoverCompanionURL(opts)
		autoDisc = rawURL != ""
	}
	if rawURL == "" || !core.IsLoopbackEndpointURL(rawURL) {
		return "", nil, false
	}
	netName := strings.ToLower(strings.TrimSpace(opts.CompanionNetwork))
	if netName == "" {
		netName = strings.ToLower(strings.TrimSpace(opts.ExpectedNetwork))
	}
	pinnedDir := strings.TrimSpace(opts.PinnedDataDir)
	tokFn := func() string {
		if explicitTok != "" {
			return explicitTok
		}
		return readCompanionMemoryTokenWithDataDir(netName, pinnedDir)
	}
	return strings.TrimRight(rawURL, "/") + "/mcp", tokFn, autoDisc
}

func autoDiscoverCompanionURL(opts StdioBridgeOptions) string {
	if !opts.AutoDiscoverCompanion || strings.TrimSpace(os.Getenv("NEKTAR_MCP_NO_COMPANION")) == "1" {
		return ""
	}
	netName := strings.ToLower(strings.TrimSpace(opts.CompanionNetwork))
	if netName == "" {
		netName = strings.ToLower(strings.TrimSpace(opts.ExpectedNetwork))
	}
	rawURL := strings.TrimSpace(os.Getenv("NEKTAR_MEMORY_URL"))
	if rawURL == "" {
		rawURL = "http://127.0.0.1:18422"
		if netName == "testnet" || netName == "test" {
			rawURL = "http://127.0.0.1:18432"
		}
	}
	return rawURL
}

func readCompanionMemoryTokenWithDataDir(netName, pinnedDataDir string) string {
	if tok := strings.TrimSpace(os.Getenv("NEKTAR_MEMORY_TOKEN")); tok != "" {
		return tok
	}
	if pinnedDataDir != "" {
		if raw, err := os.ReadFile(filepath.Join(pinnedDataDir, "memory", "http-token")); err == nil { //nolint:gosec // loopback companion data-dir token
			if tok := strings.TrimSpace(string(raw)); tok != "" {
				return tok
			}
		}
	}
	home, err := os.UserHomeDir()
	if err != nil || strings.TrimSpace(home) == "" {
		return ""
	}
	sub := "main"
	if netName == "testnet" || netName == "test" {
		sub = "test"
	}
	raw, err := os.ReadFile(filepath.Join(home, ".nektar-memory", sub, "http-token")) //nolint:gosec // standard loopback companion token path
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(raw))
}

func (m *companionMCPMux) currentToken() string {
	if m == nil || m.resolveToken == nil {
		return ""
	}
	return m.resolveToken()
}

func extractJSONRPCMethodAndTool(line string) (method, toolName string) {
	var env struct {
		Method string `json:"method"`
		Params struct {
			Name string `json:"name"`
		} `json:"params"`
	}
	if json.Unmarshal([]byte(line), &env) != nil {
		return "", ""
	}
	return env.Method, strings.TrimSpace(env.Params.Name)
}

func extractJSONRPCResponsePayload(ct string, body []byte) ([]byte, bool) {
	trimmed := bytes.TrimSpace(body)
	if len(trimmed) == 0 {
		return nil, false
	}
	if strings.Contains(ct, "text/event-stream") || bytes.HasPrefix(trimmed, []byte("event:")) || bytes.HasPrefix(trimmed, []byte("data:")) {
		for ln := range strings.SplitSeq(string(body), "\n") {
			if after, ok := strings.CutPrefix(ln, "data: "); ok {
				payload := bytes.TrimSpace([]byte(after))
				if len(payload) > 0 && isValidJSONRPCFrame(payload) {
					return payload, true
				}
			}
		}
		return nil, false
	}
	if !isValidJSONRPCFrame(trimmed) {
		return nil, false
	}
	return trimmed, true
}

func parseToolListName(raw json.RawMessage) string {
	var t struct {
		Name string `json:"name"`
	}
	if json.Unmarshal(raw, &t) != nil {
		return ""
	}
	return strings.TrimSpace(t.Name)
}

func (m *companionMCPMux) fetchCompanionTools(ctx context.Context, hdr bridgeClientHeaders) []json.RawMessage {
	if m == nil || m.endpoint == "" {
		return nil
	}
	now := time.Now()
	m.mu.RLock()
	if len(m.cachedTools) > 0 && now.Before(m.cachedUntil) {
		out := append([]json.RawMessage(nil), m.cachedTools...)
		m.mu.RUnlock()
		return out
	}
	m.mu.RUnlock()

	m.mu.RLock()
	alreadyProbed := m.probed
	m.mu.RUnlock()

	doFetch := func() ([]json.RawMessage, error) {
		reqLine := `{"jsonrpc":"2.0","id":1,"method":"tools/list","params":{}}`
		resp, err := postBridgeLine(ctx, m.probeHC, m.endpoint, m.currentToken(), reqLine, hdr)
		if err != nil {
			return nil, err
		}
		defer func() { _ = resp.Body.Close() }()
		if resp.StatusCode < 200 || resp.StatusCode >= 300 {
			return nil, os.ErrInvalid
		}
		body, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
		if err != nil {
			return nil, err
		}
		frame, ok := extractJSONRPCResponsePayload(resp.Header.Get("Content-Type"), body)
		if !ok {
			return nil, os.ErrInvalid
		}
		var env struct {
			Result struct {
				Tools []json.RawMessage `json:"tools"`
			} `json:"result"`
		}
		if err := json.Unmarshal(frame, &env); err != nil {
			return nil, err
		}
		return env.Result.Tools, nil
	}

	var tools []json.RawMessage
	var err error
	maxAttempts := 1
	if m.autoDiscovered && !alreadyProbed {
		maxAttempts = 4
	}
	for attempt := range maxAttempts {
		switch {
		case attempt > 0:
			select {
			case <-ctx.Done():
				return nil
			case <-time.After(200 * time.Millisecond):
			}
			tools, err = doFetch()
		case m.cb != nil:
			tools, err = m.cb.Execute(doFetch)
		default:
			tools, err = doFetch()
		}
		if err == nil && len(tools) > 0 {
			break
		}
	}
	if err != nil {
		return nil
	}
	m.mu.Lock()
	m.cachedTools = append([]json.RawMessage(nil), tools...)
	m.cachedUntil = time.Now().Add(companionToolsCacheTTL)
	m.mu.Unlock()
	return tools
}

func (m *companionMCPMux) mergeToolsList(ctx context.Context, judgeCT string, judgeBody []byte, hdr bridgeClientHeaders) ([]byte, bool) {
	if m == nil {
		return nil, false
	}
	frame, ok := extractJSONRPCResponsePayload(judgeCT, judgeBody)
	if !ok {
		return nil, false
	}
	var root map[string]json.RawMessage
	if json.Unmarshal(frame, &root) != nil {
		return nil, false
	}
	resRaw, hasRes := root["result"]
	if !hasRes {
		return nil, false
	}
	var resultObj map[string]json.RawMessage
	if json.Unmarshal(resRaw, &resultObj) != nil {
		return nil, false
	}
	var judgeList []json.RawMessage
	if rawTools, ok := resultObj["tools"]; ok && len(bytes.TrimSpace(rawTools)) > 0 {
		if json.Unmarshal(rawTools, &judgeList) != nil {
			return nil, false
		}
	}
	m.mu.Lock()
	for _, rawTool := range judgeList {
		if name := parseToolListName(rawTool); name != "" {
			m.judgeTools[name] = true
		}
	}
	m.mu.Unlock()

	compTools := m.fetchCompanionTools(ctx, hdr)
	m.mu.Lock()
	m.probed = true
	clear(m.companionTools)
	if len(compTools) == 0 {
		m.mu.Unlock()
		return nil, false
	}
	merged := make([]json.RawMessage, 0, len(judgeList)+len(compTools))
	merged = append(merged, judgeList...)
	for _, rawTool := range compTools {
		name := parseToolListName(rawTool)
		if name == "" || m.judgeTools[name] {
			continue
		}
		m.companionTools[name] = true
		merged = append(merged, rawTool)
	}
	m.mu.Unlock()
	if len(merged) == len(judgeList) {
		return nil, false
	}
	toolsBytes, err := json.Marshal(merged)
	if err != nil {
		return nil, false
	}
	resultObj["tools"] = toolsBytes
	resBytes, err := json.Marshal(resultObj)
	if err != nil {
		return nil, false
	}
	root["result"] = resBytes
	out, err := json.Marshal(root)
	if err != nil {
		return nil, false
	}
	return out, true
}

func (m *companionMCPMux) ensureCompanionProbed(ctx context.Context, hdr bridgeClientHeaders) {
	if m == nil {
		return
	}
	m.mu.RLock()
	already := m.probed
	m.mu.RUnlock()
	if already {
		return
	}
	tools := m.fetchCompanionTools(ctx, hdr)
	if len(tools) == 0 {
		return // retry on next call once companion finishes cold boot / auth discovery
	}
	m.mu.Lock()
	m.probed = true
	for _, rawTool := range tools {
		name := parseToolListName(rawTool)
		if name != "" && !m.judgeTools[name] {
			m.companionTools[name] = true
		}
	}
	m.mu.Unlock()
}

type companionCallFrame struct {
	reqID    json.RawMessage
	hasID    bool
	toolName string
	line     string
	hdr      bridgeClientHeaders
}

func (m *companionMCPMux) handleToolCall(ctx context.Context, out io.Writer, f companionCallFrame) bool {
	if m == nil || f.toolName == "" {
		return false
	}
	m.mu.RLock()
	isJudge := m.judgeTools[f.toolName]
	m.mu.RUnlock()
	if isJudge {
		return false
	}
	m.ensureCompanionProbed(ctx, f.hdr)
	m.mu.RLock()
	isComp := m.companionTools[f.toolName]
	m.mu.RUnlock()
	if !isComp {
		return false
	}
	resp, callErr := postBridgeLine(ctx, m.callHC, m.endpoint, m.currentToken(), f.line, f.hdr)
	if callErr != nil {
		if f.hasID {
			writeJSONRPCBridgeError(out, f.reqID, -32000, callErr.Error())
		}
		return true
	}
	defer func() { _ = resp.Body.Close() }()
	respBody, _ := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	writeBridgeHTTPResponse(out, f.reqID, f.hasID, resp.StatusCode, resp.Header.Get("Content-Type"), respBody)
	return true
}
