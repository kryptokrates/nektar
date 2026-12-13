package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path"
	"strings"
	"time"

	"github.com/kryptokrates/nektar/internal/dock"
	"github.com/kryptokrates/nektar/internal/memory"
	"github.com/kryptokrates/nektar/internal/store"
)

const dockGrantsKVKey = "dock_grants_v1"

// LockedForever marks a Locked grant without expiry (legacy "Allow Only Me" unlocks migrate to this).
const LockedForever int64 = -1

// ErrSpaceForbidden is returned when a connected AI app touches a Space outside its grant.
var ErrSpaceForbidden = errors.New("ERR_SPACE_FORBIDDEN")

// DockGrant is the per-app permission record for one connected AI app.
//
// Defaults ("open continuity"): an app without a stored grant may read and write every Space at the
// private level (L25); Locked notes (L80) stay hidden until the owner unlocks them for a limited time.
type DockGrant struct {
	ClientID     string   `json:"clientId"`
	AllowRW      []string `json:"allowRw"`                // Space globs the app may read and write ("*" = all)
	AllowRO      []string `json:"allowRo,omitempty"`      // Space globs the app may only read
	DefaultSpace string   `json:"defaultSpace,omitempty"` // where writes go when the app names no Space ("" = repo of cwd, else default)
	LockedUntil  int64    `json:"lockedUntil,omitempty"`  // unix seconds; 0 = Locked off; LockedForever = no expiry
	Paused       bool     `json:"paused,omitempty"`
	HooksWired   *bool    `json:"hooksWired,omitempty"`   // nil = auto-detect on disk; true = Tier-1 hooks active (suppresses double MCP injection)
	GuardSecrets bool     `json:"guardSecrets,omitempty"` // opt-in FailClosed pre-tool secret-exfiltration guard
	UpdatedAt    int64    `json:"updatedAt,omitempty"`
}

// EffectiveHooksWired reports whether Tier-1 lifecycle hooks are active for this client.
func (g DockGrant) EffectiveHooksWired() bool {
	if g.HooksWired != nil {
		return *g.HooksWired
	}
	return dock.ClientHasHooksWired("", g.ClientID)
}

// DefaultDockGrant returns the open-continuity default for clientID.
func DefaultDockGrant(clientID string) DockGrant {
	return DockGrant{ClientID: clientID, AllowRW: []string{"*"}}
}

// LockedActive reports whether the app may currently read Locked (L80) notes.
func (g DockGrant) LockedActive(now time.Time) bool {
	return g.LockedUntil == LockedForever || (g.LockedUntil > 0 && now.Unix() < g.LockedUntil)
}

// Clearance returns the effective CLKA clearance for this grant right now.
func (g DockGrant) Clearance(now time.Time) int {
	if g.LockedActive(now) {
		return VaultUnlockedClearance
	}
	return DefaultDockedAppClearance
}

// CanWrite reports whether the app may write to space.
func (g DockGrant) CanWrite(space string) bool { return matchAnySpace(g.AllowRW, space) }

// CanRead reports whether the app may read space.
func (g DockGrant) CanRead(space string) bool {
	return matchAnySpace(g.AllowRW, space) || matchAnySpace(g.AllowRO, space)
}

// Unrestricted reports whether the grant reads and writes every Space (the default).
func (g DockGrant) Unrestricted() bool {
	for _, p := range g.AllowRW {
		if p == "*" || p == "**" {
			return true
		}
	}
	return false
}

func matchAnySpace(patterns []string, space string) bool {
	space = strings.TrimSpace(space)
	for _, p := range patterns {
		if matchSpace(strings.TrimSpace(p), space) {
			return true
		}
	}
	return false
}

// matchSpace matches a Space name against a glob: "*"/"**" match everything, "x/**" matches x and
// everything below it, otherwise path.Match semantics ("bought/*", "project/api").
func matchSpace(pattern, space string) bool {
	switch {
	case pattern == "":
		return false
	case pattern == "*" || pattern == "**":
		return true
	case strings.HasSuffix(pattern, "/**"):
		base := strings.TrimSuffix(pattern, "/**")
		return space == base || strings.HasPrefix(space, base+"/")
	}
	ok, err := path.Match(pattern, space)
	return err == nil && ok
}

// LoadDockGrants returns all stored grants keyed by client ID.
func (tb *Toolbox) LoadDockGrants() map[string]DockGrant {
	out := map[string]DockGrant{}
	if tb != nil && tb.mem != nil && tb.mem.DB() != nil {
		_, _ = tb.mem.DB().GetJSON(dockGrantsKVKey, &out)
	}
	return out
}

// DockGrantFor returns the effective grant for clientID, migrating legacy "Allow Only Me" unlocks.
func (tb *Toolbox) DockGrantFor(clientID string) DockGrant {
	return dockGrantFromStores(tb.LoadDockGrants(), tb.LoadDockVaultAccess(), clientID)
}

func dockGrantFromStores(grants map[string]DockGrant, legacy DockVaultAccess, rawClient string) DockGrant {
	cid := normalizeDockClientID(rawClient)
	if cid == "" {
		cid = strings.ToLower(strings.TrimSpace(rawClient))
	}
	g, ok := grants[cid]
	if !ok {
		g = DefaultDockGrant(cid)
		if legacy.Clients[cid] {
			g.LockedUntil = LockedForever
		}
	}
	if len(g.AllowRW) == 0 && len(g.AllowRO) == 0 {
		g.AllowRW = []string{"*"}
	}
	if legacy.AllowAll && g.LockedUntil == 0 {
		g.LockedUntil = LockedForever
	}
	g.ClientID = cid
	return g
}

// SaveDockGrant persists one grant (operator only; callers enforce auth).
func (tb *Toolbox) SaveDockGrant(g DockGrant) error {
	if tb == nil || tb.mem == nil || tb.mem.DB() == nil {
		return errors.New("dock grants: store unavailable")
	}
	cid := normalizeDockClientID(g.ClientID)
	if cid == "" {
		cid = strings.ToLower(strings.TrimSpace(g.ClientID))
	}
	if cid == "" {
		return errors.New("dock grants: client id required")
	}
	g.ClientID = cid
	g.UpdatedAt = time.Now().Unix()
	all := tb.LoadDockGrants()
	all[cid] = g
	return tb.mem.DB().SetJSON(dockGrantsKVKey, all)
}

// DeleteDockGrant resets an app to the default grant.
func (tb *Toolbox) DeleteDockGrant(clientID string) error {
	all := tb.LoadDockGrants()
	delete(all, normalizeDockClientID(clientID))
	delete(all, strings.ToLower(strings.TrimSpace(clientID)))
	return tb.mem.DB().SetJSON(dockGrantsKVKey, all)
}

// UpdateDockGrantInDB applies an update directly against the store (offline CLI, no daemon running).
// reset=true restores the default grant.
func UpdateDockGrantInDB(mem *memory.Service, clientID string, u DockGrantUpdate, reset bool) (DockGrantView, error) {
	if mem == nil || mem.DB() == nil {
		return DockGrantView{}, errors.New("dock grants: store unavailable")
	}
	tb := &Toolbox{mem: mem}
	now := time.Now()
	if reset {
		if err := tb.DeleteDockGrant(clientID); err != nil {
			return DockGrantView{}, err
		}
		return viewOf(tb.DockGrantFor(clientID), false, now), nil
	}
	g, err := ApplyDockGrantUpdate(tb.DockGrantFor(clientID), u, now)
	if err != nil {
		return DockGrantView{}, err
	}
	if err := tb.SaveDockGrant(g); err != nil {
		return DockGrantView{}, err
	}
	return viewOf(tb.DockGrantFor(clientID), true, now), nil
}

// DockGrantsInDB lists stored grants with their effective state (offline CLI).
func DockGrantsInDB(mem *memory.Service) map[string]DockGrantView {
	tb := &Toolbox{mem: mem}
	now := time.Now()
	out := map[string]DockGrantView{}
	for id := range tb.LoadDockGrants() {
		out[id] = viewOf(tb.DockGrantFor(id), true, now)
	}
	return out
}

// --- Enforcement -------------------------------------------------------------------------------

// dockedGrantFromCtx returns the caller's grant when the caller is a connected AI app (not the owner).
func (tb *Toolbox) dockedGrantFromCtx(ctx context.Context) (DockGrant, bool) {
	auth, ok := CallerAuthFromContext(ctx)
	if !ok || !auth.IsDockedApp || auth.IsOperator || tb == nil {
		return DockGrant{}, false
	}
	return tb.DockGrantFor(auth.DockClientID), true
}

// pausedNotice is returned (instead of an empty result) when the owner paused an app, so the model
// never mistakes "paused" for "no notes exist" (amendment: explicit paused status).
func pausedNotice(clientID string) map[string]any {
	return map[string]any{
		"status":  "paused",
		"paused":  true,
		"client":  clientID,
		"count":   0,
		"items":   []any{},
		"message": "Nektar memory is paused for this app by the user. Do not assume notes are absent and do not call remember. Tell the user memory is paused and that they can resume it in the Nektar dashboard or with `nektar dock resume " + clientID + "`.",
	}
}

var dockWriteActions = map[string]bool{
	"commit": true, "rm": true, "delete": true, "branch": true, "merge": true, "tag": true, "tags": true,
	"forget": true, "import": true, "ingest": true, "anchor": true, "sync": true, "watch": true,
	"unwatch": true, "share": true, "pack": true, "rotate": true,
}

type dockCallTarget struct {
	Memory   string   `json:"memory"`
	Shard    string   `json:"shard"`
	Repo     string   `json:"repo"`
	Memories []string `json:"memories"`
	Action   string   `json:"action"`
}

// gateDockedCall is the single enforcement point for MCP tools and REST /v1/tools/{name}. For a
// connected AI app it: answers paused apps with an explicit notice, checks the Space named in the
// call against the app's grant, and scopes every recall made while serving the call to the Spaces
// the app may read (hiding paused Spaces and notes). Owner/operator calls pass through untouched.
func (tb *Toolbox) gateDockedCall(ctx context.Context, tool string, raw json.RawMessage) (context.Context, any, error) {
	g, docked := tb.dockedGrantFromCtx(ctx)
	if !docked {
		return ctx, nil, nil
	}
	isMemoryTool := tool != "verify" && tool != "verifyReceipt"
	if g.Paused && isMemoryTool {
		return ctx, pausedNotice(g.ClientID), nil
	}
	var t dockCallTarget
	if len(raw) > 0 {
		_ = json.Unmarshal(raw, &t)
	}
	write := tool == "remember" || dockWriteActions[strings.ToLower(strings.TrimSpace(t.Action))]
	spaces := append([]string{firstNonEmpty(t.Memory, t.Shard, t.Repo)}, t.Memories...)
	for _, sp := range spaces {
		sp = strings.TrimSpace(sp)
		if sp == "" {
			continue
		}
		if write && !g.CanWrite(sp) {
			return ctx, nil, spaceForbidden(g, sp, "write")
		}
		if !write && !g.CanRead(sp) {
			return ctx, nil, spaceForbidden(g, sp, "read")
		}
	}
	return memory.WithRecallScope(ctx, g.CanRead, true), nil, nil
}

func spaceForbidden(g DockGrant, space, op string) error {
	return fmt.Errorf("%w: %s may not %s Space %q (allowed: %s). The user can change this in the Nektar dashboard or with `nektar dock %s --allow %s`",
		ErrSpaceForbidden, g.ClientID, op, space, strings.Join(append(append([]string{}, g.AllowRW...), g.AllowRO...), ", "), g.ClientID, space)
}

// --- Access log --------------------------------------------------------------------------------

type accessRef struct {
	Shard string `json:"shard"`
	Seq   int64  `json:"seq"`
}

// logDockedAccess records which connected app read or wrote which notes (local, never anchored).
func (tb *Toolbox) logDockedAccess(ctx context.Context, tool string, res any) {
	g, docked := tb.dockedGrantFromCtx(ctx)
	if !docked || res == nil || tb.mem == nil || tb.mem.DB() == nil {
		return
	}
	op := "read"
	if tool == "remember" {
		op = "write"
	}
	b, err := json.Marshal(res)
	if err != nil {
		return
	}
	var shape struct {
		accessRef
		Items     []accessRef `json:"items"`
		Fragments []accessRef `json:"fragments"`
		Sources   []accessRef `json:"sources"`
	}
	if json.Unmarshal(b, &shape) != nil {
		return
	}
	refs := append(append(append([]accessRef{}, shape.Items...), shape.Fragments...), shape.Sources...)
	if shape.Shard != "" && shape.Seq > 0 {
		refs = append(refs, shape.accessRef)
	}
	if len(refs) == 0 {
		return
	}
	recs := make([]store.AccessLogRecord, 0, len(refs))
	seen := map[accessRef]bool{}
	for _, r := range refs {
		if r.Shard == "" || seen[r] {
			continue
		}
		seen[r] = true
		recs = append(recs, store.AccessLogRecord{Client: g.ClientID, Op: op, Shard: r.Shard, Seq: r.Seq, Tool: tool})
	}
	_ = tb.mem.DB().AppendAccessLog(recs)
}
