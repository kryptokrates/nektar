package server

import (
	"encoding/json"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"
)

func (a *App) registerDockGrantRoutes(mux *http.ServeMux) {
	mux.Handle("GET /v1/dock/grants", a.withOperatorAuth(http.HandlerFunc(a.handleDockGrantsList)))
	mux.Handle("POST /v1/dock/grants", a.withOperatorAuth(http.HandlerFunc(a.handleDockGrantUpdate)))
	mux.Handle("POST /v1/spaces/state", a.withOperatorAuth(http.HandlerFunc(a.handleSpaceState)))
	mux.Handle("POST /v1/notes/pause", a.withOperatorAuth(http.HandlerFunc(a.handleNotePause)))
	mux.Handle("GET /v1/access-log", a.withOperatorAuth(http.HandlerFunc(a.handleAccessLog)))
}

// DockGrantView is a grant plus its live effective state, for `nektar dock status` and the dashboard.
type DockGrantView struct {
	DockGrant
	Clearance        int    `json:"clearance"`
	LockedActive     bool   `json:"lockedActive"`
	LockedExpires    string `json:"lockedExpires,omitempty"` // RFC3339, "never", or ""
	HooksWiredActive bool   `json:"hooksWiredActive"`
	Stored           bool   `json:"stored"` // false = default open-continuity grant
}

func viewOf(g DockGrant, stored bool, now time.Time) DockGrantView {
	v := DockGrantView{
		DockGrant:        g,
		Clearance:        g.Clearance(now),
		LockedActive:     g.LockedActive(now),
		HooksWiredActive: g.EffectiveHooksWired(),
		Stored:           stored,
	}
	switch {
	case g.LockedUntil == LockedForever:
		v.LockedExpires = "never"
	case g.LockedUntil > 0 && v.LockedActive:
		v.LockedExpires = time.Unix(g.LockedUntil, 0).UTC().Format(time.RFC3339)
	}
	return v
}

func (a *App) handleDockGrantsList(w http.ResponseWriter, r *http.Request) {
	now := time.Now()
	stored := a.toolbox.LoadDockGrants()
	out := map[string]DockGrantView{}
	ids := map[string]bool{}
	for id := range stored {
		ids[id] = true
	}
	if a.toolbox.activity != nil {
		for id := range a.toolbox.activity.Snapshot() {
			if cid := normalizeDockClientID(id); cid != "" {
				ids[cid] = true
			}
		}
	}
	for id := range ids {
		_, isStored := stored[id]
		out[id] = viewOf(a.toolbox.DockGrantFor(id), isStored, now)
	}
	writeJSON(w, http.StatusOK, map[string]any{"grants": out, "spaceStates": a.mem.SpaceStates()})
}

// DockGrantUpdate is a partial change to one app's grant (REST body and CLI flags).
type DockGrantUpdate struct {
	Client       string    `json:"client"`
	AllowRW      *[]string `json:"allowRw,omitempty"`
	AllowRO      *[]string `json:"allowRo,omitempty"`
	AddRW        []string  `json:"addRw,omitempty"`
	RemoveRW     []string  `json:"removeRw,omitempty"`
	DefaultSpace *string   `json:"defaultSpace,omitempty"`
	LockedFor    *string   `json:"lockedFor,omitempty"` // "8h", "30m", "forever", "off"
	Paused       *bool     `json:"paused,omitempty"`
	HooksWired   *bool     `json:"hooksWired,omitempty"`
	GuardSecrets *bool     `json:"guardSecrets,omitempty"`
	Reset        bool      `json:"reset,omitempty"`
}

// ApplyDockGrantUpdate mutates g according to u (shared by REST and offline CLI).
func ApplyDockGrantUpdate(g DockGrant, u DockGrantUpdate, now time.Time) (DockGrant, error) {
	if u.AllowRW != nil {
		g.AllowRW = cleanList(*u.AllowRW)
	}
	if u.AllowRO != nil {
		g.AllowRO = cleanList(*u.AllowRO)
	}
	if len(u.AddRW) > 0 || len(u.RemoveRW) > 0 {
		set := map[string]bool{}
		for _, s := range g.AllowRW {
			if s != "*" || len(u.RemoveRW) == 0 {
				set[s] = true
			}
		}
		for _, s := range cleanList(u.AddRW) {
			set[s] = true
		}
		for _, s := range cleanList(u.RemoveRW) {
			delete(set, s)
		}
		g.AllowRW = g.AllowRW[:0]
		for s := range set {
			g.AllowRW = append(g.AllowRW, s)
		}
	}
	if u.DefaultSpace != nil {
		g.DefaultSpace = strings.TrimSpace(*u.DefaultSpace)
	}
	if u.LockedFor != nil {
		switch v := strings.ToLower(strings.TrimSpace(*u.LockedFor)); v {
		case "", "off", "0", "false", "no":
			g.LockedUntil = 0
		case "forever", "always", "on", "true":
			g.LockedUntil = LockedForever
		default:
			d, err := time.ParseDuration(v)
			if err != nil || d <= 0 {
				return g, errBadLockedFor(v)
			}
			g.LockedUntil = now.Add(d).Unix()
		}
	}
	if u.Paused != nil {
		g.Paused = *u.Paused
	}
	if u.HooksWired != nil {
		hw := *u.HooksWired
		g.HooksWired = &hw
	}
	if u.GuardSecrets != nil {
		g.GuardSecrets = *u.GuardSecrets
	}
	return g, nil
}

type badLockedForError string

func (e badLockedForError) Error() string {
	return "lockedFor must be a duration like 8h or 30m, \"forever\", or \"off\" (got " + strconv.Quote(string(e)) + ")"
}

func errBadLockedFor(v string) error { return badLockedForError(v) }

func cleanList(in []string) []string {
	out := make([]string, 0, len(in))
	seen := map[string]bool{}
	for _, s := range in {
		for _, part := range strings.Split(s, ",") {
			p := strings.TrimSpace(part)
			if p != "" && !seen[p] {
				seen[p] = true
				out = append(out, p)
			}
		}
	}
	return out
}

func (a *App) handleDockGrantUpdate(w http.ResponseWriter, r *http.Request) {
	var u DockGrantUpdate
	if err := json.NewDecoder(io.LimitReader(r.Body, 16<<10)).Decode(&u); err != nil || strings.TrimSpace(u.Client) == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "client is required"})
		return
	}
	if u.Reset {
		if err := a.toolbox.DeleteDockGrant(u.Client); err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
			return
		}
		a.NotifyMCPToolsListChanged()
		a.BroadcastDashboardEvent("dock_access_updated")
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "grant": viewOf(a.toolbox.DockGrantFor(u.Client), false, time.Now())})
		return
	}
	now := time.Now()
	g, err := ApplyDockGrantUpdate(a.toolbox.DockGrantFor(u.Client), u, now)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	if err := a.toolbox.SaveDockGrant(g); err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	a.NotifyMCPToolsListChanged()
	a.BroadcastDashboardEvent("dock_access_updated")
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "grant": viewOf(a.toolbox.DockGrantFor(g.ClientID), true, now)})
}

func (a *App) handleSpaceState(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Space string `json:"space"`
		State string `json:"state"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 4096)).Decode(&in); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	if err := a.mem.SetSpaceState(in.Space, in.State); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	a.BroadcastDashboardEvent("space_state_updated")
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "spaceStates": a.mem.SpaceStates()})
}

func (a *App) handleNotePause(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Space  string `json:"space"`
		Seq    int64  `json:"seq"`
		Paused bool   `json:"paused"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 4096)).Decode(&in); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	if err := a.mem.SetNotePaused(in.Space, in.Seq, in.Paused); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	a.BroadcastDashboardEvent("note_pause_updated")
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "space": in.Space, "seq": in.Seq, "paused": in.Paused})
}

func (a *App) handleAccessLog(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	seq, _ := strconv.ParseInt(q.Get("seq"), 10, 64)
	limit, _ := strconv.Atoi(q.Get("limit"))
	recs, err := a.mem.DB().ListAccessLog(strings.TrimSpace(q.Get("space")), seq, limit)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"entries": recs, "count": len(recs)})
}
