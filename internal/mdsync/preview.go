package mdsync

import (
	"os"
	"path/filepath"
	"strings"
)

// LockPreview describes what `nektar mem watch --dry` would do to one Markdown file, without
// touching the file or the database.
type LockPreview struct {
	File          string   `json:"file"`
	Sections      int      `json:"sections"`
	BlocksToLock  int      `json:"blocksToLock"`
	WholeFile     bool     `json:"wholeFile,omitempty"`
	AlreadyLocked int      `json:"alreadyLocked,omitempty"`
	Snippets      []string `json:"snippets,omitempty"` // first characters of each block, for the user to recognise it
}

// PreviewLocks parses every Markdown plan under rootDir and reports which `> [!LOCK]` (or
// `> [!ONLY-ME]`) blocks a real sync would move off disk into Locked notes. Read-only.
func PreviewLocks(rootDir string) ([]LockPreview, error) {
	files, err := DiscoverPlanFiles(rootDir)
	if err != nil {
		return nil, err
	}
	var out []LockPreview
	for _, abs := range files {
		raw, rErr := os.ReadFile(abs) //nolint:gosec // user-selected workspace file, read-only preview
		if rErr != nil {
			continue
		}
		rel, relErr := filepath.Rel(rootDir, abs)
		if relErr != nil {
			rel = filepath.Base(abs)
		}
		plan := ParseMarkdownPlan(filepath.ToSlash(rel), raw)
		p := LockPreview{
			File:          filepath.ToSlash(rel),
			Sections:      len(plan.Sections),
			BlocksToLock:  len(plan.OnlyMeBlocks),
			WholeFile:     plan.WholeFileOnlyMe && len(plan.OnlyMeBlocks) > 0,
			AlreadyLocked: len(plan.LockedStubs),
		}
		for _, b := range plan.OnlyMeBlocks {
			p.Snippets = append(p.Snippets, previewSnippet(b.Plaintext))
		}
		out = append(out, p)
	}
	return out, nil
}

func previewSnippet(s string) string {
	s = strings.Join(strings.Fields(s), " ")
	const maxRunes = 24
	r := []rune(s)
	if len(r) <= maxRunes {
		return s
	}
	return string(r[:maxRunes]) + "…"
}
