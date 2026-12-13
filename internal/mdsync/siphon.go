package mdsync

import (
	"bytes"
	"fmt"
	"regexp"
	"strconv"
	"strings"

	"github.com/yuin/goldmark"
	meta "github.com/yuin/goldmark-meta"
	"github.com/yuin/goldmark/ast"
	"github.com/yuin/goldmark/parser"
	"github.com/yuin/goldmark/text"
)

var (
	// `> [!LOCK]` is the user-facing marker ("lock this"); `> [!ONLY-ME]` / `[!ONLY_ME]` remain permanent
	// aliases. The siphoned on-disk stub is `> [!LOCKED]` ("this is locked"), which never matches here.
	reOnlyMeAlertHeader = regexp.MustCompile(`(?i)^\[\!(?:ONLY[-_]ME|LOCK)\]\s*`)
	reLockedAlertHeader = regexp.MustCompile(`(?i)^\[\!LOCKED\]\s*`)
	reLockedRefToken    = regexp.MustCompile("`([a-zA-Z0-9._/-]+)#([0-9]+)`")
	reLockedEHToken     = regexp.MustCompile("`eh:([0-9a-fA-F]{8,64})`")
	reSlugNonAlnum      = regexp.MustCompile(`[^a-z0-9]+`)
	reHTMLOnlyMeOpen    = regexp.MustCompile(`(?i)<!--\s*nektar:(?:only[-_]me|lock)\s*-->`)
	reHTMLOnlyMeClose   = regexp.MustCompile(`(?i)<!--\s*/nektar:(?:only[-_]me|lock)\s*-->`)
)

// OnlyMeBlock represents one sensitive `[!ONLY-ME]` (or `<!-- nektar:only-me -->`) block located via CommonMark AST.
type OnlyMeBlock struct {
	StartByte   int
	EndByte     int
	SectionSlug string
	SectionPath string
	Plaintext   string
}

// LockedStub represents an already-siphoned `[!LOCKED]` stub present in a `.md` file on disk.
type LockedStub struct {
	StartByte   int
	EndByte     int
	SectionSlug string
	Memory      string
	Seq         int64
	EHPrefix    string
}

// ParsedSection represents one CommonMark heading-addressed section of a `.md` planning file.
type ParsedSection struct {
	Slug       string
	Path       string // `<relPath>#<slug>`
	Heading    string
	Level      int
	StartByte  int
	EndByte    int
	PublicText string // section text with `[!ONLY-ME]` blocks replaced/omitted
	Normalized string // whitespace-normalized public text for SHA-256 no-op detection
	SHA256Hex  string
}

// ParsedPlan holds the full AST decomposition of a Markdown planning file.
type ParsedPlan struct {
	RelPath         string
	WholeFileOnlyMe bool
	FrontmatterEnd  int
	Sections        []ParsedSection
	OnlyMeBlocks    []OnlyMeBlock
	LockedStubs     []LockedStub
}

type rawHeadingSpan struct {
	level     int
	title     string
	slug      string
	lineStart int
}

type byteSpan struct {
	start int
	end   int
}

var utf8BOM = []byte{0xEF, 0xBB, 0xBF}

func normalizeMarkdownBytes(src []byte) []byte {
	return bytes.ReplaceAll(bytes.TrimPrefix(src, utf8BOM), []byte("\r\n"), []byte("\n"))
}

// ParseMarkdownPlan parses raw `.md` bytes using yuin/goldmark + goldmark-meta into deterministic
// heading-addressed sections, `[!ONLY-ME]` blocks, and existing `[!LOCKED]` stubs.
func ParseMarkdownPlan(relPath string, src []byte) ParsedPlan {
	normSrc := normalizeMarkdownBytes(src)
	cleanRel := strings.TrimPrefix(strings.ReplaceAll(strings.TrimSpace(relPath), "\\", "/"), "/")
	if cleanRel == "" {
		cleanRel = "PLAN.md"
	}

	md := goldmark.New(goldmark.WithExtensions(meta.Meta))
	pc := parser.NewContext()
	doc := md.Parser().Parse(text.NewReader(normSrc), parser.WithContext(pc))
	metaMap := meta.Get(pc)

	wholeOnlyMe := isOnlyMeFrontmatter(metaMap)
	fmEnd := detectFrontmatterEndByte(normSrc)

	headings, codeSpans, blockquotes := walkPlanAST(normSrc, doc)
	assignUniqueSlugs(headings)

	plan := ParsedPlan{
		RelPath:         cleanRel,
		WholeFileOnlyMe: wholeOnlyMe,
		FrontmatterEnd:  fmEnd,
	}

	if wholeOnlyMe {
		body := strings.TrimSpace(string(normSrc[fmEnd:]))
		if body != "" && !looksLikeWholeFileLockedStub(body) {
			plan.OnlyMeBlocks = append(plan.OnlyMeBlocks, OnlyMeBlock{
				StartByte:   fmEnd,
				EndByte:     len(normSrc),
				SectionSlug: "document",
				SectionPath: cleanRel + "#document",
				Plaintext:   body,
			})
		}
		extractLockedStubsFromBlockquotes(normSrc, blockquotes, headings, &plan)
		return plan
	}

	extractAlertBlocksFromBlockquotes(normSrc, blockquotes, headings, cleanRel, &plan)
	extractHTMLCommentOnlyMeBlocks(normSrc, codeSpans, headings, cleanRel, &plan)
	sortOnlyMeBlocks(plan.OnlyMeBlocks)
	plan.Sections = buildParsedSections(normSrc, cleanRel, fmEnd, headings, plan.OnlyMeBlocks)
	return plan
}

func isOnlyMeFrontmatter(m map[string]any) bool {
	if len(m) == 0 {
		return false
	}
	for _, k := range []string{"scope", "visibility", "access", "clearance"} {
		if v, ok := m[k]; ok {
			s := strings.ToLower(strings.TrimSpace(fmt.Sprint(v)))
			if s == "only-me" || s == "only_me" || s == "onlyme" || s == "vault" || s == "80" || s == "locked" || s == "lock" {
				return true
			}
		}
	}
	for _, k := range []string{"only_me", "only-me", "onlyMe", "locked"} {
		if v, ok := m[k]; ok && strings.EqualFold(strings.TrimSpace(fmt.Sprint(v)), "true") {
			return true
		}
	}
	return false
}

func detectFrontmatterEndByte(src []byte) int {
	if !bytes.HasPrefix(src, []byte("---\n")) {
		return 0
	}
	rest := src[4:]
	if idx := bytes.Index(rest, []byte("\n---\n")); idx >= 0 {
		return 4 + idx + 5
	}
	if idx := bytes.Index(rest, []byte("\n...\n")); idx >= 0 {
		return 4 + idx + 5
	}
	return 0
}

func walkPlanAST(src []byte, doc ast.Node) ([]rawHeadingSpan, []byteSpan, []byteSpan) {
	var headings []rawHeadingSpan
	var codeSpans []byteSpan
	var quotes []byteSpan

	_ = ast.Walk(doc, func(n ast.Node, entering bool) (ast.WalkStatus, error) {
		if !entering {
			return ast.WalkContinue, nil
		}
		switch node := n.(type) {
		case *ast.FencedCodeBlock, *ast.CodeBlock:
			if st, en, ok := collectBlockLineSpan(src, n); ok {
				codeSpans = append(codeSpans, byteSpan{start: st, end: en})
			}
			return ast.WalkSkipChildren, nil
		case *ast.Heading:
			if st, _, ok := collectBlockLineSpan(src, node); ok {
				title := strings.TrimSpace(extractInlineNodeText(src, node))
				headings = append(headings, rawHeadingSpan{
					level:     node.Level,
					title:     title,
					slug:      SlugifyHeading(title),
					lineStart: st,
				})
			}
		case *ast.Blockquote:
			// Only inspect top-level blockquotes for [!ONLY-ME] / [!LOCKED] alerts.
			if n.Parent() != nil && n.Parent().Kind() == ast.KindBlockquote {
				return ast.WalkContinue, nil
			}
			if st, en, ok := collectBlockLineSpan(src, node); ok {
				quotes = append(quotes, byteSpan{start: st, end: en})
			}
		}
		return ast.WalkContinue, nil
	})
	return headings, codeSpans, quotes
}

func extractInlineNodeText(src []byte, n ast.Node) string {
	var buf bytes.Buffer
	for c := n.FirstChild(); c != nil; c = c.NextSibling() {
		if t, ok := c.(*ast.Text); ok {
			buf.Write(t.Segment.Value(src))
			if t.SoftLineBreak() || t.HardLineBreak() {
				buf.WriteByte(' ')
			}
		} else {
			buf.WriteString(extractInlineNodeText(src, c))
		}
	}
	return buf.String()
}

func collectBlockLineSpan(src []byte, root ast.Node) (int, int, bool) {
	minByte := len(src)
	maxByte := -1
	_ = ast.Walk(root, func(n ast.Node, entering bool) (ast.WalkStatus, error) {
		if !entering || n.Type() == ast.TypeInline {
			return ast.WalkContinue, nil
		}
		lines := n.Lines()
		for i := 0; i < lines.Len(); i++ {
			seg := lines.At(i)
			if seg.Start < minByte {
				minByte = seg.Start
			}
			if seg.Stop > maxByte {
				maxByte = seg.Stop
			}
		}
		return ast.WalkContinue, nil
	})
	if maxByte < 0 || minByte > maxByte {
		return 0, 0, false
	}
	lineStart := lineStartOffset(src, minByte)
	lineEnd := lineEndOffset(src, maxByte)
	return lineStart, lineEnd, true
}

func lineStartOffset(src []byte, pos int) int {
	if pos <= 0 {
		return 0
	}
	if pos > len(src) {
		pos = len(src)
	}
	idx := bytes.LastIndexByte(src[:pos], '\n')
	if idx < 0 {
		return 0
	}
	return idx + 1
}

func lineEndOffset(src []byte, pos int) int {
	if pos >= len(src) {
		return len(src)
	}
	if pos > 0 && src[pos-1] == '\n' {
		return pos
	}
	idx := bytes.IndexByte(src[pos:], '\n')
	if idx < 0 {
		return len(src)
	}
	return pos + idx + 1
}

// SlugifyHeading produces a deterministic URL-safe section anchor slug (`Pricing & Strategy` -> `pricing-strategy`).
func SlugifyHeading(title string) string {
	s := strings.ToLower(strings.TrimSpace(title))
	s = reSlugNonAlnum.ReplaceAllString(s, "-")
	s = strings.Trim(s, "-")
	if s == "" {
		return "section"
	}
	return s
}

func assignUniqueSlugs(headings []rawHeadingSpan) {
	seen := make(map[string]int, len(headings))
	for i := range headings {
		base := headings[i].slug
		seen[base]++
		if seen[base] > 1 {
			headings[i].slug = fmt.Sprintf("%s-%d", base, seen[base])
		}
	}
}

func enclosingSectionSlug(headings []rawHeadingSpan, byteOffset int) string {
	slug := "intro"
	for _, h := range headings {
		if h.lineStart > byteOffset {
			break
		}
		slug = h.slug
	}
	return slug
}

func stripBlockquotePrefixes(raw string) string {
	lines := strings.Split(strings.TrimRight(raw, "\n"), "\n")
	out := make([]string, 0, len(lines))
	for _, ln := range lines {
		t := strings.TrimSpace(ln)
		t = strings.TrimPrefix(t, ">")
		t = strings.TrimPrefix(t, " ")
		out = append(out, t)
	}
	return strings.TrimSpace(strings.Join(out, "\n"))
}

func extractAlertBlocksFromBlockquotes(src []byte, quotes []byteSpan, headings []rawHeadingSpan, relPath string, plan *ParsedPlan) {
	for _, q := range quotes {
		inner := stripBlockquotePrefixes(string(src[q.start:q.end]))
		slug := enclosingSectionSlug(headings, q.start)
		if reOnlyMeAlertHeader.MatchString(inner) {
			var body string
			if loc := reOnlyMeAlertHeader.FindStringIndex(inner); len(loc) == 2 {
				body = strings.TrimSpace(inner[loc[1]:])
			}
			if body != "" {
				plan.OnlyMeBlocks = append(plan.OnlyMeBlocks, OnlyMeBlock{
					StartByte:   q.start,
					EndByte:     q.end,
					SectionSlug: slug,
					SectionPath: relPath + "#" + slug,
					Plaintext:   body,
				})
			}
			continue
		}
		if stub, ok := parseLockedBlockquote(inner, q, slug); ok {
			plan.LockedStubs = append(plan.LockedStubs, stub)
		}
	}
}

func extractLockedStubsFromBlockquotes(src []byte, quotes []byteSpan, headings []rawHeadingSpan, plan *ParsedPlan) {
	for _, q := range quotes {
		inner := stripBlockquotePrefixes(string(src[q.start:q.end]))
		slug := enclosingSectionSlug(headings, q.start)
		if stub, ok := parseLockedBlockquote(inner, q, slug); ok {
			plan.LockedStubs = append(plan.LockedStubs, stub)
		}
	}
}

func parseLockedBlockquote(inner string, q byteSpan, slug string) (LockedStub, bool) {
	if !reLockedAlertHeader.MatchString(inner) {
		return LockedStub{}, false
	}
	m := reLockedRefToken.FindStringSubmatch(inner)
	if len(m) != 3 {
		return LockedStub{}, false
	}
	seq, err := strconv.ParseInt(m[2], 10, 64)
	if err != nil || seq <= 0 {
		return LockedStub{}, false
	}
	eh := ""
	if em := reLockedEHToken.FindStringSubmatch(inner); len(em) == 2 {
		eh = strings.ToLower(em[1])
	}
	return LockedStub{
		StartByte:   q.start,
		EndByte:     q.end,
		SectionSlug: slug,
		Memory:      m[1],
		Seq:         seq,
		EHPrefix:    eh,
	}, true
}

func looksLikeWholeFileLockedStub(body string) bool {
	inner := stripBlockquotePrefixes(body)
	return reLockedAlertHeader.MatchString(inner) && reLockedRefToken.MatchString(inner)
}
