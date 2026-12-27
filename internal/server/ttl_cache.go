package server

import "github.com/kryptokrates/nektar/internal/server/ttlcache"

type ttlCache[K comparable, V any] = ttlcache.Cache[K, V]

func newTTLCache[K comparable, V any](maxSize int) *ttlCache[K, V] {
	return ttlcache.New[K, V](maxSize)
}
