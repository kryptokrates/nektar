package memory

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"time"
)

func TestRunBoundedOptionalSig_TimeoutAndCooldown(t *testing.T) {
	svc := &Service{}
	var calls atomic.Int32

	start := time.Now()
	err := svc.runBoundedOptionalSig(context.Background(), "pub|authz decision", 40*time.Millisecond, 200*time.Millisecond, func(callCtx context.Context) error {
		calls.Add(1)
		<-callCtx.Done()
		return callCtx.Err()
	})
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("expected deadline exceeded on first stalled call, got %v", err)
	}
	if elapsed := time.Since(start); elapsed > 500*time.Millisecond {
		t.Fatalf("first stalled call took too long: %v", elapsed)
	}
	if got := calls.Load(); got != 1 {
		t.Fatalf("expected 1 underlying call, got %d", got)
	}

	// Second call during cooldown must return immediately without re-invoking the stalled wallet.
	start2 := time.Now()
	err2 := svc.runBoundedOptionalSig(context.Background(), "pub|authz decision", 40*time.Millisecond, 200*time.Millisecond, func(callCtx context.Context) error {
		calls.Add(1)
		return nil
	})
	if !errors.Is(err2, errOptionalClientSigDeferred) {
		t.Fatalf("expected deferred error during cooldown, got %v", err2)
	}
	if elapsed := time.Since(start2); elapsed > 20*time.Millisecond {
		t.Fatalf("cooldown fast-path took too long: %v", elapsed)
	}
	if got := calls.Load(); got != 1 {
		t.Fatalf("expected cooldown to skip wallet call, got %d calls", got)
	}

	// After cooldown expires, a newly approved wallet protocol must succeed and clear the cooldown.
	time.Sleep(220 * time.Millisecond)
	err3 := svc.runBoundedOptionalSig(context.Background(), "pub|authz decision", 40*time.Millisecond, 200*time.Millisecond, func(callCtx context.Context) error {
		calls.Add(1)
		return nil
	})
	if err3 != nil {
		t.Fatalf("expected post-cooldown call to succeed, got %v", err3)
	}
	if got := calls.Load(); got != 2 {
		t.Fatalf("expected 2 underlying calls after cooldown recovery, got %d", got)
	}
}
