// Package semframe provides a pure-Go, zero-regex O(n) lexical scanner, Porter2
// morphological stemmer, speech-act/deontic analyzer, and 3-tier Frame-Semantic
// capability ontology for real-time natural-English rule parsing.
package semframe

import (
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"
)

// LexToken is one token scanned from plain-English rule prose without regular expressions,
// carrying exact byte and rune offsets for deterministic AST parsing and inline UI underlining.
type LexToken struct {
	Text      string
	Lower     string
	Stem      string
	Kind      string // "word" | "quote" | "lparen" | "rparen" | "sep" | "arrow" | "qmark" | "at_ref"
	ByteStart int
	ByteEnd   int
	RuneStart int
	RuneEnd   int
}

// KnownAgentKeywords lists default first-party & ecosystem agent identifiers recognized in prose.
var KnownAgentKeywords = []string{
	"hermes", "openclaw", "claude", "cursor", "codex", "gemini", "cron-worker", "chat-agent",
}

var (
	questionLeadSet = map[string]bool{
		"what": true, "how": true, "why": true, "where": true, "who": true,
		"which": true, "does": true, "is": true, "are": true, "explain": true,
	}
	capCurrencyWords = map[string]string{
		"eur": "eur", "euro": "eur", "euros": "eur",
		"usd": "usd", "dollar": "usd", "dollars": "usd", "buck": "usd", "bucks": "usd",
		"chf": "chf", "franc": "chf", "francs": "chf",
		"gbp": "gbp", "pound": "gbp", "pounds": "gbp",
		"sat": "sats", "sats": "sats", "satoshi": "sats", "satoshis": "sats",
	}
	spaceStopWords = map[string]bool{
		"all": true, "my": true, "the": true, "any": true, "this": true, "that": true,
		"public": true, "working": true, "memory": true, "vault": true, "background": true,
		"ram": true, "main": true, "master": true, "branch": true, "release": true,
		"production": true, "staging": true, "offline": true, "online": true,
		"unattended": true, "overnight": true, "autopilot": true, "parallel": true,
		"hours": true, "night": true, "chat": true, "telegram": true, "discord": true,
		"slack": true, "email": true, "browser": true, "terminal": true, "shell": true,
		"docker": true, "container": true, "general": true, "default": true,
		"agent": true, "agents": true, "bot": true, "bots": true, "everyone": true,
		"approval": true, "funds": true, "day": true, "hour": true, "week": true, "month": true,
	}
	knownFileExts = map[string]bool{
		"md": true, "env": true, "json": true, "yaml": true, "yml": true, "key": true,
		"pem": true, "p12": true, "pfx": true, "crt": true, "cer": true, "kdbx": true,
		"sqlite": true, "sqlite3": true, "db": true, "sql": true, "txt": true, "csv": true,
		"log": true, "bak": true, "sh": true, "bash": true, "zsh": true, "ps1": true,
		"bat": true, "cmd": true, "py": true, "go": true, "ts": true, "tsx": true,
		"js": true, "jsx": true, "mjs": true, "cjs": true, "rs": true, "rb": true,
		"php": true, "java": true, "kt": true, "swift": true, "c": true, "cpp": true,
		"h": true, "toml": true, "ini": true, "cfg": true, "conf": true, "lock": true,
		"tf": true, "tfvars": true, "tfstate": true, "mod": true, "sum": true, "proto": true,
		"xml": true, "html": true, "css": true, "scss": true,
		"tar": true, "gz": true, "tgz": true, "dockerfile": true,
		"asc": true, "pw": true, "dat": true, "bin": true, "tab": true,
	}
	spacePrepositions = map[string]bool{
		"in": true, "for": true, "inside": true, "within": true, "under": true, "on": true,
	}
	spaceAgentStopSet = map[string]bool{
		"hermes": true, "openclaw": true, "claude": true, "cursor": true, "codex": true,
		"gemini": true, "cron-worker": true, "chat-agent": true, "antigravity": true,
		"copilot": true, "windsurf": true, "aider": true, "devin": true, "goose": true,
	}
	spaceClassifiers = map[string]bool{"space": true, "workspace": true, "project": true, "shard": true}
	symCurrencies    = [][2]string{{"$", "usd"}, {"€", "eur"}, {"£", "gbp"}}
)

type lexScanner struct {
	s       string
	i       int
	runeIdx int
}

func (ls *lexScanner) advance(bytesCount int) {
	rc := utf8.RuneCountInString(ls.s[ls.i : ls.i+bytesCount])
	ls.i += bytesCount
	ls.runeIdx += rc
}

func (ls *lexScanner) scanPunctOrArrow(r rune, w, bStart, rStart int) (LexToken, bool) {
	n := len(ls.s)
	switch {
	case r == '(':
		ls.advance(w)
		return LexToken{Text: "(", Lower: "(", Kind: "lparen", ByteStart: bStart, ByteEnd: ls.i, RuneStart: rStart, RuneEnd: ls.runeIdx}, true
	case r == ')':
		ls.advance(w)
		return LexToken{Text: ")", Lower: ")", Kind: "rparen", ByteStart: bStart, ByteEnd: ls.i, RuneStart: rStart, RuneEnd: ls.runeIdx}, true
	case r == ',' || r == ';':
		ch := string(r)
		ls.advance(w)
		return LexToken{Text: ch, Lower: ch, Kind: "sep", ByteStart: bStart, ByteEnd: ls.i, RuneStart: rStart, RuneEnd: ls.runeIdx}, true
	case r == '?':
		ls.advance(w)
		return LexToken{Text: "?", Lower: "?", Kind: "qmark", ByteStart: bStart, ByteEnd: ls.i, RuneStart: rStart, RuneEnd: ls.runeIdx}, true
	case r == '→':
		ls.advance(w)
		return LexToken{Text: "→", Lower: "->", Kind: "arrow", ByteStart: bStart, ByteEnd: ls.i, RuneStart: rStart, RuneEnd: ls.runeIdx}, true
	case (r == '-' || r == '=') && ls.i+1 < n && ls.s[ls.i+1] == '>':
		txt := ls.s[ls.i : ls.i+2]
		ls.advance(2)
		return LexToken{Text: txt, Lower: "->", Stem: "->", Kind: "arrow", ByteStart: bStart, ByteEnd: ls.i, RuneStart: rStart, RuneEnd: ls.runeIdx}, true
	default:
		return LexToken{}, false
	}
}

func (ls *lexScanner) scanQuoted(r rune, w, bStart, rStart int) LexToken {
	endQ := r
	if r == '“' {
		endQ = '”'
	}
	ls.advance(w)
	for ls.i < len(ls.s) {
		cr, cw := utf8.DecodeRuneInString(ls.s[ls.i:])
		ls.advance(cw)
		if cr == endQ || (r == '“' && cr == '"') {
			break
		}
	}
	inner := strings.Trim(ls.s[bStart:ls.i], "`\"'“”")
	lowIn := strings.ToLower(inner)
	return LexToken{Text: inner, Lower: lowIn, Stem: StemWord(lowIn), Kind: "quote", ByteStart: bStart, ByteEnd: ls.i, RuneStart: rStart, RuneEnd: ls.runeIdx}
}

func (ls *lexScanner) scanAtRef(w, bStart, rStart int) (LexToken, bool) {
	ls.advance(w)
	for ls.i < len(ls.s) {
		cr, cw := utf8.DecodeRuneInString(ls.s[ls.i:])
		if unicode.IsLetter(cr) || unicode.IsDigit(cr) || cr == '_' || cr == '-' || cr == '/' || cr == '.' {
			ls.advance(cw)
			continue
		}
		break
	}
	txt := strings.TrimRight(ls.s[bStart:ls.i], ".,;!")
	if len(txt) <= 1 {
		return LexToken{}, false
	}
	return LexToken{
		Text: txt, Lower: strings.ToLower(txt), Kind: "at_ref",
		ByteStart: bStart, ByteEnd: bStart + len(txt),
		RuneStart: rStart, RuneEnd: rStart + utf8.RuneCountInString(txt),
	}, true
}

func isWordBoundaryRune(cr rune) bool {
	return unicode.IsSpace(cr) || cr == '(' || cr == ')' || cr == ',' || cr == ';' ||
		cr == '?' || cr == '→' || cr == '`' || cr == '"' || cr == '“' || cr == '”'
}

func (ls *lexScanner) scanWord(bStart, rStart int) LexToken {
	n := len(ls.s)
	for ls.i < n {
		cr, cw := utf8.DecodeRuneInString(ls.s[ls.i:])
		if isWordBoundaryRune(cr) || ((cr == '-' || cr == '=') && ls.i+1 < n && ls.s[ls.i+1] == '>') {
			break
		}
		ls.advance(cw)
	}
	rawTok := ls.s[bStart:ls.i]
	trimmed := strings.TrimRight(rawTok, ".!;:")
	if trimmed == "" {
		trimmed = rawTok
	}
	lowTok := strings.ToLower(trimmed)
	return LexToken{
		Text: trimmed, Lower: lowTok, Stem: StemWord(lowTok), Kind: "word",
		ByteStart: bStart, ByteEnd: bStart + len(trimmed),
		RuneStart: rStart, RuneEnd: rStart + utf8.RuneCountInString(trimmed),
	}
}

// Lex scans s in O(n) without regular expressions into byte- and rune-indexed tokens.
func Lex(s string) []LexToken {
	var out []LexToken
	ls := lexScanner{s: s}
	n := len(s)
	for ls.i < n {
		r, w := utf8.DecodeRuneInString(s[ls.i:])
		if unicode.IsSpace(r) {
			ls.advance(w)
			continue
		}
		bStart, rStart := ls.i, ls.runeIdx
		if tok, ok := ls.scanPunctOrArrow(r, w, bStart, rStart); ok {
			out = append(out, tok)
			continue
		}
		if r == '`' || r == '"' || r == '“' || (r == '\'' && !isContractionApostrophe(s, ls.i)) {
			out = append(out, ls.scanQuoted(r, w, bStart, rStart))
			continue
		}
		if r == '@' && ls.i+1 < n {
			if tok, ok := ls.scanAtRef(w, bStart, rStart); ok {
				out = append(out, tok)
				continue
			}
		}
		out = append(out, ls.scanWord(bStart, rStart))
	}
	return out
}

func isContractionApostrophe(s string, pos int) bool {
	if pos <= 0 || pos+1 >= len(s) {
		return false
	}
	prev, next := s[pos-1], s[pos+1]
	isPrevAlpha := (prev >= 'a' && prev <= 'z') || (prev >= 'A' && prev <= 'Z')
	isNextAlpha := (next >= 'a' && next <= 'z') || (next >= 'A' && next <= 'Z')
	return isPrevAlpha && isNextAlpha
}

// IsQuestionInput reports whether raw is an informational question rather than an imperative/deontic rule.
func IsQuestionInput(raw string) bool {
	return classifySpeechAct(raw) == actQuestion
}

// FindRuleVerbSpan returns the first matched prohibition or modal negation verb span in raw.
func FindRuleVerbSpan(raw string) string {
	toks := Lex(raw)
	for i := range toks {
		w, st := toks[i].Lower, toks[i].Stem
		if DeonticProhibitStems[st] || w == "cannot" || w == "can't" || w == "mustn't" || w == "shouldn't" || w == "read-only" || w == "readonly" || w == "append-only" || w == "offline" {
			return raw[toks[i].ByteStart:toks[i].ByteEnd]
		}
		if i+1 < len(toks) && isRuleVerbBigramAt(toks, i) {
			return raw[toks[i].ByteStart:toks[i+1].ByteEnd]
		}
		if i+2 < len(toks) && w == "do" && toks[i+1].Lower == "not" && toks[i+2].Lower == "let" {
			return raw[toks[i].ByteStart:toks[i+2].ByteEnd]
		}
	}
	return ""
}

func isRuleVerbBigramAt(toks []LexToken, i int) bool {
	w := toks[i].Lower
	n1, n1St := toks[i+1].Lower, toks[i+1].Stem
	return (w == "only" && (n1St == "allow" || n1St == "permit")) || ((w == "don't" || w == "dont") && n1 == "let") ||
		(modalNegAuxWords[w] && n1 == "not") || (w == "not" && (n1St == "allow" || n1St == "permit")) ||
		(w == "hands" && n1 == "off") || (w == "read" && n1 == "only") || (w == "off" && n1St == "limit") ||
		(w == "cut" && n1 == "off") || ((w == "no" || w == "zero") && HasDeonticModalityTokens(toks[i:min(len(toks), i+3)]))
}

// AllRuleAndActionVerbSpans returns byte ranges for all prohibition and action verbs in raw.
func AllRuleAndActionVerbSpans(raw string) [][2]int {
	toks := Lex(raw)
	var spans [][2]int
	for i := 0; i < len(toks); i++ {
		w, st := toks[i].Lower, toks[i].Stem
		if i+2 < len(toks) && w == "do" && toks[i+1].Lower == "not" && toks[i+2].Lower == "let" {
			spans = append(spans, [2]int{toks[i].ByteStart, toks[i+2].ByteEnd})
			i += 2
			continue
		}
		if i+1 < len(toks) && isActionVerbBigramAt(toks, i) {
			spans = append(spans, [2]int{toks[i].ByteStart, toks[i+1].ByteEnd})
			i++
			continue
		}
		if DeonticProhibitStems[st] || InferVerbTemplateKind(toks[i]) != "" || IsBroadCapabilityVerb(toks[i]) || w == "cannot" || w == "can't" || w == "mustn't" || w == "read-only" || w == "append-only" || w == "offline" {
			spans = append(spans, [2]int{toks[i].ByteStart, toks[i].ByteEnd})
		}
	}
	return spans
}

func isActionVerbBigramAt(toks []LexToken, i int) bool {
	w, st := toks[i].Lower, toks[i].Stem
	n1, n1St := toks[i+1].Lower, toks[i+1].Stem
	return (w == "only" && (n1St == "allow" || n1St == "permit")) || ((w == "don't" || w == "dont") && n1 == "let") ||
		(modalNegAuxWords[w] && n1 == "not") || (w == "hands" && n1 == "off") || (w == "cut" && n1 == "off") ||
		(w == "read" && n1 == "only") || (st == "connect" && n1 == "to") || (w == "force" && n1St == "push") ||
		(st == "recurs" && n1St == "delet")
}

// ExtractSpaceSlot finds trailing or inline "in/for/inside/within [the] [space|workspace] <ident>" without regex.
func ExtractSpaceSlot(raw, defaultSpace string) (scope, space, rawSpan string, byteRange [2]int) {
	toks := Lex(raw)
	for _, t := range toks {
		if t.Lower == "globally" || t.Lower == "everywhere" {
			return "system", defaultSpace, "", [2]int{-1, -1}
		}
	}
	for i := len(toks) - 1; i >= 0; i-- {
		if cand, span, br, ok := tryMatchSpacePrepAt(raw, toks, i); ok {
			return "space", cand, span, br
		}
	}
	return "system", defaultSpace, "", [2]int{-1, -1}
}

func tryMatchSpacePrepAt(raw string, toks []LexToken, i int) (cand, span string, br [2]int, ok bool) {
	prep := toks[i].Lower
	if !spacePrepositions[prep] {
		return "", "", [2]int{-1, -1}, false
	}
	valIdx, hasExplicit, hasThe := i+1, false, false
	if valIdx < len(toks) && toks[valIdx].Lower == "the" {
		hasThe = true
		valIdx++
	}
	if valIdx < len(toks) && spaceClassifiers[strings.Trim(toks[valIdx].Lower, ":=")] {
		hasExplicit = true
		valIdx++
	}
	if valIdx >= len(toks) || toks[valIdx].Kind != "word" || (prep == "on" && !hasExplicit) {
		return "", "", [2]int{-1, -1}, false
	}
	if valIdx+1 < len(toks) && spaceClassifiers[toks[valIdx+1].Lower] {
		hasExplicit = true
	}
	candRaw := toks[valIdx].Text
	if strings.Contains(candRaw, ".") || strings.Contains(candRaw, `\`) {
		return "", "", [2]int{-1, -1}, false
	}
	cand = strings.Trim(strings.ToLower(candRaw), "/")
	if !isAllowedSpaceCandidate(cand, hasExplicit, hasThe, i >= len(toks)-2) {
		return "", "", [2]int{-1, -1}, false
	}
	endByte := toks[valIdx].ByteEnd
	if valIdx+1 < len(toks) && spaceClassifiers[toks[valIdx+1].Lower] {
		endByte = toks[valIdx+1].ByteEnd
	}
	bStart := toks[i].ByteStart
	return cand, raw[bStart:endByte], [2]int{bStart, endByte}, true
}

func isAllowedSpaceCandidate(cand string, hasExplicit, hasThe, isTrailing bool) bool {
	if cand == "" || !isValidSpaceIdent(cand) || spaceAgentStopSet[cand] {
		return false
	}
	if strings.HasPrefix(cand, "agent-") || strings.HasPrefix(cand, "worker-") || strings.HasPrefix(cand, "bot-") {
		return false
	}
	if hasExplicit {
		return true
	}
	if IsAllDigits(cand) {
		return false
	}
	if spaceStopWords[cand] || knownShellBinaries[cand] {
		return cand == "vault" && !hasThe && isTrailing
	}
	return true
}

func isValidSpaceIdent(s string) bool {
	if len(s) < 2 || len(s) > 48 {
		return false
	}
	for i := 0; i < len(s); i++ {
		if !isSpaceIdentChar(s[i]) {
			return false
		}
	}
	return (s[0] >= 'a' && s[0] <= 'z') || (s[0] >= '0' && s[0] <= '9')
}

func isSpaceIdentChar(c byte) bool {
	return (c >= 'a' && c <= 'z') || (c >= '0' && c <= '9') || c == '_' || c == '-' || c == '/'
}

// StripSpaceSpan removes a bound trailing/inline space preposition phrase from raw.
func StripSpaceSpan(raw string) string {
	_, _, _, br := ExtractSpaceSlot(raw, "")
	if br[0] >= 0 && br[1] > br[0] && br[1] <= len(raw) {
		return strings.TrimSpace(raw[:br[0]] + " " + raw[br[1]:])
	}
	return raw
}

type spendCapMatch struct {
	amt  string
	cur  string
	span string
	br   [2]int
}

// ExtractSpendCap parses "$50", "€40", "£25", "50 eur", "5000 sats", "1 bsv", or "cap ... to 50" without regex.
func ExtractSpendCap(raw string) (amt, cur, rawSpan string, byteRange [2]int) {
	toks := Lex(raw)
	hasCapWord := hasSpendCapKeyword(toks)
	for i := range toks {
		if m, ok := tryMatchSymbolCurrencyAt(raw, toks, i); ok {
			return m.amt, m.cur, m.span, m.br
		}
		if m, ok := tryMatchNumberCurrencyAt(raw, toks, i, hasCapWord); ok {
			return m.amt, m.cur, m.span, m.br
		}
	}
	return "", "eur", "", [2]int{-1, -1}
}

func hasSpendCapKeyword(toks []LexToken) bool {
	for _, t := range toks {
		if t.Stem == "cap" || t.Stem == "limit" || t.Stem == "budget" || t.Stem == "spend" || t.Lower == "allowance" || t.Lower == "ceiling" {
			return true
		}
	}
	return false
}

func tryMatchSymbolCurrencyAt(raw string, toks []LexToken, i int) (spendCapMatch, bool) {
	t := toks[i]
	for _, sc := range symCurrencies {
		if strings.HasPrefix(t.Text, sc[0]) && len(t.Text) > len(sc[0]) && IsAllDigits(t.Text[len(sc[0]):]) {
			return spendCapMatch{t.Text[len(sc[0]):], sc[1], raw[t.ByteStart:t.ByteEnd], [2]int{t.ByteStart, t.ByteEnd}}, true
		}
		if t.Text == sc[0] && i+1 < len(toks) && IsAllDigits(toks[i+1].Text) {
			return spendCapMatch{toks[i+1].Text, sc[1], raw[t.ByteStart:toks[i+1].ByteEnd], [2]int{t.ByteStart, toks[i+1].ByteEnd}}, true
		}
	}
	return spendCapMatch{}, false
}

func tryMatchNumberCurrencyAt(raw string, toks []LexToken, i int, hasCapWord bool) (spendCapMatch, bool) {
	t := toks[i]
	if !IsAllDigits(t.Text) {
		return spendCapMatch{}, false
	}
	if i+1 < len(toks) {
		nextLow := toks[i+1].Lower
		if nextLow == "bsv" {
			n, _ := strconv.ParseInt(t.Text, 10, 64)
			sats := strconv.FormatInt(min(n*100000000, 100000000), 10)
			return spendCapMatch{sats, "sats", raw[t.ByteStart:toks[i+1].ByteEnd], [2]int{t.ByteStart, toks[i+1].ByteEnd}}, true
		}
		if mappedCur, found := capCurrencyWords[nextLow]; found {
			return spendCapMatch{t.Text, mappedCur, raw[t.ByteStart:toks[i+1].ByteEnd], [2]int{t.ByteStart, toks[i+1].ByteEnd}}, true
		}
	}
	if hasCapWord && (i == 0 || (toks[i-1].Lower != "chmod" && toks[i-1].Lower != "port" && toks[i-1].Lower != "kill")) {
		return spendCapMatch{t.Text, "eur", raw[t.ByteStart:t.ByteEnd], [2]int{t.ByteStart, t.ByteEnd}}, true
	}
	return spendCapMatch{}, false
}

// IsAllDigits reports whether s is a non-empty ASCII decimal integer.
func IsAllDigits(s string) bool {
	if s == "" {
		return false
	}
	_, err := strconv.ParseInt(s, 10, 64)
	return err == nil && s[0] >= '0' && s[0] <= '9'
}

// LooksLikeFileOrPathToken reports whether tok is a file, path, dotfile, or wildcard extension pattern.
func LooksLikeFileOrPathToken(tok string) bool {
	t := strings.TrimSpace(tok)
	if t == "" || strings.Contains(t, "://") {
		return false
	}
	low := strings.ToLower(t)
	if low == "ci/cd" || low == "w/o" || low == "and/or" || low == "i/o" || low == "tcp/ip" || low == "http/2" {
		return false
	}
	if low == "dotenv" || low == ".env" || bareCanonicalFiles[low] {
		return true
	}
	if strings.HasPrefix(low, "~/") || strings.HasPrefix(low, "./") || strings.HasPrefix(low, "../") || strings.Contains(t, `\`) {
		return true
	}
	if strings.HasPrefix(low, "*.") && len(low) > 2 && knownFileExts[low[2:]] {
		return true
	}
	if strings.HasPrefix(low, ".") && len(low) > 1 && !strings.HasPrefix(low, "..") {
		return true
	}
	if strings.Contains(t, "/") && !IsPublicSuffixDomain(t) {
		return true
	}
	if dot := strings.LastIndexByte(low, '.'); dot > 0 && dot < len(low)-1 {
		if knownFileExts[low[dot+1:]] {
			return true
		}
	}
	return false
}

// LooksLikeDomainToken reports whether tok is a valid ICANN or private network hostname/URL/IP.
func LooksLikeDomainToken(tok string) bool {
	return IsPublicSuffixDomain(tok)
}

func looksLikeFileExtensionOnly(low string) bool {
	if dot := strings.LastIndexByte(low, '.'); dot > 0 && dot < len(low)-1 {
		return knownFileExts[low[dot+1:]]
	}
	return false
}

// SlugifyUpper normalizes s into UPPER_SNAKE_CASE ASCII letters and digits.
func SlugifyUpper(s string) string {
	var sb strings.Builder
	prevUnder := false
	for _, r := range strings.ToUpper(s) {
		if (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') {
			sb.WriteRune(r)
			prevUnder = false
		} else if !prevUnder && sb.Len() > 0 {
			sb.WriteByte('_')
			prevUnder = true
		}
	}
	return strings.Trim(sb.String(), "_")
}

// SlugifyLower normalizes s into lower_snake_case ASCII letters and digits.
func SlugifyLower(s string) string {
	return strings.ToLower(SlugifyUpper(s))
}
