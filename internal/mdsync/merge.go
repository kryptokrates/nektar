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

// mergeThreeWayText performs a line-level 3-way merge of base -> (localDisk, remoteMem).
// If localDisk and remoteMem modified disjoint lines, it returns merged text with conflict=false.
// If both modified overlapping lines incompatibly, it preserves localDisk on disk and returns conflict=true
// so the engine links a RefinementContradicts DAG edge instead of silently losing either edit.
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

	dmp := diffmatchpatch.New()
	aChars, bChars, lineArray := dmp.DiffLinesToChars(base+"\n", remoteMem+"\n")
	diffs := dmp.DiffMain(aChars, bChars, false)
	diffs = dmp.DiffCharsToLines(diffs, lineArray)
	patches := dmp.PatchMake(base+"\n", diffs)

	patched, applied := dmp.PatchApply(patches, localDisk+"\n")
	for _, ok := range applied {
		if !ok {
			return localDisk, true
		}
	}
	return strings.TrimSpace(patched), false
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
	frags, err := e.mem.DB().ListFragments(e.repo)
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

func parseProvSafe(raw []byte) (*core.Provenance, error) {
	return core.ParseProvenance(raw)
}
