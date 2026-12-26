package cli

import (
	"fmt"
	"os"

	"github.com/spf13/cobra"
)

func legacyLeaf(use, short string, fn CommandFunc) *cobra.Command {
	return &cobra.Command{
		Use:                use,
		Short:              short,
		DisableFlagParsing: true,
		RunE: func(_ *cobra.Command, args []string) error {
			if fn == nil {
				return fmt.Errorf("command %q is unavailable", use)
			}
			return fn(args)
		},
	}
}

func prefixedLegacyLeaf(use, short string, prefix []string, fn CommandFunc) *cobra.Command {
	return &cobra.Command{
		Use:                use,
		Short:              short,
		DisableFlagParsing: true,
		RunE: func(_ *cobra.Command, args []string) error {
			if fn == nil {
				return fmt.Errorf("command %q is unavailable", use)
			}
			full := append(append([]string(nil), prefix...), args...)
			return fn(full)
		},
	}
}

func addCoreCommands(root *cobra.Command, h Handlers) {
	items := []struct {
		use, short string
		fn         CommandFunc
	}{
		{"setup", "Connect Claude Code, Cursor, Codex, Gemini, Hermes & OpenClaw + arm Rules", h.Setup},
		{"up", "Start background engines quietly (--verbose for details)", h.Up},
		{"down", "Stop running background engines (--uninstall-service)", h.Down},
		{"status", "Show engine health (--line, -i, --json, --verbose)", h.Status},
		{"ask", "Search verified agent fixes & notes (~10 ms)", h.Ask},
		{"remember", "Save a private note into encrypted local Memory", h.Remember},
		{"verify", "Verify proof file (.receipt.json, signed JSON Rules snapshot) or nektarr1.* token offline", h.Verify},
	}
	for _, it := range items {
		cmd := legacyLeaf(it.use, it.short, it.fn)
		cmd.GroupID = groupCore
		root.AddCommand(cmd)
	}
}

func addWorkspaceGroups(root *cobra.Command, h Handlers) {
	root.AddCommand(
		buildBrainGroup(h),
		buildRulesGroup(h),
		buildReceiptsGroup(h),
		buildAgentsGroup(h),
		buildHiddenProofsGroup(h),
		buildHiddenHistoryGroup(h),
	)
}

func buildBrainGroup(h Handlers) *cobra.Command {
	grp := &cobra.Command{
		Use:     "memory",
		Aliases: []string{"brain"},
		Short:   "Memory notes, Spaces, undo, handoff, ingest & materialize",
		GroupID: groupWorkspace,
	}
	grp.AddCommand(
		legacyLeaf("ask", "Search verified agent fixes & notes (~10 ms)", h.Ask),
		legacyLeaf("remember", "Save a private note into encrypted local Memory", h.Remember),
		legacyLeaf("undo", "Cancel a recent auto-saved memory inside the 5-minute window", h.Undo),
		legacyLeaf("ingest", "Shatter local .md, .txt, or folder files into encrypted fragments", h.Ingest),
		legacyLeaf("materialize", "Reconstruct read-only .md, .txt, or Obsidian views from fragments", h.Materialize),
		legacyLeaf("handoff", "Generate a compact, secret-safe context packet to switch agents", h.Handoff),
		legacyLeaf("market", "Publish, discover, buy, or retract Memory fragments across 1bsv Overlay Hubs", h.Market),
		legacyLeaf("demo", "Run the 60-second live Memory + Rules demo (-open)", h.Demo),
	)
	return grp
}

type rulesFlagOpts struct {
	packs, raw, triggers, showAll, asJSON, mainnet, testnet bool
	lang, dataDir, netName, space                           string
}

func buildRulesGroup(h Handlers) *cobra.Command {
	var o rulesFlagOpts
	grp := &cobra.Command{
		Use:     "rules",
		Short:   "Plain-English Rules, 1-click packs, triggers & pre-tool gate",
		GroupID: groupWorkspace,
		RunE: func(_ *cobra.Command, _ []string) error {
			if h.Rules == nil {
				return fmt.Errorf("rules handler unavailable")
			}
			return h.Rules(o.toArgs())
		},
	}
	f := grp.Flags()
	f.BoolVar(&o.packs, "packs", false, "List built-in zero-Datalog rule packs")
	f.BoolVar(&o.raw, "raw", false, "Include underlying Mangle Horn clauses & Merkle roots")
	f.BoolVar(&o.triggers, "triggers", false, "Show local guardrail trigger summary")
	f.BoolVar(&o.showAll, "all", false, "Show every expanded PolicyDAG clause")
	f.BoolVar(&o.asJSON, "json", false, "Emit machine-readable JSON")
	f.StringVar(&o.lang, "lang", "en", "Explanation language (en | de)")
	f.StringVar(&o.dataDir, "data-dir", "", "Data directory override")
	f.StringVar(&o.netName, "network", "", "Network override (main|testnet|regtest|memory)")
	f.BoolVar(&o.mainnet, "mainnet", false, "Shorthand for --network main")
	f.BoolVar(&o.testnet, "testnet", false, "Shorthand for --network testnet")
	f.StringVar(&o.space, "space", "", "Rules Space to inspect")
	f.StringVar(&o.space, "shard", "", "Alias for --space")

	grp.AddCommand(
		legacyLeaf("list", "Inspect active Rules in plain English", h.Rules),
		prefixedLegacyLeaf("test", "Dry-run a shell command against your live Rules", []string{"--test"}, h.Protect),
		legacyLeaf("protect", "Arm deterministic Rules (soul protection, rm -rf/force-push/secret blocks)", h.Protect),
		prefixedLegacyLeaf("packs", "List built-in zero-Datalog protection packs", []string{"--packs"}, h.Rules),
		prefixedLegacyLeaf("triggers", "Show allowed vs blocked guardrail trigger counts", []string{"--triggers"}, h.Rules),
		legacyLeaf("assert", "Save typed ground facts into encrypted Rules", h.Assert),
		legacyLeaf("add", "Add deterministic allow/deny Mangle rules into Rules", h.Rule),
		legacyLeaf("policy", "Commit a base Public-level Policy Graph safety blocklist", h.Policy),
		legacyLeaf("adjudicate", "Evaluate an action (PROVEN, DENIED, UNPROVABLE) and export proof", h.Adjudicate),
		legacyLeaf("gate", "PreToolUse harness hook or proof-gated HTTP proxy", h.Gate),
		legacyLeaf("eval", "Run offline memory-poisoning & exfiltration eval suite", h.Eval),
		legacyLeaf("clearance", "Mint a scoped, expiring Clearance KeyRing", h.Clearance),
		prefixedLegacyLeaf("glass-wall", "Manage the 3-Zone Glass Wall (status, mode, allow, remove, allow-once, deny, learn, suggest)", []string{"glass-wall"}, h.Rules),
	)
	return grp
}

func (o rulesFlagOpts) toArgs() []string {
	var args []string
	if o.packs {
		args = append(args, "--packs")
	}
	if o.raw {
		args = append(args, "--raw")
	}
	if o.triggers {
		args = append(args, "--triggers")
	}
	if o.showAll {
		args = append(args, "--all")
	}
	if o.asJSON {
		args = append(args, "--json")
	}
	if o.lang != "" && o.lang != "en" {
		args = append(args, "--lang", o.lang)
	}
	if o.dataDir != "" {
		args = append(args, "--data-dir", o.dataDir)
	}
	switch {
	case o.netName != "":
		args = append(args, "--network", o.netName)
	case o.testnet:
		args = append(args, "--testnet")
	case o.mainnet:
		args = append(args, "--mainnet")
	}
	if o.space != "" {
		args = append(args, "--space", o.space)
	}
	return args
}

func buildReceiptsGroup(h Handlers) *cobra.Command {
	grp := &cobra.Command{
		Use:     "proofs",
		Aliases: []string{"proof", "proof-cards"},
		Short:   "Offline verification, JSON proofs, traces & Rules ledger",
		Hidden:  true,
	}
	grp.AddCommand(
		legacyLeaf("verify", "Verify proof file (.receipt.json, signed JSON Rules snapshot) or nektarr1.* offline", h.Verify),
		legacyLeaf("share", "Preview Shared vs. Private secrets & export a signed JSON snapshot", h.Share),
		legacyLeaf("adopt", "Verify a signed proof or JSON snapshot offline & adopt the fix", h.Adopt),
		legacyLeaf("retract", "Inspect or retract an anchored artifact via its witness UTXO", h.Retract),
		legacyLeaf("traces", "Inspect hash-chained transition records and lineage", h.Trace),
		legacyLeaf("ledger", "Inspect Rules history, decision logs, or export signed JSON snapshot", h.Ledger),
	)
	return grp
}

func buildHiddenProofsGroup(h Handlers) *cobra.Command {
	grp := &cobra.Command{
		Use:     "receipts",
		Aliases: []string{"receipt"},
		Short:   "Legacy alias for `nektar proofs`",
		Hidden:  true,
	}
	grp.AddCommand(
		legacyLeaf("verify", "Verify offline", h.Verify),
		legacyLeaf("share", "Save signed JSON snapshot", h.Share),
		legacyLeaf("adopt", "Adopt verified fix", h.Adopt),
		legacyLeaf("retract", "Retract anchored artifact", h.Retract),
		legacyLeaf("traces", "Inspect hash-chained transition records", h.Trace),
		legacyLeaf("ledger", "Inspect Rules history or export signed JSON snapshot", h.Ledger),
	)
	return grp
}

func buildHiddenHistoryGroup(h Handlers) *cobra.Command {
	grp := &cobra.Command{
		Use:    "history",
		Short:  "Legacy alias for `nektar proofs traces|ledger`",
		Hidden: true,
	}
	grp.AddCommand(
		legacyLeaf("traces", "Inspect hash-chained transition records", h.Trace),
		legacyLeaf("ledger", "Inspect Rules history or export signed JSON snapshot", h.Ledger),
	)
	return grp
}

func buildAgentsGroup(h Handlers) *cobra.Command {
	grp := &cobra.Command{
		Use:    "agents",
		Short:  "Connected AI agents, hooks & one-step setup",
		Hidden: true,
		RunE: func(_ *cobra.Command, args []string) error {
			if h.AgentsList != nil {
				return h.AgentsList(args)
			}
			if h.Setup != nil {
				return h.Setup([]string{"--dry-run"})
			}
			return nil
		},
	}
	grp.AddCommand(
		legacyLeaf("list", "List detected AI agents, Memory hooks, and Rules protection status", h.AgentsList),
		legacyLeaf("setup", "Connect & protect Claude Code, Cursor, Codex, Gemini, Hermes & OpenClaw", h.Setup),
		legacyLeaf("acp", "Launch an ACP-managed coding session with auto-attached 1-tool MCP & Memory", h.ACP),
		legacyLeaf("doctor", "Verify live agent hooks and health checks", h.Doctor),
	)
	return grp
}

func addSystemGroup(root *cobra.Command, h Handlers) {
	sys := &cobra.Command{
		Use:     "system",
		Short:   "Sync, doctor, backups, OS service, hubs, wallet & shell completion",
		GroupID: groupSystem,
	}
	sys.AddCommand(
		legacyLeaf("serve", "Run headless Nektar MCP & HTTP server in foreground", h.Serve),
		legacyLeaf("sync", "Real-time E2E-encrypted multi-device sync (0 sats)", h.Sync),
		legacyLeaf("doctor", "Run health & pre-flight checks", h.Doctor),
		prefixedLegacyLeaf("backup", "Encrypted WAL-safe backups (create|now|verify|restore|status)", []string{"backup"}, h.Ops),
		legacyLeaf("service", "Cross-platform OS daemon supervision", h.Service),
		legacyLeaf("hub", "Discovery Hubs & overlay infrastructure", h.Hub),
		legacyLeaf("wallet", "Optional BSV wallet status & self-funding", h.Wallet),
		legacyLeaf("market", "Memory Fragment Marketplace (publish, retract, discover, buy, bounty, reclaim, history)", h.Market),
		legacyLeaf("handle", "Human identity (<name>@nektar.run)", h.Handle),
		prefixedLegacyLeaf("upgrade", "Check for and apply signed binary updates", []string{"upgrade"}, h.Ops),
		legacyLeaf("version", "Print build version", h.Version),
		prefixedLegacyLeaf("compact-traces", "Prune old compressed trace side-payloads", []string{"compact-traces"}, h.Ops),
		buildCompletionCmd(root),
	)
	root.AddCommand(sys)
}

func buildCompletionCmd(root *cobra.Command) *cobra.Command {
	return &cobra.Command{
		Use:       "completion [bash|zsh|fish|powershell]",
		Short:     "Generate shell autocompletion script",
		ValidArgs: []string{"bash", "zsh", "fish", "powershell"},
		Args:      cobra.MatchAll(cobra.ExactArgs(1), cobra.OnlyValidArgs),
		RunE: func(cmd *cobra.Command, args []string) error {
			out := cmd.OutOrStdout()
			if out == nil {
				out = os.Stdout
			}
			switch args[0] {
			case "bash":
				return root.GenBashCompletionV2(out, true)
			case "zsh":
				return root.GenZshCompletion(out)
			case "fish":
				return root.GenFishCompletion(out, true)
			case "powershell":
				return root.GenPowerShellCompletionWithDesc(out)
			default:
				return fmt.Errorf("unsupported shell %q", args[0])
			}
		},
	}
}

func addHiddenCompatAliases(root *cobra.Command, h Handlers) {
	// Keep every pre-Cobra flat command and runtime entrypoint working silently for
	// existing IDE hooks, CI workflows, and scripts without cluttering `nektar --help`.
	aliases := []struct {
		use, short string
		fn         CommandFunc
	}{
		{"protect", "Arm deterministic Rules", h.Protect},
		{"demo", "Run the 60-second live Memory + Rules demo", h.Demo},
		{"handoff", "Generate a secret-safe agent handoff packet", h.Handoff},
		{"share", "Save a signed JSON snapshot", h.Share},
		{"adopt", "Verify & adopt a .receipt.json or signed JSON fix", h.Adopt},
		{"undo", "Cancel a recent auto-saved memory inside 5-min window", h.Undo},
		{"serve", "Run headless Nektar server in foreground", h.Serve},
		{"assert", "Save typed ground facts into Rules", h.Assert},
		{"rule", "Add deterministic Mangle rules into Rules", h.Rule},
		{"policy", "Commit a base Public-level Policy Graph safety blocklist", h.Policy},
		{"clearance", "Mint a scoped, expiring Clearance KeyRing", h.Clearance},
		{"adjudicate", "Evaluate an action and export .receipt.json", h.Adjudicate},
		{"gate", "PreToolUse harness hook or proof-gated HTTP proxy", h.Gate},
		{"acp", "Launch an ACP-managed coding session with auto-attached 1-tool MCP & Memory", h.ACP},
		{"ledger", "Inspect Rules history or export signed JSON snapshot", h.Ledger},
		{"eval", "Run offline memory-poisoning & exfiltration eval suite", h.Eval},
		{"retract", "Inspect or retract an anchored artifact", h.Retract},
		{"wallet", "Optional BSV wallet status", h.Wallet},
		{"sync", "E2E-encrypted multi-device sync", h.Sync},
		{"ingest", "Shatter local files into encrypted Memory fragments", h.Ingest},
		{"materialize", "Reconstruct read-only views from Memory fragments", h.Materialize},
		{"market", "Memory Fragment Marketplace", h.Market},
		{"trace", "Inspect hash-chained transition records", h.Trace},
		{"doctor", "Run health & pre-flight checks", h.Doctor},
		{"hub", "Discovery Hubs & overlay infrastructure", h.Hub},
		{"handle", "Human identity (<name>@nektar.run)", h.Handle},
		{"ops", "Maintenance: backup | service | seed | version | upgrade | compact-traces", h.Ops},
		{"mcp", "Stdio MCP server entrypoint", h.MCP},
		{"hook", "Unified Memory & Rules lifecycle hook entrypoint", h.Hook},
		{"service", "OS daemon service supervision", h.Service},
		{"version", "Print build version", h.Version},
	}
	for _, a := range aliases {
		cmd := legacyLeaf(a.use, a.short, a.fn)
		cmd.Hidden = true
		root.AddCommand(cmd)
	}
}
