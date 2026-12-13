package importer

import (
	"path/filepath"
	"regexp"
	"strings"

	"github.com/yuin/goldmark"
	"github.com/yuin/goldmark/ast"
	"github.com/yuin/goldmark/text"
	"gopkg.in/yaml.v3"
)

var (
	reLockMarker      = regexp.MustCompile(`(?i)(?:\[\!(?:LOCK|ONLY[-_]ME)\]|<!--\s*nektar:(?:lock|only[-_]me)\s*-->)`)
	reLockedStubBlock = regexp.MustCompile(`(?i)^\s*>\s*\[\!LOCKED\]`)
)

type mdcFrontmatter struct {
	Description string `yaml:"description"`
	Globs       any    `yaml:"globs"`
	AlwaysApply bool   `yaml:"alwaysApply"`
}

func stripYAMLFrontmatter(raw string) (mdcFrontmatter, string) {
	var fm mdcFrontmatter
	trimmed := strings.TrimPrefix(raw, "\uFEFF")
	if !strings.HasPrefix(trimmed, "---\n") {
		return fm, trimmed
	}
	rest := trimmed[4:]
	endIdx := strings.Index(rest, "\n---\n")
	if endIdx < 0 {
		return fm, trimmed
	}
	_ = yaml.Unmarshal([]byte(rest[:endIdx]), &fm)
	return fm, strings.TrimSpace(rest[endIdx+5:])
}

func collectHeadingOffsets(body string) []int {
	src := []byte(body)
	reader := text.NewReader(src)
	doc := goldmark.New().Parser().Parse(reader)
	var offsets []int
	for n := doc.FirstChild(); n != nil; n = n.NextSibling() {
		h, ok := n.(*ast.Heading)
		if !ok || h.Level > 3 {
			continue
		}
		if h.Lines() != nil && h.Lines().Len() > 0 {
			offsets = append(offsets, h.Lines().At(0).Start)
		}
	}
	return offsets
}

func deriveScopeTag(relPath string) string {
	slash := filepath.ToSlash(strings.TrimSpace(relPath))
	dir := filepath.ToSlash(filepath.Dir(slash))
	if dir == "." || dir == "" || dir == "/" || strings.HasPrefix(dir, ".cursor") || strings.HasPrefix(dir, ".claude") {
		return ""
	}
	return "scope:" + dir
}

func splitMarkdownSectionsByOffsets(body string, offsets []int) []string {
	if len(offsets) == 0 {
		return []string{body}
	}
	var sections []string
	if offsets[0] > 0 {
		if pre := strings.TrimSpace(body[:offsets[0]]); pre != "" {
			sections = append(sections, pre)
		}
	}
	for i, start := range offsets {
		end := len(body)
		if i+1 < len(offsets) {
			end = offsets[i+1]
		}
		if sec := strings.TrimSpace(body[start:end]); sec != "" {
			sections = append(sections, sec)
		}
	}
	return sections
}

// ParseMarkdownRuleFile splits an `AGENTS.md`, `CLAUDE.md`, `CLAUDE.local.md`, `MEMORY.md`, or `.cursor/rules/*.mdc`
// file into self-contained CommonMark heading sections, upgrading `[!LOCK]` / `[!ONLY-ME]` sections and
// `CLAUDE.local.md` files to Locked L80 and attaching `scope:<subdir>` tags for nested monorepo directories.
func ParseMarkdownRuleFile(relPath, rawContent, targetSpace, sourceLabel string, forceLocked bool) []CandidateNote {
	norm := strings.ReplaceAll(rawContent, "\r\n", "\n")
	fm, body := stripYAMLFrontmatter(norm)
	body = strings.TrimSpace(body)
	if body == "" {
		return nil
	}
	scopeTag := deriveScopeTag(relPath)
	if fm.Description != "" && scopeTag == "" {
		if gStr, ok := fm.Globs.(string); ok && strings.TrimSpace(gStr) != "" {
			scopeTag = "globs:" + strings.TrimSpace(gStr)
		}
	}

	sections := splitMarkdownSectionsByOffsets(body, collectHeadingOffsets(body))

	out := make([]CandidateNote, 0, len(sections))
	for _, sec := range sections {
		if reLockedStubBlock.MatchString(sec) {
			continue
		}
		secLocked := forceLocked || reLockMarker.MatchString(sec)
		cleanSec := strings.TrimSpace(reLockMarker.ReplaceAllString(sec, ""))
		if len(cleanSec) < 8 {
			continue
		}
		c, ok := NormalizeCandidate(CandidateNote{
			Space:    targetSpace,
			Text:     cleanSec,
			Class:    "rule",
			Locked:   secLocked,
			Source:   sourceLabel,
			ScopeTag: scopeTag,
		})
		if ok {
			out = append(out, c)
		}
	}
	return out
}
