package glasswall

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/kryptokrates/nektar-core/core"
)

const (
	// MaxLearnedEntries caps ~/.nektar/glass-wall-learned.json so it never grows unbounded.
	MaxLearnedEntries = 200
)

// LearnedEntry records a single coarse, AST-verified safe command/path prefix observed while
// opt-in learn mode was active. It stores zero raw arguments, URLs, env vars, or secrets.
type LearnedEntry struct {
	Agent      string `json:"agent"`
	Space      string `json:"space"`
	ToolClass  string `json:"toolClass"`
	Prefix     string `json:"prefix"`
	Count      int    `json:"count"`
	LastAtUnix int64  `json:"lastAtUnix"`
}

// LearnedStore persists coarse learned prefixes at ~/.nektar/glass-wall-learned.json.
type LearnedStore struct {
	Version int            `json:"version"`
	Entries []LearnedEntry `json:"entries"`
}

// DefaultLearnedPath returns NEKTAR_GLASSWALL_LEARNED_PATH or ~/.nektar/glass-wall-learned.json.
func DefaultLearnedPath() string {
	if ov := strings.TrimSpace(os.Getenv(EnvLearnedPath)); ov != "" {
		return filepath.Clean(ov)
	}
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return ""
	}
	return filepath.Join(home, ".nektar", "glass-wall-learned.json")
}

// LoadLearned reads glass-wall-learned.json, returning an empty store when absent or unreadable.
func LoadLearned(path string) *LearnedStore {
	clean := strings.TrimSpace(path)
	empty := &LearnedStore{Version: 1, Entries: []LearnedEntry{}}
	if clean == "" {
		return empty
	}
	raw, err := os.ReadFile(filepath.Clean(clean)) // #nosec G304 -- operator-controlled local learned-prefix path
	if err != nil {
		return empty
	}
	var st LearnedStore
	if err := json.Unmarshal(raw, &st); err != nil {
		return empty
	}
	if st.Entries == nil {
		st.Entries = []LearnedEntry{}
	}
	st.Version = 1
	return &st
}

// SaveLearned atomically persists the learned prefix store with 0600 permissions.
func SaveLearned(path string, st *LearnedStore) error {
	clean := strings.TrimSpace(path)
	if clean == "" {
		return errors.New("glasswall: learned path is required")
	}
	if st == nil {
		st = &LearnedStore{Version: 1, Entries: []LearnedEntry{}}
	}
	st.Version = 1
	if len(st.Entries) > MaxLearnedEntries {
		sort.Slice(st.Entries, func(i, j int) bool {
			return st.Entries[i].LastAtUnix > st.Entries[j].LastAtUnix
		})
		st.Entries = st.Entries[:MaxLearnedEntries]
	}
	raw, err := json.MarshalIndent(st, "", "  ")
	if err != nil {
		return err
	}
	raw = append(raw, '\n')
	dir := filepath.Dir(clean)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, "glass-wall-learned-*.tmp")
	if err != nil {
		return err
	}
	tmpPath := tmp.Name()
	if _, err := tmp.Write(raw); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmpPath)
		return err
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpPath)
		return err
	}
	if err := os.Chmod(tmpPath, 0o600); err != nil { // #nosec G302 -- private owner state
		_ = os.Remove(tmpPath)
		return err
	}
	if err := os.Rename(tmpPath, clean); err != nil {
		_ = os.Remove(tmpPath)
		return err
	}
	_ = core.HardenSecretFileACL(clean)
	return nil
}

// RecordLearnedPrefix validates rawTarget via shellcanon AST rules and records ONLY its coarse
// safe prefix. Risky, compound, wildcard, or secret-bearing targets are silently skipped.
func RecordLearnedPrefix(path, agent, space, toolClass, rawTarget string) (bool, error) {
	prefix, err := ValidateAndExtractPrefix(toolClass, rawTarget)
	if err != nil {
		return false, nil //nolint:nilerr // unsafe/compound/secret-bearing targets are intentionally skipped during opt-in learning
	}
	normAgent := NormalizeAgentID(agent)
	if normAgent == "" {
		return false, nil
	}
	sp := strings.TrimSpace(space)
	if sp == "" {
		sp = "safety"
	}
	tc := strings.ToLower(strings.TrimSpace(toolClass))
	if tc == "" {
		tc = "shell"
	}
	now := time.Now().Unix()
	st := LoadLearned(path)
	for i := range st.Entries {
		e := &st.Entries[i]
		if e.Agent == normAgent && e.Space == sp && e.ToolClass == tc && e.Prefix == prefix {
			e.Count++
			e.LastAtUnix = now
			return true, SaveLearned(path, st)
		}
	}
	st.Entries = append(st.Entries, LearnedEntry{
		Agent:      normAgent,
		Space:      sp,
		ToolClass:  tc,
		Prefix:     prefix,
		Count:      1,
		LastAtUnix: now,
	})
	return true, SaveLearned(path, st)
}

// ListLearned filters learned entries by optional agent and space.
func ListLearned(path, agent, space string) []LearnedEntry {
	st := LoadLearned(path)
	normAgent := NormalizeAgentID(agent)
	sp := strings.TrimSpace(space)
	var out []LearnedEntry
	for _, e := range st.Entries {
		if normAgent != "" && e.Agent != normAgent {
			continue
		}
		if sp != "" && e.Space != sp {
			continue
		}
		out = append(out, e)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Count != out[j].Count {
			return out[i].Count > out[j].Count
		}
		return out[i].LastAtUnix > out[j].LastAtUnix
	})
	return out
}

// RemoveLearned removes entries for agent matching any prefix in prefixes.
func RemoveLearned(path, agent string, prefixes []string) error {
	normAgent := NormalizeAgentID(agent)
	drop := make(map[string]bool, len(prefixes))
	for _, p := range prefixes {
		drop[strings.TrimSpace(p)] = true
	}
	st := LoadLearned(path)
	kept := st.Entries[:0]
	for _, e := range st.Entries {
		if e.Agent == normAgent && drop[e.Prefix] {
			continue
		}
		kept = append(kept, e)
	}
	st.Entries = kept
	return SaveLearned(path, st)
}
