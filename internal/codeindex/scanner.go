package codeindex

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/kryptokrates/nektar/internal/core"
	"github.com/kryptokrates/nektar/internal/policy"
)

const (
	// MaxIndexedFileBytes caps individual source files indexed into the workspace shard.
	MaxIndexedFileBytes = 256 << 10 // 256 KiB
	// DefaultMaxFilesPerRepo caps Day-1 auto-indexing so huge monorepos stay fast & bounded.
	DefaultMaxFilesPerRepo = 2000
	// DefaultRecentCommits caps how many recent git commits are summarized on Day-1 boot.
	DefaultRecentCommits = 25
)

var (
	nonSlugRe = regexp.MustCompile(`[^a-z0-9-]+`)
	gitSHARe  = regexp.MustCompile(`^[0-9a-fA-F]{7,64}$`)
)

// RepoInfo identifies a discovered local git repository and its deterministic private shard name.
type RepoInfo struct {
	RepoID     string `json:"repoId"`
	RootPath   string `json:"rootPath"`
	Shard      string `json:"shard"`
	HeadCommit string `json:"headCommit"`
}

// ScannedFile holds one scrubbed, gitignore-filtered source file ready for AST indexing.
type ScannedFile struct {
	RelPath  string
	Language string
	Symbols  []Symbol
}

// CommitSummary holds one scrubbed recent git commit summary for Day-1 repo context.
type CommitSummary struct {
	Hash      string
	Author    string
	Timestamp int64
	Message   string
	Files     []string
}

var defaultExcludedDirs = map[string]bool{
	".git":         true,
	"node_modules": true,
	"vendor":       true,
	"dist":         true,
	"build":        true,
	"target":       true,
	".next":        true,
	".venv":        true,
	"__pycache__":  true,
	".nektar":      true,
}

func runGit(rootPath string, args ...string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	fullArgs := append([]string{"-C", filepath.Clean(rootPath)}, args...)
	// #nosec G204 -- fixed git binary with explicit -C repo root and validated commit/path arguments.
	cmd := exec.CommandContext(ctx, "git", fullArgs...)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		msg := strings.TrimSpace(stderr.String())
		if msg != "" {
			return nil, fmt.Errorf("git %s: %w (%s)", strings.Join(args, " "), err, msg)
		}
		return nil, fmt.Errorf("git %s: %w", strings.Join(args, " "), err)
	}
	return stdout.Bytes(), nil
}

// DiscoverRepo walks upward from dir to locate the nearest git repository root and computes
// its deterministic RepoID and private local-only memory name (`code-<slug>-<8hex>`).
func DiscoverRepo(dir string) (RepoInfo, bool, error) {
	if strings.TrimSpace(dir) == "" {
		return RepoInfo{}, false, nil
	}
	abs, err := filepath.Abs(dir)
	if err != nil {
		return RepoInfo{}, false, err
	}
	root, found := findGitRootUpward(abs)
	if !found {
		return RepoInfo{}, false, nil
	}
	headSHA := ""
	if out, hErr := runGit(root, "rev-parse", "--verify", "HEAD"); hErr == nil {
		headSHA = strings.TrimSpace(string(out))
	}
	cleanRoot := filepath.Clean(root)
	idSum := sha256.Sum256([]byte(strings.ToLower(filepath.ToSlash(cleanRoot))))
	repoID := hex.EncodeToString(idSum[:16])
	slug := sanitizeRepoSlug(filepath.Base(cleanRoot))
	shard := fmt.Sprintf("code-%s-%s", slug, repoID[:8])
	return RepoInfo{
		RepoID:     repoID,
		RootPath:   cleanRoot,
		Shard:      shard,
		HeadCommit: headSHA,
	}, true, nil
}

func findGitRootUpward(start string) (string, bool) {
	cur := start
	for {
		if _, err := os.Stat(filepath.Join(cur, ".git")); err == nil {
			return cur, true
		}
		parent := filepath.Dir(cur)
		if parent == cur {
			return "", false
		}
		cur = parent
	}
}

func sanitizeRepoSlug(name string) string {
	low := strings.ToLower(strings.TrimSpace(name))
	low = nonSlugRe.ReplaceAllString(low, "-")
	low = strings.Trim(low, "-")
	if low == "" {
		return "workspace"
	}
	if len(low) > 24 {
		low = strings.Trim(low[:24], "-")
	}
	return low
}

// LoadGitIgnoreMatcher loads repository `.gitignore` patterns from rootPath.
func LoadGitIgnoreMatcher(rootPath string) *core.GitIgnoreMatcher {
	if b, err := os.ReadFile(filepath.Join(rootPath, ".gitignore")); err == nil {
		return core.ParseGitIgnore(strings.Split(string(b), "\n"))
	}
	return nil
}

// ScanRepoFiles walks rootPath honoring `.gitignore`, directory exclusions, size/binary caps,
// and parses symbols with pure-Go gotreesitter while fail-closed secret scrubbing via policy.Scrub.
func ScanRepoFiles(rootPath string, maxFiles int) ([]ScannedFile, int, error) {
	if maxFiles <= 0 {
		maxFiles = DefaultMaxFilesPerRepo
	}
	matcher := LoadGitIgnoreMatcher(rootPath)
	var (
		out         []ScannedFile
		blockedCnt  int
		scannedFile int
	)
	err := filepath.WalkDir(rootPath, func(path string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return nil //nolint:nilerr // skip unreadable paths while walking repo
		}
		rel, rErr := filepath.Rel(rootPath, path)
		if rErr != nil || rel == "." {
			return nil //nolint:nilerr // skip paths outside root
		}
		relSlash := filepath.ToSlash(rel)
		parts := strings.Split(relSlash, "/")
		if d.IsDir() {
			if defaultExcludedDirs[d.Name()] || strings.HasPrefix(d.Name(), ".") && d.Name() != "." {
				return filepath.SkipDir
			}
			if matcher != nil && matcher.Match(parts, true) {
				return filepath.SkipDir
			}
			return nil
		}
		if scannedFile >= maxFiles {
			return filepath.SkipAll
		}
		if isSensitiveFilename(d.Name()) {
			blockedCnt++
			return nil
		}
		if matcher != nil && matcher.Match(parts, false) {
			return nil
		}
		info, iErr := d.Info()
		if iErr != nil || !info.Mode().IsRegular() || info.Size() == 0 || info.Size() > MaxIndexedFileBytes {
			return nil //nolint:nilerr // skip vanished or oversized files
		}
		raw, readErr := os.ReadFile(path)
		if readErr != nil || isLikelyBinary(raw) {
			return nil //nolint:nilerr // skip unreadable or binary files
		}
		// Fail-closed secret gate on file content before parsing/indexing.
		scrub := policy.Scrub(string(raw))
		if scrub.Verdict == policy.ScrubBlocked {
			blockedCnt++
			return nil
		}
		scannedFile++
		syms, lang, pErr := ParseFile(relSlash, raw)
		if pErr != nil || len(syms) == 0 {
			return nil //nolint:nilerr // skip unparseable files without aborting scan
		}
		out = append(out, ScannedFile{
			RelPath:  relSlash,
			Language: lang,
			Symbols:  syms,
		})
		return nil
	})
	return out, blockedCnt, err
}

// RecentCommits reads up to maxCommits scrubbed commit summaries from HEAD via git CLI.
func RecentCommits(rootPath string, maxCommits int) ([]CommitSummary, error) {
	if maxCommits <= 0 {
		maxCommits = DefaultRecentCommits
	}
	raw, err := runGit(
		rootPath,
		"log",
		fmt.Sprintf("-n%d", maxCommits),
		"--name-only",
		"--pretty=format:\x1e%H\x1f%an\x1f%at\x1f%B\x1f",
	)
	if err != nil {
		return nil, err
	}
	var out []CommitSummary
	for rec := range strings.SplitSeq(string(raw), "\x1e") {
		rec = strings.TrimSpace(rec)
		if rec == "" {
			continue
		}
		parts := strings.SplitN(rec, "\x1f", 5)
		if len(parts) < 4 {
			continue
		}
		hash := strings.TrimSpace(parts[0])
		author := strings.TrimSpace(parts[1])
		ts, _ := strconv.ParseInt(strings.TrimSpace(parts[2]), 10, 64)
		msg := strings.TrimSpace(parts[3])
		scrub := policy.Scrub(msg)
		if scrub.Verdict == policy.ScrubBlocked {
			continue
		}
		if scrub.SanitizedText != "" {
			msg = scrub.SanitizedText
		}
		var files []string
		if len(parts) == 5 {
			for ln := range strings.SplitSeq(parts[4], "\n") {
				p := filepath.ToSlash(strings.TrimSpace(ln))
				if p == "" {
					continue
				}
				files = append(files, p)
				if len(files) >= 16 {
					break
				}
			}
		}
		out = append(out, CommitSummary{
			Hash:      hash,
			Author:    author,
			Timestamp: ts,
			Message:   truncateRunes(msg, 320),
			Files:     files,
		})
	}
	return out, nil
}

// DiffCommitsChangedFiles returns the set of relative paths modified, added, or deleted
// between oldCommitSHA and newCommitSHA in rootPath via git CLI.
func DiffCommitsChangedFiles(rootPath, oldCommitSHA, newCommitSHA string) ([]string, error) {
	newSHA := strings.TrimSpace(newCommitSHA)
	if !gitSHARe.MatchString(newSHA) {
		return nil, fmt.Errorf("codeindex: invalid commit SHA %q", newCommitSHA)
	}
	oldSHA := strings.TrimSpace(oldCommitSHA)
	var raw []byte
	var err error
	if oldSHA == "" {
		raw, err = runGit(rootPath, "ls-tree", "-r", "--name-only", newSHA)
	} else {
		if !gitSHARe.MatchString(oldSHA) {
			return nil, fmt.Errorf("codeindex: invalid commit SHA %q", oldCommitSHA)
		}
		raw, err = runGit(rootPath, "diff", "--name-only", oldSHA, newSHA)
	}
	if err != nil {
		return nil, err
	}
	seen := make(map[string]bool)
	var out []string
	for ln := range strings.SplitSeq(string(raw), "\n") {
		p := filepath.ToSlash(strings.TrimSpace(ln))
		if p != "" && !seen[p] {
			seen[p] = true
			out = append(out, p)
		}
	}
	return out, nil
}

// ReadFileAtCommit loads relPath bytes directly from commitSHA's immutable git tree.
func ReadFileAtCommit(rootPath, commitSHA, relPath string) ([]byte, bool, error) {
	sha := strings.TrimSpace(commitSHA)
	if !gitSHARe.MatchString(sha) {
		return nil, false, fmt.Errorf("codeindex: invalid commit SHA %q", commitSHA)
	}
	cleanRel := strings.TrimLeft(filepath.ToSlash(filepath.Clean(relPath)), "/")
	if cleanRel == "" || cleanRel == "." || strings.HasPrefix(cleanRel, "..") {
		return nil, false, errors.New("codeindex: invalid relative path")
	}
	raw, err := runGit(rootPath, "show", sha+":"+cleanRel)
	if err != nil {
		low := strings.ToLower(err.Error())
		if strings.Contains(low, "does not exist") || strings.Contains(low, "exists on disk, but not in") || strings.Contains(low, "path '") {
			return nil, false, nil
		}
		return nil, false, err
	}
	if len(raw) > MaxIndexedFileBytes {
		return nil, false, nil
	}
	return raw, true, nil
}

func isSensitiveFilename(name string) bool {
	low := strings.ToLower(name)
	return low == ".env" || strings.HasPrefix(low, ".env.") ||
		strings.HasSuffix(low, ".pem") || strings.HasSuffix(low, ".key") ||
		strings.HasSuffix(low, ".p12") || strings.HasSuffix(low, ".pfx") ||
		low == "id_rsa" || low == "id_ed25519" || strings.Contains(low, "secret") && strings.HasSuffix(low, ".json")
}

func isLikelyBinary(b []byte) bool {
	sample := b
	if len(sample) > 8192 {
		sample = sample[:8192]
	}
	if bytes.IndexByte(sample, 0) >= 0 {
		return true
	}
	return !utf8.Valid(sample)
}
