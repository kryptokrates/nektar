package importer

import (
	"context"
	"sort"
	"strings"

	"github.com/kryptokrates/nektar/internal/extract"
	"github.com/kryptokrates/nektar/internal/memory"
	"github.com/kryptokrates/nektar/internal/policy"
)

// Format identifies the auto-detected or explicit source format for `nektar import`.
type Format string

const (
	FormatScan       Format = "scan"
	FormatNektarZIP  Format = "nektar_zip"
	FormatClaudeZIP  Format = "claude_zip"
	FormatChatGPTZIP Format = "chatgpt_zip"
	FormatText       Format = "text"

	// MaxZIPMemberBytes caps decompression of any single ZIP entry to 64 MiB to defeat zip-bomb DoS.
	MaxZIPMemberBytes = 64 << 20
)

// CandidateNote is one normalized, deduplicable Note extracted by the zero-LLM rescue importer.
type CandidateNote struct {
	Space     string `json:"space"`
	Text      string `json:"text"`
	Class     string `json:"class"`
	Level     int    `json:"level"`
	Locked    bool   `json:"locked,omitempty"`
	HasSecret bool   `json:"hasSecret,omitempty"`
	Source    string `json:"source"`
	ScopeTag  string `json:"scopeTag,omitempty"`
	DedupKey  string `json:"dedupKey"`
}

// ImportReport summarizes a dry-run or committed rescue import operation.
type ImportReport struct {
	Format            Format          `json:"format"`
	DryRun            bool            `json:"dryRun,omitempty"`
	TotalCandidates   int             `json:"totalCandidates"`
	ImportedCount     int             `json:"importedCount"`
	SkippedDedupCount int             `json:"skippedDedupCount"`
	LockedCount       int             `json:"lockedCount"`
	BySpace           map[string]int  `json:"bySpace"`
	Sources           []string        `json:"sources,omitempty"`
	Preview           []CandidateNote `json:"preview,omitempty"`
}

// NormalizeCandidate cleans whitespace, applies ScopeTag if set, classifies secrets via policy.Scrub
// (auto-upgrading hard secrets to Locked L80), and stamps CanonicalDedupKey.
func NormalizeCandidate(c CandidateNote) (CandidateNote, bool) {
	txt := strings.TrimSpace(strings.ReplaceAll(c.Text, "\r\n", "\n"))
	if len(txt) < 4 {
		return CandidateNote{}, false
	}
	if len(txt) > 3800 {
		txt = strings.TrimSpace(txt[:3797]) + "..."
	}
	if tag := strings.TrimSpace(c.ScopeTag); tag != "" && !strings.Contains(txt, "["+tag+"]") {
		txt = "[" + tag + "] " + txt
	}
	space := strings.TrimSpace(c.Space)
	if space == "" {
		space = memory.PersonalSpace
	}
	if err := memory.ValidateShardName(space, false); err != nil {
		space = memory.PersonalSpace
	}
	class := strings.TrimSpace(c.Class)
	if class == "" {
		class = "general"
	}
	sr := policy.Scrub(txt)
	hasSecret := c.HasSecret || sr.Verdict == policy.ScrubBlocked || len(sr.BlockedRules) > 0
	locked := c.Locked || hasSecret
	lvl := memory.ResolveUserNoteLevel(c.Level, false, "", locked)

	c.Space = space
	c.Text = txt
	c.Class = class
	c.Level = lvl
	c.Locked = locked
	c.HasSecret = hasSecret
	c.DedupKey = extract.CanonicalDedupKey(space, txt)
	return c, true
}

func loadExistingDedupKeys(ctx context.Context, mem *memory.Service, spaces []string) map[string]bool {
	seen := make(map[string]bool)
	if mem == nil {
		return seen
	}
	owner := policy.Principal{Type: "User", ID: "owner", Level: 100}
	for _, sp := range spaces {
		items, err := mem.Recall(ctx, memory.RecallInput{
			Memory:                   sp,
			Principal:                owner,
			AllowUnanchoredDraft:     true,
			DeterministicLexicalOnly: true,
			Limit:                    5000,
		})
		if err != nil {
			continue
		}
		for _, it := range items {
			seen[extract.CanonicalDedupKey(sp, it.Text)] = true
		}
	}
	return seen
}

// CommitCandidates deduplicates candidates both within the batch and against existing Space notes
// (`0` new commits on repeat runs), optionally committing them grouped by Space when dryRun == false.
func CommitCandidates(ctx context.Context, mem *memory.Service, format Format, rawCandidates []CandidateNote, sources []string, dryRun bool) (*ImportReport, error) {
	rep := &ImportReport{
		Format:  format,
		DryRun:  dryRun,
		BySpace: make(map[string]int),
		Sources: sources,
	}
	batchSeen := make(map[string]bool, len(rawCandidates))
	normalized := make([]CandidateNote, 0, len(rawCandidates))
	spaceSet := make(map[string]bool)
	for _, raw := range rawCandidates {
		c, ok := NormalizeCandidate(raw)
		if !ok {
			continue
		}
		rep.TotalCandidates++
		if batchSeen[c.DedupKey] {
			rep.SkippedDedupCount++
			continue
		}
		batchSeen[c.DedupKey] = true
		normalized = append(normalized, c)
		spaceSet[c.Space] = true
	}

	spaces := make([]string, 0, len(spaceSet))
	for sp := range spaceSet {
		spaces = append(spaces, sp)
	}
	sort.Strings(spaces)
	existingSeen := loadExistingDedupKeys(ctx, mem, spaces)

	bySpace := make(map[string][]CandidateNote, len(spaces))
	for _, c := range normalized {
		if existingSeen[c.DedupKey] {
			rep.SkippedDedupCount++
			continue
		}
		bySpace[c.Space] = append(bySpace[c.Space], c)
	}

	for _, sp := range spaces {
		notes := bySpace[sp]
		for _, n := range notes {
			if !dryRun && mem != nil {
				_, err := mem.Remember(ctx, memory.RememberInput{
					Shard:  n.Space,
					Text:   n.Text,
					Class:  n.Class,
					Level:  n.Level,
					Source: n.Source,
				})
				if err != nil {
					return nil, err
				}
			}
			rep.ImportedCount++
			rep.BySpace[n.Space]++
			if n.Locked {
				rep.LockedCount++
			}
			if len(rep.Preview) < 25 {
				rep.Preview = append(rep.Preview, n)
			}
		}
	}
	return rep, nil
}
