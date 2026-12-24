package cli

import (
	"fmt"
	"regexp"
	"sort"
	"strings"
)

const MaxGateDecisionHistory = 200

// GateTriggerCounter tracks aggregate allow/deny counts by rule category.
type GateTriggerCounter struct {
	Category   string `json:"category"`
	Allowed    int64  `json:"allowed"`
	Blocked    int64  `json:"blocked"`
	LastAtUnix int64  `json:"lastAtUnix"`
}

// GateAgentCounter tracks aggregate allow/deny counts per AI agent harness.
type GateAgentCounter struct {
	Agent      string `json:"agent"`
	Allowed    int64  `json:"allowed"`
	Blocked    int64  `json:"blocked"`
	LastAtUnix int64  `json:"lastAtUnix"`
}

// GateDecisionEntry records one secret-free Rules engine decision: who (agent),
// what (decision/category), and why (safe template with zero raw commands, paths, or secrets).
type GateDecisionEntry struct {
	AtUnix    int64  `json:"atUnix"`
	Agent     string `json:"agent"`
	Decision  string `json:"decision"`            // ALLOWED | BLOCKED
	Category  string `json:"category"`            // lawbook_denied, self_protection_fence, ...
	RuleSpace string `json:"ruleSpace,omitempty"` // Rules Space slug if matched
	ToolClass string `json:"toolClass,omitempty"` // allowlisted tool class if matched
	Why       string `json:"why"`                 // safe plain-English reason (zero raw args/paths)
	Receipt   string `json:"receipt,omitempty"`   // literal nektarr1.* token if returned
}

// GateTriggerFile persists aggregate category counts, per-agent counts, and recent secret-free decisions.
type GateTriggerFile struct {
	UpdatedUnix int64                         `json:"updatedUnix"`
	Counters    map[string]GateTriggerCounter `json:"counters"`
	ByAgent     map[string]GateAgentCounter   `json:"byAgent,omitempty"`
	Recent      []GateDecisionEntry           `json:"recent,omitempty"`
}

var (
	gateSpaceQuotedRe = regexp.MustCompile(`(?i)(?:law book|rules) "([a-z0-9][a-z0-9_-]{0,39})"`)
	gateSpaceParenRe  = regexp.MustCompile(`\(([a-z0-9][a-z0-9_-]{0,39})\)\s*$`)
	gateSpaceOnRe     = regexp.MustCompile(`\bon ([a-z0-9][a-z0-9_-]{0,39})\)`)
	gateToolClassRe   = regexp.MustCompile(`\bfor (shell|file_read|file_write|file_delete|file_edit|network|browser|mcp|git|bash|terminal)\(`)
	gateToolProvenRe  = regexp.MustCompile(`(?i)PROVEN \((shell|file_read|file_write|file_delete|file_edit|network|browser|mcp|git|bash|terminal) on `)
)

// NormalizeGateAgentLabel maps raw harness IDs into consistent user-facing agent names.
func NormalizeGateAgentLabel(harness string) string {
	switch strings.ToLower(strings.TrimSpace(harness)) {
	case "claude", "claude-code", "claudecode":
		return "Claude Code"
	case "cursor":
		return "Cursor"
	case "codex", "codex-cli":
		return "Codex CLI"
	case "gemini", "gemini-cli":
		return "Gemini CLI"
	case "antigravity", "agy":
		return "Antigravity"
	case "hermes", "hermes-agent":
		return "Hermes"
	case "openclaw", "openbot":
		return "OpenClaw"
	default:
		return "Agent"
	}
}

// ClassifyGateTriggerCategory maps a gate verdict reason string into a fixed rule category.
func ClassifyGateTriggerCategory(allow bool, reason string) string {
	low := strings.ToLower(strings.TrimSpace(reason))
	switch {
	case strings.Contains(low, "self-protection"):
		return "self_protection_fence"
	case strings.Contains(low, "freeze"):
		return "path_freeze"
	case strings.Contains(low, "tdd"):
		return "tdd_gate"
	case strings.Contains(low, "require-verify"):
		return "require_verify_gate"
	case strings.Contains(low, "denied by rules") || strings.Contains(low, "denied by law book") || strings.Contains(low, "forbid"):
		return "lawbook_denied"
	case strings.Contains(low, "unprovable"):
		if allow {
			return "unprovable_allowed_guardrail"
		}
		return "unprovable_blocked_strict"
	case strings.Contains(low, "malformed") || strings.Contains(low, "empty pretooluse"):
		return "malformed_input"
	case strings.Contains(low, "credential") || strings.Contains(low, "unreachable") || strings.Contains(low, "no judge server"):
		return "judge_unavailable"
	case allow:
		return "lawbook_proven"
	default:
		return "other_blocked"
	}
}

// BuildGateDecisionEntry constructs a strictly secret-free decision entry:
// raw command text, paths, and tokens are never copied into Why.
func BuildGateDecisionEntry(nowUnix int64, harness string, allow bool, category, rawReason, receiptTok string) GateDecisionEntry {
	decision := "BLOCKED"
	if allow {
		decision = "ALLOWED"
	}
	space := extractGateSpace(rawReason)
	tool := extractGateToolClass(rawReason)
	rcpt := ""
	if clean := strings.TrimSpace(receiptTok); strings.HasPrefix(clean, "nektarr1.") {
		rcpt = clean
	}
	return GateDecisionEntry{
		AtUnix:    nowUnix,
		Agent:     NormalizeGateAgentLabel(harness),
		Decision:  decision,
		Category:  category,
		RuleSpace: space,
		ToolClass: tool,
		Why:       buildSafeGateWhy(category, allow, space, tool),
		Receipt:   rcpt,
	}
}

func extractGateSpace(rawReason string) string {
	for _, re := range []*regexp.Regexp{gateSpaceQuotedRe, gateSpaceOnRe, gateSpaceParenRe} {
		if m := re.FindStringSubmatch(rawReason); len(m) == 2 {
			return strings.ToLower(m[1])
		}
	}
	return ""
}

func extractGateToolClass(rawReason string) string {
	for _, re := range []*regexp.Regexp{gateToolClassRe, gateToolProvenRe} {
		if m := re.FindStringSubmatch(rawReason); len(m) == 2 {
			return strings.ToLower(m[1])
		}
	}
	return ""
}

func buildSafeGateWhy(category string, allow bool, space, tool string) string {
	ctxSuffix := ""
	if space != "" {
		ctxSuffix += " in " + space
	}
	if tool != "" {
		ctxSuffix += " (" + tool + ")"
	}
	switch category {
	case "lawbook_denied":
		return "Blocked by base safety rule" + ctxSuffix
	case "lawbook_proven":
		return "Allowed — proven by Space rules" + ctxSuffix
	case "self_protection_fence":
		return "Blocked — tried to touch Nektar hooks, credentials, or daemon"
	case "path_freeze":
		return "Blocked — edit outside frozen folder"
	case "tdd_gate":
		return "Blocked — write/run a failing test first (Smart TDD)"
	case "require_verify_gate":
		return "Blocked — tests/checks not green yet (Strict mode)"
	case "unprovable_allowed_guardrail":
		return "Allowed — unverified action permitted in Guardrail mode" + ctxSuffix
	case "unprovable_blocked_strict":
		return "Blocked — missing proof/fact in Strict mode" + ctxSuffix
	case "malformed_input":
		return "Blocked — malformed or empty pre-tool hook payload (fail-closed)"
	case "judge_unavailable":
		return "Blocked — Rules engine or credential unavailable (fail-closed)"
	default:
		if allow {
			return "Allowed by pre-tool guardrail" + ctxSuffix
		}
		return "Blocked by pre-tool guardrail" + ctxSuffix
	}
}

// AppendGateDecision mutates data in place with aggregate category/agent counts and a bounded recent log.
func AppendGateDecision(data *GateTriggerFile, nowUnix int64, harness string, allow bool, rawReason, receiptTok string) GateTriggerCounter {
	if data.Counters == nil {
		data.Counters = make(map[string]GateTriggerCounter)
	}
	if data.ByAgent == nil {
		data.ByAgent = make(map[string]GateAgentCounter)
	}
	cat := ClassifyGateTriggerCategory(allow, rawReason)
	entry := BuildGateDecisionEntry(nowUnix, harness, allow, cat, rawReason, receiptTok)

	cur := data.Counters[cat]
	cur.Category = cat
	if allow {
		cur.Allowed++
	} else {
		cur.Blocked++
	}
	cur.LastAtUnix = nowUnix
	data.Counters[cat] = cur

	ag := data.ByAgent[entry.Agent]
	ag.Agent = entry.Agent
	if allow {
		ag.Allowed++
	} else {
		ag.Blocked++
	}
	ag.LastAtUnix = nowUnix
	data.ByAgent[entry.Agent] = ag

	data.Recent = append(data.Recent, entry)
	if len(data.Recent) > MaxGateDecisionHistory {
		data.Recent = data.Recent[len(data.Recent)-MaxGateDecisionHistory:]
	}
	data.UpdatedUnix = nowUnix
	return cur
}

// SortedGateCounters returns category counters sorted by highest blocked count, then total volume.
func SortedGateCounters(m map[string]GateTriggerCounter) []GateTriggerCounter {
	out := make([]GateTriggerCounter, 0, len(m))
	for _, c := range m {
		out = append(out, c)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Blocked != out[j].Blocked {
			return out[i].Blocked > out[j].Blocked
		}
		ti, tj := out[i].Blocked+out[i].Allowed, out[j].Blocked+out[j].Allowed
		if ti != tj {
			return ti > tj
		}
		return out[i].Category < out[j].Category
	})
	return out
}

// SortedGateAgentCounters returns per-agent counters sorted by highest blocked count, then agent name.
func SortedGateAgentCounters(m map[string]GateAgentCounter) []GateAgentCounter {
	out := make([]GateAgentCounter, 0, len(m))
	for _, c := range m {
		out = append(out, c)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Blocked != out[j].Blocked {
			return out[i].Blocked > out[j].Blocked
		}
		if out[i].Allowed != out[j].Allowed {
			return out[i].Allowed > out[j].Allowed
		}
		return out[i].Agent < out[j].Agent
	})
	return out
}

// CountGateBlockedSince returns exact blocked count in the recent ring buffer since sinceUnix
// (isWindowed=true), falling back to cumulative counter totals (isWindowed=false) for legacy files.
func CountGateBlockedSince(data GateTriggerFile, sinceUnix int64) (blocked int64, isWindowed bool) {
	if len(data.Recent) > 0 {
		for _, ev := range data.Recent {
			if ev.Decision == "BLOCKED" && ev.AtUnix >= sinceUnix {
				blocked++
			}
		}
		return blocked, true
	}
	for _, c := range data.Counters {
		blocked += c.Blocked
	}
	return blocked, false
}

// FormatGateTriggerReport renders category counts, per-agent totals, and recent secret-free decisions.
func FormatGateTriggerReport(data GateTriggerFile, maxRecent int) string {
	list := SortedGateCounters(data.Counters)
	if len(list) == 0 && len(data.Recent) == 0 {
		return "No guardrail triggers recorded yet.\n"
	}
	var totalAllow, totalBlock int64
	for _, c := range list {
		totalAllow += c.Allowed
		totalBlock += c.Blocked
	}
	var b strings.Builder
	fmt.Fprintf(&b, "Guardrail trigger summary (%d allowed · %d blocked; no raw commands or secrets logged):\n", totalAllow, totalBlock)
	for _, c := range list {
		fmt.Fprintf(&b, "  %-28s allowed=%-5d blocked=%d\n", c.Category, c.Allowed, c.Blocked)
	}
	if agents := SortedGateAgentCounters(data.ByAgent); len(agents) > 0 {
		b.WriteString("\nBy AI agent:\n")
		for _, a := range agents {
			fmt.Fprintf(&b, "  %-18s allowed=%-5d blocked=%d\n", a.Agent, a.Allowed, a.Blocked)
		}
	}
	if len(data.Recent) > 0 && maxRecent > 0 {
		b.WriteString("\nRecent decisions (who · what · why — newest first):\n")
		shown := 0
		for i := len(data.Recent) - 1; i >= 0 && shown < maxRecent; i-- {
			ev := data.Recent[i]
			fmt.Fprintf(&b, "  %-7s  %-12s  %s\n", ev.Decision, ev.Agent, ev.Why)
			shown++
		}
	}
	return b.String()
}
