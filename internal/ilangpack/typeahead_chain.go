package ilangpack

import (
	"fmt"
	"strings"
)

// TypeaheadConditionHop represents one prerequisite condition hop (or nested `(A or B)` group / `@sub-rule`)
// before the final gated action in a multi-hop chained rule.
type TypeaheadConditionHop struct {
	Step         int                     `json:"step"`
	Connector    string                  `json:"connector,omitempty"` // "If" | "When" | "After" | "And" | "Without" | "Unless"
	Verb         string                  `json:"verb"`
	Target       string                  `json:"target"`
	AttrKey      string                  `json:"attrKey"`
	AttrVal      string                  `json:"attrVal"`
	RawSpan      string                  `json:"rawSpan,omitempty"`
	SubRuleID    string                  `json:"subRuleId,omitempty"`
	SubRuleTitle string                  `json:"subRuleTitle,omitempty"`
	Branches     []TypeaheadConditionHop `json:"branches,omitempty"` // Nested `(A or B)` disjunctive sub-hops
	Enabled      bool                    `json:"enabled"`
}

type parsedChainSplit struct {
	IsChained         bool
	AwaitingFinalStep bool
	Conditions        []TypeaheadConditionHop
	ActionClause      string
}

var (
	leadingCondWordsSet  = map[string]bool{"if": true, "when": true, "whenever": true, "while": true, "during": true, "after": true, "once": true, "unless": true, "without": true, "assuming": true}
	trailingCondWordSet  = map[string]bool{"when": true, "whenever": true, "while": true, "during": true, "if": true, "after": true, "unless": true, "without": true, "until": true}
	condKeywordHighlight = map[string]bool{"if": true, "when": true, "whenever": true, "while": true, "during": true, "after": true, "once": true, "then": true, "unless": true, "without": true, "until": true, "either": true}
)

// splitChainedRule decomposes natural-English multi-hop and nested `(A or B) -> C` / `@sub-rule` rules
// using the zero-regex token stream.
func splitChainedRule(rawInput string, extraAgents []string, availRules []SubRuleCandidate) parsedChainSplit {
	cleaned := strings.TrimSpace(stripSpaceSpanLex(rawInput))
	if cleaned == "" || isQuestionInputLex(cleaned) {
		return parsedChainSplit{ActionClause: cleaned}
	}
	toks := lexTypeaheadTokens(cleaned)
	if len(toks) == 0 {
		return parsedChainSplit{ActionClause: cleaned}
	}
	if leadingCondWordsSet[toks[0].Lower] {
		return splitLeadingConditionalRule(cleaned, toks[0], extraAgents, availRules)
	}
	if isLeadingContextPrepositionCond(toks) {
		return splitLeadingConditionalBody("When", cleaned, extraAgents, availRules)
	}
	if seqParts := splitSequentialThenLex(cleaned); len(seqParts) >= 2 {
		if split, ok := buildSequentialThenSplit(seqParts, extraAgents, availRules); ok {
			return split
		}
	}
	if mainAct, connWord, trailBody, ok := splitTrailingConditionLex(cleaned); ok {
		if isExclusiveAllowSentence(cleaned) && (connWord == "when" || connWord == "whenever" || connWord == "if" || connWord == "after") {
			connWord = "unless"
		}
		conds, _ := buildConditionHopsLex(titleWord(connWord), splitTopLevelConjunctionLex(trailBody), "", extraAgents, availRules)
		if len(conds) > 0 {
			return parsedChainSplit{IsChained: true, Conditions: conds, ActionClause: mainAct}
		}
	}
	return parsedChainSplit{ActionClause: cleaned}
}

func splitLeadingConditionalRule(cleaned string, leadTok LexToken, extraAgents []string, availRules []SubRuleCandidate) parsedChainSplit {
	leadConn := titleWord(leadTok.Lower)
	rest := strings.TrimSpace(cleaned[leadTok.ByteEnd:])
	return splitLeadingConditionalBody(leadConn, rest, extraAgents, availRules)
}

func splitLeadingConditionalBody(leadConn, rest string, extraAgents []string, availRules []SubRuleCandidate) parsedChainSplit {
	if rest == "" {
		return parsedChainSplit{IsChained: true, AwaitingFinalStep: true}
	}
	if premText, consText, ok := splitLeadingConsequentLex(rest); ok {
		steps := splitTopLevelConjunctionLex(premText)
		if isAnaphoricBlockClauseLex(consText) && len(steps) >= 2 {
			conds, actionAdj := buildConditionHopsLex(leadConn, steps[:len(steps)-1], steps[len(steps)-1], extraAgents, availRules)
			return parsedChainSplit{IsChained: len(conds) > 0, Conditions: conds, ActionClause: "block " + actionAdj}
		}
		conds, actionAdj := buildConditionHopsLex(leadConn, steps, consText, extraAgents, availRules)
		return parsedChainSplit{
			IsChained: len(conds) > 0, AwaitingFinalStep: strings.TrimSpace(actionAdj) == "",
			Conditions: conds, ActionClause: actionAdj,
		}
	}
	steps := splitTopLevelConjunctionLex(rest)
	if len(steps) <= 1 {
		var conds []TypeaheadConditionHop
		if hop := parseConditionGroupOrHopLex(1, leadConn, rest, extraAgents, availRules); hop.Target != "" {
			conds = append(conds, hop)
		}
		return parsedChainSplit{IsChained: true, AwaitingFinalStep: true, Conditions: conds}
	}
	conds, actionAdj := buildConditionHopsLex(leadConn, steps[:len(steps)-1], steps[len(steps)-1], extraAgents, availRules)
	return parsedChainSplit{IsChained: len(conds) > 0, Conditions: conds, ActionClause: "block " + actionAdj}
}

func buildSequentialThenSplit(seqParts []string, extraAgents []string, availRules []SubRuleCandidate) (parsedChainSplit, bool) {
	actionPart := seqParts[len(seqParts)-1]
	condParts := seqParts[:len(seqParts)-1]
	switch {
	case isAnaphoricBlockClauseLex(actionPart) && len(seqParts) >= 3:
		actionPart = "block " + seqParts[len(seqParts)-2]
		condParts = seqParts[:len(seqParts)-2]
	case findRuleVerbSpanLex(actionPart) == "":
		actionPart = "block " + actionPart
	}
	condParts[0] = stripLeadingRuleBoilerplateLex(condParts[0], extraAgents)
	conds, actionAdj := buildConditionHopsLex("First", condParts, actionPart, extraAgents, availRules)
	if len(conds) == 0 {
		return parsedChainSplit{}, false
	}
	return parsedChainSplit{IsChained: true, Conditions: conds, ActionClause: actionAdj}, true
}

func splitLeadingConsequentLex(rest string) (prem, cons string, ok bool) {
	toks := lexTypeaheadTokens(rest)
	depth := 0
	for i := 0; i < len(toks); i++ {
		t := toks[i]
		if t.Kind == "lparen" {
			depth++
			continue
		}
		if t.Kind == "rparen" && depth > 0 {
			depth--
			continue
		}
		if depth > 0 {
			continue
		}
		if t.Kind == "sep" && i+1 < len(toks) {
			nxt := i + 1
			if toks[nxt].Lower == "then" && nxt+1 < len(toks) {
				nxt++
			}
			if isConsequentRuleLeadTok(toks, nxt) {
				return strings.TrimSpace(rest[:t.ByteStart]), strings.TrimSpace(rest[toks[nxt].ByteStart:]), true
			}
		}
		if t.Lower == "then" && i+1 < len(toks) && isConsequentRuleLeadTok(toks, i+1) {
			return strings.TrimSpace(rest[:t.ByteStart]), strings.TrimSpace(rest[toks[i+1].ByteStart:]), true
		}
	}
	return "", "", false
}

func isConsequentRuleLeadTok(toks []LexToken, idx int) bool {
	if idx >= len(toks) {
		return false
	}
	w, st := toks[idx].Lower, toks[idx].Stem
	if deonticProhibitStems[st] || w == "enable" || w == "put" || w == "set" || w == "cut" || w == "keep" || w == "turn" {
		return true
	}
	if idx+1 < len(toks) && (((w == "don't" || w == "dont") && toks[idx+1].Lower == "let") || (w == "must" && toks[idx+1].Lower == "not") || (w == "no" || w == "zero")) {
		return true
	}
	return idx+2 < len(toks) && w == "do" && toks[idx+1].Lower == "not" && toks[idx+2].Lower == "let"
}

func isAnaphoricBlockClauseLex(cons string) bool {
	toks := lexTypeaheadTokens(cons)
	if len(toks) == 0 {
		return false
	}
	idx := 0
	if toks[0].Lower == "then" {
		idx++
	}
	if idx >= len(toks) || !deonticProhibitStems[toks[idx].Stem] {
		return false
	}
	idx++
	if idx >= len(toks) {
		return true
	}
	if len(toks)-idx == 1 {
		pron := toks[idx].Lower
		return pron == "it" || pron == "that" || pron == "this" || pron == "them" || pron == "action"
	}
	return false
}

func splitTopLevelConjunctionLex(s string) []string {
	toks := lexTypeaheadTokens(s)
	var out []string
	depth, segStart := 0, 0
	for i := 0; i < len(toks); i++ {
		t := toks[i]
		if t.Kind == "lparen" {
			depth++
			continue
		}
		if t.Kind == "rparen" && depth > 0 {
			depth--
			continue
		}
		if depth == 0 && (t.Kind == "sep" || t.Lower == "and") {
			if piece := strings.TrimSpace(strings.Trim(s[segStart:t.ByteStart], ",;")); piece != "" {
				out = append(out, piece)
			}
			nextIdx := i + 1
			if t.Kind == "sep" && nextIdx < len(toks) && toks[nextIdx].Lower == "and" {
				i++
				nextIdx++
			}
			if nextIdx < len(toks) {
				segStart = toks[nextIdx].ByteStart
			} else {
				segStart = len(s)
			}
		}
	}
	if segStart < len(s) {
		if piece := strings.TrimSpace(strings.Trim(s[segStart:], ",;")); piece != "" {
			out = append(out, piece)
		}
	}
	return out
}

func splitSequentialThenLex(s string) []string {
	toks := lexTypeaheadTokens(s)
	var out []string
	depth, segStart, matchedSep := 0, 0, false
	for i, t := range toks {
		if t.Kind == "lparen" {
			depth++
			continue
		}
		if t.Kind == "rparen" && depth > 0 {
			depth--
			continue
		}
		if depth == 0 && (t.Kind == "arrow" || t.Lower == "then") {
			cutPos := t.ByteStart
			if t.Lower == "then" && i > 0 && toks[i-1].Lower == "and" {
				cutPos = toks[i-1].ByteStart
			}
			if piece := strings.TrimSpace(strings.Trim(s[segStart:cutPos], ",;")); piece != "" {
				out = append(out, piece)
				matchedSep = true
			}
			if i+1 < len(toks) {
				segStart = toks[i+1].ByteStart
			} else {
				segStart = len(s)
			}
		}
	}
	if !matchedSep {
		return nil
	}
	if segStart < len(s) {
		if piece := strings.TrimSpace(strings.Trim(s[segStart:], ",;")); piece != "" {
			out = append(out, piece)
		}
	}
	return out
}

func splitTrailingConditionLex(s string) (mainAct, connWord, trailBody string, ok bool) {
	toks := lexTypeaheadTokens(s)
	depth := 0
	for i := 1; i < len(toks); i++ {
		t := toks[i]
		switch {
		case t.Kind == "lparen":
			depth++
			continue
		case t.Kind == "rparen" && depth > 0:
			depth--
			continue
		case depth > 0:
			continue
		}
		if mAct, cWord, tBody, matched := matchTrailingCondTokenAt(s, toks, i); matched {
			return mAct, cWord, tBody, true
		}
	}
	return "", "", "", false
}

func matchTrailingCondTokenAt(s string, toks []LexToken, i int) (mainAct, connWord, trailBody string, ok bool) {
	t := toks[i]
	if t.Lower == "overnight" && i == len(toks)-1 {
		return strings.TrimSpace(s[:t.ByteStart]), "when", "overnight", true
	}
	if i >= len(toks)-1 {
		return "", "", "", false
	}
	switch {
	case (t.Lower == "only" || t.Lower == "except") && i+2 < len(toks) && (toks[i+1].Lower == "when" || toks[i+1].Lower == "if"):
		return strings.TrimSpace(s[:t.ByteStart]), toks[i+1].Lower, strings.TrimSpace(s[toks[i+2].ByteStart:]), true
	case t.Lower == "provided" && i+2 < len(toks) && toks[i+1].Lower == "that":
		return strings.TrimSpace(s[:t.ByteStart]), "if", strings.TrimSpace(s[toks[i+2].ByteStart:]), true
	case isInlineBranchOrTemporalCondAt(toks, i):
		return strings.TrimSpace(s[:t.ByteStart]), "when", strings.TrimSpace(s[t.ByteStart:]), true
	case trailingCondWordSet[t.Lower]:
		return strings.TrimSpace(s[:t.ByteStart]), t.Lower, strings.TrimSpace(s[toks[i+1].ByteStart:]), true
	default:
		return "", "", "", false
	}
}

func isLeadingContextPrepositionCond(toks []LexToken) bool {
	if len(toks) < 2 {
		return false
	}
	if isInlineBranchOrTemporalCondAt(toks, 0) {
		return true
	}
	return toks[0].Lower == "in" && (toks[1].Lower == "production" || toks[1].Lower == "prod")
}

func isInlineBranchOrTemporalCondAt(toks []LexToken, i int) bool {
	t := toks[i]
	if t.Lower == "on" && i+1 < len(toks) {
		n1 := toks[i+1].Lower
		if n1 == "main" || n1 == "master" || n1 == "release" || (i+2 < len(toks) && toks[i+2].Lower == "branch") {
			return true
		}
	}
	return (t.Lower == "outside" && i+2 < len(toks) && toks[i+2].Stem == "hour") ||
		(t.Lower == "at" && i+1 < len(toks) && toks[i+1].Lower == "night") ||
		(t.Lower == "after" && i+1 < len(toks) && toks[i+1].Stem == "hour")
}

func buildConditionHopsLex(firstConn string, condParts []string, actionPart string, extraAgents []string, availRules []SubRuleCandidate) ([]TypeaheadConditionHop, string) {
	var conds []TypeaheadConditionHop
	stepNum := 1
	for i, p := range condParts {
		conn := firstConn
		if i > 0 {
			conn = "And"
		}
		if lhs, modWord, rhs, hasInline := splitTrailingWithoutUnlessLex(p); hasInline {
			if h1 := parseConditionGroupOrHopLex(stepNum, conn, lhs, extraAgents, availRules); h1.Target != "" {
				conds = append(conds, h1)
				stepNum++
			}
			if h2 := parseConditionGroupOrHopLex(stepNum, titleWord(modWord), rhs, extraAgents, availRules); h2.Target != "" {
				conds = append(conds, h2)
				stepNum++
			}
			continue
		}
		if hop := parseConditionGroupOrHopLex(stepNum, conn, p, extraAgents, availRules); hop.Target != "" {
			conds = append(conds, hop)
			stepNum++
		}
	}
	adjAction := strings.TrimSpace(actionPart)
	if mainAct, connWord, trailBody, ok := splitTrailingConditionLex(adjAction); ok {
		adjAction = mainAct
		for idx, st := range splitTopLevelConjunctionLex(trailBody) {
			conn := titleWord(connWord)
			if idx > 0 {
				conn = "And"
			}
			if hop := parseConditionGroupOrHopLex(stepNum, conn, st, extraAgents, availRules); hop.Target != "" {
				conds = append(conds, hop)
				stepNum++
			}
		}
	}
	return conds, adjAction
}

func splitTrailingWithoutUnlessLex(s string) (lhs, modWord, rhs string, ok bool) {
	toks := lexTypeaheadTokens(s)
	depth := 0
	for i := 0; i < len(toks)-1; i++ {
		if toks[i].Kind == "lparen" {
			depth++
			continue
		}
		if toks[i].Kind == "rparen" && depth > 0 {
			depth--
			continue
		}
		if i >= 1 && depth == 0 && (toks[i].Lower == "without" || toks[i].Lower == "unless") {
			return strings.TrimSpace(s[:toks[i].ByteStart]), toks[i].Lower, strings.TrimSpace(s[toks[i+1].ByteStart:]), true
		}
	}
	return "", "", "", false
}

func parseConditionGroupOrHopLex(step int, connector, rawPhrase string, extraAgents []string, availRules []SubRuleCandidate) TypeaheadConditionHop {
	rawSpan := strings.TrimSpace(rawPhrase)
	casePreserved := stripLeadingAgentWordLex(rawSpan, extraAgents)
	if strings.HasPrefix(strings.ToLower(casePreserved), "either ") {
		casePreserved = strings.TrimSpace(casePreserved[len("either "):])
	}
	if strings.HasPrefix(casePreserved, "(") && strings.HasSuffix(casePreserved, ")") {
		inner := strings.TrimSpace(casePreserved[1 : len(casePreserved)-1])
		if orParts := splitDisjunctionOrLex(inner); len(orParts) >= 2 {
			return buildNestedOrGroupHop(step, connector, rawSpan, orParts, extraAgents, availRules)
		}
	}
	if orParts := splitDisjunctionOrLex(casePreserved); len(orParts) >= 2 {
		return buildNestedOrGroupHop(step, connector, rawSpan, orParts, extraAgents, availRules)
	}
	return parseSingleConditionHopLex(step, connector, rawSpan, extraAgents, availRules)
}

func splitDisjunctionOrLex(s string) []string {
	toks := lexTypeaheadTokens(s)
	var out []string
	segStart, foundOr := 0, false
	for i, t := range toks {
		if t.Lower == "or" {
			foundOr = true
			if piece := strings.TrimSpace(s[segStart:t.ByteStart]); piece != "" {
				out = append(out, piece)
			}
			if i+1 < len(toks) {
				segStart = toks[i+1].ByteStart
			} else {
				segStart = len(s)
			}
		}
	}
	if !foundOr {
		return nil
	}
	if segStart < len(s) {
		if piece := strings.TrimSpace(s[segStart:]); piece != "" {
			out = append(out, piece)
		}
	}
	return out
}

func buildNestedOrGroupHop(step int, connector, rawSpan string, orParts []string, extraAgents []string, availRules []SubRuleCandidate) TypeaheadConditionHop {
	var branches []TypeaheadConditionHop
	var branchLabels []string
	firstVerb := ""
	for bIdx, part := range orParts {
		subText := part
		if bIdx > 0 && firstVerb != "" && !hasAnyActionVerbLex(subText) && looksLikeFileOrPathToken(subText) {
			subText = firstVerb + " " + subText
		}
		br := parseSingleConditionHopLex(step, "", subText, extraAgents, availRules)
		if br.Target == "" {
			continue
		}
		if bIdx == 0 {
			firstVerb = strings.ToLower(br.Verb)
		}
		branches = append(branches, br)
		branchLabels = append(branchLabels, br.Target)
	}
	if len(branches) == 1 {
		b := branches[0]
		b.Connector, b.RawSpan = connector, rawSpan
		return b
	}
	if len(branches) == 0 {
		return TypeaheadConditionHop{}
	}
	return TypeaheadConditionHop{
		Step: step, Connector: connector, Verb: nonEmptyOr(connector, "If") + " any of",
		Target: strings.Join(branchLabels, " | "), AttrKey: branches[0].AttrKey, AttrVal: branches[0].AttrVal,
		RawSpan: rawSpan, Branches: branches, Enabled: true,
	}
}

func hasAnyActionVerbLex(s string) bool {
	for _, t := range lexTypeaheadTokens(s) {
		if inferVerbTemplateKind(t) != "" {
			return true
		}
	}
	return false
}

func stripLeadingRuleBoilerplateLex(s string, extraAgents []string) string {
	toks := lexTypeaheadTokens(s)
	idx := 0
	if idx < len(toks) && toks[idx].Lower == "please" {
		idx++
	}
	switch {
	case idx+2 < len(toks) && toks[idx].Lower == "do" && toks[idx+1].Lower == "not" && toks[idx+2].Lower == "let":
		idx += 3
	case idx+1 < len(toks) && ((toks[idx].Lower == "never" || toks[idx].Lower == "don't" || toks[idx].Lower == "dont") && toks[idx+1].Lower == "let"):
		idx += 2
	case idx < len(toks) && deonticProhibitStems[toks[idx].Stem]:
		idx++
	}
	if idx >= len(toks) {
		return ""
	}
	rest := stripLeadingAgentWordLex(strings.TrimSpace(s[toks[idx].ByteStart:]), extraAgents)
	if strings.HasPrefix(strings.ToLower(rest), "from ") {
		rest = strings.TrimSpace(rest[5:])
	}
	return rest
}

func stripLeadingAgentWordLex(s string, extraAgents []string) string {
	t := strings.TrimSpace(s)
	toks := lexTypeaheadTokens(t)
	if len(toks) == 0 {
		return ""
	}
	firstLow := toks[0].Lower
	for _, a := range append(append([]string(nil), extraAgents...), knownAgentKeywords...) {
		if firstLow == strings.ToLower(strings.TrimSpace(a)) {
			t = strings.TrimSpace(t[toks[0].ByteEnd:])
			toks = lexTypeaheadTokens(t)
			break
		}
	}
	if len(toks) > 0 {
		w := toks[0].Lower
		switch {
		case w == "it" || w == "they" || w == "i" || w == "we" || w == "you" || w == "agent" || w == "agents":
			t = strings.TrimSpace(t[toks[0].ByteEnd:])
		case len(toks) >= 2 && (w == "any" || w == "all") && (toks[1].Lower == "agent" || toks[1].Lower == "agents"):
			t = strings.TrimSpace(t[toks[1].ByteEnd:])
		}
	}
	return strings.TrimSpace(t)
}

var conditionLeadFillers = map[string]bool{
	"first": true, "second": true, "third": true, "next": true,
	"if": true, "when": true, "whenever": true, "while": true, "after": true, "once": true,
	"is": true, "are": true, "has": true, "have": true, "there": true,
}

func stripConditionLeadFillers(p string) (string, []LexToken) {
	toks := lexTypeaheadTokens(p)
	for len(toks) > 0 && conditionLeadFillers[toks[0].Lower] {
		p = strings.TrimSpace(p[toks[0].ByteEnd:])
		toks = lexTypeaheadTokens(p)
	}
	return strings.TrimSpace(strings.Trim(p, ".,;()")), toks
}

func parseSingleConditionHopLex(step int, connector, rawPhrase string, extraAgents []string, availRules []SubRuleCandidate) TypeaheadConditionHop {
	rawSpan := strings.TrimSpace(rawPhrase)
	p, toks := stripConditionLeadFillers(stripLeadingAgentWordLex(rawSpan, extraAgents))
	if p == "" {
		return TypeaheadConditionHop{}
	}
	if hop, ok := tryParseAtRefConditionHop(step, connector, rawSpan, toks, availRules); ok {
		return hop
	}
	conn := connector
	lowP := strings.ToLower(p)
	switch {
	case strings.HasPrefix(lowP, "without "):
		conn, p = "Without", strings.TrimSpace(p[len("without "):])
	case strings.HasPrefix(lowP, "unless "):
		conn, p = "Unless", strings.TrimSpace(p[len("unless "):])
	}
	if hop, ok := tryParseStateConditionHop(step, conn, p, rawSpan, availRules); ok {
		return hop
	}
	if hop, ok := tryParseActionConditionHop(step, conn, p, rawSpan, availRules); ok {
		return hop
	}
	tgt := trimTargetNoise(p)
	if len(tgt) > 36 {
		tgt = strings.TrimSpace(tgt[:36])
	}
	return attachMatchingSubRule(TypeaheadConditionHop{
		Step: step, Connector: conn, Verb: nonEmptyOr(conn, "Condition"), Target: tgt,
		AttrKey: fmt.Sprintf("chain_hop_%d", step), AttrVal: sanitizeHopVal(tgt), RawSpan: rawSpan, Enabled: true,
	}, availRules)
}

func tryParseAtRefConditionHop(step int, connector, rawSpan string, toks []LexToken, availRules []SubRuleCandidate) (TypeaheadConditionHop, bool) {
	for _, t := range toks {
		if t.Kind != "at_ref" {
			continue
		}
		if sub := resolveSubRuleRef(t.Text, availRules); sub != nil {
			return TypeaheadConditionHop{
				Step: step, Connector: connector, Verb: connVerbLabel(connector, "rule"), Target: sub.Title,
				AttrKey: fmt.Sprintf("subrule_%d", step), AttrVal: slugifyAlphaNumLower(sub.ID),
				SubRuleID: sub.ID, SubRuleTitle: sub.Title, RawSpan: rawSpan, Enabled: true,
			}, true
		}
		cleanName := strings.TrimPrefix(t.Text, "@")
		return TypeaheadConditionHop{
			Step: step, Connector: connector, Verb: connVerbLabel(connector, "rule"), Target: cleanName,
			AttrKey: fmt.Sprintf("subrule_%d", step), AttrVal: slugifyAlphaNumLower(cleanName),
			SubRuleTitle: cleanName, RawSpan: rawSpan, Enabled: true,
		}, true
	}
	return TypeaheadConditionHop{}, false
}

func tryParseStateConditionHop(step int, conn, p, rawSpan string, availRules []SubRuleCandidate) (TypeaheadConditionHop, bool) {
	low := strings.ToLower(p)
	attrKey := fmt.Sprintf("chain_hop_%d", step)
	switch {
	case containsAny(low, "approval", "approved", "approves", "quorum", "human confirm", "owner confirm", "sign-off", "signoff", "permission", "2fa", "mfa", "code review", "reviewed"):
		verb, tgt := nonEmptyOr(conn, "Without"), "approval"
		if strings.EqualFold(conn, "Unless") {
			verb, tgt = "Unless", "approved"
		}
		return attachMatchingSubRule(TypeaheadConditionHop{
			Step: step, Connector: conn, Verb: verb, Target: tgt,
			AttrKey: "quorum_signed", AttrVal: "false", RawSpan: rawSpan, Enabled: true,
		}, availRules), true
	case containsAny(low, "no funds", "zero funds", "out of funds", "empty balance", "empty wallet", "wallet is empty", "funds are empty", "no balance", "zero balance", "no budget", "over budget", "budget exhausted", "budget exceeded", "broke", "quota exceeded", "quota exhausted", "credits depleted", "no credits", "low balance"):
		return attachMatchingSubRule(TypeaheadConditionHop{
			Step: step, Connector: conn, Verb: nonEmptyOr(conn, "When"), Target: "no funds",
			AttrKey: attrKey, AttrVal: "no_funds", RawSpan: rawSpan, Enabled: true,
		}, availRules), true
	case containsAny(low, "untrusted", "web", "browser", "brows", "chat", "telegram", "discord", "slack", "whatsapp", "email", "external site", "external webhook", "prompt") && !hasConcreteFileTokenLex(p):
		tgt := "untrusted web"
		if containsAny(low, "chat", "telegram", "discord", "slack", "whatsapp", "message", "email") {
			tgt = "untrusted chat"
		}
		verb := "If browses"
		switch conn {
		case "When", "After", "While", "During":
			verb = conn + " on"
		case "":
			verb = "Browses"
		}
		return attachMatchingSubRule(TypeaheadConditionHop{
			Step: step, Connector: conn, Verb: verb, Target: tgt,
			AttrKey: "untrusted_channel", AttrVal: "true", RawSpan: rawSpan, Enabled: true,
		}, availRules), true
	case containsAny(low, "unattended", "overnight", "autopilot", "background", "cron", "asleep", "sleeping", "after hours", "outside business hours", "at night", "headless") && !hasConcreteFileTokenLex(p):
		return attachMatchingSubRule(TypeaheadConditionHop{
			Step: step, Connector: conn, Verb: nonEmptyOr(conn, "When"), Target: "unattended run",
			AttrKey: attrKey, AttrVal: "mode_unattended", RawSpan: rawSpan, Enabled: true,
		}, availRules), true
	case containsAny(low, "main branch", "master branch", "release branch", "on main", "on master", "on release", "production env", "in production") && !hasConcreteFileTokenLex(p):
		tgt := resolveBranchOrEnvTarget(low)
		return attachMatchingSubRule(TypeaheadConditionHop{
			Step: step, Connector: conn, Verb: nonEmptyOr(conn, "On"), Target: tgt,
			AttrKey: attrKey, AttrVal: sanitizeHopVal(tgt), RawSpan: rawSpan, Enabled: true,
		}, availRules), true
	default:
		return TypeaheadConditionHop{}, false
	}
}

func resolveBranchOrEnvTarget(low string) string {
	switch {
	case strings.Contains(low, "master"):
		return "master branch"
	case strings.Contains(low, "release"):
		return "release branch"
	case strings.Contains(low, "production"):
		return "production env"
	default:
		return "main branch"
	}
}

var actionHopVerbSpecs = map[string][2]string{
	"forbid_read":   {"reads", "read_"},
	"forbid_write":  {"edits", "write_"},
	"forbid_cmd":    {"runs", "cmd_"},
	"forbid_delete": {"deletes", "del_"},
	"forbid_door":   {"unlocks", "door_"},
}

func tryParseActionConditionHop(step int, conn, p, rawSpan string, availRules []SubRuleCandidate) (TypeaheadConditionHop, bool) {
	attrKey := fmt.Sprintf("chain_hop_%d", step)
	for _, pt := range lexTypeaheadTokens(p) {
		kind := inferVerbTemplateKind(pt)
		if spec, ok := actionHopVerbSpecs[kind]; ok {
			if tgt := extractPrimaryTargetLex(p, kind); tgt != "" {
				return attachMatchingSubRule(TypeaheadConditionHop{
					Step: step, Connector: conn, Verb: connVerbLabel(conn, spec[0]), Target: tgt,
					AttrKey: attrKey, AttrVal: spec[1] + sanitizeHopVal(tgt), RawSpan: rawSpan, Enabled: true,
				}, availRules), true
			}
		}
		if looksLikeDomainToken(pt.Text) {
			tgt := trimTargetNoise(pt.Text)
			return attachMatchingSubRule(TypeaheadConditionHop{
				Step: step, Connector: conn, Verb: connVerbLabel(conn, "visits"), Target: tgt,
				AttrKey: attrKey, AttrVal: "net_" + sanitizeHopVal(tgt), RawSpan: rawSpan, Enabled: true,
			}, availRules), true
		}
	}
	return TypeaheadConditionHop{}, false
}
