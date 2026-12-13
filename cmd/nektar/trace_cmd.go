package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/kryptokrates/nektar/internal/memory"
	"github.com/kryptokrates/nektar/internal/policy"
	"github.com/kryptokrates/nektar/internal/server"
)

type traceQueryArgs struct {
	space       string
	noteSeq     int64
	sessionID   string
	showPayload bool
	limit       int
	asJSON      bool
}

func queryLiveDaemonTraces(info *server.DaemonInfo, qArgs traceQueryArgs) error {
	q := url.Values{}
	if qArgs.space != "" {
		q.Set("space", qArgs.space)
	}
	if qArgs.noteSeq > 0 {
		q.Set("note", strconv.FormatInt(qArgs.noteSeq, 10))
	}
	if s := strings.TrimSpace(qArgs.sessionID); s != "" {
		q.Set("session", s)
	}
	if qArgs.showPayload {
		q.Set("payload", "1")
	}
	q.Set("limit", strconv.Itoa(qArgs.limit))
	out, err := callLiveAPI(info, http.MethodGet, "/v1/traces?"+q.Encode(), nil)
	if err != nil {
		return err
	}
	if qArgs.asJSON {
		return printJSON(out)
	}
	raw, _ := json.Marshal(out)
	var parsed struct {
		Traces []memory.TraceView `json:"traces"`
	}
	_ = json.Unmarshal(raw, &parsed)
	printTraceTimeline(qArgs.space, qArgs.noteSeq, qArgs.sessionID, parsed.Traces, qArgs.showPayload)
	return nil
}

// cmdTrace implements `nektar trace`: inspect hash-chained Execution Traces (`ClassTrace`)
// for a Space, an agent session (`--session <id>`), or a Note's `WITH RECURSIVE` lineage (`--note <seq>`).
func cmdTrace(args []string) error {
	fs := flag.NewFlagSet("trace", flag.ContinueOnError)
	memFlag := fs.String("memory", "", "Space to inspect (alias: --space)")
	noteSeq := fs.Int64("note", 0, "Show recursive execution trace lineage behind Note #<seq>")
	sessionID := fs.String("session", "", "Show chronological execution trace chain for agent session <id>")
	showPayload := fs.Bool("payload", false, "Decrypt and print Zstd-compressed tool/diff payloads")
	limit := fs.Int("limit", 50, "Maximum trace transitions to display")
	asJSON := fs.Bool("json", false, "Machine-readable JSON output")
	dataDir := fs.String("data-dir", "", "Data directory override")
	netName := fs.String("network", "", "Network override")
	pos, err := parseMemoryArgs(fs, args)
	if err != nil {
		return err
	}
	space := strings.TrimSpace(*memFlag)
	if space == "" && len(pos) > 0 {
		space = strings.TrimSpace(pos[0])
	}
	if *noteSeq > 0 && space == "" {
		space = resolveActiveMemory(resolveMemoryDataDir(*dataDir, *netName), "")
	}

	if info, ok := detectDaemon(*dataDir, *netName); ok {
		return queryLiveDaemonTraces(info, traceQueryArgs{
			space:       space,
			noteSeq:     *noteSeq,
			sessionID:   *sessionID,
			showPayload: *showPayload,
			limit:       *limit,
			asJSON:      *asJSON,
		})
	}

	ctx := context.Background()
	dir := resolveMemoryDataDir(*dataDir, *netName)
	mem, cleanup, err := openMemoryNode(ctx, *netName, dir)
	if err != nil {
		return err
	}
	defer cleanup()

	owner := policy.Principal{Type: "User", ID: "owner", Level: 100}
	var traces []memory.TraceView
	switch {
	case *noteSeq > 0:
		traces, err = mem.InspectNoteLineage(ctx, space, *noteSeq, *showPayload, owner)
	case strings.TrimSpace(*sessionID) != "":
		traces, err = mem.InspectSessionTraces(ctx, space, strings.TrimSpace(*sessionID), *showPayload, *limit, owner)
	default:
		traces, err = mem.ListSpaceTraceViews(ctx, space, *showPayload, *limit, owner)
	}
	if err != nil {
		return err
	}
	if *asJSON {
		return printJSON(map[string]any{
			"space":   space,
			"note":    *noteSeq,
			"session": *sessionID,
			"count":   len(traces),
			"traces":  traces,
		})
	}
	printTraceTimeline(space, *noteSeq, *sessionID, traces, *showPayload)
	return nil
}

func printTraceTimeline(space string, noteSeq int64, sessionID string, traces []memory.TraceView, showPayload bool) {
	switch {
	case noteSeq > 0:
		fmt.Printf("Execution Trace Lineage for %s#%d (%d step(s))\n", space, noteSeq, len(traces))
	case sessionID != "":
		fmt.Printf("Execution Trace Chain for session %q (%d step(s))\n", sessionID, len(traces))
	default:
		label := space
		if label == "" {
			label = "all Spaces"
		}
		fmt.Printf("Recent Execution Traces in %s (%d step(s))\n", label, len(traces))
	}
	if len(traces) == 0 {
		fmt.Println("  (no execution traces found)")
		return
	}
	for _, tv := range traces {
		ct := tv.Transition
		ts := time.UnixMilli(ct.TimestampMS).UTC().Format("2006-01-02 15:04:05")
		lockBadge := ""
		if tv.Level >= memory.LockedNoteLevel {
			lockBadge = " 🔒Locked"
		}
		toolPart := ""
		if ct.ToolName != "" {
			toolPart = ":" + ct.ToolName
		}
		prevShort := ct.PrevTraceHash
		if len(prevShort) >= 10 {
			prevShort = prevShort[:10]
		}
		fmt.Printf("  [%s] %s#%d step=%d %s%s (%s)%s prev=%s\n",
			ts, ct.Space, tv.Seq, ct.SessionSeq, ct.EventKind, toolPart, ct.Client, lockBadge, prevShort)
		if ct.Summary != "" {
			fmt.Printf("      %s\n", ct.Summary)
		}
		if showPayload && tv.Payload != "" {
			fmt.Printf("      --- payload ---\n      %s\n", strings.ReplaceAll(strings.TrimSpace(tv.Payload), "\n", "\n      "))
		} else if tv.PayloadPruned {
			fmt.Println("      (side-payload compacted; cryptographic transition hash & Merkle leaf intact)")
		}
	}
}

func parseCompactOlderThan(raw string) (time.Duration, error) {
	s := strings.ToLower(strings.TrimSpace(raw))
	if s == "" || s == "0" {
		return 0, nil
	}
	if strings.HasSuffix(s, "d") {
		days, err := strconv.Atoi(strings.TrimSuffix(s, "d"))
		if err != nil || days < 0 {
			return 0, fmt.Errorf("invalid --older-than %q (e.g. 90d or 720h)", raw)
		}
		return time.Duration(days) * 24 * time.Hour, nil
	}
	d, err := time.ParseDuration(s)
	if err != nil || d < 0 {
		return 0, fmt.Errorf("invalid --older-than %q (e.g. 90d or 720h)", raw)
	}
	return d, nil
}

// cmdOpsCompactTraces implements `nektar ops compact-traces [--older-than 90d] [--max-mb 512]`.
func cmdOpsCompactTraces(args []string) error {
	fs := flag.NewFlagSet("ops compact-traces", flag.ContinueOnError)
	olderThan := fs.String("older-than", "90d", "Prune trace side-payloads older than duration (e.g. 90d, 720h, 0 to disable)")
	maxMB := fs.Int64("max-mb", 512, "Maximum total MiB of retained trace side-payloads (-1 for unlimited)")
	asJSON := fs.Bool("json", false, "Machine-readable JSON output")
	dataDir := fs.String("data-dir", "", "Data directory override")
	netName := fs.String("network", "", "Network override")
	if err := fs.Parse(args); err != nil {
		return err
	}
	dur, err := parseCompactOlderThan(*olderThan)
	if err != nil {
		return err
	}

	if info, ok := detectDaemon(*dataDir, *netName); ok {
		out, err := callLiveAPI(info, http.MethodPost, "/v1/traces/compact", map[string]any{
			"olderThanSec": int64(dur.Seconds()),
			"maxMb":        *maxMB,
		})
		if err != nil {
			return err
		}
		if *asJSON {
			return printJSON(out)
		}
		raw, _ := json.Marshal(out)
		var res struct {
			DeletedRows int   `json:"deletedRows"`
			FreedBytes  int64 `json:"freedBytes"`
		}
		_ = json.Unmarshal(raw, &res)
		fmt.Printf("✓ Compacted %d trace side-payload(s) (%d bytes freed; transition hash chains & Merkle proofs intact)\n", res.DeletedRows, res.FreedBytes)
		return nil
	}

	ctx := context.Background()
	dir := resolveMemoryDataDir(*dataDir, *netName)
	mem, cleanup, err := openMemoryNode(ctx, *netName, dir)
	if err != nil {
		return err
	}
	defer cleanup()

	deleted, freed, err := mem.CompactTraces(dur, *maxMB)
	if err != nil {
		return err
	}
	if *asJSON {
		return printJSON(map[string]any{"ok": true, "deletedRows": deleted, "freedBytes": freed})
	}
	fmt.Printf("✓ Compacted %d trace side-payload(s) (%d bytes freed; transition hash chains & Merkle proofs intact)\n", deleted, freed)
	return nil
}
