package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/kryptokrates/nektar-core/sysutil"
	"github.com/kryptokrates/nektar-frontend/localapp"
)

// CanaryHubResult reports live health, manifest, and BRC-24 lookup latency for one Hub.
type CanaryHubResult struct {
	URL         string   `json:"url"`
	ReadyOK     bool     `json:"readyOk"`
	ManifestOK  bool     `json:"manifestOk"`
	LookupOK    bool     `json:"lookupOk"`
	TopicCount  int      `json:"topicCount"`
	LatencyMs   int64    `json:"latencyMs"`
	LookupP95Ms int64    `json:"lookupP95Ms"`
	Errors      []string `json:"errors,omitempty"`
}

// CanaryReport summarizes a multi-Hub smoke and topic-parity check.
type CanaryReport struct {
	OK           bool              `json:"ok"`
	CheckedAtUTC string            `json:"checkedAtUtc"`
	Hubs         []CanaryHubResult `json:"hubs"`
	ParityOK     bool              `json:"parityOk"`
	ParityNote   string            `json:"parityNote,omitempty"`
}

// LocalAppHubHostDeps wires local CLI/runtime dependencies into the desktop UI Hub bridge.
type LocalAppHubHostDeps struct {
	Network    string
	HubDir     string
	DenyPath   string
	DenyRules  func() any
	DenyAdd    func(entry, reason string, blind bool) (string, error)
	DenyRemove func(entry string) error
	RunSelfCLI func(ctx context.Context, args ...string) ([]byte, error)
}

type hubModerateReq struct {
	op     string
	entry  string
	reason string
	hubURL string
	blind  bool
}

// RunCanaryReport executes live /readyz, /manifest.json, and /lookup probes across urls.
func RunCanaryReport(ctx context.Context, urls []string, probes int, timeout time.Duration) CanaryReport {
	if probes < 1 {
		probes = 1
	}
	if timeout < 2*time.Second {
		timeout = 2 * time.Second
	}
	client := sysutil.SafeHTTPClient(sysutil.SafeHTTPOpts{
		Timeout:      timeout,
		AllowPrivate: true,
	})
	rep := CanaryReport{
		OK:           true,
		CheckedAtUTC: time.Now().UTC().Format(time.RFC3339),
		ParityOK:     true,
	}
	for _, base := range urls {
		res := ProbeCanaryHub(ctx, client, base, probes)
		if !res.ReadyOK || !res.ManifestOK || !res.LookupOK {
			rep.OK = false
		}
		rep.Hubs = append(rep.Hubs, res)
	}
	if len(rep.Hubs) >= 2 {
		baseTopics := rep.Hubs[0].TopicCount
		for _, h := range rep.Hubs[1:] {
			diff := baseTopics - h.TopicCount
			if diff < 0 {
				diff = -diff
			}
			if diff > 16 {
				rep.ParityOK = false
				rep.ParityNote = fmt.Sprintf("topic count divergence >16 between %s (%d) and %s (%d)",
					rep.Hubs[0].URL, baseTopics, h.URL, h.TopicCount)
			}
		}
	}
	return rep
}

// ProbeCanaryHub probes one bare-origin Hub URL for /readyz, /manifest.json, /listTopicManagers, and /lookup.
func ProbeCanaryHub(ctx context.Context, client *http.Client, base string, probes int) CanaryHubResult {
	res := CanaryHubResult{URL: base}
	t0 := time.Now()
	probeHubReadyz(ctx, client, base, &res)
	res.LatencyMs = time.Since(t0).Milliseconds()
	probeHubManifest(ctx, client, base, &res)
	res.TopicCount = probeHubTopicCount(ctx, client, base)
	probeHubLookupP95(ctx, client, base, probes, &res)
	return res
}

func probeHubReadyz(ctx context.Context, client *http.Client, base string, res *CanaryHubResult) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, base+"/readyz", nil)
	if err != nil {
		return
	}
	resp, rErr := client.Do(req) //nolint:gosec // client is sysutil.SafeHTTPClient
	if rErr != nil {
		res.Errors = append(res.Errors, "readyz: "+rErr.Error())
		return
	}
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 8<<10))
	_ = resp.Body.Close()
	if resp.StatusCode == http.StatusOK {
		res.ReadyOK = true
		return
	}
	res.Errors = append(res.Errors, fmt.Sprintf("readyz HTTP %d", resp.StatusCode))
}

func probeHubManifest(ctx context.Context, client *http.Client, base string, res *CanaryHubResult) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, base+"/manifest.json", nil)
	if err != nil {
		return
	}
	resp, rErr := client.Do(req) //nolint:gosec // client is sysutil.SafeHTTPClient
	if rErr != nil {
		res.Errors = append(res.Errors, "manifest: "+rErr.Error())
		return
	}
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 256<<10))
	_ = resp.Body.Close()
	var m map[string]any
	if resp.StatusCode == http.StatusOK && json.Unmarshal(raw, &m) == nil {
		res.ManifestOK = true
		return
	}
	res.Errors = append(res.Errors, fmt.Sprintf("manifest HTTP %d", resp.StatusCode))
}

func probeHubTopicCount(ctx context.Context, client *http.Client, base string) int {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, base+"/listTopicManagers", nil)
	if err != nil {
		return 0
	}
	resp, rErr := client.Do(req) //nolint:gosec // client is sysutil.SafeHTTPClient
	if rErr != nil {
		return 0
	}
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 256<<10))
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return 0
	}
	var m map[string]any
	if json.Unmarshal(raw, &m) != nil {
		return 0
	}
	return len(m)
}

func probeHubLookupP95(ctx context.Context, client *http.Client, base string, probes int, res *CanaryHubResult) {
	body := []byte(`{"service":"ls_nektar","query":{"kind":"offer","limit":5}}`)
	var latencies []int64
	okCount := 0
	for range probes {
		lt0 := time.Now()
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, base+"/lookup", bytes.NewReader(body))
		if err != nil {
			continue
		}
		req.Header.Set("Content-Type", "application/json")
		resp, rErr := client.Do(req) //nolint:gosec // client is sysutil.SafeHTTPClient
		latencies = append(latencies, time.Since(lt0).Milliseconds())
		if rErr != nil {
			res.Errors = append(res.Errors, "lookup: "+rErr.Error())
			continue
		}
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 512<<10))
		_ = resp.Body.Close()
		if resp.StatusCode == http.StatusOK {
			okCount++
		} else {
			res.Errors = append(res.Errors, fmt.Sprintf("lookup HTTP %d", resp.StatusCode))
		}
	}
	res.LookupOK = okCount == probes
	if len(latencies) > 0 {
		slices.Sort(latencies)
		p95Idx := min(int(float64(len(latencies)-1)*0.95), len(latencies)-1)
		res.LookupP95Ms = latencies[p95Idx]
	}
}

// ReadHubEnvPort extracts NEKTAR_HUB_PORT or NEKTAR_HTTP_PORT from <dir>/.env (default "18421").
func ReadHubEnvPort(dir string) string {
	raw, err := os.ReadFile(filepath.Join(dir, ".env")) //nolint:gosec // operator-owned ~/.nektar-hub/.env
	if err != nil {
		return "18421"
	}
	for ln := range strings.SplitSeq(string(raw), "\n") {
		k, v, ok := strings.Cut(strings.TrimSpace(ln), "=")
		v = strings.TrimSpace(v)
		if ok && (k == "NEKTAR_HUB_PORT" || k == "NEKTAR_HTTP_PORT") && v != "" {
			if _, pErr := strconv.Atoi(v); pErr == nil {
				return v
			}
		}
	}
	return "18421"
}

// BuildLocalAppHubHost creates the desktop host callbacks for Hub canary checks, local self-hosting, and moderation.
func BuildLocalAppHubHost(deps LocalAppHubHostDeps) *localapp.HubHost {
	return &localapp.HubHost{
		Canary: func(ctx context.Context, hubsCSV string) (any, error) {
			return execLocalAppHubCanary(ctx, deps.Network, hubsCSV)
		},
		LocalOp: func(ctx context.Context, op, port, domain string) (map[string]any, error) {
			return execLocalAppSelfHostedHub(ctx, deps, op, port, domain)
		},
		Moderate: func(ctx context.Context, op, entry, reason, hubURL string, blind bool) (map[string]any, error) {
			return execLocalAppHubModerate(ctx, deps, hubModerateReq{
				op:     op,
				entry:  entry,
				reason: reason,
				hubURL: hubURL,
				blind:  blind,
			})
		},
	}
}

func execLocalAppHubCanary(ctx context.Context, effNet, hubsCSV string) (any, error) {
	var urls []string
	for part := range strings.SplitSeq(hubsCSV, ",") {
		u := strings.TrimRight(strings.TrimSpace(part), "/")
		if u != "" {
			urls = append(urls, u)
		}
	}
	if len(urls) == 0 {
		if strings.EqualFold(effNet, "testnet") || strings.EqualFold(effNet, "test") {
			urls = []string{"https://testnet.nektar.run"}
		} else {
			urls = []string{"https://overlay.nektar.run", "https://overlay2.nektar.run"}
		}
	}
	pCtx, cancel := context.WithTimeout(ctx, 12*time.Second)
	defer cancel()
	return RunCanaryReport(pCtx, urls, 2, 10*time.Second), nil
}

func execLocalAppSelfHostedHub(ctx context.Context, deps LocalAppHubHostDeps, op, port, domain string) (map[string]any, error) {
	dir := deps.HubDir
	switch op {
	case "status":
		return inspectLocalSelfHostedHubStatus(ctx, dir), nil
	case "up":
		return execLocalAppHubUp(ctx, deps, port, domain)
	case "down":
		if deps.RunSelfCLI == nil {
			return nil, errors.New("self CLI runner unavailable")
		}
		out, err := deps.RunSelfCLI(ctx, "hub", "down")
		if err != nil {
			return nil, err
		}
		st := inspectLocalSelfHostedHubStatus(ctx, dir)
		st["detail"] = strings.TrimSpace(string(out))
		return st, nil
	case "logs":
		return readLocalSelfHostedHubLogs(dir)
	default:
		return nil, fmt.Errorf("unknown local hub operation %q", op)
	}
}

func execLocalAppHubUp(ctx context.Context, deps LocalAppHubHostDeps, port, domain string) (map[string]any, error) {
	if deps.RunSelfCLI == nil {
		return nil, errors.New("self CLI runner unavailable")
	}
	hubPort := strings.TrimSpace(port)
	if hubPort == "" {
		hubPort = ReadHubEnvPort(deps.HubDir)
	}
	args := []string{"hub", "up", "--native", "--port", hubPort}
	if strings.EqualFold(deps.Network, "testnet") || strings.EqualFold(deps.Network, "test") {
		args = append(args, "--testnet")
	} else {
		args = append(args, "--mainnet")
	}
	if cleanDom := strings.TrimSpace(domain); cleanDom != "" {
		args = append(args, "--domain", cleanDom)
	}
	out, err := deps.RunSelfCLI(ctx, args...)
	if err != nil {
		return nil, err
	}
	st := inspectLocalSelfHostedHubStatus(ctx, deps.HubDir)
	st["detail"] = strings.TrimSpace(string(out))
	return st, nil
}

func readLocalSelfHostedHubLogs(dir string) (map[string]any, error) {
	logPath := filepath.Join(dir, "hub.log")
	raw, err := os.ReadFile(logPath) //nolint:gosec // operator-owned ~/.nektar-hub/hub.log
	if errors.Is(err, os.ErrNotExist) {
		return map[string]any{"ok": true, "dir": dir, "logs": ""}, nil
	}
	if err != nil {
		return nil, err
	}
	if len(raw) > 12288 {
		raw = raw[len(raw)-12288:]
	}
	return map[string]any{"ok": true, "dir": dir, "logs": string(raw)}, nil
}

func inspectLocalSelfHostedHubStatus(ctx context.Context, dir string) map[string]any {
	port := ReadHubEnvPort(dir)
	_, hasCompose := os.Stat(filepath.Join(dir, "compose.yaml"))
	_, hasService := os.Stat(filepath.Join(dir, "nektar-hub.service"))
	_, hasEnv := os.Stat(filepath.Join(dir, ".env"))
	configured := hasCompose == nil || hasService == nil || hasEnv == nil
	baseURL := "http://127.0.0.1:" + port
	running, readyz := probeLoopbackHubReadyz(ctx, baseURL)
	return map[string]any{
		"ok":         true,
		"dir":        dir,
		"port":       port,
		"url":        baseURL,
		"configured": configured,
		"running":    running,
		"readyz":     readyz,
	}
}

func probeLoopbackHubReadyz(ctx context.Context, baseURL string) (bool, map[string]any) {
	sCtx, cancel := context.WithTimeout(ctx, 1500*time.Millisecond)
	defer cancel()
	req, err := http.NewRequestWithContext(sCtx, http.MethodGet, baseURL+"/readyz", nil)
	if err != nil {
		return false, nil
	}
	resp, rErr := (&http.Client{Timeout: 1500 * time.Millisecond}).Do(req) //nolint:gosec // strictly 127.0.0.1:<port>/readyz
	if rErr != nil {
		return false, nil
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return false, nil
	}
	var readyz map[string]any
	_ = json.NewDecoder(io.LimitReader(resp.Body, 32<<10)).Decode(&readyz)
	return true, readyz
}

func execLocalAppHubModerate(ctx context.Context, deps LocalAppHubHostDeps, req hubModerateReq) (map[string]any, error) {
	if deps.DenyRules == nil || deps.DenyAdd == nil || deps.DenyRemove == nil {
		return nil, errors.New("hub moderation store unavailable")
	}
	path := deps.DenyPath
	switch req.op {
	case "list":
		return map[string]any{"ok": true, "denyFile": path, "rules": deps.DenyRules()}, nil
	case "block", "tombstone":
		if req.entry == "" {
			return nil, errors.New("entry (<kind:value>) is required")
		}
		reason := req.reason
		if reason == "" {
			reason = "unavailable for operator policy reasons"
		}
		stored, err := deps.DenyAdd(req.entry, reason, req.blind)
		if err != nil {
			return nil, err
		}
		purgedLive := false
		if req.op == "tombstone" {
			targetHub := req.hubURL
			if targetHub == "" {
				targetHub = "http://127.0.0.1:" + ReadHubEnvPort(deps.HubDir)
			}
			purgedLive = purgeLoopbackHubTombstone(ctx, targetHub, req)
		}
		return map[string]any{
			"ok":         true,
			"entry":      stored,
			"tombstone":  req.op == "tombstone",
			"purgedLive": purgedLive,
			"denyFile":   path,
			"rules":      deps.DenyRules(),
		}, nil
	case "unblock":
		if req.entry == "" {
			return nil, errors.New("entry is required")
		}
		if err := deps.DenyRemove(req.entry); err != nil {
			return nil, err
		}
		return map[string]any{"ok": true, "denyFile": path, "rules": deps.DenyRules()}, nil
	default:
		return nil, fmt.Errorf("unknown moderation operation %q", req.op)
	}
}

func purgeLoopbackHubTombstone(ctx context.Context, targetHub string, req hubModerateReq) bool {
	if !sysutil.IsLoopbackEndpointURL(targetHub) {
		return false
	}
	reason := req.reason
	if reason == "" {
		reason = "unavailable for operator policy reasons"
	}
	payload, err := json.Marshal(map[string]any{"entry": req.entry, "reason": reason, "blind": req.blind})
	if err != nil {
		return false
	}
	tCtx, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()
	httpReq, err := http.NewRequestWithContext(tCtx, http.MethodPost, strings.TrimRight(targetHub, "/")+"/admin/tombstone", bytes.NewReader(payload))
	if err != nil {
		return false
	}
	httpReq.Header.Set("Content-Type", "application/json")
	resp, err := (&http.Client{Timeout: 4 * time.Second}).Do(httpReq) //nolint:gosec // loopback-verified above
	if err != nil {
		return false
	}
	_, _ = io.Copy(io.Discard, resp.Body)
	_ = resp.Body.Close()
	return resp.StatusCode == http.StatusOK
}
