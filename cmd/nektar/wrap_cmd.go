package main

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"flag"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"slices"
	"strings"

	"github.com/google/uuid"

	"github.com/kryptokrates/nektar/internal/core"
	"github.com/kryptokrates/nektar/internal/hooks"
	"github.com/kryptokrates/nektar/internal/memory"
)

func splitWrapDoubleDash(args []string) (flagArgs, cmdArgs []string) {
	if idx := slices.Index(args, "--"); idx >= 0 {
		return args[:idx], args[idx+1:]
	}
	return args, nil
}

func newWrapSessionID() string {
	if id, err := uuid.NewV7(); err == nil {
		return "wrap-" + id.String()
	}
	var b [8]byte
	_, _ = rand.Read(b[:])
	return "wrap-" + hex.EncodeToString(b[:])
}

func resolveWrapDefaultSpace(explicitSpace, cwd string) string {
	if s := strings.TrimSpace(explicitSpace); s != "" {
		return s
	}
	if root := memory.FindProjectRoot(cwd); root != "" {
		if slug := memory.ProjectSlug(root); slug != "" {
			return memory.ProjectSpacePrefix + slug
		}
	}
	return memory.PersonalSpace
}

func recordWrapTransition(ctx context.Context, dataDir, netName string, in memory.AppendTraceInput) error {
	if info, ok := detectDaemon(dataDir, netName); ok && info != nil && info.URL != "" {
		_, err := callLiveAPI(info, http.MethodPost, "/v1/traces", in)
		return err
	}
	dir := resolveMemoryDataDir(dataDir, netName)
	mem, cleanup, err := openMemoryNode(ctx, netName, dir)
	if err != nil {
		return err
	}
	defer cleanup()
	_, err = mem.AppendTrace(ctx, in)
	return err
}

// cmdWrap implements Tier 3 (`nektar wrap [--space <s>] [--session <id>] -- <command> [args...]`):
// wraps any arbitrary CLI/script agent, exports `NEKTAR_MCP_URL`, `NEKTAR_SPACE`, and `NEKTAR_SESSION_ID`,
// snapshots workspace text files before & after execution via `os.OpenRoot`, scrubs secrets with `goredact`,
// and commits a signed `wrap_exec` `CanonicalTransition` trace into the Space's BSV Merkle batch.
func cmdWrap(args []string) error {
	flagPart, cmdPart := splitWrapDoubleDash(args)
	fs := flag.NewFlagSet("wrap", flag.ContinueOnError)
	memFlag := fs.String("memory", "", "Target Space (alias: --space; defaults to project/<slug> or personal)")
	sessionFlag := fs.String("session", "", "Explicit session ID (defaults to wrap-<uuidv7>)")
	clientFlag := fs.String("client", "wrap", "Client attribution label")
	dataDir := fs.String("data-dir", "", "Data directory override")
	netName := fs.String("network", "", "Network override")
	pos, err := parseMemoryArgs(fs, flagPart)
	if err != nil {
		return err
	}
	if len(cmdPart) == 0 {
		cmdPart = pos
	}
	if len(cmdPart) == 0 {
		fmt.Println("usage: nektar wrap [--space <name>] [--session <id>] -- <command> [args...]")
		return errors.New("command is required after `--`")
	}

	cwd, _ := os.Getwd()
	space := resolveWrapDefaultSpace(*memFlag, cwd)
	sessionID := strings.TrimSpace(*sessionFlag)
	if sessionID == "" {
		sessionID = newWrapSessionID()
	}
	before := hooks.SnapshotWorkspaceTextFiles(cwd, 400, 128<<10)

	env := append([]string(nil), os.Environ()...)
	env = append(env,
		"NEKTAR_SPACE="+space,
		"NEKTAR_SESSION_ID="+sessionID,
	)
	if info, ok := detectDaemon(*dataDir, *netName); ok && info != nil && info.URL != "" {
		env = append(env, "NEKTAR_MCP_URL="+strings.TrimRight(info.URL, "/")+"/mcp")
	}

	ctx := context.Background()
	child := exec.CommandContext(ctx, cmdPart[0], cmdPart[1:]...) //nolint:gosec // G204/G702: `nektar wrap -- <cmd>` intentionally executes the user-specified command
	child.Stdin = os.Stdin
	child.Stdout = os.Stdout
	child.Stderr = os.Stderr
	child.Env = env
	runErr := child.Run()
	exitCode := 0
	if runErr != nil {
		var exitErr *exec.ExitError
		if !errors.As(runErr, &exitErr) {
			return runErr
		}
		exitCode = exitErr.ExitCode()
	}

	after := hooks.SnapshotWorkspaceTextFiles(cwd, 400, 128<<10)
	changedFiles, rawDiff := hooks.DiffWorkspaceSnapshots(before, after)

	cmdLine := strings.Join(cmdPart, " ")
	cleanCmd, cmdSecret, _ := hooks.RedactAndClassifyBytes(ctx, []byte(cmdLine))
	cleanDiff, diffSecret, _ := hooks.RedactAndClassifyBytes(ctx, rawDiff)
	summary := fmt.Sprintf("wrap `%s` (exit=%d, %d file(s) changed)", string(cleanCmd), exitCode, len(changedFiles))
	if len(summary) > 220 {
		summary = summary[:217] + "..."
	}
	_ = recordWrapTransition(ctx, *dataDir, *netName, memory.AppendTraceInput{
		Space:        space,
		SessionID:    sessionID,
		Client:       "wrap:" + strings.TrimSpace(*clientFlag),
		EventKind:    core.TraceEventWrapExec,
		ToolName:     cmdPart[0],
		InputBytes:   cleanCmd,
		OutputBytes:  cleanDiff,
		PayloadBytes: cleanDiff,
		Summary:      summary,
		HasSecret:    cmdSecret || diffSecret,
	})

	if exitCode != 0 {
		os.Exit(exitCode)
	}
	return nil
}
