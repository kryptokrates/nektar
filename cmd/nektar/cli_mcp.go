package main

import (
	"context"
	"errors"
	"flag"
	"log"
	"os"
	"os/signal"
	"strings"
	"syscall"

	"github.com/kryptokrates/nektar/internal/server"
	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/kryptokrates/nektar-core/protocol"
	"github.com/kryptokrates/nektar-core/sysutil"
)

type mcpCredentialBridgeOpts struct {
	credPath       string
	identityPath   string
	serverURL      string
	dataDir        string
	netName        string
	clientID       string
	singleToolMode bool
}

func runMCPBridgeWithCredential(ctx context.Context, opts mcpCredentialBridgeOpts) error {
	bundle, pw, err := loadAgentCredential(ctx, opts.credPath, opts.identityPath)
	if err != nil {
		return err
	}
	targetURL := strings.TrimSpace(opts.serverURL)
	if targetURL == "" {
		targetURL = strings.TrimSpace(bundle.ServerURL)
	}
	if targetURL == "" {
		if info, ok := detectDaemon(opts.dataDir, opts.netName); ok && info != nil {
			targetURL = info.URL
		}
	}
	if targetURL == "" {
		return errors.New("mcp -credential requires -server <url>, serverUrl in bundle, or a running local daemon")
	}
	return server.RunStdioBridgeWithOptions(ctx, server.StdioBridgeOptions{
		DaemonURL:       targetURL,
		ExpectedNetwork: opts.netName,
		BRC104Wallet:    pw,
		DefaultKeyRing:  bundle.KeyRing,
		AllowRemote:     true,
		ClientLabel:     opts.clientID,
		SingleToolMode:  opts.singleToolMode,
	}, os.Stdin, os.Stdout)
}

func cmdMCP(args []string) error {
	fs := flag.NewFlagSet("mcp", flag.ExitOnError)
	netName := fs.String("network", "", "Network override")
	dataDir := fs.String("data-dir", "", "Data directory override")
	clientFlag := fs.String("client", os.Getenv("NEKTAR_CLIENT"), "Optional MCP client label")
	tokenFlag := fs.String("token", os.Getenv("NEKTAR_DOCK_CLIENT_TOKEN"), "Optional bearer token override")
	credFlag := fs.String("credential", os.Getenv("NEKTAR_CREDENTIAL"), "Self-custodied agent .cred.json for zero-directory BRC-104 MCP auth")
	identityFlag := fs.String("identity", os.Getenv("NEKTAR_AGENT_IDENTITY"), "Optional agent.identity.json override when using -credential")
	serverFlag := fs.String("server", os.Getenv("NEKTAR_SERVER_URL"), "Target Judge server URL when using -credential")
	direct := fs.Bool("direct", false, "Force in-process stdio MCP instead of bridging to a running daemon")
	legacyTools := fs.Bool("legacy-tools", false, "Expose all 9 individual MCP tools instead of the default 1-tool nektar surface")
	_ = fs.Parse(args)
	normClient := sysutil.NormalizeDockClientID(*clientFlag)
	singleToolMode := !*legacyTools && strings.TrimSpace(os.Getenv("NEKTAR_MCP_LEGACY_TOOLS")) != "1"

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	if strings.TrimSpace(*credFlag) != "" {
		return runMCPBridgeWithCredential(ctx, mcpCredentialBridgeOpts{
			credPath:       *credFlag,
			identityPath:   *identityFlag,
			serverURL:      *serverFlag,
			dataDir:        *dataDir,
			netName:        *netName,
			clientID:       normClient,
			singleToolMode: singleToolMode,
		})
	}

	effNet := *netName
	effDir := *dataDir
	if effNet == "" && os.Getenv("NEKTAR_NETWORK") == "" {
		if prof, ok := protocol.ReadActiveProfile(""); ok && prof.Network != "" {
			effNet = prof.Network
		}
	}

	dir := effDir
	if dir == "" {
		dir = defaultDataDirForNetwork(effNet)
	}
	// One memory, many mouths: transparently bridge stdio -> live daemon `/mcp` across Mainnet or Testnet!
	// When launched without an explicit --network or NEKTAR_NETWORK override, pass expectedNetwork=""
	// so open IDE sessions seamlessly hot-rebind across `nektar switch-network` instead of throwing
	// ERR_CROSS_NETWORK_ARTIFACT.
	pinNet := *netName
	if pinNet == "" {
		pinNet = os.Getenv("NEKTAR_NETWORK")
	}
	resolveBridgeTok := func(info *server.DaemonInfo) string {
		if explicit := *tokenFlag; explicit != "" {
			return explicit
		}
		baseTok := info.EffectiveDockToken()
		if normClient != "" && info != nil && info.DockToken != "" {
			return sysutil.DeriveClientDockToken(info.DockToken, normClient)
		}
		return baseTok
	}
	pinDir := strings.TrimSpace(*dataDir)
	if pinDir == "" {
		pinDir = strings.TrimSpace(os.Getenv("NEKTAR_DATA_DIR"))
	}
	runBridge := func(info *server.DaemonInfo) error {
		compNet := effNet
		if info != nil && strings.TrimSpace(info.Network) != "" {
			compNet = info.Network
		}
		return server.RunStdioBridgeWithOptions(ctx, server.StdioBridgeOptions{
			DaemonURL:                info.URL,
			BearerToken:              resolveBridgeTok(info),
			ExpectedNetwork:          pinNet,
			PinnedDataDir:            pinDir,
			InitialDaemonFingerprint: server.DaemonFingerprint(info),
			ResolveToken:             resolveBridgeTok, // re-derive per-client dock token after daemon restarts
			ClientLabel:              normClient,
			AutoDiscoverCompanion:    true,
			CompanionNetwork:         compNet,
			SingleToolMode:           singleToolMode,
		}, os.Stdin, os.Stdout)
	}
	if !*direct {
		if info, ok := detectDaemon(effDir, effNet); ok {
			return runBridge(info)
		}
		// Auto-spawn a shared background daemon on demand so IDE/agent windows never collide on instance.lock!
		if effNet != "memory" && os.Getenv("NEKTAR_MCP_NO_AUTOSTART") != "1" && os.Getenv("NEKTAR_EPHEMERAL") != "1" {
			if info, err := ensureBackgroundDaemon(ctx, backgroundDaemonOpts{
				Network: effNet,
				DataDir: effDir,
				Quiet:   true,
			}); err == nil && info != nil {
				return runBridge(info)
			}
		}
	}

	if effNet != "memory" {
		releaseLock, lockErr := acquireInstanceLock(dir, "mcp-stdio")
		if lockErr != nil {
			return lockErr
		}
		defer releaseLock()
	}

	rt, err := openRuntime(ctx, effNet, effDir, DefaultLocalPort)
	if err != nil {
		return err
	}
	defer rt.closeFn()
	if nRec, rErr := rt.mem.ReconcilePendingAnchors(ctx); rErr != nil {
		log.Printf("mcp: ReconcilePendingAnchors warning: %v", rErr)
	} else if nRec > 0 {
		log.Printf("mcp: reconciled %d pending anchor(s)", nRec)
	}
	rt.mem.Chain().StartBackground(ctx)
	stopRefresher := startAnchorProofRefresher(ctx, rt.mem)
	defer stopRefresher()

	tb := server.NewToolbox(rt.mem, rt.disc, nil, resolveDefaultToolProfile())
	var srv *mcp.Server
	if singleToolMode {
		srv = server.NewSingleToolMCPServerForClient(tb, normClient)
	} else {
		srv = server.NewMCPServerForClient(tb, normClient)
	}
	mcpCtx := server.WithCallerAuth(ctx, server.CallerAuth{
		Authenticated:  true,
		IsOperator:     false,
		IsDockedApp:    true,
		DockClientID:   normClient,
		ClearanceLevel: server.DefaultDockedAppClearance,
	})
	return srv.Run(mcpCtx, &mcp.StdioTransport{})
}
