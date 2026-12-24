package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/lightwebinc/overlay-bridge/pkg/secpverify"

	"github.com/kryptokrates/nektar-core/bstack"
	"github.com/kryptokrates/nektar-core/buildinfo"
	"github.com/kryptokrates/nektar-core/chain"
	"github.com/kryptokrates/nektar-core/discovery"
	"github.com/kryptokrates/nektar-core/store"
	nwallet "github.com/kryptokrates/nektar-core/wallet"
	"github.com/kryptokrates/nektar/internal/cli"
	"github.com/kryptokrates/nektar/internal/judge"
	"github.com/kryptokrates/nektar/internal/reasoning"
	"github.com/kryptokrates/nektar/internal/server"

	"github.com/kryptokrates/nektar-core/protocol"
	"github.com/kryptokrates/nektar-core/spendguard"
)

const DefaultLocalPort = "18420"

// Version mirrors buildinfo.Version (and remains a `var` so legacy `-ldflags "-X main.Version=..."` also works).
var Version = "dev"

func syncBuildVersion() {
	if Version != "" && Version != "dev" {
		buildinfo.Version = Version
	} else if buildinfo.Version == "" || buildinfo.Version == "1.0.0" {
		buildinfo.Version = "1.3.0-rc.2"
	}
	Version = buildinfo.CleanVersion()
}

// defaultCLICommands defines the minimal Steve-Jobs core commands shown in `nektar --help`.
// All other commands remain 100% functional in `canonicalCLICommands` (`nektar help --all`) and via `/` inside `nektar`.
var defaultCLICommands = []string{
	"setup", "up", "down", "ask", "remember", "verify", "status",
}

// canonicalCLICommands registers all user-callable top-level CLI commands (everyday + formal engine/operator).
var canonicalCLICommands = map[string]func([]string) error{
	"setup":       cmdSetup,
	"protect":     cmdProtect,
	"rules":       cmdRules,
	"demo":        cmdDemo,
	"pr":          cmdPR,
	"proof":       cmdProof,
	"handoff":     cmdHandoff,
	"ask":         cmdAsk,
	"remember":    cmdRemember,
	"share":       cmdShare,
	"adopt":       cmdAdopt,
	"undo":        cmdUndo,
	"verify":      cmdVerify,
	"retract":     cmdRetract,
	"up":          cmdUp,
	"down":        cmdStop,
	"status":      cmdStatus,
	"serve":       cmdServe,
	"assert":      cmdAssert,
	"rule":        cmdRule,
	"policy":      cmdPolicy,
	"clearance":   cmdClearance,
	"adjudicate":  cmdAdjudicate,
	"gate":        cmdGate,
	"ledger":      cmdLedger,
	"eval":        cmdEval,
	"wallet":      cmdWallet,
	"sync":        cmdSync,
	"ingest":      cmdIngest,
	"materialize": cmdMaterialize,
	"store":       cmdStore,
	"trace":       cmdTrace,
	"doctor":      cmdDoctor,
	"hub":         cmdHub,
	"handle":      cmdHandle,
	"ops":         cmdOps,
}

// runtimeEntrypoints preserves machine-invoked protocol/infra entrypoints
// (stdio `nektar mcp`, systemd/Docker `nektar service`, CI `nektar version`).
var runtimeEntrypoints = map[string]func([]string) error{
	"mcp":     cmdMCP,
	"service": cmdService,
	"version": cmdVersion,
}

func resolveCLICommand(name string) (func([]string) error, bool) {
	if fn, ok := canonicalCLICommands[name]; ok {
		return fn, true
	}
	if fn, ok := runtimeEntrypoints[name]; ok {
		return fn, true
	}
	return nil, false
}

func buildCLIHandlers() cli.Handlers {
	return cli.Handlers{
		IsTTY:           isStdoutTTY,
		InteractiveHome: runInteractiveHomeOpts,
		PrintMode:       runPrintModeOpts,
		StreamJSON:      runStreamJSONOpts,
		AgentsList:      cmdAgentsList,
		Setup:           cmdSetup,
		Up:              cmdUp,
		Down:            cmdStop,
		Status:          cmdStatus,
		Ask:             cmdAsk,
		Remember:        cmdRemember,
		Verify:          cmdVerify,
		Protect:         cmdProtect,
		Rules:           cmdRules,
		Demo:            cmdDemo,
		PR:              cmdPR,
		Proof:           cmdProof,
		Handoff:         cmdHandoff,
		Share:           cmdShare,
		Adopt:           cmdAdopt,
		Undo:            cmdUndo,
		Serve:           cmdServe,
		Assert:          cmdAssert,
		Rule:            cmdRule,
		Policy:          cmdPolicy,
		Clearance:       cmdClearance,
		Adjudicate:      cmdAdjudicate,
		Gate:            cmdGate,
		Ledger:          cmdLedger,
		Eval:            cmdEval,
		Retract:         cmdRetract,
		Wallet:          cmdWallet,
		Sync:            cmdSync,
		Ingest:          cmdIngest,
		Materialize:     cmdMaterialize,
		Store:           cmdStore,
		Trace:           cmdTrace,
		Doctor:          cmdDoctor,
		Hub:             cmdHub,
		Handle:          cmdHandle,
		Ops:             cmdOps,
		MCP:             cmdMCP,
		Service:         cmdService,
		Version:         cmdVersion,
	}
}

func main() {
	syncBuildVersion()
	secpverify.Install()
	root := cli.NewRootCmd(buildinfo.CleanVersion(), buildCLIHandlers())
	if err := root.Execute(); err != nil {
		os.Exit(handleCLIExitError(err))
	}
}

func handleCLIExitError(err error) int {
	if errors.Is(err, flag.ErrHelp) {
		return 0
	}
	if exitErr, ok := errors.AsType[cli.ExitError](err); ok {
		if !exitErr.Silent && exitErr.Msg != "" {
			fmt.Fprintf(os.Stderr, "nektar: %s\n", exitErr.Msg)
		}
		return exitErr.Code
	}
	if exitErr, ok := errors.AsType[cliExitError](err); ok {
		if !exitErr.Silent && exitErr.Msg != "" {
			fmt.Fprintf(os.Stderr, "nektar: %s\n", exitErr.Msg)
		}
		return exitErr.Code
	}
	fmt.Fprintf(os.Stderr, "nektar: %v\n", err)
	return 1
}

func printUsage() {
	cli.PrintUsage(os.Stdout, buildinfo.CleanVersion())
}

func printUsageAll() {
	cli.PrintUsageAll(os.Stdout, buildinfo.CleanVersion())
}

func resolveDefaultToolProfile() string {
	if p := strings.TrimSpace(os.Getenv("NEKTAR_TOOL_PROFILE")); p != "" {
		return p
	}
	return "judge"
}

func envOr(key, fallback string) string {
	if v := strings.TrimSpace(os.Getenv(key)); v != "" {
		return v
	}
	return fallback
}

func envUint64(key string, fallback uint64) uint64 {
	if v := strings.TrimSpace(os.Getenv(key)); v != "" {
		if n, err := strconv.ParseUint(v, 10, 64); err == nil {
			return n
		}
	}
	return fallback
}

func parseOptionalBoolEnv(key string) *bool {
	v := strings.ToLower(strings.TrimSpace(os.Getenv(key)))
	switch v {
	case "1", "true", "yes", "on":
		b := true
		return &b
	case "0", "false", "no", "off":
		b := false
		return &b
	default:
		return nil
	}
}

func parseCSVEnv(key string) []string {
	raw := strings.TrimSpace(os.Getenv(key))
	if raw == "" {
		return nil
	}
	var out []string
	for p := range strings.SplitSeq(raw, ",") {
		if p = strings.TrimSpace(p); p != "" {
			out = append(out, p)
		}
	}
	return out
}

// registerNetworkFlags attaches consistent --network and --mainnet flags to fs.
func registerNetworkFlags(fs *flag.FlagSet, defaultNet string) func() string {
	netFlag := fs.String("network", defaultNet, "Network override (main|testnet|regtest|memory; default follows BSV Wallet or main)")
	mainnetFlag := fs.Bool("mainnet", false, "Shorthand for --network main")
	testnetFlag := fs.Bool("testnet", false, "Shorthand for --network testnet")
	return func() string {
		visitedNet := false
		fs.Visit(func(f *flag.Flag) {
			if f.Name == "network" {
				visitedNet = true
			}
		})
		if *testnetFlag && (!visitedNet || strings.TrimSpace(*netFlag) == "") {
			return "testnet"
		}
		if *mainnetFlag && (!visitedNet || strings.TrimSpace(*netFlag) == "") {
			return "main"
		}
		return strings.TrimSpace(*netFlag)
	}
}

// defaultDataDirForNetwork isolates every BSV network into its own subdirectory under ~/.nektar/
// (~/.nektar/main, ~/.nektar/test, ~/.nektar/regtest).
func defaultDataDirForNetwork(network string) string {
	if v := strings.TrimSpace(os.Getenv("NEKTAR_DATA_DIR")); v != "" {
		return v
	}
	effectiveNet := protocol.ResolveEffectiveNetwork(network, "")
	return protocol.ProfileDataDir("", effectiveNet)
}

func shouldPersistActiveProfile(dataDirFlag, effectiveNet string) bool {
	if protocol.NormalizeNetwork(effectiveNet) == "memory" || os.Getenv("NEKTAR_EPHEMERAL") == "1" {
		return false
	}
	if strings.TrimSpace(os.Getenv("NEKTAR_HOME")) != "" {
		return true
	}
	return strings.TrimSpace(dataDirFlag) == "" && strings.TrimSpace(os.Getenv("NEKTAR_DATA_DIR")) == ""
}

func persistActiveNetworkProfile(effectiveNet, _ string) error {
	norm := protocol.NormalizeNetworkDefault(effectiveNet)
	return protocol.WriteActiveProfile("", protocol.ActiveProfile{
		Network: norm,
	})
}

// detectDaemon resolves a live Nektar daemon honoring explicit flags/env first, then the persisted
// ~/.nektar/active-profile.json selector so Mainnet (:18420) and Testnet (:18430) never cross-route.
func detectDaemon(dataDirFlag, networkFlag string) (*server.DaemonInfo, bool) {
	if d := strings.TrimSpace(dataDirFlag); d != "" {
		return server.DetectLiveDaemon(d)
	}
	if n := strings.TrimSpace(networkFlag); n != "" {
		return server.DetectLiveDaemon(defaultDataDirForNetwork(n))
	}
	if d := strings.TrimSpace(os.Getenv("NEKTAR_DATA_DIR")); d != "" {
		return server.DetectLiveDaemon(d)
	}
	if n := strings.TrimSpace(os.Getenv("NEKTAR_NETWORK")); n != "" {
		return server.DetectLiveDaemon(defaultDataDirForNetwork(n))
	}
	if prof, ok := protocol.ReadActiveProfile(""); ok && prof.Network != "" {
		return server.DetectLiveDaemon(defaultDataDirForNetwork(prof.Network))
	}
	if info, ok := server.DetectLiveDaemon(defaultDataDirForNetwork("main")); ok {
		return info, true
	}
	if info, ok := server.DetectLiveDaemon(defaultDataDirForNetwork("testnet")); ok {
		return info, true
	}
	return server.DetectAnyLiveDaemon(defaultDataDirForNetwork("main"))
}

// detectAllLiveDaemons enumerates all currently reachable local profile daemons (main, testnet, regtest)
// deduplicated by URL so CLI commands like `verify` can auto-fallback and warn on multi-daemon hosts.
func detectAllLiveDaemons() []*server.DaemonInfo {
	seen := make(map[string]bool, 3)
	var out []*server.DaemonInfo
	for _, netName := range []string{"main", "testnet", "regtest"} {
		if info, ok := server.DetectLiveDaemon(defaultDataDirForNetwork(netName)); ok && info != nil {
			key := strings.TrimRight(info.URL, "/")
			if key == "" || seen[key] {
				continue
			}
			seen[key] = true
			out = append(out, info)
		}
	}
	return out
}

type runtimeBundle struct {
	mem              *judge.Service
	disc             *discovery.Service
	dataDir          string
	hasSponsorRelays bool
	closeFn          func()
}

// resolveEffectiveNetworkForDir resolves the target network without leaking the user's global
// ~/.nektar/active-profile.json into an explicitly isolated data directory (NEKTAR_DATA_DIR or -data-dir).
func resolveEffectiveNetworkForDir(flagNet, dataDirOverride string) string {
	if n := protocol.NormalizeNetwork(flagNet); n != "" {
		return n
	}
	if n := protocol.NormalizeNetwork(os.Getenv("NEKTAR_NETWORK")); n != "" {
		return n
	}
	explicitDir := strings.TrimSpace(dataDirOverride)
	if explicitDir == "" {
		explicitDir = strings.TrimSpace(os.Getenv("NEKTAR_DATA_DIR"))
	}
	if explicitDir != "" {
		if sentNet, ok, err := protocol.ReadDataDirSentinel(explicitDir); err == nil && ok && sentNet != "" {
			return sentNet
		}
		return "main"
	}
	return protocol.ResolveEffectiveNetwork("", "")
}

func buildChainConfigForRuntime(net, dir string) chain.Config {
	spec := protocol.SpecForNetwork(net)
	maxFee := envUint64("NEKTAR_MAX_FEE_PER_TX", 0)
	if maxFee == 0 {
		maxFee = envUint64("NEKTAR_MAX_FEE_SATS_PER_TX", spec.MaxFeePerTx)
	}
	maxDay := envUint64("NEKTAR_MAX_SPEND_PER_DAY", 0)
	if maxDay == 0 {
		maxDay = envUint64("NEKTAR_MAX_SPEND_SATS_DAY", 0)
	}
	if maxDay == 0 {
		maxDay = envUint64("NEKTAR_MAX_SPEND_SATS_PER_DAY", spec.MaxSpendDay)
	}
	minIntervalMs := envUint64("NEKTAR_MIN_BROADCAST_INTERVAL_MS", 0)
	wireURL := envOr("NEKTAR_WALLET_WIRE_URL", "http://127.0.0.1:3321")
	walletMode := resolveDefaultWalletMode(dir, net, wireURL)
	return chain.Config{
		Network:                  net,
		DataDir:                  dir,
		WalletMode:               walletMode,
		WalletWireURL:            wireURL,
		WalletProfile:            envOr("NEKTAR_WALLET_PROFILE", "standard"),
		FeeRateSatPerKB:          envUint64("NEKTAR_FEE_RATE_SAT_KB", 0),
		HeaderSource:             strings.TrimSpace(os.Getenv("NEKTAR_HEADERS_SOURCE")),
		ChainSpec:                os.Getenv("NEKTAR_CHAIN_SPEC"),
		SettleSpec:               os.Getenv("NEKTAR_SETTLE_SPEC"),
		SettleDepth:              int(envInt64("NEKTAR_SETTLE_DEPTH", 0)),
		ZeroConfMaxSats:          envUint64("NEKTAR_ZERO_CONF_MAX_SATS", 0),
		ZeroConfMaxAggregateSats: envUint64("NEKTAR_ZERO_CONF_AGG_SATS", 0),
		ArcadeKey:                os.Getenv("NEKTAR_ARCADE_KEY"),
		RPCUser:                  os.Getenv("NEKTAR_RPC_USER"),
		RPCPass:                  os.Getenv("NEKTAR_RPC_PASS"),
		WoCKey:                   os.Getenv("NEKTAR_WOC_KEY"),
		SpendGuard: spendguard.SpendGuardOpts{
			MaxFeeSatsPerTx: maxFee,
			MaxSpendSatsDay: maxDay,
			MinInterval:     time.Duration(minIntervalMs) * time.Millisecond,
			Burst:           spec.BroadcastBurst,
		},
	}
}

func resolveDefaultWalletMode(dir, net, wireURL string) string {
	explicit := strings.ToLower(strings.TrimSpace(os.Getenv("NEKTAR_WALLET")))
	cleanDir := filepath.Clean(dir)
	canPersist := dir != "" && os.Getenv("NEKTAR_EPHEMERAL") != "1" && net != "memory" && os.Getenv("CI") == ""
	prefPath := filepath.Join(cleanDir, "wallet-mode")
	if explicit == "client" || explicit == "embedded" {
		if canPersist {
			_ = os.WriteFile(prefPath, []byte(explicit+"\n"), 0o600) //nolint:gosec // fixed filename under resolved local dataDir
		}
		return explicit
	}
	if explicit != "" && explicit != "auto" {
		return explicit
	}
	if net == "memory" || os.Getenv("CI") != "" || os.Getenv("NEKTAR_ISOLATED_DAEMON") == "1" || os.Getenv("NEKTAR_EPHEMERAL") == "1" {
		if explicit == "auto" {
			return "auto"
		}
		return ""
	}
	if raw, err := os.ReadFile(prefPath); err == nil { //nolint:gosec // fixed filename under resolved local dataDir
		if saved := strings.ToLower(strings.TrimSpace(string(raw))); saved == "client" || saved == "embedded" {
			return saved
		}
	}
	// Fresh profile with no existing embedded wallet: auto-detect running BSV Desktop on matching network.
	walletDBPath := filepath.Join(cleanDir, "wallet", "wallet.sqlite")
	if _, statErr := os.Stat(walletDBPath); os.IsNotExist(statErr) { //nolint:gosec // fixed filename under resolved local dataDir
		pCtx, cancel := context.WithTimeout(context.Background(), 350*time.Millisecond)
		probe := nwallet.ProbeDesktopWallet(pCtx, wireURL)
		cancel()
		if probe.Available && protocol.NormalizeNetwork(probe.Network) == protocol.NormalizeNetwork(net) {
			if canPersist {
				_ = os.WriteFile(prefPath, []byte("client\n"), 0o600) //nolint:gosec // fixed filename under resolved local dataDir
			}
			return "client"
		}
	}
	return explicit
}

func resolveVerifyBaseURL(net, listenPort, rawPublicURL string) string {
	if rawVerifyBase := strings.TrimSpace(os.Getenv("NEKTAR_VERIFY_BASE")); rawVerifyBase != "" {
		return rawVerifyBase
	}
	if rawPublicURL != "" && !strings.Contains(rawPublicURL, "127.0.0.1") && !strings.Contains(rawPublicURL, "localhost") {
		cleanPub := strings.TrimRight(strings.TrimSuffix(rawPublicURL, "/v1/verify"), "/")
		return cleanPub + "/v1/verify"
	}
	if relay := strings.TrimSpace(os.Getenv("NEKTAR_PUBLIC_VERIFY_RELAY")); relay != "" && strings.ToLower(relay) != "off" {
		return relay
	}
	defPort := strings.TrimSpace(listenPort)
	if defPort == "" || defPort == "0" {
		defPort = protocol.DefaultPortForNetwork(net)
	}
	localListen := strings.TrimSpace(envOr("NEKTAR_HTTP_LISTEN", "127.0.0.1:"+defPort))
	if strings.HasPrefix(localListen, ":") {
		localListen = "127.0.0.1" + localListen
	}
	return "http://" + localListen + "/v1/verify"
}

func openRuntime(ctx context.Context, networkOverride, dataDirOverride string, listenPort string) (*runtimeBundle, error) {
	net := resolveEffectiveNetworkForDir(networkOverride, dataDirOverride)
	dir := dataDirOverride
	isEphemeral := os.Getenv("NEKTAR_EPHEMERAL") == "1"
	if dir == "" {
		if isEphemeral {
			tmpDir, tmpErr := os.MkdirTemp("", "nektar-ephemeral-*")
			if tmpErr != nil {
				return nil, tmpErr
			}
			dir = tmpDir
		} else {
			dir = defaultDataDirForNetwork(net)
		}
	}
	if err := os.MkdirAll(dir, 0o750); err != nil {
		return nil, err
	}
	dbPath := filepath.Join(dir, "nektar.sqlite")
	if isEphemeral || (net == "memory" && dataDirOverride == "" && os.Getenv("NEKTAR_DATA_DIR") == "") {
		dbPath = ":memory:"
	}
	releaseLock := func() {}
	if dbPath != ":memory:" {
		var lockErr error
		releaseLock, lockErr = acquireInstanceLockIfUnheld(dir, "cli-runtime")
		if lockErr != nil {
			return nil, lockErr
		}
		if sErr := protocol.VerifyOrInitDataDirSentinel(dir, net); sErr != nil {
			releaseLock()
			return nil, sErr
		}
	}
	db, err := store.Open(dbPath) //nolint:contextcheck // store.Open has no context parameter
	if err != nil {
		releaseLock()
		return nil, err
	}
	port, err := chain.Open(ctx, buildChainConfigForRuntime(net, dir))
	if err != nil {
		_ = db.Close() //nolint:contextcheck // store.DB.Close has no context parameter
		releaseLock()
		return nil, err
	}
	rawPublicURL := strings.TrimRight(strings.TrimSpace(os.Getenv("NEKTAR_PUBLIC_URL")), "/")
	objStore, err := bstack.OpenNativeBackendStore(filepath.Join(dir, "chirp"), rawPublicURL)
	if err != nil {
		_ = port.Close() //nolint:contextcheck // chain.Port.Close has no context parameter
		_ = db.Close()   //nolint:contextcheck // store.DB.Close has no context parameter
		releaseLock()
		return nil, err
	}
	verifyBase := resolveVerifyBaseURL(net, listenPort, rawPublicURL)
	modelRelease := envOr("NEKTAR_MODEL_RELEASE", envOr("NEKTAR_MODEL_ID", Version))
	mem, err := judge.New(db, port, bstack.NewGroupRegistry(), objStore, judge.Config{ //nolint:contextcheck // judge.New has no context parameter
		VerifyBaseURL: verifyBase,
		ModelID: reasoning.ModelIdentity{
			Kind:     "api",
			Provider: envOr("NEKTAR_MODEL_PROVIDER", "nektar"),
			Release:  modelRelease,
		},
	})
	if err != nil {
		_ = port.Close() //nolint:contextcheck // chain.Port.Close has no context parameter
		_ = db.Close()   //nolint:contextcheck // store.DB.Close has no context parameter
		releaseLock()
		return nil, err
	}
	if sg := mem.Chain().SpendGuard(); sg != nil && killEnvActive() {
		sg.EngageKillSwitch()
	}
	hasSponsorRelays := false
	if net != "memory" && !isOfflineMode(dir) {
		sponsorEnv := strings.TrimSpace(os.Getenv("NEKTAR_NOTARIZE_URL"))
		if sponsorEnv == "" {
			sponsorEnv = strings.TrimSpace(os.Getenv("NEKTAR_SPONSOR_NOTARIZE_URL"))
		}
		var sponsorRelays []string
		switch {
		case strings.EqualFold(sponsorEnv, "off") || strings.EqualFold(sponsorEnv, "none"):
			sponsorRelays = nil
		case sponsorEnv != "":
			sponsorRelays = []string{sponsorEnv}
		case len(parseCSVEnv("NEKTAR_SPONSOR_RELAYS")) > 0:
			sponsorRelays = parseCSVEnv("NEKTAR_SPONSOR_RELAYS")
		case len(parseCSVEnv("NEKTAR_MARKET_HOSTS")) > 0:
			sponsorRelays = parseCSVEnv("NEKTAR_MARKET_HOSTS")
		default:
			sponsorRelays = discovery.DefaultSeedHosts(net)
		}
		if len(sponsorRelays) > 0 {
			mem.SetSponsorNotarizeRelays(sponsorRelays, nil)
			hasSponsorRelays = true
		}
	}
	disc := discovery.New(mem.Base(), parseCSVEnv("NEKTAR_MARKET_HOSTS"), nil) //nolint:contextcheck // discovery.New has no context parameter
	if sg := mem.Chain().SpendGuard(); sg != nil {
		disc.SetHubFeePolicy(func(_ string, sats uint64) error {
			return sg.Check(0, sats)
		}, nil)
	}
	return &runtimeBundle{
		mem:              mem,
		disc:             disc,
		dataDir:          dir,
		hasSponsorRelays: hasSponsorRelays,
		closeFn: func() { //nolint:contextcheck // Close methods have no context parameter
			_ = mem.Close()
			_ = port.Close()
			_ = db.Close()
			releaseLock()
		},
	}, nil
}

func killEnvActive() bool {
	for _, k := range []string{"NEKTAR_KILL", "NEKTAR_KILL_SWITCH"} {
		if v := strings.ToLower(strings.TrimSpace(os.Getenv(k))); v == "1" || v == "true" || v == "yes" {
			return true
		}
	}
	return false
}

func isOfflineMode(dataDir string) bool {
	if v := strings.ToLower(strings.TrimSpace(os.Getenv("NEKTAR_OFFLINE"))); v == "1" || v == "true" || v == "yes" {
		return true
	}
	if dataDir != "" {
		if _, err := os.Stat(filepath.Join(filepath.Clean(dataDir), "OFFLINE")); err == nil { //nolint:gosec // G703: fixed OFFLINE sentinel under resolved local dataDir
			return true
		}
	}
	return false
}

func killActive(dataDir string) bool {
	if killEnvActive() {
		return true
	}
	if dataDir != "" {
		if _, err := os.Stat(filepath.Join(dataDir, "KILL")); err == nil {
			return true
		}
		// Global emergency stop: if running isolated profile under ~/.nektar/<main|test|regtest>, also honor parent ~/.nektar/KILL.
		clean := filepath.Clean(dataDir)
		parent := filepath.Dir(clean)
		sub := strings.ToLower(filepath.Base(clean))
		if (sub == "main" || sub == "test" || sub == "regtest") &&
			(strings.EqualFold(filepath.Base(parent), ".nektar") || strings.EqualFold(parent, filepath.Clean(protocol.NektarBaseDir()))) {
			if _, err := os.Stat(filepath.Join(parent, "KILL")); err == nil {
				return true
			}
		}
	}
	return false
}

func parseToolPricesEnv(raw string) map[string]uint64 {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil
	}
	out := make(map[string]uint64)
	for part := range strings.SplitSeq(raw, ",") {
		k, v, ok := strings.Cut(strings.TrimSpace(part), "=")
		if !ok {
			continue
		}
		if sats, err := strconv.ParseUint(strings.TrimSpace(v), 10, 64); err == nil && sats > 0 {
			out[strings.TrimSpace(k)] = sats
		}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

func extractPort(listenAddr string) (int, string) {
	_, portStr, err := net.SplitHostPort(listenAddr)
	if err != nil {
		portStr = strings.TrimPrefix(listenAddr, ":")
	}
	p, _ := strconv.Atoi(portStr)
	if p == 0 {
		p = 18420
		portStr = DefaultLocalPort
	}
	return p, portStr
}

func printJSON(v any) error {
	enc := json.NewEncoder(os.Stdout)
	enc.SetIndent("", "  ")
	return enc.Encode(v)
}
