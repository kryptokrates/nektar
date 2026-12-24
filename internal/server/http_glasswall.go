package server

import (
	"encoding/json"
	"net/http"
	"strings"

	"github.com/kryptokrates/nektar/internal/glasswall"
	"github.com/kryptokrates/nektar/internal/judge"
)

func (a *App) registerGlassWallRoutes(mux *http.ServeMux) {
	mux.Handle("POST /v1/gate/escalations", a.withCapabilityAuth(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var in judge.GateStrictEscalationPayload
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 32<<10)).Decode(&in); err != nil {
			writeErr(w, http.StatusBadRequest, err)
			return
		}
		if auth, has := CallerAuthFromContext(r.Context()); has && auth.CallerPubHex != "" {
			in.ActorPubHex = auth.CallerPubHex
		}
		rec, err := a.mem.HoldGateStrictEscalation(r.Context(), in)
		if err != nil {
			writeErr(w, http.StatusBadRequest, err)
			return
		}
		writeJSON(w, http.StatusAccepted, map[string]any{"ok": true, "escalationId": rec.ID, "escalation": rec})
	})))
	mux.Handle("GET /v1/glass-wall/allows", a.withOperatorAuth(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		items, err := a.mem.ListGlassWallAllowRules(r.Context(), strings.TrimSpace(r.URL.Query().Get("space")))
		if err != nil {
			writeErr(w, http.StatusInternalServerError, err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "rules": append([]judge.GlassWallAllowRuleView{}, items...)})
	})))
	mux.Handle("POST /v1/glass-wall/{action}", a.withOperatorAuth(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			glasswall.AllowRuleSpec
			EscalationID, RuleID string
		}
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 32<<10)).Decode(&req); err != nil {
			writeErr(w, http.StatusBadRequest, err)
			return
		}
		switch r.PathValue("action") {
		case "allow":
			compiled, err := a.mem.CommitGlassWallAllowRule(r.Context(), req.AllowRuleSpec)
			if err != nil {
				writeErr(w, http.StatusBadRequest, err)
				return
			}
			if escID := strings.TrimSpace(req.EscalationID); escID != "" {
				if _, dErr := a.mem.DecideBRC181Escalation(r.Context(), escID, true, "promoted to Law Book rule "+compiled.RuleID); dErr != nil {
					writeJSON(w, http.StatusOK, map[string]any{"ok": true, "rule": compiled, "escalationError": dErr.Error()})
					return
				}
			}
			writeJSON(w, http.StatusOK, map[string]any{"ok": true, "rule": compiled})
		case "revoke":
			if err := a.mem.RevokeGlassWallAllowRule(r.Context(), req.RuleID, req.Space, req.AllProjects); err != nil {
				writeErr(w, http.StatusBadRequest, err)
				return
			}
			writeJSON(w, http.StatusOK, map[string]any{"ok": true, "ruleId": req.RuleID, "revoked": true})
		default:
			writeJSON(w, http.StatusNotFound, map[string]any{"error": "unknown Glass Wall action"})
		}
	})))
}
