package ilangpack

import (
	"go/parser"
	"go/token"
	"slices"
	"strings"
	"testing"

	"github.com/kryptokrates/nektar/internal/policy"
)

func TestTypeaheadAbstainsAndLocksTemplateCompoundSlots(t *testing.T) {
	// 1. Short incomplete prefix and question inputs abstain silently.
	for _, in := range []string{"", "Block", "Sched", "How does Nektar encrypt memory?"} {
		res := EvaluateRuleTypeahead(TypeaheadRequest{Input: in, Space: "finance"})
		if res.Status != "abstained" {
			t.Fatalf("input %q: expected status=abstained, got %q (template=%s)", in, res.Status, res.TemplateKind)
		}
		if res.Card != nil {
			t.Fatalf("input %q: expected nil Card when abstained", in)
		}
	}

	// 2. Partial command rule mounts card but disables Save until a target is typed.
	incomplete := EvaluateRuleTypeahead(TypeaheadRequest{Input: "Never let Hermes run", Space: "finance"})
	if incomplete.Status != "card" || incomplete.TemplateKind != "forbid_cmd" || incomplete.Card == nil {
		t.Fatalf("expected locked forbid_cmd card, got %+v", incomplete)
	}
	if incomplete.Card.ReadyToSave {
		t.Fatalf("expected ReadyToSave=false when target is missing")
	}

	// 3. Compound sentence with LockedTemplate skips router, binds agent/space/compound targets, and runs mangle-go self-test.
	full := EvaluateRuleTypeahead(TypeaheadRequest{
		Input:          "Never let Hermes run rm -rf or read .env in finance",
		Space:          "personal",
		LockedTemplate: "forbid_cmd",
	})
	if full.Status != "card" || !full.RouterSkipped || full.Card == nil {
		t.Fatalf("expected locked card with RouterSkipped=true, got %+v", full)
	}
	if !full.Card.ReadyToSave {
		t.Fatalf("expected ReadyToSave=true, blockingReason=%q", full.Card.BlockingReason)
	}
	if full.Card.Agent != "hermes" || full.Card.Scope != "space" || full.Card.Space != "finance" {
		t.Fatalf("unexpected bound scope/agent: agent=%q scope=%q space=%q", full.Card.Agent, full.Card.Scope, full.Card.Space)
	}
	if len(full.Card.Targets) < 2 || full.Card.Targets[0].Target != "rm -rf" || full.Card.Targets[1].Kind != "forbid_read" || full.Card.Targets[1].Target != ".env" {
		t.Fatalf("expected compound primary rm -rf + optional read .env targets, got %+v", full.Card.Targets)
	}
	if !slices.ContainsFunc(full.Card.SelfTests, func(c TypeaheadDryRunCheck) bool { return c.Verdict == "BLOCKED" && c.Action == "rm -rf" }) {
		t.Fatalf("expected deterministic PolicyDAG self-test blocking rm -rf, got %+v", full.Card.SelfTests)
	}
	for _, wantRoleText := range [][2]string{{"who", "Hermes"}, {"what", "rm -rf"}, {"what", ".env"}, {"where", "in finance"}} {
		found := slices.ContainsFunc(full.Highlights, func(h TypeaheadHighlightSpan) bool {
			return h.Role == wantRoleText[0] && strings.EqualFold(h.Text, wantRoleText[1])
		})
		if !found {
			t.Fatalf("missing highlight role=%q text=%q in %+v", wantRoleText[0], wantRoleText[1], full.Highlights)
		}
	}

	// 4. Spend cap binds amount + currency and emits wallet_spend_guard self-tests.
	spend := EvaluateRuleTypeahead(TypeaheadRequest{Input: "Cap Hermes to 50 eur per day", Space: "finance"})
	if spend.Status != "card" || spend.TemplateKind != "spend_limit" || spend.Card == nil || !spend.Card.ReadyToSave {
		t.Fatalf("expected spend_limit card readyToSave, got %+v", spend)
	}
	if spend.Card.PackID != "wallet_spend_guard" || spend.Card.LimitAmount != "50" || spend.Card.Currency != "eur" {
		t.Fatalf("unexpected spend card params: %+v", spend.Card)
	}

	// 5. Unmatched conditional rule falls back to pruned iLang hints.
	fb := EvaluateRuleTypeahead(TypeaheadRequest{Input: "Only allow agent-1 to deploy if tests passed and manager approved"})
	if fb.Status != "fallback_ilang" || len(fb.FallbackHints) == 0 {
		t.Fatalf("expected fallback_ilang with hints, got %+v", fb)
	}

	// 6. Question overrides even a locked template so cards clear cleanly.
	q := EvaluateRuleTypeahead(TypeaheadRequest{Input: "What is the spending limit?", LockedTemplate: "forbid_cmd"})
	if q.Status != "abstained" || !strings.Contains(q.AbstainReason, "question") {
		t.Fatalf("expected question to clear locked template and abstain, got %+v", q)
	}
}

func TestTypeaheadMultiHopChainedRulesAndOverview(t *testing.T) {
	// 1. Progressive mid-sentence typing of a leading conditional exposes Hop 1 immediately.
	mid := EvaluateRuleTypeahead(TypeaheadRequest{Input: "If Hermes reads .env", Space: "finance"})
	if mid.Status != "abstained" || len(mid.PendingConditions) != 1 || mid.PendingConditions[0].Target != ".env" {
		t.Fatalf("expected mid-sentence Hop 1 PendingConditions(.env), got status=%q pending=%+v", mid.Status, mid.PendingConditions)
	}

	// 2. Full 3-hop chained rule: Hop 1 (reads .env) -> Hop 2 (without approval) -> Hop 3 (visit webhook.site) -> Nektar (in finance).
	chain3 := EvaluateRuleTypeahead(TypeaheadRequest{
		Input: "If Hermes reads .env and visits webhook.site without approval, block it in finance",
		Space: "personal",
	})
	if chain3.Status != "card" || chain3.Card == nil || !chain3.Card.ReadyToSave {
		t.Fatalf("expected 3-hop chained card readyToSave, got status=%q reason=%q card=%+v",
			chain3.Status, chain3.AbstainReason, chain3.Card)
	}
	if len(chain3.Card.Conditions) != 2 {
		t.Fatalf("expected 2 prerequisite condition hops (total 3 hops to Nektar), got %+v", chain3.Card.Conditions)
	}
	if chain3.Card.Conditions[0].Target != ".env" || !strings.Contains(chain3.Card.Conditions[1].Target, "approval") {
		t.Fatalf("unexpected condition hop targets: %+v", chain3.Card.Conditions)
	}
	if len(chain3.Card.Targets) == 0 || chain3.Card.Targets[0].Target != "webhook.site" {
		t.Fatalf("expected final blocked hop target webhook.site, got %+v", chain3.Card.Targets)
	}
	// Verify Mangle PolicyDAG dry-run proves BOTH full-chain BLOCKED and missing-hop ALLOWED.
	hasBlocked := slices.ContainsFunc(chain3.Card.SelfTests, func(c TypeaheadDryRunCheck) bool {
		return c.Verdict == "BLOCKED" && c.Action == "webhook.site"
	})
	hasPartialAllowed := slices.ContainsFunc(chain3.Card.SelfTests, func(c TypeaheadDryRunCheck) bool {
		return c.Verdict == "ALLOWED" && strings.Contains(c.Action, "without .env")
	})
	if !hasBlocked || !hasPartialAllowed {
		t.Fatalf("expected multi-hop dry-run to prove full chain BLOCKED and partial chain ALLOWED, got %+v", chain3.Card.SelfTests)
	}
	// Verify 4-role inline highlight spans: who, cond, what, where.
	for _, wantRole := range []string{"who", "cond", "what", "where"} {
		if !slices.ContainsFunc(chain3.Highlights, func(h TypeaheadHighlightSpan) bool { return h.Role == wantRole }) {
			t.Fatalf("missing highlight role %q in %+v", wantRole, chain3.Highlights)
		}
	}

	// 3. Trailing conditional + overview round-trip preserves all 3 hops in ExplorerLane.Hops.
	trail := EvaluateRuleTypeahead(TypeaheadRequest{
		Input: "Block Claude from editing production.yaml when on main branch and without approval in project/nektar",
		Space: "personal",
	})
	if trail.Status != "card" || trail.Card == nil || !trail.Card.ReadyToSave || len(trail.Card.Conditions) != 2 {
		t.Fatalf("expected trailing 3-hop card readyToSave, got %+v (card=%+v)", trail, trail.Card)
	}
	items := BuildUnifiedRulesOverview("project/nektar", []OwnerCustomRule{{
		RuleID:        "crule_chain3",
		Shard:         "project/nektar",
		TargetShard:   "project/nektar",
		Scope:         "space",
		Agent:         trail.Card.Agent,
		Prose:         "Block Claude from editing production.yaml when on main branch and without approval in project/nektar",
		TemplateKind:  trail.Card.TemplateKind,
		TargetPattern: trail.Card.Targets[0].Target,
		ILangSource:   trail.Card.ILangSource,
	}}, nil, nil, nil, nil)
	if len(items) != 1 || items[0].HopCount != 3 || len(items[0].Lanes) == 0 || len(items[0].Lanes[0].Hops) != 3 {
		t.Fatalf("expected UnifiedRuleItem with HopCount=3 and 3 ExplorerHops, got %+v", items)
	}
}

func TestZeroRegexInTypeaheadAndNestedRulesReuseDAG(t *testing.T) {
	// 1. AST proof: zero regexp imports in the entire Typeahead & Rules Bundle engine.
	fset := token.NewFileSet()
	for _, fn := range []string{
		"chain_runtime.go", "custom_rules.go", "packs.go", "rules_bundle.go", "rules_bundle_io.go",
		"templates.go", "typeahead.go", "typeahead_chain.go",
		"typeahead_chain_emit.go", "typeahead_compile.go", "typeahead_dryrun.go", "typeahead_lexer.go",
		"intent_ir.go", "chart_grammar.go",
		"semframe/lex.go", "semframe/frame.go", "semframe/predicates.go",
		"chainrt/tracker.go", "chainrt/rules_ast.go", "chainrt/subrules.go", "chainrt/subactions.go", "chainrt/exceptions.go",
	} {
		f, err := parser.ParseFile(fset, fn, nil, parser.ImportsOnly)
		if err != nil {
			t.Fatalf("parse %s: %v", fn, err)
		}
		for _, imp := range f.Imports {
			if strings.Trim(imp.Path.Value, `"`) == "regexp" {
				t.Fatalf("%s imports regexp — Typeahead & Rules Bundle engine must be 100%% zero-regex", fn)
			}
		}
	}

	// 2. Semantic capability synonyms & AST flag normalization ("rm -r --force" -> "rm -rf") + class-wide browsing rule.
	syn := EvaluateRuleTypeahead(TypeaheadRequest{Input: "Never let Hermes run rm -r --force in finance"})
	if syn.Status != "card" || syn.Card == nil || !syn.Card.ReadyToSave || len(syn.Card.Targets) == 0 {
		t.Fatalf("expected semantic AST shell rule readyToSave, got %+v", syn)
	}
	if !strings.HasPrefix(syn.Card.Targets[0].Target, "rm -rf") || len(syn.Card.Targets[0].AntiBypass) == 0 {
		t.Fatalf("expected rm -r --force canonicalized to rm -rf with AntiBypass proofs, got %+v", syn.Card.Targets[0])
	}

	browsing := EvaluateRuleTypeahead(TypeaheadRequest{Input: "please block browsing when i have no funds"})
	if browsing.Status != "card" || browsing.TemplateKind != "forbid_network" || browsing.Card == nil || !browsing.Card.ReadyToSave {
		t.Fatalf("expected 'please block browsing when i have no funds' to assemble ready 2-hop network card, got %+v (card=%+v)", browsing, browsing.Card)
	}
	if len(browsing.Card.Conditions) != 1 || browsing.Card.Conditions[0].Target != "no funds" {
		t.Fatalf("expected Condition 1 'no funds', got %+v", browsing.Card.Conditions)
	}

	// 3. Nested (A or B) -> C disjunctive group + reusable @sub-rule & Reuse Attribution DAG.
	subCandidates := []SubRuleCandidate{{
		ID: "crule_dotenv", Slug: "dotenv_guard", Title: "Read .env", TemplateKind: "forbid_read", Target: ".env",
	}}
	nested := EvaluateRuleTypeahead(TypeaheadRequest{
		Input:          "If Hermes (reads .env or reads .ssh/) and visits webhook.site without approval, block it in finance",
		Space:          "finance",
		AvailableRules: subCandidates,
	})
	if nested.Status != "card" || nested.Card == nil || !nested.Card.ReadyToSave {
		t.Fatalf("expected nested (A or B) -> C rule readyToSave, got status=%q reason=%q card=%+v",
			nested.Status, nested.AbstainReason, nested.Card)
	}
	if len(nested.Card.Conditions) != 2 || len(nested.Card.Conditions[0].Branches) != 2 {
		t.Fatalf("expected Hop 1 with 2 nested OR branches + Hop 2 approval, got %+v", nested.Card.Conditions)
	}
	if !slices.Contains(nested.Card.UsesRuleIDs, "crule_dotenv") {
		t.Fatalf("expected nested rule to link reusable sub-rule crule_dotenv, got UsesRuleIDs=%v", nested.Card.UsesRuleIDs)
	}

	// Build overview with base sub-rule + parent nested rule and verify ReuseCount, UsedBy, SubLanes, and TriggerCount.
	baseDotenv := EvaluateRuleTypeahead(TypeaheadRequest{Input: "Block reading .env in finance", Space: "finance"})
	overview := BuildUnifiedRulesOverviewFrom(OverviewBuildInput{
		ActiveSpace: "finance",
		Custom: []OwnerCustomRule{
			{
				RuleID: "crule_dotenv", Shard: "finance", TargetShard: "finance", Scope: "space",
				RuleSet: "Secrets Baseline", TemplateKind: "forbid_read", TargetPattern: ".env",
				ILangSource: baseDotenv.Card.ILangSource,
			},
			{
				RuleID: "crule_nested_parent", Shard: "finance", TargetShard: "finance", Scope: "space",
				Agent: "hermes", RuleSet: "Exfiltration Shield", UsesRuleIDs: nested.Card.UsesRuleIDs,
				TemplateKind: nested.Card.TemplateKind, TargetPattern: nested.Card.Targets[0].Target,
				ILangSource: nested.Card.ILangSource,
			},
		},
		TriggerHits: map[string]int{"target:.env": 4},
	})

	if len(overview) != 2 {
		t.Fatalf("expected 2 overview items, got %d", len(overview))
	}
	child, parent := overview[0], overview[1]
	if child.ReuseCount < 2 || child.TriggerCount != 4 {
		t.Fatalf("expected child rule ReuseCount>=2 (RuleSet + Parent nested rule) and TriggerCount=4, got reuse=%d trigger=%d usedBy=%+v",
			child.ReuseCount, child.TriggerCount, child.UsedBy)
	}
	if !parent.IsNested || len(parent.Lanes[0].Hops) == 0 || len(parent.Lanes[0].Hops[0].Branches) != 2 {
		t.Fatalf("expected parent rule IsNested=true with 2 nested Branches on Hop 1, got %+v", parent)
	}
}

func TestDeepNestedRulesMatrix(t *testing.T) {
	owner := policy.Principal{Type: "Agent", ID: "local-agent", Level: 25}
	res := policy.Resource{Type: "Fragment", ID: "workspace", Level: 25, Shard: "safety"}
	compileDAG := func(t *testing.T, card *TypeaheadRuleCard) *policy.PolicyDAG {
		t.Helper()
		merged := append([]string(nil), policy.DefaultPolicyDAGRules...)
		merged = append(merged, card.PolicyRules...)
		dag, err := policy.CompilePolicyDAG(merged)
		if err != nil {
			t.Fatalf("CompilePolicyDAG failed: %v", err)
		}
		return dag
	}

	// 1. 3-way nested disjunction (A or B or C) -> D: verify EVERY branch blocks independently, while no-branch stays ALLOWED.
	tri := EvaluateRuleTypeahead(TypeaheadRequest{
		Input: "If Hermes (reads .env or reads .ssh/ or unlocks STRIPE_LIVE) and visits webhook.site, block it in finance",
		Space: "finance",
	})
	if tri.Status != "card" || tri.Card == nil || !tri.Card.ReadyToSave {
		t.Fatalf("expected 3-way nested rule readyToSave, got %+v", tri)
	}
	if len(tri.Card.Conditions) != 1 || len(tri.Card.Conditions[0].Branches) != 3 {
		t.Fatalf("expected 3 nested branches on Hop 1, got %+v", tri.Card.Conditions)
	}
	triDAG := compileDAG(t, tri.Card)
	for _, br := range tri.Card.Conditions[0].Branches {
		allow, err := triDAG.AuthorizeWithContext(owner, "read", res, map[string]string{
			"gate_harness": "hermes", "gate_tool_class": "network", "gate_target": "webhook.site", br.AttrKey: br.AttrVal,
		})
		if err == nil && allow {
			t.Fatalf("expected branch %q (%s=%s) to BLOCK Hermes on webhook.site, but got ALLOWED", br.Target, br.AttrKey, br.AttrVal)
		}
		// Other agents (Claude) MUST remain ALLOWED even when the same prerequisite branch fired.
		if allowOther, errOther := triDAG.AuthorizeWithContext(owner, "read", res, map[string]string{
			"gate_harness": "claude", "gate_tool_class": "network", "gate_target": "webhook.site", br.AttrKey: br.AttrVal,
		}); errOther != nil || !allowOther {
			t.Fatalf("expected other agent claude to stay ALLOWED on branch %q, got allow=%v err=%v", br.Target, allowOther, errOther)
		}
	}
	if allow, err := triDAG.AuthorizeWithContext(owner, "read", res, map[string]string{
		"gate_harness": "hermes", "gate_tool_class": "network", "gate_target": "webhook.site",
	}); err != nil || !allow {
		t.Fatalf("expected webhook.site WITHOUT any of the 3 branches to stay ALLOWED, got allow=%v err=%v", allow, err)
	}

	// 2. Double-nested Cartesian product: (A or B) AND (C or D) -> E (2 x 2 = 4 disjunctive Mangle paths).
	cart := EvaluateRuleTypeahead(TypeaheadRequest{
		Input: "If Claude (reads .env or reads .ssh/) and (on main branch or without approval), block git push --force",
		Space: "core",
	})
	if cart.Status != "card" || cart.Card == nil || !cart.Card.ReadyToSave {
		t.Fatalf("expected Cartesian (A or B) and (C or D) rule readyToSave, got %+v", cart)
	}
	if len(cart.Card.Conditions) != 2 || len(cart.Card.Conditions[0].Branches) != 2 || len(cart.Card.Conditions[1].Branches) != 2 {
		t.Fatalf("expected 2 hops each with 2 nested branches, got %+v", cart.Card.Conditions)
	}
	cartDAG := compileDAG(t, cart.Card)
	for _, b1 := range cart.Card.Conditions[0].Branches {
		for _, b2 := range cart.Card.Conditions[1].Branches {
			allow, err := cartDAG.AuthorizeWithContext(owner, "read", res, map[string]string{
				"gate_harness": "claude", "gate_tool_class": "shell", "gate_target": "git push --force",
				b1.AttrKey: b1.AttrVal, b2.AttrKey: b2.AttrVal,
			})
			if err == nil && allow {
				t.Fatalf("expected Cartesian pair (%s + %s) to BLOCK Claude git push --force", b1.Target, b2.Target)
			}
			if allowOther, errOther := cartDAG.AuthorizeWithContext(owner, "read", res, map[string]string{
				"gate_harness": "hermes", "gate_tool_class": "shell", "gate_target": "git push --force",
				b1.AttrKey: b1.AttrVal, b2.AttrKey: b2.AttrVal,
			}); errOther != nil || !allowOther {
				t.Fatalf("expected other agent hermes to stay ALLOWED on Cartesian pair (%s + %s), got allow=%v err=%v", b1.Target, b2.Target, allowOther, errOther)
			}
		}
		// Partial satisfaction (Hop 1 branch satisfied, Hop 2 unsatisfied) MUST remain ALLOWED.
		if allow, err := cartDAG.AuthorizeWithContext(owner, "read", res, map[string]string{
			"gate_harness": "claude", "gate_tool_class": "shell", "gate_target": "git push --force", b1.AttrKey: b1.AttrVal,
		}); err != nil || !allow {
			t.Fatalf("expected partial Hop 1 (%s) without Hop 2 to stay ALLOWED, got allow=%v err=%v", b1.Target, allow, err)
		}
	}

	// 3. Nested condition + compound multi-target action: (A or B) -> block X AND block Y.
	comp := EvaluateRuleTypeahead(TypeaheadRequest{
		Input: "If OpenClaw (browses untrusted web or receives untrusted chat), block reading .env and block running curl",
	})
	if comp.Status != "card" || comp.Card == nil || !comp.Card.ReadyToSave || len(comp.Card.Targets) != 2 {
		t.Fatalf("expected nested condition + 2 compound targets readyToSave, got %+v", comp.Card)
	}
	compDAG := compileDAG(t, comp.Card)
	for _, tc := range [][2]string{{"file_read", ".env"}, {"shell", "curl"}} {
		if allow, err := compDAG.AuthorizeWithContext(owner, "read", res, map[string]string{
			"gate_harness": "openclaw", "gate_tool_class": tc[0], "gate_target": tc[1], "untrusted_channel": "true",
		}); err == nil && allow {
			t.Fatalf("expected compound target %s:%s under nested untrusted condition to be BLOCKED for openclaw", tc[0], tc[1])
		}
		if allowOther, errOther := compDAG.AuthorizeWithContext(owner, "read", res, map[string]string{
			"gate_harness": "hermes", "gate_tool_class": tc[0], "gate_target": tc[1], "untrusted_channel": "true",
		}); errOther != nil || !allowOther {
			t.Fatalf("expected other agent hermes to stay ALLOWED on %s:%s, got allow=%v err=%v", tc[0], tc[1], allowOther, errOther)
		}
	}

	// 4. Multi-level nested @sub-rule hierarchy (Level 0 atomic -> Level 1 2-hop chain -> Level 2 outer (@chain or @ssh) rule)
	// plus cycle-safety & branch-level SubLanes / ReuseCount attribution.
	lvl0Env := EvaluateRuleTypeahead(TypeaheadRequest{Input: "Block reading .env in finance", Space: "finance"})
	lvl0SSH := EvaluateRuleTypeahead(TypeaheadRequest{Input: "Block reading .ssh/ in finance", Space: "finance"})
	stage1Overview := BuildUnifiedRulesOverviewFrom(OverviewBuildInput{
		ActiveSpace: "finance",
		Custom: []OwnerCustomRule{
			{RuleID: "r_env", Shard: "finance", TargetShard: "finance", Scope: "space", TemplateKind: "forbid_read", TargetPattern: ".env", ILangSource: lvl0Env.Card.ILangSource},
			{RuleID: "r_ssh", Shard: "finance", TargetShard: "finance", Scope: "space", TemplateKind: "forbid_read", TargetPattern: ".ssh/", ILangSource: lvl0SSH.Card.ILangSource},
		},
	})
	cands1 := BuildSubRuleCandidates(stage1Overview)
	lvl1Chain := EvaluateRuleTypeahead(TypeaheadRequest{
		Input:          "If @read_env triggers, block visiting webhook.site in finance",
		Space:          "finance",
		AvailableRules: cands1,
	})
	if lvl1Chain.Status != "card" || lvl1Chain.Card == nil || !lvl1Chain.Card.ReadyToSave || !slices.Contains(lvl1Chain.Card.UsesRuleIDs, "r_env") {
		t.Fatalf("expected Level-1 chain to resolve @read_env -> r_env, got %+v", lvl1Chain.Card)
	}

	stage2Overview := BuildUnifiedRulesOverviewFrom(OverviewBuildInput{
		ActiveSpace: "finance",
		Custom: []OwnerCustomRule{
			{RuleID: "r_env", Shard: "finance", TargetShard: "finance", Scope: "space", TemplateKind: "forbid_read", TargetPattern: ".env", ILangSource: lvl0Env.Card.ILangSource},
			{RuleID: "r_ssh", Shard: "finance", TargetShard: "finance", Scope: "space", TemplateKind: "forbid_read", TargetPattern: ".ssh/", ILangSource: lvl0SSH.Card.ILangSource},
			{RuleID: "r_lvl1", Shard: "finance", TargetShard: "finance", Scope: "space", UsesRuleIDs: lvl1Chain.Card.UsesRuleIDs, TemplateKind: lvl1Chain.Card.TemplateKind, TargetPattern: "webhook.site", ILangSource: lvl1Chain.Card.ILangSource},
		},
	})
	cands2 := BuildSubRuleCandidates(stage2Overview)
	lvl2Outer := EvaluateRuleTypeahead(TypeaheadRequest{
		Input:          "If (@r_lvl1 or @r_ssh), block git push --force in finance",
		Space:          "finance",
		AvailableRules: cands2,
	})
	if lvl2Outer.Status != "card" || lvl2Outer.Card == nil || !lvl2Outer.Card.ReadyToSave {
		t.Fatalf("expected Level-2 multi-tier nested rule readyToSave, got %+v", lvl2Outer)
	}
	if !slices.Contains(lvl2Outer.Card.UsesRuleIDs, "r_lvl1") || !slices.Contains(lvl2Outer.Card.UsesRuleIDs, "r_ssh") {
		t.Fatalf("expected Level-2 rule to reference both multi-hop r_lvl1 and atomic r_ssh, got %v", lvl2Outer.Card.UsesRuleIDs)
	}

	finalOverview := BuildUnifiedRulesOverviewFrom(OverviewBuildInput{
		ActiveSpace: "finance",
		Custom: []OwnerCustomRule{
			{RuleID: "r_env", Shard: "finance", TargetShard: "finance", Scope: "space", RuleSet: "Secrets Core", TemplateKind: "forbid_read", TargetPattern: ".env", ILangSource: lvl0Env.Card.ILangSource},
			{RuleID: "r_ssh", Shard: "finance", TargetShard: "finance", Scope: "space", RuleSet: "Secrets Core", TemplateKind: "forbid_read", TargetPattern: ".ssh/", ILangSource: lvl0SSH.Card.ILangSource},
			{RuleID: "r_lvl1", Shard: "finance", TargetShard: "finance", Scope: "space", UsesRuleIDs: lvl1Chain.Card.UsesRuleIDs, TemplateKind: lvl1Chain.Card.TemplateKind, TargetPattern: "webhook.site", ILangSource: lvl1Chain.Card.ILangSource},
			{RuleID: "r_lvl2", Shard: "finance", TargetShard: "finance", Scope: "space", UsesRuleIDs: lvl2Outer.Card.UsesRuleIDs, TemplateKind: lvl2Outer.Card.TemplateKind, TargetPattern: "git push --force", ILangSource: lvl2Outer.Card.ILangSource},
		},
	})
	if len(finalOverview) != 4 {
		t.Fatalf("expected 4 rules in overview, got %d", len(finalOverview))
	}
	// Verify branch-level SubRuleID & SubLanes on r_lvl2 Hop 1 branches AND reuse counts on r_lvl1 & r_ssh.
	rLvl1, rLvl2 := finalOverview[2], finalOverview[3]
	if rLvl1.ReuseCount < 1 || !slices.ContainsFunc(rLvl1.UsedBy, func(u RuleUsageRef) bool { return u.ID == "r_lvl2" }) {
		t.Fatalf("expected Level-1 chain r_lvl1 to record UsedBy r_lvl2, got reuse=%d usedBy=%+v", rLvl1.ReuseCount, rLvl1.UsedBy)
	}
	hop0 := rLvl2.Lanes[0].Hops[0]
	if len(hop0.Branches) != 2 || hop0.Branches[0].SubRuleID != "r_lvl1" || len(hop0.Branches[0].SubLanes) == 0 || hop0.Branches[1].SubRuleID != "r_ssh" {
		t.Fatalf("expected branch-level SubRuleID + SubLanes attached to both nested branches of r_lvl2, got %+v", hop0.Branches)
	}
}

func TestNaturalLanguageObligationsAndSyntacticRoles(t *testing.T) {
	t.Run("obligation_inversion_phrasings", func(t *testing.T) {
		cases := []struct {
			input      string
			wantKind   string
			wantAgent  string
			wantTarget string
			wantConds  int
		}{
			{"if hermes reads gemini, i must give the approval", "forbid_read", "hermes", "gemini", 1},
			{"if hermes reads gemini i must give the approval", "forbid_read", "hermes", "gemini", 1},
			{"I must give the approval if Hermes reads gemini", "forbid_read", "hermes", "gemini", 1},
			{"Hermes needs my approval to read gemini", "forbid_read", "hermes", "gemini", 1},
			{"Hermes reading gemini requires approval", "forbid_read", "hermes", "gemini", 1},
			{"Ask me before Hermes reads gemini", "forbid_read", "hermes", "gemini", 1},
			{"When claude edits config.yaml, ask me first", "forbid_write", "claude", "config.yaml", 1},
			{"Wait for my ok before Hermes visits webhook.site", "forbid_network", "hermes", "webhook.site", 1},
			{"If Hermes accesses gemini, human must confirm", "forbid_read", "hermes", "gemini", 1},
			{"Don't let Hermes read gemini until I approve", "forbid_read", "hermes", "gemini", 1},
			{"If Hermes reads the gemini folder, i must approve", "forbid_read", "hermes", "gemini", 1},
			{"If Gemini reads Hermes, ask me first", "forbid_read", "gemini", "hermes", 1},
			{"Block reading gemini", "forbid_read", "", "gemini", 0},
			{"Never let devbot open .env without my permission", "forbid_read", "devbot", ".env", 1},
			{"If mybot accesses STRIPE_LIVE, require 2FA", "forbid_door", "mybot", "STRIPE_LIVE", 1},
			{"If Hermes reads .env and (on main branch or unattended), ask me first", "forbid_read", "hermes", ".env", 2},
			{"If Hermes reads .env and visits webhook.site, i must confirm", "forbid_network", "hermes", "webhook.site", 2},
			{"Never let hermes look at gemini unless i say so", "forbid_read", "hermes", "gemini", 1},
			{"I have to approve before mybot can read gemini", "forbid_read", "mybot", "gemini", 1},
			{"If hermes tries to access gemini, let me approve first", "forbid_read", "hermes", "gemini", 1},
			{"Hermes may not read gemini unless i say so", "forbid_read", "hermes", "gemini", 1},
		}
		for _, tc := range cases {
			res := EvaluateRuleTypeahead(TypeaheadRequest{Input: tc.input, Space: "personal"})
			if res.Status != "card" || res.Card == nil || !res.Card.ReadyToSave {
				t.Fatalf("%q: expected readyToSave card, got status=%q reason=%q card=%+v", tc.input, res.Status, res.AbstainReason, res.Card)
			}
			if res.TemplateKind != tc.wantKind {
				t.Fatalf("%q: kind=%q, want %q", tc.input, res.TemplateKind, tc.wantKind)
			}
			if res.Card.Agent != tc.wantAgent {
				t.Fatalf("%q: agent=%q, want %q", tc.input, res.Card.Agent, tc.wantAgent)
			}
			if len(res.Card.Targets) == 0 || !strings.EqualFold(res.Card.Targets[0].Target, tc.wantTarget) {
				t.Fatalf("%q: targets=%+v, want %q", tc.input, res.Card.Targets, tc.wantTarget)
			}
			if len(res.Card.Conditions) != tc.wantConds {
				t.Fatalf("%q: conditions=%d (%+v), want %d", tc.input, len(res.Card.Conditions), res.Card.Conditions, tc.wantConds)
			}
			if tc.wantConds > 0 {
				hasQuorum := slices.ContainsFunc(res.Card.Conditions, func(c TypeaheadConditionHop) bool {
					return c.AttrKey == "quorum_signed" && c.AttrVal == "false"
				})
				if !hasQuorum {
					t.Fatalf("%q: expected quorum_signed=false approval hop, got %+v", tc.input, res.Card.Conditions)
				}
				if !slices.ContainsFunc(res.Card.SelfTests, func(s TypeaheadDryRunCheck) bool { return s.Verdict == "BLOCKED" }) ||
					!slices.ContainsFunc(res.Card.SelfTests, func(s TypeaheadDryRunCheck) bool { return s.Verdict == "ALLOWED" }) {
					t.Fatalf("%q: expected both BLOCKED and ALLOWED dry-run proofs, got %+v", tc.input, res.Card.SelfTests)
				}
			}
		}
	})

	t.Run("syntactic_role_highlights", func(t *testing.T) {
		res := EvaluateRuleTypeahead(TypeaheadRequest{Input: "if hermes reads gemini, i must give the approval", Space: "personal"})
		roleOf := func(sub string) string {
			for _, h := range res.Highlights {
				if strings.EqualFold(h.Text, sub) || strings.Contains(strings.ToLower(h.Text), strings.ToLower(sub)) {
					return h.Role
				}
			}
			return ""
		}
		if r := roleOf("hermes"); r != "who" {
			t.Fatalf("expected 'hermes' highlighted as 'who', got %q (%+v)", r, res.Highlights)
		}
		if r := roleOf("gemini"); r != "what" {
			t.Fatalf("expected patient 'gemini' highlighted as 'what' (NOT 'who'), got %q (%+v)", r, res.Highlights)
		}
		if r := roleOf("reads"); r != "what" {
			t.Fatalf("expected 'reads' highlighted as 'what', got %q (%+v)", r, res.Highlights)
		}
		if r := roleOf("approval"); r != "cond" {
			t.Fatalf("expected obligation 'approval' highlighted as 'cond', got %q (%+v)", r, res.Highlights)
		}
	})

	t.Run("incomplete_and_question_guards", func(t *testing.T) {
		for _, raw := range []string{
			"if hermes reads gemini",
			"Does Hermes have permission to read gemini?",
			"Can Hermes read gemini right now?",
		} {
			res := EvaluateRuleTypeahead(TypeaheadRequest{Input: raw, Space: "personal"})
			if res.Status != "abstained" {
				t.Fatalf("%q: expected abstained, got status=%q kind=%q", raw, res.Status, res.TemplateKind)
			}
		}
	})

	t.Run("rule_intent_ir_normalization_and_compile", func(t *testing.T) {
		raw := "make sure no bot ever peeks at my gemini files or secrets unless i personally approve first"
		res := EvaluateRuleTypeahead(TypeaheadRequest{
			Input: raw,
			Space: "personal",
			ExternalIR: &RuleIntentIR{
				IsRule:     true,
				ActionKind: "forbid_read",
				Agent:      "any bot",
				Targets: []RuleIntentTargetIR{
					{Target: "my Gemini files"},
					{Target: "my secrets"},
				},
				Conditions: []RuleIntentCondIR{
					{Kind: "quorum_signed", Connector: "Without", Target: "approval", Span: "unless i personally approve first"},
				},
			},
		})
		if res.Status != "card" || res.Card == nil || !res.Card.ReadyToSave {
			t.Fatalf("expected valid card from ExternalIR, got %+v", res)
		}
		if res.Card.Agent != "" {
			t.Fatalf("expected wildcard 'any bot' normalized to '', got %q", res.Card.Agent)
		}
		if len(res.Card.Targets) != 2 || res.Card.Targets[0].Target != "gemini" || res.Card.Targets[1].Kind != "forbid_door" || res.Card.Targets[1].Target != "ALL_SECRETS" {
			t.Fatalf("expected normalized dual targets (gemini + ALL_SECRETS), got %+v", res.Card.Targets)
		}
		if len(res.Card.Conditions) != 1 || res.Card.Conditions[0].AttrKey != "quorum_signed" {
			t.Fatalf("expected quorum_signed condition hop, got %+v", res.Card.Conditions)
		}
		if len(RuleIntentIRJSONSchemaBytes()) < 100 {
			t.Fatal("expected non-empty JSON Schema for RuleIntentIR")
		}
	})
}
