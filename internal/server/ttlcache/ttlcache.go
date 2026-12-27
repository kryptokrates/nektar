package ttlcache

import (
	"time"

	lru "github.com/hashicorp/golang-lru/v2"
)

type entry[V any] struct {
	val       V
	expiresAt time.Time
}

// Cache is a bounded, O(1) LRU + per-entry TTL concurrency-safe cache.
type Cache[K comparable, V any] struct {
	cache *lru.Cache[K, entry[V]]
}

func New[K comparable, V any](maxSize int) *Cache[K, V] {
	if maxSize <= 0 {
		maxSize = 64
	}
	c, err := lru.New[K, entry[V]](maxSize)
	if err != nil {
		c, _ = lru.New[K, entry[V]](64)
	}
	return &Cache[K, V]{cache: c}
}

func (c *Cache[K, V]) Get(key K) (V, bool) {
	var zero V
	if c == nil || c.cache == nil {
		return zero, false
	}
	e, ok := c.cache.Get(key)
	if !ok {
		return zero, false
	}
	if !time.Now().Before(e.expiresAt) {
		c.cache.Remove(key)
		return zero, false
	}
	return e.val, true
}

func (c *Cache[K, V]) Set(key K, val V, ttl time.Duration) {
	if c == nil || c.cache == nil || ttl <= 0 {
		return
	}
	c.cache.Add(key, entry[V]{val: val, expiresAt: time.Now().Add(ttl)})
}
