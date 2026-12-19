package main

import (
	"context"
	"flag"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/kryptokrates/nektar/internal/ilangpack"
	"github.com/kryptokrates/nektar/internal/judge"
	"github.com/kryptokrates/nektar/internal/render"
)

// cmdRules translates active safety rules and PolicyDAG clauses into plain human language
// via render.ExplainMangleClauses (zero LLM, 1:1 deterministic AST translation).
func cmdRules(args []string) error {
	fs := flag.NewFlagSet("rules", flag.ContinueOnError)
	fs.Usage = func() {
		fmt.Fprintf(fs.Output(), `Usage: nektar rules [flags]

Inspect your active Safety Shield rules in plain English (or list built-in zero-Datalog packs):
  nektar rules           Show active safety rules in plain English
  nektar rules --packs   List the 5 built-in zero-Datalog safety packs
  nektar rules --raw     Include underlying Mangle Horn clauses & Merkle roots

Flags:
`)
		fs.PrintDefaults()
	}

	shard := bindLedgerFlag(fs, "Rulebook shard to inspect")
	listPacks := fs.Bool("packs", false, "List built-in zero-Datalog safety packs")
	showAll := fs.Bool("all", false, "Show every expanded tier/jurisdiction PolicyDAG clause")
	rawMangle := fs.Bool("raw", false, "Also show underlying Mangle Horn clauses")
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

	fmt.Printf("Active Nektar Rules · shard %q (%d rule(s) · PolicyRoot %.12s…)\n\n",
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

	printExplainedList("Tier-0 Unbreakable Safety Boundaries (PolicyDAG)", policyExpl, 12)
	printExplainedList("Rulebook Logic ("+shardVal+")", shardExpl, 12)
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

func printBuiltinSafetyPacks(lang string, asJSON bool) error {
	packs, err := ilangpack.ListPacks()
	if err != nil {
		return err
	}
	if asJSON {
		return printJSON(map[string]any{"ok": true, "count": len(packs), "packs": packs})
	}
	fmt.Println("Built-in Zero-Datalog Safety Packs (activate with `nektar protect`):")
	fmt.Println()
	cmdHint := map[string]string{
		"soul_baseline":       "nektar protect",
		"overnight_autopilot": "nektar protect --autopilot",
		"web_chat_shield":     "nektar protect --web-shield",
		"wallet_spend_guard":  "nektar protect --spend-limit 50eur",
		"community_md_pool":   "nektar protect --pack community_md_pool",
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
