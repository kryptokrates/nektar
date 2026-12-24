package judge

import (
	"context"
	"encoding/json"
)

type stateFragEnvelope struct {
	Kind    string          `json:"kind"`
	Key     string          `json:"key,omitempty"`
	Payload json.RawMessage `json:"payload"`
}

type cachedStateFragEntry struct {
	key     string
	payload json.RawMessage
}

type shardStateFragCache struct {
	lastSeq int64
	byKind  map[string][]cachedStateFragEntry
	latest  map[string]json.RawMessage
}

func (s *Service) syncShardStateFragCache(shard string) *shardStateFragCache {
	if s == nil || s.db == nil {
		return nil
	}
	s.stateFragCacheMu.Lock()
	defer s.stateFragCacheMu.Unlock()
	if s.stateFragCaches == nil {
		s.stateFragCaches = make(map[string]*shardStateFragCache)
	}
	cache := s.stateFragCaches[shard]
	if cache == nil {
		cache = &shardStateFragCache{
			byKind: make(map[string][]cachedStateFragEntry),
			latest: make(map[string]json.RawMessage),
		}
		s.stateFragCaches[shard] = cache
	}
	const pageSize = 512
	for {
		batch, err := s.db.ListFragmentsSince(shard, cache.lastSeq, pageSize)
		if err != nil || len(batch) == 0 {
			break
		}
		for _, f := range batch {
			if f.Seq > cache.lastSeq {
				cache.lastSeq = f.Seq
			}
			if f.Forgotten || len(f.Data) == 0 || !strictStoredFragmentHDPValid(f) {
				continue
			}
			var env stateFragEnvelope
			if json.Unmarshal(f.Data, &env) == nil && env.Kind != "" && len(env.Payload) > 0 {
				cp := append(json.RawMessage(nil), env.Payload...)
				cache.byKind[env.Kind] = append(cache.byKind[env.Kind], cachedStateFragEntry{key: env.Key, payload: cp})
				cache.latest[env.Kind+"\x00"+env.Key] = cp
			}
		}
		if len(batch) < pageSize {
			break
		}
	}
	return cache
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
	cache := s.syncShardStateFragCache(shard)
	if cache == nil {
		return false
	}
	s.stateFragCacheMu.Lock()
	raw, ok := cache.latest[kind+"\x00"+key]
	s.stateFragCacheMu.Unlock()
	if !ok || len(raw) == 0 {
		return false
	}
	return json.Unmarshal(raw, dst) == nil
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
	cache := s.syncShardStateFragCache(shard)
	if cache == nil {
		return
	}
	s.stateFragCacheMu.Lock()
	entries := append([]cachedStateFragEntry(nil), cache.byKind[kind]...)
	s.stateFragCacheMu.Unlock()
	for _, e := range entries {
		fn(e.key, e.payload)
	}
}
