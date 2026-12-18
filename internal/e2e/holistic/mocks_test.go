package holistic_test

import (
	"bufio"
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/lightwebinc/bcommon/wirewallet"

	"github.com/kryptokrates/nektar-core/chain"
)

// mockDesktopWallet wraps a real in-process BRC-100 wirewallet.Serve server backed by a memory chain port.
type mockDesktopWallet struct {
	port *chain.Port
	ts   *httptest.Server
}

func startMockBRC100Desktop(t *testing.T, ctx context.Context, shared *chain.SharedMemoryChain) *mockDesktopWallet {
	t.Helper()
	dir := t.TempDir()
	port, err := chain.Open(ctx, chain.Config{
		Network:           "memory",
		DataDir:           dir,
		SharedMemoryChain: shared,
	})
	if err != nil {
		t.Fatalf("mock BRC-100 desktop chain.Open: %v", err)
	}
	if port.Engine() != nil {
		_, _ = port.Engine().FuelKeeper().WarmFuel(ctx, 8, 5_000)
	}
	wireHandler := wirewallet.Serve(port.WalletInterface())
	ts := httptest.NewServer(wireHandler)
	t.Cleanup(func() {
		ts.CloseClientConnections()
		ts.Close()
	})
	return &mockDesktopWallet{port: port, ts: ts}
}

// sseCollector subscribes to an SSE endpoint and buffers raw event frames cleanly for deterministic waits.
type sseCollector struct {
	cancel context.CancelFunc
	events chan string
	done   chan struct{}
}

func openSSECollector(t *testing.T, baseURL string, hdrs http.Header) *sseCollector {
	t.Helper()
	const path = "/events"
	sseCtx, cancel := context.WithCancel(context.Background())
	req, err := http.NewRequestWithContext(sseCtx, http.MethodGet, baseURL+path, nil)
	if err != nil {
		cancel()
		t.Fatalf("SSE new request %s: %v", path, err)
	}
	req.Header.Set("Accept", "text/event-stream")
	for k, vals := range hdrs {
		for _, v := range vals {
			req.Header.Add(k, v)
		}
	}
	client := &http.Client{}
	resp, err := client.Do(req)
	if err != nil {
		cancel()
		t.Fatalf("SSE connect %s: %v", path, err)
	}
	if resp.StatusCode != http.StatusOK {
		raw, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		_ = resp.Body.Close()
		cancel()
		t.Fatalf("SSE %s expected 200, got %d: %s", path, resp.StatusCode, string(raw))
	}
	sc := &sseCollector{
		cancel: cancel,
		events: make(chan string, 256),
		done:   make(chan struct{}),
	}
	go func() {
		defer close(sc.done)
		defer func() { _ = resp.Body.Close() }()
		rd := bufio.NewReader(resp.Body)
		var frame strings.Builder
		for {
			line, rErr := rd.ReadString('\n')
			if len(line) > 0 {
				trimmed := strings.TrimRight(line, "\r\n")
				if trimmed == "" {
					if frame.Len() > 0 {
						select {
						case sc.events <- frame.String():
						default:
						}
						frame.Reset()
					}
				} else {
					frame.WriteString(trimmed)
					frame.WriteByte('\n')
				}
			}
			if rErr != nil {
				if frame.Len() > 0 {
					select {
					case sc.events <- frame.String():
					default:
					}
				}
				return
			}
		}
	}()
	t.Cleanup(func() {
		cancel()
		<-sc.done
	})
	return sc
}

func (s *sseCollector) waitForMatch(t *testing.T, substr string) time.Duration {
	t.Helper()
	const timeout = 5 * time.Second
	start := time.Now()
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	var seen []string
	for {
		select {
		case ev := <-s.events:
			seen = append(seen, ev)
			if strings.Contains(ev, substr) {
				return time.Since(start)
			}
		case <-timer.C:
			t.Fatalf("SSE timed out after %v waiting for %q; saw %d frames: %q", timeout, substr, len(seen), strings.Join(seen, " | "))
			return time.Since(start)
		}
	}
}
