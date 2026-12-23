package cli

import (
	"encoding/json"
	"fmt"
	"strings"
)

// UpSummary holds structured data for rendering `nektar up` in quiet or verbose mode.
type UpSummary struct {
	Version          string
	Network          string
	PID              int
	ElapsedMs        int64
	RulesURL         string
	BrainURL         string
	BrainRunning     bool
	DataDir          string
	LogPath          string
	Offline          bool
	ArmedClients     []string
	ServicePath      string
	ServiceErr       string
	WalletAddr       string
	WalletMode       string
	BalanceSats      uint64
	DesktopAvailable bool
	DesktopWireURL   string
	DesktopNetwork   string
}

// FormatUpSummary implements the Steve-Jobs output diet:
// 2 calm plain-English lines by default (zero BSV addresses, zero funding prompts,
// zero PIDs/ports/Mangle examples), expanding technical diagnostics only under --verbose.
func FormatUpSummary(v UpSummary, verbose bool) string {
	cleanVer := strings.TrimPrefix(strings.TrimSpace(v.Version), "v")
	if cleanVer == "" {
		cleanVer = "dev"
	}

	var components []string
	if v.BrainRunning {
		components = append(components, "Brain")
	}
	components = append(components, "Rules")
	if len(v.ArmedClients) > 0 {
		components = append(components, fmt.Sprintf("%d agents protected", len(v.ArmedClients)))
	}
	if v.Offline {
		components = append(components, "offline")
	}

	var b strings.Builder
	fmt.Fprintf(&b, "● nektar v%s running (%s)\n", cleanVer, strings.Join(components, " · "))
	if len(v.ArmedClients) == 0 {
		b.WriteString("  Open cockpit: nektar  ·  Connect agents: nektar setup  ·  Stop: nektar down\n")
	} else {
		b.WriteString("  Open cockpit: nektar  ·  Stop: nektar down  ·  Details: nektar status --verbose\n")
	}
	if !verbose {
		if v.ServicePath != "" {
			fmt.Fprintf(&b, "  Autostart   : enabled (%s)\n", v.ServicePath)
		} else if v.ServiceErr != "" {
			fmt.Fprintf(&b, "  Autostart   : warning (%s)\n", v.ServiceErr)
		}
		return b.String()
	}

	fmt.Fprintf(&b, "\n  Network   : %s (pid %d · ready in %dms)\n", v.Network, v.PID, v.ElapsedMs)
	fmt.Fprintf(&b, "  Rules API : %s (MCP: %s/mcp)\n", v.RulesURL, strings.TrimRight(v.RulesURL, "/"))
	if v.BrainRunning && v.BrainURL != "" {
		fmt.Fprintf(&b, "  Brain API : %s\n", v.BrainURL)
	}
	if v.LogPath != "" {
		fmt.Fprintf(&b, "  Logs      : %s\n", v.LogPath)
	}
	if v.WalletAddr != "" && v.BalanceSats > 0 {
		fmt.Fprintf(&b, "  Wallet    : %s (%d sats · %s)\n", v.WalletAddr, v.BalanceSats, v.WalletMode)
	}
	if v.DesktopAvailable && v.DesktopWireURL != "" {
		fmt.Fprintf(&b, "  Desktop   : BSV Desktop on %s (%s)\n", v.DesktopWireURL, v.DesktopNetwork)
	}
	if v.ServicePath != "" {
		fmt.Fprintf(&b, "  Autostart : %s\n", v.ServicePath)
	} else if v.ServiceErr != "" {
		fmt.Fprintf(&b, "  Autostart : warning (%s)\n", v.ServiceErr)
	}
	return b.String()
}

// StatusSummary holds structured status data for `nektar status`.
type StatusSummary struct {
	Running      bool
	Network      string
	Mode         string
	RulesURL     string
	PID          int
	BrainDetail  string
	ArmedClients []string
	IdentityPub  string
	LawBooks     string
	PolicyHash   string
	WalletAddr   string
	BalanceSats  string
	UTXOs        string
	SpendGuard   string
}

// FormatStatusSummary renders 3–4 calm plain-English status lines by default,
// revealing identity keys, policy roots, ports, and wallet telemetry under --verbose.
func FormatStatusSummary(v StatusSummary, verbose bool) string {
	mode := strings.TrimSpace(v.Mode)
	if mode == "" {
		mode = "Guardrail"
	}
	var b strings.Builder
	if v.Running {
		fmt.Fprintf(&b, "● nektar running (%s · %s)\n", v.Network, mode)
	} else {
		fmt.Fprintf(&b, "○ nektar stopped (%s)\n", v.Network)
	}
	if strings.TrimSpace(v.BrainDetail) != "" {
		fmt.Fprintf(&b, "  Brain   : %s\n", strings.TrimSpace(v.BrainDetail))
	} else if v.Running {
		b.WriteString("  Brain   : idle\n")
	}
	if len(v.ArmedClients) > 0 {
		fmt.Fprintf(&b, "  Rules   : ARMED (%s)\n", strings.Join(v.ArmedClients, ", "))
	} else if v.Running {
		b.WriteString("  Rules   : running (run `nektar setup` to protect your AI agents)\n")
	}
	if !verbose {
		if v.Running {
			b.WriteString("  Cockpit : nektar  ·  Details: nektar status --verbose\n")
		} else {
			b.WriteString("  Start   : nektar  (or `nektar up`)\n")
		}
		return b.String()
	}

	b.WriteString("\n")
	if v.Running && v.RulesURL != "" {
		fmt.Fprintf(&b, "  Endpoint  : %s (pid %d)\n", v.RulesURL, v.PID)
	}
	if v.IdentityPub != "" {
		fmt.Fprintf(&b, "  Identity  : %s\n", v.IdentityPub)
	}
	if v.LawBooks != "" {
		fmt.Fprintf(&b, "  Law Books : %s\n", v.LawBooks)
	}
	if v.PolicyHash != "" {
		fmt.Fprintf(&b, "  Policy    : %s\n", v.PolicyHash)
	}
	if v.WalletAddr != "" {
		fmt.Fprintf(&b, "  Wallet    : %s (%s sats · %s UTXOs)\n", v.WalletAddr, v.BalanceSats, v.UTXOs)
	}
	if v.SpendGuard != "" {
		fmt.Fprintf(&b, "  SpendCap  : %s\n", v.SpendGuard)
	}
	return b.String()
}

// AgentSummary holds one row for `nektar agents`.
type AgentSummary struct {
	Label      string
	Docked     bool
	RulesArmed bool
}

// FormatAgentsSummary renders a crisp plain-English summary for `nektar agents`.
func FormatAgentsSummary(agents []AgentSummary, armedRules []string) string {
	if len(agents) == 0 {
		if len(armedRules) > 0 {
			return fmt.Sprintf("● Rules ARMED (%s)\n  Open cockpit: nektar\n", strings.Join(armedRules, ", "))
		}
		return "○ No AI agents connected yet — run `nektar setup` to connect Claude Code, Cursor, Codex, Gemini, Hermes & OpenClaw.\n"
	}
	var b strings.Builder
	for _, a := range agents {
		brainSt, ruleSt := "available", "unarmed"
		if a.Docked {
			brainSt = "connected"
		}
		if a.RulesArmed {
			ruleSt = "ARMED"
		}
		fmt.Fprintf(&b, "  %-18s  Brain: %-10s  Rules: %s\n", a.Label, brainSt, ruleSt)
	}
	return b.String()
}

// RuleTestSummary holds the structured outcome of `nektar protect --test "<cmd>" --json`.
type RuleTestSummary struct {
	Verdict   string
	Reason    string
	Receipt   string
	ElapsedMs int64
}

// ParseRuleTestJSON parses the structured JSON emitted by `nektar protect --test "<cmd>" --json`.
func ParseRuleTestJSON(out []byte) (RuleTestSummary, bool) {
	var raw struct {
		Allowed   bool   `json:"allowed"`
		Verdict   string `json:"verdict"`
		ElapsedMs int64  `json:"elapsedMs"`
		Receipt   string `json:"receipt"`
		Message   string `json:"message"`
	}
	if json.Unmarshal(out, &raw) != nil {
		return RuleTestSummary{}, false
	}
	verdict := strings.ToUpper(strings.TrimSpace(raw.Verdict))
	if !raw.Allowed && (verdict == "" || verdict == "DENIED") {
		verdict = "BLOCKED"
	} else if raw.Allowed && verdict == "" {
		verdict = "ALLOWED"
	}
	reason := strings.TrimSpace(raw.Message)
	if reason == "" {
		if raw.Allowed {
			reason = "Allowed by active Rules"
		} else {
			reason = "Blocked outside the AI before execution"
		}
	}
	return RuleTestSummary{
		Verdict:   verdict,
		Reason:    reason,
		Receipt:   raw.Receipt,
		ElapsedMs: raw.ElapsedMs,
	}, true
}
