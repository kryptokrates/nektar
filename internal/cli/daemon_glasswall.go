package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/kryptokrates/nektar/internal/glasswall"
)

// DaemonJudgeJSON sends a short-timeout loopback JSON request to the local Rules daemon (:18420).
func DaemonJudgeJSON(baseURL, token, method, path string, in, out any) bool {
	if strings.TrimSpace(baseURL) == "" || strings.TrimSpace(os.Getenv("NEKTAR_GATE_TRIGGERS_FILE")) != "" {
		return false
	}
	var body io.Reader
	if in != nil {
		raw, err := json.Marshal(in)
		if err != nil {
			return false
		}
		body = bytes.NewReader(raw)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 400*time.Millisecond)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, method, strings.TrimRight(baseURL, "/")+path, body)
	if err != nil {
		return false
	}
	if in != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	client := http.Client{Timeout: 400 * time.Millisecond}
	resp, err := client.Do(req) //nolint:gosec // loopback daemon URL enforced by caller
	if err != nil {
		return false
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode >= 300 {
		return false
	}
	if out != nil {
		return json.NewDecoder(io.LimitReader(resp.Body, 2<<20)).Decode(out) == nil
	}
	return true
}

// DaemonGateDecisionView matches GET /v1/gate/events event payload fields.
type DaemonGateDecisionView struct {
	AtUnix    int64  `json:"atUnix"`
	Agent     string `json:"agent"`
	Allow     bool   `json:"allow"`
	Reason    string `json:"reason"`
	Receipt   string `json:"receipt"`
	Space     string `json:"space"`
	ToolClass string `json:"toolClass"`
}

// FetchDaemonGateEvents queries GET /v1/gate/events on the local Rules daemon.
func FetchDaemonGateEvents(baseURL, token string) ([]DaemonGateDecisionView, bool) {
	var resp struct {
		OK     bool                     `json:"ok"`
		Events []DaemonGateDecisionView `json:"events"`
	}
	if !DaemonJudgeJSON(baseURL, token, http.MethodGet, "/v1/gate/events", nil, &resp) || !resp.OK {
		return nil, false
	}
	return resp.Events, true
}

// LoadGateTriggerFile reads a local gate-trigger spool JSON safely.
func LoadGateTriggerFile(p string) GateTriggerFile {
	data := GateTriggerFile{Counters: make(map[string]GateTriggerCounter)}
	if raw, err := os.ReadFile(filepath.Clean(p)); err == nil { //nolint:gosec // local stats file
		_ = json.Unmarshal(raw, &data)
	}
	if data.Counters == nil {
		data.Counters = make(map[string]GateTriggerCounter)
	}
	return data
}

// SaveAtomicJSON writes encoded JSON to p using CreateTemp + 0600 + Rename.
func SaveAtomicJSON(p, tmpPattern string, v any) error {
	if strings.TrimSpace(p) == "" {
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		return err
	}
	raw, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	tmpF, err := os.CreateTemp(filepath.Dir(p), tmpPattern)
	if err != nil {
		return err
	}
	tmp := tmpF.Name()
	_, wErr := tmpF.Write(append(raw, '\n'))
	_ = tmpF.Close()
	_ = os.Chmod(tmp, 0o600) //nolint:gosec // private owner state file
	if wErr != nil || os.Rename(tmp, filepath.Clean(p)) != nil {
		_ = os.Remove(tmp)
		return wErr
	}
	return nil
}

// HostGlassWallStatus reads live Glass Wall status from GET /v1/glass-wall/config.
func HostGlassWallStatus(baseURL, token, space string) ([]map[string]any, any, bool, error) {
	p := "/v1/glass-wall/config"
	if s := strings.TrimSpace(space); s != "" {
		p += "?space=" + url.QueryEscape(s)
	}
	var resp struct {
		OK      bool             `json:"ok"`
		Agents  []map[string]any `json:"agents"`
		Learned any              `json:"learned"`
	}
	if !DaemonJudgeJSON(baseURL, token, http.MethodGet, p, nil, &resp) || !resp.OK {
		return nil, []glasswall.LearnedEntry{}, false, errors.New("rules daemon unreachable (start with `nektar up`)")
	}
	if resp.Learned == nil {
		resp.Learned = []glasswall.LearnedEntry{}
	}
	return resp.Agents, resp.Learned, false, nil
}

// HostGlassWallAction posts a Glass Wall config mutation to POST /v1/glass-wall/config.
func HostGlassWallAction(baseURL, token string, body map[string]any) (string, error) {
	var resp struct {
		OK    bool   `json:"ok"`
		Agent string `json:"agent"`
	}
	if !DaemonJudgeJSON(baseURL, token, http.MethodPost, "/v1/glass-wall/config", body, &resp) || !resp.OK {
		return "", errors.New("rules daemon unreachable (start with `nektar up`)")
	}
	return resp.Agent, nil
}

// FetchDaemonDiscipline reads signed discipline config from GET /v1/glass-wall/discipline.
func FetchDaemonDiscipline(baseURL, token string, dst any) bool {
	return DaemonJudgeJSON(baseURL, token, http.MethodGet, "/v1/glass-wall/discipline", nil, dst)
}

// PostDaemonDiscipline commits signed discipline config via POST /v1/glass-wall/discipline.
func PostDaemonDiscipline(baseURL, token string, body any) bool {
	return DaemonJudgeJSON(baseURL, token, http.MethodPost, "/v1/glass-wall/discipline", body, nil)
}
