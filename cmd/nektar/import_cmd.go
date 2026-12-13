package main

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"

	"github.com/kryptokrates/nektar/internal/importer"
	"github.com/kryptokrates/nektar/internal/memory"
	"github.com/kryptokrates/nektar/internal/server"
)

func isCapsuleImportSource(src, fromFlag string) bool {
	s := strings.ToLower(strings.TrimSpace(src))
	if s == "" {
		return false
	}
	if strings.HasSuffix(s, ".nkt") || strings.HasPrefix(s, "http://") || strings.HasPrefix(s, "https://") || strings.HasPrefix(s, "chirp://") {
		return true
	}
	f := strings.ToLower(strings.TrimSpace(fromFlag))
	return strings.Contains(f, "@") && !strings.HasSuffix(s, ".zip")
}

func runLegacyCapsuleImport(src, targetMem, branch, strategy, creator string, joinHub bool, dataDir, netName string) error {
	if info, ok := detectDaemon(dataDir, netName); ok {
		out, err := callLiveTool(info, "importCapsule", map[string]any{
			"source":         src,
			"memory":         targetMem,
			"repo":           targetMem,
			"branch":         strings.TrimSpace(branch),
			"strategy":       strings.TrimSpace(strategy),
			"creatorHandle":  strings.TrimSpace(creator),
			"joinCreatorHub": joinHub,
		})
		if err != nil {
			return err
		}
		return printJSON(out)
	}
	dir := resolveMemoryDataDir(dataDir, netName)
	ctx := context.Background()
	rt, err := openRuntime(ctx, netName, dir, DefaultLocalPort)
	if err != nil {
		return err
	}
	defer rt.closeFn()
	tb := server.NewToolbox(rt.mem, rt.mkt, nil, rt.disc, nil, "operator")
	out, err := tb.ExecImportCapsule(ctx, server.ImportCapsuleInput{
		Source:         src,
		Memory:         targetMem,
		Branch:         strings.TrimSpace(branch),
		Strategy:       strings.TrimSpace(strategy),
		CreatorHandle:  strings.TrimSpace(creator),
		JoinCreatorHub: &joinHub,
	})
	if err != nil {
		return err
	}
	return printJSON(out)
}

func parseZIPRescueCandidates(zipBytes []byte, fromFlag string, includeChats bool) (importer.Format, []importer.CandidateNote, []string, error) {
	zr, err := zip.NewReader(bytes.NewReader(zipBytes), int64(len(zipBytes)))
	if err != nil {
		return "", nil, nil, fmt.Errorf("open zip: %w", err)
	}
	var fmtKind importer.Format
	switch strings.ToLower(strings.TrimSpace(fromFlag)) {
	case "claude", "claude-zip":
		fmtKind = importer.FormatClaudeZIP
	case "chatgpt", "openai", "chatgpt-zip":
		fmtKind = importer.FormatChatGPTZIP
	default:
		fmtKind, err = importer.SniffZIPFormat(zr)
		if err != nil {
			return "", nil, nil, err
		}
	}
	if fmtKind == importer.FormatClaudeZIP {
		notes, srcs, pErr := importer.ParseClaudeZIP(zr, includeChats)
		return fmtKind, notes, srcs, pErr
	}
	notes, srcs, pErr := importer.ParseChatGPTZIP(zr)
	return fmtKind, notes, srcs, pErr
}

func printImportReport(rep *importer.ImportReport, asJSON bool) error {
	if asJSON {
		return printJSON(rep)
	}
	mode := "Imported"
	if rep.DryRun {
		mode = "Dry-run preview:"
	}
	fmt.Printf("%s %d note(s) [%s] (%d duplicate(s) skipped, %d Locked 🔒)\n",
		mode, rep.ImportedCount, rep.Format, rep.SkippedDedupCount, rep.LockedCount)
	for sp, cnt := range rep.BySpace {
		fmt.Printf("  • %-26s %d note(s)\n", sp, cnt)
	}
	return nil
}

type rescueImportSpec struct {
	scan         bool
	dryRun       bool
	includeChats bool
	asJSON       bool
	fromFlag     string
	srcPath      string
	targetSpace  string
	workspaceDir string
	dataDir      string
	netName      string
}

func executeRescueImport(spec rescueImportSpec) error {
	var (
		fmtKind importer.Format
		notes   []importer.CandidateNote
		sources []string
		err     error
	)
	switch {
	case spec.scan:
		fmtKind = importer.FormatScan
		notes, sources, err = importer.ScanLocalAgentConfigs(importer.ScanOptions{
			WorkspaceDir: spec.workspaceDir,
		})
	case strings.EqualFold(spec.fromFlag, "text"):
		fmtKind = importer.FormatText
		var raw []byte
		if spec.srcPath != "" && spec.srcPath != "-" {
			raw, err = os.ReadFile(spec.srcPath) //nolint:gosec // G304: user-specified CLI import file
		} else {
			raw, err = io.ReadAll(io.LimitReader(os.Stdin, 4<<20))
		}
		if err != nil {
			return err
		}
		sp := spec.targetSpace
		if sp == "" {
			sp = memory.PersonalSpace
		}
		notes = importer.ParsePlainTextNotes(string(raw), sp)
		sources = []string{"text"}
	default:
		rawZIP, rErr := os.ReadFile(spec.srcPath) //nolint:gosec // G304: user-specified CLI export ZIP
		if rErr != nil {
			return rErr
		}
		if info, ok := detectDaemon(spec.dataDir, spec.netName); ok && !spec.dryRun {
			out, cErr := callLiveAPI(info, http.MethodPost, "/v1/import", map[string]any{
				"format":       spec.fromFlag,
				"space":        spec.targetSpace,
				"zipBase64":    base64.StdEncoding.EncodeToString(rawZIP),
				"includeChats": spec.includeChats,
				"dryRun":       spec.dryRun,
			})
			if cErr == nil {
				return printJSONOrSummary(out, spec.asJSON)
			}
		}
		fmtKind, notes, sources, err = parseZIPRescueCandidates(rawZIP, spec.fromFlag, spec.includeChats)
	}
	if err != nil {
		return err
	}
	if spec.targetSpace != "" {
		for i := range notes {
			notes[i].Space = spec.targetSpace
		}
	}

	if info, ok := detectDaemon(spec.dataDir, spec.netName); ok && spec.scan {
		out, cErr := callLiveAPI(info, http.MethodPost, "/v1/import/scan", map[string]any{
			"workspaceDir": spec.workspaceDir,
			"space":        spec.targetSpace,
			"dryRun":       spec.dryRun,
		})
		if cErr == nil {
			return printJSONOrSummary(out, spec.asJSON)
		}
	}

	ctx := context.Background()
	var mem *memory.Service
	cleanup := func() {}
	if !spec.dryRun {
		dir := resolveMemoryDataDir(spec.dataDir, spec.netName)
		mem, cleanup, err = openMemoryNode(ctx, spec.netName, dir)
		if err != nil {
			return err
		}
	} else if dir := resolveMemoryDataDir(spec.dataDir, spec.netName); dir != "" {
		if m, cl, oErr := openMemoryNode(ctx, spec.netName, dir); oErr == nil {
			mem, cleanup = m, cl
		}
	}
	defer cleanup()

	rep, err := importer.CommitCandidates(ctx, mem, fmtKind, notes, sources, spec.dryRun)
	if err != nil {
		return err
	}
	return printImportReport(rep, spec.asJSON)
}

func printJSONOrSummary(raw any, asJSON bool) error {
	if asJSON {
		return printJSON(raw)
	}
	return printJSON(raw)
}

// cmdImport implements `nektar import` (and `nektar mem import`):
//   - `nektar import --scan [--dry]`
//   - `nektar import <claude-or-chatgpt-export.zip> [--include-chats] [--dry]`
//   - `nektar import --from text [--space personal] [file|-]`
//   - `nektar import <pack.nkt | https://... | chirp://...>` (backwards-compatible Memory Pack / Capsule import).
func cmdImport(args []string) error {
	fs := flag.NewFlagSet("import", flag.ContinueOnError)
	scan := fs.Bool("scan", false, "Scan local ~/.claude, AGENTS.md, CLAUDE.md, CLAUDE.local.md & .cursor/rules/*.mdc")
	dryRun := fs.Bool("dry", false, "Preview extracted notes and deduplication counts without committing")
	includeChats := fs.Bool("include-chats", false, "Also scan Claude conversations.json (skipped by default for <200ms imports)")
	source := fs.String("source", "", "Path to .zip export, .nkt Memory Pack, text file, https:// URL, or chirp:// URI")
	memFlag := fs.String("memory", "", "Optional target Space override (alias: --space)")
	repo := fs.String("repo", "", "Alias for -memory")
	wsDir := fs.String("dir", "", "Workspace directory to scan for --scan (defaults to cwd)")
	branch := fs.String("branch", "", "Optional target branch for .nkt Capsule imports")
	strategy := fs.String("strategy", "", "3-way merge strategy for .nkt imports: auto | ours | theirs | quarantine")
	fromFlag := fs.String("from", "", "Source format (claude|chatgpt|text) or creator handle (<handle>@domain) for .nkt")
	joinHub := fs.Bool("join-hub", false, "Automatically join creator Hub on .nkt import")
	asJSON := fs.Bool("json", false, "Machine-readable JSON output")
	netName := fs.String("network", "", "Network override (testnet|main|memory)")
	dataDir := fs.String("data-dir", "", "Data directory override")
	pos, err := parseMemoryArgs(fs, args)
	if err != nil {
		return err
	}

	src := strings.TrimSpace(*source)
	if src == "" && len(pos) > 0 {
		src = strings.TrimSpace(pos[0])
	}
	targetSpace := firstNonEmptyCLI(*memFlag, *repo)

	if isCapsuleImportSource(src, *fromFlag) {
		return runLegacyCapsuleImport(src, targetSpace, *branch, *strategy, *fromFlag, *joinHub, *dataDir, *netName)
	}
	if !*scan && !strings.EqualFold(strings.TrimSpace(*fromFlag), "text") && src == "" {
		return errors.New("usage: nektar import [--scan | <export.zip> | <pack.nkt> | --from text] [--space <name>] [--dry]")
	}
	return executeRescueImport(rescueImportSpec{
		scan:         *scan,
		dryRun:       *dryRun,
		includeChats: *includeChats,
		asJSON:       *asJSON,
		fromFlag:     strings.TrimSpace(*fromFlag),
		srcPath:      src,
		targetSpace:  targetSpace,
		workspaceDir: strings.TrimSpace(*wsDir),
		dataDir:      *dataDir,
		netName:      *netName,
	})
}
