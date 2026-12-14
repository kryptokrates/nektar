package server

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"strings"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/kryptokrates/nektar-core/bstack"
	"github.com/kryptokrates/nektar-core/buildinfo"
	"github.com/kryptokrates/nektar-core/core"
)

func (a *App) buildMux() http.Handler {
	mux := http.NewServeMux()

	// 1. Official MCP Streamable HTTP transport (/mcp) with zero-directory BRC-104 capability auth & BRC-105 paywall.
	mcpHandler := mcp.NewStreamableHTTPHandler(func(r *http.Request) *mcp.Server {
		return a.MCPForRequest(r)
	}, &mcp.StreamableHTTPOptions{
		Stateless: true,
	})
	brc104MCPAccept := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// BRC-104 authhttp forbids custom Accept headers; supply MCP Streamable HTTP's default Accept on BRC-104 calls.
		if r.Method == http.MethodPost && brc104CallerFrom(r.Context()) != nil && strings.TrimSpace(r.Header.Get("Accept")) == "" {
			r.Header.Set("Accept", "application/json, text/event-stream")
		}
		mcpHandler.ServeHTTP(w, r)
	})
	mux.Handle("/mcp", a.withCapabilityAuth(a.withMCPPaywall(brc104MCPAccept)))

	// 2. Auth session (supports BRC-104 mutual auth, local BRC-100 wallet unlock, or bearer login) & pairing.
	mux.HandleFunc("GET /v1/auth/mode", a.handleAuthMode)
	mux.HandleFunc("POST /v1/auth/brc100", a.handleAuthBRC100)
	mux.Handle("POST /v1/auth/session", a.withBRC104Optional(http.HandlerFunc(a.handleAuthSession)))
	mux.HandleFunc("GET /pair", a.handlePair)
	mux.HandleFunc("POST /pair", a.handlePair)

	// 3. Health, discovery, network switchboard, app manifest/icons, public card & A2A Agent Card.
	a.registerDiscoveryAndToolRoutes(mux)
	a.registerNetworkRoutes(mux)

	// 4. Robot Judge Glass Wall, Law Book, Adjudicate, Render, Automaton, VerdictStore & Memory REST API.
	a.registerRobotJudgeRoutes(mux)
	a.registerMemoryRESTRoutes(mux)
	a.registerSecurityTrustRoutes(mux)
	a.registerGovernanceRoutes(mux)
	a.registerSecretVaultRoutes(mux)
	mux.HandleFunc("GET /verify/legacy", a.handleFragmentVerifyPortal)
	mux.HandleFunc("HEAD /verify/legacy", a.handleFragmentVerifyPortal)
	if a.mem != nil && a.mem.Objects() != nil {
		mux.HandleFunc("/chirp/v1/", bstack.ServeChirpObjectsHandler(a.mem.Objects(), a.mem.IsPublicChirp))
	}
	a.registerRepoRoutes(mux)
	a.registerWalletRoutes(mux)

	// 5. Hub, Policy, Autonomy, and Unified Console Companion Proxy routes.
	a.registerHubPolicyAndAutonomyRoutes(mux)
	a.registerCompanionProxyRoutes(mux)

	// 6. MCP OAuth 2.1 & Prometheus Metrics.
	a.registerOAuthRoutes(mux)
	a.registerMetricsRoutes(mux)

	// 7. Dashboard routes (overlay host runs on its own bare origin — never under /hub/).
	a.registerDashboardUIRoutes(mux)

	return a.withSecurityHeaders(a.withMaxBodyGuard(a.withProtocolVersionGuard(a.withBrowserOriginGuard(mux))))
}

func (a *App) withMaxBodyGuard(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p := r.URL.Path
		// Only explicit long-lived SSE / MCP routes clear the server-level ReadTimeout
		// (never clear ReadTimeout based on an untrusted Accept: text/event-stream header on ordinary routes).
		if p == "/events" || p == "/mcp" || p == "/v1/companion/memory/events" {
			_ = http.NewResponseController(w).SetReadDeadline(time.Time{})
		}
		if r.Body != nil && r.Body != http.NoBody {
			maxBytes := int64(8 << 20) // 8 MiB default hard HTTP body ceiling
			switch {
			case p == "/v1/capsules/inspect" || p == "/v1/capsules/import" ||
				p == "/v1/memories/inspect-capsule" || p == "/v1/memories/import" ||
				p == "/v1/verify/archive" || p == "/v1/verify/lawbook" ||
				p == "/v1/companion/memory/verify/archive" ||
				(strings.HasPrefix(p, "/v1/lawbook/") && strings.HasSuffix(p, "/import")) ||
				strings.HasPrefix(p, "/chirp/v1/uploads/"):
				maxBytes = 68 << 20 // 68 MiB for 64 MiB .zip Space archive / CHIRP uploads
			case (strings.HasPrefix(p, "/v1/repos/") || strings.HasPrefix(p, "/v1/memories/")) && strings.HasSuffix(p, "/commit"):
				maxBytes = 12 << 20 // matches handleRepoCommit 12 MiB JSON+base64 ceiling
			}
			r.Body = http.MaxBytesReader(w, r.Body, maxBytes)
		}
		next.ServeHTTP(w, r)
	})
}

func (a *App) withProtocolVersionGuard(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Nektar-Server-Version", buildinfo.CleanVersion())
		w.Header().Set("X-Nektar-Protocol-Version", fmt.Sprintf("%d", buildinfo.APIProtocolVersion))
		if raw := strings.TrimSpace(r.Header.Get("X-Nektar-Protocol-Version")); raw != "" {
			var clientProto int
			if _, err := fmt.Sscanf(raw, "%d", &clientProto); err == nil && clientProto > 0 && clientProto < buildinfo.MinSupportedAPIVersion {
				writeJSON(w, http.StatusUpgradeRequired, map[string]any{
					"error":               "upgrade_required",
					"serverVersion":       buildinfo.CleanVersion(),
					"protocolVersion":     buildinfo.APIProtocolVersion,
					"minSupportedVersion": buildinfo.MinSupportedAPIVersion,
					"hint":                "Client protocol version is older than minSupportedVersion — upgrade via `nektar upgrade`.",
				})
				return
			}
		}
		next.ServeHTTP(w, r)
	})
}

func (a *App) registerDiscoveryAndToolRoutes(mux *http.ServeMux) {
	a.registerAppManifestRoutes(mux)
	healthHandler := func(w http.ResponseWriter, _ *http.Request) {
		capFP := ""
		if a.toolbox != nil && a.toolbox.CapabilityEnforcer() != nil {
			capFP = a.toolbox.CapabilityEnforcer().Fingerprint()
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"ok":                            true,
			"status":                        "ok",
			"version":                       buildinfo.CleanVersion(),
			"commit":                        buildinfo.Commit,
			"protocolVersion":               buildinfo.APIProtocolVersion,
			"minSupportedVersion":           buildinfo.MinSupportedAPIVersion,
			"wireVersion":                   buildinfo.MarketWireVersion,
			"network":                       a.mem.Chain().Network(),
			"capabilityManifestFingerprint": capFP,
		})
	}
	mux.HandleFunc("GET /v1/health", healthHandler)
	mux.HandleFunc("GET /healthz", healthHandler)
	mux.HandleFunc("GET /readyz", a.handleReadyz)
	mux.HandleFunc("GET /v1/capabilities/manifest", a.handleCapabilitiesManifest)
	mux.Handle("GET /v1/status", a.withAuth(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		st := BuildStatus(r.Context(), a.mem)
		writeJSON(w, http.StatusOK, st)
	})))
	mux.HandleFunc("GET /.well-known/nektar", a.handleWellKnownNektar)
	mux.HandleFunc("POST /.well-known/auth", a.handleBRC104Handshake)
	mux.HandleFunc("GET /.well-known/nektar/operator", func(w http.ResponseWriter, r *http.Request) {
		if a.denyList != nil {
			a.denyList.ServeOperatorInfo(w, r)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"httpStatus": http.StatusUnavailableForLegalReasons})
	})
	mux.HandleFunc("GET /card", a.handlePublicCard)
	mux.Handle("GET /v1/tools", a.withAuth(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, http.StatusOK, map[string]any{"profile": a.toolbox.Profile(), "tools": a.toolbox.ListTools()})
	})))
	mux.Handle("POST /v1/tools/{name}", a.withAuth(http.HandlerFunc(a.handleToolCall)))
}

func (a *App) handleReadyz(w http.ResponseWriter, _ *http.Request) {
	netName := "memory"
	dataDir := strings.TrimSpace(a.cfg.DataDir)
	if a.mem != nil && a.mem.Chain() != nil {
		netName = a.mem.Chain().Network()
		if dataDir == "" {
			dataDir = a.mem.Chain().DataDir()
		}
	}
	if dataDir != "" {
		if err := core.CheckDiskCircuitBreaker(dataDir, 512<<20, 0); err != nil {
			writeJSON(w, http.StatusServiceUnavailable, map[string]any{
				"ok":      false,
				"status":  "degraded",
				"reason":  "disk_space_low",
				"network": netName,
				"detail":  err.Error(),
			})
			return
		}
	}
	var tipHeight uint32
	var tipAgeSec int64
	if a.mem != nil && a.mem.Chain() != nil && a.mem.Chain().WitnessedTracker() != nil {
		if age, h, ok := a.mem.Chain().WitnessedTracker().LatestHeaderAge(); ok {
			tipHeight = h
			tipAgeSec = int64(age.Seconds())
			if (netName == "main" || netName == "testnet") && age > 2*time.Hour {
				writeJSON(w, http.StatusServiceUnavailable, map[string]any{
					"ok":           false,
					"status":       "degraded",
					"reason":       "spv_headers_stale",
					"network":      netName,
					"tipHeight":    tipHeight,
					"headerAgeSec": tipAgeSec,
				})
				return
			}
		} else if netName == "main" || netName == "testnet" {
			writeJSON(w, http.StatusServiceUnavailable, map[string]any{
				"ok":        false,
				"status":    "starting",
				"reason":    "spv_headers_not_synced",
				"network":   netName,
				"tipHeight": 0,
			})
			return
		}
	}
	var arcHealthy, arcOpen int
	if a.mem != nil && a.mem.Chain() != nil {
		for _, ep := range a.mem.Chain().BroadcasterHealth() {
			if ep.BreakerState == "open" {
				arcOpen++
			} else if !ep.Degraded {
				arcHealthy++
			}
		}
	}
	a.evMu.Lock()
	sseClients := len(a.evSubs)
	a.evMu.Unlock()

	resp := map[string]any{
		"ok":                      true,
		"status":                  "ready",
		"version":                 buildinfo.CleanVersion(),
		"network":                 netName,
		"tipHeight":               tipHeight,
		"spvHeaderAgeSec":         tipAgeSec,
		"arcHealthy":              arcHealthy,
		"arcOpenBreakers":         arcOpen,
		"sseClients":              sseClients,
		"sponsor":                     a.SponsorStatusSnapshot(),
		"brc181StaleReservations":     a.mem.StaleBRC181ReservationCount(5 * time.Minute),
		"brc181UncertainReservations": a.mem.UncertainBRC181ReservationCount(),
		"brc181PendingEscalations":    a.mem.PendingBRC181EscalationCount(),
	}
	if a.cfg.Hub != nil {
		lastSync, lagSec, syncErrs, peerCnt := a.cfg.Hub.GASPSyncMetrics()
		resp["hubReady"] = a.cfg.Hub.Ready()
		resp["overlayBackend"] = a.cfg.Hub.OverlayBackend()
		resp["gaspPeers"] = peerCnt
		resp["gaspLastSyncUnix"] = lastSync
		resp["gaspLagSeconds"] = int64(lagSec)
		resp["gaspSyncErrors"] = syncErrs
		if !a.cfg.Hub.Ready() {
			resp["ok"] = false
			resp["status"] = "starting"
			writeJSON(w, http.StatusServiceUnavailable, resp)
			return
		}
	}
	writeJSON(w, http.StatusOK, resp)
}

func (a *App) handleCapabilitiesManifest(w http.ResponseWriter, _ *http.Request) {
	if a.toolbox == nil || a.toolbox.CapabilityEnforcer() == nil || a.toolbox.CapabilityEnforcer().Manifest() == nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "capability manifest enforcer unavailable"})
		return
	}
	raw, err := a.toolbox.CapabilityEnforcer().Manifest().MarshalJSONDocument()
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(raw)
}

func (a *App) handleWellKnownNektar(w http.ResponseWriter, _ *http.Request) {
	capFP := ""
	if a.toolbox != nil && a.toolbox.CapabilityEnforcer() != nil {
		capFP = a.toolbox.CapabilityEnforcer().Fingerprint()
	}
	resp := map[string]any{
		"version":                       buildinfo.CleanVersion(),
		"commit":                        buildinfo.Commit,
		"protocolVersion":               buildinfo.APIProtocolVersion,
		"minSupportedVersion":           buildinfo.MinSupportedAPIVersion,
		"wireVersion":                   buildinfo.MarketWireVersion,
		"identityPub":                   a.mem.Chain().IdentityPubHex(),
		"network":                       a.mem.Chain().Network(),
		"packBase":                      "/v1/pack/",
		"verifyBase":                    "/v1/verify/",
		"mcp":                           "/mcp",
		"capabilityManifest":            "/v1/capabilities/manifest",
		"capabilityManifestFingerprint": capFP,
		"hosts":                         a.disc.ActiveHosts(), //nolint:contextcheck // discovery.ActiveHosts has no context parameter
	}
	if pubURL := strings.TrimRight(strings.TrimSpace(a.cfg.PublicURL), "/"); pubURL != "" && !isLoopbackURL(pubURL) {
		resp["publicUrl"] = pubURL
	}
	if a.cfg.Hub != nil || strings.TrimSpace(a.cfg.OverlayOrigin) != "" {
		resp["overlayOrigin"] = a.resolvedOverlayOrigin("")
		if addr, err := a.mem.Chain().FundAddress(); err == nil && addr != "" {
			resp["fundAddress"] = addr
		}
	}
	writeJSON(w, http.StatusOK, resp)
}

func (a *App) registerMemoryRESTRoutes(mux *http.ServeMux) {
	mux.Handle("POST /v1/remember", a.withAuth(a.withPaywall("remember", http.HandlerFunc(a.handleRemember))))
	mux.Handle("POST /v1/recall", a.withAuth(a.withPaywall("recall", http.HandlerFunc(a.handleRecall))))
	a.registerTraceRoutes(mux)
	mux.Handle("POST /v1/answer", a.withAuth(a.withPaywall("groundedAnswer", http.HandlerFunc(a.handleAnswer))))
	mux.Handle("POST /v1/anchor/policy", a.withOperatorAuth(http.HandlerFunc(a.handleAnchorPolicy)))
	mux.Handle("GET /v1/lineage/{shard}/{seq}", a.withAuth(http.HandlerFunc(a.handleLineage)))
	mux.Handle("GET /v1/verify", a.withBRC104Optional(http.HandlerFunc(a.handleVerifyReceipt)))
	mux.Handle("POST /v1/verify", a.withBRC104Optional(http.HandlerFunc(a.handleVerifyReceipt)))
	mux.HandleFunc("POST /v1/verify/bundle", a.handleVerifyAuditBundle)
	mux.HandleFunc("OPTIONS /v1/verify/bundle", a.handleVerifyAuditBundle)
	mux.HandleFunc("POST /v1/verify/archive", a.handleVerifySpaceArchive)
	mux.HandleFunc("OPTIONS /v1/verify/archive", a.handleVerifySpaceArchive)
	mux.Handle("GET /v1/verify/{token}", a.withBRC104Optional(http.HandlerFunc(a.handleVerifyReceipt)))
	mux.HandleFunc("OPTIONS /v1/verify/{token}", a.handleVerifyReceipt)
}

func (a *App) registerHubPolicyAndAutonomyRoutes(mux *http.ServeMux) {
	mux.Handle("GET /v1/identity/bfinger", a.withAuth(http.HandlerFunc(a.handleIdentityBfingerGet)))
	mux.Handle("POST /v1/identity/bfinger", a.withOperatorAuth(http.HandlerFunc(a.handleIdentityBfingerClaim)))
	mux.Handle("GET /v1/identity/bfinger/resolve", a.withAuth(http.HandlerFunc(a.handleIdentityBfingerResolve)))
	mux.Handle("GET /v1/hubs", a.withAuth(http.HandlerFunc(a.handleHubsDirectory)))
	mux.Handle("POST /v1/hubs", a.withOperatorAuth(http.HandlerFunc(a.handleJoinHost)))
	mux.Handle("DELETE /v1/hubs", a.withOperatorAuth(http.HandlerFunc(a.handleLeaveHost)))
	mux.HandleFunc("POST /v1/faucet", a.handlePublicFaucet)
	mux.Handle("POST /v1/postage/sponsor", a.withBRC104Optional(http.HandlerFunc(a.handlePostageSponsor)))
	mux.Handle("GET /v1/policies", a.withOperatorAuth(http.HandlerFunc(a.handleListPolicies)))
	mux.Handle("GET /v1/policies/active", a.withAuth(http.HandlerFunc(a.handleActivePolicy)))
	mux.Handle("POST /v1/policies", a.withOperatorAuth(http.HandlerFunc(a.handlePolicyPreset)))
	mux.Handle("DELETE /v1/policies/{id}", a.withOperatorAuth(http.HandlerFunc(a.handleRevokePolicy)))
	mux.Handle("POST /v1/auth/pair-code", a.withOperatorAuth(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		code, err := a.CreatePairCode()
		if err != nil {
			status := http.StatusInternalServerError
			if errors.Is(err, ErrPairCodeCapacityReached) {
				status = http.StatusTooManyRequests
			}
			writeJSON(w, status, map[string]string{"error": err.Error()})
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"code": code, "authRequired": a.authConfigured()})
	})))
	mux.Handle("POST /v1/automation/kill", a.withOperatorAuth(http.HandlerFunc(a.handleAutomationKill)))
	mux.Handle("POST /v1/autonomy/backup", a.withOperatorAuth(http.HandlerFunc(a.handleAutonomyBackup)))
	mux.Handle("POST /v1/autonomy/backup/config", a.withOperatorAuth(http.HandlerFunc(a.handleAutonomyBackupConfig)))
	mux.Handle("POST /v1/autonomy/reset", a.withOperatorAuth(http.HandlerFunc(a.handleAutonomyReset)))
	mux.Handle("POST /v1/automation/approvals/{id}", a.withOperatorAuth(http.HandlerFunc(a.handleApprovalDecision)))
}

func (a *App) handleListPolicies(w http.ResponseWriter, _ *http.Request) {
	list, err := a.mem.DB().ListOperatorPolicies() //nolint:contextcheck // store.DB.ListOperatorPolicies has no context parameter
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"policies": list})
}

func (a *App) handleRevokePolicy(w http.ResponseWriter, r *http.Request) {
	id := strings.TrimSpace(r.PathValue("id"))
	if id == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "policy id required"})
		return
	}
	if err := a.mem.DB().RevokeOperatorPolicy(id); err != nil { //nolint:contextcheck // store.DB.RevokeOperatorPolicy has no context parameter
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	a.BroadcastDashboardEvent("policy_revoked")
	writeJSON(w, http.StatusOK, map[string]any{"revoked": id})
}

func (a *App) handleAutomationKill(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Enabled bool `json:"enabled"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 4096)).Decode(&in); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	setKillSwitchState(a.mem, in.Enabled)
	a.BroadcastDashboardEvent("kill_switch")
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "killSwitch": killSwitchActive(a.mem)})
}

func (a *App) handleAutonomyBackup(w http.ResponseWriter, r *http.Request) {
	if a.backupMgr == nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "backup sink not configured (set NEKTAR_BACKUP_DIR or enable in Settings)"})
		return
	}
	res, err := a.backupMgr.BackupNow(r.Context())
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	a.BroadcastDashboardEvent("backup_completed")
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "result": res, "status": a.backupMgr.Status()})
}

func (a *App) handleAutonomyBackupConfig(w http.ResponseWriter, r *http.Request) {
	if a.backupMgr == nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "backup manager unavailable"})
		return
	}
	var in struct {
		Dir           string `json:"dir"`
		IntervalHours int    `json:"intervalHours"`
		Keep          int    `json:"keep"`
		RunNow        *bool  `json:"runNow"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 8192)).Decode(&in); err != nil && !errors.Is(err, io.EOF) {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	var interval time.Duration
	if in.IntervalHours > 0 {
		interval = time.Duration(in.IntervalHours) * time.Hour
	}
	st, err := a.backupMgr.ConfigureLocalDir(a.bgCtx, in.Dir, interval, in.Keep) //nolint:contextcheck // background backup scheduler must outlive HTTP request
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	runNow := in.RunNow == nil || *in.RunNow
	var res any
	if runNow {
		bRes, bErr := a.backupMgr.BackupNow(r.Context())
		if bErr != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]string{"error": bErr.Error()})
			return
		}
		res = bRes
		st = a.backupMgr.Status()
	}
	a.BroadcastDashboardEvent("backup_completed")
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "status": st, "result": res})
}

func (a *App) handleAutonomyReset(w http.ResponseWriter, _ *http.Request) {
	if a.watchdog != nil {
		a.watchdog.ManualReset()
	}
	a.BroadcastDashboardEvent("autonomy_reset")
	resp := map[string]any{"ok": true}
	if a.watchdog != nil {
		resp["watchdog"] = a.watchdog.Status()
	}
	writeJSON(w, http.StatusOK, resp)
}

func (a *App) registerDashboardUIRoutes(mux *http.ServeMux) {
	mux.Handle("GET /state", a.withAuth(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusOK, a.BuildDashboardState(r.Context(), requestBaseURL(r)))
	})))
	mux.Handle("GET /v1/feed", a.withAuth(http.HandlerFunc(a.handleDashboardFeed)))
	mux.Handle("GET /v1/memory-fragment", a.withAuth(http.HandlerFunc(a.handleDashboardFragment)))
	mux.Handle("GET /v1/memory-backlinks", a.withAuth(http.HandlerFunc(a.handleDashboardBacklinks)))
	mux.Handle("GET /events", a.withAuth(http.HandlerFunc(a.handleDashboardSSE)))

	serveUI := func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		uiSub, err := fs.Sub(uiDistFS, "ui_dist")
		if err != nil {
			http.NotFound(w, r)
			return
		}
		p := r.URL.Path
		if isDashboardSPARoute(p) {
			serveEmbeddedIndex(w, uiSub)
			return
		}
		http.FileServer(http.FS(uiSub)).ServeHTTP(w, r)
	}
	serveSW := func(w http.ResponseWriter, r *http.Request) {
		uiSub, err := fs.Sub(uiDistFS, "ui_dist")
		if err != nil {
			http.NotFound(w, r)
			return
		}
		data, err := fs.ReadFile(uiSub, "sw.js")
		if err != nil {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "application/javascript; charset=utf-8")
		w.Header().Set("Cache-Control", "no-cache")
		w.Header().Set("Service-Worker-Allowed", "/")
		w.WriteHeader(http.StatusOK)
		if r.Method != http.MethodHead {
			_, _ = w.Write(data)
		}
	}
	mux.HandleFunc("GET /sw.js", serveSW)
	mux.HandleFunc("GET /assets/", serveUI)
	mux.HandleFunc("HEAD /assets/", serveUI)
	mux.HandleFunc("GET /{$}", serveUI)
	mux.HandleFunc("GET /index.html", serveUI)
	mux.HandleFunc("GET /lawbook", serveUI)
	mux.HandleFunc("GET /adjudicate", serveUI)
	mux.HandleFunc("GET /ledger", serveUI)
	mux.HandleFunc("GET /spaces", serveUI)
	mux.HandleFunc("GET /apps", serveUI)
	mux.HandleFunc("GET /welcome", serveUI)
	mux.HandleFunc("GET /memories", serveUI)
	mux.HandleFunc("GET /telemetry", serveUI)
	mux.HandleFunc("GET /brain", serveUI)
	mux.HandleFunc("GET /brain/", serveUI)
	mux.HandleFunc("GET /m", serveUI)
	mux.HandleFunc("GET /m/", serveUI)
	mux.HandleFunc("GET /verify", serveUI)
	mux.HandleFunc("HEAD /verify", serveUI)
	mux.HandleFunc("GET /verify/", serveUI)
}

func isDashboardSPARoute(p string) bool {
	if p == "/" || p == "/lawbook" || p == "/adjudicate" || p == "/ledger" || p == "/verify" || p == "/brain" || p == "/spaces" || p == "/apps" || p == "/welcome" || p == "/memories" || p == "/telemetry" || p == "/m" {
		return true
	}
	return strings.HasPrefix(p, "/m/") || strings.HasPrefix(p, "/verify/") || strings.HasPrefix(p, "/brain/")
}
