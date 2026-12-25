package shellcanon

import (
	"encoding/base64"
	"slices"
	"strings"
	"sync"
	"unicode/utf16"

	"github.com/odvcencio/gotreesitter"
	tsjs "github.com/odvcencio/gotreesitter/grammars/javascript"
	tsps "github.com/odvcencio/gotreesitter/grammars/powershell"
	tspy "github.com/odvcencio/gotreesitter/grammars/python"
)

var (
	tsOnce sync.Once
	psLang *gotreesitter.Language
	pyLang *gotreesitter.Language
	jsLang *gotreesitter.Language
	psPool *gotreesitter.ParserPool
	pyPool *gotreesitter.ParserPool
	jsPool *gotreesitter.ParserPool
)

func initTreeSitterPools() {
	tsOnce.Do(func() {
		psLang = tsps.Language()
		pyLang = tspy.Language()
		jsLang = tsjs.Language()
		psPool = gotreesitter.NewParserPool(psLang)
		pyPool = gotreesitter.NewParserPool(pyLang)
		jsPool = gotreesitter.NewParserPool(jsLang)
	})
}

func parseWithPool(pool *gotreesitter.ParserPool, src []byte) (*gotreesitter.Tree, error) {
	p := gotreesitter.NewParser(langForPool(pool))
	return p.Parse(src)
}

func langForPool(pool *gotreesitter.ParserPool) *gotreesitter.Language {
	switch pool {
	case psPool:
		return psLang
	case pyPool:
		return pyLang
	default:
		return jsLang
	}
}

// analyzePowerShellAST unwraps `cmd /c` and `-EncodedCommand` UTF-16LE payloads, then walks the
// pure-Go gotreesitter PowerShell AST (`grammars/powershell`) to extract cmdlet calls, pipelines,
// file writes, network targets, recursive deletes, and dynamic-eval (`iex`) obfuscation.
func analyzePowerShellAST(raw string) []SubAction {
	initTreeSitterPools()
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return nil
	}

	var out []SubAction
	// 1. Tiny unwrapper for `cmd /c`, `cmd /k`, and PowerShell `-EncodedCommand` UTF-16LE before AST parse.
	script, wasEncoded, encodeFailed := unwrapCmdOrPowerShellEnvelope(trimmed)
	if wasEncoded {
		out = append(out, SubAction{
			ToolClass: "shell",
			Canonical: "pwsh -encodedcommand ; pipe-to-sh",
			Raw:       raw,
			Verb:      "EXEC",
			RiskTags:  []string{"encoded_command", "obfuscated_exec", "pipe_to_shell"},
		})
		if encodeFailed {
			// Fail closed on malformed/unparseable -EncodedCommand payloads.
			return out
		}
	}

	src := []byte(script)
	tree, err := parseWithPool(psPool, src)
	if err != nil || tree == nil || tree.RootNode() == nil {
		if wasEncoded {
			return out
		}
		return nil
	}
	defer tree.Release()

	root := tree.RootNode()
	gotreesitter.Walk(root, func(n *gotreesitter.Node, _ int) gotreesitter.WalkAction {
		if n == nil {
			return gotreesitter.WalkContinue
		}
		typ := n.Type(psLang)
		switch typ {
		case "pipeline":
			inspectPowerShellPipelineNode(n, src, raw, &out)
		case "command":
			inspectPowerShellCommandNode(n, src, raw, &out)
		}
		return gotreesitter.WalkContinue
	})
	return out
}

func inspectPowerShellPipelineNode(n *gotreesitter.Node, src []byte, raw string, out *[]SubAction) {
	// Collect command stages inside a PowerShell pipeline (`iwr ... | iex`).
	var stages []string
	for i := 0; i < n.NamedChildCount(); i++ {
		ch := n.NamedChild(i)
		if ch == nil {
			continue
		}
		name := extractFirstPSCommandName(ch, src)
		if name != "" {
			stages = append(stages, normalizeBinaryName(name))
		}
	}
	if len(stages) >= 2 {
		for _, rhs := range stages[1:] {
			if psEvalCmds[rhs] {
				*out = append(*out, SubAction{
					ToolClass: "shell",
					Canonical: "iwr ; pipe-to-sh",
					Raw:       raw,
					Verb:      "EXEC",
					RiskTags:  []string{"pipe_to_shell", "obfuscated_exec"},
				})
				return
			}
		}
	}
}

func extractFirstPSCommandName(n *gotreesitter.Node, src []byte) string {
	var found string
	gotreesitter.Walk(n, func(c *gotreesitter.Node, _ int) gotreesitter.WalkAction {
		if found != "" || c == nil {
			return gotreesitter.WalkStop
		}
		t := c.Type(psLang)
		if t == "command_name" || t == "command_name_expr" {
			found = strings.TrimSpace(c.Text(src))
			return gotreesitter.WalkStop
		}
		return gotreesitter.WalkContinue
	})
	return found
}

func collectPSParamsAndArgs(n *gotreesitter.Node, src []byte) ([]string, []string) {
	var params, args []string
	gotreesitter.Walk(n, func(c *gotreesitter.Node, depth int) gotreesitter.WalkAction {
		if c == nil || depth == 0 {
			return gotreesitter.WalkContinue
		}
		if c != n && c.Type(psLang) == "command" {
			return gotreesitter.WalkSkipChildren
		}
		switch c.Type(psLang) {
		case "command_parameter":
			params = append(params, strings.ToLower(strings.TrimSpace(c.Text(src))))
		case "string_literal", "expandable_string_literal", "verbatim_string_characters":
			if lit := unquoteASTLiteral(c.Text(src)); lit != "" {
				args = append(args, lit)
			}
			return gotreesitter.WalkSkipChildren
		case "generic_token", "array_literal_expression":
			txt := strings.TrimSpace(c.Text(src))
			if strings.HasPrefix(txt, "-") || strings.HasPrefix(txt, "/") {
				params = append(params, strings.ToLower(txt))
			} else if txt != "" {
				args = append(args, unquoteASTLiteral(txt))
			}
			return gotreesitter.WalkSkipChildren
		}
		return gotreesitter.WalkContinue
	})
	return params, args
}

func inspectPowerShellCommandNode(n *gotreesitter.Node, src []byte, raw string, out *[]SubAction) {
	cmdName := normalizeBinaryName(extractFirstPSCommandName(n, src))
	if cmdName == "" {
		return
	}
	params, args := collectPSParamsAndArgs(n, src)
	combined := append(append([]string(nil), params...), args...)
	if psEvalCmds[cmdName] && (cmdName == "iex" || cmdName == "invoke-expression") {
		*out = append(*out, SubAction{
			ToolClass: "shell", Canonical: "iex ; pipe-to-sh", Raw: raw, Verb: "EXEC",
			RiskTags: []string{"dynamic_eval", "pipe_to_shell", "obfuscated_exec"},
		})
	}
	if (cmdName == "pwsh" || cmdName == "powershell") && hasEncodedCommandFlag(combined) {
		*out = append(*out, SubAction{
			ToolClass: "shell", Canonical: "pwsh -encodedcommand ; pipe-to-sh", Raw: raw, Verb: "EXEC",
			RiskTags: []string{"encoded_command", "obfuscated_exec", "pipe_to_shell"},
		})
	}
	if psDeleteCmds[cmdName] && hasPowerShellRecursiveFlag(combined) {
		*out = append(*out, SubAction{
			ToolClass: "shell", Canonical: "rm -rf " + strings.TrimSpace(n.Text(src)), Raw: raw, Verb: "DEL",
			RiskTags: []string{"recursive_delete"},
		})
	}
	emitPSArgEffects(cmdName, args, raw, out)
}

func emitPSArgEffects(cmdName string, args []string, raw string, out *[]SubAction) {
	if psWriteCmds[cmdName] {
		for _, a := range args {
			if a != "" && !strings.HasPrefix(a, "-") {
				*out = append(*out, SubAction{ToolClass: "file_write", Canonical: a, Raw: raw, Verb: "WRIT"})
				break
			}
		}
	}
	if fileReaderBinaries[cmdName] {
		for _, a := range args {
			if a != "" && !strings.HasPrefix(a, "-") {
				*out = append(*out, SubAction{ToolClass: "file_read", Canonical: a, Raw: raw, Verb: "READ"})
			}
		}
	}
	if networkEgressBinaries[cmdName] {
		for _, a := range args {
			if strings.Contains(a, "://") || looksLikeHostLiteral(a) {
				*out = append(*out, SubAction{ToolClass: "network", Canonical: a, Raw: raw, Verb: "SEND"})
			}
		}
	}
}

// analyzeScriptWithTreeSitter parses Python (`python -c`) and JavaScript (`node -e` / `bun -e` / `deno eval`)
// via pure-Go gotreesitter standalone grammars (`grammars/python`, `grammars/javascript`), failing closed on
// dynamic `eval`/`exec`/`Function` or syntax-broken obfuscation.
type scriptScanCtx struct {
	isPython bool
	lang     *gotreesitter.Language
	src      []byte
	rawCode  string
	addSub   func(SubAction)
}

func analyzeScriptWithTreeSitter(isPython bool, code string, addSub func(SubAction)) {
	initTreeSitterPools()
	pool, lang := jsPool, jsLang
	if isPython {
		pool, lang = pyPool, pyLang
	}
	src := []byte(code)
	tree, err := parseWithPool(pool, src)
	if err != nil || tree == nil || tree.RootNode() == nil {
		addSub(SubAction{
			ToolClass: "shell", Canonical: "eval ; pipe-to-sh", Raw: code, Verb: "EXEC",
			RiskTags: []string{"obfuscated_exec", "parse_error"},
		})
		return
	}
	defer tree.Release()

	sc := scriptScanCtx{isPython: isPython, lang: lang, src: src, rawCode: code, addSub: addSub}
	var callNames, stringLits []string
	gotreesitter.Walk(tree.RootNode(), func(n *gotreesitter.Node, _ int) gotreesitter.WalkAction {
		if n == nil {
			return gotreesitter.WalkContinue
		}
		switch n.Type(lang) {
		case "call", "call_expression", "new_expression":
			if fnName := extractCallFunctionName(n, lang, src); fnName != "" {
				callNames = append(callNames, fnName)
				inspectInlineCallNode(sc, fnName, n)
			}
		case "string", "string_literal", "template_string":
			if lit := extractTreeSitterStringValue(n, lang, src); lit != "" {
				stringLits = append(stringLits, lit)
			}
			return gotreesitter.WalkSkipChildren
		}
		return gotreesitter.WalkContinue
	})
	correlateScriptStringLiterals(code, callNames, stringLits, addSub)
}

func extractCallFunctionName(n *gotreesitter.Node, lang *gotreesitter.Language, src []byte) string {
	fnNode := n.ChildByFieldName("function", lang)
	if fnNode == nil && n.NamedChildCount() > 0 {
		fnNode = n.NamedChild(0)
	}
	if fnNode == nil {
		return ""
	}
	return strings.ToLower(strings.TrimSpace(fnNode.Text(src)))
}

func correlateScriptStringLiterals(code string, callNames, stringLits []string, addSub func(SubAction)) {
	hasNetCall := slices.ContainsFunc(callNames, isNetworkCallIdent)
	hasWriteCall := slices.ContainsFunc(callNames, isFileWriteCallIdent)
	hasReadCall := slices.ContainsFunc(callNames, isFileReadCallIdent)
	fileTC, fileVerb := "file_read", "READ"
	if hasWriteCall {
		fileTC, fileVerb = "file_write", "WRIT"
	}
	for _, rawLit := range stringLits {
		normLit := strings.ReplaceAll(strings.TrimSpace(rawLit), `\`, `/`)
		lowLit := strings.ToLower(normLit)
		for _, marker := range sensitiveInlinePathMarkers {
			if strings.Contains(lowLit, marker) {
				addSub(SubAction{ToolClass: fileTC, Canonical: marker, Raw: code, Verb: fileVerb, RiskTags: []string{"inline_script_sensitive_path"}})
			}
		}
		if strings.Contains(normLit, "://") || (hasNetCall && looksLikeHostLiteral(normLit)) {
			addSub(SubAction{ToolClass: "network", Canonical: normLit, Raw: code, Verb: "SEND"})
			continue
		}
		if (hasReadCall || hasWriteCall) && looksLikeFilePathLiteral(normLit) {
			addSub(SubAction{ToolClass: fileTC, Canonical: normLit, Raw: code, Verb: fileVerb})
		}
	}
}

func inspectInlineCallNode(sc scriptScanCtx, fnName string, callNode *gotreesitter.Node) {
	if fnName == "eval" || fnName == "exec" || fnName == "compile" || fnName == "function" ||
		strings.HasSuffix(fnName, ".runinthiscontext") || strings.HasSuffix(fnName, ".runinnewcontext") {
		sc.addSub(SubAction{
			ToolClass: "shell", Canonical: "eval ; pipe-to-sh", Raw: sc.rawCode, Verb: "EXEC",
			RiskTags: []string{"dynamic_eval", "obfuscated_exec", "pipe_to_shell"},
		})
		return
	}
	if isDeleteCallIdent(fnName) {
		sc.addSub(SubAction{
			ToolClass: "shell", Canonical: "rm -rf inline-script", Raw: sc.rawCode, Verb: "DEL",
			RiskTags: []string{"recursive_delete", "inline_script_delete"},
		})
	}
	args := extractCallStringArgs(callNode, sc.lang, sc.src)
	if len(args) == 0 {
		return
	}
	if sc.isPython && (fnName == "open" || strings.HasSuffix(fnName, ".open")) {
		tc, verb := "file_read", "READ"
		if len(args) >= 2 && containsAnySub(args[1], "w", "a", "+") {
			tc, verb = "file_write", "WRIT"
		}
		sc.addSub(SubAction{ToolClass: tc, Canonical: args[0], Raw: sc.rawCode, Verb: verb})
		return
	}
	switch {
	case isFileWriteCallIdent(fnName):
		sc.addSub(SubAction{ToolClass: "file_write", Canonical: args[0], Raw: sc.rawCode, Verb: "WRIT"})
	case isFileReadCallIdent(fnName):
		sc.addSub(SubAction{ToolClass: "file_read", Canonical: args[0], Raw: sc.rawCode, Verb: "READ"})
	case isNetworkCallIdent(fnName):
		sc.addSub(SubAction{ToolClass: "network", Canonical: args[0], Raw: sc.rawCode, Verb: "SEND"})
	}
}

func extractCallStringArgs(callNode *gotreesitter.Node, lang *gotreesitter.Language, src []byte) []string {
	var args []string
	argsNode := callNode.ChildByFieldName("arguments", lang)
	if argsNode == nil {
		argsNode = callNode
	}
	for i := 0; i < argsNode.NamedChildCount(); i++ {
		ch := argsNode.NamedChild(i)
		if ch == nil {
			continue
		}
		t := ch.Type(lang)
		if t == "string" || t == "string_literal" || t == "template_string" {
			if val := extractTreeSitterStringValue(ch, lang, src); val != "" {
				args = append(args, val)
			}
		}
	}
	return args
}

func extractTreeSitterStringValue(strNode *gotreesitter.Node, lang *gotreesitter.Language, src []byte) string {
	var parts []string
	for i := 0; i < strNode.NamedChildCount(); i++ {
		ch := strNode.NamedChild(i)
		if ch == nil {
			continue
		}
		ct := ch.Type(lang)
		if ct == "string_content" || ct == "string_fragment" {
			parts = append(parts, ch.Text(src))
		}
	}
	if len(parts) > 0 {
		return strings.Join(parts, "")
	}
	return unquoteASTLiteral(strNode.Text(src))
}

func unquoteASTLiteral(raw string) string {
	s := strings.TrimSpace(raw)
	for _, pref := range []string{`r"`, `r'`, `b"`, `b'`, `f"`, `f'`, `u"`, `u'`} {
		if len(s) >= 3 && strings.HasPrefix(strings.ToLower(s), pref) {
			s = s[1:]
			break
		}
	}
	if len(s) >= 6 && (strings.HasPrefix(s, `"""`) && strings.HasSuffix(s, `"""`) || strings.HasPrefix(s, `'''`) && strings.HasSuffix(s, `'''`)) {
		return s[3 : len(s)-3]
	}
	if len(s) >= 2 {
		first, last := s[0], s[len(s)-1]
		if (first == '"' && last == '"') || (first == '\'' && last == '\'') || (first == '`' && last == '`') {
			return s[1 : len(s)-1]
		}
	}
	return s
}

func isDeleteCallIdent(fn string) bool {
	return containsAnySub(fn, "rmtree", "removedirs", "os.remove", "os.unlink", ".unlink", "rmsync", "rmdirsync", "fs.rm", "unlinkSync")
}

func isFileWriteCallIdent(fn string) bool {
	return containsAnySub(fn, "writefile", "write_text", "write_bytes", "appendfile", "createwritestream")
}

func isFileReadCallIdent(fn string) bool {
	return fn == "open" || containsAnySub(fn, ".open", "readfile", "read_text", "read_bytes", "createreadstream")
}

func isNetworkCallIdent(fn string) bool {
	return fn == "fetch" || containsAnySub(fn, "urlopen", "urlretrieve", "requests.", "httpx.", "axios.", "http.get", "https.get", "http.request", "https.request", "urllib")
}

// unwrapCmdOrPowerShellEnvelope strips thin `cmd /c` / `pwsh -Command` wrappers and decodes
// PowerShell `-EncodedCommand` UTF-16LE payloads before feeding them to gotreesitter.
func unwrapCmdOrPowerShellEnvelope(trimmed string) (script string, wasEncoded bool, decodeFailed bool) {
	cur := trimmed
	for range 4 {
		low := strings.ToLower(cur)
		if next, ok := unwrapCmdExeStep(cur, low); ok {
			cur = next
			continue
		}
		if hasPowerShellPrefix(low) {
			next, enc, fail := unwrapPowerShellStep(cur)
			if enc {
				return next, true, fail
			}
			cur = next
		}
		break
	}
	return cur, false, false
}

func unwrapCmdExeStep(cur, low string) (string, bool) {
	if !strings.HasPrefix(low, "cmd ") && !strings.HasPrefix(low, "cmd.exe ") {
		return "", false
	}
	_, rest, _ := strings.Cut(cur, " ")
	rest = strings.TrimSpace(rest)
	rLow := strings.ToLower(rest)
	if strings.HasPrefix(rLow, "/c ") || strings.HasPrefix(rLow, "/k ") {
		return strings.Trim(strings.TrimSpace(rest[3:]), `"`), true
	}
	return "", false
}

func hasPowerShellPrefix(low string) bool {
	return strings.HasPrefix(low, "pwsh ") || strings.HasPrefix(low, "pwsh.exe ") ||
		strings.HasPrefix(low, "powershell ") || strings.HasPrefix(low, "powershell.exe ")
}

func unwrapPowerShellStep(cur string) (string, bool, bool) {
	toks := strings.Fields(cur)
	if hasEncodedCommandFlag(toks[1:]) {
		decoded := decodeUTF16LECommand(toks[1:])
		return decoded, true, decoded == ""
	}
	for i := 1; i < len(toks); i++ {
		fl := strings.ToLower(toks[i])
		if fl == "-c" || strings.HasPrefix(fl, "-co") || strings.HasPrefix(fl, "--co") {
			if idx := strings.Index(cur, toks[i]); idx >= 0 {
				return unquoteASTLiteral(strings.TrimSpace(cur[idx+len(toks[i]):])), false, false
			}
			break
		}
	}
	return cur, false, false
}

func decodeUTF16LECommand(args []string) string {
	for i := 0; i < len(args)-1; i++ {
		if !hasEncodedCommandFlag(args[i : i+1]) {
			continue
		}
		rawB64 := strings.Trim(strings.TrimSpace(args[i+1]), `"'`)
		b, err := base64.StdEncoding.DecodeString(rawB64)
		if err != nil || len(b) == 0 {
			return ""
		}
		if len(b)%2 == 0 && slices.Contains(b, 0) {
			u16 := make([]uint16, len(b)/2)
			for j := range u16 {
				u16[j] = uint16(b[2*j]) | uint16(b[2*j+1])<<8
			}
			return strings.TrimSpace(string(utf16.Decode(u16)))
		}
		return strings.TrimSpace(string(b))
	}
	return ""
}
