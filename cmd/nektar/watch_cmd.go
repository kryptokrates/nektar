package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"log"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"

	"github.com/kryptokrates/nektar/internal/mdsync"
	"github.com/kryptokrates/nektar/internal/policy"
)

func cmdWatch(args []string) error {
	fs := flag.NewFlagSet("watch", flag.ContinueOnError)
	jsonOut := fs.Bool("json", false, "output JSON")
	listOnly := fs.Bool("list", false, "list currently watched repositories")
	memName := fs.String("memory", "", "target Memory name for .md plan sync & Only Me vault siphon (default derived from folder)")
	follow := fs.Bool("follow", false, "keep watching .md planning files continuously until interrupted")
	dataDir := fs.String("data-dir", "", "data directory override")
	if err := fs.Parse(args); err != nil {
		return err
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	if *listOnly {
		if info, ok := detectDaemon(*dataDir, ""); ok {
			out, cErr := callLiveTool(info, "watchWorkspace", map[string]any{"list": true})
			if cErr != nil {
				return cErr
			}
			return printJSON(out)
		}
		rt, err := openRuntime(ctx, "", *dataDir, DefaultLocalPort)
		if err != nil {
			return err
		}
		defer rt.closeFn()
		return renderWatchedRepos(rt, *jsonOut)
	}

	target := "."
	if fs.NArg() > 0 && strings.TrimSpace(fs.Arg(0)) != "" {
		target = fs.Arg(0)
	}
	abs, err := filepath.Abs(target)
	if err != nil {
		return err
	}

	if info, ok := detectDaemon(*dataDir, ""); ok && !*follow {
		out, cErr := callLiveTool(info, "watchWorkspace", map[string]any{
			"dir":    abs,
			"memory": strings.TrimSpace(*memName),
		})
		if cErr != nil {
			return cErr
		}
		return printJSON(out)
	}

	rt, err := openRuntime(ctx, "", *dataDir, DefaultLocalPort)
	if err != nil {
		return err
	}
	defer rt.closeFn()

	eng, err := mdsync.NewEngine(mdsync.Config{
		Memory:  rt.mem,
		RootDir: abs,
		Repo:    strings.TrimSpace(*memName),
		DataDir: rt.dataDir,
	})
	if err != nil {
		return err
	}
	mdRep, mdErr := eng.SyncAll(ctx)
	if mdErr != nil {
		return mdErr
	}

	stats, wErr := rt.mem.WatchWorkspace(ctx, abs)
	if wErr != nil && mdRep.ScannedFiles == 0 {
		return wErr
	}
	if *jsonOut && !*follow {
		return printJSON(map[string]any{
			"workspace": stats,
			"mdSync":    mdRep,
		})
	}
	if stats != nil {
		fmt.Printf("Indexed & watching %s -> private memory %s (%d files, %d symbols, %d commits, %d secrets blocked, %dms)\n",
			stats.RootPath, stats.Shard, stats.FilesIndexed, stats.SymbolsIndexed, stats.CommitsIndexed, stats.SecretsBlocked, stats.ElapsedMs)
	}
	if mdRep.ScannedFiles > 0 {
		fmt.Printf("  .md plan sync -> memory %q: files=%d updated_sections=%d unchanged=%d siphoned_only_me=%d\n",
			mdRep.Repo, mdRep.ScannedFiles, mdRep.UpdatedSections, mdRep.SkippedSections, mdRep.SiphonedOnlyMe)
	}
	if !*follow {
		return nil
	}
	stopWatch, wErr := eng.StartWatcher(ctx, func(err error) {
		log.Printf("mdsync watch warning: %v", err)
	})
	if wErr != nil {
		return wErr
	}
	defer func() { _ = stopWatch() }()
	fmt.Printf("Watching .md planning files in %s (Ctrl+C to stop)...\n", abs)
	<-ctx.Done()
	return nil
}

func renderWatchedRepos(rt *runtimeBundle, jsonOut bool) error {
	repos, err := rt.mem.ListWatchedRepos()
	if err != nil {
		return err
	}
	if jsonOut {
		enc := json.NewEncoder(os.Stdout)
		enc.SetIndent("", "  ")
		return enc.Encode(repos)
	}
	if len(repos) == 0 {
		fmt.Println("No watched repositories yet. Run `nektar mem watch .` inside a git repo.")
		return nil
	}
	for _, r := range repos {
		head := r.HeadCommit
		if len(head) > 12 {
			head = head[:12]
		}
		fmt.Printf("- %s -> memory=%s head=%s (%s)\n", r.RootPath, r.Shard, head, r.RepoID[:8])
	}
	return nil
}

func cmdUnwatch(args []string) error {
	fs := flag.NewFlagSet("unwatch", flag.ContinueOnError)
	dataDir := fs.String("data-dir", "", "data directory override")
	if err := fs.Parse(args); err != nil {
		return err
	}
	target := "."
	if fs.NArg() > 0 && strings.TrimSpace(fs.Arg(0)) != "" {
		target = fs.Arg(0)
	}
	ctx := context.Background()
	rt, err := openRuntime(ctx, "", *dataDir, DefaultLocalPort)
	if err != nil {
		return err
	}
	defer rt.closeFn()
	if err := rt.mem.UnwatchWorkspace(target); err != nil {
		return err
	}
	fmt.Printf("Unwatched %s\n", target)
	return nil
}

func cmdUnseal(args []string) error {
	fs := flag.NewFlagSet("unseal", flag.ContinueOnError)
	dataDir := fs.String("data-dir", "", "data directory override")
	netName := fs.String("network", "", "network override")
	journalPath := fs.String("journal", "", "optional vault-journal.nktvault path for zero-SQLite bare-metal recovery")
	jsonOut := fs.Bool("json", false, "output JSON")
	posArgs, err := parseMemoryArgs(fs, args)
	if err != nil {
		return err
	}
	if len(posArgs) == 0 || strings.TrimSpace(posArgs[0]) == "" {
		return errors.New("usage: nektar mem unseal <file.md> [-journal <vault-journal.nktvault>] [-data-dir <dir>]")
	}
	target := strings.TrimSpace(posArgs[0])
	absTarget, err := filepath.Abs(target)
	if err != nil {
		return err
	}
	if strings.TrimSpace(*journalPath) == "" {
		if info, ok := detectDaemon(*dataDir, *netName); ok {
			out, cErr := callLiveAPI(info, http.MethodPost, "/v1/memories/unseal", map[string]any{"path": absTarget})
			if cErr != nil {
				return cErr
			}
			return printJSON(out)
		}
	}
	dir := resolveMemoryDataDir(*dataDir, *netName)
	ctx := context.Background()
	rt, err := openRuntime(ctx, *netName, dir, DefaultLocalPort)
	if err != nil {
		return err
	}
	defer rt.closeFn()

	var count int
	if jPath := strings.TrimSpace(*journalPath); jPath != "" {
		count, err = mdsync.UnsealFileFromVaultJournal(ctx, rt.mem.Chain().WalletInterface(), jPath, absTarget)
	} else {
		opPrincipal := policy.Principal{Type: "Agent", ID: "owner", Level: 100}
		count, err = mdsync.UnsealFile(ctx, rt.mem, absTarget, opPrincipal)
	}
	if err != nil {
		return err
	}
	if *jsonOut {
		return printJSON(map[string]any{"file": target, "unsealedBlocks": count})
	}
	fmt.Printf("Unsealed %d Only Me block(s) back into %s\n", count, target)
	return nil
}
