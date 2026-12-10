package mdsync

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"strings"

	"github.com/sergi/go-diff/diffmatchpatch"

	"github.com/kryptokrates/nektar/internal/core"
	"github.com/kryptokrates/nektar/internal/store"
)

type sectionSyncState struct {
	Seq        int64  `json:"seq"`
	SHA256Hex  string `json:"sha256"`
	PublicText string `json:"publicText"`
}

type fileSyncState struct {
	RelPath  string                      `json:"relPath"`
	DiskSHA  string                      `json:"diskSha"`
	Sections map[string]sectionSyncState `json:"sections"`
}

type sectionConflict struct {
	slug      string
	remoteSeq int64
}

type lineHunk struct {
	baseStart int
	baseEnd   int
	repl      []string
}

func splitLinesNormalized(s string) []string {
	s = strings.TrimRight(strings.ReplaceAll(s, "\r\n", "\n"), "\n")
	if s == "" {
		return nil
	}
	return strings.Split(s, "\n")
}

func computeLineHunks(baseText, targetText string) []lineHunk {
	dmp := diffmatchpatch.New()
	aChars, bChars, lineArray := dmp.DiffLinesToChars(baseText+"\n", targetText+"\n")
	diffs := dmp.DiffMain(aChars, bChars, false)
	diffs = dmp.DiffCharsToLines(diffs, lineArray)

	var hunks []lineHunk
	basePos := 0
	var cur *lineHunk
	flush := func() {
		if cur != nil {
			hunks = append(hunks, *cur)
			cur = nil
		}
	}
	for _, d := range diffs {
		lines := splitLinesNormalized(d.Text)
		switch d.Type {
		case diffmatchpatch.DiffEqual:
			flush()
			basePos += len(lines)
		case diffmatchpatch.DiffDelete:
			if cur == nil {
				cur = &lineHunk{baseStart: basePos, baseEnd: basePos}
			}
			cur.baseEnd += len(lines)
			basePos += len(lines)
		case diffmatchpatch.DiffInsert:
			if cur == nil {
				cur = &lineHunk{baseStart: basePos, baseEnd: basePos}
			}
			cur.repl = append(cur.repl, lines...)
		}
	}
	flush()
	return hunks
}

func hunksOverlap(a, b lineHunk) bool {
	if a.baseStart == a.baseEnd && b.baseStart == b.baseEnd {
		return a.baseStart == b.baseStart
	}
	if a.baseStart == a.baseEnd {
		return a.baseStart >= b.baseStart && a.baseStart <= b.baseEnd
	}
	if b.baseStart == b.baseEnd {
		return b.baseStart >= a.baseStart && b.baseStart <= a.baseEnd
	}
	return a.baseStart < b.baseEnd && b.baseStart < a.baseEnd
}

func equalStringSlice(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

// mergeThreeWayText performs a strict line-anchored diff3 merge of base -> (localDisk, remoteMem).
// Disjoint line edits merge cleanly with conflict=false. Overlapping incompatible edits to the
// same base line(s) NEVER fuzzy-clobber either agent: localDisk is preserved on disk and conflict=true
// is returned so the engine commits a RefinementContradicts DAG edge instead of silently losing work.
func mergeThreeWayText(base, localDisk, remoteMem string) (merged string, conflict bool) {
	if localDisk == remoteMem {
		return localDisk, false
	}
	if localDisk == base {
		return remoteMem, false
	}
	if remoteMem == base {
		return localDisk, false
	}

	baseLines := splitLinesNormalized(base)
	localHunks := computeLineHunks(base, localDisk)
	remoteHunks := computeLineHunks(base, remoteMem)

	var out []string
	baseIdx := 0
	li, ri := 0, 0

	for li < len(localHunks) || ri < len(remoteHunks) {
		if li < len(localHunks) && ri < len(remoteHunks) && hunksOverlap(localHunks[li], remoteHunks[ri]) {
			lh, rh := localHunks[li], remoteHunks[ri]
			if lh.baseStart == rh.baseStart && lh.baseEnd == rh.baseEnd && equalStringSlice(lh.repl, rh.repl) {
				out = append(out, baseLines[baseIdx:lh.baseStart]...)
				out = append(out, lh.repl...)
				baseIdx = lh.baseEnd
				li++
				ri++
				continue
			}
			return localDisk, true
		}
		var next lineHunk
		if ri >= len(remoteHunks) || (li < len(localHunks) && localHunks[li].baseStart <= remoteHunks[ri].baseStart) {
			next = localHunks[li]
			li++
		} else {
			next = remoteHunks[ri]
			ri++
		}
		if next.baseStart < baseIdx {
			return localDisk, true
		}
		out = append(out, baseLines[baseIdx:next.baseStart]...)
		out = append(out, next.repl...)
		baseIdx = next.baseEnd
	}
	if baseIdx < len(baseLines) {
		out = append(out, baseLines[baseIdx:]...)
	}
	return strings.TrimSpace(strings.Join(out, "\n")), false
}

// reconcileRemoteMemoryEdits checks whether another agent committed newer fragments to `repo` via MCP
// for any section of `plan.RelPath` since our last disk sync, and 3-way merges them with current disk edits.
func (e *Engine) reconcileRemoteMemoryEdits(
	src []byte,
	plan ParsedPlan,
	state *fileSyncState,
) (mergedSrc []byte, changedDisk bool, conflicts map[string]sectionConflict) {
	normSrc := bytes.ReplaceAll(src, []byte("\r\n"), []byte("\n"))
	if e.mem == nil || e.mem.DB() == nil || state == nil || len(state.Sections) == 0 || len(plan.Sections) == 0 {
		return normSrc, false, nil
	}
	var minPrevSeq int64
	for _, sec := range state.Sections {
		if sec.Seq > 0 && (minPrevSeq == 0 || sec.Seq < minPrevSeq) {
			minPrevSeq = sec.Seq
		}
	}
	frags, err := e.mem.DB().ListFragmentsByPathPrefixSince(e.repo, plan.RelPath+"#", minPrevSeq)
	if err != nil || len(frags) == 0 {
		return normSrc, false, nil
	}
	latestByPath := latestActiveFragmentByPath(frags, plan.RelPath+"#")
	if len(latestByPath) == 0 {
		return normSrc, false, nil
	}

	var reps []StubReplacement
	conflicts = make(map[string]sectionConflict)

	for _, sec := range plan.Sections {
		prev, hasPrev := state.Sections[sec.Slug]
		remoteFrag, hasRemote := latestByPath[sec.Path]
		if !hasPrev || !hasRemote || remoteFrag.Seq <= prev.Seq {
			continue
		}
		remotePlain, ok := e.openSectionFragmentText(remoteFrag)
		if !ok {
			continue
		}
		remoteNorm := normalizeMarkdownForHash(remotePlain)
		if remoteNorm == "" || remoteNorm == sec.Normalized {
			continue
		}
		mergedText, isConflict := mergeThreeWayText(strings.TrimSpace(prev.PublicText), sec.PublicText, strings.TrimSpace(remotePlain))
		if isConflict {
			conflicts[sec.Slug] = sectionConflict{slug: sec.Slug, remoteSeq: remoteFrag.Seq}
			continue
		}
		// Only rewrite sections that have no unsealed [!ONLY-ME] spans inside [StartByte, EndByte) to avoid clobbering raw blocks before siphoning.
		if sectionHasRawOnlyMe(sec, plan.OnlyMeBlocks) {
			continue
		}
		reps = append(reps, StubReplacement{
			StartByte:   sec.StartByte,
			EndByte:     sec.EndByte,
			Replacement: mergedText + "\n\n",
		})
		sum := sha256.Sum256([]byte(normalizeMarkdownForHash(mergedText)))
		if sec.Normalized == normalizeMarkdownForHash(prev.PublicText) {
			// Pure remote fast-forward: update state to remoteFrag.Seq so we don't re-commit a duplicate fragment!
			state.Sections[sec.Slug] = sectionSyncState{
				Seq:        remoteFrag.Seq,
				SHA256Hex:  hex.EncodeToString(sum[:]),
				PublicText: mergedText,
			}
		}
	}
	if len(reps) == 0 {
		return normSrc, false, conflicts
	}
	return ApplyStubReplacements(normSrc, reps), true, conflicts
}

func latestActiveFragmentByPath(frags []store.FragmentRecord, prefix string) map[string]store.FragmentRecord {
	superseded := make(map[int64]bool)
	for _, f := range frags {
		if f.Forgotten {
			continue
		}
		if prov, err := parseProvSafe(f.Provenance); err == nil {
			for _, r := range prov.Refines {
				if r.TargetSeq > 0 && (r.TargetShard == "" || r.TargetShard == f.Shard) {
					superseded[r.TargetSeq] = true
				}
			}
		}
	}
	out := make(map[string]store.FragmentRecord)
	for _, f := range frags {
		if f.Forgotten || superseded[f.Seq] || !strings.HasPrefix(f.Path, prefix) || strings.Contains(f.Path, ".__only_me_") {
			continue
		}
		if cur, exists := out[f.Path]; !exists || f.Seq > cur.Seq {
			out[f.Path] = f
		}
	}
	return out
}

func sectionHasRawOnlyMe(sec ParsedSection, blocks []OnlyMeBlock) bool {
	for _, b := range blocks {
		if b.StartByte < sec.EndByte && b.EndByte > sec.StartByte {
			return true
		}
	}
	return false
}

func (e *Engine) openSectionFragmentText(f store.FragmentRecord) (string, bool) {
	if len(f.Data) > 0 && f.LatticeEpoch == 0 {
		return string(f.Data), true
	}
	return e.mem.OpenLocalFragmentPreview(e.baseCtx, f)
}

func parseProvSafe(raw []byte) (core.Provenance, error) {
	return core.ParseProvenance(raw)
}
