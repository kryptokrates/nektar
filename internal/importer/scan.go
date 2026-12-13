package importer

import (
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/kryptokrates/nektar/internal/memory"
)

// ScanOptions configures `nektar import --scan`.
type ScanOptions struct {
	HomeDir      string
	WorkspaceDir string
	MaxDepth     int
}

var (
	skipScanDirs = map[string]bool{
		".git": true, "node_modules": true, "vendor": true, "dist": true,
		"build": true, "ui_dist": true, ".next": true, ".svelte-kit": true, "target": true,
	}
	reClaudeProjTrim = regexp.MustCompile(`^[-_]+|[-_]+$`)
)

const maxScannedRuleFileBytes = 512 << 10

func readRootFileBounded(root *os.Root, relPath string) (string, bool) {
	f, err := root.Open(relPath)
	if err != nil {
		return "", false
	}
	raw, rErr := io.ReadAll(io.LimitReader(f, maxScannedRuleFileBytes))
	_ = f.Close()
	if rErr != nil || len(strings.TrimSpace(string(raw))) == 0 {
		return "", false
	}
	return string(raw), true
}

func slugFromClaudeProjectDirName(dirName string) string {
	trimmed := reClaudeProjTrim.ReplaceAllString(strings.TrimSpace(dirName), "")
	if trimmed == "" {
		return "workspace"
	}
	parts := strings.FieldsFunc(trimmed, func(r rune) bool {
		return r == '-' || r == '_' || r == '/' || r == '\\'
	})
	if len(parts) >= 2 {
		tail := parts[len(parts)-2] + "-" + parts[len(parts)-1]
		if slug := memory.ProjectSlug(tail); slug != "" {
			return slug
		}
	}
	if len(parts) >= 1 {
		if slug := memory.ProjectSlug(parts[len(parts)-1]); slug != "" {
			return slug
		}
	}
	return "workspace"
}

func scanClaudeHomeDir(homeDir string) ([]CandidateNote, []string) {
	claudeDir := filepath.Join(homeDir, ".claude")
	info, err := os.Stat(claudeDir)
	if err != nil || !info.IsDir() {
		return nil, nil
	}
	root, err := os.OpenRoot(claudeDir)
	if err != nil {
		return nil, nil
	}
	defer func() { _ = root.Close() }()

	var notes []CandidateNote
	var sources []string
	if body, ok := readRootFileBounded(root, "CLAUDE.md"); ok {
		notes = append(notes, ParseMarkdownRuleFile("CLAUDE.md", body, memory.PersonalSpace, "scan:~/.claude/CLAUDE.md", false)...)
		sources = append(sources, "~/.claude/CLAUDE.md")
	}
	rulesEntries, _ := os.ReadDir(filepath.Join(claudeDir, "rules"))
	for _, ent := range rulesEntries {
		if ent.IsDir() || !strings.HasSuffix(strings.ToLower(ent.Name()), ".md") {
			continue
		}
		rel := filepath.Join("rules", ent.Name())
		if body, ok := readRootFileBounded(root, rel); ok {
			notes = append(notes, ParseMarkdownRuleFile(rel, body, memory.PersonalSpace, "scan:~/.claude/rules/"+ent.Name(), false)...)
			sources = append(sources, "~/.claude/rules/"+ent.Name())
		}
	}
	projEntries, _ := os.ReadDir(filepath.Join(claudeDir, "projects"))
	for _, pEnt := range projEntries {
		if !pEnt.IsDir() {
			continue
		}
		projSpace := memory.ProjectSpacePrefix + slugFromClaudeProjectDirName(pEnt.Name())
		memDir := filepath.Join(claudeDir, "projects", pEnt.Name(), "memory")
		memEntries, _ := os.ReadDir(memDir)
		for _, mEnt := range memEntries {
			if mEnt.IsDir() || !strings.HasSuffix(strings.ToLower(mEnt.Name()), ".md") {
				continue
			}
			rel := filepath.Join("projects", pEnt.Name(), "memory", mEnt.Name())
			if body, ok := readRootFileBounded(root, rel); ok {
				src := "~/.claude/projects/" + pEnt.Name() + "/memory/" + mEnt.Name()
				notes = append(notes, ParseMarkdownRuleFile(mEnt.Name(), body, projSpace, "scan:"+src, false)...)
				sources = append(sources, src)
			}
		}
	}
	return notes, sources
}

func classifyWorkspaceRuleFile(relSlash, baseName string) (matched, forceLocked bool) {
	lowerBase := strings.ToLower(baseName)
	switch lowerBase {
	case "agents.md", "claude.md":
		return true, false
	case "claude.local.md":
		return true, true
	}
	if strings.HasPrefix(strings.ToLower(relSlash), ".cursor/rules/") &&
		(strings.HasSuffix(lowerBase, ".mdc") || strings.HasSuffix(lowerBase, ".md")) {
		return true, false
	}
	return false, false
}

func scanWorkspaceDir(workspaceDir string, maxDepth int) ([]CandidateNote, []string) {
	absWS, err := filepath.Abs(strings.TrimSpace(workspaceDir))
	if err != nil || absWS == "" {
		return nil, nil
	}
	root, err := os.OpenRoot(absWS)
	if err != nil {
		return nil, nil
	}
	defer func() { _ = root.Close() }()

	projSpace := memory.PersonalSpace
	if slug := memory.ProjectSlug(absWS); slug != "" {
		projSpace = memory.ProjectSpacePrefix + slug
	}

	var notes []CandidateNote
	var sources []string
	_ = filepath.WalkDir(absWS, func(p string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return nil //nolint:nilerr // best-effort directory scan skips unreadable entries
		}
		rel, rErr := filepath.Rel(absWS, p)
		if rErr != nil || strings.HasPrefix(rel, "..") {
			return nil //nolint:nilerr // skip invalid relative paths
		}
		relSlash := filepath.ToSlash(rel)
		depth := 0
		if relSlash != "." {
			depth = strings.Count(relSlash, "/") + 1
		}
		if d.IsDir() {
			if skipScanDirs[d.Name()] || (relSlash != "." && depth > maxDepth) {
				return filepath.SkipDir
			}
			return nil
		}
		if d.Type()&os.ModeSymlink != 0 || depth > maxDepth+1 {
			return nil
		}
		matched, forceLocked := classifyWorkspaceRuleFile(relSlash, d.Name())
		if !matched {
			return nil
		}
		if body, ok := readRootFileBounded(root, rel); ok {
			notes = append(notes, ParseMarkdownRuleFile(relSlash, body, projSpace, "scan:"+relSlash, forceLocked)...)
			sources = append(sources, relSlash)
		}
		return nil
	})
	return notes, sources
}

// ScanLocalAgentConfigs discovers existing local agent memory files (`~/.claude/CLAUDE.md`, `~/.claude/rules/*.md`,
// `~/.claude/projects/*/memory/*.md`, and workspace/monorepo `AGENTS.md`, `CLAUDE.md`, `CLAUDE.local.md`, `.cursor/rules/*.mdc`)
// with zero LLM calls and kernel-enforced `os.OpenRoot` traversal protection.
func ScanLocalAgentConfigs(opts ScanOptions) ([]CandidateNote, []string, error) {
	home := strings.TrimSpace(opts.HomeDir)
	if home == "" {
		home, _ = os.UserHomeDir()
	}
	ws := strings.TrimSpace(opts.WorkspaceDir)
	if ws == "" {
		ws, _ = os.Getwd()
	}
	maxDepth := opts.MaxDepth
	if maxDepth <= 0 {
		maxDepth = 4
	}
	var allNotes []CandidateNote
	var allSources []string
	if home != "" {
		hNotes, hSrc := scanClaudeHomeDir(home)
		allNotes = append(allNotes, hNotes...)
		allSources = append(allSources, hSrc...)
	}
	if ws != "" {
		wNotes, wSrc := scanWorkspaceDir(ws, maxDepth)
		allNotes = append(allNotes, wNotes...)
		allSources = append(allSources, wSrc...)
	}
	return allNotes, allSources, nil
}
