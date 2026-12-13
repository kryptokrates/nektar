package main

import (
	"fmt"
	"strings"

	"github.com/kryptokrates/nektar/internal/mdsync"
)

// printLockPreview implements `nektar mem watch --dry`: a read-only preview of which Markdown blocks a
// real sync would move off disk into Locked notes (replacing them with a `> [!LOCKED]` stub).
func printLockPreview(root string, asJSON bool) error {
	previews, err := mdsync.PreviewLocks(root)
	if err != nil {
		return err
	}
	if asJSON {
		return printJSON(map[string]any{"dry": true, "root": root, "files": previews})
	}
	total := 0
	for _, p := range previews {
		total += p.BlocksToLock
	}
	fmt.Printf("Dry run — nothing will be changed. Scanned %d Markdown file(s) in %s\n", len(previews), root)
	if total == 0 {
		fmt.Println("No > [!LOCK] blocks found. Mark a secret like this to keep it away from AI apps:")
		fmt.Println("  > [!LOCK]")
		fmt.Println("  > prod database password is in 1Password, item \"db-prod\"")
		return nil
	}
	for _, p := range previews {
		if p.BlocksToLock == 0 {
			continue
		}
		scope := fmt.Sprintf("%d block(s)", p.BlocksToLock)
		if p.WholeFile {
			scope = "the whole file"
		}
		fmt.Printf("  %-40s would lock %s: %s\n", p.File, scope, strings.Join(quoteAll(p.Snippets), ", "))
	}
	fmt.Printf("\nA real sync would move %d block(s) into Locked notes and leave a > [!LOCKED] stub in each file.\n", total)
	fmt.Println("Run `nektar mem watch` to apply, or `nektar mem unlock <file.md>` later to put the text back.")
	return nil
}

func quoteAll(in []string) []string {
	out := make([]string, len(in))
	for i, s := range in {
		out[i] = fmt.Sprintf("%q", s)
	}
	return out
}
