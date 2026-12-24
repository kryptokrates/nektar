package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"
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
