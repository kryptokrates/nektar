package server

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"strconv"
	"strings"

	"github.com/kryptokrates/nektar/internal/memory"
	"github.com/kryptokrates/nektar/internal/policy"
	"github.com/kryptokrates/nektar/internal/reasoning"
)

const (
	// HonestyNoteParaphrase is shown whenever an AI model rephrases proven claims.
	// Per the Honesty Rule, heuristic drift gates never claim mathematical "zero drift".
	HonestyNoteParaphrase = "Sources verified · Rephrased by AI — open Proven facts for exact signed text"

	// HonestyNoteDeterministic is reserved strictly for zero-LLM deterministic projections
	// (Exact quotes, Bullets, Table, JSON).
	HonestyNoteDeterministic = "Deterministic zero-drift format from signed notes"

	// HonestyNoteCompiler is shown when prose is rendered by the pure-Go slot compiler
	// directly from MPE-committed CanonicalAssertion fields ("Compiler, Not Author").
	HonestyNoteCompiler = "Compiled deterministically from committed assertion fields"
)

// PlaygroundPresentation carries Layer 2 (human/structured presentation) alongside
// Layer 1 (the exact proven claims signed inside Receipt.Answer).
type PlaygroundPresentation struct {
	Kind          string                `json:"kind"`                    // "deterministic" | "compiled_assertion" | "constrained_paraphrase"
	Format        string                `json:"format"`                  // "prose" | "exact" | "bullets" | "table" | "json"
	Text          string                `json:"text"`                    // rendered presentation text
	LinkedText    string                `json:"linkedText,omitempty"`    // markdown citation links over verified spans
	RefLinkedText string                `json:"refLinkedText,omitempty"` // reference-style citation links
	VerifiedSpans []memory.VerifiedSpan `json:"verifiedSpans,omitempty"`
	ModelLabel    string                `json:"modelLabel,omitempty"`
	HonestyNote   string                `json:"honestyNote"`
	OutputRuleRef string                `json:"outputRuleRef,omitempty"` // e.g. "output-rules#2"
	LockedByRule  bool                  `json:"lockedByRule,omitempty"`
}

type parsedOutputRule struct {
	Shard            string
	Seq              int64
	Text             string
	Format           string // "" | "prose" | "exact" | "bullets" | "table" | "json"
	Mandatory        bool
	ForbiddenFormats map[string]bool
	RequiredTerms    []string
	MaxSentences     int
	LanguageHint     string
}

func (r *parsedOutputRule) RefString() string {
	if r == nil || r.Shard == "" || r.Seq <= 0 {
		return ""
	}
	return fmt.Sprintf("%s#%d", r.Shard, r.Seq)
}

func normalizeOutputFormat(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "exact", "verbatim", "quotes", "exact_quotes", "exact-quotes":
		return "exact"
	case "bullet", "bullets", "list":
		return "bullets"
	case "table", "markdown_table", "markdown-table":
		return "table"
	case "json":
		return "json"
	case "prose", "natural", "paragraph":
		return "prose"
	default:
		return "auto"
	}
}

func prettyShardLabel(shard string) string {
	s := strings.TrimSpace(shard)
	if s == "" {
		return "note"
	}
	return strings.ReplaceAll(s, "-", " ")
}

type deterministicJSONClaim struct {
	Shard         string `json:"shard"`
	Seq           int64  `json:"seq"`
	Claim         *int   `json:"claim,omitempty"`
	ClaimHash     string `json:"claimHash,omitempty"`
	Subject       string `json:"subject,omitempty"`
	Predicate     string `json:"predicate,omitempty"`
	Object        string `json:"object,omitempty"`
	ObjectType    string `json:"objectType,omitempty"`
	AssertionHash string `json:"assertionHash,omitempty"`
	Text          string `json:"text"`
	Settled       bool   `json:"settled"`
	AnchorTxID    string `json:"anchorTxid,omitempty"`
}

type deterministicSourceKey struct {
	shard string
	seq   int64
}

func indexFactualPlaygroundSources(sources []PlaygroundCitedSource) map[deterministicSourceKey]PlaygroundCitedSource {
	srcByKey := make(map[deterministicSourceKey]PlaygroundCitedSource, len(sources))
	for _, s := range sources {
		if memory.IsOutputRuleShard(s.Shard) {
			continue
		}
		k := deterministicSourceKey{shard: strings.ToLower(strings.TrimSpace(s.Shard)), seq: s.Seq}
		if _, exists := srcByKey[k]; !exists {
			srcByKey[k] = s
		}
	}
	return srcByKey
}

func lookupDeterministicClaimSource(c reasoning.Claim, srcByKey map[deterministicSourceKey]PlaygroundCitedSource) (reasoning.FragmentRef, PlaygroundCitedSource, bool) {
	var ref reasoning.FragmentRef
	if len(c.Cites) > 0 {
		for _, ct := range c.Cites {
			if !memory.IsOutputRuleShard(ct.Shard) {
				ref = ct
				break
			}
		}
		if ref.Shard == "" {
			ref = c.Cites[0]
		}
	} else if len(c.Quotes) > 0 {
		q := c.Quotes[0]
		ref = reasoning.FragmentRef{Shard: q.Shard, Seq: q.Seq, Claim: q.Claim}
	}
	src, ok := srcByKey[deterministicSourceKey{shard: strings.ToLower(strings.TrimSpace(ref.Shard)), seq: ref.Seq}]
	return ref, src, ok
}

func formatBulletsClaims(claims []reasoning.Claim, srcByKey map[deterministicSourceKey]PlaygroundCitedSource) string {
	var sb strings.Builder
	for i, c := range claims {
		txt := strings.TrimSpace(c.Text)
		if txt == "" {
			continue
		}
		ref, _, _ := lookupDeterministicClaimSource(c, srcByKey)
		if sb.Len() > 0 {
			sb.WriteByte('\n')
		}
		if ref.Shard != "" && ref.Seq > 0 {
			fmt.Fprintf(&sb, "- %s (%s #%d)", txt, prettyShardLabel(ref.Shard), ref.Seq)
		} else {
			fmt.Fprintf(&sb, "- %s (claim %d)", txt, i+1)
		}
	}
	return sb.String()
}

func formatTableClaims(claims []reasoning.Claim, srcByKey map[deterministicSourceKey]PlaygroundCitedSource) string {
	var sb strings.Builder
	sb.WriteString("| Note | Status | Proven Fact |\n")
	sb.WriteString("| --- | --- | --- |")
	for _, c := range claims {
		txt := strings.TrimSpace(c.Text)
		if txt == "" {
			continue
		}
		ref, src, ok := lookupDeterministicClaimSource(c, srcByKey)
		noteCell := "note"
		if ref.Shard != "" && ref.Seq > 0 {
			noteCell = fmt.Sprintf("%s #%d", prettyShardLabel(ref.Shard), ref.Seq)
		}
		statusCell := "Draft"
		if ok && (src.Settled || strings.TrimSpace(src.AnchorTxID) != "") {
			statusCell = "Locked"
		}
		escapedFact := strings.ReplaceAll(strings.ReplaceAll(txt, "|", "\\|"), "\n", " ")
		escapedNote := strings.ReplaceAll(noteCell, "|", "\\|")
		fmt.Fprintf(&sb, "\n| %s | %s | %s |", escapedNote, statusCell, escapedFact)
	}
	return sb.String()
}

func formatJSONClaims(claims []reasoning.Claim, srcByKey map[deterministicSourceKey]PlaygroundCitedSource) string {
	rows := make([]deterministicJSONClaim, 0, len(claims))
	for _, c := range claims {
		txt := strings.TrimSpace(c.Text)
		if txt == "" {
			continue
		}
		ref, src, ok := lookupDeterministicClaimSource(c, srcByKey)
		row := deterministicJSONClaim{
			Shard:     ref.Shard,
			Seq:       ref.Seq,
			Claim:     ref.Claim.IntPtr(),
			ClaimHash: ref.ClaimHash,
			Text:      txt,
		}
		claimIdx := 0
		if ref.Claim.HasIndex() {
			claimIdx = ref.Claim.Index()
		}
		if compiled, okA := reasoning.CompileClaimAssertion(claimIdx, txt); okA && compiled != nil {
			row.Subject = compiled.Subject
			row.Predicate = compiled.Predicate
			row.Object = compiled.Object
			row.ObjectType = compiled.ObjectType
			row.AssertionHash = compiled.AssertionHash
		}
		if ok {
			row.Settled = src.Settled
			row.AnchorTxID = src.AnchorTxID
		}
		rows = append(rows, row)
	}
	b, err := json.MarshalIndent(rows, "", "  ")
	if err != nil {
		return "[]"
	}
	return string(b)
}

// FormatDeterministicClaims renders verified claims into a zero-LLM, 100% deterministic
// output projection ("exact", "prose", "bullets", "table", or "json").
func FormatDeterministicClaims(format string, claims []reasoning.Claim, sources []PlaygroundCitedSource) string {
	srcByKey := indexFactualPlaygroundSources(sources)
	switch normalizeOutputFormat(format) {
	case "bullets":
		return formatBulletsClaims(claims, srcByKey)
	case "table":
		return formatTableClaims(claims, srcByKey)
	case "json":
		return formatJSONClaims(claims, srcByKey)
	default:
		parts := make([]string, 0, len(claims))
		for _, c := range claims {
			if t := strings.TrimSpace(c.Text); t != "" {
				parts = append(parts, t)
			}
		}
		return strings.Join(parts, " ")
	}
}

var outputRuleNegators = map[string]bool{
	"never": true, "no": true, "not": true, "dont": true, "don't": true,
	"avoid": true, "without": true, "forbid": true, "forbidden": true,
	"disallow": true, "disallowed": true, "prohibit": true, "prohibited": true,
}

func tokenizeRuleClause(s string) []string {
	var out []string
	var cur strings.Builder
	flush := func() {
		if cur.Len() > 0 {
			out = append(out, cur.String())
			cur.Reset()
		}
	}
	for _, r := range strings.ToLower(s) {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') || r == '\'' || r == '_' || r == '-' {
			cur.WriteRune(r)
		} else {
			flush()
		}
	}
	flush()
	return out
}

func splitOutputRuleClauses(line string) []string {
	normalized := line
	low := strings.ToLower(normalized)
	for _, sep := range []string{", but ", " instead of ", " rather than "} {
		for {
			idx := strings.Index(low, sep)
			if idx < 0 {
				break
			}
			normalized = normalized[:idx] + ";" + normalized[idx+len(sep):]
			low = strings.ToLower(normalized)
		}
	}
	rawParts := strings.FieldsFunc(normalized, func(r rune) bool {
		return r == ';' || r == '.' || r == '\n' || r == '\r'
	})
	out := make([]string, 0, len(rawParts))
	for _, p := range rawParts {
		if t := strings.TrimSpace(p); t != "" {
			out = append(out, t)
		}
	}
	return out
}

func formatTokenToCanonical(tok, nextTok string) string {
	switch tok {
	case "json":
		return "json"
	case "table", "tables":
		return "table"
	case "bullet", "bullets", "bulleted":
		return "bullets"
	case "verbatim":
		return "exact"
	case "exact":
		if nextTok == "quote" || nextTok == "quotes" || nextTok == "format" || nextTok == "text" {
			return "exact"
		}
		return ""
	case "prose", "paragraph", "paragraphs":
		return "prose"
	default:
		return ""
	}
}

func applyStructuredRuleKeyVal(rule *parsedOutputRule, line string, explicitFormat *string, explicitMandatorySet *bool) bool {
	colonIdx := strings.IndexByte(line, ':')
	if colonIdx <= 0 {
		return false
	}
	key := strings.ToLower(strings.TrimSpace(line[:colonIdx]))
	val := strings.TrimSpace(line[colonIdx+1:])
	valLow := strings.ToLower(val)
	switch key {
	case "format", "output format", "style", "answer style":
		if f := normalizeOutputFormat(valLow); f != "auto" {
			*explicitFormat = f
			return true
		}
	case "mandatory", "locked", "enforced":
		*explicitMandatorySet = true
		rule.Mandatory = valLow == "true" || valLow == "yes" || valLow == "1" || valLow == "required" || valLow == "always"
		return true
	case "must include", "required", "require", "include", "fields", "required fields":
		for item := range strings.SplitSeq(val, ",") {
			if clean := strings.Trim(strings.TrimSpace(item), "\"'`.;"); clean != "" {
				rule.RequiredTerms = append(rule.RequiredTerms, clean)
			}
		}
		return true
	case "max sentences", "sentence limit", "sentences":
		fields := strings.Fields(valLow)
		if len(fields) > 0 {
			if n, err := strconv.Atoi(fields[0]); err == nil && n > 0 && n <= 20 {
				rule.MaxSentences = n
				return true
			}
		}
	case "language", "lang":
		if val != "" {
			rule.LanguageHint = strings.Trim(val, ".;")
			return true
		}
	}
	return false
}

func applyClauseLanguageHint(rule *parsedOutputRule, tok, nextTok string) {
	if (tok != "in" && tok != "auf") || nextTok == "" {
		return
	}
	switch nextTok {
	case "german", "deutsch":
		rule.LanguageHint = "German"
	case "english", "englisch":
		rule.LanguageHint = "English"
	case "french", "spanish", "italian":
		rule.LanguageHint = strings.ToUpper(nextTok[:1]) + nextTok[1:]
	}
}

func applyClauseSentenceLimit(rule *parsedOutputRule, toks []string, idx int) {
	tok := toks[idx]
	if (tok == "max" || (tok == "most" && idx > 0 && toks[idx-1] == "at")) && idx+2 < len(toks) {
		if n, err := strconv.Atoi(toks[idx+1]); err == nil && n > 0 && n <= 20 && strings.HasPrefix(toks[idx+2], "sentence") {
			rule.MaxSentences = n
		}
	}
}

func applyNaturalRuleClause(rule *parsedOutputRule, clause string, explicitMandatorySet bool) {
	toks := tokenizeRuleClause(clause)
	for i, tok := range toks {
		nextTok := ""
		if i+1 < len(toks) {
			nextTok = toks[i+1]
		}
		applyClauseSentenceLimit(rule, toks, i)
		applyClauseLanguageHint(rule, tok, nextTok)
		if !explicitMandatorySet && !hasNegatorWithinWindow(toks, i, 3) {
			if tok == "mandatory" || (tok == "must" && nextTok == "always") || (tok == "strictly" && nextTok == "required") {
				rule.Mandatory = true
			}
		}
		candFmt := formatTokenToCanonical(tok, nextTok)
		if candFmt == "" {
			continue
		}
		if hasNegatorWithinWindow(toks, i, 5) {
			rule.ForbiddenFormats[candFmt] = true
			if rule.Format == candFmt {
				rule.Format = ""
			}
			continue
		}
		if !rule.ForbiddenFormats[candFmt] {
			rule.Format = candFmt
		}
	}
}

// parseOutputRuleText parses structured directives ("format: bullets", "mandatory: true")
// and negation-safe natural-language rules ("Never use JSON for summaries; use bullets").
func parseOutputRuleText(shard string, seq int64, text string) *parsedOutputRule {
	trimmed := strings.TrimSpace(text)
	if trimmed == "" {
		return nil
	}
	rule := &parsedOutputRule{
		Shard:            shard,
		Seq:              seq,
		Text:             trimmed,
		ForbiddenFormats: make(map[string]bool),
	}
	explicitFormat := ""
	explicitMandatorySet := false

	for rawLine := range strings.SplitSeq(trimmed, "\n") {
		line := strings.TrimSpace(strings.TrimLeft(strings.TrimSpace(rawLine), "-*• "))
		if line == "" || applyStructuredRuleKeyVal(rule, line, &explicitFormat, &explicitMandatorySet) {
			continue
		}
		for _, clause := range splitOutputRuleClauses(line) {
			applyNaturalRuleClause(rule, clause, explicitMandatorySet)
		}
	}

	if explicitFormat != "" {
		rule.Format = explicitFormat
		delete(rule.ForbiddenFormats, explicitFormat)
	}
	if rule.Format == "" && len(rule.ForbiddenFormats) == 0 && len(rule.RequiredTerms) == 0 && rule.MaxSentences == 0 && rule.LanguageHint == "" {
		return nil
	}
	return rule
}

func hasNegatorWithinWindow(toks []string, idx, window int) bool {
	start := max(0, idx-window)
	for j := start; j < idx; j++ {
		if outputRuleNegators[toks[j]] || strings.HasSuffix(toks[j], "n't") {
			return true
		}
		if j+1 < idx && toks[j] == "do" && toks[j+1] == "not" {
			return true
		}
	}
	return false
}

// resolveActiveOutputRule loads active, gate-authorized rules from "output-rules" (and legacy
// alias "format-policy") and resolves deterministic multi-note precedence:
//  1. Mandatory rules beat non-mandatory rules.
//  2. Canonical "output-rules" shard beats legacy "format-policy".
//  3. Newest active sequence number (higher Seq) wins.
func (tb *Toolbox) resolveActiveOutputRule(ctx context.Context, gates playgroundGateOpts) *parsedOutputRule {
	if tb == nil || tb.mem == nil {
		return nil
	}
	cc := CallerContextFor(ctx, policy.Principal{})
	var candidates []*parsedOutputRule
	for _, shard := range []string{"output-rules", "format-policy"} {
		in := memory.RecallInput{
			Memory:               shard,
			Limit:                25,
			VerifySPV:            true,
			AllowUnanchoredDraft: true,
		}
		if cc.FromHTTP {
			in.Principal = cc.Principal
			in.DisallowBorg = cc.DisallowBorg
		}
		_, items, err := tb.mem.RecallAllShards(ctx, in)
		if err != nil || len(items) == 0 {
			continue
		}
		allowed, _ := applyPlaygroundGates(items, gates)
		for _, item := range allowed {
			if !strings.EqualFold(strings.TrimSpace(item.Shard), shard) {
				continue
			}
			if parsed := parseOutputRuleText(item.Shard, item.Seq, item.Text); parsed != nil {
				candidates = append(candidates, parsed)
			}
		}
	}
	if len(candidates) == 0 {
		return nil
	}
	sort.SliceStable(candidates, func(i, j int) bool {
		a, b := candidates[i], candidates[j]
		if a.Mandatory != b.Mandatory {
			return a.Mandatory
		}
		aCanon := strings.EqualFold(a.Shard, "output-rules")
		bCanon := strings.EqualFold(b.Shard, "output-rules")
		if aCanon != bCanon {
			return aCanon
		}
		return a.Seq > b.Seq
	})
	return candidates[0]
}

// resolveEffectiveOutputMode determines the effective style ("natural" vs "exact"),
// effective format ("prose", "exact", "bullets", "table", "json"), whether the format
// is locked by a mandatory output-rules note, and whether the active output-rules note applied.
func resolveEffectiveOutputMode(requestedStyle, requestedFormat string, rule *parsedOutputRule) (effStyle, effFormat string, lockedByRule, ruleApplied bool) {
	reqFmt := normalizeOutputFormat(requestedFormat)
	reqStyle := strings.ToLower(strings.TrimSpace(requestedStyle))
	if reqFmt == "auto" && reqStyle == "exact" {
		reqFmt = "exact"
	}
	userExplicit := reqFmt != "auto"

	switch {
	case rule != nil && rule.Mandatory && rule.Format != "":
		effFormat = rule.Format
		lockedByRule = true
		ruleApplied = true
	case userExplicit:
		effFormat = reqFmt
		if rule != nil && (rule.Format == "" || rule.Format == effFormat) && !rule.ForbiddenFormats[effFormat] {
			ruleApplied = len(rule.RequiredTerms) > 0 || rule.MaxSentences > 0 || rule.LanguageHint != "" || rule.Format == effFormat
		}
	case rule != nil:
		ruleApplied = true
		if rule.Format != "" && !rule.ForbiddenFormats[rule.Format] {
			effFormat = rule.Format
		} else {
			effFormat = "prose"
		}
	default:
		effFormat = "prose"
	}

	if effFormat == "prose" && reqStyle != "exact" {
		effStyle = "natural"
	} else {
		effStyle = "exact"
		if effFormat == "prose" {
			effFormat = "exact"
		}
	}
	return effStyle, effFormat, lockedByRule, ruleApplied
}

func formatOutputRulePromptAddendum(rule *parsedOutputRule) string {
	if rule == nil {
		return ""
	}
	var lines []string
	if rule.MaxSentences > 0 {
		lines = append(lines, fmt.Sprintf("- Use at most %d sentence(s) total.", rule.MaxSentences))
	}
	if len(rule.RequiredTerms) > 0 {
		lines = append(lines, fmt.Sprintf("- Include these required labels/terms when supported by the notes: %s.", strings.Join(rule.RequiredTerms, ", ")))
	}
	if rule.LanguageHint != "" {
		lines = append(lines, fmt.Sprintf("- Write the response in %s while preserving identifiers, numbers, and version codes.", rule.LanguageHint))
	}
	if len(lines) == 0 {
		return ""
	}
	return "\n\nActive Output Formatting Rule:\n" + strings.Join(lines, "\n")
}

func validatePresentationAgainstOutputRule(text string, sentenceCount int, rule *parsedOutputRule) bool {
	if rule == nil {
		return true
	}
	if rule.MaxSentences > 0 && sentenceCount > rule.MaxSentences {
		return false
	}
	low := strings.ToLower(text)
	for _, req := range rule.RequiredTerms {
		r := strings.ToLower(strings.TrimSpace(req))
		if r != "" && !strings.Contains(low, r) {
			return false
		}
	}
	return true
}
