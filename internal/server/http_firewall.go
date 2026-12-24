package server

import (
	"encoding/json"
	"net/http"
	"strings"

	"github.com/kryptokrates/nektar/internal/firewall"
	"github.com/kryptokrates/nektar/internal/judge"
)

func (a *App) registerFirewallRoutes(mux *http.ServeMux) {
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
	mux.Handle("GET /v1/firewall/allows", a.withOperatorAuth(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		items, err := a.mem.ListFirewallAllowRules(r.Context(), strings.TrimSpace(r.URL.Query().Get("space")))
		if err != nil {
			writeErr(w, http.StatusInternalServerError, err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "rules": append([]judge.FirewallAllowRuleView{}, items...)})
	})))
	mux.Handle("POST /v1/firewall/{action}", a.withOperatorAuth(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			firewall.AllowRuleSpec
			EscalationID, RuleID string
		}
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 32<<10)).Decode(&req); err != nil {
			writeErr(w, http.StatusBadRequest, err)
			return
		}
		switch r.PathValue("action") {
		case "allow":
			compiled, err := a.mem.CommitFirewallAllowRule(r.Context(), req.AllowRuleSpec)
			if err != nil {
				writeErr(w, http.StatusBadRequest, err)
				return
			}
			if escID := strings.TrimSpace(req.EscalationID); escID != "" {
				_, _ = a.mem.DecideBRC181Escalation(r.Context(), escID, true, "promoted to Law Book rule "+compiled.RuleID)
			}
			writeJSON(w, http.StatusOK, map[string]any{"ok": true, "rule": compiled})
		case "revoke":
			if err := a.mem.RevokeFirewallAllowRule(r.Context(), req.RuleID, req.Space, req.AllProjects); err != nil {
				writeErr(w, http.StatusBadRequest, err)
				return
			}
			writeJSON(w, http.StatusOK, map[string]any{"ok": true, "ruleId": req.RuleID, "revoked": true})
		default:
			writeJSON(w, http.StatusNotFound, map[string]any{"error": "unknown Glass Wall action"})
		}
	})))
}
