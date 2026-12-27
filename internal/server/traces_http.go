package server

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/kryptokrates/nektar/internal/judge"
	"github.com/kryptokrates/nektar/internal/policy"
)

func (a *App) registerTraceRoutes(mux *http.ServeMux) {
	mux.Handle("POST /v1/traces", a.withAuth(http.HandlerFunc(a.handleTraceAppend)))
	mux.Handle("GET /v1/traces", a.withOperatorAuth(http.HandlerFunc(a.handleTraceQuery)))
	mux.Handle("POST /v1/traces/compact", a.withOperatorAuth(http.HandlerFunc(a.handleTraceCompact)))
}

func (a *App) tryDelegateCompanionTrace(w http.ResponseWriter, r *http.Request, body []byte) bool {
	if a == nil || (strings.TrimSpace(os.Getenv("NEKTAR_MEMORY_URL")) == "" && (a.cfg.DataDir == "" || isUnderTempDir(a.cfg.DataDir))) {
		return false
	}
	netName := "main"
	if a.mem != nil && a.mem.Chain() != nil {
		netName = a.mem.Chain().Network()
	}
	baseURL := strings.TrimRight(autoDiscoverCompanionURL(StdioBridgeOptions{AutoDiscoverCompanion: true, CompanionNetwork: netName}), "/")
	tok := readCompanionMemoryTokenWithDataDir(netName, a.cfg.DataDir)
	if baseURL == "" || tok == "" {
		return false
	}
	var rdr io.Reader
	if len(body) > 0 {
		rdr = bytes.NewReader(body)
	}
	req, err := http.NewRequestWithContext(r.Context(), r.Method, baseURL+r.URL.RequestURI(), rdr) //nolint:gosec // loopback companion URL verified by autoDiscoverCompanionURL
	if err != nil {
		return false
	}
	req.Header.Set("Authorization", "Bearer "+tok)
	req.Header.Set("Content-Type", "application/json")
	resp, err := (&http.Client{Timeout: 3 * time.Second}).Do(req) //nolint:gosec // loopback companion URL
	if err != nil {
		return false
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return false
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil {
		return false
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(raw) //nolint:gosec // JSON payload from authenticated loopback companion
	return true
}

func populateTraceClientLabel(r *http.Request, in *judge.AppendTraceInput) {
	auth, ok := CallerAuthFromContext(r.Context())
	if ok && auth.IsDockedApp && !auth.IsOperator && strings.TrimSpace(in.Client) == "" {
		in.Client = "dock:" + auth.DockClientID
	}
}

func (a *App) handleTraceAppend(w http.ResponseWriter, r *http.Request) {
	if a == nil || a.mem == nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "memory service unavailable"})
		return
	}
	var in judge.AppendTraceInput
	if err := json.NewDecoder(io.LimitReader(r.Body, 6<<20)).Decode(&in); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	populateTraceClientLabel(r, &in)
	res, err := a.mem.AppendTrace(r.Context(), in)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, res)
}

func (a *App) handleTraceQuery(w http.ResponseWriter, r *http.Request) {
	if a == nil || a.mem == nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "memory service unavailable"})
		return
	}
	if a.tryDelegateCompanionTrace(w, r, nil) {
		return
	}
	q := r.URL.Query()
	space, sessionID, noteStr := strings.TrimSpace(q.Get("space")), strings.TrimSpace(q.Get("session")), strings.TrimSpace(q.Get("note"))
	withPayload := q.Get("payload") == "1" || strings.EqualFold(q.Get("payload"), "true")
	limit, _ := strconv.Atoi(q.Get("limit"))
	if limit <= 0 {
		limit = 100
	}
	owner := policy.Principal{Type: "User", ID: "owner", Level: 100}
	var (
		traces []judge.TraceView
		err    error
	)
	switch {
	case noteStr != "":
		noteSeq, pErr := strconv.ParseInt(noteStr, 10, 64)
		if pErr != nil || noteSeq <= 0 {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "note must be a positive integer seq"})
			return
		}
		if space == "" {
			space = "default"
		}
		traces, err = a.mem.InspectNoteLineage(r.Context(), space, noteSeq, withPayload, owner)
	case sessionID != "":
		traces, err = a.mem.InspectSessionTraces(r.Context(), space, sessionID, withPayload, limit, owner)
	default:
		traces, err = a.mem.ListSpaceTraceViews(r.Context(), space, withPayload, limit, owner)
	}
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"space": space, "session": sessionID, "count": len(traces), "traces": traces})
}

func (a *App) handleTraceCompact(w http.ResponseWriter, r *http.Request) {
	if a == nil || a.mem == nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "memory service unavailable"})
		return
	}
	var rawBody []byte
	if r.Body != nil && r.Body != http.NoBody {
		rawBody, _ = io.ReadAll(io.LimitReader(r.Body, 64<<10))
	}
	if a.tryDelegateCompanionTrace(w, r, rawBody) {
		return
	}
	var req struct {
		OlderThanSec int64  `json:"olderThanSec"`
		MaxMB        *int64 `json:"maxMb"`
	}
	if len(rawBody) > 0 {
		if err := json.Unmarshal(rawBody, &req); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
			return
		}
	}
	var dur time.Duration
	if req.OlderThanSec > 0 {
		dur = time.Duration(req.OlderThanSec) * time.Second
	}
	maxMB := int64(-1)
	if req.MaxMB != nil {
		maxMB = *req.MaxMB
	}
	deleted, freed, err := a.mem.CompactTraces(dur, maxMB)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "deletedRows": deleted, "freedBytes": freed})
}
