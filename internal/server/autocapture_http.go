package server

import (
	"encoding/json"
	"io"
	"net/http"
	"strings"

	"github.com/kryptokrates/nektar/internal/core"
	"github.com/kryptokrates/nektar/internal/extract"
	"github.com/kryptokrates/nektar/internal/memory"
)

type autoCaptureRequest struct {
	ClientID           string                       `json:"clientId"`
	SessionID          string                       `json:"sessionId"`
	Directives         []extract.ExtractedDirective `json:"directives"`
	DerivedFromTraceID string                       `json:"derivedFromTraceId,omitempty"`
}

func (a *App) registerAutoCaptureUndoRoutes(mux *http.ServeMux) {
	mux.Handle("POST /v1/notes/autocapture", a.withAuth(http.HandlerFunc(a.handleNoteAutoCapture)))
	mux.Handle("GET /v1/notes/pending-undo", a.withOperatorAuth(http.HandlerFunc(a.handleListPendingUndo)))
	mux.Handle("POST /v1/notes/undo", a.withOperatorAuth(http.HandlerFunc(a.handleUndoAutoCapture)))
}

func (a *App) resolveAutoCaptureClient(r *http.Request, fallback string) (clientID string, grant *DockGrant) {
	cid := core.NormalizeDockClientID(fallback)
	auth, ok := CallerAuthFromContext(r.Context())
	if ok && auth.IsDockedApp && !auth.IsOperator {
		if auth.DockClientID != "" {
			cid = core.NormalizeDockClientID(auth.DockClientID)
		}
		if a.toolbox != nil {
			g := a.toolbox.DockGrantFor(cid)
			return cid, &g
		}
	}
	if cid == "" {
		cid = "claude"
	}
	return cid, nil
}

func (a *App) handleNoteAutoCapture(w http.ResponseWriter, r *http.Request) {
	if a == nil || a.mem == nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "memory service unavailable"})
		return
	}
	var req autoCaptureRequest
	if err := json.NewDecoder(io.LimitReader(r.Body, 1<<20)).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	cid, grant := a.resolveAutoCaptureClient(r, req.ClientID)
	if grant != nil && grant.Paused {
		writeJSON(w, http.StatusOK, map[string]any{"saved": 0, "paused": true})
		return
	}
	var derived []string
	if strings.TrimSpace(req.DerivedFromTraceID) != "" {
		derived = []string{strings.TrimSpace(req.DerivedFromTraceID)}
	}
	var entries []extract.PendingCaptureEntry
	saved := 0
	for _, d := range req.Directives {
		if grant != nil && !grant.CanWrite(d.Space) {
			continue
		}
		var captureID string
		var staged extract.PendingCaptureEntry
		if a.graceQueue != nil {
			var ok bool
			staged, ok = a.graceQueue.RegisterDirective(req.SessionID, d)
			if !ok {
				continue
			}
			captureID = staged.ID
		}
		res, err := a.mem.Remember(r.Context(), memory.RememberInput{
			Shard:          d.Space,
			Text:           d.Text,
			Class:          d.Class,
			Level:          memory.ResolveUserNoteLevel(d.Level, false, "", d.Locked),
			Source:         "hook:" + cid,
			SessionID:      req.SessionID,
			DerivedFromIDs: derived,
		})
		if err == nil && res != nil {
			if a.graceQueue != nil && captureID != "" {
				a.graceQueue.BindNoteSeq(captureID, res.Seq)
				staged.NoteSeq = res.Seq
				entries = append(entries, staged)
			}
			saved++
		}
	}
	if saved > 0 {
		a.BroadcastDashboardEvent("note_autocapture")
	}
	writeJSON(w, http.StatusOK, map[string]any{"saved": saved, "entries": entries})
}

func (a *App) handleListPendingUndo(w http.ResponseWriter, _ *http.Request) {
	var list []extract.PendingCaptureEntry
	if a != nil && a.graceQueue != nil {
		list = a.graceQueue.ListActive()
	}
	if list == nil {
		list = []extract.PendingCaptureEntry{}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"count":   len(list),
		"entries": list,
	})
}

func (a *App) handleUndoAutoCapture(w http.ResponseWriter, r *http.Request) {
	if a == nil || a.mem == nil || a.graceQueue == nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "undo queue unavailable"})
		return
	}
	var req struct {
		ID string `json:"id"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 16<<10)).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	ent, ok := a.graceQueue.Undo(strings.TrimSpace(req.ID))
	if !ok {
		writeJSON(w, http.StatusConflict, map[string]string{"error": "undo window expired or unknown capture id"})
		return
	}
	if ent.NoteSeq > 0 && ent.Directive.Space != "" {
		if err := a.mem.Forget(r.Context(), ent.Directive.Space, ent.NoteSeq); err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
			return
		}
	}
	a.BroadcastDashboardEvent("note_undo")
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":      true,
		"id":      ent.ID,
		"space":   ent.Directive.Space,
		"noteSeq": ent.NoteSeq,
	})
}
