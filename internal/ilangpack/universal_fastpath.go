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

var fastPathActionVerbs = map[string]string{
	"run": "shell", "exec": "shell", "execute": "shell",
	"read": "file_read", "open": "file_read", "view": "file_read",
	"write": "file_write", "edit": "file_write", "modify": "file_write",
	"delete": "file_delete", "remove": "file_delete", "erase": "file_delete",
	"visit": "network", "browse": "network", "fetch": "network", "connect": "network",
	"unlock": "door_unlock", "decrypt": "door_unlock",
}

var knownFastPathAgents = map[string]bool{
	"claude": true, "claude-code": true, "codex": true, "codex-cli": true,
	"hermes": true, "hermes-agent": true, "cursor": true, "cursor-agent": true,
	"gemini": true, "gemini-cli": true, "openclaw": true, "antigravity": true,
	"devin": true, "aider": true, "windsurf": true, "copilot": true,
	"goose": true, "cron-worker": true, "chat-agent": true,
}

// TryFastPathRuleSpec parses ONLY unambiguous, simple single-clause commands locally in <1 ms
// (e.g., "block rm -rf", "forbid read .env", "block reading .env in archive", "ban visit webhook.site", "block all tool calls").
// Any conditional/temporal/complex English abstains cleanly so authornlp (JSON-Schema extraction)
// or the guided When/And/Then UI pill builder handles it without guesswork.
func TryFastPathRuleSpec(raw, defaultSpace string) (UniversalRuleSpec, bool) {
	s := strings.TrimSpace(raw)
	if s == "" || strings.HasSuffix(s, "?") {
		return UniversalRuleSpec{}, false
	}
	if tw, ok := tryFastPathTimeWindowSpec(s); ok {
		_ = defaultSpace
		return tw, true
	}
	low := strings.ToLower(s)
	// Never guess on conditional, temporal, approval, or multi-clause sentences.
	for _, cue := range []string{" if ", " when ", " unless ", " without ", " after ", " before ", " ago", " minute", " hour", " tag", " medical", " billing", " fragment", " except ", " and ", " or ", " because "} {
		if strings.Contains(" "+low+" ", cue) {
			return UniversalRuleSpec{}, false
		}
	}
	fields := strings.Fields(s)
	if len(fields) < 2 {
		return UniversalRuleSpec{}, false
	}
	if !fastPathBlockVerbs[strings.ToLower(fields[0])] {
		return UniversalRuleSpec{}, false
	}
	rest := fields[1:]
	// Optional trailing "in <space>" scope suffix (e.g. "block reading .env in archive").
	space := ""
	if len(rest) >= 3 && strings.EqualFold(rest[len(rest)-2], "in") {
		cand := slugifyAlphaNumLower(rest[len(rest)-1])
		if cand != "" && cand != "all" && cand != "global" {
			space = cand
			rest = rest[:len(rest)-2]
		}
	}
	// Optional known agent harness right after the verb (e.g. "block hermes run rm -rf").
	var agents []string
	subjScope := "all_agents"
	if knownFastPathAgents[strings.ToLower(rest[0])] && len(rest) >= 2 {
		subjScope = "agent"
		agents = []string{NormalizeAgentName(rest[0])}
		rest = rest[1:]
	}
	joinedLow := strings.ToLower(strings.Join(rest, " "))
	if joinedLow == "all tool calls" || joinedLow == "all tools calls" || joinedLow == "all tools" || joinedLow == "every tool call" {
		return UniversalRuleSpec{
			Effect: "deny", IsRule: true, Zone: "context", Space: space,
			SubjectScope: subjScope, Agents: agents,
			ActionScope: "all_agent_tools",
		}, true
	}

	toolClass := ""
	firstLow := strings.ToLower(rest[0])
	switch firstLow {
	case "reading":
		firstLow = "read"
	case "writing", "editing":
		firstLow = "write"
	case "deleting", "removing":
		firstLow = "delete"
	case "running", "executing":
		firstLow = "run"
	case "visiting", "browsing":
		firstLow = "visit"
	}
	if cls, ok := fastPathActionVerbs[firstLow]; ok && len(rest) >= 2 {
		toolClass = cls
		rest = rest[1:]
	}
	target := stripMangleMetaChars(strings.Join(rest, " "))
	if target == "" {
		return UniversalRuleSpec{}, false
	}
	if toolClass == "" {
		switch {
		case strings.Contains(target, ".") && !strings.Contains(target, " ") && !strings.HasPrefix(target, "."):
			toolClass = "network"
		case strings.HasPrefix(target, ".") || strings.Contains(target, "/"):
			toolClass = "file_read"
		default:
			toolClass = "shell"
		}
	}
	actScope := "tool_classes"
	if toolClass == "door_unlock" {
		actScope = "doors"
	}
	_ = defaultSpace
	return UniversalRuleSpec{
		Effect: "deny", IsRule: true, Zone: "context", Space: space,
		SubjectScope: subjScope, Agents: agents,
		ActionScope: actScope, Classes: []string{toolClass},
		Targets: []UniversalTargetMatch{{Match: "contains", Pattern: target}},
	}, true
}
