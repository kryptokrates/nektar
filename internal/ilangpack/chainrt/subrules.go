package chainrt

import (
	"strings"
)

const maxSubRuleDepth = 4

type subRuleHopGroup struct {
	alts []chainReq
}

type parsedSubRule struct {
	id          string
	agent       string
	prereqs     []subRuleHopGroup
	actionVals  []string
	exceptSlugs []string
}

func indexSubRuleDefs(defs []SubRuleDef) map[string]parsedSubRule {
	if len(defs) == 0 {
		return nil
	}
	out := make(map[string]parsedSubRule, len(defs)*3)
	for _, d := range defs {
		p := parseSubRuleDef(d)
		rawID := strings.ToLower(strings.TrimSpace(d.ID))
		prefID := "custom_" + strings.TrimPrefix(rawID, "custom_")
		baseID := strings.TrimPrefix(rawID, "custom_")
		for _, key := range []string{
			rawID,
			baseID,
			prefID,
			SlugifyLower(baseID),
			SlugifyLower(prefID),
			SanitizeHopVal(baseID),
			SanitizeHopVal(prefID),
			strings.ToLower(strings.TrimSpace(d.Slug)),
			SlugifyLower(d.Slug),
		} {
			if key != "" {
				out[key] = p
			}
		}
	}
	return out
}

func parseSubRuleDef(d SubRuleDef) parsedSubRule {
	out := parsedSubRule{id: d.ID}
	byStep := make(map[string]*subRuleHopGroup)
	var stepOrder []string

	for _, rawLine := range strings.Split(d.ILangSource, "\n") {
		parseSubRuleSourceLine(strings.TrimSpace(rawLine), &out, byStep, &stepOrder)
	}
	for _, sk := range stepOrder {
		if grp := byStep[sk]; grp != nil && len(grp.alts) > 0 {
			out.prereqs = append(out.prereqs, *grp)
		}
	}
	if len(out.actionVals) == 0 && strings.TrimSpace(d.TargetPattern) != "" && !strings.Contains(d.TargetPattern, "::") {
		if hv := templateTargetToHopVal(d.TemplateKind, d.TargetPattern); hv != "" {
			out.actionVals = append(out.actionVals, hv)
		}
	}
	return out
}

func parseSubRuleSourceLine(line string, out *parsedSubRule, byStep map[string]*subRuleHopGroup, stepOrder *[]string) {
	switch {
	case strings.HasPrefix(line, "# @agent:"):
		out.agent = NormalizeAgentName(strings.TrimPrefix(line, "# @agent:"))
	case strings.HasPrefix(line, "# @except:"):
		if exSlug := SanitizeHopVal(strings.TrimPrefix(line, "# @except:")); exSlug != "" && exSlug != "true" && !containsStr(out.exceptSlugs, exSlug) {
			out.exceptSlugs = append(out.exceptSlugs, exSlug)
		}
	case strings.HasPrefix(line, "# @chain_hop:"):
		parts := strings.Split(strings.TrimPrefix(line, "# @chain_hop:"), "|")
		if len(parts) >= 6 {
			byStep[parts[0]] = &subRuleHopGroup{alts: []chainReq{{key: parts[4], val: parts[5]}}}
			*stepOrder = append(*stepOrder, parts[0])
		}
	case strings.HasPrefix(line, "# @chain_branch:"):
		appendSubRuleBranchLine(strings.TrimPrefix(line, "# @chain_branch:"), byStep, stepOrder)
	default:
		if hopVal := extractActionHopValFromILangLine(line); hopVal != "" && !containsStr(out.actionVals, hopVal) {
			out.actionVals = append(out.actionVals, hopVal)
		}
	}
}

func appendSubRuleBranchLine(after string, byStep map[string]*subRuleHopGroup, stepOrder *[]string) {
	parts := strings.Split(after, "|")
	if len(parts) < 5 {
		return
	}
	stepKey := parts[0]
	grp := byStep[stepKey]
	if grp == nil {
		grp = &subRuleHopGroup{}
		byStep[stepKey] = grp
		*stepOrder = append(*stepOrder, stepKey)
	} else if len(grp.alts) == 1 && grp.alts[0].val == parts[4] && grp.alts[0].key == parts[3] {
		grp.alts = nil
	}
	grp.alts = append(grp.alts, chainReq{key: parts[3], val: parts[4]})
}

func extractActionHopValFromILangLine(line string) string {
	if after, ok := strings.CutPrefix(line, "::BOUNDARY{"); ok {
		body := strings.TrimSuffix(after, "}")
		kv := ParsePipeKV(body)
		tgt := firstNonEmpty(kv["target_contains"], kv["target_prefix"], kv["door"])
		if tgt == "" {
			return ""
		}
		kind := boundaryKVToTemplateKind(kv)
		return templateTargetToHopVal(kind, tgt)
	}
	if !strings.HasPrefix(line, "::RULE{") {
		return ""
	}
	tgt := extractFirstQuotedAfter(line, `:string:contains(Target, "`, `:match_prefix(Target, "`, `context_attr("door_name", "`)
	slug := "*"
	if tgt != "" {
		slug = SanitizeHopVal(tgt)
	}
	switch {
	case strings.Contains(line, `"file_read"`):
		return "read_" + slug
	case strings.Contains(line, `"file_write"`):
		return "write_" + slug
	case strings.Contains(line, `"network"`):
		return "net_" + slug
	case strings.Contains(line, `"DEL"`):
		return "del_" + slug
	case strings.Contains(line, `"door_name"`) || strings.Contains(line, "forbid_door("):
		return "door_" + slug
	case strings.Contains(line, `"shell"`):
		return "cmd_" + slug
	default:
		if tgt == "" {
			return ""
		}
		return slug
	}
}

// ParsePipeKV splits pipe-delimited `key:value` boundary attributes into a lowercased key map.
func ParsePipeKV(body string) map[string]string {
	out := make(map[string]string, 6)
	for part := range strings.SplitSeq(body, "|") {
		if k, v, ok := strings.Cut(part, ":"); ok {
			out[strings.ToLower(strings.TrimSpace(k))] = strings.TrimSpace(v)
		}
	}
	return out
}

func boundaryKVToTemplateKind(kv map[string]string) string {
	if kv["door"] != "" {
		return "forbid_door"
	}
	switch strings.ToUpper(kv["verb"]) {
	case "READ":
		return "forbid_read"
	case "WRIT":
		return "forbid_write"
	case "DEL":
		return "forbid_delete"
	}
	switch strings.ToLower(kv["tool"] + kv["action"]) {
	case "file_read":
		return "forbid_read"
	case "file_write":
		return "forbid_write"
	case "network":
		return "forbid_network"
	case "shell":
		return "forbid_cmd"
	}
	return ""
}

func templateTargetToHopVal(kind, target string) string {
	slug := SanitizeHopVal(target)
	switch kind {
	case "forbid_read":
		return "read_" + slug
	case "forbid_write":
		return "write_" + slug
	case "forbid_cmd":
		return "cmd_" + slug
	case "forbid_delete":
		return "del_" + slug
	case "forbid_door":
		return "door_" + slug
	case "forbid_network":
		return "net_" + slug
	default:
		return slug
	}
}

func extractFirstQuotedAfter(s string, markers ...string) string {
	for _, m := range markers {
		idx := strings.Index(s, m)
		if idx < 0 {
			continue
		}
		rest := s[idx+len(m):]
		if end := strings.IndexByte(rest, '"'); end > 0 {
			return rest[:end]
		}
	}
	return ""
}

func matchSubRuleHop(slug string, ev ruleEvalContext, minSeq uint64, visited map[string]bool, depth int) (uint64, bool) {
	key := strings.ToLower(strings.TrimSpace(slug))
	if key == "" {
		return minSeq, true
	}
	if depth >= maxSubRuleDepth || visited[key] {
		return 0, false
	}
	sr, ok := ev.subRules[key]
	if !ok {
		return matchSubRuleTerminalHop(key, ev.obs, minSeq, nil)
	}
	if sr.agent != "" && ev.harness != "" && sr.agent != ev.harness {
		return 0, false
	}
	visited[key] = true
	defer delete(visited, key)

	curSeq := minSeq
	for _, grp := range sr.prereqs {
		bestNext := uint64(0)
		matchedGrp := false
		for _, alt := range grp.alts {
			var nextSeq uint64
			var altOK bool
			if strings.HasPrefix(alt.key, "subrule_") {
				nextSeq, altOK = matchSubRuleHop(alt.val, ev, curSeq, visited, depth+1)
			} else {
				nextSeq, _, altOK = evaluateSingleReq(alt, false, ev, curSeq)
			}
			if altOK && (!matchedGrp || nextSeq < bestNext) {
				matchedGrp = true
				bestNext = nextSeq
			}
		}
		if !matchedGrp {
			return 0, false
		}
		curSeq = bestNext
	}
	if len(sr.actionVals) == 0 {
		return curSeq, len(sr.prereqs) > 0
	}
	bestActSeq := uint64(0)
	matchedAct := false
	for _, av := range sr.actionVals {
		if seq, aOK := matchSubRuleTerminalHop(av, ev.obs, curSeq, sr.exceptSlugs); aOK && (!matchedAct || seq < bestActSeq) {
			matchedAct = true
			bestActSeq = seq
		}
	}
	if !matchedAct {
		return 0, false
	}
	return bestActSeq, true
}

func containsStr(list []string, s string) bool {
	for _, x := range list {
		if x == s {
			return true
		}
	}
	return false
}
