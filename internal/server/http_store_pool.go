package server

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"

	"github.com/kryptokrates/nektar/internal/verdictstore"
)

func (a *App) registerPoolRoutes(mux *http.ServeMux) {
	// Anti-Poisoning Community Markdown Quarantine Pool (>= 3 independent paying BSV wallets + Public-zone bans)
	mux.Handle("GET /v1/pool/submissions", a.withAuth(http.HandlerFunc(a.handleListCommunityPool)))
	mux.Handle("POST /v1/pool/submit", a.withOperatorAuth(http.HandlerFunc(a.handleSubmitCommunityPool)))
	mux.Handle("POST /v1/pool/endorse", a.withOperatorAuth(http.HandlerFunc(a.handleEndorseCommunityPool)))
	mux.Handle("POST /v1/pool/evaluate", a.withOperatorAuth(http.HandlerFunc(a.handleEvaluateCommunityPool)))
}

func (a *App) handleListCommunityPool(w http.ResponseWriter, _ *http.Request) {
	if a.verdictStore == nil {
		writeErr(w, http.StatusServiceUnavailable, fmt.Errorf("verdictstore unavailable"))
		return
	}
	subs := a.verdictStore.ListCommunityNotes()
	writeJSON(w, http.StatusOK, map[string]any{"count": len(subs), "submissions": subs})
}

func (a *App) handleSubmitCommunityPool(w http.ResponseWriter, r *http.Request) {
	if a.verdictStore == nil {
		writeErr(w, http.StatusServiceUnavailable, fmt.Errorf("verdictstore unavailable"))
		return
	}
	var in verdictstore.SubmitPoolNoteInput
	if err := json.NewDecoder(io.LimitReader(r.Body, 1<<20)).Decode(&in); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	sub, err := a.verdictStore.SubmitCommunityNote(r.Context(), in)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	writeJSON(w, http.StatusOK, sub)
}

func (a *App) handleEndorseCommunityPool(w http.ResponseWriter, r *http.Request) {
	if a.verdictStore == nil {
		writeErr(w, http.StatusServiceUnavailable, fmt.Errorf("verdictstore unavailable"))
		return
	}
	var in verdictstore.EndorsePoolNoteInput
	if err := json.NewDecoder(io.LimitReader(r.Body, 2<<20)).Decode(&in); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	sub, err := a.verdictStore.EndorseCommunityNoteWithBSV(r.Context(), in)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	writeJSON(w, http.StatusOK, sub)
}

func (a *App) handleEvaluateCommunityPool(w http.ResponseWriter, r *http.Request) {
	if a.verdictStore == nil {
		writeErr(w, http.StatusServiceUnavailable, fmt.Errorf("verdictstore unavailable"))
		return
	}
	var in struct {
		AgentID      string `json:"agentId"`
		SubmissionID string `json:"submissionId"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 64<<10)).Decode(&in); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	res, err := a.verdictStore.EvaluateAndPromoteCommunityNote(r.Context(), in.AgentID, in.SubmissionID)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	writeJSON(w, http.StatusOK, res)
}
