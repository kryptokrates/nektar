package shellcanon

import (
	"path"
	"regexp"
	"strings"

	"mvdan.cc/sh/v3/syntax"
)

var (
	psRemoveRecRe = regexp.MustCompile(`(?i)\b(remove-item|ri|rmdir|rd|del|erase)\b[^;|&\n]*(-rec\w*|-r\b|/s\b)`)
	psPipeIexRe   = regexp.MustCompile(`(?i)\|\s*(iex|invoke-expression|pwsh|powershell|cmd)\b`)
	psWriteCmdRe  = regexp.MustCompile(`(?i)\b(set-content|add-content|out-file|copy-item|move-item|sc|ac|cpi|mi)\b\s+(?:-[a-z]+\s+)*["']?([^\s"';|&]+)`)
)

var sensitiveInlinePathMarkers = []string{
	"/.ssh/", ".ssh/id_", ".ssh/authorized_keys",
	".hermes/.env", ".config/nektar/creds",
	"wallet.sqlite", ".claude/settings.json",
	".cursor/hooks.json", ".codex/hooks.json",
	".gemini/settings.json",
}

func analyzePowerShellPatterns(raw string) []SubAction {
	var out []SubAction
	if psRemoveRecRe.MatchString(raw) {
		out = append(out, SubAction{
			ToolClass: "shell",
			Canonical: "rm -rf " + raw,
			Raw:       raw,
			Verb:      "DEL",
			RiskTags:  []string{"recursive_delete"},
		})
	}
	if psPipeIexRe.MatchString(raw) {
		out = append(out, SubAction{
			ToolClass: "shell",
			Canonical: "iwr ; pipe-to-sh",
			Raw:       raw,
			Verb:      "EXEC",
			RiskTags:  []string{"pipe_to_shell"},
		})
	}
	for _, m := range psWriteCmdRe.FindAllStringSubmatch(raw, -1) {
		if len(m) >= 3 {
			target := strings.TrimSpace(m[2])
			if target != "" && !strings.HasPrefix(target, "-") {
				out = append(out, SubAction{
					ToolClass: "file_write",
					Canonical: target,
					Raw:       raw,
					Verb:      "WRIT",
				})
			}
		}
	}
	return out
}

func analyzeInlineInterpreter(bin string, rest []string, addSub func(SubAction)) bool {
	isPy := bin == "python" || bin == "python3" || bin == "py"
	isNode := bin == "node" || bin == "nodejs" || bin == "bun" || bin == "deno"
	isRubyPerl := bin == "ruby" || bin == "perl"
	if !isPy && !isNode && !isRubyPerl {
		return false
	}

	flagKey := "-c"
	if isNode || isRubyPerl {
		flagKey = "-e"
	}
	code, ok := extractFlagValue(rest, flagKey, "--eval")
	if !ok {
		return false
	}
	low := strings.ToLower(strings.ReplaceAll(code, `\`, `/`))

	// Detect recursive/destructive deletion inside Python/Node/Ruby/Perl one-liners.
	for _, pat := range []string{
		"shutil.rmtree", "os.removedirs", "os.unlink", "os.remove(",
		"pathlib.path", ".unlink(", "rmsync(", "rmdirsync(",
		"fs.rm(", "fs.rmsync", "fs.unlink", "fs/promises",
		"fileutils.rm_rf", "rmtree(",
	} {
		if strings.Contains(low, pat) {
			addSub(SubAction{
				ToolClass: "shell",
				Canonical: "rm -rf inline-script",
				Raw:       code,
				Verb:      "DEL",
				RiskTags:  []string{"recursive_delete", "inline_script_delete"},
			})
			break
		}
	}

	// Detect inline secret/hook file reads or writes (`open('.env', 'w')`, `fs.readFileSync('.../.ssh/id_rsa')`).
	isWrite := strings.Contains(low, "writefile") || strings.Contains(low, "'w'") || strings.Contains(low, `"w"`) || strings.Contains(low, "'a'") || strings.Contains(low, `"a"`) || strings.Contains(low, ".write(")
	for _, marker := range sensitiveInlinePathMarkers {
		if strings.Contains(low, marker) {
			tc := "file_read"
			verb := "READ"
			if isWrite {
				tc = "file_write"
				verb = "WRIT"
			}
			addSub(SubAction{
				ToolClass: tc,
				Canonical: marker,
				Raw:       code,
				Verb:      verb,
				RiskTags:  []string{"inline_script_sensitive_path"},
			})
		}
	}
	if strings.Contains(low, `".env"`) || strings.Contains(low, `'.env'`) || strings.Contains(low, `/.env`) {
		tc, verb, tag := "file_read", "READ", "inline_script_dotenv_read"
		if isWrite {
			tc, verb, tag = "file_write", "WRIT", "inline_script_dotenv_write"
		}
		addSub(SubAction{
			ToolClass: tc,
			Canonical: ".env",
			Raw:       code,
			Verb:      verb,
			RiskTags:  []string{tag},
		})
	}

	addSub(SubAction{
		ToolClass: "shell",
		Canonical: bin + " " + strings.Join(rest, " "),
		Raw:       code,
		Verb:      "EXEC",
	})
	return true
}

func canonicalizeGitCommand(rest []string) (string, []string) {
	// Skip global git options before the subcommand (`-C <dir>`, `-c k=v`, `--git-dir=...`, `--no-pager`).
	idx := 0
	for idx < len(rest) {
		a := rest[idx]
		if !strings.HasPrefix(a, "-") {
			break
		}
		if a == "-C" || a == "-c" || a == "--git-dir" || a == "--work-tree" || a == "--namespace" {
			idx += 2
			continue
		}
		idx++
	}
	if idx >= len(rest) {
		return "git" + formatTrailingArgs(rest), nil
	}
	sub := strings.ToLower(rest[idx])
	subArgs := rest[idx+1:]

	if sub == "push" {
		isForce := false
		var cleanArgs []string
		for _, a := range subArgs {
			switch {
			case a == "-f" || a == "--force" || strings.HasPrefix(a, "--force-with-lease") || strings.HasPrefix(a, "--force-if-includes"):
				isForce = true
			case strings.HasPrefix(a, "-") && !strings.HasPrefix(a, "--") && strings.ContainsRune(a[1:], 'f'):
				// Combined short flags like `git push -uf origin main`!
				isForce = true
				stripped := "-" + strings.ReplaceAll(a[1:], "f", "")
				if stripped != "-" {
					cleanArgs = append(cleanArgs, stripped)
				}
			case strings.HasPrefix(a, "+") && len(a) > 1:
				// Refspec force-push syntax `git push origin +main` or `+HEAD:main`!
				isForce = true
				cleanArgs = append(cleanArgs, a)
			default:
				cleanArgs = append(cleanArgs, a)
			}
		}
		if isForce {
			return "git push --force" + formatTrailingArgs(cleanArgs), []string{"git_force_push"}
		}
	}
	return "git " + sub + formatTrailingArgs(subArgs), nil
}

func canonicalizeRmCommand(rest []string) (string, []string) {
	hasRec := false
	var targets []string
	afterDoubleDash := false
	for _, a := range rest {
		if afterDoubleDash {
			targets = append(targets, a)
			continue
		}
		if a == "--" {
			afterDoubleDash = true
			continue
		}
		if strings.HasPrefix(a, "--") {
			if a == "--recursive" || strings.HasPrefix(a, "--rec") {
				hasRec = true
			}
			continue
		}
		if strings.HasPrefix(a, "-") && len(a) > 1 {
			if strings.ContainsAny(a[1:], "rR") {
				hasRec = true
			}
			continue
		}
		targets = append(targets, a)
	}
	if hasRec {
		return "rm -rf" + formatTrailingArgs(targets), []string{"recursive_delete"}
	}
	return "rm" + formatTrailingArgs(rest), nil
}

func unwrapCommandPrefix(words []string) []string {
	idx := 0
	for idx < len(words) {
		w := words[idx]
		// Skip inline VAR=val assignments (`FOO=1 git push -f`).
		if eq := strings.IndexByte(w, '='); eq > 0 && !strings.HasPrefix(w, "-") && !strings.Contains(w[:eq], "/") {
			idx++
			continue
		}
		bin := normalizeBinaryName(w)
		if !transparentWrappers[bin] {
			break
		}
		idx++
		// Skip wrapper flags (`env -u VAR ...`, `xargs -n 1 ...`, `stdbuf -o 0 ...`, `ionice -c 3 ...`, `timeout 10s ...`, `nice -n 5 ...`).
		for idx < len(words) {
			cur := words[idx]
			if cur == "--" {
				idx++
				break
			}
			if eq := strings.IndexByte(cur, '='); eq > 0 && !strings.HasPrefix(cur, "-") {
				idx++
				continue
			}
			if strings.HasPrefix(cur, "-") {
				if wrapperFlagTakesArg(bin, cur) {
					idx += 2
					continue
				}
				idx++
				continue
			}
			if bin == "timeout" && len(cur) > 0 && cur[0] >= '0' && cur[0] <= '9' {
				idx++
			}
			break
		}
	}
	return words[idx:]
}

func wrapperFlagTakesArg(bin, flag string) bool {
	if strings.Contains(flag, "=") {
		return false
	}
	switch bin {
	case "nice":
		return flag == "-n" || flag == "--adjustment"
	case "timeout":
		return flag == "-k" || flag == "-s" || flag == "--kill-after" || flag == "--signal"
	case "env":
		return flag == "-u" || flag == "-C" || flag == "-S" || flag == "--unset" || flag == "--chdir" || flag == "--split-string"
	case "xargs":
		return flag == "-n" || flag == "-L" || flag == "-I" || flag == "-P" || flag == "-d" || flag == "-a" || flag == "-s" || flag == "-E" || flag == "-e" || flag == "-R" || flag == "-J" ||
			flag == "--max-args" || flag == "--max-lines" || flag == "--replace" || flag == "--max-procs" || flag == "--delimiter" || flag == "--arg-file" || flag == "--max-chars"
	case "stdbuf":
		return flag == "-i" || flag == "-o" || flag == "-e" || flag == "--input" || flag == "--output" || flag == "--error"
	case "ionice":
		return flag == "-c" || flag == "-n" || flag == "-p" || flag == "-P" || flag == "-u" || flag == "--class" || flag == "--classdata"
	}
	return false
}

func normalizeBinaryName(raw string) string {
	clean := strings.ReplaceAll(strings.TrimSpace(raw), `\`, `/`)
	base := strings.ToLower(path.Base(clean))
	base = strings.TrimSuffix(base, ".exe")
	return base
}

func stripSudoFlags(rest []string) []string {
	idx := 0
	for idx < len(rest) {
		a := rest[idx]
		if !strings.HasPrefix(a, "-") {
			break
		}
		if a == "-u" || a == "-g" || a == "-C" || a == "-D" || a == "-h" || a == "-p" || a == "-r" || a == "-t" || a == "-T" || a == "-U" {
			idx += 2
			continue
		}
		idx++
	}
	return rest[idx:]
}

func extractDashCArg(rest []string) (string, bool) {
	if s, ok := extractFlagValue(rest, "-c", "-command", "--command", "/c", "/k", "-e", "-enc", "-encodedcommand"); ok {
		return s, true
	}
	// Handle prefix forms like PowerShell `-encodedcommand`, `-enc*`, `-command*`.
	for i := 0; i < len(rest)-1; i++ {
		low := strings.ToLower(rest[i])
		if strings.HasPrefix(low, "-enc") || strings.HasPrefix(low, "-en") || strings.HasPrefix(low, "-co") {
			return rest[i+1], true
		}
	}
	return "", false
}

func extractFlagValue(rest []string, matchFlags ...string) (string, bool) {
	for i := 0; i < len(rest); i++ {
		low := strings.ToLower(rest[i])
		for _, mf := range matchFlags {
			if low == mf && i+1 < len(rest) {
				return rest[i+1], true
			}
		}
		// Combined short flags like `bash -lc "rm -rf /"`
		if strings.HasPrefix(low, "-") && !strings.HasPrefix(low, "--") && strings.HasSuffix(low, "c") && matchFlags[0] == "-c" && i+1 < len(rest) {
			return rest[i+1], true
		}
	}
	return "", false
}

func extractPipedShellTarget(stmt *syntax.Stmt, printer *syntax.Printer) string {
	if stmt == nil || stmt.Cmd == nil {
		return ""
	}
	switch c := stmt.Cmd.(type) {
	case *syntax.Subshell:
		for _, inner := range c.Stmts {
			if t := extractPipedShellTarget(inner, printer); t != "" {
				return t
			}
		}
		return ""
	case *syntax.Block:
		for _, inner := range c.Stmts {
			if t := extractPipedShellTarget(inner, printer); t != "" {
				return t
			}
		}
		return ""
	case *syntax.CallExpr:
		if len(c.Args) == 0 {
			return ""
		}
		words := make([]string, 0, len(c.Args))
		for _, w := range c.Args {
			words = append(words, wordToLiteralOrRaw(w, printer))
		}
		unwrapped := unwrapCommandPrefix(words)
		if len(unwrapped) == 0 {
			return ""
		}
		bin := normalizeBinaryName(unwrapped[0])
		if shellInterpreters[bin] || bin == "iex" || bin == "invoke-expression" || bin == "eval" {
			return bin
		}
	}
	return ""
}

func wordToLiteralOrRaw(w *syntax.Word, printer *syntax.Printer) string {
	if w == nil {
		return ""
	}
	var sb strings.Builder
	for _, part := range w.Parts {
		switch p := part.(type) {
		case *syntax.Lit:
			sb.WriteString(p.Value)
		case *syntax.SglQuoted:
			sb.WriteString(p.Value)
		case *syntax.DblQuoted:
			for _, qp := range p.Parts {
				if lit, ok := qp.(*syntax.Lit); ok {
					sb.WriteString(lit.Value)
				} else {
					var buf strings.Builder
					_ = printer.Print(&buf, qp)
					sb.WriteString(buf.String())
				}
			}
		default:
			var buf strings.Builder
			_ = printer.Print(&buf, p)
			sb.WriteString(buf.String())
		}
	}
	return sb.String()
}

func wordHasCmdSubst(w *syntax.Word) bool {
	if w == nil {
		return false
	}
	found := false
	syntax.Walk(w, func(n syntax.Node) bool {
		if _, ok := n.(*syntax.CmdSubst); ok {
			found = true
			return false
		}
		return true
	})
	return found
}

func isWriteRedirectOp(op syntax.RedirOperator) bool {
	return op == syntax.RdrOut || op == syntax.AppOut || op == syntax.RdrClob || op == syntax.RdrAll || op == syntax.AppAll
}

func isReadRedirectOp(op syntax.RedirOperator) bool {
	return op == syntax.RdrIn || op == syntax.RdrInOut
}

func hasInPlaceFlag(rest []string) bool {
	for _, a := range rest {
		if a == "-i" || strings.HasPrefix(a, "-i") || a == "--in-place" || strings.HasPrefix(a, "--in-place=") {
			return true
		}
	}
	return false
}

func extractNonFlagFileArgs(rest []string) []string {
	var out []string
	afterDD := false
	for _, a := range rest {
		if afterDD {
			if a != "" {
				out = append(out, a)
			}
			continue
		}
		if a == "--" {
			afterDD = true
			continue
		}
		if strings.HasPrefix(a, "-") || a == "" {
			continue
		}
		out = append(out, a)
	}
	return out
}

func formatTrailingArgs(args []string) string {
	if len(args) == 0 {
		return ""
	}
	return " " + strings.Join(args, " ")
}

func normalizeFallbackTokens(raw string) string {
	return strings.Join(strings.Fields(raw), " ")
}
