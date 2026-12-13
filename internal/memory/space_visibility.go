package memory

import (
	"context"
	"fmt"
	"strings"

	"github.com/kryptokrates/nektar/internal/store"
)

// recallAllShardsFiltered applies per-caller Space visibility on top of recallAllShardsCore:
//   - AllowShard (DockGrant read scope) limits which Spaces an AI app may read;
//   - archived Spaces never take part in cross-Space recall;
//   - with HidePaused (AI-app callers), paused/archived Spaces and paused notes are invisible.
func (s *Service) recallAllShardsFiltered(ctx context.Context, in RecallInput) ([]string, []RecalledFragment, error) {
	applyRecallScope(ctx, &in)
	target := strings.TrimSpace(firstNonEmptyStr(in.Shard, in.Memory, in.Repo))
	states := s.spaceStates()
	if target != "" {
		if in.AllowShard != nil && !in.AllowShard(target) {
			return []string{}, nil, nil
		}
		if in.HidePaused && states[target] != "" {
			return []string{}, nil, nil
		}
		visible, items, err := s.recallAllShardsCore(ctx, in)
		if err != nil || !in.HidePaused {
			return visible, items, err
		}
		return visible, s.dropPausedNotes(items), nil
	}

	if in.AllowShard != nil || len(states) > 0 {
		shards, err := s.ListUserShards()
		if err != nil {
			return nil, nil, err
		}
		for _, sh := range shards {
			st := states[sh]
			hidden := st == store.SpaceArchived || (in.HidePaused && st == store.SpacePaused)
			if hidden || (in.AllowShard != nil && !in.AllowShard(sh)) {
				if in.excludeExact == nil {
					in.excludeExact = map[string]bool{}
				}
				in.excludeExact[sh] = true
			}
		}
	}
	visible, items, err := s.recallAllShardsCore(ctx, in)
	if err != nil || !in.HidePaused {
		return visible, items, err
	}
	return visible, s.dropPausedNotes(items), nil
}

func (s *Service) spaceStates() map[string]string {
	if s == nil || s.db == nil {
		return nil
	}
	st, err := s.db.SpaceStates()
	if err != nil {
		return nil
	}
	return st
}

func (s *Service) dropPausedNotes(items []RecalledFragment) []RecalledFragment {
	if len(items) == 0 || s == nil || s.db == nil {
		return items
	}
	paused, err := s.db.PausedNotes()
	if err != nil || len(paused) == 0 {
		return items
	}
	out := items[:0]
	for _, it := range items {
		if !paused[fmt.Sprintf("%s#%d", it.Shard, it.Seq)] {
			out = append(out, it)
		}
	}
	return out
}

// SetSpaceState pauses, archives or re-activates a Space.
func (s *Service) SetSpaceState(name, state string) error {
	if err := ValidateShardName(strings.TrimSpace(name), false); err != nil {
		return err
	}
	return s.db.SetSpaceState(name, state)
}

// SpaceStates returns every non-active Space and its state (paused | archived).
func (s *Service) SpaceStates() map[string]string { return s.spaceStates() }

// SetNotePaused hides (or un-hides) one note from AI apps without deleting it.
func (s *Service) SetNotePaused(shard string, seq int64, paused bool) error {
	if err := ValidateShardName(strings.TrimSpace(shard), false); err != nil {
		return err
	}
	if seq <= 0 {
		return fmt.Errorf("memory: note seq must be > 0")
	}
	return s.db.SetNotePaused(shard, seq, paused)
}

func firstNonEmptyStr(vals ...string) string {
	for _, v := range vals {
		if strings.TrimSpace(v) != "" {
			return v
		}
	}
	return ""
}
