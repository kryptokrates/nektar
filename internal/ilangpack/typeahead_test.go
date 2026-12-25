package ilangpack

import (
	"slices"
	"strings"
	"testing"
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
