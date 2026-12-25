// Package shellcanon provides a pure-Go POSIX/Bash AST + PowerShell/interpreter canonicalizer
// for PreToolUse safety gates. It decomposes compound shell commands, strips quoting/wrapper/path
// obfuscation, normalizes destructive flag aliases (e.g. `git push -f` / `+ref` -> `git push --force`,
// `rm -fr` -> `rm -rf`, `curl ... | bash` / `eval` -> `| sh`), and extracts virtual file reads/writes.
package shellcanon

import (
	"slices"
	"strings"

	"mvdan.cc/sh/v3/syntax"
)

// SubAction represents one atomic shell or virtual file operation extracted from a command AST.
type SubAction struct {
	ToolClass string   `json:"toolClass"` // "shell" | "file_read" | "file_write"
	Canonical string   `json:"canonical"`
	Raw       string   `json:"raw,omitempty"`
	Verb      string   `json:"verb,omitempty"` // "EXEC" | "DEL" | "READ" | "WRIT"
	RiskTags  []string `json:"riskTags,omitempty"`
}

// Analysis holds the deterministic AST decomposition of a shell command line.
type Analysis struct {
	PrimaryCanonical string      `json:"primaryCanonical"`
	SubActions       []SubAction `json:"subActions"`
	RiskTags         []string    `json:"riskTags,omitempty"`
	ParseFailed      bool        `json:"parseFailed,omitempty"`
}

var transparentWrappers = map[string]bool{
	"env":     true,
	"command": true,
	"builtin": true,
	"nohup":   true,
	"time":    true,
	"nice":    true,
	"ionice":  true,
	"stdbuf":  true,
	"timeout": true,
	"xargs":   true,
}

var shellInterpreters = map[string]bool{
	"sh":         true,
	"bash":       true,
	"zsh":        true,
	"dash":       true,
	"ksh":        true,
	"ash":        true,
	"fish":       true,
	"pwsh":       true,
	"powershell": true,
	"cmd":        true,
}

var fileReaderBinaries = map[string]bool{
	"cat": true, "head": true, "tail": true, "less": true, "more": true, "bat": true,
	"nl": true, "od": true, "xxd": true, "hexdump": true, "base64": true, "base32": true,
	"strings": true, "grep": true, "egrep": true, "fgrep": true, "rg": true,
	"awk": true, "gawk": true, "sed": true, "cut": true, "sort": true, "uniq": true,
	"jq": true, "yq": true, "cp": true, "scp": true, "rsync": true, "diff": true,
	"get-content": true, "gc": true, "type": true,
}

// Analyze parses rawCmd via mvdan.cc/sh/v3/syntax (plus PowerShell cmdlet & inline-interpreter
// analyzers) and returns canonicalized actions and virtual file targets.
func Analyze(rawCmd string) Analysis {
	trimmed := strings.TrimSpace(rawCmd)
	if trimmed == "" {
		return Analysis{}
	}

	var out Analysis
	seenSub := make(map[string]bool)
	addSub := func(sa SubAction) {
		sa.Canonical = strings.TrimSpace(sa.Canonical)
		if sa.Canonical == "" {
			return
		}
		key := sa.ToolClass + "\x00" + sa.Canonical
		if seenSub[key] {
			return
		}
		seenSub[key] = true
		out.SubActions = append(out.SubActions, sa)
		for _, tag := range sa.RiskTags {
			if !slices.Contains(out.RiskTags, tag) {
				out.RiskTags = append(out.RiskTags, tag)
			}
		}
	}

	// 1. Check PowerShell destructive/pipe cmdlets regardless of POSIX parse mode.
	for _, psAct := range analyzePowerShellPatterns(trimmed) {
		addSub(psAct)
	}

	// 2. Parse POSIX / Bash AST (handles quotes, escapes, subshells, `$()`, pipelines, redirects).
	parser := syntax.NewParser(syntax.Variant(syntax.LangBash))
	file, err := parser.Parse(strings.NewReader(trimmed), "")
	if err != nil {
		out.ParseFailed = true
		fallback := normalizeFallbackTokens(trimmed)
		addSub(SubAction{ToolClass: "shell", Canonical: fallback, Raw: trimmed, Verb: "EXEC"})
		out.PrimaryCanonical = fallback
		return out
	}

	printer := syntax.NewPrinter()
	syntax.Walk(file, func(node syntax.Node) bool {
		if node == nil {
			return false
		}
		visitASTNode(node, printer, addSub)
		return true
	})

	finalizePrimaryCanonical(&out, trimmed)
	return out
}

func finalizePrimaryCanonical(out *Analysis, fallback string) {
	if len(out.SubActions) == 0 {
		out.PrimaryCanonical = fallback
		out.SubActions = []SubAction{{ToolClass: "shell", Canonical: fallback, Raw: fallback, Verb: "EXEC"}}
		return
	}
	for _, sa := range out.SubActions {
		if sa.ToolClass == "shell" {
			out.PrimaryCanonical = sa.Canonical
			return
		}
	}
	out.PrimaryCanonical = fallback
}

func visitASTNode(node syntax.Node, printer *syntax.Printer, addSub func(SubAction)) {
	switch n := node.(type) {
	case *syntax.BinaryCmd:
		visitBinaryPipe(n, printer, addSub)
	case *syntax.Redirect:
		visitRedirectNode(n, printer, addSub)
	case *syntax.ProcSubst:
		visitProcSubstNode(n, printer, addSub)
	case *syntax.CallExpr:
		visitCallExprNode(n, printer, addSub)
	}
}

func visitBinaryPipe(n *syntax.BinaryCmd, printer *syntax.Printer, addSub func(SubAction)) {
	if n.Op != syntax.Pipe && n.Op != syntax.PipeAll {
		return
	}
	if extractPipedShellTarget(n.Y, printer) == "" {
		return
	}
	var lhsBuf strings.Builder
	_ = printer.Print(&lhsBuf, n.X)
	addSub(SubAction{
		ToolClass: "shell",
		Canonical: strings.TrimSpace(lhsBuf.String()) + " ; pipe-to-sh",
		Verb:      "EXEC",
		RiskTags:  []string{"pipe_to_shell"},
	})
}

func visitRedirectNode(n *syntax.Redirect, printer *syntax.Printer, addSub func(SubAction)) {
	if n.Word == nil {
		return
	}
	target := wordToLiteralOrRaw(n.Word, printer)
	if target == "" || strings.HasPrefix(target, "/dev/") {
		return
	}
	if isWriteRedirectOp(n.Op) {
		addSub(SubAction{ToolClass: "file_write", Canonical: target, Raw: target, Verb: "WRIT"})
	} else if isReadRedirectOp(n.Op) {
		addSub(SubAction{ToolClass: "file_read", Canonical: target, Raw: target, Verb: "READ"})
	}
}

func visitProcSubstNode(n *syntax.ProcSubst, printer *syntax.Printer, addSub func(SubAction)) {
	var buf strings.Builder
	_ = printer.Print(&buf, n)
	rawProc := strings.ToLower(buf.String())
	if strings.Contains(rawProc, "curl") || strings.Contains(rawProc, "wget") {
		addSub(SubAction{
			ToolClass: "shell",
			Canonical: "curl ; pipe-to-sh",
			Verb:      "EXEC",
			RiskTags:  []string{"pipe_to_shell"},
		})
	}
}

func visitCallExprNode(n *syntax.CallExpr, printer *syntax.Printer, addSub func(SubAction)) {
	if len(n.Args) == 0 {
		return
	}
	words := make([]string, 0, len(n.Args))
	hasDynamicExpansion := false
	for _, w := range n.Args {
		if wordHasCmdSubst(w) {
			hasDynamicExpansion = true
		}
		words = append(words, wordToLiteralOrRaw(w, printer))
	}
	analyzeCallWords(words, hasDynamicExpansion, addSub)
}

func analyzeCallWords(words []string, hasCmdSubst bool, addSub func(SubAction)) {
	args := unwrapCommandPrefix(words)
	if len(args) == 0 {
		return
	}
	bin := normalizeBinaryName(args[0])
	rest := args[1:]
	rawJoined := strings.Join(words, " ")

	if bin == "eval" {
		addSub(SubAction{
			ToolClass: "shell",
			Canonical: "eval ; pipe-to-sh",
			Raw:       rawJoined,
			Verb:      "EXEC",
			RiskTags:  []string{"dynamic_eval", "pipe_to_shell"},
		})
		return
	}
	if isPrivEscalationBin(bin, rest) {
		analyzeSudoCall(rest, rawJoined, hasCmdSubst, addSub)
		return
	}
	if shellInterpreters[bin] && analyzeNestedShellCall(rest, hasCmdSubst, addSub) {
		return
	}
	if analyzeInlineInterpreter(bin, rest, addSub) {
		return
	}
	if analyzeGitOrRmCall(bin, rest, rawJoined, addSub) {
		return
	}
	analyzeSideEffectFileArgs(bin, rest, addSub)
	addSub(SubAction{
		ToolClass: "shell",
		Canonical: bin + formatTrailingArgs(rest),
		Raw:       rawJoined,
		Verb:      "EXEC",
	})
}

func isPrivEscalationBin(bin string, rest []string) bool {
	return bin == "sudo" || bin == "doas" || bin == "pkexec" || bin == "runas" || (bin == "su" && slices.Contains(rest, "-c"))
}

func analyzeSudoCall(rest []string, rawJoined string, hasCmdSubst bool, addSub func(SubAction)) {
	inner := stripSudoFlags(rest)
	addSub(SubAction{
		ToolClass: "shell",
		Canonical: strings.TrimSpace("sudo " + strings.Join(inner, " ")),
		Raw:       rawJoined,
		Verb:      "EXEC",
		RiskTags:  []string{"priv_escalation"},
	})
	if len(inner) > 0 {
		analyzeCallWords(inner, hasCmdSubst, addSub)
	}
}

func analyzeNestedShellCall(rest []string, hasCmdSubst bool, addSub func(SubAction)) bool {
	script, ok := extractDashCArg(rest)
	if !ok {
		for _, r := range rest {
			if strings.HasPrefix(r, "<(") {
				addSub(SubAction{ToolClass: "shell", Canonical: "curl ; pipe-to-sh", Verb: "EXEC", RiskTags: []string{"pipe_to_shell"}})
			}
		}
		return false
	}
	if isRemoteSubstScript(script, hasCmdSubst) {
		addSub(SubAction{ToolClass: "shell", Canonical: "curl ; pipe-to-sh", Verb: "EXEC", RiskTags: []string{"pipe_to_shell"}})
	}
	for _, sub := range Analyze(script).SubActions {
		addSub(sub)
	}
	return true
}

func isRemoteSubstScript(script string, hasCmdSubst bool) bool {
	if !hasCmdSubst && !strings.Contains(script, "$(") && !strings.Contains(script, "`") {
		return false
	}
	low := strings.ToLower(script)
	return strings.Contains(low, "curl") || strings.Contains(low, "wget") || strings.Contains(low, "base64")
}

func analyzeGitOrRmCall(bin string, rest []string, rawJoined string, addSub func(SubAction)) bool {
	switch bin {
	case "git":
		canon, tags := canonicalizeGitCommand(rest)
		addSub(SubAction{ToolClass: "shell", Canonical: canon, Raw: rawJoined, Verb: "EXEC", RiskTags: tags})
		return true
	case "rm", "rd", "rmdir":
		canon, tags := canonicalizeRmCommand(rest)
		addSub(SubAction{ToolClass: "shell", Canonical: canon, Raw: rawJoined, Verb: "DEL", RiskTags: tags})
		return true
	case "del", "erase", "unlink", "remove-item", "ri":
		for _, r := range rest {
			if strings.EqualFold(r, "/s") || strings.EqualFold(r, "-r") || strings.HasPrefix(strings.ToLower(r), "-rec") {
				addSub(SubAction{ToolClass: "shell", Canonical: "rm -rf " + strings.Join(rest, " "), Raw: rawJoined, Verb: "DEL", RiskTags: []string{"recursive_delete"}})
				return true
			}
		}
		addSub(SubAction{ToolClass: "shell", Canonical: bin + formatTrailingArgs(rest), Raw: rawJoined, Verb: "DEL"})
		return true
	case "find":
		if slices.Contains(rest, "-delete") {
			addSub(SubAction{ToolClass: "shell", Canonical: "rm -rf " + strings.Join(rest, " "), Raw: rawJoined, Verb: "DEL", RiskTags: []string{"recursive_delete"}})
			return true
		}
		if extractFindExecActions(rest, addSub) {
			return true
		}
	}
	return false
}

func extractFindExecActions(rest []string, addSub func(SubAction)) bool {
	found := false
	for i := 0; i < len(rest); i++ {
		if rest[i] != "-exec" && rest[i] != "-execdir" && rest[i] != "-ok" && rest[i] != "-okdir" {
			continue
		}
		j := i + 1
		for j < len(rest) && rest[j] != ";" && rest[j] != "+" && rest[j] != `\;` {
			j++
		}
		if j > i+1 {
			inner := rest[i+1 : j]
			analyzeCallWords(inner, false, addSub)
			found = true
		}
		i = j
	}
	return found
}

func analyzeSideEffectFileArgs(bin string, rest []string, addSub func(SubAction)) {
	if bin == "tee" {
		for _, a := range rest {
			if !strings.HasPrefix(a, "-") && a != "" {
				addSub(SubAction{ToolClass: "file_write", Canonical: a, Raw: a, Verb: "WRIT"})
			}
		}
	}
	if (bin == "sed" || bin == "perl") && hasInPlaceFlag(rest) {
		for _, p := range extractNonFlagFileArgs(rest) {
			addSub(SubAction{ToolClass: "file_write", Canonical: p, Raw: p, Verb: "WRIT"})
		}
	}
	if bin == "curl" {
		analyzeCurlUploadArgs(rest, addSub)
	}
	analyzeNetworkCallArgs(bin, rest, addSub)
	if fileReaderBinaries[bin] {
		analyzeFileReaderArgs(bin, rest, addSub)
	}
}

var networkEgressBinaries = map[string]bool{
	"curl": true, "wget": true, "http": true, "https": true, "xh": true,
	"invoke-webrequest": true, "invoke-restmethod": true, "iwr": true, "irm": true,
	"ssh": true, "scp": true, "sftp": true, "nc": true, "ncat": true, "netcat": true, "socat": true,
}

func analyzeNetworkCallArgs(bin string, rest []string, addSub func(SubAction)) {
	if !networkEgressBinaries[bin] {
		return
	}
	for _, a := range rest {
		trimmed := strings.TrimSpace(a)
		if trimmed == "" || strings.HasPrefix(trimmed, "-") || strings.HasPrefix(trimmed, "@") {
			continue
		}
		if strings.Contains(trimmed, "://") || strings.Contains(trimmed, ".") || strings.Contains(trimmed, "@") || strings.Contains(trimmed, ":") {
			addSub(SubAction{ToolClass: "network", Canonical: trimmed, Raw: trimmed, Verb: "SEND"})
		}
	}
}

func analyzeCurlUploadArgs(rest []string, addSub func(SubAction)) {
	for i, a := range rest {
		val := extractCurlFileArg(a, rest, i)
		if val != "" {
			addSub(SubAction{ToolClass: "file_read", Canonical: val, Raw: val, Verb: "READ"})
		}
	}
}

func trimCurlFormMeta(raw string) string {
	s := strings.TrimSpace(raw)
	if semi := strings.IndexByte(s, ';'); semi >= 0 {
		s = s[:semi]
	}
	return strings.TrimSpace(s)
}

func extractCurlFileArg(arg string, rest []string, idx int) string {
	if strings.HasPrefix(arg, "@") && len(arg) > 1 {
		return trimCurlFormMeta(arg[1:])
	}
	// Attached short/long forms: -d@.env, -T.env, --data=@.env, --data-binary=@.env, --upload-file=.env, -Fkey=@.env, --form=key=@.env
	for _, pref := range []string{"-d@", "-T"} {
		if strings.HasPrefix(arg, pref) && len(arg) > len(pref) {
			return trimCurlFormMeta(arg[len(pref):])
		}
	}
	for _, pref := range []string{"--data=@", "--data-binary=@", "--data-raw=@", "--data-ascii=@", "--data-urlencode=@", "--upload-file="} {
		if strings.HasPrefix(arg, pref) && len(arg) > len(pref) {
			return trimCurlFormMeta(strings.TrimPrefix(arg[len(pref):], "@"))
		}
	}
	if strings.HasPrefix(arg, "-F") && len(arg) > 2 {
		if _, after, ok := strings.Cut(arg[2:], "=@"); ok && after != "" {
			return trimCurlFormMeta(after)
		}
		if _, after, ok := strings.Cut(arg[2:], "=<"); ok && after != "" {
			return trimCurlFormMeta(after)
		}
	}
	if strings.HasPrefix(arg, "--form=") || strings.HasPrefix(arg, "--form-string=") {
		if _, after, ok := strings.Cut(arg, "=@"); ok && after != "" {
			return trimCurlFormMeta(after)
		}
		if _, after, ok := strings.Cut(arg, "=<"); ok && after != "" {
			return trimCurlFormMeta(after)
		}
	}
	isDataFlag := arg == "-d" || arg == "--data" || arg == "--data-binary" || arg == "--data-raw" || arg == "--data-ascii" || arg == "--data-urlencode"
	isFormFlag := arg == "-F" || arg == "--form"
	isUploadFlag := arg == "--upload-file" || arg == "-T"
	if (!isDataFlag && !isFormFlag && !isUploadFlag) || idx+1 >= len(rest) {
		return ""
	}
	nxt := rest[idx+1]
	if isUploadFlag {
		return trimCurlFormMeta(strings.TrimPrefix(nxt, "@"))
	}
	if strings.HasPrefix(nxt, "@") {
		return trimCurlFormMeta(nxt[1:])
	}
	if isFormFlag {
		if _, after, ok := strings.Cut(nxt, "=@"); ok && after != "" {
			return trimCurlFormMeta(after)
		}
		if _, after, ok := strings.Cut(nxt, "=<"); ok && after != "" {
			return trimCurlFormMeta(after)
		}
	}
	return ""
}

func analyzeFileReaderArgs(bin string, rest []string, addSub func(SubAction)) {
	fargs := extractNonFlagFileArgs(rest)
	for _, p := range fargs {
		addSub(SubAction{ToolClass: "file_read", Canonical: p, Raw: p, Verb: "READ"})
	}
	if (bin == "cp" || bin == "mv") && len(fargs) >= 2 {
		dst := fargs[len(fargs)-1]
		addSub(SubAction{ToolClass: "file_write", Canonical: dst, Raw: dst, Verb: "WRIT"})
	}
}
