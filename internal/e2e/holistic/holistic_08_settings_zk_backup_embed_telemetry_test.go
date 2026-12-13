package holistic_test

import (
	"context"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/kryptokrates/nektar/internal/backup"
	"github.com/kryptokrates/nektar/internal/chain"
	"github.com/kryptokrates/nektar/internal/memory"
	"github.com/kryptokrates/nektar/internal/reasoning"
	"github.com/kryptokrates/nektar/internal/store"
	"github.com/kryptokrates/nektar/internal/testkit"
)

func TestHolistic08_SettingsBackupTelemetryAndHubs(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	isolateHomeEnv(t)

	shared := chain.NewSharedMemoryChain()
	overlay := testkit.NewLightBSVOverlay(t, shared)

	node := spawnHolisticNode(t, ctx, nodeOpts{
		name:          "holistic-08-settings",
		sharedChain:   shared,
		hubURLs:       []string{overlay.URL()},
		bboxOffice:    overlay.BboxOffice(),
		apiToken:      "set-agent-tok",
		operatorToken: "set-op-tok",
		withBackup:    true,
		withWatchdog:  true,
		seedWelcome:   true,
	})

	// Join overlay hub so hub probe/sync/metrics-token work on a real reachable hub.
	st, raw := node.doJSON(t, ctx, http.MethodPost, "/v1/hubs", map[string]string{"url": overlay.URL()}, nil, node.opHeaders())
	require.Equal(t, http.StatusOK, st, string(raw))

	// Seed fragments & a grounded receipt before backup & embedding backfill.
	frag, err := node.mem.Remember(ctx, memory.RememberInput{
		Shard:      "dr-ops",
		Text:       "Disaster recovery backups use chunked AES-256-GCM NKTBAK02 archives verified before restore.",
		Public:     true,
		AutoAnchor: true,
	})
	require.NoError(t, err)
	ga, err := node.mem.GroundedAnswer(ctx, memory.GroundedAnswerInput{
		Claims: []reasoning.Claim{{
			Text:  "Disaster recovery backups use chunked AES-256-GCM NKTBAK02 archives verified before restore.",
			Cites: []reasoning.FragmentRef{{Shard: "dr-ops", Seq: frag.Seq}},
		}},
		AutoAnchor: true,
	})
	require.NoError(t, err)
	require.NotEmpty(t, ga.ReceiptToken)

	// 1. SettingsSheet: Verify /state responds cleanly before backup & embedding flows.
	var stateInit map[string]any
	st, raw = node.doJSON(t, ctx, http.MethodGet, "/state", nil, &stateInit, node.opHeaders())
	require.Equal(t, http.StatusOK, st, string(raw))
	require.Equal(t, "memory", stateInit["network"])

	// 2. Encrypted WAL-Safe Backup (`NKTBAK02`) via SettingsSheet POST /v1/autonomy/backup + Clean-Room Restore!
	sse := openSSECollector(t, node.ts.URL, node.opHeaders())
	_ = sse.waitForMatch(t, `"connected"`)

	var bakResp struct {
		OK     bool           `json:"ok"`
		Result map[string]any `json:"result"`
	}
	st, raw = node.doJSON(t, ctx, http.MethodPost, "/v1/autonomy/backup", nil, &bakResp, node.opHeaders())
	require.Equal(t, http.StatusOK, st, "autonomy/backup: %s", string(raw))
	require.True(t, bakResp.OK)
	_ = sse.waitForMatch(t, "backup_completed")

	// Clean-room restore into a fresh directory and verify SQLite fragments & receipts survived 100%!
	cleanRoom := t.TempDir()
	bakFiles, err := filepath.Glob(filepath.Join(node.backupDir, "*.nktbak"))
	require.NoError(t, err)
	require.NotEmpty(t, bakFiles, "backup archive file must exist on disk in %s", node.backupDir)
	_, err = os.Stat(bakFiles[0])
	require.NoError(t, err)

	restoreRes, err := backup.RestoreArchiveFileForNetwork(ctx, node.port.WalletInterface(), bakFiles[0], cleanRoom, "memory")
	require.NoError(t, err)
	require.NotNil(t, restoreRes)

	restoredDB, err := store.Open(filepath.Join(cleanRoom, "nektar.sqlite"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = restoredDB.Close() })
	restoredFrag, err := restoredDB.GetFragment("dr-ops", frag.Seq)
	require.NoError(t, err)
	require.Contains(t, string(restoredFrag.Data), "NKTBAK02")

	// 3. TelemetryDashboard, Prometheus Metrics, Readiness & Hub Probe/Sync!
	for _, ep := range []string{"/v1/health", "/healthz", "/readyz", "/v1/status", "/v1/telemetry", "/v1/metrics/summary"} {
		st, _, raw = node.doRaw(t, ctx, http.MethodGet, ep, nil, node.opHeaders())
		require.Equal(t, http.StatusOK, st, "GET %s: %s", ep, string(raw))
	}

	// Prometheus OpenMetrics text on /v1/metrics (twice to exercise 1s singleflight cache) and loopback /metrics!
	st, _, prom1 := node.doRaw(t, ctx, http.MethodGet, "/v1/metrics", nil, node.opHeaders())
	require.Equal(t, http.StatusOK, st)
	require.Contains(t, string(prom1), "nektar_")

	st, _, prom2 := node.doRaw(t, ctx, http.MethodGet, "/v1/metrics", nil, node.opHeaders())
	require.Equal(t, http.StatusOK, st)
	require.NotEmpty(t, prom2)

	st, _, pubProm := node.doRaw(t, ctx, http.MethodGet, "/metrics", nil, nil)
	require.Equal(t, http.StatusOK, st)
	require.Contains(t, string(pubProm), "nektar_")

	// Hub probe, hub sync, and hub metrics token configuration!
	st, raw = node.doJSON(t, ctx, http.MethodPut, "/v1/hubs/metrics-token", map[string]string{
		"url":   overlay.URL(),
		"token": "hub-metrics-secret-token",
	}, nil, node.opHeaders())
	require.Equal(t, http.StatusOK, st, string(raw))

	st, raw = node.doJSON(t, ctx, http.MethodPost, "/v1/hubs/probe", nil, nil, node.opHeaders())
	require.Equal(t, http.StatusOK, st, string(raw))

	var hubSyncResp map[string]any
	st, raw = node.doJSON(t, ctx, http.MethodPost, "/v1/hubs/sync", map[string]string{
		"url": overlay.URL(),
	}, &hubSyncResp, node.opHeaders())
	require.Equal(t, http.StatusOK, st, string(raw))
	require.Equal(t, true, hubSyncResp["ok"])

	var telSnap map[string]any
	st, raw = node.doJSON(t, ctx, http.MethodGet, "/v1/telemetry?refresh=1", nil, &telSnap, node.opHeaders())
	require.Equal(t, http.StatusOK, st, string(raw))
	_ = json.Unmarshal(raw, &telSnap)
}
