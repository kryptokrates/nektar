package server

import (
	"encoding/json"
	"errors"
	"net/http"

	"github.com/kryptokrates/nektar/internal/capmanifest"
	"github.com/kryptokrates/nektar/internal/memory"
)

func (a *App) registerDoorGateRoutes(mux *http.ServeMux) {
	mux.Handle("POST /v1/doors/adjudicate", a.withCapabilityGate(capmanifest.CapDoorAdjudicate, a.withCapabilityAuth(http.HandlerFunc(a.handleDoorAdjudicate))))
	mux.Handle("POST /v1/doors/handoff-seq/advance", a.withCapabilityGate(capmanifest.CapDoorHandoffSeqAdvance, a.withOperatorAuth(http.HandlerFunc(a.handleDoorHandoffSeqAdvance))))
}

func (a *App) handleDoorAdjudicate(w http.ResponseWriter, r *http.Request) {
	var in memory.DoorAdjudicateInput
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
		if errors.Is(err, memory.ErrDoorUnlockEscalated) && res != nil {
			a.BroadcastDashboardEvent("escalation_updated")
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
	a.BroadcastDashboardEvent("transition_committed")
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
