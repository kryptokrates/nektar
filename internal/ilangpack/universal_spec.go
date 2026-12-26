package ilangpack

import (
	"slices"
	"strconv"
	"strings"
)

// UniversalRuleVersion is the schema version identifier for UniversalRuleSpec.
const UniversalRuleVersion = "v2"

// Allowed enum sets shared by the JSON Schema generator, Go validator, compiler, and UI pill builder.
var (
	UniversalEffects        = []string{"deny", "allow", "require_approval"}
	UniversalZones          = []string{"context", "public"}
	UniversalSubjectScopes  = []string{"all_agents", "agent", "untrusted_channels"}
	UniversalActionScopes   = []string{"all_agent_tools", "tool_classes", "memory_ops", "doors", "spend"}
	UniversalToolClasses    = []string{"shell", "file_read", "file_write", "file_delete", "network", "mcp"}
	UniversalMemoryOps      = []string{"memory_read", "memory_write", "memory_export", "memory_unseal", "memory_forget"}
	UniversalAllClasses     = []string{"shell", "file_read", "file_write", "file_delete", "network", "mcp", "memory_read", "memory_write", "memory_export", "memory_unseal", "memory_forget", "door_unlock"}
	UniversalMatchModes     = []string{"wildcard", "contains", "prefix", "exact"}
	UniversalConditionKinds  = []string{"agent_age", "time_window", "consensus_window", "fragment_attr", "runtime_state", "sub_rule"}
	UniversalCompareOps      = []string{"ge", "gt", "le", "lt", "eq", "neq"}
	UniversalTimeZones       = []string{"local", "utc"}
	UniversalFragmentFields  = []string{"space", "zone", "domain", "source", "tainted", "tag", "created_age_sec"}
	UniversalRuntimeStates   = []string{"untrusted_channel", "quorum_signed", "no_funds", "unattended", "git_branch", "prior_call"}
	UniversalConditionFields = slices.Concat([]string{""}, UniversalTimeZones, UniversalFragmentFields, UniversalRuntimeStates)
	UniversalCurrencies      = []string{"sats", "usd", "eur", "chf", "gbp"}
)

// UniversalRuleSpec is the fixed-depth (DNF, non-recursive) discriminator-first canonical rule schema
// ("Zod for Go"). Connected AI sessions (MCP rules draft_rule or connected CLIs)
// emit one fixed-depth DNF object (OR of AND conditionGroups, no recursive $defs).
// ConditionGroups are OR-combined; conditions inside each group's All slice are AND-combined
// (with optional per-condition Negated flag) — expressing arbitrary boolean logic in flat DNF.
type UniversalRuleSpec struct {
	Effect          string                    `json:"effect"`
	IsRule          bool                      `json:"isRule"`
	Zone            string                    `json:"zone"`
	Space           string                    `json:"space"`
	Title           string                    `json:"title"`
	SubjectScope    string                    `json:"subjectScope"`
	Agents          []string                  `json:"agents"`
	ActionScope     string                    `json:"actionScope"`
	Classes         []string                  `json:"classes"`
	Targets         []UniversalTargetMatch    `json:"targets"`
	LimitAmount     int64                     `json:"limitAmount"`
	Currency        string                    `json:"currency"`
	ConditionGroups []UniversalConditionGroup `json:"conditionGroups"`
}

// UniversalConditionGroup represents one AND-conjunction inside a DNF OR-of-ANDs condition list.
type UniversalConditionGroup struct {
	All []UniversalCondition `json:"all"`
}

// UniversalTargetMatch binds one target filter with Match first for GBNF clarity.
type UniversalTargetMatch struct {
	Match      string   `json:"match"`
	Pattern    string   `json:"pattern"`
	Exclusions []string `json:"exclusions"`
}

// UniversalCondition encodes one flat typed condition atom (Kind first, optional Negated).
// For reusable deep rules, set Kind="sub_rule" and Value to the referenced rule slug.
type UniversalCondition struct {
	Kind    string `json:"kind"`
	Negated bool   `json:"negated"`
	Op      string `json:"op"`
	Field   string `json:"field"`
	Value   string `json:"value"`
	Seconds int64  `json:"seconds"`
}

// SourceFragmentRef binds a compiled rule back to an immutable Memory Fragment (space#seq, HDP).
type SourceFragmentRef struct {
	Space string `json:"space"`
	Seq   int64  `json:"seq"`
	HDP   string `json:"hdp"`
}

// CompileSpecOptions configures deterministic Mangle compilation from UniversalRuleSpec.
type CompileSpecOptions struct {
	RuleID         string
	DefaultSpace   string
	Lang           string
	Backend        string
	Prose          string
	SourceFragment *SourceFragmentRef
}

// UniversalRuleTier returns the numeric zone floor: 0 for explicit Public base bans, 25 for default Context rules.
func UniversalRuleTier(zone string) int {
	if strings.EqualFold(strings.TrimSpace(zone), "public") {
		return 0
	}
	return 25
}

// UniversalRuleZoneName normalizes zone strings to one-word canonical names ("context" | "public").
func UniversalRuleZoneName(zone string) string {
	if strings.EqualFold(strings.TrimSpace(zone), "public") {
		return "public"
	}
	return "context"
}

// SubRuleCandidate describes an existing active rule reusable inside composed policies.
type SubRuleCandidate struct {
	ID      string `json:"id"`
	Title   string `json:"title"`
	Slug    string `json:"slug"`
	Target  string `json:"target,omitempty"`
	Summary string `json:"summary,omitempty"`
}

// TypeaheadConditionHop represents a serialized condition hop for rule explorer bundles.
type TypeaheadConditionHop struct {
	Step         int                     `json:"step"`
	Connector    string                  `json:"connector,omitempty"`
	Verb         string                  `json:"verb"`
	Target       string                  `json:"target"`
	AttrKey      string                  `json:"attrKey"`
	AttrVal      string                  `json:"attrVal"`
	RawSpan      string                  `json:"rawSpan,omitempty"`
	SubRuleID    string                  `json:"subRuleId,omitempty"`
	SubRuleTitle string                  `json:"subRuleTitle,omitempty"`
	Branches     []TypeaheadConditionHop `json:"branches,omitempty"`
	Enabled      bool                    `json:"enabled"`
}

// TypeaheadSuggestionChip holds an interactive completion chip for the rule composer UI.
type TypeaheadSuggestionChip struct {
	Kind   string `json:"kind"`
	Label  string `json:"label"`
	Insert string `json:"insert"`
}

// TypeaheadRequest describes one live rule-authoring request (plain English or structured spec).
type TypeaheadRequest struct {
	Input           string                `json:"input"`
	Space           string                `json:"space,omitempty"`
	LockedTemplate  string                `json:"lockedTemplate,omitempty"`
	AvailableAgents []string              `json:"availableAgents,omitempty"`
	AvailableRules  []SubRuleCandidate    `json:"availableRules,omitempty"`
	Lang            string                `json:"lang,omitempty"`
	Overrides       *TypeaheadOverrides   `json:"overrides,omitempty"`
	Spec            *UniversalRuleSpec    `json:"spec,omitempty"`
	InvokeAgent     string                `json:"invokeAgent,omitempty"`
	Threshold       float64               `json:"threshold,omitempty"`
}

// TypeaheadOverrides lets the UI edit the active compiled source or spec fields without retyping.
type TypeaheadOverrides struct {
	Zone        string             `json:"zone,omitempty"`
	Space       string             `json:"space,omitempty"`
	Spec        *UniversalRuleSpec `json:"spec,omitempty"`
	ILangSource string             `json:"ilangSource,omitempty"`
}

// TypeaheadTargetSlot represents one bound target capability rendered in a rule preview card.
type TypeaheadTargetSlot struct {
	Kind         string   `json:"kind"`
	Label        string   `json:"label"`
	Target       string   `json:"target"`
	Exclusions   []string `json:"exclusions,omitempty"`
	Optional     bool     `json:"optional,omitempty"`
	Enabled      bool     `json:"enabled"`
	SubRuleID    string   `json:"subRuleId,omitempty"`
	SubRuleTitle string   `json:"subRuleTitle,omitempty"`
	AntiBypass   []string `json:"antiBypass,omitempty"`
}

// TypeaheadDryRunCheck records a deterministic self-test preview before Save.
type TypeaheadDryRunCheck struct {
	Label   string `json:"label"`
	Action  string `json:"action"`
	Verdict string `json:"verdict"` // "BLOCKED" | "ALLOWED" | "UNPROVABLE"
	Reason  string `json:"reason,omitempty"`
}

// TypeaheadTraceStep is one auditable step in the deterministic authoring pipeline.
type TypeaheadTraceStep struct {
	ID         string  `json:"id"`
	Kind       string  `json:"kind"`
	Question   string  `json:"question"`
	Answer     string  `json:"answer"`
	Score      float64 `json:"score"`
	SourceSpan string  `json:"sourceSpan,omitempty"`
	ElapsedMS  float64 `json:"elapsedMs"`
}

// TypeaheadHighlightSpan marks a rune offset range [Start, End) in raw Input.
type TypeaheadHighlightSpan struct {
	Start int    `json:"start"`
	End   int    `json:"end"`
	Role  string `json:"role"`
	Text  string `json:"text"`
}

// stripMangleMetaChars removes quotes, backslashes, and newlines before interpolating into Mangle strings.
func stripMangleMetaChars(s string) string {
	r := strings.NewReplacer(`"`, "", `\`, "", "\n", " ", "\r", " ", "\x00", "")
	return strings.TrimSpace(r.Replace(s))
}

func slugifyAlphaNumLower(s string) string {
	var b strings.Builder
	lastDash := false
	for _, r := range strings.ToLower(strings.TrimSpace(s)) {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') {
			b.WriteRune(r)
			lastDash = false
		} else if !lastDash && b.Len() > 0 && (r == '-' || r == '_' || r == ' ' || r == '/') {
			b.WriteByte('-')
			lastDash = true
		}
	}
	return strings.Trim(b.String(), "-")
}

func nonEmptyOr(v, fallback string) string {
	if s := strings.TrimSpace(v); s != "" {
		return s
	}
	return fallback
}

func firstNonEmptyStr(vals ...string) string {
	for _, v := range vals {
		if s := strings.TrimSpace(v); s != "" {
			return s
		}
	}
	return ""
}

func parseChainHopComments(src string) ([]TypeaheadConditionHop, []string) {
	var hops []TypeaheadConditionHop
	var usedIDs []string
	seenID := make(map[string]bool)
	for line := range strings.SplitSeq(src, "\n") {
		trim := strings.TrimSpace(line)
		switch {
		case strings.HasPrefix(trim, "# @chain_hop:"):
			parts := strings.Split(strings.TrimPrefix(trim, "# @chain_hop:"), "|")
			switch {
			case len(parts) >= 5:
				// Canonical format: step|connector|verb|target|attrKey[|attrVal]
				step := len(hops) + 1
				if n, err := strconv.Atoi(strings.TrimSpace(parts[0])); err == nil && n > 0 {
					step = n
				}
				conn := strings.TrimSpace(parts[1])
				verb := strings.TrimSpace(parts[2])
				target := strings.TrimSpace(parts[3])
				attrKey := strings.TrimSpace(parts[4])
				attrVal := ""
				if len(parts) >= 6 {
					attrVal = strings.TrimSpace(parts[5])
				}
				hops = append(hops, TypeaheadConditionHop{
					Step: step, Connector: conn, Verb: verb, Target: target,
					AttrKey: attrKey, AttrVal: attrVal, Enabled: true,
				})
			case len(parts) >= 4:
				// Compact format: step|verb|target|attrKey=attrVal
				step := len(hops) + 1
				if n, err := strconv.Atoi(strings.TrimSpace(parts[0])); err == nil && n > 0 {
					step = n
				}
				verb := strings.TrimSpace(parts[1])
				target := strings.TrimSpace(parts[2])
				k, v, _ := strings.Cut(strings.TrimSpace(parts[3]), "=")
				hops = append(hops, TypeaheadConditionHop{
					Step: step, Verb: verb, Target: target,
					AttrKey: strings.TrimSpace(k), AttrVal: strings.TrimSpace(v), Enabled: true,
				})
			}
		case strings.HasPrefix(trim, "# @chain_branch:"):
			parts := strings.Split(strings.TrimPrefix(trim, "# @chain_branch:"), "|")
			if len(parts) < 3 {
				continue
			}
			step, _ := strconv.Atoi(strings.TrimSpace(parts[0]))
			if len(hops) == 0 {
				continue
			}
			targetIdx := len(hops) - 1
			if step > 0 {
				for idx := range hops {
					if hops[idx].Step == step {
						targetIdx = idx
						break
					}
				}
			}
			attrKey, attrVal := "", ""
			if len(parts) >= 4 {
				if strings.Contains(parts[3], "=") {
					k, v, _ := strings.Cut(strings.TrimSpace(parts[3]), "=")
					attrKey, attrVal = strings.TrimSpace(k), strings.TrimSpace(v)
				} else {
					attrKey = strings.TrimSpace(parts[3])
					if len(parts) >= 5 {
						attrVal = strings.TrimSpace(parts[4])
					}
				}
			}
			hops[targetIdx].Branches = append(hops[targetIdx].Branches, TypeaheadConditionHop{
				Step: hops[targetIdx].Step, Verb: strings.TrimSpace(parts[1]), Target: strings.TrimSpace(parts[2]),
				AttrKey: attrKey, AttrVal: attrVal, Enabled: true,
			})
		case strings.HasPrefix(trim, "# @uses_rule:"):
			id := strings.TrimSpace(strings.TrimPrefix(trim, "# @uses_rule:"))
			if id != "" && !seenID[id] {
				seenID[id] = true
				usedIDs = append(usedIDs, id)
			}
		}
	}
	return hops, usedIDs
}
