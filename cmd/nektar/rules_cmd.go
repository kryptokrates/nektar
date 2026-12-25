package main

import (
	"context"
	"flag"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"

	"github.com/kryptokrates/nektar/internal/cli"
	"github.com/kryptokrates/nektar/internal/glasswall"
	"github.com/kryptokrates/nektar/internal/ilangpack"
	"github.com/kryptokrates/nektar/internal/judge"
	"github.com/kryptokrates/nektar/internal/render"
)

// cmdRules translates active safety rules and PolicyDAG clauses into plain human language
// via render.ExplainMangleClauses (zero LLM, 1:1 deterministic AST translation).
func cmdRules(args []string) error {
	if len(args) > 0 && (strings.EqualFold(args[0], "glass-wall")) {
		var u, tok string
		if info, ok := detectDaemon("", ""); ok && info != nil {
			u, tok = info.URL, resolveLiveOperatorToken(info)
		}
		return glasswall.RunRulesGlassWallCLI(context.Background(), args[1:], cli.BuildGlassWallCLIDeps(u, tok, os.Stdout, os.Stderr))
	}
	fs := flag.NewFlagSet("rules", flag.ContinueOnError)
	fs.Usage = func() {
		fmt.Fprintf(fs.Output(), "Usage: nektar rules [glass-wall|flags]\n  nektar rules | --packs | --raw | glass-wall <status|mode|allow|remove|allow-once|deny|learn|suggest>\n")
		fs.PrintDefaults()
	}

	shard := bindLedgerFlag(fs, "Rules shard to inspect")
	listPacks := fs.Bool("packs", false, "List built-in zero-Datalog rule packs")
	showAll := fs.Bool("all", false, "Show every expanded tier/jurisdiction PolicyDAG clause")
	rawMangle := fs.Bool("raw", false, "Also show underlying Mangle Horn clauses")
	showTriggers := fs.Bool("triggers", false, "Show local guardrail trigger summary (allowed vs blocked counts by rule category)")
	lang := fs.String("lang", "en", "Explanation language (en | de)")
	dataDir := fs.String("data-dir", "", "Data directory override")
	asJSON := fs.Bool("json", false, "Emit machine-readable JSON")
	getNet := registerNetworkFlags(fs, "")

	if _, err := parseMemoryArgs(fs, args); err != nil {
		return err
	}
	if *listPacks {
		return printBuiltinSafetyPacks(*lang, *asJSON)
	}
	if *showTriggers {
		data := loadDaemonGateTriggerFile(*dataDir, resolveEffectiveNetworkForDir(getNet(), *dataDir))
		if *asJSON {
			return printJSON(map[string]any{
				"ok":       true,
				"triggers": cli.SortedGateCounters(data.Counters),
				"byAgent":  cli.SortedGateAgentCounters(data.ByAgent),
				"recent":   data.Recent,
			})
		}
		printGateTriggerSummary(data)
		return nil
	}

	shardVal := strings.TrimSpace(*shard)
	if shardVal == "" || shardVal == "default" {
		shardVal = defaultProtectShard
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	var contents *judge.LawBookContents
	effNet := resolveEffectiveNetworkForDir(getNet(), *dataDir)
	if info, ok := detectDaemon(*dataDir, effNet); ok && info != nil {
		var live judge.LawBookContents
		if err := callLiveAPIInto(ctx, info, http.MethodGet, "/v1/lawbook/"+url.PathEscape(shardVal)+"/contents", nil, &live); err == nil {
			contents = &live
		}
	}
	if contents == nil {
		rt, err := openRuntime(ctx, effNet, *dataDir, "")
		if err != nil {
			return err
		}
		defer rt.closeFn()
		c, err := rt.mem.GetLawBookContents(ctx, shardVal)
		if err != nil {
			return err
		}
		contents = c
	}

	policyExpl := render.ExplainMangleClauses(contents.PolicyRules, *lang)
	var shardClauses []string
	for _, r := range contents.Rules {
		shardClauses = append(shardClauses, r.Clauses...)
	}
	shardExpl := render.ExplainMangleClauses(shardClauses, *lang)

	if *asJSON {
		return printJSON(map[string]any{
			"ok":                   true,
			"shard":                shardVal,
			"policyRoot":           contents.Summary.PolicyRoot,
			"rulesRoot":            contents.Summary.RulesRoot,
			"policyRules":          contents.PolicyRules,
			"explainedPolicyRules": policyExpl,
			"shardRules":           shardClauses,
			"explainedShardRules":  shardExpl,
		})
	}

	total := len(policyExpl) + len(shardExpl)
	if total == 0 {
		fmt.Printf("No active custom rules on shard %q yet.\n", shardVal)
		fmt.Println("  Arm baseline safety rules : nektar protect")
		fmt.Println("  Browse built-in packs     : nektar rules --packs")
		return nil
	}

	if !*rawMangle && !*showAll {
		consolidated := consolidatePlainRules(policyExpl, shardExpl)
		disc := loadDisciplineConfig("")
		if disc.RequireVerify {
			consolidated = append(consolidated, plainConsolidatedRule{
				badge:    "[GATE]",
				sentence: "Verification before completion (--require-verify): code edits require a passing test/build before Stop",
			})
		}
		if disc.TDD {
			consolidated = append(consolidated, plainConsolidatedRule{
				badge:    "[GATE]",
				sentence: "Smart TDD mode (--tdd): production code edits require touching/running a test first (docs & configs bypass)",
			})
		}
		if len(disc.FreezePaths) > 0 {
			consolidated = append(consolidated, plainConsolidatedRule{
				badge:    "[GATE]",
				sentence: fmt.Sprintf("Edit-scope freeze (--freeze): file edits restricted to [%s]", strings.Join(disc.FreezePaths, ", ")),
			})
		}
		fmt.Printf("Active Nektar Rules · %q (%d active rule(s))\n\n", shardVal, len(consolidated))
		for i, item := range consolidated {
			fmt.Printf("  %2d. %-7s %s\n", i+1, item.badge, item.sentence)
		}
		fmt.Println("\n  Tip: pass `--all` to inspect every expanded tier clause, or `--raw` to audit compiled Mangle.")
		return nil
	}

	fmt.Printf("Active Nektar Rules · shard %q (%d clause(s) · PolicyRoot %.12s…)\n\n",
		shardVal, total, firstNonEmptyCLI(contents.Summary.PolicyRoot, "default"))

	idx := 1
	printExplainedList := func(section string, items []render.RuleExplanation, capLimit int) {
		if len(items) == 0 {
			return
		}
		ordered := prioritizeHumanGateExplanations(items)
		shown := ordered
		hidden := 0
		if !*showAll && !*rawMangle && capLimit > 0 && len(shown) > capLimit {
			hidden = len(shown) - capLimit
			shown = shown[:capLimit]
		}
		fmt.Printf("  %s:\n", section)
		for _, ex := range shown {
			badge := "[RULE]"
			switch ex.Kind {
			case "prohibition":
				badge = "[BLOCK]"
			case "permission":
				badge = "[ALLOW]"
			}
			fmt.Printf("    %2d. %-7s %s\n", idx, badge, ex.PlainSentence)
			if *rawMangle {
				fmt.Printf("                mangle: %s\n", ex.RawClause)
			}
			idx++
		}
		if hidden > 0 {
			fmt.Printf("    … and %d more low-level tier/disclosure clause(s) (pass `--all` or `--raw` to view all)\n", hidden)
		}
		fmt.Println()
	}

	printExplainedList("Unbreakable Base Safety Boundaries (Public zone)", policyExpl, 12)
	printExplainedList("Rules Logic ("+shardVal+")", shardExpl, 12)
	if !*rawMangle {
		fmt.Println("  Tip: pass `--all` to show every tier clause, or `--raw` to audit compiled Mangle.")
	}
	return nil
}

func prioritizeHumanGateExplanations(items []render.RuleExplanation) []render.RuleExplanation {
	var primary, secondary []render.RuleExplanation
	for _, it := range items {
		rc := it.RawClause
		if strings.Contains(rc, "gate_target") || strings.Contains(rc, "gate_tool") || strings.Contains(rc, "ilang_mode") {
			primary = append(primary, it)
		} else {
			secondary = append(secondary, it)
		}
	}
	return append(primary, secondary...)
}

type plainConsolidatedRule struct {
	badge    string
	sentence string
}

func consolidatePlainRules(policyExpl, shardExpl []render.RuleExplanation) []plainConsolidatedRule {
	seen := make(map[string]bool)
	specificPatterns := make(map[string]bool)
	var out []plainConsolidatedRule
	all := append(append([]render.RuleExplanation(nil), policyExpl...), shardExpl...)
	type candidate struct {
		badge      string
		sent       string
		dedupKey   string
		patternKey string
		generic    bool
	}
	var cands []candidate
	for _, ex := range all {
		rc := ex.RawClause
		if strings.Contains(rc, "ilang_mode") || strings.Contains(rc, "max_disclosed_tier") ||
			strings.Contains(rc, "key_epoch") || strings.Contains(rc, "spv_settled") ||
			strings.Contains(rc, "quorum_met") || strings.Contains(rc, "resource_level(") ||
			strings.Contains(rc, "level_ok(") || strings.Contains(rc, "keyring_epoch") ||
			strings.Contains(rc, "quorum_signed") {
			continue
		}
		badge := "[RULE]"
		switch ex.Kind {
		case "prohibition":
			badge = "[BLOCK]"
		case "permission":
			badge = "[ALLOW]"
		}
		sent, dedupKey := humanizeRuleSentence(ex)
		if sent == "" {
			continue
		}
		var patternKey string
		isGeneric := false
		if idx := strings.IndexByte(dedupKey, ':'); idx >= 0 {
			toolPart := dedupKey[:idx]
			patternKey = badge + "|" + dedupKey[idx+1:]
			if toolPart == "" {
				isGeneric = true
			} else {
				specificPatterns[patternKey] = true
			}
		}
		cands = append(cands, candidate{
			badge:      badge,
			sent:       sent,
			dedupKey:   dedupKey,
			patternKey: patternKey,
			generic:    isGeneric,
		})
	}
	for _, c := range cands {
		if c.generic && c.patternKey != "" && specificPatterns[c.patternKey] {
			continue
		}
		key := c.badge + "|" + c.dedupKey
		if seen[key] {
			continue
		}
		seen[key] = true
		out = append(out, plainConsolidatedRule{badge: c.badge, sentence: c.sent})
	}
	if len(out) == 0 {
		for _, ex := range all {
			badge := "[RULE]"
			switch ex.Kind {
			case "prohibition":
				badge = "[BLOCK]"
			case "permission":
				badge = "[ALLOW]"
			}
			key := badge + "|" + ex.PlainSentence
			if !seen[key] {
				seen[key] = true
				out = append(out, plainConsolidatedRule{badge: badge, sentence: ex.PlainSentence})
			}
		}
	}
	return out
}

func humanizeRuleSentence(ex render.RuleExplanation) (sentence, dedupKey string) {
	ps := strings.TrimSpace(ex.PlainSentence)
	sources := make([]string, 0, 2+len(ex.Conditions))
	if raw := strings.TrimSpace(ex.RawClause); raw != "" {
		sources = append(sources, raw)
	}
	for _, c := range ex.Conditions {
		if cr := strings.TrimSpace(c.Raw); cr != "" {
			sources = append(sources, cr)
		}
	}
	sources = append(sources, ps)

	toolKind := extractFirstQuotedMatch(sources,
		`context_attr("gate_tool_class", "`,
		`context_attr("gate_tool_class","`,
		`req_ctx("gate_tool_class", "`,
		`req_ctx("gate_tool_class","`,
		`context attr("gate_tool_class", "`,
		`tool class is "`,
		`tool class "`,
	)
	if toolKind == "" {
		toolKind = inferRuleToolKind(sources)
	}
	containsLit := extractFirstQuotedMatch(sources,
		`:string:contains(Target, "`,
		`:string:contains(Target,"`,
		`:match_cons(Target, "`,
		`:match_cons(Target,"`,
		`Target contains "`,
	)
	startsLit := extractFirstQuotedMatch(sources,
		`:match_prefix(Target, "`,
		`:match_prefix(Target,"`,
		`:string:starts_with(Target, "`,
		`:string:starts_with(Target,"`,
		`Target starts with "`,
		`:string:starts with(Target, "`,
	)
	actionLabel := "Actions"
	switch toolKind {
	case "file_read":
		actionLabel = "Reading files"
	case "file_write":
		actionLabel = "Writing or editing files"
	case "shell":
		actionLabel = "Running shell commands"
	case "network":
		actionLabel = "Network requests"
	}
	if startsLit != "" {
		return fmt.Sprintf("%s starting with %q", actionLabel, startsLit), toolKind + ":prefix:" + startsLit
	}
	if containsLit != "" {
		return fmt.Sprintf("%s matching %q", actionLabel, containsLit), toolKind + ":contains:" + containsLit
	}
	// Clean fallback for custom Mangle rules (e.g. can_spend, tx_limit)
	clean := strings.ReplaceAll(ps, ":le(", "(")
	clean = strings.ReplaceAll(clean, ":lt(", "(")
	clean = strings.ReplaceAll(clean, ":ge(", "(")
	clean = strings.ReplaceAll(clean, ":gt(", "(")
	return clean, clean
}

func extractQuotedAfter(s, marker string) string {
	idx := strings.Index(s, marker)
	if idx < 0 {
		return ""
	}
	rest := s[idx+len(marker):]
	end := strings.IndexByte(rest, '"')
	if end < 0 {
		return ""
	}
	return rest[:end]
}

func extractFirstQuotedMatch(sources []string, markers ...string) string {
	for _, src := range sources {
		for _, m := range markers {
			if val := extractQuotedAfter(src, m); val != "" {
				return val
			}
		}
	}
	return ""
}

func inferRuleToolKind(sources []string) string {
	for _, src := range sources {
		switch {
		case strings.Contains(src, `"READ"`) || strings.Contains(src, `"file_read"`) || strings.Contains(src, `READ action`):
			return "file_read"
		case strings.Contains(src, `"WRIT"`) || strings.Contains(src, `"file_write"`) || strings.Contains(src, `WRIT action`):
			return "file_write"
		case strings.Contains(src, `"EXEC"`) || strings.Contains(src, `"DEL"`) || strings.Contains(src, `"shell"`) ||
			strings.Contains(src, `EXEC action`) || strings.Contains(src, `DEL action`):
			return "shell"
		}
	}
	return ""
}

func printBuiltinSafetyPacks(lang string, asJSON bool) error {
	packs, err := ilangpack.ListPacks()
	if err != nil {
		return err
	}
	if asJSON {
		return printJSON(map[string]any{"ok": true, "count": len(packs), "packs": packs})
	}
	fmt.Println("Built-in Zero-Datalog Rule Packs (activate with `nektar protect`):")
	fmt.Println()
	cmdHint := map[string]string{
		"soul_baseline":       "nektar protect",
		"overnight_autopilot": "nektar protect --autopilot",
		"web_chat_shield":     "nektar protect --web-shield",
		"wallet_spend_guard":  "nektar protect --spend-limit 50eur",
	}
	_ = lang
	for _, p := range packs {
		hint := firstNonEmptyCLI(cmdHint[p.ID], "nektar protect --pack "+p.ID)
		fmt.Printf("  • %-22s  %s\n", p.ID, p.Label)
		fmt.Printf("    Summary : %s\n", p.Summary)
		fmt.Printf("    Enable  : %s\n\n", hint)
	}
	return nil
}
