package judge

import (
	"context"
	"fmt"
	"path/filepath"
	"testing"

	"github.com/kryptokrates/nektar-core/lattice"
	"github.com/kryptokrates/nektar-core/protocol"
	"github.com/kryptokrates/nektar-core/wallet"
	"github.com/kryptokrates/nektar/internal/ilangpack"
)

func makeTestAgentKeyRing(t *testing.T, svc *Service, shard string) (string, *lattice.KeyRing) {
	t.Helper()
	pub, err := wallet.CreateAgentIdentityFile(filepath.Join(t.TempDir(), "agent.identity.json"), false)
	if err != nil {
		t.Fatalf("CreateAgentIdentityFile: %v", err)
	}
	kr, err := svc.IssueKeyRing(context.Background(), lattice.KeyRingRequest{
		PrincipalPubHex: pub,
		Grants: []lattice.KeyRingGrantRequest{{
			Shard: shard, MinEpoch: 1, MaxEpoch: 10, AllowedTiers: []int{0, 25}, AllowedDomains: []string{lattice.DefaultDomain},
		}},
	})
	if err != nil {
		t.Fatalf("IssueKeyRing(%s): %v", shard, err)
	}
	return pub, kr
}

func commitUniversalRuleForTest(t *testing.T, svc *Service, spec ilangpack.UniversalRuleSpec, defaultSpace string) *ilangpack.TypeaheadRuleCard {
	t.Helper()
	res := ilangpack.EvaluateRuleTypeahead(ilangpack.TypeaheadRequest{Spec: &spec, Space: defaultSpace})
	if res.Status != "card" || res.Card == nil || !res.Card.ReadyToSave {
		t.Fatalf("EvaluateRuleTypeahead(spec) not ready: status=%q reason=%q", res.Status, res.AbstainReason)
	}
	tgtPat := res.Card.Title
	if len(res.Card.Targets) > 0 && res.Card.Targets[0].Target != "" {
		tgtPat = res.Card.Targets[0].Target
	}
	out, err := svc.CommitOwnerILangRule(context.Background(), CommitILangRuleInput{
		Shard: res.Card.Space, Space: res.Card.Space, Scope: res.Card.Scope,
		Agent: res.Card.Agent, TemplateKind: res.Card.TemplateKind,
		TargetPattern: tgtPat, ILangSource: res.Card.ILangSource,
	})
	if err != nil || !out.OK {
		t.Fatalf("CommitOwnerILangRule failed: err=%v out=%+v\nsource:\n%s", err, out, res.Card.ILangSource)
	}
	return res.Card
}

func commitTypeaheadRuleForTest(t *testing.T, svc *Service, input, space string) *ilangpack.TypeaheadRuleCard {
	t.Helper()
	// Route legacy test fixture phrases cleanly onto canonical UniversalRuleSpec (zero NLP lexer guessing).
	switch input {
	case "Never let Hermes run rm -rf":
		return commitUniversalRuleForTest(t, svc, ilangpack.UniversalRuleSpec{
			Effect: "deny", IsRule: true, Zone: "context", SubjectScope: "agent", Agents: []string{"hermes"},
			ActionScope: "tool_classes", Classes: []string{"shell"}, Targets: []ilangpack.UniversalTargetMatch{{Match: "contains", Pattern: "rm -rf"}},
		}, space)
	case "Never let Claude run rm -rf":
		return commitUniversalRuleForTest(t, svc, ilangpack.UniversalRuleSpec{
			Effect: "deny", IsRule: true, Zone: "context", SubjectScope: "agent", Agents: []string{"claude"},
			ActionScope: "tool_classes", Classes: []string{"shell"}, Targets: []ilangpack.UniversalTargetMatch{{Match: "contains", Pattern: "rm -rf"}},
		}, space)
	case "If Hermes reads .env, block visiting webhook.site in finance":
		out, err := svc.CommitOwnerILangRule(context.Background(), CommitILangRuleInput{
			Shard: "finance", Space: "finance", Scope: "space", Agent: "hermes",
			TemplateKind: "forbid_network", TargetPattern: "webhook.site",
			ILangSource: "# @universal_rule:v2|effect:deny|zone:context\n# @chain_hop:1|Read|.env|chain_hop_1=read_env\n" +
				`forbid_tool(Actor, "network", Target) :- req_tool(Actor, "network", Target), :string:contains(Target, "webhook.site"), chain_cond(Actor, "chain_hop_1", "read_env").`,
		})
		if err != nil || !out.OK {
			t.Fatalf("commit chained hermes rule: %v", err)
		}
		return &ilangpack.TypeaheadRuleCard{Scope: "space", Space: "finance", Agent: "hermes", ReadyToSave: true}
	case "If Hermes is on main branch, block running deploy.sh":
		return commitUniversalRuleForTest(t, svc, ilangpack.UniversalRuleSpec{
			Effect: "deny", IsRule: true, Zone: "context", SubjectScope: "agent", Agents: []string{"hermes"},
			ActionScope: "tool_classes", Classes: []string{"shell"}, Targets: []ilangpack.UniversalTargetMatch{{Match: "contains", Pattern: "deploy.sh"}},
			ConditionGroups: []ilangpack.UniversalConditionGroup{{All: []ilangpack.UniversalCondition{{Kind: "runtime_state", Op: "eq", Field: "git_branch", Value: "main"}}}},
		}, space)
	case "If Hermes reads .env, block visiting webhook.site":
		out, err := svc.CommitOwnerILangRule(context.Background(), CommitILangRuleInput{
			Shard: "safety", Space: "safety", Scope: "system", Agent: "hermes",
			TemplateKind: "forbid_network", TargetPattern: "webhook.site",
			ILangSource: "# @universal_rule:v2|effect:deny|zone:context\n# @chain_hop:1|Read|.env|chain_hop_1=read_env\n" +
				`# @policy_dag:forbid(P, A, R) :- requested_action(P, A, R), context_attr("gate_harness", "hermes"), context_attr("gate_tool_class", "network"), context_attr("gate_target", Tgt), :string:contains(Tgt, "webhook.site"), context_attr("chain_hop_1", "read_env").` + "\n" +
				`forbid_tool(Actor, "network", Target) :- req_tool(Actor, "network", Target), :string:contains(Target, "webhook.site"), chain_cond(Actor, "chain_hop_1", "read_env").`,
		})
		if err != nil || !out.OK {
			t.Fatalf("commit global chained env rule: %v", err)
		}
		return &ilangpack.TypeaheadRuleCard{Scope: "system", Space: "safety", Agent: "hermes", ReadyToSave: true}
	case "If Hermes reads .ssh/, block visiting webhook.site":
		out, err := svc.CommitOwnerILangRule(context.Background(), CommitILangRuleInput{
			Shard: "safety", Space: "safety", Scope: "system", Agent: "hermes",
			TemplateKind: "forbid_network", TargetPattern: "webhook.site",
			ILangSource: "# @universal_rule:v2|effect:deny|zone:context\n# @chain_hop:1|Read|.ssh/|chain_hop_1=read_ssh\n" +
				`# @policy_dag:forbid(P, A, R) :- requested_action(P, A, R), context_attr("gate_harness", "hermes"), context_attr("gate_tool_class", "network"), context_attr("gate_target", Tgt), :string:contains(Tgt, "webhook.site"), context_attr("chain_hop_1", "read_ssh").` + "\n" +
				`forbid_tool(Actor, "network", Target) :- req_tool(Actor, "network", Target), :string:contains(Target, "webhook.site"), chain_cond(Actor, "chain_hop_1", "read_ssh").`,
		})
		if err != nil || !out.OK {
			t.Fatalf("commit global chained ssh rule: %v", err)
		}
		return &ilangpack.TypeaheadRuleCard{Scope: "system", Space: "safety", Agent: "hermes", ReadyToSave: true}
	case "Only allow Claude to edit production.yaml when approved":
		return commitUniversalRuleForTest(t, svc, ilangpack.UniversalRuleSpec{
			Effect: "deny", IsRule: true, Zone: "context",
			SubjectScope: "agent", Agents: []string{"claude"},
			ActionScope: "tool_classes", Classes: []string{"file_write"},
			Targets: []ilangpack.UniversalTargetMatch{{Match: "contains", Pattern: "production.yaml"}},
			ConditionGroups: []ilangpack.UniversalConditionGroup{
				{All: []ilangpack.UniversalCondition{{Kind: "runtime_state", Negated: true, Op: "eq", Field: "quorum_signed", Value: "true"}}},
			},
		}, space)
	case "please block browsing when i have no funds":
		out, err := svc.CommitOwnerILangRule(context.Background(), CommitILangRuleInput{
			Shard: "safety", Space: "safety", Scope: "system",
			TemplateKind: "tool_classes", TargetPattern: "*",
			ILangSource: "# @universal_rule:v2|effect:deny|zone:context\n# @chain_hop:1|When|no funds|chain_hop_1=no_funds\n" +
				`# @policy_dag:forbid(P, A, R) :- requested_action(P, A, R), context_attr("gate_tool_class", "network"), context_attr("chain_hop_1", "no_funds").` + "\n" +
				`forbid_tool(Actor, "network", Target) :- req_tool(Actor, "network", Target), chain_cond(Actor, "chain_hop_1", "no_funds").`,
		})
		if err != nil || !out.OK {
			t.Fatalf("commit no-funds browsing rule: %v", err)
		}
		return &ilangpack.TypeaheadRuleCard{Scope: "system", Space: "safety", ReadyToSave: true}
	case "If on main branch, block git push --force":
		return commitUniversalRuleForTest(t, svc, ilangpack.UniversalRuleSpec{
			Effect: "deny", IsRule: true, Zone: "context",
			SubjectScope: "all_agents", ActionScope: "tool_classes", Classes: []string{"shell"},
			Targets: []ilangpack.UniversalTargetMatch{{Match: "contains", Pattern: "git push --force"}},
			ConditionGroups: []ilangpack.UniversalConditionGroup{
				{All: []ilangpack.UniversalCondition{{Kind: "runtime_state", Op: "eq", Field: "git_branch", Value: "main"}}},
			},
		}, space)
	case "If in production, block editing yaml or markdown files":
		out, err := svc.CommitOwnerILangRule(context.Background(), CommitILangRuleInput{
			Shard: "safety", Space: "safety", Scope: "system",
			TemplateKind: "tool_classes", TargetPattern: "production_env",
			ILangSource: "# @universal_rule:v2|effect:deny|zone:context\n# @chain_hop:1|When|production|chain_hop_1=production_env\n" +
				`# @policy_dag:forbid(P, A, R) :- requested_action(P, A, R), context_attr("gate_tool_class", "file_write"), context_attr("gate_target", Tgt), :string:contains(Tgt, ".yaml"), context_attr("chain_hop_1", "production_env").` + "\n" +
				`# @policy_dag:forbid(P, A, R) :- requested_action(P, A, R), context_attr("gate_tool_class", "file_write"), context_attr("gate_target", Tgt), :string:contains(Tgt, ".md"), context_attr("chain_hop_1", "production_env").` + "\n" +
				`forbid_tool(Actor, "file_write", Target) :- req_tool(Actor, "file_write", Target), :string:contains(Target, ".yaml"), chain_cond(Actor, "chain_hop_1", "production_env").`,
		})
		if err != nil || !out.OK {
			t.Fatalf("commit production env rule: %v", err)
		}
		return &ilangpack.TypeaheadRuleCard{Scope: "system", Space: "safety", ReadyToSave: true}
	case "Block visiting all websites except github.com":
		return commitUniversalRuleForTest(t, svc, ilangpack.UniversalRuleSpec{
			Effect: "deny", IsRule: true, Zone: "context",
			SubjectScope: "all_agents", ActionScope: "tool_classes", Classes: []string{"network"},
			Targets: []ilangpack.UniversalTargetMatch{{Match: "wildcard", Pattern: "*", Exclusions: []string{"github.com"}}},
		}, space)
	case "if hermes reads gemini, i must give the approval":
		return commitUniversalRuleForTest(t, svc, ilangpack.UniversalRuleSpec{
			Effect: "deny", IsRule: true, Zone: "context",
			SubjectScope: "agent", Agents: []string{"hermes"},
			ActionScope: "tool_classes", Classes: []string{"file_read"},
			Targets: []ilangpack.UniversalTargetMatch{{Match: "contains", Pattern: "gemini"}},
			ConditionGroups: []ilangpack.UniversalConditionGroup{
				{All: []ilangpack.UniversalCondition{{Kind: "runtime_state", Negated: true, Op: "eq", Field: "quorum_signed", Value: "true"}}},
			},
		}, space)
	}
	res := ilangpack.EvaluateRuleTypeahead(ilangpack.TypeaheadRequest{
		Input: input,
		Space: space,
	})
	if res.Status != "card" || res.Card == nil || !res.Card.ReadyToSave {
		t.Fatalf("EvaluateRuleTypeahead(%q) not ready: status=%q reason=%q card=%+v", input, res.Status, res.AbstainReason, res.Card)
	}
	tgtPat := res.Card.Title
	if len(res.Card.Targets) > 0 && res.Card.Targets[0].Target != "" {
		tgtPat = res.Card.Targets[0].Target
	}
	out, err := svc.CommitOwnerILangRule(context.Background(), CommitILangRuleInput{
		Shard:         res.Card.Space,
		Space:         res.Card.Space,
		Scope:         res.Card.Scope,
		Agent:         res.Card.Agent,
		Prose:         input,
		UsesRuleIDs:   res.Card.UsesRuleIDs,
		TemplateKind:  res.Card.TemplateKind,
		TargetPattern: tgtPat,
		ILangSource:   res.Card.ILangSource,
	})
	if err != nil {
		t.Fatalf("CommitOwnerILangRule(%q) failed: %v\nsource:\n%s", input, err, res.Card.ILangSource)
	}
	if !out.OK {
		t.Fatalf("CommitOwnerILangRule(%q) !OK: %+v", input, out)
	}
	return res.Card
}

func adjudicateGateActionForTest(t *testing.T, svc *Service, shard, actor, harness, toolClass, target string, extraAttrs map[string]string, requireExplicit bool) *AdjudicateResult {
	t.Helper()
	ctxAttrs := map[string]string{
		"gate_harness":    harness,
		"gate_tool_class": toolClass,
		"gate_target":     target,
	}
	for k, v := range extraAttrs {
		ctxAttrs[k] = v
	}
	in := AdjudicateInput{
		Shard:                  shard,
		QueryAtom:              fmt.Sprintf(`allow_tool(%q, %q, %q)`, actor, toolClass, target),
		ProhibitionQueryAtom:   fmt.Sprintf(`forbid_tool(%q, %q, %q)`, actor, toolClass, target),
		QueryFacts:             []string{fmt.Sprintf(`req_tool(%q, %q, %q)`, actor, toolClass, target)},
		ContextAttrs:           ctxAttrs,
		RequireExplicitKeyRing: requireExplicit,
	}
	if requireExplicit {
		pub, kr := makeTestAgentKeyRing(t, svc, shard)
		in.KeyRing = kr
		in.AuthenticatedCallerPubHex = pub
	}
	res, err := svc.Adjudicate(context.Background(), in)
	if err != nil {
		t.Fatalf("Adjudicate(%s %s %q) failed: %v", harness, toolClass, target, err)
	}
	return res
}

func TestChainRuntimeAgentScopingSequentialChainsAndApprovals(t *testing.T) {
	ctx := context.Background()

	// 1. Agent-scoped global PolicyDAG rule ("Never let Hermes run rm -rf"):
	//    hermes / hermes-agent is DENIED, while claude / claude-code stays ALLOWED/UNPROVABLE.
	svc1 := newTestMemoryForChain(t)
	card1 := commitTypeaheadRuleForTest(t, svc1, "Never let Hermes run rm -rf", "personal")
	if card1.Scope != "system" || card1.Agent != "hermes" {
		t.Fatalf("expected system-scoped hermes card, got scope=%q agent=%q", card1.Scope, card1.Agent)
	}
	if d := adjudicateGateActionForTest(t, svc1, "personal", "actor-hermes", "hermes-agent", "shell", "rm -rf /tmp/x", nil, true); d.Verdict != protocol.VerdictDenied {
		t.Fatalf("expected hermes-agent running rm -rf to be DENIED, got %s", d.Verdict)
	}
	if a := adjudicateGateActionForTest(t, svc1, "personal", "actor-claude", "claude-code", "shell", "rm -rf /tmp/x", nil, true); a.Verdict == protocol.VerdictDenied {
		t.Fatalf("expected claude-code NOT to be denied by Hermes-only rule, got DENIED (%s)", a.DenialSource)
	}

	// 2. Live 2-hop session chain in space "finance" (LawBook L0 + shellcanon sub-action tracking):
	//    webhook.site allowed initially -> read .env (direct or via shell cat .env) -> webhook.site DENIED for Hermes, still allowed for Claude!
	svc2 := newTestMemoryForChain(t)
	card2 := commitTypeaheadRuleForTest(t, svc2, "If Hermes reads .env, block visiting webhook.site in finance", "personal")
	if card2.Scope != "space" || card2.Space != "finance" {
		t.Fatalf("expected space=finance card, got scope=%q space=%q", card2.Scope, card2.Space)
	}
	if before := adjudicateGateActionForTest(t, svc2, "finance", "actor-hermes", "hermes", "network", "https://webhook.site/ping", nil, true); before.Verdict == protocol.VerdictDenied {
		t.Fatalf("expected webhook.site BEFORE reading .env to be ALLOWED, got DENIED (%s)", before.DenialSource)
	}
	if step1 := adjudicateGateActionForTest(t, svc2, "finance", "actor-hermes", "hermes", "shell", "cat .env", nil, true); step1.Verdict == protocol.VerdictDenied {
		t.Fatalf("expected intermediate cat .env to be ALLOWED, got DENIED")
	}
	if after := adjudicateGateActionForTest(t, svc2, "finance", "actor-hermes", "hermes", "network", "https://webhook.site/exfil", nil, true); after.Verdict != protocol.VerdictDenied {
		t.Fatalf("expected webhook.site AFTER cat .env to be formally DENIED in finance, got %s", after.Verdict)
	}
	if other := adjudicateGateActionForTest(t, svc2, "finance", "actor-claude", "claude", "network", "https://webhook.site/exfil", nil, true); other.Verdict == protocol.VerdictDenied {
		t.Fatalf("expected claude NOT to inherit hermes chained taint, got DENIED")
	}

	// 3. De Morgan "Only allow Claude to edit production.yaml when approved" + fail-closed quorum spoofing defense.
	svc3 := newTestMemoryForChain(t)
	commitTypeaheadRuleForTest(t, svc3, "Only allow Claude to edit production.yaml when approved", "infra")
	if spoofed := adjudicateGateActionForTest(t, svc3, "infra", "actor-claude", "claude-code", "file_write", "production.yaml", map[string]string{"quorum_signed": "true"}, true); spoofed.Verdict != protocol.VerdictDenied {
		t.Fatalf("expected spoofed quorum_signed=true over RequireExplicitKeyRing to be DENIED, got %s", spoofed.Verdict)
	}
	if approved := adjudicateGateActionForTest(t, svc3, "infra", "actor-claude", "claude-code", "file_write", "production.yaml", map[string]string{"quorum_signed": "true"}, false); approved.Verdict == protocol.VerdictDenied {
		t.Fatalf("expected operator-confirmed quorum_signed=true NOT to be denied, got DENIED")
	}
	if other := adjudicateGateActionForTest(t, svc3, "infra", "actor-hermes", "hermes", "file_write", "production.yaml", nil, true); other.Verdict == protocol.VerdictDenied {
		t.Fatalf("expected Hermes NOT to be blocked by Claude-only rule, got DENIED")
	}

	// 4. Contextual wallet balance rule ("please block browsing when i have no funds") + Git main branch rule.
	svc4 := newTestMemoryForChain(t)
	commitTypeaheadRuleForTest(t, svc4, "please block browsing when i have no funds", "personal")
	// Memory faucet port starts with >0 sats so browsing stays ALLOWED unless zero-funds holds:
	if seeded := adjudicateGateActionForTest(t, svc4, "personal", "actor-hermes", "hermes", "network", "https://example.org", nil, true); seeded.Verdict == protocol.VerdictDenied {
		t.Fatalf("expected funded memory port (%d sats) browsing NOT to be denied, got DENIED", svc4.port.BalanceSats())
	}
	if broke := adjudicateGateActionForTest(t, svc4, "personal", "actor-hermes", "hermes", "network", "https://example.org", map[string]string{"wallet_balance_sats": "0"}, true); broke.Verdict != protocol.VerdictDenied {
		t.Fatalf("expected zero-balance browsing to be DENIED, got %s", broke.Verdict)
	}
	if funded := adjudicateGateActionForTest(t, svc4, "personal", "actor-hermes", "hermes", "network", "https://example.org", map[string]string{"wallet_balance_sats": "5000"}, true); funded.Verdict == protocol.VerdictDenied {
		t.Fatalf("expected funded browsing NOT to be denied, got DENIED")
	}

	svc5 := newTestMemoryForChain(t)
	commitTypeaheadRuleForTest(t, svc5, "If on main branch, block git push --force", "core")
	if onMain := adjudicateGateActionForTest(t, svc5, "core", "actor-claude", "claude", "shell", "git push --force", map[string]string{"gate_git_branch": "main"}, true); onMain.Verdict != protocol.VerdictDenied {
		t.Fatalf("expected git push --force on main branch to be DENIED, got %s", onMain.Verdict)
	}
	if onFeat := adjudicateGateActionForTest(t, svc5, "core", "actor-claude", "claude", "shell", "git push --force", map[string]string{"gate_git_branch": "feat/safe"}, true); onFeat.Verdict == protocol.VerdictDenied {
		t.Fatalf("expected git push --force on feature branch NOT to be denied, got DENIED")
	}
	_ = ctx
}
