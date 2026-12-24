package server

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/kryptokrates/nektar-core/chain"
	"github.com/kryptokrates/nektar-core/discovery"
	"github.com/kryptokrates/nektar/internal/promscrape"

	"github.com/kryptokrates/nektar-core/protocol"
	"github.com/kryptokrates/nektar-core/sysutil"
)

const (
	hubMetricsTokensKVKey   = "ui.hub_metrics_tokens.v1"
	hubMetricsScrapeTimeout = 4 * time.Second
	maxHubMetricsBodyBytes  = 512 << 10
)

type metricsSummaryResponse struct {
	OK          bool                     `json:"ok"`
	GeneratedAt int64                    `json:"generatedAt"`
	Local       promscrape.LocalSnapshot `json:"local"`
	Hubs        []promscrape.HubSnapshot `json:"hubs"`
}

type setHubMetricsTokenReq struct {
	URL   string `json:"url"`
	Token string `json:"token"`
}

func (a *App) handleMetricsSummary(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 6*time.Second)
	defer cancel()

	rawLocal := string(a.buildMetricsPayload(ctx))
	localSnap := promscrape.ParseLocalSnapshot(rawLocal, a.currentNetworkName())
	hubURLs := a.metricsHubTargets()
	tokens := a.loadHubMetricsTokens(ctx)
	hubSnaps := a.scrapeHubMetricsConcurrent(ctx, hubURLs, tokens)

	writeJSON(w, http.StatusOK, metricsSummaryResponse{
		OK:          true,
		GeneratedAt: time.Now().Unix(),
		Local:       localSnap,
		Hubs:        hubSnaps,
	})
}

func (a *App) handleSetHubMetricsToken(w http.ResponseWriter, r *http.Request) {
	var req setHubMetricsTokenReq
	if err := json.NewDecoder(io.LimitReader(r.Body, 16<<10)).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid JSON body"})
		return
	}
	normURL, ok := normalizeHubOriginURL(req.URL)
	if !ok {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "valid http(s) hub origin URL required"})
		return
	}
	if err := a.saveHubMetricsToken(r.Context(), normURL, strings.TrimSpace(req.Token)); err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":              true,
		"url":             normURL,
		"tokenConfigured": strings.TrimSpace(req.Token) != "",
	})
}

func (a *App) currentNetworkName() string {
	if a.mem != nil && a.mem.Chain() != nil && a.mem.Chain().Network() != "" {
		return protocol.NormalizeNetwork(a.mem.Chain().Network())
	}
	return "testnet"
}

func (a *App) metricsHubTargets() []string {
	var raw []string
	if a.disc != nil {
		raw = append(raw, a.disc.ActiveHosts()...)
	}
	if len(raw) == 0 {
		switch a.currentNetworkName() {
		case "main":
			raw = []string{"https://overlay.nektar.run", "https://overlay2.nektar.run"}
		case "testnet":
			raw = []string{"https://testnet.nektar.run"}
		}
	}
	seen := make(map[string]struct{}, len(raw))
	out := make([]string, 0, len(raw))
	for _, u := range raw {
		norm, ok := normalizeHubOriginURL(u)
		if !ok {
			continue
		}
		if _, dup := seen[norm]; dup {
			continue
		}
		seen[norm] = struct{}{}
		out = append(out, norm)
	}
	return out
}

func normalizeHubOriginURL(raw string) (string, bool) {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.Host == "" || (u.Scheme != "https" && u.Scheme != "http") {
		return "", false
	}
	return strings.ToLower(u.Scheme) + "://" + strings.ToLower(u.Host), true
}

func (a *App) loadHubMetricsTokens(ctx context.Context) map[string]string {
	out := make(map[string]string)
	if tok := strings.TrimSpace(os.Getenv("OVERLAY_METRICS_TOKEN")); tok != "" {
		out["https://overlay.nektar.run"] = tok
		out["*"] = tok
	}
	if tok := strings.TrimSpace(os.Getenv("OVERLAY2_METRICS_TOKEN")); tok != "" {
		out["https://overlay2.nektar.run"] = tok
	}
	if a.mem == nil || a.mem.DB() == nil {
		return out
	}
	stored, ok, err := a.mem.DB().GetKV(hubMetricsTokensKVKey)
	if err != nil || !ok || strings.TrimSpace(stored) == "" {
		return out
	}
	var kvMap map[string]string
	if json.Unmarshal([]byte(stored), &kvMap) != nil {
		return out
	}
	for k, v := range kvMap {
		dec := a.decryptStoredHubToken(ctx, v)
		if dec != "" {
			out[k] = dec
		}
	}
	return out
}

func (a *App) saveHubMetricsToken(ctx context.Context, hubURL, token string) error {
	if a.mem == nil || a.mem.DB() == nil {
		return nil
	}
	kvMap := make(map[string]string)
	if stored, ok, err := a.mem.DB().GetKV(hubMetricsTokensKVKey); err == nil && ok && stored != "" {
		_ = json.Unmarshal([]byte(stored), &kvMap)
	}
	if token == "" {
		delete(kvMap, hubURL)
	} else {
		kvMap[hubURL] = a.encryptStoredHubToken(ctx, token)
	}
	raw, err := json.Marshal(kvMap)
	if err != nil {
		return err
	}
	return a.mem.DB().SetKV(hubMetricsTokensKVKey, string(raw))
}

func (a *App) encryptStoredHubToken(ctx context.Context, plain string) string {
	if a.mem != nil && a.mem.Chain() != nil {
		if enc, err := a.mem.Chain().EncryptAtRest(ctx, "nektar-hub-metrics-token", []byte(plain)); err == nil && len(enc) > 0 {
			return "enc:" + base64.StdEncoding.EncodeToString(enc)
		}
	}
	return "raw:" + base64.StdEncoding.EncodeToString([]byte(plain))
}

func (a *App) decryptStoredHubToken(ctx context.Context, val string) string {
	if b64, ok := strings.CutPrefix(val, "enc:"); ok {
		ct, err := base64.StdEncoding.DecodeString(b64)
		if err == nil && a.mem != nil && a.mem.Chain() != nil {
			if pt, dErr := a.mem.Chain().DecryptAtRest(ctx, "nektar-hub-metrics-token", ct); dErr == nil {
				return strings.TrimSpace(string(pt))
			}
		}
		return ""
	}
	if b64, ok := strings.CutPrefix(val, "raw:"); ok {
		pt, err := base64.StdEncoding.DecodeString(b64)
		if err == nil {
			return strings.TrimSpace(string(pt))
		}
	}
	return ""
}

func (a *App) scrapeHubMetricsConcurrent(ctx context.Context, urls []string, tokens map[string]string) []promscrape.HubSnapshot {
	if len(urls) == 0 {
		return nil
	}
	client := sysutil.SafeHTTPClientForNetwork(a.currentNetworkName(), hubMetricsScrapeTimeout)
	var port *chain.Port
	if a.mem != nil {
		port = a.mem.Chain()
	}
	out := make([]promscrape.HubSnapshot, len(urls))
	var wg sync.WaitGroup
	for i, u := range urls {
		wg.Add(1)
		go func(idx int, base string) {
			defer wg.Done()
			tok := tokens[base]
			if tok == "" {
				tok = tokens["*"]
			}
			out[idx] = scrapeSingleHub(ctx, port, client, base, tok)
		}(i, u)
	}
	wg.Wait()
	return out
}

func scrapeSingleHub(ctx context.Context, port *chain.Port, client *http.Client, baseURL, token string) promscrape.HubSnapshot {
	snap := promscrape.HubSnapshot{
		URL:             baseURL,
		Status:          "offline",
		TokenConfigured: token != "",
		MetricsStatus:   "no_token",
	}
	fetchHubReadyz(ctx, client, baseURL, &snap)
	if !snap.Reachable {
		return snap
	}
	if token != "" {
		fetchHubPromMetrics(ctx, client, baseURL, token, &snap)
		return snap
	}
	if port != nil && port.WalletInterface() != nil {
		fetchHubPromMetricsBRC104(ctx, port, client, baseURL, &snap)
	}
	return snap
}

func fetchHubReadyz(ctx context.Context, client *http.Client, baseURL string, snap *promscrape.HubSnapshot) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, baseURL+"/readyz", nil)
	if err != nil {
		return
	}
	t0 := time.Now()
	resp, err := client.Do(req)
	if err != nil {
		return
	}
	defer func() { _ = resp.Body.Close() }()
	snap.LatencyMs = max(time.Since(t0).Milliseconds(), 1)
	if resp.StatusCode != http.StatusOK {
		snap.Status = "http_" + strconv.Itoa(resp.StatusCode)
		return
	}
	var rz struct {
		Status         string `json:"status"`
		Version        string `json:"version"`
		Network        string `json:"network"`
		GASPPeers      int    `json:"gaspPeers"`
		GASPLagSeconds int64  `json:"gaspLagSeconds"`
		GASPSyncErrors int64  `json:"gaspSyncErrors"`
		SSESubscribers int    `json:"sseSubscribers"`
		Topics         int    `json:"topics"`
		Lookups        int    `json:"lookups"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 64<<10)).Decode(&rz); err != nil {
		return
	}
	snap.Reachable = true
	snap.Status = rz.Status
	snap.Version = rz.Version
	snap.Network = rz.Network
	snap.GASPPeers = rz.GASPPeers
	snap.GASPLagSeconds = rz.GASPLagSeconds
	snap.GASPSyncErrors = rz.GASPSyncErrors
	snap.SSESubscribers = rz.SSESubscribers
	snap.Topics = rz.Topics
	snap.Lookups = rz.Lookups
}

func fetchHubPromMetrics(ctx context.Context, client *http.Client, baseURL, token string, snap *promscrape.HubSnapshot) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, baseURL+"/metrics", nil)
	if err != nil {
		snap.MetricsStatus = "error"
		snap.MetricsError = err.Error()
		return
	}
	req.Header.Set("Authorization", "Bearer "+token)
	resp, err := client.Do(req)
	if err != nil {
		snap.MetricsStatus = "error"
		snap.MetricsError = err.Error()
		return
	}
	defer func() { _ = resp.Body.Close() }()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, maxHubMetricsBodyBytes))
	if resp.StatusCode == http.StatusForbidden || resp.StatusCode == http.StatusUnauthorized {
		snap.MetricsStatus = "forbidden"
		snap.MetricsError = "Bearer token rejected (HTTP " + strconv.Itoa(resp.StatusCode) + ")"
		return
	}
	if resp.StatusCode != http.StatusOK {
		snap.MetricsStatus = "error"
		snap.MetricsError = "HTTP " + strconv.Itoa(resp.StatusCode)
		return
	}
	promscrape.ApplyHubSamples(string(raw), snap)
}

func fetchHubPromMetricsBRC104(ctx context.Context, port *chain.Port, client *http.Client, baseURL string, snap *promscrape.HubSnapshot) {
	resp, _, err := discovery.FetchWithBRC104And105Detailed(
		ctx,
		port,
		client,
		nil,
		nil,
		"hub_metrics",
		http.MethodGet,
		baseURL+"/metrics",
		nil,
		nil,
	)
	if err != nil || resp == nil {
		return
	}
	defer func() { _ = resp.Body.Close() }()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, maxHubMetricsBodyBytes))
	if resp.StatusCode != http.StatusOK {
		return
	}
	promscrape.ApplyHubSamples(string(raw), snap)
}
