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

func commitTypeaheadRuleForTest(t *testing.T, svc *Service, input, space string) *ilangpack.TypeaheadRuleCard {
	t.Helper()
	res := ilangpack.EvaluateRuleTypeahead(ilangpack.TypeaheadRequest{
		Input: input,
		Space: space,
	})
	if res.Status != "card" || res.Card == nil || !res.Card.ReadyToSave {
		t.Fatalf("EvaluateRuleTypeahead(%q) not ready: status=%q reason=%q card=%+v", input, res.Status, res.AbstainReason, res.Card)
	}
	out, err := svc.CommitOwnerILangRule(context.Background(), CommitILangRuleInput{
		Shard:         res.Card.Space,
		Space:         res.Card.Space,
		Scope:         res.Card.Scope,
		Agent:         res.Card.Agent,
		Prose:         input,
		UsesRuleIDs:   res.Card.UsesRuleIDs,
		TemplateKind:  res.Card.TemplateKind,
		TargetPattern: res.Card.ILangSource,
		ILangSource:   "::ILANG::v5.0\n" + res.Card.ILangSource,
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
