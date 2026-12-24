package server

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"testing"

	ec "github.com/bsv-blockchain/go-sdk/primitives/ec"

	"github.com/kryptokrates/nektar-core/core"
	"github.com/kryptokrates/nektar-core/protocol"
	"github.com/kryptokrates/nektar/internal/judge"
	"github.com/kryptokrates/nektar/internal/reasoning"
)

func TestS16_MCPAdjudicateSchemaBudgetAndAsyncDelegationWiring(t *testing.T) {
	// 1. Verify compact judge MCP schemas stay well below the 16 KB context-budget ceiling
	// and explicitly expose v2/v3 delegations + causalParentDecisions.
	adjSchema := compactJudgeInputSchema("adjudicate")
	props, _ := adjSchema["properties"].(map[string]any)
	if _, ok := props["delegations"]; !ok {
		t.Fatal("expected adjudicate MCP schema to expose delegations")
	}
	if _, ok := props["causalParentDecisions"]; !ok {
		t.Fatal("expected adjudicate MCP schema to expose causalParentDecisions")
	}
	totalBytes := 0
	for _, tool := range []string{"rules", "adjudicate", "verify"} {
		b, err := json.Marshal(compactJudgeInputSchema(tool))
		if err != nil {
			t.Fatal(err)
		}
		totalBytes += len(b)
	}
	if totalBytes >= 16384 {
		t.Fatalf("compact judge MCP schemas exceeded 16 KB budget: %d bytes", totalBytes)
	}

	// 2. Verify ExecAdjudicate threads v3 async delegations & causalParentDecisions into signed Transition.
	ctx := context.Background()
	tb := newMECETestToolbox(t, "judge")

	if _, err := tb.mem.AssertFact(ctx, judge.AssertFactInput{
		Shard: "mcp-s16",
		Atoms: []string{`approved_item("x1")`},
	}); err != nil {
		t.Fatalf("AssertFact: %v", err)
	}
	if _, err := tb.mem.CommitRules(ctx, judge.CommitRulesInput{
		Shard: "mcp-s16",
		Rules: []string{`can_ship(X) :- approved_item(X).`},
	}); err != nil {
		t.Fatalf("CommitRules: %v", err)
	}

	subPriv, err := ec.NewPrivateKey()
	if err != nil {
		t.Fatal(err)
	}
	subPub := hex.EncodeToString(subPriv.PubKey().Compressed())
	parentHash := "1111111111111111111111111111111111111111111111111111111111111111"
	sig, err := subPriv.Sign(reasoning.DelegationDigestV3(subPub, `verified_pack("x1")`, parentHash, ""))
	if err != nil {
		t.Fatal(err)
	}

	rawOut, err := tb.ExecAdjudicate(ctx, MCPAdjudicateInput{
		Space:                 "mcp-s16",
		QueryAtom:             `can_ship("x1")`,
		CausalParentDecisions: []string{parentHash},
		Delegations: []reasoning.Delegation{{
			Version:           3,
			Delegator:         subPub,
			Decision:          `verified_pack("x1")`,
			Signature:         core.ToHex(sig.Serialize()),
			SubTransitionHash: parentHash,
		}},
		IncludeBundle: true,
	})
	if err != nil {
		t.Fatalf("ExecAdjudicate(s16): %v", err)
	}
	res, ok := rawOut.(*judge.AdjudicateResult)
	if !ok || res.Verdict != protocol.VerdictProven {
		t.Fatalf("unexpected ExecAdjudicate result: %#v", rawOut)
	}
	if len(res.Transition.DelegationsDigest) != 64 || len(res.Transition.CausalLinksDigest) != 64 {
		t.Fatalf("expected DelegationsDigest & CausalLinksDigest committed via MCP, got %+v", res.Transition)
	}
}
