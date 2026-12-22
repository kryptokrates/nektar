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
	"github.com/kryptokrates/nektar-core/core"
	"github.com/kryptokrates/nektar-core/discovery"
	"github.com/kryptokrates/nektar-core/store"
	nwallet "github.com/kryptokrates/nektar-core/wallet"
	"github.com/kryptokrates/nektar/internal/judge"
	"github.com/kryptokrates/nektar/internal/reasoning"
	"github.com/kryptokrates/nektar/internal/server"
)

const DefaultLocalPort = "18420"

// Version mirrors buildinfo.Version (and remains a `var` so legacy `-ldflags "-X main.Version=..."` also works).
var Version = "dev"

func syncBuildVersion() {
	if Version != "" && Version != "dev" {
		buildinfo.Version = Version
	} else if buildinfo.Version == "" || buildinfo.Version == "1.0.0" {
		buildinfo.Version = "0.8.0"
	}
	Version = buildinfo.CleanVersion()
}

// defaultCLICommands defines the unified everyday Nektar commands shown in `nektar --help`.
var defaultCLICommands = []string{
	"setup", "protect", "rules", "demo",
	"pr", "proof", "handoff", "ask", "remember", "share", "adopt", "undo", "verify",
	"up", "down", "status",
}

// canonicalCLICommands registers all user-callable top-level CLI commands (everyday + formal engine/operator).
var canonicalCLICommands = map[string]func([]string) error{
	"setup":      cmdSetup,
	"protect":    cmdProtect,
	"rules":      cmdRules,
	"demo":       cmdDemo,
	"pr":         cmdPR,
	"proof":      cmdProof,
	"handoff":    cmdHandoff,
	"ask":        cmdAsk,
	"remember":   cmdRemember,
	"share":      cmdShare,
	"adopt":      cmdAdopt,
	"undo":       cmdUndo,
	"verify":     cmdVerify,
	"retract":    cmdRetract,
	"up":         cmdUp,
	"down":       cmdStop,
	"status":     cmdStatus,
	"serve":      cmdServe,
	"assert":     cmdAssert,
	"rule":       cmdRule,
	"policy":     cmdPolicy,
	"clearance":  cmdClearance,
	"adjudicate": cmdAdjudicate,
	"gate":       cmdGate,
	"ledger":     cmdLedger,
	"eval":       cmdEval,
	"vault":       walletVault,
	"wallet":      cmdWallet,
	"sync":        cmdSync,
	"ingest":      cmdIngest,
	"materialize": cmdMaterialize,
	"automaton":   cmdAutomaton,
	"store":      cmdStore,
	"trace":      cmdTrace,
	"doctor":     cmdDoctor,
	"hub":        cmdHub,
	"handle":     cmdHandle,
	"ops":        cmdOps,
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

func runHelpCommand(cmd string, args []string) int {
	if cmd == "--help-all" {
		printUsageAll()
		return 0
	}
	if len(args) > 0 && (args[0] == "-a" || args[0] == "--all" || args[0] == "all") {
		printUsageAll()
		return 0
	}
	if len(args) > 0 {
		if subFn, subOK := resolveCLICommand(args[0]); subOK {
			helpArgs := append([]string(nil), args[1:]...)
			helpArgs = append(helpArgs, "--help")
			if err := subFn(helpArgs); err != nil && !errors.Is(err, flag.ErrHelp) {
				fmt.Fprintf(os.Stderr, "nektar %s: %v\n", args[0], err)
				return 1
			}
			return 0
		}
	}
	printUsage()
	return 0
}

func main() {
	syncBuildVersion()
	secpverify.Install()
	if len(os.Args) < 2 {
		if isStdoutTTY() {
			if err := cmdPulse(); err != nil {
				fmt.Fprintf(os.Stderr, "nektar: %v\n", err)
				os.Exit(1)
			}
			os.Exit(0)
		}
		printUsage()
		os.Exit(0)
	}
	cmd := os.Args[1]
	args := os.Args[2:]
	if cmd == "-h" || cmd == "--help" || cmd == "--help-all" || cmd == "help" {
		os.Exit(runHelpCommand(cmd, args))
	}
	if cmd == "-v" || cmd == "--version" {
		if err := cmdVersion(args); err != nil {
			fmt.Fprintf(os.Stderr, "error: %v\n", err)
			os.Exit(1)
		}
		return
	}
	fn, ok := resolveCLICommand(cmd)
	if !ok {
		printUsage()
		os.Exit(2)
	}
	if err := fn(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			os.Exit(0)
		}
		if exitErr, ok := errors.AsType[cliExitError](err); ok {
			if !exitErr.Silent && exitErr.Msg != "" {
				fmt.Fprintf(os.Stderr, "nektar %s: %s\n", cmd, exitErr.Msg)
			}
			os.Exit(exitErr.Code)
		}
		fmt.Fprintf(os.Stderr, "nektar %s: %v\n", cmd, err)
		os.Exit(1)
	}
}

func printUsage() {
	fmt.Printf("nektar v%s — One shared memory for all your AI agents (can't be poisoned, never leaks secrets)\n", buildinfo.CleanVersion())
	fmt.Println(`
Usage:
  nektar                    Show live Shared Brain + Immune System pulse (connected agents, rules & saved work)
  nektar <command> [flags]

Get Started & Immune System (Zero Datalog Required):
  setup       Connect Claude Code, Cursor, Codex, Gemini, Hermes & OpenClaw + arm Immune System
  protect     Arm Immune-System rules (soul protection, rm -rf/force-push/secret blocks & caps)
  rules       Inspect active Immune-System rules in plain English (--packs to browse, --raw for Mangle)
  demo        Run the 60-second live Brain + Immune System demo (-open to view .proof.html card)

Everyday Memory, GitHub PR Proofs & Offline Proof Cards:
  pr          Attach or verify a secret-safe Agent Work Proof on a GitHub Pull Request (init-ci)
  proof       Open your latest self-verifying .proof.html Proof Card in 1 click (-copy for PR/Slack)
  handoff     Generate a compact, secret-safe context packet to switch agents mid-task (-copy)
  ask         Search verified agent fixes & notes (~10 ms)
  remember    Save a private note manually into encrypted local memory
  share       Preview Shared vs. Private secrets & save a self-verifying .proof.html Proof Card
  adopt       Verify a .proof.html or .zip offline & adopt the solution for your own agents
  undo        Cancel a recent auto-saved memory inside the 5-minute pre-anchor window
  verify      Verify any .proof.html card, .receipt.json, signed .zip, or nektarr1.* token offline

Background Engine:
  up          Start background Nektar engine (Judge :18420 + Memory :18422; free 0-sat timestamping)
  down        Stop running background Nektar engine (--uninstall-service)
  status      Show local engine health, active Law Books, and timestamping status

Run 'nektar <command> --help' for options, or 'nektar help --all' for Law Book, Handoff Key, Sync & Hub commands.`)
}

func printUsageAll() {
	printUsage()
	fmt.Println(`
Deterministic Immune System & PreToolUse Gate (assert -> rule -> adjudicate -> verify):
  serve       Run headless Nektar MCP & HTTP server in foreground (127.0.0.1:18420; --testnet :18430)
  assert      Save typed ground facts into an encrypted Law Book (rejects ambiguous prose/floats)
  rule        Add deterministic allow/deny Mangle Datalog rules into a tiered Law Book
  policy      Commit a base Public-zone safety blocklist with conflict detection
  clearance   Mint a scoped, expiring Handoff Key (Space, Domain, Access Zone, date window)
  adjudicate  Evaluate an action (PROVEN, DENIED, or UNPROVABLE) and export .receipt.json
  gate        PreToolUse harness hook executable or proof-gated HTTP API proxy (snippet | proxy)
  ledger      Inspect Law Book history, decision logs, timestamps, or export signed .zip snapshots
  eval        Run reproducible offline memory-poisoning & exfiltration eval suite (` + "`nektar eval poison`" + `)
  retract     Inspect or retract a single anchored artifact via its witness UTXO (REFUSED-RETRACTED)

Sync, Expansion & Infrastructure:
  vault       [frozen] Legacy 2-of-2 BSV Spend Vaults (do not expand)
  wallet      Optional self-funding & BRC-100 wallet status (not required for free default usage)
  sync        Real-time E2E-encrypted multi-device sync (0 sats): status | pair | join | now | devices | revoke
  ingest      Shatter local .md, .txt, or folder files losslessly into encrypted Memory fragments
  materialize Reconstruct read-only .md, .txt, llms.txt, or original files from fragments (-at commit, -unseal)
  automaton   [frozen] Legacy L1 Rúnar covenant commands (do not expand)
  store       [expansion] Live BRC-105 Oracles & 3-Payer Anti-Poisoning Pool: config | list | submit | endorse | evaluate
  trace       Inspect hash-chained transition records and lineage (` + "`nektar trace --help`" + `)
  doctor      Run health & pre-flight checks (--mainnet | --hub | --strict)
  hub         Discovery Hubs & overlay infra: list | join | leave | up | down | status
  handle      Human identity (<name>@nektar.run): claim | show | resolve | rotate
  ops         Maintenance: backup | service | seed | version | upgrade | compact-traces | manifest`)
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
	effectiveNet := core.ResolveEffectiveNetwork(network, "")
	return core.ProfileDataDir("", effectiveNet)
}

func shouldPersistActiveProfile(dataDirFlag, effectiveNet string) bool {
	if core.NormalizeNetwork(effectiveNet) == "memory" || os.Getenv("NEKTAR_EPHEMERAL") == "1" {
		return false
	}
	if strings.TrimSpace(os.Getenv("NEKTAR_HOME")) != "" {
		return true
	}
	return strings.TrimSpace(dataDirFlag) == "" && strings.TrimSpace(os.Getenv("NEKTAR_DATA_DIR")) == ""
}

func persistActiveNetworkProfile(effectiveNet, _ string) error {
	norm := core.NormalizeNetworkDefault(effectiveNet)
	return core.WriteActiveProfile("", core.ActiveProfile{
		Network:        norm,
		MainnetConfirm: norm == "main",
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
	if prof, ok := core.ReadActiveProfile(""); ok && prof.Network != "" {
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
	if n := core.NormalizeNetwork(flagNet); n != "" {
		return n
	}
	if n := core.NormalizeNetwork(os.Getenv("NEKTAR_NETWORK")); n != "" {
		return n
	}
	explicitDir := strings.TrimSpace(dataDirOverride)
	if explicitDir == "" {
		explicitDir = strings.TrimSpace(os.Getenv("NEKTAR_DATA_DIR"))
	}
	if explicitDir != "" {
		if sentNet, ok, err := core.ReadDataDirSentinel(explicitDir); err == nil && ok && sentNet != "" {
			return sentNet
		}
		return "main"
	}
	return core.ResolveEffectiveNetwork("", "")
}

func buildChainConfigForRuntime(net, dir string) chain.Config {
	spec := core.SpecForNetwork(net)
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
		SpendGuard: core.SpendGuardOpts{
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
		if probe.Available && core.NormalizeNetwork(probe.Network) == core.NormalizeNetwork(net) {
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
		defPort = core.DefaultPortForNetwork(net)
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
		if sErr := core.VerifyOrInitDataDirSentinel(dir, net); sErr != nil {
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
			(strings.EqualFold(filepath.Base(parent), ".nektar") || strings.EqualFold(parent, filepath.Clean(core.NektarBaseDir()))) {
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
