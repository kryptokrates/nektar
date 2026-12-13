package hooks

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"unicode/utf8"

	"github.com/sergi/go-diff/diffmatchpatch"
)

const (
	maxHookFileReadBytes = 256 << 10 // 256 KiB cap for hook file diff reads
	maxDiffPayloadBytes  = 64 << 10  // 64 KiB cap per unified diff payload
)

// ReadWorkspaceFileSafe reads targetPath strictly inside repoDir using Go's kernel-enforced os.OpenRoot,
// rejecting `..` traversal and symlinks pointing outside repoDir.
func ReadWorkspaceFileSafe(repoDir, targetPath string, maxBytes int64) (relSlash string, data []byte, err error) {
	repoDir = strings.TrimSpace(repoDir)
	targetPath = strings.TrimSpace(targetPath)
	if repoDir == "" || targetPath == "" {
		return "", nil, errors.New("hooks: repoDir and targetPath required")
	}
	if maxBytes <= 0 {
		maxBytes = maxHookFileReadBytes
	}
	absRepo, err := filepath.Abs(repoDir)
	if err != nil {
		return "", nil, err
	}
	var rel string
	if filepath.IsAbs(targetPath) {
		absTarget, aErr := filepath.Abs(targetPath)
		if aErr != nil {
			return "", nil, aErr
		}
		rel, err = filepath.Rel(absRepo, absTarget)
		if err != nil {
			return "", nil, err
		}
	} else {
		rel = filepath.Clean(targetPath)
	}
	if rel == "." || rel == "" || strings.HasPrefix(rel, "..") {
		return "", nil, errors.New("hooks: path escapes workspace root")
	}

	root, err := os.OpenRoot(absRepo)
	if err != nil {
		return "", nil, err
	}
	defer func() { _ = root.Close() }()

	f, err := root.Open(rel)
	if err != nil {
		return "", nil, err
	}
	defer func() { _ = f.Close() }()

	buf, err := io.ReadAll(io.LimitReader(f, maxBytes+1))
	if err != nil {
		return "", nil, err
	}
	if int64(len(buf)) > maxBytes {
		buf = buf[:maxBytes]
	}
	return filepath.ToSlash(rel), buf, nil
}

// RenderUnifiedLineDiff produces a compact unified-style line diff using sergi/go-diff.
func RenderUnifiedLineDiff(relPath, before, after string) []byte {
	if before == after {
		return nil
	}
	dmp := diffmatchpatch.New()
	a, b, lineArray := dmp.DiffLinesToChars(before, after)
	diffs := dmp.DiffMain(a, b, false)
	diffs = dmp.DiffCharsToLines(diffs, lineArray)

	var sb strings.Builder
	fmt.Fprintf(&sb, "--- a/%s\n+++ b/%s\n", relPath, relPath)
	for _, d := range diffs {
		if sb.Len() >= maxDiffPayloadBytes {
			sb.WriteString("... [diff truncated]\n")
			break
		}
		switch d.Type {
		case diffmatchpatch.DiffDelete:
			writePrefixedLines(&sb, '-', d.Text)
		case diffmatchpatch.DiffInsert:
			writePrefixedLines(&sb, '+', d.Text)
		case diffmatchpatch.DiffEqual:
			writeContextEdgeLines(&sb, d.Text)
		}
	}
	out := sb.String()
	if len(out) > maxDiffPayloadBytes {
		out = out[:maxDiffPayloadBytes]
	}
	return []byte(out)
}

func writePrefixedLines(sb *strings.Builder, prefix byte, block string) {
	lines := strings.Split(strings.TrimSuffix(block, "\n"), "\n")
	for _, l := range lines {
		sb.WriteByte(prefix)
		sb.WriteString(l)
		sb.WriteByte('\n')
	}
}

func writeContextEdgeLines(sb *strings.Builder, block string) {
	lines := strings.Split(strings.TrimSuffix(block, "\n"), "\n")
	if len(lines) <= 4 {
		for _, l := range lines {
			sb.WriteByte(' ')
			sb.WriteString(l)
			sb.WriteByte('\n')
		}
		return
	}
	for _, l := range lines[:2] {
		sb.WriteByte(' ')
		sb.WriteString(l)
		sb.WriteByte('\n')
	}
	sb.WriteString(" @@ ... @@\n")
	for _, l := range lines[len(lines)-2:] {
		sb.WriteByte(' ')
		sb.WriteString(l)
		sb.WriteByte('\n')
	}
}

type commonEditInput struct {
	FilePath   string `json:"file_path"`
	Path       string `json:"path"`
	TargetFile string `json:"target_file"`
	OldString  string `json:"old_string"`
	NewString  string `json:"new_string"`
	OldStr     string `json:"old_str"`
	NewStr     string `json:"new_str"`
	Target     string `json:"Target"`
	Replace    string `json:"Replacement"`
	Content    string `json:"content"`
	FileText   string `json:"file_text"`
	Command    string `json:"command"`
}

// SummarizeAndDiffToolPost extracts a concise human summary and unified diff / bounded output payload
// for a completed tool invocation.
func SummarizeAndDiffToolPost(toolName string, toolInput, toolOutput json.RawMessage, repoDir string) (summary string, payload []byte) {
	var in commonEditInput
	_ = json.Unmarshal(toolInput, &in)

	target := firstNonEmptyStr(in.FilePath, in.Path, in.TargetFile)
	oldText := firstNonEmptyStr(in.OldString, in.OldStr, in.Target)
	newText := firstNonEmptyStr(in.NewString, in.NewStr, in.Replace, in.Content, in.FileText)

	relLabel := target
	if repoDir != "" && target != "" {
		if rel, diskBytes, err := ReadWorkspaceFileSafe(repoDir, target, maxHookFileReadBytes); err == nil {
			relLabel = rel
			if newText == "" && utf8.Valid(diskBytes) {
				newText = string(diskBytes)
			}
		}
	}
	if relLabel != "" && (oldText != "" || newText != "") {
		diff := RenderUnifiedLineDiff(filepath.ToSlash(relLabel), oldText, newText)
		return fmt.Sprintf("%s %s", toolName, filepath.ToSlash(relLabel)), diff
	}
	if in.Command != "" {
		cmdShort := strings.Join(strings.Fields(in.Command), " ")
		if len(cmdShort) > 120 {
			cmdShort = cmdShort[:117] + "..."
		}
		outBytes := bytes.TrimSpace(toolOutput)
		if len(outBytes) > maxDiffPayloadBytes {
			outBytes = outBytes[:maxDiffPayloadBytes]
		}
		return fmt.Sprintf("%s: %s", toolName, cmdShort), outBytes
	}
	outBytes := bytes.TrimSpace(toolOutput)
	if len(outBytes) > maxDiffPayloadBytes {
		outBytes = outBytes[:maxDiffPayloadBytes]
	}
	if relLabel != "" {
		return fmt.Sprintf("%s %s", toolName, filepath.ToSlash(relLabel)), outBytes
	}
	return toolName, outBytes
}

func firstNonEmptyStr(vals ...string) string {
	for _, v := range vals {
		if s := strings.TrimSpace(v); s != "" {
			return s
		}
	}
	return ""
}

var skipSnapshotDirs = map[string]bool{
	".git": true, "node_modules": true, "vendor": true, "dist": true,
	"build": true, ".next": true, ".svelte-kit": true, "target": true,
}

func recordSnapshotFile(root *os.Root, absRepo, p string, d fs.DirEntry, maxFileBytes int64, out map[string]string) {
	info, iErr := d.Info()
	if iErr != nil || info.Size() > maxFileBytes {
		return
	}
	rel, rErr := filepath.Rel(absRepo, p)
	if rErr != nil || strings.HasPrefix(rel, "..") {
		return
	}
	f, oErr := root.Open(rel)
	if oErr != nil {
		return
	}
	raw, readErr := io.ReadAll(io.LimitReader(f, maxFileBytes))
	_ = f.Close()
	if readErr != nil || bytes.IndexByte(raw, 0) >= 0 || !utf8.Valid(raw) {
		return
	}
	out[filepath.ToSlash(rel)] = string(raw)
}

// SnapshotWorkspaceTextFiles captures bounded UTF-8 text files under repoDir via os.OpenRoot
// so `nektar wrap -- <cmd>` can compute a verified workspace diff transition on exit.
func SnapshotWorkspaceTextFiles(repoDir string, maxFiles int, maxFileBytes int64) map[string]string {
	out := make(map[string]string)
	absRepo, err := filepath.Abs(strings.TrimSpace(repoDir))
	if err != nil || absRepo == "" {
		return out
	}
	if maxFiles <= 0 {
		maxFiles = 400
	}
	if maxFileBytes <= 0 {
		maxFileBytes = 128 << 10
	}
	root, err := os.OpenRoot(absRepo)
	if err != nil {
		return out
	}
	defer func() { _ = root.Close() }()

	_ = filepath.WalkDir(absRepo, func(p string, d fs.DirEntry, walkErr error) error {
		if walkErr == nil {
			if d.IsDir() {
				if skipSnapshotDirs[d.Name()] {
					return filepath.SkipDir
				}
				return nil
			}
			if len(out) < maxFiles && d.Type()&os.ModeSymlink == 0 {
				recordSnapshotFile(root, absRepo, p, d, maxFileBytes, out)
			}
		}
		return nil
	})
	return out
}

// DiffWorkspaceSnapshots computes a unified multi-file diff between two SnapshotWorkspaceTextFiles maps.
func DiffWorkspaceSnapshots(before, after map[string]string) (changedFiles []string, unifiedDiff []byte) {
	paths := make(map[string]bool, len(before)+len(after))
	for p := range before {
		paths[p] = true
	}
	for p := range after {
		paths[p] = true
	}
	sorted := make([]string, 0, len(paths))
	for p := range paths {
		if before[p] != after[p] {
			sorted = append(sorted, p)
		}
	}
	sort.Strings(sorted)
	var buf bytes.Buffer
	for _, p := range sorted {
		if buf.Len() >= maxDiffPayloadBytes {
			buf.WriteString("... [workspace diff truncated]\n")
			break
		}
		d := RenderUnifiedLineDiff(p, before[p], after[p])
		if len(d) > 0 {
			_, _ = buf.Write(d)
		}
	}
	out := buf.Bytes()
	if len(out) > maxDiffPayloadBytes {
		out = out[:maxDiffPayloadBytes]
	}
	return sorted, out
}
