package cli

import (
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	"github.com/spf13/cobra"
)

// ExitError carries an explicit process exit code back to cmd/nektar main().
type ExitError struct {
	Code   int
	Msg    string
	Silent bool
}

func (e ExitError) Error() string {
	return e.Msg
}

// CommandFunc matches existing cmd/nektar command handler signatures.
type CommandFunc func(args []string) error

// RootOptions holds parsed root-level interactive/headless invocation options.
type RootOptions struct {
	DataDir    string
	Network    string
	Tab        string
	NoAnim     bool
	Inline     bool
	Refresh    time.Duration
	PrintMode  bool
	StreamJSON bool
	TrayOnly   bool
	OpenUI     bool
	AsJSON     bool
	Limit      int
	Args       []string
}

// Handlers wires cmd/nektar implementations into the Cobra command tree.
type Handlers struct {
	IsTTY           func() bool
	InteractiveHome func(opts RootOptions) error
	PrintMode       func(opts RootOptions) error
	StreamJSON      func(opts RootOptions) error
	AgentsList      CommandFunc

	// Core & workflow commands.
	Setup       CommandFunc
	Up          CommandFunc
	Down        CommandFunc
	Status      CommandFunc
	Ask         CommandFunc
	Remember    CommandFunc
	Verify      CommandFunc
	Protect     CommandFunc
	Rules       CommandFunc
	Demo        CommandFunc
	PR          CommandFunc
	Proof       CommandFunc
	Handoff     CommandFunc
	Share       CommandFunc
	Adopt       CommandFunc
	Undo        CommandFunc
	Serve       CommandFunc
	Assert      CommandFunc
	Rule        CommandFunc
	Policy      CommandFunc
	Clearance   CommandFunc
	Adjudicate  CommandFunc
	Gate        CommandFunc
	Ledger      CommandFunc
	Eval        CommandFunc
	Retract     CommandFunc
	Wallet      CommandFunc
	Sync        CommandFunc
	Ingest      CommandFunc
	Materialize CommandFunc
	Store       CommandFunc
	Trace       CommandFunc
	Doctor      CommandFunc
	Hub         CommandFunc
	Handle      CommandFunc
	Ops         CommandFunc
	MCP         CommandFunc
	Service     CommandFunc
	Version     CommandFunc
}

const (
	groupCore      = "core"
	groupWorkspace = "workspace"
	groupSystem    = "system"
)

// NewRootCmd constructs the unified `nektar` Cobra root command with `gh`-style
// grouped help, 6 Noun-Verb workspaces, 7 daily shortcuts, and hidden compat aliases.
func NewRootCmd(version string, h Handlers) *cobra.Command {
	cleanVer := strings.TrimPrefix(strings.TrimSpace(version), "v")
	if cleanVer == "" {
		cleanVer = "dev"
	}

	var opts RootOptions
	var mainnet, testnet, helpAll, showVersion bool

	root := &cobra.Command{
		Use:           "nektar",
		Short:         fmt.Sprintf("nektar v%s — One Memory for all your AI agents. Protected by Rules.", cleanVer),
		SilenceUsage:  true,
		SilenceErrors: true,
		Args:          cobra.ArbitraryArgs,
		SuggestionsMinimumDistance: 2,
		RunE: func(cmd *cobra.Command, args []string) error {
			if helpAll {
				PrintUsageAll(cmd.OutOrStdout(), cleanVer)
				return nil
			}
			if showVersion {
				if h.Version != nil {
					return h.Version(nil)
				}
				_, _ = fmt.Fprintf(cmd.OutOrStdout(), "nektar v%s\n", cleanVer)
				return nil
			}
			opts.Network = resolveRootNetwork(opts.Network, mainnet, testnet)
			opts.Args = args
			if opts.StreamJSON {
				if h.StreamJSON == nil {
					return errors.New("stream-json handler unavailable")
				}
				return h.StreamJSON(opts)
			}
			if opts.PrintMode {
				if h.PrintMode == nil {
					return errors.New("print handler unavailable")
				}
				return h.PrintMode(opts)
			}
			if len(args) > 0 {
				return unknownCommandError(cmd, args[0])
			}
			if (opts.TrayOnly || opts.OpenUI || (h.IsTTY != nil && h.IsTTY())) && strings.TrimSpace(os.Getenv("CI")) == "" && h.InteractiveHome != nil {
				return h.InteractiveHome(opts)
			}
			return cmd.Help()
		},
	}

	bindRootFlags(root, &opts, &mainnet, &testnet, &helpAll, &showVersion)

	root.AddGroup(
		&cobra.Group{ID: groupCore, Title: "Core Commands:"},
		&cobra.Group{ID: groupWorkspace, Title: "Workspace Groups (mirror 3 Cockpit views):"},
		&cobra.Group{ID: groupSystem, Title: "System & Infrastructure:"},
	)

	addCoreCommands(root, h)
	addWorkspaceGroups(root, h)
	addSystemGroup(root, h)
	addHiddenCompatAliases(root, h)

	configureHelp(root, cleanVer)
	return root
}

func bindRootFlags(root *cobra.Command, opts *RootOptions, mainnet, testnet, helpAll, showVersion *bool) {
	f := root.Flags()
	f.BoolVarP(&opts.PrintMode, "print", "p", false, "One-shot Memory search, receipt verify, or stdin pipe")
	f.BoolVar(&opts.StreamJSON, "stream-json", false, "Stream live Memory activity as newline-delimited JSON")
	f.BoolVar(&opts.AsJSON, "json", false, "Machine-readable JSON output (with -p)")
	f.IntVar(&opts.Limit, "limit", 10, "Maximum Memory matches to return (with -p)")
	f.StringVar(&opts.Tab, "tab", "now", "Initial cockpit view (now|memory|rules)")
	f.BoolVar(&opts.NoAnim, "no-anim", false, "Skip the animated honey-droplet intro")
	f.BoolVar(&opts.Inline, "inline", false, "Compatibility flag")
	f.BoolVar(&opts.TrayOnly, "tray", false, "Start minimized in the Windows System Tray")
	f.BoolVar(&opts.OpenUI, "open", false, "Open the native Nektar Control Panel window")
	f.DurationVar(&opts.Refresh, "refresh", 5*time.Second, "Cockpit background refresh interval")
	f.StringVar(&opts.DataDir, "data-dir", "", "Data directory override")
	f.StringVar(&opts.Network, "network", "", "Network override (main|testnet|regtest)")
	f.BoolVar(mainnet, "mainnet", false, "Shorthand for --network main")
	f.BoolVar(testnet, "testnet", false, "Shorthand for --network testnet")
	f.BoolVar(helpAll, "help-all", false, "Show full command reference including advanced & infra commands")
	f.BoolVarP(showVersion, "version", "v", false, "Print build version")
}

func resolveRootNetwork(explicit string, mainnet, testnet bool) string {
	if s := strings.TrimSpace(explicit); s != "" {
		return s
	}
	if testnet {
		return "testnet"
	}
	if mainnet {
		return "main"
	}
	return ""
}

func unknownCommandError(root *cobra.Command, arg string) error {
	var msg strings.Builder
	fmt.Fprintf(&msg, "unknown command %q for \"nektar\"", arg)
	if sugg := root.SuggestionsFor(arg); len(sugg) > 0 {
		msg.WriteString("\n\nDid you mean:\n")
		for _, s := range sugg {
			fmt.Fprintf(&msg, "  nektar %s\n", s)
		}
	}
	msg.WriteString("\nRun 'nektar --help' for usage.")
	return ExitError{Code: 2, Msg: msg.String()}
}

func configureHelp(root *cobra.Command, cleanVer string) {
	defaultHelp := root.HelpFunc()
	root.SetHelpFunc(func(cmd *cobra.Command, args []string) {
		if cmd == root {
			PrintUsage(cmd.OutOrStdout(), cleanVer)
			return
		}
		defaultHelp(cmd, args)
	})
	helpCmd := &cobra.Command{
		Use:    "help [command]",
		Short:  "Help about any command (`nektar help --all` for full reference)",
		Hidden: true,
		RunE: func(cmd *cobra.Command, args []string) error {
			if len(args) > 0 && (args[0] == "-a" || args[0] == "--all" || args[0] == "all") {
				PrintUsageAll(cmd.OutOrStdout(), cleanVer)
				return nil
			}
			if len(args) == 0 {
				PrintUsage(cmd.OutOrStdout(), cleanVer)
				return nil
			}
			target, rest, err := root.Find(args)
			if err != nil || target == nil || target == root {
				return unknownCommandError(root, args[0])
			}
			if target.DisableFlagParsing && target.RunE != nil {
				return target.RunE(target, append(append([]string(nil), rest...), "--help"))
			}
			return target.Help()
		},
	}
	helpCmd.Flags().BoolP("all", "a", false, "Show full command reference")
	root.SetHelpCommand(helpCmd)
}

// PrintUsage writes the minimal Steve-Jobs core + workspace help screen.
func PrintUsage(w io.Writer, version string) {
	cleanVer := strings.TrimPrefix(strings.TrimSpace(version), "v")
	if cleanVer == "" {
		cleanVer = "dev"
	}
	_, _ = fmt.Fprintf(w, "nektar v%s — One Memory for all your AI agents. Protected by Rules.\n", cleanVer)
	_, _ = fmt.Fprintln(w, `
Usage:
  nektar                      Open interactive cockpit (auto-starts Memory & Rules quietly)
  nektar -p "<query>"         One-shot Memory search, receipt verify, or stdin pipe (--json)
  nektar --stream-json        Stream live Memory activity as newline-delimited JSON
  nektar <command> [flags]

Core Commands:
  setup       Connect Claude Code, Cursor, Codex, Gemini, Hermes & OpenClaw + arm Rules
  up          Start background engines quietly (--verbose for details)
  down        Stop running background engines (--uninstall-service)
  status      Show engine health (--line for Claude Code /statusline, -i for cockpit, --json)
  ask         Search verified agent fixes & notes (~10 ms)
  remember    Save a private note into encrypted local Memory
  verify      Verify any .proof.html card, .receipt.json, signed .zip, or nektarr1.* token offline

Workspace Groups:
  memory      Memory notes, Spaces, undo, handoff, ingest & plain-Markdown exit
  rules       Plain-English Rules, 1-click safety packs, live tester & pre-tool gate
  system      Sync, doctor, backups, OS service & shell completion

Inside 'nektar': 1-3 views (Now · Memory · Rules) · ↑↓ select · J/K scroll · c handoff · p proof · t test · / search · Shift+Tab mode · q quit.
Run 'nektar help --all' for the complete command reference.`)
}

// PrintUsageAll writes the full expanded command reference (`nektar help --all`).
func PrintUsageAll(w io.Writer, version string) {
	PrintUsage(w, version)
	_, _ = fmt.Fprintln(w, `
All Workspace Subcommands (legacy flat aliases like 'nektar protect', 'nektar pr', 'nektar sync', 'nektar proofs', 'nektar history' still work):
  memory    ask · remember · undo · ingest · materialize · handoff · demo
  rules     list · test · protect · packs · triggers · assert · add · policy · adjudicate · gate · eval · clearance
  receipts  verify · proof · share · adopt · pr · retract · traces · ledger
  agents    list · setup · doctor
  system    serve · sync · doctor · backup · service · hub · wallet · store · handle · upgrade · version · compact-traces · completion

Rules, Proof Cards & Agent Workflows:
  protect     Arm deterministic Rules (soul protection, rm -rf/force-push/secret blocks & caps)
  rules       Inspect active Rules in plain English (--packs to browse, --raw for Mangle)
  demo        Run the 60-second live Memory + Rules demo (-open to view .proof.html card)
  pr          Attach or verify a secret-safe Agent Work Proof on a GitHub Pull Request (init-ci)
  proof       Open your latest self-verifying .proof.html Proof Card in 1 click (-copy for PR/Slack)
  handoff     Generate a compact, secret-safe context packet to switch agents mid-task (-copy)
  share       Preview Shared vs. Private secrets & save a self-verifying .proof.html Proof Card
  adopt       Verify a .proof.html or .zip offline & adopt the solution for your own agents
  undo        Cancel a recent auto-saved memory inside the 5-minute pre-anchor window

Deterministic Rules & PreToolUse Gate:
  serve       Run headless Nektar MCP & HTTP server in foreground (127.0.0.1:18420; --testnet :18430)
  assert      Save typed ground facts into an encrypted Law Book
  rule        Add deterministic allow/deny Mangle Datalog rules into a tiered Law Book
  policy      Commit a base Public-zone safety blocklist with conflict detection
  clearance   Mint a scoped, expiring Handoff Key (Space, Domain, Access Zone, date window)
  adjudicate  Evaluate an action (PROVEN, DENIED, or UNPROVABLE) and export .receipt.json
  gate        PreToolUse harness hook executable or proof-gated HTTP API proxy (snippet | proxy)
  ledger      Inspect Law Book history, decision logs, timestamps, or export signed .zip snapshots
  eval        Run reproducible offline memory-poisoning & exfiltration eval suite (`+"`nektar eval poison`"+`)
  retract     Inspect or retract a single anchored artifact via its witness UTXO (REFUSED-RETRACTED)

Sync, Expansion & Infrastructure:
  wallet      Optional self-funding & BRC-100 wallet status (not required for free default usage)
  sync        Real-time E2E-encrypted multi-device sync (0 sats): status | pair | join | now | devices | revoke
  ingest      Shatter local .md, .txt, or folder files losslessly into encrypted Memory fragments
  materialize Reconstruct read-only .md, .txt, llms.txt, or original files from fragments
  store       [expansion] Live BRC-105 Oracles & 3-Payer Anti-Poisoning Pool
  trace       Inspect hash-chained transition records and lineage
  doctor      Run health & pre-flight checks (--mainnet | --hub | --strict)
  hub         Discovery Hubs & overlay infra: list | join | leave | up | down | status
  handle      Human identity (<name>@nektar.run): claim | show | resolve | rotate
  ops         Maintenance: backup | service | seed | version | upgrade | compact-traces`)
}
