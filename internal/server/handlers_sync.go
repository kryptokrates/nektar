package server

import (
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"time"
)

func (a *App) registerSyncRoutes(mux *http.ServeMux) {
	mux.Handle("GET /v1/sync/status", a.withAuth(http.HandlerFunc(a.handleSyncStatus)))
	mux.Handle("POST /v1/sync/pair", a.withOperatorAuth(http.HandlerFunc(a.handleSyncPair)))
	mux.Handle("POST /v1/sync/join", a.withOperatorAuth(http.HandlerFunc(a.handleSyncJoin)))
	mux.Handle("POST /v1/sync/now", a.withOperatorAuth(http.HandlerFunc(a.handleSyncNow)))
	mux.Handle("POST /v1/sync/revoke", a.withOperatorAuth(http.HandlerFunc(a.handleSyncRevoke)))
	mux.Handle("POST /v1/sync/config", a.withOperatorAuth(http.HandlerFunc(a.handleSyncConfig)))
}

func (a *App) handleSyncStatus(w http.ResponseWriter, _ *http.Request) {
	if a.syncWorker == nil {
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "paired": false, "running": false})
		return
	}
	st := a.syncWorker.Status()
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":      true,
		"paired":  st.Paired,
		"running": st.Running,
		"status":  st,
	})
}

func (a *App) handleSyncPair(w http.ResponseWriter, r *http.Request) {
	if a.syncWorker == nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]any{"ok": false, "error": "sync worker unavailable"})
		return
	}
	var req struct {
		Label              string   `json:"label,omitempty"`
		HubURLs            []string `json:"hubUrls,omitempty"`
		Transport          string   `json:"transport,omitempty"`
		IncludeLockedVault *bool    `json:"includeLockedVault,omitempty"`
		TTLSec             int64    `json:"ttlSec,omitempty"`
	}
	if r.Body != nil {
		_ = json.NewDecoder(io.LimitReader(r.Body, 16<<10)).Decode(&req)
	}
	ttl := 10 * time.Minute
	if req.TTLSec > 0 && req.TTLSec <= 3600 {
		ttl = time.Duration(req.TTLSec) * time.Second
	}
	tok, payload, err := a.syncWorker.Pair(r.Context(), req.Label, req.HubURLs, req.Transport, ttl)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": err.Error()})
		return
	}
	if req.IncludeLockedVault != nil && *req.IncludeLockedVault {
		_ = a.syncWorker.SetIncludeLockedVault(true)
		tok, payload, err = a.syncWorker.Pair(r.Context(), req.Label, req.HubURLs, req.Transport, ttl)
		if err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": err.Error()})
			return
		}
	}
	a.publishTopicEvent("sync", "paired", nil)
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":      true,
		"token":   tok,
		"payload": payload,
		"status":  a.syncWorker.Status(),
	})
}

func (a *App) handleSyncJoin(w http.ResponseWriter, r *http.Request) {
	if a.syncWorker == nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]any{"ok": false, "error": "sync worker unavailable"})
		return
	}
	var req struct {
		Token              string `json:"token"`
		Label              string `json:"label,omitempty"`
		IncludeLockedVault *bool  `json:"includeLockedVault,omitempty"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 16<<10)).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "invalid JSON body"})
		return
	}
	if strings.TrimSpace(req.Token) == "" {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "pairing token (nektarsync1.*) is required"})
		return
	}
	res, err := a.syncWorker.Join(r.Context(), req.Token, req.Label)
	if err == nil && req.IncludeLockedVault != nil {
		_ = a.syncWorker.SetIncludeLockedVault(*req.IncludeLockedVault)
	}
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": err.Error(), "result": res, "status": a.syncWorker.Status()})
		return
	}
	a.publishTopicEvent("sync", "joined", nil)
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":     true,
		"result": res,
		"status": a.syncWorker.Status(),
	})
}

func (a *App) handleSyncNow(w http.ResponseWriter, r *http.Request) {
	if a.syncWorker == nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]any{"ok": false, "error": "sync worker unavailable"})
		return
	}
	res, err := a.syncWorker.SyncNow(r.Context())
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": err.Error(), "result": res, "status": a.syncWorker.Status()})
		return
	}
	a.publishTopicEvent("sync", "synced", nil)
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":     true,
		"result": res,
		"status": a.syncWorker.Status(),
	})
}

func (a *App) handleSyncRevoke(w http.ResponseWriter, r *http.Request) {
	if a.syncWorker == nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]any{"ok": false, "error": "sync worker unavailable"})
		return
	}
	var req struct {
		Target string `json:"target"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 8<<10)).Decode(&req); err != nil || strings.TrimSpace(req.Target) == "" {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "target device id or pubkey is required"})
		return
	}
	rot, err := a.syncWorker.RevokeDevice(r.Context(), req.Target)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": err.Error()})
		return
	}
	a.publishTopicEvent("sync", "revoked", map[string]any{"target": req.Target})
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":       true,
		"rotation": rot,
		"status":   a.syncWorker.Status(),
	})
}

func (a *App) handleSyncConfig(w http.ResponseWriter, r *http.Request) {
	if a.syncWorker == nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]any{"ok": false, "error": "sync worker unavailable"})
		return
	}
	var req struct {
		ExcludeShard       string `json:"excludeShard,omitempty"`
		IncludeShard       string `json:"includeShard,omitempty"`
		Transport          string `json:"transport,omitempty"`
		IncludeLockedVault *bool  `json:"includeLockedVault,omitempty"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 8<<10)).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "invalid JSON body"})
		return
	}
	if s := strings.TrimSpace(req.ExcludeShard); s != "" {
		if err := a.syncWorker.ExcludeShard(s); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": err.Error()})
			return
		}
	}
	if s := strings.TrimSpace(req.IncludeShard); s != "" {
		if err := a.syncWorker.IncludeShard(s); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": err.Error()})
			return
		}
	}
	if t := strings.TrimSpace(req.Transport); t != "" {
		if err := a.syncWorker.SetTransport(t); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": err.Error()})
			return
		}
	}
	if req.IncludeLockedVault != nil {
		if err := a.syncWorker.SetIncludeLockedVault(*req.IncludeLockedVault); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": err.Error()})
			return
		}
	}
	a.publishTopicEvent("sync", "config_updated", nil)
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":     true,
		"status": a.syncWorker.Status(),
	})
}
