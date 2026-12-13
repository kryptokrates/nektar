package nektar_test

import (
	"bytes"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// TestNoLegacyTerminologyDrift enforces Robot Judge v0.4 positioning and documentation hygiene:
// retired dependencies, deleted consumer/neural/ZK/proxy subsystems, and obsolete UI labels must
// never reappear across user-facing docs, site pages, or UI source files.
func TestNoLegacyTerminologyDrift(t *testing.T) {
	banned := []string{
		"Cedar",
		"cedar-go",
		"nektarx1",
		"WASM Box",
		"Only Me",
		"ONLY-ME",
		"Shareable",
		"go-workflows",
		"workflows.sqlite",
		"NektarAgentVault",
		"NektarCheckpointBond",
		"Test AI",
		"Groth16",
		"PLONK",
		"L0 LLM Proxy",
		"NKTCAP1",
		"agenthooks",
		"goredact",
		"prose/v3",
		"bge-m3",
		"gemma3:4b",
		"Silo Harvester",
		"mangle_lite",
		"dag_lite",
	}
	bannedPatterns := []*regexp.Regexp{
		regexp.MustCompile(`\.nkt\b`),
	}

	rootFiles := []string{
		"README.md",
		"AGENTS.md",
		"SECURITY.md",
		"BENCHMARKS.md",
		"CONTRIBUTING.md",
	}
	scanDirs := []string{
		"docs",
		"ui",
		"site",
		"packaging",
		"internal/server/app_assets",
	}

	skipExts := map[string]bool{
		".wasm": true, ".br": true, ".gz": true, ".png": true,
		".jpg": true, ".jpeg": true, ".ico": true, ".woff2": true, ".zip": true,
	}

	checkFile := func(rel string) {
		norm := filepath.ToSlash(rel)
		// Historical immutable protocol RFCs are preserved as archival design records.
		if strings.HasPrefix(norm, "docs/experimental/rfcs/") {
			return
		}
		if strings.HasPrefix(norm, "ui/node_modules/") ||
			strings.HasPrefix(norm, "ui/dist/") ||
			strings.HasPrefix(norm, "ui/test-results/") ||
			strings.HasPrefix(norm, "ui/playwright-report/") ||
			norm == "ui/package-lock.json" ||
			strings.HasPrefix(norm, "site/vendor/") {
			return
		}
		if skipExts[strings.ToLower(filepath.Ext(norm))] {
			return
		}
		raw, err := os.ReadFile(rel)
		if err != nil {
			t.Fatalf("read %s: %v", norm, err)
		}
		content := string(raw)
		for _, term := range banned {
			if strings.Contains(content, term) {
				for idx, line := range strings.Split(content, "\n") {
					if strings.Contains(line, term) {
						t.Errorf("%s:%d contains retired/banned term %q: %s", norm, idx+1, term, strings.TrimSpace(line))
						break
					}
				}
			}
		}
		for _, re := range bannedPatterns {
			if re.MatchString(content) {
				for idx, line := range strings.Split(content, "\n") {
					if re.MatchString(line) {
						t.Errorf("%s:%d contains retired/banned pattern %q: %s", norm, idx+1, re.String(), strings.TrimSpace(line))
						break
					}
				}
			}
		}
	}

	for _, f := range rootFiles {
		checkFile(f)
	}
	for _, dir := range scanDirs {
		if _, err := os.Stat(dir); err != nil {
			continue
		}
		err := filepath.WalkDir(dir, func(path string, d fs.DirEntry, walkErr error) error {
			if walkErr != nil {
				return walkErr
			}
			if d.IsDir() {
				normDir := filepath.ToSlash(path)
				if normDir == "ui/node_modules" || normDir == "ui/dist" || normDir == "ui/test-results" || normDir == "ui/playwright-report" || normDir == "site/vendor" {
					return filepath.SkipDir
				}
				return nil
			}
			checkFile(path)
			return nil
		})
		if err != nil {
			t.Fatalf("walk %s: %v", dir, err)
		}
	}

	// Ensure site/llms-full.txt remains an exact byte-for-byte mirror of site/llm.txt.
	llmTxt, err := os.ReadFile(filepath.Join("site", "llm.txt"))
	if err != nil {
		t.Fatalf("read site/llm.txt: %v", err)
	}
	llmsFull, err := os.ReadFile(filepath.Join("site", "llms-full.txt"))
	if err != nil {
		t.Fatalf("read site/llms-full.txt: %v", err)
	}
	if !bytes.Equal(llmTxt, llmsFull) {
		t.Fatalf("site/llms-full.txt drifted from site/llm.txt (%d vs %d bytes); keep them byte-identical", len(llmsFull), len(llmTxt))
	}
}
