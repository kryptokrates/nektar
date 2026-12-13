package main

import (
	"context"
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
	memName := fs.String("memory", "", "target Space (Memory) name for .md plan sync & Locked notes (default derived from folder)")
	follow := fs.Bool("follow", false, "keep watching .md planning files continuously until interrupted")
	dry := fs.Bool("dry", false, "preview which > [!LOCK] blocks would be moved off disk into Locked notes, without changing any file")
	dataDir := fs.String("data-dir", "", "data directory override")
	if err := fs.Parse(args); err != nil {
		return err
	}

	if *dry {
		target := "."
		if fs.NArg() > 0 && strings.TrimSpace(fs.Arg(0)) != "" {
			target = fs.Arg(0)
		}
		abs, err := filepath.Abs(target)
		if err != nil {
			return err
		}
		return printLockPreview(abs, *jsonOut)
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
		if *jsonOut {
			return printJSON([]any{})
		}
		fmt.Println("No live nektar daemon detected. Start with `nektar up` or run `nektar mem watch .` to sync Markdown plans.")
		return nil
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

	if *jsonOut && !*follow {
		return printJSON(map[string]any{
			"mdSync": mdRep,
		})
	}
	fmt.Printf(".md plan sync -> memory %q: files=%d updated_sections=%d unchanged=%d siphoned_only_me=%d\n",
		mdRep.Repo, mdRep.ScannedFiles, mdRep.UpdatedSections, mdRep.SkippedSections, mdRep.SiphonedOnlyMe)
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
	abs, err := filepath.Abs(target)
	if err != nil {
		return err
	}
	if info, ok := detectDaemon(*dataDir, ""); ok {
		out, cErr := callLiveTool(info, "watchWorkspace", map[string]any{"dir": abs, "stop": true})
		if cErr != nil {
			return cErr
		}
		return printJSON(out)
	}
	fmt.Printf("Unwatched %s\n", abs)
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
		return errors.New("usage: nektar mem unlock <file.md> [-journal <vault-journal.nktvault>] [-data-dir <dir>]  (puts Locked text back into the file; alias: unseal)")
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
