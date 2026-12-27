package auditring

import (
	"context"
	"sync"
	"time"

	"github.com/kryptokrates/nektar/internal/policy"
)

const (
	flushInterval = 100 * time.Millisecond
	maxPending    = 4096
)

type Event struct {
	Shard         string
	Principal     policy.Principal
	Allowed       bool
	ChainAgentKey string
	ChainObs      any
}

// Ring coalesces read-only fast-gate `__access__` audit events into 100ms background batches
// so synchronous PreToolUse read checks run in <1ms with zero synchronous SQLite WAL fsyncs
// while draining deterministically on Service.Close().
type Ring struct {
	flushFn func(context.Context, []Event)
	mu      sync.Mutex
	pending []Event
	wakeCh  chan struct{}
	stopCh  chan struct{}
	doneCh  chan struct{}
	closed  bool
}

func New(flushFn func(context.Context, []Event)) *Ring {
	r := &Ring{
		flushFn: flushFn,
		wakeCh:  make(chan struct{}, 1),
		stopCh:  make(chan struct{}),
		doneCh:  make(chan struct{}),
	}
	go r.loop()
	return r
}

func (r *Ring) Enqueue(ev Event) {
	if r == nil {
		return
	}
	r.mu.Lock()
	if r.closed {
		r.mu.Unlock()
		if r.flushFn != nil {
			r.flushFn(context.Background(), []Event{ev})
		}
		return
	}
	if len(r.pending) < maxPending {
		r.pending = append(r.pending, ev)
	}
	shouldWake := len(r.pending) >= 64
	r.mu.Unlock()
	if shouldWake {
		select {
		case r.wakeCh <- struct{}{}:
		default:
		}
	}
}

func (r *Ring) loop() {
	defer close(r.doneCh)
	ticker := time.NewTicker(flushInterval)
	defer ticker.Stop()
	for {
		select {
		case <-r.stopCh:
			r.flushBatch()
			return
		case <-r.wakeCh:
			r.flushBatch()
		case <-ticker.C:
			r.flushBatch()
		}
	}
}

func (r *Ring) flushBatch() {
	r.mu.Lock()
	if len(r.pending) == 0 {
		r.mu.Unlock()
		return
	}
	batch := r.pending
	r.pending = nil
	r.mu.Unlock()
	if r.flushFn != nil {
		r.flushFn(context.Background(), batch)
	}
}

func (r *Ring) Close() {
	if r == nil {
		return
	}
	r.mu.Lock()
	if r.closed {
		r.mu.Unlock()
		<-r.doneCh
		return
	}
	r.closed = true
	close(r.stopCh)
	r.mu.Unlock()
	<-r.doneCh
}
