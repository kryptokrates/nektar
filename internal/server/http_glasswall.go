package server

import (
	"encoding/json"
	"net/http"
	"strings"

	"github.com/kryptokrates/nektar/internal/glasswall"
	"github.com/kryptokrates/nektar/internal/judge"
)

func (a *App) registerGlassWallRoutes(mux *http.ServeMux) {
	reg := func(pat string, capAuth bool, fn func(http.ResponseWriter, *http.Request) (int, any, error)) {
		h := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			code, out, err := fn(w, r)
			if err != nil {
				writeErr(w, code, err)
				return
			}
			writeJSON(w, code, out)
		})
		if capAuth {
			mux.Handle(pat, a.withCapabilityAuth(h))
		} else {
			mux.Handle(pat, a.withOperatorAuth(h))
		}
	}
	dec := func(w http.ResponseWriter, r *http.Request, dst any) error {
		return json.NewDecoder(http.MaxBytesReader(w, r.Body, 32<<10)).Decode(dst)
	}
	reg("POST /v1/gate/escalations", true, func(w http.ResponseWriter, r *http.Request) (int, any, error) {
		var in judge.GateStrictEscalationPayload
		if err := dec(w, r, &in); err != nil {
			return http.StatusBadRequest, nil, err
		}
		if auth, ok := CallerAuthFromContext(r.Context()); ok && auth.CallerPubHex != "" {
			in.ActorPubHex = auth.CallerPubHex
		}
		rec, err := a.mem.HoldGateStrictEscalation(r.Context(), in)
		if err != nil {
			return http.StatusBadRequest, nil, err
		}
		a.publishTopicEvent("escalation", "created", map[string]any{"escalationId": rec.ID, "agent": in.Agent, "space": rec.Shard})
		return http.StatusAccepted, map[string]any{"ok": true, "escalationId": rec.ID, "escalation": rec}, nil
	})
	reg("GET /v1/glass-wall/config", true, func(_ http.ResponseWriter, r *http.Request) (int, any, error) {
		return http.StatusOK, a.mem.GlassWallStatusPayload(strings.TrimSpace(r.URL.Query().Get("space"))), nil
	})
	reg("POST /v1/glass-wall/config", false, func(w http.ResponseWriter, r *http.Request) (int, any, error) {
		var req judge.GlassWallConfigAction
		if err := dec(w, r, &req); err != nil {
			return http.StatusBadRequest, nil, err
		}
		saved, ag, err := a.mem.ApplyGlassWallAction(r.Context(), req)
		if err == nil {
			a.publishTopicEvent("glasswall", "config_updated", map[string]any{"agent": ag, "space": req.Space, "action": req.Action})
		}
		return http.StatusOK, map[string]any{"ok": true, "agent": ag, "config": saved}, err
	})
	reg("POST /v1/glass-wall/learned", true, func(w http.ResponseWriter, r *http.Request) (int, any, error) {
		var e glasswall.LearnedEntry
		if err := dec(w, r, &e); err != nil {
			return http.StatusBadRequest, nil, err
		}
		if err := a.mem.RecordGlassWallLearned(r.Context(), e); err != nil {
			return http.StatusInternalServerError, nil, err
		}
		a.publishTopicEvent("glasswall", "learned", map[string]any{"agent": e.Agent, "toolClass": e.ToolClass})
		return http.StatusAccepted, map[string]any{"ok": true}, nil
	})
	reg("GET /v1/glass-wall/discipline", true, func(_ http.ResponseWriter, _ *http.Request) (int, any, error) {
		return http.StatusOK, map[string]any{"ok": true, "discipline": a.mem.LoadDisciplineConfig()}, nil
	})
	reg("POST /v1/glass-wall/discipline", false, func(w http.ResponseWriter, r *http.Request) (int, any, error) {
		var cfg judge.DisciplineConfig
		if err := dec(w, r, &cfg); err != nil {
			return http.StatusBadRequest, nil, err
		}
		saved, err := a.mem.SaveDisciplineConfig(r.Context(), cfg)
		if err == nil {
			a.publishTopicEvent("discipline", "updated", map[string]any{"requireVerify": saved.RequireVerify, "tdd": saved.TDD, "freezeCount": len(saved.FreezePaths)})
		}
		return http.StatusOK, map[string]any{"ok": true, "discipline": saved}, err
	})
	reg("GET /v1/gate/events", true, func(_ http.ResponseWriter, _ *http.Request) (int, any, error) {
		return http.StatusOK, map[string]any{"ok": true, "events": a.mem.ListGateDecisions(200)}, nil
	})
	reg("POST /v1/gate/events", true, func(w http.ResponseWriter, r *http.Request) (int, any, error) {
		var ev judge.GateDecisionEvent
		if err := dec(w, r, &ev); err != nil {
			return http.StatusBadRequest, nil, err
		}
		saved, err := a.mem.RecordGateDecision(r.Context(), ev)
		if err == nil {
			dec, kind := "BLOCKED", "block"
			if saved.Allow {
				dec, kind = "ALLOWED", "allow"
			}
			a.publishTopicEvent("gate", kind, map[string]any{
				"agent":     saved.Agent,
				"decision":  dec,
				"ruleSpace": saved.Space,
				"toolClass": saved.ToolClass,
				"prefix":    saved.Prefix,
				"why":       saved.Reason,
				"receipt":   saved.Receipt,
				"atUnix":    saved.AtUnix,
			})
		}
		return http.StatusCreated, map[string]any{"ok": true, "event": saved}, err
	})
	reg("GET /v1/glass-wall/allows", false, func(_ http.ResponseWriter, r *http.Request) (int, any, error) {
		items, err := a.mem.ListGlassWallAllowRules(r.Context(), strings.TrimSpace(r.URL.Query().Get("space")))
		return http.StatusOK, map[string]any{"ok": true, "rules": append([]judge.GlassWallAllowRuleView{}, items...)}, err
	})
	reg("POST /v1/glass-wall/{action}", false, func(w http.ResponseWriter, r *http.Request) (int, any, error) {
		var req struct {
			glasswall.AllowRuleSpec
			EscalationID, RuleID string
		}
		if err := dec(w, r, &req); err != nil {
			return http.StatusBadRequest, nil, err
		}
		if r.PathValue("action") == "revoke" {
			err := a.mem.RevokeGlassWallAllowRule(r.Context(), req.RuleID, req.Space, req.AllProjects)
			if err == nil {
				a.publishTopicEvent("rules", "revoked", map[string]any{"ruleId": req.RuleID, "space": req.Space})
			}
			return http.StatusOK, map[string]any{"ok": true, "ruleId": req.RuleID, "revoked": true}, err
		}
		if r.PathValue("action") != "allow" {
			return http.StatusNotFound, map[string]any{"error": "unknown Glass Wall action"}, nil
		}
		c, err := a.mem.CommitGlassWallAllowRule(r.Context(), req.AllowRuleSpec)
		if err != nil {
			return http.StatusBadRequest, nil, err
		}
		a.publishTopicEvent("rules", "allow_committed", map[string]any{"ruleId": c.RuleID, "space": req.Space})
		out := map[string]any{"ok": true, "rule": c}
		if escID := strings.TrimSpace(req.EscalationID); escID != "" {
			if _, dErr := a.mem.DecideBRC181Escalation(r.Context(), escID, true, "promoted to Rules "+c.RuleID); dErr != nil {
				out["escalationError"] = dErr.Error()
			} else {
				a.publishTopicEvent("escalation", "decided", map[string]any{"escalationId": escID, "approve": true})
			}
		}
		return http.StatusOK, out, nil
	})
}
