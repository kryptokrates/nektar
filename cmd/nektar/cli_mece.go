package main

import (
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
	"list":     cmdMemories,
	"ls":       cmdMemories,
	"switch":   cmdSwitch,
	"commit":   cmdCommit,
	"save":     cmdCommit,
	"remember": cmdRemember,
	"recall":   cmdRecall,
	"forget":   cmdForget,
	"rm":       cmdRm,
	"log":      cmdLog,
	"show":     cmdShow,
	"diff":     cmdDiff,
	"tree":     cmdTree,
	"branch":   cmdBranch,
	"merge":    cmdMerge,
	"tag":      cmdTag,
	"checkout": cmdCheckout,
	"anchor":   cmdAnchor,
	"export":   cmdExport,
}

// cmdMem consolidates all Git-versioned Memory & Space Archive commands.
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
	fmt.Println(`nektar mem — Git-versioned Memories, Recall & Space Archives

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
  nektar mem export               Export a verifiable Space .zip archive (-out, -since, -vault)`)
}

// cmdOps consolidates backup, service, seed, version, upgrade & trace compaction tools.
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
	case "manifest":
		return cmdOpsManifest(rest)
	default:
		printOpsUsage()
		return fmt.Errorf("unknown ops subcommand %q (expected backup|service|seed|version|upgrade|compact-traces|manifest)", sub)
	}
}

func printOpsUsage() {
	fmt.Println(`nektar ops — Backups, OS Services & Node Maintenance

Subcommands:
  nektar ops backup          Encrypted WAL-safe backups (create|now|verify|restore|status)
  nektar ops service         Cross-platform OS daemon supervision (install|start|stop|restart|status|uninstall)
  nektar ops seed            Seed demo or starter Memory fixtures
  nektar ops version         Print build version
  nektar ops upgrade         Check for and apply signed binary updates
  nektar ops compact-traces  Prune old compressed trace side-payloads while keeping hash chains intact
  nektar ops manifest        BRC-179 capability manifest inspection & build-pin check (show|verify|diff)`)
}
