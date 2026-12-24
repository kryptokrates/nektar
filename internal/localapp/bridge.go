package localapp

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/subtle"
	"embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

//go:embed assets
var embeddedAssets embed.FS

const (
	dismissedAlertsFile = "dismissed-alerts.json"
	instanceInfoFile    = "localapp-instance.json"
	sessionHeaderName   = "X-Nektar-App-Session"
)

type instanceInfo struct {
	PID     int    `json:"pid"`
	URL     string `json:"url"`
	Session string `json:"session"`
}

type bridgeServer struct {
	cfg        Config
	ln         net.Listener
	srv        *http.Server
	baseURL    string
	hostPort   string
	sessionTok string
	httpClient *http.Client
	streamCli  *http.Client

	mu          sync.RWMutex
	booting     bool
	bootErr     string
	activeMode  RuleMode
	onFocusFn   func()
	onQuitFn    func()
	onModeSync  func(RuleMode)
}

func newBridgeServer(cfg Config) (*bridgeServer, error) {
	tokBytes := make([]byte, 32)
	if _, err := rand.Read(tokBytes); err != nil {
		return nil, err
	}
	ln, err := (&net.ListenConfig{}).Listen(context.Background(), "tcp", "127.0.0.1:0")
	if err != nil {
		return nil, err
	}
	hp := ln.Addr().String()
	b := &bridgeServer{
		cfg:        cfg,
		ln:         ln,
		baseURL:    "http://" + hp,
		hostPort:   hp,
		sessionTok: hex.EncodeToString(tokBytes),
		httpClient: &http.Client{Timeout: 15 * time.Second},
		streamCli:  &http.Client{Timeout: 0},
		activeMode: computeActiveMode(cfg),
	}
	mux := http.NewServeMux()
	sub, err := fs.Sub(embeddedAssets, "assets")
	if err != nil {
		_ = ln.Close()
		return nil, err
	}
	fileSrv := http.FileServer(http.FS(sub))
	mux.HandleFunc("/api/host/focus", b.withSession(b.handleFocus))
	mux.HandleFunc("/api/host/quit", b.withSession(b.handleQuit))
	mux.HandleFunc("/api/host/state", b.withSession(b.handleHostState))
	mux.HandleFunc("/api/host/dismiss", b.withSession(b.handleDismissAlert))
	mux.HandleFunc("/api/host/mode", b.withSession(b.handleSetMode))
	mux.HandleFunc("/api/host/pack", b.withSession(b.handleApplyPack))
	mux.HandleFunc("/api/host/test-rule", b.withSession(b.handleTestRule))
	mux.HandleFunc("/api/host/connect-agent", b.withSession(b.handleConnectAgent))
	mux.HandleFunc("/api/host/proof", b.withSession(b.handleProofAction))
	mux.HandleFunc("/api/host/handoff", b.withSession(b.handleHandoffAction))
	mux.HandleFunc("/api/host/export-md", b.withSession(b.handleExportMarkdown))
	mux.HandleFunc("/api/host/verify", b.withSession(b.handleVerifyUX))
	mux.HandleFunc("/api/host/start-engines", b.withSession(b.handleStartEngines))
	mux.HandleFunc("/api/host/stop-engines", b.withSession(b.handleStopEngines))
	b.registerUXHostRoutes(mux)
	mux.HandleFunc("/api/judge/", b.withSession(b.handleProxyJudge))
	mux.HandleFunc("/api/memory/", b.withSession(b.handleProxyMemory))
	mux.Handle("/", b.withHostGuard(fileSrv))

	b.srv = &http.Server{
		Handler:           mux,
		ReadHeaderTimeout: 5 * time.Second,
	}
	b.writeInstanceFile()
	go func() { _ = b.srv.Serve(ln) }()
	return b, nil
}

func (b *bridgeServer) close() {
	b.removeInstanceFile()
	if b.srv != nil {
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		_ = b.srv.Shutdown(ctx)
	}
}

func (b *bridgeServer) instanceFilePath() string {
	if strings.TrimSpace(b.cfg.DataDir) == "" {
		return ""
	}
	return filepath.Join(b.cfg.DataDir, instanceInfoFile)
}

func (b *bridgeServer) writeInstanceFile() {
	p := b.instanceFilePath()
	if p == "" {
		return
	}
	_ = os.MkdirAll(filepath.Dir(p), 0o700)
	raw, err := json.Marshal(instanceInfo{PID: os.Getpid(), URL: b.baseURL, Session: b.sessionTok})
	if err == nil {
		_ = os.WriteFile(p, raw, 0o600)
	}
}

func (b *bridgeServer) removeInstanceFile() {
	p := b.instanceFilePath()
	if p == "" {
		return
	}
	var cur instanceInfo
	if raw, err := os.ReadFile(p); err == nil && json.Unmarshal(raw, &cur) == nil && cur.PID == os.Getpid() { //nolint:gosec // local instance pointer
		_ = os.Remove(p)
	}
}

func callExistingInstance(dataDir, method, relPath string) bool {
	if strings.TrimSpace(dataDir) == "" {
		return false
	}
	p := filepath.Join(dataDir, instanceInfoFile)
	raw, err := os.ReadFile(p) //nolint:gosec // local instance pointer
	if err != nil {
		return false
	}
	var info instanceInfo
	if json.Unmarshal(raw, &info) != nil || !strings.HasPrefix(info.URL, "http://127.0.0.1:") || info.Session == "" {
		return false
	}
	var body io.Reader
	if method == http.MethodPost {
		body = strings.NewReader(`{}`)
	}
	hc := &http.Client{Timeout: 600 * time.Millisecond}
	req, err := http.NewRequestWithContext(context.Background(), method, info.URL+relPath, body)
	if err != nil {
		return false
	}
	if method == http.MethodPost {
		req.Header.Set("Content-Type", "application/json")
	}
	req.Header.Set(sessionHeaderName, info.Session)
	resp, err := hc.Do(req) //nolint:gosec // G704: strictly 127.0.0.1 instance URL verified above
	if err != nil {
		return false
	}
	defer func() { _ = resp.Body.Close() }()
	return resp.StatusCode == http.StatusOK
}

func tryFocusExistingInstance(dataDir string) bool {
	return callExistingInstance(dataDir, http.MethodPost, "/api/host/focus")
}

// IsInstanceAlive reports whether a localapp window/tray process is currently serving in dataDir.
func IsInstanceAlive(dataDir string) bool {
	return callExistingInstance(dataDir, http.MethodGet, "/api/host/state")
}

// StopRunningInstance asks any running localapp window/tray process in dataDir to remove its tray icon and exit.
func StopRunningInstance(dataDir string) bool {
	return callExistingInstance(dataDir, http.MethodPost, "/api/host/quit")
}

func (b *bridgeServer) withHostGuard(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.EqualFold(strings.TrimSpace(r.Host), b.hostPort) {
			http.Error(w, "forbidden host", http.StatusForbidden)
			return
		}
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("X-Frame-Options", "DENY")
		w.Header().Set("Cache-Control", "no-store")
		next.ServeHTTP(w, r)
	})
}

func (b *bridgeServer) withSession(fn http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !strings.EqualFold(strings.TrimSpace(r.Host), b.hostPort) {
			writeBridgeErr(w, http.StatusForbidden, errors.New("forbidden host"))
			return
		}
		got := strings.TrimSpace(r.Header.Get(sessionHeaderName))
		if got == "" && r.URL.Path == "/api/memory/events" {
			got = strings.TrimSpace(r.URL.Query().Get("s"))
		}
		if len(got) != len(b.sessionTok) || subtle.ConstantTimeCompare([]byte(got), []byte(b.sessionTok)) != 1 {
			writeBridgeErr(w, http.StatusUnauthorized, errors.New("invalid local app session"))
			return
		}
		w.Header().Set("Cache-Control", "no-store")
		fn(w, r)
	}
}

func computeActiveMode(cfg Config) RuleMode {
	if cfg.IsOffline != nil && cfg.IsOffline() {
		return ModeOffline
	}
	if cfg.LoadDiscipline != nil {
		d := cfg.LoadDiscipline()
		if len(d.FreezePaths) > 0 {
			return ModeFreeze
		}
		if d.RequireVerify || d.TDD {
			return ModeStrict
		}
	}
	return ModeGuardrail
}

func repoSlugFromCWD(cwd string) string {
	dir := strings.TrimSpace(cwd)
	if dir == "" {
		return "personal"
	}
	cur := filepath.Clean(dir)
	for range 6 {
		if _, err := os.Stat(filepath.Join(cur, ".git")); err == nil {
			base := strings.ToLower(strings.TrimSpace(filepath.Base(cur)))
			if base != "" && base != "." && base != string(filepath.Separator) {
				return "project/" + base
			}
		}
		parent := filepath.Dir(cur)
		if parent == cur {
			break
		}
		cur = parent
	}
	return "personal"
}

func (b *bridgeServer) handleFocus(w http.ResponseWriter, _ *http.Request) {
	b.mu.RLock()
	fn := b.onFocusFn
	b.mu.RUnlock()
	if fn != nil {
		fn()
	}
	writeBridgeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (b *bridgeServer) handleQuit(w http.ResponseWriter, _ *http.Request) {
	b.mu.RLock()
	fn := b.onQuitFn
	b.mu.RUnlock()
	writeBridgeJSON(w, http.StatusOK, map[string]any{"ok": true})
	if fn != nil {
		go func() {
			time.Sleep(40 * time.Millisecond)
			fn()
		}()
	}
}

func (b *bridgeServer) handleHostState(w http.ResponseWriter, _ *http.Request) {
	mode := computeActiveMode(b.cfg)
	b.mu.Lock()
	b.activeMode = mode
	booting, bootErr := b.booting, b.bootErr
	syncFn := b.onModeSync
	b.mu.Unlock()
	if syncFn != nil {
		syncFn(mode)
	}
	var triggers []TriggerStat
	if b.cfg.LoadTriggers != nil {
		triggers = b.cfg.LoadTriggers()
	}
	var gate []GateDecision
	if b.cfg.LoadGateDecisions != nil {
		gate = b.cfg.LoadGateDecisions()
	}
	var armed []string
	if b.cfg.DetectArmedClients != nil {
		armed = b.cfg.DetectArmedClients()
	}
	var disc DisciplineInfo
	if b.cfg.LoadDiscipline != nil {
		disc = b.cfg.LoadDiscipline()
	}
	offline := b.cfg.IsOffline != nil && b.cfg.IsOffline()
	writeBridgeJSON(w, http.StatusOK, map[string]any{
		"ok":           true,
		"version":      b.cfg.Version,
		"network":      b.cfg.Network,
		"dataDir":      b.cfg.DataDir,
		"cwd":          b.cfg.CWD,
		"cwdSpace":     repoSlugFromCWD(b.cfg.CWD),
		"initialSheet": b.cfg.InitialSheet,
		"mode":         mode,
		"offline":      offline,
		"booting":      booting,
		"bootError":    bootErr,
		"discipline":   disc,
		"armedClients": armed,
		"triggers":     triggers,
		"gate":         gate,
		"dismissed":    b.loadDismissed(),
	})
}

func (b *bridgeServer) dismissedPath() string {
	if strings.TrimSpace(b.cfg.DataDir) == "" {
		return ""
	}
	return filepath.Join(b.cfg.DataDir, dismissedAlertsFile)
}

func (b *bridgeServer) loadDismissed() map[string]string {
	out := make(map[string]string)
	p := b.dismissedPath()
	if p == "" {
		return out
	}
	if raw, err := os.ReadFile(p); err == nil { //nolint:gosec // local dismissed state
		_ = json.Unmarshal(raw, &out)
	}
	return out
}

func (b *bridgeServer) handleDismissAlert(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Key         string `json:"key"`
		Fingerprint string `json:"fingerprint"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 8192)).Decode(&req); err != nil {
		writeBridgeErr(w, http.StatusBadRequest, err)
		return
	}
	m := b.loadDismissed()
	if strings.TrimSpace(req.Key) != "" {
		m[strings.TrimSpace(req.Key)] = req.Fingerprint
		if p := b.dismissedPath(); p != "" {
			_ = os.MkdirAll(filepath.Dir(p), 0o700)
			if raw, err := json.Marshal(m); err == nil {
				_ = os.WriteFile(p, raw, 0o600)
			}
		}
	}
	writeBridgeJSON(w, http.StatusOK, map[string]any{"ok": true, "dismissed": m})
}

func (b *bridgeServer) setModeInternal(ctx context.Context, mode RuleMode, arg string) (string, error) {
	if b.cfg.SetMode == nil {
		return "", errors.New("mode handler unavailable")
	}
	detail, err := b.cfg.SetMode(ctx, mode, arg)
	if err == nil {
		b.mu.Lock()
		b.activeMode = computeActiveMode(b.cfg)
		syncFn := b.onModeSync
		cur := b.activeMode
		b.mu.Unlock()
		if syncFn != nil {
			syncFn(cur)
		}
	}
	return detail, err
}

func (b *bridgeServer) handleSetMode(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Mode RuleMode `json:"mode"`
		Arg  string   `json:"arg"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 8192)).Decode(&req); err != nil {
		writeBridgeErr(w, http.StatusBadRequest, err)
		return
	}
	detail, err := b.setModeInternal(r.Context(), req.Mode, req.Arg)
	if err != nil {
		writeBridgeErr(w, http.StatusBadRequest, err)
		return
	}
	writeBridgeJSON(w, http.StatusOK, map[string]any{"ok": true, "detail": detail, "mode": computeActiveMode(b.cfg)})
}

func (b *bridgeServer) handleApplyPack(w http.ResponseWriter, r *http.Request) {
	var req struct {
		PackID string `json:"packId"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 8192)).Decode(&req); err != nil {
		writeBridgeErr(w, http.StatusBadRequest, err)
		return
	}
	if b.cfg.ApplyPack == nil {
		writeBridgeErr(w, http.StatusServiceUnavailable, errors.New("pack handler unavailable"))
		return
	}
	detail, err := b.cfg.ApplyPack(r.Context(), strings.TrimSpace(req.PackID))
	if err != nil {
		writeBridgeErr(w, http.StatusBadRequest, err)
		return
	}
	writeBridgeJSON(w, http.StatusOK, map[string]any{"ok": true, "detail": detail})
}

func (b *bridgeServer) handleTestRule(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Space string `json:"space"`
		Input string `json:"input"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 16384)).Decode(&req); err != nil {
		writeBridgeErr(w, http.StatusBadRequest, err)
		return
	}
	if b.cfg.TestRule == nil {
		writeBridgeErr(w, http.StatusServiceUnavailable, errors.New("test rule handler unavailable"))
		return
	}
	res, err := b.cfg.TestRule(r.Context(), req.Space, req.Input)
	if err != nil {
		writeBridgeErr(w, http.StatusBadRequest, err)
		return
	}
	writeBridgeJSON(w, http.StatusOK, map[string]any{"ok": true, "result": res})
}

func (b *bridgeServer) handleConnectAgent(w http.ResponseWriter, r *http.Request) {
	var req struct {
		AgentID string `json:"agentId"`
	}
	_ = json.NewDecoder(io.LimitReader(r.Body, 8192)).Decode(&req)
	if b.cfg.ConnectAgent == nil {
		writeBridgeErr(w, http.StatusServiceUnavailable, errors.New("connect agent handler unavailable"))
		return
	}
	detail, err := b.cfg.ConnectAgent(r.Context(), req.AgentID)
	if err != nil {
		writeBridgeErr(w, http.StatusBadRequest, err)
		return
	}
	writeBridgeJSON(w, http.StatusOK, map[string]any{"ok": true, "detail": detail})
}

func (b *bridgeServer) handleProofAction(w http.ResponseWriter, r *http.Request) {
	var req struct {
		CopyPR bool   `json:"copyPr"`
		Space  string `json:"space"`
	}
	_ = json.NewDecoder(io.LimitReader(r.Body, 8192)).Decode(&req)
	if req.CopyPR {
		if b.cfg.CopyPRProof == nil {
			writeBridgeErr(w, http.StatusServiceUnavailable, errors.New("PR proof handler unavailable"))
			return
		}
		detail, err := b.cfg.CopyPRProof(r.Context(), req.Space)
		if err != nil {
			writeBridgeErr(w, http.StatusBadRequest, err)
			return
		}
		writeBridgeJSON(w, http.StatusOK, map[string]any{"ok": true, "detail": detail})
		return
	}
	if b.cfg.OpenProofCard == nil {
		writeBridgeErr(w, http.StatusServiceUnavailable, errors.New("proof handler unavailable"))
		return
	}
	detail, err := b.cfg.OpenProofCard(r.Context())
	if err != nil {
		writeBridgeErr(w, http.StatusBadRequest, err)
		return
	}
	writeBridgeJSON(w, http.StatusOK, map[string]any{"ok": true, "detail": detail})
}

func (b *bridgeServer) handleHandoffAction(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Space string `json:"space"`
	}
	_ = json.NewDecoder(io.LimitReader(r.Body, 8192)).Decode(&req)
	if b.cfg.CopyHandoffSpace == nil {
		writeBridgeErr(w, http.StatusServiceUnavailable, errors.New("handoff handler unavailable"))
		return
	}
	detail, err := b.cfg.CopyHandoffSpace(r.Context(), req.Space)
	if err != nil {
		writeBridgeErr(w, http.StatusBadRequest, err)
		return
	}
	writeBridgeJSON(w, http.StatusOK, map[string]any{"ok": true, "detail": detail})
}

func (b *bridgeServer) handleExportMarkdown(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Space  string `json:"space"`
		OutDir string `json:"outDir"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 8192)).Decode(&req); err != nil {
		writeBridgeErr(w, http.StatusBadRequest, err)
		return
	}
	if b.cfg.ExportMarkdown == nil {
		writeBridgeErr(w, http.StatusServiceUnavailable, errors.New("export handler unavailable"))
		return
	}
	outDir := strings.TrimSpace(req.OutDir)
	if outDir == "" {
		home, _ := os.UserHomeDir()
		outDir = filepath.Join(home, "Nektar-Markdown", filepath.Base(strings.TrimSpace(req.Space)))
	}
	detail, err := b.cfg.ExportMarkdown(r.Context(), req.Space, outDir)
	if err != nil {
		writeBridgeErr(w, http.StatusBadRequest, err)
		return
	}
	writeBridgeJSON(w, http.StatusOK, map[string]any{"ok": true, "detail": detail, "outDir": outDir})
}

func (b *bridgeServer) handleVerify(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Input string `json:"input"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 4<<20)).Decode(&req); err != nil {
		writeBridgeErr(w, http.StatusBadRequest, err)
		return
	}
	if b.cfg.VerifyToken == nil {
		writeBridgeErr(w, http.StatusServiceUnavailable, errors.New("verify handler unavailable"))
		return
	}
	out, err := b.cfg.VerifyToken(r.Context(), strings.TrimSpace(req.Input))
	if err != nil {
		writeBridgeJSON(w, http.StatusOK, map[string]any{"ok": false, "verdict": "red", "detail": err.Error()})
		return
	}
	writeBridgeJSON(w, http.StatusOK, map[string]any{"ok": true, "verdict": "green", "detail": out})
}

func (b *bridgeServer) handleStartEngines(w http.ResponseWriter, r *http.Request) {
	if b.cfg.StartEngines == nil {
		writeBridgeErr(w, http.StatusServiceUnavailable, errors.New("start handler unavailable"))
		return
	}
	b.mu.Lock()
	b.booting = true
	b.bootErr = ""
	b.mu.Unlock()
	detail, err := b.cfg.StartEngines(r.Context())
	b.mu.Lock()
	b.booting = false
	if err != nil {
		b.bootErr = err.Error()
	}
	b.mu.Unlock()
	if err != nil {
		writeBridgeErr(w, http.StatusBadGateway, err)
		return
	}
	writeBridgeJSON(w, http.StatusOK, map[string]any{"ok": true, "detail": detail})
}

func (b *bridgeServer) handleStopEngines(w http.ResponseWriter, r *http.Request) {
	var detail string
	if b.cfg.StopEngines != nil {
		var err error
		detail, err = b.cfg.StopEngines(r.Context())
		if err != nil {
			writeBridgeErr(w, http.StatusBadGateway, err)
			return
		}
	}
	writeBridgeJSON(w, http.StatusOK, map[string]any{"ok": true, "detail": detail})
	b.mu.RLock()
	qFn := b.onQuitFn
	b.mu.RUnlock()
	if qFn != nil {
		go func() {
			time.Sleep(150 * time.Millisecond)
			qFn()
		}()
	}
}

func (b *bridgeServer) handleProxyJudge(w http.ResponseWriter, r *http.Request) {
	ep := b.resolveEndpoints()
	rel := strings.TrimPrefix(r.URL.EscapedPath(), "/api/judge")
	b.proxyLoopback(w, r, ep.JudgeURL, ep.JudgeToken, rel, false)
}

func (b *bridgeServer) handleProxyMemory(w http.ResponseWriter, r *http.Request) {
	ep := b.resolveEndpoints()
	rel := strings.TrimPrefix(r.URL.EscapedPath(), "/api/memory")
	b.proxyLoopback(w, r, ep.MemoryURL, ep.MemoryToken, rel, rel == "/events")
}

func (b *bridgeServer) resolveEndpoints() Endpoints {
	if b.cfg.ResolveEndpoints != nil {
		return b.cfg.ResolveEndpoints()
	}
	return Endpoints{JudgeURL: "http://127.0.0.1:18420", MemoryURL: "http://127.0.0.1:18422"}
}

func (b *bridgeServer) proxyLoopback(w http.ResponseWriter, r *http.Request, baseURL, token, relPath string, isSSE bool) {
	base := strings.TrimRight(strings.TrimSpace(baseURL), "/")
	if !strings.HasPrefix(base, "http://127.0.0.1:") && !strings.HasPrefix(base, "http://localhost:") {
		writeBridgeErr(w, http.StatusBadGateway, fmt.Errorf("refusing non-loopback upstream %q", base))
		return
	}
	if !strings.HasPrefix(relPath, "/") {
		relPath = "/" + relPath
	}
	target := base + relPath
	if rq := r.URL.RawQuery; rq != "" && !isSSE {
		target += "?" + rq
	}
	var bodyReader io.Reader
	if r.Body != nil && r.Body != http.NoBody {
		raw, err := io.ReadAll(io.LimitReader(r.Body, 16<<20))
		if err != nil {
			writeBridgeErr(w, http.StatusBadRequest, err)
			return
		}
		bodyReader = bytes.NewReader(raw)
	}
	upReq, err := http.NewRequestWithContext(r.Context(), r.Method, target, bodyReader) //nolint:gosec // G704: strictly loopback daemon URL enforced above
	if err != nil {
		writeBridgeErr(w, http.StatusBadRequest, err)
		return
	}
	applyUpstreamHeaders(upReq, r, token)
	cli := b.httpClient
	if isSSE {
		cli = b.streamCli
	}
	resp, err := cli.Do(upReq) //nolint:gosec // G704: strictly loopback daemon URL enforced above
	if err != nil {
		writeBridgeJSON(w, http.StatusServiceUnavailable, map[string]any{"ok": false, "offline": true, "error": "daemon offline"})
		return
	}
	defer func() { _ = resp.Body.Close() }()
	for _, hdr := range []string{"Content-Type", "Content-Disposition"} {
		if v := resp.Header.Get(hdr); v != "" {
			w.Header().Set(hdr, v)
		}
	}
	w.WriteHeader(resp.StatusCode)
	if isSSE {
		streamSSEResponse(w, resp.Body)
		return
	}
	_, _ = io.Copy(w, io.LimitReader(resp.Body, 32<<20))
}

func applyUpstreamHeaders(upReq, r *http.Request, token string) {
	if ct := r.Header.Get("Content-Type"); ct != "" {
		upReq.Header.Set("Content-Type", ct)
	} else if r.Method == http.MethodPost || r.Method == http.MethodPut || r.Method == http.MethodDelete {
		upReq.Header.Set("Content-Type", "application/json")
	}
	if token != "" {
		upReq.Header.Set("Authorization", "Bearer "+token)
	}
}

func streamSSEResponse(w http.ResponseWriter, body io.Reader) {
	flusher, _ := w.(http.Flusher)
	buf := make([]byte, 4096)
	for {
		n, rErr := body.Read(buf)
		if n > 0 {
			_, _ = w.Write(buf[:n])
			if flusher != nil {
				flusher.Flush()
			}
		}
		if rErr != nil {
			return
		}
	}
}

func writeBridgeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}

func writeBridgeErr(w http.ResponseWriter, code int, err error) {
	writeBridgeJSON(w, code, map[string]any{"ok": false, "error": err.Error()})
}
