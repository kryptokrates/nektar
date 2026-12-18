package holistic_test

import (
	"context"
	"net/http/httptest"
	"testing"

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
