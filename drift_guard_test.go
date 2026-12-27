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

// TestNoLegacyTerminologyDrift enforces Memory & Rules positioning and documentation hygiene:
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
		"MemoryCapsule",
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
		"site",
		"packaging",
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
		if strings.HasPrefix(norm, "site/vendor/") {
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
				if normDir == "site/vendor" {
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

	// Ensure site/llms.txt and site/llms-full.txt remain exact byte-for-byte mirrors of site/llm.txt.
	llmTxt, err := os.ReadFile(filepath.Join("site", "llm.txt"))
	if err != nil {
		t.Fatalf("read site/llm.txt: %v", err)
	}
	for _, mirror := range []string{"llms.txt", "llms-full.txt"} {
		mirrorBytes, mErr := os.ReadFile(filepath.Join("site", mirror))
		if mErr != nil {
			t.Fatalf("read site/%s: %v", mirror, mErr)
		}
		if !bytes.Equal(llmTxt, mirrorBytes) {
			t.Fatalf("site/%s drifted from site/llm.txt (%d vs %d bytes); keep them byte-identical", mirror, len(mirrorBytes), len(llmTxt))
		}
	}

	// Enforce post-simplification package names, unified space/zone vocabulary, headless routes,
	// and range-restricted Quickstart rules across active docs, website pages, and workspace skills.
	activeTargets := []string{
		"README.md",
		"AGENTS.md",
		"site/llm.txt",
		"site/index.html",
		"site/docs/index.html",
		"site/manifest.json",
		"site/privacy/index.html",
		"site/terms/index.html",
	}
	if topDocs, gErr := filepath.Glob("docs/*.md"); gErr == nil {
		activeTargets = append(activeTargets, topDocs...)
	}
	if pubSkills, gErr := filepath.Glob("skills/*/SKILL.md"); gErr == nil {
		activeTargets = append(activeTargets, pubSkills...)
	}
	if skills, gErr := filepath.Glob(".agents/skills/*/SKILL.md"); gErr == nil {
		for _, sk := range skills {
			if filepath.ToSlash(sk) == ".agents/skills/spec-delta/SKILL.md" {
				continue
			}
			activeTargets = append(activeTargets, sk)
		}
	}
	activeForbidden := []string{
		"Robot Judge",
		"Active Law",
		"Hard Rule",
		"Law Book",
		"Rulebook",
		"rulebook",
		"Safety Shield",
		"safety shield",
		"Safety Pack",
		"safety pack",
		"Judge daemon",
		"Boss Note",
		"Legislative Authority",
		"Spend Vault",
		"/v1/vaults",
		"nektar vault",
		"assert_fact",
		"commit_rule",
		"pr_verify",
		"5-tool \"judge\"",
		"5-Tool Judge",
		"5-tool `judge`",
		"-shard ",
		"-tiers ",
		"nektar.run/verify",
		"site/verify/verifycore.wasm",
		"internal/memory",
		"internal/market",
		"internal/deals",
		"internal/mdsync",
		"go-workflows",
		"Restate",
		"restatedev",
		"workflows.sqlite",
		"nektar mem ",
		"--enable-market",
		"NEKTAR_ENABLE_MARKET",
		"nektar_session",
		"/v1/companion/",
		"4-Tab Svelte",
		"Unified Console",
		"Shared Brain",
		"Shared Agent Brain",
		"Agent Brain",
		"Working Memory",
		"Locked Vault",
		"Access Zone",
		"Access Zones",
		"Handoff Key",
		"Handoff Keys",
		"Memory-Pack",
		"Memory-Packs",
		"Proof Card",
		"Proof Cards",
		"code-drift",
		"Brain & Rules",
		"Brain + Rules",
		"Brain-Pack",
		"Brain Space",
		"Nektar Brain",
		"your Brain",
		"One Brain",
		"Immune System",
		"Immune-System",
		`can_spend(A, C, Amt) :- agent_role(A, "trader"), tx_limit(C, Max)`,
		`can_spend(A, C, Amt) :- authorized_scope(`,
	}
	for _, rel := range activeTargets {
		raw, rErr := os.ReadFile(rel)
		if rErr != nil {
			t.Fatalf("read %s: %v", rel, rErr)
		}
		text := string(raw)
		for _, bad := range activeForbidden {
			if strings.Contains(text, bad) {
				t.Errorf("%s contains retired/broken pattern %q", filepath.ToSlash(rel), bad)
			}
		}
	}

	// Enforce arXiv:2506.13246v1 vocabulary across all active docs, website pages, skills, AND docs/specs/*.md.
	vocabTargets := append([]string(nil), activeTargets...)
	if specDocs, gErr := filepath.Glob("docs/specs/*.md"); gErr == nil {
		vocabTargets = append(vocabTargets, specDocs...)
	}
	paperVocabularyForbidden := []string{
		"Shared Brain",
		"Shared Agent Brain",
		"Agent Brain",
		"Working Memory",
		"Locked Vault",
		"Access Zone",
		"Access Zones",
		"Handoff Key",
		"Handoff Keys",
		"Memory-Pack",
		"Memory-Packs",
		"Proof Card",
		"Proof Cards",
		"code-drift",
	}
	for _, rel := range vocabTargets {
		raw, rErr := os.ReadFile(rel)
		if rErr != nil {
			t.Fatalf("read %s: %v", rel, rErr)
		}
		text := string(raw)
		for _, bad := range paperVocabularyForbidden {
			if strings.Contains(text, bad) {
				t.Errorf("%s contains pre-arXiv:2506.13246v1 drifted vocabulary %q", filepath.ToSlash(rel), bad)
			}
		}
	}
}

// TestNoLegacyTerminologyInMCPSchemasAndRuntimeHints guards MCP schemas, prompts, resources,
// CLI help, and live Mangle/adjudication diagnostic hints against stale tool names or retired zone jargon.
func TestNoLegacyTerminologyInMCPSchemasAndRuntimeHints(t *testing.T) {
	codeTargets := []string{
		"internal/server/mcp.go",
		"internal/server/mcp_schemas.go",
		"internal/server/mcp_rules_tool.go",
		"internal/server/mcp_resources.go",
		"internal/server/tools_judge.go",
		"internal/server/tools_judge_ledger.go",
		"internal/server/auth_tokens.go",
		"internal/judge/adjudicate_diagnostics.go",
		"internal/reasoning/mangle.go",
		"cmd/nektar/judge_cmd.go",
		"cmd/nektar/protect_cmd.go",
		"cmd/nektar/rules_cmd.go",
		"cmd/nektar/sync_cmd.go",
		"internal/cli/root.go",
		"internal/cli/groups.go",
	}
	forbidden := []string{
		"Robot Judge",
		"Active Law",
		"Hard Rule",
		"Law Book",
		"Rulebook ",
		" Rulebook",
		"Safety Shield",
		"Safety Pack",
		"Judge daemon",
		"Boss Note",
		"Legislative Authority",
		"Only Me",
		"ONLY-ME",
		"My AI Apps",
		"Shareable",
		"Spend Vault",
		"Brain & Rules",
		"Brain Space",
		"Brain-Pack",
		"Nektar Brain",
		"Shared Brain",
		"Agent Brain",
		"Working Memory",
		"Locked Vault",
		"Access Zone",
		"Access Zones",
		"Handoff Key",
		"Handoff Keys",
		"Memory-Pack",
		"Memory-Packs",
		"Proof Card",
		"Proof Cards",
		"code-drift",
		"assert_fact",
		"commit_rule",
		`ledger(action="instance_dag")`,
	}
	for _, rel := range codeTargets {
		raw, err := os.ReadFile(rel)
		if err != nil {
			t.Fatalf("read %s: %v", rel, err)
		}
		text := string(raw)
		for _, bad := range forbidden {
			if strings.Contains(text, bad) {
				t.Errorf("%s contains retired/inconsistent terminology %q", rel, bad)
			}
		}
	}
	// Ensure compact MCP schemas for rules and adjudicate expose unified "space" instead of "ledger".
	rawSchema, err := os.ReadFile("internal/server/mcpschemas/schemas.go")
	if err != nil {
		t.Fatalf("read internal/server/mcpschemas/schemas.go: %v", err)
	}
	schemaText := string(rawSchema)
	if strings.Contains(schemaText, `"ledger":`) {
		t.Errorf("internal/server/mcpschemas/schemas.go still exposes \"ledger\" instead of unified \"space\"")
	}
	if !strings.Contains(schemaText, `"space":`) {
		t.Errorf("internal/server/mcpschemas/schemas.go must expose unified \"space\" property")
	}
}
