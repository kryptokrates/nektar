package mdsync

import (
	"strings"
	"testing"
)

// P1: `> [!LOCK]` is the user-facing marker; `> [!ONLY-ME]` stays a permanent alias; the on-disk
// `> [!LOCKED]` stub is never re-siphoned; stubs may reference `project/<slug>` Spaces.
func TestLockMarkerAliasesAndStubs(t *testing.T) {
	for _, marker := range []string{"[!LOCK]", "[!ONLY-ME]", "[!only_me]", "[!lock]"} {
		src := "# Deploy\n\nPublic intro.\n\n> " + marker + "\n> prod db password lives in 1Password vault X\n\nMore public text.\n"
		plan := ParseMarkdownPlan("PLAN.md", []byte(src))
		if len(plan.OnlyMeBlocks) != 1 {
			t.Fatalf("%s: want 1 locked block, got %d", marker, len(plan.OnlyMeBlocks))
		}
		if !strings.Contains(plan.OnlyMeBlocks[0].Plaintext, "1Password vault X") {
			t.Fatalf("%s: wrong plaintext %q", marker, plan.OnlyMeBlocks[0].Plaintext)
		}
		for _, s := range plan.Sections {
			if strings.Contains(s.PublicText, "1Password vault X") {
				t.Fatalf("%s: secret leaked into public section text", marker)
			}
		}
	}

	htmlSrc := "# Notes\n\n<!-- nektar:lock -->\nAPI recovery codes: 1234\n<!-- /nektar:lock -->\n"
	if got := len(ParseMarkdownPlan("PLAN.md", []byte(htmlSrc)).OnlyMeBlocks); got != 1 {
		t.Fatalf("HTML nektar:lock block: want 1, got %d", got)
	}

	fm := "---\nvisibility: locked\n---\n# Private\n\nEverything here is locked.\n"
	if !ParseMarkdownPlan("PLAN.md", []byte(fm)).WholeFileOnlyMe {
		t.Fatal("frontmatter visibility: locked must lock the whole file")
	}

	stub := FormatLockedStub("project/payments-api", 7, "8198001a9971b88d")
	stubbed := "# Deploy\n\n" + stub + "\n"
	plan := ParseMarkdownPlan("PLAN.md", []byte(stubbed))
	if len(plan.OnlyMeBlocks) != 0 {
		t.Fatal("[!LOCKED] stub must never be re-siphoned")
	}
	if len(plan.LockedStubs) != 1 || plan.LockedStubs[0].Memory != "project/payments-api" || plan.LockedStubs[0].Seq != 7 {
		t.Fatalf("stub must parse project/<slug> Space reference, got %+v", plan.LockedStubs)
	}
}
