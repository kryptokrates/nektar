package cli

import (
	"encoding/json"
	"flag"
	"fmt"
	"path/filepath"
	"regexp"
	"strings"
)

var spendLimitSpecRe = regexp.MustCompile(`^([0-9]+)\s*([a-zA-Z]*)$`)

// ParseSpendLimitSpec parses human spend cap strings like "50eur" or "5000sats".
func ParseSpendLimitSpec(raw string) (amountStr, currency string, err error) {
	m := spendLimitSpecRe.FindStringSubmatch(strings.TrimSpace(raw))
	if len(m) != 3 {
		return "", "", fmt.Errorf("invalid --spend-limit %q (examples: 50eur, 5000sats, 25usd, 100chf)", raw)
	}
	amountStr, currency = m[1], strings.ToLower(strings.TrimSpace(m[2]))
	switch currency {
	case "", "sats", "sat":
		currency = "sats"
	case "eur", "usd", "chf":
	default:
		return "", "", fmt.Errorf("unsupported currency %q in --spend-limit (supported: sats, eur, usd, chf)", currency)
	}
	return amountStr, currency, nil
}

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
	WalletAddr   string
	BalanceSats  uint64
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
		components = append(components, "Memory")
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
		fmt.Fprintf(&b, "  Memory API : %s\n", v.BrainURL)
	}
	if v.LogPath != "" {
		fmt.Fprintf(&b, "  Logs      : %s\n", v.LogPath)
	}
	if v.WalletAddr != "" && v.BalanceSats > 0 {
		fmt.Fprintf(&b, "  Wallet    : %s (%d sats)\n", v.WalletAddr, v.BalanceSats)
	}
	if v.ServicePath != "" {
		fmt.Fprintf(&b, "  Autostart : %s\n", v.ServicePath)
	} else if v.ServiceErr != "" {
		fmt.Fprintf(&b, "  Autostart : warning (%s)\n", v.ServiceErr)
	}
	return b.String()
}

// StatusSummary holds structured status data for `nektar status` (6-line 'Now' glance card).
type StatusSummary struct {
	Running      bool
	Offline      bool
	Network      string
	Mode         string
	Space        string
	AgentPulse   string
	VaultSummary string
	Defense24h   string
	Blocked24h   int64
	BlockedIs24h bool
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

// FormatStatusSummary renders a zero-crypto 6-line 'Now' glance card by default,
// revealing network profile, identity keys, policy roots, ports, and wallet telemetry under --verbose.
func FormatStatusSummary(v StatusSummary, verbose bool) string {
	mode := strings.TrimSpace(v.Mode)
	if mode == "" {
		mode = "Guardrail"
	}
	tags := []string{mode}
	if v.Offline {
		tags = append(tags, "Offline")
	}
	if netTag := nonDefaultNetworkTag(v.Network); netTag != "" {
		tags = append(tags, netTag)
	}
	var b strings.Builder
	if v.Running {
		fmt.Fprintf(&b, "● nektar running (%s)\n", strings.Join(tags, " · "))
	} else if netTag := nonDefaultNetworkTag(v.Network); netTag != "" {
		fmt.Fprintf(&b, "○ nektar stopped (%s)\n", netTag)
	} else {
		b.WriteString("○ nektar stopped\n")
	}
	if sp := strings.TrimSpace(v.Space); sp != "" && v.Running {
		fmt.Fprintf(&b, "  Space   : %s (this repo)\n", sp)
	}
	if pulse := strings.TrimSpace(v.AgentPulse); pulse != "" {
		fmt.Fprintf(&b, "  Agents  : %s\n", pulse)
	}
	if strings.TrimSpace(v.BrainDetail) != "" {
		fmt.Fprintf(&b, "  Memory   : %s\n", strings.TrimSpace(v.BrainDetail))
	} else if v.Running {
		b.WriteString("  Memory   : idle\n")
	}
	if vault := strings.TrimSpace(v.VaultSummary); vault != "" {
		fmt.Fprintf(&b, "  Vault   : %s\n", vault)
	}
	if def := strings.TrimSpace(v.Defense24h); def != "" {
		fmt.Fprintf(&b, "  Defense : %s\n", def)
	}
	if len(v.ArmedClients) > 0 {
		blocked := ""
		if v.Blocked24h > 0 {
			unit := "blocked total"
			if v.BlockedIs24h {
				unit = "blocked (24h)"
			}
			blocked = fmt.Sprintf(" · %d %s", v.Blocked24h, unit)
		}
		fmt.Fprintf(&b, "  Rules   : ARMED (%s)%s · budget <140 ms · 9 MCP tools · ≤1.8 KB\n",
			strings.Join(v.ArmedClients, ", "), blocked)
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
	if strings.TrimSpace(v.Network) != "" {
		fmt.Fprintf(&b, "  Network   : %s\n", strings.TrimSpace(v.Network))
	}
	if v.Running && v.RulesURL != "" {
		fmt.Fprintf(&b, "  Endpoint  : %s (pid %d)\n", v.RulesURL, v.PID)
	}
	if v.IdentityPub != "" {
		fmt.Fprintf(&b, "  Identity  : %s\n", v.IdentityPub)
	}
	if v.LawBooks != "" {
		fmt.Fprintf(&b, "  Rules     : %s\n", v.LawBooks)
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

func nonDefaultNetworkTag(netName string) string {
	switch strings.ToLower(strings.TrimSpace(netName)) {
	case "", "main", "mainnet", "memory":
		return ""
	case "test", "testnet":
		return "Testnet"
	case "regtest":
		return "Regtest"
	default:
		return strings.TrimSpace(netName)
	}
}

// IsPositiveBalance reports whether a dynamic JSON/Go numeric value represents >0 sats.
func IsPositiveBalance(v any) bool {
	switch n := v.(type) {
	case float64:
		return n > 0
	case uint64:
		return n > 0
	case int64:
		return n > 0
	case int:
		return n > 0
	default:
		s := strings.TrimSpace(fmt.Sprintf("%v", v))
		return s != "" && s != "0" && s != "<nil>"
	}
}

// RepoSpaceSlug derives a clean project Space slug from cwd (returning "" for root/home paths).
func RepoSpaceSlug(cwd string) string {
	clean := strings.TrimSpace(cwd)
	if clean == "" {
		return ""
	}
	base := strings.ToLower(strings.TrimSpace(filepath.Base(filepath.Clean(clean))))
	switch base {
	case "", ".", "/", "\\":
		return ""
	}
	var b strings.Builder
	lastDash := false
	for _, r := range base {
		switch {
		case (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9'):
			b.WriteRune(r)
			lastDash = false
		case (r == '-' || r == '_' || r == '.') && b.Len() > 0 && !lastDash:
			b.WriteByte('-')
			lastDash = true
		}
	}
	return strings.Trim(b.String(), "-")
}

// ProtectArgsForPack builds the `nektar protect ... --strict` CLI arguments for arming a built-in
// default-deny rule pack while syncing IDE pre-tool hooks.
func ProtectArgsForPack(packID, effNet, dataDir string) []string {
	args := []string{"protect", "--strict"}
	switch strings.ToLower(strings.TrimSpace(packID)) {
	case "", "soul_baseline":
	case "overnight_autopilot":
		args = append(args, "--autopilot")
	case "web_chat_shield":
		args = append(args, "--web-shield")
	default:
		args = append(args, "--pack", strings.TrimSpace(packID))
	}
	if strings.TrimSpace(effNet) != "" {
		args = append(args, "--network", strings.TrimSpace(effNet))
	}
	if strings.TrimSpace(dataDir) != "" {
		args = append(args, "--data-dir", strings.TrimSpace(dataDir))
	}
	return args
}

// BuildTestRuleArgs builds `nektar protect --test <input> --json ...` arguments.
func BuildTestRuleArgs(input, space, effNet, dataDir string) []string {
	return BuildTestRuleArgsWithTool(input, "", space, effNet, dataDir)
}

// BuildTestRuleArgsWithTool builds `nektar protect --test <input> [--tool <tool>] --json ...` arguments.
func BuildTestRuleArgsWithTool(input, tool, space, effNet, dataDir string) []string {
	args := []string{"protect", "--test", input, "--json"}
	if t := strings.TrimSpace(tool); t != "" {
		args = append(args, "--tool", t)
	}
	if s := strings.TrimSpace(space); s != "" {
		args = append(args, "--space", s)
	}
	if n := strings.TrimSpace(effNet); n != "" {
		args = append(args, "--network", n)
	}
	if d := strings.TrimSpace(dataDir); d != "" {
		args = append(args, "--data-dir", d)
	}
	return args
}

// BuildScopedSpaceArgs appends `<flagName> <space>` when space is non-empty.
func BuildScopedSpaceArgs(base []string, flagName, space string) []string {
	out := append([]string(nil), base...)
	if s := strings.TrimSpace(space); s != "" {
		out = append(out, flagName, s)
	}
	return out
}

// ParseArgsReordered reorders flags before positional arguments so callers can pass flags anywhere.
func ParseArgsReordered(fs *flag.FlagSet, args []string) ([]string, error) {
	var flagArgs, posArgs []string
	for i := 0; i < len(args); i++ {
		a := args[i]
		if a == "--" {
			posArgs = append(posArgs, args[i+1:]...)
			break
		}
		if strings.HasPrefix(a, "-") && len(a) > 1 {
			flagArgs = append(flagArgs, a)
			if flagTakesValue(fs, a) && i+1 < len(args) {
				i++
				flagArgs = append(flagArgs, args[i])
			}
			continue
		}
		posArgs = append(posArgs, a)
	}
	if err := fs.Parse(flagArgs); err != nil {
		return nil, err
	}
	return append(posArgs, fs.Args()...), nil
}

func flagTakesValue(fs *flag.FlagSet, arg string) bool {
	raw := strings.TrimLeft(arg, "-")
	if raw == "h" || raw == "help" || strings.ContainsRune(raw, '=') {
		return false
	}
	f := fs.Lookup(raw)
	if f == nil {
		return false
	}
	if bf, ok := f.Value.(interface{ IsBoolFlag() bool }); ok && bf.IsBoolFlag() {
		return false
	}
	return true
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
		fmt.Fprintf(&b, "  %-18s  Memory: %-10s  Rules: %s\n", a.Label, brainSt, ruleSt)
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

// ColorizeStatusEspressoHoney applies the unified Espresso & Honey ANSI palette (#f7991b honey,
// #4ade80 proven, #f87171 denied, #c4b5fd locked vault) when enableColor is true and NO_COLOR is unset.
func ColorizeStatusEspressoHoney(plain string, enableColor bool) string {
	if !enableColor || plain == "" {
		return plain
	}
	const (
		cReset = "\x1b[0m"
		cHoney = "\x1b[38;2;247;153;27m"
		cOk    = "\x1b[38;2;74;222;128m"
		cBad   = "\x1b[38;2;248;113;113m"
		cVault = "\x1b[38;2;196;181;253m"
		cMut   = "\x1b[38;2;163;153;141m"
	)
	lines := strings.Split(plain, "\n")
	for i, ln := range lines {
		switch {
		case strings.HasPrefix(ln, "● "):
			lines[i] = cHoney + "●" + cReset + ln[len("●"):]
		case strings.HasPrefix(ln, "○ "):
			lines[i] = cMut + "○" + cReset + ln[len("○"):]
		case strings.HasPrefix(ln, "  Space   :") || strings.HasPrefix(ln, "  Agents  :") || strings.HasPrefix(ln, "  Memory   :"):
			k, rest, _ := strings.Cut(ln, ":")
			lines[i] = cHoney + k + ":" + cReset + rest
		case strings.HasPrefix(ln, "  Rules   :"):
			k, rest, _ := strings.Cut(ln, ":")
			rest = strings.Replace(rest, "ARMED", cOk+"ARMED"+cReset, 1)
			rest = strings.Replace(rest, "blocked", cBad+"blocked"+cReset, 1)
			lines[i] = cOk + k + ":" + cReset + rest
		case strings.HasPrefix(ln, "  Vault   :") || strings.HasPrefix(ln, "  Defense :"):
			k, rest, _ := strings.Cut(ln, ":")
			lines[i] = cVault + k + ":" + cReset + rest
		}
	}
	return strings.Join(lines, "\n")
}
