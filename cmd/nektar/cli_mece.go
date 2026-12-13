package main

import (
	"errors"
	"flag"
	"fmt"
	"strings"
)

func isHelpArg(s string) bool {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "-h", "--help", "help":
		return true
	default:
		return false
	}
}

var memSubcommands = map[string]func([]string) error{
	"list":        cmdMemories,
	"ls":          cmdMemories,
	"switch":      cmdSwitch,
	"commit":      cmdCommit,
	"save":        cmdCommit,
	"remember":    cmdRemember,
	"recall":      cmdRecall,
	"forget":      cmdForget,
	"rm":          cmdRm,
	"log":         cmdLog,
	"show":        cmdShow,
	"diff":        cmdDiff,
	"tree":        cmdTree,
	"branch":      cmdBranch,
	"merge":       cmdMerge,
	"tag":         cmdTag,
	"checkout":    cmdCheckout,
	"anchor":      cmdAnchor,
	"export":      cmdExport,
	"import":      cmdImport,
	"ingest":      cmdIngest,
	"watch":       cmdWatch,
	"unwatch":     cmdUnwatch,
	"unseal":      cmdUnseal,
	"unlock":      cmdUnseal, // user-facing name: put Locked text back into a .md file
	"share":       cmdShare,  // Export Space (.zip archive or .md) with preview, secret/PII exclusion
	"pause":       cmdSpaceState("pause"),
	"resume":      cmdSpaceState("resume"),
	"archive":     cmdSpaceState("archive"),
	"access-log":  cmdAccessLog,
	"embed":       cmdEmbed,
}

// cmdMem consolidates all Git-versioned Memory, Capsule, Ingest, Markdown Sync & Embed commands.
func cmdMem(args []string) error {
	if len(args) == 0 || isHelpArg(args[0]) {
		printMemUsage()
		return nil
	}
	sub := strings.ToLower(strings.TrimSpace(args[0]))
	fn, ok := memSubcommands[sub]
	if !ok {
		printMemUsage()
		return fmt.Errorf("unknown mem subcommand %q (run `nektar mem --help`)", sub)
	}
	return fn(args[1:])
}

func printMemUsage() {
	fmt.Println(`nektar mem — Git-versioned Memories, Capsules, Recall, Ingest & Semantic Embeddings

Core Memory & Recall:
  nektar mem list | ls            List all Memories, branches, commits, and BSV anchor/<N> tags
  nektar mem switch <name> [br]   Switch active HEAD Memory or branch (-c to create)
  nektar mem commit|remember      Save a text fact or file (-m, -text, -file, -path, -anchor)
  nektar mem recall               Recall authorized, decrypted facts (-memory, -at, -query, -spv)
  nektar mem anchor               Anchor unanchored commits onto BSV (auto-tags anchor/<N>)
  nektar mem forget <seq>         Crypto-shred a fragment's historical keys + write tombstone
  nektar mem rm <path>            Non-destructively remove a path from HEAD tree

Version Control (Git-style):
  nektar mem log|show|diff        Inspect signed history and diffs
  nektar mem tree|checkout        Browse encrypted/public files or materialize a .git workspace
  nektar mem branch|merge|tag     Create branches, 3-way merge, or signed immutable tags

Capsules, Ingest & Sync:
  nektar mem export|import        Export or SPV-verify + 3-way merge a standard Space .zip archive
  nektar mem ingest               Ingest local folder, vault, or file (--dry-run)
  nektar mem share <space>        Export a Space as a standard .zip archive or .md Markdown (--format zip|md, --dry, --yes)
  nektar mem watch|unwatch        Sync local Markdown (.md) plans; > [!LOCK] blocks become Locked notes (--dry to preview)
  nektar mem unlock <file.md>     Put Locked text back into a Markdown file (alias: unseal)
  nektar mem pause|resume|archive Control AI-app visibility of a Space or single note (-seq N)
  nektar mem access-log [space]   Show which AI app read or wrote which notes
  nektar mem embed                Configure local neural semantic embeddings (status|setup|set|reindex|test)`)
}

// cmdMarket consolidates opt-in manual Space archive trading and spending policies.
func cmdMarket(args []string) error {
	if len(args) == 0 || isHelpArg(args[0]) {
		printMarketUsage()
		return nil
	}
	sub := strings.ToLower(strings.TrimSpace(args[0]))
	rest := args[1:]
	switch sub {
	case "search":
		return cmdMarketSearch(rest)
	case "buy":
		return cmdBuy(rest)
	case "want":
		return cmdWant(rest)
	case "sell":
		return cmdSell(rest)
	case "policy":
		return cmdPolicy(rest)
	default:
		printMarketUsage()
		return fmt.Errorf("unknown market subcommand %q (expected search|buy|want|sell|policy)", sub)
	}
}

func printMarketUsage() {
	fmt.Println(`nektar market — Opt-In Manual Space Pack Market & Spending Policies

Subcommands:
  nektar market search [query]    Preview ranked Hub offers at 0 sats (-domains, -max, -limit)
  nektar market buy [question]    Buy a verified Space archive atomically
  nektar market want              Low-level market buy query (-domains, -question, -max)
  nektar market sell              Scrub, anchor, and list a verified Space (-memory, -text, -file, -price)
  nektar market policy            Manage operator spending policies (approve|list|revoke)`)
}

func cmdMarketSearch(args []string) error {
	fs := flag.NewFlagSet("market search", flag.ContinueOnError)
	domains := fs.String("domains", "", "Optional comma-separated market domains")
	query := fs.String("query", "", "Search query or topic")
	maxSats := fs.Uint64("max", 0, "Optional max satoshi price filter")
	limit := fs.Int("limit", 12, "Maximum ranked results")
	dataDir := fs.String("data-dir", "", "Data directory override")
	netName := fs.String("network", "", "Network override")
	pos, err := parseInterspersedFlags(fs, args)
	if err != nil {
		return err
	}
	q := strings.TrimSpace(*query)
	if q == "" && len(pos) > 0 {
		q = strings.TrimSpace(strings.Join(pos, " "))
	}
	info, ok := detectDaemon(*dataDir, *netName)
	if !ok {
		return errors.New("no live nektar daemon found — start one with `nektar up --enable-market` first")
	}
	payload := map[string]any{"limit": *limit}
	if q != "" {
		payload["query"] = q
	}
	if strings.TrimSpace(*domains) != "" {
		payload["domains"] = splitCSV(*domains)
	}
	if *maxSats > 0 {
		payload["maxSats"] = *maxSats
	}
	out, err := callLiveTool(info, "searchMarket", payload)
	if err != nil {
		return err
	}
	return printJSON(out)
}

// cmdOps consolidates backup, sync, service, seed, version & upgrade tools.
func cmdOps(args []string) error {
	if len(args) == 0 || isHelpArg(args[0]) {
		printOpsUsage()
		return nil
	}
	sub := strings.ToLower(strings.TrimSpace(args[0]))
	rest := args[1:]
	switch sub {
	case "backup":
		return cmdBackup(rest)
	case "sync":
		return cmdOpsSync(rest)
	case "service":
		return cmdService(rest)
	case "seed":
		return cmdSeed(rest)
	case "version":
		return cmdVersion(rest)
	case "upgrade":
		return cmdUpgrade(rest)
	case "compact-traces":
		return cmdOpsCompactTraces(rest)
	default:
		printOpsUsage()
		return fmt.Errorf("unknown ops subcommand %q (expected backup|sync|service|seed|version|upgrade|compact-traces)", sub)
	}
}

func printOpsUsage() {
	fmt.Println(`nektar ops — Backups, Cross-Device Sync, OS Services & Node Maintenance

Subcommands:
  nektar ops backup    Encrypted WAL-safe backups (create|now|verify|restore|status)
  nektar ops sync      Zero-plaintext cross-machine personal sync (enable|disable|status|now)
  nektar ops service   Cross-platform OS daemon supervision (install|start|stop|restart|status|uninstall)
  nektar ops seed      Seed demo or starter Memory fixtures
  nektar ops version         Print build version
  nektar ops upgrade         Check for and apply signed binary updates
  nektar ops compact-traces  Prune old compressed trace side-payloads while keeping hash chains intact`)
}
