package ilangpack

import (
	"fmt"
	"slices"
	"strconv"
	"strings"
)

func attachMatchingSubRule(hop TypeaheadConditionHop, availRules []SubRuleCandidate) TypeaheadConditionHop {
	if hop.SubRuleID != "" || hop.Target == "" {
		return hop
	}
	lowTgt := strings.ToLower(strings.TrimSpace(hop.Target))
	for _, c := range availRules {
		cTgt := strings.ToLower(strings.TrimSpace(c.Target))
		if cTgt != "" && cTgt == lowTgt {
			hop.SubRuleID = c.ID
			hop.SubRuleTitle = c.Title
			return hop
		}
		if (lowTgt == "untrusted web" || lowTgt == "untrusted chat") && c.ID == "pack_web_chat_shield" {
			hop.SubRuleID = c.ID
			hop.SubRuleTitle = c.Title
			return hop
		}
		if lowTgt == "unattended run" && c.ID == "pack_overnight_autopilot" {
			hop.SubRuleID = c.ID
			hop.SubRuleTitle = c.Title
			return hop
		}
	}
	return hop
}

func hasConcreteFileTokenLex(s string) bool {
	for _, t := range lexTypeaheadTokens(s) {
		if looksLikeFileOrPathToken(t.Text) {
			return true
		}
	}
	return false
}

func connVerbLabel(conn, actionWord string) string {
	c := strings.TrimSpace(conn)
	if c == "" || strings.EqualFold(c, "And") || strings.EqualFold(c, "First") {
		return titleWord(actionWord)
	}
	return c + " " + actionWord
}

func isWildcardCapabilityTarget(target string) bool {
	low := strings.ToLower(strings.TrimSpace(target))
	switch low {
	case "*", "all websites", "all commands", "all files", "all tools", "all secrets", "all_secrets", "all memory":
		return true
	default:
		return false
	}
}

// buildChainedRuleLines lowers agent scoping, inline `except` exclusions, and multi-hop conditions
// into lossless metadata comments + stratified PolicyDAG and LawBook L0 `::RULE` clauses.
func buildChainedRuleLines(agent string, conds []TypeaheadConditionHop, slot TypeaheadTargetSlot) []string {
	cleanTarget := strings.TrimSpace(strings.NewReplacer("|", " ", "{", " ", "}", " ", "\r", " ", "\n", " ").Replace(slot.Target))
	if cleanTarget == "" {
		return nil
	}
	normAgent := NormalizeAgentName(agent)
	activeConds := collectActiveConditionHops(conds)
	if len(activeConds) == 0 && normAgent == "" && len(slot.Exclusions) == 0 {
		return emitUnscopedBoundaryLines(slot, cleanTarget)
	}
	var lines []string
	if normAgent != "" {
		lines = append(lines, "# @agent:"+normAgent)
	}
	for _, ex := range slot.Exclusions {
		if cleanEx := strings.TrimSpace(ex); cleanEx != "" {
			lines = append(lines, "# @except:"+strings.ReplaceAll(cleanEx, "\n", " "))
		}
	}
	if len(activeConds) == 0 {
		return append(lines, emitDirectScopedRuleLines(normAgent, slot, cleanTarget)...)
	}

	hopLines, hopAlts := encodeChainedHopMetadata(activeConds, slot)
	lines = append(lines, hopLines...)
	return append(lines, emitChainedConditionPaths(normAgent, slot, cleanTarget, hopAlts)...)
}

func collectActiveConditionHops(conds []TypeaheadConditionHop) []TypeaheadConditionHop {
	var out []TypeaheadConditionHop
	for _, c := range conds {
		if c.Enabled && strings.TrimSpace(c.Target) != "" {
			out = append(out, c)
		}
	}
	return out
}

func emitUnscopedBoundaryLines(slot TypeaheadTargetSlot, cleanTarget string) []string {
	var lines []string
	if slot.SubRuleID != "" {
		lines = append(lines, fmt.Sprintf("# @uses_rule:%s|%s", slot.SubRuleID, strings.ReplaceAll(slot.SubRuleTitle, "|", "/")))
	}
	if line := buildBoundaryLine(slot.Kind, cleanTarget); line != "" {
		lines = append(lines, line)
	}
	return lines
}

func emitDirectScopedRuleLines(normAgent string, slot TypeaheadTargetSlot, cleanTarget string) []string {
	var lines []string
	if slot.SubRuleID != "" {
		lines = append(lines, fmt.Sprintf("# @uses_rule:%s|%s", slot.SubRuleID, strings.ReplaceAll(slot.SubRuleTitle, "|", "/")))
	}
	polConds := []string{"requested_action(P, A, R)"}
	var lbConds []string
	if normAgent != "" {
		qAgent := strconv.Quote(normAgent)
		polConds = append(polConds, fmt.Sprintf(`context_attr("gate_harness", %s)`, qAgent))
		lbConds = append(lbConds, fmt.Sprintf(`chain_cond(Actor, "gate_harness", %s)`, qAgent))
	}
	polConds, lbConds = appendSlotExclusionConds(slot.Exclusions, polConds, lbConds)
	return append(lines, emitTargetChainedRules(slot.Kind, cleanTarget, polConds, lbConds)...)
}

func appendSlotExclusionConds(exclusions, polConds, lbConds []string) ([]string, []string) {
	for _, ex := range exclusions {
		slug := sanitizeHopVal(ex)
		if slug == "" || slug == "true" {
			continue
		}
		qKey := strconv.Quote("except_" + slug)
		polConds = append(polConds, fmt.Sprintf(`!context_attr(%s, "true")`, qKey))
		lbConds = append(lbConds, fmt.Sprintf(`!chain_cond(Actor, %s, "true")`, qKey))
	}
	return polConds, lbConds
}

func encodeChainedHopMetadata(activeConds []TypeaheadConditionHop, slot TypeaheadTargetSlot) ([]string, [][]TypeaheadConditionHop) {
	var lines, usedIDs []string
	recordUse := func(id, title string) {
		if id != "" && !slices.Contains(usedIDs, id) {
			usedIDs = append(usedIDs, id)
			lines = append(lines, fmt.Sprintf("# @uses_rule:%s|%s", id, strings.ReplaceAll(title, "|", "/")))
		}
	}
	hopAlternatives := make([][]TypeaheadConditionHop, 0, len(activeConds))
	for idx, c := range activeConds {
		stepNo := idx + 1
		key := nonEmptyOr(c.AttrKey, fmt.Sprintf("chain_hop_%d", stepNo))
		val := nonEmptyOr(c.AttrVal, sanitizeHopVal(c.Target))
		lines = append(lines, fmt.Sprintf("# @chain_hop:%d|%s|%s|%s|%s|%s",
			stepNo, c.Connector, strings.ReplaceAll(c.Verb, "|", "/"), strings.ReplaceAll(c.Target, "|", "/"), key, val))
		recordUse(c.SubRuleID, c.SubRuleTitle)
		if len(c.Branches) >= 2 {
			alts := make([]TypeaheadConditionHop, 0, len(c.Branches))
			for _, br := range c.Branches {
				bKey := nonEmptyOr(br.AttrKey, key)
				bVal := nonEmptyOr(br.AttrVal, sanitizeHopVal(br.Target))
				lines = append(lines, fmt.Sprintf("# @chain_branch:%d|%s|%s|%s|%s",
					stepNo, strings.ReplaceAll(br.Verb, "|", "/"), strings.ReplaceAll(br.Target, "|", "/"), bKey, bVal))
				recordUse(br.SubRuleID, br.SubRuleTitle)
				cp := br
				cp.AttrKey, cp.AttrVal = bKey, bVal
				alts = append(alts, cp)
			}
			hopAlternatives = append(hopAlternatives, alts)
		} else {
			cp := c
			cp.AttrKey, cp.AttrVal = key, val
			hopAlternatives = append(hopAlternatives, []TypeaheadConditionHop{cp})
		}
	}
	recordUse(slot.SubRuleID, slot.SubRuleTitle)
	return lines, hopAlternatives
}

func emitChainedConditionPaths(normAgent string, slot TypeaheadTargetSlot, cleanTarget string, hopAlternatives [][]TypeaheadConditionHop) []string {
	var lines []string
	for _, pathConds := range expandConditionProduct(hopAlternatives, 8) {
		polConds := []string{"requested_action(P, A, R)"}
		var lbConds []string
		if normAgent != "" {
			qAgent := strconv.Quote(normAgent)
			polConds = append(polConds, fmt.Sprintf(`context_attr("gate_harness", %s)`, qAgent))
			lbConds = append(lbConds, fmt.Sprintf(`chain_cond(Actor, "gate_harness", %s)`, qAgent))
		}
		polConds, lbConds = appendSlotExclusionConds(slot.Exclusions, polConds, lbConds)
		for _, c := range pathConds {
			polConds = append(polConds, fmt.Sprintf("context_attr(%s, %s)", strconv.Quote(c.AttrKey), strconv.Quote(c.AttrVal)))
			if c.AttrKey == "untrusted_channel" && c.AttrVal == "true" {
				lbConds = append(lbConds, "untrusted_channel(Actor)")
			} else {
				lbConds = append(lbConds, fmt.Sprintf("chain_cond(Actor, %s, %s)", strconv.Quote(c.AttrKey), strconv.Quote(c.AttrVal)))
			}
		}
		lines = append(lines, emitTargetChainedRules(slot.Kind, cleanTarget, polConds, lbConds)...)
	}
	return lines
}

func expandConditionProduct(groups [][]TypeaheadConditionHop, maxPaths int) [][]TypeaheadConditionHop {
	paths := [][]TypeaheadConditionHop{{}}
	for _, grp := range groups {
		var next [][]TypeaheadConditionHop
		for _, prefix := range paths {
			for _, item := range grp {
				row := append(append([]TypeaheadConditionHop(nil), prefix...), item)
				next = append(next, row)
				if len(next) >= maxPaths {
					break
				}
			}
			if len(next) >= maxPaths {
				break
			}
		}
		paths = next
	}
	return paths
}

func splitSchemeSafeSubstrings(target string) []string {
	var parts []string
	rem := target
	for {
		idx := strings.Index(rem, "//")
		if idx < 0 {
			if clean := strings.TrimSpace(strings.Trim(rem, ":")); clean != "" {
				parts = append(parts, clean)
			}
			break
		}
		left := rem[:idx]
		// Strip trailing scheme word ("https:", "http:", "wss:", "ftp:") before "//"
		if sp := strings.LastIndexAny(left, " \t"); sp >= 0 {
			if prefix := strings.TrimSpace(left[:sp]); prefix != "" {
				parts = append(parts, prefix)
			}
		}
		rem = rem[idx+2:]
	}
	if len(parts) == 0 {
		return []string{strings.ReplaceAll(target, "//", "/")}
	}
	return parts
}

func emitTargetChainedRules(kind, cleanTarget string, polConds, lbConds []string) []string {
	wildcard := isWildcardCapabilityTarget(cleanTarget)
	subTargets := splitSchemeSafeSubstrings(cleanTarget)
	switch kind {
	case "forbid_door":
		if wildcard {
			p := append(append([]string(nil), polConds...), `context_attr("door_name", Door)`)
			lbDoor := make([]string, 0, len(lbConds)+1)
			for _, lc := range lbConds {
				lbDoor = append(lbDoor, strings.ReplaceAll(lc, "(Actor", "(Caller"))
			}
			lbDoor = append(lbDoor, "req_door_unlock(Caller, Vault, Door)")
			return []string{
				fmt.Sprintf("::RULE{head:forbid(P, A, R)|if:%s|by:owner_confirmed|conf:confirmed}", strings.Join(p, ", ")),
				fmt.Sprintf("::RULE{head:forbid_door(Caller, Vault, Door)|if:%s|by:owner_confirmed|conf:confirmed}", strings.Join(lbDoor, ", ")),
			}
		}
		doorID := slugifyAlphaNumUpper(cleanTarget)
		if doorID == "" {
			doorID = "SECRET"
		}
		qDoor := strconv.Quote(doorID)
		p := append(append([]string(nil), polConds...), fmt.Sprintf(`context_attr("door_name", %s)`, qDoor))
		lbDoor := make([]string, 0, len(lbConds)+1)
		for _, lc := range lbConds {
			lbDoor = append(lbDoor, strings.ReplaceAll(lc, "(Actor", "(Caller"))
		}
		lbDoor = append(lbDoor, fmt.Sprintf("req_door_unlock(Caller, Vault, %s)", qDoor))
		return []string{
			fmt.Sprintf("::RULE{head:forbid(P, A, R)|if:%s|by:owner_confirmed|conf:confirmed}", strings.Join(p, ", ")),
			fmt.Sprintf("::RULE{head:forbid_door(Caller, Vault, %s)|if:%s|by:owner_confirmed|conf:confirmed}", qDoor, strings.Join(lbDoor, ", ")),
		}
	case "forbid_untrusted_memory":
		p := append(append([]string(nil), polConds...), `context_attr("memory_op", Op)`, `context_attr("untrusted_channel", "true")`)
		lb := append(append([]string(nil), lbConds...), "req_memory_op(Op, Actor, Space, Target)", "untrusted_channel(Actor)")
		if !wildcard {
			p = append(p, `context_attr("gate_target", Target)`)
			for _, st := range subTargets {
				qSt := strconv.Quote(st)
				p = append(p, fmt.Sprintf(":string:contains(Target, %s)", qSt))
				lb = append(lb, fmt.Sprintf(":string:contains(Target, %s)", qSt))
			}
		}
		return []string{
			fmt.Sprintf("::RULE{head:forbid(P, A, R)|if:%s|by:owner_confirmed|conf:confirmed}", strings.Join(p, ", ")),
			fmt.Sprintf("::RULE{head:forbid_memory_op(Op, Actor, Space, Target)|if:%s|by:owner_confirmed|conf:confirmed}", strings.Join(lb, ", ")),
		}
	case "forbid_delete":
		p := append(append([]string(nil), polConds...), `context_attr("ilang_verb", "DEL")`)
		lb := append(append([]string(nil), lbConds...), "req_tool(Actor, TC, Target)", `req_verb(Actor, "DEL", Target)`)
		if !wildcard {
			p = append(p, `context_attr("gate_target", Target)`)
			for _, st := range subTargets {
				qSt := strconv.Quote(st)
				p = append(p, fmt.Sprintf(":string:contains(Target, %s)", qSt))
				lb = append(lb, fmt.Sprintf(":string:contains(Target, %s)", qSt))
			}
		}
		return []string{
			fmt.Sprintf("::RULE{head:forbid(P, A, R)|if:%s|by:owner_confirmed|conf:confirmed}", strings.Join(p, ", ")),
			fmt.Sprintf("::RULE{head:forbid_tool(Actor, TC, Target)|if:%s|by:owner_confirmed|conf:confirmed}", strings.Join(lb, ", ")),
		}
	default:
		toolClass := "shell"
		if meta, ok := templateMetaByID(kind); ok && meta.tool != "" {
			toolClass = meta.tool
		}
		qTC := strconv.Quote(toolClass)
		p := append(append([]string(nil), polConds...), fmt.Sprintf(`context_attr("gate_tool_class", %s)`, qTC))
		lb := append(append([]string(nil), lbConds...), fmt.Sprintf("req_tool(Actor, %s, Target)", qTC))
		if !wildcard {
			p = append(p, `context_attr("gate_target", Target)`)
			for _, st := range subTargets {
				qSt := strconv.Quote(st)
				p = append(p, fmt.Sprintf(":string:contains(Target, %s)", qSt))
				lb = append(lb, fmt.Sprintf(":string:contains(Target, %s)", qSt))
			}
		}
		return []string{
			fmt.Sprintf("::RULE{head:forbid(P, A, R)|if:%s|by:owner_confirmed|conf:confirmed}", strings.Join(p, ", ")),
			fmt.Sprintf("::RULE{head:forbid_tool(Actor, %s, Target)|if:%s|by:owner_confirmed|conf:confirmed}", qTC, strings.Join(lb, ", ")),
		}
	}
}

// parseChainHopComments extracts persisted @chain_hop, @chain_branch, and @uses_rule metadata without regex.
func parseChainHopComments(src string) ([]TypeaheadConditionHop, []string) {
	var hops []TypeaheadConditionHop
	byStep := make(map[int]int)
	var usedRuleIDs []string

	for rawLine := range strings.SplitSeq(strings.ReplaceAll(src, "\r\n", "\n"), "\n") {
		ln := strings.TrimSpace(rawLine)
		if !strings.HasPrefix(ln, "#") {
			continue
		}
		body := strings.TrimSpace(strings.TrimPrefix(ln, "#"))
		switch {
		case strings.HasPrefix(body, "@chain_hop:"):
			parts := strings.Split(strings.TrimPrefix(body, "@chain_hop:"), "|")
			if len(parts) == 6 {
				step, _ := strconv.Atoi(strings.TrimSpace(parts[0]))
				byStep[step] = len(hops)
				hops = append(hops, TypeaheadConditionHop{
					Step: step, Connector: strings.TrimSpace(parts[1]), Verb: strings.TrimSpace(parts[2]),
					Target: strings.TrimSpace(parts[3]), AttrKey: strings.TrimSpace(parts[4]), AttrVal: strings.TrimSpace(parts[5]), Enabled: true,
				})
			}
		case strings.HasPrefix(body, "@chain_branch:"):
			parts := strings.Split(strings.TrimPrefix(body, "@chain_branch:"), "|")
			if len(parts) == 5 {
				step, _ := strconv.Atoi(strings.TrimSpace(parts[0]))
				if idx, ok := byStep[step]; ok {
					hops[idx].Branches = append(hops[idx].Branches, TypeaheadConditionHop{
						Step: step, Verb: strings.TrimSpace(parts[1]), Target: strings.TrimSpace(parts[2]),
						AttrKey: strings.TrimSpace(parts[3]), AttrVal: strings.TrimSpace(parts[4]), Enabled: true,
					})
				}
			}
		case strings.HasPrefix(body, "@uses_rule:"):
			idPart, _, _ := strings.Cut(strings.TrimPrefix(body, "@uses_rule:"), "|")
			idPart = strings.TrimSpace(idPart)
			if idPart != "" && !slices.Contains(usedRuleIDs, idPart) {
				usedRuleIDs = append(usedRuleIDs, idPart)
			}
		}
	}
	return hops, usedRuleIDs
}
