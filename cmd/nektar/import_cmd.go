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
	"github.com/kryptokrates/nektar/internal/verifycore"
)

func isArchiveImportSource(src, fromFlag string) bool {
	s := strings.ToLower(strings.TrimSpace(src))
	if s == "" {
		return false
	}
	if strings.HasPrefix(s, "http://") || strings.HasPrefix(s, "https://") || strings.HasPrefix(s, "chirp://") {
		return true
	}
	if strings.HasSuffix(s, ".zip") {
		if raw, err := os.ReadFile(src); err == nil && verifycore.IsNektarArchiveZIP(raw) { //nolint:gosec // G304: user-specified CLI archive path
			return true
		}
	}
	f := strings.ToLower(strings.TrimSpace(fromFlag))
	return strings.Contains(f, "@") && !strings.HasSuffix(s, ".zip")
}

type legacyCapsuleImportSpec struct {
	src       string
	targetMem string
	branch    string
	strategy  string
	creator   string
	joinHub   bool
	dataDir   string
	netName   string
}

func runLegacyCapsuleImport(spec legacyCapsuleImportSpec) error {
	if info, ok := detectDaemon(spec.dataDir, spec.netName); ok {
		out, err := callLiveTool(info, "importCapsule", map[string]any{
			"source":         spec.src,
			"memory":         spec.targetMem,
			"repo":           spec.targetMem,
			"branch":         strings.TrimSpace(spec.branch),
			"strategy":       strings.TrimSpace(spec.strategy),
			"creatorHandle":  strings.TrimSpace(spec.creator),
			"joinCreatorHub": spec.joinHub,
		})
		if err != nil {
			return err
		}
		return printJSON(out)
	}
	dir := resolveMemoryDataDir(spec.dataDir, spec.netName)
	ctx := context.Background()
	rt, err := openRuntime(ctx, spec.netName, dir, DefaultLocalPort)
	if err != nil {
		return err
	}
	defer rt.closeFn()
	tb := server.NewToolbox(rt.mem, rt.mkt, nil, rt.disc, nil, "operator")
	out, err := tb.ExecImportCapsule(ctx, server.ImportCapsuleInput{
		Source:         spec.src,
		Memory:         spec.targetMem,
		Branch:         strings.TrimSpace(spec.branch),
		Strategy:       strings.TrimSpace(spec.strategy),
		CreatorHandle:  strings.TrimSpace(spec.creator),
		JoinCreatorHub: &spec.joinHub,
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

func openRescueImportMemory(ctx context.Context, spec rescueImportSpec) (*memory.Service, func(), error) {
	dir := resolveMemoryDataDir(spec.dataDir, spec.netName)
	if !spec.dryRun {
		return openMemoryNode(ctx, spec.netName, dir)
	}
	if dir == "" {
		return nil, func() {}, nil
	}
	if m, cl, err := openMemoryNode(ctx, spec.netName, dir); err == nil {
		return m, cl, nil
	}
	return nil, func() {}, nil
}

func readRescueTextInput(srcPath string) ([]byte, error) {
	if srcPath != "" && srcPath != "-" {
		return os.ReadFile(srcPath) //nolint:gosec // G304: user-specified CLI import file
	}
	return io.ReadAll(io.LimitReader(os.Stdin, 4<<20))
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
		if info, ok := detectDaemon(spec.dataDir, spec.netName); ok {
			if out, cErr := callLiveAPI(info, http.MethodPost, "/v1/import/scan", map[string]any{
				"workspaceDir": spec.workspaceDir, "space": spec.targetSpace, "dryRun": spec.dryRun,
			}); cErr == nil {
				return printJSON(out)
			}
		}
		fmtKind = importer.FormatScan
		notes, sources, err = importer.ScanLocalAgentConfigs(importer.ScanOptions{WorkspaceDir: spec.workspaceDir})
	case strings.EqualFold(spec.fromFlag, "text"):
		fmtKind = importer.FormatText
		raw, rErr := readRescueTextInput(spec.srcPath)
		if rErr != nil {
			return rErr
		}
		sp := firstNonEmptyCLI(spec.targetSpace, memory.PersonalSpace)
		notes = importer.ParsePlainTextNotes(string(raw), sp)
		sources = []string{"text"}
	default:
		rawZIP, rErr := os.ReadFile(spec.srcPath) //nolint:gosec // G304: user-specified CLI export ZIP
		if rErr != nil {
			return rErr
		}
		if info, ok := detectDaemon(spec.dataDir, spec.netName); ok && !spec.dryRun {
			if out, cErr := callLiveAPI(info, http.MethodPost, "/v1/import", map[string]any{
				"format": spec.fromFlag, "space": spec.targetSpace,
				"zipBase64": base64.StdEncoding.EncodeToString(rawZIP),
				"includeChats": spec.includeChats, "dryRun": spec.dryRun,
			}); cErr == nil {
				return printJSON(out)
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
	ctx := context.Background()
	mem, cleanup, err := openRescueImportMemory(ctx, spec)
	if err != nil {
		return err
	}
	defer cleanup()

	rep, err := importer.CommitCandidates(ctx, mem, fmtKind, notes, sources, spec.dryRun)
	if err != nil {
		return err
	}
	return printImportReport(rep, spec.asJSON)
}

// cmdImport implements `nektar import` (and `nektar mem import`):
//   - `nektar import --scan [--dry]`
//   - `nektar import <space.zip | claude-export.zip | chatgpt-export.zip> [--include-chats] [--dry]`
//   - `nektar import --from text [--space personal] [file|-]`
//   - `nektar import <https://... | chirp://...>` (remote verified Space archive import).
func cmdImport(args []string) error {
	fs := flag.NewFlagSet("import", flag.ContinueOnError)
	scan := fs.Bool("scan", false, "Scan local ~/.claude, AGENTS.md, CLAUDE.md, CLAUDE.local.md & .cursor/rules/*.mdc")
	dryRun := fs.Bool("dry", false, "Preview extracted notes and deduplication counts without committing")
	includeChats := fs.Bool("include-chats", false, "Also scan Claude conversations.json (skipped by default for <200ms imports)")
	source := fs.String("source", "", "Path to .zip archive (Nektar Space, ChatGPT, or Claude), Markdown/text file, https:// URL, or chirp:// URI")
	memFlag := fs.String("memory", "", "Optional target Space override (alias: --space)")
	repo := fs.String("repo", "", "Alias for -memory")
	wsDir := fs.String("dir", "", "Workspace directory to scan for --scan (defaults to cwd)")
	branch := fs.String("branch", "", "Optional target branch for Space archive imports")
	strategy := fs.String("strategy", "", "3-way merge strategy for Space archive imports: auto | ours | theirs | quarantine")
	fromFlag := fs.String("from", "", "Source format (claude|chatgpt|text) or creator handle (<handle>@domain)")
	joinHub := fs.Bool("join-hub", false, "Automatically join creator Hub on archive import")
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

	if isArchiveImportSource(src, *fromFlag) {
		return runLegacyCapsuleImport(legacyCapsuleImportSpec{
			src: src, targetMem: targetSpace, branch: *branch, strategy: *strategy,
			creator: *fromFlag, joinHub: *joinHub, dataDir: *dataDir, netName: *netName,
		})
	}
	if !*scan && !strings.EqualFold(strings.TrimSpace(*fromFlag), "text") && src == "" {
		return errors.New("usage: nektar import [--scan | <archive.zip> | --from text] [--space <name>] [--dry]")
	}
	if !*scan && strings.TrimSpace(*fromFlag) == "" && strings.HasSuffix(strings.ToLower(src), ".md") {
		*fromFlag = "text"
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
