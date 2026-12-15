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

// cmdOps consolidates backup, service, seed, version, upgrade, manifest & trace compaction tools.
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
  nektar ops seed            Seed demo or starter Law Book fixtures
  nektar ops version         Print build version
  nektar ops upgrade         Check for and apply signed binary updates
  nektar ops compact-traces  Prune old compressed trace side-payloads while keeping hash chains intact
  nektar ops manifest        BRC-179 capability manifest inspection & build-pin check (show|verify|diff)`)
}
