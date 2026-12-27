package server

import (
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"strings"

	"github.com/kryptokrates/nektar/internal/judge"
)

func (a *App) registerDoorGateRoutes(mux *http.ServeMux) {
	mux.Handle("POST /v1/doors/adjudicate", a.withCapabilityAuth(http.HandlerFunc(a.handleDoorAdjudicate)))
	mux.Handle("POST /v1/doors/handoff-seq/advance", a.withOperatorAuth(http.HandlerFunc(a.handleDoorHandoffSeqAdvance)))
	mux.Handle("GET /v1/escalations", a.withOperatorAuth(http.HandlerFunc(a.handleEscalationsList)))
	mux.Handle("POST /v1/escalations/{id}/decide", a.withOperatorAuth(http.HandlerFunc(a.handleEscalationDecide)))
	a.registerGlassWallRoutes(mux)
}

func (a *App) handleDoorAdjudicate(w http.ResponseWriter, r *http.Request) {
	var in judge.DoorAdjudicateInput
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 256<<10)).Decode(&in); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	if auth, has := CallerAuthFromContext(r.Context()); has {
		in.CallerIsOperator = auth.IsOperator
		in.AuthenticatedCallerPubHex = auth.CallerPubHex
	}
	res, err := a.mem.AdjudicateDoorUnlock(r.Context(), in)
	if err != nil {
		if errors.Is(err, judge.ErrDoorUnlockEscalated) && res != nil {
			writeJSON(w, http.StatusAccepted, res)
			return
		}
		if res != nil {
			status := http.StatusForbidden
			if res.Failure != nil && res.Failure.Class == "invalid-request" {
				status = http.StatusBadRequest
			}
			writeJSON(w, status, res)
			return
		}
		writeErr(w, http.StatusForbidden, err)
		return
	}
	writeJSON(w, http.StatusOK, res)
}

func (a *App) handleDoorHandoffSeqAdvance(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Space       string `json:"space"`
		MinSeq      uint64 `json:"minSeq"`
		OwnerPubHex string `json:"ownerPubHex"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<10)).Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	isOp := true
	if auth, has := CallerAuthFromContext(r.Context()); has {
		isOp = auth.IsOperator
	}
	floor, pinnedPub, err := a.mem.AdvanceDoorHandoffSeqFloor(r.Context(), req.Space, req.MinSeq, req.OwnerPubHex, isOp)
	if err != nil {
		writeErr(w, http.StatusForbidden, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":             true,
		"space":          req.Space,
		"minSeq":         floor,
		"pinnedOwnerPub": pinnedPub,
	})
}

func (a *App) handleEscalationsList(w http.ResponseWriter, r *http.Request) {
	status := strings.TrimSpace(r.URL.Query().Get("status"))
	vaultID := strings.TrimSpace(r.URL.Query().Get("vaultId"))
	limit := 50
	if rawLim := strings.TrimSpace(r.URL.Query().Get("limit")); rawLim != "" {
		if v, err := strconv.Atoi(rawLim); err == nil && v > 0 && v <= 200 {
			limit = v
		}
	}
	items, err := a.mem.ListBRC181Escalations(status, vaultID, limit)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"count":       len(items),
		"escalations": items,
	})
}

func (a *App) handleEscalationDecide(w http.ResponseWriter, r *http.Request) {
	id := strings.TrimSpace(r.PathValue("id"))
	var req struct {
		Approve bool   `json:"approve"`
		Note    string `json:"note"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 32<<10)).Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	res, err := a.mem.DecideBRC181Escalation(r.Context(), id, req.Approve, req.Note)
	if err != nil {
		if errors.Is(err, judge.ErrEscalationNotPending) {
			writeErr(w, http.StatusConflict, err)
			return
		}
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	a.publishTopicEvent("escalation", "decided", map[string]any{"escalationId": id, "approve": req.Approve})
	writeJSON(w, http.StatusOK, res)
}
