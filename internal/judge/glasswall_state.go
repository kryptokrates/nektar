package judge

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/kryptokrates/nektar/internal/glasswall"
)

const (
	kindGlassWallConfig       = "glasswall-config"
	kindGlassWallLearned      = "glasswall-learned"
	kindGlassWallLearnedClear = "glasswall-learned-clear"
	kindDisciplineConfig      = "discipline-config"
	kindGateDecision          = "gate-decision"
)

// DisciplineConfig stores workflow discipline rules as a signed __policies__ fragment.
type DisciplineConfig struct {
	RequireVerify bool     `json:"requireVerify"`
	TDD           bool     `json:"tdd"`
	FreezePaths   []string `json:"freezePaths,omitempty"`
	UpdatedAt     int64    `json:"updatedAt,omitempty"`
}

// GateDecisionEvent stores one pre-tool gate decision as a signed __access__ fragment.
type GateDecisionEvent struct {
	AtUnix    int64  `json:"atUnix"`
	Agent     string `json:"agent"`
	Allow     bool   `json:"allow"`
	Reason    string `json:"reason,omitempty"`
	Receipt   string `json:"receipt,omitempty"`
	Space     string `json:"space,omitempty"`
	ToolClass string `json:"toolClass,omitempty"`
	Prefix    string `json:"prefix,omitempty"`
	Seq       int64  `json:"seq,omitempty"`
	HDP       string `json:"hdp,omitempty"`
}

func (s *Service) latestPolicyFragmentPayload(kind string, dst any) bool {
	if s == nil || s.db == nil {
		return false
	}
	frags, err := s.db.ListFragments(PoliciesShard)
	if err != nil {
		return false
	}
	for _, f := range slices.Backward(frags) {
		if f.Forgotten || len(f.Data) == 0 || !strictStoredFragmentHDPValid(f) {
			continue
		}
		var env struct {
			Kind    string          `json:"kind"`
			Payload json.RawMessage `json:"payload"`
		}
		if json.Unmarshal(f.Data, &env) == nil && env.Kind == kind && len(env.Payload) > 0 {
			if json.Unmarshal(env.Payload, dst) == nil {
				return true
			}
		}
	}
	return false
}

// SaveGlassWallConfig appends a signed glasswall-config fragment to __policies__.
func (s *Service) SaveGlassWallConfig(ctx context.Context, cfg *glasswall.Config) (*glasswall.Config, error) {
	if cfg == nil {
		cfg = glasswall.NewDefaultConfig()
	}
	cfg.Version = glasswall.ConfigVersion
	if _, _, err := s.CommitSystemAuditRecord(ctx, PoliciesShard, kindGlassWallConfig, map[string]any{
		"kind":    kindGlassWallConfig,
		"payload": cfg,
		"savedAt": time.Now().Unix(),
	}, false); err != nil {
		return nil, fmt.Errorf("judge: commit glass-wall config fragment: %w", err)
	}
	return cfg, nil
}

// LoadGlassWallConfig replays the latest signed glasswall-config fragment from __policies__.
func (s *Service) LoadGlassWallConfig() *glasswall.Config {
	var cfg glasswall.Config
	if s.latestPolicyFragmentPayload(kindGlassWallConfig, &cfg) && cfg.Version == glasswall.ConfigVersion {
		return &cfg
	}
	return glasswall.NewDefaultConfig()
}

// SaveDisciplineConfig appends a signed discipline-config fragment to __policies__.
func (s *Service) SaveDisciplineConfig(ctx context.Context, cfg DisciplineConfig) (DisciplineConfig, error) {
	cfg.UpdatedAt = time.Now().Unix()
	if _, _, err := s.CommitSystemAuditRecord(ctx, PoliciesShard, kindDisciplineConfig, map[string]any{
		"kind":    kindDisciplineConfig,
		"payload": cfg,
	}, false); err != nil {
		return DisciplineConfig{}, fmt.Errorf("judge: commit discipline config fragment: %w", err)
	}
	return cfg, nil
}

// LoadDisciplineConfig replays the latest signed discipline-config fragment from __policies__.
func (s *Service) LoadDisciplineConfig() DisciplineConfig {
	var cfg DisciplineConfig
	_ = s.latestPolicyFragmentPayload(kindDisciplineConfig, &cfg)
	return cfg
}

// RecordGlassWallLearned validates via shellcanon AST prefix rules (dropping unsafe/secret-bearing
// inputs silently) and appends a safe learned prefix observation fragment to __access__.
func (s *Service) RecordGlassWallLearned(ctx context.Context, e glasswall.LearnedEntry) error {
	prefix, pErr := glasswall.ValidateAndExtractPrefix(e.ToolClass, e.Prefix)
	if pErr != nil {
		return nil //nolint:nilerr // unsafe/compound/secret-bearing targets are intentionally ignored during opt-in learning
	}
	e.Prefix = prefix
	e.Agent = glasswall.NormalizeAgentID(e.Agent)
	if e.Agent == "" {
		return nil
	}
	if strings.TrimSpace(e.Space) == "" {
		e.Space = "safety"
	}
	if strings.TrimSpace(e.ToolClass) == "" {
		e.ToolClass = "shell"
	}
	if e.LastAtUnix <= 0 {
		e.LastAtUnix = time.Now().Unix()
	}
	if e.Count <= 0 {
		e.Count = 1
	}
	_, _, err := s.CommitSystemAuditRecord(ctx, AccessLogShard, kindGlassWallLearned, map[string]any{
		"kind":    kindGlassWallLearned,
		"payload": e,
	}, false)
	return err
}

// ClearGlassWallLearned appends a retraction event for learned prefixes to __access__.
func (s *Service) ClearGlassWallLearned(ctx context.Context, agent string, prefixes []string) error {
	_, _, err := s.CommitSystemAuditRecord(ctx, AccessLogShard, kindGlassWallLearnedClear, map[string]any{
		"kind":     kindGlassWallLearnedClear,
		"agent":    glasswall.NormalizeAgentID(agent),
		"prefixes": prefixes,
		"atUnix":   time.Now().Unix(),
	}, false)
	return err
}

type gwLearnedKey struct{ agent, space, tool, prefix string }

func applyGlassWallLearnedEvent(agg map[gwLearnedKey]glasswall.LearnedEntry, raw []byte) {
	var env struct {
		Kind     string          `json:"kind"`
		Payload  json.RawMessage `json:"payload"`
		Agent    string          `json:"agent"`
		Prefixes []string        `json:"prefixes"`
	}
	if json.Unmarshal(raw, &env) != nil {
		return
	}
	if env.Kind == kindGlassWallLearned {
		var e glasswall.LearnedEntry
		if json.Unmarshal(env.Payload, &e) != nil || e.Prefix == "" {
			return
		}
		e.Agent = glasswall.NormalizeAgentID(e.Agent)
		k := gwLearnedKey{e.Agent, e.Space, e.ToolClass, e.Prefix}
		prev := agg[k]
		prev.Agent, prev.Space, prev.ToolClass, prev.Prefix = e.Agent, e.Space, e.ToolClass, e.Prefix
		prev.Count += max(e.Count, 1)
		prev.LastAtUnix = max(prev.LastAtUnix, e.LastAtUnix)
		agg[k] = prev
		return
	}
	if env.Kind != kindGlassWallLearnedClear {
		return
	}
	clrAgent := glasswall.NormalizeAgentID(env.Agent)
	rm := make(map[string]bool, len(env.Prefixes))
	for _, p := range env.Prefixes {
		rm[strings.TrimSpace(p)] = true
	}
	for k := range agg {
		if (clrAgent == "" || k.agent == clrAgent) && (len(rm) == 0 || rm[k.prefix]) {
			delete(agg, k)
		}
	}
}

// ListGlassWallLearned replays active learned prefix observations from __access__.
func (s *Service) ListGlassWallLearned(agent, space string) []glasswall.LearnedEntry {
	out := []glasswall.LearnedEntry{}
	if s == nil || s.db == nil {
		return out
	}
	frags, err := s.db.ListFragments(AccessLogShard)
	if err != nil {
		return out
	}
	agg := make(map[gwLearnedKey]glasswall.LearnedEntry)
	for _, f := range frags {
		if !f.Forgotten && len(f.Data) > 0 && strictStoredFragmentHDPValid(f) {
			applyGlassWallLearnedEvent(agg, f.Data)
		}
	}
	normAgent := glasswall.NormalizeAgentID(agent)
	for _, e := range agg {
		if (agent == "" || e.Agent == normAgent) && (space == "" || e.Space == space) {
			out = append(out, e)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].LastAtUnix > out[j].LastAtUnix })
	return out
}

// RecordGateDecision appends a signed gate-decision event fragment to __access__.
func (s *Service) RecordGateDecision(ctx context.Context, ev GateDecisionEvent) (GateDecisionEvent, error) {
	if ev.AtUnix <= 0 {
		ev.AtUnix = time.Now().Unix()
	}
	ev.Agent = glasswall.NormalizeAgentID(ev.Agent)
	stored, _, err := s.CommitSystemAuditRecord(ctx, AccessLogShard, kindGateDecision, map[string]any{
		"kind":    kindGateDecision,
		"payload": ev,
	}, false)
	if err != nil {
		return GateDecisionEvent{}, err
	}
	if stored != nil {
		ev.Seq = stored.Seq
		ev.HDP = stored.HDP
	}
	return ev, nil
}

// GlassWallConfigAction updates Glass Wall posture or learning switches via signed fragments.
type GlassWallConfigAction struct {
	Action          string            `json:"action"` // mode | learn | suggest_apply | replace
	Agent           string            `json:"agent"`
	Space           string            `json:"space"`
	Mode            string            `json:"mode"`
	Enabled         bool              `json:"enabled"`
	AppliedPrefixes []string          `json:"appliedPrefixes"`
	Config          *glasswall.Config `json:"config"`
}

// GlassWallStatusPayload builds the host/API status payload purely from fragment chains.
func (s *Service) GlassWallStatusPayload(space string) map[string]any {
	cfg := s.LoadGlassWallConfig()
	agents := make([]map[string]any, 0, len(glasswall.KnownAgents()))
	for _, ag := range glasswall.KnownAgents() {
		agents = append(agents, map[string]any{
			"agent":         ag,
			"zone":          glasswall.ZoneLabel(ag),
			"defaultMode":   glasswall.DefaultModeForAgent(ag),
			"effectiveMode": glasswall.ResolveEffectiveMode(cfg, ag, "", "", false),
			"spaceMode":     glasswall.ResolveEffectiveMode(cfg, ag, space, "", false),
			"learn":         cfg.IsLearnEnabled(ag),
		})
	}
	return map[string]any{
		"ok":      true,
		"config":  cfg,
		"agents":  agents,
		"learned": s.ListGlassWallLearned("", space),
	}
}

// ApplyGlassWallAction validates and commits a Glass Wall posture/learn mutation to __policies__.
func (s *Service) ApplyGlassWallAction(ctx context.Context, req GlassWallConfigAction) (*glasswall.Config, string, error) {
	cfg := s.LoadGlassWallConfig()
	switch strings.ToLower(strings.TrimSpace(req.Action)) {
	case "mode":
		if err := cfg.SetMode(req.Agent, req.Space, req.Mode); err != nil {
			return nil, "", err
		}
	case "learn":
		if err := cfg.SetLearn(req.Agent, req.Enabled); err != nil {
			return nil, "", err
		}
	case "suggest_apply":
		if err := cfg.SetMode(req.Agent, req.Space, glasswall.ModeStrict); err != nil {
			return nil, "", err
		}
		_ = s.ClearGlassWallLearned(ctx, req.Agent, req.AppliedPrefixes)
	case "replace":
		if req.Config == nil {
			return nil, "", fmt.Errorf("config required")
		}
		cfg = req.Config
	default:
		return nil, "", fmt.Errorf("unknown glass-wall config action")
	}
	saved, err := s.SaveGlassWallConfig(ctx, cfg)
	return saved, glasswall.NormalizeAgentID(req.Agent), err
}

// ListGateDecisions replays recent gate-decision fragments from __access__ (newest first).
func (s *Service) ListGateDecisions(limit int) []GateDecisionEvent {
	if limit <= 0 {
		limit = 200
	}
	out := []GateDecisionEvent{}
	if s == nil || s.db == nil {
		return out
	}
	frags, err := s.db.ListFragments(AccessLogShard)
	if err != nil {
		return out
	}
	for _, f := range slices.Backward(frags) {
		if f.Forgotten || len(f.Data) == 0 || !strictStoredFragmentHDPValid(f) {
			continue
		}
		var env struct {
			Kind    string            `json:"kind"`
			Payload GateDecisionEvent `json:"payload"`
		}
		if json.Unmarshal(f.Data, &env) != nil || env.Kind != kindGateDecision {
			continue
		}
		ev := env.Payload
		ev.Seq = f.Seq
		ev.HDP = f.HDP
		out = append(out, ev)
		if len(out) >= limit {
			break
		}
	}
	return out
}
