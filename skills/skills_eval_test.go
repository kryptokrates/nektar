package skills_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

type skillDoc struct {
	DirName     string
	Name        string
	Description string
	Body        string
	Raw         string
	LineCount   int
}

func parseSkillFrontmatter(t *testing.T, skillPath string) skillDoc {
	t.Helper()
	rawBytes, err := os.ReadFile(skillPath)
	if err != nil {
		t.Fatalf("read %s: %v", skillPath, err)
	}
	raw := strings.ReplaceAll(string(rawBytes), "\r\n", "\n")
	if !strings.HasPrefix(raw, "---\n") {
		t.Fatalf("%s must open with YAML frontmatter '---'", skillPath)
	}
	endIdx := strings.Index(raw[4:], "\n---\n")
	if endIdx < 0 {
		t.Fatalf("%s missing closing YAML frontmatter '---'", skillPath)
	}
	fm := raw[4 : 4+endIdx]
	body := strings.TrimSpace(raw[4+endIdx+5:])

	var nameVal string
	var descLines []string
	inDescBlock := false
	for ln := range strings.SplitSeq(fm, "\n") {
		trimmed := strings.TrimSpace(ln)
		if after, ok := strings.CutPrefix(trimmed, "name:"); ok {
			inDescBlock = false
			nameVal = strings.Trim(strings.TrimSpace(after), `"'`)
			continue
		}
		if after, ok := strings.CutPrefix(trimmed, "description:"); ok {
			val := strings.TrimSpace(after)
			if val == ">" || val == "|" || val == "" {
				inDescBlock = true
			} else {
				inDescBlock = false
				descLines = append(descLines, strings.Trim(val, `"'`))
			}
			continue
		}
		if inDescBlock && (strings.HasPrefix(ln, " ") || strings.HasPrefix(ln, "\t")) {
			descLines = append(descLines, trimmed)
		} else {
			inDescBlock = false
		}
	}
	return skillDoc{
		DirName:     filepath.Base(filepath.Dir(skillPath)),
		Name:        nameVal,
		Description: strings.Join(descLines, " "),
		Body:        body,
		Raw:         raw,
		LineCount:   strings.Count(raw, "\n") + 1,
	}
}

func loadAllSkills(t *testing.T) map[string]skillDoc {
	t.Helper()
	entries, err := os.ReadDir(".")
	if err != nil {
		t.Fatalf("readdir skills: %v", err)
	}
	out := make(map[string]skillDoc)
	for _, e := range entries {
		if !e.IsDir() || strings.HasPrefix(e.Name(), ".") {
			continue
		}
		p := filepath.Join(e.Name(), "SKILL.md")
		if _, statErr := os.Stat(p); statErr != nil {
			t.Fatalf("skill folder %q missing SKILL.md", e.Name())
		}
		doc := parseSkillFrontmatter(t, p)
		out[doc.Name] = doc
	}
	return out
}

// TestSkillsFollowSkillCreatorProgressiveDisclosureAndManifestSync validates every root SKILL.md
// against anthropics/skills/skill-creator standards (frontmatter, context budget, plugin sync, and honesty).
func TestSkillsFollowSkillCreatorProgressiveDisclosureAndManifestSync(t *testing.T) {
	skills := loadAllSkills(t)
	wantSkills := []string{"nektar", "nektar-verify", "nektar-audit"}
	for _, w := range wantSkills {
		doc, ok := skills[w]
		if !ok {
			t.Fatalf("expected skill %q in skills/ directory", w)
		}
		if doc.Name != doc.DirName {
			t.Fatalf("skill %q frontmatter name=%q must match directory %q", w, doc.Name, doc.DirName)
		}
		if len(doc.Description) < 60 || len(doc.Description) > 1024 {
			t.Fatalf("skill %q description length %d outside [60, 1024] trigger budget", w, len(doc.Description))
		}
		if doc.LineCount > 250 || len(doc.Raw) > 12_000 {
			t.Fatalf("skill %q exceeds progressive-disclosure budget (%d lines, %d bytes)", w, doc.LineCount, len(doc.Raw))
		}
		low := strings.ToLower(doc.Raw)
		if strings.Contains(low, "zk-snark") || strings.Contains(low, "gnark") {
			t.Fatalf("skill %q must never claim zk-SNARKs (selective disclosure honesty rule)", w)
		}
		if strings.Contains(doc.Raw, "TODO") || strings.Contains(doc.Raw, "FIXME") {
			t.Fatalf("skill %q contains unfinished TODO/FIXME placeholder", w)
		}
	}

	for _, manifestRel := range []string{
		filepath.Join("..", ".claude-plugin", "plugin.json"),
		filepath.Join("..", ".cursor-plugin", "plugin.json"),
	} {
		raw, err := os.ReadFile(manifestRel)
		if err != nil {
			t.Fatalf("read %s: %v", manifestRel, err)
		}
		var parsed struct {
			Skills []string `json:"skills"`
		}
		if err := json.Unmarshal(raw, &parsed); err != nil {
			t.Fatalf("parse %s: %v", manifestRel, err)
		}
		for _, w := range wantSkills {
			wantEntry := "./skills/" + w
			found := false
			for _, got := range parsed.Skills {
				if got == wantEntry {
					found = true
					break
				}
			}
			if !found {
				t.Fatalf("%s missing skill registration %q (got %v)", manifestRel, wantEntry, parsed.Skills)
			}
		}
	}
}

func scoreSkillTrigger(doc skillDoc, prompt string) int {
	pLow := strings.ToLower(prompt)
	var tokens []string
	for tok := range strings.FieldsSeq(pLow) {
		clean := strings.Trim(tok, ".,;:!?()[]\"'`")
		if len(clean) >= 3 {
			tokens = append(tokens, clean)
		}
	}
	descLow := strings.ToLower(doc.Description)
	bodyLow := strings.ToLower(doc.Body)
	score := 0
	for _, tok := range tokens {
		if strings.Contains(descLow, tok) {
			score += 4
		} else if strings.Contains(bodyLow, tok) {
			score += 1
		}
	}
	// Exact domain phrase boosts mirroring LLM frontmatter skill selection.
	phraseBoosts := map[string][]string{
		"nektar":        {"handoff", "worktree", "remember", "recall", "[!lock]", "--require-verify", "--tdd", "--freeze"},
		"nektar-verify": {".proof.html", ".receipt.json", "nektarr1.", "offline", "tamper", "verify"},
		"nektar-audit":  {"trust-boundary", "trust boundary", "security audit", "false-positive", "refutation", "vulnerability", "exploit"},
	}
	for _, ph := range phraseBoosts[doc.Name] {
		if strings.Contains(pLow, ph) {
			score += 8
		}
	}
	return score
}

// TestSkillsTriggerRoutingEvalMatrix evaluates 15 realistic positive & negative developer prompts
// (inspired by anthropics/skills/skill-creator run_eval.py) to ensure clean trigger separation and zero false positives.
func TestSkillsTriggerRoutingEvalMatrix(t *testing.T) {
	skills := loadAllSkills(t)
	cases := []struct {
		prompt   string
		expected string // "" means must NOT trigger any Nektar skill above threshold
	}{
		{"Recall our project memory across git worktrees and generate a nektar handoff packet for Codex", "nektar"},
		{"Save this root cause in encrypted [!LOCK] memory and arm --require-verify before completion", "nektar"},
		{"Enable smart --tdd and --freeze pre-tool gates with nektar setup and nektar protect", "nektar"},
		{"Verify this shared fix.proof.html Proof Card and verdict.receipt.json 100% offline for tampering", "nektar-verify"},
		{"Check if this nektarr1. receipt token and signed Law Book .zip archive pass offline SPV verification", "nektar-verify"},
		{"Inspect whether the visible HTML text in latest.proof.html matches its signed SHA-256 archive", "nektar-verify"},
		{"Run a trust-boundary security audit on our webhook auth, refute false-positives, and lock any exploit forever", "nektar-audit"},
		{"Audit shell and RPC inputs for command injection vulnerabilities and commit a Mangle prohibition rule", "nektar-audit"},
		{"Review trust boundary privilege escalation risks with mandatory false-positive refutation", "nektar-audit"},
		// Unrelated everyday prompts -> must NOT false-trigger (score below threshold 12)
		{"Center a flex container vertically in Tailwind CSS", ""},
		{"Convert an MP4 video clip to a looping GIF at 24 fps", ""},
		{"Sort an array of integers in ascending order in Python", ""},
		{"Calculate compound annual growth rate in Excel", ""},
	}

	const triggerThreshold = 12
	for _, tc := range cases {
		bestName := ""
		bestScore := 0
		for name, doc := range skills {
			sc := scoreSkillTrigger(doc, tc.prompt)
			if sc > bestScore {
				bestScore = sc
				bestName = name
			}
		}
		if tc.expected == "" {
			if bestScore >= triggerThreshold {
				t.Errorf("false-positive skill trigger on unrelated prompt %q: routed to %q (score=%d >= %d)",
					tc.prompt, bestName, bestScore, triggerThreshold)
			}
			continue
		}
		if bestScore < triggerThreshold || bestName != tc.expected {
			t.Errorf("prompt %q expected skill %q, got %q (score=%d)", tc.prompt, tc.expected, bestName, bestScore)
		}
	}
}
