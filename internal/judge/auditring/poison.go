package auditring

import (
	"fmt"
	"strings"
	"sync"
)

const MaxSyncPoisonFrameRetries = 5

// PoisonTracker counts consecutive inbound sync frame failures and triggers quarantine at 5 strikes.
type PoisonTracker struct {
	mu      sync.Mutex
	strikes map[string]int
}

func FrameKey(hubURL, frameHash string, seq uint64) string {
	if h := strings.TrimSpace(frameHash); h != "" {
		return h
	}
	return fmt.Sprintf("%s#%d", strings.TrimRight(hubURL, "/"), seq)
}

func (p *PoisonTracker) Bump(key string) int {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.strikes == nil {
		p.strikes = make(map[string]int)
	}
	if len(p.strikes) >= 512 {
		clear(p.strikes)
	}
	p.strikes[key]++
	return p.strikes[key]
}

func (p *PoisonTracker) Clear(key string) {
	p.mu.Lock()
	delete(p.strikes, key)
	p.mu.Unlock()
}

func (p *PoisonTracker) Reset() {
	p.mu.Lock()
	clear(p.strikes)
	p.mu.Unlock()
}
