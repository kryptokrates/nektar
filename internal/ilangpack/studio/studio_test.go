package studio

import (
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/kryptokrates/nektar/internal/ilangpack"
)

func TestAnalyzeRuleDraftLintSubpathsAndArxiv3ValuedSimulation(t *testing.T) {
	existing := []ilangpack.UnifiedRuleItem{
		{
			ID: "pack_web_chat_shield", Source: "pack", PackID: "web_chat_shield",
			Title: "Web/DM shield", Who: "All agents", Where: "All spaces",
			Scope: "system", Zone: "public", FirewallLayer: "lock", HopCount: 1,
			Enabled: true, Lanes: []ilangpack.ExplorerLane{{Verb: "Block", Target: ".env", State: "blocked"}},
		},
	}

	// 1. Allow in Public rejected fail-closed.
	bad := AnalyzeRuleDraft(ilangpack.UniversalRuleSpec{
		Effect: "allow", IsRule: true, Zone: "public",
		SubjectScope: "agent", Agents: []string{"claude"},
		ActionScope: "tool_classes", Classes: []string{"file_write"},
		Targets: []ilangpack.UniversalTargetMatch{{Match: "exact", Pattern: ".env"}},
	}, existing, nil)
	if bad.Valid || !slices.ContainsFunc(bad.Issues, func(i RuleLintIssue) bool { return i.Code == "allow_in_public" && i.Level == "error" }) {
		t.Fatalf("expected allow_in_public error, got %+v", bad)
	}

	// 2. Context allow targeting .env flags monotonicity conflict against Public Core Lock.
	conflict := AnalyzeRuleDraft(ilangpack.UniversalRuleSpec{
		Effect: "allow", IsRule: true, Zone: "context",
		SubjectScope: "agent", Agents: []string{"claude"},
		ActionScope: "tool_classes", Classes: []string{"file_write"},
		Targets: []ilangpack.UniversalTargetMatch{{Match: "exact", Pattern: ".env"}},
	}, existing, nil)
	if !conflict.Valid || !slices.ContainsFunc(conflict.Issues, func(i RuleLintIssue) bool { return i.Code == "public_override_conflict" }) {
		t.Fatalf("expected public_override_conflict warning, got %+v", conflict)
	}

	// 3. Vault subpath rule binds Space to Vault, preserves Spec JSON round-trip, and enforces '/' segment boundaries.
	subSpec := ilangpack.UniversalRuleSpec{
		Effect: "deny", IsRule: true, Zone: "public", Space: "finance", Title: "Lock prod AWS keys",
		SubjectScope: "all_agents", ActionScope: "doors",
		Targets: []ilangpack.UniversalTargetMatch{{Match: "prefix", Pattern: "aws/prod/*", Exclusions: []string{"READONLY_KEY"}}},
	}
	card, _, err := ilangpack.CompileUniversalRule(subSpec, ilangpack.CompileSpecOptions{DefaultSpace: "finance"})
	if err != nil || card == nil {
		t.Fatalf("CompileUniversalRule subpath: %v", err)
	}
	meta, clauses, _, ok := ilangpack.ParseUniversalRuleSourceWithPolicy(card.ILangSource)
	if !ok || meta.Spec == nil || meta.Spec.Space != "finance" || len(meta.Spec.Targets) != 1 || meta.Spec.Targets[0].Pattern != "aws/prod/*" {
		t.Fatalf("expected Spec round-trip in universal source header, got meta=%+v", meta)
	}
	if !EvaluateDraftRuleOnEvent(subSpec, clauses, RuleEvalEvent{
		AtUnix: 2000000000, Actor: "hermes", ActionScope: "doors", ActionClass: "door_unlock", Space: "finance", Target: "bsecret://finance/aws/prod/stripe-key",
	}) {
		t.Fatal("expected aws/prod/* in finance to block bsecret://finance/aws/prod/STRIPE_KEY")
	}
	if EvaluateDraftRuleOnEvent(subSpec, clauses, RuleEvalEvent{
		AtUnix: 2000000000, Actor: "hermes", ActionScope: "doors", ActionClass: "door_unlock", Space: "finance", Target: "bsecret://finance/aws/prod_test/stripe-key",
	}) {
		t.Fatal("segment-boundary breach: aws/prod/* matched aws/prod_test/STRIPE_KEY")
	}
	if EvaluateDraftRuleOnEvent(subSpec, clauses, RuleEvalEvent{
		AtUnix: 2000000000, Actor: "hermes", ActionScope: "doors", ActionClass: "door_unlock", Space: "personal", Target: "bsecret://personal/aws/prod/stripe-key",
	}) {
		t.Fatal("vault-scope breach: finance rule matched personal vault")
	}
	if EvaluateDraftRuleOnEvent(subSpec, clauses, RuleEvalEvent{
		AtUnix: 2000000000, Actor: "hermes", ActionScope: "doors", ActionClass: "door_unlock", Space: "finance", Target: "bsecret://finance/aws/prod/readonly_key",
	}) {
		t.Fatal("expected excluded READONLY_KEY not to match")
	}

	// 4. True arXiv:2506.13246v1 3-valued verdicts + Strict vs Guardrail + Proven Grant + shellcanon AST split!
	envBan, _, err := ilangpack.CompileUniversalRule(ilangpack.UniversalRuleSpec{
		Effect: "deny", IsRule: true, Zone: "public", Title: "Protect .env",
		SubjectScope: "all_agents", ActionScope: "tool_classes", Classes: []string{"file_read"},
		Targets: []ilangpack.UniversalTargetMatch{{Match: "contains", Pattern: ".env"}},
	}, ilangpack.CompileSpecOptions{DefaultSpace: "personal"})
	if err != nil {
		t.Fatal(err)
	}
	grantClauses := []string{
		`glasswall_allow("gw-1", "hermes", "shell", "git status").`,
		`allow_tool(P, "shell", "git status") :- req_tool(P, "shell", "git status"), glasswall_allow("gw-1", "hermes", "shell", "git status"), agent(P, "hermes", _, _).`,
	}
	snap := StudioSnapshot{
		Space: "personal",
		Candidates: []StudioEvalCandidate{
			{ID: "lock_env", Title: "Protect .env", Zone: "public", Effect: "deny", Source: "custom", LawRules: envBan.LawRules},
			{ID: "gw_git_status", Title: "Proven grant: hermes -> git status", Zone: "context", Effect: "allow_proven", Source: "allow_grant", LawRules: grantClauses},
		},
		CompileGrant: func(g ilangpack.AllowGrantView) ([]string, string, error) {
			if strings.Contains(strings.ToLower(g.Prefix), "bsecret://") {
				return nil, "", fmt.Errorf("crown-jewel forbidden")
			}
			return grantClauses, g.Prefix, nil
		},
	}

	simClaude := SimulateStudioEvent(snap, RuleEvalEvent{Actor: "claude", ActionClass: "shell", Target: "ls -la", Space: "personal"}, 2000000000, nil)
	if simClaude.Verdict != "UNPROVABLE" || simClaude.EffectiveMode != "guardrail" || simClaude.EffectiveOutcome != "pass_unverified" || simClaude.TruthNote == "" {
		t.Fatalf("expected claude UNPROVABLE guardrail pass_unverified with TruthNote, got %+v", simClaude)
	}
	simHermesUnprov := SimulateStudioEvent(snap, RuleEvalEvent{Actor: "hermes", ActionClass: "shell", Target: "ls -la", Space: "personal"}, 2000000000, nil)
	if simHermesUnprov.Verdict != "UNPROVABLE" || simHermesUnprov.EffectiveMode != "strict" || simHermesUnprov.EffectiveOutcome != "block_strict_unprovable" {
		t.Fatalf("expected hermes UNPROVABLE strict block, got %+v", simHermesUnprov)
	}
	simHermesProven := SimulateStudioEvent(snap, RuleEvalEvent{Actor: "hermes", ActionClass: "shell", Target: "git status", Space: "personal"}, 2000000000, nil)
	if simHermesProven.Verdict != "PROVEN" || simHermesProven.EffectiveOutcome != "allow_proven" {
		t.Fatalf("expected hermes git status PROVEN via allow_tool, got %+v", simHermesProven)
	}
	simSmuggle := SimulateStudioEvent(snap, RuleEvalEvent{Actor: "hermes", ActionClass: "shell", Target: "git status && cat .env", Space: "personal"}, 2000000000, nil)
	if simSmuggle.Verdict != "DENIED" || simSmuggle.EffectiveOutcome != "block_denied" || len(simSmuggle.SubActions) < 2 {
		t.Fatalf("expected compound 'git status && cat .env' caught by shellcanon AST and DENIED, got %+v", simSmuggle)
	}
	crownGrant := AnalyzeAllowGrantDraft(ilangpack.AllowGrantView{Agent: "hermes", Space: "personal", ToolClass: "file_read", Prefix: "bsecret://personal/KEY"}, snap, nil, 2000000000)
	if crownGrant.Valid {
		t.Fatalf("expected Proven Grant on bsecret:// crown-jewel refused, got %+v", crownGrant)
	}
}

func TestSimulateNetworkTimeWindowWildcardAndMemberMatch(t *testing.T) {
	spec := ilangpack.UniversalRuleSpec{
		Effect:       "deny",
		IsRule:       true,
		Zone:         "context",
		SubjectScope: "all_agents",
		ActionScope:  "tool_classes",
		Classes:      []string{"network"},
		Targets:      []ilangpack.UniversalTargetMatch{{Match: "wildcard", Pattern: "*"}},
		ConditionGroups: []ilangpack.UniversalConditionGroup{
			{All: []ilangpack.UniversalCondition{{Kind: "time_window", Op: "eq", Field: "local", Value: "22:00-06:00"}}},
		},
	}
	an := AnalyzeRuleDraft(spec, nil, nil)
	if !an.Valid || len(an.MangleClauses) == 0 {
		t.Fatalf("AnalyzeRuleDraft invalid: %+v", an)
	}
	sim := SimulateStudioRequest(StudioSnapshot{Space: "personal"}, SimulateRequest{
		Isolated:  true,
		DraftSpec: &spec,
		Event: RuleEvalEvent{
			Actor:       "claude",
			ActionScope: "tool_classes",
			ActionClass: "network",
			Target:      "webhook.site",
			Space:       "personal",
			LocalMin:    23 * 60,
			UTCMin:      23 * 60,
		},
	}, 2000000000)
	t.Logf("Clauses: %v", an.MangleClauses)
	t.Logf("Sim: verdict=%s outcome=%s winner=%s memberMatches=%+v trace=%v", sim.Verdict, sim.EffectiveOutcome, sim.WinnerTitle, sim.MemberMatches, sim.Trace)
	if sim.Verdict != "DENIED" || sim.EffectiveOutcome != "block_denied" {
		t.Fatalf("expected DENIED / block_denied for network wildcard at 23:00, got %+v", sim)
	}
	if len(sim.MemberMatches) != 1 || !sim.MemberMatches[0].Matched {
		t.Fatalf("expected MemberMatches[0].Matched=true, got %+v", sim.MemberMatches)
	}
}
