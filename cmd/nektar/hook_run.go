package main

import (
	"context"
	"fmt"
	"os"
	"slices"
	"strings"

	"github.com/speakeasy-api/agenthooks"

	"github.com/kryptokrates/nektar/internal/hooks"
	"github.com/kryptokrates/nektar/internal/server"
)

func extractDataDirAndNetFromHookArgs(args []string) (dataDir, netName string, cleanArgs []string) {
	cleanArgs = make([]string, 0, len(args))
	for i := 0; i < len(args); i++ {
		a := args[i]
		switch {
		case (a == "--data-dir" || a == "-data-dir") && i+1 < len(args):
			dataDir = args[i+1]
			i++
		case strings.HasPrefix(a, "--data-dir="):
			dataDir = strings.TrimPrefix(a, "--data-dir=")
		case strings.HasPrefix(a, "-data-dir="):
			dataDir = strings.TrimPrefix(a, "-data-dir=")
		case (a == "--network" || a == "-network") && i+1 < len(args):
			netName = args[i+1]
			i++
		case strings.HasPrefix(a, "--network="):
			netName = strings.TrimPrefix(a, "--network=")
		case strings.HasPrefix(a, "-network="):
			netName = strings.TrimPrefix(a, "-network=")
		default:
			cleanArgs = append(cleanArgs, a)
		}
	}
	return dataDir, netName, cleanArgs
}

func resolveOperatorTokenForInfo(info *server.DaemonInfo) string {
	if opTok := strings.TrimSpace(os.Getenv("NEKTAR_OPERATOR_TOKEN")); opTok != "" {
		return opTok
	}
	if info == nil || info.DataDir == "" {
		return ""
	}
	root, err := os.OpenRoot(info.DataDir)
	if err != nil {
		return ""
	}
	rawOp, rErr := root.ReadFile("operator-token")
	_ = root.Close()
	if rErr != nil {
		return ""
	}
	return strings.TrimSpace(string(rawOp))
}

func openHookBackend(ctx context.Context, dataDirFlag, netFlag string) (hooks.Backend, func()) {
	if info, ok := detectDaemon(dataDirFlag, netFlag); ok && info != nil && info.URL != "" {
		dockTok := info.DockToken
		if dockTok == "" {
			dockTok = info.EffectiveDockToken()
		}
		return hooks.NewDaemonHTTPBackend(info.URL, resolveOperatorTokenForInfo(info), dockTok), func() {}
	}
	dir := resolveMemoryDataDir(dataDirFlag, netFlag)
	mem, cleanup, err := openMemoryNode(ctx, netFlag, dir)
	if err != nil {
		// Fail-open per Tier-1 contract: never block the user's coding agent if local storage is locked/unavailable.
		return hooks.NewInProcessBackend(nil, nil), func() {}
	}
	return hooks.NewInProcessBackend(mem, nil), cleanup
}

func hasInternalAgentHooksFlag(args []string) bool {
	for _, a := range args {
		if a == "--async" || strings.HasPrefix(a, "--agenthooks-internal-") {
			return true
		}
	}
	return false
}

// cmdAgentHooks executes Nektar's Tier-1 universal `agenthooks` runner (`run | notify | serve --provider=<id>`).
func cmdAgentHooks(args []string) error {
	if len(args) == 0 || isHelpArg(args[0]) {
		fmt.Println("usage: nektar hook run|notify|serve [--provider=<id>] [--async]")
		return nil
	}
	dataDir, netName, cleanArgs := extractDataDirAndNetFromHookArgs(args)
	if slices.Contains(cleanArgs, "--async") {
		// Let agenthooks.Main detach the child worker immediately before opening any local SQLite handle.
		os.Args = append([]string{os.Args[0], "agenthooks"}, cleanArgs...)
		agenthooks.Main(hooks.NewRunner(nil))
		return nil
	}
	ctx := context.Background()
	backend, cleanup := openHookBackend(ctx, dataDir, netName)
	runner := hooks.NewRunner(backend)
	if hasInternalAgentHooksFlag(cleanArgs) {
		// Detached worker carrying internal agenthooks flags (e.g. --agenthooks-internal-codex-launch-context):
		// delegate through agenthooks.Main so prepended launch-context framing is decoded before Run.
		os.Args = append([]string{os.Args[0], "agenthooks"}, cleanArgs...)
		agenthooks.Main(runner)
		cleanup()
		return nil
	}
	code := runner.Run(ctx, cleanArgs, os.Stdin, os.Stdout, os.Stderr)
	cleanup()
	if code != 0 {
		os.Exit(code)
	}
	return nil
}
