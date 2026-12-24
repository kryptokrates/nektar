package holistic_test

import (
	"context"
	"encoding/hex"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	ec "github.com/bsv-blockchain/go-sdk/primitives/ec"
	"github.com/stretchr/testify/require"

	"github.com/kryptokrates/nektar-core/bstack"
	"github.com/kryptokrates/nektar-core/chain"
	"github.com/kryptokrates/nektar-core/hub"
	"github.com/kryptokrates/nektar-core/store"
	"github.com/kryptokrates/nektar/internal/judge"
	"github.com/kryptokrates/nektar/internal/server"

	"github.com/kryptokrates/nektar-core/spendguard"
)

// TestMainnetCustody_ColdOperatorKeyKillSwitchAndSponsoredFallback executes Checklist #5 (AWS ORR Mainnet Custody & Fallback):
//   - Verifies cold `NEKTAR_OPERATOR_PUBKEY` separation passes `operator_custody` in `doctor` and blocks agent tokens from operator endpoints.
//   - Verifies emergency `KILL` switch immediately freezes wallet sends (`0` sats spent).
//   - Verifies an unfunded (`0 sats`) node preserves unanchored work across transient BRC-104 sponsor outages (503) and settles cleanly via 0-sat Sponsored Notarization once the sponsor recovers.
func TestMainnetCustody_ColdOperatorKeyKillSwitchAndSponsoredFallback(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()
	isolateHomeEnv(t)

	coldPriv, err := ec.NewPrivateKey()
	require.NoError(t, err)
	coldPubHex := hex.EncodeToString(coldPriv.PubKey().Compressed())
	t.Setenv("NEKTAR_OPERATOR_PUBKEY", coldPubHex)

	shared := chain.NewSharedMemoryChain()
	node := spawnHolisticNode(t, ctx, nodeOpts{
		name:          "mainnet-custody-drill",
		sharedChain:   shared,
		apiToken:      "agent-low-priv-token",
		operatorToken: "operator-priv-token",
		withBackup:    true,
		withWatchdog:  true,
		warmFuelCount: 4,
		warmFuelSats:  1500,
	})

	// 1. Agent token MUST be rejected (401/403) from operator-only policy, doctor, backup, and kill routes!
	for _, ep := range []string{"/v1/policies", "/v1/doctor", "/v1/autonomy/backup", "/v1/automation/kill"} {
		method := http.MethodPost
		if ep == "/v1/policies" {
			method = http.MethodGet
		}
		st, _, _ := node.doRaw(t, ctx, method, ep, []byte(`{}`), node.apiHeaders())
		require.Contains(t, []int{http.StatusUnauthorized, http.StatusForbidden}, st, "agent token must not access operator endpoint %s", ep)
	}

	// 2. Trigger encrypted backup and verify doctor passes with cold NEKTAR_OPERATOR_PUBKEY pinned!
	st, raw := node.doJSON(t, ctx, http.MethodPost, "/v1/autonomy/backup", map[string]any{}, nil, node.opHeaders())
	require.Equal(t, http.StatusOK, st, string(raw))

	var docOut map[string]any
	st, raw = node.doJSON(t, ctx, http.MethodPost, "/v1/doctor", server.DoctorToolInput{Mainnet: true}, &docOut, node.opHeaders())
	require.Equal(t, http.StatusOK, st, string(raw))
	require.NotContains(t, string(raw), "NEKTAR_OPERATOR_PUBKEY unset", "expected cold operator key to clear custody warning: %s", string(raw))

	// 3. Emergency KILL switch immediately halts outbound satoshi spends!
	recip := spawnHolisticNode(t, ctx, nodeOpts{name: "custody-recip", sharedChain: shared})
	recipAddr, err := recip.port.FundAddress()
	require.NoError(t, err)

	st, raw = node.doJSON(t, ctx, http.MethodPost, "/v1/automation/kill", map[string]any{"enabled": true}, nil, node.opHeaders())
	require.Equal(t, http.StatusOK, st, string(raw))

	stSend, _, sendRaw := node.doRaw(t, ctx, http.MethodPost, "/v1/wallet/send",
		[]byte(`{"toAddress":"`+recipAddr+`","sats":500,"description":"blocked-by-kill"}`),
		node.opHeaders(),
	)
	require.NotEqual(t, http.StatusOK, stSend, "KILL switch failed to block outbound wallet send: %s", string(sendRaw))

	// 4. Real 0-Sat BRC-104 Sponsored Notarization Fallback & Outage Recovery!
	hubDir := t.TempDir()
	hubPort, err := chain.Open(ctx, chain.Config{
		Network:           "memory",
		DataDir:           hubDir,
		SharedMemoryChain: shared,
		SpendGuard:        spendguard.SpendGuardOpts{MaxFeeSatsPerTx: 50_000, MaxSpendSatsDay: 500_000},
	})
	require.NoError(t, err)
	t.Cleanup(func() { _ = hubPort.Close() })

	hubNode, err := hub.NewNode(hub.Config{
		Network:      "memory",
		Wallet:       hubPort.WalletInterface(),
		ChainTracker: hubPort.Tracker(),
	})
	require.NoError(t, err)
	hubNode.SetSponsoredNotarizerPort(hubPort, 20*time.Millisecond)
	t.Cleanup(func() { _ = hubNode.Close() })

	var sponsorHealthy atomic.Bool
	sponsorHealthy.Store(false)
	gatekeeper := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v1/notarize/root" && !sponsorHealthy.Load() {
			w.WriteHeader(http.StatusServiceUnavailable)
			_, _ = w.Write([]byte(`{"error":"sponsor temporarily overloaded"}`))
			return
		}
		hubNode.Handler().ServeHTTP(w, r)
	}))
	t.Cleanup(func() {
		gatekeeper.CloseClientConnections()
		gatekeeper.Close()
	})

	userDir := t.TempDir()
	userDB, err := store.Open(filepath.Join(userDir, "nektar.sqlite"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = userDB.Close() })

	userPort, err := chain.Open(ctx, chain.Config{
		Network:            "memory",
		DataDir:            userDir,
		SharedMemoryChain:  shared,
		ZeroInitialBalance: true,
	})
	require.NoError(t, err)
	t.Cleanup(func() { _ = userPort.Close() })
	require.Equal(t, uint64(0), userPort.BalanceSats(), "zero-wallet node must have 0 sats")

	userMem, err := judge.New(userDB, userPort, bstack.NewGroupRegistry(), bstack.NewMemoryObjectStore(), judge.Config{})
	require.NoError(t, err)
	t.Cleanup(func() { _ = userMem.Close() })
	userMem.SetSponsorNotarizeRelay(gatekeeper.URL, gatekeeper.Client())

	_, err = userMem.Remember(ctx, judge.RememberInput{
		Shard: "zero-sat-space",
		Text:  "Zero-sat BRC-104 sponsored notarization survives relay 503 outage.",
		Level: 25,
	})
	require.NoError(t, err)

	// Outage phase: sponsor returns 503 -> AnchorShard fails cleanly while keeping unanchored fragments durable (zero lost batches)!
	_, err = userMem.AnchorShard(ctx, "zero-sat-space")
	require.Error(t, err, "expected transient error while sponsor returns 503")

	unanchoredDuringOutage, uErr := userDB.ListUnanchored("zero-sat-space")
	require.NoError(t, uErr)
	require.NotEmpty(t, unanchoredDuringOutage, "unanchored fragments must remain durable in SQLite during sponsor 503 outage")

	// Recovery phase: sponsor comes back online -> retry settles on-chain with 0 sats spent by user and drains unanchored queue!
	sponsorHealthy.Store(true)
	batch, err := userMem.AnchorShard(ctx, "zero-sat-space")
	require.NoError(t, err, "expected 0-sat sponsored notarization to recover cleanly after sponsor outage")
	require.NotEmpty(t, batch.TxID)
	require.Equal(t, uint64(0), userPort.BalanceSats(), "user balance must remain 0 sats")
	unanchoredAfter, uErr2 := userDB.ListUnanchored("zero-sat-space")
	require.NoError(t, uErr2)
	require.Empty(t, unanchoredAfter, "expected 0 unanchored fragments after successful 0-sat recovery")
}
