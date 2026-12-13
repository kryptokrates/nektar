package importer

import (
	"regexp"
	"strings"

	"github.com/kryptokrates/nektar/internal/memory"
)

var reBulletPrefix = regexp.MustCompile(`^(?:[-*•]+|\d+[.)])\s+`)

// ParsePlainTextNotes splits clipboard/plain-text lists or paragraphs into atomic CandidateNotes.
func ParsePlainTextNotes(rawText, targetSpace string) []CandidateNote {
	return ParsePlainTextNotesWithSource(rawText, targetSpace, "import:text")
}

// ParsePlainTextNotesWithSource splits plain-text lists or paragraphs with an explicit attribution source.
func ParsePlainTextNotesWithSource(rawText, targetSpace, source string) []CandidateNote {
	space := strings.TrimSpace(targetSpace)
	if space == "" {
		space = memory.PersonalSpace
	}
	norm := strings.ReplaceAll(strings.TrimSpace(rawText), "\r\n", "\n")
	if norm == "" {
		return nil
	}
	lines := strings.Split(norm, "\n")
	var items []string
	var paraBuf []string
	flushPara := func() {
		if len(paraBuf) > 0 {
			joined := strings.TrimSpace(strings.Join(paraBuf, " "))
			if joined != "" {
				items = append(items, joined)
			}
			paraBuf = nil
		}
	}
	for _, rawLine := range lines {
		line := strings.TrimSpace(rawLine)
		if line == "" {
			flushPara()
			continue
		}
		if strings.HasPrefix(line, "#") {
			flushPara()
			continue
		}
		if reBulletPrefix.MatchString(line) {
			flushPara()
			items = append(items, strings.TrimSpace(reBulletPrefix.ReplaceAllString(line, "")))
			continue
		}
		paraBuf = append(paraBuf, line)
	}
	flushPara()

	out := make([]CandidateNote, 0, len(items))
	for _, it := range items {
		locked := reLockMarker.MatchString(it)
		clean := strings.TrimSpace(reLockMarker.ReplaceAllString(it, ""))
		if c, ok := NormalizeCandidate(CandidateNote{
			Space:  space,
			Text:   clean,
			Class:  "preference",
			Locked: locked,
			Source: source,
		}); ok {
			out = append(out, c)
		}
	}
	return out
}
