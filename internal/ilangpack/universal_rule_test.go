package ilangpack

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestUniversalRuleSchemaDNFAndAgentAgeAllTools(t *testing.T) {
	rawSchema := UniversalRuleJSONSchemaBytes()
	if len(rawSchema) == 0 {
		t.Fatal("expected non-empty UniversalRuleSpec JSON schema")
	}
	meta, err := BuildSchemaMetadata()
	if err != nil {
		t.Fatalf("BuildSchemaMetadata: %v", err)
	}
	if meta.Version != UniversalRuleVersion || len(meta.ConditionKinds) != 6 {
		t.Fatalf("unexpected schema metadata: %+v", meta)
	}

	specJSON := `{
		"effect": "deny",
		"isRule": true,
		"zone": "context",
		"space": "",
		"title": "Block tool calls 10m after credential issued",
		"subjectScope": "all_agents",
		"agents": [],
		"actionScope": "all_agent_tools",
		"classes": [],
		"targets": [],
		"limitAmount": 0,
		"currency": "",
		"conditionGroups": [
			{"all": [{"kind": "agent_age", "negated": false, "op": "ge", "field": "", "value": "", "seconds": 600}]}
		]
	}`
	spec, hint, err := ParseAndValidateUniversalRuleJSON([]byte(specJSON))
	if err != nil {
		t.Fatalf("ParseAndValidateUniversalRuleJSON failed (hint=%q): %v", hint, err)
	}
	card, cHint, err := CompileUniversalRule(spec, CompileSpecOptions{DefaultSpace: "personal", Lang: "en"})
	if err != nil {
		t.Fatalf("CompileUniversalRule failed (hint=%q): %v", cHint, err)
	}
	if !card.ReadyToSave || card.Zone != "context" || len(card.LawRules) != 3 {
		t.Fatalf("unexpected compiled card: ready=%v zone=%q rules=%v", card.ReadyToSave, card.Zone, card.LawRules)
	}
	if len(card.SelfTests) < 3 {
		t.Fatalf("expected boundary self-tests (>=3), got %+v", card.SelfTests)
	}
	for _, st := range card.SelfTests {
		if strings.Contains(st.Label, "Credential issued") && st.Verdict != "BLOCKED" {
			t.Fatalf("expected BLOCKED at threshold, got %+v", st)
		}
		if strings.Contains(st.Label, "Before threshold") && st.Verdict != "ALLOWED" {
			t.Fatalf("expected ALLOWED before threshold, got %+v", st)
		}
		if strings.Contains(st.Label, "Human Owner") && st.Verdict != "ALLOWED" {
			t.Fatalf("expected human Owner ALLOWED, got %+v", st)
		}
	}

	// Every surface (including arity-3 forbid_door/3 matching live door_gate.go) blocks at 600s,
	// allows at 599s, and stays safe on clock skew (Now < IssuedAt).
	surfaces := []struct {
		req, goal string
	}{
		{`req_tool("a1", "shell", "ls")`, `forbid_tool("a1", "shell", "ls")`},
		{`req_tool("a1", "file_read", "README.md")`, `forbid_tool("a1", "file_read", "README.md")`},
		{`req_tool("a1", "file_write", "app.go")`, `forbid_tool("a1", "file_write", "app.go")`},
		{`req_tool("a1", "network", "https://example.org")`, `forbid_tool("a1", "network", "https://example.org")`},
		{`req_tool("a1", "mcp", "mcp__x__run")`, `forbid_tool("a1", "mcp", "mcp__x__run")`},
		{`req_memory_op("read", "a1", "personal", "frag#1")`, `forbid_memory_op("read", "a1", "personal", "frag#1")`},
		{`req_memory_op("write", "a1", "personal", "frag#1")`, `forbid_memory_op("write", "a1", "personal", "frag#1")`},
		{`req_memory_op("export", "a1", "personal", "frag#1")`, `forbid_memory_op("export", "a1", "personal", "frag#1")`},
		{`req_door_unlock("a1", "default", "STRIPE_KEY")`, `forbid_door("a1", "default", "STRIPE_KEY")`},
	}
	for _, sf := range surfaces {
		at600 := []string{sf.req, `agent("a1", "claude", 1999999400, 25)`, `agent_principal_type("a1", "Agent")`, `request_unix(2000000000)`}
		if !evalDryRunAtoms(card.LawRules, at600, sf.goal) {
			t.Fatalf("expected DENIED at 600s for %s; rules=%v", sf.goal, card.LawRules)
		}
		at599 := []string{sf.req, `agent("a1", "claude", 1999999401, 25)`, `agent_principal_type("a1", "Agent")`, `request_unix(2000000000)`}
		if evalDryRunAtoms(card.LawRules, at599, sf.goal) {
			t.Fatalf("expected ALLOWED at 599s for %s", sf.goal)
		}
		skew := []string{sf.req, `agent("a1", "claude", 2000000050, 25)`, `agent_principal_type("a1", "Agent")`, `request_unix(2000000000)`}
		if evalDryRunAtoms(card.LawRules, skew, sf.goal) {
			t.Fatalf("expected clock-skew safe (ALLOWED) when Now < IssuedAt for %s", sf.goal)
		}
	}

	// Ensure CompileDraftPreviewForScope keeps forbid_* at Tier 0 (lattice monotonicity).
	unit, explained, err := CompileDraftPreviewForScope("personal", "space", card.ILangSource, "en")
	if err != nil {
		t.Fatalf("CompileDraftPreviewForScope: %v", err)
	}
	if len(unit.LawBookRulesL0) != 3 || len(explained) != 3 || !strings.Contains(unit.LawBookRulesL0[0], "!context_allow_tool(") {
		t.Fatalf("unexpected scoped preview: L0=%v explained=%d", unit.LawBookRulesL0, len(explained))
	}

	// Context allow exception overrides reversible Context ban, NEVER locked Public base ban.
	allowCard, _, err := CompileUniversalRule(UniversalRuleSpec{
		Effect: "allow", IsRule: true, Zone: "context", SubjectScope: "agent", Agents: []string{"claude"},
		ActionScope: "tool_classes", Classes: []string{"shell"}, Targets: []UniversalTargetMatch{{Match: "exact", Pattern: "git status"}},
	}, CompileSpecOptions{DefaultSpace: "personal"})
	if err != nil {
		t.Fatalf("CompileUniversalRule allow exception: %v", err)
	}
	at600Git := []string{`req_tool("a1", "shell", "git status")`, `agent("a1", "claude", 1999999400, 25)`, `agent_principal_type("a1", "Agent")`, `request_unix(2000000000)`}
	if evalDryRunAtoms(append(append([]string(nil), card.LawRules...), allowCard.LawRules...), at600Git, `forbid_tool("a1", "shell", "git status")`) {
		t.Fatal("expected Context allow exception to override reversible Context ban")
	}
	pubCard, _, err := CompileUniversalRule(UniversalRuleSpec{
		Effect: "deny", IsRule: true, Zone: "public", SubjectScope: "all_agents",
		ActionScope:     "all_agent_tools",
		ConditionGroups: []UniversalConditionGroup{{All: []UniversalCondition{{Kind: "agent_age", Op: "ge", Seconds: 600}}}},
	}, CompileSpecOptions{DefaultSpace: "personal"})
	if err != nil {
		t.Fatalf("CompileUniversalRule public ban: %v", err)
	}
	if !evalDryRunAtoms(append(append([]string(nil), pubCard.LawRules...), allowCard.LawRules...), at600Git, `forbid_tool("a1", "shell", "git status")`) {
		t.Fatal("SECURITY FAILURE: Context allow exception bypassed locked Public base ban")
	}
}

func TestUniversalRuleDNFMixedBooleanSubRuleAndABoxFragments(t *testing.T) {
	// (agent_age >= 600 AND untrusted_channel) OR (fragment_tag == "medical" AND NOT quorum_signed) OR @risky_bot
	spec := UniversalRuleSpec{
		Effect:       "deny",
		IsRule:       true,
		Zone:         "public",
		SubjectScope: "all_agents",
		ActionScope:  "memory_ops",
		Classes:      []string{"memory_read", "memory_export"},
		ConditionGroups: []UniversalConditionGroup{
			{All: []UniversalCondition{
				{Kind: "agent_age", Op: "ge", Seconds: 600},
				{Kind: "runtime_state", Op: "eq", Field: "untrusted_channel", Value: "true"},
			}},
			{All: []UniversalCondition{
				{Kind: "fragment_attr", Op: "eq", Field: "tag", Value: "medical"},
				{Kind: "runtime_state", Negated: true, Op: "eq", Field: "quorum_signed", Value: "true"},
			}},
			{All: []UniversalCondition{
				{Kind: "sub_rule", Op: "eq", Value: "risky-bot"},
			}},
		},
	}
	card, _, err := CompileUniversalRule(spec, CompileSpecOptions{
		DefaultSpace:   "health",
		SourceFragment: &SourceFragmentRef{Space: "health", Seq: 7, HDP: strings.Repeat("a", 64)},
	})
	if err != nil {
		t.Fatalf("CompileUniversalRule DNF: %v", err)
	}
	// Ensure ABox fragment_tag/3 (NOT spoofable req_fragment_tag) is emitted.
	if strings.Contains(card.ILangSource, "req_fragment") {
		t.Fatalf("SECURITY FAILURE: rule emitted spoofable req_fragment predicate: %s", card.ILangSource)
	}
	base := []string{
		`req_memory_op("read", "web", "health", "health#1")`,
		`agent_principal_type("web", "Agent")`,
		`law_source_fragment("health", 7, "` + strings.Repeat("a", 64) + `")`,
		`fragment("health", 1, "context", "health", "owner", "false", 1700000000)`,
		`fragment_tag("health", 1, "medical")`,
	}
	// Branch 2 fires when medical tag + NOT quorum_signed.
	if !evalDryRunAtoms(card.LawRules, base, `forbid_memory_op("read", "web", "health", "health#1")`) {
		t.Fatalf("expected DNF branch 2 (medical AND NOT quorum_signed) to fire; rules=%v", card.LawRules)
	}
	// When quorum_signed="true", branch 2 stays silent (and branch 1/3 don't fire).
	withQuorum := append(append([]string(nil), base...), `runtime_ctx("quorum_signed", "true")`)
	if evalDryRunAtoms(card.LawRules, withQuorum, `forbid_memory_op("read", "web", "health", "health#1")`) {
		t.Fatal("expected quorum_signed=true to satisfy branch 2 negation and stay ALLOWED")
	}
	// Branch 3 fires on sub_rule_risky_bot(Actor).
	withSub := append(append([]string(nil), withQuorum...), `sub_rule_risky_bot("web")`)
	if !evalDryRunAtoms(card.LawRules, withSub, `forbid_memory_op("read", "web", "health", "health#1")`) {
		t.Fatal("expected DNF branch 3 (@risky_bot) to fire")
	}
}

func TestUniversalRuleRejectsBadJSONAndSemanticErrorsWithFixHint(t *testing.T) {
	badKey := `{"effect":"deny","isRule":true,"zone":"context","space":"","title":"x","subjectScope":"all_agents","agents":[],"actionScope":"all_agent_tools","classes":[],"targets":[],"limitAmount":0,"currency":"","conditionGroups":[],"extra":true}`
	if _, hint, err := ParseAndValidateUniversalRuleJSON([]byte(badKey)); err == nil || hint == "" {
		t.Fatalf("expected rejection with fixHint on extra key, got err=%v hint=%q", err, hint)
	}
	badAge := `{"effect":"deny","isRule":true,"zone":"context","space":"","title":"x","subjectScope":"all_agents","agents":[],"actionScope":"all_agent_tools","classes":[],"targets":[],"limitAmount":0,"currency":"","conditionGroups":[{"all":[{"kind":"agent_age","negated":false,"op":"ge","field":"","value":"","seconds":0}]}]}`
	if _, hint, err := ParseAndValidateUniversalRuleJSON([]byte(badAge)); err == nil || !strings.Contains(hint, "600") {
		t.Fatalf("expected semantic error with 600 hint, got err=%v hint=%q", err, hint)
	}
	// Fast-path + guided spec checks.
	if res := EvaluateRuleTypeahead(TypeaheadRequest{Input: "block rm -rf"}); res.Status != "card" || res.Card == nil {
		t.Fatalf("expected fast-path card, got %+v", res)
	}
	if res := EvaluateRuleTypeahead(TypeaheadRequest{Input: "if an agent registered 10 min ago, then block all tool calls"}); res.Status != "abstained" || !res.NeedsUpgrade {
		t.Fatalf("expected abstention with NeedsUpgrade, got %+v", res)
	}
	raw, _ := json.Marshal(UniversalRuleSpec{
		Effect: "deny", IsRule: true, Zone: "context", SubjectScope: "all_agents", ActionScope: "all_agent_tools",
	})
	var cp UniversalRuleSpec
	_ = json.Unmarshal(raw, &cp)
	if res := EvaluateRuleTypeahead(TypeaheadRequest{Spec: &cp}); res.Status != "card" || res.Card == nil {
		t.Fatalf("expected guided spec card, got %+v", res)
	}
}

func TestUniversalRuleFieldAndCurrencyEnumsEnforced(t *testing.T) {
	var schemaMap map[string]any
	if err := json.Unmarshal(UniversalRuleJSONSchemaBytes(), &schemaMap); err != nil {
		t.Fatalf("unmarshal schema: %v", err)
	}
	props := schemaMap["properties"].(map[string]any)
	curEnum := props["currency"].(map[string]any)["enum"].([]any)
	if len(curEnum) != 1+len(UniversalCurrencies) || curEnum[0] != "" {
		t.Fatalf("expected currency enum with empty string + UniversalCurrencies, got %v", curEnum)
	}
	fieldEnum := props["conditionGroups"].(map[string]any)["items"].(map[string]any)["properties"].(map[string]any)["all"].(map[string]any)["items"].(map[string]any)["properties"].(map[string]any)["field"].(map[string]any)["enum"].([]any)
	if len(fieldEnum) != len(UniversalConditionFields) || fieldEnum[0] != "" {
		t.Fatalf("expected condition field enum matching UniversalConditionFields, got %v", fieldEnum)
	}

	// Reject hallucinated field value ("channel_trust") at schema level.
	badField := `{"effect":"deny","isRule":true,"zone":"context","space":"","title":"x","subjectScope":"all_agents","agents":[],"actionScope":"all_agent_tools","classes":[],"targets":[],"limitAmount":0,"currency":"","conditionGroups":[{"all":[{"kind":"agent_age","negated":false,"op":"lt","field":"channel_trust","value":"untrusted","seconds":600}]}]}`
	if _, hint, err := ParseAndValidateUniversalRuleJSON([]byte(badField)); err == nil || hint == "" {
		t.Fatalf("expected enum rejection on channel_trust, got err=%v hint=%q", err, hint)
	}

	// Reject valid enum field paired with wrong kind (agent_age + untrusted_channel) at semantic level.
	wrongKindField := `{"effect":"deny","isRule":true,"zone":"context","space":"","title":"x","subjectScope":"all_agents","agents":[],"actionScope":"all_agent_tools","classes":[],"targets":[],"limitAmount":0,"currency":"","conditionGroups":[{"all":[{"kind":"agent_age","negated":false,"op":"ge","field":"untrusted_channel","value":"","seconds":600}]}]}`
	if _, hint, err := ParseAndValidateUniversalRuleJSON([]byte(wrongKindField)); err == nil || !strings.Contains(hint, "empty") {
		t.Fatalf("expected semantic rejection on agent_age + non-empty field, got err=%v hint=%q", err, hint)
	}

	// Reject unknown sub_rule non-empty field.
	if _, hint, err := ValidateUniversalRuleSpec(UniversalRuleSpec{
		Effect: "deny", IsRule: true, Zone: "context", SubjectScope: "all_agents", ActionScope: "all_agent_tools",
		ConditionGroups: []UniversalConditionGroup{{All: []UniversalCondition{{Kind: "sub_rule", Op: "eq", Field: "tag", Value: "risky"}}}},
	}); err == nil || !strings.Contains(hint, "empty") {
		t.Fatalf("expected semantic rejection on sub_rule + non-empty field, got err=%v hint=%q", err, hint)
	}

	// Reject invalid currency at both JSON schema and Go validator levels.
	badCur := `{"effect":"deny","isRule":true,"zone":"context","space":"","title":"x","subjectScope":"all_agents","agents":[],"actionScope":"spend","classes":[],"targets":[],"limitAmount":500,"currency":"doge","conditionGroups":[]}`
	if _, hint, err := ParseAndValidateUniversalRuleJSON([]byte(badCur)); err == nil || hint == "" {
		t.Fatalf("expected enum rejection on invalid currency doge, got err=%v hint=%q", err, hint)
	}
	if _, hint, err := ValidateUniversalRuleSpec(UniversalRuleSpec{
		Effect: "deny", IsRule: true, Zone: "context", SubjectScope: "all_agents", ActionScope: "spend", LimitAmount: 500, Currency: "doge",
	}); err == nil || !strings.Contains(hint, "sats") {
		t.Fatalf("expected Go validator rejection on invalid currency doge, got err=%v hint=%q", err, hint)
	}

	// Valid empty currency for spend defaults cleanly to sats; valid DNF condition passes.
	okSpend, _, err := ValidateUniversalRuleSpec(UniversalRuleSpec{
		Effect: "deny", IsRule: true, Zone: "context", SubjectScope: "all_agents", ActionScope: "spend", LimitAmount: 500,
	})
	if err != nil || okSpend.Currency != "sats" {
		t.Fatalf("expected spend default currency sats, got %+v err=%v", okSpend, err)
	}
}

func TestUniversalRuleFragmentTagSpaceIsolation(t *testing.T) {
	card, hint, err := CompileUniversalRule(UniversalRuleSpec{
		Effect: "deny", IsRule: true, Zone: "context", Space: "hermes-mcp-smoke",
		SubjectScope: "all_agents", ActionScope: "memory_ops", Classes: []string{"memory_read"},
		ConditionGroups: []UniversalConditionGroup{
			{All: []UniversalCondition{{Kind: "fragment_attr", Op: "eq", Field: "tag", Value: "medical"}}},
			{All: []UniversalCondition{{Kind: "fragment_attr", Op: "ge", Field: "created_age_sec", Seconds: 60}}},
		},
	}, CompileSpecOptions{DefaultSpace: "personal"})
	if err != nil {
		t.Fatalf("CompileUniversalRule failed (hint=%q): %v", hint, err)
	}
	if len(card.LawRules) != 2 {
		t.Fatalf("expected 2 DNF clauses, got %v", card.LawRules)
	}
	if !strings.Contains(card.LawRules[0], `fragment_tag("hermes-mcp-smoke", _, "medical")`) {
		t.Fatalf("expected Space literal bound on fragment_tag, got %s", card.LawRules[0])
	}
	if !strings.Contains(card.LawRules[1], `fragment("hermes-mcp-smoke", _, _, _, _, _, FragCreated)`) {
		t.Fatalf("expected Space literal bound on fragment created_age_sec, got %s", card.LawRules[1])
	}

	otherSpaceTag := []string{
		`req_memory_op("read", "a1", "hermes-mcp-smoke", "frag#1")`,
		`agent_principal_type("a1", "Agent")`,
		`fragment_tag("other-space", 1, "medical")`,
		`fragment("other-space", 1, "context", "general", "human", "false", 1999999000)`,
		`request_unix(2000000000)`,
	}
	if evalDryRunAtoms(card.LawRules, otherSpaceTag, `forbid_memory_op("read", "a1", "hermes-mcp-smoke", "frag#1")`) {
		t.Fatal("tag/age in other-space must NOT trigger space-scoped rule for hermes-mcp-smoke")
	}

	sameSpaceTag := append(append([]string(nil), otherSpaceTag...), `fragment_tag("hermes-mcp-smoke", 1, "medical")`)
	if !evalDryRunAtoms(card.LawRules, sameSpaceTag, `forbid_memory_op("read", "a1", "hermes-mcp-smoke", "frag#1")`) {
		t.Fatal("matching tag in hermes-mcp-smoke MUST trigger forbid_memory_op")
	}
}

func TestUniversalRuleTimeWindowAndFastPath(t *testing.T) {
	// 1. Exact user phrasing (incl. "tools calls") compiles in fast-path with zero AI.
	fp, ok := TryFastPathRuleSpec("between 10:00 and 14:00, block all tools calls", "personal")
	if !ok {
		t.Fatal("expected fast-path match for 'between 10:00 and 14:00, block all tools calls'")
	}
	card, hint, err := CompileUniversalRule(fp, CompileSpecOptions{DefaultSpace: "personal"})
	if err != nil || !card.ReadyToSave {
		t.Fatalf("CompileUniversalRule failed (hint=%q): %v", hint, err)
	}
	if len(card.SelfTests) < 3 || card.SelfTests[0].Verdict != "BLOCKED" || card.SelfTests[1].Verdict != "ALLOWED" {
		t.Fatalf("unexpected time_window self-tests: %+v", card.SelfTests)
	}
	checkMin := func(rules []string, pred string, min int) bool {
		return evalDryRunAtoms(rules, []string{
			`req_tool("a1", "shell", "ls")`,
			`agent_principal_type("a1", "Agent")`,
			pred + "(" + itoaSimple(min) + ")",
		}, `forbid_tool("a1", "shell", "ls")`)
	}
	if !checkMin(card.LawRules, "request_local_minute", 600) || !checkMin(card.LawRules, "request_local_minute", 839) {
		t.Fatalf("expected 10:00 and 13:59 BLOCKED: %v", card.LawRules)
	}
	if checkMin(card.LawRules, "request_local_minute", 599) || checkMin(card.LawRules, "request_local_minute", 840) {
		t.Fatalf("expected 09:59 and 14:00 ALLOWED: %v", card.LawRules)
	}

	// 2. Overnight UTC window (22:00-06:00) splits cleanly into DNF OR clauses.
	ovCard, ovHint, err := CompileUniversalRule(UniversalRuleSpec{
		Effect: "deny", IsRule: true, Zone: "context",
		SubjectScope: "all_agents", ActionScope: "tool_classes", Classes: []string{"shell"},
		ConditionGroups: []UniversalConditionGroup{
			{All: []UniversalCondition{{Kind: "time_window", Op: "eq", Field: "utc", Value: "22:00-06:00"}}},
		},
	}, CompileSpecOptions{DefaultSpace: "personal"})
	if err != nil {
		t.Fatalf("overnight CompileUniversalRule failed (hint=%q): %v", ovHint, err)
	}
	if !checkMin(ovCard.LawRules, "request_utc_minute", 23*60) || !checkMin(ovCard.LawRules, "request_utc_minute", 5*60+59) {
		t.Fatalf("expected 23:00 and 05:59 UTC BLOCKED: %v", ovCard.LawRules)
	}
	if checkMin(ovCard.LawRules, "request_utc_minute", 12*60) || checkMin(ovCard.LawRules, "request_utc_minute", 6*60) {
		t.Fatalf("expected 12:00 and 06:00 UTC ALLOWED: %v", ovCard.LawRules)
	}

	// 3. Invalid time range rejected with plain-English fixHint.
	if _, h, err := ValidateUniversalRuleSpec(UniversalRuleSpec{
		Effect: "deny", IsRule: true, Zone: "context", SubjectScope: "all_agents", ActionScope: "all_agent_tools",
		ConditionGroups: []UniversalConditionGroup{{All: []UniversalCondition{{Kind: "time_window", Op: "eq", Field: "local", Value: "25:00-10:00"}}}},
	}); err == nil || !strings.Contains(h, "10:00-14:00") {
		t.Fatalf("expected invalid time_window rejection with HH:MM-HH:MM hint, got err=%v hint=%q", err, h)
	}
}

func itoaSimple(v int) string {
	b, _ := json.Marshal(v)
	return string(b)
}

func TestFirewallRuleSortingBuildingBlocksAndCleanTitles(t *testing.T) {
	items := BuildUnifiedRulesOverviewFrom(OverviewBuildInput{
		ActiveSpace: "project/nektar",
		Packs: []PackSpec{
			{ID: "soul_baseline", Label: "Protect core instructions"},
			{ID: "web_chat_shield", Label: "Web & chat prompt shield"},
		},
		InstalledPacks: map[string]bool{"web_chat_shield": true},
		Custom: []OwnerCustomRule{
			{
				RuleID: "crule_funds", TargetShard: "safety", Scope: "system",
				TemplateKind: "forbid_network", TargetPattern: "*", Prose: "please block browsing when i have no funds",
				ILangSource: "# @chain_hop:1|When|When|no funds|chain_hop_1|no_funds\n::RULE{head:forbid_tool(Actor, \"network\", Target)|if:chain_cond(Actor, \"chain_hop_1\", \"no_funds\"), req_tool(Actor, \"network\", Target)|by:owner_confirmed|conf:confirmed}",
			},
			{
				RuleID: "crule_hook", TargetShard: "project/nektar", Scope: "space", Agent: "hermes",
				TemplateKind: "forbid_network", TargetPattern: "webhook.site",
				Prose: "If Hermes (reads .env or reads .ssh/) and visits webhook.site, block it in project/nektar",
				ILangSource: "# @chain_hop:1|If|If any of|.env / .ssh/|chain_hop_1|read_dot_env\n# @chain_branch:1|Reads|.env|chain_hop_1|read_dot_env\n# @chain_branch:1|Reads|.ssh/|chain_hop_1|read_dot_ssh\n::RULE{head:forbid_tool(Actor, \"network\", Target)|if:chain_cond(Actor, \"chain_hop_1\", \"read_dot_env\"), req_tool(Actor, \"network\", Target), :string:contains(Target, \"webhook.site\")|by:owner_confirmed|conf:confirmed}",
			},
			{
				RuleID: "crule_env", TargetShard: "project/nektar", Scope: "space",
				TemplateKind: "forbid_read", TargetPattern: ".env", Prose: "Block reading .env in project/nektar",
				ILangSource: "::BOUNDARY{id:NO_READ_ENV|never:env|tool:file_read|target_contains:.env|by:owner_confirmed|conf:confirmed}",
			},
		},
	})

	if len(items) != 5 {
		t.Fatalf("expected 5 items, got %d", len(items))
	}
	// First item must be active lock pack; last item must be disabled pack; crule_hook must immediately follow its base rule crule_env.
	if items[0].ID != "pack_web_chat_shield" || items[0].FirewallLayer != "lock" {
		t.Fatalf("expected enabled lock pack first, got %+v", items[0])
	}
	if items[len(items)-1].ID != "pack_soul_baseline" || items[len(items)-1].FirewallLayer != "off" {
		t.Fatalf("expected disabled pack at bottom, got %+v", items[len(items)-1])
	}
	envIdx, hookIdx := -1, -1
	for i, it := range items {
		if strings.Contains(it.Title, "When When") || strings.Contains(it.Title, "If If") || strings.Contains(it.Title, "*") {
			t.Fatalf("expected human clean title without repeated prefix or wildcard *, got %q (%s)", it.Title, it.ID)
		}
		if it.ID == "crule_env" {
			envIdx = i
		}
		if it.ID == "crule_hook" {
			hookIdx = i
		}
	}
	if envIdx < 0 || hookIdx != envIdx+1 {
		t.Fatalf("expected dependent rule crule_hook directly after base rule crule_env (aufbauend order), got envIdx=%d hookIdx=%d order=%v", envIdx, hookIdx, []string{items[0].ID, items[1].ID, items[2].ID, items[3].ID, items[4].ID})
	}
}
