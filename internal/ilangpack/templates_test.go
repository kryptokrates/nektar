package ilangpack

import (
	"strings"
	"testing"
)

func TestRenderParameterizedPackAllCanonicalDefaults(t *testing.T) {
	packs, err := ListPacks()
	if err != nil {
		t.Fatalf("ListPacks: %v", err)
	}
	if len(packs) != 5 {
		t.Fatalf("expected 5 canonical packs, got %d", len(packs))
	}
	for _, p := range packs {
		if len(p.Parameters) < 2 {
			t.Fatalf("pack %s missing parameter specs", p.ID)
		}
		plan, err := RenderParameterizedPack(p.ID, nil, "en")
		if err != nil {
			t.Fatalf("RenderParameterizedPack(%s): %v", p.ID, err)
		}
		if len(plan.SelfTests) < 3 {
			t.Fatalf("pack %s expected >=3 golden self-tests, got %d", p.ID, len(plan.SelfTests))
		}
		if len(plan.ExplainedL25) == 0 || len(plan.ExplainedL0) == 0 {
			t.Fatalf("pack %s missing plain-language rule explanations", p.ID)
		}
	}

	// Custom parameter override + strict injection rejection on wallet_spend_guard.
	custom, err := RenderParameterizedPack("wallet_spend_guard", map[string]string{
		"agent_id":   "max-buyer",
		"currency":   "usd",
		"max_amount": "400",
	}, "de")
	if err != nil {
		t.Fatalf("custom wallet_spend_guard: %v", err)
	}
	joined := strings.Join(custom.StarterFacts, " ")
	if !strings.Contains(joined, `"tx_limit:usd", 400`) || !strings.Contains(joined, `"max-buyer"`) {
		t.Fatalf("custom params not reflected in facts: %s", joined)
	}
	if !strings.Contains(custom.ExplainedL25[0].PlainSentence, "ERLAUBEN:") {
		t.Fatalf("expected DE explanation, got %q", custom.ExplainedL25[0].PlainSentence)
	}
	if _, err := RenderParameterizedPack("wallet_spend_guard", map[string]string{
		"agent_id": `bad"injection).`,
	}, "en"); err == nil {
		t.Fatal("expected parameter sanitizer to reject Mangle quote injection")
	}
}
