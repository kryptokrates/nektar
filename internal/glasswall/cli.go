package glasswall

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"strings"
)

// CLIDeps injects daemon transport calls so internal/glasswall stays strictly zero net/http.
type CLIDeps struct {
	ConfigPath    string
	LearnedPath   string
	Stdout        io.Writer
	Stderr        io.Writer
	CommitAllow   func(ctx context.Context, spec AllowRuleSpec) (*CompiledAllowRule, error)
	RevokeAllow   func(ctx context.Context, ruleID, space string, allProjects bool) error
	DecideEsc     func(ctx context.Context, escID string, approve bool, note string) error
	ResolvePubHex func(agent string) string
}

// RunRulesGlassWallCLI implements `nektar rules glasswall ...`.
func RunRulesGlassWallCLI(ctx context.Context, args []string, deps CLIDeps) error {
	if deps.ConfigPath == "" {
		deps.ConfigPath = DefaultConfigPath()
	}
	if deps.LearnedPath == "" {
		deps.LearnedPath = DefaultLearnedPath()
	}
	if deps.Stdout == nil {
		deps.Stdout = io.Discard
	}
	if deps.Stderr == nil {
		deps.Stderr = io.Discard
	}
	if len(args) == 0 || args[0] == "-h" || args[0] == "--help" || args[0] == "help" {
		printGlassWallUsage(deps.Stdout)
		return nil
	}
	sub, rest := strings.ToLower(strings.TrimSpace(args[0])), args[1:]
	switch sub {
	case "status":
		return runGlassWallStatus(rest, deps)
	case "mode":
		return runGlassWallMode(rest, deps)
	case "learn":
		return runGlassWallLearn(rest, deps)
	case "allow":
		return runGlassWallAllow(ctx, rest, deps)
	case "remove", "revoke":
		return runGlassWallRemove(ctx, rest, deps)
	case "allow-once":
		return runGlassWallDecide(ctx, rest, true, deps)
	case "deny":
		return runGlassWallDecide(ctx, rest, false, deps)
	case "suggest":
		return runGlassWallSuggest(ctx, rest, deps)
	default:
		printGlassWallUsage(deps.Stderr)
		return fmt.Errorf("unknown Glass Wall subcommand %q", sub)
	}
}

func printGlassWallUsage(w io.Writer) {
	_, _ = fmt.Fprintln(w, `Usage: nektar rules glass-wall <subcommand>

Subcommands:
  status [--json]                                         Show 3-Zone Glass Wall posture matrix
  mode <agent> <guardrail|strict> [--space <sp>]          Flip live posture (no hook edits)
  allow --agent <agent> [--space <sp>|--all-projects] <prefix>
                                                          Commit allow_tool rule into :18420 Law Book
  remove <ruleId> [--space <sp>|--all-projects]           Append-only revoke of an allow_tool rule
  allow-once <escalationId> [--note <text>]               Approve single-use signed escalation
  deny <escalationId> [--note <text>]                     Deny pending strict escalation
  learn <agent> <on|off>                                  Toggle opt-in safe-prefix learning
  suggest <agent> [--space <sp>] [--all-projects] [--apply]
                                                          Preview or compile learned prefixes + flip strict`)
}

func runGlassWallStatus(args []string, deps CLIDeps) error {
	fs := flag.NewFlagSet("glass-wall status", flag.ContinueOnError)
	fs.SetOutput(deps.Stderr)
	asJSON := fs.Bool("json", false, "Emit JSON")
	if err := fs.Parse(args); err != nil {
		return err
	}
	cfg, loadErr := Load(deps.ConfigPath)
	type row struct {
		Agent   string `json:"agent"`
		Zone    string `json:"zone"`
		Default string `json:"defaultMode"`
		Mode    string `json:"effectiveMode"`
		Learn   bool   `json:"learn"`
	}
	var rows []row
	for _, a := range KnownAgents() {
		rows = append(rows, row{
			Agent:   a,
			Zone:    ZoneLabel(a),
			Default: DefaultModeForAgent(a),
			Mode:    ResolveEffectiveMode(cfg, a, "", "", false),
			Learn:   cfg.IsLearnEnabled(a),
		})
	}
	if *asJSON {
		payload := map[string]any{
			"ok":      loadErr == nil,
			"corrupt": cfg.Corrupt(),
			"agents":  rows,
			"spaces":  cfg.Spaces,
			"learned": len(ListLearned(deps.LearnedPath, "", "")),
		}
		if loadErr != nil {
			payload["error"] = loadErr.Error()
		}
		enc := json.NewEncoder(deps.Stdout)
		enc.SetIndent("", "  ")
		return enc.Encode(payload)
	}
	if loadErr != nil {
		_, _ = fmt.Fprintf(deps.Stdout, "WARNING: %v (failing closed to STRICT)\n", loadErr)
	}
	_, _ = fmt.Fprintln(deps.Stdout, "3-Zone Glass Wall (live switch, zero split-brain):")
	for _, r := range rows {
		learnStr := "off"
		if r.Learn {
			learnStr = "on"
		}
		_, _ = fmt.Fprintf(deps.Stdout, "  %-12s  %-20s  mode=%-9s  default=%-9s  learn=%s\n", r.Agent, r.Zone, r.Mode, r.Default, learnStr)
	}
	_, _ = fmt.Fprintln(deps.Stdout, "  crown-jewels  Always Strict         mode=strict     (Locked Vault, wallet caps, Authority, exports)")
	return nil
}

func runGlassWallMode(args []string, deps CLIDeps) error {
	fs := flag.NewFlagSet("glass-wall mode", flag.ContinueOnError)
	fs.SetOutput(deps.Stderr)
	space := fs.String("space", "", "Optional Space scope")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() != 2 {
		return errors.New("usage: nektar rules glass-wall mode <agent> <guardrail|strict> [--space <sp>]")
	}
	cfg, err := Load(deps.ConfigPath)
	if err != nil {
		return err
	}
	if err := cfg.SetMode(fs.Arg(0), *space, fs.Arg(1)); err != nil {
		return err
	}
	if err := Save(deps.ConfigPath, cfg); err != nil {
		return err
	}
	_, _ = fmt.Fprintf(deps.Stdout, "Set %s Glass Wall mode to %s (effective immediately)\n", NormalizeAgentID(fs.Arg(0)), strings.ToLower(strings.TrimSpace(fs.Arg(1))))
	return nil
}

func runGlassWallLearn(args []string, deps CLIDeps) error {
	fs := flag.NewFlagSet("glass-wall learn", flag.ContinueOnError)
	fs.SetOutput(deps.Stderr)
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() != 2 {
		return errors.New("usage: nektar rules glass-wall learn <agent> <on|off>")
	}
	val := strings.ToLower(strings.TrimSpace(fs.Arg(1)))
	if val != "on" && val != "off" {
		return fmt.Errorf("expected on or off, got %q", fs.Arg(1))
	}
	cfg, err := Load(deps.ConfigPath)
	if err != nil {
		return err
	}
	if err := cfg.SetLearn(fs.Arg(0), val == "on"); err != nil {
		return err
	}
	if err := Save(deps.ConfigPath, cfg); err != nil {
		return err
	}
	_, _ = fmt.Fprintf(deps.Stdout, "Learn mode for %s is now %s\n", NormalizeAgentID(fs.Arg(0)), val)
	return nil
}

func runGlassWallAllow(ctx context.Context, args []string, deps CLIDeps) error {
	fs := flag.NewFlagSet("glass-wall allow", flag.ContinueOnError)
	fs.SetOutput(deps.Stderr)
	agent := fs.String("agent", "", "Target agent id (e.g. claude, hermes)")
	space := fs.String("space", "", "Space/shard name (defaults to safety)")
	allProj := fs.Bool("all-projects", false, "Commit to base safety shard across all projects")
	tool := fs.String("tool", "shell", "Tool class: shell | file_read | file_write")
	pub := fs.String("principal", "", "Optional agent principal pubhex")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if strings.TrimSpace(*agent) == "" || fs.NArg() < 1 {
		return errors.New("usage: nektar rules glass-wall allow --agent <agent> [--space <sp>|--all-projects] <prefix>")
	}
	pubHex := strings.TrimSpace(*pub)
	if pubHex == "" && deps.ResolvePubHex != nil {
		pubHex = deps.ResolvePubHex(*agent)
	}
	spec := AllowRuleSpec{
		Agent:           *agent,
		PrincipalPubHex: pubHex,
		Space:           *space,
		AllProjects:     *allProj,
		ToolClass:       *tool,
		Prefix:          strings.Join(fs.Args(), " "),
	}
	if deps.CommitAllow == nil {
		return errors.New("glasswall: daemon commit handler unavailable")
	}
	rule, err := deps.CommitAllow(ctx, spec)
	if err != nil {
		return err
	}
	_, _ = fmt.Fprintf(deps.Stdout, "Committed Law Book rule %s (%s: %s %q on %s)\n", rule.RuleID, rule.Agent, rule.ToolClass, rule.Prefix, rule.Shard)
	return nil
}

func runGlassWallRemove(ctx context.Context, args []string, deps CLIDeps) error {
	fs := flag.NewFlagSet("glass-wall remove", flag.ContinueOnError)
	fs.SetOutput(deps.Stderr)
	space := fs.String("space", "", "Space/shard name")
	allProj := fs.Bool("all-projects", false, "Revoke in base safety shard")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() != 1 {
		return errors.New("usage: nektar rules glass-wall remove <ruleId> [--space <sp>|--all-projects]")
	}
	if deps.RevokeAllow == nil {
		return errors.New("glasswall: daemon revoke handler unavailable")
	}
	if err := deps.RevokeAllow(ctx, fs.Arg(0), *space, *allProj); err != nil {
		return err
	}
	_, _ = fmt.Fprintf(deps.Stdout, "Committed append-only revocation for %s\n", fs.Arg(0))
	return nil
}

func runGlassWallDecide(ctx context.Context, args []string, approve bool, deps CLIDeps) error {
	name := "glass-wall deny"
	if approve {
		name = "glass-wall allow-once"
	}
	fs := flag.NewFlagSet(name, flag.ContinueOnError)
	fs.SetOutput(deps.Stderr)
	note := fs.String("note", "", "Optional operator note")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() != 1 {
		return fmt.Errorf("usage: nektar rules %s <escalationId> [--note <text>]", name)
	}
	if deps.DecideEsc == nil {
		return errors.New("glasswall: daemon escalation handler unavailable")
	}
	if err := deps.DecideEsc(ctx, fs.Arg(0), approve, *note); err != nil {
		return err
	}
	verb := "Denied"
	if approve {
		verb = "Approved single-use"
	}
	_, _ = fmt.Fprintf(deps.Stdout, "%s escalation %s\n", verb, fs.Arg(0))
	return nil
}

func runGlassWallSuggest(ctx context.Context, args []string, deps CLIDeps) error {
	fs := flag.NewFlagSet("glass-wall suggest", flag.ContinueOnError)
	fs.SetOutput(deps.Stderr)
	space := fs.String("space", "", "Optional Space filter/target")
	allProj := fs.Bool("all-projects", false, "Compile into base safety shard")
	apply := fs.Bool("apply", false, "Commit suggestions to :18420 Law Book and flip agent to strict")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() != 1 {
		return errors.New("usage: nektar rules glass-wall suggest <agent> [--space <sp>] [--all-projects] [--apply]")
	}
	normAgent := NormalizeAgentID(fs.Arg(0))
	entries := ListLearned(deps.LearnedPath, normAgent, *space)
	if len(entries) == 0 {
		_, _ = fmt.Fprintf(deps.Stdout, "No learned safe prefixes for %s (enable with `nektar rules glass-wall learn %s on`).\n", normAgent, normAgent)
		return nil
	}
	if !*apply {
		_, _ = fmt.Fprintf(deps.Stdout, "Suggested Law Book allow rules for %s:\n", normAgent)
		for _, e := range entries {
			_, _ = fmt.Fprintf(deps.Stdout, "  [%dx] %s %q (space=%s)\n", e.Count, e.ToolClass, e.Prefix, e.Space)
		}
		_, _ = fmt.Fprintf(deps.Stdout, "Run with --apply to commit into :18420 Law Book and flip %s to strict.\n", normAgent)
		return nil
	}
	if deps.CommitAllow == nil {
		return errors.New("glasswall: daemon commit handler unavailable")
	}
	var pubHex string
	if deps.ResolvePubHex != nil {
		pubHex = deps.ResolvePubHex(normAgent)
	}
	var applied []string
	for _, e := range entries {
		sp := e.Space
		if *space != "" {
			sp = *space
		}
		if _, err := deps.CommitAllow(ctx, AllowRuleSpec{
			Agent:           normAgent,
			PrincipalPubHex: pubHex,
			Space:           sp,
			AllProjects:     *allProj,
			ToolClass:       e.ToolClass,
			Prefix:          e.Prefix,
		}); err != nil {
			return err
		}
		applied = append(applied, e.Prefix)
	}
	cfg, err := Load(deps.ConfigPath)
	if err != nil {
		return err
	}
	if err := cfg.SetMode(normAgent, *space, ModeStrict); err != nil {
		return err
	}
	if err := Save(deps.ConfigPath, cfg); err != nil {
		return err
	}
	_ = RemoveLearned(deps.LearnedPath, normAgent, applied)
	_, _ = fmt.Fprintf(deps.Stdout, "Committed %d Law Book rule(s) and flipped %s to strict\n", len(applied), normAgent)
	return nil
}
