package main

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"testing"

	"github.com/kryptokrates/nektar-core/bstack"
	"github.com/kryptokrates/nektar-core/chain"
	"github.com/kryptokrates/nektar-core/store"
	"github.com/kryptokrates/nektar/internal/cli"
	"github.com/kryptokrates/nektar/internal/judge"
	"github.com/kryptokrates/nektar/internal/server"
)

func startLiveTestWalletDaemon(t *testing.T, shared *chain.SharedMemoryChain) (dataDir, idPub string) {
	t.Helper()
	ctx := context.Background()
	dataDir = t.TempDir()
	db, err := store.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	port, err := chain.Open(ctx, chain.Config{
		Network:           "memory",
		DataDir:           dataDir,
		SharedMemoryChain: shared,
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = port.Close() })
	mem, err := judge.New(db, port, bstack.NewGroupRegistry(), bstack.NewMemoryObjectStore(), judge.Config{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = mem.Close() })
	const opTok = "cli-wallet-op-tok"
	app, err := server.NewApp(mem, server.Config{
		DataDir:       dataDir,
		OperatorToken: opTok,
		APIToken:      "cli-wallet-ag-tok",
		ToolProfile:   "operator",
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { app.Close() })
	ts := httptest.NewServer(app.Handler())
	t.Cleanup(ts.Close)

	u, _ := url.Parse(ts.URL)
	_, portStr, _ := netSplitHostPortSafe(u.Host)
	pNum, _ := strconv.Atoi(portStr)
	if err := os.WriteFile(filepath.Join(dataDir, "operator-token"), []byte(opTok+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := server.WriteDaemonInfo(dataDir, server.DaemonInfo{
		PID:       os.Getpid(),
		Port:      pNum,
		URL:       ts.URL,
		Network:   "memory",
		DataDir:   dataDir,
		AuthToken: "cli-wallet-ag-tok",
	}); err != nil {
		t.Fatal(err)
	}
	return dataDir, port.IdentityPubHex()
}

func netSplitHostPortSafe(hostport string) (string, string, error) {
	for i := len(hostport) - 1; i >= 0; i-- {
		if hostport[i] == ':' {
			return hostport[:i], hostport[i+1:], nil
		}
	}
	return hostport, "", nil
}

func TestWalletCLIFullParityAndLiveDaemonRouting(t *testing.T) {
	t.Setenv("NEKTAR_ISOLATED_DAEMON", "1")
	if got := cli.MapInitialSheetName("wallet"); got != "wallet" {
		t.Fatalf("MapInitialSheetName(\"wallet\") = %q, want \"wallet\"", got)
	}

	shared := chain.NewSharedMemoryChain()
	aliceDir, _ := startLiveTestWalletDaemon(t, shared)
	bobDir, bobPub := startLiveTestWalletDaemon(t, shared)

	// 1. Send BRC-29 payment from Alice -> Bob via CLI with `--packet-out` while live daemon holds dataDir!
	packetPath := filepath.Join(t.TempDir(), "brc29.payment.json")
	sendOut := captureOutput(t, func() {
		if err := cmdWallet([]string{
			"send", "--to", bobPub, "--sats", "3100",
			"--desc", "cli brc29 test", "--packet-out", packetPath,
			"--data-dir", aliceDir, "--network", "memory",
		}); err != nil {
			t.Fatalf("cmdWallet send failed: %v", err)
		}
	})
	var sendDoc map[string]any
	if err := json.Unmarshal([]byte(sendOut), &sendDoc); err != nil || sendDoc["txid"] == "" {
		t.Fatalf("unexpected CLI send JSON: %s (err=%v)", sendOut, err)
	}
	if _, err := os.Stat(packetPath); err != nil {
		t.Fatalf("expected --packet-out file written at %s: %v", packetPath, err)
	}

	// 2. Internalize that BRC-29 payment packet on Bob via `nektar wallet import --packet <file>`!
	impOut := captureOutput(t, func() {
		if err := cmdWallet([]string{
			"import", "--packet", packetPath,
			"--data-dir", bobDir, "--network", "memory",
		}); err != nil {
			t.Fatalf("cmdWallet import --packet failed: %v", err)
		}
	})
	var impDoc map[string]any
	if err := json.Unmarshal([]byte(impOut), &impDoc); err != nil || impDoc["protocol"] != "brc29" || impDoc["sats"] != float64(3100) {
		t.Fatalf("unexpected CLI import JSON: %s (err=%v)", impOut, err)
	}

	// 3. Verify `status`, `baskets`, `payments`, `low-alert`, `spendguard`, and `kill-switch` over live daemon HTTP!
	stOut := captureOutput(t, func() {
		if err := cmdWallet([]string{"status", "--data-dir", bobDir, "--network", "memory"}); err != nil {
			t.Fatalf("cmdWallet status: %v", err)
		}
	})
	var stDoc map[string]any
	if err := json.Unmarshal([]byte(stOut), &stDoc); err != nil || stDoc["internalizedSats"] != float64(3100) {
		t.Fatalf("expected internalizedSats=3100 in CLI wallet status, got: %s", stOut)
	}

	for _, argv := range [][]string{
		{"baskets", "--data-dir", bobDir, "--network", "memory"},
		{"low-alert", "--sats", "2500", "--data-dir", bobDir, "--network", "memory"},
		{"payments", "--data-dir", bobDir, "--network", "memory"},
		{"spendguard", "--max-day", "90000", "--max-fee", "4500", "--data-dir", bobDir, "--network", "memory"},
		{"kill-switch", "on", "--data-dir", bobDir, "--network", "memory"},
		{"kill-switch", "status", "--data-dir", bobDir, "--network", "memory"},
		{"kill-switch", "off", "--data-dir", bobDir, "--network", "memory"},
		{"connections", "--probe=false", "--data-dir", bobDir, "--network", "memory"},
		{"context-key", "project/nektar", "--data-dir", bobDir, "--network", "memory"},
		{"connect", "--disconnect", "--data-dir", bobDir, "--network", "memory"},
		{"handle", "claim", "bob", "--skip-register", "--data-dir", bobDir, "--network", "memory"},
		{"handle", "show", "--data-dir", bobDir, "--network", "memory"},
		{"address", "--handle", "--data-dir", bobDir, "--network", "memory"},
	} {
		out := captureOutput(t, func() {
			if err := cmdWallet(argv); err != nil {
				t.Fatalf("cmdWallet %v failed: %v", argv, err)
			}
		})
		var doc map[string]any
		if err := json.Unmarshal([]byte(out), &doc); err != nil {
			t.Fatalf("cmdWallet %v non-JSON output: %s", argv, out)
		}
	}
}
