package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"net/http"
	"sort"
	"strings"
	"time"

	"github.com/kryptokrates/nektar/internal/server"
)

// grantFlags are the per-app permission flags accepted by `nektar dock <app> ...`.
type grantFlags struct {
	allow        *string
	readOnly     *string
	defaultSpace *string
	locked       *string
}

func registerGrantFlags(fs *flag.FlagSet) grantFlags {
	return grantFlags{
		allow:        fs.String("allow", "", "Spaces this app may read and write (comma list, globs; +name / -name to add/remove; * = all)"),
		readOnly:     fs.String("read-only", "", "Spaces this app may only read (comma list, globs, e.g. \"bought/*\")"),
		defaultSpace: fs.String("default-space", "", "Space for notes when the app names none (default: the repo it works in)"),
		locked:       fs.String("locked", "", "Let this app read Locked notes: a duration (8h, 30m), \"forever\", or \"off\""),
	}
}

func (g grantFlags) set() bool {
	return *g.allow != "" || *g.readOnly != "" || *g.defaultSpace != "" || *g.locked != ""
}

func (g grantFlags) update() server.DockGrantUpdate {
	var u server.DockGrantUpdate
	if a := strings.TrimSpace(*g.allow); a != "" {
		var adds, removes, replace []string
		for _, part := range strings.Split(a, ",") {
			p := strings.TrimSpace(part)
			switch {
			case strings.HasPrefix(p, "+"):
				adds = append(adds, strings.TrimPrefix(p, "+"))
			case strings.HasPrefix(p, "-"):
				removes = append(removes, strings.TrimPrefix(p, "-"))
			case p != "":
				replace = append(replace, p)
			}
		}
		if len(replace) > 0 {
			u.AllowRW = &replace
		}
		u.AddRW, u.RemoveRW = adds, removes
	}
	if ro := strings.TrimSpace(*g.readOnly); ro != "" {
		list := strings.Split(ro, ",")
		u.AllowRO = &list
	}
	if ds := strings.TrimSpace(*g.defaultSpace); ds != "" {
		u.DefaultSpace = &ds
	}
	if l := strings.TrimSpace(*g.locked); l != "" {
		u.LockedFor = &l
	}
	return u
}

// applyGrant sends a grant change to the running daemon, or writes it to the local store.
func applyGrant(dataDir, netName, client string, u server.DockGrantUpdate, reset bool) (server.DockGrantView, error) {
	if info, ok := detectDaemon(dataDir, netName); ok {
		body := map[string]any{"client": client, "reset": reset}
		b, _ := json.Marshal(u)
		_ = json.Unmarshal(b, &body)
		body["client"], body["reset"] = client, reset
		out, err := callLiveAPI(info, http.MethodPost, "/v1/dock/grants", body)
		if err != nil {
			return server.DockGrantView{}, err
		}
		raw, _ := json.Marshal(out)
		var resp struct {
			Grant server.DockGrantView `json:"grant"`
		}
		if err := json.Unmarshal(raw, &resp); err != nil {
			return server.DockGrantView{}, err
		}
		return resp.Grant, nil
	}
	ctx := context.Background()
	mem, cleanup, err := openMemoryNode(ctx, netName, resolveMemoryDataDir(dataDir, netName))
	if err != nil {
		return server.DockGrantView{}, err
	}
	defer cleanup()
	return server.UpdateDockGrantInDB(mem, client, u, reset)
}

func describeGrant(v server.DockGrantView) string {
	access := "all Spaces"
	if !(len(v.AllowRW) == 1 && v.AllowRW[0] == "*") {
		access = "read+write: " + strings.Join(v.AllowRW, ", ")
		if len(v.AllowRW) == 0 {
			access = "read+write: none"
		}
	}
	if len(v.AllowRO) > 0 {
		access += "; read-only: " + strings.Join(v.AllowRO, ", ")
	}
	locked := "Locked notes hidden"
	switch {
	case v.LockedActive && v.LockedExpires == "never":
		locked = "can read Locked notes"
	case v.LockedActive:
		locked = "can read Locked notes until " + v.LockedExpires
	}
	state := ""
	if v.Paused {
		state = " · PAUSED"
	}
	def := ""
	if v.DefaultSpace != "" {
		def = " · writes to " + v.DefaultSpace
	}
	return fmt.Sprintf("%s · %s%s%s", access, locked, def, state)
}

// cmdDockGrantSub handles `nektar dock pause|resume|reset <app>`.
func cmdDockGrantSub(sub string, args []string) error {
	fs := flag.NewFlagSet("dock "+sub, flag.ContinueOnError)
	dataDir := fs.String("data-dir", "", "Data directory override")
	netName := fs.String("network", "", "Network override")
	pos, err := parseInterspersedFlags(fs, args)
	if err != nil {
		return err
	}
	if len(pos) == 0 {
		return fmt.Errorf("usage: nektar dock %s <app>   (e.g. nektar dock %s cursor)", sub, sub)
	}
	var u server.DockGrantUpdate
	reset := false
	switch sub {
	case "pause":
		t := true
		u.Paused = &t
	case "resume":
		f := false
		u.Paused = &f
	case "reset", "revoke":
		reset = true
	}
	for _, client := range pos {
		v, err := applyGrant(*dataDir, *netName, client, u, reset)
		if err != nil {
			return err
		}
		switch sub {
		case "pause":
			fmt.Printf("⏸ %s paused — it gets an explicit \"memory is paused\" notice and cannot read or save notes. Resume with `nektar dock resume %s`.\n", v.ClientID, v.ClientID)
		case "resume":
			fmt.Printf("▶ %s resumed — %s\n", v.ClientID, describeGrant(v))
		default:
			fmt.Printf("↺ %s reset to defaults — %s\n", v.ClientID, describeGrant(v))
		}
	}
	return nil
}

// fetchGrantViews loads effective grants for `nektar dock status` (live daemon, else local store).
func fetchGrantViews(dataDir, netName string) map[string]server.DockGrantView {
	if info, ok := detectDaemon(dataDir, netName); ok {
		out, err := callLiveAPI(info, http.MethodGet, "/v1/dock/grants", nil)
		if err != nil {
			return nil
		}
		raw, _ := json.Marshal(out)
		var resp struct {
			Grants map[string]server.DockGrantView `json:"grants"`
		}
		if json.Unmarshal(raw, &resp) == nil {
			return resp.Grants
		}
		return nil
	}
	ctx := context.Background()
	mem, cleanup, err := openMemoryNode(ctx, netName, resolveMemoryDataDir(dataDir, netName))
	if err != nil {
		return nil
	}
	defer cleanup()
	return server.DockGrantsInDB(mem)
}

func grantColumns(v server.DockGrantView, ok bool) (access, locked, paused string) {
	if !ok {
		return "all", "-", "-"
	}
	access = "all"
	if !(len(v.AllowRW) == 1 && v.AllowRW[0] == "*") {
		access = strings.Join(v.AllowRW, ",")
		if access == "" {
			access = "none"
		}
	}
	if len(v.AllowRO) > 0 {
		access += " +ro:" + strings.Join(v.AllowRO, ",")
	}
	locked = "-"
	if v.LockedActive {
		locked = "yes"
		if v.LockedExpires != "never" && v.LockedExpires != "" {
			if t, err := time.Parse(time.RFC3339, v.LockedExpires); err == nil {
				locked = time.Until(t).Truncate(time.Minute).String() + " left"
			}
		}
	}
	paused = "-"
	if v.Paused {
		paused = "PAUSED"
	}
	return access, locked, paused
}

// cmdSpaceState handles `nektar mem pause|resume|archive <space> [-seq N]`.
func cmdSpaceState(state string) func([]string) error {
	return func(args []string) error {
		fs := flag.NewFlagSet("mem "+state, flag.ContinueOnError)
		seq := fs.Int64("seq", 0, "pause/resume a single note instead of the whole Space")
		dataDir := fs.String("data-dir", "", "Data directory override")
		netName := fs.String("network", "", "Network override")
		memFlag := fs.String("memory", "", "Space (alias: --space)")
		pos, err := parseMemoryArgs(fs, args)
		if err != nil {
			return err
		}
		space := strings.TrimSpace(*memFlag)
		if space == "" && len(pos) > 0 {
			space = pos[0]
		}
		if space == "" {
			return fmt.Errorf("usage: nektar mem %s <space> [-seq N]", state)
		}
		if *seq > 0 && state == "archive" {
			return errors.New("archive applies to whole Spaces; use `nektar mem pause <space> -seq N` for one note")
		}
		paused := state == "pause"
		apiState := map[string]string{"pause": "paused", "resume": "active", "archive": "archived"}[state]
		if info, ok := detectDaemon(*dataDir, *netName); ok {
			if *seq > 0 {
				_, err = callLiveAPI(info, http.MethodPost, "/v1/notes/pause", map[string]any{"space": space, "seq": *seq, "paused": paused})
			} else {
				_, err = callLiveAPI(info, http.MethodPost, "/v1/spaces/state", map[string]any{"space": space, "state": apiState})
			}
		} else {
			ctx := context.Background()
			mem, cleanup, oErr := openMemoryNode(ctx, *netName, resolveMemoryDataDir(*dataDir, *netName))
			if oErr != nil {
				return oErr
			}
			defer cleanup()
			if *seq > 0 {
				err = mem.SetNotePaused(space, *seq, paused)
			} else {
				err = mem.SetSpaceState(space, apiState)
			}
		}
		if err != nil {
			return err
		}
		what := fmt.Sprintf("Space %q", space)
		if *seq > 0 {
			what = fmt.Sprintf("note %s#%d", space, *seq)
		}
		switch state {
		case "pause":
			fmt.Printf("⏸ %s is now hidden from AI apps (still visible to you). Undo: `nektar mem resume %s`\n", what, strings.TrimSpace(space+" "+seqFlag(*seq)))
		case "resume":
			fmt.Printf("▶ %s is visible to AI apps again.\n", what)
		case "archive":
			fmt.Printf("🗄 %s archived — hidden from AI apps and from search across Spaces. Undo: `nektar mem resume %s`\n", what, space)
		}
		return nil
	}
}

func seqFlag(seq int64) string {
	if seq > 0 {
		return fmt.Sprintf("-seq %d", seq)
	}
	return ""
}

// cmdAccessLog handles `nektar mem access-log [space] [-seq N]`: which app read or wrote which notes.
func cmdAccessLog(args []string) error {
	fs := flag.NewFlagSet("mem access-log", flag.ContinueOnError)
	seq := fs.Int64("seq", 0, "only this note")
	limit := fs.Int("limit", 50, "max entries")
	asJSON := fs.Bool("json", false, "machine-readable output")
	dataDir := fs.String("data-dir", "", "Data directory override")
	netName := fs.String("network", "", "Network override")
	memFlag := fs.String("memory", "", "Space (alias: --space)")
	pos, err := parseMemoryArgs(fs, args)
	if err != nil {
		return err
	}
	space := strings.TrimSpace(*memFlag)
	if space == "" && len(pos) > 0 {
		space = pos[0]
	}
	info, ok := detectDaemon(*dataDir, *netName)
	if !ok {
		return errors.New("the access log is kept by the running daemon — start it with `nektar up`")
	}
	q := fmt.Sprintf("/v1/access-log?limit=%d&seq=%d&space=%s", *limit, *seq, space)
	out, err := callLiveAPI(info, http.MethodGet, q, nil)
	if err != nil {
		return err
	}
	if *asJSON {
		return printJSON(out)
	}
	raw, _ := json.Marshal(out)
	var resp struct {
		Entries []struct {
			TS     int64  `json:"ts"`
			Client string `json:"client"`
			Op     string `json:"op"`
			Shard  string `json:"shard"`
			Seq    int64  `json:"seq"`
			Tool   string `json:"tool"`
		} `json:"entries"`
	}
	_ = json.Unmarshal(raw, &resp)
	if len(resp.Entries) == 0 {
		fmt.Println("No app activity recorded yet.")
		return nil
	}
	sort.SliceStable(resp.Entries, func(i, j int) bool { return resp.Entries[i].TS > resp.Entries[j].TS })
	for _, e := range resp.Entries {
		verb := map[string]string{"read": "Read by", "write": "Written by"}[e.Op]
		fmt.Printf("  %-12s %-14s %s#%d  (%s, %s)\n", verb, e.Client, e.Shard, e.Seq, e.Tool, agoString(e.TS))
	}
	return nil
}

func agoString(ts int64) string {
	d := time.Since(time.Unix(ts, 0)).Truncate(time.Second)
	switch {
	case d < time.Minute:
		return "just now"
	case d < time.Hour:
		return fmt.Sprintf("%d min ago", int(d.Minutes()))
	case d < 24*time.Hour:
		return fmt.Sprintf("%d h ago", int(d.Hours()))
	default:
		return fmt.Sprintf("%d d ago", int(d.Hours()/24))
	}
}
