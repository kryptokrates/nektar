package ilangpack

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"
)

var (
	reTimeWindowValue  = regexp.MustCompile(`^(\d{1,2}):(\d{2})\s*-\s*(\d{1,2}):(\d{2})$`)
	reTimeWindowClause = regexp.MustCompile(`(?i)\b(?:between\s+(\d{1,2}:\d{2})\s+and\s+(\d{1,2}:\d{2})|from\s+(\d{1,2}:\d{2})\s+(?:to|until)\s+(\d{1,2}:\d{2}))(?:\s+(utc|local))?\b`)
)

// ParseTimeWindowValue parses a 24h "HH:MM-HH:MM" range into minutes-of-day (0..1439)
// and returns the canonical zero-padded string.
func ParseTimeWindowValue(raw string) (startMin, endMin int, norm string, ok bool) {
	m := reTimeWindowValue.FindStringSubmatch(strings.TrimSpace(raw))
	if len(m) != 5 {
		return 0, 0, "", false
	}
	sh, err1 := strconv.Atoi(m[1])
	sm, err2 := strconv.Atoi(m[2])
	eh, err3 := strconv.Atoi(m[3])
	em, err4 := strconv.Atoi(m[4])
	if err1 != nil || err2 != nil || err3 != nil || err4 != nil {
		return 0, 0, "", false
	}
	if sh < 0 || sh > 23 || sm < 0 || sm > 59 || eh < 0 || eh > 23 || em < 0 || em > 59 {
		return 0, 0, "", false
	}
	startMin = sh*60 + sm
	endMin = eh*60 + em
	return startMin, endMin, formatMinuteHHMM(startMin) + "-" + formatMinuteHHMM(endMin), true
}

func formatMinuteHHMM(minOfDay int) string {
	if minOfDay < 0 {
		minOfDay = 0
	}
	minOfDay %= 1440
	return fmt.Sprintf("%02d:%02d", minOfDay/60, minOfDay%60)
}

func tryFastPathTimeWindowSpec(raw string) (UniversalRuleSpec, bool) {
	locs := reTimeWindowClause.FindAllStringSubmatchIndex(raw, 2)
	if len(locs) != 1 {
		return UniversalRuleSpec{}, false
	}
	loc := locs[0]
	m := reTimeWindowClause.FindStringSubmatch(raw[loc[0]:loc[1]])
	startStr, endStr := m[1], m[2]
	if startStr == "" {
		startStr, endStr = m[3], m[4]
	}
	tz := "local"
	if strings.EqualFold(m[5], "utc") {
		tz = "utc"
	}
	sMin, eMin, norm, ok := ParseTimeWindowValue(startStr + "-" + endStr)
	if !ok || sMin == eMin {
		return UniversalRuleSpec{}, false
	}
	rem := strings.TrimSpace(raw[:loc[0]] + " " + raw[loc[1]:])
	rem = strings.Trim(rem, ",;:- ")
	if rem == "" {
		return UniversalRuleSpec{}, false
	}
	// Never guess on multi-clause conditions beyond the single time window.
	lowRem := " " + strings.ToLower(rem) + " "
	for _, cue := range []string{" if ", " when ", " unless ", " without ", " after ", " before ", " ago", " tag", " medical", " billing", " fragment", " except ", " and ", " or ", " because "} {
		if strings.Contains(lowRem, cue) {
			return UniversalRuleSpec{}, false
		}
	}
	// Normalize common plural slip ("all tools calls" -> "all tool calls").
	rem = strings.ReplaceAll(rem, "tools calls", "tool calls")
	rem = strings.ReplaceAll(rem, "Tools calls", "tool calls")
	base, ok := TryFastPathRuleSpec(rem, "")
	if !ok {
		return UniversalRuleSpec{}, false
	}
	base.ConditionGroups = []UniversalConditionGroup{
		{All: []UniversalCondition{{Kind: "time_window", Op: "eq", Field: tz, Value: norm}}},
	}
	return base, true
}

var fastPathBlockVerbs = map[string]bool{
	"block": true, "forbid": true, "ban": true, "deny": true, "prohibit": true, "stop": true,
}

var fastPathActionVerbs = map[string][]string{
	"run": {"shell"}, "running": {"shell"}, "exec": {"shell"}, "execute": {"shell"}, "executing": {"shell"},
	"read": {"file_read"}, "reading": {"file_read"}, "open": {"file_read"}, "opening": {"file_read"}, "view": {"file_read"}, "viewing": {"file_read"},
	"write": {"file_write", "file_delete"}, "writing": {"file_write", "file_delete"},
	"edit": {"file_write", "file_delete"}, "editing": {"file_write", "file_delete"},
	"modify": {"file_write", "file_delete"}, "modifying": {"file_write", "file_delete"},
	"delete": {"file_delete"}, "deleting": {"file_delete"}, "remove": {"file_delete"}, "removing": {"file_delete"}, "erase": {"file_delete"},
	"access": {"file_read", "file_write", "file_delete"}, "accessing": {"file_read", "file_write", "file_delete"},
	"touch": {"file_read", "file_write", "file_delete"}, "touching": {"file_read", "file_write", "file_delete"},
	"visit": {"network"}, "visiting": {"network"}, "browse": {"network"}, "browsing": {"network"}, "fetch": {"network"}, "connect": {"network"},
	"unlock": {"door_unlock"}, "unlocking": {"door_unlock"}, "decrypt": {"door_unlock"}, "decrypting": {"door_unlock"},
}

var wellKnownFolderTargets = map[string][]UniversalTargetMatch{
	"desktop":   {{Match: "contains", Pattern: "Desktop"}, {Match: "contains", Pattern: "desktop"}},
	"downloads": {{Match: "contains", Pattern: "Downloads"}, {Match: "contains", Pattern: "downloads"}},
	"documents": {{Match: "contains", Pattern: "Documents"}, {Match: "contains", Pattern: "documents"}},
	"ssh":       {{Match: "contains", Pattern: ".ssh"}},
	".ssh":      {{Match: "contains", Pattern: ".ssh"}},
	"~/.ssh":    {{Match: "contains", Pattern: ".ssh"}},
	"env":       {{Match: "contains", Pattern: ".env"}},
	".env":      {{Match: "contains", Pattern: ".env"}},
}

var nonSpaceFolderWords = map[string]bool{
	"desktop": true, "downloads": true, "documents": true, "home": true,
	"ssh": true, ".ssh": true, "env": true, ".env": true, "vault": true,
	"folder": true, "directory": true, "files": true,
}

var knownFastPathAgents = map[string]bool{
	"claude": true, "claude-code": true, "codex": true, "codex-cli": true,
	"hermes": true, "hermes-agent": true, "cursor": true, "cursor-agent": true,
	"gemini": true, "gemini-cli": true, "openclaw": true, "antigravity": true,
	"devin": true, "aider": true, "windsurf": true, "copilot": true,
	"goose": true, "cron-worker": true, "chat-agent": true,
}

// TryFastPathRuleSpec parses unambiguous single-clause rule sentences locally in <1 ms
// (both imperative "block rm -rf" and conversational "i want no agent to access files in the desktop").
// Conditional, temporal, or multi-clause English abstains cleanly to structured extraction or guided graph editing.
func TryFastPathRuleSpec(raw, defaultSpace string) (UniversalRuleSpec, bool) {
	s := strings.TrimSpace(raw)
	if s == "" || strings.HasSuffix(s, "?") {
		return UniversalRuleSpec{}, false
	}
	if tw, ok := tryFastPathTimeWindowSpec(s); ok {
		_ = defaultSpace
		return tw, true
	}
	lead, ok := parseFastPathLeadIn(strings.Fields(s))
	if !ok || len(lead.rest) == 0 {
		return UniversalRuleSpec{}, false
	}
	effect, subjScope, agents, rest := lead.effect, lead.subjScope, lead.agents, lead.rest
	lowRest := " " + strings.ToLower(strings.Join(rest, " ")) + " "
	for _, cue := range []string{" if ", " when ", " unless ", " without ", " after ", " before ", " ago", " minute", " hour", " tag", " medical", " billing", " fragment", " except ", " and ", " or ", " because "} {
		if strings.Contains(lowRest, cue) {
			return UniversalRuleSpec{}, false
		}
	}
	rest, space := stripFastPathTrailingSpace(rest)
	if len(rest) == 0 {
		return UniversalRuleSpec{}, false
	}
	if subjScope == "all_agents" && len(agents) == 0 && knownFastPathAgents[strings.ToLower(rest[0])] && len(rest) >= 2 {
		subjScope = "agent"
		agents = []string{NormalizeAgentName(rest[0])}
		rest = stripLeadingConnector(rest[1:])
	}
	joinedLow := strings.ToLower(strings.Join(rest, " "))
	if joinedLow == "all tool calls" || joinedLow == "all tools calls" || joinedLow == "all tools" || joinedLow == "every tool call" || joinedLow == "everything" {
		return UniversalRuleSpec{
			Effect: effect, IsRule: true, Zone: "context", Space: space,
			SubjectScope: subjScope, Agents: agents,
			ActionScope: "all_agent_tools",
		}, true
	}
	actScope, classes, targets, ok := parseFastPathActionAndTargets(rest)
	if !ok {
		return UniversalRuleSpec{}, false
	}
	_ = defaultSpace
	return UniversalRuleSpec{
		Effect: effect, IsRule: true, Zone: "context", Space: space,
		SubjectScope: subjScope, Agents: agents,
		ActionScope: actScope, Classes: classes, Targets: targets,
	}, true
}

type fastPathLeadIn struct {
	effect    string
	subjScope string
	agents    []string
	rest      []string
}

func parseFastPathLeadIn(fields []string) (fastPathLeadIn, bool) {
	if len(fields) < 2 {
		return fastPathLeadIn{}, false
	}
	low := make([]string, len(fields))
	for i, f := range fields {
		low[i] = strings.ToLower(strings.Trim(f, ",.;:"))
	}
	if fastPathBlockVerbs[low[0]] {
		sc, ags, rem := consumeOptionalFastPathSubject(fields[1:])
		return fastPathLeadIn{effect: "deny", subjScope: sc, agents: ags, rest: stripLeadingConnector(rem)}, true
	}
	if (low[0] == "ask" || low[0] == "prompt") && len(fields) >= 3 && (low[1] == "before" || low[1] == "to" || low[1] == "for") {
		sc, ags, rem := consumeOptionalFastPathSubject(fields[2:])
		return fastPathLeadIn{effect: "require_approval", subjScope: sc, agents: ags, rest: stripLeadingConnector(rem)}, true
	}
	joined := strings.Join(low, " ")
	for _, pref := range []string{
		"i want no agent to ", "i want no agents to ", "i want no bot to ", "i want no bots to ",
		"i do not want any agent to ", "i don't want any agent to ", "i dont want any agent to ",
		"i do not want agents to ", "i don't want agents to ", "i dont want agents to ",
		"no agent may ", "no agent can ", "no agent should ", "no agent to ",
		"no agents may ", "no agents can ", "no agents should ", "no bot may ", "no bot can ", "no bot to ",
	} {
		if strings.HasPrefix(joined, pref) {
			n := len(strings.Fields(pref))
			return fastPathLeadIn{effect: "deny", subjScope: "all_agents", rest: stripLeadingConnector(fields[n:])}, true
		}
	}
	for _, pref := range []string{
		"do not let ", "don't let ", "dont let ", "do not allow ", "don't allow ", "dont allow ",
		"never let ", "never allow ", "prevent ", "keep ",
	} {
		if strings.HasPrefix(joined, pref) {
			n := len(strings.Fields(pref))
			sc, ags, rem := consumeOptionalFastPathSubject(fields[n:])
			rem = stripLeadingConnector(rem)
			return fastPathLeadIn{effect: "deny", subjScope: sc, agents: ags, rest: rem}, len(rem) > 0
		}
	}
	return fastPathLeadIn{}, false
}

func consumeOptionalFastPathSubject(fields []string) (subjScope string, agents, rest []string) {
	if len(fields) == 0 {
		return "all_agents", nil, fields
	}
	f0 := strings.ToLower(strings.Trim(fields[0], ",.;:"))
	if knownFastPathAgents[f0] && len(fields) >= 2 {
		return "agent", []string{NormalizeAgentName(f0)}, fields[1:]
	}
	if (f0 == "any" || f0 == "all") && len(fields) >= 3 {
		f1 := strings.ToLower(strings.Trim(fields[1], ",.;:"))
		if f1 == "agent" || f1 == "agents" || f1 == "bot" || f1 == "bots" {
			return "all_agents", nil, fields[2:]
		}
	}
	if (f0 == "agents" || f0 == "bots" || f0 == "agent" || f0 == "bot") && len(fields) >= 2 {
		return "all_agents", nil, fields[1:]
	}
	if (f0 == "untrusted" || f0 == "web") && len(fields) >= 2 {
		r := fields[1:]
		if len(r) >= 2 {
			r0 := strings.ToLower(r[0])
			if r0 == "channels" || r0 == "bots" || r0 == "agents" {
				r = r[1:]
			}
		}
		return "untrusted_channels", nil, r
	}
	return "all_agents", nil, fields
}

func stripLeadingConnector(fields []string) []string {
	for len(fields) > 1 {
		w := strings.ToLower(strings.Trim(fields[0], ",.;:"))
		if w == "to" || w == "from" {
			fields = fields[1:]
			continue
		}
		break
	}
	return fields
}

func stripFastPathTrailingSpace(rest []string) ([]string, string) {
	if len(rest) < 3 {
		return rest, ""
	}
	n := len(rest)
	inIdx := -1
	if strings.EqualFold(rest[n-2], "in") {
		inIdx = n - 2
	} else if n >= 4 && strings.EqualFold(rest[n-3], "in") && strings.EqualFold(rest[n-2], "the") {
		return rest, ""
	}
	if inIdx <= 0 {
		return rest, ""
	}
	lastLow := strings.ToLower(strings.Trim(rest[n-1], "/\\.,;:"))
	prevLow := strings.ToLower(strings.Trim(rest[inIdx-1], ",.;:"))
	if nonSpaceFolderWords[lastLow] || strings.ContainsAny(rest[n-1], "/\\.~*") {
		return rest, ""
	}
	if prevLow == "files" || prevLow == "file" || prevLow == "folders" || prevLow == "folder" || prevLow == "everything" || prevLow == "anything" {
		return rest, ""
	}
	cand := slugifyAlphaNumLower(rest[n-1])
	if cand == "" || cand == "all" || cand == "global" {
		return rest, ""
	}
	return rest[:inIdx], cand
}

func parseFastPathActionAndTargets(rest []string) (actScope string, classes []string, targets []UniversalTargetMatch, ok bool) {
	if len(rest) == 0 {
		return "", nil, nil, false
	}
	firstLow := strings.ToLower(strings.Trim(rest[0], ",.;:"))
	if mapped, hasVerb := fastPathActionVerbs[firstLow]; hasVerb && len(rest) >= 2 {
		classes = append([]string(nil), mapped...)
		rest = stripFileNounBridge(rest[1:])
	}
	if len(rest) >= 2 && strings.EqualFold(rest[0], "the") {
		rest = rest[1:]
	}
	if len(rest) >= 2 && strings.EqualFold(rest[0], "vault") && (len(classes) == 0 || classes[0] == "door_unlock") {
		classes = []string{"door_unlock"}
		rest = rest[1:]
	}
	rawTarget := stripMangleMetaChars(strings.Join(rest, " "))
	rawTarget = strings.TrimSpace(rawTarget)
	if rawTarget == "" {
		return "", nil, nil, false
	}
	cleanAlias := strings.ToLower(strings.Trim(rawTarget, "/\\ "))
	cleanAlias = strings.TrimPrefix(cleanAlias, "~/")
	cleanAlias = strings.TrimSuffix(cleanAlias, " folder")
	cleanAlias = strings.TrimSuffix(cleanAlias, " directory")
	if preset, isWellKnown := wellKnownFolderTargets[cleanAlias]; isWellKnown {
		if len(classes) == 0 {
			classes = []string{"file_read", "file_write", "file_delete"}
		}
		return "tool_classes", classes, append([]UniversalTargetMatch(nil), preset...), true
	}
	if len(classes) == 0 {
		switch {
		case strings.Contains(rawTarget, ".") && !strings.Contains(rawTarget, " ") && !strings.HasPrefix(rawTarget, ".") && !strings.Contains(rawTarget, "/"):
			classes = []string{"network"}
		case strings.HasPrefix(rawTarget, ".") || strings.Contains(rawTarget, "/") || strings.HasPrefix(rawTarget, "~"):
			classes = []string{"file_read", "file_write", "file_delete"}
		default:
			classes = []string{"shell"}
		}
	}
	if len(classes) == 1 && classes[0] == "door_unlock" {
		match := "contains"
		if rawTarget == "*" {
			match = "wildcard"
		} else if strings.HasSuffix(rawTarget, "/*") {
			match = "prefix"
		}
		return "doors", nil, []UniversalTargetMatch{{Match: match, Pattern: rawTarget}}, true
	}
	match := "contains"
	if rawTarget == "*" {
		match = "wildcard"
	}
	return "tool_classes", classes, []UniversalTargetMatch{{Match: match, Pattern: rawTarget}}, true
}

var fastPathFileBridgeNouns = map[string]bool{
	"files": true, "file": true, "folders": true, "folder": true, "anything": true, "everything": true,
}

var fastPathBridgePrepositions = map[string]bool{
	"in": true, "inside": true, "on": true, "under": true,
}

func stripFileNounBridge(tokens []string) []string {
	if len(tokens) < 3 {
		return tokens
	}
	if !fastPathFileBridgeNouns[strings.ToLower(strings.Trim(tokens[0], ",.;:"))] {
		return tokens
	}
	if !fastPathBridgePrepositions[strings.ToLower(tokens[1])] {
		return tokens
	}
	rem := tokens[2:]
	if len(rem) >= 2 && strings.EqualFold(rem[0], "the") {
		return rem[1:]
	}
	return rem
}
