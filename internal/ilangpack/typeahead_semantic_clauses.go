package ilangpack

import (
	"fmt"
	"strings"
)

func makeApprovalConditionHop(step int, conn, rawSpan string, availRules []SubRuleCandidate) TypeaheadConditionHop {
	verb, tgt := nonEmptyOr(conn, "Without"), "approval"
	if strings.EqualFold(conn, "Unless") {
		verb, tgt = "Unless", "approved"
	} else if strings.EqualFold(conn, "Until") {
		verb, tgt = "Until", "approved"
	}
	return attachMatchingSubRule(TypeaheadConditionHop{
		Step: step, Connector: conn, Verb: verb, Target: tgt,
		AttrKey: "quorum_signed", AttrVal: "false", RawSpan: strings.TrimSpace(rawSpan), Enabled: true,
	}, availRules)
}

func tryBuildStateHopFromSemframe(step int, conn, p, rawSpan string, availRules []SubRuleCandidate) (TypeaheadConditionHop, bool) {
	attrKey := fmt.Sprintf("chain_hop_%d", step)
	switch {
	case isApprovalGateClauseLex(rawSpan) || isApprovalGateClauseLex(p):
		return makeApprovalConditionHop(step, conn, rawSpan, availRules), true
	case isZeroFundsClauseLex(p):
		return attachMatchingSubRule(TypeaheadConditionHop{
			Step: step, Connector: conn, Verb: nonEmptyOr(conn, "When"), Target: "no funds",
			AttrKey: attrKey, AttrVal: "no_funds", RawSpan: rawSpan, Enabled: true,
		}, availRules), true
	case isUnattendedClauseLex(p):
		return attachMatchingSubRule(TypeaheadConditionHop{
			Step: step, Connector: conn, Verb: nonEmptyOr(conn, "When"), Target: "unattended run",
			AttrKey: attrKey, AttrVal: "mode_unattended", RawSpan: rawSpan, Enabled: true,
		}, availRules), true
	}
	if chanTarget, ok := isUntrustedChannelClauseLex(p); ok {
		verb := "If browses"
		switch conn {
		case "When", "After", "While", "During":
			verb = conn + " on"
		case "":
			verb = "Browses"
		}
		return attachMatchingSubRule(TypeaheadConditionHop{
			Step: step, Connector: conn, Verb: verb, Target: chanTarget,
			AttrKey: "untrusted_channel", AttrVal: "true", RawSpan: rawSpan, Enabled: true,
		}, availRules), true
	}
	if brTarget, ok := detectBranchOrEnvTargetLex(lexTypeaheadTokens(p)); ok {
		return attachMatchingSubRule(TypeaheadConditionHop{
			Step: step, Connector: conn, Verb: nonEmptyOr(conn, "On"), Target: brTarget,
			AttrKey: attrKey, AttrVal: sanitizeHopVal(brTarget), RawSpan: rawSpan, Enabled: true,
		}, availRules), true
	}
	return TypeaheadConditionHop{}, false
}

func hasAnyCapabilityOrConceptLex(s string) bool {
	if hasAnyActionVerbLex(s) {
		return true
	}
	toks := lexTypeaheadTokens(s)
	if hasConcreteEntityLiteral(toks) {
		return true
	}
	_, hasConcept := resolveSemanticConcept(s)
	return hasConcept
}

func hasAnyActionOrBroadVerbLex(s string) bool {
	for _, t := range lexTypeaheadTokens(s) {
		if inferVerbTemplateKind(t) != "" || isBroadCapabilityVerbLex(t) {
			return true
		}
	}
	return false
}

func isPureStateOrRefClauseLex(s string) bool {
	toks := lexTypeaheadTokens(s)
	if len(toks) == 0 {
		return false
	}
	if _, ok := tryParseAtRefConditionHop(1, "If", s, toks, nil); ok {
		return true
	}
	if _, ok := tryBuildStateHopFromSemframe(1, "When", s, s, nil); ok {
		return !hasAnyActionOrBroadVerbLex(s) && !hasConcreteEntityLiteral(toks)
	}
	return false
}

func isApprovalObligationConsequentLex(cons string) bool {
	if isAnaphoricBlockClauseLex(cons) {
		return false
	}
	toks := lexTypeaheadTokens(cons)
	if len(toks) == 0 {
		return false
	}
	first := toks[0].Lower
	if deonticProhibitStems[toks[0].Stem] || first == "never" || first == "don't" || first == "dont" ||
		first == "enable" || first == "put" || first == "set" || first == "cut" || first == "keep" || first == "turn" {
		return false
	}
	return isApprovalGateClauseLex(cons)
}

func splitLeadingObligationConsequentLex(rest string) (prem, cons string, ok bool) {
	toks := lexTypeaheadTokens(rest)
	depth := 0
	for i := 2; i < len(toks); i++ {
		if toks[i].Kind == "lparen" {
			depth++
			continue
		}
		if toks[i].Kind == "rparen" && depth > 0 {
			depth--
			continue
		}
		if depth > 0 || !startsApprovalObligationTailAt(toks, i) {
			continue
		}
		prem = strings.TrimSpace(strings.Trim(rest[:toks[i].ByteStart], ",;"))
		cons = strings.TrimSpace(rest[toks[i].ByteStart:])
		if prem != "" && !isApprovalGateClauseLex(prem) && hasAnyCapabilityOrConceptLex(prem) && isApprovalObligationConsequentLex(cons) {
			return prem, cons, true
		}
	}
	return "", "", false
}

func startsApprovalObligationTailAt(toks []LexToken, i int) bool {
	if i+1 >= len(toks) {
		return false
	}
	w, st := toks[i].Lower, toks[i].Stem
	n1, n1St := toks[i+1].Lower, toks[i+1].Stem
	switch {
	case (w == "i" || w == "we" || w == "you" || w == "human" || w == "owner" || w == "user" || w == "admin" || w == "manager" || w == "reviewer") &&
		(hasObligationModalLex(toks[i:min(len(toks), i+3)]) || n1St == "approv" || n1St == "confirm" || n1 == "give" || n1 == "gives"):
		return true
	case (st == "ask" || st == "check" || st == "verifi" || st == "wait" || st == "prompt") &&
		(n1 == "me" || n1 == "with" || n1 == "for" || n1 == "first" || n1 == "human" || n1 == "owner" || n1 == "user"):
		return true
	case (w == "needs" || w == "need" || w == "requires" || w == "require") &&
		(n1 == "my" || n1 == "human" || n1 == "owner" || n1St == "approv" || n1St == "permiss" || n1St == "confirm" || n1 == "quorum" || n1 == "2fa" || n1 == "mfa"):
		return true
	case (w == "let" || w == "get") && (n1 == "me" || n1 == "my" || n1 == "human" || n1 == "owner" || n1 == "a"):
		return true
	}
	return false
}

func invertPremiseActionAndGateHops(leadConn, premText, consText string, extraAgents []string, availRules []SubRuleCandidate) parsedChainSplit {
	steps := splitTopLevelConjunctionLex(premText)
	actionIdx := -1
	for idx := len(steps) - 1; idx >= 0; idx-- {
		if !isPureStateOrRefClauseLex(steps[idx]) && (hasAnyCapabilityOrConceptLex(steps[idx]) || hasAnyActionOrBroadVerbLex(steps[idx])) {
			actionIdx = idx
			break
		}
	}
	if actionIdx < 0 {
		conds, _ := buildConditionHopsLex(leadConn, steps, "", extraAgents, availRules)
		conds = append(conds, makeApprovalConditionHop(len(conds)+1, "Without", consText, availRules))
		return parsedChainSplit{IsChained: true, AwaitingFinalStep: true, Conditions: conds}
	}
	var prereqSteps []string
	for idx, st := range steps {
		if idx != actionIdx {
			prereqSteps = append(prereqSteps, st)
		}
	}
	conds, actionAdj := buildConditionHopsLex(leadConn, prereqSteps, steps[actionIdx], extraAgents, availRules)
	conds = append(conds, makeApprovalConditionHop(len(conds)+1, "Without", consText, availRules))
	for i := range conds {
		conds[i].Step = i + 1
	}
	return parsedChainSplit{IsChained: true, Conditions: conds, ActionClause: actionAdj}
}

func tryParseLeadingObligationSplit(cleaned string, extraAgents []string, availRules []SubRuleCandidate) (parsedChainSplit, bool) {
	if isExclusiveAllowSentence(cleaned) {
		return parsedChainSplit{}, false
	}
	toks := lexTypeaheadTokens(cleaned)
	if len(toks) < 3 {
		return parsedChainSplit{}, false
	}
	if split, ok := trySplitObligationThenAction(cleaned, toks, extraAgents, availRules); ok {
		return split, true
	}
	return trySplitActionRequiresApproval(cleaned, toks, extraAgents, availRules)
}

func trySplitObligationThenAction(cleaned string, toks []LexToken, extraAgents []string, availRules []SubRuleCandidate) (parsedChainSplit, bool) {
	depth := 0
	for i := 1; i < len(toks)-1; i++ {
		if toks[i].Kind == "lparen" {
			depth++
			continue
		}
		if toks[i].Kind == "rparen" && depth > 0 {
			depth--
			continue
		}
		if depth > 0 {
			continue
		}
		if !isObligationBridgeTokenAt(toks, i) {
			continue
		}
		left := strings.TrimSpace(strings.Trim(cleaned[:toks[i].ByteStart], ",;"))
		right := strings.TrimSpace(cleaned[toks[i+1].ByteStart:])
		if left == "" || right == "" || !isApprovalObligationConsequentLex(left) {
			continue
		}
		if hasAnyCapabilityOrConceptLex(right) || hasAnyActionOrBroadVerbLex(right) {
			return invertPremiseActionAndGateHops("When", right, left, extraAgents, availRules), true
		}
	}
	return parsedChainSplit{}, false
}

func isObligationBridgeTokenAt(toks []LexToken, i int) bool {
	w := toks[i].Lower
	switch w {
	case "if", "when", "whenever", "before", "unless", "until":
		return true
	case "to":
		prev := toks[i-1].Lower
		if prev == "have" || prev == "has" || prev == "need" || prev == "needs" || prev == "needed" || prev == "got" || prev == "trying" || prev == "tries" {
			return false
		}
		return isApprovalGateClauseLex(toks[i-1].Text) || i >= 2 && isApprovalGateClauseLex(toks[i-2].Text+" "+toks[i-1].Text)
	default:
		return false
	}
}

func trySplitActionRequiresApproval(cleaned string, toks []LexToken, extraAgents []string, availRules []SubRuleCandidate) (parsedChainSplit, bool) {
	depth := 0
	for i := 1; i < len(toks)-1; i++ {
		if toks[i].Kind == "lparen" {
			depth++
			continue
		}
		if toks[i].Kind == "rparen" && depth > 0 {
			depth--
			continue
		}
		if depth > 0 {
			continue
		}
		w := toks[i].Lower
		isNeedVerb := w == "requires" || w == "require" || w == "needs" || w == "need" ||
			((w == "must" || w == "should") && i+1 < len(toks) && (toks[i+1].Lower == "have" || toks[i+1].Lower == "get"))
		if !isNeedVerb {
			continue
		}
		left := strings.TrimSpace(strings.Trim(cleaned[:toks[i].ByteStart], ",;"))
		right := strings.TrimSpace(cleaned[toks[i].ByteStart:])
		if left == "" || right == "" || hasDeonticModalityTokens(lexTypeaheadTokens(left)) || isApprovalGateClauseLex(left) {
			continue
		}
		if (hasAnyCapabilityOrConceptLex(left) || hasAnyActionOrBroadVerbLex(left)) && isApprovalGateClauseLex(right) {
			return invertPremiseActionAndGateHops("When", left, right, extraAgents, availRules), true
		}
	}
	return parsedChainSplit{}, false
}
