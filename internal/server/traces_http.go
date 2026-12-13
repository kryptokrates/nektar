package server

import (
	"encoding/json"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/kryptokrates/nektar/internal/memory"
	"github.com/kryptokrates/nektar/internal/policy"
)

func (a *App) registerTraceRoutes(mux *http.ServeMux) {
	mux.Handle("POST /v1/traces", a.withAuth(http.HandlerFunc(a.handleTraceAppend)))
	mux.Handle("GET /v1/traces", a.withOperatorAuth(http.HandlerFunc(a.handleTraceQuery)))
	mux.Handle("POST /v1/traces/compact", a.withOperatorAuth(http.HandlerFunc(a.handleTraceCompact)))
	a.registerAutoCaptureUndoRoutes(mux)
	a.registerRescueImportRoutes(mux)
}

func (a *App) checkDockedTraceGrant(r *http.Request, in *memory.AppendTraceInput) string {
	auth, ok := CallerAuthFromContext(r.Context())
	if !ok || !auth.IsDockedApp || auth.IsOperator {
		return ""
	}
	if strings.TrimSpace(in.Client) == "" {
		in.Client = "dock:" + auth.DockClientID
	}
	if a.toolbox == nil {
		return ""
	}
	grant := a.toolbox.DockGrantFor(auth.DockClientID)
	if grant.Paused {
		return "client is paused in Nektar"
	}
	space := strings.TrimSpace(in.Space)
	if space == "" {
		space = memory.PersonalSpace
	}
	if !grant.CanWrite(space) {
		return "client grant does not allow writing traces to Space " + space
	}
	return ""
}

func (a *App) handleTraceAppend(w http.ResponseWriter, r *http.Request) {
	if a == nil || a.mem == nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "memory service unavailable"})
		return
	}
	var in memory.AppendTraceInput
	if err := json.NewDecoder(io.LimitReader(r.Body, 6<<20)).Decode(&in); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	if forbidReason := a.checkDockedTraceGrant(r, &in); forbidReason != "" {
		writeJSON(w, http.StatusForbidden, map[string]string{"error": forbidReason})
		return
	}
	res, err := a.mem.AppendTrace(r.Context(), in)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	if a.toolbox != nil && a.toolbox.activity != nil {
		cid := strings.TrimSpace(strings.TrimPrefix(in.Client, "dock:"))
		if cid == "" {
			cid = strings.TrimSpace(r.Header.Get("X-Nektar-Client"))
		}
		if cid != "" {
			toolLabel := "hook:" + strings.TrimSpace(string(in.EventKind))
			if toolLabel == "hook:" {
				toolLabel = "hook:trace"
			}
			a.toolbox.activity.Record(cid, strings.TrimSpace(r.Header.Get("X-Nektar-Client-Version")), toolLabel)
		}
	}
	a.BroadcastDashboardEvent("trace")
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
		traces []memory.TraceView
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
			space = memory.PersonalSpace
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
		OlderThanSec int64 `json:"olderThanSec"`
		MaxMB        int64 `json:"maxMb"`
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
	deleted, freed, err := a.mem.CompactTraces(dur, req.MaxMB)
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
