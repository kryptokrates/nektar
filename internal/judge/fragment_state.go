package judge

import (
	"context"
	"encoding/json"
	"slices"
)

type stateFragEnvelope struct {
	Kind    string          `json:"kind"`
	Key     string          `json:"key,omitempty"`
	Payload json.RawMessage `json:"payload"`
}

func (s *Service) appendKeyedStateFrag(ctx context.Context, shard, kind, key string, payload any) error {
	_, _, err := s.CommitSystemAuditRecord(ctx, shard, kind, map[string]any{
		"kind":    kind,
		"key":     key,
		"payload": payload,
	}, false)
	return err
}

func (s *Service) latestKeyedStateFrag(shard, kind, key string, dst any) bool {
	if s == nil || s.db == nil {
		return false
	}
	frags, err := s.db.ListFragments(shard)
	if err != nil {
		return false
	}
	for _, f := range slices.Backward(frags) {
		if f.Forgotten || len(f.Data) == 0 || !strictStoredFragmentHDPValid(f) {
			continue
		}
		var env stateFragEnvelope
		if json.Unmarshal(f.Data, &env) == nil && env.Kind == kind && env.Key == key && len(env.Payload) > 0 {
			return json.Unmarshal(env.Payload, dst) == nil
		}
	}
	return false
}

// AppendKeyedStateFrag commits a signed, HDP-verified state fragment to a reserved system shard.
func (s *Service) AppendKeyedStateFrag(ctx context.Context, shard, kind, key string, payload any) error {
	return s.appendKeyedStateFrag(ctx, shard, kind, key, payload)
}

// LatestKeyedStateFrag loads the newest signed, HDP-verified state fragment matching (shard, kind, key).
func (s *Service) LatestKeyedStateFrag(shard, kind, key string, dst any) bool {
	return s.latestKeyedStateFrag(shard, kind, key, dst)
}

// ReplayStateFrags replays valid state fragments of the given kind in chronological sequence order.
func (s *Service) ReplayStateFrags(shard, kind string, fn func(key string, payload json.RawMessage)) {
	s.replayStateFrags(shard, kind, fn)
}

func (s *Service) replayStateFrags(shard, kind string, fn func(key string, payload json.RawMessage)) {
	if s == nil || s.db == nil {
		return
	}
	frags, err := s.db.ListFragments(shard)
	if err != nil {
		return
	}
	for _, f := range frags {
		if f.Forgotten || len(f.Data) == 0 || !strictStoredFragmentHDPValid(f) {
			continue
		}
		var env stateFragEnvelope
		if json.Unmarshal(f.Data, &env) == nil && env.Kind == kind && len(env.Payload) > 0 {
			fn(env.Key, env.Payload)
		}
	}
}
