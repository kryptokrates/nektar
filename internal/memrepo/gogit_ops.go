package memrepo

import (
	"bytes"
	"errors"
	"fmt"
	"sort"
	"strings"

	"github.com/sergi/go-diff/diffmatchpatch"
)

// UnifiedDiffLine represents one line in a Myers unified diff patch.
type UnifiedDiffLine struct {
	Op   string `json:"op"` // " " (context) | "+" (add) | "-" (del)
	Text string `json:"text"`
}

// UnifiedFileDiff represents the Myers line-by-line diff for one file between two commits.
type UnifiedFileDiff struct {
	Status    string            `json:"status"` // added | modified | deleted
	Path      string            `json:"path"`
	Binary    bool              `json:"binary,omitempty"`
	Additions int               `json:"additions"`
	Deletions int               `json:"deletions"`
	Lines     []UnifiedDiffLine `json:"lines,omitempty"`
}

// BlameLine traces a single line of a memory file back to its originating Commit, ModelID, and BSV UTXO.
type BlameLine struct {
	LineNo     int    `json:"lineNo"`
	Text       string `json:"text"`
	CommitHash string `json:"commitHash"`
	AuthorPub  string `json:"authorPub,omitempty"`
	ModelID    string `json:"modelId,omitempty"`
	Timestamp  int64  `json:"timestamp"`
	AnchorTxID string `json:"anchorTxid,omitempty"`
	AnchorN    int64  `json:"anchorN"`
}

// ComputeUnifiedDiff computes Myers unified line diffs between fromNektarHash (may be empty for root commit)
// and toNektarHash directly over the native projection using diffmatchpatch.
func ComputeUnifiedDiff(proj *GoGitProjection, fromNektarHash, toNektarHash string) ([]UnifiedFileDiff, error) {
	if proj == nil {
		return nil, errors.New("memrepo: nil projection")
	}
	if _, ok := proj.Commits[toNektarHash]; !ok {
		return nil, fmt.Errorf("memrepo: target commit %s not in projection", toNektarHash)
	}
	toFiles := proj.CommitFiles[toNektarHash]
	var fromFiles map[string][]byte
	if fromNektarHash != "" {
		fromFiles = proj.CommitFiles[fromNektarHash]
	}

	allPaths := make(map[string]struct{}, len(fromFiles)+len(toFiles))
	for p := range fromFiles {
		allPaths[p] = struct{}{}
	}
	for p := range toFiles {
		allPaths[p] = struct{}{}
	}
	sortedPaths := make([]string, 0, len(allPaths))
	for p := range allPaths {
		sortedPaths = append(sortedPaths, p)
	}
	sort.Strings(sortedPaths)

	out := make([]UnifiedFileDiff, 0, len(sortedPaths))
	for _, p := range sortedPaths {
		a, hasA := fromFiles[p]
		b, hasB := toFiles[p]
		if hasA && hasB && bytes.Equal(a, b) {
			continue
		}
		status := "modified"
		if !hasA && hasB {
			status = "added"
		} else if hasA && !hasB {
			status = "deleted"
		}
		bin := isBinaryBytes(a) || isBinaryBytes(b)
		fd := UnifiedFileDiff{
			Status: status,
			Path:   p,
			Binary: bin,
		}
		if !bin {
			appendLineDiff(&fd, string(a), string(b))
		}
		out = append(out, fd)
	}
	return out, nil
}

func appendLineDiff(fd *UnifiedFileDiff, fromText, toText string) {
	dmp := diffmatchpatch.New()
	c1, c2, lineArray := dmp.DiffLinesToChars(fromText, toText)
	diffs := dmp.DiffMain(c1, c2, false)
	diffs = dmp.DiffCharsToLines(diffs, lineArray)

	for _, d := range diffs {
		if d.Text == "" {
			continue
		}
		op := " "
		switch d.Type {
		case diffmatchpatch.DiffInsert:
			op = "+"
		case diffmatchpatch.DiffDelete:
			op = "-"
		}
		for ln := range strings.SplitSeq(strings.TrimSuffix(d.Text, "\n"), "\n") {
			fd.Lines = append(fd.Lines, UnifiedDiffLine{Op: op, Text: ln})
			switch op {
			case "+":
				fd.Additions++
			case "-":
				fd.Deletions++
			}
		}
	}
}

type blameTrack struct {
	origIdx int
	lineIdx int
}

// ComputeCommitBlame traces every line of relPath at nektarCommitHash back through the commit DAG
// to its originating Commit, AuthorPub, ModelID, and BSV NektarAnchor UTXO.
func ComputeCommitBlame(proj *GoGitProjection, nektarCommitHash, relPath string) ([]BlameLine, error) {
	if proj == nil {
		return nil, errors.New("memrepo: nil projection")
	}
	normPath, err := NormalizePath(relPath)
	if err != nil {
		return nil, err
	}
	if _, ok := proj.Commits[nektarCommitHash]; !ok {
		return nil, fmt.Errorf("memrepo: commit %s not found in projection", nektarCommitHash)
	}
	targetBytes, ok := proj.CommitFiles[nektarCommitHash][normPath]
	if !ok {
		return nil, fmt.Errorf("memrepo: file %s not found at commit %s", normPath, nektarCommitHash)
	}

	targetLines := splitBlameLines(string(targetBytes))
	if len(targetLines) == 0 {
		return nil, nil
	}

	// Collect reachable commits from nektarCommitHash in reverse topological order (children before parents)
	// so every commit is visited at most once, cleanly supporting linear and multi-parent merge DAGs.
	reachable := collectReachableCommits(proj.Commits, nektarCommitHash)
	ordered := topoSortCommits(reachable)

	owners := make([]CommitObject, len(targetLines))
	pending := make(map[string][]blameTrack, len(ordered))
	initTrack := make([]blameTrack, len(targetLines))
	for i := range targetLines {
		initTrack[i] = blameTrack{origIdx: i, lineIdx: i}
	}
	pending[nektarCommitHash] = initTrack

	linesCache := map[string][]string{nektarCommitHash: targetLines}
	getLines := func(hash string) ([]string, bool) {
		if ls, cached := linesCache[hash]; cached {
			return ls, true
		}
		raw, exists := proj.CommitFiles[hash][normPath]
		if !exists || isBinaryBytes(raw) {
			return nil, false
		}
		ls := splitBlameLines(string(raw))
		linesCache[hash] = ls
		return ls, true
	}

	for i := len(ordered) - 1; i >= 0; i-- {
		c := ordered[i]
		tracked := pending[c.CommitHash]
		if len(tracked) == 0 {
			continue
		}
		cLines, ok := getLines(c.CommitHash)
		if !ok {
			for _, tr := range tracked {
				owners[tr.origIdx] = c
			}
			continue
		}
		remaining := tracked
		for _, pRef := range c.Parents {
			if len(remaining) == 0 {
				break
			}
			if _, exists := proj.Commits[pRef.CommitHash]; !exists {
				continue
			}
			pLines, hasP := getLines(pRef.CommitHash)
			if !hasP {
				continue
			}
			lineMap := mapEqualLines(pLines, cLines)
			var still []blameTrack
			for _, tr := range remaining {
				if pIdx, matched := lineMap[tr.lineIdx]; matched {
					pending[pRef.CommitHash] = append(pending[pRef.CommitHash], blameTrack{
						origIdx: tr.origIdx,
						lineIdx: pIdx,
					})
				} else {
					still = append(still, tr)
				}
			}
			remaining = still
		}
		for _, tr := range remaining {
			owners[tr.origIdx] = c
		}
	}

	out := make([]BlameLine, len(targetLines))
	for i, text := range targetLines {
		oc := owners[i]
		if oc.CommitHash == "" {
			oc = proj.Commits[nektarCommitHash]
		}
		out[i] = BlameLine{
			LineNo:     i + 1,
			Text:       text,
			CommitHash: oc.CommitHash,
			AuthorPub:  oc.AuthorPub,
			ModelID:    oc.ModelID,
			Timestamp:  oc.Timestamp,
			AnchorTxID: oc.AnchorTxID,
			AnchorN:    oc.AnchorN,
		}
	}
	return out, nil
}

func collectReachableCommits(commits map[string]CommitObject, tip string) []CommitObject {
	seen := make(map[string]bool)
	stack := []string{tip}
	var out []CommitObject
	for len(stack) > 0 {
		h := stack[len(stack)-1]
		stack = stack[:len(stack)-1]
		if seen[h] {
			continue
		}
		c, ok := commits[h]
		if !ok {
			continue
		}
		seen[h] = true
		out = append(out, c)
		for _, p := range c.Parents {
			if p.CommitHash != "" && !seen[p.CommitHash] {
				stack = append(stack, p.CommitHash)
			}
		}
	}
	return out
}

func splitBlameLines(s string) []string {
	if s == "" {
		return nil
	}
	return strings.Split(strings.TrimSuffix(s, "\n"), "\n")
}

// mapEqualLines maps each child line index that is unchanged from parent to its parent line index.
func mapEqualLines(parentLines, childLines []string) map[int]int {
	if len(parentLines) == 0 || len(childLines) == 0 {
		return nil
	}
	dmp := diffmatchpatch.New()
	pText := strings.Join(parentLines, "\n") + "\n"
	cText := strings.Join(childLines, "\n") + "\n"
	c1, c2, lineArray := dmp.DiffLinesToChars(pText, cText)
	diffs := dmp.DiffMain(c1, c2, false)
	diffs = dmp.DiffCharsToLines(diffs, lineArray)

	out := make(map[int]int, len(childLines))
	pIdx, cIdx := 0, 0
	for _, d := range diffs {
		n := len(splitLinesPreserve(d.Text))
		switch d.Type {
		case diffmatchpatch.DiffEqual:
			for range n {
				out[cIdx] = pIdx
				pIdx++
				cIdx++
			}
		case diffmatchpatch.DiffDelete:
			pIdx += n
		case diffmatchpatch.DiffInsert:
			cIdx += n
		}
	}
	return out
}
