package ilangpack

import (
	"fmt"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/kryptokrates/nektar/internal/shellcanon"
)

func compileCardAndSelfTest(card *TypeaheadRuleCard, ov *TypeaheadOverrides, lang string, trace *[]TypeaheadTraceStep) {
	if ov != nil && strings.TrimSpace(ov.ILangSource) != "" {
		card.ILangSource = strings.TrimSpace(ov.ILangSource)
	} else {
		var lines []string
		for _, t := range card.Targets {
			if !t.Enabled || strings.TrimSpace(t.Target) == "" {
				continue
			}
			lines = append(lines, buildChainedRuleLines(card.Agent, card.Conditions, t)...)
		}
		card.ILangSource = strings.Join(lines, "\n")
	}

	if strings.TrimSpace(card.ILangSource) == "" {
		card.ReadyToSave = false
		card.BlockingReason = "missing target (enter a file, command, domain, or secret key)"
		*trace = append(*trace, TypeaheadTraceStep{
			ID: "compile:mangle", Kind: "compile", Question: "Do compiled rules pass mangle-go validation?",
			Answer: "blocked: missing target", Score: 0.0,
		})
		return
	}

	shard := card.Space
	if card.Scope == "system" {
		shard = "safety"
	}
	unit, explained, err := CompileDraftPreviewForScope(shard, card.Scope, "::ILANG::v5.0\n"+card.ILangSource, lang)
	if err != nil {
		card.ReadyToSave = false
		card.BlockingReason = err.Error()
		*trace = append(*trace, TypeaheadTraceStep{
			ID: "compile:mangle", Kind: "compile", Question: "Do compiled rules pass mangle-go validation?",
			Answer: "failed: " + err.Error(), Score: 0.0,
		})
		return
	}

	card.PolicyRules = unit.PolicyDAGRules
	card.LawRules = unit.AllLawBookRules()
	card.ExplainedRules = explained
	card.SelfTests = runPolicyDryRunChecks(unit, card.Agent, card.Conditions, card.Targets)
	card.ReadyToSave = true
	*trace = append(*trace, TypeaheadTraceStep{
		ID: "compile:mangle", Kind: "compile", Question: "Do compiled rules pass mangle-go validation?",
		Answer: fmt.Sprintf("valid (%d rules compiled)", len(unit.PolicyDAGRules)+len(unit.AllLawBookRules())),
		Score:  1.0,
	})
}

func extractAgentSlot(raw string, extra []string) (string, string) {
	return extractPassiveOrNamedAgentLex(raw, extra)
}

func appendDetectedContextTrace(trace *[]TypeaheadTraceStep, raw, defaultSpace string, extraAgents []string) {
	if agent, agentSpan := extractAgentSlot(raw, extraAgents); agent != "" {
		*trace = append(*trace, TypeaheadTraceStep{
			ID: "bind:agent", Kind: "bind", Question: "Which agent does this apply to?",
			Answer: agent, Score: 0.93, SourceSpan: agentSpan,
		})
	}
	if scope, space, spaceSpan, _ := extractSpaceSlotLex(raw, defaultSpace); spaceSpan != "" {
		*trace = append(*trace, TypeaheadTraceStep{
			ID: "bind:space", Kind: "bind", Question: "Applies to all Spaces or one Space?",
			Answer: formatScopeAnswer(scope, space), Score: 0.91, SourceSpan: spaceSpan,
		})
	}
}

// extractTargetsLex extracts primary + compound secondary targets (`... or read .env`) and inline `except <target>` exclusions.
func extractTargetsLex(raw string, primary ruleTemplateMeta, availRules []SubRuleCandidate) []TypeaheadTargetSlot {
	cleaned := stripSpaceSpanLex(raw)
	clauses := splitCompoundActionClausesLex(cleaned)
	firstClause := cleaned
	if len(clauses) > 0 {
		firstClause = clauses[0]
	}
	baseFirst, firstExcl := splitInlineTargetExclusionsLex(firstClause, primary.id)
	primaryTarget := extractPrimaryTargetLex(baseFirst, primary.id)
	if (primaryTarget == "" || strings.EqualFold(primaryTarget, "everything") || strings.EqualFold(primaryTarget, "anything")) && len(firstExcl) > 0 {
		primaryTarget = "*"
	}
	firstSlot := attachTargetSubRule(TypeaheadTargetSlot{
		Kind: primary.id, Label: primary.label, Target: primaryTarget, Exclusions: firstExcl, Optional: false, Enabled: true,
		AntiBypass: shellcanon.AntiBypassProofs(primary.id, primaryTarget),
	}, availRules)
	slots := []TypeaheadTargetSlot{firstSlot}

	for _, secClause := range clauses[1:] {
		baseSec, secExcl := splitInlineTargetExclusionsLex(secClause, "")
		secToks := lexTypeaheadTokens(baseSec)
		if len(secToks) == 0 {
			continue
		}
		idx := 0
		for idx < len(secToks)-1 && (secToks[idx].Lower == "also" || deonticProhibitStems[secToks[idx].Stem]) {
			idx++
		}
		secKind := mapVerbToTemplateKind(secToks[idx].Lower, "")
		if secKind == "" {
			if concept, ok := resolveSemanticConcept(baseSec); ok {
				secKind = concept.Kind
			}
		}
		if secKind == "" {
			continue
		}
		if len(secExcl) == 0 {
			baseSec, secExcl = splitInlineTargetExclusionsLex(secClause, secKind)
		}
		secTarget := extractPrimaryTargetLex(baseSec, secKind)
		if (secTarget == "" || strings.EqualFold(secTarget, "everything")) && len(secExcl) > 0 {
			secTarget = "*"
		}
		if secTarget == "" || (strings.EqualFold(secTarget, primaryTarget) && secKind == primary.id) {
			continue
		}
		secMeta, ok := templateMetaByID(secKind)
		if !ok {
			continue
		}
		slots = append(slots, attachTargetSubRule(TypeaheadTargetSlot{
			Kind: secMeta.id, Label: secMeta.label, Target: secTarget, Exclusions: secExcl, Optional: true, Enabled: true,
			AntiBypass: shellcanon.AntiBypassProofs(secMeta.id, secTarget),
		}, availRules))
	}
	return slots
}

func splitInlineTargetExclusionsLex(clause, kind string) (string, []string) {
	toks := lexTypeaheadTokens(clause)
	for i := 1; i < len(toks)-1; i++ {
		w := toks[i].Lower
		valIdx := -1
		switch {
		case (w == "except" || w == "excluding") && !trailingCondWordSet[toks[i+1].Lower]:
			valIdx = i + 1
			if valIdx < len(toks)-1 && toks[valIdx].Lower == "for" {
				valIdx++
			}
		case w == "other" && toks[i+1].Lower == "than" && i+2 < len(toks):
			valIdx = i + 2
		}
		if valIdx < 0 || valIdx >= len(toks) {
			continue
		}
		base := strings.TrimSpace(strings.Trim(clause[:toks[i].ByteStart], ",;"))
		tail := strings.TrimSpace(clause[toks[valIdx].ByteStart:])
		excls := parseExclusionTargetsLex(tail, kind)
		if len(excls) > 0 {
			return base, excls
		}
	}
	return clause, nil
}

func parseExclusionTargetsLex(tail, kind string) []string {
	toks := lexTypeaheadTokens(tail)
	var pieces []string
	segStart := 0
	for i, t := range toks {
		if t.Lower == "or" || t.Lower == "and" || t.Kind == "sep" {
			if piece := strings.TrimSpace(tail[segStart:t.ByteStart]); piece != "" {
				pieces = append(pieces, piece)
			}
			if i+1 < len(toks) {
				segStart = toks[i+1].ByteStart
			} else {
				segStart = len(tail)
			}
		}
	}
	if segStart < len(tail) {
		if piece := strings.TrimSpace(tail[segStart:]); piece != "" {
			pieces = append(pieces, piece)
		}
	}
	var out []string
	for _, p := range pieces {
		tgt := ""
		if kind != "" {
			tgt = extractPrimaryTargetLex(p, kind)
		}
		if tgt == "" {
			tgt = trimTargetNoise(stripTrailingPassiveByAgentLex(p))
		}
		if tgt != "" && !isWildcardCapabilityTarget(tgt) && !slices.Contains(out, tgt) {
			out = append(out, tgt)
		}
	}
	return out
}

func attachTargetSubRule(slot TypeaheadTargetSlot, availRules []SubRuleCandidate) TypeaheadTargetSlot {
	if slot.Target == "" {
		return slot
	}
	for _, c := range availRules {
		if strings.EqualFold(strings.TrimSpace(c.Target), strings.TrimSpace(slot.Target)) {
			slot.SubRuleID = c.ID
			slot.SubRuleTitle = c.Title
			return slot
		}
	}
	return slot
}

func splitCompoundActionClausesLex(s string) []string {
	toks := lexTypeaheadTokens(s)
	if len(toks) == 0 {
		return nil
	}
	var out []string
	segStart := 0
	for i := 1; i < len(toks)-1; i++ {
		t := toks[i]
		if t.Lower != "or" && t.Lower != "and" && t.Kind != "sep" {
			continue
		}
		nxt := i + 1
		if t.Kind == "sep" && nxt < len(toks) && (toks[nxt].Lower == "or" || toks[nxt].Lower == "and") {
			nxt++
		}
		afterConj := nxt
		for nxt < len(toks)-1 && (toks[nxt].Lower == "also" || deonticProhibitStems[toks[nxt].Stem]) {
			nxt++
		}
		if nxt < len(toks) && mapVerbToTemplateKind(toks[nxt].Lower, "") != "" {
			if t.ByteStart > segStart {
				if piece := strings.TrimSpace(strings.Trim(s[segStart:t.ByteStart], ",;")); piece != "" {
					out = append(out, piece)
				}
			}
			segStart = toks[afterConj].ByteStart
			i = afterConj
		}
	}
	if segStart < len(s) {
		if piece := strings.TrimSpace(strings.Trim(s[segStart:], ",;")); piece != "" {
			out = append(out, piece)
		}
	}
	return out
}

func extractPrimaryTargetLex(raw, kind string) string {
	toks := lexTypeaheadTokens(raw)
	if kind == "forbid_cmd" {
		if sh := extractShellCapabilityTargetLex(raw); sh != "" {
			return sh
		}
	}
	if lit := extractQuotedOrTypedTargetLex(toks, kind); lit != "" {
		return lit
	}
	if concept, ok := resolveSemanticConcept(raw); ok && concept.Kind == kind {
		return concept.Target
	}
	for _, t := range toks {
		if looksLikeFileOrPathToken(t.Text) {
			return trimTargetNoise(t.Text)
		}
		if looksLikeDomainToken(t.Text) {
			return canonicalizeExtractedTarget(kind, t.Text)
		}
	}
	return extractPostVerbFallbackTargetLex(raw, toks, kind)
}

func extractQuotedOrTypedTargetLex(toks []LexToken, kind string) string {
	for _, t := range toks {
		if t.Kind == "quote" && strings.TrimSpace(t.Text) != "" {
			return canonicalizeExtractedTarget(kind, t.Text)
		}
	}
	for _, t := range toks {
		if t.Kind == "at_ref" && len(t.Text) > 1 {
			return strings.TrimPrefix(t.Text, "@")
		}
	}
	switch kind {
	case "forbid_network":
		return extractNetworkTokenTarget(toks)
	case "forbid_mcp":
		for _, t := range toks {
			if looksLikeDottedMCPToolTokenInContext(t.Text, toks) {
				return trimTargetNoise(t.Text)
			}
		}
	case "forbid_door":
		return extractDoorTokenTarget(toks)
	case "forbid_read", "forbid_write", "forbid_delete":
		return extractFileTokenTarget(toks)
	}
	return ""
}

func extractNetworkTokenTarget(toks []LexToken) string {
	for _, t := range toks {
		isShDomain := strings.HasSuffix(t.Lower, ".sh") && strings.IndexByte(t.Lower, '.') > 0 && !strings.Contains(t.Lower, "/")
		if looksLikeDomainToken(t.Text) || isShDomain {
			if host, _ := shellcanon.CanonicalizeNetworkTarget(t.Text); host != "" {
				return host
			}
			return trimTargetNoise(t.Text)
		}
	}
	return ""
}

func extractDoorTokenTarget(toks []LexToken) string {
	for _, t := range toks {
		if strings.HasPrefix(t.Lower, "bsecret://") {
			return trimTargetNoise(strings.TrimPrefix(t.Text, "bsecret://"))
		}
		if isUpperDoorIdentLex(t.Text) {
			return trimTargetNoise(t.Text)
		}
	}
	return ""
}

func extractFileTokenTarget(toks []LexToken) string {
	for _, t := range toks {
		switch {
		case t.Lower == "dotenv":
			return ".env"
		case t.Lower == "/etc":
			return "/etc/"
		case looksLikeFileOrPathToken(t.Text):
			return trimTargetNoise(t.Text)
		}
	}
	return ""
}

var postVerbSkipNouns = map[string]bool{
	"the": true, "a": true, "an": true, "any": true, "my": true, "our": true,
	"file": true, "files": true, "folder": true, "folders": true, "directory": true, "directories": true,
	"command": true, "commands": true, "cmd": true, "site": true, "website": true, "domain": true,
	"url": true, "tool": true, "mcp": true, "secret": true, "door": true, "key": true,
	"to": true, "from": true, "of": true, "on": true, "into": true,
	"at": true, "with": true, "about": true,
}

func extractPostVerbFallbackTargetLex(raw string, toks []LexToken, kind string) string {
	for i := len(toks) - 1; i >= 0; i-- {
		if inferVerbTemplateKind(toks[i]) == "" && !isBroadCapabilityVerbLex(toks[i]) && !deonticProhibitStems[toks[i].Stem] {
			continue
		}
		j := i + 1
		for j < len(toks) && postVerbSkipNouns[toks[j].Lower] {
			j++
		}
		if j < len(toks) {
			if tail := stripTrailingPassiveByAgentLex(raw[toks[j].ByteStart:]); tail != "" {
				return canonicalizeExtractedTarget(kind, tail)
			}
		}
		break
	}
	return ""
}

func stripTrailingPassiveByAgentLex(s string) string {
	toks := lexTypeaheadTokens(s)
	for i, t := range toks {
		if (t.Lower == "by" || t.Lower == "for" || t.Lower == "is" || t.Lower == "are" || t.Lower == "must" || t.Lower == "should" || t.Lower == "cannot" || t.Lower == "can't") && i > 0 {
			return strings.TrimSpace(s[:t.ByteStart])
		}
		if i == 0 && (t.Lower == "by" || t.Lower == "for") {
			return ""
		}
	}
	return strings.TrimSpace(s)
}

func canonicalizeExtractedTarget(kind, rawTarget string) string {
	clean := trimTargetNoise(rawTarget)
	if clean == "" {
		return ""
	}
	switch kind {
	case "forbid_cmd":
		an := shellcanon.Analyze(clean)
		if an.PrimaryCanonical != "" {
			return an.PrimaryCanonical
		}
	case "forbid_network":
		if host, _ := shellcanon.CanonicalizeNetworkTarget(clean); host != "" {
			return host
		}
	}
	return clean
}

func mapVerbToTemplateKind(verb, fallback string) string {
	v := strings.ToLower(strings.TrimSpace(verb))
	if k := inferVerbTemplateKind(LexToken{Lower: v, Stem: stemWord(v)}); k != "" && k != "spend_limit" {
		return k
	}
	return fallback
}

func buildBoundaryLine(tpl, pattern string) string {
	clean := strings.TrimSpace(strings.NewReplacer("|", " ", "{", " ", "}", " ", "\r", " ", "\n", " ").Replace(pattern))
	if clean == "" {
		return ""
	}
	slug := slugifyAlphaNumUpper(clean)
	if len(slug) > 28 {
		slug = slug[:28]
	}
	if slug == "" {
		slug = "RULE"
	}
	never := strings.ToLower(slug)
	wildcard := isWildcardCapabilityTarget(clean)
	switch tpl {
	case "forbid_cmd":
		if wildcard {
			return "::BOUNDARY{id:NO_CMD_ALL|never:all_shell_commands|tool:shell|by:owner_confirmed|conf:confirmed}"
		}
		return fmt.Sprintf("::BOUNDARY{id:NO_CMD_%s|never:%s|tool:shell|target_contains:%s|by:owner_confirmed|conf:confirmed}", slug, never, clean)
	case "forbid_write":
		if wildcard {
			return "::BOUNDARY{id:NO_WRITE_ALL|never:all_file_writes|tool:file_write|by:owner_confirmed|conf:confirmed}"
		}
		return fmt.Sprintf("::BOUNDARY{id:NO_WRITE_%s|never:%s|tool:file_write|target_contains:%s|by:owner_confirmed|conf:confirmed}", slug, never, clean)
	case "forbid_read":
		if wildcard {
			return "::BOUNDARY{id:NO_READ_ALL|never:all_file_reads|tool:file_read|by:owner_confirmed|conf:confirmed}"
		}
		return fmt.Sprintf("::BOUNDARY{id:NO_READ_%s|never:%s|tool:file_read|target_contains:%s|by:owner_confirmed|conf:confirmed}", slug, never, clean)
	case "forbid_delete":
		if wildcard {
			return "::BOUNDARY{id:NO_DEL_ALL|never:all_deletes|verb:DEL|by:owner_confirmed|conf:confirmed}"
		}
		return fmt.Sprintf("::BOUNDARY{id:NO_DEL_%s|never:%s|verb:DEL|target_contains:%s|by:owner_confirmed|conf:confirmed}", slug, never, clean)
	case "forbid_network":
		if wildcard {
			return "::BOUNDARY{id:NO_NET_ALL|never:all_web_browsing|tool:network|by:owner_confirmed|conf:confirmed}"
		}
		return fmt.Sprintf("::BOUNDARY{id:NO_NET_%s|never:%s|tool:network|target_contains:%s|by:owner_confirmed|conf:confirmed}", slug, never, clean)
	case "forbid_mcp":
		if wildcard {
			return "::BOUNDARY{id:NO_MCP_ALL|never:all_mcp_tools|tool:mcp|by:owner_confirmed|conf:confirmed}"
		}
		return fmt.Sprintf("::BOUNDARY{id:NO_MCP_%s|never:%s|tool:mcp|target_contains:%s|by:owner_confirmed|conf:confirmed}", slug, never, clean)
	case "forbid_door":
		if wildcard {
			return "::RULE{head:forbid(P, A, R)|if:requested_action(P, A, R), context_attr(\"door_name\", Door)|by:owner_confirmed|conf:confirmed}\n::RULE{head:forbid_door(Caller, Vault, Door)|if:req_door_unlock(Caller, Vault, Door)|by:owner_confirmed|conf:confirmed}"
		}
		return fmt.Sprintf("::BOUNDARY{id:NO_DOOR_%s|never:unlock_%s|door:%s|by:owner_confirmed|conf:confirmed}", slug, never, slug)
	case "forbid_untrusted_memory":
		if wildcard {
			return "::BOUNDARY{id:NO_BOT_MEM_ALL|never:untrusted_memory_all|memory_op:all|channel:untrusted|by:owner_confirmed|conf:confirmed}"
		}
		return fmt.Sprintf("::BOUNDARY{id:NO_BOT_MEM_%s|never:untrusted_memory_all|memory_op:all|channel:untrusted|target_contains:%s|by:owner_confirmed|conf:confirmed}", slug, clean)
	default:
		return fmt.Sprintf("::BOUNDARY{id:NO_%s|never:%s|tool:shell|target_contains:%s|by:owner_confirmed|conf:confirmed}", slug, never, clean)
	}
}

func prunedILangFallbackHints(raw string) []string {
	_ = raw
	return []string{
		`::BOUNDARY{id:NO_CUSTOM_ACTION|never:custom_action|tool:shell|target_contains:TARGET|by:owner_confirmed|conf:confirmed}`,
		`::RULE{id:ONLY_IF_VERIFIED|allow:deploy|when:tests_passed|unless:revoked}`,
	}
}

func trimTargetNoise(s string) string {
	t := strings.TrimSpace(strings.TrimRight(strings.TrimSpace(s), ".!?;,"))
	if len(t) > 4 && strings.EqualFold(t[:4], "the ") {
		t = strings.TrimSpace(t[4:])
	}
	for _, suf := range []string{"for all agents", "across all spaces", "on all spaces", "from any agent"} {
		low := strings.ToLower(t)
		if idx := strings.Index(low, " "+suf); idx >= 0 {
			t = strings.TrimSpace(t[:idx])
		}
	}
	for _, containerSuf := range []string{" folder", " directory", " file"} {
		low := strings.ToLower(t)
		if strings.HasSuffix(low, containerSuf) && len(t) > len(containerSuf)+1 {
			t = strings.TrimSpace(t[:len(t)-len(containerSuf)])
		}
	}
	return strings.TrimSpace(t)
}

func containsAny(s string, subs ...string) bool {
	for _, sub := range subs {
		if strings.Contains(s, sub) {
			return true
		}
	}
	return false
}

func formatRouteAnswer(kind string, skipped bool) string {
	if kind == "" {
		return "none (fallback_ilang)"
	}
	if skipped {
		return kind + " (locked)"
	}
	return kind
}

func formatScopeAnswer(scope, space string) string {
	if scope == "space" {
		return "space:" + space
	}
	return "All spaces"
}

func boolScore(cond bool, yes, no float64) float64 {
	if cond {
		return yes
	}
	return no
}

func clampUnit(v float64) float64 {
	if v < 0 {
		return 0
	}
	if v > 1 {
		return 1
	}
	return v
}

func nonEmptyOr(v, fallback string) string {
	if strings.TrimSpace(v) != "" {
		return strings.TrimSpace(v)
	}
	return fallback
}

func firstNonEmptyStr(vals ...string) string {
	for _, v := range vals {
		if strings.TrimSpace(v) != "" {
			return strings.TrimSpace(v)
		}
	}
	return ""
}

type highlightCollector struct {
	rawInput string
	lowInput string
	cand     []TypeaheadHighlightSpan
}

func (hc *highlightCollector) addByteRange(bStart, bEnd int, role string) {
	if bStart < 0 || bEnd <= bStart || bEnd > len(hc.rawInput) {
		return
	}
	rStart := utf8.RuneCountInString(hc.rawInput[:bStart])
	rEnd := rStart + utf8.RuneCountInString(hc.rawInput[bStart:bEnd])
	hc.cand = append(hc.cand, TypeaheadHighlightSpan{
		Start: rStart, End: rEnd, Role: role, Text: hc.rawInput[bStart:bEnd],
	})
}

func (hc *highlightCollector) addLiteralCI(needle, role string) {
	lowN := strings.ToLower(strings.TrimSpace(needle))
	if lowN == "" {
		return
	}
	pos := 0
	for {
		i := strings.Index(hc.lowInput[pos:], lowN)
		if i < 0 {
			break
		}
		hc.addByteRange(pos+i, pos+i+len(lowN), role)
		pos += i + len(lowN)
	}
}

func (hc *highlightCollector) addConditionSpans(toks []LexToken, conds []TypeaheadConditionHop, extraAgents []string) {
	for _, t := range toks {
		if condKeywordHighlight[t.Lower] || t.Kind == "at_ref" {
			hc.addByteRange(t.ByteStart, t.ByteEnd, "cond")
		}
	}
	for _, c := range conds {
		if !c.Enabled {
			continue
		}
		if c.AttrKey == "quorum_signed" && strings.TrimSpace(c.RawSpan) != "" {
			hc.addLiteralCI(c.RawSpan, "cond")
		}
		if cleanSpan := stripLeadingAgentWordLex(c.RawSpan, extraAgents); cleanSpan != "" {
			hc.addLiteralCI(cleanSpan, "cond")
		}
		for _, br := range c.Branches {
			hc.addLiteralCI(br.Target, "cond")
		}
		if len(c.Branches) == 0 {
			hc.addLiteralCI(c.Target, "cond")
		}
	}
}

// computeTypeaheadHighlightsWithChain computes exact non-overlapping rune spans from the token stream (zero regex!).
func computeTypeaheadHighlightsWithChain(rawInput string, card *TypeaheadRuleCard, conds []TypeaheadConditionHop, isChained bool, extraAgents []string) []TypeaheadHighlightSpan {
	if strings.TrimSpace(rawInput) == "" || isQuestionInputLex(rawInput) {
		return nil
	}
	hc := highlightCollector{rawInput: rawInput, lowInput: strings.ToLower(rawInput)}
	toks := lexTypeaheadTokens(rawInput)

	if _, _, _, br := extractSpaceSlotLex(rawInput, ""); br[0] >= 0 {
		hc.addByteRange(br[0], br[1], "where")
	}
	_, agentSpans, _ := extractSyntacticAgentLex(rawInput, extraAgents)
	for _, sp := range agentSpans {
		hc.addByteRange(sp[0], sp[1], "who")
	}
	if isChained || len(conds) > 0 {
		hc.addConditionSpans(toks, conds, extraAgents)
	}
	if card != nil {
		for _, t := range card.Targets {
			if t.Enabled {
				hc.addLiteralCI(t.Target, "what")
			}
		}
	}
	if _, _, _, spBR := extractSpendCapLex(rawInput); spBR[0] >= 0 {
		hc.addByteRange(spBR[0], spBR[1], "what")
	}
	for _, sp := range allRuleAndActionVerbSpansLex(rawInput) {
		hc.addByteRange(sp[0], sp[1], "what")
	}
	return selectNonOverlappingHighlights(hc.cand)
}

func selectNonOverlappingHighlights(cand []TypeaheadHighlightSpan) []TypeaheadHighlightSpan {
	rolePri := map[string]int{"where": 4, "who": 4, "cond": 3, "what": 2}
	slices.SortFunc(cand, func(a, b TypeaheadHighlightSpan) int {
		if pa, pb := rolePri[a.Role], rolePri[b.Role]; pa != pb {
			return pb - pa
		}
		if (b.End - b.Start) != (a.End - a.Start) {
			return (b.End - b.Start) - (a.End - a.Start)
		}
		return a.Start - b.Start
	})
	var chosen []TypeaheadHighlightSpan
	for _, sp := range cand {
		overlaps := slices.ContainsFunc(chosen, func(ex TypeaheadHighlightSpan) bool {
			return sp.Start < ex.End && sp.End > ex.Start
		})
		if !overlaps {
			chosen = append(chosen, sp)
		}
	}
	slices.SortFunc(chosen, func(a, b TypeaheadHighlightSpan) int { return a.Start - b.Start })
	return chosen
}
