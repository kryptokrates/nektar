package server

import (
	"context"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/kryptokrates/nektar/internal/eventbus"
)

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if s := strings.TrimSpace(v); s != "" {
			return s
		}
	}
	return ""
}

type callerLabelKey struct{}

// WithCallerLabel attaches a human-readable AI client label to ctx for X-Ray attribution.
func WithCallerLabel(ctx context.Context, label string) context.Context {
	if strings.TrimSpace(label) == "" {
		return ctx
	}
	return context.WithValue(ctx, callerLabelKey{}, strings.TrimSpace(label))
}

// CallerLabelFromContext returns the inferred AI client label from ctx, defaulting to "MCP Agent".
func CallerLabelFromContext(ctx context.Context) string {
	if ctx != nil {
		if v, ok := ctx.Value(callerLabelKey{}).(string); ok && v != "" {
			return v
		}
	}
	return "MCP Agent"
}

func inferCallerLabel(r *http.Request) string {
	if r == nil {
		return "MCP Agent"
	}
	if ag := strings.TrimSpace(r.Header.Get("X-Nektar-Agent")); ag != "" {
		return ag
	}
	ua := strings.ToLower(r.Header.Get("User-Agent"))
	switch {
	case strings.Contains(ua, "claude"):
		return "Claude Code"
	case strings.Contains(ua, "cursor"):
		return "Cursor"
	case strings.Contains(ua, "codex"):
		return "Codex CLI"
	case strings.Contains(ua, "hermes"):
		return "Hermes"
	case strings.Contains(ua, "openclaw"):
		return "OpenClaw"
	case strings.Contains(ua, "antigravity") || strings.Contains(ua, "gemini"):
		return "Antigravity"
	case strings.Contains(ua, "windsurf"):
		return "Windsurf"
	case strings.Contains(ua, "zed"):
		return "Zed"
	case strings.Contains(ua, "vscode") || strings.Contains(ua, "visual studio code"):
		return "VS Code"
	case strings.Contains(ua, "mozilla") || strings.Contains(ua, "chrome") || strings.Contains(ua, "safari"):
		return "Dashboard"
	default:
		return "MCP Agent"
	}
}

// XRayEvent captures one live cross-agent recall, write, or grounding operation.
type XRayEvent struct {
	ID          string `json:"id"`
	At          int64  `json:"at"`
	Agent       string `json:"agent"`
	Action      string `json:"action"` // recall | remember | ground
	Shard       string `json:"shard"`
	Count       int    `json:"count"`
	TokensSaved int64  `json:"tokensSaved"`
	LatencyMs   int64  `json:"latencyMs"`
	Summary     string `json:"summary,omitempty"`
}

// ShardHandoff summarizes cross-agent collaboration on a single memory shard.
type ShardHandoff struct {
	Shard       string   `json:"shard"`
	WrittenBy   string   `json:"writtenBy,omitempty"`
	RecalledBy  []string `json:"recalledBy,omitempty"`
	RecallCount int      `json:"recallCount"`
	TokensSaved int64    `json:"tokensSaved"`
}

// XRayTracker maintains a bounded in-memory flight recorder of cross-agent memory activity.
type XRayTracker struct {
	mu       sync.RWMutex
	seq      atomic.Int64
	events   []XRayEvent
	handoffs map[string]*ShardHandoff
}

func newXRayTracker() *XRayTracker {
	return &XRayTracker{
		events:   make([]XRayEvent, 0, 48),
		handoffs: make(map[string]*ShardHandoff),
	}
}

// Record appends an X-Ray event, updates per-shard cross-agent handoff stats, and publishes onto bus.
func (x *XRayTracker) Record(bus *eventbus.Bus, ev XRayEvent) {
	if x == nil {
		return
	}
	idNum := x.seq.Add(1)
	if ev.ID == "" {
		ev.ID = fmt.Sprintf("xr-%d", idNum)
	}
	if ev.At == 0 {
		ev.At = time.Now().Unix()
	}
	if strings.TrimSpace(ev.Agent) == "" {
		ev.Agent = "MCP Agent"
	}
	x.mu.Lock()
	x.events = append([]XRayEvent{ev}, x.events...)
	if len(x.events) > 48 {
		x.events = x.events[:48]
	}
	if ev.Shard != "" {
		x.recordShardHandoffLocked(ev)
	}
	x.mu.Unlock()
	if bus != nil {
		bus.Publish("system:xray", "xray:"+ev.Action, ev.Shard)
	}
}

func (x *XRayTracker) recordShardHandoffLocked(ev XRayEvent) {
	ho, ok := x.handoffs[ev.Shard]
	if !ok {
		ho = &ShardHandoff{Shard: ev.Shard}
		x.handoffs[ev.Shard] = ho
	}
	switch ev.Action {
	case "remember":
		ho.WrittenBy = ev.Agent
	case "recall", "ground":
		ho.RecallCount++
		ho.TokensSaved += ev.TokensSaved
		if !slices.Contains(ho.RecalledBy, ev.Agent) {
			ho.RecalledBy = append(ho.RecalledBy, ev.Agent)
		}
	}
}

// Snapshot returns a copy of recent X-Ray events and per-shard handoff summaries.
func (x *XRayTracker) Snapshot() ([]XRayEvent, map[string]ShardHandoff) {
	if x == nil {
		return nil, nil
	}
	x.mu.RLock()
	defer x.mu.RUnlock()
	evs := append([]XRayEvent(nil), x.events...)
	hos := make(map[string]ShardHandoff, len(x.handoffs))
	for k, v := range x.handoffs {
		cp := *v
		cp.RecalledBy = append([]string(nil), v.RecalledBy...)
		hos[k] = cp
	}
	return evs, hos
}
