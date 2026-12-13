package mdsync

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/kryptokrates/nektar/internal/memory"
)

const (
	// DefaultSettleDelay coalesces rapid editor autosaves into one AST section-diff pass.
	DefaultSettleDelay = 1500 * time.Millisecond
	// DefaultSharedSectionLevel (25 = "My AI Apps") makes public `.md` plan sections readable by all docked apps.
	DefaultSharedSectionLevel = 25
	// OnlyMeVaultLevel (80 = "Only Me") seals siphoned `[!ONLY-ME]` blocks into the personal CLKA vault.
	OnlyMeVaultLevel = 80
)

// ErrOperatorRequiredForUnseal is returned when a non-operator principal attempts to unseal `[!LOCKED]` stubs onto disk.
var ErrOperatorRequiredForUnseal = errors.New("mdsync: operator clearance (Level 100) required to unseal Only Me vault stubs to disk")

var reSanitizeRepoSlug = regexp.MustCompile(`[^a-z0-9_-]+`)

// Config configures a multi-agent `.md` planning sync & Only Me vault siphon Engine.
type Config struct {
	Memory              *memory.Service
	RootDir             string
	Repo                string
	Branch              string
	DataDir             string
	DefaultSectionLevel int
	SettleDelay         time.Duration
	JournalHook         func(ctx context.Context, entry VaultJournalEntry) error
}

// SyncReport summarizes one `.md` file or workspace synchronization pass.
type SyncReport struct {
	Repo                string   `json:"repo"`
	Branch              string   `json:"branch"`
	ScannedFiles        int      `json:"scannedFiles"`
	UpdatedSections     int      `json:"updatedSections"`
	SkippedSections     int      `json:"skippedSections"`
	SiphonedOnlyMe      int      `json:"siphonedOnlyMe"`
	MergedRemoteEdits   int      `json:"mergedRemoteEdits"`
	ConflictEdgesLinked int      `json:"conflictEdgesLinked"`
	CreatedSeqs         []int64  `json:"createdSeqs,omitempty"`
	OnlyMeSeqs          []int64  `json:"onlyMeSeqs,omitempty"`
	ScrubbedFiles       []string `json:"scrubbedFiles,omitempty"`
}

// Engine coordinates CommonMark AST section delta commits, 4-step pre-scrub Only Me vault siphoning,
// cross-process advisory file locking, and 3-way concurrent multi-agent section merges.
type Engine struct {
	mem          *memory.Service
	rootDir      string
	repo         string
	branch       string
	dataDir      string
	sectionLevel int
	settleDelay  time.Duration
	journalHook  func(ctx context.Context, entry VaultJournalEntry) error

	baseCtx    context.Context
	mu         sync.Mutex
	fileLocks  map[string]*sync.Mutex
	echoHashes map[string]int64
}

// NewEngine constructs an Engine for a project workspace directory mapped to a single Memory (`cfg.Repo`).
func NewEngine(cfg Config) (*Engine, error) {
	if cfg.Memory == nil {
		return nil, errors.New("mdsync: memory service is required")
	}
	absRoot, err := filepath.Abs(strings.TrimSpace(cfg.RootDir))
	if err != nil {
		return nil, fmt.Errorf("mdsync: resolve root dir: %w", err)
	}
	repo := strings.TrimSpace(cfg.Repo)
	if repo == "" {
		// Same Space as hooks and `remember` from this folder: project/<slug> (or a legacy folder-named Space).
		if projRoot := memory.FindProjectRoot(absRoot); projRoot != "" {
			repo = cfg.Memory.ResolveWorkspaceMemoryForCWD(absRoot)
		} else if sp := memory.ResolveProjectSpace(absRoot, cfg.Memory.UserShardExists); sp != "" {
			repo = sp
		} else {
			repo = DeriveProjectMemoryName(absRoot)
		}
	}
	if err := memory.ValidateShardName(repo, false); err != nil {
		return nil, err
	}
	branch := strings.TrimSpace(cfg.Branch)
	if branch == "" {
		branch = "main"
	}
	lvl := cfg.DefaultSectionLevel
	if lvl <= 0 {
		lvl = DefaultSharedSectionLevel
	}
	settle := cfg.SettleDelay
	if settle <= 0 {
		settle = DefaultSettleDelay
	}
	return &Engine{
		mem:          cfg.Memory,
		rootDir:      absRoot,
		repo:         repo,
		branch:       branch,
		dataDir:      strings.TrimSpace(cfg.DataDir),
		sectionLevel: lvl,
		settleDelay:  settle,
		journalHook:  cfg.JournalHook,
		baseCtx:      context.Background(),
		fileLocks:    make(map[string]*sync.Mutex),
		echoHashes:   make(map[string]int64),
	}, nil
}

// Repo returns the single Nektar Memory name bound to this workspace.
func (e *Engine) Repo() string { return e.repo }

// DeriveProjectMemoryName maps a project directory basename to a clean Nektar Memory slug (`1 project = 1 Memory`).
func DeriveProjectMemoryName(absRoot string) string {
	base := strings.ToLower(strings.TrimSpace(filepath.Base(absRoot)))
	base = reSanitizeRepoSlug.ReplaceAllString(base, "-")
	base = strings.Trim(base, "-_")
	if base == "" || base == "." || memory.IsSystemShard(base) {
		return "plan"
	}
	if len(base) > 48 {
		base = base[:48]
	}
	return base
}

// DiscoverPlanFiles finds Markdown planning files inside rootDir, skipping build/VCS vendor directories.
func DiscoverPlanFiles(rootDir string) ([]string, error) {
	var files []string
	skipDirs := map[string]bool{
		".git": true, "node_modules": true, "vendor": true, ".nektar": true,
		"dist": true, "build": true, "ui_dist": true, ".backup-tmp": true,
	}
	err := filepath.WalkDir(rootDir, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil //nolint:nilerr // best-effort discovery skips unreadable entries
		}
		if d.IsDir() {
			if p != rootDir && skipDirs[strings.ToLower(d.Name())] {
				return filepath.SkipDir
			}
			return nil
		}
		ext := strings.ToLower(filepath.Ext(d.Name()))
		if ext == ".md" || ext == ".mdx" {
			files = append(files, p)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	sort.Strings(files)
	return files, nil
}

// SyncAll synchronizes all discovered `.md` files in the workspace into the single project Memory.
func (e *Engine) SyncAll(ctx context.Context) (*SyncReport, error) {
	files, err := DiscoverPlanFiles(e.rootDir)
	if err != nil {
		return nil, err
	}
	agg := &SyncReport{Repo: e.repo, Branch: e.branch}
	for _, f := range files {
		rep, sErr := e.SyncFile(ctx, f)
		if sErr != nil {
			return agg, sErr
		}
		agg.ScannedFiles += rep.ScannedFiles
		agg.UpdatedSections += rep.UpdatedSections
		agg.SkippedSections += rep.SkippedSections
		agg.SiphonedOnlyMe += rep.SiphonedOnlyMe
		agg.MergedRemoteEdits += rep.MergedRemoteEdits
		agg.ConflictEdgesLinked += rep.ConflictEdgesLinked
		agg.CreatedSeqs = append(agg.CreatedSeqs, rep.CreatedSeqs...)
		agg.OnlyMeSeqs = append(agg.OnlyMeSeqs, rep.OnlyMeSeqs...)
		agg.ScrubbedFiles = append(agg.ScrubbedFiles, rep.ScrubbedFiles...)
	}
	return agg, nil
}
