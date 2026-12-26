package connprobe

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"
)

const (
	activeTurnWindowMs  = 15 * 1000
	idleSessionWindowMs = 15 * 60 * 1000
	recentCallWindowMs  = 24 * 60 * 60 * 1000
)

func parseHTTPProbeOptions(r *http.Request) (cid string, probe bool) {
	probe = r.Method == http.MethodPost || r.URL.Query().Get("probe") == "1"
	cid = strings.TrimSpace(r.URL.Query().Get("client"))
	if r.Body == nil || r.Body == http.NoBody {
		return cid, probe
	}
	var body struct {
		ClientID string `json:"clientId"`
		Probe    *bool  `json:"probe"`
	}
	if json.NewDecoder(io.LimitReader(r.Body, 4096)).Decode(&body) != nil {
		return cid, probe
	}
	if s := strings.TrimSpace(body.ClientID); s != "" {
		cid = s
	}
	if body.Probe != nil {
		probe = *body.Probe
	}
	return cid, probe
}

// NewHTTPConnectionsHandler returns an HTTP handler serving GET /v1/connections and POST /v1/connections/test
// with runtime DataDir/Network options injected from the live server.
func NewHTTPConnectionsHandler(baseOptsFn func(*http.Request) Options) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var opts Options
		if baseOptsFn != nil {
			opts = baseOptsFn(r)
		}
		cid, probe := parseHTTPProbeOptions(r)
		opts.ClientID = cid
		opts.Probe = probe
		records := Run(r.Context(), opts)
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
}

// HandleHTTPConnections serves GET /v1/connections (?probe=1&client=<id>) and POST /v1/connections/test.
func HandleHTTPConnections(w http.ResponseWriter, r *http.Request) {
	NewHTTPConnectionsHandler(nil).ServeHTTP(w, r)
}

// ResolveCompanionEndpoint resolves the active loopback nektar-memory companion URL and HTTP bearer token
// across Mainnet (:18422), Testnet (:18432), and custom <dataDir>/memory directories.
func ResolveCompanionEndpoint(home, dataDir, network, explicitURL, explicitToken string) (baseURL, token string) {
	normNet := strings.ToLower(strings.TrimSpace(network))
	isTestnet := normNet == "testnet" || normNet == "test"

	base := strings.TrimRight(strings.TrimSpace(explicitURL), "/")
	if base == "" {
		base = strings.TrimRight(strings.TrimSpace(os.Getenv("NEKTAR_MEMORY_URL")), "/")
	}
	if base == "" {
		if isTestnet {
			base = "http://127.0.0.1:18432"
		} else {
			base = "http://127.0.0.1:18422"
		}
	}
	if !strings.HasPrefix(base, "http://127.0.0.1:") && !strings.HasPrefix(base, "http://localhost:") {
		return "", ""
	}

	tok := strings.TrimSpace(explicitToken)
	if tok == "" {
		tok = strings.TrimSpace(os.Getenv("NEKTAR_MEMORY_TOKEN"))
	}
	if tok == "" && strings.TrimSpace(dataDir) != "" {
		if raw, err := os.ReadFile(filepath.Join(strings.TrimSpace(dataDir), "memory", "http-token")); err == nil { //nolint:gosec // local companion token file
			tok = strings.TrimSpace(string(raw))
		}
	}
	if tok == "" {
		tok = readDefaultMemoryHTTPPToken(home, isTestnet)
	}
	return base, tok
}

func readDefaultMemoryHTTPPToken(home string, isTestnet bool) string {
	h := strings.TrimSpace(home)
	if h == "" {
		h, _ = os.UserHomeDir()
	}
	if h == "" {
		return ""
	}
	sub := "main"
	if isTestnet {
		sub = "test"
	}
	raw, err := os.ReadFile(filepath.Join(h, ".nektar-memory", sub, "http-token")) //nolint:gosec // local companion token file
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(raw))
}

// ClassifySessionState derives Pulsar-style live session liveness independently from static config health.
func ClassifySessionState(lastSeenAt, calls, nowMs int64) string {
	seenMs := lastSeenAt
	if seenMs > 0 && seenMs < 1e11 {
		seenMs *= 1000
	}
	if seenMs > 0 && nowMs >= seenMs {
		age := nowMs - seenMs
		switch {
		case age <= activeTurnWindowMs:
			return "active_turn"
		case age <= idleSessionWindowMs:
			return "idle_session"
		case age <= recentCallWindowMs:
			return "recent"
		}
	}
	if calls > 0 {
		return "recent"
	}
	return "inactive"
}

func inspectHermesBoundSpaceOrCred(home string) (space, credPath string) {
	for _, hd := range resolveHermesDirs(home) {
		raw, err := os.ReadFile(filepath.Join(hd, "nektar.json")) //nolint:gosec // local hermes nektar.json
		if err != nil {
			continue
		}
		var doc struct {
			Credential string `json:"credential"`
			Space      string `json:"space"`
			Shard      string `json:"shard"`
		}
		if json.Unmarshal(bytes.TrimPrefix(raw, []byte{0xEF, 0xBB, 0xBF}), &doc) != nil {
			continue
		}
		if s := firstNonEmpty(doc.Space, doc.Shard); s != "" {
			return s, ""
		}
		if c := strings.TrimSpace(doc.Credential); c != "" && credPath == "" {
			credPath = c
		}
	}
	return "", credPath
}

func collectClientCredCandidates(home, clientID, explicitCredPath string) (directSpace string, candidates []string) {
	if p := strings.TrimSpace(explicitCredPath); p != "" {
		candidates = append(candidates, p)
	}
	h := strings.TrimSpace(home)
	if h == "" {
		h, _ = os.UserHomeDir()
	}
	id := strings.ToLower(strings.TrimSpace(clientID))
	if h == "" || id == "" {
		return "", candidates
	}
	candidates = append(candidates, filepath.Join(h, ".config", "nektar", "creds", id+".cred.json"))
	if id != "hermes" {
		return "", candidates
	}
	sp, hermesCred := inspectHermesBoundSpaceOrCred(h)
	if sp != "" {
		return sp, nil
	}
	if hermesCred != "" {
		candidates = append([]string{hermesCred}, candidates...)
	}
	return "", candidates
}

// ReadBoundCredentialSpace inspects a client's out-of-workspace BRC-104 credential (~/.config/nektar/creds/<id>.cred.json)
// or explicit credential path to surface cross-space Rules locks (e.g. antigravity pinned to "safety").
func ReadBoundCredentialSpace(home, clientID, explicitCredPath string) string {
	directSpace, candidates := collectClientCredCandidates(home, clientID, explicitCredPath)
	if directSpace != "" {
		return directSpace
	}
	for _, p := range candidates {
		raw, err := os.ReadFile(filepath.Clean(p)) //nolint:gosec // local operator credential path
		if err != nil {
			continue
		}
		var cred struct {
			Space string `json:"space"`
			Shard string `json:"shard"`
		}
		if json.Unmarshal(bytes.TrimPrefix(raw, []byte{0xEF, 0xBB, 0xBF}), &cred) == nil {
			if sp := firstNonEmpty(cred.Space, cred.Shard); sp != "" {
				return sp
			}
		}
	}
	return ""
}
