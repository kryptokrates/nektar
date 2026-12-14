package proofgate

import (
	"container/list"
	"sync"
	"time"
)

// ReplayTracker atomically claims single-use proof identifiers (Transition.ID + BundleHash)
// so a valid PROVEN receipt can never be replayed twice against a downstream API.
//
// Production note: the default MemoryReplayTracker is process-local and resets across restarts,
// which is acceptable only when Config.MaxAge remains short (e.g. <= 60s). High-value or
// multi-replica production gateways should supply a persistent/shared ReplayTracker implementation
// backed by Redis, Postgres, or SQLite.
type ReplayTracker interface {
	Claim(key string, now time.Time) bool
}

type replayEntry struct {
	key       string
	expiresAt time.Time
}

// MemoryReplayTracker is a concurrency-safe, bounded LRU + TTL in-memory replay guard.
// Its state resets on process restart; pair with a short Config.MaxAge (e.g. 60s) or supply a
// persistent ReplayTracker for high-value or multi-instance deployments.
type MemoryReplayTracker struct {
	mu      sync.Mutex
	maxSize int
	ttl     time.Duration
	ll      *list.List
	items   map[string]*list.Element
}

// NewMemoryReplayTracker creates a bounded in-memory ReplayTracker (defaults: 10,000 entries, 10m TTL).
func NewMemoryReplayTracker(maxSize int, ttl time.Duration) *MemoryReplayTracker {
	if maxSize <= 0 {
		maxSize = 10_000
	}
	if ttl <= 0 {
		ttl = 10 * time.Minute
	}
	return &MemoryReplayTracker{
		maxSize: maxSize,
		ttl:     ttl,
		ll:      list.New(),
		items:   make(map[string]*list.Element, min(maxSize, 1024)),
	}
}

// Claim returns true iff key has not been seen within its TTL window, and records it atomically.
func (m *MemoryReplayTracker) Claim(key string, now time.Time) bool {
	if key == "" {
		return false
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	m.evictExpiredLocked(now)
	if el, exists := m.items[key]; exists {
		ent := el.Value.(*replayEntry)
		if now.Before(ent.expiresAt) {
			return false
		}
		m.ll.Remove(el)
		delete(m.items, key)
	}
	for m.ll.Len() >= m.maxSize {
		oldest := m.ll.Back()
		if oldest == nil {
			break
		}
		ent := oldest.Value.(*replayEntry)
		m.ll.Remove(oldest)
		delete(m.items, ent.key)
	}
	el := m.ll.PushFront(&replayEntry{
		key:       key,
		expiresAt: now.Add(m.ttl),
	})
	m.items[key] = el
	return true
}

func (m *MemoryReplayTracker) evictExpiredLocked(now time.Time) {
	for {
		back := m.ll.Back()
		if back == nil {
			return
		}
		ent := back.Value.(*replayEntry)
		if now.Before(ent.expiresAt) {
			return
		}
		m.ll.Remove(back)
		delete(m.items, ent.key)
	}
}
