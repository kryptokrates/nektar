package localapp

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"

	"github.com/kryptokrates/nektar/internal/glasswall"
)

func (b *bridgeServer) registerGlassWallHostRoutes(mux *http.ServeMux) {
	mux.HandleFunc("/api/host/glass-wall", b.withSession(b.handleHostGlassWallStatus))
	mux.HandleFunc("/api/host/glass-wall/mode", b.withSession(b.handleHostGlassWallMode))
	mux.HandleFunc("/api/host/glass-wall/learn", b.withSession(b.handleHostGlassWallLearn))
	mux.HandleFunc("/api/host/glass-wall/allow", b.withSession(b.handleHostGlassWallAllow))
	mux.HandleFunc("/api/host/glass-wall/remove", b.withSession(b.handleHostGlassWallRemove))
	mux.HandleFunc("/api/host/glass-wall/suggest/apply", b.withSession(b.handleHostGlassWallSuggestApply))
}

func (b *bridgeServer) judgeJSON(ctx context.Context, method, relPath string, in, out any) (int, error) {
	ep := b.resolveEndpoints()
	base := strings.TrimRight(strings.TrimSpace(ep.JudgeURL), "/")
	if !strings.HasPrefix(base, "http://127.0.0.1:") && !strings.HasPrefix(base, "http://localhost:") {
		return http.StatusBadGateway, fmt.Errorf("refusing non-loopback judge URL %q", base)
	}
	var rdr io.Reader
	if in != nil {
		raw, err := json.Marshal(in)
		if err != nil {
			return http.StatusBadRequest, err
		}
		rdr = bytes.NewReader(raw)
	}
	req, err := http.NewRequestWithContext(ctx, method, base+relPath, rdr) //nolint:gosec // G704: loopback daemon enforced above
	if err != nil {
		return http.StatusBadRequest, err
	}
	if in != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if ep.JudgeToken != "" {
		req.Header.Set("Authorization", "Bearer "+ep.JudgeToken)
	}
	resp, err := b.httpClient.Do(req) //nolint:gosec // G704: loopback daemon enforced above
	if err != nil {
		return http.StatusServiceUnavailable, errors.New("judge daemon offline")
	}
	defer func() { _ = resp.Body.Close() }()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if resp.StatusCode >= 300 {
		return resp.StatusCode, fmt.Errorf("judge HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(raw)))
	}
	if out != nil && len(raw) > 0 {
		return resp.StatusCode, json.Unmarshal(raw, out)
	}
	return resp.StatusCode, nil
}

func resolveLocalCredPubHex(agent string) string {
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return ""
	}
	norm := glasswall.NormalizeAgentID(agent)
	for _, name := range []string{norm, strings.TrimSpace(agent)} {
		if name == "" {
			continue
		}
		p := filepath.Join(home, ".config", "nektar", "creds", name+".cred.json")
		raw, err := os.ReadFile(filepath.Clean(p)) // #nosec G304 -- local agent credential path
		if err != nil {
			continue
		}
		var b struct {
			PrincipalPubHex string `json:"principalPubHex"`
		}
		if json.Unmarshal(raw, &b) == nil && b.PrincipalPubHex != "" {
			return strings.ToLower(strings.TrimSpace(b.PrincipalPubHex))
		}
	}
	return ""
}

func (b *bridgeServer) handleHostGlassWallStatus(w http.ResponseWriter, r *http.Request) {
	space := strings.TrimSpace(r.URL.Query().Get("space"))
	cfg, loadErr := glasswall.Load(glasswall.DefaultConfigPath())
	type agentRow struct {
		Agent         string `json:"agent"`
		Zone          string `json:"zone"`
		DefaultMode   string `json:"defaultMode"`
		EffectiveMode string `json:"effectiveMode"`
		SpaceMode     string `json:"spaceMode"`
		Learn         bool   `json:"learn"`
	}
	rows := make([]agentRow, 0, len(glasswall.KnownAgents()))
	for _, a := range glasswall.KnownAgents() {
		rows = append(rows, agentRow{
			Agent:         a,
			Zone:          glasswall.ZoneLabel(a),
			DefaultMode:   glasswall.DefaultModeForAgent(a),
			EffectiveMode: glasswall.ResolveEffectiveMode(cfg, a, "", "", false),
			SpaceMode:     glasswall.ResolveEffectiveMode(cfg, a, space, "", false),
			Learn:         cfg.IsLearnEnabled(a),
		})
	}
	var lawResp struct {
		Rules []map[string]any `json:"rules"`
	}
	_, _ = b.judgeJSON(r.Context(), http.MethodGet, "/v1/glass-wall/allows?space="+url.QueryEscape(space), nil, &lawResp)
	if lawResp.Rules == nil {
		lawResp.Rules = []map[string]any{}
	}
	learned := glasswall.ListLearned(glasswall.DefaultLearnedPath(), "", "")
	if learned == nil {
		learned = []glasswall.LearnedEntry{}
	}
	out := map[string]any{
		"ok":      loadErr == nil,
		"corrupt": cfg.Corrupt(),
		"space":   space,
		"agents":  rows,
		"rules":   lawResp.Rules,
		"learned": learned,
	}
	if loadErr != nil {
		out["error"] = loadErr.Error()
	}
	writeBridgeJSON(w, http.StatusOK, out)
}

func (b *bridgeServer) handleHostGlassWallMode(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeBridgeErr(w, http.StatusMethodNotAllowed, errors.New("method not allowed"))
		return
	}
	var req struct {
		Agent string `json:"agent"`
		Mode  string `json:"mode"`
		Space string `json:"space"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 16<<10)).Decode(&req); err != nil {
		writeBridgeErr(w, http.StatusBadRequest, err)
		return
	}
	cfg, err := glasswall.Load(glasswall.DefaultConfigPath())
	if err != nil {
		writeBridgeErr(w, http.StatusBadRequest, err)
		return
	}
	if err := cfg.SetMode(req.Agent, req.Space, req.Mode); err != nil {
		writeBridgeErr(w, http.StatusBadRequest, err)
		return
	}
	if err := glasswall.Save(glasswall.DefaultConfigPath(), cfg); err != nil {
		writeBridgeErr(w, http.StatusInternalServerError, err)
		return
	}
	writeBridgeJSON(w, http.StatusOK, map[string]any{"ok": true, "agent": glasswall.NormalizeAgentID(req.Agent), "mode": req.Mode})
}

func (b *bridgeServer) handleHostGlassWallLearn(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeBridgeErr(w, http.StatusMethodNotAllowed, errors.New("method not allowed"))
		return
	}
	var req struct {
		Agent   string `json:"agent"`
		Enabled bool   `json:"enabled"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 16<<10)).Decode(&req); err != nil {
		writeBridgeErr(w, http.StatusBadRequest, err)
		return
	}
	cfg, err := glasswall.Load(glasswall.DefaultConfigPath())
	if err != nil {
		writeBridgeErr(w, http.StatusBadRequest, err)
		return
	}
	if err := cfg.SetLearn(req.Agent, req.Enabled); err != nil {
		writeBridgeErr(w, http.StatusBadRequest, err)
		return
	}
	if err := glasswall.Save(glasswall.DefaultConfigPath(), cfg); err != nil {
		writeBridgeErr(w, http.StatusInternalServerError, err)
		return
	}
	writeBridgeJSON(w, http.StatusOK, map[string]any{"ok": true, "agent": glasswall.NormalizeAgentID(req.Agent), "enabled": req.Enabled})
}

func (b *bridgeServer) handleHostGlassWallAllow(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeBridgeErr(w, http.StatusMethodNotAllowed, errors.New("method not allowed"))
		return
	}
	var req struct {
		Agent           string `json:"agent"`
		PrincipalPubHex string `json:"principalPubHex"`
		Space           string `json:"space"`
		AllProjects     bool   `json:"allProjects"`
		ToolClass       string `json:"toolClass"`
		Prefix          string `json:"prefix"`
		EscalationID    string `json:"escalationId"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 32<<10)).Decode(&req); err != nil {
		writeBridgeErr(w, http.StatusBadRequest, err)
		return
	}
	if strings.TrimSpace(req.PrincipalPubHex) == "" {
		req.PrincipalPubHex = resolveLocalCredPubHex(req.Agent)
	}
	var out map[string]any
	code, err := b.judgeJSON(r.Context(), http.MethodPost, "/v1/glass-wall/allow", req, &out)
	if err != nil {
		writeBridgeErr(w, code, err)
		return
	}
	writeBridgeJSON(w, http.StatusOK, out)
}

func (b *bridgeServer) handleHostGlassWallRemove(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeBridgeErr(w, http.StatusMethodNotAllowed, errors.New("method not allowed"))
		return
	}
	var req struct {
		RuleID      string `json:"ruleId"`
		Space       string `json:"space"`
		AllProjects bool   `json:"allProjects"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 16<<10)).Decode(&req); err != nil {
		writeBridgeErr(w, http.StatusBadRequest, err)
		return
	}
	var out map[string]any
	code, err := b.judgeJSON(r.Context(), http.MethodPost, "/v1/glass-wall/revoke", req, &out)
	if err != nil {
		writeBridgeErr(w, code, err)
		return
	}
	writeBridgeJSON(w, http.StatusOK, out)
}

func (b *bridgeServer) handleHostGlassWallSuggestApply(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeBridgeErr(w, http.StatusMethodNotAllowed, errors.New("method not allowed"))
		return
	}
	var req struct {
		Agent       string `json:"agent"`
		Space       string `json:"space"`
		AllProjects bool   `json:"allProjects"`
		Prefixes    []struct {
			ToolClass string `json:"toolClass"`
			Prefix    string `json:"prefix"`
		} `json:"prefixes"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 64<<10)).Decode(&req); err != nil {
		writeBridgeErr(w, http.StatusBadRequest, err)
		return
	}
	pubHex := resolveLocalCredPubHex(req.Agent)
	var applied []string
	for _, p := range req.Prefixes {
		code, err := b.judgeJSON(r.Context(), http.MethodPost, "/v1/glass-wall/allow", map[string]any{
			"agent":           req.Agent,
			"principalPubHex": pubHex,
			"space":           req.Space,
			"allProjects":     req.AllProjects,
			"toolClass":       p.ToolClass,
			"prefix":          p.Prefix,
		}, nil)
		if err != nil {
			writeBridgeErr(w, code, err)
			return
		}
		applied = append(applied, p.Prefix)
	}
	cfg, err := glasswall.Load(glasswall.DefaultConfigPath())
	if err != nil {
		writeBridgeErr(w, http.StatusBadRequest, err)
		return
	}
	if err := cfg.SetMode(req.Agent, req.Space, glasswall.ModeStrict); err != nil {
		writeBridgeErr(w, http.StatusBadRequest, err)
		return
	}
	if err := glasswall.Save(glasswall.DefaultConfigPath(), cfg); err != nil {
		writeBridgeErr(w, http.StatusInternalServerError, err)
		return
	}
	_ = glasswall.RemoveLearned(glasswall.DefaultLearnedPath(), req.Agent, applied)
	writeBridgeJSON(w, http.StatusOK, map[string]any{"ok": true, "applied": len(applied), "mode": glasswall.ModeStrict})
}
