package server

import (
	"encoding/json"
	"io"
	"net/http"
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

func populateTraceClientLabel(r *http.Request, in *judge.AppendTraceInput) {
	auth, ok := CallerAuthFromContext(r.Context())
	if !ok || !auth.IsDockedApp || auth.IsOperator {
		return
	}
	if strings.TrimSpace(in.Client) == "" {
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
	q := r.URL.Query()
	space := strings.TrimSpace(q.Get("space"))
	sessionID := strings.TrimSpace(q.Get("session"))
	noteStr := strings.TrimSpace(q.Get("note"))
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
	writeJSON(w, http.StatusOK, map[string]any{
		"space":   space,
		"session": sessionID,
		"count":   len(traces),
		"traces":  traces,
	})
}

func (a *App) handleTraceCompact(w http.ResponseWriter, r *http.Request) {
	if a == nil || a.mem == nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "memory service unavailable"})
		return
	}
	var req struct {
		OlderThanSec int64  `json:"olderThanSec"`
		MaxMB        *int64 `json:"maxMb"`
	}
	if r.Body != nil && r.Body != http.NoBody {
		if err := json.NewDecoder(io.LimitReader(r.Body, 64<<10)).Decode(&req); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
			return
		}
	}
	var dur time.Duration
	if req.OlderThanSec > 0 {
		dur = time.Duration(req.OlderThanSec) * time.Second
	}
	maxMB := int64(-1) // Omitting maxMb disables the byte-cap wipe; pass explicit maxMb >= 0 to trim by size.
	if req.MaxMB != nil {
		maxMB = *req.MaxMB
	}
	deleted, freed, err := a.mem.CompactTraces(dur, maxMB)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":          true,
		"deletedRows": deleted,
		"freedBytes":  freed,
	})
}
